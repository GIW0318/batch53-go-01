package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidBudget    = errors.New("invalid realtime budget specification")
	ErrInvalidTask      = errors.New("invalid realtime task request")
	ErrGroupExists      = errors.New("realtime scheduling group already registered")
	ErrGroupNotFound    = errors.New("realtime scheduling group not found")
	ErrGroupLimit       = errors.New("realtime group limit reached")
	ErrTaskLimit        = errors.New("realtime task limit reached for the group")
	ErrPriorityTooHigh  = errors.New("requested priority exceeds the group cap")
	ErrBudgetExhausted  = errors.New("realtime budget exhausted")
	ErrPeriodNotElapsed = errors.New("realtime budget period has not elapsed")
	ErrTaskNotFound     = errors.New("realtime task not found")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Task states of the realtime runtime ledger.
const (
	RtRunnable  = "runnable"
	RtThrottled = "throttled"
	RtExited    = "exited"
)

// Defaults used when the guard configuration leaves a limit unset.
const (
	DefaultMaxGroupsPerNode = 8
	DefaultMaxTasksPerGroup = 32
)

// GuardConfig carries the node wide realtime limits.
type GuardConfig struct {
	MaxGroupsPerNode int
	MaxTasksPerGroup int
}

// BudgetSpec describes the budget of one scheduling group.
type BudgetSpec struct {
	Group       string
	Tenant      string
	PeriodMs    int64
	BudgetMs    int
	MaxPriority int
	MaxTasks    int
}

// TaskSpec identifies a task that asks for realtime runtime.
type TaskSpec struct {
	TaskID   string
	Group    string
	Priority int
}

// Decision is the outcome of one admission attempt.
type Decision struct {
	Admitted    bool
	Throttled   bool
	Duplicate   bool
	RemainingMs int
}

// Usage reports the budget counters of one group.
type Usage struct {
	Group       string
	Tenant      string
	PeriodStart int64
	PeriodMs    int64
	BudgetMs    int
	RemainingMs int
	Tasks       int
	Throttled   int
}

// GroupStats summarizes the ledger counters.
type GroupStats struct {
	Groups    int
	Tasks     int
	Runnable  int
	Throttled int
}

// RtRuntimeGuard keeps the realtime budgets and the task states.
type RtRuntimeGuard struct {
	cfg GuardConfig
}

// NewRtRuntimeGuard builds an empty realtime ledger.
func NewRtRuntimeGuard(cfg GuardConfig) *RtRuntimeGuard {
	return &RtRuntimeGuard{cfg: cfg}
}

// RegisterGroup registers the budget of one scheduling group.
func (g *RtRuntimeGuard) RegisterGroup(spec BudgetSpec) error {
	return errNotImplemented
}

// Admit admits or throttles a task against the remaining group budget.
func (g *RtRuntimeGuard) Admit(task TaskSpec, costMs int, nowMs int64) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Charge deducts additional runtime from the budget of a running task.
func (g *RtRuntimeGuard) Charge(taskID string, costMs int) error {
	return errNotImplemented
}

// NextPeriod refills the budget and recovers throttled tasks.
func (g *RtRuntimeGuard) NextPeriod(group string, nowMs int64) (Usage, error) {
	return Usage{}, errNotImplemented
}

// AdjustBudget replaces the budget applied on the next refill.
func (g *RtRuntimeGuard) AdjustBudget(group string, budgetMs int) error {
	return errNotImplemented
}

// ExitTask removes a task from the ledger.
func (g *RtRuntimeGuard) ExitTask(taskID string) error {
	return errNotImplemented
}

// TaskState reports the current state of one task.
func (g *RtRuntimeGuard) TaskState(taskID string) (string, error) {
	return "", errNotImplemented
}

// GroupUsage reports the counters of one group.
func (g *RtRuntimeGuard) GroupUsage(group string) (Usage, error) {
	return Usage{}, errNotImplemented
}

// Stats reports the ledger wide counters.
func (g *RtRuntimeGuard) Stats() GroupStats {
	return GroupStats{}
}

// Snapshot serialises the group budgets and the task ledger.
func (g *RtRuntimeGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (g *RtRuntimeGuard) Restore(data []byte) error {
	return errNotImplemented
}
