package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const dispatcherSnapshotVersion = "fair-queue-v1"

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

type tenantState struct {
	name          string
	weight        int
	quota         int
	order         uint64
	currentWeight int64
	queue         []*requestState
	inFlight      int
	completed     int
	failed        int
	expired       int
	cancelled     int
}

type requestState struct {
	id       string
	tenant   string
	deadline time.Time
	state    string
	sequence uint64
	leasedAt time.Time
}

// FairQueueDispatcher schedules tenant requests by weighted share.
type FairQueueDispatcher struct {
	mu sync.Mutex

	cfg QueueConfig

	tenants  map[string]*tenantState
	requests map[string]*requestState

	totalQueued    int
	totalInFlight  int
	totalCompleted int
	totalExpired   int

	nextTenantOrder  uint64
	nextRequestOrder uint64
}

type dispatcherSnapshot struct {
	Version  string            `json:"version"`
	Tenants  []tenantSnapshot  `json:"tenants"`
	Requests []requestSnapshot `json:"requests"`
}

type tenantSnapshot struct {
	Tenant        string   `json:"tenant"`
	Weight        int      `json:"weight"`
	Quota         int      `json:"quota"`
	Order         uint64   `json:"order"`
	CurrentWeight int64    `json:"current_weight"`
	Queue         []string `json:"queue"`
}

type requestSnapshot struct {
	ID       string    `json:"id"`
	Tenant   string    `json:"tenant"`
	Deadline time.Time `json:"deadline"`
	State    string    `json:"state"`
	Sequence uint64    `json:"sequence"`
	LeasedAt time.Time `json:"leased_at,omitempty"`
}

// NewFairQueueDispatcher builds an empty dispatcher.
func NewFairQueueDispatcher(cfg QueueConfig) *FairQueueDispatcher {
	if cfg.DefaultWeight <= 0 {
		cfg.DefaultWeight = 1
	}
	if cfg.MaxPerTenant < 0 {
		cfg.MaxPerTenant = 0
	}
	if cfg.MaxTotal < 0 {
		cfg.MaxTotal = 0
	}
	if cfg.MaxInFlight < 0 {
		cfg.MaxInFlight = 0
	}
	if cfg.MaxTenants < 0 {
		cfg.MaxTenants = 0
	}

	return &FairQueueDispatcher{
		cfg:      cfg,
		tenants:  make(map[string]*tenantState),
		requests: make(map[string]*requestState),
	}
}

// Enqueue admits a request into the queue of its tenant.
func (d *FairQueueDispatcher) Enqueue(req Request) error {
	if strings.TrimSpace(req.ID) == "" || strings.TrimSpace(req.Tenant) == "" {
		return ErrInvalidRequest
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, exists := d.requests[req.ID]; exists {
		return ErrRequestExists
	}

	tenant := d.tenants[req.Tenant]
	if tenant == nil {
		if d.cfg.MaxPerTenant <= 0 {
			return ErrTenantQueueFull
		}
	} else if len(tenant.queue) >= d.effectiveQuota(tenant) {
		return ErrTenantQueueFull
	}

	if d.totalQueued >= d.cfg.MaxTotal {
		return ErrQueueFull
	}
	if tenant == nil && len(d.tenants) >= d.cfg.MaxTenants {
		return ErrTenantLimit
	}

	if tenant == nil {
		d.nextTenantOrder++
		tenant = &tenantState{
			name:   req.Tenant,
			weight: d.cfg.DefaultWeight,
			quota:  d.cfg.MaxPerTenant,
			order:  d.nextTenantOrder,
		}
		d.tenants[req.Tenant] = tenant
	}

	d.nextRequestOrder++
	request := &requestState{
		id:       req.ID,
		tenant:   req.Tenant,
		deadline: req.Deadline,
		state:    RequestQueued,
		sequence: d.nextRequestOrder,
	}
	tenant.queue = append(tenant.queue, request)
	d.requests[req.ID] = request
	d.totalQueued++
	return nil
}

// Dequeue hands out the next request according to the weighted share.
func (d *FairQueueDispatcher) Dequeue() (Lease, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.totalQueued == 0 {
		return Lease{}, false, nil
	}
	if d.totalInFlight >= d.cfg.MaxInFlight {
		return Lease{}, false, ErrInFlightFull
	}

	// Smooth weighted round-robin gives each active tenant its configured
	// share over time while keeping a bounded per-tenant current weight.
	var selected *tenantState
	var totalWeight int64
	for _, tenant := range d.tenants {
		if len(tenant.queue) == 0 {
			continue
		}
		tenant.currentWeight += int64(tenant.weight)
		totalWeight += int64(tenant.weight)
		if selected == nil ||
			tenant.currentWeight > selected.currentWeight ||
			(tenant.currentWeight == selected.currentWeight &&
				(tenant.order < selected.order ||
					(tenant.order == selected.order && tenant.name < selected.name))) {
			selected = tenant
		}
	}
	if selected == nil {
		return Lease{}, false, nil
	}

	selected.currentWeight -= totalWeight
	request := selected.queue[0]
	selected.queue[0] = nil
	selected.queue = selected.queue[1:]
	d.totalQueued--
	if len(selected.queue) == 0 {
		selected.currentWeight = 0
	}

	request.state = RequestLeased
	request.leasedAt = time.Now()
	selected.inFlight++
	d.totalInFlight++

	return Lease{
		RequestID: request.id,
		Tenant:    request.tenant,
		GrantedAt: request.leasedAt,
	}, true, nil
}

// Complete ends a leased request as completed.
func (d *FairQueueDispatcher) Complete(requestID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.finishLease(requestID, RequestCompleted)
}

// Fail ends a leased request as failed.
func (d *FairQueueDispatcher) Fail(requestID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.finishLease(requestID, RequestFailed)
}

// Cancel drops a request that is still waiting in its tenant queue.
func (d *FairQueueDispatcher) Cancel(requestID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	request, ok := d.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if request.state != RequestQueued {
		return ErrInvalidState
	}
	if !d.removeQueued(request) {
		return ErrInvalidState
	}
	request.state = RequestCancelled
	d.tenants[request.tenant].cancelled++
	return nil
}

// SetWeight changes the scheduling weight of an existing tenant.
func (d *FairQueueDispatcher) SetWeight(tenant string, weight int) error {
	if weight <= 0 {
		return ErrInvalidWeight
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	state, ok := d.tenants[tenant]
	if !ok {
		return ErrUnknownTenant
	}
	state.weight = weight
	return nil
}

// SetQuota changes the queue quota of an existing tenant.
func (d *FairQueueDispatcher) SetQuota(tenant string, quota int) error {
	if quota < 0 {
		return ErrInvalidQuota
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	state, ok := d.tenants[tenant]
	if !ok {
		return ErrUnknownTenant
	}
	state.quota = quota
	return nil
}

// SetDeadline updates the deadline of a waiting or leased request.
func (d *FairQueueDispatcher) SetDeadline(requestID string, deadline time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	request, ok := d.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if request.state != RequestQueued && request.state != RequestLeased {
		return ErrInvalidState
	}
	request.deadline = deadline
	return nil
}

// Position reports the zero based position of a request inside its tenant queue.
func (d *FairQueueDispatcher) Position(requestID string) (int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	request, ok := d.requests[requestID]
	if !ok || request.state != RequestQueued {
		return 0, false
	}
	tenant := d.tenants[request.tenant]
	if tenant == nil {
		return 0, false
	}
	for i, queued := range tenant.queue {
		if queued == request {
			return i, true
		}
	}
	return 0, false
}

// Usage reports the occupancy of one tenant.
func (d *FairQueueDispatcher) Usage(tenant string) TenantUsage {
	d.mu.Lock()
	defer d.mu.Unlock()

	state, ok := d.tenants[tenant]
	if !ok {
		return TenantUsage{}
	}
	return TenantUsage{
		Tenant:    state.name,
		Weight:    state.weight,
		Queued:    len(state.queue),
		InFlight:  state.inFlight,
		Completed: state.completed,
		Failed:    state.failed,
		Expired:   state.expired,
		Cancelled: state.cancelled,
	}
}

// Expire ends every request whose deadline has passed at the given instant.
func (d *FairQueueDispatcher) Expire(now time.Time) int {
	d.mu.Lock()
	defer d.mu.Unlock()

	expired := 0
	for _, request := range d.requests {
		if request.deadline.IsZero() || now.Before(request.deadline) {
			continue
		}
		if d.expireRequest(request) {
			expired++
		}
	}
	return expired
}

// State reports the lifecycle state of one request.
func (d *FairQueueDispatcher) State(requestID string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	request, ok := d.requests[requestID]
	if !ok {
		return "", false
	}
	return request.state, true
}

// Export serialises the queues for recovery.
func (d *FairQueueDispatcher) Export() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	snapshot := dispatcherSnapshot{
		Version:  dispatcherSnapshotVersion,
		Tenants:  make([]tenantSnapshot, 0, len(d.tenants)),
		Requests: make([]requestSnapshot, 0, len(d.requests)),
	}

	for _, tenant := range d.tenants {
		queue := make([]string, 0, len(tenant.queue))
		for _, request := range tenant.queue {
			queue = append(queue, request.id)
		}
		snapshot.Tenants = append(snapshot.Tenants, tenantSnapshot{
			Tenant:        tenant.name,
			Weight:        tenant.weight,
			Quota:         tenant.quota,
			Order:         tenant.order,
			CurrentWeight: tenant.currentWeight,
			Queue:         queue,
		})
	}
	for _, request := range d.requests {
		snapshot.Requests = append(snapshot.Requests, requestSnapshot{
			ID:       request.id,
			Tenant:   request.tenant,
			Deadline: request.deadline,
			State:    request.state,
			Sequence: request.sequence,
			LeasedAt: request.leasedAt,
		})
	}

	sort.Slice(snapshot.Tenants, func(i, j int) bool {
		return snapshot.Tenants[i].Tenant < snapshot.Tenants[j].Tenant
	})
	sort.Slice(snapshot.Requests, func(i, j int) bool {
		return snapshot.Requests[i].ID < snapshot.Requests[j].ID
	})

	return json.Marshal(snapshot)
}

// Restore replaces the dispatcher content with a previously exported payload.
func (d *FairQueueDispatcher) Restore(data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	var snapshot dispatcherSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil ||
		snapshot.Version != dispatcherSnapshotVersion {
		return ErrBadDispatcherSnapshot
	}

	restoredTenants := make(map[string]*tenantState, len(snapshot.Tenants))
	restoredRequests := make(map[string]*requestState, len(snapshot.Requests))
	var nextTenantOrder uint64
	var nextRequestOrder uint64

	for i, savedTenant := range snapshot.Tenants {
		if strings.TrimSpace(savedTenant.Tenant) == "" ||
			savedTenant.Weight <= 0 ||
			savedTenant.Quota < 0 {
			return ErrBadDispatcherSnapshot
		}
		if _, exists := restoredTenants[savedTenant.Tenant]; exists {
			return ErrBadDispatcherSnapshot
		}
		order := savedTenant.Order
		if order == 0 {
			order = uint64(i + 1)
		}
		if order > nextTenantOrder {
			nextTenantOrder = order
		}
		restoredTenants[savedTenant.Tenant] = &tenantState{
			name:          savedTenant.Tenant,
			weight:        savedTenant.Weight,
			quota:         savedTenant.Quota,
			order:         order,
			currentWeight: savedTenant.CurrentWeight,
		}
	}

	for _, savedRequest := range snapshot.Requests {
		if strings.TrimSpace(savedRequest.ID) == "" ||
			strings.TrimSpace(savedRequest.Tenant) == "" ||
			!validRequestState(savedRequest.State) {
			return ErrBadDispatcherSnapshot
		}
		if _, exists := restoredRequests[savedRequest.ID]; exists {
			return ErrBadDispatcherSnapshot
		}
		if _, exists := restoredTenants[savedRequest.Tenant]; !exists {
			return ErrBadDispatcherSnapshot
		}

		if savedRequest.Sequence > nextRequestOrder {
			nextRequestOrder = savedRequest.Sequence
		}
		restoredRequests[savedRequest.ID] = &requestState{
			id:       savedRequest.ID,
			tenant:   savedRequest.Tenant,
			deadline: savedRequest.Deadline,
			state:    savedRequest.State,
			sequence: savedRequest.Sequence,
			leasedAt: savedRequest.LeasedAt,
		}
	}

	queuedSeen := make(map[string]bool)
	for _, savedTenant := range snapshot.Tenants {
		tenant := restoredTenants[savedTenant.Tenant]
		seen := make(map[string]bool, len(savedTenant.Queue))
		for _, requestID := range savedTenant.Queue {
			if seen[requestID] || queuedSeen[requestID] {
				return ErrBadDispatcherSnapshot
			}
			request, exists := restoredRequests[requestID]
			if !exists || request.tenant != tenant.name || request.state != RequestQueued {
				return ErrBadDispatcherSnapshot
			}
			seen[requestID] = true
			queuedSeen[requestID] = true
			tenant.queue = append(tenant.queue, request)
		}
	}
	for _, request := range restoredRequests {
		if request.state == RequestQueued && !queuedSeen[request.id] {
			return ErrBadDispatcherSnapshot
		}
	}

	// A snapshot can outlive its deadlines. Do not resurrect such requests into
	// either the waiting queue or an occupied execution slot.
	now := time.Now()
	for _, tenant := range restoredTenants {
		filtered := tenant.queue[:0]
		for _, request := range tenant.queue {
			if deadlinePassed(request.deadline, now) {
				request.state = RequestExpired
				continue
			}
			filtered = append(filtered, request)
		}
		for i := len(filtered); i < len(tenant.queue); i++ {
			tenant.queue[i] = nil
		}
		tenant.queue = filtered
	}
	for _, request := range restoredRequests {
		if request.state == RequestLeased && deadlinePassed(request.deadline, now) {
			request.state = RequestExpired
		}
	}

	restoredCounts := make(map[string]*tenantState, len(restoredTenants))
	for name, tenant := range restoredTenants {
		tenant.inFlight = 0
		tenant.completed = 0
		tenant.failed = 0
		tenant.expired = 0
		tenant.cancelled = 0
		if len(tenant.queue) == 0 {
			tenant.currentWeight = 0
		}
		restoredCounts[name] = tenant
	}

	totalQueued := 0
	totalInFlight := 0
	totalCompleted := 0
	totalExpired := 0
	for _, request := range restoredRequests {
		tenant := restoredCounts[request.tenant]
		switch request.state {
		case RequestQueued:
			totalQueued++
		case RequestLeased:
			tenant.inFlight++
			totalInFlight++
		case RequestCompleted:
			tenant.completed++
			totalCompleted++
		case RequestFailed:
			tenant.failed++
		case RequestExpired:
			tenant.expired++
			totalExpired++
		case RequestCancelled:
			tenant.cancelled++
		}
	}

	if len(restoredTenants) > d.cfg.MaxTenants ||
		totalQueued > d.cfg.MaxTotal ||
		totalInFlight > d.cfg.MaxInFlight {
		return ErrBadDispatcherSnapshot
	}
	for _, tenant := range restoredTenants {
		if len(tenant.queue) > d.cfg.MaxPerTenant {
			return ErrBadDispatcherSnapshot
		}
	}

	d.tenants = restoredTenants
	d.requests = restoredRequests
	d.totalQueued = totalQueued
	d.totalInFlight = totalInFlight
	d.totalCompleted = totalCompleted
	d.totalExpired = totalExpired
	d.nextTenantOrder = nextTenantOrder
	d.nextRequestOrder = nextRequestOrder
	return nil
}

// Stats reports the occupancy of the dispatcher.
func (d *FairQueueDispatcher) Stats() DispatcherStats {
	d.mu.Lock()
	defer d.mu.Unlock()

	return DispatcherStats{
		Tenants:   len(d.tenants),
		Queued:    d.totalQueued,
		InFlight:  d.totalInFlight,
		Completed: d.totalCompleted,
		Expired:   d.totalExpired,
	}
}

func (d *FairQueueDispatcher) effectiveQuota(tenant *tenantState) int {
	quota := tenant.quota
	if quota > d.cfg.MaxPerTenant {
		quota = d.cfg.MaxPerTenant
	}
	if quota < 0 {
		return 0
	}
	return quota
}

func (d *FairQueueDispatcher) finishLease(requestID, state string) error {
	request, ok := d.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if request.state != RequestLeased {
		return ErrInvalidState
	}

	tenant := d.tenants[request.tenant]
	if tenant == nil {
		return ErrInvalidState
	}
	request.state = state
	tenant.inFlight--
	d.totalInFlight--
	if state == RequestCompleted {
		tenant.completed++
		d.totalCompleted++
	} else {
		tenant.failed++
	}
	return nil
}

func (d *FairQueueDispatcher) removeQueued(request *requestState) bool {
	tenant := d.tenants[request.tenant]
	if tenant == nil {
		return false
	}
	for i, queued := range tenant.queue {
		if queued != request {
			continue
		}
		copy(tenant.queue[i:], tenant.queue[i+1:])
		tenant.queue[len(tenant.queue)-1] = nil
		tenant.queue = tenant.queue[:len(tenant.queue)-1]
		d.totalQueued--
		if len(tenant.queue) == 0 {
			tenant.currentWeight = 0
		}
		return true
	}
	return false
}

func (d *FairQueueDispatcher) expireRequest(request *requestState) bool {
	switch request.state {
	case RequestQueued:
		if !d.removeQueued(request) {
			return false
		}
	case RequestLeased:
		tenant := d.tenants[request.tenant]
		if tenant == nil {
			return false
		}
		tenant.inFlight--
		d.totalInFlight--
	default:
		return false
	}

	request.state = RequestExpired
	d.tenants[request.tenant].expired++
	d.totalExpired++
	return true
}

func validRequestState(state string) bool {
	switch state {
	case RequestQueued, RequestLeased, RequestCompleted, RequestFailed,
		RequestExpired, RequestCancelled:
		return true
	default:
		return false
	}
}

func deadlinePassed(deadline, now time.Time) bool {
	return !deadline.IsZero() && !now.Before(deadline)
}
