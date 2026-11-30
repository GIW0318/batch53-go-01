package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-other-04"
)

func navConfig(wrap bool) impl.NavConfig {
	return impl.NavConfig{
		MaxScopeDepth: 4,
		MaxNodes:      32,
		MaxMoveSteps:  3,
		MaxRestore:    4,
		Wrap:          wrap,
	}
}

func newFocus(cfg impl.NavConfig) *impl.FocusNavScope {
	return impl.NewFocusNavScope(cfg)
}

func pushScope(t *testing.T, s *impl.FocusNavScope, id, defaultNode string, modal bool) {
	t.Helper()
	if err := s.PushScope(impl.ScopeSpec{ID: id, Modal: modal, DefaultNode: defaultNode}); err != nil {
		t.Fatalf("PushScope(%s) failed: %v", id, err)
	}
}

func register(t *testing.T, s *impl.FocusNavScope, node impl.Node) {
	t.Helper()
	if err := s.RegisterNode(node); err != nil {
		t.Fatalf("RegisterNode(%s) failed: %v", node.ID, err)
	}
}

func TestRegisterNodeRequiresActiveScope(t *testing.T) {
	s := newFocus(navConfig(false))

	err := s.RegisterNode(impl.Node{ID: "a", ScopeID: "missing"})
	if !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("register into missing scope error = %v, want ErrScopeNotFound", err)
	}
}

func TestRegisterNodeRejectsDuplicate(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1"})

	err := s.RegisterNode(impl.Node{ID: "a", ScopeID: "s1", X: 1})
	if !errors.Is(err, impl.ErrDuplicateNode) {
		t.Fatalf("duplicate node error = %v, want ErrDuplicateNode", err)
	}
}

func TestRegisterNodeRejectsDestroyedNode(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)

	err := s.RegisterNode(impl.Node{ID: "a", ScopeID: "s1", Destroyed: true})
	if !errors.Is(err, impl.ErrNodeDestroyed) {
		t.Fatalf("destroyed node error = %v, want ErrNodeDestroyed", err)
	}
}

func TestFocusMovesWithinTopScope(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1"})
	register(t, s, impl.Node{ID: "b", ScopeID: "s1", X: 1})

	got, err := s.Focus("a")
	if err != nil {
		t.Fatalf("Focus(a) failed: %v", err)
	}
	if got.ScopeID != "s1" || got.NodeID != "a" {
		t.Fatalf("focus after Focus(a) = %+v, want s1/a", got)
	}
	again, err := s.Query()
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if again != got {
		t.Fatalf("query focus = %+v, want %+v", again, got)
	}
}

func TestFocusRejectsNodeInLowerScope(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1"})
	pushScope(t, s, "s2", "b", true)
	register(t, s, impl.Node{ID: "b", ScopeID: "s2"})

	if _, err := s.Focus("a"); !errors.Is(err, impl.ErrFocusOutOfScope) {
		t.Fatalf("lower scope focus error = %v, want ErrFocusOutOfScope", err)
	}
}

func TestFocusRejectsDisabledNode(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1", Disabled: true})

	if _, err := s.Focus("a"); !errors.Is(err, impl.ErrNoFocusable) {
		t.Fatalf("disabled focus error = %v, want ErrNoFocusable", err)
	}
}

func TestPushScopeEnforcesDepthLimit(t *testing.T) {
	cfg := navConfig(false)
	cfg.MaxScopeDepth = 2
	s := newFocus(cfg)

	pushScope(t, s, "s1", "", false)
	pushScope(t, s, "s2", "", false)
	err := s.PushScope(impl.ScopeSpec{ID: "s3"})
	if !errors.Is(err, impl.ErrScopeLimit) {
		t.Fatalf("third PushScope error = %v, want ErrScopeLimit", err)
	}
}

func TestPopScopeRestoresOpener(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1"})
	register(t, s, impl.Node{ID: "b", ScopeID: "s1", X: 1})
	if _, err := s.Focus("b"); err != nil {
		t.Fatalf("Focus(b) failed: %v", err)
	}

	pushScope(t, s, "s2", "c", true)
	register(t, s, impl.Node{ID: "c", ScopeID: "s2"})
	if _, err := s.Focus("c"); err != nil {
		t.Fatalf("Focus(c) failed: %v", err)
	}

	restored, err := s.PopScope("s2")
	if err != nil {
		t.Fatalf("PopScope failed: %v", err)
	}
	if restored.ScopeID != "s1" || restored.NodeID != "b" {
		t.Fatalf("focus after pop = %+v, want s1/b", restored)
	}
}

func TestPopScopeUnknown(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "", false)

	if _, err := s.PopScope("missing"); !errors.Is(err, impl.ErrScopeNotFound) {
		t.Fatalf("PopScope missing error = %v, want ErrScopeNotFound", err)
	}
}

func TestMovePassesOverHiddenNode(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1", X: 0})
	register(t, s, impl.Node{ID: "b", ScopeID: "s1", X: 1, Hidden: true})
	register(t, s, impl.Node{ID: "c", ScopeID: "s1", X: 2})

	if _, err := s.Focus("a"); err != nil {
		t.Fatalf("Focus(a) failed: %v", err)
	}
	got, err := s.Move(impl.DirRight, 1)
	if err != nil {
		t.Fatalf("Move failed: %v", err)
	}
	if got.NodeID != "c" {
		t.Fatalf("focus after passing hidden node = %q, want c", got.NodeID)
	}
}

func TestMoveWrapsAtBoundary(t *testing.T) {
	s := newFocus(navConfig(true))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1", X: 0})
	register(t, s, impl.Node{ID: "c", ScopeID: "s1", X: 2})

	if _, err := s.Focus("a"); err != nil {
		t.Fatalf("Focus(a) failed: %v", err)
	}
	got, err := s.Move(impl.DirLeft, 1)
	if err != nil {
		t.Fatalf("Move failed: %v", err)
	}
	if got.NodeID != "c" {
		t.Fatalf("focus after wrapped move = %q, want c", got.NodeID)
	}
}

func TestMoveStopsAtBoundaryWithoutWrap(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1", X: 0})
	register(t, s, impl.Node{ID: "c", ScopeID: "s1", X: 2})

	if _, err := s.Focus("a"); err != nil {
		t.Fatalf("Focus(a) failed: %v", err)
	}
	got, err := s.Move(impl.DirLeft, 1)
	if err != nil {
		t.Fatalf("Move failed: %v", err)
	}
	if got.NodeID != "a" {
		t.Fatalf("focus after blocked move = %q, want a", got.NodeID)
	}
}

func TestMoveRejectsInvalidStepCount(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1"})
	if _, err := s.Focus("a"); err != nil {
		t.Fatalf("Focus(a) failed: %v", err)
	}

	if _, err := s.Move(impl.DirRight, 0); !errors.Is(err, impl.ErrStepLimit) {
		t.Fatalf("zero step error = %v, want ErrStepLimit", err)
	}
	if _, err := s.Move(impl.DirRight, 4); !errors.Is(err, impl.ErrStepLimit) {
		t.Fatalf("over limit step error = %v, want ErrStepLimit", err)
	}
}

func TestSnapshotRestoreFallsBackFromDisabledFocus(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "b", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1", X: 0})
	register(t, s, impl.Node{ID: "b", ScopeID: "s1", X: 1})
	if _, err := s.Focus("a"); err != nil {
		t.Fatalf("Focus(a) failed: %v", err)
	}
	if err := s.SetEnabled("a", false); err != nil {
		t.Fatalf("SetEnabled failed: %v", err)
	}

	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newFocus(navConfig(false))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, err := restored.Query()
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if got.ScopeID != "s1" || got.NodeID != "b" {
		t.Fatalf("focus after restore = %+v, want s1/b", got)
	}
}

func TestConcurrentRegisterAndMove(t *testing.T) {
	s := newFocus(navConfig(false))
	pushScope(t, s, "s1", "a", false)
	register(t, s, impl.Node{ID: "a", ScopeID: "s1", X: 0})
	register(t, s, impl.Node{ID: "b", ScopeID: "s1", X: 1})
	register(t, s, impl.Node{ID: "c", ScopeID: "s1", X: 2})
	if _, err := s.Focus("a"); err != nil {
		t.Fatalf("Focus(a) failed: %v", err)
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		failures int
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			node := impl.Node{ID: "extra-" + string(rune('a'+i)), ScopeID: "s1", X: -5, Y: i}
			if err := s.RegisterNode(node); err != nil {
				mu.Lock()
				failures++
				mu.Unlock()
			}
		}(i)
	}
	for i := 0; i < 5; i++ {
		if _, err := s.Move(impl.DirRight, 1); err != nil {
			t.Errorf("Move failed: %v", err)
		}
	}
	wg.Wait()

	if failures != 0 {
		t.Fatalf("concurrent register failures = %d, want 0", failures)
	}
	if got := len(s.Nodes("s1")); got != 11 {
		t.Fatalf("node count = %d, want 11", got)
	}
	got, err := s.Query()
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if got.NodeID != "c" {
		t.Fatalf("focus after concurrent moves = %q, want c", got.NodeID)
	}
}
