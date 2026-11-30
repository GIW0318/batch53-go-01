package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-cloud2-01"
)

func newSelector() *impl.PreemptionVictimSelector {
	return impl.NewPreemptionVictimSelector(impl.SelectorConfig{})
}

func mkPod(id, node string, priority, cost int, workload string, minAvailable int, cpu, memory int64) impl.PodSpec {
	return impl.PodSpec{
		ID:       id,
		Node:     node,
		Priority: priority,
		Cost:     cost,
		Workload: workload,
		Budget:   impl.InterruptBudget{MinAvailable: minAvailable},
		Requests: impl.Resource{CPU: cpu, Memory: memory},
	}
}

func mustRegister(t *testing.T, s *impl.PreemptionVictimSelector, pods ...impl.PodSpec) {
	t.Helper()
	for _, p := range pods {
		if err := s.RegisterPod(p); err != nil {
			t.Fatalf("RegisterPod(%s) failed: %v", p.ID, err)
		}
	}
}

func TestRegisterPodValidatesAndRejectsDuplicates(t *testing.T) {
	s := newSelector()

	if err := s.RegisterPod(impl.PodSpec{ID: " ", Node: "n1", Priority: 1}); !errors.Is(err, impl.ErrInvalidPod) {
		t.Fatalf("blank id error = %v, want ErrInvalidPod", err)
	}
	if err := s.RegisterPod(impl.PodSpec{ID: "p", Node: "", Priority: 1}); !errors.Is(err, impl.ErrInvalidPod) {
		t.Fatalf("blank node error = %v, want ErrInvalidPod", err)
	}
	if err := s.RegisterPod(impl.PodSpec{ID: "p", Node: "n1", Priority: -1}); !errors.Is(err, impl.ErrInvalidPod) {
		t.Fatalf("negative priority error = %v, want ErrInvalidPod", err)
	}
	if err := s.RegisterPod(impl.PodSpec{ID: "p", Node: "n1", Priority: 1, Budget: impl.InterruptBudget{MinAvailable: -1}}); !errors.Is(err, impl.ErrInvalidPod) {
		t.Fatalf("negative budget error = %v, want ErrInvalidPod", err)
	}

	mustRegister(t, s, mkPod("p", "n1", 1, 1, "w", 0, 1, 1))
	if err := s.RegisterPod(mkPod("p", "n2", 2, 1, "w", 0, 1, 1)); !errors.Is(err, impl.ErrPodExists) {
		t.Fatalf("duplicate error = %v, want ErrPodExists", err)
	}
	if got := len(s.Pods()); got != 1 {
		t.Fatalf("Pods length = %d, want 1", got)
	}
}

func TestVictimsStayOnPreemptorNode(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "wp", 0, 1, 1),
		mkPod("far", "n2", 1, 0, "wf", 0, 1, 1),
		mkPod("near", "n1", 1, 0, "wn", 0, 1, 1),
	)

	got, err := s.Victims("pre", "n1", 100)
	if err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	if len(got) != 1 || got[0] != "near" {
		t.Fatalf("Victims = %v, want [near]", got)
	}
}

func TestVictimsOrderByPriorityCostThenID(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 4, 4),
		mkPod("x1", "n1", 1, 5, "w1", 0, 1, 1),
		mkPod("x2", "n1", 1, 2, "w2", 0, 1, 1),
		mkPod("x3", "n1", 2, 0, "w3", 0, 1, 1),
		mkPod("x0", "n1", 0, 9, "w4", 0, 1, 1),
	)

	got, err := s.Victims("pre", "n1", 50)
	if err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	want := []string{"x0", "x2", "x1", "x3"}
	if len(got) != len(want) {
		t.Fatalf("Victims = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Victims = %v, want %v", got, want)
		}
	}
}

func TestVictimsStopWhenResourcesAreCovered(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 2, 2),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
		mkPod("c", "n1", 2, 3, "wc", 0, 2, 2),
	)

	got, err := s.Victims("pre", "n1", 10)
	if err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Victims = %v, want [a b]", got)
	}
}

func TestVictimsRejectsUnknownPreemptorAndNegativeTime(t *testing.T) {
	s := newSelector()
	mustRegister(t, s, mkPod("pre", "n1", 10, 0, "w0", 0, 1, 1))

	if _, err := s.Victims("ghost", "n1", 1); !errors.Is(err, impl.ErrInvalidPreemptor) {
		t.Fatalf("unknown preemptor error = %v, want ErrInvalidPreemptor", err)
	}
	if _, err := s.Victims("pre", "n1", -1); !errors.Is(err, impl.ErrInvalidTime) {
		t.Fatalf("negative time error = %v, want ErrInvalidTime", err)
	}
}

func TestReserveHoldsVictimsAndFiltersCandidates(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 1, 1),
		mkPod("a", "n1", 1, 1, "w", 1, 1, 1),
		mkPod("b", "n1", 1, 2, "w", 1, 1, 1),
		mkPod("q", "n1", 5, 0, "wq", 0, 5, 5),
	)

	victims, err := s.Victims("pre", "n1", 20)
	if err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	if len(victims) != 1 || victims[0] != "a" {
		t.Fatalf("Victims = %v, want [a]", victims)
	}
	if err := s.Reserve("pre", victims); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	r, ok := s.Reserved("pre")
	if !ok {
		t.Fatal("Reserved(pre) = false, want true")
	}
	if r.Node != "n1" || len(r.Victims) != 1 || r.Victims[0] != "a" {
		t.Fatalf("Reserved = %+v, want node n1 victim a", r)
	}
	if _, err := s.Victims("q", "n1", 21); !errors.Is(err, impl.ErrNoSafeVictims) {
		t.Fatalf("post-reserve Victims error = %v, want ErrNoSafeVictims", err)
	}
}

func TestReserveRejectsUnavailableVictimsAtomically(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 2, 2),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("far", "n2", 1, 2, "wf", 0, 1, 1),
	)

	if err := s.Reserve("pre", []string{"a", "ghost"}); !errors.Is(err, impl.ErrVictimUnavailable) {
		t.Fatalf("unknown victim error = %v, want ErrVictimUnavailable", err)
	}
	if err := s.Reserve("pre", []string{"a", "far"}); !errors.Is(err, impl.ErrVictimUnavailable) {
		t.Fatalf("cross-node victim error = %v, want ErrVictimUnavailable", err)
	}
	if err := s.Reserve("pre", nil); !errors.Is(err, impl.ErrNoSafeVictims) {
		t.Fatalf("empty victim error = %v, want ErrNoSafeVictims", err)
	}
	if _, ok := s.Reserved("pre"); ok {
		t.Fatal("Reserved(pre) = true after failed reservations")
	}
}

func TestReleaseFreesReservation(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 1, 1),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
	)

	victims, err := s.Victims("pre", "n1", 1)
	if err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	if err := s.Reserve("pre", victims); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	if err := s.Release("pre"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if _, ok := s.Reserved("pre"); ok {
		t.Fatal("Reserved(pre) = true after Release")
	}
	again, err := s.Victims("pre", "n1", 2)
	if err != nil {
		t.Fatalf("Victims after release failed: %v", err)
	}
	if len(again) != 1 || again[0] != "a" {
		t.Fatalf("Victims after release = %v, want [a]", again)
	}
}

func TestExplainReplaysLatestDecision(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 2, 2),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
	)

	if _, err := s.Explain("pre"); !errors.Is(err, impl.ErrNoDecision) {
		t.Fatalf("Explain before decision error = %v, want ErrNoDecision", err)
	}
	if _, err := s.Victims("pre", "n1", 77); err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	d, err := s.Explain("pre")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if d.At != 77 || d.Node != "n1" || d.Reserved || len(d.Victims) != 2 {
		t.Fatalf("decision = %+v, want at 77 node n1 two unreserved victims", d)
	}
	if d.Freed.CPU != 2 || d.Freed.Memory != 2 {
		t.Fatalf("Freed = %+v, want cpu 2 memory 2", d.Freed)
	}
	if err := s.Reserve("pre", d.Victims); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	d, err = s.Explain("pre")
	if err != nil {
		t.Fatalf("Explain after reserve failed: %v", err)
	}
	if !d.Reserved {
		t.Fatalf("decision = %+v, want Reserved true", d)
	}
}

func TestRemovePodUpdatesRegistry(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 1, 1),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
	)

	if err := s.RemovePod("a"); err != nil {
		t.Fatalf("RemovePod failed: %v", err)
	}
	if got := len(s.Pods()); got != 2 {
		t.Fatalf("Pods length = %d, want 2", got)
	}
	got, err := s.Victims("pre", "n1", 1)
	if err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	if len(got) != 1 || got[0] != "b" {
		t.Fatalf("Victims = %v, want [b]", got)
	}
	if err := s.RemovePod("ghost"); !errors.Is(err, impl.ErrPodNotFound) {
		t.Fatalf("unknown remove error = %v, want ErrPodNotFound", err)
	}
}

func TestSnapshotRestoreKeepsReservation(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 1, 1),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
		mkPod("c", "n1", 1, 3, "wc", 0, 1, 1),
	)
	victims, err := s.Victims("pre", "n1", 5)
	if err != nil {
		t.Fatalf("Victims failed: %v", err)
	}
	if err := s.Reserve("pre", victims); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := s.Release("pre"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if err := s.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	r, ok := s.Reserved("pre")
	if !ok || len(r.Victims) != 1 || r.Victims[0] != "a" {
		t.Fatalf("restored reservation = %+v ok=%v, want victim a", r, ok)
	}
	mustRegister(t, s, mkPod("q", "n1", 10, 0, "wq", 0, 1, 1))
	next, err := s.Victims("q", "n1", 6)
	if err != nil {
		t.Fatalf("Victims after restore failed: %v", err)
	}
	if len(next) != 1 || next[0] != "b" {
		t.Fatalf("Victims after restore = %v, want [b]", next)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	s := newSelector()
	mustRegister(t, s, mkPod("p", "n1", 1, 1, "w", 0, 1, 1))

	if err := s.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if got := len(s.Pods()); got != 1 {
		t.Fatalf("Pods length after bad restore = %d, want 1", got)
	}
}

func TestPodAndReservationLimits(t *testing.T) {
	podLimited := impl.NewPreemptionVictimSelector(impl.SelectorConfig{MaxPods: 2})
	mustRegister(t, podLimited,
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
	)
	if err := podLimited.RegisterPod(mkPod("c", "n1", 1, 3, "wc", 0, 1, 1)); !errors.Is(err, impl.ErrPodLimit) {
		t.Fatalf("pod limit error = %v, want ErrPodLimit", err)
	}

	resLimited := impl.NewPreemptionVictimSelector(impl.SelectorConfig{MaxPods: 10, MaxReservations: 1})
	mustRegister(t, resLimited,
		mkPod("p1", "n1", 10, 0, "wp1", 0, 1, 1),
		mkPod("v1", "n1", 1, 1, "wv1", 0, 1, 1),
		mkPod("p2", "n2", 10, 0, "wp2", 0, 1, 1),
		mkPod("v2", "n2", 1, 1, "wv2", 0, 1, 1),
	)
	if err := resLimited.Reserve("p1", []string{"v1"}); err != nil {
		t.Fatalf("first Reserve failed: %v", err)
	}
	if err := resLimited.Reserve("p2", []string{"v2"}); !errors.Is(err, impl.ErrReservationLimit) {
		t.Fatalf("reservation limit error = %v, want ErrReservationLimit", err)
	}
}

func TestCandidateLimitPerNode(t *testing.T) {
	s := impl.NewPreemptionVictimSelector(impl.SelectorConfig{MaxCandidates: 2})
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 3, 3),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
		mkPod("c", "n1", 1, 3, "wc", 0, 1, 1),
	)

	if _, err := s.Victims("pre", "n1", 1); !errors.Is(err, impl.ErrCandidateLimit) {
		t.Fatalf("candidate limit error = %v, want ErrCandidateLimit", err)
	}
}

func TestConcurrentVictimQueriesAreConsistent(t *testing.T) {
	s := newSelector()
	mustRegister(t, s,
		mkPod("pre", "n1", 10, 0, "w0", 0, 4, 4),
		mkPod("a", "n1", 1, 1, "wa", 0, 1, 1),
		mkPod("b", "n1", 1, 2, "wb", 0, 1, 1),
		mkPod("c", "n1", 1, 3, "wc", 0, 1, 1),
		mkPod("d", "n1", 1, 4, "wd", 0, 1, 1),
	)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	results := make(chan []string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(at int64) {
			defer wg.Done()
			got, err := s.Victims("pre", "n1", at)
			if err != nil {
				errs <- err
				return
			}
			results <- got
		}(int64(100 + i))
	}
	readers := make(chan int, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			readers <- len(s.Pods())
		}()
	}
	wg.Wait()
	close(errs)
	close(results)
	close(readers)

	for err := range errs {
		t.Fatalf("concurrent Victims failed: %v", err)
	}
	for got := range results {
		want := []string{"a", "b", "c", "d"}
		if len(got) != len(want) {
			t.Fatalf("concurrent Victims = %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("concurrent Victims = %v, want %v", got, want)
			}
		}
	}
	for n := range readers {
		if n != 5 {
			t.Fatalf("concurrent Pods length = %d, want 5", n)
		}
	}
}
