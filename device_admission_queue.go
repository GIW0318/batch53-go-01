package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSubmission = errors.New("invalid device submission")
	ErrDuplicateRequest  = errors.New("duplicate admission request id")
	ErrPendingLimit      = errors.New("pending admission limit reached")
	ErrTicketNotFound    = errors.New("admission ticket not found")
	ErrAlreadyDecided    = errors.New("admission ticket already decided")
	ErrApproverRequired  = errors.New("approver required")
	ErrReasonRequired    = errors.New("rejection reason required")
	ErrTicketExpired     = errors.New("admission ticket expired")
	ErrNotApproved       = errors.New("device is not approved")
	ErrProofMismatch     = errors.New("device proof does not match submission")
	ErrActiveLimit       = errors.New("active device limit reached")
	ErrDeviceActive      = errors.New("device already active")
	ErrDeviceNotFound    = errors.New("active device not found")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds size limit")
)

// snapshotPayload is the on-wire representation of one queue snapshot.
type snapshotPayload struct {
	Tickets []AdmissionTicket `json:"tickets"`
	Active  []DeviceRecord    `json:"active"`
}

// Admission ticket states.
const (
	DevicePending  = "pending"
	DeviceApproved = "approved"
	DeviceActive   = "active"
	DeviceRejected = "rejected"
	DeviceExpired  = "expired"
	DeviceRevoked  = "revoked"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxPendingPerUser    = 4
	DefaultMaxPendingPerTenant  = 16
	DefaultMaxActivePerUser     = 3
	DefaultMaxActivePerTenant   = 12
	DefaultApprovalTTL          = 30 * time.Minute
	DefaultAdmissionSnapshotCap = 256 * 1024
)

// QueueConfig carries the limits of the admission queue.
type QueueConfig struct {
	MaxPendingPerUser   int
	MaxPendingPerTenant int
	MaxActivePerUser    int
	MaxActivePerTenant  int
	ApprovalTTL         time.Duration
	SnapshotLimit       int
}

// DeviceSubmission is one new device asking for admission.
type DeviceSubmission struct {
	RequestID   string
	TenantID    string
	UserID      string
	DeviceID    string
	ProofDigest string
}

// AdmissionTicket is one admission request and its outcome.
type AdmissionTicket struct {
	RequestID   string
	TenantID    string
	UserID      string
	DeviceID    string
	ProofDigest string
	State       string
	SubmittedAt time.Time
	DecidedAt   time.Time
	ExpiresAt   time.Time
	ActivatedAt time.Time
	Approver    string
	Reason      string
}

// DeviceRecord is one active device.
type DeviceRecord struct {
	TenantID    string
	UserID      string
	DeviceID    string
	RequestID   string
	ActivatedAt time.Time
}

// UserCounts is the per-user admission summary.
type UserCounts struct {
	Pending  int
	Approved int
	Active   int
}

// TenantCounts is the per-tenant admission summary.
type TenantCounts struct {
	Pending  int
	Approved int
	Active   int
}

// DeviceAdmissionQueue holds pending tickets and the active device roster.
type DeviceAdmissionQueue struct {
	cfg     QueueConfig
	now     time.Time
	tickets map[string]*AdmissionTicket
	active  map[string]DeviceRecord
	mu      sync.Mutex
}

// NewDeviceAdmissionQueue builds an empty queue.
func NewDeviceAdmissionQueue(cfg QueueConfig) *DeviceAdmissionQueue {
	return &DeviceAdmissionQueue{
		cfg:     normalizeQueueConfig(cfg),
		tickets: make(map[string]*AdmissionTicket),
		active:  make(map[string]DeviceRecord),
	}
}

func normalizeQueueConfig(cfg QueueConfig) QueueConfig {
	if cfg.MaxPendingPerUser <= 0 {
		cfg.MaxPendingPerUser = DefaultMaxPendingPerUser
	}
	if cfg.MaxPendingPerTenant <= 0 {
		cfg.MaxPendingPerTenant = DefaultMaxPendingPerTenant
	}
	if cfg.MaxActivePerUser <= 0 {
		cfg.MaxActivePerUser = DefaultMaxActivePerUser
	}
	if cfg.MaxActivePerTenant <= 0 {
		cfg.MaxActivePerTenant = DefaultMaxActivePerTenant
	}
	if cfg.ApprovalTTL <= 0 {
		cfg.ApprovalTTL = DefaultApprovalTTL
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultAdmissionSnapshotCap
	}
	return cfg
}

// SetNow injects the clock used for submission, expiry and activation.
func (q *DeviceAdmissionQueue) SetNow(now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.now = now
}

func (q *DeviceAdmissionQueue) currentTime() time.Time {
	if q.now.IsZero() {
		return time.Now()
	}
	return q.now
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func activeKey(userID, deviceID string) string {
	return userID + "\x00" + deviceID
}

func validTicketState(state string) bool {
	switch state {
	case DevicePending, DeviceApproved, DeviceActive, DeviceRejected, DeviceExpired, DeviceRevoked:
		return true
	default:
		return false
	}
}

// expireIfDue marks one pending ticket expired once its deadline has passed.
// Callers must hold q.mu.
func (q *DeviceAdmissionQueue) expireIfDue(ticket *AdmissionTicket, now time.Time) {
	if ticket.State == DevicePending && !ticket.ExpiresAt.After(now) {
		ticket.State = DeviceExpired
		ticket.DecidedAt = now
	}
}

func (q *DeviceAdmissionQueue) countPendingLocked(userID, tenantID string) (int, int) {
	userPending := 0
	tenantPending := 0
	for _, ticket := range q.tickets {
		if ticket.State != DevicePending {
			continue
		}
		if ticket.UserID == userID {
			userPending++
		}
		if ticket.TenantID == tenantID {
			tenantPending++
		}
	}
	return userPending, tenantPending
}

func (q *DeviceAdmissionQueue) countActiveLocked(userID, tenantID string) (int, int) {
	userActive := 0
	tenantActive := 0
	for _, record := range q.active {
		if record.UserID == userID {
			userActive++
		}
		if record.TenantID == tenantID {
			tenantActive++
		}
	}
	return userActive, tenantActive
}

// Submit enqueues one new device admission request.
func (q *DeviceAdmissionQueue) Submit(req DeviceSubmission) (AdmissionTicket, error) {
	if isBlank(req.RequestID) || isBlank(req.TenantID) || isBlank(req.UserID) ||
		isBlank(req.DeviceID) || isBlank(req.ProofDigest) {
		return AdmissionTicket{}, ErrInvalidSubmission
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if _, exists := q.tickets[req.RequestID]; exists {
		return AdmissionTicket{}, ErrDuplicateRequest
	}

	userPending, tenantPending := q.countPendingLocked(req.UserID, req.TenantID)
	if userPending >= q.cfg.MaxPendingPerUser || tenantPending >= q.cfg.MaxPendingPerTenant {
		return AdmissionTicket{}, ErrPendingLimit
	}

	now := q.currentTime()
	ticket := &AdmissionTicket{
		RequestID:   req.RequestID,
		TenantID:    req.TenantID,
		UserID:      req.UserID,
		DeviceID:    req.DeviceID,
		ProofDigest: req.ProofDigest,
		State:       DevicePending,
		SubmittedAt: now,
		ExpiresAt:   now.Add(q.cfg.ApprovalTTL),
	}
	q.tickets[req.RequestID] = ticket
	return *ticket, nil
}

// Pending lists the pending tickets of one user.
func (q *DeviceAdmissionQueue) Pending(userID string) []AdmissionTicket {
	q.mu.Lock()
	defer q.mu.Unlock()

	pending := make([]AdmissionTicket, 0)
	for _, ticket := range q.tickets {
		if ticket.UserID == userID && ticket.State == DevicePending {
			pending = append(pending, *ticket)
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if !pending[i].SubmittedAt.Equal(pending[j].SubmittedAt) {
			return pending[i].SubmittedAt.Before(pending[j].SubmittedAt)
		}
		return pending[i].RequestID < pending[j].RequestID
	})
	return pending
}

// TicketOf reports one admission ticket by request id.
func (q *DeviceAdmissionQueue) TicketOf(requestID string) (AdmissionTicket, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	ticket, ok := q.tickets[requestID]
	if !ok {
		return AdmissionTicket{}, false
	}
	return *ticket, true
}

// Approve approves one pending admission request.
func (q *DeviceAdmissionQueue) Approve(requestID, approver string) (AdmissionTicket, error) {
	if isBlank(approver) {
		return AdmissionTicket{}, ErrApproverRequired
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	ticket, ok := q.tickets[requestID]
	if !ok {
		return AdmissionTicket{}, ErrTicketNotFound
	}
	now := q.currentTime()
	q.expireIfDue(ticket, now)
	if ticket.State == DeviceExpired {
		return AdmissionTicket{}, ErrTicketExpired
	}
	if ticket.State != DevicePending {
		return AdmissionTicket{}, ErrAlreadyDecided
	}

	ticket.State = DeviceApproved
	ticket.Approver = approver
	ticket.DecidedAt = now
	return *ticket, nil
}

// Reject rejects one pending admission request.
func (q *DeviceAdmissionQueue) Reject(requestID, approver, reason string) (AdmissionTicket, error) {
	if isBlank(approver) {
		return AdmissionTicket{}, ErrApproverRequired
	}
	if isBlank(reason) {
		return AdmissionTicket{}, ErrReasonRequired
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	ticket, ok := q.tickets[requestID]
	if !ok {
		return AdmissionTicket{}, ErrTicketNotFound
	}
	now := q.currentTime()
	q.expireIfDue(ticket, now)
	if ticket.State == DeviceExpired {
		return AdmissionTicket{}, ErrTicketExpired
	}
	if ticket.State != DevicePending {
		return AdmissionTicket{}, ErrAlreadyDecided
	}

	ticket.State = DeviceRejected
	ticket.Approver = approver
	ticket.Reason = reason
	ticket.DecidedAt = now
	return *ticket, nil
}

// ExpirePending marks the pending tickets whose deadline has passed.
func (q *DeviceAdmissionQueue) ExpirePending(now time.Time) int {
	q.mu.Lock()
	defer q.mu.Unlock()

	expired := 0
	for _, ticket := range q.tickets {
		if ticket.State == DevicePending && !ticket.ExpiresAt.After(now) {
			ticket.State = DeviceExpired
			ticket.DecidedAt = now
			expired++
		}
	}
	return expired
}

// Activate turns one approved request into an active device.
func (q *DeviceAdmissionQueue) Activate(requestID, proofDigest string) (DeviceRecord, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	ticket, ok := q.tickets[requestID]
	if !ok {
		return DeviceRecord{}, ErrTicketNotFound
	}
	if ticket.State != DeviceApproved {
		return DeviceRecord{}, ErrNotApproved
	}
	if ticket.ProofDigest != proofDigest {
		return DeviceRecord{}, ErrProofMismatch
	}

	key := activeKey(ticket.UserID, ticket.DeviceID)
	if _, exists := q.active[key]; exists {
		return DeviceRecord{}, ErrDeviceActive
	}

	userActive, tenantActive := q.countActiveLocked(ticket.UserID, ticket.TenantID)
	if userActive >= q.cfg.MaxActivePerUser || tenantActive >= q.cfg.MaxActivePerTenant {
		return DeviceRecord{}, ErrActiveLimit
	}

	now := q.currentTime()
	record := DeviceRecord{
		TenantID:    ticket.TenantID,
		UserID:      ticket.UserID,
		DeviceID:    ticket.DeviceID,
		RequestID:   ticket.RequestID,
		ActivatedAt: now,
	}
	q.active[key] = record
	ticket.State = DeviceActive
	ticket.ActivatedAt = now
	return record, nil
}

// SessionAllowed reports whether a user and device may open a session.
func (q *DeviceAdmissionQueue) SessionAllowed(userID, deviceID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.active[activeKey(userID, deviceID)]
	return ok
}

// Revoke removes one active device.
func (q *DeviceAdmissionQueue) Revoke(userID, deviceID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	key := activeKey(userID, deviceID)
	record, ok := q.active[key]
	if !ok {
		return ErrDeviceNotFound
	}
	delete(q.active, key)
	if ticket, exists := q.tickets[record.RequestID]; exists {
		ticket.State = DeviceRevoked
		ticket.DecidedAt = q.currentTime()
	}
	return nil
}

// UserCounts summarizes the admission state of one user.
func (q *DeviceAdmissionQueue) UserCounts(userID string) UserCounts {
	q.mu.Lock()
	defer q.mu.Unlock()

	counts := UserCounts{}
	for _, ticket := range q.tickets {
		if ticket.UserID != userID {
			continue
		}
		switch ticket.State {
		case DevicePending:
			counts.Pending++
		case DeviceApproved:
			counts.Approved++
		case DeviceActive:
			counts.Active++
		}
	}
	return counts
}

// TenantCounts summarizes the admission state of one tenant.
func (q *DeviceAdmissionQueue) TenantCounts(tenantID string) TenantCounts {
	q.mu.Lock()
	defer q.mu.Unlock()

	counts := TenantCounts{}
	for _, ticket := range q.tickets {
		if ticket.TenantID != tenantID {
			continue
		}
		switch ticket.State {
		case DevicePending:
			counts.Pending++
		case DeviceApproved:
			counts.Approved++
		case DeviceActive:
			counts.Active++
		}
	}
	return counts
}

// PurgeUser removes every ticket and active device of one user.
func (q *DeviceAdmissionQueue) PurgeUser(userID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()

	removed := 0
	for requestID, ticket := range q.tickets {
		if ticket.UserID != userID {
			continue
		}
		delete(q.tickets, requestID)
		delete(q.active, activeKey(ticket.UserID, ticket.DeviceID))
		removed++
	}
	return removed
}

// Snapshot exports tickets, active devices and their times.
func (q *DeviceAdmissionQueue) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	payload := snapshotPayload{
		Tickets: make([]AdmissionTicket, 0, len(q.tickets)),
		Active:  make([]DeviceRecord, 0, len(q.active)),
	}
	for _, ticket := range q.tickets {
		payload.Tickets = append(payload.Tickets, *ticket)
	}
	sort.Slice(payload.Tickets, func(i, j int) bool {
		return payload.Tickets[i].RequestID < payload.Tickets[j].RequestID
	})
	for _, record := range q.active {
		payload.Active = append(payload.Active, record)
	}
	sort.Slice(payload.Active, func(i, j int) bool {
		left := activeKey(payload.Active[i].UserID, payload.Active[i].DeviceID)
		right := activeKey(payload.Active[j].UserID, payload.Active[j].DeviceID)
		return left < right
	})

	data, err := json.Marshal(&payload)
	if err != nil {
		return nil, err
	}
	if len(data) > q.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the queue state from a snapshot payload.
func (q *DeviceAdmissionQueue) Restore(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var payload snapshotPayload
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}

	tickets := make(map[string]*AdmissionTicket, len(payload.Tickets))
	active := make(map[string]DeviceRecord, len(payload.Active))
	for index := range payload.Tickets {
		ticket := payload.Tickets[index]
		if isBlank(ticket.RequestID) || isBlank(ticket.TenantID) || isBlank(ticket.UserID) ||
			isBlank(ticket.DeviceID) || isBlank(ticket.ProofDigest) || !validTicketState(ticket.State) {
			return ErrBadSnapshot
		}
		if _, exists := tickets[ticket.RequestID]; exists {
			return ErrBadSnapshot
		}
		tickets[ticket.RequestID] = &ticket
	}
	for _, record := range payload.Active {
		if isBlank(record.TenantID) || isBlank(record.UserID) || isBlank(record.DeviceID) || isBlank(record.RequestID) {
			return ErrBadSnapshot
		}
		key := activeKey(record.UserID, record.DeviceID)
		if _, exists := active[key]; exists {
			return ErrBadSnapshot
		}
		ticket, ok := tickets[record.RequestID]
		if !ok || ticket.State != DeviceActive || ticket.UserID != record.UserID ||
			ticket.DeviceID != record.DeviceID || ticket.TenantID != record.TenantID ||
			!ticket.ActivatedAt.Equal(record.ActivatedAt) {
			return ErrBadSnapshot
		}
		active[key] = record
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	q.tickets = tickets
	q.active = active
	return nil
}
