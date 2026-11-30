package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-data-crawl-03"
)

var gateBase = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)

func newGate(t *testing.T) *impl.RenderReadinessGate {
	t.Helper()
	g := impl.NewRenderReadinessGate(impl.GateConfig{
		MaxPages:            3,
		DefaultQuietWindow:  2 * time.Second,
		DefaultStableWindow: 3 * time.Second,
		DefaultMaxWait:      30 * time.Second,
		DefaultMaxChanges:   10,
	})
	g.SetNow(gateBase)
	return g
}

func pageConfig() impl.PageConfig {
	return impl.PageConfig{
		QuietWindow:  2 * time.Second,
		StableWindow: 3 * time.Second,
		MaxWait:      30 * time.Second,
		MaxChanges:   10,
		IgnoreKinds:  []string{"heartbeat", "longpoll"},
	}
}

func mustBegin(t *testing.T, g *impl.RenderReadinessGate, pageID string) {
	t.Helper()
	if err := g.Begin(pageID, pageConfig()); err != nil {
		t.Fatalf("Begin(%s) failed: %v", pageID, err)
	}
}

func mustState(t *testing.T, g *impl.RenderReadinessGate, pageID string) impl.PageState {
	t.Helper()
	state, err := g.State(pageID)
	if err != nil {
		t.Fatalf("State(%s) failed: %v", pageID, err)
	}
	return state
}

func reached(result impl.ReadinessResult, phase string) bool {
	for _, item := range result.Reached {
		if item == phase {
			return true
		}
	}
	return false
}

func TestBeginRejectsBlankPageID(t *testing.T) {
	g := newGate(t)

	if err := g.Begin("   ", pageConfig()); !errors.Is(err, impl.ErrInvalidPageID) {
		t.Fatalf("blank page error = %v, want ErrInvalidPageID", err)
	}
}

func TestBeginRejectsDuplicatePage(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")

	if err := g.Begin("p1", pageConfig()); !errors.Is(err, impl.ErrDuplicatePage) {
		t.Fatalf("duplicate page error = %v, want ErrDuplicatePage", err)
	}
}

func TestBeginRejectsInvalidQuietWindow(t *testing.T) {
	g := newGate(t)

	negative := pageConfig()
	negative.QuietWindow = -time.Second
	if err := g.Begin("p1", negative); !errors.Is(err, impl.ErrInvalidQuietWindow) {
		t.Fatalf("negative quiet window error = %v, want ErrInvalidQuietWindow", err)
	}
	tooLong := pageConfig()
	tooLong.QuietWindow = 31 * time.Second
	if err := g.Begin("p1", tooLong); !errors.Is(err, impl.ErrInvalidQuietWindow) {
		t.Fatalf("quiet window beyond max wait error = %v, want ErrInvalidQuietWindow", err)
	}
	if err := g.Begin("p1", pageConfig()); err != nil {
		t.Fatalf("Begin with valid window failed: %v", err)
	}
}

func TestBeginEnforcesPageLimit(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")
	mustBegin(t, g, "p2")
	mustBegin(t, g, "p3")

	if err := g.Begin("p4", pageConfig()); !errors.Is(err, impl.ErrPageLimit) {
		t.Fatalf("page limit error = %v, want ErrPageLimit", err)
	}
}

func TestObserveUnknownPageErrors(t *testing.T) {
	g := newGate(t)

	if err := g.ObserveNetwork("ghost", "xhr", gateBase); !errors.Is(err, impl.ErrUnknownPage) {
		t.Fatalf("unknown network page error = %v, want ErrUnknownPage", err)
	}
	if err := g.ObserveMutation("ghost", 1, gateBase); !errors.Is(err, impl.ErrUnknownPage) {
		t.Fatalf("unknown mutation page error = %v, want ErrUnknownPage", err)
	}
	if err := g.MarkHydrated("ghost", gateBase); !errors.Is(err, impl.ErrUnknownPage) {
		t.Fatalf("unknown hydration page error = %v, want ErrUnknownPage", err)
	}
	if _, err := g.Wait("ghost"); !errors.Is(err, impl.ErrUnknownPage) {
		t.Fatalf("unknown wait page error = %v, want ErrUnknownPage", err)
	}
	if _, err := g.Timeout("ghost", "stop"); !errors.Is(err, impl.ErrUnknownPage) {
		t.Fatalf("unknown timeout page error = %v, want ErrUnknownPage", err)
	}
}

func TestObserveRejectsTimeRegression(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")

	if err := g.ObserveNetwork("p1", "xhr", gateBase.Add(time.Second)); err != nil {
		t.Fatalf("ObserveNetwork failed: %v", err)
	}
	if err := g.ObserveNetwork("p1", "xhr", gateBase.Add(500*time.Millisecond)); !errors.Is(err, impl.ErrTimeRegression) {
		t.Fatalf("network regression error = %v, want ErrTimeRegression", err)
	}
	if err := g.ObserveMutation("p1", 1, gateBase.Add(-time.Second)); !errors.Is(err, impl.ErrTimeRegression) {
		t.Fatalf("mutation regression error = %v, want ErrTimeRegression", err)
	}
	if err := g.MarkHydrated("p1", gateBase.Add(-time.Second)); !errors.Is(err, impl.ErrTimeRegression) {
		t.Fatalf("hydration regression error = %v, want ErrTimeRegression", err)
	}
}

func TestMarkHydratedUpdatesState(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")

	state := mustState(t, g, "p1")
	if state.Hydrated || state.Mutations != 0 || state.Phase != impl.PhaseLoading {
		t.Fatalf("initial state = %+v", state)
	}
	if err := g.MarkHydrated("p1", gateBase.Add(4*time.Second)); err != nil {
		t.Fatalf("MarkHydrated failed: %v", err)
	}
	state = mustState(t, g, "p1")
	if !state.Hydrated {
		t.Fatalf("hydrated flag = false after MarkHydrated")
	}
	if !state.HydratedAt.Equal(gateBase.Add(4 * time.Second)) {
		t.Fatalf("hydrated at = %v, want %v", state.HydratedAt, gateBase.Add(4*time.Second))
	}
}

func TestWaitAdvancesStageByStage(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")

	result, err := g.Wait("p1")
	if err != nil {
		t.Fatalf("Wait at start failed: %v", err)
	}
	if result.Ready || result.Phase != impl.PhaseLoading {
		t.Fatalf("wait at start = %+v, want loading", result)
	}

	g.SetNow(gateBase.Add(2 * time.Second))
	result, err = g.Wait("p1")
	if err != nil {
		t.Fatalf("Wait at quiet window failed: %v", err)
	}
	if result.Ready || result.Phase != impl.PhaseNetworkQuiet {
		t.Fatalf("wait at quiet window = %+v, want network_quiet", result)
	}

	g.SetNow(gateBase.Add(4 * time.Second))
	result, err = g.Wait("p1")
	if err != nil {
		t.Fatalf("Wait at stable window failed: %v", err)
	}
	if result.Ready || result.Phase != impl.PhaseDOMStable {
		t.Fatalf("wait at stable window = %+v, want dom_stable", result)
	}
}

func TestWaitReachesReady(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")
	g.SetNow(gateBase.Add(10 * time.Second))
	if err := g.MarkHydrated("p1", gateBase.Add(10*time.Second)); err != nil {
		t.Fatalf("MarkHydrated failed: %v", err)
	}

	result, err := g.Wait("p1")
	if err != nil {
		t.Fatalf("Wait failed: %v", err)
	}
	if !result.Ready || result.Phase != impl.PhaseReady || result.Degraded {
		t.Fatalf("ready result = %+v", result)
	}
	for _, phase := range []string{impl.PhaseNetworkQuiet, impl.PhaseDOMStable, impl.PhaseHydrated} {
		if !reached(result, phase) {
			t.Fatalf("reached stages = %v, missing %s", result.Reached, phase)
		}
	}
}

func TestWaitNotReadyWithoutHydration(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")
	g.SetNow(gateBase.Add(10 * time.Second))

	result, err := g.Wait("p1")
	if err != nil {
		t.Fatalf("Wait failed: %v", err)
	}
	if result.Ready || result.Degraded {
		t.Fatalf("result without hydration = %+v", result)
	}
	if result.Phase != impl.PhaseDOMStable {
		t.Fatalf("phase without hydration = %q, want dom_stable", result.Phase)
	}
}

func TestMutationLimitReturnsError(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")

	if err := g.ObserveMutation("p1", 4, gateBase); err != nil {
		t.Fatalf("first mutation failed: %v", err)
	}
	if err := g.ObserveMutation("p1", 4, gateBase.Add(100*time.Millisecond)); err != nil {
		t.Fatalf("second mutation failed: %v", err)
	}
	if err := g.ObserveMutation("p1", 3, gateBase.Add(200*time.Millisecond)); !errors.Is(err, impl.ErrChangeLimit) {
		t.Fatalf("mutation budget error = %v, want ErrChangeLimit", err)
	}
	state := mustState(t, g, "p1")
	if state.Mutations != 8 {
		t.Fatalf("mutation count = %d, want 8", state.Mutations)
	}
}

func TestTimeoutRequiresReason(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")

	if _, err := g.Timeout("p1", "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank timeout reason error = %v, want ErrReasonRequired", err)
	}
	result, err := g.Timeout("p1", "operator stop")
	if err != nil {
		t.Fatalf("Timeout failed: %v", err)
	}
	if !result.Degraded || result.Ready || result.Phase != impl.PhaseDegraded || result.Reason != "operator stop" {
		t.Fatalf("timeout result = %+v", result)
	}
	state := mustState(t, g, "p1")
	if !state.Terminal || state.Phase != impl.PhaseDegraded || state.Reason != "operator stop" {
		t.Fatalf("state after timeout = %+v", state)
	}
}

func TestReadyIsTerminal(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")
	g.SetNow(gateBase.Add(10 * time.Second))
	if err := g.MarkHydrated("p1", gateBase.Add(10*time.Second)); err != nil {
		t.Fatalf("MarkHydrated failed: %v", err)
	}
	if result, err := g.Wait("p1"); err != nil || !result.Ready {
		t.Fatalf("Wait to ready = (%+v,%v)", result, err)
	}

	if err := g.ObserveNetwork("p1", "xhr", gateBase.Add(11*time.Second)); !errors.Is(err, impl.ErrPageTerminal) {
		t.Fatalf("network after ready error = %v, want ErrPageTerminal", err)
	}
	if err := g.ObserveMutation("p1", 1, gateBase.Add(11*time.Second)); !errors.Is(err, impl.ErrPageTerminal) {
		t.Fatalf("mutation after ready error = %v, want ErrPageTerminal", err)
	}
	if err := g.MarkHydrated("p1", gateBase.Add(11*time.Second)); !errors.Is(err, impl.ErrPageTerminal) {
		t.Fatalf("hydration after ready error = %v, want ErrPageTerminal", err)
	}
	result, err := g.Wait("p1")
	if err != nil || !result.Ready || result.Phase != impl.PhaseReady {
		t.Fatalf("Wait after ready = (%+v,%v)", result, err)
	}
}

func TestQueryOrdersPagesByStart(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")
	g.SetNow(gateBase.Add(time.Second))
	mustBegin(t, g, "p2")
	g.SetNow(gateBase.Add(2 * time.Second))
	mustBegin(t, g, "p3")

	pages := g.Query()
	if len(pages) != 3 {
		t.Fatalf("page count = %d, want 3", len(pages))
	}
	want := []string{"p1", "p2", "p3"}
	for i, pageID := range want {
		if pages[i].PageID != pageID {
			t.Fatalf("pages[%d] = %q, want %q", i, pages[i].PageID, pageID)
		}
		if !pages[i].StartedAt.Equal(gateBase.Add(time.Duration(i) * time.Second)) {
			t.Fatalf("pages[%d] started at = %v", i, pages[i].StartedAt)
		}
	}
}

func TestSnapshotRestoreKeepsReadyPhase(t *testing.T) {
	g := newGate(t)
	mustBegin(t, g, "p1")
	g.SetNow(gateBase.Add(10 * time.Second))
	if err := g.MarkHydrated("p1", gateBase.Add(10*time.Second)); err != nil {
		t.Fatalf("MarkHydrated failed: %v", err)
	}
	if result, err := g.Wait("p1"); err != nil || !result.Ready {
		t.Fatalf("Wait to ready = (%+v,%v)", result, err)
	}

	snapshot, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snapshot) == 0 {
		t.Fatalf("snapshot payload is empty")
	}

	restored := newGate(t)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state := mustState(t, restored, "p1")
	if state.Phase != impl.PhaseReady || !state.Terminal {
		t.Fatalf("restored state = %+v, want ready terminal", state)
	}
	result, err := restored.Wait("p1")
	if err != nil || !result.Ready || result.Phase != impl.PhaseReady {
		t.Fatalf("restored wait = (%+v,%v)", result, err)
	}
	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	state = mustState(t, restored, "p1")
	if state.Phase != impl.PhaseReady {
		t.Fatalf("state after failed restore = %+v", state)
	}
}
