package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRequest        = errors.New("invalid request")
	ErrRequestExists         = errors.New("request already exists")
	ErrRequestNotFound       = errors.New("request not found")
	ErrTenantQueueFull       = errors.New("tenant queue quota reached")
	ErrQueueFull             = errors.New("dispatcher queue capacity reached")
	ErrTenantLimit           = errors.New("tenant count limit reached")
	ErrUnknownTenant         = errors.New("tenant not registered")
	ErrInvalidWeight         = errors.New("invalid tenant weight")
	ErrInvalidQuota          = errors.New("invalid tenant quota")
	ErrInFlightFull          = errors.New("in-flight request capacity reached")
	ErrInvalidState          = errors.New("request state does not allow the operation")
	ErrBadDispatcherSnapshot = errors.New("malformed dispatcher snapshot")
)

// Request lifecycle states.
const (
	RequestQueued    = "queued"
	RequestLeased    = "leased"
	RequestCompleted = "completed"
	RequestFailed    = "failed"
	RequestExpired   = "expired"
	RequestCancelled = "cancelled"
)

// QueueConfig carries the hard limits of the dispatcher.
type QueueConfig struct {
	MaxPerTenant  int
	MaxTotal      int
	MaxInFlight   int
	MaxTenants    int
	DefaultWeight int
}

// Request is one tenant request waiting for an execution slot.
type Request struct {
	ID       string
	Tenant   string
	Deadline time.Time
}

// Lease is the execution slot handed to a worker.
type Lease struct {
	RequestID string
	Tenant    string
	GrantedAt time.Time
}

// TenantUsage reports the occupancy of one tenant.
type TenantUsage struct {
	Tenant    string
	Weight    int
	Queued    int
	InFlight  int
	Completed int
	Failed    int
	Expired   int
	Cancelled int
}

// DispatcherStats reports the occupancy of the dispatcher.
type DispatcherStats struct {
	Tenants   int
	Queued    int
	InFlight  int
	Completed int
	Expired   int
}

// FairQueueDispatcher schedules tenant requests by weighted share.
type FairQueueDispatcher struct {
	cfg QueueConfig
}

// NewFairQueueDispatcher builds an empty dispatcher.
func NewFairQueueDispatcher(cfg QueueConfig) *FairQueueDispatcher {
	return &FairQueueDispatcher{cfg: cfg}
}

// Enqueue admits a request into the queue of its tenant.
func (d *FairQueueDispatcher) Enqueue(req Request) error {
	return errNotImplemented
}

// Dequeue hands out the next request according to the weighted share.
func (d *FairQueueDispatcher) Dequeue() (Lease, bool, error) {
	return Lease{}, false, errNotImplemented
}

// Complete ends a leased request as completed.
func (d *FairQueueDispatcher) Complete(requestID string) error {
	return errNotImplemented
}

// Fail ends a leased request as failed.
func (d *FairQueueDispatcher) Fail(requestID string) error {
	return errNotImplemented
}

// Cancel drops a request that is still waiting in its tenant queue.
func (d *FairQueueDispatcher) Cancel(requestID string) error {
	return errNotImplemented
}

// SetWeight changes the scheduling weight of an existing tenant.
func (d *FairQueueDispatcher) SetWeight(tenant string, weight int) error {
	return errNotImplemented
}

// SetQuota changes the queue quota of an existing tenant.
func (d *FairQueueDispatcher) SetQuota(tenant string, quota int) error {
	return errNotImplemented
}

// SetDeadline updates the deadline of a waiting or leased request.
func (d *FairQueueDispatcher) SetDeadline(requestID string, deadline time.Time) error {
	return errNotImplemented
}

// Position reports the zero based position of a request inside its tenant queue.
func (d *FairQueueDispatcher) Position(requestID string) (int, bool) {
	return 0, false
}

// Usage reports the occupancy of one tenant.
func (d *FairQueueDispatcher) Usage(tenant string) TenantUsage {
	return TenantUsage{}
}

// Expire ends every request whose deadline has passed at the given instant.
func (d *FairQueueDispatcher) Expire(now time.Time) int {
	return 0
}

// State reports the lifecycle state of one request.
func (d *FairQueueDispatcher) State(requestID string) (string, bool) {
	return "", false
}

// Export serialises the queues for recovery.
func (d *FairQueueDispatcher) Export() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the dispatcher content with a previously exported payload.
func (d *FairQueueDispatcher) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports the occupancy of the dispatcher.
func (d *FairQueueDispatcher) Stats() DispatcherStats {
	return DispatcherStats{}
}
