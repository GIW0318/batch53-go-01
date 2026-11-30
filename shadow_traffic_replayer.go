package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidSession    = errors.New("invalid replay session")
	ErrRequestNotFound   = errors.New("recorded request not found")
	ErrWriteMethod       = errors.New("write method rejected in read-only replay")
	ErrAlreadyDispatched = errors.New("request already dispatched")
	ErrNotDispatched     = errors.New("request not dispatched")
	ErrAlreadyCompared   = errors.New("request already compared")
	ErrSessionLimit      = errors.New("session request limit reached")
	ErrSessionAborted    = errors.New("session aborted")
	ErrReportFull        = errors.New("session report entry limit reached")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	sessionRunning = "running"
	sessionAborted = "aborted"

	dispatchInFlight   = "in_flight"
	dispatchCompared   = "compared"
	dispatchIncomplete = "incomplete"

	outcomeDispatched = "dispatched"
	outcomeMatched    = "success"
	outcomeDifferent  = "different"
	outcomeIncomplete = "incomplete"

	snapshotVersion = 1
)

// ReplayConfig bounds the recording and replay resources.
type ReplayConfig struct {
	SampleEvery        int
	MaxSessionRequests int
	MaxReportEntries   int
	MaxInFlight        int
}

// ShadowResponse is the response observed on a replay target.
type ShadowResponse struct {
	Status int
	Body   string
}

// RecordedRequest is one request captured from production traffic.
type RecordedRequest struct {
	ID       string
	Method   string
	Path     string
	Body     string
	Expected ShadowResponse
}

// TargetSpec describes the shadow target of a replay session.
type TargetSpec struct {
	Name     string
	Endpoint string
}

// Diff is the comparison outcome of one replayed request.
type Diff struct {
	RequestID string
	Different bool
	Fields    []string
}

// ReportEntry is one line of a session report.
type ReportEntry struct {
	RequestID string
	Outcome   string
	Different bool
	Fields    []string
}

// SessionState is the current state and counters of a replay session.
type SessionState struct {
	ID           string
	Target       TargetSpec
	State        string
	Dispatched   int
	Compared     int
	Differences  int
	SkippedWrite int
	InFlight     int
}

// SessionReport lists the comparison results of a replay session.
type SessionReport struct {
	SessionID    string
	State        string
	Entries      []ReportEntry
	Dispatched   int
	Compared     int
	Differences  int
	SkippedWrite int
}

// ReplayStats reports the replayer wide counters.
type ReplayStats struct {
	Recorded    int
	Sampled     int
	Sessions    int
	Dispatched  int
	Compared    int
	Differences int
}

type recordedRequestState struct {
	Request RecordedRequest `json:"request"`
	Sampled bool            `json:"sampled"`
}

type requestReplayState struct {
	Status string         `json:"status"`
	Order  int            `json:"order"`
	Shadow ShadowResponse `json:"shadow"`
	Diff   Diff           `json:"diff"`
}

type replaySessionState struct {
	ID           string                         `json:"id"`
	Target       TargetSpec                     `json:"target"`
	State        string                         `json:"state"`
	Dispatches   map[string]*requestReplayState `json:"dispatches"`
	Entries      []ReportEntry                  `json:"entries"`
	Dispatched   int                            `json:"dispatched"`
	Compared     int                            `json:"compared"`
	Differences  int                            `json:"differences"`
	SkippedWrite int                            `json:"skipped_write"`
	InFlight     int                            `json:"in_flight"`
	NextOrder    int                            `json:"next_order"`
	AbortReason  string                         `json:"abort_reason,omitempty"`
}

type replaySnapshot struct {
	Version    int                              `json:"version"`
	NextRecord int                              `json:"next_record"`
	Records    map[string]*recordedRequestState `json:"records"`
	Sessions   map[string]*replaySessionState   `json:"sessions"`
}

// ShadowTrafficReplayer records sampled traffic and replays it to a shadow
// target in read-only mode.
type ShadowTrafficReplayer struct {
	mu         sync.RWMutex
	cfg        ReplayConfig
	nextRecord int
	records    map[string]*recordedRequestState
	sessions   map[string]*replaySessionState
}

// NewShadowTrafficReplayer builds an empty replayer.
func NewShadowTrafficReplayer(cfg ReplayConfig) *ShadowTrafficReplayer {
	if cfg.SampleEvery <= 0 {
		cfg.SampleEvery = 1
	}
	if cfg.MaxSessionRequests < 0 {
		cfg.MaxSessionRequests = 0
	}
	if cfg.MaxReportEntries < 0 {
		cfg.MaxReportEntries = 0
	}
	if cfg.MaxInFlight < 0 {
		cfg.MaxInFlight = 0
	}
	return &ShadowTrafficReplayer{
		cfg:      cfg,
		records:  make(map[string]*recordedRequestState),
		sessions: make(map[string]*replaySessionState),
	}
}

// Record keeps a request according to the sampling ratio.
func (r *ShadowTrafficReplayer) Record(req RecordedRequest) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if existing, ok := r.records[req.ID]; ok {
		return existing.Sampled, nil
	}

	r.nextRecord++
	sampled := (r.nextRecord-1)%r.cfg.SampleEvery == 0
	state := &recordedRequestState{Sampled: sampled}
	if sampled {
		state.Request = req
	}
	r.records[req.ID] = state
	return sampled, nil
}

// StartSession opens a replay session against a shadow target.
func (r *ShadowTrafficReplayer) StartSession(id string, target TargetSpec) (SessionState, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(target.Name) == "" {
		return SessionState{}, ErrInvalidSession
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if existing, ok := r.sessions[id]; ok {
		return sessionStateLocked(existing), nil
	}
	session := &replaySessionState{
		ID:         id,
		Target:     target,
		State:      sessionRunning,
		Dispatches: make(map[string]*requestReplayState),
		Entries:    make([]ReportEntry, 0),
	}
	r.sessions[id] = session
	return sessionStateLocked(session), nil
}

// Dispatch sends one recorded request to the shadow target.
func (r *ShadowTrafficReplayer) Dispatch(sessionID, requestID string) (ReportEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, err := r.sessionLocked(sessionID)
	if err != nil {
		return ReportEntry{}, err
	}
	if session.State == sessionAborted {
		return ReportEntry{}, ErrSessionAborted
	}

	recorded, ok := r.records[requestID]
	if !ok || !recorded.Sampled {
		return ReportEntry{}, ErrRequestNotFound
	}
	if _, ok := session.Dispatches[requestID]; ok {
		return ReportEntry{}, ErrAlreadyDispatched
	}
	if !isReadOnlyMethod(recorded.Request.Method) {
		session.SkippedWrite++
		return ReportEntry{}, ErrWriteMethod
	}
	if session.Dispatched >= r.cfg.MaxSessionRequests || session.InFlight >= r.cfg.MaxInFlight {
		return ReportEntry{}, ErrSessionLimit
	}

	session.Dispatches[requestID] = &requestReplayState{
		Status: dispatchInFlight,
		Order:  session.NextOrder,
	}
	session.NextOrder++
	session.Dispatched++
	session.InFlight++

	return ReportEntry{RequestID: requestID, Outcome: outcomeDispatched}, nil
}

// Compare records the shadow response of a dispatched request.
func (r *ShadowTrafficReplayer) Compare(sessionID, requestID string, shadow ShadowResponse) (Diff, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, err := r.sessionLocked(sessionID)
	if err != nil {
		return Diff{}, err
	}
	dispatched, ok := session.Dispatches[requestID]
	if !ok {
		return Diff{}, ErrNotDispatched
	}
	switch dispatched.Status {
	case dispatchCompared:
		return Diff{}, ErrAlreadyCompared
	case dispatchIncomplete:
		return Diff{}, ErrSessionAborted
	}
	if session.State == sessionAborted {
		return Diff{}, ErrSessionAborted
	}
	if len(session.Entries) >= r.cfg.MaxReportEntries {
		return Diff{}, ErrReportFull
	}

	recorded := r.records[requestID]
	if recorded == nil || !recorded.Sampled {
		return Diff{}, ErrRequestNotFound
	}

	fields := make([]string, 0, 2)
	if recorded.Request.Expected.Status != shadow.Status {
		fields = append(fields, "status")
	}
	if recorded.Request.Expected.Body != shadow.Body {
		fields = append(fields, "body")
	}
	diff := Diff{
		RequestID: requestID,
		Different: len(fields) > 0,
		Fields:    fields,
	}
	outcome := outcomeMatched
	if diff.Different {
		outcome = outcomeDifferent
	}

	dispatched.Status = dispatchCompared
	dispatched.Shadow = shadow
	dispatched.Diff = cloneDiff(diff)
	session.InFlight--
	session.Compared++
	if diff.Different {
		session.Differences++
	}
	session.Entries = append(session.Entries, ReportEntry{
		RequestID: requestID,
		Outcome:   outcome,
		Different: diff.Different,
		Fields:    append([]string(nil), fields...),
	})

	return diff, nil
}

// Abort stops new dispatches and reports the unfinished request count.
func (r *ShadowTrafficReplayer) Abort(sessionID, reason string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, err := r.sessionLocked(sessionID)
	if err != nil {
		return 0, err
	}
	if session.State == sessionAborted {
		return 0, nil
	}

	session.State = sessionAborted
	session.AbortReason = reason

	inFlight := make([]string, 0, session.InFlight)
	for id, dispatched := range session.Dispatches {
		if dispatched.Status == dispatchInFlight {
			inFlight = append(inFlight, id)
		}
	}
	sort.Slice(inFlight, func(i, j int) bool {
		return session.Dispatches[inFlight[i]].Order < session.Dispatches[inFlight[j]].Order
	})
	for _, id := range inFlight {
		session.Dispatches[id].Status = dispatchIncomplete
		session.InFlight--
		if len(session.Entries) < r.cfg.MaxReportEntries {
			session.Entries = append(session.Entries, ReportEntry{
				RequestID: id,
				Outcome:   outcomeIncomplete,
			})
		}
	}
	return len(inFlight), nil
}

// Report returns the comparison report of a session.
func (r *ShadowTrafficReplayer) Report(sessionID string) (SessionReport, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	session, err := r.sessionLocked(sessionID)
	if err != nil {
		return SessionReport{}, err
	}
	entries := make([]ReportEntry, len(session.Entries))
	for i, entry := range session.Entries {
		entries[i] = entry
		entries[i].Fields = append([]string(nil), entry.Fields...)
	}
	return SessionReport{
		SessionID:    session.ID,
		State:        session.State,
		Entries:      entries,
		Dispatched:   session.Dispatched,
		Compared:     session.Compared,
		Differences:  session.Differences,
		SkippedWrite: session.SkippedWrite,
	}, nil
}

// Status returns the current state of a session.
func (r *ShadowTrafficReplayer) Status(sessionID string) (SessionState, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	session, err := r.sessionLocked(sessionID)
	if err != nil {
		return SessionState{}, err
	}
	return sessionStateLocked(session), nil
}

// Pending reports the dispatched but not compared requests of a session.
func (r *ShadowTrafficReplayer) Pending(sessionID string) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	session, err := r.sessionLocked(sessionID)
	if err != nil {
		return 0, err
	}
	pending := 0
	for _, dispatched := range session.Dispatches {
		if dispatched.Status != dispatchCompared {
			pending++
		}
	}
	return pending, nil
}

// Stats returns the replayer counters.
func (r *ShadowTrafficReplayer) Stats() ReplayStats {
	r.mu.RLock()
	defer r.mu.RUnlock()

	stats := ReplayStats{
		Recorded: len(r.records),
		Sessions: len(r.sessions),
	}
	for _, recorded := range r.records {
		if recorded.Sampled {
			stats.Sampled++
		}
	}
	for _, session := range r.sessions {
		stats.Dispatched += session.Dispatched
		stats.Compared += session.Compared
		stats.Differences += session.Differences
	}
	return stats
}

// Snapshot serialises sampling marks and session states.
func (r *ShadowTrafficReplayer) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return json.Marshal(replaySnapshot{
		Version:    snapshotVersion,
		NextRecord: r.nextRecord,
		Records:    r.records,
		Sessions:   r.sessions,
	})
}

// Restore replaces the replayer state from a snapshot payload.
func (r *ShadowTrafficReplayer) Restore(data []byte) error {
	var snapshot replaySnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(snapshot, r.cfg); err != nil {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextRecord = snapshot.NextRecord
	r.records = snapshot.Records
	r.sessions = snapshot.Sessions
	return nil
}

func (r *ShadowTrafficReplayer) sessionLocked(sessionID string) (*replaySessionState, error) {
	session, ok := r.sessions[sessionID]
	if !ok {
		return nil, ErrInvalidSession
	}
	return session, nil
}

func sessionStateLocked(session *replaySessionState) SessionState {
	return SessionState{
		ID:           session.ID,
		Target:       session.Target,
		State:        session.State,
		Dispatched:   session.Dispatched,
		Compared:     session.Compared,
		Differences:  session.Differences,
		SkippedWrite: session.SkippedWrite,
		InFlight:     session.InFlight,
	}
}

func isReadOnlyMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "HEAD", "OPTIONS", "TRACE":
		return true
	default:
		return false
	}
}

func cloneDiff(diff Diff) Diff {
	diff.Fields = append([]string(nil), diff.Fields...)
	return diff
}

func validateSnapshot(snapshot replaySnapshot, cfg ReplayConfig) error {
	if snapshot.Version != snapshotVersion || snapshot.Records == nil || snapshot.Sessions == nil {
		return ErrBadSnapshot
	}
	if snapshot.NextRecord < 0 || snapshot.NextRecord < len(snapshot.Records) {
		return ErrBadSnapshot
	}
	for id, recorded := range snapshot.Records {
		if recorded == nil {
			return ErrBadSnapshot
		}
		if recorded.Sampled && recorded.Request.ID != id {
			return ErrBadSnapshot
		}
	}

	for id, session := range snapshot.Sessions {
		if session == nil || session.ID != id || strings.TrimSpace(id) == "" ||
			strings.TrimSpace(session.Target.Name) == "" || session.Dispatches == nil {
			return ErrBadSnapshot
		}
		if session.State != sessionRunning && session.State != sessionAborted {
			return ErrBadSnapshot
		}
		if session.Dispatched != len(session.Dispatches) ||
			session.Dispatched < 0 || session.Dispatched > cfg.MaxSessionRequests ||
			session.Compared < 0 || session.Differences < 0 || session.SkippedWrite < 0 ||
			session.InFlight < 0 || session.InFlight > cfg.MaxInFlight ||
			session.NextOrder != session.Dispatched || len(session.Entries) > cfg.MaxReportEntries {
			return ErrBadSnapshot
		}

		compared := 0
		differences := 0
		inFlight := 0
		incomplete := 0
		orders := make(map[int]struct{}, len(session.Dispatches))
		for _, dispatched := range session.Dispatches {
			if dispatched == nil || dispatched.Order < 0 {
				return ErrBadSnapshot
			}
			if _, exists := orders[dispatched.Order]; exists {
				return ErrBadSnapshot
			}
			orders[dispatched.Order] = struct{}{}
			switch dispatched.Status {
			case dispatchInFlight:
				inFlight++
			case dispatchCompared:
				compared++
				if dispatched.Diff.Different {
					differences++
				}
			case dispatchIncomplete:
				incomplete++
			default:
				return ErrBadSnapshot
			}
		}
		if session.Compared != compared || session.Differences != differences || session.InFlight != inFlight {
			return ErrBadSnapshot
		}
		if session.State == sessionAborted && inFlight != 0 {
			return ErrBadSnapshot
		}
		if session.State == sessionRunning && incomplete != 0 {
			return ErrBadSnapshot
		}
		for order := 0; order < session.NextOrder; order++ {
			if _, exists := orders[order]; !exists {
				return ErrBadSnapshot
			}
		}

		entryIDs := make(map[string]struct{}, len(session.Entries))
		for _, entry := range session.Entries {
			dispatched, ok := session.Dispatches[entry.RequestID]
			if !ok {
				return ErrBadSnapshot
			}
			if _, exists := entryIDs[entry.RequestID]; exists {
				return ErrBadSnapshot
			}
			entryIDs[entry.RequestID] = struct{}{}
			if dispatched.Status == dispatchCompared {
				if entry.Different != dispatched.Diff.Different {
					return ErrBadSnapshot
				}
			} else if entry.Outcome != outcomeIncomplete {
				return ErrBadSnapshot
			}
		}
		for id, dispatched := range session.Dispatches {
			if dispatched.Status == dispatchCompared {
				if _, ok := entryIDs[id]; !ok {
					return ErrBadSnapshot
				}
			}
			if dispatched.Status == dispatchInFlight {
				if _, ok := entryIDs[id]; ok {
					return ErrBadSnapshot
				}
			}
		}
	}
	return nil
}
