package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-cloud2-04"
)

func newPlanner(cfg impl.PlannerConfig) *impl.TopologySpreadPlanner {
	return impl.NewTopologySpreadPlanner(cfg)
}

func webSelector() map[string]string {
	return map[string]string{"app": "web"}
}

func zoneConstraint() impl.Constraint {
	return impl.Constraint{
		Name:              "zone",
		TopologyKey:       "zone",
		Selector:          webSelector(),
		MaxSkew:           3,
		WhenUnsatisfiable: impl.DoNotSchedule,
	}
}

func webPod(name, node string) impl.PodInfo {
	return impl.PodInfo{Name: name, Node: node, Labels: webSelector()}
}

func mustConstraints(t *testing.T, p *impl.TopologySpreadPlanner, constraints ...impl.Constraint) {
	t.Helper()
	if err := p.SetConstraints(constraints); err != nil {
		t.Fatalf("SetConstraints failed: %v", err)
	}
}

func mustObserve(t *testing.T, p *impl.TopologySpreadPlanner, node impl.NodeInfo, pods ...impl.PodInfo) {
	t.Helper()
	if err := p.Observe(node, pods); err != nil {
		t.Fatalf("Observe(%s) failed: %v", node.Name, err)
	}
}

func mustCounts(t *testing.T, p *impl.TopologySpreadPlanner, constraint string) map[string]int {
	t.Helper()
	counts, err := p.DomainCounts(constraint)
	if err != nil {
		t.Fatalf("DomainCounts(%s) failed: %v", constraint, err)
	}
	return counts
}

func TestSetConstraintsValidatesAndLimits(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	base := zoneConstraint()

	cases := []impl.Constraint{
		{Name: " ", TopologyKey: "zone", Selector: webSelector(), MaxSkew: 1, WhenUnsatisfiable: impl.DoNotSchedule},
		{Name: "zone", TopologyKey: " ", Selector: webSelector(), MaxSkew: 1, WhenUnsatisfiable: impl.DoNotSchedule},
		{Name: "zone", TopologyKey: "zone", Selector: webSelector(), MaxSkew: 0, WhenUnsatisfiable: impl.DoNotSchedule},
		{Name: "zone", TopologyKey: "zone", Selector: webSelector(), MaxSkew: 1, MinDomains: -1, WhenUnsatisfiable: impl.DoNotSchedule},
		{Name: "zone", TopologyKey: "zone", Selector: webSelector(), MaxSkew: 1, WhenUnsatisfiable: "Maybe"},
	}
	for i, c := range cases {
		if err := p.SetConstraints([]impl.Constraint{c}); !errors.Is(err, impl.ErrInvalidConstraint) {
			t.Fatalf("case %d error = %v, want ErrInvalidConstraint", i, err)
		}
	}

	dup := base
	if err := p.SetConstraints([]impl.Constraint{base, dup}); !errors.Is(err, impl.ErrInvalidConstraint) {
		t.Fatalf("duplicate name error = %v, want ErrInvalidConstraint", err)
	}

	limited := newPlanner(impl.PlannerConfig{MaxConstraints: 1})
	if err := limited.SetConstraints([]impl.Constraint{zoneConstraint(), {Name: "rack", TopologyKey: "rack", Selector: webSelector(), MaxSkew: 1, WhenUnsatisfiable: impl.ScheduleAnyway}}); !errors.Is(err, impl.ErrConstraintLimit) {
		t.Fatalf("constraint limit error = %v, want ErrConstraintLimit", err)
	}
}

func TestObserveValidatesAndEnforcesLimits(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	if err := p.Observe(impl.NodeInfo{Name: " "}, nil); !errors.Is(err, impl.ErrInvalidNode) {
		t.Fatalf("blank node error = %v, want ErrInvalidNode", err)
	}
	if err := p.Observe(impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, []impl.PodInfo{webPod("p1", "n2")}); !errors.Is(err, impl.ErrPodNodeMismatch) {
		t.Fatalf("pod node mismatch error = %v, want ErrPodNodeMismatch", err)
	}
	if err := p.Observe(impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, []impl.PodInfo{webPod("p1", "n1"), webPod("p1", "n1")}); !errors.Is(err, impl.ErrDuplicatePod) {
		t.Fatalf("duplicate pod error = %v, want ErrDuplicatePod", err)
	}

	nodeLimited := newPlanner(impl.PlannerConfig{MaxNodes: 1})
	mustObserve(t, nodeLimited, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}})
	if err := nodeLimited.Observe(impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}}, nil); !errors.Is(err, impl.ErrNodeLimit) {
		t.Fatalf("node limit error = %v, want ErrNodeLimit", err)
	}

	podLimited := newPlanner(impl.PlannerConfig{MaxPods: 2})
	if err := podLimited.Observe(impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, []impl.PodInfo{webPod("p1", "n1"), webPod("p2", "n1"), webPod("p3", "n1")}); !errors.Is(err, impl.ErrPodLimit) {
		t.Fatalf("pod limit error = %v, want ErrPodLimit", err)
	}

	domainLimited := newPlanner(impl.PlannerConfig{MaxDomains: 1})
	mustConstraints(t, domainLimited, zoneConstraint())
	mustObserve(t, domainLimited, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"))
	if err := domainLimited.Observe(impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}}, []impl.PodInfo{webPod("p2", "n2")}); !errors.Is(err, impl.ErrDomainLimit) {
		t.Fatalf("domain limit error = %v, want ErrDomainLimit", err)
	}
}

func TestDomainCountsFollowSelectorAndTopology(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustConstraints(t, p, zoneConstraint())
	mustObserve(t, p,
		impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}},
		webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p,
		impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}},
		webPod("p3", "n2"))
	mustObserve(t, p, impl.NodeInfo{Name: "n3"}, webPod("p4", "n3"))

	counts := mustCounts(t, p, "zone")
	if len(counts) != 2 {
		t.Fatalf("domain counts = %v, want exactly two domains", counts)
	}
	if counts["a"] != 2 || counts["b"] != 1 {
		t.Fatalf("domain counts = %v, want a=2 b=1", counts)
	}
}

func TestScoreReflectsSkewAfterPlacement(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustConstraints(t, p, zoneConstraint())
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}}, webPod("p3", "n2"))

	ontoB, err := p.Score(webPod("cand", "n2"), "n2")
	if err != nil {
		t.Fatalf("Score(n2) failed: %v", err)
	}
	if ontoB.Skew != 0 || ontoB.Domain != "b" {
		t.Fatalf("Score(n2) = %+v, want skew 0 in domain b", ontoB)
	}
	ontoA, err := p.Score(webPod("cand", "n1"), "n1")
	if err != nil {
		t.Fatalf("Score(n1) failed: %v", err)
	}
	if ontoA.Skew != 2 || ontoA.Domain != "a" {
		t.Fatalf("Score(n1) = %+v, want skew 2 in domain a", ontoA)
	}
}

func TestFeasibleRejectsHardViolation(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	c := zoneConstraint()
	c.MaxSkew = 1
	mustConstraints(t, p, c)
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}}, webPod("p3", "n2"))

	ok, err := p.Feasible(webPod("cand", "n1"), "n1")
	if err != nil {
		t.Fatalf("Feasible(n1) failed: %v", err)
	}
	if ok {
		t.Fatal("Feasible(n1) = true, want false under hard maxSkew 1")
	}
	ok, err = p.Feasible(webPod("cand", "n2"), "n2")
	if err != nil {
		t.Fatalf("Feasible(n2) failed: %v", err)
	}
	if !ok {
		t.Fatal("Feasible(n2) = false, want true")
	}
}

func TestScoreSoftConstraintPrefersLowSkew(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	c := zoneConstraint()
	c.MaxSkew = 2
	c.WhenUnsatisfiable = impl.ScheduleAnyway
	mustConstraints(t, p, c)
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}})

	ontoA, err := p.Score(webPod("cand", "n1"), "n1")
	if err != nil {
		t.Fatalf("Score(n1) failed: %v", err)
	}
	ontoB, err := p.Score(webPod("cand", "n2"), "n2")
	if err != nil {
		t.Fatalf("Score(n2) failed: %v", err)
	}
	if ontoB.Value <= ontoA.Value {
		t.Fatalf("values = b:%d a:%d, want the empty domain to score higher", ontoB.Value, ontoA.Value)
	}
}

func TestScoreErrorsForNoConstraintUnknownNodeAndMissingKey(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	if _, err := p.Score(webPod("cand", "n1"), "n1"); !errors.Is(err, impl.ErrNoConstraints) {
		t.Fatalf("no constraint Score error = %v, want ErrNoConstraints", err)
	}
	if _, err := p.Feasible(webPod("cand", "n1"), "n1"); !errors.Is(err, impl.ErrNoConstraints) {
		t.Fatalf("no constraint Feasible error = %v, want ErrNoConstraints", err)
	}
	if _, err := p.Rebalance(webPod("cand", "n1")); !errors.Is(err, impl.ErrNoConstraints) {
		t.Fatalf("no constraint Rebalance error = %v, want ErrNoConstraints", err)
	}

	mustConstraints(t, p, zoneConstraint())
	if _, err := p.Score(webPod("cand", "ghost"), "ghost"); !errors.Is(err, impl.ErrNodeUnknown) {
		t.Fatalf("unknown node error = %v, want ErrNodeUnknown", err)
	}
	mustObserve(t, p, impl.NodeInfo{Name: "n3", Labels: map[string]string{"rack": "r1"}})
	if _, err := p.Score(webPod("cand", "n3"), "n3"); !errors.Is(err, impl.ErrMissingTopologyKey) {
		t.Fatalf("missing topology key error = %v, want ErrMissingTopologyKey", err)
	}
}

func TestExplainReportsEachConstraint(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	zone := zoneConstraint()
	rack := impl.Constraint{
		Name:              "rack",
		TopologyKey:       "rack",
		Selector:          webSelector(),
		MaxSkew:           2,
		WhenUnsatisfiable: impl.ScheduleAnyway,
	}
	mustConstraints(t, p, zone, rack)
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a", "rack": "r1"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b", "rack": "r1"}}, webPod("p3", "n2"))

	lines, err := p.Explain(webPod("cand", "n2"), "n2")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("Explain lines = %v, want two lines", lines)
	}
	if !strings.Contains(lines[0], "zone") || !strings.Contains(lines[0], "domain=b") {
		t.Fatalf("first line = %q, want the zone domain b", lines[0])
	}
	if !strings.Contains(lines[1], "rack") || !strings.Contains(lines[1], "domain=r1") {
		t.Fatalf("second line = %q, want the rack domain r1", lines[1])
	}
}

func TestRebalanceOrdersNodesByResultingSkew(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	c := zoneConstraint()
	c.MaxSkew = 5
	mustConstraints(t, p, c)
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}})

	nodes, err := p.Rebalance(webPod("cand", "n1"))
	if err != nil {
		t.Fatalf("Rebalance failed: %v", err)
	}
	if len(nodes) != 2 || nodes[0] != "n2" || nodes[1] != "n1" {
		t.Fatalf("Rebalance = %v, want [n2 n1]", nodes)
	}
}

func TestObserveReplacesNodePods(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustConstraints(t, p, zoneConstraint())
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	if counts := mustCounts(t, p, "zone"); counts["a"] != 2 {
		t.Fatalf("counts after first observe = %v, want a=2", counts)
	}
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"))
	if counts := mustCounts(t, p, "zone"); counts["a"] != 1 {
		t.Fatalf("counts after replacement = %v, want a=1", counts)
	}
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}})
	if counts := mustCounts(t, p, "zone"); counts["a"] != 0 {
		t.Fatalf("counts after empty observe = %v, want a=0", counts)
	}
}

func TestConstraintReplacementRecomputesDomains(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustConstraints(t, p, zoneConstraint())
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a", "rack": "r1"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b", "rack": "r2"}}, webPod("p3", "n2"))
	if counts := mustCounts(t, p, "zone"); counts["a"] != 2 || counts["b"] != 1 {
		t.Fatalf("zone counts = %v, want a=2 b=1", counts)
	}

	rack := impl.Constraint{
		Name:              "rack",
		TopologyKey:       "rack",
		Selector:          webSelector(),
		MaxSkew:           2,
		WhenUnsatisfiable: impl.DoNotSchedule,
	}
	mustConstraints(t, p, rack)
	counts := mustCounts(t, p, "rack")
	if counts["r1"] != 2 || counts["r2"] != 1 {
		t.Fatalf("rack counts = %v, want r1=2 r2=1", counts)
	}
	if _, err := p.DomainCounts("zone"); !errors.Is(err, impl.ErrInvalidConstraint) {
		t.Fatalf("dropped constraint error = %v, want ErrInvalidConstraint", err)
	}
}

func TestSnapshotRestoreKeepsCountsAndScores(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustConstraints(t, p, zoneConstraint())
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}}, webPod("p3", "n2"))
	before, err := p.Score(webPod("cand", "n1"), "n1")
	if err != nil {
		t.Fatalf("Score before snapshot failed: %v", err)
	}
	snap, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := newPlanner(impl.PlannerConfig{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if counts := mustCounts(t, restored, "zone"); counts["a"] != 2 || counts["b"] != 1 {
		t.Fatalf("restored counts = %v, want a=2 b=1", counts)
	}
	after, err := restored.Score(webPod("cand", "n1"), "n1")
	if err != nil {
		t.Fatalf("Score after restore failed: %v", err)
	}
	if after.Skew != before.Skew || after.Domain != before.Domain {
		t.Fatalf("score after restore = %+v, want %+v", after, before)
	}
	if got := len(restored.Nodes()); got != 2 {
		t.Fatalf("restored node count = %d, want 2", got)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustConstraints(t, p, zoneConstraint())
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"))

	if err := p.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if counts := mustCounts(t, p, "zone"); counts["a"] != 1 {
		t.Fatalf("counts after bad restore = %v, want a=1", counts)
	}
}

func TestFeasibleAllowsSoftViolation(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	c := zoneConstraint()
	c.MaxSkew = 1
	c.WhenUnsatisfiable = impl.ScheduleAnyway
	mustConstraints(t, p, c)
	mustObserve(t, p, impl.NodeInfo{Name: "n1", Labels: map[string]string{"zone": "a"}}, webPod("p1", "n1"), webPod("p2", "n1"))
	mustObserve(t, p, impl.NodeInfo{Name: "n2", Labels: map[string]string{"zone": "b"}}, webPod("p3", "n2"))

	ok, err := p.Feasible(webPod("cand", "n1"), "n1")
	if err != nil {
		t.Fatalf("Feasible(n1) failed: %v", err)
	}
	if !ok {
		t.Fatal("Feasible(n1) = false, want true because the soft constraint must not filter")
	}
}

func TestConcurrentObserveUpdatesCounts(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustConstraints(t, p, zoneConstraint())

	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			node := "n" + string(rune('1'+n))
			zone := "a"
			if n >= 3 {
				zone = "b"
			}
			pods := []impl.PodInfo{webPod(node+"-p1", node), webPod(node+"-p2", node)}
			if err := p.Observe(impl.NodeInfo{Name: node, Labels: map[string]string{"zone": zone}}, pods); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Observe failed: %v", err)
	}
	counts := mustCounts(t, p, "zone")
	if counts["a"] != 6 || counts["b"] != 4 {
		t.Fatalf("counts = %v, want a=6 b=4", counts)
	}
	if got := len(p.Nodes()); got != 5 {
		t.Fatalf("node count = %d, want 5", got)
	}
}
