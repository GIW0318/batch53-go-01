package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-sys-virt-05"
)

var powerBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newPowerArbiter(t *testing.T, cfg impl.PowerConfig) *impl.VmPowerArbiter {
	t.Helper()
	if cfg.HostCapacity == 0 {
		cfg.HostCapacity = 4
	}
	if cfg.GracePeriod == 0 {
		cfg.GracePeriod = 30 * time.Second
	}
	if cfg.MaxVMs == 0 {
		cfg.MaxVMs = 8
	}
	if cfg.MaxGenerations == 0 {
		cfg.MaxGenerations = 100
	}
	if cfg.MaxTransitions == 0 {
		cfg.MaxTransitions = 64
	}
	arbiter, err := impl.NewVmPowerArbiter(cfg)
	if err != nil {
		t.Fatalf("NewVmPowerArbiter failed: %v", err)
	}
	arbiter.SetNow(powerBase)
	return arbiter
}

func mustRegisterVM(t *testing.T, arbiter *impl.VmPowerArbiter, vmID string) impl.VMRecord {
	t.Helper()
	record, err := arbiter.Register(vmID)
	if err != nil {
		t.Fatalf("Register(%s) failed: %v", vmID, err)
	}
	return record
}

func mustStartVM(t *testing.T, arbiter *impl.VmPowerArbiter, vmID string) impl.PowerOp {
	t.Helper()
	op, err := arbiter.Start(vmID)
	if err != nil {
		t.Fatalf("Start(%s) failed: %v", vmID, err)
	}
	return op
}

func mustRunVM(t *testing.T, arbiter *impl.VmPowerArbiter, vmID string) impl.PowerOp {
	t.Helper()
	mustRegisterVM(t, arbiter, vmID)
	op := mustStartVM(t, arbiter, vmID)
	if _, err := arbiter.Confirm(op.ID); err != nil {
		t.Fatalf("Confirm start failed: %v", err)
	}
	return op
}

func TestNewArbiterValidatesConfig(t *testing.T) {
	cases := []impl.PowerConfig{
		{},
		{HostCapacity: 4, GracePeriod: 0, MaxVMs: 4, MaxGenerations: 8, MaxTransitions: 8},
		{HostCapacity: 4, GracePeriod: time.Second, MaxVMs: 0, MaxGenerations: 8, MaxTransitions: 8},
		{HostCapacity: 4, GracePeriod: time.Second, MaxVMs: 4, MaxGenerations: 0, MaxTransitions: 8},
	}
	for i, cfg := range cases {
		if _, err := impl.NewVmPowerArbiter(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d: error = %v, want ErrInvalidConfig", i, err)
		}
	}
}

func TestRegisterCreatesOffVM(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	record := mustRegisterVM(t, arbiter, "vm-1")
	if record.ID != "vm-1" || record.State != impl.PowerOff || record.Generation != 0 || record.Reserved {
		t.Fatalf("record = %+v, want off gen 0 unreserved", record)
	}
	stats := arbiter.Stats()
	if stats.VMs != 1 || stats.Running != 0 || stats.Reserved != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	if _, err := arbiter.Register("vm-1"); !errors.Is(err, impl.ErrVMExists) {
		t.Fatalf("duplicate register error = %v, want ErrVMExists", err)
	}
	if _, err := arbiter.Register("  "); !errors.Is(err, impl.ErrInvalidVM) {
		t.Fatalf("blank id error = %v, want ErrInvalidVM", err)
	}
}

func TestStartReservesAndEntersStarting(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRegisterVM(t, arbiter, "vm-1")
	op, err := arbiter.Start("vm-1")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if op.ID == "" || op.VMID != "vm-1" || op.Kind != impl.OpStart || op.State != impl.OpPending {
		t.Fatalf("op = %+v", op)
	}
	if op.Generation != 1 {
		t.Fatalf("op generation = %d, want 1", op.Generation)
	}
	record, err := arbiter.State("vm-1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if record.State != impl.PowerStarting || !record.Reserved {
		t.Fatalf("record = %+v, want starting reserved", record)
	}
	if pending, ok := arbiter.PendingOp("vm-1"); !ok || pending.ID != op.ID {
		t.Fatalf("pending op = %+v ok=%v", pending, ok)
	}
	stats := arbiter.Stats()
	if stats.Reserved != 1 || stats.Running != 0 || stats.PendingOps != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestDuplicateStartReturnsCurrentOp(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRegisterVM(t, arbiter, "vm-1")
	first := mustStartVM(t, arbiter, "vm-1")
	second, err := arbiter.Start("vm-1")
	if !errors.Is(err, impl.ErrOpInProgress) {
		t.Fatalf("second start error = %v, want ErrOpInProgress", err)
	}
	if second.ID != first.ID {
		t.Fatalf("second op id = %s, want %s", second.ID, first.ID)
	}
	record, err := arbiter.State("vm-1")
	if err != nil || record.State != impl.PowerStarting {
		t.Fatalf("state = %+v err=%v, want starting", record, err)
	}
	if got := arbiter.Stats().PendingOps; got != 1 {
		t.Fatalf("pending ops = %d, want 1", got)
	}
}

func TestConfirmStartMovesToRunning(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRegisterVM(t, arbiter, "vm-1")
	op := mustStartVM(t, arbiter, "vm-1")
	record, err := arbiter.Confirm(op.ID)
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if record.State != impl.PowerRunning || !record.Reserved || record.Generation != 1 {
		t.Fatalf("record = %+v, want running reserved gen 1", record)
	}
	if _, ok := arbiter.PendingOp("vm-1"); ok {
		t.Fatal("pending operation survived confirm")
	}
	stats := arbiter.Stats()
	if stats.Running != 1 || stats.Reserved != 1 || stats.PendingOps != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestStartRejectedFromRunning(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRunVM(t, arbiter, "vm-1")
	if _, err := arbiter.Start("vm-1"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("start running error = %v, want ErrInvalidState", err)
	}
	if _, err := arbiter.Start("missing"); !errors.Is(err, impl.ErrVMNotFound) {
		t.Fatalf("start missing error = %v, want ErrVMNotFound", err)
	}
}

func TestConfirmUnknownOperation(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRegisterVM(t, arbiter, "vm-1")
	if _, err := arbiter.Confirm("op-missing"); !errors.Is(err, impl.ErrOpNotFound) {
		t.Fatalf("unknown confirm error = %v, want ErrOpNotFound", err)
	}
	op := mustStartVM(t, arbiter, "vm-1")
	if _, err := arbiter.Confirm(op.ID); err != nil {
		t.Fatalf("first confirm failed: %v", err)
	}
	if _, err := arbiter.Confirm(op.ID); !errors.Is(err, impl.ErrOpNotFound) {
		t.Fatalf("second confirm error = %v, want ErrOpNotFound", err)
	}
}

func TestPauseResumeKeepsReservation(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRunVM(t, arbiter, "vm-1")

	pauseOp, err := arbiter.Pause("vm-1")
	if err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	if pauseOp.Kind != impl.OpPause || pauseOp.State != impl.OpPending {
		t.Fatalf("pause op = %+v", pauseOp)
	}
	record, err := arbiter.State("vm-1")
	if err != nil || record.State != impl.PowerPausing || !record.Reserved {
		t.Fatalf("pausing record = %+v err=%v", record, err)
	}
	record, err = arbiter.Confirm(pauseOp.ID)
	if err != nil {
		t.Fatalf("Confirm pause failed: %v", err)
	}
	if record.State != impl.PowerPaused || !record.Reserved {
		t.Fatalf("paused record = %+v, want paused reserved", record)
	}
	if stats := arbiter.Stats(); stats.Paused != 1 || stats.Reserved != 1 || stats.Running != 0 {
		t.Fatalf("stats after pause = %+v", stats)
	}

	resumeOp, err := arbiter.Resume("vm-1")
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if resumeOp.Kind != impl.OpResume || resumeOp.State != impl.OpApplied {
		t.Fatalf("resume op = %+v", resumeOp)
	}
	record, err = arbiter.State("vm-1")
	if err != nil || record.State != impl.PowerRunning || !record.Reserved {
		t.Fatalf("record after resume = %+v err=%v", record, err)
	}
	if stats := arbiter.Stats(); stats.Running != 1 || stats.Paused != 0 {
		t.Fatalf("stats after resume = %+v", stats)
	}
}

func TestResetBumpsGeneration(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRunVM(t, arbiter, "vm-1")
	op, err := arbiter.Reset("vm-1")
	if err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if op.Kind != impl.OpReset || op.State != impl.OpApplied {
		t.Fatalf("reset op = %+v", op)
	}
	record, err := arbiter.State("vm-1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if record.State != impl.PowerRunning || record.Generation != 2 || !record.Reserved {
		t.Fatalf("record after reset = %+v, want running gen 2", record)
	}
}

func TestSuspendReleasesCapacity(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRunVM(t, arbiter, "vm-1")

	suspendOp, err := arbiter.Suspend("vm-1")
	if err != nil {
		t.Fatalf("Suspend failed: %v", err)
	}
	if suspendOp.Kind != impl.OpSuspend || suspendOp.State != impl.OpPending {
		t.Fatalf("suspend op = %+v", suspendOp)
	}
	record, err := arbiter.State("vm-1")
	if err != nil || record.State != impl.PowerSuspending || !record.Reserved {
		t.Fatalf("suspending record = %+v err=%v", record, err)
	}
	record, err = arbiter.Confirm(suspendOp.ID)
	if err != nil {
		t.Fatalf("Confirm suspend failed: %v", err)
	}
	if record.State != impl.PowerSuspended || record.Reserved || record.SuspendedGeneration != 1 {
		t.Fatalf("suspended record = %+v, want suspended gen 1 unreserved", record)
	}
	stats := arbiter.Stats()
	if stats.Suspended != 1 || stats.Reserved != 0 || stats.Running != 0 {
		t.Fatalf("stats after suspend = %+v", stats)
	}
}

func TestRestoreSuspendedWithMatchingGeneration(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRunVM(t, arbiter, "vm-1")
	suspendOp, err := arbiter.Suspend("vm-1")
	if err != nil {
		t.Fatalf("Suspend failed: %v", err)
	}
	if _, err := arbiter.Confirm(suspendOp.ID); err != nil {
		t.Fatalf("Confirm suspend failed: %v", err)
	}

	restoreOp, err := arbiter.RestoreSuspended("vm-1", 1)
	if err != nil {
		t.Fatalf("RestoreSuspended failed: %v", err)
	}
	if restoreOp.Kind != impl.OpRestore || restoreOp.State != impl.OpPending || restoreOp.Generation != 1 {
		t.Fatalf("restore op = %+v", restoreOp)
	}
	record, err := arbiter.State("vm-1")
	if err != nil || record.State != impl.PowerStarting || !record.Reserved {
		t.Fatalf("restoring record = %+v err=%v", record, err)
	}
	record, err = arbiter.Confirm(restoreOp.ID)
	if err != nil {
		t.Fatalf("Confirm restore failed: %v", err)
	}
	if record.State != impl.PowerRunning || record.Generation != 1 || !record.Reserved {
		t.Fatalf("record after restore = %+v", record)
	}
}

func TestShutdownConfirmStopsAndReleases(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRunVM(t, arbiter, "vm-1")
	op, err := arbiter.RequestShutdown("vm-1")
	if err != nil {
		t.Fatalf("RequestShutdown failed: %v", err)
	}
	if op.Kind != impl.OpShutdown || op.State != impl.OpPending {
		t.Fatalf("shutdown op = %+v", op)
	}
	if !op.Deadline.Equal(powerBase.Add(30 * time.Second)) {
		t.Fatalf("deadline = %v, want %v", op.Deadline, powerBase.Add(30*time.Second))
	}
	record, err := arbiter.State("vm-1")
	if err != nil || record.State != impl.PowerStopping || !record.Reserved {
		t.Fatalf("stopping record = %+v err=%v", record, err)
	}
	record, err = arbiter.Confirm(op.ID)
	if err != nil {
		t.Fatalf("Confirm shutdown failed: %v", err)
	}
	if record.State != impl.PowerOff || record.Reserved {
		t.Fatalf("record after shutdown = %+v, want off unreserved", record)
	}
	if stats := arbiter.Stats(); stats.Running != 0 || stats.Reserved != 0 {
		t.Fatalf("stats after shutdown = %+v", stats)
	}
}

func TestForceOffFromRunning(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	startOp := mustRunVM(t, arbiter, "vm-1")
	op, err := arbiter.ForceOff("vm-1")
	if err != nil {
		t.Fatalf("ForceOff failed: %v", err)
	}
	if op.Kind != impl.OpForceOff || op.State != impl.OpApplied {
		t.Fatalf("force off op = %+v", op)
	}
	record, err := arbiter.State("vm-1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if record.State != impl.PowerOff || record.Reserved || record.Generation != 1 {
		t.Fatalf("record after force off = %+v", record)
	}
	if record.Generation != startOp.Generation {
		t.Fatalf("force off changed generation from %d to %d", startOp.Generation, record.Generation)
	}
}

func TestSnapshotRestoreFailsTransitional(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRegisterVM(t, arbiter, "vm-1")
	op := mustStartVM(t, arbiter, "vm-1")
	if op.State != impl.OpPending {
		t.Fatalf("op state = %q, want pending", op.State)
	}
	data, err := arbiter.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newPowerArbiter(t, impl.PowerConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	record, err := restored.State("vm-1")
	if err != nil {
		t.Fatalf("State after restore failed: %v", err)
	}
	if record.State != impl.PowerFailed || record.Reserved {
		t.Fatalf("restored transitional record = %+v, want failed unreserved", record)
	}
	if _, ok := restored.PendingOp("vm-1"); ok {
		t.Fatal("restored pending operation survived")
	}
	if got := restored.Stats().Reserved; got != 0 {
		t.Fatalf("restored reserved = %d, want 0", got)
	}
	reopened, err := restored.Start("vm-1")
	if err != nil {
		t.Fatalf("Start after failed restore state failed: %v", err)
	}
	if reopened.Kind != impl.OpStart {
		t.Fatalf("reopened op = %+v", reopened)
	}
}

func TestConcurrentStartYieldsSingleOperation(t *testing.T) {
	arbiter := newPowerArbiter(t, impl.PowerConfig{})
	mustRegisterVM(t, arbiter, "vm-1")

	const workers = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	opIDs := make(map[string]int)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			op, err := arbiter.Start("vm-1")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if !errors.Is(err, impl.ErrOpInProgress) {
					t.Errorf("unexpected start error: %v", err)
				}
				if op.ID != "" {
					opIDs[op.ID]++
				}
				return
			}
			accepted++
			if op.ID == "" {
				t.Error("accepted op has empty id")
			}
			opIDs[op.ID]++
		}()
	}
	wg.Wait()

	if accepted != 1 {
		t.Fatalf("accepted starts = %d, want 1", accepted)
	}
	if len(opIDs) != 1 {
		t.Fatalf("distinct operations = %v, want exactly one", opIDs)
	}
	record, err := arbiter.State("vm-1")
	if err != nil || record.State != impl.PowerStarting || !record.Reserved {
		t.Fatalf("state = %+v err=%v, want starting reserved", record, err)
	}
	if got := arbiter.Stats().Reserved; got != 1 {
		t.Fatalf("reserved = %d, want 1", got)
	}
}
