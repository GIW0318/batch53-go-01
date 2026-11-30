package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-cloud2-03"
)

func newGate(cfg impl.GateConfig) *impl.NodePoolSkewGate {
	return impl.NewNodePoolSkewGate(cfg)
}

func mustCP(t *testing.T, g *impl.NodePoolSkewGate, version string) {
	t.Helper()
	if err := g.SetControlPlane(version); err != nil {
		t.Fatalf("SetControlPlane(%s) failed: %v", version, err)
	}
}

func mustPool(t *testing.T, g *impl.NodePoolSkewGate, name, version string, nodes ...string) {
	t.Helper()
	if err := g.RegisterPool(impl.PoolSpec{Name: name, Version: version, Nodes: nodes}); err != nil {
		t.Fatalf("RegisterPool(%s) failed: %v", name, err)
	}
}

func mustPlan(t *testing.T, g *impl.NodePoolSkewGate, pool, target string, maxUnavailable, maxSkew int) impl.PlanStatus {
	t.Helper()
	p, err := g.Plan(pool, target, maxUnavailable, maxSkew)
	if err != nil {
		t.Fatalf("Plan(%s,%s) failed: %v", pool, target, err)
	}
	return p
}

func TestSetControlPlaneParsesVersion(t *testing.T) {
	g := newGate(impl.GateConfig{})

	if err := g.SetControlPlane("1.28"); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("short version error = %v, want ErrInvalidVersion", err)
	}
	if err := g.SetControlPlane("v1.28.3"); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("prefixed version error = %v, want ErrInvalidVersion", err)
	}
	mustCP(t, g, "1.28.3")
	if got := g.ControlPlane(); got != "1.28.3" {
		t.Fatalf("ControlPlane = %q, want 1.28.3", got)
	}
}

func TestRegisterPoolValidatesAndDeduplicates(t *testing.T) {
	g := newGate(impl.GateConfig{})

	if err := g.RegisterPool(impl.PoolSpec{Name: " ", Version: "1.28.0", Nodes: []string{"n1"}}); !errors.Is(err, impl.ErrInvalidPool) {
		t.Fatalf("blank pool error = %v, want ErrInvalidPool", err)
	}
	if err := g.RegisterPool(impl.PoolSpec{Name: "a", Version: "bad", Nodes: []string{"n1"}}); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("bad version error = %v, want ErrInvalidVersion", err)
	}
	if err := g.RegisterPool(impl.PoolSpec{Name: "a", Version: "1.28.0"}); !errors.Is(err, impl.ErrInvalidPool) {
		t.Fatalf("empty node list error = %v, want ErrInvalidPool", err)
	}
	if err := g.RegisterPool(impl.PoolSpec{Name: "a", Version: "1.28.0", Nodes: []string{"n1", "n1"}}); !errors.Is(err, impl.ErrInvalidPool) {
		t.Fatalf("duplicate node error = %v, want ErrInvalidPool", err)
	}

	mustPool(t, g, "a", "1.28.0", "n1", "n2")
	if err := g.RegisterPool(impl.PoolSpec{Name: "a", Version: "1.28.1", Nodes: []string{"n3"}}); !errors.Is(err, impl.ErrPoolExists) {
		t.Fatalf("duplicate pool error = %v, want ErrPoolExists", err)
	}
	status, ok := g.Pool("a")
	if !ok || status.NodeCount != 2 || status.Version != "1.28.0" {
		t.Fatalf("Pool(a) = %+v ok=%v, want two nodes at 1.28.0", status, ok)
	}
	if _, ok := g.Pool("ghost"); ok {
		t.Fatal("Pool(ghost) exists")
	}
}

func TestPlanRejectsUnknownPoolAndInvalidRequests(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.29.2")
	mustPool(t, g, "a", "1.28.3", "n1")

	if _, err := g.Plan("ghost", "1.29.0", 1, 1); !errors.Is(err, impl.ErrPoolNotFound) {
		t.Fatalf("unknown pool error = %v, want ErrPoolNotFound", err)
	}
	if _, err := g.Plan("a", "x", 1, 1); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("bad target error = %v, want ErrInvalidVersion", err)
	}
	if _, err := g.Plan("a", "1.28.3", 1, 1); !errors.Is(err, impl.ErrInvalidPlan) {
		t.Fatalf("same version error = %v, want ErrInvalidPlan", err)
	}
	if _, err := g.Plan("a", "1.29.0", 0, 1); !errors.Is(err, impl.ErrInvalidPlan) {
		t.Fatalf("zero maxUnavailable error = %v, want ErrInvalidPlan", err)
	}
}

func TestPlanRejectsCrossMinorUpgrade(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.29.0")
	mustPool(t, g, "a", "1.27.1", "n1")

	if _, err := g.Plan("a", "1.29.0", 1, 2); !errors.Is(err, impl.ErrCrossMinorUpgrade) {
		t.Fatalf("two minor jump error = %v, want ErrCrossMinorUpgrade", err)
	}
	if _, err := g.Plan("a", "1.26.9", 1, 2); !errors.Is(err, impl.ErrCrossMinorUpgrade) {
		t.Fatalf("downgrade error = %v, want ErrCrossMinorUpgrade", err)
	}
}

func TestPlanRejectsTargetAboveControlPlane(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.28.0")
	mustPool(t, g, "a", "1.28.0", "n1")

	if _, err := g.Plan("a", "1.29.0", 1, 2); !errors.Is(err, impl.ErrControlPlaneBehind) {
		t.Fatalf("target above control plane error = %v, want ErrControlPlaneBehind", err)
	}
}

func TestPlanRejectsSkewAboveLimit(t *testing.T) {
	g := newGate(impl.GateConfig{MaxSkew: 1})
	mustCP(t, g, "1.30.0")
	mustPool(t, g, "a", "1.27.2", "n1")

	if _, err := g.Plan("a", "1.28.3", 1, 1); !errors.Is(err, impl.ErrSkewExceeded) {
		t.Fatalf("cluster skew error = %v, want ErrSkewExceeded", err)
	}
	if _, err := g.Plan("a", "1.28.0", 1, 2); !errors.Is(err, impl.ErrSkewExceeded) {
		t.Fatalf("requested skew error = %v, want ErrSkewExceeded", err)
	}
}

func TestPlanSplitsBatchesByMaxUnavailable(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.30.2")
	mustPool(t, g, "a", "1.29.2", "n1", "n2", "n3", "n4", "n5")

	p := mustPlan(t, g, "a", "1.30.1", 2, 1)
	if p.State != impl.PlanPlanned || p.CurrentBatch != -1 || p.TotalBatches != 3 {
		t.Fatalf("plan header = %+v, want planned with 3 batches and current -1", p)
	}
	want := [][]string{{"n1", "n2"}, {"n3", "n4"}, {"n5"}}
	if len(p.Batches) != len(want) {
		t.Fatalf("batch count = %d, want %d", len(p.Batches), len(want))
	}
	for i, nodes := range want {
		if p.Batches[i].Index != i || len(p.Batches[i].Nodes) != len(nodes) {
			t.Fatalf("batch %d = %+v, want nodes %v", i, p.Batches[i], nodes)
		}
		for j := range nodes {
			if p.Batches[i].Nodes[j] != nodes[j] {
				t.Fatalf("batch %d nodes = %v, want %v", i, p.Batches[i].Nodes, nodes)
			}
		}
	}
}

func TestStartBatchIsSequential(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.30.2")
	mustPool(t, g, "a", "1.29.0", "n1", "n2")
	p := mustPlan(t, g, "a", "1.30.0", 1, 1)

	idx, err := g.StartBatch(p.ID)
	if err != nil || idx != 0 {
		t.Fatalf("first StartBatch = (%d,%v), want (0,nil)", idx, err)
	}
	if _, err := g.StartBatch(p.ID); !errors.Is(err, impl.ErrBatchIncomplete) {
		t.Fatalf("second StartBatch error = %v, want ErrBatchIncomplete", err)
	}
	if err := g.ReportNode(p.ID, "n2", "1.30.0"); !errors.Is(err, impl.ErrNodeNotInBatch) {
		t.Fatalf("future batch report error = %v, want ErrNodeNotInBatch", err)
	}
	status, err := g.Status(p.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.State != impl.PlanRunning || status.CurrentBatch != 0 || status.Batches[0].State != impl.BatchRunning {
		t.Fatalf("status = %+v, want running batch 0", status)
	}
}

func TestConcurrentReportsThenVerifyAdvances(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.30.2")
	mustPool(t, g, "a", "1.29.0", "n1", "n2", "n3", "n4")
	p := mustPlan(t, g, "a", "1.30.0", 2, 1)

	if _, err := g.StartBatch(p.ID); err != nil {
		t.Fatalf("StartBatch failed: %v", err)
	}
	status, err := g.Status(p.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	nodes := status.Batches[0].Nodes
	var wg sync.WaitGroup
	errs := make(chan error, len(nodes))
	for _, id := range nodes {
		wg.Add(1)
		go func(node string) {
			defer wg.Done()
			if err := g.ReportNode(p.ID, node, "1.30.0"); err != nil {
				errs <- err
			}
		}(id)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ReportNode failed: %v", err)
	}
	if err := g.Verify(p.ID); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	status, err = g.Status(p.ID)
	if err != nil {
		t.Fatalf("Status after verify failed: %v", err)
	}
	if status.Batches[0].State != impl.BatchVerified || status.State != impl.PlanRunning {
		t.Fatalf("status after verify = %+v, want verified batch and running plan", status)
	}
	idx, err := g.StartBatch(p.ID)
	if err != nil || idx != 1 {
		t.Fatalf("next StartBatch = (%d,%v), want (1,nil)", idx, err)
	}
}

func TestVerifyFailurePausesPlan(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.30.2")
	mustPool(t, g, "a", "1.29.0", "n1", "n2")
	p := mustPlan(t, g, "a", "1.30.0", 2, 1)

	if _, err := g.StartBatch(p.ID); err != nil {
		t.Fatalf("StartBatch failed: %v", err)
	}
	if err := g.ReportNode(p.ID, "n1", "1.30.0"); err != nil {
		t.Fatalf("ReportNode(n1) failed: %v", err)
	}
	if err := g.ReportNode(p.ID, "n2", "1.29.0"); err != nil {
		t.Fatalf("ReportNode(n2) failed: %v", err)
	}
	if err := g.Verify(p.ID); !errors.Is(err, impl.ErrVerifyFailed) {
		t.Fatalf("Verify error = %v, want ErrVerifyFailed", err)
	}
	status, err := g.Status(p.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.State != impl.PlanPaused || status.Batches[0].State != impl.BatchFailed {
		t.Fatalf("status = %+v, want paused plan and failed batch", status)
	}
	if _, err := g.StartBatch(p.ID); !errors.Is(err, impl.ErrVerifyFailed) {
		t.Fatalf("StartBatch after pause error = %v, want ErrVerifyFailed", err)
	}
}

func TestPlanCompletionCommitsPoolVersion(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.29.2")
	mustPool(t, g, "a", "1.28.3", "n1", "n2")
	p := mustPlan(t, g, "a", "1.29.1", 2, 1)

	if _, err := g.StartBatch(p.ID); err != nil {
		t.Fatalf("StartBatch failed: %v", err)
	}
	for _, node := range []string{"n1", "n2"} {
		if err := g.ReportNode(p.ID, node, "1.29.1"); err != nil {
			t.Fatalf("ReportNode(%s) failed: %v", node, err)
		}
	}
	if err := g.Verify(p.ID); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	status, err := g.Status(p.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.State != impl.PlanCompleted {
		t.Fatalf("plan state = %s, want completed", status.State)
	}
	pool, ok := g.Pool("a")
	if !ok || pool.Version != "1.29.1" {
		t.Fatalf("Pool(a) = %+v ok=%v, want version 1.29.1", pool, ok)
	}
}

func TestRollbackReturnsToPlanStartVersion(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.29.2")
	mustPool(t, g, "a", "1.28.3", "n1", "n2", "n3")
	p := mustPlan(t, g, "a", "1.29.1", 1, 1)

	if _, err := g.StartBatch(p.ID); err != nil {
		t.Fatalf("StartBatch failed: %v", err)
	}
	if err := g.ReportNode(p.ID, "n1", "1.29.1"); err != nil {
		t.Fatalf("ReportNode failed: %v", err)
	}
	if err := g.Verify(p.ID); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if err := g.Rollback(p.ID); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	status, err := g.Status(p.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status.State != impl.PlanRolledBack {
		t.Fatalf("plan state = %s, want rolled_back", status.State)
	}
	for _, node := range []string{"n1", "n2", "n3"} {
		if got := status.NodeVersions[node]; got != "1.28.3" {
			t.Fatalf("node %s version = %s, want 1.28.3", node, got)
		}
	}
	pool, ok := g.Pool("a")
	if !ok || pool.Version != "1.28.3" {
		t.Fatalf("Pool(a) = %+v ok=%v, want version 1.28.3", pool, ok)
	}
	if _, err := g.StartBatch(p.ID); !errors.Is(err, impl.ErrBatchNotRunning) {
		t.Fatalf("StartBatch after rollback error = %v, want ErrBatchNotRunning", err)
	}
}

func TestNodeAndBatchLimits(t *testing.T) {
	nodeLimited := newGate(impl.GateConfig{MaxNodesPerPool: 2})
	mustPool(t, nodeLimited, "a", "1.29.0", "n1", "n2")
	if err := nodeLimited.RegisterNode("a", "n3", "1.29.0"); !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("node limit error = %v, want ErrNodeLimit", err)
	}

	batchLimited := newGate(impl.GateConfig{MaxBatches: 1})
	mustCP(t, batchLimited, "1.30.2")
	mustPool(t, batchLimited, "a", "1.29.0", "n1", "n2")
	if _, err := batchLimited.Plan("a", "1.30.0", 1, 1); !errors.Is(err, impl.ErrBatchLimit) {
		t.Fatalf("batch limit error = %v, want ErrBatchLimit", err)
	}
}

func TestSnapshotRestoreKeepsPlanProgress(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.30.2")
	mustPool(t, g, "a", "1.29.0", "n1", "n2")
	p := mustPlan(t, g, "a", "1.30.0", 2, 1)
	if _, err := g.StartBatch(p.ID); err != nil {
		t.Fatalf("StartBatch failed: %v", err)
	}
	if err := g.ReportNode(p.ID, "n1", "1.30.0"); err != nil {
		t.Fatalf("ReportNode(n1) failed: %v", err)
	}
	snap, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := newGate(impl.GateConfig{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	status, err := restored.Status(p.ID)
	if err != nil {
		t.Fatalf("Status after restore failed: %v", err)
	}
	if status.State != impl.PlanRunning || status.CurrentBatch != 0 || status.NodeVersions["n1"] != "1.30.0" {
		t.Fatalf("restored status = %+v, want running batch 0 with n1 upgraded", status)
	}
	if err := restored.ReportNode(p.ID, "n2", "1.30.0"); err != nil {
		t.Fatalf("ReportNode(n2) after restore failed: %v", err)
	}
	if err := restored.Verify(p.ID); err != nil {
		t.Fatalf("Verify after restore failed: %v", err)
	}
	pool, ok := restored.Pool("a")
	if !ok || pool.Version != "1.30.0" {
		t.Fatalf("Pool(a) after restore = %+v ok=%v, want version 1.30.0", pool, ok)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	g := newGate(impl.GateConfig{})
	mustCP(t, g, "1.29.2")
	mustPool(t, g, "a", "1.28.3", "n1")
	if _, err := g.Plan("a", "1.29.1", 1, 1); err != nil {
		t.Fatalf("Plan failed: %v", err)
	}

	if err := g.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := g.Pool("a"); !ok {
		t.Fatal("pool lost after bad restore")
	}
	if got := g.ControlPlane(); got != "1.29.2" {
		t.Fatalf("ControlPlane after bad restore = %q, want 1.29.2", got)
	}
}
