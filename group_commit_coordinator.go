package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidWaiter   = errors.New("invalid waiter")
	ErrInvalidSize     = errors.New("invalid request size")
	ErrItemTooLarge    = errors.New("request exceeds item size limit")
	ErrDuplicateWaiter = errors.New("duplicate waiter id")
	ErrWaitQueueFull   = errors.New("waiter capacity exceeded")
	ErrBatchLimit      = errors.New("open batch limit exceeded")
	ErrBatchNotFound   = errors.New("batch not found")
	ErrBatchSealed     = errors.New("batch already sealed")
	ErrNoBatch         = errors.New("no batch to flush")
	ErrOutOfOrder      = errors.New("commit or ack out of order")
	ErrAlreadyDurable  = errors.New("batch already durable")
	ErrAlreadyAcked    = errors.New("batch already acknowledged")
	ErrUnknownWaiter   = errors.New("waiter not found")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Batch lifecycle states.
const (
	BatchOpen    = "open"
	BatchSealed  = "sealed"
	BatchDurable = "durable"
	BatchFailed  = "failed"
)

// Waiter lifecycle states.
const (
	WaiterPending = "pending"
	WaiterDurable = "durable"
	WaiterAcked   = "acked"
	WaiterFailed  = "failed"
)

// Defaults applied when CoordinatorConfig leaves a field unset.
const (
	DefaultMaxBatchItems  = 64
	DefaultMaxBatchBytes  = 1 << 20
	DefaultMaxItemBytes   = 4 << 20
	DefaultMaxWaiters     = 4096
	DefaultMaxOpenBatches = 64
)

// CoordinatorConfig carries the hard capacities of the coordinator.
type CoordinatorConfig struct {
	MaxBatchItems  int
	MaxBatchBytes  int
	MaxItemBytes   int
	MaxWaiters     int
	MaxOpenBatches int
}

// CommitRequest is one write waiting for durable acknowledgement.
type CommitRequest struct {
	ID   string
	Size int
}

// CommitWaiter is the coordinator view of one waiting request.
type CommitWaiter struct {
	ID       string
	Size     int
	Batch    uint64
	Position uint64
	Status   string
}

// BatchInfo describes one commit batch.
type BatchInfo struct {
	ID       uint64
	State    string
	Items    int
	Bytes    int
	Position uint64
}

// CommitResult reports the position assigned to a committed batch.
type CommitResult struct {
	Batch    uint64
	Position uint64
	Acked    []string
}

// CommitStats reports the coordinator counters.
type CommitStats struct {
	Submitted      uint64
	SealedBatches  uint64
	DurableBatches uint64
	FailedBatches  uint64
	AckedWaiters   uint64
	LastPosition   uint64
	PendingWaiters int
	OpenBatches    int
}

// GroupCommitCoordinator batches writes and acknowledges them only after the
// batch became durable, strictly in commit order.
type GroupCommitCoordinator struct {
	cfg CoordinatorConfig
}

// NewGroupCommitCoordinator builds an empty coordinator.
func NewGroupCommitCoordinator(cfg CoordinatorConfig) *GroupCommitCoordinator {
	return &GroupCommitCoordinator{cfg: cfg}
}

// Submit places a request into the current open batch.
func (c *GroupCommitCoordinator) Submit(req CommitRequest) (CommitWaiter, error) {
	return CommitWaiter{}, errNotImplemented
}

// Flush seals the open batch and commits every sealed batch in order.
func (c *GroupCommitCoordinator) Flush() (CommitResult, error) {
	return CommitResult{}, errNotImplemented
}

// Commit makes one sealed batch durable and assigns its position.
func (c *GroupCommitCoordinator) Commit(batchID uint64) (CommitResult, error) {
	return CommitResult{}, errNotImplemented
}

// Fail rolls back a whole batch and notifies every waiter.
func (c *GroupCommitCoordinator) Fail(batchID uint64, reason string) error {
	return errNotImplemented
}

// Ack confirms every durable waiter up to the given position.
func (c *GroupCommitCoordinator) Ack(position uint64) ([]string, error) {
	return nil, errNotImplemented
}

// Cancel removes one waiter that has not entered the durable phase.
func (c *GroupCommitCoordinator) Cancel(id string) error {
	return errNotImplemented
}

// Stats returns a copy of the coordinator counters.
func (c *GroupCommitCoordinator) Stats() CommitStats {
	return CommitStats{}
}

// Batch returns one batch by identifier.
func (c *GroupCommitCoordinator) Batch(batchID uint64) (BatchInfo, bool) {
	return BatchInfo{}, false
}

// Waiter returns one live waiter by identifier.
func (c *GroupCommitCoordinator) Waiter(id string) (CommitWaiter, bool) {
	return CommitWaiter{}, false
}

// Snapshot serialises open batches, waiters and the durable position.
func (c *GroupCommitCoordinator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces coordinator state from a snapshot payload.
func (c *GroupCommitCoordinator) Restore(data []byte) error {
	return errNotImplemented
}
