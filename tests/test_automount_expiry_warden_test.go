package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-sys-01"
)

func wardenConfig() impl.WardenConfig {
	return impl.WardenConfig{
		MaxMountPoints:   64,
		MaxDepth:         8,
		ExpireBatch:      32,
		MaxSnapshotBytes: 64 * 1024,
		IdleTTLSeconds:   300,
	}
}

func newWarden(t *testing.T) *impl.AutomountExpiryWarden {
	t.Helper()
	w := impl.NewAutomountExpiryWarden(wardenConfig())
	w.SetNow(1000)
	return w
}

func mustMap(t *testing.T, w *impl.AutomountExpiryWarden, key, source string) {
	t.Helper()
	if err := w.RegisterMap(impl.MapEntry{Key: key, Source: source, FSType: "ext4"}); err != nil {
		t.Fatalf("RegisterMap(%s) failed: %v", key, err)
	}
}

func mustPoint(t *testing.T, w *impl.AutomountExpiryWarden, p, parent, key string) {
	t.Helper()
	if err := w.RegisterMountPoint(p, parent, key); err != nil {
		t.Fatalf("RegisterMountPoint(%s) failed: %v", p, err)
	}
}

func mustTrigger(t *testing.T, w *impl.AutomountExpiryWarden, p string) impl.TriggerResult {
	t.Helper()
	res, err := w.TriggerMount(p)
	if err != nil {
		t.Fatalf("TriggerMount(%s) failed: %v", p, err)
	}
	return res
}

func mustNode(t *testing.T, w *impl.AutomountExpiryWarden, p string) impl.MountNode {
	t.Helper()
	for _, n := range w.MountTree() {
		if n.Path == p {
			return n
		}
	}
	t.Fatalf("mount node %s missing from tree", p)
	return impl.MountNode{}
}

func TestRegisterMapValidatesAndKeepsFirstEntry(t *testing.T) {
	w := newWarden(t)

	if err := w.RegisterMap(impl.MapEntry{Key: " ", Source: "/dev/sda1"}); !errors.Is(err, impl.ErrMapKeyRequired) {
		t.Fatalf("blank key error = %v, want ErrMapKeyRequired", err)
	}
	if err := w.RegisterMap(impl.MapEntry{Key: "k1", Source: " "}); !errors.Is(err, impl.ErrMapSourceRequired) {
		t.Fatalf("blank source error = %v, want ErrMapSourceRequired", err)
	}
	mustMap(t, w, "k1", "/dev/sda1")
	if err := w.RegisterMap(impl.MapEntry{Key: "k1", Source: "/dev/other"}); !errors.Is(err, impl.ErrMapKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrMapKeyExists", err)
	}
	mustPoint(t, w, "/srv", "", "k1")
	mustTrigger(t, w, "/srv")
	if got := mustNode(t, w, "/srv").Source; got != "/dev/sda1" {
		t.Fatalf("mounted source = %q, want /dev/sda1", got)
	}
}

func TestRegisterMountPointRejectsBadPathsAndMissingParent(t *testing.T) {
	w := newWarden(t)

	if err := w.RegisterMountPoint("srv", "", "k1"); !errors.Is(err, impl.ErrMountPointInvalid) {
		t.Fatalf("relative path error = %v, want ErrMountPointInvalid", err)
	}
	if err := w.RegisterMountPoint("/srv//data", "", "k1"); !errors.Is(err, impl.ErrMountPointInvalid) {
		t.Fatalf("unclean path error = %v, want ErrMountPointInvalid", err)
	}
	if err := w.RegisterMountPoint("/srv/data", "/srv", "k1"); !errors.Is(err, impl.ErrParentMissing) {
		t.Fatalf("missing parent error = %v, want ErrParentMissing", err)
	}
	mustPoint(t, w, "/srv", "", "k1")
	if err := w.RegisterMountPoint("/srv", "", "k1"); !errors.Is(err, impl.ErrMountPointExists) {
		t.Fatalf("duplicate point error = %v, want ErrMountPointExists", err)
	}
}

func TestRegisterMountPointEnforcesDepthAndLimit(t *testing.T) {
	shallow := impl.NewAutomountExpiryWarden(impl.WardenConfig{MaxMountPoints: 10, MaxDepth: 2, ExpireBatch: 4, MaxSnapshotBytes: 4096, IdleTTLSeconds: 60})
	mustPoint(t, shallow, "/a", "", "k")
	mustPoint(t, shallow, "/a/b", "/a", "k")
	mustPoint(t, shallow, "/a/b/c", "/a/b", "k")
	if err := shallow.RegisterMountPoint("/a/b/c/d", "/a/b/c", "k"); !errors.Is(err, impl.ErrMountDepthExceeded) {
		t.Fatalf("depth error = %v, want ErrMountDepthExceeded", err)
	}

	narrow := impl.NewAutomountExpiryWarden(impl.WardenConfig{MaxMountPoints: 2, MaxDepth: 8, ExpireBatch: 4, MaxSnapshotBytes: 4096, IdleTTLSeconds: 60})
	mustPoint(t, narrow, "/x", "", "k")
	mustPoint(t, narrow, "/y", "", "k")
	if err := narrow.RegisterMountPoint("/z", "", "k"); !errors.Is(err, impl.ErrMountLimitReached) {
		t.Fatalf("limit error = %v, want ErrMountLimitReached", err)
	}
}

func TestTriggerMountIsIdempotent(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k1", "/dev/sda1")
	mustPoint(t, w, "/srv", "", "k1")

	first := mustTrigger(t, w, "/srv")
	if !first.Mounted || first.AlreadyMounted {
		t.Fatalf("first trigger = %+v, want mounted once", first)
	}
	if len(first.MountedPaths) != 1 || first.MountedPaths[0] != "/srv" {
		t.Fatalf("first mounted paths = %v, want [/srv]", first.MountedPaths)
	}
	generation := mustNode(t, w, "/srv").Generation
	if generation == 0 {
		t.Fatal("mount generation was not assigned")
	}

	second := mustTrigger(t, w, "/srv")
	if second.Mounted || !second.AlreadyMounted {
		t.Fatalf("second trigger = %+v, want already mounted", second)
	}
	if len(second.MountedPaths) != 0 {
		t.Fatalf("second trigger mounted paths = %v, want none", second.MountedPaths)
	}
	if got := mustNode(t, w, "/srv").Generation; got != generation {
		t.Fatalf("generation after idempotent trigger = %d, want %d", got, generation)
	}
}

func TestTriggerMountAutoMountsAncestors(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k-root", "/dev/root")
	mustMap(t, w, "k-child", "/dev/child")
	mustPoint(t, w, "/srv", "", "k-root")
	mustPoint(t, w, "/srv/data", "/srv", "k-child")

	res := mustTrigger(t, w, "/srv/data")
	if !res.Mounted || res.AlreadyMounted {
		t.Fatalf("nested trigger = %+v, want fresh mount", res)
	}
	want := []string{"/srv", "/srv/data"}
	if len(res.MountedPaths) != len(want) || res.MountedPaths[0] != want[0] || res.MountedPaths[1] != want[1] {
		t.Fatalf("mounted paths = %v, want %v", res.MountedPaths, want)
	}
	if res.Depth != 1 {
		t.Fatalf("trigger depth = %d, want 1", res.Depth)
	}

	tree := w.MountTree()
	if len(tree) != 2 {
		t.Fatalf("tree length = %d, want 2", len(tree))
	}
	if tree[0].Path != "/srv" || tree[1].Path != "/srv/data" {
		t.Fatalf("tree order = %s,%s, want /srv,/srv/data", tree[0].Path, tree[1].Path)
	}
	if tree[0].State != impl.MountMounted || tree[1].State != impl.MountMounted {
		t.Fatalf("tree states = %s,%s, want mounted", tree[0].State, tree[1].State)
	}
	if !(tree[0].Generation > 0 && tree[1].Generation > tree[0].Generation) {
		t.Fatalf("generations = %d,%d, want increasing", tree[0].Generation, tree[1].Generation)
	}
	if tree[1].Source != "/dev/child" {
		t.Fatalf("child source = %q, want /dev/child", tree[1].Source)
	}
}

func TestTriggerMissingMapLeavesTreeUntouched(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k-root", "/dev/root")
	mustPoint(t, w, "/srv", "", "k-root")
	mustPoint(t, w, "/srv/data", "/srv", "k-missing")

	if _, err := w.TriggerMount("/srv/data"); !errors.Is(err, impl.ErrMapKeyNotFound) {
		t.Fatalf("missing map error = %v, want ErrMapKeyNotFound", err)
	}
	res := mustTrigger(t, w, "/srv")
	if !res.Mounted {
		t.Fatalf("ancestor trigger after failed nested trigger = %+v, want fresh mount", res)
	}
	if len(res.MountedPaths) != 1 || res.MountedPaths[0] != "/srv" {
		t.Fatalf("ancestor mounted paths = %v, want [/srv]", res.MountedPaths)
	}
}

func TestConcurrentTriggerMountsExactlyOnce(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k1", "/dev/sda1")
	mustPoint(t, w, "/srv", "", "k1")

	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	mounted := 0
	already := 0
	failures := []error{}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := w.TriggerMount("/srv")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures = append(failures, err)
				return
			}
			if res.Mounted {
				mounted++
			}
			if res.AlreadyMounted {
				already++
			}
		}()
	}
	wg.Wait()

	if len(failures) != 0 {
		t.Fatalf("concurrent trigger errors = %v, want none", failures)
	}
	if mounted != 1 || already != workers-1 {
		t.Fatalf("mounted=%d already=%d, want 1/%d", mounted, already, workers-1)
	}
	node := mustNode(t, w, "/srv")
	if node.State != impl.MountMounted || node.Generation == 0 {
		t.Fatalf("node after concurrent trigger = %+v, want mounted with generation", node)
	}
}

func TestSetBusyRequiresMountedPoint(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k1", "/dev/sda1")
	mustPoint(t, w, "/srv", "", "k1")

	if err := w.SetBusy("/srv", true); !errors.Is(err, impl.ErrMountPointNotMounted) {
		t.Fatalf("busy before mount error = %v, want ErrMountPointNotMounted", err)
	}
	if err := w.SetBusy("/missing", true); !errors.Is(err, impl.ErrMountPointNotFound) {
		t.Fatalf("busy unknown error = %v, want ErrMountPointNotFound", err)
	}
	mustTrigger(t, w, "/srv")
	if err := w.SetBusy("/srv", true); err != nil {
		t.Fatalf("SetBusy after mount failed: %v", err)
	}
	if !mustNode(t, w, "/srv").Busy {
		t.Fatal("mount point was not marked busy")
	}
	if err := w.SetBusy("/srv", false); err != nil {
		t.Fatalf("clearing busy failed: %v", err)
	}
	if mustNode(t, w, "/srv").Busy {
		t.Fatal("busy flag was not cleared")
	}
}

func TestReferencesBlockExpiryAndForcedUnmount(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k1", "/dev/sda1")
	mustPoint(t, w, "/srv", "", "k1")
	mustTrigger(t, w, "/srv")

	if err := w.Acquire("/srv"); err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	w.SetNow(5000)
	report := w.SweepExpired()
	if len(report.Unmounted) != 0 {
		t.Fatalf("sweep with reference removed %v, want none", report.Unmounted)
	}
	if _, err := w.ForceUnmount("/srv"); !errors.Is(err, impl.ErrMountReferenced) {
		t.Fatalf("forced unmount with reference error = %v, want ErrMountReferenced", err)
	}
	if err := w.Release("/srv"); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if err := w.Release("/srv"); !errors.Is(err, impl.ErrReferenceUnderflow) {
		t.Fatalf("second release error = %v, want ErrReferenceUnderflow", err)
	}
	report = w.SweepExpired()
	if len(report.Unmounted) != 1 || report.Unmounted[0] != "/srv" {
		t.Fatalf("sweep after release = %v, want [/srv]", report.Unmounted)
	}
	if err := w.Acquire("/srv"); !errors.Is(err, impl.ErrMountPointNotMounted) {
		t.Fatalf("acquire after expiry error = %v, want ErrMountPointNotMounted", err)
	}
}

func TestSweepExpiredUnmountsBottomUp(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "m-root", "/dev/root")
	mustMap(t, w, "m-child", "/dev/child")
	mustPoint(t, w, "/srv", "", "m-root")
	mustPoint(t, w, "/srv/data", "/srv", "m-child")
	mustTrigger(t, w, "/srv/data")

	w.SetNow(1301)
	report := w.SweepExpired()
	want := []string{"/srv/data", "/srv"}
	if len(report.Unmounted) != 2 || report.Unmounted[0] != want[0] || report.Unmounted[1] != want[1] {
		t.Fatalf("sweep order = %v, want %v", report.Unmounted, want)
	}
	if report.Remaining != 0 {
		t.Fatalf("remaining = %d, want 0", report.Remaining)
	}
	for _, n := range w.MountTree() {
		if n.State != impl.MountUnmounted {
			t.Fatalf("node %s state = %s, want unmounted", n.Path, n.State)
		}
	}
}

func TestSweepExpiredHonoursBatchLimit(t *testing.T) {
	cfg := wardenConfig()
	cfg.ExpireBatch = 3
	w := impl.NewAutomountExpiryWarden(cfg)
	w.SetNow(1000)
	for i := 0; i < 5; i++ {
		name := "/m" + string(rune('0'+i))
		key := "k" + string(rune('0'+i))
		mustMap(t, w, key, "/dev/"+key)
		mustPoint(t, w, name, "", key)
		mustTrigger(t, w, name)
	}
	w.SetNow(5000)

	first := w.SweepExpired()
	wantFirst := []string{"/m0", "/m1", "/m2"}
	if len(first.Unmounted) != 3 || first.Remaining != 2 {
		t.Fatalf("first sweep = %v remaining=%d, want 3 items and 2 remaining", first.Unmounted, first.Remaining)
	}
	for i := range wantFirst {
		if first.Unmounted[i] != wantFirst[i] {
			t.Fatalf("first sweep order = %v, want %v", first.Unmounted, wantFirst)
		}
	}
	second := w.SweepExpired()
	if len(second.Unmounted) != 2 || second.Remaining != 0 {
		t.Fatalf("second sweep = %v remaining=%d, want 2 items and 0 remaining", second.Unmounted, second.Remaining)
	}
}

func TestSweepSkipsBusyAndFreshMounts(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k1", "/dev/sda1")
	mustPoint(t, w, "/busy", "", "k1")
	mustPoint(t, w, "/old", "", "k1")
	mustPoint(t, w, "/fresh", "", "k1")

	mustTrigger(t, w, "/busy")
	if err := w.SetBusy("/busy", true); err != nil {
		t.Fatalf("SetBusy failed: %v", err)
	}
	mustTrigger(t, w, "/old")
	w.SetNow(1200)
	mustTrigger(t, w, "/fresh")
	w.SetNow(1300)

	report := w.SweepExpired()
	if len(report.Unmounted) != 1 || report.Unmounted[0] != "/old" {
		t.Fatalf("sweep removed %v, want [/old]", report.Unmounted)
	}
	if report.Remaining != 0 {
		t.Fatalf("remaining = %d, want 0", report.Remaining)
	}
	if mustNode(t, w, "/busy").State != impl.MountMounted {
		t.Fatal("busy mount was unmounted")
	}
	if mustNode(t, w, "/fresh").State != impl.MountMounted {
		t.Fatal("fresh mount was unmounted")
	}
}

func TestForceUnmountSubtreeBottomUp(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k1", "/dev/sda1")
	mustPoint(t, w, "/srv", "", "k1")
	mustPoint(t, w, "/srv/data", "/srv", "k1")
	mustTrigger(t, w, "/srv/data")
	if err := w.SetBusy("/srv/data", true); err != nil {
		t.Fatalf("SetBusy failed: %v", err)
	}

	report, err := w.ForceUnmount("/srv")
	if err != nil {
		t.Fatalf("ForceUnmount failed: %v", err)
	}
	want := []string{"/srv/data", "/srv"}
	if len(report.Unmounted) != 2 || report.Unmounted[0] != want[0] || report.Unmounted[1] != want[1] {
		t.Fatalf("forced order = %v, want %v", report.Unmounted, want)
	}
	if _, err := w.ForceUnmount("/srv"); !errors.Is(err, impl.ErrMountPointNotMounted) {
		t.Fatalf("second force error = %v, want ErrMountPointNotMounted", err)
	}
	if _, err := w.ForceUnmount("/nope"); !errors.Is(err, impl.ErrMountPointNotFound) {
		t.Fatalf("unknown force error = %v, want ErrMountPointNotFound", err)
	}
}

func TestSnapshotRestoreKeepsTreeAndGeneration(t *testing.T) {
	w := newWarden(t)
	mustMap(t, w, "k1", "/dev/sda1")
	mustPoint(t, w, "/srv", "", "k1")
	mustTrigger(t, w, "/srv")
	before := mustNode(t, w, "/srv")

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("snapshot payload was empty")
	}

	restored := impl.NewAutomountExpiryWarden(wardenConfig())
	restored.SetNow(2000)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := mustNode(t, restored, "/srv"); got.State != impl.MountMounted || got.Generation != before.Generation || got.Source != "/dev/sda1" {
		t.Fatalf("restored node = %+v, want mounted generation %d with source /dev/sda1", got, before.Generation)
	}
	again := mustTrigger(t, restored, "/srv")
	if again.Mounted || !again.AlreadyMounted {
		t.Fatalf("trigger after restore = %+v, want already mounted", again)
	}
	if _, err := restored.ForceUnmount("/srv"); err != nil {
		t.Fatalf("force unmount after restore failed: %v", err)
	}
	remount := mustTrigger(t, restored, "/srv")
	if !remount.Mounted {
		t.Fatalf("remount after restore = %+v, want fresh mount", remount)
	}
	if got := mustNode(t, restored, "/srv").Generation; got <= before.Generation {
		t.Fatalf("generation after restore remount = %d, want greater than %d", got, before.Generation)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	w := newWarden(t)

	if err := w.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated json error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore([]byte(`{"version":9}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("wrong version error = %v, want ErrBadSnapshot", err)
	}
	if err := w.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil payload error = %v, want ErrBadSnapshot", err)
	}
	if tree := w.MountTree(); len(tree) != 0 {
		t.Fatalf("tree after failed restore = %v, want empty", tree)
	}
}
