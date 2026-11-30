package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
	return &DeviceAdmissionQueue{cfg: normalizeQueueConfig(cfg)}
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
}

// Submit enqueues one new device admission request.
func (q *DeviceAdmissionQueue) Submit(req DeviceSubmission) (AdmissionTicket, error) {
	return AdmissionTicket{}, errNotImplemented
}

// Pending lists the pending tickets of one user.
func (q *DeviceAdmissionQueue) Pending(userID string) []AdmissionTicket {
	return nil
}

// TicketOf reports one admission ticket by request id.
func (q *DeviceAdmissionQueue) TicketOf(requestID string) (AdmissionTicket, bool) {
	return AdmissionTicket{}, false
}

// Approve approves one pending admission request.
func (q *DeviceAdmissionQueue) Approve(requestID, approver string) (AdmissionTicket, error) {
	return AdmissionTicket{}, errNotImplemented
}

// Reject rejects one pending admission request.
func (q *DeviceAdmissionQueue) Reject(requestID, approver, reason string) (AdmissionTicket, error) {
	return AdmissionTicket{}, errNotImplemented
}

// ExpirePending marks the pending tickets whose deadline has passed.
func (q *DeviceAdmissionQueue) ExpirePending(now time.Time) int {
	return 0
}

// Activate turns one approved request into an active device.
func (q *DeviceAdmissionQueue) Activate(requestID, proofDigest string) (DeviceRecord, error) {
	return DeviceRecord{}, errNotImplemented
}

// SessionAllowed reports whether a user and device may open a session.
func (q *DeviceAdmissionQueue) SessionAllowed(userID, deviceID string) bool {
	return false
}

// Revoke removes one active device.
func (q *DeviceAdmissionQueue) Revoke(userID, deviceID string) error {
	return errNotImplemented
}

// UserCounts summarizes the admission state of one user.
func (q *DeviceAdmissionQueue) UserCounts(userID string) UserCounts {
	return UserCounts{}
}

// TenantCounts summarizes the admission state of one tenant.
func (q *DeviceAdmissionQueue) TenantCounts(tenantID string) TenantCounts {
	return TenantCounts{}
}

// PurgeUser removes every ticket and active device of one user.
func (q *DeviceAdmissionQueue) PurgeUser(userID string) int {
	return 0
}

// Snapshot exports tickets, active devices and their times.
func (q *DeviceAdmissionQueue) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the queue state from a snapshot payload.
func (q *DeviceAdmissionQueue) Restore(data []byte) error {
	return errNotImplemented
}
