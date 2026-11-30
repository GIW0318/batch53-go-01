package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-app-server2-02"
)

func newCoordinator() *impl.GroupCommitCoordinator {
	return impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  4,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
}

func submit(t *testing.T, c *impl.GroupCommitCoordinator, id string, size int) impl.CommitWaiter {
	t.Helper()
	w, err := c.Submit(impl.CommitRequest{ID: id, Size: size})
	if err != nil {
		t.Fatalf("Submit(%q): %v", id, err)
	}
	return w
}

func TestSubmitCreatesOpenBatch(t *testing.T) {
	c := newCoordinator()
	a := submit(t, c, "a", 10)
	b := submit(t, c, "b", 20)

	if a.Batch != 1 || b.Batch != 1 {
		t.Fatalf("batches = %d/%d, want 1/1", a.Batch, b.Batch)
	}
	if a.Status != impl.WaiterPending || b.Status != impl.WaiterPending {
		t.Fatalf("status = %q/%q, want pending", a.Status, b.Status)
	}
	batch, ok := c.Batch(1)
	if !ok {
		t.Fatalf("batch 1 must exist")
	}
	if batch.State != impl.BatchOpen || batch.Items != 2 || batch.Bytes != 30 {
		t.Fatalf("batch = %+v, want open with 2 items and 30 bytes", batch)
	}
	stats := c.Stats()
	if stats.Submitted != 2 || stats.PendingWaiters != 2 || stats.OpenBatches != 1 {
		t.Fatalf("stats = %+v, want 2 submitted, 2 pending, 1 open", stats)
	}
}

func TestSubmitValidatesRequests(t *testing.T) {
	c := newCoordinator()

	if _, err := c.Submit(impl.CommitRequest{ID: "", Size: 5}); !errors.Is(err, impl.ErrInvalidWaiter) {
		t.Fatalf("empty id err = %v, want ErrInvalidWaiter", err)
	}
	if _, err := c.Submit(impl.CommitRequest{ID: "a", Size: 0}); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("zero size err = %v, want ErrInvalidSize", err)
	}
	if _, err := c.Submit(impl.CommitRequest{ID: "a", Size: 101}); !errors.Is(err, impl.ErrItemTooLarge) {
		t.Fatalf("oversized item err = %v, want ErrItemTooLarge", err)
	}
	submit(t, c, "a", 5)
	if _, err := c.Submit(impl.CommitRequest{ID: "a", Size: 5}); !errors.Is(err, impl.ErrDuplicateWaiter) {
		t.Fatalf("duplicate err = %v, want ErrDuplicateWaiter", err)
	}
	if err := c.Cancel("missing"); !errors.Is(err, impl.ErrUnknownWaiter) {
		t.Fatalf("cancel unknown err = %v, want ErrUnknownWaiter", err)
	}
}

func TestBatchSealsAtItemLimit(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  2,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	submit(t, c, "b", 5)

	batch, ok := c.Batch(1)
	if !ok || batch.State != impl.BatchSealed || batch.Items != 2 {
		t.Fatalf("batch = %+v, want sealed with 2 items", batch)
	}
	cw := submit(t, c, "c", 5)
	if cw.Batch != 2 {
		t.Fatalf("batch = %d, want 2", cw.Batch)
	}
	if got := c.Stats().SealedBatches; got != 1 {
		t.Fatalf("sealed batches = %d, want 1", got)
	}
}

func TestBatchBytesSplitIntoNewBatch(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  4,
		MaxBatchBytes:  30,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	a := submit(t, c, "a", 20)
	b := submit(t, c, "b", 20)

	if a.Batch != 1 || b.Batch != 2 {
		t.Fatalf("batches = %d/%d, want 1/2", a.Batch, b.Batch)
	}
	first, _ := c.Batch(1)
	second, _ := c.Batch(2)
	if first.Items != 1 || first.Bytes != 20 {
		t.Fatalf("first batch = %+v, want 1 item and 20 bytes", first)
	}
	if second.Items != 1 || second.Bytes != 20 {
		t.Fatalf("second batch = %+v, want 1 item and 20 bytes", second)
	}
}

func TestFlushSealsAndCommits(t *testing.T) {
	c := newCoordinator()
	submit(t, c, "a", 10)
	result, err := c.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if result.Batch != 1 || result.Position != 1 {
		t.Fatalf("result = %+v, want batch 1 at position 1", result)
	}
	batch, ok := c.Batch(1)
	if !ok || batch.State != impl.BatchDurable {
		t.Fatalf("batch = %+v, want durable", batch)
	}
	if got := c.Stats().LastPosition; got != 1 {
		t.Fatalf("last position = %d, want 1", got)
	}
	if _, err := c.Flush(); !errors.Is(err, impl.ErrNoBatch) {
		t.Fatalf("second Flush err = %v, want ErrNoBatch", err)
	}
}

func TestCommitRequiresSealedBatchAndOrder(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  1,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	submit(t, c, "b", 5)

	if _, err := c.Commit(2); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("commit out of order err = %v, want ErrOutOfOrder", err)
	}
	first, err := c.Commit(1)
	if err != nil || first.Position != 1 {
		t.Fatalf("commit 1 = %+v, %v; want position 1", first, err)
	}
	if _, err := c.Commit(1); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("recommit err = %v, want ErrOutOfOrder", err)
	}
	if _, err := c.Commit(99); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch err = %v, want ErrBatchNotFound", err)
	}

	open := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  4,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, open, "x", 5)
	if _, err := open.Commit(1); !errors.Is(err, impl.ErrBatchSealed) {
		t.Fatalf("commit open batch err = %v, want ErrBatchSealed", err)
	}
}

func TestAckConfirmsInPositionOrder(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  4,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	submit(t, c, "b", 5)
	if _, err := c.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	acked, err := c.Ack(1)
	if err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if len(acked) != 2 || acked[0] != "a" || acked[1] != "b" {
		t.Fatalf("acked = %v, want [a b]", acked)
	}
	waiter, ok := c.Waiter("a")
	if !ok || waiter.Status != impl.WaiterAcked || waiter.Position != 1 {
		t.Fatalf("waiter = %+v, want acked at position 1", waiter)
	}
	if got := c.Stats().AckedWaiters; got != 2 {
		t.Fatalf("acked waiters = %d, want 2", got)
	}
	if _, err := c.Ack(1); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("second Ack err = %v, want ErrOutOfOrder", err)
	}
	if _, err := c.Ack(0); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("zero Ack err = %v, want ErrOutOfOrder", err)
	}
}

func TestAckRequiresDurablePosition(t *testing.T) {
	c := newCoordinator()
	submit(t, c, "a", 5)

	if _, err := c.Ack(1); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("err = %v, want ErrOutOfOrder", err)
	}
	if got := c.Stats().AckedWaiters; got != 0 {
		t.Fatalf("acked waiters = %d, want 0", got)
	}
}

func TestFailRollsBackSealedBatch(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  2,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	submit(t, c, "b", 5)

	if err := c.Fail(1, "disk full"); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if _, ok := c.Waiter("a"); ok {
		t.Fatalf("waiter a must be dropped after rollback")
	}
	if _, ok := c.Waiter("b"); ok {
		t.Fatalf("waiter b must be dropped after rollback")
	}
	batch, _ := c.Batch(1)
	if batch.State != impl.BatchFailed {
		t.Fatalf("batch state = %q, want failed", batch.State)
	}
	stats := c.Stats()
	if stats.FailedBatches != 1 || stats.PendingWaiters != 0 {
		t.Fatalf("stats = %+v, want 1 failed batch and 0 pending", stats)
	}
	again := submit(t, c, "a", 5)
	if again.Batch != 2 || again.Status != impl.WaiterPending {
		t.Fatalf("resubmitted = %+v, want pending in batch 2", again)
	}
}

func TestFailRejectsDurableAndAcked(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  1,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	if _, err := c.Commit(1); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if err := c.Fail(1, "late failure"); !errors.Is(err, impl.ErrAlreadyDurable) {
		t.Fatalf("fail durable err = %v, want ErrAlreadyDurable", err)
	}
	if _, err := c.Ack(1); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if err := c.Fail(1, "late failure"); !errors.Is(err, impl.ErrAlreadyAcked) {
		t.Fatalf("fail acked err = %v, want ErrAlreadyAcked", err)
	}
}

func TestWaiterCapacityEnforced(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  4,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     2,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	submit(t, c, "b", 5)
	if _, err := c.Submit(impl.CommitRequest{ID: "c", Size: 5}); !errors.Is(err, impl.ErrWaitQueueFull) {
		t.Fatalf("err = %v, want ErrWaitQueueFull", err)
	}
	if got := c.Stats().Submitted; got != 2 {
		t.Fatalf("submitted = %d, want 2", got)
	}
}

func TestStatsReflectCommitLifecycle(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  2,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	submit(t, c, "b", 5)
	if _, err := c.Commit(1); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if _, err := c.Ack(1); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	stats := c.Stats()
	if stats.Submitted != 2 || stats.SealedBatches != 1 || stats.DurableBatches != 1 {
		t.Fatalf("stats = %+v, want 2 submitted, 1 sealed, 1 durable", stats)
	}
	if stats.AckedWaiters != 2 || stats.LastPosition != 1 {
		t.Fatalf("stats = %+v, want 2 acked at position 1", stats)
	}
	if stats.PendingWaiters != 0 || stats.OpenBatches != 0 {
		t.Fatalf("stats = %+v, want no pending waiters and no open batch", stats)
	}
}

func TestSnapshotRestoreKeepsOpenBatch(t *testing.T) {
	c := newCoordinator()
	submit(t, c, "a", 10)
	submit(t, c, "b", 20)
	snapshot, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newCoordinator()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	batch, ok := restored.Batch(1)
	if !ok || batch.State != impl.BatchOpen || batch.Items != 2 || batch.Bytes != 30 {
		t.Fatalf("restored batch = %+v, want open with 2 items and 30 bytes", batch)
	}
	if got := restored.Stats().PendingWaiters; got != 2 {
		t.Fatalf("pending waiters = %d, want 2", got)
	}
	if _, err := restored.Submit(impl.CommitRequest{ID: "a", Size: 5}); !errors.Is(err, impl.ErrDuplicateWaiter) {
		t.Fatalf("duplicate after restore err = %v, want ErrDuplicateWaiter", err)
	}
	result, err := restored.Flush()
	if err != nil || result.Position != 1 {
		t.Fatalf("Flush after restore = %+v, %v; want position 1", result, err)
	}
}

func TestSnapshotRestoreKeepsDurablePosition(t *testing.T) {
	c := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  1,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	submit(t, c, "a", 5)
	if _, err := c.Flush(); err != nil {
		t.Fatalf("first Flush: %v", err)
	}
	if _, err := c.Ack(1); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	submit(t, c, "b", 5)
	if _, err := c.Flush(); err != nil {
		t.Fatalf("second Flush: %v", err)
	}
	snapshot, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := impl.NewGroupCommitCoordinator(impl.CoordinatorConfig{
		MaxBatchItems:  1,
		MaxBatchBytes:  100,
		MaxItemBytes:   100,
		MaxWaiters:     10,
		MaxOpenBatches: 10,
	})
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Stats().LastPosition; got != 2 {
		t.Fatalf("last position = %d, want 2", got)
	}
	submit(t, restored, "c", 5)
	result, err := restored.Flush()
	if err != nil {
		t.Fatalf("Flush after restore: %v", err)
	}
	if result.Position != 3 {
		t.Fatalf("position = %d, want 3", result.Position)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	c := newCoordinator()
	submit(t, c, "a", 5)

	if err := c.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("err = %v, want ErrBadSnapshot", err)
	}
	if _, ok := c.Waiter("a"); !ok {
		t.Fatalf("state must survive a bad restore")
	}
}
