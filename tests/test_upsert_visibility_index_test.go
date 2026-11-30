package task

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch53-go-data-analysis-04"
)

func newIndex(cfg impl.IndexConfig) *impl.UpsertVisibilityIndex {
	return impl.NewUpsertVisibilityIndex(cfg)
}

func mustBegin(t *testing.T, x *impl.UpsertVisibilityIndex, txID string) {
	t.Helper()
	if err := x.Begin(txID); err != nil {
		t.Fatalf("Begin(%q) = %v", txID, err)
	}
}

func mustWrite(t *testing.T, x *impl.UpsertVisibilityIndex, txID, key, value string) {
	t.Helper()
	if err := x.Write(txID, key, value); err != nil {
		t.Fatalf("Write(%s,%s) = %v", txID, key, err)
	}
}

func mustCommit(t *testing.T, x *impl.UpsertVisibilityIndex, txID string) int64 {
	t.Helper()
	seq, err := x.Commit(txID)
	if err != nil {
		t.Fatalf("Commit(%s) = %v", txID, err)
	}
	return seq
}

func mustOpen(t *testing.T, x *impl.UpsertVisibilityIndex, seq int64) impl.ReadSnapshot {
	t.Helper()
	snap, err := x.OpenSnapshot(seq)
	if err != nil {
		t.Fatalf("OpenSnapshot(%d) = %v", seq, err)
	}
	return snap
}

func TestBeginRejectsBlankAndDuplicate(t *testing.T) {
	x := newIndex(impl.IndexConfig{})

	if err := x.Begin("  "); !errors.Is(err, impl.ErrInvalidTx) {
		t.Fatalf("blank transaction error = %v, want ErrInvalidTx", err)
	}
	mustBegin(t, x, "t1")
	if err := x.Begin("t1"); !errors.Is(err, impl.ErrTxExists) {
		t.Fatalf("duplicate transaction error = %v, want ErrTxExists", err)
	}
}

func TestWriteRequiresActiveTransaction(t *testing.T) {
	x := newIndex(impl.IndexConfig{})

	if err := x.Write("ghost", "a", "1"); !errors.Is(err, impl.ErrUnknownTx) {
		t.Fatalf("unknown transaction write error = %v, want ErrUnknownTx", err)
	}
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	mustCommit(t, x, "t1")

	if err := x.Write("t1", "b", "2"); !errors.Is(err, impl.ErrTxNotPending) {
		t.Fatalf("write after commit error = %v, want ErrTxNotPending", err)
	}
}

func TestCommitAssignsIncreasingSeq(t *testing.T) {
	x := newIndex(impl.IndexConfig{})

	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	first := mustCommit(t, x, "t1")

	mustBegin(t, x, "t2")
	mustWrite(t, x, "t2", "b", "2")
	second := mustCommit(t, x, "t2")

	if first != 1 {
		t.Fatalf("first commit seq = %d, want 1", first)
	}
	if second != first+1 {
		t.Fatalf("second commit seq = %d, want %d", second, first+1)
	}
	if got := x.Commits(); got != 2 {
		t.Fatalf("commits = %d, want 2", got)
	}
}

func TestCommitUnknownTransactionRejected(t *testing.T) {
	x := newIndex(impl.IndexConfig{})

	if _, err := x.Commit("ghost"); !errors.Is(err, impl.ErrUnknownTx) {
		t.Fatalf("unknown commit error = %v, want ErrUnknownTx", err)
	}
}

func TestRollbackHidesRows(t *testing.T) {
	x := newIndex(impl.IndexConfig{})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	if err := x.Rollback("t1"); err != nil {
		t.Fatalf("Rollback = %v", err)
	}

	snap := mustOpen(t, x, 0)
	if rows := x.Scan(snap); len(rows) != 0 {
		t.Fatalf("rows after rollback = %v, want none", rows)
	}
	if _, ok := x.Get(snap, "a"); ok {
		t.Fatalf("rolled back row is visible")
	}
}

func TestSnapshotDoesNotSeeLaterWrites(t *testing.T) {
	x := newIndex(impl.IndexConfig{})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	seq1 := mustCommit(t, x, "t1")
	snap1 := mustOpen(t, x, seq1)

	mustBegin(t, x, "t2")
	mustWrite(t, x, "t2", "a", "2")
	seq2 := mustCommit(t, x, "t2")
	snap2 := mustOpen(t, x, seq2)

	if value, ok := x.Get(snap1, "a"); !ok || value != "1" {
		t.Fatalf("old snapshot value = %q/%v, want 1", value, ok)
	}
	if value, ok := x.Get(snap2, "a"); !ok || value != "2" {
		t.Fatalf("new snapshot value = %q/%v, want 2", value, ok)
	}
}

func TestSnapshotRejectsSeqAhead(t *testing.T) {
	x := newIndex(impl.IndexConfig{})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	seq := mustCommit(t, x, "t1")

	if _, err := x.OpenSnapshot(seq + 4); !errors.Is(err, impl.ErrInvalidSnapshot) {
		t.Fatalf("ahead snapshot error = %v, want ErrInvalidSnapshot", err)
	}
}

func TestGetRespectsSnapshot(t *testing.T) {
	x := newIndex(impl.IndexConfig{})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	seq1 := mustCommit(t, x, "t1")
	snap1 := mustOpen(t, x, seq1)

	mustBegin(t, x, "t2")
	mustWrite(t, x, "t2", "b", "2")
	seq2 := mustCommit(t, x, "t2")
	snap2 := mustOpen(t, x, seq2)

	if _, ok := x.Get(snap1, "b"); ok {
		t.Fatalf("old snapshot sees later key b")
	}
	if value, ok := x.Get(snap2, "b"); !ok || value != "2" {
		t.Fatalf("new snapshot b = %q/%v, want 2", value, ok)
	}
}

func TestScanOrdersKeysDeterministically(t *testing.T) {
	x := newIndex(impl.IndexConfig{})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "c", "3")
	mustWrite(t, x, "t1", "a", "1")
	mustWrite(t, x, "t1", "b", "2")
	seq := mustCommit(t, x, "t1")

	rows := x.Scan(mustOpen(t, x, seq))
	if len(rows) != 3 {
		t.Fatalf("scan rows = %d, want 3", len(rows))
	}
	keys := []string{rows[0].Key, rows[1].Key, rows[2].Key}
	values := []string{rows[0].Value, rows[1].Value, rows[2].Value}
	if !reflect.DeepEqual(keys, []string{"a", "b", "c"}) {
		t.Fatalf("scan keys = %v, want [a b c]", keys)
	}
	if !reflect.DeepEqual(values, []string{"1", "2", "3"}) {
		t.Fatalf("scan values = %v, want [1 2 3]", values)
	}
}

func TestRowLimitRejectsExtraWrites(t *testing.T) {
	x := newIndex(impl.IndexConfig{MaxRowsPerTx: 2})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	mustWrite(t, x, "t1", "b", "2")

	if err := x.Write("t1", "c", "3"); !errors.Is(err, impl.ErrRowLimit) {
		t.Fatalf("row limit error = %v, want ErrRowLimit", err)
	}
	seq := mustCommit(t, x, "t1")
	rows := x.Scan(mustOpen(t, x, seq))
	if len(rows) != 2 {
		t.Fatalf("visible rows = %d, want 2", len(rows))
	}
	if _, ok := x.Get(mustOpen(t, x, seq), "c"); ok {
		t.Fatalf("rejected write became visible")
	}
}

func TestActiveSnapshotLimitRejectsNewReader(t *testing.T) {
	x := newIndex(impl.IndexConfig{MaxActiveSnapshots: 1})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	seq := mustCommit(t, x, "t1")
	snap := mustOpen(t, x, seq)

	if _, err := x.OpenSnapshot(seq); !errors.Is(err, impl.ErrSnapshotLimit) {
		t.Fatalf("snapshot limit error = %v, want ErrSnapshotLimit", err)
	}
	if value, ok := x.Get(snap, "a"); !ok || value != "1" {
		t.Fatalf("existing snapshot unusable: %q/%v", value, ok)
	}
}

func TestCloseSnapshotFreesSlot(t *testing.T) {
	x := newIndex(impl.IndexConfig{MaxActiveSnapshots: 1})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	seq := mustCommit(t, x, "t1")
	first := mustOpen(t, x, seq)

	if err := x.CloseSnapshot(first); err != nil {
		t.Fatalf("CloseSnapshot = %v", err)
	}
	second := mustOpen(t, x, seq)
	if value, ok := x.Get(second, "a"); !ok || value != "1" {
		t.Fatalf("reopened snapshot value = %q/%v", value, ok)
	}
}

func TestCleanupRemovesEligibleSegments(t *testing.T) {
	x := newIndex(impl.IndexConfig{SegmentSize: 1})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	mustCommit(t, x, "t1")
	mustBegin(t, x, "t2")
	mustWrite(t, x, "t2", "b", "2")
	seq := mustCommit(t, x, "t2")

	removed, err := x.Cleanup(1)
	if err != nil {
		t.Fatalf("Cleanup = %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed segments = %d, want 1", removed)
	}
	if rows := x.Scan(mustOpen(t, x, seq)); len(rows) != 2 {
		t.Fatalf("visible rows after cleanup = %d, want 2", len(rows))
	}
}

func TestRestoreKeepsWatermark(t *testing.T) {
	x := newIndex(impl.IndexConfig{})
	mustBegin(t, x, "t1")
	mustWrite(t, x, "t1", "a", "1")
	mustCommit(t, x, "t1")
	mustBegin(t, x, "t2")
	mustWrite(t, x, "t2", "b", "2")
	mustCommit(t, x, "t2")

	data, err := x.Export()
	if err != nil {
		t.Fatalf("Export = %v", err)
	}
	restored := newIndex(impl.IndexConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if got := restored.Commits(); got != 2 {
		t.Fatalf("restored commits = %d, want 2", got)
	}
	mustBegin(t, restored, "t3")
	mustWrite(t, restored, "t3", "c", "3")
	seq := mustCommit(t, restored, "t3")
	if seq != 3 {
		t.Fatalf("commit after restore = %d, want 3", seq)
	}
}

func TestConcurrentCommitsGetDistinctSeqs(t *testing.T) {
	x := newIndex(impl.IndexConfig{})
	const workers = 8
	var wg sync.WaitGroup
	seqs := make(chan int64, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			txID := fmt.Sprintf("t%d", n)
			if err := x.Begin(txID); err != nil {
				errs <- err
				return
			}
			if err := x.Write(txID, fmt.Sprintf("k%d", n), "v"); err != nil {
				errs <- err
				return
			}
			seq, err := x.Commit(txID)
			if err != nil {
				errs <- err
				return
			}
			seqs <- seq
		}(i)
	}
	wg.Wait()
	close(seqs)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent commit failed: %v", err)
	}
	seen := map[int64]bool{}
	for seq := range seqs {
		if seen[seq] {
			t.Fatalf("duplicate commit seq %d", seq)
		}
		seen[seq] = true
	}
	if len(seen) != workers {
		t.Fatalf("distinct commit seqs = %d, want %d", len(seen), workers)
	}
	if got := x.Commits(); got != workers {
		t.Fatalf("commits = %d, want %d", got, workers)
	}
}
