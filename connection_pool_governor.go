package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	// ErrInvalidTenant is returned when a tenant name is blank.
	ErrInvalidTenant = errors.New("invalid tenant")
	// ErrTenantUnknown is returned when a tenant has no registered quota.
	ErrTenantUnknown = errors.New("tenant quota not registered")
	// ErrInvalidQuota is returned when a tenant quota is not positive.
	ErrInvalidQuota = errors.New("invalid tenant quota")
	// ErrInvalidMaxSize is returned when the pool size limit is not positive.
	ErrInvalidMaxSize = errors.New("invalid pool size")
	// ErrInvalidLimit is returned when a reclaim or retain limit is negative.
	ErrInvalidLimit = errors.New("invalid limit")
	// ErrLeaseNotFound is returned when a lease identifier is unknown.
	ErrLeaseNotFound = errors.New("lease not found")
	// ErrConnectionNotFound is returned when a connection identifier is unknown.
	ErrConnectionNotFound = errors.New("connection not found")
	// ErrTenantQuotaExceeded is returned when a tenant already holds its quota.
	ErrTenantQuotaExceeded = errors.New("tenant lease quota exceeded")
	// ErrPoolExhausted is returned when the pool is at its size limit.
	ErrPoolExhausted = errors.New("pool exhausted")
	// ErrPoolDraining is returned when the pool no longer grants connections.
	ErrPoolDraining = errors.New("pool draining")
	// ErrDrainInProgress is returned when drain is requested twice.
	ErrDrainInProgress = errors.New("drain already in progress")
	// ErrWaitQueueFull is returned when the wait queue already holds its maximum.
	ErrWaitQueueFull = errors.New("wait queue full")
	// ErrBadSnapshot is returned when a snapshot payload cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// PoolConfig carries the hard limits of the pool.
type PoolConfig struct {
	MaxSize           int
	MaxWaiters        int
	MaxLifetimeMillis int64
}

// Connection is one pooled database connection.
type Connection struct {
	ID         int
	Generation uint64
	CreatedAt  time.Time
}

// Lease is one granted connection.
type Lease struct {
	ID         int
	ConnID     int
	Tenant     string
	Generation uint64
}

// Ticket is one queued acquire request.
type Ticket struct {
	ID     int
	Tenant string
}

// Grant is the outcome of returning a connection: an optional waiter got it.
type Grant struct {
	Granted  bool
	TicketID int
	Lease    Lease
}

// Stats reports pool wide counters.
type Stats struct {
	Total      int
	Idle       int
	Leased     int
	Waiting    int
	Generation uint64
	Closed     int
	Reclaimed  int
	Draining   bool
}

// ConnectionPoolGovernor manages connection leases, the wait queue and quotas.
type ConnectionPoolGovernor struct {
	cfg PoolConfig
}

// NewConnectionPoolGovernor builds an empty pool with the given limits.
func NewConnectionPoolGovernor(cfg PoolConfig) *ConnectionPoolGovernor {
	return &ConnectionPoolGovernor{cfg: cfg}
}

// SetNow injects the clock used for connection age and least recent use.
func (p *ConnectionPoolGovernor) SetNow(now time.Time) {
}

// Acquire grants one connection to a tenant when the pool has capacity.
func (p *ConnectionPoolGovernor) Acquire(tenant string) (Lease, error) {
	return Lease{}, errNotImplemented
}

// Reserve queues one acquire request behind the current waiters.
func (p *ConnectionPoolGovernor) Reserve(tenant string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// Release returns a leased connection, validating it and handing the pool on.
func (p *ConnectionPoolGovernor) Release(leaseID int, healthy bool) (Grant, error) {
	return Grant{}, errNotImplemented
}

// Discard closes a leased connection without returning it to idle.
func (p *ConnectionPoolGovernor) Discard(leaseID int) error {
	return errNotImplemented
}

// Validate checks that a pooled connection is still open.
func (p *ConnectionPoolGovernor) Validate(connID int) error {
	return errNotImplemented
}

// SetMaxSize changes the pool size limit and reclaims idle connections as needed.
func (p *ConnectionPoolGovernor) SetMaxSize(n int) error {
	return errNotImplemented
}

// SetTenantQuota registers or changes the concurrent lease quota of a tenant.
func (p *ConnectionPoolGovernor) SetTenantQuota(tenant string, n int) error {
	return errNotImplemented
}

// WaitQueue lists the queued acquire requests in arrival order.
func (p *ConnectionPoolGovernor) WaitQueue() []Ticket {
	return nil
}

// ReclaimIdle closes idle connections until at most limit remain.
func (p *ConnectionPoolGovernor) ReclaimIdle(limit int) (int, error) {
	return 0, errNotImplemented
}

// Drain stops granting connections and closes them as leases return.
func (p *ConnectionPoolGovernor) Drain() error {
	return errNotImplemented
}

// Idle lists idle connections from least to most recently used.
func (p *ConnectionPoolGovernor) Idle() []Connection {
	return nil
}

// Stats reports pool wide counters.
func (p *ConnectionPoolGovernor) Stats() Stats {
	return Stats{}
}

// Snapshot serialises pool configuration, tenant quotas and idle connections.
func (p *ConnectionPoolGovernor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the pool state from a snapshot payload.
func (p *ConnectionPoolGovernor) Restore(data []byte) error {
	return errNotImplemented
}
