package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-infra-sre2-05"
)

var changeNow = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

func arbiterCfg() impl.ArbiterConfig {
	return impl.ArbiterConfig{
		MaxResourcesPerChange: 4,
		MaxQueueLength:        16,
		MaxClosureDepth:       4,
		QueueTimeout:          30 * time.Minute,
	}
}

func exclusiveResource(id string) impl.Resource {
	return impl.Resource{ID: id, Exclusive: true}
}

func mustSubmit(t *testing.T, a *impl.ChangeConflictArbiter, spec impl.ChangeSpec) impl.Change {
	t.Helper()
	ch, err := a.Submit(spec)
	if err != nil {
		t.Fatalf("Submit(%s) failed: %v", spec.ID, err)
	}
	return ch
}

func mustChangeState(t *testing.T, a *impl.ChangeConflictArbiter, id string) impl.Change {
	t.Helper()
	ch, err := a.StateOf(id)
	if err != nil {
		t.Fatalf("StateOf(%s) failed: %v", id, err)
	}
	return ch
}

func TestSubmitQueuesChange(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	ch := mustSubmit(t, a, impl.ChangeSpec{
		ID:          "chg-1",
		Owner:       "alice",
		Priority:    3,
		Resources:   []impl.Resource{exclusiveResource("db")},
		SubmittedAt: changeNow,
	})
	if ch.State != impl.ChangeQueued || len(ch.Resources) != 1 || ch.Resources[0].ID != "db" {
		t.Fatalf("change = %+v, want a queued change holding db", ch)
	}
	stats := a.Stats()
	if stats.Total != 1 || stats.Queued != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one queued change", stats)
	}
	queue := a.Queue()
	if len(queue) != 1 || queue[0].ChangeID != "chg-1" || queue[0].State != impl.ChangeQueued {
		t.Fatalf("queue = %+v, want chg-1 queued", queue)
	}
}

func TestSubmitRejectsDuplicateAndInvalid(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{
		ID:          "chg-1",
		Owner:       "alice",
		Resources:   []impl.Resource{exclusiveResource("db")},
		SubmittedAt: changeNow,
	})

	if _, err := a.Submit(impl.ChangeSpec{
		ID:          "chg-1",
		Owner:       "bob",
		Resources:   []impl.Resource{exclusiveResource("cache")},
		SubmittedAt: changeNow,
	}); !errors.Is(err, impl.ErrDuplicateChange) {
		t.Fatalf("duplicate submit error = %v, want ErrDuplicateChange", err)
	}
	if _, err := a.Submit(impl.ChangeSpec{
		ID:          "chg-2",
		Owner:       " ",
		Resources:   []impl.Resource{},
		SubmittedAt: changeNow,
	}); !errors.Is(err, impl.ErrInvalidChange) {
		t.Fatalf("blank owner error = %v, want ErrInvalidChange", err)
	}
}

func TestSubmitRejectsUnknownDependency(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	_, err := a.Submit(impl.ChangeSpec{
		ID:          "chg-1",
		Owner:       "alice",
		Resources:   []impl.Resource{},
		DependsOn:   []string{"ghost"},
		SubmittedAt: changeNow,
	})
	if !errors.Is(err, impl.ErrUnknownChange) {
		t.Fatalf("unknown dependency error = %v, want ErrUnknownChange", err)
	}
	if stats := a.Stats(); stats.Total != 0 {
		t.Fatalf("total = %d, want no accepted change", stats.Total)
	}
}

func TestClosureIncludesTransitiveDependencies(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "b", Owner: "alice", Resources: []impl.Resource{}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "a", Owner: "alice", Resources: []impl.Resource{}, DependsOn: []string{"b"}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "c", Owner: "alice", Resources: []impl.Resource{}, DependsOn: []string{"a"}, SubmittedAt: changeNow})

	closure, err := a.Closure("c")
	if err != nil {
		t.Fatalf("Closure failed: %v", err)
	}
	if len(closure) != 2 || closure[0] != "a" || closure[1] != "b" {
		t.Fatalf("closure = %v, want [a b]", closure)
	}
}

func TestCompleteRequiresActiveChange(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{}, SubmittedAt: changeNow})

	if _, err := a.Complete("chg-1", changeNow.Add(time.Minute)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("complete queued error = %v, want ErrInvalidState", err)
	}
	if ch := mustChangeState(t, a, "chg-1"); ch.State != impl.ChangeQueued {
		t.Fatalf("change = %+v, want still queued", ch)
	}
}

func TestActivateRequiresDependenciesCompleted(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "base", Owner: "alice", Resources: []impl.Resource{}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "next", Owner: "alice", Resources: []impl.Resource{}, DependsOn: []string{"base"}, SubmittedAt: changeNow})

	if _, err := a.Activate("next", changeNow.Add(time.Minute)); !errors.Is(err, impl.ErrDependencyPending) {
		t.Fatalf("activate with queued dependency error = %v, want ErrDependencyPending", err)
	}
	if ch := mustChangeState(t, a, "next"); ch.State != impl.ChangeQueued {
		t.Fatalf("change = %+v, want still queued", ch)
	}
}

func TestExclusiveConflictBlocksActivation(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-2", Owner: "bob", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	if _, err := a.Activate("chg-1", changeNow.Add(time.Minute)); err != nil {
		t.Fatalf("Activate chg-1 failed: %v", err)
	}

	conflicts, err := a.Conflicts("chg-2")
	if err != nil {
		t.Fatalf("Conflicts failed: %v", err)
	}
	if len(conflicts) != 1 || conflicts[0].HolderID != "chg-1" || conflicts[0].ResourceID != "db" {
		t.Fatalf("conflicts = %+v, want db held by chg-1", conflicts)
	}
	if _, err := a.Activate("chg-2", changeNow.Add(2*time.Minute)); !errors.Is(err, impl.ErrResourceConflict) {
		t.Fatalf("conflicting activate error = %v, want ErrResourceConflict", err)
	}
	if ch := mustChangeState(t, a, "chg-2"); ch.State != impl.ChangeQueued {
		t.Fatalf("chg-2 = %+v, want still queued", ch)
	}
}

func TestEmptyResourceSetActivatesWithoutConflict(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{}, SubmittedAt: changeNow})

	ch, err := a.Activate("chg-1", changeNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if ch.State != impl.ChangeActive {
		t.Fatalf("change = %+v, want active", ch)
	}
	conflicts, err := a.Conflicts("chg-1")
	if err != nil {
		t.Fatalf("Conflicts failed: %v", err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("conflicts = %+v, want none", conflicts)
	}
}

func TestCompleteReleasesReservation(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-2", Owner: "bob", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	if _, err := a.Activate("chg-1", changeNow.Add(time.Minute)); err != nil {
		t.Fatalf("Activate chg-1 failed: %v", err)
	}
	done, err := a.Complete("chg-1", changeNow.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if done.State != impl.ChangeCompleted {
		t.Fatalf("change = %+v, want completed", done)
	}
	if _, err := a.Activate("chg-2", changeNow.Add(3*time.Minute)); err != nil {
		t.Fatalf("Activate chg-2 after release failed: %v", err)
	}
}

func TestAbortReleasesReservation(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-2", Owner: "bob", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	if _, err := a.Activate("chg-1", changeNow.Add(time.Minute)); err != nil {
		t.Fatalf("Activate chg-1 failed: %v", err)
	}

	aborted, err := a.Abort("chg-1", "rollback requested")
	if err != nil {
		t.Fatalf("Abort failed: %v", err)
	}
	if aborted.State != impl.ChangeAborted {
		t.Fatalf("change = %+v, want aborted", aborted)
	}
	conflicts, err := a.Conflicts("chg-2")
	if err != nil {
		t.Fatalf("Conflicts failed: %v", err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("conflicts after abort = %+v, want none", conflicts)
	}
	if _, err := a.Activate("chg-2", changeNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("Activate after abort failed: %v", err)
	}
}

func TestQueueOrdersByEmergencyAndPriority(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "low", Owner: "alice", Priority: 1, Resources: []impl.Resource{}, SubmittedAt: changeNow.Add(2 * time.Minute)})
	mustSubmit(t, a, impl.ChangeSpec{ID: "high", Owner: "alice", Priority: 5, Resources: []impl.Resource{}, SubmittedAt: changeNow.Add(time.Minute)})
	mustSubmit(t, a, impl.ChangeSpec{ID: "urgent", Owner: "alice", Priority: 0, Emergency: true, Resources: []impl.Resource{}, SubmittedAt: changeNow.Add(3 * time.Minute)})

	queue := a.Queue()
	want := []string{"urgent", "high", "low"}
	if len(queue) != len(want) {
		t.Fatalf("queue = %+v, want three entries", queue)
	}
	for i, id := range want {
		if queue[i].ChangeID != id {
			t.Fatalf("queue[%d] = %s, want %s", i, queue[i].ChangeID, id)
		}
	}
}

func TestQueueTimeoutMovesToManual(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{}, SubmittedAt: changeNow})

	if expired := a.Expire(changeNow.Add(31 * time.Minute)); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	ch := mustChangeState(t, a, "chg-1")
	if ch.State != impl.ChangeManual {
		t.Fatalf("change = %+v, want manual handling", ch)
	}
	if stats := a.Stats(); stats.Manual != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one manual change and nothing active", stats)
	}
	if _, err := a.Activate("chg-1", changeNow.Add(32*time.Minute)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("activate timed out change error = %v, want ErrInvalidState", err)
	}
}

func TestResourceQueueAndClosureLimits(t *testing.T) {
	resourceCfg := arbiterCfg()
	resourceCfg.MaxResourcesPerChange = 2
	a := impl.NewChangeConflictArbiter(resourceCfg)
	_, err := a.Submit(impl.ChangeSpec{
		ID:          "chg-1",
		Owner:       "alice",
		Resources:   []impl.Resource{exclusiveResource("a"), exclusiveResource("b"), exclusiveResource("c")},
		SubmittedAt: changeNow,
	})
	if !errors.Is(err, impl.ErrTooManyResources) {
		t.Fatalf("resource limit error = %v, want ErrTooManyResources", err)
	}

	queueCfg := arbiterCfg()
	queueCfg.MaxQueueLength = 1
	b := impl.NewChangeConflictArbiter(queueCfg)
	mustSubmit(t, b, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{}, SubmittedAt: changeNow})
	if _, err := b.Submit(impl.ChangeSpec{ID: "chg-2", Owner: "bob", Resources: []impl.Resource{}, SubmittedAt: changeNow}); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("queue limit error = %v, want ErrQueueFull", err)
	}

	depthCfg := arbiterCfg()
	depthCfg.MaxClosureDepth = 2
	c := impl.NewChangeConflictArbiter(depthCfg)
	mustSubmit(t, c, impl.ChangeSpec{ID: "base", Owner: "alice", Resources: []impl.Resource{}, SubmittedAt: changeNow})
	mustSubmit(t, c, impl.ChangeSpec{ID: "lvl1", Owner: "alice", Resources: []impl.Resource{}, DependsOn: []string{"base"}, SubmittedAt: changeNow})
	mustSubmit(t, c, impl.ChangeSpec{ID: "lvl2", Owner: "alice", Resources: []impl.Resource{}, DependsOn: []string{"lvl1"}, SubmittedAt: changeNow})
	if _, err := c.Submit(impl.ChangeSpec{ID: "lvl3", Owner: "alice", Resources: []impl.Resource{}, DependsOn: []string{"lvl2"}, SubmittedAt: changeNow}); !errors.Is(err, impl.ErrClosureDepth) {
		t.Fatalf("closure depth error = %v, want ErrClosureDepth", err)
	}
}

func TestConcurrentActivateSingleWinner(t *testing.T) {
	a := impl.NewChangeConflictArbiter(arbiterCfg())
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-1", Owner: "alice", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "chg-2", Owner: "bob", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})

	var wg sync.WaitGroup
	var mu sync.Mutex
	success, conflicts := 0, 0
	for _, id := range []string{"chg-1", "chg-2"} {
		wg.Add(1)
		go func(changeID string) {
			defer wg.Done()
			_, err := a.Activate(changeID, changeNow.Add(time.Minute))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				success++
			case errors.Is(err, impl.ErrResourceConflict):
				conflicts++
			}
		}(id)
	}
	wg.Wait()
	if success != 1 || conflicts != 1 {
		t.Fatalf("success = %d conflicts = %d, want 1 and 1", success, conflicts)
	}
	active := 0
	for _, id := range []string{"chg-1", "chg-2"} {
		if mustChangeState(t, a, id).State == impl.ChangeActive {
			active++
		}
	}
	if active != 1 {
		t.Fatalf("active changes = %d, want 1", active)
	}
}

func TestSnapshotRestoreKeepsReservationsAndQueue(t *testing.T) {
	cfg := arbiterCfg()
	a := impl.NewChangeConflictArbiter(cfg)
	mustSubmit(t, a, impl.ChangeSpec{ID: "active", Owner: "alice", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "waiter", Owner: "bob", Resources: []impl.Resource{exclusiveResource("db")}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "urgent", Owner: "carol", Priority: 9, Resources: []impl.Resource{exclusiveResource("cache")}, SubmittedAt: changeNow})
	mustSubmit(t, a, impl.ChangeSpec{ID: "cancelled", Owner: "dave", Resources: []impl.Resource{exclusiveResource("queue")}, SubmittedAt: changeNow})
	if _, err := a.Activate("active", changeNow.Add(time.Minute)); err != nil {
		t.Fatalf("Activate active failed: %v", err)
	}
	if _, err := a.Abort("cancelled", "withdrawn"); err != nil {
		t.Fatalf("Abort cancelled failed: %v", err)
	}
	snap, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewChangeConflictArbiter(cfg)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if ch := mustChangeState(t, restored, "active"); ch.State != impl.ChangeActive {
		t.Fatalf("active = %+v, want active", ch)
	}
	if ch := mustChangeState(t, restored, "cancelled"); ch.State != impl.ChangeAborted {
		t.Fatalf("cancelled = %+v, want aborted", ch)
	}
	stats := restored.Stats()
	if stats.Active != 1 || stats.Queued != 2 || stats.Aborted != 1 {
		t.Fatalf("stats = %+v, want 1 active, 2 queued and 1 aborted", stats)
	}
	queue := restored.Queue()
	if len(queue) != 2 || queue[0].ChangeID != "urgent" || queue[1].ChangeID != "waiter" {
		t.Fatalf("queue = %+v, want urgent then waiter", queue)
	}
	conflicts, err := restored.Conflicts("waiter")
	if err != nil || len(conflicts) != 1 || conflicts[0].HolderID != "active" {
		t.Fatalf("conflicts = %+v/%v, want db held by active", conflicts, err)
	}
	if _, err := restored.Complete("active", changeNow.Add(2*time.Minute)); err != nil {
		t.Fatalf("Complete after restore failed: %v", err)
	}
	if _, err := restored.Activate("waiter", changeNow.Add(3*time.Minute)); err != nil {
		t.Fatalf("Activate waiter after restore failed: %v", err)
	}
	if _, err := restored.Activate("cancelled", changeNow.Add(4*time.Minute)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("activate aborted change error = %v, want ErrInvalidState", err)
	}
}
