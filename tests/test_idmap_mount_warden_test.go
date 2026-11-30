package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-sys-03"
)

func idmapConfig() impl.IdmapConfig {
	return impl.IdmapConfig{
		MaxMounts:           32,
		MaxRanges:           8,
		MaxPropagationDepth: 3,
		MaxSnapshotBytes:    64 * 1024,
	}
}

func newIdmap(t *testing.T) *impl.IdmapMountWarden {
	t.Helper()
	return impl.NewIdmapMountWarden(idmapConfig())
}

func mustNamespace(t *testing.T, w *impl.IdmapMountWarden, name, parent string, ranges []impl.IDRange) {
	t.Helper()
	if err := w.RegisterNamespace(name, parent, ranges); err != nil {
		t.Fatalf("RegisterNamespace(%s) failed: %v", name, err)
	}
}

func mustMapMount(t *testing.T, w *impl.IdmapMountWarden, id, namespace, p string, readOnly bool) impl.MapMount {
	t.Helper()
	m, err := w.CreateMapMount(id, namespace, p, readOnly)
	if err != nil {
		t.Fatalf("CreateMapMount(%s) failed: %v", id, err)
	}
	return m
}

func TestRegisterNamespaceValidates(t *testing.T) {
	w := newIdmap(t)
	ranges := []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 100}}

	if err := w.RegisterNamespace(" ", "", ranges); !errors.Is(err, impl.ErrNamespaceRequired) {
		t.Fatalf("blank namespace error = %v, want ErrNamespaceRequired", err)
	}
	mustNamespace(t, w, "host", "", ranges)
	if err := w.RegisterNamespace("host", "", ranges); !errors.Is(err, impl.ErrNamespaceExists) {
		t.Fatalf("duplicate namespace error = %v, want ErrNamespaceExists", err)
	}
	if err := w.RegisterNamespace("child", "missing", ranges); !errors.Is(err, impl.ErrNamespaceNotFound) {
		t.Fatalf("missing parent error = %v, want ErrNamespaceNotFound", err)
	}
	mustNamespace(t, w, "child", "host", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 10}})
	if err := w.RegisterNamespace("grand", "child", ranges); err != nil {
		t.Fatalf("grandchild registration failed: %v", err)
	}
}

func TestRegisterNamespaceRejectsBadRanges(t *testing.T) {
	w := newIdmap(t)

	if err := w.RegisterNamespace("empty", "", nil); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("empty ranges error = %v, want ErrInvalidRange", err)
	}
	if err := w.RegisterNamespace("zero", "", []impl.IDRange{{ContainerStart: 10, HostStart: 20, Length: 0}}); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("zero length error = %v, want ErrInvalidRange", err)
	}
	if err := w.RegisterNamespace("overflow", "", []impl.IDRange{{ContainerStart: 4294967295, HostStart: 20, Length: 2}}); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("container overflow error = %v, want ErrInvalidRange", err)
	}
	if err := w.RegisterNamespace("hostoverflow", "", []impl.IDRange{{ContainerStart: 10, HostStart: 4294967295, Length: 2}}); !errors.Is(err, impl.ErrInvalidRange) {
		t.Fatalf("host overflow error = %v, want ErrInvalidRange", err)
	}
	if err := w.RegisterNamespace("coverlap", "", []impl.IDRange{
		{ContainerStart: 1000, HostStart: 50000, Length: 10},
		{ContainerStart: 1005, HostStart: 60000, Length: 10},
	}); !errors.Is(err, impl.ErrRangeOverlap) {
		t.Fatalf("container overlap error = %v, want ErrRangeOverlap", err)
	}
	if err := w.RegisterNamespace("hoverlap", "", []impl.IDRange{
		{ContainerStart: 1000, HostStart: 50000, Length: 10},
		{ContainerStart: 2000, HostStart: 50005, Length: 10},
	}); !errors.Is(err, impl.ErrRangeOverlap) {
		t.Fatalf("host overlap error = %v, want ErrRangeOverlap", err)
	}
	many := make([]impl.IDRange, 9)
	for i := range many {
		many[i] = impl.IDRange{ContainerStart: uint32(i * 2), HostStart: uint32(i * 2), Length: 1}
	}
	if err := w.RegisterNamespace("many", "", many); !errors.Is(err, impl.ErrTooManyRanges) {
		t.Fatalf("too many ranges error = %v, want ErrTooManyRanges", err)
	}
}

func TestCreateMapMountValidates(t *testing.T) {
	w := newIdmap(t)
	mustNamespace(t, w, "host", "", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 100}})

	if _, err := w.CreateMapMount(" ", "host", "/mnt/a", false); !errors.Is(err, impl.ErrMountIDRequired) {
		t.Fatalf("blank id error = %v, want ErrMountIDRequired", err)
	}
	if _, err := w.CreateMapMount("m1", "host", "mnt/a", false); !errors.Is(err, impl.ErrPathInvalid) {
		t.Fatalf("relative path error = %v, want ErrPathInvalid", err)
	}
	if _, err := w.CreateMapMount("m1", "ghost", "/mnt/a", false); !errors.Is(err, impl.ErrNamespaceNotFound) {
		t.Fatalf("unknown namespace error = %v, want ErrNamespaceNotFound", err)
	}
	m := mustMapMount(t, w, "m1", "host", "/mnt/a", false)
	if m.ID != "m1" || m.Namespace != "host" || m.Path != "/mnt/a" || m.ReadOnly {
		t.Fatalf("created mount = %+v", m)
	}
	if _, err := w.CreateMapMount("m1", "host", "/mnt/b", false); !errors.Is(err, impl.ErrMountExists) {
		t.Fatalf("duplicate mount error = %v, want ErrMountExists", err)
	}

	narrow := impl.NewIdmapMountWarden(impl.IdmapConfig{MaxMounts: 1, MaxRanges: 8, MaxPropagationDepth: 3, MaxSnapshotBytes: 4096})
	mustNamespace(t, narrow, "host", "", []impl.IDRange{{ContainerStart: 1, HostStart: 1, Length: 1}})
	mustMapMount(t, narrow, "one", "host", "/one", false)
	if _, err := narrow.CreateMapMount("two", "host", "/two", false); !errors.Is(err, impl.ErrMountLimitReached) {
		t.Fatalf("mount limit error = %v, want ErrMountLimitReached", err)
	}
}

func TestMountViewReturnsDefensiveCopy(t *testing.T) {
	w := newIdmap(t)
	ranges := []impl.IDRange{
		{ContainerStart: 1000, HostStart: 50000, Length: 10},
		{ContainerStart: 2000, HostStart: 60000, Length: 5},
	}
	mustNamespace(t, w, "host", "", ranges)
	mustMapMount(t, w, "m1", "host", "/mnt/a", true)

	view, err := w.MountView("m1")
	if err != nil {
		t.Fatalf("MountView failed: %v", err)
	}
	if len(view.Intervals) != 2 || view.Intervals[1].ContainerStart != 2000 {
		t.Fatalf("intervals = %+v", view.Intervals)
	}
	if !view.ReadOnly || view.Path != "/mnt/a" {
		t.Fatalf("mount view = %+v", view)
	}
	view.Intervals[0].Length = 999
	again, err := w.MountView("m1")
	if err != nil {
		t.Fatalf("second MountView failed: %v", err)
	}
	if again.Intervals[0].Length != 10 {
		t.Fatalf("internal interval mutated through view: %+v", again.Intervals)
	}
	if _, err := w.MountView("missing"); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("unknown view error = %v, want ErrMountNotFound", err)
	}
}

func TestTranslateOwnerMappingAndOverflow(t *testing.T) {
	w := newIdmap(t)
	mustNamespace(t, w, "host", "", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 10}})
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)

	cases := []struct {
		host uint32
		want uint32
		over bool
	}{
		{50000, 1000, false},
		{50009, 1009, false},
		{50010, impl.OverflowID, true},
		{49999, impl.OverflowID, true},
		{0, impl.OverflowID, true},
	}
	for _, c := range cases {
		got, err := w.TranslateOwner("m1", c.host)
		if err != nil {
			t.Fatalf("TranslateOwner(%d) failed: %v", c.host, err)
		}
		if got.ID != c.want || got.Overflow != c.over {
			t.Fatalf("TranslateOwner(%d) = %+v, want id=%d overflow=%v", c.host, got, c.want, c.over)
		}
	}
	if _, err := w.TranslateOwner("missing", 1); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("unknown mount translate error = %v, want ErrMountNotFound", err)
	}
}

func TestTranslateOwnerMultipleRanges(t *testing.T) {
	w := newIdmap(t)
	mustNamespace(t, w, "host", "", []impl.IDRange{
		{ContainerStart: 1000, HostStart: 50000, Length: 10},
		{ContainerStart: 2000, HostStart: 60000, Length: 5},
	})
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)

	first, err := w.TranslateOwner("m1", 50005)
	if err != nil || first.ID != 1005 || first.Overflow {
		t.Fatalf("first range = %+v err=%v, want 1005", first, err)
	}
	second, err := w.TranslateOwner("m1", 60004)
	if err != nil || second.ID != 2004 || second.Overflow {
		t.Fatalf("second range = %+v err=%v, want 2004", second, err)
	}
	gap, err := w.TranslateOwner("m1", 55000)
	if err != nil || !gap.Overflow || gap.ID != impl.OverflowID {
		t.Fatalf("gap translate = %+v err=%v, want overflow", gap, err)
	}
}

func TestSetReadOnlyUpgradesMount(t *testing.T) {
	w := newIdmap(t)
	mustNamespace(t, w, "host", "", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 10}})
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)

	view, err := w.SetReadOnly("m1", true)
	if err != nil {
		t.Fatalf("SetReadOnly(true) failed: %v", err)
	}
	if !view.ReadOnly {
		t.Fatalf("view after upgrade = %+v, want read-only", view)
	}
	again, err := w.SetReadOnly("m1", true)
	if err != nil || !again.ReadOnly {
		t.Fatalf("idempotent SetReadOnly = %+v err=%v", again, err)
	}
	stored, err := w.MountView("m1")
	if err != nil || !stored.ReadOnly {
		t.Fatalf("stored mount = %+v err=%v, want read-only", stored, err)
	}
	if _, err := w.SetReadOnly("missing", true); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("unknown SetReadOnly error = %v, want ErrMountNotFound", err)
	}
}

func TestAuthorizeNamespaceRejectsForeignNamespace(t *testing.T) {
	w := newIdmap(t)
	ranges := []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 100}}
	mustNamespace(t, w, "host", "", ranges)
	mustNamespace(t, w, "child", "host", ranges)
	mustNamespace(t, w, "sibling", "", ranges)
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)

	if err := w.AuthorizeNamespace("m1", "sibling"); !errors.Is(err, impl.ErrNamespaceNotAuthorized) {
		t.Fatalf("sibling authorization error = %v, want ErrNamespaceNotAuthorized", err)
	}
	if err := w.AuthorizeNamespace("m1", "host"); !errors.Is(err, impl.ErrNamespaceNotAuthorized) {
		t.Fatalf("origin authorization error = %v, want ErrNamespaceNotAuthorized", err)
	}
	if err := w.AuthorizeNamespace("m1", "ghost"); !errors.Is(err, impl.ErrNamespaceNotFound) {
		t.Fatalf("unknown namespace error = %v, want ErrNamespaceNotFound", err)
	}
	if err := w.AuthorizeNamespace("m1", "child"); err != nil {
		t.Fatalf("child authorization failed: %v", err)
	}
}

func TestPropagateRecordsTargetOnce(t *testing.T) {
	w := newIdmap(t)
	ranges := []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 100}}
	mustNamespace(t, w, "host", "", ranges)
	mustNamespace(t, w, "child", "host", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 50}})
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)
	if err := w.AuthorizeNamespace("m1", "child"); err != nil {
		t.Fatalf("AuthorizeNamespace failed: %v", err)
	}

	count, err := w.Propagate("m1", "child")
	if err != nil || count != 1 {
		t.Fatalf("first propagate = %d,%v want 1,nil", count, err)
	}
	count, err = w.Propagate("m1", "child")
	if err != nil || count != 1 {
		t.Fatalf("second propagate = %d,%v want 1,nil", count, err)
	}
	view, err := w.MountView("m1")
	if err != nil {
		t.Fatalf("MountView failed: %v", err)
	}
	if len(view.Propagated) != 1 || view.Propagated[0] != "child" {
		t.Fatalf("propagated list = %v, want [child]", view.Propagated)
	}
}

func TestPropagateDepthLimit(t *testing.T) {
	cfg := idmapConfig()
	cfg.MaxPropagationDepth = 2
	w := impl.NewIdmapMountWarden(cfg)
	ranges := []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 100}}
	mustNamespace(t, w, "host", "", ranges)
	mustNamespace(t, w, "c1", "host", ranges)
	mustNamespace(t, w, "c2", "c1", ranges)
	mustNamespace(t, w, "c3", "c2", ranges)
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)
	for _, ns := range []string{"c2", "c3"} {
		if err := w.AuthorizeNamespace("m1", ns); err != nil {
			t.Fatalf("authorize %s failed: %v", ns, err)
		}
	}

	if count, err := w.Propagate("m1", "c2"); err != nil || count != 1 {
		t.Fatalf("depth two propagate = %d,%v want 1,nil", count, err)
	}
	if _, err := w.Propagate("m1", "c3"); !errors.Is(err, impl.ErrPropagationDepth) {
		t.Fatalf("depth three error = %v, want ErrPropagationDepth", err)
	}
}

func TestPropagateMappingMismatch(t *testing.T) {
	w := newIdmap(t)
	mustNamespace(t, w, "host", "", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 100}})
	mustNamespace(t, w, "child", "host", []impl.IDRange{{ContainerStart: 900, HostStart: 50000, Length: 10}})
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)
	if err := w.AuthorizeNamespace("m1", "child"); err != nil {
		t.Fatalf("AuthorizeNamespace failed: %v", err)
	}

	if _, err := w.Propagate("m1", "child"); !errors.Is(err, impl.ErrMappingMismatch) {
		t.Fatalf("mapping mismatch error = %v, want ErrMappingMismatch", err)
	}
	if _, err := w.Propagate("m1", "ghost"); !errors.Is(err, impl.ErrNamespaceNotFound) {
		t.Fatalf("unknown propagate error = %v, want ErrNamespaceNotFound", err)
	}
}

func TestUnbindRemovesMount(t *testing.T) {
	w := newIdmap(t)
	mustNamespace(t, w, "host", "", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 10}})
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)

	if err := w.Unbind("m1"); err != nil {
		t.Fatalf("Unbind failed: %v", err)
	}
	if _, err := w.MountView("m1"); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("view after unbind error = %v, want ErrMountNotFound", err)
	}
	if _, err := w.TranslateOwner("m1", 50000); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("translate after unbind error = %v, want ErrMountNotFound", err)
	}
	if err := w.Unbind("m1"); !errors.Is(err, impl.ErrMountNotFound) {
		t.Fatalf("second unbind error = %v, want ErrMountNotFound", err)
	}
}

func TestDestroyNamespaceRequiresUnbindAndNoChildren(t *testing.T) {
	w := newIdmap(t)
	ranges := []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 10}}
	mustNamespace(t, w, "host", "", ranges)
	mustNamespace(t, w, "child", "host", ranges)

	if err := w.DestroyNamespace("host"); !errors.Is(err, impl.ErrNamespaceBusy) {
		t.Fatalf("destroy with child error = %v, want ErrNamespaceBusy", err)
	}
	if err := w.DestroyNamespace("child"); err != nil {
		t.Fatalf("destroy child failed: %v", err)
	}
	mustMapMount(t, w, "m1", "host", "/mnt/a", false)
	if err := w.DestroyNamespace("host"); !errors.Is(err, impl.ErrNamespaceBusy) {
		t.Fatalf("destroy with mount error = %v, want ErrNamespaceBusy", err)
	}
	if err := w.Unbind("m1"); err != nil {
		t.Fatalf("Unbind failed: %v", err)
	}
	if err := w.DestroyNamespace("host"); err != nil {
		t.Fatalf("destroy after unbind failed: %v", err)
	}
	if _, err := w.CreateMapMount("m2", "host", "/mnt/b", false); !errors.Is(err, impl.ErrNamespaceNotFound) {
		t.Fatalf("create after destroy error = %v, want ErrNamespaceNotFound", err)
	}
}

func TestSnapshotRestoreKeepsMountMapping(t *testing.T) {
	w := newIdmap(t)
	ranges := []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 10}}
	mustNamespace(t, w, "host", "", ranges)
	mustNamespace(t, w, "child", "host", []impl.IDRange{{ContainerStart: 1000, HostStart: 50000, Length: 5}})
	first := mustMapMount(t, w, "m1", "host", "/mnt/a", true)
	if err := w.AuthorizeNamespace("m1", "child"); err != nil {
		t.Fatalf("AuthorizeNamespace failed: %v", err)
	}
	if _, err := w.Propagate("m1", "child"); err != nil {
		t.Fatalf("Propagate failed: %v", err)
	}

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("snapshot payload was empty")
	}

	restored := impl.NewIdmapMountWarden(idmapConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, err := restored.MountView("m1")
	if err != nil {
		t.Fatalf("restored MountView failed: %v", err)
	}
	if !view.ReadOnly || len(view.Intervals) != 1 || view.Intervals[0].Length != 10 {
		t.Fatalf("restored view = %+v", view)
	}
	if len(view.Propagated) != 1 || view.Propagated[0] != "child" {
		t.Fatalf("restored propagated = %v, want [child]", view.Propagated)
	}
	owner, err := restored.TranslateOwner("m1", 50009)
	if err != nil || owner.ID != 1009 || owner.Overflow {
		t.Fatalf("restored translate = %+v err=%v, want 1009", owner, err)
	}
	second := mustMapMount(t, restored, "m2", "host", "/mnt/b", false)
	if second.Generation <= first.Generation {
		t.Fatalf("generation after restore = %d, want greater than %d", second.Generation, first.Generation)
	}
}

func TestRestoreRejectsMalformedIdmapSnapshot(t *testing.T) {
	w := newIdmap(t)

	if err := w.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated payload error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore([]byte(`{"Version":7}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("wrong version error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil payload error = %v, want ErrBadSnapshot", err)
	}
}
