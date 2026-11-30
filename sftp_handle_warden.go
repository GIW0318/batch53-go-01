package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidSession   = errors.New("invalid session id")
	ErrSessionExists    = errors.New("session already open")
	ErrSessionClosed    = errors.New("session is not established")
	ErrInvalidHandle    = errors.New("invalid handle")
	ErrInvalidPath      = errors.New("invalid path")
	ErrHandleLimit      = errors.New("handle limit reached")
	ErrInvalidFlags     = errors.New("handle flags must include read or write")
	ErrAccessDenied     = errors.New("access mode does not allow this operation")
	ErrHandleClosed     = errors.New("handle is closed")
	ErrInvalidOffset    = errors.New("invalid offset")
	ErrInvalidLength    = errors.New("invalid length")
	ErrOffsetBeyondEOF  = errors.New("offset is beyond end of file")
	ErrLengthLimit      = errors.New("request length exceeds limit")
	ErrInFlightLimit    = errors.New("in-flight request limit reached")
	ErrWindowTooLarge   = errors.New("request exceeds window capacity")
	ErrInvalidAck       = errors.New("acknowledgement count is invalid")
	ErrSnapshotTooLarge = errors.New("snapshot exceeds configured size")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
	ErrWriteConflict    = errors.New("write conflicts with an in-flight write")
)

// SessionState is the lifecycle phase of one SFTP session.
type SessionState string

const (
	SessionEstablished SessionState = "established"
	SessionBroken      SessionState = "broken"
)

// HandleState is the lifecycle phase of one file handle.
type HandleState string

const (
	HandleOpen   HandleState = "open"
	HandleClosed HandleState = "closed"
)

// Completion kinds reported through PollCompletions.
const (
	CompletionRead  = "read"
	CompletionWrite = "write"
)

// Limits applied when the corresponding configuration field is left at zero.
const (
	DefaultMaxHandles       = 16
	DefaultMaxInFlight      = 8
	DefaultWindowBytes      = 65536
	DefaultMaxReadLength    = 32768
	DefaultMaxWriteLength   = 32768
	DefaultMaxSnapshotBytes = 1 << 20
)

// SessionConfig carries the hard limits of one SFTP session.
type SessionConfig struct {
	MaxHandles       int
	MaxInFlight      int
	WindowBytes      int
	MaxReadLength    int
	MaxWriteLength   int
	MaxSnapshotBytes int
}

// HandleFlags declares the access mode requested for a handle.
type HandleFlags struct {
	Read  bool
	Write bool
}

// SessionInfo is a read-only view of one session.
type SessionInfo struct {
	ID          string
	State       SessionState
	Handles     int
	Outstanding int
	Window      int
}

// HandleInfo is a read-only view of one file handle.
type HandleInfo struct {
	ID      string
	Session string
	Path    string
	Flags   HandleFlags
	State   HandleState
	Size    int64
}

// ReadResult reports one read outcome.
type ReadResult struct {
	Data      []byte
	Offset    int64
	Truncated bool
	Queued    bool
}

// WriteResult reports one write outcome.
type WriteResult struct {
	Written int
	Offset  int64
	Queued  bool
}

// WindowState reports the byte window and request queue of one session.
type WindowState struct {
	Capacity    int
	Outstanding int
	Count       int
	Queued      int
}

// Completion is the outcome of a request released from the queue.
type Completion struct {
	Session   string
	Handle    string
	Kind      string
	Offset    int64
	Data      []byte
	Written   int
	Truncated bool
	Failed    bool
	Err       error
	Reason    string
}

type request struct {
	handle string
	kind   string
	offset int64
	length int
	data   []byte
}

type handle struct {
	id           string
	path         string
	flags        HandleFlags
	state        HandleState
	data         []byte
	reservations []*request
}

type session struct {
	id          string
	state       SessionState
	reason      string
	nextHandle  int
	handles     map[string]*handle
	openHandles int
	outstanding int
	active      []*request
	queue       []*request
	completions []Completion
}

// SftpHandleWarden keeps the sessions, file handles and request windows.
type SftpHandleWarden struct {
	mu       sync.Mutex
	cfg      SessionConfig
	sessions map[string]*session
}

// NewSftpHandleWarden builds an empty warden with the given limits.
func NewSftpHandleWarden(cfg SessionConfig) *SftpHandleWarden {
	return &SftpHandleWarden{
		cfg:      normalizeConfig(cfg),
		sessions: make(map[string]*session),
	}
}

// OpenSession establishes one session.
func (w *SftpHandleWarden) OpenSession(sessionID string) (SessionInfo, error) {
	if strings.TrimSpace(sessionID) == "" {
		return SessionInfo{}, ErrInvalidSession
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.sessions[sessionID]; ok {
		return SessionInfo{}, ErrSessionExists
	}
	s := &session{
		id:      sessionID,
		state:   SessionEstablished,
		handles: make(map[string]*handle),
	}
	w.sessions[sessionID] = s
	return w.sessionInfoLocked(s), nil
}

// CloseSession breaks the session and fails its unfinished requests.
func (w *SftpHandleWarden) CloseSession(sessionID, reason string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	s, err := w.establishedSessionLocked(sessionID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(reason) == "" {
		reason = "session closed"
	}

	for _, req := range s.queue {
		s.completions = append(s.completions, failedCompletion(s.id, req, ErrSessionClosed, reason))
	}
	s.queue = nil
	s.active = nil
	s.outstanding = 0
	for _, h := range s.handles {
		h.reservations = nil
	}
	s.state = SessionBroken
	s.reason = reason
	return nil
}

// OpenHandle opens one file handle in the session.
func (w *SftpHandleWarden) OpenHandle(sessionID, path string, flags HandleFlags) (HandleInfo, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	s, err := w.establishedSessionLocked(sessionID)
	if err != nil {
		return HandleInfo{}, err
	}
	if strings.TrimSpace(path) == "" {
		return HandleInfo{}, ErrInvalidPath
	}
	if !flags.Read && !flags.Write {
		return HandleInfo{}, ErrInvalidFlags
	}
	if s.openHandles >= w.cfg.MaxHandles {
		return HandleInfo{}, ErrHandleLimit
	}

	id := s.allocateHandleID()
	h := &handle{
		id:    id,
		path:  path,
		flags: flags,
		state: HandleOpen,
	}
	s.handles[id] = h
	s.openHandles++
	return handleInfo(s.id, h), nil
}

// ReadAt reads bytes from one handle at the given offset.
func (w *SftpHandleWarden) ReadAt(sessionID, handleID string, offset int64, length int) (ReadResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	s, err := w.establishedSessionLocked(sessionID)
	if err != nil {
		return ReadResult{}, err
	}
	h, err := lookupHandleLocked(s, handleID)
	if err != nil {
		return ReadResult{}, err
	}
	if h.state != HandleOpen {
		return ReadResult{}, ErrHandleClosed
	}
	if !h.flags.Read {
		return ReadResult{}, ErrAccessDenied
	}
	if offset < 0 {
		return ReadResult{}, ErrInvalidOffset
	}
	if length <= 0 {
		return ReadResult{}, ErrInvalidLength
	}
	if length > w.cfg.MaxReadLength {
		return ReadResult{}, ErrLengthLimit
	}
	if length > w.cfg.WindowBytes {
		return ReadResult{}, ErrWindowTooLarge
	}
	if offset >= int64(len(h.data)) {
		return ReadResult{}, ErrOffsetBeyondEOF
	}
	if s.requestCountLocked() >= w.cfg.MaxInFlight {
		return ReadResult{}, ErrInFlightLimit
	}

	req := &request{handle: h.id, kind: CompletionRead, offset: offset, length: length}
	if len(s.queue) > 0 || length > w.cfg.WindowBytes-s.outstanding {
		s.queue = append(s.queue, req)
		return ReadResult{Offset: offset, Queued: true}, nil
	}

	data, truncated := readBytes(h, offset, length)
	s.outstanding += req.length
	s.active = append(s.active, req)
	return ReadResult{Data: data, Offset: offset, Truncated: truncated}, nil
}

// WriteAt writes bytes to one handle at the given offset.
func (w *SftpHandleWarden) WriteAt(sessionID, handleID string, offset int64, data []byte) (WriteResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	s, err := w.establishedSessionLocked(sessionID)
	if err != nil {
		return WriteResult{}, err
	}
	h, err := lookupHandleLocked(s, handleID)
	if err != nil {
		return WriteResult{}, err
	}
	if h.state != HandleOpen {
		return WriteResult{}, ErrHandleClosed
	}
	if !h.flags.Write {
		return WriteResult{}, ErrAccessDenied
	}
	if offset < 0 {
		return WriteResult{}, ErrInvalidOffset
	}
	length := len(data)
	if length == 0 {
		return WriteResult{}, ErrInvalidLength
	}
	if length > w.cfg.MaxWriteLength {
		return WriteResult{}, ErrLengthLimit
	}
	if length > w.cfg.WindowBytes {
		return WriteResult{}, ErrWindowTooLarge
	}
	if offset > int64(len(h.data)) {
		return WriteResult{}, ErrOffsetBeyondEOF
	}
	if writesConflict(h, offset, int64(length), nil) {
		return WriteResult{}, ErrWriteConflict
	}
	if s.requestCountLocked() >= w.cfg.MaxInFlight {
		return WriteResult{}, ErrInFlightLimit
	}

	payload := append([]byte(nil), data...)
	req := &request{handle: h.id, kind: CompletionWrite, offset: offset, length: length, data: payload}
	if len(s.queue) > 0 || length > w.cfg.WindowBytes-s.outstanding {
		h.reservations = append(h.reservations, req)
		s.queue = append(s.queue, req)
		return WriteResult{Offset: offset, Queued: true}, nil
	}

	applyWrite(h, offset, payload)
	req.data = nil
	h.reservations = append(h.reservations, req)
	s.outstanding += req.length
	s.active = append(s.active, req)
	return WriteResult{Written: length, Offset: offset}, nil
}

// CloseHandle closes one file handle.
func (w *SftpHandleWarden) CloseHandle(sessionID, handleID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	s, err := w.establishedSessionLocked(sessionID)
	if err != nil {
		return err
	}
	h, err := lookupHandleLocked(s, handleID)
	if err != nil {
		return err
	}
	if h.state != HandleOpen {
		return ErrHandleClosed
	}

	h.state = HandleClosed
	s.openHandles--
	h.reservations = nil

	kept := s.queue[:0]
	for _, req := range s.queue {
		if req.handle == h.id {
			s.completions = append(s.completions, failedCompletion(s.id, req, ErrHandleClosed, "handle closed"))
			continue
		}
		kept = append(kept, req)
	}
	s.queue = kept
	return nil
}

// Window reports the byte window and queue of one session.
func (w *SftpHandleWarden) Window(sessionID string) (WindowState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	s, err := w.establishedSessionLocked(sessionID)
	if err != nil {
		return WindowState{}, err
	}
	return w.windowStateLocked(s), nil
}

// AckRequests releases the oldest outstanding requests and drains the queue.
func (w *SftpHandleWarden) AckRequests(sessionID string, count int) (WindowState, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	s, err := w.establishedSessionLocked(sessionID)
	if err != nil {
		return WindowState{}, err
	}
	if count <= 0 || count > len(s.active) {
		return WindowState{}, ErrInvalidAck
	}

	for i := 0; i < count; i++ {
		req := s.active[0]
		s.active = s.active[1:]
		s.outstanding -= req.length
		if req.kind == CompletionWrite {
			if h := s.handles[req.handle]; h != nil {
				dropReservation(h, req)
			}
		}
	}
	w.drainQueueLocked(s)
	return w.windowStateLocked(s), nil
}

// PendingRequests reports the queued request count of one session.
func (w *SftpHandleWarden) PendingRequests(sessionID string) int {
	w.mu.Lock()
	defer w.mu.Unlock()

	if s := w.sessions[sessionID]; s != nil {
		return len(s.queue)
	}
	return 0
}

// PollCompletions returns and clears the released request outcomes.
func (w *SftpHandleWarden) PollCompletions(sessionID string) []Completion {
	w.mu.Lock()
	defer w.mu.Unlock()

	s := w.sessions[sessionID]
	if s == nil || len(s.completions) == 0 {
		return nil
	}
	out := s.completions
	s.completions = nil
	return out
}

// HandleInfo returns a snapshot of one handle.
func (w *SftpHandleWarden) HandleInfo(sessionID, handleID string) (HandleInfo, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	s := w.sessions[sessionID]
	if s == nil || s.state != SessionEstablished {
		return HandleInfo{}, false
	}
	h := s.handles[handleID]
	if h == nil {
		return HandleInfo{}, false
	}
	return handleInfo(s.id, h), true
}

// Snapshot serialises the sessions, handles and request windows.
func (w *SftpHandleWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	payload := snapshotPayload{
		Version:  snapshotVersion,
		Sessions: make([]sessionSnapshot, 0, len(w.sessions)),
	}
	ids := make([]string, 0, len(w.sessions))
	for id := range w.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		s := w.sessions[id]
		ss := sessionSnapshot{
			ID:          s.id,
			State:       s.state,
			Reason:      s.reason,
			NextHandle:  s.nextHandle,
			Outstanding: s.outstanding,
			Active:      make([]requestSnapshot, 0, len(s.active)),
			Queue:       make([]requestSnapshot, 0, len(s.queue)),
			Completions: make([]completionSnapshot, 0, len(s.completions)),
		}
		handleIDs := make([]string, 0, len(s.handles))
		for handleID := range s.handles {
			handleIDs = append(handleIDs, handleID)
		}
		sort.Strings(handleIDs)
		ss.Handles = make([]handleSnapshot, 0, len(handleIDs))
		for _, handleID := range handleIDs {
			h := s.handles[handleID]
			ss.Handles = append(ss.Handles, handleSnapshot{
				ID:    h.id,
				Path:  h.path,
				Flags: h.flags,
				State: h.state,
				Data:  append([]byte(nil), h.data...),
			})
		}
		for _, req := range s.active {
			ss.Active = append(ss.Active, requestToSnapshot(req, false))
		}
		for _, req := range s.queue {
			ss.Queue = append(ss.Queue, requestToSnapshot(req, true))
		}
		for _, completion := range s.completions {
			ss.Completions = append(ss.Completions, completionToSnapshot(completion))
		}
		payload.Sessions = append(payload.Sessions, ss)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the warden state from a snapshot payload.
func (w *SftpHandleWarden) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(data) == 0 || len(data) > w.cfg.MaxSnapshotBytes {
		if len(data) > w.cfg.MaxSnapshotBytes {
			return ErrSnapshotTooLarge
		}
		return ErrBadSnapshot
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var payload snapshotPayload
	if err := dec.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	sessions := make(map[string]*session, len(payload.Sessions))
	for _, ss := range payload.Sessions {
		s, ok := w.restoreSessionLocked(ss)
		if !ok {
			return ErrBadSnapshot
		}
		if _, exists := sessions[s.id]; exists {
			return ErrBadSnapshot
		}
		sessions[s.id] = s
	}

	w.sessions = sessions
	return nil
}

func normalizeConfig(cfg SessionConfig) SessionConfig {
	if cfg.MaxHandles <= 0 {
		cfg.MaxHandles = DefaultMaxHandles
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = DefaultMaxInFlight
	}
	if cfg.WindowBytes <= 0 {
		cfg.WindowBytes = DefaultWindowBytes
	}
	if cfg.MaxReadLength <= 0 {
		cfg.MaxReadLength = DefaultMaxReadLength
	}
	if cfg.MaxWriteLength <= 0 {
		cfg.MaxWriteLength = DefaultMaxWriteLength
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	return cfg
}

func (w *SftpHandleWarden) establishedSessionLocked(sessionID string) (*session, error) {
	s := w.sessions[sessionID]
	if s == nil || s.state != SessionEstablished {
		return nil, ErrSessionClosed
	}
	return s, nil
}

func lookupHandleLocked(s *session, handleID string) (*handle, error) {
	if handleID == "" {
		return nil, ErrInvalidHandle
	}
	h := s.handles[handleID]
	if h == nil {
		return nil, ErrInvalidHandle
	}
	return h, nil
}

func (s *session) allocateHandleID() string {
	for {
		s.nextHandle++
		id := fmt.Sprintf("h-%d", s.nextHandle)
		if _, exists := s.handles[id]; !exists {
			return id
		}
	}
}

func (s *session) requestCountLocked() int {
	return len(s.active) + len(s.queue)
}

func (w *SftpHandleWarden) sessionInfoLocked(s *session) SessionInfo {
	return SessionInfo{
		ID:          s.id,
		State:       s.state,
		Handles:     s.openHandles,
		Outstanding: s.outstanding,
		Window:      w.cfg.WindowBytes,
	}
}

func (w *SftpHandleWarden) windowStateLocked(s *session) WindowState {
	return WindowState{
		Capacity:    w.cfg.WindowBytes,
		Outstanding: s.outstanding,
		Count:       len(s.active),
		Queued:      len(s.queue),
	}
}

func handleInfo(sessionID string, h *handle) HandleInfo {
	return HandleInfo{
		ID:      h.id,
		Session: sessionID,
		Path:    h.path,
		Flags:   h.flags,
		State:   h.state,
		Size:    int64(len(h.data)),
	}
}

func readBytes(h *handle, offset int64, length int) ([]byte, bool) {
	available := len(h.data) - int(offset)
	if available > length {
		available = length
	}
	return append([]byte(nil), h.data[int(offset):int(offset)+available]...), available < length
}

func applyWrite(h *handle, offset int64, data []byte) {
	start := int(offset)
	end := start + len(data)
	if end > len(h.data) {
		h.data = append(h.data, make([]byte, end-len(h.data))...)
	}
	copy(h.data[start:end], data)
}

func writesConflict(h *handle, offset, length int64, self *request) bool {
	end := offset + length
	for _, req := range h.reservations {
		if req == self {
			continue
		}
		reqEnd := req.offset + int64(req.length)
		if offset < reqEnd && req.offset < end {
			return true
		}
	}
	return false
}

func dropReservation(h *handle, target *request) {
	kept := h.reservations[:0]
	for _, req := range h.reservations {
		if req != target {
			kept = append(kept, req)
		}
	}
	h.reservations = kept
}

func failedCompletion(sessionID string, req *request, err error, reason string) Completion {
	return Completion{
		Session: sessionID,
		Handle:  req.handle,
		Kind:    req.kind,
		Offset:  req.offset,
		Failed:  true,
		Err:     err,
		Reason:  reason,
	}
}

func (w *SftpHandleWarden) drainQueueLocked(s *session) {
	for len(s.queue) > 0 {
		req := s.queue[0]
		if len(s.active) >= w.cfg.MaxInFlight || req.length > w.cfg.WindowBytes-s.outstanding {
			return
		}
		s.queue[0] = nil
		s.queue = s.queue[1:]

		h := s.handles[req.handle]
		completion := Completion{Session: s.id, Handle: req.handle, Kind: req.kind, Offset: req.offset}
		switch {
		case h == nil:
			completion = failedCompletion(s.id, req, ErrInvalidHandle, "invalid handle")
		case h.state != HandleOpen:
			completion = failedCompletion(s.id, req, ErrHandleClosed, "handle closed")
		case req.kind == CompletionRead && !h.flags.Read:
			completion = failedCompletion(s.id, req, ErrAccessDenied, "read access denied")
		case req.kind == CompletionWrite && !h.flags.Write:
			completion = failedCompletion(s.id, req, ErrAccessDenied, "write access denied")
		case req.kind == CompletionRead && req.offset >= int64(len(h.data)):
			completion = failedCompletion(s.id, req, ErrOffsetBeyondEOF, "offset beyond end of file")
		case req.kind == CompletionWrite && req.offset > int64(len(h.data)):
			dropReservation(h, req)
			completion = failedCompletion(s.id, req, ErrOffsetBeyondEOF, "offset beyond end of file")
		case req.kind == CompletionWrite && writesConflict(h, req.offset, int64(req.length), req):
			dropReservation(h, req)
			completion = failedCompletion(s.id, req, ErrWriteConflict, ErrWriteConflict.Error())
		case req.kind == CompletionRead:
			data, truncated := readBytes(h, req.offset, req.length)
			completion.Data = data
			completion.Truncated = truncated
			s.outstanding += req.length
			s.active = append(s.active, req)
		case req.kind == CompletionWrite:
			applyWrite(h, req.offset, req.data)
			completion.Written = req.length
			req.data = nil
			s.outstanding += req.length
			s.active = append(s.active, req)
		default:
			completion = failedCompletion(s.id, req, ErrBadSnapshot, "invalid request kind")
		}
		s.completions = append(s.completions, completion)
	}
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version  int               `json:"version"`
	Sessions []sessionSnapshot `json:"sessions"`
}

type sessionSnapshot struct {
	ID          string               `json:"id"`
	State       SessionState         `json:"state"`
	Reason      string               `json:"reason,omitempty"`
	NextHandle  int                  `json:"next_handle"`
	Handles     []handleSnapshot     `json:"handles"`
	Outstanding int                  `json:"outstanding"`
	Active      []requestSnapshot    `json:"active"`
	Queue       []requestSnapshot    `json:"queue"`
	Completions []completionSnapshot `json:"completions,omitempty"`
}

type handleSnapshot struct {
	ID    string      `json:"id"`
	Path  string      `json:"path"`
	Flags HandleFlags `json:"flags"`
	State HandleState `json:"state"`
	Data  []byte      `json:"data,omitempty"`
}

type requestSnapshot struct {
	Handle string `json:"handle"`
	Kind   string `json:"kind"`
	Offset int64  `json:"offset"`
	Length int    `json:"length"`
	Data   []byte `json:"data,omitempty"`
}

type completionSnapshot struct {
	Session   string `json:"session"`
	Handle    string `json:"handle"`
	Kind      string `json:"kind"`
	Offset    int64  `json:"offset"`
	Data      []byte `json:"data,omitempty"`
	Written   int    `json:"written,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Failed    bool   `json:"failed,omitempty"`
	Error     string `json:"error,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func requestToSnapshot(req *request, includeData bool) requestSnapshot {
	rs := requestSnapshot{
		Handle: req.handle,
		Kind:   req.kind,
		Offset: req.offset,
		Length: req.length,
	}
	if includeData && req.kind == CompletionWrite {
		rs.Data = append([]byte(nil), req.data...)
	}
	return rs
}

func completionToSnapshot(c Completion) completionSnapshot {
	cs := completionSnapshot{
		Session:   c.Session,
		Handle:    c.Handle,
		Kind:      c.Kind,
		Offset:    c.Offset,
		Data:      append([]byte(nil), c.Data...),
		Written:   c.Written,
		Truncated: c.Truncated,
		Failed:    c.Failed,
		Reason:    c.Reason,
	}
	if c.Err != nil {
		cs.Error = c.Err.Error()
	}
	return cs
}

func (w *SftpHandleWarden) restoreSessionLocked(ss sessionSnapshot) (*session, bool) {
	if strings.TrimSpace(ss.ID) == "" || ss.NextHandle < 0 || ss.Outstanding < 0 {
		return nil, false
	}
	if ss.State != SessionEstablished && ss.State != SessionBroken {
		return nil, false
	}

	s := &session{
		id:          ss.ID,
		state:       ss.State,
		reason:      ss.Reason,
		nextHandle:  ss.NextHandle,
		handles:     make(map[string]*handle, len(ss.Handles)),
		active:      make([]*request, 0, len(ss.Active)),
		queue:       make([]*request, 0, len(ss.Queue)),
		completions: make([]Completion, 0, len(ss.Completions)),
	}

	for _, hs := range ss.Handles {
		if hs.ID == "" || strings.TrimSpace(hs.Path) == "" || (!hs.Flags.Read && !hs.Flags.Write) {
			return nil, false
		}
		if hs.State != HandleOpen && hs.State != HandleClosed {
			return nil, false
		}
		if _, exists := s.handles[hs.ID]; exists {
			return nil, false
		}
		h := &handle{
			id:    hs.ID,
			path:  hs.Path,
			flags: hs.Flags,
			state: hs.State,
			data:  append([]byte(nil), hs.Data...),
		}
		s.handles[hs.ID] = h
		if hs.State == HandleOpen {
			s.openHandles++
		}
	}
	if s.openHandles > w.cfg.MaxHandles {
		return nil, false
	}
	if ss.State == SessionBroken && (len(ss.Active) != 0 || len(ss.Queue) != 0) {
		return nil, false
	}
	if len(ss.Active)+len(ss.Queue) > w.cfg.MaxInFlight || len(ss.Active) > w.cfg.MaxInFlight {
		return nil, false
	}

	for _, rs := range ss.Active {
		req, ok := w.restoreRequestLocked(s, rs, false)
		if !ok {
			return nil, false
		}
		s.active = append(s.active, req)
		s.outstanding += req.length
		if req.kind == CompletionWrite {
			h := s.handles[req.handle]
			if writesConflict(h, req.offset, int64(req.length), nil) {
				return nil, false
			}
			h.reservations = append(h.reservations, req)
		}
	}
	for _, rs := range ss.Queue {
		req, ok := w.restoreRequestLocked(s, rs, true)
		if !ok {
			return nil, false
		}
		h := s.handles[req.handle]
		if h.state != HandleOpen {
			return nil, false
		}
		if req.kind == CompletionRead && req.offset >= int64(len(h.data)) {
			return nil, false
		}
		if req.kind == CompletionWrite && req.offset > int64(len(h.data)) {
			return nil, false
		}
		if req.kind == CompletionWrite {
			if writesConflict(h, req.offset, int64(req.length), nil) {
				return nil, false
			}
			h.reservations = append(h.reservations, req)
		}
		s.queue = append(s.queue, req)
	}
	if s.outstanding != ss.Outstanding || s.outstanding > w.cfg.WindowBytes {
		return nil, false
	}

	for _, cs := range ss.Completions {
		completion, ok := completionFromSnapshot(cs, s.id)
		if !ok {
			return nil, false
		}
		s.completions = append(s.completions, completion)
	}
	return s, true
}

func (w *SftpHandleWarden) restoreRequestLocked(s *session, rs requestSnapshot, queued bool) (*request, bool) {
	if rs.Kind != CompletionRead && rs.Kind != CompletionWrite {
		return nil, false
	}
	const maxInt64 = int64(^uint64(0) >> 1)
	if rs.Offset < 0 || rs.Length <= 0 || rs.Length > w.cfg.WindowBytes || rs.Offset > maxInt64-int64(rs.Length) {
		return nil, false
	}
	h := s.handles[rs.Handle]
	if h == nil {
		return nil, false
	}
	if rs.Kind == CompletionRead {
		if rs.Length > w.cfg.MaxReadLength || len(rs.Data) != 0 || !h.flags.Read {
			return nil, false
		}
		return &request{handle: rs.Handle, kind: rs.Kind, offset: rs.Offset, length: rs.Length}, true
	}
	if rs.Length > w.cfg.MaxWriteLength || !h.flags.Write {
		return nil, false
	}
	if queued {
		if len(rs.Data) != rs.Length {
			return nil, false
		}
		return &request{
			handle: rs.Handle,
			kind:   rs.Kind,
			offset: rs.Offset,
			length: rs.Length,
			data:   append([]byte(nil), rs.Data...),
		}, true
	}
	if len(rs.Data) != 0 && len(rs.Data) != rs.Length {
		return nil, false
	}
	return &request{handle: rs.Handle, kind: rs.Kind, offset: rs.Offset, length: rs.Length}, true
}

func completionFromSnapshot(cs completionSnapshot, sessionID string) (Completion, bool) {
	if cs.Session != "" && cs.Session != sessionID {
		return Completion{}, false
	}
	if cs.Kind != CompletionRead && cs.Kind != CompletionWrite {
		return Completion{}, false
	}
	if cs.Offset < 0 || cs.Written < 0 || cs.Written > 0 && cs.Kind != CompletionWrite {
		return Completion{}, false
	}
	if cs.Kind == CompletionRead && cs.Written != 0 {
		return Completion{}, false
	}
	c := Completion{
		Session:   sessionID,
		Handle:    cs.Handle,
		Kind:      cs.Kind,
		Offset:    cs.Offset,
		Data:      append([]byte(nil), cs.Data...),
		Written:   cs.Written,
		Truncated: cs.Truncated,
		Failed:    cs.Failed,
		Reason:    cs.Reason,
	}
	if cs.Error != "" {
		c.Err = errorFromText(cs.Error)
		c.Failed = true
	}
	if c.Failed && c.Err == nil {
		return Completion{}, false
	}
	return c, true
}

func errorFromText(text string) error {
	switch text {
	case ErrInvalidSession.Error():
		return ErrInvalidSession
	case ErrSessionClosed.Error():
		return ErrSessionClosed
	case ErrInvalidHandle.Error():
		return ErrInvalidHandle
	case ErrHandleClosed.Error():
		return ErrHandleClosed
	case ErrAccessDenied.Error():
		return ErrAccessDenied
	case ErrOffsetBeyondEOF.Error():
		return ErrOffsetBeyondEOF
	case ErrWriteConflict.Error():
		return ErrWriteConflict
	case ErrBadSnapshot.Error():
		return ErrBadSnapshot
	default:
		return errors.New(text)
	}
}
