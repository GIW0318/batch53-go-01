package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConnection    = errors.New("invalid connection id")
	ErrConnectionExists     = errors.New("connection already open")
	ErrConnectionNotFound   = errors.New("connection not found")
	ErrInvalidRequest       = errors.New("invalid request")
	ErrSequenceOutOfOrder   = errors.New("request sequence out of order")
	ErrHeaderTooLarge       = errors.New("request header too large")
	ErrPipelineLimit        = errors.New("in-flight request limit reached")
	ErrRequestNotFound      = errors.New("request not found")
	ErrResponseAlreadyReady = errors.New("response already recorded")
	ErrInvalidResponse      = errors.New("invalid response status")
	ErrBodyOverrun          = errors.New("body read exceeds declared length")
	ErrBodyNotDrained       = errors.New("previous request body not fully read")
	ErrConnectionClosed     = errors.New("connection closed")
	ErrConnectionHalfClosed = errors.New("connection half-closed")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Default limits applied when the corresponding field is left at zero.
const (
	DefaultMaxInFlight    = 16
	DefaultMaxHeaderBytes = 8192
)

// Connection lifecycle phases.
const (
	ConnIdle       = "idle"
	ConnActive     = "active"
	ConnHalfClosed = "half_closed"
	ConnClosed     = "closed"
)

// Request lifecycle phases.
const (
	ReqQueued    = "queued"
	ReqResponded = "responded"
	ReqWritten   = "written"
	ReqDropped   = "dropped"
)

// Limits carries the hard capacity of one guard.
type Limits struct {
	MaxInFlight    int
	MaxHeaderBytes int
}

// RequestSpec describes one pipelined request.
type RequestSpec struct {
	Seq         int
	Method      string
	Path        string
	HeaderBytes int
	BodyBytes   int
}

// RequestInfo is a read-only view of one request.
type RequestInfo struct {
	Seq         int
	Method      string
	Path        string
	State       string
	HeaderBytes int
	BodyBytes   int
	BodyRead    int
}

// ResponseSpec describes one response waiting for its turn.
type ResponseSpec struct {
	Seq    int
	Status int
	Body   string
}

// WriteOutcome reports one drain of the response queue.
type WriteOutcome struct {
	Written   int
	Seqs      []int
	Remaining int
}

// CloseOutcome reports the requests left when a connection closes.
type CloseOutcome struct {
	Dropped  int
	Written  int
	InFlight int
}

// ConnStats reports the counters of one connection.
type ConnStats struct {
	State    string
	Queued   int
	Ready    int
	Written  int
	InFlight int
}

// PipelineStats reports the counters of the whole guard.
type PipelineStats struct {
	Connections int
	Open        int
	HalfClosed  int
	Closed      int
	Requests    int
	Queued      int
	Ready       int
	Written     int
	InFlight    int
}

// PipelineOrderGuard keeps the request order of every HTTP/1.1 connection.
type PipelineOrderGuard struct {
	limits Limits
}

// NewPipelineOrderGuard builds an empty guard with the given limits.
func NewPipelineOrderGuard(limits Limits) *PipelineOrderGuard {
	return &PipelineOrderGuard{limits: limits}
}

// Open registers one idle connection.
func (g *PipelineOrderGuard) Open(conn string) error {
	return errNotImplemented
}

// RegisterRequest appends one request to the pipeline of a connection.
func (g *PipelineOrderGuard) RegisterRequest(conn string, spec RequestSpec) (RequestInfo, error) {
	return RequestInfo{}, errNotImplemented
}

// ReadBody advances the consumed body length of one request.
func (g *PipelineOrderGuard) ReadBody(conn string, seq int, n int) (int, error) {
	return 0, errNotImplemented
}

// ReadyResponse records one response for a queued request.
func (g *PipelineOrderGuard) ReadyResponse(conn string, spec ResponseSpec) (int, error) {
	return 0, errNotImplemented
}

// WriteResponse drains the consecutive ready responses from the queue head.
func (g *PipelineOrderGuard) WriteResponse(conn string) (WriteOutcome, error) {
	return WriteOutcome{}, errNotImplemented
}

// HalfClose stops new requests while keeping the queued requests visible.
func (g *PipelineOrderGuard) HalfClose(conn string) error {
	return errNotImplemented
}

// Close drops the requests that were not written and reports the counts.
func (g *PipelineOrderGuard) Close(conn string) (CloseOutcome, error) {
	return CloseOutcome{}, errNotImplemented
}

// InFlight reports the requests registered but not written.
func (g *PipelineOrderGuard) InFlight(conn string) (int, error) {
	return 0, errNotImplemented
}

// Request returns one request view by sequence number.
func (g *PipelineOrderGuard) Request(conn string, seq int) (RequestInfo, bool) {
	return RequestInfo{}, false
}

// Connection returns the counters of one connection.
func (g *PipelineOrderGuard) Connection(conn string) (ConnStats, bool) {
	return ConnStats{}, false
}

// Stats reports the counters of the whole guard.
func (g *PipelineOrderGuard) Stats() PipelineStats {
	return PipelineStats{}
}

// Snapshot serialises the connections and their request queues.
func (g *PipelineOrderGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the guard state from a snapshot payload.
func (g *PipelineOrderGuard) Restore(data []byte) error {
	return errNotImplemented
}
