package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-sys-virt-02"
)

func newCacheCoordinator(t *testing.T, cfg impl.CacheConfig) *impl.VirtiofsCacheCoordinator {
	t.Helper()
	if cfg.MaxEntries == 0 {
		cfg.MaxEntries = 8
	}
	if cfg.MaxPerDir == 0 {
		cfg.MaxPerDir = 8
	}
	if cfg.MaxNotifications == 0 {
		cfg.MaxNotifications = 8
	}
	if cfg.MaxLeases == 0 {
		cfg.MaxLeases = 8
	}
	coordinator, err := impl.NewVirtiofsCacheCoordinator(cfg)
	if err != nil {
		t.Fatalf("NewVirtiofsCacheCoordinator failed: %v", err)
	}
	return coordinator
}

func mustCreateEntry(t *testing.T, coordinator *impl.VirtiofsCacheCoordinator, inode, parent int, name string) impl.CacheEntry {
	t.Helper()
	entry, err := coordinator.CreateEntry(inode, parent, name)
	if err != nil {
		t.Fatalf("CreateEntry(%d) failed: %v", inode, err)
	}
	return entry
}

func TestNewCoordinatorValidatesConfig(t *testing.T) {
	cases := []impl.CacheConfig{
		{},
		{MaxEntries: 4, MaxPerDir: 0, MaxNotifications: 4, MaxLeases: 4},
		{MaxEntries: 4, MaxPerDir: 4, MaxNotifications: 0, MaxLeases: 4},
		{MaxEntries: 4, MaxPerDir: 4, MaxNotifications: 4, MaxLeases: 0},
	}
	for i, cfg := range cases {
		if _, err := impl.NewVirtiofsCacheCoordinator(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d: error = %v, want ErrInvalidConfig", i, err)
		}
	}
}

func TestCreateEntryAssignsFirstGeneration(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	entry := mustCreateEntry(t, coordinator, 10, 1, "orders.log")

	if entry.Generation != 1 || entry.State != impl.EntryValid {
		t.Fatalf("entry = %+v, want generation 1 and valid", entry)
	}
	if entry.Inode != 10 || entry.Parent != 1 || entry.Name != "orders.log" || entry.Leases != 0 {
		t.Fatalf("entry binding = %+v", entry)
	}
	hit, ok := coordinator.Lookup(10, 1)
	if !ok {
		t.Fatal("Lookup(10,1) missed a fresh entry")
	}
	if hit.Name != "orders.log" || hit.Generation != 1 {
		t.Fatalf("lookup entry = %+v", hit)
	}
	stats := coordinator.Stats()
	if stats.Entries != 1 || stats.Valid != 1 || stats.Stale != 0 || stats.Invalid != 0 {
		t.Fatalf("stats = %+v, want one valid entry", stats)
	}
	if stats.Queued != 0 || stats.Leases != 0 {
		t.Fatalf("stats queue/lease = %+v", stats)
	}
}

func TestCreateEntryIsIdempotentForLiveEntry(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	first := mustCreateEntry(t, coordinator, 20, 1, "a.txt")
	second, err := coordinator.CreateEntry(20, 2, "renamed.txt")
	if err != nil {
		t.Fatalf("second CreateEntry failed: %v", err)
	}
	if second.Generation != first.Generation {
		t.Fatalf("generation = %d, want unchanged %d", second.Generation, first.Generation)
	}
	if second.Name != first.Name || second.Parent != first.Parent {
		t.Fatalf("live entry rewritten: %+v", second)
	}
	if got := coordinator.Stats().Entries; got != 1 {
		t.Fatalf("entries = %d, want 1", got)
	}
}

func TestCreateEntryEnforcesLimits(t *testing.T) {
	capacityLimited := newCacheCoordinator(t, impl.CacheConfig{MaxEntries: 2, MaxPerDir: 8})
	mustCreateEntry(t, capacityLimited, 1, 0, "a")
	mustCreateEntry(t, capacityLimited, 2, 0, "b")
	if _, err := capacityLimited.CreateEntry(3, 0, "c"); !errors.Is(err, impl.ErrCapacityExceeded) {
		t.Fatalf("capacity error = %v, want ErrCapacityExceeded", err)
	}

	dirLimited := newCacheCoordinator(t, impl.CacheConfig{MaxEntries: 8, MaxPerDir: 1})
	mustCreateEntry(t, dirLimited, 1, 5, "a")
	if _, err := dirLimited.CreateEntry(2, 5, "b"); !errors.Is(err, impl.ErrDirLimit) {
		t.Fatalf("directory limit error = %v, want ErrDirLimit", err)
	}

	invalid := newCacheCoordinator(t, impl.CacheConfig{})
	if _, err := invalid.CreateEntry(0, 1, "zero"); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("inode zero error = %v, want ErrInvalidEntry", err)
	}
	if _, err := invalid.CreateEntry(5, 1, " "); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("blank name error = %v, want ErrInvalidEntry", err)
	}
}

func TestLookupRequiresLiveEntry(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	if _, ok := coordinator.Lookup(99, 1); ok {
		t.Fatal("Lookup(99,1) hit an unknown inode")
	}
	entry := mustCreateEntry(t, coordinator, 30, 1, "cache.bin")
	if _, ok := coordinator.Lookup(30, entry.Generation); !ok {
		t.Fatalf("Lookup(30,%d) missed a valid entry", entry.Generation)
	}

	generation, err := coordinator.NoteHostChange(30)
	if err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}
	if generation != entry.Generation+1 {
		t.Fatalf("generation = %d, want %d", generation, entry.Generation+1)
	}
	current, ok := coordinator.Entry(30)
	if !ok || current.State != impl.EntryStale {
		t.Fatalf("entry after host change = %+v ok=%v, want stale", current, ok)
	}
	if _, ok := coordinator.Lookup(30, generation); ok {
		t.Fatal("Lookup hit a stale entry")
	}
}

func TestNoteHostChangeAdvancesGeneration(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	mustCreateEntry(t, coordinator, 40, 1, "db.wal")

	first, err := coordinator.NoteHostChange(40)
	if err != nil || first != 2 {
		t.Fatalf("first NoteHostChange = %d, %v; want 2, nil", first, err)
	}
	second, err := coordinator.NoteHostChange(40)
	if err != nil || second != 3 {
		t.Fatalf("second NoteHostChange = %d, %v; want 3, nil", second, err)
	}
	entry, ok := coordinator.Entry(40)
	if !ok || entry.Generation != 3 || entry.State != impl.EntryStale {
		t.Fatalf("entry = %+v ok=%v, want generation 3 stale", entry, ok)
	}
	if _, err := coordinator.NoteHostChange(999); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("unknown inode error = %v, want ErrEntryNotFound", err)
	}
}

func TestDeliverInvalidationValidatesGeneration(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	mustCreateEntry(t, coordinator, 50, 1, "x")
	if _, err := coordinator.NoteHostChange(50); err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}

	notification, err := coordinator.DeliverInvalidation(50, 2)
	if err != nil {
		t.Fatalf("DeliverInvalidation failed: %v", err)
	}
	if notification.ID == "" || notification.Inode != 50 || notification.Generation != 2 || notification.State != impl.NoteQueued {
		t.Fatalf("notification = %+v", notification)
	}
	if _, err := coordinator.DeliverInvalidation(50, 5); !errors.Is(err, impl.ErrGenerationAhead) {
		t.Fatalf("ahead generation error = %v, want ErrGenerationAhead", err)
	}
	if _, err := coordinator.DeliverInvalidation(50, 0); !errors.Is(err, impl.ErrInvalidGeneration) {
		t.Fatalf("zero generation error = %v, want ErrInvalidGeneration", err)
	}
	if _, err := coordinator.DeliverInvalidation(999, 1); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("unknown inode error = %v, want ErrEntryNotFound", err)
	}
	if got := len(coordinator.PendingInvalidations()); got != 1 {
		t.Fatalf("queued notifications = %d, want 1", got)
	}
}

func TestDeliverRespectsQueueLimit(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{MaxNotifications: 2})
	entry := mustCreateEntry(t, coordinator, 60, 1, "q")
	if _, err := coordinator.NoteHostChange(60); err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := coordinator.DeliverInvalidation(60, entry.Generation+1); err != nil {
			t.Fatalf("delivery %d failed: %v", i, err)
		}
	}
	if _, err := coordinator.DeliverInvalidation(60, entry.Generation+1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("overflow error = %v, want ErrQueueFull", err)
	}
	if got := coordinator.Stats().Queued; got != 2 {
		t.Fatalf("stats queued = %d, want 2", got)
	}
}

func TestApplyInvalidationMarksEntryInvalid(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	entry := mustCreateEntry(t, coordinator, 70, 1, "apply")
	if _, err := coordinator.NoteHostChange(70); err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}
	if _, err := coordinator.DeliverInvalidation(70, entry.Generation+1); err != nil {
		t.Fatalf("DeliverInvalidation failed: %v", err)
	}

	result, err := coordinator.ApplyInvalidations(70)
	if err != nil {
		t.Fatalf("ApplyInvalidations failed: %v", err)
	}
	if result.Applied != 1 || result.Dropped != 0 {
		t.Fatalf("result = %+v, want applied 1 dropped 0", result)
	}
	if result.Generation != entry.Generation+1 || result.State != impl.EntryInvalid {
		t.Fatalf("result = %+v, want generation 2 invalid", result)
	}
	current, ok := coordinator.Entry(70)
	if !ok || current.State != impl.EntryInvalid || current.Generation != entry.Generation+1 {
		t.Fatalf("entry after apply = %+v ok=%v", current, ok)
	}
	if _, ok := coordinator.Lookup(70, current.Generation); ok {
		t.Fatal("Lookup hit an invalidated entry")
	}
	stats := coordinator.Stats()
	if stats.Entries != 1 || stats.Valid != 0 || stats.Stale != 0 || stats.Invalid != 1 {
		t.Fatalf("stats = %+v, want one invalid entry", stats)
	}
	if stats.Queued != 0 {
		t.Fatalf("queued after apply = %d, want 0", stats.Queued)
	}
}

func TestApplyDuplicateNotificationOnce(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	entry := mustCreateEntry(t, coordinator, 80, 1, "dup")
	if _, err := coordinator.NoteHostChange(80); err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := coordinator.DeliverInvalidation(80, entry.Generation+1); err != nil {
			t.Fatalf("DeliverInvalidation %d failed: %v", i, err)
		}
	}
	result, err := coordinator.ApplyInvalidations(80)
	if err != nil {
		t.Fatalf("ApplyInvalidations failed: %v", err)
	}
	if result.Applied != 1 || result.Dropped != 1 {
		t.Fatalf("result = %+v, want applied 1 dropped 1", result)
	}
	stats := coordinator.Stats()
	if stats.Dropped != 1 || stats.Queued != 0 || stats.Invalid != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestAcquireAndReleaseLease(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{MaxLeases: 1})
	entry := mustCreateEntry(t, coordinator, 90, 1, "lease")
	lease, err := coordinator.AcquireLease(90)
	if err != nil {
		t.Fatalf("AcquireLease failed: %v", err)
	}
	if lease.ID == "" || lease.Inode != 90 || lease.Generation != entry.Generation {
		t.Fatalf("lease = %+v", lease)
	}
	if got := coordinator.Stats().Leases; got != 1 {
		t.Fatalf("leases = %d, want 1", got)
	}
	if _, err := coordinator.AcquireLease(90); !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("lease limit error = %v, want ErrLeaseLimit", err)
	}
	if err := coordinator.ReleaseLease(lease.ID); err != nil {
		t.Fatalf("ReleaseLease failed: %v", err)
	}
	if got := coordinator.Stats().Leases; got != 0 {
		t.Fatalf("leases after release = %d, want 0", got)
	}
	if err := coordinator.ReleaseLease(lease.ID); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("double release error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := coordinator.AcquireLease(999); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("unknown inode lease error = %v, want ErrEntryNotFound", err)
	}
}

func TestAcquireLeaseRequiresValidEntry(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{})
	mustCreateEntry(t, coordinator, 100, 1, "stale")
	if _, err := coordinator.NoteHostChange(100); err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}
	if _, err := coordinator.AcquireLease(100); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("stale lease error = %v, want ErrInvalidState", err)
	}
}

func TestEvictToSizePrefersInvalidEntries(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{MaxEntries: 8, MaxPerDir: 8})
	mustCreateEntry(t, coordinator, 1, 10, "a")
	mustCreateEntry(t, coordinator, 2, 10, "b")
	mustCreateEntry(t, coordinator, 3, 10, "c")

	if _, err := coordinator.NoteHostChange(1); err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}
	if _, err := coordinator.DeliverInvalidation(1, 2); err != nil {
		t.Fatalf("DeliverInvalidation failed: %v", err)
	}
	if _, err := coordinator.ApplyInvalidations(1); err != nil {
		t.Fatalf("ApplyInvalidations failed: %v", err)
	}

	evicted, err := coordinator.EvictToSize(2)
	if err != nil {
		t.Fatalf("EvictToSize failed: %v", err)
	}
	if len(evicted) != 1 || evicted[0] != 1 {
		t.Fatalf("evicted = %v, want [1]", evicted)
	}
	if _, ok := coordinator.Entry(1); ok {
		t.Fatal("invalidated entry 1 still present after eviction")
	}
	if got := coordinator.Stats().Entries; got != 2 {
		t.Fatalf("entries = %d, want 2", got)
	}
	if evicted, err := coordinator.EvictToSize(5); err != nil || len(evicted) != 0 {
		t.Fatalf("EvictToSize(5) = %v, %v; want none", evicted, err)
	}
	if _, err := coordinator.EvictToSize(-1); !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("negative target error = %v, want ErrInvalidTarget", err)
	}
}

func TestConcurrentDeliverRespectsQueueLimit(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{MaxEntries: 8, MaxNotifications: 3})
	mustCreateEntry(t, coordinator, 110, 1, "burst")

	const workers = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	rejected := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := coordinator.DeliverInvalidation(110, 1)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				accepted++
				return
			}
			if !errors.Is(err, impl.ErrQueueFull) {
				t.Errorf("unexpected delivery error: %v", err)
				return
			}
			rejected++
		}()
	}
	wg.Wait()

	if accepted != 3 || rejected != workers-3 {
		t.Fatalf("accepted=%d rejected=%d, want 3 and %d", accepted, rejected, workers-3)
	}
	if got := coordinator.Stats().Queued; got != 3 {
		t.Fatalf("queued = %d, want 3", got)
	}
}

func TestSnapshotRestoreKeepsGenerationAndInvalidState(t *testing.T) {
	coordinator := newCacheCoordinator(t, impl.CacheConfig{MaxEntries: 8, MaxNotifications: 8, MaxLeases: 2})
	mustCreateEntry(t, coordinator, 1, 10, "dead")
	mustCreateEntry(t, coordinator, 2, 10, "live")
	if _, err := coordinator.NoteHostChange(1); err != nil {
		t.Fatalf("NoteHostChange failed: %v", err)
	}
	if _, err := coordinator.DeliverInvalidation(1, 2); err != nil {
		t.Fatalf("DeliverInvalidation failed: %v", err)
	}
	if _, err := coordinator.ApplyInvalidations(1); err != nil {
		t.Fatalf("ApplyInvalidations failed: %v", err)
	}
	if _, err := coordinator.AcquireLease(2); err != nil {
		t.Fatalf("AcquireLease failed: %v", err)
	}

	data, err := coordinator.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newCacheCoordinator(t, impl.CacheConfig{MaxEntries: 8, MaxNotifications: 8, MaxLeases: 2})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	dead, ok := restored.Entry(1)
	if !ok || dead.Generation != 2 || dead.State != impl.EntryInvalid {
		t.Fatalf("restored invalid entry = %+v ok=%v", dead, ok)
	}
	if _, ok := restored.Lookup(1, 2); ok {
		t.Fatal("restored invalid entry served by Lookup")
	}
	live, ok := restored.Entry(2)
	if !ok || live.State != impl.EntryValid || live.Generation != 1 {
		t.Fatalf("restored live entry = %+v ok=%v", live, ok)
	}
	stats := restored.Stats()
	if stats.Entries != 2 || stats.Invalid != 1 || stats.Valid != 1 || stats.Leases != 1 {
		t.Fatalf("restored stats = %+v", stats)
	}
	if err := restored.Restore([]byte("{not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.Stats().Entries; got != 2 {
		t.Fatalf("failed restore changed entries to %d", got)
	}
}
