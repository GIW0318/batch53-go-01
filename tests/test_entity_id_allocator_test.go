package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-dev2-05"
)

var allocBase = time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

func newAllocator(capacity int) *impl.EntityIDAllocator {
	a := impl.NewEntityIDAllocator(capacity)
	a.SetNow(allocBase)
	return a
}

func allocateOne(t *testing.T, a *impl.EntityIDAllocator, kind, owner string) impl.EntityRef {
	t.Helper()
	ref, err := a.Allocate(kind, owner)
	if err != nil {
		t.Fatalf("Allocate(%s,%s) failed: %v", kind, owner, err)
	}
	return ref
}

func statsOf(a *impl.EntityIDAllocator) impl.IDStats {
	return a.Stats()
}

func TestAllocateReturnsLiveDistinctReferences(t *testing.T) {
	a := newAllocator(8)
	first := allocateOne(t, a, "mob", "map-1")
	second := allocateOne(t, a, "boss", "map-2")
	if first.ID == second.ID {
		t.Fatalf("two entities share identifier %d", first.ID)
	}
	if first.Slot == second.Slot {
		t.Fatalf("two entities share slot %d", first.Slot)
	}
	if !a.Validate(first) || !a.Validate(second) {
		t.Fatalf("fresh references are not valid")
	}
	found, ok := a.Lookup(second.ID)
	if !ok || found.Slot != second.Slot || found.Generation != second.Generation {
		t.Fatalf("Lookup(%d) = %+v/%v, want slot %d generation %d", second.ID, found, ok, second.Slot, second.Generation)
	}
	stats := statsOf(a)
	if stats.Capacity != 8 || stats.Allocated != 2 || stats.Pending != 0 || stats.Reserved != 0 || stats.Free != 6 {
		t.Fatalf("stats = %+v, want capacity 8 allocated 2 free 6", stats)
	}
}

func TestAllocateRejectsBlankKindOrOwner(t *testing.T) {
	a := newAllocator(4)
	if _, err := a.Allocate("", "map-1"); !errors.Is(err, impl.ErrInvalidKind) {
		t.Fatalf("blank kind error = %v, want ErrInvalidKind", err)
	}
	if _, err := a.Allocate("mob", "  "); !errors.Is(err, impl.ErrInvalidOwner) {
		t.Fatalf("blank owner error = %v, want ErrInvalidOwner", err)
	}
	if stats := statsOf(a); stats.Allocated != 0 || stats.Free != 4 {
		t.Fatalf("stats after rejected allocations = %+v, want nothing allocated", stats)
	}
}

func TestAllocateFailsWhenSpaceExhausted(t *testing.T) {
	a := newAllocator(1)
	allocateOne(t, a, "mob", "map-1")
	if _, err := a.Allocate("mob", "map-1"); !errors.Is(err, impl.ErrIDSpaceExhausted) {
		t.Fatalf("second Allocate error = %v, want ErrIDSpaceExhausted", err)
	}
	stats := statsOf(a)
	if stats.Allocated != 1 || stats.Free != 0 {
		t.Fatalf("stats = %+v, want allocated 1 free 0", stats)
	}
}

func TestReleaseBumpsGenerationOnReuse(t *testing.T) {
	a := newAllocator(1)
	first := allocateOne(t, a, "mob", "map-1")
	if err := a.Release(first); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if a.Validate(first) {
		t.Fatalf("released reference still validates")
	}
	second := allocateOne(t, a, "mob", "map-1")
	if second.Slot != first.Slot {
		t.Fatalf("reused slot = %d, want %d", second.Slot, first.Slot)
	}
	if second.Generation != first.Generation+1 {
		t.Fatalf("generation after reuse = %d, want %d", second.Generation, first.Generation+1)
	}
	if second.ID == first.ID {
		t.Fatalf("reused identifier = %d, want a fresh one", second.ID)
	}
	if !a.Validate(second) {
		t.Fatalf("fresh reference after reuse is not valid")
	}
	if _, ok := a.Lookup(first.ID); ok {
		t.Fatalf("stale identifier %d still resolves", first.ID)
	}
}

func TestReleaseRejectsStaleReferences(t *testing.T) {
	a := newAllocator(2)
	first := allocateOne(t, a, "mob", "map-1")
	if err := a.Release(first); err != nil {
		t.Fatalf("first Release failed: %v", err)
	}
	if err := a.Release(first); !errors.Is(err, impl.ErrRefInvalid) {
		t.Fatalf("second Release error = %v, want ErrRefInvalid", err)
	}
	if err := a.Release(impl.EntityRef{}); !errors.Is(err, impl.ErrRefInvalid) {
		t.Fatalf("zero reference Release error = %v, want ErrRefInvalid", err)
	}
	if stats := statsOf(a); stats.Allocated != 0 || stats.Free != 2 {
		t.Fatalf("stats after stale releases = %+v, want all free", stats)
	}
}

func TestAllocateBatchIsPendingUntilCommit(t *testing.T) {
	a := newAllocator(6)
	refs, err := a.AllocateBatch("mob", 3)
	if err != nil {
		t.Fatalf("AllocateBatch failed: %v", err)
	}
	if len(refs) != 3 {
		t.Fatalf("batch size = %d, want 3", len(refs))
	}
	for _, ref := range refs {
		if a.Validate(ref) {
			t.Fatalf("pending reference %d already validates", ref.ID)
		}
		if _, ok := a.Lookup(ref.ID); ok {
			t.Fatalf("pending reference %d already resolves", ref.ID)
		}
	}
	stats := statsOf(a)
	if stats.Pending != 3 || stats.Allocated != 0 || stats.Free != 3 {
		t.Fatalf("stats before commit = %+v, want pending 3 allocated 0 free 3", stats)
	}
	if err := a.Commit(refs); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	for _, ref := range refs {
		if !a.Validate(ref) {
			t.Fatalf("committed reference %d is not valid", ref.ID)
		}
	}
	stats = statsOf(a)
	if stats.Allocated != 3 || stats.Pending != 0 {
		t.Fatalf("stats after commit = %+v, want allocated 3 pending 0", stats)
	}
	if err := a.Commit(refs); err != nil {
		t.Fatalf("repeated Commit error = %v, want idempotent success", err)
	}
	if stats := statsOf(a); stats.Allocated != 3 || stats.Pending != 0 {
		t.Fatalf("stats after repeated commit = %+v, want unchanged", stats)
	}
}

func TestAllocateBatchFailsWholeWhenCapacityShort(t *testing.T) {
	a := newAllocator(3)
	if _, err := a.AllocateBatch("mob", 4); !errors.Is(err, impl.ErrIDSpaceExhausted) {
		t.Fatalf("oversized batch error = %v, want ErrIDSpaceExhausted", err)
	}
	stats := statsOf(a)
	if stats.Allocated != 0 || stats.Pending != 0 || stats.Free != 3 {
		t.Fatalf("stats after failed batch = %+v, want nothing taken", stats)
	}
	allocateOne(t, a, "mob", "map-1")
	if stats := statsOf(a); stats.Allocated != 1 {
		t.Fatalf("single allocate after failed batch = %+v, want allocated 1", stats)
	}
}

func TestCommitRejectsBatchWithUnknownReference(t *testing.T) {
	a := newAllocator(4)
	refs, err := a.AllocateBatch("mob", 1)
	if err != nil {
		t.Fatalf("AllocateBatch failed: %v", err)
	}
	forged := impl.EntityRef{ID: 999999, Slot: 99, Generation: 1, Kind: "mob"}
	if err := a.Commit(append(refs, forged)); !errors.Is(err, impl.ErrRefInvalid) {
		t.Fatalf("forged commit error = %v, want ErrRefInvalid", err)
	}
	stats := statsOf(a)
	if stats.Pending != 1 || stats.Allocated != 0 {
		t.Fatalf("stats after rejected commit = %+v, want pending 1 allocated 0", stats)
	}
	if err := a.Commit(refs); err != nil {
		t.Fatalf("Commit of valid batch failed: %v", err)
	}
	if stats := statsOf(a); stats.Allocated != 1 || stats.Pending != 0 {
		t.Fatalf("stats after valid commit = %+v, want allocated 1", stats)
	}
}

func TestReserveHoldsSlotsUntilCancel(t *testing.T) {
	a := newAllocator(2)
	reservation, err := a.Reserve("npc", 2, time.Minute)
	if err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	if reservation.ID == "" || reservation.Count != 2 {
		t.Fatalf("reservation = %+v, want id and count 2", reservation)
	}
	stats := statsOf(a)
	if stats.Reserved != 2 || stats.Free != 0 {
		t.Fatalf("stats after reserve = %+v, want reserved 2 free 0", stats)
	}
	if _, err := a.Allocate("mob", "map-1"); !errors.Is(err, impl.ErrIDSpaceExhausted) {
		t.Fatalf("allocate during reserve error = %v, want ErrIDSpaceExhausted", err)
	}
}

func TestReservationCommitProducesLiveReferences(t *testing.T) {
	a := newAllocator(2)
	reservation, err := a.Reserve("npc", 2, time.Minute)
	if err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	refs, err := a.ReservationCommit(reservation)
	if err != nil {
		t.Fatalf("ReservationCommit failed: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("committed references = %d, want 2", len(refs))
	}
	for _, ref := range refs {
		if !a.Validate(ref) {
			t.Fatalf("reservation reference %d is not valid", ref.ID)
		}
		if _, ok := a.Lookup(ref.ID); !ok {
			t.Fatalf("reservation reference %d does not resolve", ref.ID)
		}
	}
	stats := statsOf(a)
	if stats.Allocated != 2 || stats.Reserved != 0 || stats.Pending != 0 {
		t.Fatalf("stats after reservation commit = %+v, want allocated 2 reserved 0", stats)
	}
}

func TestReservationCancelReturnsWholeBlock(t *testing.T) {
	a := newAllocator(2)
	reservation, err := a.Reserve("npc", 2, time.Minute)
	if err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}
	if err := a.ReservationCancel(reservation); err != nil {
		t.Fatalf("ReservationCancel failed: %v", err)
	}
	if err := a.ReservationCancel(reservation); !errors.Is(err, impl.ErrReservationNotFound) {
		t.Fatalf("second cancel error = %v, want ErrReservationNotFound", err)
	}
	stats := statsOf(a)
	if stats.Reserved != 0 || stats.Free != 2 {
		t.Fatalf("stats after cancel = %+v, want reserved 0 free 2", stats)
	}
	allocateOne(t, a, "npc", "map-9")
	allocateOne(t, a, "npc", "map-9")
}

func TestReserveRejectsInvalidInput(t *testing.T) {
	a := newAllocator(4)
	if _, err := a.Reserve("npc", 0, time.Minute); !errors.Is(err, impl.ErrInvalidCount) {
		t.Fatalf("zero count error = %v, want ErrInvalidCount", err)
	}
	if _, err := a.Reserve("npc", 2, 0); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("zero ttl error = %v, want ErrInvalidTTL", err)
	}
	if _, err := a.Reserve("", 2, time.Minute); !errors.Is(err, impl.ErrInvalidKind) {
		t.Fatalf("blank kind error = %v, want ErrInvalidKind", err)
	}
	if stats := statsOf(a); stats.Reserved != 0 || stats.Free != 4 {
		t.Fatalf("stats after rejected reservations = %+v, want untouched", stats)
	}
}

func TestSetCapacityShrinksOnlyFreeSlots(t *testing.T) {
	a := newAllocator(4)
	refs := make([]impl.EntityRef, 0, 4)
	for i := 0; i < 4; i++ {
		refs = append(refs, allocateOne(t, a, "mob", "map-1"))
	}
	if err := a.SetCapacity(2); err != nil {
		t.Fatalf("SetCapacity failed: %v", err)
	}
	stats := statsOf(a)
	if stats.Capacity != 2 || stats.Allocated != 4 || stats.Free != 0 {
		t.Fatalf("stats after shrink = %+v, want capacity 2 allocated 4 free 0", stats)
	}
	if _, err := a.Allocate("mob", "map-1"); !errors.Is(err, impl.ErrIDSpaceExhausted) {
		t.Fatalf("allocate after shrink error = %v, want ErrIDSpaceExhausted", err)
	}
	if err := a.Release(refs[0]); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if stats := statsOf(a); stats.Free != 1 {
		t.Fatalf("free after release = %d, want 1", stats.Free)
	}
	reused := allocateOne(t, a, "mob", "map-1")
	if reused.Slot != refs[0].Slot || reused.Generation != refs[0].Generation+1 {
		t.Fatalf("reused slot = %d generation %d, want %d/%d", reused.Slot, reused.Generation, refs[0].Slot, refs[0].Generation+1)
	}
	if err := a.SetCapacity(0); !errors.Is(err, impl.ErrInvalidCapacity) {
		t.Fatalf("zero capacity error = %v, want ErrInvalidCapacity", err)
	}
	if stats := statsOf(a); stats.Capacity != 2 {
		t.Fatalf("capacity after rejected shrink = %d, want 2", stats.Capacity)
	}
}

func TestConcurrentAllocateReleaseKeepsInvariants(t *testing.T) {
	a := newAllocator(16)
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	idCh := make(chan uint32, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ref, err := a.Allocate("mob", "map-1")
			if err != nil {
				errCh <- err
				return
			}
			if err := a.Commit([]impl.EntityRef{ref}); err != nil {
				errCh <- err
				return
			}
			idCh <- ref.ID
			if err := a.Release(ref); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	close(idCh)
	for err := range errCh {
		t.Fatalf("concurrent operation failed: %v", err)
	}
	seen := map[uint32]bool{}
	for id := range idCh {
		if seen[id] {
			t.Fatalf("identifier %d handed out twice", id)
		}
		seen[id] = true
	}
	if len(seen) != workers {
		t.Fatalf("successful allocations = %d, want %d", len(seen), workers)
	}
	stats := statsOf(a)
	if stats.Capacity != 16 || stats.Allocated != 0 || stats.Pending != 0 || stats.Free != 16 {
		t.Fatalf("stats after concurrent churn = %+v, want empty allocator at capacity 16", stats)
	}
}

func TestSnapshotRestoreKeepsGenerationsAndCapacity(t *testing.T) {
	a := newAllocator(2)
	first := allocateOne(t, a, "mob", "map-1")
	if err := a.Release(first); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	second := allocateOne(t, a, "mob", "map-1")
	payload, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	other := impl.NewEntityIDAllocator(5)
	other.SetNow(allocBase)
	if err := other.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := statsOf(other)
	if stats.Capacity != 2 || stats.Allocated != 1 || stats.Free != 1 {
		t.Fatalf("restored stats = %+v, want capacity 2 allocated 1 free 1", stats)
	}
	if !other.Validate(second) {
		t.Fatalf("restored live reference is not valid")
	}
	if other.Validate(first) {
		t.Fatalf("stale reference validates after restore")
	}
	found, ok := other.Lookup(second.ID)
	if !ok || found.Generation != second.Generation || found.Slot != second.Slot {
		t.Fatalf("Lookup after restore = %+v/%v, want slot %d generation %d", found, ok, second.Slot, second.Generation)
	}
	next := allocateOne(t, other, "mob", "map-1")
	if next.Slot != second.Slot+1 {
		t.Fatalf("next slot after restore = %d, want %d", next.Slot, second.Slot+1)
	}
}
