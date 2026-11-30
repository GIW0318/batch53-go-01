package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-data-analysis2-02"
)

var funnelBase = time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)

func newEngine(cfg impl.EngineConfig) *impl.FunnelAttributionEngine {
	e := impl.NewFunnelAttributionEngine(cfg)
	e.SetNow(funnelBase)
	return e
}

func stepList(ids ...string) []impl.Step {
	steps := make([]impl.Step, len(ids))
	for i, id := range ids {
		steps[i] = impl.Step{ID: id, Name: id}
	}
	return steps
}

func mustDefine(t *testing.T, e *impl.FunnelAttributionEngine, id string, stepIDs ...string) {
	t.Helper()
	if err := e.DefineFunnel(impl.FunnelSpec{ID: id, Steps: stepList(stepIDs...)}); err != nil {
		t.Fatalf("DefineFunnel(%s) failed: %v", id, err)
	}
}

func funnelEvent(id, user, step string, at time.Time) impl.Event {
	return impl.Event{ID: id, UserID: user, FunnelID: "purchase", StepID: step, At: at}
}

func mustIngest(t *testing.T, e *impl.FunnelAttributionEngine, event impl.Event) {
	t.Helper()
	if err := e.Ingest(event); err != nil {
		t.Fatalf("Ingest(%s) failed: %v", event.ID, err)
	}
}

func mustResult(t *testing.T, e *impl.FunnelAttributionEngine, funnelID string, from, to time.Time) impl.FunnelResult {
	t.Helper()
	res, err := e.Snapshot(funnelID, impl.Window{From: from, To: to})
	if err != nil {
		t.Fatalf("Snapshot(%s) failed: %v", funnelID, err)
	}
	return res
}

func mustStats(t *testing.T, e *impl.FunnelAttributionEngine, funnelID string) impl.Stats {
	t.Helper()
	st, err := e.Stats(funnelID)
	if err != nil {
		t.Fatalf("Stats(%s) failed: %v", funnelID, err)
	}
	return st
}

func TestDefineFunnelValidatesSpec(t *testing.T) {
	e := newEngine(impl.EngineConfig{MaxSteps: 3})

	if err := e.DefineFunnel(impl.FunnelSpec{ID: " ", Steps: stepList("view", "cart")}); !errors.Is(err, impl.ErrInvalidFunnel) {
		t.Fatalf("blank funnel id error = %v, want ErrInvalidFunnel", err)
	}
	if err := e.DefineFunnel(impl.FunnelSpec{ID: "purchase", Steps: stepList("view")}); !errors.Is(err, impl.ErrInvalidFunnel) {
		t.Fatalf("single step error = %v, want ErrInvalidFunnel", err)
	}
	if err := e.DefineFunnel(impl.FunnelSpec{ID: "purchase", Steps: stepList("view", "view")}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("duplicate step error = %v, want ErrInvalidStep", err)
	}
	if err := e.DefineFunnel(impl.FunnelSpec{ID: "purchase", Steps: []impl.Step{{ID: "view"}, {ID: "  "}}}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("blank step error = %v, want ErrInvalidStep", err)
	}
	if err := e.DefineFunnel(impl.FunnelSpec{ID: "purchase", Steps: stepList("view", "cart", "pay", "review")}); !errors.Is(err, impl.ErrInvalidStep) {
		t.Fatalf("too many steps error = %v, want ErrInvalidStep", err)
	}
	if got := e.Funnels(); len(got) != 0 {
		t.Fatalf("failed definitions left funnels behind: %v", got)
	}
}

func TestDefineFunnelRejectsDuplicateAndKeepsOriginal(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart", "pay")

	if err := e.DefineFunnel(impl.FunnelSpec{ID: "purchase", Steps: stepList("open", "close")}); !errors.Is(err, impl.ErrFunnelExists) {
		t.Fatalf("duplicate funnel error = %v, want ErrFunnelExists", err)
	}
	spec, ok := e.Funnel("purchase")
	if !ok {
		t.Fatal("funnel purchase missing")
	}
	if len(spec.Steps) != 3 || spec.Steps[0].ID != "view" || spec.Steps[1].ID != "cart" || spec.Steps[2].ID != "pay" {
		t.Fatalf("stored steps = %+v, want view/cart/pay", spec.Steps)
	}

	mustDefine(t, e, "search", "open", "query")
	if got := e.Funnels(); len(got) != 2 || got[0] != "purchase" || got[1] != "search" {
		t.Fatalf("Funnels() = %v, want [purchase search]", got)
	}
}

func TestDefineFunnelEnforcesLimit(t *testing.T) {
	e := newEngine(impl.EngineConfig{MaxFunnels: 2})

	mustDefine(t, e, "f1", "view", "cart")
	mustDefine(t, e, "f2", "view", "cart")
	if err := e.DefineFunnel(impl.FunnelSpec{ID: "f3", Steps: stepList("view", "cart")}); !errors.Is(err, impl.ErrFunnelLimit) {
		t.Fatalf("third funnel error = %v, want ErrFunnelLimit", err)
	}
	if got := e.Funnels(); len(got) != 2 {
		t.Fatalf("Funnels() = %v, want two entries", got)
	}
}

func TestIngestValidatesEventAndStep(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart")

	if err := e.Ingest(funnelEvent(" ", "u1", "view", funnelBase)); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank event id error = %v, want ErrInvalidEvent", err)
	}
	if err := e.Ingest(funnelEvent("e1", "  ", "view", funnelBase)); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank user error = %v, want ErrInvalidEvent", err)
	}
	if err := e.Ingest(funnelEvent("e1", "u1", " ", funnelBase)); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank step error = %v, want ErrInvalidEvent", err)
	}
	if err := e.Ingest(impl.Event{ID: "e1", UserID: "u1", FunnelID: " ", StepID: "view", At: funnelBase}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank funnel error = %v, want ErrInvalidEvent", err)
	}
	if err := e.Ingest(impl.Event{ID: "e1", UserID: "u1", FunnelID: "purchase", StepID: "view"}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("zero time error = %v, want ErrInvalidEvent", err)
	}
	if err := e.Ingest(impl.Event{ID: "e1", UserID: "u1", FunnelID: "no_such_funnel", StepID: "view", At: funnelBase}); !errors.Is(err, impl.ErrUnknownFunnel) {
		t.Fatalf("unknown funnel error = %v, want ErrUnknownFunnel", err)
	}
	if err := e.Ingest(funnelEvent("e1", "u1", "pay", funnelBase)); !errors.Is(err, impl.ErrUnknownStep) {
		t.Fatalf("unknown step error = %v, want ErrUnknownStep", err)
	}

	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))
	st := mustStats(t, e, "purchase")
	if st.Events != 1 || st.Users != 1 {
		t.Fatalf("stats = %+v, want one event and one user", st)
	}
}

func TestIngestDeduplicatesEventID(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart")

	event := funnelEvent("e1", "u1", "view", funnelBase)
	mustIngest(t, e, event)
	mustIngest(t, e, event)

	st := mustStats(t, e, "purchase")
	if st.Events != 1 || st.Users != 1 || st.Hits != 1 || st.Duplicates != 1 {
		t.Fatalf("stats = %+v, want events=1 users=1 hits=1 duplicates=1", st)
	}
	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if len(res.Steps) != 2 || res.Steps[0].Users != 1 {
		t.Fatalf("first step users = %+v, want 1", res.Steps)
	}
}

func TestIngestRejectsTooLateEvent(t *testing.T) {
	e := newEngine(impl.EngineConfig{AllowedLateness: 10 * time.Minute})
	mustDefine(t, e, "purchase", "view", "cart")

	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase.Add(20*time.Minute)))
	if err := e.Ingest(funnelEvent("e2", "u1", "cart", funnelBase.Add(5*time.Minute))); !errors.Is(err, impl.ErrEventTooLate) {
		t.Fatalf("late event error = %v, want ErrEventTooLate", err)
	}
	st := mustStats(t, e, "purchase")
	if st.Events != 1 {
		t.Fatalf("events = %d, want 1", st.Events)
	}
	if !st.Watermark.Equal(funnelBase.Add(20 * time.Minute)) {
		t.Fatalf("watermark = %v, want %v", st.Watermark, funnelBase.Add(20*time.Minute))
	}
	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if res.Steps[1].Users != 0 {
		t.Fatalf("cart users = %d, want 0", res.Steps[1].Users)
	}
}

func TestIngestBackfillsOutOfOrderEvent(t *testing.T) {
	e := newEngine(impl.EngineConfig{AllowedLateness: 10 * time.Minute})
	mustDefine(t, e, "purchase", "view", "cart")

	mustIngest(t, e, funnelEvent("e2", "u1", "cart", funnelBase.Add(5*time.Minute)))
	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))

	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if len(res.Steps) != 2 || res.Steps[0].Users != 1 || res.Steps[1].Users != 1 {
		t.Fatalf("step users = %+v, want 1/1 after backfill", res.Steps)
	}
	st := mustStats(t, e, "purchase")
	if st.Events != 2 || !st.Watermark.Equal(funnelBase.Add(5*time.Minute)) {
		t.Fatalf("stats = %+v, want two events and watermark %v", st, funnelBase.Add(5*time.Minute))
	}
}

func TestSnapshotCountsStepsAndDropOff(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart", "pay")

	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))
	mustIngest(t, e, funnelEvent("e2", "u1", "cart", funnelBase.Add(time.Minute)))
	mustIngest(t, e, funnelEvent("e3", "u1", "pay", funnelBase.Add(2*time.Minute)))
	mustIngest(t, e, funnelEvent("e4", "u2", "view", funnelBase.Add(time.Minute)))
	mustIngest(t, e, funnelEvent("e5", "u2", "cart", funnelBase.Add(3*time.Minute)))
	mustIngest(t, e, funnelEvent("e6", "u3", "view", funnelBase.Add(2*time.Minute)))

	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if res.Total != 3 || res.Converted != 1 {
		t.Fatalf("total/converted = %d/%d, want 3/1", res.Total, res.Converted)
	}
	wantUsers := []int{3, 2, 1}
	wantDropped := []int{0, 1, 1}
	for i, step := range res.Steps {
		if step.StepID != []string{"view", "cart", "pay"}[i] {
			t.Fatalf("step[%d] id = %s", i, step.StepID)
		}
		if step.Users != wantUsers[i] || step.Dropped != wantDropped[i] {
			t.Fatalf("step[%d] users/dropped = %d/%d, want %d/%d", i, step.Users, step.Dropped, wantUsers[i], wantDropped[i])
		}
	}
	st := mustStats(t, e, "purchase")
	if st.Events != 6 || st.Users != 3 || st.Hits != 6 {
		t.Fatalf("stats = %+v, want events=6 users=3 hits=6", st)
	}
}

func TestSnapshotFiltersByWindowAndValidatesInput(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart", "pay")

	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))
	mustIngest(t, e, funnelEvent("e2", "u1", "cart", funnelBase.Add(10*time.Minute)))
	mustIngest(t, e, funnelEvent("e3", "u1", "pay", funnelBase.Add(20*time.Minute)))

	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Second), funnelBase.Add(15*time.Minute))
	wantUsers := []int{1, 1, 0}
	for i, step := range res.Steps {
		if step.Users != wantUsers[i] {
			t.Fatalf("step[%d] users = %d, want %d", i, step.Users, wantUsers[i])
		}
	}
	if res.Total != 1 || res.Converted != 0 {
		t.Fatalf("total/converted = %d/%d, want 1/0", res.Total, res.Converted)
	}

	if _, err := e.Snapshot("purchase", impl.Window{From: funnelBase.Add(time.Hour), To: funnelBase}); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("reversed window error = %v, want ErrInvalidWindow", err)
	}
	if _, err := e.Snapshot("purchase", impl.Window{To: funnelBase.Add(time.Hour)}); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("zero start window error = %v, want ErrInvalidWindow", err)
	}
	if _, err := e.Snapshot("no_such_funnel", impl.Window{From: funnelBase, To: funnelBase.Add(time.Hour)}); !errors.Is(err, impl.ErrUnknownFunnel) {
		t.Fatalf("unknown funnel error = %v, want ErrUnknownFunnel", err)
	}
}

func TestUserPathReturnsOrderedHits(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart", "pay")

	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))
	mustIngest(t, e, funnelEvent("e2", "u1", "cart", funnelBase.Add(time.Minute)))
	mustIngest(t, e, funnelEvent("e3", "u1", "pay", funnelBase.Add(2*time.Minute)))

	path, err := e.UserPath("u1", "purchase")
	if err != nil {
		t.Fatalf("UserPath failed: %v", err)
	}
	if len(path) != 3 {
		t.Fatalf("path length = %d, want 3", len(path))
	}
	wantSteps := []string{"view", "cart", "pay"}
	wantEvents := []string{"e1", "e2", "e3"}
	for i, hit := range path {
		if hit.StepID != wantSteps[i] || hit.EventID != wantEvents[i] {
			t.Fatalf("hit[%d] = %+v, want %s/%s", i, hit, wantSteps[i], wantEvents[i])
		}
		if hit.Session != 0 {
			t.Fatalf("hit[%d] session = %d, want 0", i, hit.Session)
		}
	}
	if !path[0].At.Before(path[1].At) || !path[1].At.Before(path[2].At) {
		t.Fatalf("path times are not ascending: %v", path)
	}

	if _, err := e.UserPath("u1", "no_such_funnel"); !errors.Is(err, impl.ErrUnknownFunnel) {
		t.Fatalf("unknown funnel error = %v, want ErrUnknownFunnel", err)
	}
	empty, err := e.UserPath("u9", "purchase")
	if err != nil {
		t.Fatalf("UserPath(unknown user) failed: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("unknown user path = %v, want empty", empty)
	}
}

func TestResetClearsEventsAndKeepsDefinition(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart", "pay")
	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))
	mustIngest(t, e, funnelEvent("e2", "u1", "cart", funnelBase.Add(time.Minute)))
	mustIngest(t, e, funnelEvent("e3", "u1", "pay", funnelBase.Add(2*time.Minute)))

	if err := e.Reset("purchase"); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if res.Total != 0 || res.Converted != 0 {
		t.Fatalf("result after reset = %+v, want zero counts", res)
	}
	for i, step := range res.Steps {
		if step.Users != 0 || step.Dropped != 0 {
			t.Fatalf("step[%d] after reset = %+v, want zero", i, step)
		}
	}
	st := mustStats(t, e, "purchase")
	if st.Events != 0 || st.Hits != 0 || st.Duplicates != 0 || !st.Watermark.IsZero() {
		t.Fatalf("stats after reset = %+v, want zero", st)
	}
	if _, ok := e.Funnel("purchase"); !ok {
		t.Fatal("Reset removed the funnel definition")
	}

	mustIngest(t, e, funnelEvent("e4", "u2", "view", funnelBase.Add(time.Hour)))
	res = mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(2*time.Hour))
	if res.Steps[0].Users != 1 {
		t.Fatalf("view users after reset + ingest = %d, want 1", res.Steps[0].Users)
	}
	if err := e.Reset("no_such_funnel"); !errors.Is(err, impl.ErrUnknownFunnel) {
		t.Fatalf("unknown funnel reset error = %v, want ErrUnknownFunnel", err)
	}
}

func TestIngestEnforcesEventLimit(t *testing.T) {
	e := newEngine(impl.EngineConfig{MaxEvents: 2})
	mustDefine(t, e, "purchase", "view", "cart")

	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))
	mustIngest(t, e, funnelEvent("e2", "u2", "view", funnelBase.Add(time.Minute)))
	if err := e.Ingest(funnelEvent("e3", "u3", "view", funnelBase.Add(2*time.Minute))); !errors.Is(err, impl.ErrEventLimit) {
		t.Fatalf("event limit error = %v, want ErrEventLimit", err)
	}
	st := mustStats(t, e, "purchase")
	if st.Events != 2 || st.Users != 2 {
		t.Fatalf("stats = %+v, want two events and two users", st)
	}
}

func TestConcurrentIngestDeduplicatesEvent(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart")
	event := funnelEvent("e1", "u1", "view", funnelBase)

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = e.Ingest(event)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent ingest %d failed: %v", i, err)
		}
	}
	st := mustStats(t, e, "purchase")
	if st.Events != 1 || st.Hits != 1 || st.Duplicates != workers-1 {
		t.Fatalf("stats = %+v, want events=1 hits=1 duplicates=%d", st, workers-1)
	}
	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if res.Steps[0].Users != 1 {
		t.Fatalf("view users = %d, want 1", res.Steps[0].Users)
	}
}

func TestSnapshotStateRestoreRoundTrip(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart", "pay")
	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))
	mustIngest(t, e, funnelEvent("e2", "u1", "cart", funnelBase.Add(time.Minute)))
	mustIngest(t, e, funnelEvent("e3", "u1", "pay", funnelBase.Add(2*time.Minute)))
	mustIngest(t, e, funnelEvent("e4", "u2", "view", funnelBase.Add(time.Minute)))

	snap, err := e.SnapshotState()
	if err != nil {
		t.Fatalf("SnapshotState failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("SnapshotState returned an empty payload")
	}

	restored := newEngine(impl.EngineConfig{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, ok := restored.Funnel("purchase"); !ok {
		t.Fatal("restored engine lost the funnel definition")
	}
	before := mustStats(t, e, "purchase")
	after := mustStats(t, restored, "purchase")
	if before.Events != after.Events || before.Users != after.Users || before.Hits != after.Hits || before.Duplicates != after.Duplicates {
		t.Fatalf("stats after restore = %+v, want %+v", after, before)
	}
	if !before.Watermark.Equal(after.Watermark) {
		t.Fatalf("watermark after restore = %v, want %v", after.Watermark, before.Watermark)
	}
	res := mustResult(t, restored, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	wantUsers := []int{2, 1, 1}
	for i, step := range res.Steps {
		if step.Users != wantUsers[i] {
			t.Fatalf("restored step[%d] users = %d, want %d", i, step.Users, wantUsers[i])
		}
	}

	mustIngest(t, restored, funnelEvent("e5", "u3", "view", funnelBase.Add(5*time.Minute)))
	res = mustResult(t, restored, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if res.Steps[0].Users != 3 {
		t.Fatalf("view users after restored ingest = %d, want 3", res.Steps[0].Users)
	}
}

func TestRestoreRejectsCorruptPayload(t *testing.T) {
	e := newEngine(impl.EngineConfig{})
	mustDefine(t, e, "purchase", "view", "cart")
	mustIngest(t, e, funnelEvent("e1", "u1", "view", funnelBase))

	if err := e.Restore([]byte("{broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt payload error = %v, want ErrBadSnapshot", err)
	}
	if err := e.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil payload error = %v, want ErrBadSnapshot", err)
	}
	st := mustStats(t, e, "purchase")
	if st.Events != 1 || st.Hits != 1 {
		t.Fatalf("stats after failed restore = %+v, want original counts", st)
	}
	res := mustResult(t, e, "purchase", funnelBase.Add(-time.Minute), funnelBase.Add(time.Hour))
	if res.Steps[0].Users != 1 {
		t.Fatalf("view users after failed restore = %d, want 1", res.Steps[0].Users)
	}
}
