package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-app-server-05"
)

func ringConfig() impl.RingConfig {
	return impl.RingConfig{
		ShardCount:          64,
		VirtualNodesPerNode: 8,
		MaxNodes:            8,
		MaxVirtualNodes:     32,
		BatchSize:           4,
		MaxPendingKeys:      1024,
	}
}

func mustAddNode(t *testing.T, r *impl.ShardRingRouter, id string, capacity int) int {
	t.Helper()
	vnodes, err := r.AddNode(id, capacity)
	if err != nil {
		t.Fatalf("AddNode(%q,%d) failed: %v", id, capacity, err)
	}
	return vnodes
}

func mustRing(t *testing.T) *impl.ShardRingRouter {
	t.Helper()
	r := impl.NewShardRingRouter(ringConfig())
	mustAddNode(t, r, "node-a", 256)
	mustAddNode(t, r, "node-b", 256)
	version, err := r.CommitRing()
	if err != nil {
		t.Fatalf("initial CommitRing failed: %v", err)
	}
	if version != 1 {
		t.Fatalf("initial ring version = %d, want 1", version)
	}
	return r
}

func mustPlan(t *testing.T, r *impl.ShardRingRouter) impl.MigrationPlan {
	t.Helper()
	plan, err := r.PlanMigration()
	if err != nil {
		t.Fatalf("PlanMigration failed: %v", err)
	}
	return plan
}

func mustRunAll(t *testing.T, r *impl.ShardRingRouter, plan impl.MigrationPlan) {
	t.Helper()
	for i := 0; i < plan.Batches; i++ {
		if _, err := r.RunBatch(plan.ID, i); err != nil {
			t.Fatalf("RunBatch(%s,%d) failed: %v", plan.ID, i, err)
		}
	}
}

func routeKeys() []string {
	keys := make([]string, 0, 120)
	for i := 0; i < 120; i++ {
		keys = append(keys, fmt.Sprintf("biz-key-%03d", i))
	}
	return keys
}

func ownersOf(t *testing.T, r *impl.ShardRingRouter, keys []string) map[string]string {
	t.Helper()
	owners := make(map[string]string, len(keys))
	for _, key := range keys {
		owner, err := r.Owner(key)
		if err != nil {
			t.Fatalf("Owner(%q) failed: %v", key, err)
		}
		owners[key] = owner
	}
	return owners
}

func TestAddNodeValidatesAndFixesVirtualNodes(t *testing.T) {
	r := impl.NewShardRingRouter(ringConfig())

	if _, err := r.AddNode("  ", 10); !errors.Is(err, impl.ErrInvalidNodeID) {
		t.Fatalf("blank node error = %v, want ErrInvalidNodeID", err)
	}
	if _, err := r.AddNode("node-a", 0); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidCapacity", err)
	}
	if vnodes := mustAddNode(t, r, "node-a", 100); vnodes != 8 {
		t.Fatalf("assigned virtual nodes = %d, want 8", vnodes)
	}
	if _, err := r.AddNode("node-a", 100); !errors.Is(err, impl.ErrNodeExists) {
		t.Fatalf("duplicate node error = %v, want ErrNodeExists", err)
	}
	if err := r.SetVirtualNodes("node-a", 16); !errors.Is(err, impl.ErrVirtualNodesFixed) {
		t.Fatalf("SetVirtualNodes error = %v, want ErrVirtualNodesFixed", err)
	}
	nodes := r.Nodes()
	if len(nodes) != 1 {
		t.Fatalf("Nodes length = %d, want 1", len(nodes))
	}
	if nodes[0].ID != "node-a" || nodes[0].VirtualNodes != 8 || nodes[0].State != impl.NodeStateWarming {
		t.Fatalf("node = %+v, want node-a with 8 virtual nodes warming", nodes[0])
	}
}

func TestAddNodeEnforcesNodeLimit(t *testing.T) {
	cfg := ringConfig()
	cfg.MaxNodes = 1
	r := impl.NewShardRingRouter(cfg)
	mustAddNode(t, r, "node-a", 100)
	if _, err := r.AddNode("node-b", 100); !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("second node error = %v, want ErrNodeLimit", err)
	}
}

func TestOwnerIsDeterministicAndStable(t *testing.T) {
	r := mustRing(t)
	for _, key := range routeKeys() {
		owner, err := r.Owner(key)
		if err != nil {
			t.Fatalf("Owner(%q) failed: %v", key, err)
		}
		if owner != "node-a" && owner != "node-b" {
			t.Fatalf("Owner(%q) = %q, want an active node", key, owner)
		}
		again, err := r.Owner(key)
		if err != nil || again != owner {
			t.Fatalf("Owner(%q) changed: %q then %q (err %v)", key, owner, again, err)
		}
		atVersion, err := r.OwnerAt(key, r.RingVersion())
		if err != nil {
			t.Fatalf("OwnerAt(%q,%d) failed: %v", key, r.RingVersion(), err)
		}
		if atVersion != owner {
			t.Fatalf("OwnerAt(%q) = %q, want %q", key, atVersion, owner)
		}
	}
}

func TestAddNodeMovesOnlyKeysToNewNode(t *testing.T) {
	r := mustRing(t)
	keys := routeKeys()
	before := ownersOf(t, r, keys)

	mustAddNode(t, r, "node-c", 256)
	plan := mustPlan(t, r)
	if plan.Version != 2 {
		t.Fatalf("plan version = %d, want 2", plan.Version)
	}
	if len(plan.Moves) == 0 {
		t.Fatal("plan has no moves after joining a node")
	}
	mustRunAll(t, r, plan)
	if version, err := r.CommitRing(); err != nil || version != 2 {
		t.Fatalf("CommitRing = %d,%v want 2,nil", version, err)
	}

	moved := 0
	for _, key := range keys {
		after, err := r.Owner(key)
		if err != nil {
			t.Fatalf("Owner(%q) failed: %v", key, err)
		}
		if after == before[key] {
			continue
		}
		if after != "node-c" {
			t.Fatalf("Owner(%q) moved from %q to %q, want node-c", key, before[key], after)
		}
		moved++
	}
	if moved == 0 {
		t.Fatal("no key moved to node-c")
	}
}

func TestRemoveNodeMovesOnlyItsKeys(t *testing.T) {
	r := mustRing(t)
	keys := routeKeys()
	before := ownersOf(t, r, keys)
	removedKeys := 0
	for _, owner := range before {
		if owner == "node-b" {
			removedKeys++
		}
	}
	if removedKeys == 0 {
		t.Fatal("test setup produced no keys on node-b")
	}

	if err := r.RemoveNode("node-b"); err != nil {
		t.Fatalf("RemoveNode failed: %v", err)
	}
	plan := mustPlan(t, r)
	mustRunAll(t, r, plan)
	if _, err := r.CommitRing(); err != nil {
		t.Fatalf("CommitRing failed: %v", err)
	}

	for _, key := range keys {
		after, err := r.Owner(key)
		if err != nil {
			t.Fatalf("Owner(%q) failed: %v", key, err)
		}
		if before[key] == "node-b" {
			if after != "node-a" {
				t.Fatalf("Owner(%q) = %q after removal, want node-a", key, after)
			}
			continue
		}
		if after != before[key] {
			t.Fatalf("Owner(%q) changed from %q to %q although it was not on node-b", key, before[key], after)
		}
	}
	load, ok := r.NodeLoad("node-b")
	if !ok || load.Shards != 0 || load.State != impl.NodeStateRemoved {
		t.Fatalf("removed node load = %+v,%v want 0 shards removed", load, ok)
	}
}

func TestOwnerAtRejectsUnknownVersion(t *testing.T) {
	r := mustRing(t)
	if _, err := r.OwnerAt("biz-key-000", 0); !errors.Is(err, impl.ErrUnknownRingVersion) {
		t.Fatalf("version 0 error = %v, want ErrUnknownRingVersion", err)
	}
	if _, err := r.OwnerAt("biz-key-000", 99); !errors.Is(err, impl.ErrUnknownRingVersion) {
		t.Fatalf("future version error = %v, want ErrUnknownRingVersion", err)
	}
	if _, err := r.OwnerAt("biz-key-000", 1); err != nil {
		t.Fatalf("OwnerAt version 1 failed: %v", err)
	}
}

func TestPlanRequiresPendingChange(t *testing.T) {
	r := mustRing(t)
	if _, err := r.PlanMigration(); !errors.Is(err, impl.ErrNoPendingChange) {
		t.Fatalf("PlanMigration without change error = %v, want ErrNoPendingChange", err)
	}
}

func TestRunBatchValidatesBatchIndex(t *testing.T) {
	r := mustRing(t)
	mustAddNode(t, r, "node-c", 256)
	plan := mustPlan(t, r)

	if _, err := r.RunBatch(plan.ID, -1); !errors.Is(err, impl.ErrInvalidBatch) {
		t.Fatalf("negative batch error = %v, want ErrInvalidBatch", err)
	}
	if _, err := r.RunBatch(plan.ID, plan.Batches); !errors.Is(err, impl.ErrInvalidBatch) {
		t.Fatalf("past-the-end batch error = %v, want ErrInvalidBatch", err)
	}
	if _, err := r.RunBatch("plan-missing", 0); !errors.Is(err, impl.ErrPlanNotFound) {
		t.Fatalf("unknown plan error = %v, want ErrPlanNotFound", err)
	}
}

func TestCommitRequiresCompleteMigration(t *testing.T) {
	r := mustRing(t)
	mustAddNode(t, r, "node-c", 256)
	plan := mustPlan(t, r)
	if plan.Batches < 2 {
		t.Fatalf("plan batches = %d, want at least 2", plan.Batches)
	}
	if _, err := r.RunBatch(plan.ID, 0); err != nil {
		t.Fatalf("RunBatch(0) failed: %v", err)
	}
	if _, err := r.CommitRing(); !errors.Is(err, impl.ErrMigrationIncomplete) {
		t.Fatalf("early CommitRing error = %v, want ErrMigrationIncomplete", err)
	}
	for i := 1; i < plan.Batches; i++ {
		if _, err := r.RunBatch(plan.ID, i); err != nil {
			t.Fatalf("RunBatch(%d) failed: %v", i, err)
		}
	}
	if version, err := r.CommitRing(); err != nil || version != 2 {
		t.Fatalf("final CommitRing = %d,%v want 2,nil", version, err)
	}
}

func TestCommitAdvancesRingVersionAndOwnership(t *testing.T) {
	r := mustRing(t)
	if r.RingVersion() != 1 {
		t.Fatalf("initial RingVersion = %d, want 1", r.RingVersion())
	}
	mustAddNode(t, r, "node-c", 256)
	plan := mustPlan(t, r)
	mustRunAll(t, r, plan)
	if version, err := r.CommitRing(); err != nil || version != 2 {
		t.Fatalf("CommitRing = %d,%v want 2,nil", version, err)
	}
	if r.RingVersion() != 2 {
		t.Fatalf("RingVersion = %d, want 2", r.RingVersion())
	}
	stats := r.Stats()
	if stats.RingVersion != 2 || stats.Nodes != 3 || stats.Shards != 64 {
		t.Fatalf("stats = %+v, want version 2, 3 nodes, 64 shards", stats)
	}
	load, ok := r.NodeLoad("node-c")
	if !ok || load.Shards == 0 || load.State != impl.NodeStateActive {
		t.Fatalf("node-c load = %+v,%v want active with shards", load, ok)
	}
	owned := 0
	for _, key := range routeKeys() {
		owner, err := r.Owner(key)
		if err != nil {
			t.Fatalf("Owner(%q) failed: %v", key, err)
		}
		if owner == "node-c" {
			owned++
		}
	}
	if owned == 0 {
		t.Fatal("no routed key landed on node-c after commit")
	}
}

func TestSetCapacityKeepsExistingOwnership(t *testing.T) {
	r := mustRing(t)
	keys := routeKeys()
	before := ownersOf(t, r, keys)

	if err := r.SetCapacity("node-a", 1); err != nil {
		t.Fatalf("SetCapacity failed: %v", err)
	}
	for _, key := range keys {
		after, err := r.Owner(key)
		if err != nil {
			t.Fatalf("Owner(%q) failed: %v", key, err)
		}
		if after != before[key] {
			t.Fatalf("Owner(%q) changed from %q to %q after lowering capacity", key, before[key], after)
		}
	}
	load, ok := r.NodeLoad("node-a")
	if !ok || load.Capacity != 1 {
		t.Fatalf("node-a load = %+v,%v want capacity 1", load, ok)
	}
	if err := r.SetCapacity("node-a", 0); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidCapacity", err)
	}
	if err := r.SetCapacity("node-ghost", 5); !errors.Is(err, impl.ErrNodeNotFound) {
		t.Fatalf("unknown node capacity error = %v, want ErrNodeNotFound", err)
	}
}

func TestNodeLoadAndStats(t *testing.T) {
	r := mustRing(t)

	loadA, ok := r.NodeLoad("node-a")
	if !ok || loadA.State != impl.NodeStateActive {
		t.Fatalf("node-a load = %+v,%v want active", loadA, ok)
	}
	loadB, ok := r.NodeLoad("node-b")
	if !ok {
		t.Fatal("node-b load missing")
	}
	if loadA.Shards == 0 || loadB.Shards == 0 {
		t.Fatalf("shard split = %d/%d, want both above zero", loadA.Shards, loadB.Shards)
	}
	if loadA.Shards+loadB.Shards != 64 {
		t.Fatalf("owned shards = %d, want 64", loadA.Shards+loadB.Shards)
	}
	stats := r.Stats()
	if stats.Nodes != 2 || stats.Shards != 64 || stats.RingVersion != 1 {
		t.Fatalf("stats = %+v, want 2 nodes, 64 shards, version 1", stats)
	}
	if _, ok := r.NodeLoad("node-ghost"); ok {
		t.Fatal("NodeLoad reported an unknown node")
	}
}

func TestExportRestoreKeepsRing(t *testing.T) {
	r := mustRing(t)
	mustAddNode(t, r, "node-c", 256)
	plan := mustPlan(t, r)
	mustRunAll(t, r, plan)
	if _, err := r.CommitRing(); err != nil {
		t.Fatalf("CommitRing failed: %v", err)
	}
	keys := routeKeys()
	before := ownersOf(t, r, keys)

	data, err := r.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	restored := impl.NewShardRingRouter(ringConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.RingVersion() != 2 {
		t.Fatalf("restored RingVersion = %d, want 2", restored.RingVersion())
	}
	for _, key := range keys {
		after, err := restored.Owner(key)
		if err != nil {
			t.Fatalf("restored Owner(%q) failed: %v", key, err)
		}
		if after != before[key] {
			t.Fatalf("restored Owner(%q) = %q, want %q", key, after, before[key])
		}
	}
	load, ok := restored.NodeLoad("node-c")
	if !ok || load.Shards == 0 {
		t.Fatalf("restored node-c load = %+v,%v want shards", load, ok)
	}
	if vnodes := mustAddNode(t, restored, "node-d", 256); vnodes != 8 {
		t.Fatalf("post-restore AddNode virtual nodes = %d, want 8", vnodes)
	}
	if _, err := restored.PlanMigration(); err != nil {
		t.Fatalf("post-restore PlanMigration failed: %v", err)
	}
}

func TestRestoreRejectsMalformedAndRegression(t *testing.T) {
	r := mustRing(t)
	if err := r.Restore([]byte("not-a-ring-snapshot")); !errors.Is(err, impl.ErrBadRingSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadRingSnapshot", err)
	}
	if r.RingVersion() != 1 {
		t.Fatalf("RingVersion after failed Restore = %d, want 1", r.RingVersion())
	}

	oldData, err := r.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	higher := mustRing(t)
	mustAddNode(t, higher, "node-c", 256)
	plan := mustPlan(t, higher)
	mustRunAll(t, higher, plan)
	if _, err := higher.CommitRing(); err != nil {
		t.Fatalf("CommitRing failed: %v", err)
	}
	if higher.RingVersion() != 2 {
		t.Fatalf("higher RingVersion = %d, want 2", higher.RingVersion())
	}
	if err := higher.Restore(oldData); !errors.Is(err, impl.ErrRingVersionRegression) {
		t.Fatalf("regressing Restore error = %v, want ErrRingVersionRegression", err)
	}
	if higher.RingVersion() != 2 {
		t.Fatalf("RingVersion after failed regression = %d, want 2", higher.RingVersion())
	}
}

func TestConcurrentOwnersDuringNodeChange(t *testing.T) {
	r := mustRing(t)
	keys := routeKeys()
	allowed := map[string]bool{"node-a": true, "node-b": true, "node-c": true}

	errCh := make(chan error, 512)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				key := keys[(worker*17+i)%len(keys)]
				owner, err := r.Owner(key)
				if err != nil {
					errCh <- fmt.Errorf("Owner(%q) failed: %w", key, err)
					return
				}
				if !allowed[owner] {
					errCh <- fmt.Errorf("Owner(%q) = %q, not an active node", key, owner)
					return
				}
			}
		}(worker)
	}

	mustAddNode(t, r, "node-c", 256)
	plan := mustPlan(t, r)
	mustRunAll(t, r, plan)
	if _, err := r.CommitRing(); err != nil {
		t.Fatalf("CommitRing failed: %v", err)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent reader: %v", err)
	}

	if r.RingVersion() != 2 {
		t.Fatalf("RingVersion = %d, want 2", r.RingVersion())
	}
	for _, key := range keys {
		owner, err := r.Owner(key)
		if err != nil {
			t.Fatalf("final Owner(%q) failed: %v", key, err)
		}
		atVersion, err := r.OwnerAt(key, r.RingVersion())
		if err != nil || atVersion != owner {
			t.Fatalf("final OwnerAt(%q) = %q,%v want %q", key, atVersion, err, owner)
		}
	}
}
