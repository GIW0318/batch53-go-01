package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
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

	errDelegationNotFound = errors.New("delegation not found")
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

const snapshotVersion = 1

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

type poolBlock struct {
	CIDR            string
	Family          string
	State           string
	Addr            netip.Addr
	DelegationID    string
	QuarantineUntil time.Time
	Reserved        bool
	ReservationID   string
}

type ipamPool struct {
	Name       string
	IPv4CIDR   string
	IPv6CIDR   string
	IPv4Prefix int
	IPv6Prefix int
	Blocks     []*poolBlock
	byCIDR     map[string]*poolBlock
}

type quarantineRecord struct {
	Block        string
	Pool         string
	Family       string
	DelegationID string
	ReleasedAt   time.Time
	Until        time.Time
}

type reservationRecord struct {
	Reservation
	Blocks []string
}

// IpamPoolAllocator manages hierarchical CIDR blocks of one or more pools.
type IpamPoolAllocator struct {
	mu sync.Mutex

	cfg          AllocatorConfig
	now          time.Time
	pools        map[string]*ipamPool
	delegations  map[string]*Delegation
	reservations map[string]*reservationRecord
	quarantine   []*quarantineRecord
	releaseUntil map[string]time.Time
	nextID       uint64
}

// NewIpamPoolAllocator builds an empty allocator.
func NewIpamPoolAllocator(cfg AllocatorConfig) *IpamPoolAllocator {
	return &IpamPoolAllocator{
		cfg:          cfg,
		pools:        make(map[string]*ipamPool),
		delegations:  make(map[string]*Delegation),
		reservations: make(map[string]*reservationRecord),
		releaseUntil: make(map[string]time.Time),
	}
}

// SetNow injects the clock used by quarantine and reservations.
func (a *IpamPoolAllocator) SetNow(now time.Time) {
	a.mu.Lock()
	a.now = now
	a.mu.Unlock()
}

// CreatePool registers a pool and splits its cidrs into blocks.
func (a *IpamPoolAllocator) CreatePool(spec PoolSpec) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Name == "" {
		return ErrInvalidPool
	}
	if _, ok := a.pools[spec.Name]; ok {
		return ErrPoolExists
	}

	spec.IPv4CIDR = strings.TrimSpace(spec.IPv4CIDR)
	spec.IPv6CIDR = strings.TrimSpace(spec.IPv6CIDR)
	if spec.IPv4CIDR == "" && spec.IPv6CIDR == "" {
		return ErrInvalidPool
	}

	type familyPlan struct {
		family    string
		parent    netip.Prefix
		blockBits int
	}
	plans := make([]familyPlan, 0, 2)
	total := new(big.Int)

	addPlan := func(cidr, family string, blockBits int) error {
		if cidr == "" {
			return nil
		}
		parent, err := parseSpecPrefix(cidr, family)
		if err != nil {
			return err
		}
		familyBits := parent.Addr().BitLen()
		if blockBits < parent.Bits() || blockBits > familyBits {
			return ErrInvalidPrefix
		}
		count := new(big.Int).Lsh(big.NewInt(1), uint(blockBits-parent.Bits()))
		total.Add(total, count)
		plans = append(plans, familyPlan{
			family:    family,
			parent:    parent,
			blockBits: blockBits,
		})
		return nil
	}

	if err := addPlan(spec.IPv4CIDR, FamilyIPv4, spec.IPv4Prefix); err != nil {
		return err
	}
	if err := addPlan(spec.IPv6CIDR, FamilyIPv6, spec.IPv6Prefix); err != nil {
		return err
	}

	limit := effectiveBlockLimit(a.cfg, spec)
	if limit > 0 && total.Cmp(big.NewInt(int64(limit))) > 0 {
		return ErrLimitExceeded
	}
	maxInt := big.NewInt(int64(int(^uint(0) >> 1)))
	if total.Cmp(maxInt) > 0 {
		return ErrLimitExceeded
	}

	p := &ipamPool{
		Name:       spec.Name,
		IPv4CIDR:   spec.IPv4CIDR,
		IPv6CIDR:   spec.IPv6CIDR,
		IPv4Prefix: spec.IPv4Prefix,
		IPv6Prefix: spec.IPv6Prefix,
		byCIDR:     make(map[string]*poolBlock),
	}
	for _, plan := range plans {
		cidrs, err := splitPrefix(plan.parent, plan.blockBits)
		if err != nil {
			return err
		}
		for _, cidr := range cidrs {
			prefix, _ := netip.ParsePrefix(cidr)
			b := &poolBlock{
				CIDR:   cidr,
				Family: plan.family,
				State:  BlockFree,
				Addr:   prefix.Addr(),
			}
			p.Blocks = append(p.Blocks, b)
			p.byCIDR[cidr] = b
		}
	}
	if p.IPv4CIDR != "" {
		if prefix, err := parseSpecPrefix(p.IPv4CIDR, FamilyIPv4); err == nil {
			p.IPv4CIDR = prefix.String()
		}
	}
	if p.IPv6CIDR != "" {
		if prefix, err := parseSpecPrefix(p.IPv6CIDR, FamilyIPv6); err == nil {
			p.IPv6CIDR = prefix.String()
		}
	}
	a.pools[p.Name] = p
	return nil
}

// Delegate hands one whole block of a family to a tenant.
func (a *IpamPoolAllocator) Delegate(pool, tenant, family string) (Delegation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return Delegation{}, ErrPoolNotFound
	}
	if !validFamily(family) || !p.hasFamily(family) {
		return Delegation{}, ErrInvalidFamily
	}
	block := p.findFree(family)
	if block == nil {
		return Delegation{}, ErrNoFreeBlock
	}

	now := a.currentTime()
	id := a.newID("delegation")
	block.State = BlockDelegated
	block.DelegationID = id
	d := &Delegation{
		ID:        id,
		Pool:      pool,
		Tenant:    tenant,
		Blocks:    []string{block.CIDR},
		State:     DelegationActive,
		CreatedAt: now,
	}
	if family == FamilyIPv4 {
		d.IPv4Block = block.CIDR
	} else {
		d.IPv6Block = block.CIDR
	}
	a.delegations[id] = d
	return cloneDelegation(d), nil
}

// DelegateDualStack hands one IPv4 and one IPv6 block to a tenant.
func (a *IpamPoolAllocator) DelegateDualStack(pool, tenant string) (Delegation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return Delegation{}, ErrPoolNotFound
	}
	if !p.hasFamily(FamilyIPv4) || !p.hasFamily(FamilyIPv6) {
		return Delegation{}, ErrInvalidFamily
	}
	v4 := p.findFree(FamilyIPv4)
	v6 := p.findFree(FamilyIPv6)
	if v4 == nil || v6 == nil {
		return Delegation{}, ErrNoFreeBlock
	}

	now := a.currentTime()
	id := a.newID("delegation")
	v4.State = BlockDelegated
	v4.DelegationID = id
	v6.State = BlockDelegated
	v6.DelegationID = id
	d := &Delegation{
		ID:        id,
		Pool:      pool,
		Tenant:    tenant,
		IPv4Block: v4.CIDR,
		IPv6Block: v6.CIDR,
		Blocks:    []string{v4.CIDR, v6.CIDR},
		State:     DelegationActive,
		CreatedAt: now,
	}
	a.delegations[id] = d
	return cloneDelegation(d), nil
}

// Release moves the blocks of a delegation into quarantine.
func (a *IpamPoolAllocator) Release(delegationID string) (ReleaseResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	d, ok := a.delegations[delegationID]
	if !ok {
		return ReleaseResult{}, errDelegationNotFound
	}
	if d.State == DelegationReleased {
		until := a.releaseUntil[d.ID]
		if until.IsZero() && !d.ReleasedAt.IsZero() {
			until = d.ReleasedAt.Add(a.cfg.QuarantinePeriod)
		}
		return ReleaseResult{
			DelegationID:     d.ID,
			Blocks:           append([]string(nil), d.Blocks...),
			QuarantinedUntil: until,
			AlreadyReleased:  true,
		}, nil
	}

	p, ok := a.pools[d.Pool]
	if !ok {
		return ReleaseResult{}, ErrPoolNotFound
	}
	if a.cfg.MaxQuarantine > 0 && len(a.quarantine)+len(d.Blocks) > a.cfg.MaxQuarantine {
		return ReleaseResult{}, ErrQuarantineLimit
	}

	now := a.currentTime()
	until := now.Add(a.cfg.QuarantinePeriod)
	for _, cidr := range d.Blocks {
		block := p.byCIDR[cidr]
		if block == nil || block.State != BlockDelegated || block.DelegationID != d.ID {
			return ReleaseResult{}, errDelegationNotFound
		}
	}

	for _, cidr := range d.Blocks {
		block := p.byCIDR[cidr]
		block.State = BlockQuarantined
		block.QuarantineUntil = until
		a.quarantine = append(a.quarantine, &quarantineRecord{
			Block:        block.CIDR,
			Pool:         p.Name,
			Family:       block.Family,
			DelegationID: d.ID,
			ReleasedAt:   now,
			Until:        until,
		})
	}
	d.State = DelegationReleased
	d.ReleasedAt = now
	a.releaseUntil[d.ID] = until
	return ReleaseResult{
		DelegationID:     d.ID,
		Blocks:           append([]string(nil), d.Blocks...),
		QuarantinedUntil: until,
	}, nil
}

// FreeBlocks lists the idle blocks of one family.
func (a *IpamPoolAllocator) FreeBlocks(pool, family string) ([]Block, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return nil, ErrPoolNotFound
	}
	if !validFamily(family) || !p.hasFamily(family) {
		return nil, ErrInvalidFamily
	}
	out := make([]Block, 0)
	for _, b := range p.Blocks {
		if b.Family == family && b.State == BlockFree && !b.Reserved {
			out = append(out, publicBlock(pool, b))
		}
	}
	return out, nil
}

// Reserve keeps one block out of the delegation path.
func (a *IpamPoolAllocator) Reserve(pool, family, cidr string) (Reservation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return Reservation{}, ErrPoolNotFound
	}
	if !validFamily(family) || !p.hasFamily(family) {
		return Reservation{}, ErrInvalidFamily
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil {
		return Reservation{}, ErrInvalidCIDR
	}
	if familyForBits(prefix.Addr().BitLen()) != family {
		return Reservation{}, ErrInvalidFamily
	}
	if prefix != prefix.Masked() {
		return Reservation{}, ErrInvalidCIDR
	}
	parent, err := p.parentPrefix(family)
	if err != nil {
		return Reservation{}, ErrInvalidFamily
	}
	blockBits := p.blockPrefix(family)
	if prefix.Bits() < parent.Bits() || prefix.Bits() > blockBits || !parent.Contains(prefix.Addr()) {
		return Reservation{}, ErrInvalidCIDR
	}

	blocks := p.blocksIn(prefix, family)
	expected := new(big.Int).Lsh(big.NewInt(1), uint(blockBits-prefix.Bits()))
	if expected.Cmp(big.NewInt(int64(len(blocks)))) != 0 {
		return Reservation{}, ErrInvalidCIDR
	}
	for _, b := range blocks {
		if b.State != BlockFree || b.Reserved {
			return Reservation{}, ErrOverlap
		}
	}
	if a.cfg.MaxReservations > 0 && len(a.reservations) >= a.cfg.MaxReservations {
		return Reservation{}, ErrLimitExceeded
	}

	id := a.newID("reservation")
	record := &reservationRecord{
		Reservation: Reservation{
			ID:        id,
			Pool:      pool,
			Family:    family,
			CIDR:      prefix.String(),
			CreatedAt: a.currentTime(),
		},
		Blocks: make([]string, 0, len(blocks)),
	}
	for _, b := range blocks {
		b.Reserved = true
		b.ReservationID = id
		record.Blocks = append(record.Blocks, b.CIDR)
	}
	a.reservations[id] = record
	return record.Reservation, nil
}

// ReleaseReservation drops one block reservation.
func (a *IpamPoolAllocator) ReleaseReservation(pool, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return ErrPoolNotFound
	}
	record, ok := a.reservations[id]
	if !ok || record.Pool != pool {
		return ErrReservationNotFound
	}
	for _, cidr := range record.Blocks {
		block := p.byCIDR[cidr]
		if block != nil && block.ReservationID == id {
			block.Reserved = false
			block.ReservationID = ""
		}
	}
	delete(a.reservations, id)
	return nil
}

// SweepQuarantine returns expired quarantined blocks to the free state.
func (a *IpamPoolAllocator) SweepQuarantine() (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.currentTime()
	kept := make([]*quarantineRecord, 0, len(a.quarantine))
	moved := 0
	for _, q := range a.quarantine {
		if now.Before(q.Until) {
			kept = append(kept, q)
			continue
		}
		if p, ok := a.pools[q.Pool]; ok {
			if block := p.byCIDR[q.Block]; block != nil && block.State == BlockQuarantined {
				block.State = BlockFree
				block.DelegationID = ""
				block.QuarantineUntil = time.Time{}
				moved++
			}
		}
	}
	a.quarantine = kept
	return moved, nil
}

// Defragment compacts the free blocks of a pool.
func (a *IpamPoolAllocator) Defragment(pool string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return 0, ErrPoolNotFound
	}

	moved := 0
	reordered := make([]*poolBlock, 0, len(p.Blocks))
	for _, family := range []string{FamilyIPv4, FamilyIPv6} {
		if !p.hasFamily(family) {
			continue
		}
		occupied := make([]*poolBlock, 0)
		free := make([]*poolBlock, 0)
		for _, b := range p.Blocks {
			if b.Family != family {
				continue
			}
			if b.State == BlockFree && !b.Reserved {
				free = append(free, b)
			} else {
				occupied = append(occupied, b)
			}
		}
		before := make(map[*poolBlock]int, len(free)+len(occupied))
		position := 0
		for _, b := range p.Blocks {
			if b.Family == family {
				before[b] = position
				position++
			}
		}
		familyBlocks := append(free, occupied...)
		for i, b := range familyBlocks {
			if b.State == BlockFree && !b.Reserved && before[b] != i {
				moved++
			}
		}
		reordered = append(reordered, familyBlocks...)
	}
	p.Blocks = reordered
	return moved, nil
}

// Blocks lists every block of one family in the pool.
func (a *IpamPoolAllocator) Blocks(pool, family string) ([]Block, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return nil, ErrPoolNotFound
	}
	if !validFamily(family) || !p.hasFamily(family) {
		return nil, ErrInvalidFamily
	}
	out := make([]Block, 0)
	for _, b := range p.Blocks {
		if b.Family == family {
			out = append(out, publicBlock(pool, b))
		}
	}
	return out, nil
}

// PoolStatus reports block counts for one pool.
func (a *IpamPoolAllocator) PoolStatus(pool string) (PoolStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.pools[pool]
	if !ok {
		return PoolStatus{}, ErrPoolNotFound
	}
	status := PoolStatus{
		Name:        p.Name,
		IPv4CIDR:    p.IPv4CIDR,
		IPv6CIDR:    p.IPv6CIDR,
		TotalBlocks: len(p.Blocks),
	}
	for _, b := range p.Blocks {
		switch b.State {
		case BlockFree:
			if b.Reserved {
				status.ReservedBlocks++
			} else {
				status.FreeBlocks++
			}
		case BlockDelegated:
			status.DelegatedBlocks++
		case BlockQuarantined:
			status.QuarantinedBlocks++
		}
	}
	return status, nil
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type snapshotState struct {
	Config       AllocatorConfig      `json:"config"`
	Pools        []snapshotPool       `json:"pools"`
	Delegations  []Delegation         `json:"delegations"`
	Reservations []Reservation        `json:"reservations"`
	Quarantine   []snapshotQuarantine `json:"quarantine"`
	ReleaseUntil map[string]time.Time `json:"release_until,omitempty"`
	NextID       uint64               `json:"next_id"`
}

type snapshotPool struct {
	Name       string          `json:"name"`
	IPv4CIDR   string          `json:"ipv4_cidr,omitempty"`
	IPv6CIDR   string          `json:"ipv6_cidr,omitempty"`
	IPv4Prefix int             `json:"ipv4_prefix,omitempty"`
	IPv6Prefix int             `json:"ipv6_prefix,omitempty"`
	Blocks     []snapshotBlock `json:"blocks"`
}

type snapshotBlock struct {
	CIDR            string    `json:"cidr"`
	Family          string    `json:"family"`
	State           string    `json:"state"`
	DelegationID    string    `json:"delegation_id,omitempty"`
	QuarantineUntil time.Time `json:"quarantine_until,omitempty"`
	Reserved        bool      `json:"reserved,omitempty"`
	ReservationID   string    `json:"reservation_id,omitempty"`
}

type snapshotQuarantine struct {
	Block        string    `json:"block"`
	Pool         string    `json:"pool"`
	Family       string    `json:"family"`
	DelegationID string    `json:"delegation_id"`
	ReleasedAt   time.Time `json:"released_at"`
	Until        time.Time `json:"until"`
}

// Snapshot serialises pools, blocks, delegations and reservations.
func (a *IpamPoolAllocator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	state := snapshotState{
		Config:       a.cfg,
		ReleaseUntil: make(map[string]time.Time, len(a.releaseUntil)),
		NextID:       a.nextID,
	}
	poolNames := make([]string, 0, len(a.pools))
	for name := range a.pools {
		poolNames = append(poolNames, name)
	}
	sortStrings(poolNames)
	for _, name := range poolNames {
		p := a.pools[name]
		sp := snapshotPool{
			Name:       p.Name,
			IPv4CIDR:   p.IPv4CIDR,
			IPv6CIDR:   p.IPv6CIDR,
			IPv4Prefix: p.IPv4Prefix,
			IPv6Prefix: p.IPv6Prefix,
			Blocks:     make([]snapshotBlock, 0, len(p.Blocks)),
		}
		for _, b := range p.Blocks {
			sp.Blocks = append(sp.Blocks, snapshotBlock{
				CIDR:            b.CIDR,
				Family:          b.Family,
				State:           b.State,
				DelegationID:    b.DelegationID,
				QuarantineUntil: b.QuarantineUntil,
				Reserved:        b.Reserved,
				ReservationID:   b.ReservationID,
			})
		}
		state.Pools = append(state.Pools, sp)
	}
	delegationIDs := make([]string, 0, len(a.delegations))
	for id := range a.delegations {
		delegationIDs = append(delegationIDs, id)
	}
	sortStrings(delegationIDs)
	for _, id := range delegationIDs {
		state.Delegations = append(state.Delegations, cloneDelegation(a.delegations[id]))
	}
	reservationIDs := make([]string, 0, len(a.reservations))
	for id := range a.reservations {
		reservationIDs = append(reservationIDs, id)
	}
	sortStrings(reservationIDs)
	for _, id := range reservationIDs {
		state.Reservations = append(state.Reservations, a.reservations[id].Reservation)
	}
	for _, q := range a.quarantine {
		state.Quarantine = append(state.Quarantine, snapshotQuarantine{
			Block:        q.Block,
			Pool:         q.Pool,
			Family:       q.Family,
			DelegationID: q.DelegationID,
			ReleasedAt:   q.ReleasedAt,
			Until:        q.Until,
		})
	}
	for id, until := range a.releaseUntil {
		state.ReleaseUntil[id] = until
	}

	raw, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    raw,
	}
	return json.Marshal(envelope)
}

// Restore replaces the allocator state from a snapshot payload.
func (a *IpamPoolAllocator) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || envelope.Checksum == "" {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadSnapshot
	}
	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}

	restored, err := restoreState(state)
	if err != nil {
		return ErrBadSnapshot
	}

	a.cfg = restored.cfg
	a.pools = restored.pools
	a.delegations = restored.delegations
	a.reservations = restored.reservations
	a.quarantine = restored.quarantine
	a.releaseUntil = restored.releaseUntil
	a.nextID = restored.nextID
	return nil
}

func restoreState(state snapshotState) (*IpamPoolAllocator, error) {
	if state.Config.MaxBlocksPerPool < 0 || state.Config.MaxQuarantine < 0 || state.Config.MaxReservations < 0 {
		return nil, ErrBadSnapshot
	}
	restored := &IpamPoolAllocator{
		cfg:          state.Config,
		pools:        make(map[string]*ipamPool, len(state.Pools)),
		delegations:  make(map[string]*Delegation, len(state.Delegations)),
		reservations: make(map[string]*reservationRecord, len(state.Reservations)),
		releaseUntil: make(map[string]time.Time),
		nextID:       state.NextID,
	}

	for _, sp := range state.Pools {
		name := strings.TrimSpace(sp.Name)
		if name == "" || name != sp.Name {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.pools[name]; exists {
			return nil, ErrBadSnapshot
		}
		if sp.IPv4CIDR == "" && sp.IPv6CIDR == "" {
			return nil, ErrBadSnapshot
		}
		p := &ipamPool{
			Name:       sp.Name,
			IPv4CIDR:   sp.IPv4CIDR,
			IPv6CIDR:   sp.IPv6CIDR,
			IPv4Prefix: sp.IPv4Prefix,
			IPv6Prefix: sp.IPv6Prefix,
			byCIDR:     make(map[string]*poolBlock, len(sp.Blocks)),
		}
		expected := make(map[string]string)
		for _, entry := range []struct {
			cidr   string
			family string
			prefix int
		}{
			{sp.IPv4CIDR, FamilyIPv4, sp.IPv4Prefix},
			{sp.IPv6CIDR, FamilyIPv6, sp.IPv6Prefix},
		} {
			if entry.cidr == "" {
				continue
			}
			parent, err := parseSpecPrefix(entry.cidr, entry.family)
			if err != nil {
				return nil, ErrBadSnapshot
			}
			if entry.prefix < parent.Bits() || entry.prefix > parent.Addr().BitLen() {
				return nil, ErrBadSnapshot
			}
			cidrs, err := splitPrefix(parent, entry.prefix)
			if err != nil {
				return nil, ErrBadSnapshot
			}
			for _, cidr := range cidrs {
				expected[cidr] = entry.family
			}
		}
		for _, sb := range sp.Blocks {
			if sb.CIDR == "" || !validFamily(sb.Family) {
				return nil, ErrBadSnapshot
			}
			if family, ok := expected[sb.CIDR]; !ok || family != sb.Family {
				return nil, ErrBadSnapshot
			}
			if _, exists := p.byCIDR[sb.CIDR]; exists {
				return nil, ErrBadSnapshot
			}
			if sb.State != BlockFree && sb.State != BlockDelegated && sb.State != BlockQuarantined {
				return nil, ErrBadSnapshot
			}
			prefix, err := netip.ParsePrefix(sb.CIDR)
			if err != nil || prefix != prefix.Masked() {
				return nil, ErrBadSnapshot
			}
			b := &poolBlock{
				CIDR:            sb.CIDR,
				Family:          sb.Family,
				State:           sb.State,
				Addr:            prefix.Addr(),
				DelegationID:    sb.DelegationID,
				QuarantineUntil: sb.QuarantineUntil,
				Reserved:        sb.Reserved,
				ReservationID:   sb.ReservationID,
			}
			if b.State == BlockFree && (b.DelegationID != "" || !b.QuarantineUntil.IsZero()) {
				return nil, ErrBadSnapshot
			}
			if b.State == BlockDelegated && b.DelegationID == "" {
				return nil, ErrBadSnapshot
			}
			if b.State == BlockQuarantined && b.DelegationID == "" {
				return nil, ErrBadSnapshot
			}
			p.Blocks = append(p.Blocks, b)
			p.byCIDR[b.CIDR] = b
		}
		if len(p.Blocks) != len(expected) {
			return nil, ErrBadSnapshot
		}
		for cidr := range expected {
			if _, ok := p.byCIDR[cidr]; !ok {
				return nil, ErrBadSnapshot
			}
		}
		if state.Config.MaxBlocksPerPool > 0 && len(p.Blocks) > state.Config.MaxBlocksPerPool {
			return nil, ErrBadSnapshot
		}
		restored.pools[name] = p
	}

	blockOwners := make(map[string]string)
	for _, d := range state.Delegations {
		if d.ID == "" || d.Pool == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.delegations[d.ID]; exists {
			return nil, ErrBadSnapshot
		}
		p, ok := restored.pools[d.Pool]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if d.State != DelegationActive && d.State != DelegationReleased {
			return nil, ErrBadSnapshot
		}
		if len(d.Blocks) == 0 || len(d.Blocks) > 2 {
			return nil, ErrBadSnapshot
		}
		seen := make(map[string]bool, len(d.Blocks))
		for _, cidr := range d.Blocks {
			if seen[cidr] {
				return nil, ErrBadSnapshot
			}
			seen[cidr] = true
			block := p.byCIDR[cidr]
			if block == nil {
				return nil, ErrBadSnapshot
			}
			if d.State == DelegationActive {
				if block.State != BlockDelegated || block.DelegationID != d.ID {
					return nil, ErrBadSnapshot
				}
				if owner, exists := blockOwners[cidr]; exists && owner != d.ID {
					return nil, ErrBadSnapshot
				}
				blockOwners[cidr] = d.ID
			} else {
				if block.State == BlockDelegated && block.DelegationID == d.ID {
					return nil, ErrBadSnapshot
				}
			}
		}
		if d.IPv4Block != "" {
			block := p.byCIDR[d.IPv4Block]
			if block == nil || block.Family != FamilyIPv4 || !seen[d.IPv4Block] {
				return nil, ErrBadSnapshot
			}
		}
		if d.IPv6Block != "" {
			block := p.byCIDR[d.IPv6Block]
			if block == nil || block.Family != FamilyIPv6 || !seen[d.IPv6Block] {
				return nil, ErrBadSnapshot
			}
		}
		for cidr := range seen {
			block := p.byCIDR[cidr]
			if block.Family == FamilyIPv4 && d.IPv4Block == "" {
				return nil, ErrBadSnapshot
			}
			if block.Family == FamilyIPv6 && d.IPv6Block == "" {
				return nil, ErrBadSnapshot
			}
		}
		if d.State == DelegationReleased && d.ReleasedAt.IsZero() {
			return nil, ErrBadSnapshot
		}
		cloned := cloneDelegation(&d)
		restored.delegations[d.ID] = &cloned
	}

	quarantineBlocks := make(map[string]bool)
	for _, q := range state.Quarantine {
		p, ok := restored.pools[q.Pool]
		if !ok {
			return nil, ErrBadSnapshot
		}
		block := p.byCIDR[q.Block]
		if block == nil || block.State != BlockQuarantined || block.Family != q.Family {
			return nil, ErrBadSnapshot
		}
		delegation, ok := restored.delegations[q.DelegationID]
		if !ok || delegation.State != DelegationReleased {
			return nil, ErrBadSnapshot
		}
		if block.DelegationID != q.DelegationID {
			return nil, ErrBadSnapshot
		}
		if quarantineBlocks[q.Block] {
			return nil, ErrBadSnapshot
		}
		quarantineBlocks[q.Block] = true
		restored.quarantine = append(restored.quarantine, &quarantineRecord{
			Block:        q.Block,
			Pool:         q.Pool,
			Family:       q.Family,
			DelegationID: q.DelegationID,
			ReleasedAt:   q.ReleasedAt,
			Until:        q.Until,
		})
	}
	for _, p := range restored.pools {
		for _, b := range p.Blocks {
			if b.State == BlockQuarantined && !quarantineBlocks[b.CIDR] {
				return nil, ErrBadSnapshot
			}
		}
	}
	if state.Config.MaxQuarantine > 0 && len(restored.quarantine) > state.Config.MaxQuarantine {
		return nil, ErrBadSnapshot
	}

	derivedReserved := make(map[string]string)
	for _, reservation := range state.Reservations {
		if reservation.ID == "" || reservation.Pool == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.reservations[reservation.ID]; exists {
			return nil, ErrBadSnapshot
		}
		p, ok := restored.pools[reservation.Pool]
		if !ok || !validFamily(reservation.Family) || !p.hasFamily(reservation.Family) {
			return nil, ErrBadSnapshot
		}
		prefix, err := netip.ParsePrefix(reservation.CIDR)
		if err != nil || prefix != prefix.Masked() || familyForBits(prefix.Addr().BitLen()) != reservation.Family {
			return nil, ErrBadSnapshot
		}
		parent, err := p.parentPrefix(reservation.Family)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		blockBits := p.blockPrefix(reservation.Family)
		if prefix.Bits() < parent.Bits() || prefix.Bits() > blockBits || !parent.Contains(prefix.Addr()) {
			return nil, ErrBadSnapshot
		}
		blocks := p.blocksIn(prefix, reservation.Family)
		expected := new(big.Int).Lsh(big.NewInt(1), uint(blockBits-prefix.Bits()))
		if expected.Cmp(big.NewInt(int64(len(blocks)))) != 0 {
			return nil, ErrBadSnapshot
		}
		record := &reservationRecord{
			Reservation: reservation,
			Blocks:      make([]string, 0, len(blocks)),
		}
		for _, b := range blocks {
			if b.State != BlockFree || derivedReserved[b.CIDR] != "" {
				return nil, ErrBadSnapshot
			}
			derivedReserved[b.CIDR] = reservation.ID
			record.Blocks = append(record.Blocks, b.CIDR)
		}
		restored.reservations[reservation.ID] = record
	}
	if state.Config.MaxReservations > 0 && len(restored.reservations) > state.Config.MaxReservations {
		return nil, ErrBadSnapshot
	}
	for _, p := range restored.pools {
		for _, b := range p.Blocks {
			derived := derivedReserved[b.CIDR]
			if b.Reserved != (derived != "") || b.ReservationID != derived {
				return nil, ErrBadSnapshot
			}
		}
	}

	for id, until := range state.ReleaseUntil {
		d, ok := restored.delegations[id]
		if !ok || d.State != DelegationReleased {
			return nil, ErrBadSnapshot
		}
		restored.releaseUntil[id] = until
	}
	for id, d := range restored.delegations {
		if d.State != DelegationReleased {
			continue
		}
		if _, ok := restored.releaseUntil[id]; !ok {
			restored.releaseUntil[id] = d.ReleasedAt.Add(restored.cfg.QuarantinePeriod)
		}
	}

	maxSeen := restored.nextID
	for id := range restored.delegations {
		if n, ok := numericIDSuffix(id); ok && n > maxSeen {
			maxSeen = n
		}
	}
	for id := range restored.reservations {
		if n, ok := numericIDSuffix(id); ok && n > maxSeen {
			maxSeen = n
		}
	}
	restored.nextID = maxSeen
	return restored, nil
}

func parseSpecPrefix(cidr, family string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil {
		return netip.Prefix{}, ErrInvalidCIDR
	}
	wantBits := 128
	if family == FamilyIPv4 {
		wantBits = 32
	}
	if prefix.Addr().BitLen() != wantBits {
		return netip.Prefix{}, ErrInvalidCIDR
	}
	return netip.PrefixFrom(prefix.Masked().Addr(), prefix.Bits()), nil
}

func splitPrefix(parent netip.Prefix, blockBits int) ([]string, error) {
	if blockBits < parent.Bits() || blockBits > parent.Addr().BitLen() {
		return nil, ErrInvalidPrefix
	}
	gap := blockBits - parent.Bits()
	countBig := new(big.Int).Lsh(big.NewInt(1), uint(gap))
	maxInt := big.NewInt(int64(int(^uint(0) >> 1)))
	if countBig.Cmp(maxInt) > 0 {
		return nil, ErrLimitExceeded
	}
	count := int(countBig.Int64())
	addr := parent.Masked().Addr()
	raw := addr.AsSlice()
	current := new(big.Int).SetBytes(raw)
	step := new(big.Int).Lsh(big.NewInt(1), uint(parent.Addr().BitLen()-blockBits))
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		value := current.FillBytes(make([]byte, len(raw)))
		next, ok := netip.AddrFromSlice(value)
		if !ok {
			return nil, ErrInvalidCIDR
		}
		out = append(out, netip.PrefixFrom(next, blockBits).String())
		current.Add(current, step)
	}
	return out, nil
}

func effectiveBlockLimit(cfg AllocatorConfig, spec PoolSpec) int {
	limit := 0
	if cfg.MaxBlocksPerPool > 0 {
		limit = cfg.MaxBlocksPerPool
	}
	if spec.MaxBlocks > 0 && (limit == 0 || spec.MaxBlocks < limit) {
		limit = spec.MaxBlocks
	}
	return limit
}

func validFamily(family string) bool {
	return family == FamilyIPv4 || family == FamilyIPv6
}

func familyForBits(bits int) string {
	if bits == 32 {
		return FamilyIPv4
	}
	if bits == 128 {
		return FamilyIPv6
	}
	return ""
}

func (p *ipamPool) hasFamily(family string) bool {
	if family == FamilyIPv4 {
		return p.IPv4CIDR != ""
	}
	if family == FamilyIPv6 {
		return p.IPv6CIDR != ""
	}
	return false
}

func (p *ipamPool) blockPrefix(family string) int {
	if family == FamilyIPv4 {
		return p.IPv4Prefix
	}
	return p.IPv6Prefix
}

func (p *ipamPool) parentPrefix(family string) (netip.Prefix, error) {
	if family == FamilyIPv4 {
		return parseSpecPrefix(p.IPv4CIDR, FamilyIPv4)
	}
	if family == FamilyIPv6 {
		return parseSpecPrefix(p.IPv6CIDR, FamilyIPv6)
	}
	return netip.Prefix{}, ErrInvalidFamily
}

func (p *ipamPool) findFree(family string) *poolBlock {
	for _, b := range p.Blocks {
		if b.Family == family && b.State == BlockFree && !b.Reserved {
			return b
		}
	}
	return nil
}

func (p *ipamPool) blocksIn(prefix netip.Prefix, family string) []*poolBlock {
	blocks := make([]*poolBlock, 0)
	for _, b := range p.Blocks {
		if b.Family == family && prefix.Contains(b.Addr) {
			blocks = append(blocks, b)
		}
	}
	return blocks
}

func (a *IpamPoolAllocator) currentTime() time.Time {
	if a.now.IsZero() {
		return time.Now()
	}
	return a.now
}

func (a *IpamPoolAllocator) newID(prefix string) string {
	a.nextID++
	return prefix + "-" + strconv.FormatUint(a.nextID, 10)
}

func publicBlock(pool string, b *poolBlock) Block {
	return Block{
		Pool:   pool,
		CIDR:   b.CIDR,
		Family: b.Family,
		State:  b.State,
	}
}

func cloneDelegation(d *Delegation) Delegation {
	out := *d
	out.Blocks = append([]string(nil), d.Blocks...)
	return out
}

func numericIDSuffix(id string) (uint64, bool) {
	index := strings.LastIndexByte(id, '-')
	if index < 0 || index == len(id)-1 {
		return 0, false
	}
	n, err := strconv.ParseUint(id[index+1:], 10, 64)
	return n, err == nil
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
