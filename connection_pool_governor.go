package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const snapshotVersion = 1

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

type connState struct {
	Connection
}

// ConnectionPoolGovernor manages connection leases, the wait queue and quotas.
type ConnectionPoolGovernor struct {
	mu sync.Mutex

	cfg          PoolConfig
	now          time.Time
	nowSet       bool
	generation   uint64
	tenants      map[string]int
	tenantHeld   map[string]int
	conns        map[int]*connState
	idle         []int
	leases       map[int]Lease
	waiters      []Ticket
	nextConnID   int
	nextLeaseID  int
	nextTicketID int
	closed       int
	reclaimed    int
	draining     bool
}

// NewConnectionPoolGovernor builds an empty pool with the given limits.
func NewConnectionPoolGovernor(cfg PoolConfig) *ConnectionPoolGovernor {
	if cfg.MaxWaiters < 0 {
		cfg.MaxWaiters = 0
	}
	if cfg.MaxLifetimeMillis < 0 {
		cfg.MaxLifetimeMillis = 0
	}
	return &ConnectionPoolGovernor{
		cfg:          cfg,
		generation:   1,
		tenants:      make(map[string]int),
		tenantHeld:   make(map[string]int),
		conns:        make(map[int]*connState),
		leases:       make(map[int]Lease),
		nextConnID:   1,
		nextLeaseID:  1,
		nextTicketID: 1,
	}
}

// SetNow injects the clock used for connection age and least recent use.
func (p *ConnectionPoolGovernor) SetNow(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = now
	p.nowSet = true
}

func (p *ConnectionPoolGovernor) clockLocked() time.Time {
	if p.nowSet {
		return p.now
	}
	return time.Now()
}

func validTenant(tenant string) bool {
	return strings.TrimSpace(tenant) != ""
}

// Acquire grants one connection to a tenant when the pool has capacity.
func (p *ConnectionPoolGovernor) Acquire(tenant string) (Lease, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !validTenant(tenant) {
		return Lease{}, ErrInvalidTenant
	}
	quota, ok := p.tenants[tenant]
	if !ok {
		return Lease{}, ErrTenantUnknown
	}
	if p.draining {
		return Lease{}, ErrPoolDraining
	}
	if p.tenantHeld[tenant] >= quota {
		return Lease{}, ErrTenantQuotaExceeded
	}

	if len(p.idle) != 0 {
		connID := p.idle[0]
		p.idle[0] = 0
		p.idle = p.idle[1:]
		conn := p.conns[connID]
		if conn == nil {
			return Lease{}, ErrConnectionNotFound
		}
		return p.grantLeaseLocked(conn, tenant), nil
	}

	if len(p.conns) >= p.cfg.MaxSize {
		return Lease{}, ErrPoolExhausted
	}

	conn := p.newConnectionLocked()
	return p.grantLeaseLocked(conn, tenant), nil
}

// Reserve queues one acquire request behind the current waiters.
func (p *ConnectionPoolGovernor) Reserve(tenant string) (Ticket, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !validTenant(tenant) {
		return Ticket{}, ErrInvalidTenant
	}
	if _, ok := p.tenants[tenant]; !ok {
		return Ticket{}, ErrTenantUnknown
	}
	if p.draining {
		return Ticket{}, ErrPoolDraining
	}
	if len(p.waiters) >= p.cfg.MaxWaiters {
		return Ticket{}, ErrWaitQueueFull
	}

	ticket := Ticket{ID: p.nextTicketID, Tenant: tenant}
	p.nextTicketID++
	p.waiters = append(p.waiters, ticket)
	return ticket, nil
}

// Release returns a leased connection, validating it and handing the pool on.
func (p *ConnectionPoolGovernor) Release(leaseID int, healthy bool) (Grant, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	lease, ok := p.leases[leaseID]
	if !ok {
		return Grant{}, ErrLeaseNotFound
	}
	delete(p.leases, leaseID)
	if p.tenantHeld[lease.Tenant] > 0 {
		p.tenantHeld[lease.Tenant]--
	}

	conn := p.conns[lease.ConnID]
	if conn == nil {
		return Grant{}, ErrConnectionNotFound
	}

	now := p.clockLocked()
	expired := p.cfg.MaxLifetimeMillis > 0 &&
		now.Sub(conn.CreatedAt) > time.Duration(p.cfg.MaxLifetimeMillis)*time.Millisecond
	overCapacity := len(p.conns) > p.cfg.MaxSize

	if p.draining || !healthy || expired || overCapacity {
		p.closeConnLocked(conn.ID)
		p.finishDrainIfEmptyLocked()
		return Grant{}, nil
	}

	if waiterIndex := p.firstEligibleWaiterLocked(); waiterIndex >= 0 {
		ticket := p.waiters[waiterIndex]
		p.removeWaiterLocked(waiterIndex)
		granted := p.grantLeaseLocked(conn, ticket.Tenant)
		return Grant{Granted: true, TicketID: ticket.ID, Lease: granted}, nil
	}

	p.idle = append(p.idle, conn.ID)
	return Grant{}, nil
}

// Discard closes a leased connection without returning it to idle.
func (p *ConnectionPoolGovernor) Discard(leaseID int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	lease, ok := p.leases[leaseID]
	if !ok {
		return ErrLeaseNotFound
	}
	delete(p.leases, leaseID)
	if p.tenantHeld[lease.Tenant] > 0 {
		p.tenantHeld[lease.Tenant]--
	}
	p.closeConnLocked(lease.ConnID)
	p.finishDrainIfEmptyLocked()
	return nil
}

// Validate checks that a pooled connection is still open.
func (p *ConnectionPoolGovernor) Validate(connID int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.conns[connID]; !ok {
		return ErrConnectionNotFound
	}
	return nil
}

// SetMaxSize changes the pool size limit and reclaims idle connections as needed.
func (p *ConnectionPoolGovernor) SetMaxSize(n int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if n <= 0 {
		return ErrInvalidMaxSize
	}
	p.cfg.MaxSize = n
	p.bumpGenerationLocked()

	for len(p.conns) > p.cfg.MaxSize && len(p.idle) != 0 {
		p.reclaimOldestIdleLocked()
	}
	return nil
}

// SetTenantQuota registers or changes the concurrent lease quota of a tenant.
func (p *ConnectionPoolGovernor) SetTenantQuota(tenant string, n int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !validTenant(tenant) {
		return ErrInvalidTenant
	}
	if n <= 0 {
		return ErrInvalidQuota
	}
	p.tenants[tenant] = n
	if _, ok := p.tenantHeld[tenant]; !ok {
		p.tenantHeld[tenant] = 0
	}
	return nil
}

// WaitQueue lists the queued acquire requests in arrival order.
func (p *ConnectionPoolGovernor) WaitQueue() []Ticket {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.waiters) == 0 {
		return nil
	}
	out := make([]Ticket, len(p.waiters))
	copy(out, p.waiters)
	return out
}

// ReclaimIdle closes idle connections until at most limit remain.
func (p *ConnectionPoolGovernor) ReclaimIdle(limit int) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if limit < 0 {
		return 0, ErrInvalidLimit
	}
	closed := 0
	for len(p.idle) > limit {
		p.reclaimOldestIdleLocked()
		closed++
	}
	return closed, nil
}

// Drain stops granting connections and closes them as leases return.
func (p *ConnectionPoolGovernor) Drain() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.draining {
		return ErrDrainInProgress
	}
	p.draining = true
	// Queued requests can no longer be served by this drain cycle.
	p.waiters = nil
	for len(p.idle) != 0 {
		connID := p.idle[0]
		p.idle[0] = 0
		p.idle = p.idle[1:]
		p.closeConnLocked(connID)
	}
	p.finishDrainIfEmptyLocked()
	return nil
}

// Idle lists idle connections from least to most recently used.
func (p *ConnectionPoolGovernor) Idle() []Connection {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]Connection, 0, len(p.idle))
	for _, id := range p.idle {
		if conn := p.conns[id]; conn != nil {
			out = append(out, conn.Connection)
		}
	}
	return out
}

// Stats reports pool wide counters.
func (p *ConnectionPoolGovernor) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()

	return Stats{
		Total:      len(p.conns),
		Idle:       len(p.idle),
		Leased:     len(p.leases),
		Waiting:    len(p.waiters),
		Generation: p.generation,
		Closed:     p.closed,
		Reclaimed:  p.reclaimed,
		Draining:   p.draining,
	}
}

type snapshotState struct {
	Config       PoolConfig     `json:"config"`
	Generation   uint64         `json:"generation"`
	Tenants      map[string]int `json:"tenants"`
	Connections  []Connection   `json:"connections"`
	Idle         []int          `json:"idle"`
	Leases       []Lease        `json:"leases"`
	Waiters      []Ticket       `json:"waiters"`
	NextConnID   int            `json:"next_conn_id"`
	NextLeaseID  int            `json:"next_lease_id"`
	NextTicketID int            `json:"next_ticket_id"`
	Closed       int            `json:"closed"`
	Reclaimed    int            `json:"reclaimed"`
	Draining     bool           `json:"draining"`
	Now          time.Time      `json:"now"`
	NowSet       bool           `json:"now_set"`
}

type snapshotEnvelope struct {
	Version  int    `json:"version"`
	Checksum string `json:"checksum"`
	snapshotState
}

// Snapshot serialises pool configuration, tenant quotas and idle connections.
func (p *ConnectionPoolGovernor) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := snapshotState{
		Config:       p.cfg,
		Generation:   p.generation,
		Tenants:      make(map[string]int, len(p.tenants)),
		Connections:  make([]Connection, 0, len(p.conns)),
		Idle:         append([]int(nil), p.idle...),
		Leases:       make([]Lease, 0, len(p.leases)),
		Waiters:      append([]Ticket(nil), p.waiters...),
		NextConnID:   p.nextConnID,
		NextLeaseID:  p.nextLeaseID,
		NextTicketID: p.nextTicketID,
		Closed:       p.closed,
		Reclaimed:    p.reclaimed,
		Draining:     p.draining,
		Now:          p.now,
		NowSet:       p.nowSet,
	}
	for tenant, quota := range p.tenants {
		state.Tenants[tenant] = quota
	}
	for _, conn := range p.conns {
		state.Connections = append(state.Connections, conn.Connection)
	}
	for _, lease := range p.leases {
		state.Leases = append(state.Leases, lease)
	}
	sort.Slice(state.Connections, func(i, j int) bool {
		return state.Connections[i].ID < state.Connections[j].ID
	})
	sort.Slice(state.Leases, func(i, j int) bool {
		return state.Leases[i].ID < state.Leases[j].ID
	})

	stateData, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(stateData)
	envelopeData, err := json.Marshal(snapshotEnvelope{
		Version:       snapshotVersion,
		Checksum:      hex.EncodeToString(sum[:]),
		snapshotState: state,
	})
	if err != nil {
		return nil, err
	}
	return envelopeData, nil
}

// Restore replaces the pool state from a snapshot payload.
func (p *ConnectionPoolGovernor) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	stateData, err := json.Marshal(envelope.snapshotState)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(stateData)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	state := envelope.snapshotState
	restored, err := restoreState(state)
	if err != nil {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = restored.cfg
	p.now = restored.now
	p.nowSet = restored.nowSet
	p.generation = restored.generation
	p.tenants = restored.tenants
	p.tenantHeld = restored.tenantHeld
	p.conns = restored.conns
	p.idle = restored.idle
	p.leases = restored.leases
	p.waiters = restored.waiters
	p.nextConnID = restored.nextConnID
	p.nextLeaseID = restored.nextLeaseID
	p.nextTicketID = restored.nextTicketID
	p.closed = restored.closed
	p.reclaimed = restored.reclaimed
	p.draining = restored.draining
	return nil
}

func restoreState(state snapshotState) (*ConnectionPoolGovernor, error) {
	if state.Config.MaxSize <= 0 || state.Config.MaxWaiters < 0 || state.Config.MaxLifetimeMillis < 0 {
		return nil, ErrBadSnapshot
	}
	if state.Closed < 0 || state.Reclaimed < 0 {
		return nil, ErrBadSnapshot
	}

	restored := &ConnectionPoolGovernor{
		cfg:          state.Config,
		now:          state.Now,
		nowSet:       state.NowSet,
		generation:   state.Generation,
		tenants:      make(map[string]int, len(state.Tenants)),
		tenantHeld:   make(map[string]int, len(state.Tenants)),
		conns:        make(map[int]*connState, len(state.Connections)),
		leases:       make(map[int]Lease, len(state.Leases)),
		nextConnID:   state.NextConnID,
		nextLeaseID:  state.NextLeaseID,
		nextTicketID: state.NextTicketID,
		closed:       state.Closed,
		reclaimed:    state.Reclaimed,
		draining:     state.Draining,
	}
	for tenant, quota := range state.Tenants {
		if !validTenant(tenant) || quota <= 0 {
			return nil, ErrBadSnapshot
		}
		restored.tenants[tenant] = quota
		restored.tenantHeld[tenant] = 0
	}
	if restored.nextConnID <= 0 || restored.nextLeaseID <= 0 || restored.nextTicketID <= 0 {
		return nil, ErrBadSnapshot
	}

	maxConnID := 0
	for _, conn := range state.Connections {
		if conn.ID <= 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.conns[conn.ID]; exists {
			return nil, ErrBadSnapshot
		}
		copyConn := conn
		restored.conns[conn.ID] = &connState{Connection: copyConn}
		if conn.ID > maxConnID {
			maxConnID = conn.ID
		}
	}
	if restored.nextConnID <= maxConnID {
		return nil, ErrBadSnapshot
	}

	idleSeen := make(map[int]bool, len(state.Idle))
	for _, id := range state.Idle {
		if id <= 0 || idleSeen[id] {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.conns[id]; !ok {
			return nil, ErrBadSnapshot
		}
		idleSeen[id] = true
		restored.idle = append(restored.idle, id)
	}

	leasedConn := make(map[int]bool, len(state.Leases))
	maxLeaseID := 0
	for _, lease := range state.Leases {
		if lease.ID <= 0 || lease.ConnID <= 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.leases[lease.ID]; exists {
			return nil, ErrBadSnapshot
		}
		conn, ok := restored.conns[lease.ConnID]
		if !ok || idleSeen[lease.ConnID] || leasedConn[lease.ConnID] {
			return nil, ErrBadSnapshot
		}
		if !validTenant(lease.Tenant) {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.tenants[lease.Tenant]; !ok {
			return nil, ErrBadSnapshot
		}
		if lease.Generation != conn.Generation {
			return nil, ErrBadSnapshot
		}
		restored.leases[lease.ID] = lease
		restored.tenantHeld[lease.Tenant]++
		leasedConn[lease.ConnID] = true
		if lease.ID > maxLeaseID {
			maxLeaseID = lease.ID
		}
	}
	if restored.nextLeaseID <= maxLeaseID {
		return nil, ErrBadSnapshot
	}
	if len(restored.idle)+len(restored.leases) != len(restored.conns) {
		return nil, ErrBadSnapshot
	}
	if len(restored.conns) > restored.cfg.MaxSize && len(restored.idle) != 0 {
		return nil, ErrBadSnapshot
	}
	if restored.draining && len(restored.idle) != 0 {
		return nil, ErrBadSnapshot
	}

	ticketSeen := make(map[int]bool, len(state.Waiters))
	maxTicketID := 0
	for _, ticket := range state.Waiters {
		if ticket.ID <= 0 || ticketSeen[ticket.ID] || !validTenant(ticket.Tenant) {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.tenants[ticket.Tenant]; !ok {
			return nil, ErrBadSnapshot
		}
		ticketSeen[ticket.ID] = true
		restored.waiters = append(restored.waiters, ticket)
		if ticket.ID > maxTicketID {
			maxTicketID = ticket.ID
		}
	}
	if len(restored.waiters) > restored.cfg.MaxWaiters {
		return nil, ErrBadSnapshot
	}
	if restored.draining && len(restored.waiters) != 0 {
		return nil, ErrBadSnapshot
	}
	if restored.nextTicketID <= maxTicketID {
		return nil, ErrBadSnapshot
	}
	return restored, nil
}

func (p *ConnectionPoolGovernor) newConnectionLocked() *connState {
	conn := &connState{Connection: Connection{
		ID:         p.nextConnID,
		Generation: p.generation,
		CreatedAt:  p.clockLocked(),
	}}
	p.nextConnID++
	p.conns[conn.ID] = conn
	return conn
}

func (p *ConnectionPoolGovernor) grantLeaseLocked(conn *connState, tenant string) Lease {
	lease := Lease{
		ID:         p.nextLeaseID,
		ConnID:     conn.ID,
		Tenant:     tenant,
		Generation: conn.Generation,
	}
	p.nextLeaseID++
	p.leases[lease.ID] = lease
	p.tenantHeld[tenant]++
	return lease
}

func (p *ConnectionPoolGovernor) firstEligibleWaiterLocked() int {
	for i, ticket := range p.waiters {
		quota, ok := p.tenants[ticket.Tenant]
		if ok && p.tenantHeld[ticket.Tenant] < quota {
			return i
		}
	}
	return -1
}

func (p *ConnectionPoolGovernor) removeWaiterLocked(index int) {
	copy(p.waiters[index:], p.waiters[index+1:])
	p.waiters[len(p.waiters)-1] = Ticket{}
	p.waiters = p.waiters[:len(p.waiters)-1]
}

func (p *ConnectionPoolGovernor) closeConnLocked(connID int) {
	if _, ok := p.conns[connID]; !ok {
		return
	}
	delete(p.conns, connID)
	p.closed++
}

func (p *ConnectionPoolGovernor) reclaimOldestIdleLocked() {
	if len(p.idle) == 0 {
		return
	}
	connID := p.idle[0]
	p.idle[0] = 0
	p.idle = p.idle[1:]
	p.closeConnLocked(connID)
	p.reclaimed++
}

func (p *ConnectionPoolGovernor) bumpGenerationLocked() {
	if p.generation < ^uint64(0) {
		p.generation++
	}
}

func (p *ConnectionPoolGovernor) finishDrainIfEmptyLocked() {
	if p.draining && len(p.conns) == 0 {
		p.draining = false
	}
}
