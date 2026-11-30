package task

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

var (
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

// taskLedger keeps the state of one admitted task.
type taskLedger struct {
	TaskID   string `json:"task_id"`
	Group    string `json:"group"`
	Priority int    `json:"priority"`
	CostMs   int    `json:"cost_ms"`
	State    string `json:"state"`
}

// groupLedger keeps the budget and the task set of one scheduling group.
type groupLedger struct {
	Group       string                 `json:"group"`
	Tenant      string                 `json:"tenant"`
	PeriodMs    int64                  `json:"period_ms"`
	BudgetMs    int                    `json:"budget_ms"`
	MaxPriority int                    `json:"max_priority"`
	MaxTasks    int                    `json:"max_tasks"`
	PeriodStart int64                  `json:"period_start"`
	RemainingMs int                    `json:"remaining_ms"`
	Started     bool                   `json:"started"`
	Tasks       map[string]*taskLedger `json:"tasks"`
}

// snapshotPayload is the serialised form of the whole ledger.
type snapshotPayload struct {
	Groups []*groupLedger `json:"groups"`
}

// RtRuntimeGuard keeps the realtime budgets and the task states.
type RtRuntimeGuard struct {
	mu     sync.Mutex
	cfg    GuardConfig
	groups map[string]*groupLedger
}

// NewRtRuntimeGuard builds an empty realtime ledger.
func NewRtRuntimeGuard(cfg GuardConfig) *RtRuntimeGuard {
	if cfg.MaxGroupsPerNode <= 0 {
		cfg.MaxGroupsPerNode = DefaultMaxGroupsPerNode
	}
	if cfg.MaxTasksPerGroup <= 0 {
		cfg.MaxTasksPerGroup = DefaultMaxTasksPerGroup
	}
	return &RtRuntimeGuard{
		cfg:    cfg,
		groups: make(map[string]*groupLedger),
	}
}

// effectiveTaskLimit resolves the hard per-group task slot limit.
func (g *RtRuntimeGuard) effectiveTaskLimit(spec BudgetSpec) int {
	if spec.MaxTasks > 0 {
		return spec.MaxTasks
	}
	return g.cfg.MaxTasksPerGroup
}

// RegisterGroup registers the budget of one scheduling group.
func (g *RtRuntimeGuard) RegisterGroup(spec BudgetSpec) error {
	if strings.TrimSpace(spec.Group) == "" || strings.TrimSpace(spec.Tenant) == "" {
		return ErrInvalidBudget
	}
	if spec.PeriodMs <= 0 || spec.BudgetMs <= 0 || spec.MaxPriority < 0 {
		return ErrInvalidBudget
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.groups[spec.Group]; ok {
		return ErrGroupExists
	}
	if len(g.groups) >= g.cfg.MaxGroupsPerNode {
		return ErrGroupLimit
	}

	g.groups[spec.Group] = &groupLedger{
		Group:       spec.Group,
		Tenant:      spec.Tenant,
		PeriodMs:    spec.PeriodMs,
		BudgetMs:    spec.BudgetMs,
		MaxPriority: spec.MaxPriority,
		MaxTasks:    g.effectiveTaskLimit(spec),
		Tasks:       make(map[string]*taskLedger),
	}
	return nil
}

// decisionFor rebuilds the admission decision of a currently tracked task.
func decisionFor(task *taskLedger, remainingMs int, duplicate bool) Decision {
	return Decision{
		Admitted:    task.State == RtRunnable,
		Throttled:   task.State == RtThrottled,
		Duplicate:   duplicate,
		RemainingMs: remainingMs,
	}
}

// Admit admits or throttles a task against the remaining group budget.
func (g *RtRuntimeGuard) Admit(task TaskSpec, costMs int, nowMs int64) (Decision, error) {
	if strings.TrimSpace(task.TaskID) == "" || strings.TrimSpace(task.Group) == "" {
		return Decision{}, ErrInvalidTask
	}
	if costMs < 0 {
		return Decision{}, ErrInvalidTask
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	group, ok := g.groups[task.Group]
	if !ok {
		return Decision{}, ErrGroupNotFound
	}
	if task.Priority > group.MaxPriority {
		return Decision{}, ErrPriorityTooHigh
	}

	if existing, ok := group.Tasks[task.TaskID]; ok && existing.State != RtExited {
		return decisionFor(existing, group.RemainingMs, true), nil
	}

	active := 0
	for _, tracked := range group.Tasks {
		if tracked.State != RtExited {
			active++
		}
	}
	if active >= group.MaxTasks {
		return Decision{}, ErrTaskLimit
	}

	if !group.Started {
		group.Started = true
		group.PeriodStart = nowMs
		group.RemainingMs = group.BudgetMs
	}

	state := RtRunnable
	if costMs > group.RemainingMs {
		state = RtThrottled
	} else {
		group.RemainingMs -= costMs
	}

	group.Tasks[task.TaskID] = &taskLedger{
		TaskID:   task.TaskID,
		Group:    task.Group,
		Priority: task.Priority,
		CostMs:   costMs,
		State:    state,
	}
	return decisionFor(group.Tasks[task.TaskID], group.RemainingMs, false), nil
}

// Charge deducts additional runtime from the budget of a running task.
func (g *RtRuntimeGuard) Charge(taskID string, costMs int) error {
	if strings.TrimSpace(taskID) == "" || costMs < 0 {
		return ErrInvalidTask
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	for _, group := range g.groups {
		task, ok := group.Tasks[taskID]
		if !ok {
			continue
		}
		if task.State == RtExited {
			return ErrTaskNotFound
		}
		if task.State == RtThrottled || costMs > group.RemainingMs {
			task.State = RtThrottled
			return ErrBudgetExhausted
		}
		group.RemainingMs -= costMs
		return nil
	}
	return ErrTaskNotFound
}

// NextPeriod refills the budget and recovers throttled tasks.
func (g *RtRuntimeGuard) NextPeriod(group string, nowMs int64) (Usage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ledger, ok := g.groups[group]
	if !ok {
		return Usage{}, ErrGroupNotFound
	}
	if !ledger.Started {
		return Usage{}, ErrPeriodNotElapsed
	}
	if nowMs < ledger.PeriodStart+ledger.PeriodMs {
		return Usage{}, ErrPeriodNotElapsed
	}

	ledger.PeriodStart = nowMs
	ledger.RemainingMs = ledger.BudgetMs
	for _, task := range ledger.Tasks {
		if task.State == RtThrottled {
			task.State = RtRunnable
		}
	}
	return g.usageLocked(group, ledger), nil
}

// AdjustBudget replaces the budget applied on the next refill.
func (g *RtRuntimeGuard) AdjustBudget(group string, budgetMs int) error {
	if budgetMs <= 0 {
		return ErrInvalidBudget
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	ledger, ok := g.groups[group]
	if !ok {
		return ErrGroupNotFound
	}
	ledger.BudgetMs = budgetMs
	return nil
}

// ExitTask removes a task from the ledger.
func (g *RtRuntimeGuard) ExitTask(taskID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, group := range g.groups {
		if task, ok := group.Tasks[taskID]; ok {
			task.State = RtExited
			return nil
		}
	}
	return ErrTaskNotFound
}

// TaskState reports the current state of one task.
func (g *RtRuntimeGuard) TaskState(taskID string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, group := range g.groups {
		if task, ok := group.Tasks[taskID]; ok {
			return task.State, nil
		}
	}
	return "", ErrTaskNotFound
}

func (g *RtRuntimeGuard) usageLocked(groupName string, ledger *groupLedger) Usage {
	usage := Usage{
		Group:       groupName,
		Tenant:      ledger.Tenant,
		PeriodStart: ledger.PeriodStart,
		PeriodMs:    ledger.PeriodMs,
		BudgetMs:    ledger.BudgetMs,
		RemainingMs: ledger.RemainingMs,
	}
	for _, task := range ledger.Tasks {
		switch task.State {
		case RtRunnable:
			usage.Tasks++
		case RtThrottled:
			usage.Tasks++
			usage.Throttled++
		}
	}
	return usage
}

// GroupUsage reports the counters of one group.
func (g *RtRuntimeGuard) GroupUsage(group string) (Usage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ledger, ok := g.groups[group]
	if !ok {
		return Usage{}, ErrGroupNotFound
	}
	return g.usageLocked(group, ledger), nil
}

// Stats reports the ledger wide counters.
func (g *RtRuntimeGuard) Stats() GroupStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := GroupStats{Groups: len(g.groups)}
	for _, ledger := range g.groups {
		for _, task := range ledger.Tasks {
			switch task.State {
			case RtRunnable:
				stats.Tasks++
				stats.Runnable++
			case RtThrottled:
				stats.Tasks++
				stats.Throttled++
			}
		}
	}
	return stats
}

// Snapshot serialises the group budgets and the task ledger.
func (g *RtRuntimeGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := snapshotPayload{Groups: make([]*groupLedger, 0, len(g.groups))}
	for _, ledger := range g.groups {
		payload.Groups = append(payload.Groups, ledger)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the ledger from a snapshot payload.
func (g *RtRuntimeGuard) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}

	restored := make(map[string]*groupLedger, len(payload.Groups))
	for _, ledger := range payload.Groups {
		if ledger == nil || strings.TrimSpace(ledger.Group) == "" ||
			strings.TrimSpace(ledger.Tenant) == "" ||
			ledger.PeriodMs <= 0 || ledger.BudgetMs <= 0 || ledger.MaxPriority < 0 ||
			ledger.RemainingMs < 0 || ledger.RemainingMs > ledger.BudgetMs ||
			ledger.Tasks == nil {
			return ErrBadSnapshot
		}
		if _, dup := restored[ledger.Group]; dup {
			return ErrBadSnapshot
		}
		maxTasks := ledger.MaxTasks
		if maxTasks <= 0 {
			maxTasks = g.cfg.MaxTasksPerGroup
		}
		active := 0
		for taskID, task := range ledger.Tasks {
			if task == nil || strings.TrimSpace(taskID) == "" || task.Group != ledger.Group {
				return ErrBadSnapshot
			}
			switch task.State {
			case RtRunnable, RtThrottled, RtExited:
			default:
				return ErrBadSnapshot
			}
			if task.State != RtExited {
				active++
			}
		}
		if active > maxTasks {
			return ErrBadSnapshot
		}
		ledger.MaxTasks = maxTasks
		restored[ledger.Group] = ledger
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.groups = restored
	return nil
}
