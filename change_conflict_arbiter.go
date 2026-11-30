package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidChange       = errors.New("invalid change request")
	ErrDuplicateChange     = errors.New("duplicate change request")
	ErrUnknownChange       = errors.New("unknown change request")
	ErrResourcesUndeclared = errors.New("resource set must be declared explicitly")
	ErrTooManyResources    = errors.New("change resource limit reached")
	ErrQueueFull           = errors.New("change queue is full")
	ErrClosureDepth        = errors.New("dependency closure depth limit reached")
	ErrDependencyPending   = errors.New("change dependencies are not completed")
	ErrResourceConflict    = errors.New("exclusive resource already reserved")
	ErrInvalidState        = errors.New("change is not in a valid state for this operation")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Change states.
const (
	ChangeQueued    = "queued"
	ChangeActive    = "active"
	ChangeCompleted = "completed"
	ChangeAborted   = "aborted"
	ChangeManual    = "manual"
)

// ArbiterConfig bounds the queues and dependency closures. MaxClosureDepth is
// the longest dependency chain measured in edges.
type ArbiterConfig struct {
	MaxResourcesPerChange int
	MaxQueueLength        int
	MaxClosureDepth       int
	QueueTimeout          time.Duration
}

// Resource is one resource occupied by a change.
type Resource struct {
	ID        string
	Exclusive bool
}

// ChangeSpec is the submission description of a change.
type ChangeSpec struct {
	ID          string
	Owner       string
	Priority    int
	Emergency   bool
	Resources   []Resource
	DependsOn   []string
	SubmittedAt time.Time
}

// Change is one change ticket tracked by the arbiter.
type Change struct {
	ID          string
	Owner       string
	Priority    int
	Emergency   bool
	State       string
	Resources   []Resource
	DependsOn   []string
	SubmittedAt time.Time
	ActivatedAt time.Time
}

// Conflict is one resource conflict against an active change.
type Conflict struct {
	ChangeID   string
	ResourceID string
	HolderID   string
}

// QueueEntry is one queued change in arbitration order.
type QueueEntry struct {
	ChangeID  string
	Priority  int
	Emergency bool
	Since     time.Time
	State     string
}

// ArbiterStats reports the change counters.
type ArbiterStats struct {
	Total     int
	Queued    int
	Active    int
	Completed int
	Aborted   int
	Manual    int
}

// ChangeConflictArbiter arbitrates resource conflicts between change tickets.
type ChangeConflictArbiter struct {
	cfg ArbiterConfig
}

// NewChangeConflictArbiter builds an empty arbiter.
func NewChangeConflictArbiter(cfg ArbiterConfig) *ChangeConflictArbiter {
	return &ChangeConflictArbiter{cfg: cfg}
}

// Submit enqueues a change and computes its dependency closure.
func (a *ChangeConflictArbiter) Submit(spec ChangeSpec) (Change, error) {
	return Change{}, errNotImplemented
}

// Closure lists the transitive dependencies of a change in ascending order.
func (a *ChangeConflictArbiter) Closure(id string) ([]string, error) {
	return nil, errNotImplemented
}

// Conflicts lists the active reservations that block a change.
func (a *ChangeConflictArbiter) Conflicts(id string) ([]Conflict, error) {
	return nil, errNotImplemented
}

// Activate reserves the resources of a queued change.
func (a *ChangeConflictArbiter) Activate(id string, at time.Time) (Change, error) {
	return Change{}, errNotImplemented
}

// Complete releases the reservations of an active change.
func (a *ChangeConflictArbiter) Complete(id string, at time.Time) (Change, error) {
	return Change{}, errNotImplemented
}

// Abort cancels a change and releases all reservations.
func (a *ChangeConflictArbiter) Abort(id, reason string) (Change, error) {
	return Change{}, errNotImplemented
}

// Queue lists the queued changes in arbitration order.
func (a *ChangeConflictArbiter) Queue() []QueueEntry {
	return nil
}

// Expire moves queued changes past their timeout to manual handling.
func (a *ChangeConflictArbiter) Expire(now time.Time) int {
	return 0
}

// StateOf returns one change.
func (a *ChangeConflictArbiter) StateOf(id string) (Change, error) {
	return Change{}, errNotImplemented
}

// Stats returns the arbiter counters.
func (a *ChangeConflictArbiter) Stats() ArbiterStats {
	return ArbiterStats{}
}

// Snapshot serialises reservations, queue order and change states.
func (a *ChangeConflictArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the arbiter state from a snapshot payload.
func (a *ChangeConflictArbiter) Restore(data []byte) error {
	return errNotImplemented
}
