package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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
	Session string
	Handle  string
	Kind    string
	Offset  int64
	Data    []byte
	Written int
}

// SftpHandleWarden keeps the sessions, file handles and request windows.
type SftpHandleWarden struct {
	cfg SessionConfig
}

// NewSftpHandleWarden builds an empty warden with the given limits.
func NewSftpHandleWarden(cfg SessionConfig) *SftpHandleWarden {
	return &SftpHandleWarden{cfg: cfg}
}

// OpenSession establishes one session.
func (w *SftpHandleWarden) OpenSession(sessionID string) (SessionInfo, error) {
	return SessionInfo{}, errNotImplemented
}

// CloseSession breaks the session and fails its unfinished requests.
func (w *SftpHandleWarden) CloseSession(sessionID, reason string) error {
	return errNotImplemented
}

// OpenHandle opens one file handle in the session.
func (w *SftpHandleWarden) OpenHandle(sessionID, path string, flags HandleFlags) (HandleInfo, error) {
	return HandleInfo{}, errNotImplemented
}

// ReadAt reads bytes from one handle at the given offset.
func (w *SftpHandleWarden) ReadAt(sessionID, handle string, offset int64, length int) (ReadResult, error) {
	return ReadResult{}, errNotImplemented
}

// WriteAt writes bytes to one handle at the given offset.
func (w *SftpHandleWarden) WriteAt(sessionID, handle string, offset int64, data []byte) (WriteResult, error) {
	return WriteResult{}, errNotImplemented
}

// CloseHandle closes one file handle.
func (w *SftpHandleWarden) CloseHandle(sessionID, handle string) error {
	return errNotImplemented
}

// Window reports the byte window and queue of one session.
func (w *SftpHandleWarden) Window(sessionID string) (WindowState, error) {
	return WindowState{}, errNotImplemented
}

// AckRequests releases the oldest outstanding requests and drains the queue.
func (w *SftpHandleWarden) AckRequests(sessionID string, count int) (WindowState, error) {
	return WindowState{}, errNotImplemented
}

// PendingRequests reports the queued request count of one session.
func (w *SftpHandleWarden) PendingRequests(sessionID string) int {
	return 0
}

// PollCompletions returns and clears the released request outcomes.
func (w *SftpHandleWarden) PollCompletions(sessionID string) []Completion {
	return nil
}

// HandleInfo returns a snapshot of one handle.
func (w *SftpHandleWarden) HandleInfo(sessionID, handle string) (HandleInfo, bool) {
	return HandleInfo{}, false
}

// Snapshot serialises the sessions, handles and request windows.
func (w *SftpHandleWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the warden state from a snapshot payload.
func (w *SftpHandleWarden) Restore(data []byte) error {
	return errNotImplemented
}
