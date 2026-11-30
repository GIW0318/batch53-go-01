package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSession   = errors.New("invalid session")
	ErrInvalidLSN       = errors.New("invalid lsn")
	ErrStaleWatermark   = errors.New("session watermark would regress")
	ErrSessionCapacity  = errors.New("session capacity exceeded")
	ErrSessionNotFound  = errors.New("session not found")
	ErrInvalidReplica   = errors.New("invalid replica")
	ErrReplicaCapacity  = errors.New("replica capacity exceeded")
	ErrReplicaRegressed = errors.New("replica watermark regressed")
	ErrInvalidPrimary   = errors.New("invalid primary")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Route values reported by RouteRead.
const (
	RoutePrimary = "primary"
	RouteReplica = "replica"
	RouteWait    = "wait"
)

// Reasons attached to a routing decision.
const (
	ReasonNoWatermark    = "no_watermark"
	ReasonReplicaReady   = "replica_ready"
	ReasonReplicaLagging = "replica_lagging"
	ReasonNoReplica      = "no_replica"
	ReasonWaitQueueFull  = "wait_queue_full"
)

// Defaults applied when RouterConfig leaves a field unset.
const (
	DefaultSessionCapacity = 1024
	DefaultReplicaCapacity = 16
	DefaultWaitCapacity    = 256
)

// RouterConfig carries the hard capacities of the router.
type RouterConfig struct {
	SessionCapacity int
	ReplicaCapacity int
	WaitCapacity    int
}

// RouteDecision is the outcome of one read routing attempt.
type RouteDecision struct {
	Route     string
	Session   string
	Replica   string
	Watermark uint64
	Reason    string
}

// SessionInfo describes the watermark state of one session.
type SessionInfo struct {
	Session      string
	Watermark    uint64
	HasWatermark bool
	PendingWait  int
	ReplicaReads int
	PrimaryReads int
}

// ReplicaInfo describes one registered replica.
type ReplicaInfo struct {
	Name    string
	LSN     uint64
	Healthy bool
	Stale   bool
}

// RouterStats reports the routing counters of the router.
type RouterStats struct {
	Writes        uint64
	Reads         uint64
	ReplicaReads  uint64
	PrimaryReads  uint64
	Waits         uint64
	WaitsReleased uint64
	WaitsFallback uint64
	WaitsRejected uint64
	Failovers     uint64
}

// ReadAfterWriteRouter routes session reads to a replica that has already
// applied the session write watermark, or falls back to the primary.
type ReadAfterWriteRouter struct {
	cfg RouterConfig
}

// NewReadAfterWriteRouter builds an empty router with the given capacities.
func NewReadAfterWriteRouter(cfg RouterConfig) *ReadAfterWriteRouter {
	return &ReadAfterWriteRouter{cfg: cfg}
}

// RecordWrite stores the committed log position of a successful write.
func (r *ReadAfterWriteRouter) RecordWrite(session string, lsn uint64) error {
	return errNotImplemented
}

// RouteRead decides where a session read may be served.
func (r *ReadAfterWriteRouter) RouteRead(session string) (RouteDecision, error) {
	return RouteDecision{}, errNotImplemented
}

// ReportReplica publishes the applied position and health of a replica.
func (r *ReadAfterWriteRouter) ReportReplica(name string, lsn uint64, healthy bool) error {
	return errNotImplemented
}

// SessionState returns the watermark state of one session.
func (r *ReadAfterWriteRouter) SessionState(session string) (SessionInfo, error) {
	return SessionInfo{}, errNotImplemented
}

// Replicas lists the registered replicas ordered by name.
func (r *ReadAfterWriteRouter) Replicas() []ReplicaInfo {
	return nil
}

// Failover moves routing to a new primary and invalidates old watermarks.
func (r *ReadAfterWriteRouter) Failover(primary string) error {
	return errNotImplemented
}

// Stats returns a copy of the routing counters.
func (r *ReadAfterWriteRouter) Stats() RouterStats {
	return RouterStats{}
}

// Snapshot serialises session watermarks and replica registrations.
func (r *ReadAfterWriteRouter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces routing state from a snapshot payload.
func (r *ReadAfterWriteRouter) Restore(data []byte) error {
	return errNotImplemented
}
