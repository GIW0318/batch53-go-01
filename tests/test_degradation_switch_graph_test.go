package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-infra-sre2-04"
)

var graphNow = time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

func graphConfig() impl.GraphConfig {
	return impl.GraphConfig{
		MaxSwitches:        8,
		MaxDependencyDepth: 5,
		MaxRecoveryWait:    time.Hour,
	}
}

func mustRegisterSwitch(t *testing.T, g *impl.DegradationSwitchGraph, id, owner string) {
	t.Helper()
	if err := g.Register(impl.SwitchSpec{ID: id, Owner: owner}); err != nil {
		t.Fatalf("Register(%s) failed: %v", id, err)
	}
}

func mustAddEdge(t *testing.T, g *impl.DegradationSwitchGraph, dependent, dependency string) {
	t.Helper()
	if err := g.AddDependency(dependent, dependency); err != nil {
		t.Fatalf("AddDependency(%s,%s) failed: %v", dependent, dependency, err)
	}
}

func mustState(t *testing.T, g *impl.DegradationSwitchGraph, id string) impl.Switch {
	t.Helper()
	sw, err := g.StateOf(id)
	if err != nil {
		t.Fatalf("StateOf(%s) failed: %v", id, err)
	}
	return sw
}

func TestRegisterBindsSwitchFields(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	if err := g.Register(impl.SwitchSpec{ID: "db", Owner: "sre", MutexGroup: "storage"}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	sw := mustState(t, g, "db")
	if sw.State != impl.SwitchEnabled || !sw.Healthy || sw.Version != 0 {
		t.Fatalf("switch = %+v, want enabled healthy at version 0", sw)
	}
	if sw.Owner != "sre" || sw.MutexGroup != "storage" {
		t.Fatalf("switch metadata = %+v, want owner sre in storage group", sw)
	}
	if stats := g.Stats(); stats.Switches != 1 {
		t.Fatalf("switches = %d, want 1", stats.Switches)
	}
}

func TestRegisterRejectsDuplicateAndInvalid(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")

	if err := g.Register(impl.SwitchSpec{ID: "app", Owner: "sre"}); !errors.Is(err, impl.ErrDuplicateSwitch) {
		t.Fatalf("duplicate register error = %v, want ErrDuplicateSwitch", err)
	}
	if err := g.Register(impl.SwitchSpec{ID: " ", Owner: "sre"}); !errors.Is(err, impl.ErrInvalidSwitch) {
		t.Fatalf("blank id error = %v, want ErrInvalidSwitch", err)
	}
	if err := g.Register(impl.SwitchSpec{ID: "other", Owner: " "}); !errors.Is(err, impl.ErrInvalidSwitch) {
		t.Fatalf("blank owner error = %v, want ErrInvalidSwitch", err)
	}
}

func TestAddDependencyRequiresRegisteredSwitches(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	if err := g.AddDependency("web", "db"); !errors.Is(err, impl.ErrUnknownSwitch) {
		t.Fatalf("unknown edge error = %v, want ErrUnknownSwitch", err)
	}
	mustRegisterSwitch(t, g, "web", "sre")
	mustRegisterSwitch(t, g, "db", "sre")
	mustAddEdge(t, g, "web", "db")
	if stats := g.Stats(); stats.Edges != 1 {
		t.Fatalf("edges = %d, want 1", stats.Edges)
	}
}

func TestDisablePropagatesDependentsFirst(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	for _, id := range []string{"web", "api", "db"} {
		mustRegisterSwitch(t, g, id, "sre")
	}
	mustAddEdge(t, g, "web", "api")
	mustAddEdge(t, g, "api", "db")

	changes, err := g.Disable("db", "sre")
	if err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	want := []string{"web", "api", "db"}
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v, want %d transitions", changes, len(want))
	}
	for i, id := range want {
		if changes[i].SwitchID != id || changes[i].To != impl.SwitchDisabled || changes[i].Version != 1 {
			t.Fatalf("change %d = %+v, want %s disabled at version 1", i, changes[i], id)
		}
	}
	for _, id := range want {
		if sw := mustState(t, g, id); sw.State != impl.SwitchDisabled || sw.Version != 1 {
			t.Fatalf("switch %s = %+v, want disabled at version 1", id, sw)
		}
	}
}

func TestDisableIsIdempotent(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")

	if changes, err := g.Disable("app", "sre"); err != nil || len(changes) != 1 {
		t.Fatalf("first disable changes = %+v/%v, want one", changes, err)
	}
	changes, err := g.Disable("app", "sre")
	if err != nil {
		t.Fatalf("second disable failed: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("second disable changes = %+v, want none", changes)
	}
	sw := mustState(t, g, "app")
	if sw.State != impl.SwitchDisabled || sw.Version != 1 {
		t.Fatalf("switch = %+v, want disabled at version 1", sw)
	}
}

func TestDisableRequiresOwner(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "alice")

	if _, err := g.Disable("app", "bob"); !errors.Is(err, impl.ErrNotOwner) {
		t.Fatalf("foreign disable error = %v, want ErrNotOwner", err)
	}
	if sw := mustState(t, g, "app"); sw.State != impl.SwitchEnabled || sw.Version != 0 {
		t.Fatalf("switch = %+v, want untouched enabled switch", sw)
	}
}

func TestMutexGroupRejectsSecondDisable(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	for _, id := range []string{"blue", "green"} {
		if err := g.Register(impl.SwitchSpec{ID: id, Owner: "sre", MutexGroup: "deploy"}); err != nil {
			t.Fatalf("Register(%s) failed: %v", id, err)
		}
	}
	if _, err := g.Disable("blue", "sre"); err != nil {
		t.Fatalf("Disable blue failed: %v", err)
	}
	if _, err := g.Disable("green", "sre"); !errors.Is(err, impl.ErrMutexConflict) {
		t.Fatalf("second member disable error = %v, want ErrMutexConflict", err)
	}
	if sw := mustState(t, g, "green"); sw.State != impl.SwitchEnabled {
		t.Fatalf("green = %+v, want still enabled", sw)
	}
}

func TestEnableRequiresUpstreamEnabled(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")
	mustRegisterSwitch(t, g, "db", "sre")
	mustAddEdge(t, g, "app", "db")
	if _, err := g.Disable("db", "sre"); err != nil {
		t.Fatalf("Disable db failed: %v", err)
	}

	if _, err := g.Enable("app", "sre"); !errors.Is(err, impl.ErrUpstreamNotReady) {
		t.Fatalf("enable with disabled upstream error = %v, want ErrUpstreamNotReady", err)
	}
	if sw := mustState(t, g, "app"); sw.State != impl.SwitchDisabled {
		t.Fatalf("app = %+v, want still disabled", sw)
	}
}

func TestEnableRequiresUpstreamHealthy(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")
	mustRegisterSwitch(t, g, "db", "sre")
	mustAddEdge(t, g, "app", "db")
	if _, err := g.Disable("app", "sre"); err != nil {
		t.Fatalf("Disable app failed: %v", err)
	}
	if err := g.SetHealth("db", false); err != nil {
		t.Fatalf("SetHealth failed: %v", err)
	}

	if _, err := g.Enable("app", "sre"); !errors.Is(err, impl.ErrUpstreamNotReady) {
		t.Fatalf("enable with unhealthy upstream error = %v, want ErrUpstreamNotReady", err)
	}
	if err := g.SetHealth("db", true); err != nil {
		t.Fatalf("SetHealth recovery failed: %v", err)
	}
	changes, err := g.Enable("app", "sre")
	if err != nil || len(changes) != 1 || changes[0].To != impl.SwitchEnabled {
		t.Fatalf("enable after health recovery = %+v/%v, want one enable", changes, err)
	}
}

func TestEnableRestoresInDependencyOrder(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")
	mustRegisterSwitch(t, g, "db", "sre")
	mustAddEdge(t, g, "app", "db")
	if _, err := g.Disable("db", "sre"); err != nil {
		t.Fatalf("Disable db failed: %v", err)
	}

	upChanges, err := g.Enable("db", "sre")
	if err != nil || len(upChanges) != 1 {
		t.Fatalf("enable db = %+v/%v, want one change", upChanges, err)
	}
	if upChanges[0].Version != 2 {
		t.Fatalf("db version = %d, want 2", upChanges[0].Version)
	}
	appChanges, err := g.Enable("app", "sre")
	if err != nil || len(appChanges) != 1 {
		t.Fatalf("enable app = %+v/%v, want one change", appChanges, err)
	}
	for _, id := range []string{"app", "db"} {
		sw := mustState(t, g, id)
		if sw.State != impl.SwitchEnabled || sw.Version != 2 {
			t.Fatalf("switch %s = %+v, want enabled at version 2", id, sw)
		}
	}
}

func TestRecoveryWaitLimit(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")
	if _, err := g.Disable("app", "sre"); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}

	if _, err := g.RequestRecovery("app", graphNow, graphNow.Add(2*time.Hour)); !errors.Is(err, impl.ErrRecoveryWaitTooLong) {
		t.Fatalf("long recovery error = %v, want ErrRecoveryWaitTooLong", err)
	}
	req, err := g.RequestRecovery("app", graphNow, graphNow.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("RequestRecovery failed: %v", err)
	}
	if req.SwitchID != "app" || req.Status == "" {
		t.Fatalf("recovery request = %+v, want pending request for app", req)
	}
	if stats := g.Stats(); stats.PendingRecoveries != 1 {
		t.Fatalf("pending recoveries = %d, want 1", stats.PendingRecoveries)
	}
}

func TestRecoverDueEnablesAfterDeadline(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")
	if _, err := g.Disable("app", "sre"); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if _, err := g.RequestRecovery("app", graphNow, graphNow.Add(30*time.Minute)); err != nil {
		t.Fatalf("RequestRecovery failed: %v", err)
	}

	early, err := g.RecoverDue(graphNow.Add(29 * time.Minute))
	if err != nil || len(early) != 0 {
		t.Fatalf("early recovery = %+v/%v, want none", early, err)
	}
	if sw := mustState(t, g, "app"); sw.State != impl.SwitchDisabled {
		t.Fatalf("app = %+v, want still disabled before deadline", sw)
	}
	changes, err := g.RecoverDue(graphNow.Add(31 * time.Minute))
	if err != nil || len(changes) != 1 {
		t.Fatalf("due recovery = %+v/%v, want one change", changes, err)
	}
	if changes[0].To != impl.SwitchEnabled || changes[0].Version != 2 {
		t.Fatalf("recovery change = %+v, want enabled at version 2", changes[0])
	}
	if stats := g.Stats(); stats.PendingRecoveries != 0 {
		t.Fatalf("pending recoveries = %d, want 0", stats.PendingRecoveries)
	}
}

func TestSwitchAndDepthLimits(t *testing.T) {
	small := graphConfig()
	small.MaxSwitches = 2
	g := impl.NewDegradationSwitchGraph(small)
	mustRegisterSwitch(t, g, "s1", "sre")
	mustRegisterSwitch(t, g, "s2", "sre")
	if err := g.Register(impl.SwitchSpec{ID: "s3", Owner: "sre"}); !errors.Is(err, impl.ErrSwitchLimit) {
		t.Fatalf("third switch error = %v, want ErrSwitchLimit", err)
	}

	shallow := graphConfig()
	shallow.MaxDependencyDepth = 2
	h := impl.NewDegradationSwitchGraph(shallow)
	for _, id := range []string{"a", "b", "c", "d"} {
		mustRegisterSwitch(t, h, id, "sre")
	}
	mustAddEdge(t, h, "a", "b")
	mustAddEdge(t, h, "b", "c")
	if err := h.AddDependency("c", "d"); !errors.Is(err, impl.ErrDependencyDepth) {
		t.Fatalf("deep edge error = %v, want ErrDependencyDepth", err)
	}
	if stats := h.Stats(); stats.Edges != 2 {
		t.Fatalf("edges = %d, want 2 after rejected deep edge", stats.Edges)
	}
}

func TestSnapshotRestoreKeepsGraphAndRecovery(t *testing.T) {
	cfg := graphConfig()
	g := impl.NewDegradationSwitchGraph(cfg)
	mustRegisterSwitch(t, g, "app", "sre")
	mustRegisterSwitch(t, g, "db", "sre")
	mustAddEdge(t, g, "app", "db")
	if _, err := g.Disable("db", "sre"); err != nil {
		t.Fatalf("Disable db failed: %v", err)
	}
	if _, err := g.RequestRecovery("db", graphNow, graphNow.Add(30*time.Minute)); err != nil {
		t.Fatalf("RequestRecovery failed: %v", err)
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewDegradationSwitchGraph(cfg)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	for _, id := range []string{"app", "db"} {
		sw := mustState(t, restored, id)
		if sw.State != impl.SwitchDisabled || sw.Version != 1 {
			t.Fatalf("restored switch %s = %+v, want disabled at version 1", id, sw)
		}
	}
	if stats := restored.Stats(); stats.Edges != 1 || stats.PendingRecoveries != 1 {
		t.Fatalf("restored stats = %+v, want one edge and one pending recovery", stats)
	}
	if _, err := restored.RecoverDue(graphNow.Add(31 * time.Minute)); err != nil {
		t.Fatalf("RecoverDue after restore failed: %v", err)
	}
	if _, err := restored.Enable("app", "sre"); err != nil {
		t.Fatalf("Enable app after restored recovery failed: %v", err)
	}
}

func TestConcurrentDisableSameSwitchBumpsVersionOnce(t *testing.T) {
	g := impl.NewDegradationSwitchGraph(graphConfig())
	mustRegisterSwitch(t, g, "app", "sre")

	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			changes, err := g.Disable("app", "sre")
			if err != nil {
				errs <- err
				return
			}
			mu.Lock()
			total += len(changes)
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Disable failed: %v", err)
	}
	if total != 1 {
		t.Fatalf("total transitions = %d, want 1", total)
	}
	sw := mustState(t, g, "app")
	if sw.State != impl.SwitchDisabled || sw.Version != 1 {
		t.Fatalf("switch = %+v, want disabled at version 1", sw)
	}
}
