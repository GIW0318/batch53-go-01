package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// ShadowTrafficReplayer records sampled traffic and replays it to a shadow
// target in read-only mode.
type ShadowTrafficReplayer struct {
	cfg ReplayConfig
}

// NewShadowTrafficReplayer builds an empty replayer.
func NewShadowTrafficReplayer(cfg ReplayConfig) *ShadowTrafficReplayer {
	return &ShadowTrafficReplayer{cfg: cfg}
}

// Record keeps a request according to the sampling ratio.
func (r *ShadowTrafficReplayer) Record(req RecordedRequest) (bool, error) {
	return false, errNotImplemented
}

// StartSession opens a replay session against a shadow target.
func (r *ShadowTrafficReplayer) StartSession(id string, target TargetSpec) (SessionState, error) {
	return SessionState{}, errNotImplemented
}

// Dispatch sends one recorded request to the shadow target.
func (r *ShadowTrafficReplayer) Dispatch(sessionID, requestID string) (ReportEntry, error) {
	return ReportEntry{}, errNotImplemented
}

// Compare records the shadow response of a dispatched request.
func (r *ShadowTrafficReplayer) Compare(sessionID, requestID string, shadow ShadowResponse) (Diff, error) {
	return Diff{}, errNotImplemented
}

// Abort stops new dispatches and reports the unfinished request count.
func (r *ShadowTrafficReplayer) Abort(sessionID, reason string) (int, error) {
	return 0, errNotImplemented
}

// Report returns the comparison report of a session.
func (r *ShadowTrafficReplayer) Report(sessionID string) (SessionReport, error) {
	return SessionReport{}, errNotImplemented
}

// Status returns the current state of a session.
func (r *ShadowTrafficReplayer) Status(sessionID string) (SessionState, error) {
	return SessionState{}, errNotImplemented
}

// Pending reports the dispatched but not compared requests of a session.
func (r *ShadowTrafficReplayer) Pending(sessionID string) (int, error) {
	return 0, errNotImplemented
}

// Stats returns the replayer counters.
func (r *ShadowTrafficReplayer) Stats() ReplayStats {
	return ReplayStats{}
}

// Snapshot serialises sampling marks and session states.
func (r *ShadowTrafficReplayer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the replayer state from a snapshot payload.
func (r *ShadowTrafficReplayer) Restore(data []byte) error {
	return errNotImplemented
}
