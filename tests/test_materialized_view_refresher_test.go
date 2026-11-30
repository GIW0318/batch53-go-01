package task

import (
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch53-go-data-analysis-05"
)

func newRefresher(cfg impl.RefresherConfig) *impl.MaterializedViewRefresher {
	return impl.NewMaterializedViewRefresher(cfg)
}

func mustView(t *testing.T, r *impl.MaterializedViewRefresher, name string, deps []string) {
	t.Helper()
	if err := r.RegisterView(name, deps); err != nil {
		t.Fatalf("RegisterView(%q,%v) = %v", name, deps, err)
	}
}

func mustBase(t *testing.T, r *impl.MaterializedViewRefresher, table string, version int64) {
	t.Helper()
	if err := r.BaseTableVersion(table, version); err != nil {
		t.Fatalf("BaseTableVersion(%s,%d) = %v", table, version, err)
	}
}

func mustStart(t *testing.T, r *impl.MaterializedViewRefresher, view string) impl.RefreshJob {
	t.Helper()
	job, err := r.StartRefresh(view)
	if err != nil {
		t.Fatalf("StartRefresh(%s) = %v", view, err)
	}
	return job
}

func TestRegisterViewRejectsBlankAndDuplicate(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})

	if err := r.RegisterView("  ", nil); !errors.Is(err, impl.ErrInvalidView) {
		t.Fatalf("blank view error = %v, want ErrInvalidView", err)
	}
	mustView(t, r, "mv_a", []string{"orders"})
	if err := r.RegisterView("mv_a", []string{"orders"}); !errors.Is(err, impl.ErrViewExists) {
		t.Fatalf("duplicate view error = %v, want ErrViewExists", err)
	}
}

func TestRegisterViewRejectsCycle(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_b", []string{"mv_a"})

	if err := r.RegisterView("mv_a", []string{"mv_b"}); !errors.Is(err, impl.ErrDependencyCycle) {
		t.Fatalf("cycle error = %v, want ErrDependencyCycle", err)
	}
	if _, ok := r.State("mv_a"); ok {
		t.Fatalf("cycle view was registered")
	}
}

func TestRegisterViewRejectsTooManyDependencies(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{MaxDepsPerView: 1})

	if err := r.RegisterView("mv_a", []string{"t1", "t2"}); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("dependency limit error = %v, want ErrLimitExceeded", err)
	}
	if _, ok := r.State("mv_a"); ok {
		t.Fatalf("over-limit view was registered")
	}
}

func TestBaseTableChangeMarksDirty(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	if state, _ := r.State("mv_a"); state != impl.ViewClean {
		t.Fatalf("fresh state = %q, want clean", state)
	}

	mustBase(t, r, "orders", 1)
	if state, _ := r.State("mv_a"); state != impl.ViewDirty {
		t.Fatalf("state after base change = %q, want dirty", state)
	}
	if dirty := r.DirtySet(); !reflect.DeepEqual(dirty, []string{"mv_a"}) {
		t.Fatalf("dirty set = %v, want [mv_a]", dirty)
	}
}

func TestDirtyPropagatesDownstream(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustView(t, r, "mv_b", []string{"mv_a"})
	mustView(t, r, "mv_c", []string{"mv_b"})

	mustBase(t, r, "orders", 1)
	if dirty := r.DirtySet(); !reflect.DeepEqual(dirty, []string{"mv_a", "mv_b", "mv_c"}) {
		t.Fatalf("dirty set = %v, want all three views", dirty)
	}
	for _, name := range []string{"mv_a", "mv_b", "mv_c"} {
		if state, _ := r.State(name); state != impl.ViewDirty {
			t.Fatalf("%s state = %q, want dirty", name, state)
		}
	}
}

func TestDirtySetSorted(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_z", []string{"t1"})
	mustView(t, r, "mv_a", []string{"t2"})

	mustBase(t, r, "t2", 1)
	mustBase(t, r, "t1", 1)
	if dirty := r.DirtySet(); !reflect.DeepEqual(dirty, []string{"mv_a", "mv_z"}) {
		t.Fatalf("dirty set = %v, want [mv_a mv_z]", dirty)
	}
}

func TestRefreshOrderRespectsDependencies(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustView(t, r, "mv_b", []string{"mv_a"})
	mustView(t, r, "mv_c", []string{"mv_b"})
	mustBase(t, r, "orders", 1)

	order, err := r.RefreshOrder()
	if err != nil {
		t.Fatalf("RefreshOrder = %v", err)
	}
	if !reflect.DeepEqual(order, []string{"mv_a", "mv_b", "mv_c"}) {
		t.Fatalf("refresh order = %v", order)
	}
}

func TestStartRefreshRequiresDirtyView(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})

	if _, err := r.StartRefresh("mv_a"); !errors.Is(err, impl.ErrViewNotDirty) {
		t.Fatalf("clean view refresh error = %v, want ErrViewNotDirty", err)
	}
}

func TestStartRefreshRejectsSecondInFlight(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustBase(t, r, "orders", 5)
	mustStart(t, r, "mv_a")
	if state, _ := r.State("mv_a"); state != impl.ViewRefreshing {
		t.Fatalf("state after start = %q, want refreshing", state)
	}

	if _, err := r.StartRefresh("mv_a"); !errors.Is(err, impl.ErrRefreshInProgress) {
		t.Fatalf("second refresh error = %v, want ErrRefreshInProgress", err)
	}
}

func TestSubmitRefreshRejectsStaleWatermark(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustBase(t, r, "orders", 5)
	job := mustStart(t, r, "mv_a")
	if job.TriggerWatermark != 5 {
		t.Fatalf("trigger watermark = %d, want 5", job.TriggerWatermark)
	}

	if _, err := r.SubmitRefresh(job, 4); !errors.Is(err, impl.ErrStaleRead) {
		t.Fatalf("stale read error = %v, want ErrStaleRead", err)
	}
	if state, _ := r.State("mv_a"); state != impl.ViewDirty {
		t.Fatalf("state after stale read = %q, want dirty", state)
	}
}

func TestSubmitRefreshMarksPublished(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustBase(t, r, "orders", 5)
	job := mustStart(t, r, "mv_a")

	res, err := r.SubmitRefresh(job, 5)
	if err != nil {
		t.Fatalf("SubmitRefresh = %v", err)
	}
	if res.Generation != job.Generation || res.Watermark != 5 {
		t.Fatalf("result = %+v, want generation %d watermark 5", res, job.Generation)
	}
	if state, _ := r.State("mv_a"); state != impl.ViewPublished {
		t.Fatalf("state after submit = %q, want published", state)
	}
}

func TestPublishMakesViewsClean(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustView(t, r, "mv_b", []string{"orders"})
	mustBase(t, r, "orders", 5)
	jobA := mustStart(t, r, "mv_a")
	jobB := mustStart(t, r, "mv_b")
	if jobA.Generation != jobB.Generation {
		t.Fatalf("generations differ: %d vs %d", jobA.Generation, jobB.Generation)
	}
	if _, err := r.SubmitRefresh(jobA, 5); err != nil {
		t.Fatalf("submit mv_a = %v", err)
	}
	if _, err := r.SubmitRefresh(jobB, 5); err != nil {
		t.Fatalf("submit mv_b = %v", err)
	}

	if err := r.Publish(jobA.Generation); err != nil {
		t.Fatalf("Publish = %v", err)
	}
	for _, name := range []string{"mv_a", "mv_b"} {
		if state, _ := r.State(name); state != impl.ViewClean {
			t.Fatalf("%s state = %q, want clean", name, state)
		}
	}
	if got := r.CurrentGeneration(); got != jobA.Generation {
		t.Fatalf("current generation = %d, want %d", got, jobA.Generation)
	}
}

func TestDeleteLeafViewSucceeds(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustView(t, r, "mv_b", []string{"mv_a"})

	if err := r.DeleteView("mv_b"); err != nil {
		t.Fatalf("DeleteView = %v", err)
	}
	if _, ok := r.State("mv_b"); ok {
		t.Fatalf("deleted view still present")
	}
	if _, ok := r.State("mv_a"); !ok {
		t.Fatalf("upstream view was removed")
	}
}

func TestDirtyLimitRejectsBaseChange(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{MaxDirty: 1})
	mustView(t, r, "mv_a", []string{"t1"})
	mustView(t, r, "mv_b", []string{"t2"})
	mustBase(t, r, "t1", 1)

	if err := r.BaseTableVersion("t2", 1); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("dirty limit error = %v, want ErrLimitExceeded", err)
	}
	if dirty := r.DirtySet(); !reflect.DeepEqual(dirty, []string{"mv_a"}) {
		t.Fatalf("dirty set after rejection = %v, want [mv_a]", dirty)
	}
	if state, _ := r.State("mv_b"); state != impl.ViewClean {
		t.Fatalf("mv_b state = %q, want clean", state)
	}
}

func TestSnapshotRestoreKeepsGraph(t *testing.T) {
	r := newRefresher(impl.RefresherConfig{})
	mustView(t, r, "mv_a", []string{"orders"})
	mustBase(t, r, "orders", 5)
	job := mustStart(t, r, "mv_a")
	if _, err := r.SubmitRefresh(job, 5); err != nil {
		t.Fatalf("SubmitRefresh = %v", err)
	}
	if err := r.Publish(job.Generation); err != nil {
		t.Fatalf("Publish = %v", err)
	}

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot = %v", err)
	}
	restored := newRefresher(impl.RefresherConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if state, ok := restored.State("mv_a"); !ok || state != impl.ViewClean {
		t.Fatalf("restored state = %q/%v, want clean", state, ok)
	}
	if got := restored.CurrentGeneration(); got != 1 {
		t.Fatalf("restored generation = %d, want 1", got)
	}
	if wm, ok := restored.BaseWatermark("orders"); !ok || wm != 5 {
		t.Fatalf("restored watermark = %d/%v, want 5", wm, ok)
	}
	mustBase(t, restored, "orders", 6)
	if state, _ := restored.State("mv_a"); state != impl.ViewDirty {
		t.Fatalf("state after restored graph change = %q, want dirty", state)
	}
}
