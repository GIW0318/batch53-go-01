package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPool         = errors.New("invalid pool specification")
	ErrPoolExists          = errors.New("pool already exists")
	ErrPoolNotFound        = errors.New("pool not found")
	ErrInvalidCIDR         = errors.New("malformed cidr")
	ErrInvalidPrefix       = errors.New("block prefix outside the pool cidr")
	ErrInvalidFamily       = errors.New("address family not served by the pool")
	ErrNoFreeBlock         = errors.New("no free block in the pool")
	ErrOverlap             = errors.New("block overlaps a reservation or delegation")
	ErrReservationNotFound = errors.New("reservation not found")
	ErrQuarantineLimit     = errors.New("quarantine queue limit reached")
	ErrLimitExceeded       = errors.New("pool block limit reached")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Address families managed by a pool.
const (
	FamilyIPv4 = "ipv4"
	FamilyIPv6 = "ipv6"
)

// Block states inside a pool.
const (
	BlockFree        = "free"
	BlockDelegated   = "delegated"
	BlockReleased    = "released"
	BlockQuarantined = "quarantined"
)

// Delegation record states.
const (
	DelegationActive   = "active"
	DelegationReleased = "released"
)

// AllocatorConfig carries the allocator defaults.
type AllocatorConfig struct {
	QuarantinePeriod time.Duration
	MaxBlocksPerPool int
	MaxQuarantine    int
	MaxReservations  int
}

// PoolSpec describes one dual stack pool and its block granularity.
type PoolSpec struct {
	Name       string
	IPv4CIDR   string
	IPv6CIDR   string
	IPv4Prefix int
	IPv6Prefix int
	MaxBlocks  int
}

// Block is one CIDR block managed by a pool.
type Block struct {
	Pool   string
	CIDR   string
	Family string
	State  string
}

// Delegation is one tenant allocation of one or two blocks.
type Delegation struct {
	ID         string
	Pool       string
	Tenant     string
	IPv4Block  string
	IPv6Block  string
	Blocks     []string
	State      string
	CreatedAt  time.Time
	ReleasedAt time.Time
}

// Reservation keeps one block out of the delegation path.
type Reservation struct {
	ID        string
	Pool      string
	Family    string
	CIDR      string
	CreatedAt time.Time
}

// ReleaseResult reports the blocks moved into quarantine.
type ReleaseResult struct {
	DelegationID     string
	Blocks           []string
	QuarantinedUntil time.Time
	AlreadyReleased  bool
}

// PoolStatus aggregates block counts of one pool.
type PoolStatus struct {
	Name              string
	IPv4CIDR          string
	IPv6CIDR          string
	TotalBlocks       int
	FreeBlocks        int
	DelegatedBlocks   int
	QuarantinedBlocks int
	ReservedBlocks    int
}

// IpamPoolAllocator manages hierarchical CIDR blocks of one or more pools.
type IpamPoolAllocator struct {
	cfg AllocatorConfig
}

// NewIpamPoolAllocator builds an empty allocator.
func NewIpamPoolAllocator(cfg AllocatorConfig) *IpamPoolAllocator {
	return &IpamPoolAllocator{cfg: cfg}
}

// SetNow injects the clock used by quarantine and reservations.
func (a *IpamPoolAllocator) SetNow(now time.Time) {
}

// CreatePool registers a pool and splits its cidrs into blocks.
func (a *IpamPoolAllocator) CreatePool(spec PoolSpec) error {
	return errNotImplemented
}

// Delegate hands one whole block of a family to a tenant.
func (a *IpamPoolAllocator) Delegate(pool, tenant, family string) (Delegation, error) {
	return Delegation{}, errNotImplemented
}

// DelegateDualStack hands one IPv4 and one IPv6 block to a tenant.
func (a *IpamPoolAllocator) DelegateDualStack(pool, tenant string) (Delegation, error) {
	return Delegation{}, errNotImplemented
}

// Release moves the blocks of a delegation into quarantine.
func (a *IpamPoolAllocator) Release(delegationID string) (ReleaseResult, error) {
	return ReleaseResult{}, errNotImplemented
}

// FreeBlocks lists the idle blocks of one family.
func (a *IpamPoolAllocator) FreeBlocks(pool, family string) ([]Block, error) {
	return nil, errNotImplemented
}

// Reserve keeps one block out of the delegation path.
func (a *IpamPoolAllocator) Reserve(pool, family, cidr string) (Reservation, error) {
	return Reservation{}, errNotImplemented
}

// ReleaseReservation drops one block reservation.
func (a *IpamPoolAllocator) ReleaseReservation(pool, id string) error {
	return errNotImplemented
}

// SweepQuarantine returns expired quarantined blocks to the free state.
func (a *IpamPoolAllocator) SweepQuarantine() (int, error) {
	return 0, errNotImplemented
}

// Defragment compacts the free blocks of a pool.
func (a *IpamPoolAllocator) Defragment(pool string) (int, error) {
	return 0, errNotImplemented
}

// Blocks lists every block of one family in the pool.
func (a *IpamPoolAllocator) Blocks(pool, family string) ([]Block, error) {
	return nil, errNotImplemented
}

// PoolStatus reports block counts for one pool.
func (a *IpamPoolAllocator) PoolStatus(pool string) (PoolStatus, error) {
	return PoolStatus{}, errNotImplemented
}

// Snapshot serialises pools, blocks, delegations and reservations.
func (a *IpamPoolAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the allocator state from a snapshot payload.
func (a *IpamPoolAllocator) Restore(data []byte) error {
	return errNotImplemented
}
