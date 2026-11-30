package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidResource  = errors.New("invalid resource amount")
	ErrInvalidNamespace = errors.New("invalid namespace")
	ErrNamespaceLimit   = errors.New("namespace limit reached")
	ErrNamespaceUnknown = errors.New("namespace has no quota")
	ErrLeaseLimit       = errors.New("lease limit reached")
	ErrPriorityRange    = errors.New("priority out of range")
	ErrQuotaExceeded    = errors.New("quota exceeded")
	ErrLeaseNotFound    = errors.New("lease not found")
	ErrQuotaTooLow      = errors.New("quota is below the outstanding borrow")
	ErrPoolTooLow       = errors.New("shared pool is below the outstanding borrow")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Defaults applied when the ledger configuration leaves a field unset.
const (
	DefaultMaxNamespaces = 64
	DefaultMaxLeases     = 4096
	DefaultMaxPriority   = 9
)

// Resource is a CPU and memory amount.
type Resource struct {
	CPU    int64 `json:"cpu"`
	Memory int64 `json:"memory"`
}

// Lease is one recorded borrow.
type Lease struct {
	ID        string   `json:"id"`
	Namespace string   `json:"namespace"`
	Amount    Resource `json:"amount"`
	Priority  int      `json:"priority"`
	CreatedAt int64    `json:"createdAt"`
	Active    bool     `json:"active"`
}

// Usage reports the quota, borrowed and available amounts of a namespace.
type Usage struct {
	Namespace string
	Quota     Resource
	Borrowed  Resource
	Available Resource
}

// LedgerConfig carries the hard limits of the ledger.
type LedgerConfig struct {
	Pool          Resource
	MaxNamespaces int
	MaxLeases     int
	MaxPriority   int
}

// QuotaBorrowLedger tracks quota borrows between namespaces and a shared pool.
type QuotaBorrowLedger struct {
	cfg LedgerConfig
}

// NewQuotaBorrowLedger builds an empty ledger with the given limits.
func NewQuotaBorrowLedger(cfg LedgerConfig) *QuotaBorrowLedger {
	return &QuotaBorrowLedger{cfg: cfg}
}

// SetSharedPool replaces the total size of the shared pool.
func (l *QuotaBorrowLedger) SetSharedPool(total Resource) error {
	return errNotImplemented
}

// SharedPool reports the total size of the shared pool.
func (l *QuotaBorrowLedger) SharedPool() Resource {
	return Resource{}
}

// SetQuota sets the quota of one namespace.
func (l *QuotaBorrowLedger) SetQuota(namespace string, quota Resource) error {
	return errNotImplemented
}

// Quota reports the configured quota of one namespace.
func (l *QuotaBorrowLedger) Quota(namespace string) (Resource, bool) {
	return Resource{}, false
}

// Borrow takes a lease from the shared pool and the namespace quota.
func (l *QuotaBorrowLedger) Borrow(namespace string, request Resource, priority int) (Lease, error) {
	return Lease{}, errNotImplemented
}

// Return releases one lease.
func (l *QuotaBorrowLedger) Return(leaseID string) error {
	return errNotImplemented
}

// Available reports the remaining quota of one namespace.
func (l *QuotaBorrowLedger) Available(namespace string) (Resource, error) {
	return Resource{}, errNotImplemented
}

// Reclaim releases active leases up to the given priority.
func (l *QuotaBorrowLedger) Reclaim(priority int) ([]string, error) {
	return nil, errNotImplemented
}

// Lease reports one recorded lease.
func (l *QuotaBorrowLedger) Lease(leaseID string) (Lease, bool) {
	return Lease{}, false
}

// Leases lists the recorded leases in creation order.
func (l *QuotaBorrowLedger) Leases() []Lease {
	return nil
}

// Usage reports quota, borrowed and available amounts of a namespace.
func (l *QuotaBorrowLedger) Usage(namespace string) (Usage, error) {
	return Usage{}, errNotImplemented
}

// Snapshot serialises the pool, quotas, leases and creation order.
func (l *QuotaBorrowLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger state from a snapshot payload.
func (l *QuotaBorrowLedger) Restore(data []byte) error {
	return errNotImplemented
}
