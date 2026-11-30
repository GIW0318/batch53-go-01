package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-cloud-04"
)

func mergerConfig() impl.MergerConfig {
	return impl.MergerConfig{
		MaxManagersPerObject: 8,
		MaxFieldsPerManager:  32,
		MaxConflicts:         8,
	}
}

func newMerger(cfg impl.MergerConfig) *impl.FieldOwnershipMerger {
	return impl.NewFieldOwnershipMerger(cfg)
}

func scalarMerge(manager, object string, base int64, kv map[string]string) impl.MergeRequest {
	return impl.MergeRequest{Manager: manager, Object: object, BaseVersion: base, Scalar: kv}
}

func mustMerge(t *testing.T, m *impl.FieldOwnershipMerger, req impl.MergeRequest) impl.MergeResult {
	t.Helper()
	res, err := m.Merge(req)
	if err != nil {
		t.Fatalf("Merge by %s failed: %v", req.Manager, err)
	}
	return res
}

func TestMergeRejectsInvalidRequest(t *testing.T) {
	m := newMerger(mergerConfig())

	if _, err := m.Merge(scalarMerge("  ", "app", 0, map[string]string{"a": "1"})); !errors.Is(err, impl.ErrInvalidManager) {
		t.Fatalf("blank manager error = %v, want ErrInvalidManager", err)
	}
	if _, err := m.Merge(scalarMerge("alice", "  ", 0, map[string]string{"a": "1"})); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("blank object error = %v, want ErrInvalidObject", err)
	}
	if _, err := m.Merge(impl.MergeRequest{Manager: "alice", Object: "app"}); !errors.Is(err, impl.ErrEmptyMerge) {
		t.Fatalf("empty merge error = %v, want ErrEmptyMerge", err)
	}
	if _, err := m.Version("app"); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("version of rejected object error = %v, want ErrObjectNotFound", err)
	}
}

func TestMergeCreatesObjectAtVersionOne(t *testing.T) {
	m := newMerger(mergerConfig())

	res := mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))
	if res.State != impl.MergeApplied || res.Version != 1 || !res.Changed {
		t.Fatalf("first merge result = %+v, want applied version 1 changed", res)
	}
	if v, err := m.Version("app"); err != nil || v != 1 {
		t.Fatalf("Version = %d, %v, want 1", v, err)
	}
	if got, ok := m.Value("app", "spec.replicas", ""); !ok || got != "3" {
		t.Fatalf("value = %q ok=%v, want 3", got, ok)
	}
	if owner, ok := m.FieldOwner("app", "spec.replicas", ""); !ok || owner != "alice" {
		t.Fatalf("owner = %q ok=%v, want alice", owner, ok)
	}
}

func TestMergeAppliesScalarChange(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))

	res := mustMerge(t, m, scalarMerge("alice", "app", 1, map[string]string{"spec.replicas": "4"}))
	if res.State != impl.MergeApplied || res.Version != 2 || !res.Changed {
		t.Fatalf("second merge result = %+v, want applied version 2 changed", res)
	}
	if got, _ := m.Value("app", "spec.replicas", ""); got != "4" {
		t.Fatalf("value = %q, want 4", got)
	}
}

func TestForeignFieldConflictLeavesRequestedFieldsUnapplied(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))

	res, err := m.Merge(impl.MergeRequest{
		Manager:     "bob",
		Object:      "app",
		BaseVersion: 1,
		Scalar:      map[string]string{"spec.replicas": "5", "spec.image": "nginx"},
	})
	if err != nil {
		t.Fatalf("conflicting Merge returned error: %v", err)
	}
	if res.State != impl.MergeConflict || res.Version != 1 || res.Changed {
		t.Fatalf("conflict result = %+v, want conflict at version 1 unchanged", res)
	}
	if len(res.Conflicts) != 1 {
		t.Fatalf("conflicts = %+v, want one", res.Conflicts)
	}
	conf := res.Conflicts[0]
	if conf.Field.Path != "spec.replicas" || conf.Owner != "alice" || conf.RequestedBy != "bob" {
		t.Fatalf("conflict = %+v, want replicas owned by alice requested by bob", conf)
	}
	if got, _ := m.Value("app", "spec.replicas", ""); got != "3" {
		t.Fatalf("replicas after conflict = %q, want 3", got)
	}
	if _, ok := m.Value("app", "spec.image", ""); ok {
		t.Fatal("non conflicting field of a rejected submission was applied")
	}
}

func TestForceMergeTakesOverAndRecordsPreviousOwner(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))

	res := mustMerge(t, m, impl.MergeRequest{
		Manager:     "bob",
		Object:      "app",
		BaseVersion: 1,
		Force:       true,
		Scalar:      map[string]string{"spec.replicas": "5"},
	})
	if res.State != impl.MergeApplied || res.Version != 2 || !res.Changed {
		t.Fatalf("forced merge result = %+v, want applied version 2", res)
	}
	if owner, _ := m.FieldOwner("app", "spec.replicas", ""); owner != "bob" {
		t.Fatalf("owner after takeover = %q, want bob", owner)
	}
	if got, _ := m.Value("app", "spec.replicas", ""); got != "5" {
		t.Fatalf("value after takeover = %q, want 5", got)
	}
	if len(res.Takeovers) != 1 {
		t.Fatalf("takeovers = %+v, want one", res.Takeovers)
	}
	tk := res.Takeovers[0]
	if tk.Field.Path != "spec.replicas" || tk.From != "alice" || tk.To != "bob" {
		t.Fatalf("takeover = %+v, want replicas alice to bob", tk)
	}
}

func TestListElementOwnershipIsPerKey(t *testing.T) {
	m := newMerger(mergerConfig())
	res := mustMerge(t, m, impl.MergeRequest{
		Manager:     "alice",
		Object:      "app",
		BaseVersion: 0,
		List:        map[string]map[string]string{"spec.labels": {"env": "prod"}},
	})
	if res.State != impl.MergeApplied || res.Version != 1 {
		t.Fatalf("list merge result = %+v, want applied version 1", res)
	}

	res = mustMerge(t, m, impl.MergeRequest{
		Manager:     "bob",
		Object:      "app",
		BaseVersion: 1,
		List:        map[string]map[string]string{"spec.labels": {"tier": "web"}},
	})
	if res.State != impl.MergeApplied || res.Version != 2 {
		t.Fatalf("second list merge result = %+v, want applied version 2", res)
	}
	if owner, ok := m.FieldOwner("app", "spec.labels", "env"); !ok || owner != "alice" {
		t.Fatalf("env owner = %q ok=%v, want alice", owner, ok)
	}
	if owner, ok := m.FieldOwner("app", "spec.labels", "tier"); !ok || owner != "bob" {
		t.Fatalf("tier owner = %q ok=%v, want bob", owner, ok)
	}
	if got, _ := m.Value("app", "spec.labels", "tier"); got != "web" {
		t.Fatalf("tier value = %q, want web", got)
	}
}

func TestListElementConflictDetected(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, impl.MergeRequest{
		Manager:     "alice",
		Object:      "app",
		BaseVersion: 0,
		List:        map[string]map[string]string{"spec.labels": {"env": "prod"}},
	})

	res, err := m.Merge(impl.MergeRequest{
		Manager:     "bob",
		Object:      "app",
		BaseVersion: 1,
		List:        map[string]map[string]string{"spec.labels": {"env": "dev"}},
	})
	if err != nil {
		t.Fatalf("conflicting list merge returned error: %v", err)
	}
	if res.State != impl.MergeConflict || len(res.Conflicts) != 1 {
		t.Fatalf("list conflict result = %+v, want one conflict", res)
	}
	if res.Conflicts[0].Field.Path != "spec.labels" || res.Conflicts[0].Field.Key != "env" {
		t.Fatalf("conflict field = %+v, want spec.labels[env]", res.Conflicts[0].Field)
	}
	if got, _ := m.Value("app", "spec.labels", "env"); got != "prod" {
		t.Fatalf("env after conflict = %q, want prod", got)
	}
}

func TestMapKeyOwnershipIsPerKey(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, impl.MergeRequest{
		Manager:     "alice",
		Object:      "app",
		BaseVersion: 0,
		Map:         map[string]map[string]string{"spec.annotations": {"owner": "a"}},
	})
	res := mustMerge(t, m, impl.MergeRequest{
		Manager:     "bob",
		Object:      "app",
		BaseVersion: 1,
		Map:         map[string]map[string]string{"spec.annotations": {"note": "n"}},
	})
	if res.State != impl.MergeApplied || res.Version != 2 {
		t.Fatalf("map merge result = %+v, want applied version 2", res)
	}
	if owner, _ := m.FieldOwner("app", "spec.annotations", "owner"); owner != "alice" {
		t.Fatalf("owner key owner = %q, want alice", owner)
	}
	if owner, _ := m.FieldOwner("app", "spec.annotations", "note"); owner != "bob" {
		t.Fatalf("note key owner = %q, want bob", owner)
	}
}

func TestRepeatMergeIsIdempotent(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))

	res := mustMerge(t, m, scalarMerge("alice", "app", 1, map[string]string{"spec.replicas": "3"}))
	if res.State != impl.MergeApplied || res.Changed || res.Version != 1 {
		t.Fatalf("repeat merge result = %+v, want applied unchanged at version 1", res)
	}
	res = mustMerge(t, m, scalarMerge("alice", "app", 1, map[string]string{"spec.replicas": "4"}))
	if !res.Changed || res.Version != 2 {
		t.Fatalf("changed merge result = %+v, want changed at version 2", res)
	}
}

func TestTransferOwnershipChangesWriter(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))

	if err := m.Transfer("app", "alice", "carol", impl.FieldRef{Path: "spec.replicas"}); err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}
	if owner, _ := m.FieldOwner("app", "spec.replicas", ""); owner != "carol" {
		t.Fatalf("owner after transfer = %q, want carol", owner)
	}
	res := mustMerge(t, m, scalarMerge("carol", "app", 1, map[string]string{"spec.replicas": "4"}))
	if res.State != impl.MergeApplied || res.Version != 2 {
		t.Fatalf("merge by new owner = %+v, want applied version 2", res)
	}
	if got, _ := m.Value("app", "spec.replicas", ""); got != "4" {
		t.Fatalf("value after transfer write = %q, want 4", got)
	}
}

func TestCompareReportsDifferences(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, impl.MergeRequest{
		Manager:     "alice",
		Object:      "app",
		BaseVersion: 0,
		Scalar:      map[string]string{"spec.replicas": "3"},
		List:        map[string]map[string]string{"spec.labels": {"env": "prod"}},
	})

	diffs, err := m.Compare("app", impl.DesiredState{
		Scalar: map[string]string{"spec.replicas": "4"},
		List:   map[string]map[string]string{"spec.labels": {"env": "prod", "tier": "web"}},
	})
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if len(diffs) != 2 {
		t.Fatalf("diffs = %+v, want 2", diffs)
	}
	if diffs[0].Field.Path != "spec.labels" || diffs[0].Field.Key != "tier" || !diffs[0].OnlyDesired {
		t.Fatalf("first diff = %+v, want only desired labels[tier]", diffs[0])
	}
	if diffs[1].Field.Path != "spec.replicas" || diffs[1].Actual != "3" || diffs[1].Desired != "4" {
		t.Fatalf("second diff = %+v, want replicas 3 to 4", diffs[1])
	}
}

func TestSnapshotRestoreKeepsOwnershipAndVersion(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))
	mustMerge(t, m, scalarMerge("bob", "app", 1, map[string]string{"spec.image": "nginx"}))
	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newMerger(mergerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if v, err := restored.Version("app"); err != nil || v != 2 {
		t.Fatalf("restored version = %d, %v, want 2", v, err)
	}
	if owner, ok := restored.FieldOwner("app", "spec.replicas", ""); !ok || owner != "alice" {
		t.Fatalf("restored replicas owner = %q ok=%v, want alice", owner, ok)
	}
	res := mustMerge(t, restored, scalarMerge("bob", "app", 2, map[string]string{"spec.image": "nginx:1.25"}))
	if res.State != impl.MergeApplied || res.Version != 3 {
		t.Fatalf("merge after restore = %+v, want applied version 3", res)
	}
	if got, _ := restored.Value("app", "spec.replicas", ""); got != "3" {
		t.Fatalf("replicas after restore merge = %q, want 3", got)
	}
}

func TestConcurrentMergesOnDistinctObjects(t *testing.T) {
	m := newMerger(mergerConfig())

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			object := fmt.Sprintf("obj-%d", i)
			_, err := m.Merge(scalarMerge("alice", object, 0, map[string]string{"spec.value": fmt.Sprintf("%d", i)}))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Merge failed: %v", err)
		}
	}
	for i := 0; i < workers; i++ {
		object := fmt.Sprintf("obj-%d", i)
		v, err := m.Version(object)
		if err != nil || v != 1 {
			t.Fatalf("Version(%s) = %d, %v, want 1", object, v, err)
		}
		if got, _ := m.Value(object, "spec.value", ""); got != fmt.Sprintf("%d", i) {
			t.Fatalf("Value(%s) = %q, want %d", object, got, i)
		}
	}
}

func TestLimitsRejectNewManagerBeyondCap(t *testing.T) {
	cfg := mergerConfig()
	cfg.MaxManagersPerObject = 1
	m := newMerger(cfg)
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))

	if _, err := m.Merge(scalarMerge("bob", "app", 1, map[string]string{"spec.image": "nginx"})); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("second manager error = %v, want ErrLimitExceeded", err)
	}
	if v, _ := m.Version("app"); v != 1 {
		t.Fatalf("version after rejected manager = %d, want 1", v)
	}
	if _, ok := m.Value("app", "spec.image", ""); ok {
		t.Fatal("rejected manager wrote a field")
	}
}

func TestRestoreRejectsCorruptPayload(t *testing.T) {
	m := newMerger(mergerConfig())
	mustMerge(t, m, scalarMerge("alice", "app", 0, map[string]string{"spec.replicas": "3"}))

	if err := m.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	if v, _ := m.Version("app"); v != 1 {
		t.Fatalf("version after corrupt restore = %d, want 1", v)
	}
	if got, _ := m.Value("app", "spec.replicas", ""); got != "3" {
		t.Fatalf("value after corrupt restore = %q, want 3", got)
	}
}
