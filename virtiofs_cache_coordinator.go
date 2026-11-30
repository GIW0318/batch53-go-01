package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig     = errors.New("invalid cache configuration")
	ErrInvalidEntry      = errors.New("invalid cache entry")
	ErrEntryNotFound     = errors.New("cache entry not found")
	ErrCapacityExceeded  = errors.New("cache entry capacity exceeded")
	ErrDirLimit          = errors.New("directory entry limit reached")
	ErrInvalidGeneration = errors.New("invalid inode generation")
	ErrGenerationAhead   = errors.New("generation ahead of local entry")
	ErrQueueFull         = errors.New("invalidation queue full")
	ErrInvalidState      = errors.New("invalid cache entry state")
	ErrLeaseLimit        = errors.New("cache lease limit reached")
	ErrLeaseNotFound     = errors.New("cache lease not found")
	ErrNoEvictable       = errors.New("no evictable cache entry")
	ErrInvalidTarget     = errors.New("invalid eviction target")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Cache entry lifecycle states.
const (
	EntryValid        = "valid"
	EntryStale        = "stale"
	EntryInvalidating = "invalidating"
	EntryInvalid      = "invalid"
)

// Invalidation notification states.
const (
	NoteQueued  = "queued"
	NoteApplied = "applied"
	NoteDropped = "dropped"
)

// CacheConfig bounds the client side cache of one shared filesystem mount.
type CacheConfig struct {
	MaxEntries       int
	MaxPerDir        int
	MaxNotifications int
	MaxLeases        int
}

// CacheEntry is one cached inode with its generation and lease count.
type CacheEntry struct {
	Inode      int
	Parent     int
	Name       string
	Generation int
	State      string
	Leases     int
}

// Lease protects one cache entry from capacity eviction.
type Lease struct {
	ID         string
	Inode      int
	Generation int
}

// Invalidation is one host side notification waiting to be applied.
type Invalidation struct {
	ID         string
	Inode      int
	Generation int
	State      string
}

// InvalidationResult reports how one batch of notifications was applied.
type InvalidationResult struct {
	Inode      int
	Applied    int
	Dropped    int
	Generation int
	State      string
}

// CacheStats reports entry, queue and lease occupancy.
type CacheStats struct {
	Entries int
	Valid   int
	Stale   int
	Invalid int
	Queued  int
	Leases  int
	Dropped int
}

// VirtiofsCacheCoordinator keeps inode cache entries and their generations.
type VirtiofsCacheCoordinator struct {
	cfg CacheConfig
}

// NewVirtiofsCacheCoordinator validates the cache bounds and starts empty.
func NewVirtiofsCacheCoordinator(cfg CacheConfig) (*VirtiofsCacheCoordinator, error) {
	return &VirtiofsCacheCoordinator{cfg: cfg}, nil
}

// CreateEntry returns the live entry of an inode or creates a fresh one.
func (c *VirtiofsCacheCoordinator) CreateEntry(inode, parent int, name string) (CacheEntry, error) {
	return CacheEntry{}, errNotImplemented
}

// Lookup returns an entry only when it is live at the requested generation.
func (c *VirtiofsCacheCoordinator) Lookup(inode, generation int) (CacheEntry, bool) {
	return CacheEntry{}, false
}

// Entry returns the current entry of an inode regardless of its state.
func (c *VirtiofsCacheCoordinator) Entry(inode int) (CacheEntry, bool) {
	return CacheEntry{}, false
}

// AcquireLease takes a read lease on one valid cache entry.
func (c *VirtiofsCacheCoordinator) AcquireLease(inode int) (Lease, error) {
	return Lease{}, errNotImplemented
}

// ReleaseLease drops one previously acquired lease.
func (c *VirtiofsCacheCoordinator) ReleaseLease(leaseID string) error {
	return errNotImplemented
}

// NoteHostChange bumps the generation of an inode after a host side change.
func (c *VirtiofsCacheCoordinator) NoteHostChange(inode int) (int, error) {
	return 0, errNotImplemented
}

// DeliverInvalidation queues one invalidation notification from the host.
func (c *VirtiofsCacheCoordinator) DeliverInvalidation(inode, generation int) (Invalidation, error) {
	return Invalidation{}, errNotImplemented
}

// ApplyInvalidations applies the queued notifications of one inode.
func (c *VirtiofsCacheCoordinator) ApplyInvalidations(inode int) (InvalidationResult, error) {
	return InvalidationResult{}, errNotImplemented
}

// PendingInvalidations lists queued notifications in delivery order.
func (c *VirtiofsCacheCoordinator) PendingInvalidations() []Invalidation {
	return nil
}

// EvictToSize shrinks the cache while protecting leased entries.
func (c *VirtiofsCacheCoordinator) EvictToSize(target int) ([]int, error) {
	return nil, errNotImplemented
}

// Stats reports cache occupancy and dropped notification counters.
func (c *VirtiofsCacheCoordinator) Stats() CacheStats {
	return CacheStats{}
}

// Snapshot serialises entries, generations, leases and queued notifications.
func (c *VirtiofsCacheCoordinator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the cache from a snapshot payload.
func (c *VirtiofsCacheCoordinator) Restore(data []byte) error {
	return errNotImplemented
}
