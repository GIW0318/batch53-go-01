package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-sys-virt2-02"
)

func newGraph() *impl.BuildCacheKeyGraph {
	return impl.NewBuildCacheKeyGraph(impl.CacheOptions{
		MaxNodes:     8,
		MaxBytes:     1 << 20,
		MaxLayerSize: 1 << 16,
		BaseKey:      "base-image-1",
	})
}

func twoSteps() []impl.BuildStep {
	return []impl.BuildStep{
		{Instruction: "FROM base"},
		{Instruction: "RUN go build ./..."},
	}
}

func TestKeyForStableAndInstructionSensitive(t *testing.T) {
	g := newGraph()

	first := g.KeyFor("parent-1", "RUN go build ./...", "ctx-1")
	second := g.KeyFor("parent-1", "RUN go build ./...", "ctx-1")
	if first == "" {
		t.Fatal("KeyFor returned an empty key")
	}
	if first != second {
		t.Fatalf("KeyFor not stable: %q vs %q", first, second)
	}
	other := g.KeyFor("parent-1", "RUN go test ./...", "ctx-1")
	if other == first {
		t.Fatalf("different instructions share key %q", first)
	}
}

func TestKeyForContextSensitive(t *testing.T) {
	g := newGraph()

	first := g.KeyFor("parent-1", "COPY .", "ctx-1")
	other := g.KeyFor("parent-1", "COPY .", "ctx-2")
	if first == "" || other == "" {
		t.Fatal("KeyFor returned an empty key")
	}
	if first == other {
		t.Fatalf("different context digests share key %q", first)
	}
}

func TestPlanMissesOnEmptyGraph(t *testing.T) {
	g := newGraph()

	plan, err := g.Plan(twoSteps(), impl.BuildContext{})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	if len(plan.Steps) != 2 {
		t.Fatalf("plan steps = %d, want 2", len(plan.Steps))
	}
	if plan.Hits != 0 || plan.Misses != 2 {
		t.Fatalf("hits/misses = %d/%d, want 0/2", plan.Hits, plan.Misses)
	}
	if plan.Steps[0].Key == "" || plan.Steps[1].Key == "" {
		t.Fatalf("planned keys = %+v, want non empty", plan.Steps)
	}
	if plan.Steps[0].Parent != "base-image-1" {
		t.Fatalf("first parent = %q, want base key", plan.Steps[0].Parent)
	}
	if plan.Steps[1].Parent != plan.Steps[0].Key {
		t.Fatalf("second parent = %q, want first key %q", plan.Steps[1].Parent, plan.Steps[0].Key)
	}
	for _, step := range plan.Steps {
		if step.Hit {
			t.Fatalf("step %q reported a hit on an empty graph", step.Instruction)
		}
	}
}

func TestPlanHitsAfterCommit(t *testing.T) {
	g := newGraph()

	first, err := g.Plan(twoSteps(), impl.BuildContext{})
	if err != nil {
		t.Fatalf("first Plan failed: %v", err)
	}
	if _, err := g.Commit(first.Steps[0], 100); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	second, err := g.Plan(twoSteps(), impl.BuildContext{})
	if err != nil {
		t.Fatalf("second Plan failed: %v", err)
	}
	if !second.Steps[0].Hit {
		t.Fatalf("first step did not hit the committed node: %+v", second.Steps[0])
	}
	if second.Steps[1].Hit {
		t.Fatalf("second step hit without being committed: %+v", second.Steps[1])
	}
	if second.Hits != 1 {
		t.Fatalf("second plan hits = %d, want 1", second.Hits)
	}
}

func TestCommitRejectsOversizeLayer(t *testing.T) {
	g := impl.NewBuildCacheKeyGraph(impl.CacheOptions{
		MaxNodes:     4,
		MaxBytes:     1 << 20,
		MaxLayerSize: 100,
		BaseKey:      "base",
	})

	_, err := g.Commit(impl.PlannedStep{Instruction: "RUN big", Key: "key-big"}, 101)
	if !errors.Is(err, impl.ErrLayerTooLarge) {
		t.Fatalf("oversize commit error = %v, want ErrLayerTooLarge", err)
	}
	if stats := g.Stats(); stats.Nodes != 0 || stats.Bytes != 0 {
		t.Fatalf("stats after rejected commit = %+v, want empty", stats)
	}
}

func TestCommitEnforcesNodeLimit(t *testing.T) {
	g := impl.NewBuildCacheKeyGraph(impl.CacheOptions{
		MaxNodes:     2,
		MaxBytes:     1 << 20,
		MaxLayerSize: 1 << 16,
		BaseKey:      "base",
	})

	if _, err := g.Commit(impl.PlannedStep{Instruction: "a", Key: "k1"}, 10); err != nil {
		t.Fatalf("commit k1 failed: %v", err)
	}
	if _, err := g.Commit(impl.PlannedStep{Instruction: "b", Key: "k2"}, 10); err != nil {
		t.Fatalf("commit k2 failed: %v", err)
	}
	if _, err := g.Commit(impl.PlannedStep{Instruction: "c", Key: "k3"}, 10); !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("third commit error = %v, want ErrNodeLimit", err)
	}
	if stats := g.Stats(); stats.Nodes != 2 {
		t.Fatalf("nodes = %d, want 2", stats.Nodes)
	}
}

func TestCommitEnforcesByteBudget(t *testing.T) {
	g := impl.NewBuildCacheKeyGraph(impl.CacheOptions{
		MaxNodes:     8,
		MaxBytes:     100,
		MaxLayerSize: 1 << 16,
		BaseKey:      "base",
	})

	if _, err := g.Commit(impl.PlannedStep{Instruction: "a", Key: "k1"}, 60); err != nil {
		t.Fatalf("commit k1 failed: %v", err)
	}
	if _, err := g.Commit(impl.PlannedStep{Instruction: "b", Key: "k2"}, 60); !errors.Is(err, impl.ErrCacheFull) {
		t.Fatalf("over budget commit error = %v, want ErrCacheFull", err)
	}
	if stats := g.Stats(); stats.Nodes != 1 || stats.Bytes != 60 {
		t.Fatalf("stats = %+v, want one node of 60 bytes", stats)
	}
}

func TestCommitIsIdempotent(t *testing.T) {
	g := newGraph()

	step := impl.PlannedStep{Instruction: "RUN build", Key: "key-1"}
	if _, err := g.Commit(step, 40); err != nil {
		t.Fatalf("first commit failed: %v", err)
	}
	node, err := g.Commit(step, 40)
	if err != nil {
		t.Fatalf("second commit failed: %v", err)
	}
	if node.RefCount != 1 {
		t.Fatalf("ref count after repeat commit = %d, want 1", node.RefCount)
	}
	if stats := g.Stats(); stats.Nodes != 1 || stats.Bytes != 40 {
		t.Fatalf("stats after repeat commit = %+v, want one node of 40 bytes", stats)
	}
}

func TestInvalidateRemovesDescendants(t *testing.T) {
	g := newGraph()

	plan, err := g.Plan(twoSteps(), impl.BuildContext{})
	if err != nil {
		t.Fatalf("Plan failed: %v", err)
	}
	for _, step := range plan.Steps {
		if _, err := g.Commit(step, 10); err != nil {
			t.Fatalf("commit %q failed: %v", step.Instruction, err)
		}
	}
	if stats := g.Stats(); stats.Nodes != 2 {
		t.Fatalf("nodes before invalidation = %d, want 2", stats.Nodes)
	}

	removed, err := g.Invalidate(plan.Steps[0].Key)
	if err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if removed != 2 {
		t.Fatalf("invalidated %d nodes, want 2", removed)
	}
	if _, ok := g.Lookup(plan.Steps[0].Key); ok {
		t.Fatal("parent node survived invalidation")
	}
	if _, ok := g.Lookup(plan.Steps[1].Key); ok {
		t.Fatal("child node survived invalidation")
	}
	if stats := g.Stats(); stats.Nodes != 0 || stats.Invalidations != 2 {
		t.Fatalf("stats after invalidation = %+v, want two invalidations", stats)
	}
}

func TestInvalidateUnknownKey(t *testing.T) {
	g := newGraph()

	if _, err := g.Invalidate("missing-key"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown invalidate error = %v, want ErrKeyNotFound", err)
	}
}

func TestEvictFreesUnreferencedBytes(t *testing.T) {
	g := impl.NewBuildCacheKeyGraph(impl.CacheOptions{
		MaxNodes:     8,
		MaxBytes:     1000,
		MaxLayerSize: 1 << 16,
		BaseKey:      "base",
	})

	if _, err := g.Commit(impl.PlannedStep{Instruction: "a", Key: "k1"}, 60); err != nil {
		t.Fatalf("commit k1 failed: %v", err)
	}
	if _, err := g.Commit(impl.PlannedStep{Instruction: "b", Key: "k2"}, 40); err != nil {
		t.Fatalf("commit k2 failed: %v", err)
	}
	if err := g.Release("k1"); err != nil {
		t.Fatalf("release k1 failed: %v", err)
	}
	if err := g.Release("k2"); err != nil {
		t.Fatalf("release k2 failed: %v", err)
	}

	freed, err := g.Evict(100)
	if err != nil {
		t.Fatalf("Evict failed: %v", err)
	}
	if len(freed) != 2 {
		t.Fatalf("evicted keys = %v, want both nodes", freed)
	}
	if stats := g.Stats(); stats.Bytes != 0 || stats.Nodes != 0 || stats.Evictions != 2 {
		t.Fatalf("stats after eviction = %+v, want empty with 2 evictions", stats)
	}
}

func TestEvictReportsInsufficientBytes(t *testing.T) {
	g := impl.NewBuildCacheKeyGraph(impl.CacheOptions{
		MaxNodes:     8,
		MaxBytes:     1000,
		MaxLayerSize: 1 << 16,
		BaseKey:      "base",
	})

	if _, err := g.Commit(impl.PlannedStep{Instruction: "a", Key: "k1"}, 40); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	if err := g.Release("k1"); err != nil {
		t.Fatalf("release failed: %v", err)
	}

	freed, err := g.Evict(80)
	if !errors.Is(err, impl.ErrNoEvictable) {
		t.Fatalf("Evict error = %v, want ErrNoEvictable", err)
	}
	if len(freed) != 1 || freed[0] != "k1" {
		t.Fatalf("freed = %v, want [k1]", freed)
	}
	if stats := g.Stats(); stats.Bytes != 0 {
		t.Fatalf("bytes after eviction = %d, want 0", stats.Bytes)
	}
}

func TestReleaseRejectsUnderflow(t *testing.T) {
	g := newGraph()

	if err := g.Release("missing-key"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("missing release error = %v, want ErrKeyNotFound", err)
	}
	if _, err := g.Commit(impl.PlannedStep{Instruction: "a", Key: "k1"}, 10); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	if err := g.Release("k1"); err != nil {
		t.Fatalf("first release failed: %v", err)
	}
	if err := g.Release("k1"); !errors.Is(err, impl.ErrRefUnderflow) {
		t.Fatalf("second release error = %v, want ErrRefUnderflow", err)
	}
}

func TestStatsCountsHitsAndMisses(t *testing.T) {
	g := newGraph()

	first, err := g.Plan([]impl.BuildStep{{Instruction: "RUN build"}}, impl.BuildContext{})
	if err != nil {
		t.Fatalf("first Plan failed: %v", err)
	}
	if _, err := g.Commit(first.Steps[0], 100); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if _, err := g.Plan([]impl.BuildStep{{Instruction: "RUN build"}}, impl.BuildContext{}); err != nil {
		t.Fatalf("second Plan failed: %v", err)
	}

	stats := g.Stats()
	if stats.Hits != 1 || stats.Misses != 1 || stats.Nodes != 1 || stats.Bytes != 100 {
		t.Fatalf("stats = %+v, want hits=1 misses=1 nodes=1 bytes=100", stats)
	}
}

func TestSnapshotRestoreKeepsGraph(t *testing.T) {
	g := newGraph()

	if _, err := g.Commit(impl.PlannedStep{Instruction: "a", Key: "k1", Parent: "base"}, 60); err != nil {
		t.Fatalf("commit k1 failed: %v", err)
	}
	if _, err := g.Commit(impl.PlannedStep{Instruction: "b", Key: "k2", Parent: "k1"}, 40); err != nil {
		t.Fatalf("commit k2 failed: %v", err)
	}
	if err := g.Release("k2"); err != nil {
		t.Fatalf("release k2 failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newGraph()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := restored.Stats()
	if stats.Nodes != 2 || stats.Bytes != 100 {
		t.Fatalf("restored stats = %+v, want two nodes of 100 bytes", stats)
	}
	first, ok := restored.Lookup("k1")
	if !ok || first.RefCount != 1 || first.Size != 60 || first.Parent != "base" {
		t.Fatalf("restored k1 = %+v ok=%v", first, ok)
	}
	second, ok := restored.Lookup("k2")
	if !ok || second.RefCount != 0 || second.Parent != "k1" {
		t.Fatalf("restored k2 = %+v ok=%v", second, ok)
	}

	if err := restored.Restore([]byte("<<<bad>>>")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Lookup("k1"); !ok {
		t.Fatal("rejected restore damaged the existing graph")
	}
}
