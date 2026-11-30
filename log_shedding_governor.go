package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	// ErrInvalidTenant is returned when a tenant name is blank.
	ErrInvalidTenant = errors.New("invalid tenant")
	// ErrTenantExists is returned when a tenant is registered twice.
	ErrTenantExists = errors.New("tenant already registered")
	// ErrTenantLimit is returned when the tenant count limit is reached.
	ErrTenantLimit = errors.New("tenant limit reached")
	// ErrTenantNotFound is returned when a tenant is unknown.
	ErrTenantNotFound = errors.New("tenant not found")
	// ErrInvalidQuota is returned when a tenant quota is not positive.
	ErrInvalidQuota = errors.New("invalid tenant quota")
	// ErrInvalidBatch is returned when a batch identifier is blank.
	ErrInvalidBatch = errors.New("invalid batch id")
	// ErrInvalidBatchSize is returned when a batch line count is out of range.
	ErrInvalidBatchSize = errors.New("invalid batch line count")
	// ErrInvalidPriority is returned when a priority class is unknown.
	ErrInvalidPriority = errors.New("invalid priority")
	// ErrInvalidCycle is returned when a cycle identifier is blank.
	ErrInvalidCycle = errors.New("invalid cycle id")
	// ErrCycleUnchanged is returned when a cycle reset repeats the current cycle.
	ErrCycleUnchanged = errors.New("cycle already current")
	// ErrInvalidSeq is returned when a batch sequence is not positive.
	ErrInvalidSeq = errors.New("invalid batch sequence")
	// ErrStaleSeq is returned when a batch sequence is behind the last accepted one.
	ErrStaleSeq = errors.New("stale batch sequence")
	// ErrBatchNotFound is returned when a batch identifier is unknown.
	ErrBatchNotFound = errors.New("batch not found")
	// ErrReasonRequired is returned when a drop record carries no reason.
	ErrReasonRequired = errors.New("reason required")
	// ErrDropRecordLimit is returned when the retained drop records are exhausted.
	ErrDropRecordLimit = errors.New("drop record limit reached")
	// ErrRecovering is returned when a low priority batch arrives during recovery.
	ErrRecovering = errors.New("tenant recovering, critical priority only")
	// ErrBadSnapshot is returned when a snapshot payload cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// DefaultCycle is the quota cycle a tenant starts in.
const DefaultCycle = "c1"

// Priority is the class of one log batch.
type Priority string

const (
	// PriorityAudit is the highest class, never shed first.
	PriorityAudit Priority = "audit"
	// PriorityError is the second class, protected like audit.
	PriorityError Priority = "error"
	// PriorityWarning is the third class, shed before the protected ones.
	PriorityWarning Priority = "warning"
	// PriorityInfo is the lowest class, shed first.
	PriorityInfo Priority = "info"
)

// TenantState is the shedding lifecycle state of one tenant.
type TenantState string

const (
	// StateNormal means the tenant is served from its own quota.
	StateNormal TenantState = "normal"
	// StateThrottled means the own quota is exhausted and shared headroom is in use.
	StateThrottled TenantState = "throttled"
	// StateShedding means at least one batch was rejected for lack of headroom.
	StateShedding TenantState = "shedding"
	// StateRecovering means a shedding tenant is proving itself after a cycle reset.
	StateRecovering TenantState = "recovering"
)

// GovernorConfig carries the hard limits of the governor.
type GovernorConfig struct {
	SharedLimit     int
	CriticalReserve int
	MaxBatchLines   int
	MaxTenants      int
	DropRecordLimit int
	RecoverAfter    int
}

// TenantQuota is the own allowance of one tenant per cycle.
type TenantQuota struct {
	OwnLimit int
}

// BatchDecision is the whole-batch outcome of one submitted log batch.
type BatchDecision struct {
	Tenant        string
	BatchID       string
	Cycle         string
	Admitted      bool
	Lines         int
	OwnCharged    int
	SharedCharged int
	State         TenantState
	Reason        string
}

// Usage reports the quota consumption of one tenant.
type Usage struct {
	Tenant     string
	Cycle      string
	OwnLimit   int
	OwnUsed    int
	SharedUsed int
	Admitted   int64
	Dropped    int64
	Late       int64
	State      TenantState
}

// DropRecord is one retained drop entry.
type DropRecord struct {
	Tenant  string
	BatchID string
	Reason  string
	Lines   int
}

// Stats reports governor wide counters.
type Stats struct {
	Tenants    int
	Admitted   int64
	Dropped    int64
	Late       int64
	SharedUsed int
}

// LogSheddingGovernor decides which log batches are admitted per tenant and class.
type LogSheddingGovernor struct {
	cfg GovernorConfig
}

// NewLogSheddingGovernor builds an empty governor with the given limits.
func NewLogSheddingGovernor(cfg GovernorConfig) *LogSheddingGovernor {
	return &LogSheddingGovernor{cfg: cfg}
}

// RegisterTenant registers one tenant with its own per cycle quota.
func (g *LogSheddingGovernor) RegisterTenant(tenant string, q TenantQuota) error {
	return errNotImplemented
}

// SetQuota changes the own quota of one tenant for later batches.
func (g *LogSheddingGovernor) SetQuota(tenant string, q TenantQuota) error {
	return errNotImplemented
}

// SubmitBatch decides one log batch as a whole.
func (g *LogSheddingGovernor) SubmitBatch(tenant, batchID, cycle string, seq int64, p Priority, lines int) (BatchDecision, error) {
	return BatchDecision{}, errNotImplemented
}

// Admit decides one unnamed batch by priority without recording a batch id.
func (g *LogSheddingGovernor) Admit(tenant string, p Priority, lines int) (bool, error) {
	return false, errNotImplemented
}

// RegisterDrop records an externally dropped batch.
func (g *LogSheddingGovernor) RegisterDrop(tenant, batchID, reason string, lines int) error {
	return errNotImplemented
}

// SetPriority relabels the priority of an already recorded batch.
func (g *LogSheddingGovernor) SetPriority(tenant, batchID string, p Priority) error {
	return errNotImplemented
}

// Usage reports quota consumption and state of one tenant.
func (g *LogSheddingGovernor) Usage(tenant string) (Usage, error) {
	return Usage{}, errNotImplemented
}

// ResetCycle advances one tenant to a new quota cycle.
func (g *LogSheddingGovernor) ResetCycle(tenant, cycleID string) error {
	return errNotImplemented
}

// State returns the shedding lifecycle state of one tenant.
func (g *LogSheddingGovernor) State(tenant string) (TenantState, error) {
	return "", errNotImplemented
}

// Drops lists the retained drop records of one tenant.
func (g *LogSheddingGovernor) Drops(tenant string) []DropRecord {
	return nil
}

// Stats reports governor wide counters.
func (g *LogSheddingGovernor) Stats() Stats {
	return Stats{}
}

// Snapshot serialises quotas, cycles, counters and drop records.
func (g *LogSheddingGovernor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the governor state from a snapshot payload.
func (g *LogSheddingGovernor) Restore(data []byte) error {
	return errNotImplemented
}
