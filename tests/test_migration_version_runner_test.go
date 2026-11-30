package task

import (
	"errors"
	"fmt"
	"testing"

	impl "gsb/batch53-go-app-server2-05"
)

func newRunner(maxBatch, minVersion, maxVersion int, lease int64) *impl.MigrationVersionRunner {
	return impl.NewMigrationVersionRunner(impl.RunnerConfig{
		MaxBatch:   maxBatch,
		MinVersion: minVersion,
		MaxVersion: maxVersion,
		LeaseTicks: lease,
	})
}

func migration(version int) impl.Migration {
	return impl.Migration{
		Version:  version,
		Name:     fmt.Sprintf("change-%d", version),
		Checksum: fmt.Sprintf("sum-%d", version),
	}
}

func versions(list []impl.Migration) []int {
	out := make([]int, len(list))
	for i := range list {
		out[i] = list[i].Version
	}
	return out
}

func equalInts(got, want []int) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func applyBatch(t *testing.T, r *impl.MigrationVersionRunner, owner string, at int64, batch []impl.Migration) impl.ApplyResult {
	t.Helper()
	result, err := r.Apply(owner, batch, at)
	if err != nil {
		t.Fatalf("Apply(%s, %v): %v", owner, versions(batch), err)
	}
	return result
}

func TestPlanSortsPendingVersions(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	plan, err := r.Plan([]impl.Migration{migration(3), migration(1), migration(2)})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if !equalInts(versions(plan), []int{1, 2, 3}) {
		t.Fatalf("plan = %v, want [1 2 3]", versions(plan))
	}
	if plan[0].Name != "change-1" || plan[2].Checksum != "sum-3" {
		t.Fatalf("plan = %+v, want entries preserved", plan)
	}
}

func TestPlanRejectsVersionGap(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Plan([]impl.Migration{migration(1), migration(3)}); !errors.Is(err, impl.ErrVersionGap) {
		t.Fatalf("err = %v, want ErrVersionGap", err)
	}
}

func TestPlanRejectsDuplicateVersion(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	first := migration(2)
	second := migration(2)
	second.Checksum = "sum-2b"
	if _, err := r.Plan([]impl.Migration{first, second}); !errors.Is(err, impl.ErrDuplicateVersion) {
		t.Fatalf("err = %v, want ErrDuplicateVersion", err)
	}
}

func TestPlanValidatesBoundsAndPayload(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)

	if _, err := r.Plan(nil); !errors.Is(err, impl.ErrNoPending) {
		t.Fatalf("empty plan err = %v, want ErrNoPending", err)
	}
	if _, err := r.Plan([]impl.Migration{migration(0)}); !errors.Is(err, impl.ErrVersionRange) {
		t.Fatalf("low version err = %v, want ErrVersionRange", err)
	}
	if _, err := r.Plan([]impl.Migration{migration(1001)}); !errors.Is(err, impl.ErrVersionRange) {
		t.Fatalf("high version err = %v, want ErrVersionRange", err)
	}
	blank := impl.Migration{Version: 1, Name: "  ", Checksum: "sum-1"}
	if _, err := r.Plan([]impl.Migration{blank}); !errors.Is(err, impl.ErrInvalidMigration) {
		t.Fatalf("blank name err = %v, want ErrInvalidMigration", err)
	}
	noSum := impl.Migration{Version: 1, Name: "change-1", Checksum: ""}
	if _, err := r.Plan([]impl.Migration{noSum}); !errors.Is(err, impl.ErrInvalidMigration) {
		t.Fatalf("empty checksum err = %v, want ErrInvalidMigration", err)
	}
}

func TestPlanRejectsBatchTooLarge(t *testing.T) {
	r := newRunner(2, 1, 1000, 30)
	if _, err := r.Plan([]impl.Migration{migration(1), migration(2), migration(3)}); !errors.Is(err, impl.ErrBatchTooLarge) {
		t.Fatalf("err = %v, want ErrBatchTooLarge", err)
	}
}

func TestPlanRejectsAppliedVersion(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	applyBatch(t, r, "a", 100, []impl.Migration{migration(1)})

	if _, err := r.Plan([]impl.Migration{migration(1), migration(2)}); !errors.Is(err, impl.ErrAlreadyApplied) {
		t.Fatalf("err = %v, want ErrAlreadyApplied", err)
	}
}

func TestLockIsExclusiveAndValidatesOwner(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)

	if _, err := r.Lock("", 100); !errors.Is(err, impl.ErrInvalidOwner) {
		t.Fatalf("empty owner err = %v, want ErrInvalidOwner", err)
	}
	info, err := r.Lock("a", 100)
	if err != nil {
		t.Fatalf("Lock a: %v", err)
	}
	if !info.Held || info.Owner != "a" || info.ExpiresAt != 130 {
		t.Fatalf("lock = %+v, want held by a until 130", info)
	}
	if _, err := r.Lock("b", 100); !errors.Is(err, impl.ErrLockHeld) {
		t.Fatalf("second lock err = %v, want ErrLockHeld", err)
	}
	info, err = r.Lock("a", 110)
	if err != nil {
		t.Fatalf("extend lock: %v", err)
	}
	if info.ExpiresAt != 140 {
		t.Fatalf("expires at = %d, want 140", info.ExpiresAt)
	}
	if err := r.Unlock("b"); !errors.Is(err, impl.ErrLockNotHeld) {
		t.Fatalf("foreign unlock err = %v, want ErrLockNotHeld", err)
	}
	if err := r.Unlock("a"); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if _, err := r.Lock("b", 120); err != nil {
		t.Fatalf("Lock b after release: %v", err)
	}
}

func TestApplyRequiresLockOwnership(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)

	if _, err := r.Apply("a", []impl.Migration{migration(1)}, 100); !errors.Is(err, impl.ErrLockNotHeld) {
		t.Fatalf("no lock err = %v, want ErrLockNotHeld", err)
	}
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if _, err := r.Apply("b", []impl.Migration{migration(1)}, 100); !errors.Is(err, impl.ErrLockNotHeld) {
		t.Fatalf("foreign apply err = %v, want ErrLockNotHeld", err)
	}
	applyBatch(t, r, "a", 100, []impl.Migration{migration(1)})
	if err := r.Unlock("a"); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if _, err := r.Apply("a", []impl.Migration{migration(2)}, 101); !errors.Is(err, impl.ErrLockNotHeld) {
		t.Fatalf("apply after unlock err = %v, want ErrLockNotHeld", err)
	}
}

func TestApplyRecordsVersions(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	result := applyBatch(t, r, "a", 100, []impl.Migration{migration(2), migration(1)})
	if !equalInts(result.Applied, []int{1, 2}) || result.LastVersion != 2 {
		t.Fatalf("result = %+v, want applied [1 2] at version 2", result)
	}
	if !equalInts(r.Applied(), []int{1, 2}) {
		t.Fatalf("applied = %v, want [1 2]", r.Applied())
	}
	status := r.Status()
	if status.LastVersion != 2 || status.Dirty {
		t.Fatalf("status = %+v, want last version 2 and not dirty", status)
	}
	if _, err := r.Plan([]impl.Migration{migration(3)}); err != nil {
		t.Fatalf("Plan next: %v", err)
	}
}

func TestApplyRejectsNonContiguousBatch(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}

	if _, err := r.Apply("a", []impl.Migration{migration(1), migration(3)}, 100); !errors.Is(err, impl.ErrVersionGap) {
		t.Fatalf("err = %v, want ErrVersionGap", err)
	}
	if got := r.Applied(); len(got) != 0 {
		t.Fatalf("applied = %v, want empty after rejected batch", got)
	}
}

func TestApplyIsIdempotentForAppliedPrefix(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	applyBatch(t, r, "a", 100, []impl.Migration{migration(1), migration(2)})

	result := applyBatch(t, r, "a", 101, []impl.Migration{migration(1), migration(2), migration(3)})
	if !equalInts(result.Applied, []int{3}) {
		t.Fatalf("applied = %v, want only [3]", result.Applied)
	}
	if !equalInts(r.Applied(), []int{1, 2, 3}) {
		t.Fatalf("applied = %v, want [1 2 3]", r.Applied())
	}
}

func TestRollbackRemovesLaterVersions(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	applyBatch(t, r, "a", 100, []impl.Migration{migration(1), migration(2), migration(3)})

	if err := r.Rollback("a", 1); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if !equalInts(r.Applied(), []int{1}) {
		t.Fatalf("applied = %v, want [1]", r.Applied())
	}
	if _, err := r.Plan([]impl.Migration{migration(2)}); err != nil {
		t.Fatalf("Plan after rollback: %v", err)
	}
	if err := r.Rollback("a", 9); !errors.Is(err, impl.ErrInvalidRollback) {
		t.Fatalf("high target err = %v, want ErrInvalidRollback", err)
	}
	if err := r.Rollback("a", -1); !errors.Is(err, impl.ErrInvalidRollback) {
		t.Fatalf("negative target err = %v, want ErrInvalidRollback", err)
	}
}

func TestRepairRequiresDirtyState(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if err := r.Repair("a", 1, "sum-1"); !errors.Is(err, impl.ErrNotDirty) {
		t.Fatalf("err = %v, want ErrNotDirty", err)
	}
}

func TestSnapshotRestoreKeepsAppliedAndLock(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	applyBatch(t, r, "a", 100, []impl.Migration{migration(1), migration(2)})
	snapshot, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newRunner(8, 1, 1000, 30)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !equalInts(restored.Applied(), []int{1, 2}) {
		t.Fatalf("applied = %v, want [1 2]", restored.Applied())
	}
	status := restored.Status()
	if !status.Lock.Held || status.Lock.Owner != "a" || status.Lock.ExpiresAt != 130 {
		t.Fatalf("lock = %+v, want held by a until 130", status.Lock)
	}
	if _, err := restored.Plan([]impl.Migration{migration(3)}); err != nil {
		t.Fatalf("Plan after restore: %v", err)
	}
	result := applyBatch(t, restored, "a", 110, []impl.Migration{migration(3)})
	if !equalInts(result.Applied, []int{3}) {
		t.Fatalf("applied = %v, want [3]", result.Applied)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newRunner(8, 1, 1000, 30)
	if _, err := r.Lock("a", 100); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	applyBatch(t, r, "a", 100, []impl.Migration{migration(1)})

	if err := r.Restore([]byte("garbage-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("err = %v, want ErrBadSnapshot", err)
	}
	if !equalInts(r.Applied(), []int{1}) {
		t.Fatalf("applied = %v, want [1] after rejected restore", r.Applied())
	}
}
