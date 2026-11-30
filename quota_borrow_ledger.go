package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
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

	snapshotVersion = 1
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

type namespaceState struct {
	// borrowMu orders admissions for this namespace without serialising other
	// namespaces. The actual accounting is protected by the ledger mutex.
	borrowMu sync.Mutex
	quota    Resource
	borrowed Resource
}

// QuotaBorrowLedger tracks quota borrows between namespaces and a shared pool.
type QuotaBorrowLedger struct {
	cfg LedgerConfig

	mu           sync.RWMutex
	pool         Resource
	poolUsed     Resource
	namespaces   map[string]*namespaceState
	leases       map[string]Lease
	leaseOrder   []string
	nextSequence int64
}

type ledgerSnapshot struct {
	Version      int                 `json:"version"`
	Pool         Resource            `json:"pool"`
	Namespaces   map[string]Resource `json:"namespaces"`
	Leases       []Lease             `json:"leases"`
	NextSequence int64               `json:"nextSequence"`
}

// NewQuotaBorrowLedger builds an empty ledger with the given limits.
func NewQuotaBorrowLedger(cfg LedgerConfig) *QuotaBorrowLedger {
	if cfg.MaxNamespaces <= 0 {
		cfg.MaxNamespaces = DefaultMaxNamespaces
	}
	if cfg.MaxLeases <= 0 {
		cfg.MaxLeases = DefaultMaxLeases
	}
	if cfg.MaxPriority <= 0 {
		cfg.MaxPriority = DefaultMaxPriority
	}
	if resourceHasNegative(cfg.Pool) {
		cfg.Pool = Resource{}
	}

	return &QuotaBorrowLedger{
		cfg:          cfg,
		pool:         cfg.Pool,
		namespaces:   make(map[string]*namespaceState),
		leases:       make(map[string]Lease),
		leaseOrder:   make([]string, 0),
		nextSequence: 1,
	}
}

// SetSharedPool replaces the total size of the shared pool.
func (l *QuotaBorrowLedger) SetSharedPool(total Resource) error {
	if resourceHasNegative(total) {
		return ErrInvalidResource
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if resourceExceeds(l.poolUsed, total) {
		return ErrPoolTooLow
	}
	l.pool = total
	return nil
}

// SharedPool reports the total size of the shared pool.
func (l *QuotaBorrowLedger) SharedPool() Resource {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.pool
}

// SetQuota sets the quota of one namespace.
func (l *QuotaBorrowLedger) SetQuota(namespace string, quota Resource) error {
	if blankNamespace(namespace) {
		return ErrInvalidNamespace
	}
	if resourceHasNegative(quota) {
		return ErrInvalidResource
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	ns, exists := l.namespaces[namespace]
	if !exists {
		if len(l.namespaces) >= l.cfg.MaxNamespaces {
			return ErrNamespaceLimit
		}
		ns = &namespaceState{}
		l.namespaces[namespace] = ns
	}
	if resourceExceeds(ns.borrowed, quota) {
		return ErrQuotaTooLow
	}
	ns.quota = quota
	return nil
}

// Quota reports the configured quota of one namespace.
func (l *QuotaBorrowLedger) Quota(namespace string) (Resource, bool) {
	if blankNamespace(namespace) {
		return Resource{}, false
	}

	l.mu.RLock()
	defer l.mu.RUnlock()
	ns, exists := l.namespaces[namespace]
	if !exists {
		return Resource{}, false
	}
	return ns.quota, true
}

// Borrow takes a lease from the shared pool and the namespace quota.
func (l *QuotaBorrowLedger) Borrow(namespace string, request Resource, priority int) (Lease, error) {
	if blankNamespace(namespace) {
		return Lease{}, ErrInvalidNamespace
	}
	if resourceHasNegative(request) || (request.CPU == 0 && request.Memory == 0) {
		return Lease{}, ErrInvalidResource
	}
	if priority < 0 || priority > l.cfg.MaxPriority {
		return Lease{}, ErrPriorityRange
	}

	for {
		l.mu.RLock()
		ns, exists := l.namespaces[namespace]
		l.mu.RUnlock()
		if !exists {
			return Lease{}, ErrNamespaceUnknown
		}

		ns.borrowMu.Lock()
		l.mu.Lock()

		// Restore can replace the namespace table while a borrow is waiting for
		// its namespace turn. Never account a request against the stale table.
		current, stillExists := l.namespaces[namespace]
		if !stillExists || current != ns {
			l.mu.Unlock()
			ns.borrowMu.Unlock()
			continue
		}

		if len(l.leases) >= l.cfg.MaxLeases {
			l.mu.Unlock()
			ns.borrowMu.Unlock()
			return Lease{}, ErrLeaseLimit
		}

		namespaceAvailable := resourceSub(ns.quota, ns.borrowed)
		poolAvailable := resourceSub(l.pool, l.poolUsed)
		if resourceExceeds(request, namespaceAvailable) || resourceExceeds(request, poolAvailable) {
			l.mu.Unlock()
			ns.borrowMu.Unlock()
			return Lease{}, ErrQuotaExceeded
		}

		sequence := l.nextSequence
		l.nextSequence++
		ns.borrowed = resourceAdd(ns.borrowed, request)
		l.poolUsed = resourceAdd(l.poolUsed, request)

		lease := Lease{
			ID:        fmt.Sprintf("lease-%d", sequence),
			Namespace: namespace,
			Amount:    request,
			Priority:  priority,
			CreatedAt: sequence,
			Active:    true,
		}
		l.leases[lease.ID] = lease
		l.leaseOrder = append(l.leaseOrder, lease.ID)

		l.mu.Unlock()
		ns.borrowMu.Unlock()
		return lease, nil
	}
}

// Return releases one lease.
func (l *QuotaBorrowLedger) Return(leaseID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	lease, exists := l.leases[leaseID]
	if !exists {
		return ErrLeaseNotFound
	}
	if !lease.Active {
		return nil
	}

	lease.Active = false
	l.leases[leaseID] = lease
	if ns, exists := l.namespaces[lease.Namespace]; exists {
		ns.borrowed = resourceSub(ns.borrowed, lease.Amount)
	}
	l.poolUsed = resourceSub(l.poolUsed, lease.Amount)
	return nil
}

// Available reports the remaining quota of one namespace.
func (l *QuotaBorrowLedger) Available(namespace string) (Resource, error) {
	if blankNamespace(namespace) {
		return Resource{}, ErrInvalidNamespace
	}

	l.mu.RLock()
	defer l.mu.RUnlock()
	ns, exists := l.namespaces[namespace]
	if !exists {
		return Resource{}, ErrNamespaceUnknown
	}
	return resourceMin(resourceSub(ns.quota, ns.borrowed), resourceSub(l.pool, l.poolUsed)), nil
}

// Reclaim releases active leases up to the given priority.
func (l *QuotaBorrowLedger) Reclaim(priority int) ([]string, error) {
	if priority < 0 || priority > l.cfg.MaxPriority {
		return nil, ErrPriorityRange
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	eligible := make([]Lease, 0)
	for _, id := range l.leaseOrder {
		lease := l.leases[id]
		if lease.Active && lease.Priority <= priority {
			eligible = append(eligible, lease)
		}
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].Priority != eligible[j].Priority {
			return eligible[i].Priority < eligible[j].Priority
		}
		return eligible[i].CreatedAt < eligible[j].CreatedAt
	})

	ids := make([]string, 0, len(eligible))
	for _, lease := range eligible {
		lease.Active = false
		l.leases[lease.ID] = lease
		if ns, exists := l.namespaces[lease.Namespace]; exists {
			ns.borrowed = resourceSub(ns.borrowed, lease.Amount)
		}
		l.poolUsed = resourceSub(l.poolUsed, lease.Amount)
		ids = append(ids, lease.ID)
	}
	return ids, nil
}

// Lease reports one recorded lease.
func (l *QuotaBorrowLedger) Lease(leaseID string) (Lease, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	lease, exists := l.leases[leaseID]
	return lease, exists
}

// Leases lists the recorded leases in creation order.
func (l *QuotaBorrowLedger) Leases() []Lease {
	l.mu.RLock()
	defer l.mu.RUnlock()

	leases := make([]Lease, 0, len(l.leaseOrder))
	for _, id := range l.leaseOrder {
		leases = append(leases, l.leases[id])
	}
	return leases
}

// Usage reports quota, borrowed and available amounts of a namespace.
func (l *QuotaBorrowLedger) Usage(namespace string) (Usage, error) {
	if blankNamespace(namespace) {
		return Usage{}, ErrInvalidNamespace
	}

	l.mu.RLock()
	defer l.mu.RUnlock()
	ns, exists := l.namespaces[namespace]
	if !exists {
		return Usage{}, ErrNamespaceUnknown
	}
	return Usage{
		Namespace: namespace,
		Quota:     ns.quota,
		Borrowed:  ns.borrowed,
		Available: resourceMin(resourceSub(ns.quota, ns.borrowed), resourceSub(l.pool, l.poolUsed)),
	}, nil
}

// Snapshot serialises the pool, quotas, leases and creation order.
func (l *QuotaBorrowLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	snapshot := ledgerSnapshot{
		Version:      snapshotVersion,
		Pool:         l.pool,
		Namespaces:   make(map[string]Resource, len(l.namespaces)),
		Leases:       make([]Lease, 0, len(l.leaseOrder)),
		NextSequence: l.nextSequence,
	}
	for namespace, ns := range l.namespaces {
		snapshot.Namespaces[namespace] = ns.quota
	}
	for _, id := range l.leaseOrder {
		snapshot.Leases = append(snapshot.Leases, l.leases[id])
	}
	return json.Marshal(snapshot)
}

// Restore replaces the ledger state from a snapshot payload.
func (l *QuotaBorrowLedger) Restore(data []byte) error {
	var snapshot ledgerSnapshot
	if len(data) == 0 || json.Unmarshal(data, &snapshot) != nil || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if resourceHasNegative(snapshot.Pool) || snapshot.NextSequence <= 0 {
		return ErrBadSnapshot
	}
	if len(snapshot.Namespaces) > l.cfg.MaxNamespaces || len(snapshot.Leases) > l.cfg.MaxLeases {
		return ErrBadSnapshot
	}

	namespaces := make(map[string]*namespaceState, len(snapshot.Namespaces))
	for namespace, quota := range snapshot.Namespaces {
		if blankNamespace(namespace) || resourceHasNegative(quota) {
			return ErrBadSnapshot
		}
		namespaces[namespace] = &namespaceState{quota: quota}
	}

	leases := make(map[string]Lease, len(snapshot.Leases))
	orderedLeases := append([]Lease(nil), snapshot.Leases...)
	sort.SliceStable(orderedLeases, func(i, j int) bool {
		return orderedLeases[i].CreatedAt < orderedLeases[j].CreatedAt
	})

	seenCreatedAt := make(map[int64]struct{}, len(orderedLeases))
	var poolUsed Resource
	for _, lease := range orderedLeases {
		if lease.ID == "" || blankNamespace(lease.Namespace) ||
			resourceHasNegative(lease.Amount) ||
			(lease.Amount.CPU == 0 && lease.Amount.Memory == 0) ||
			lease.Priority < 0 || lease.Priority > l.cfg.MaxPriority ||
			lease.CreatedAt <= 0 || lease.CreatedAt >= snapshot.NextSequence {
			return ErrBadSnapshot
		}
		if _, duplicate := leases[lease.ID]; duplicate {
			return ErrBadSnapshot
		}
		if _, duplicate := seenCreatedAt[lease.CreatedAt]; duplicate {
			return ErrBadSnapshot
		}

		ns, exists := namespaces[lease.Namespace]
		if !exists {
			return ErrBadSnapshot
		}
		if lease.Active {
			var ok bool
			ns.borrowed, ok = resourceAddChecked(ns.borrowed, lease.Amount)
			if !ok {
				return ErrBadSnapshot
			}
			poolUsed, ok = resourceAddChecked(poolUsed, lease.Amount)
			if !ok {
				return ErrBadSnapshot
			}
		}

		leases[lease.ID] = lease
		seenCreatedAt[lease.CreatedAt] = struct{}{}
	}

	for _, ns := range namespaces {
		if resourceExceeds(ns.borrowed, ns.quota) {
			return ErrBadSnapshot
		}
	}
	if resourceExceeds(poolUsed, snapshot.Pool) {
		return ErrBadSnapshot
	}

	order := make([]string, 0, len(orderedLeases))
	for _, lease := range orderedLeases {
		order = append(order, lease.ID)
	}

	l.mu.Lock()
	l.pool = snapshot.Pool
	l.poolUsed = poolUsed
	l.namespaces = namespaces
	l.leases = leases
	l.leaseOrder = order
	l.nextSequence = snapshot.NextSequence
	l.mu.Unlock()
	return nil
}

func blankNamespace(namespace string) bool {
	return strings.TrimSpace(namespace) == ""
}

func resourceHasNegative(r Resource) bool {
	return r.CPU < 0 || r.Memory < 0
}

func resourceExceeds(value, limit Resource) bool {
	return value.CPU > limit.CPU || value.Memory > limit.Memory
}

func resourceAdd(left, right Resource) Resource {
	return Resource{CPU: left.CPU + right.CPU, Memory: left.Memory + right.Memory}
}

func resourceAddChecked(left, right Resource) (Resource, bool) {
	if right.CPU > 0 && left.CPU > int64(^uint64(0)>>1)-right.CPU {
		return Resource{}, false
	}
	if right.Memory > 0 && left.Memory > int64(^uint64(0)>>1)-right.Memory {
		return Resource{}, false
	}
	return resourceAdd(left, right), true
}

func resourceSub(total, used Resource) Resource {
	return Resource{CPU: total.CPU - used.CPU, Memory: total.Memory - used.Memory}
}

func resourceMin(left, right Resource) Resource {
	return Resource{
		CPU:    minInt64(left.CPU, right.CPU),
		Memory: minInt64(left.Memory, right.Memory),
	}
}

func minInt64(left, right int64) int64 {
	if left < right {
		return left
	}
	return right
}
