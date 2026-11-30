package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-sys2-03"
)

func newRtGuard(t *testing.T, cfg impl.GuardConfig) *impl.RtRuntimeGuard {
	t.Helper()
	g := impl.NewRtRuntimeGuard(cfg)
	if g == nil {
		t.Fatalf("NewRtRuntimeGuard returned nil")
	}
	return g
}

func rtBudget() impl.BudgetSpec {
	return impl.BudgetSpec{Group: "rt-a", Tenant: "tenant-a", PeriodMs: 1000, BudgetMs: 100, MaxPriority: 50}
}

func registerRt(t *testing.T, g *impl.RtRuntimeGuard, spec impl.BudgetSpec) {
	t.Helper()
	if err := g.RegisterGroup(spec); err != nil {
		t.Fatalf("RegisterGroup(%s) failed: %v", spec.Group, err)
	}
}

func admitRt(t *testing.T, g *impl.RtRuntimeGuard, taskID string, priority, cost int, nowMs int64) impl.Decision {
	t.Helper()
	d, err := g.Admit(impl.TaskSpec{TaskID: taskID, Group: "rt-a", Priority: priority}, cost, nowMs)
	if err != nil {
		t.Fatalf("Admit(%s) failed: %v", taskID, err)
	}
	return d
}

func TestRegisterGroupRejectsInvalidBudget(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})

	spec := rtBudget()
	spec.PeriodMs = 0
	if err := g.RegisterGroup(spec); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("zero period error = %v, want ErrInvalidBudget", err)
	}
	spec = rtBudget()
	spec.BudgetMs = 0
	if err := g.RegisterGroup(spec); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("zero budget error = %v, want ErrInvalidBudget", err)
	}
	spec = rtBudget()
	spec.Group = " "
	if err := g.RegisterGroup(spec); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("blank group error = %v, want ErrInvalidBudget", err)
	}
}

func TestRegisterGroupRejectsDuplicateName(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())

	if err := g.RegisterGroup(rtBudget()); !errors.Is(err, impl.ErrGroupExists) {
		t.Fatalf("duplicate group error = %v, want ErrGroupExists", err)
	}
	if st := g.Stats(); st.Groups != 1 {
		t.Fatalf("groups = %d, want 1", st.Groups)
	}
}

func TestRegisterGroupEnforcesNodeLimit(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 2, MaxTasksPerGroup: 8})
	first := rtBudget()
	registerRt(t, g, first)
	second := rtBudget()
	second.Group = "rt-b"
	registerRt(t, g, second)

	third := rtBudget()
	third.Group = "rt-c"
	if err := g.RegisterGroup(third); !errors.Is(err, impl.ErrGroupLimit) {
		t.Fatalf("third group error = %v, want ErrGroupLimit", err)
	}
	if st := g.Stats(); st.Groups != 2 {
		t.Fatalf("groups = %d, want 2", st.Groups)
	}
}

func TestAdmitRejectsPriorityAboveCapWithoutDeduction(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-0", 10, 10, 1000)

	_, err := g.Admit(impl.TaskSpec{TaskID: "task-1", Group: "rt-a", Priority: 60}, 10, 1000)
	if !errors.Is(err, impl.ErrPriorityTooHigh) {
		t.Fatalf("over cap priority error = %v, want ErrPriorityTooHigh", err)
	}
	usage, err := g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage failed: %v", err)
	}
	if usage.RemainingMs != 90 || usage.Tasks != 1 {
		t.Fatalf("usage after rejected priority = %+v, want remaining 90 with one task", usage)
	}
}

func TestAdmitDeductsBudget(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())

	d := admitRt(t, g, "task-1", 20, 30, 1000)
	if !d.Admitted || d.Throttled || d.Duplicate || d.RemainingMs != 70 {
		t.Fatalf("decision = %+v, want admitted with 70 remaining", d)
	}
	usage, err := g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage failed: %v", err)
	}
	if usage.RemainingMs != 70 || usage.Tasks != 1 || usage.PeriodStart != 1000 || usage.BudgetMs != 100 {
		t.Fatalf("usage = %+v, want remaining 70 from period start 1000", usage)
	}
}

func TestAdmitThrottlesWhenBudgetShort(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())

	d := admitRt(t, g, "task-1", 20, 120, 1000)
	if d.Admitted || !d.Throttled || d.RemainingMs != 100 {
		t.Fatalf("decision = %+v, want throttled with untouched budget", d)
	}
	state, err := g.TaskState("task-1")
	if err != nil {
		t.Fatalf("TaskState failed: %v", err)
	}
	if state != impl.RtThrottled {
		t.Fatalf("task state = %q, want %q", state, impl.RtThrottled)
	}
	usage, err := g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage failed: %v", err)
	}
	if usage.RemainingMs != 100 || usage.Throttled != 1 {
		t.Fatalf("usage = %+v, want full budget and one throttled task", usage)
	}
}

func TestAdmitEnforcesGroupTaskLimit(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 2})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-1", 10, 10, 1000)
	admitRt(t, g, "task-2", 10, 10, 1000)

	_, err := g.Admit(impl.TaskSpec{TaskID: "task-3", Group: "rt-a", Priority: 10}, 10, 1000)
	if !errors.Is(err, impl.ErrTaskLimit) {
		t.Fatalf("third task error = %v, want ErrTaskLimit", err)
	}
	if st := g.Stats(); st.Tasks != 2 || st.Runnable != 2 {
		t.Fatalf("stats = %+v, want two runnable tasks", st)
	}
}

func TestRepeatedAdmitIsIdempotent(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())
	first := admitRt(t, g, "task-1", 20, 30, 1000)
	if !first.Admitted || first.RemainingMs != 70 {
		t.Fatalf("first decision = %+v, want admitted with 70 remaining", first)
	}

	second := admitRt(t, g, "task-1", 20, 30, 1000)
	if !second.Duplicate || !second.Admitted || second.RemainingMs != 70 {
		t.Fatalf("second decision = %+v, want duplicate admitted with 70 remaining", second)
	}
	usage, err := g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage failed: %v", err)
	}
	if usage.RemainingMs != 70 || usage.Tasks != 1 {
		t.Fatalf("usage after duplicate admit = %+v, want one task and 70 remaining", usage)
	}
}

func TestChargeShortfallThrottlesWithoutNegativeBudget(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-1", 20, 30, 1000)

	if err := g.Charge("task-1", 50); err != nil {
		t.Fatalf("Charge 50 failed: %v", err)
	}
	usage, err := g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage failed: %v", err)
	}
	if usage.RemainingMs != 20 {
		t.Fatalf("remaining after charge = %d, want 20", usage.RemainingMs)
	}
	if err := g.Charge("task-1", 60); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("over charge error = %v, want ErrBudgetExhausted", err)
	}
	usage, err = g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage after failed charge failed: %v", err)
	}
	if usage.RemainingMs != 20 {
		t.Fatalf("remaining after failed charge = %d, want unchanged 20", usage.RemainingMs)
	}
	state, err := g.TaskState("task-1")
	if err != nil {
		t.Fatalf("TaskState failed: %v", err)
	}
	if state != impl.RtThrottled {
		t.Fatalf("task state = %q, want throttled", state)
	}
}

func TestNextPeriodRefillsAndRecoversThrottledTask(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-1", 20, 120, 1000)

	usage, err := g.NextPeriod("rt-a", 2000)
	if err != nil {
		t.Fatalf("NextPeriod failed: %v", err)
	}
	if usage.RemainingMs != 100 || usage.Throttled != 0 {
		t.Fatalf("usage after refill = %+v, want full budget and no throttled task", usage)
	}
	state, err := g.TaskState("task-1")
	if err != nil {
		t.Fatalf("TaskState failed: %v", err)
	}
	if state != impl.RtRunnable {
		t.Fatalf("task state after refill = %q, want runnable", state)
	}
}

func TestNextPeriodRejectsBeforeElapsed(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-1", 20, 10, 1000)

	if _, err := g.NextPeriod("rt-a", 1500); !errors.Is(err, impl.ErrPeriodNotElapsed) {
		t.Fatalf("early refill error = %v, want ErrPeriodNotElapsed", err)
	}
	usage, err := g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage failed: %v", err)
	}
	if usage.RemainingMs != 90 {
		t.Fatalf("remaining after early refill = %d, want 90", usage.RemainingMs)
	}
}

func TestExitTaskFreesTaskSlot(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 2})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-1", 10, 10, 1000)
	admitRt(t, g, "task-2", 10, 10, 1000)
	if _, err := g.Admit(impl.TaskSpec{TaskID: "task-3", Group: "rt-a", Priority: 10}, 10, 1000); !errors.Is(err, impl.ErrTaskLimit) {
		t.Fatalf("third task error = %v, want ErrTaskLimit", err)
	}

	if err := g.ExitTask("task-1"); err != nil {
		t.Fatalf("ExitTask failed: %v", err)
	}
	admitRt(t, g, "task-3", 10, 10, 1000)
	state, err := g.TaskState("task-1")
	if err != nil {
		t.Fatalf("TaskState exited failed: %v", err)
	}
	if state != impl.RtExited {
		t.Fatalf("exited task state = %q, want %q", state, impl.RtExited)
	}
	if st := g.Stats(); st.Tasks != 2 || st.Runnable != 2 {
		t.Fatalf("stats after exit = %+v, want two runnable tasks", st)
	}
}

func TestConcurrentAdmitNeverOverdrawsBudget(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())

	var mu sync.Mutex
	admitted := 0
	throttled := 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			d, err := g.Admit(impl.TaskSpec{TaskID: "task-" + string(rune('a'+idx)), Group: "rt-a", Priority: 10}, 20, 1000)
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if d.Admitted {
				admitted++
			}
			if d.Throttled {
				throttled++
			}
		}(i)
	}
	wg.Wait()

	if admitted != 5 || throttled != 3 {
		t.Fatalf("concurrent admits = %d admitted / %d throttled, want 5 / 3", admitted, throttled)
	}
	usage, err := g.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("GroupUsage failed: %v", err)
	}
	if usage.RemainingMs != 0 || usage.Tasks != 8 {
		t.Fatalf("usage after concurrent admits = %+v, want zero remaining and 8 tasks", usage)
	}
}

func TestSnapshotRestorePreservesGroupsAndTasks(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-1", 10, 10, 1000)
	admitRt(t, g, "task-2", 10, 200, 1000)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRtRuntimeGuard(impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	usage, err := restored.GroupUsage("rt-a")
	if err != nil {
		t.Fatalf("restored GroupUsage failed: %v", err)
	}
	if usage.Tenant != "tenant-a" || usage.Tasks != 2 {
		t.Fatalf("restored usage = %+v, want tenant-a with two tasks", usage)
	}
	for taskID, want := range map[string]string{"task-1": impl.RtRunnable, "task-2": impl.RtThrottled} {
		state, err := restored.TaskState(taskID)
		if err != nil {
			t.Fatalf("restored TaskState(%s) failed: %v", taskID, err)
		}
		if state != want {
			t.Fatalf("restored task %s state = %q, want %q", taskID, state, want)
		}
	}
	if st := restored.Stats(); st.Groups != 1 || st.Tasks != 2 || st.Throttled != 1 {
		t.Fatalf("restored stats = %+v, want one group with one throttled task", st)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	g := newRtGuard(t, impl.GuardConfig{MaxGroupsPerNode: 4, MaxTasksPerGroup: 8})
	registerRt(t, g, rtBudget())
	admitRt(t, g, "task-1", 10, 10, 1000)

	err := g.Restore([]byte("{\"groups\": nope"))
	if !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	usage, usageErr := g.GroupUsage("rt-a")
	if usageErr != nil {
		t.Fatalf("GroupUsage after failed restore failed: %v", usageErr)
	}
	if usage.Tasks != 1 || usage.RemainingMs != 90 {
		t.Fatalf("usage after failed restore = %+v, want one task and 90 remaining", usage)
	}
}
