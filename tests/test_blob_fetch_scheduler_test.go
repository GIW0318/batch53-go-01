package task

import (
	"errors"
	"strings"
	"testing"

	impl "gsb/batch53-go-sys-virt2-04"
)

var blobDigest = strings.Repeat("a", 64)

func newScheduler() *impl.BlobFetchScheduler {
	return impl.NewBlobFetchScheduler(impl.SchedulerOptions{
		MaxActive:    4,
		MaxBlobSize:  1 << 20,
		StagingLimit: 1 << 20,
		DiskFree:     1 << 40,
	})
}

func mustEnqueue(t *testing.T, s *impl.BlobFetchScheduler, digest string, size int64, owner string) impl.BlobTask {
	t.Helper()
	task, err := s.Enqueue(digest, size, owner)
	if err != nil {
		t.Fatalf("Enqueue(%s) failed: %v", digest, err)
	}
	return task
}

func mustStart(t *testing.T, s *impl.BlobFetchScheduler, digest string) impl.BlobTask {
	t.Helper()
	task, err := s.Start(digest)
	if err != nil {
		t.Fatalf("Start(%s) failed: %v", digest, err)
	}
	return task
}

func TestEnqueueCreatesQueuedTask(t *testing.T) {
	s := newScheduler()

	task := mustEnqueue(t, s, blobDigest, 1024, "owner-1")
	if task.State != impl.TaskQueued || task.Size != 1024 || task.Written != 0 {
		t.Fatalf("task = %+v, want queued size 1024", task)
	}
	if task.Waiters != 1 || task.Version != 1 {
		t.Fatalf("task = %+v, want one waiter and version 1", task)
	}
	got, ok := s.Task(blobDigest)
	if !ok || got.Digest != blobDigest || got.State != impl.TaskQueued {
		t.Fatalf("Task() = %+v ok=%v", got, ok)
	}
	if stats := s.Stats(); stats.Queued != 1 {
		t.Fatalf("queued = %d, want 1", stats.Queued)
	}
}

func TestEnqueueRejectsInvalidDigest(t *testing.T) {
	s := newScheduler()

	if _, err := s.Enqueue("abc", 10, "owner-1"); !errors.Is(err, impl.ErrInvalidDigest) {
		t.Fatalf("short digest error = %v, want ErrInvalidDigest", err)
	}
	if _, err := s.Enqueue(strings.Repeat("z", 64), 10, "owner-1"); !errors.Is(err, impl.ErrInvalidDigest) {
		t.Fatalf("non hex digest error = %v, want ErrInvalidDigest", err)
	}
	if _, err := s.Enqueue(blobDigest, 10, " "); !errors.Is(err, impl.ErrInvalidOwner) {
		t.Fatalf("blank owner error = %v, want ErrInvalidOwner", err)
	}
	if stats := s.Stats(); stats.Queued != 0 {
		t.Fatalf("queued = %d, want 0", stats.Queued)
	}
}

func TestEnqueueRejectsInvalidSize(t *testing.T) {
	s := newScheduler()

	if _, err := s.Enqueue(blobDigest, 0, "owner-1"); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("zero size error = %v, want ErrInvalidSize", err)
	}
	if _, err := s.Enqueue(blobDigest, -5, "owner-1"); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("negative size error = %v, want ErrInvalidSize", err)
	}
	if _, err := s.Enqueue(blobDigest, (1<<20)+1, "owner-1"); !errors.Is(err, impl.ErrBlobTooLarge) {
		t.Fatalf("oversize error = %v, want ErrBlobTooLarge", err)
	}
}

func TestStartActivatesTask(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	task := mustStart(t, s, blobDigest)
	if task.State != impl.TaskActive || task.Version != 2 {
		t.Fatalf("task after start = %+v, want active version 2", task)
	}
	stats := s.Stats()
	if stats.Active != 1 || stats.Queued != 0 {
		t.Fatalf("stats = %+v, want one active", stats)
	}
}

func TestStartIsIdempotent(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	first := mustStart(t, s, blobDigest)
	second, err := s.Start(blobDigest)
	if err != nil {
		t.Fatalf("second Start failed: %v", err)
	}
	if second.State != impl.TaskActive || second.Version != first.Version {
		t.Fatalf("second start = %+v, want active version %d", second, first.Version)
	}
	if stats := s.Stats(); stats.Active != 1 {
		t.Fatalf("active = %d, want 1", stats.Active)
	}
}

func TestStartEnforcesActiveLimit(t *testing.T) {
	s := impl.NewBlobFetchScheduler(impl.SchedulerOptions{
		MaxActive:    1,
		MaxBlobSize:  1 << 20,
		StagingLimit: 1 << 20,
		DiskFree:     1 << 40,
	})
	first := strings.Repeat("b", 64)
	second := strings.Repeat("c", 64)

	mustEnqueue(t, s, first, 10, "owner-1")
	mustEnqueue(t, s, second, 10, "owner-2")
	mustStart(t, s, first)
	if _, err := s.Start(second); !errors.Is(err, impl.ErrTooManyActive) {
		t.Fatalf("second start error = %v, want ErrTooManyActive", err)
	}
	task, ok := s.Task(second)
	if !ok || task.State != impl.TaskQueued {
		t.Fatalf("rejected task = %+v ok=%v, want queued", task, ok)
	}
	if _, err := s.Start(strings.Repeat("d", 64)); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("unknown start error = %v, want ErrTaskNotFound", err)
	}
}

func TestWriteChunkAdvancesWritten(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	mustStart(t, s, blobDigest)
	if err := s.WriteChunk(blobDigest, 0, []byte("abcd")); err != nil {
		t.Fatalf("first chunk failed: %v", err)
	}
	if err := s.WriteChunk(blobDigest, 4, []byte("efghij")); err != nil {
		t.Fatalf("second chunk failed: %v", err)
	}
	task, ok := s.Task(blobDigest)
	if !ok || task.Written != 10 || task.State != impl.TaskActive {
		t.Fatalf("task = %+v ok=%v, want 10 written bytes", task, ok)
	}
	if stats := s.Stats(); stats.BytesWritten != 10 {
		t.Fatalf("bytes written = %d, want 10", stats.BytesWritten)
	}
}

func TestWriteChunkAllowsOutOfOrder(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	mustStart(t, s, blobDigest)
	if err := s.WriteChunk(blobDigest, 6, []byte("ghij")); err != nil {
		t.Fatalf("tail chunk failed: %v", err)
	}
	if err := s.WriteChunk(blobDigest, 0, []byte("abcdef")); err != nil {
		t.Fatalf("head chunk failed: %v", err)
	}
	task, ok := s.Task(blobDigest)
	if !ok || task.Written != 10 {
		t.Fatalf("task = %+v ok=%v, want 10 written bytes", task, ok)
	}
	verified, err := s.Verify(blobDigest, blobDigest)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if verified.State != impl.TaskVerified || verified.Verified != 10 {
		t.Fatalf("task after verify = %+v, want verified with 10 bytes", verified)
	}
}

func TestWriteChunkRejectsBadRange(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	mustStart(t, s, blobDigest)
	if err := s.WriteChunk(blobDigest, -1, []byte("abc")); !errors.Is(err, impl.ErrOffsetOutOfRange) {
		t.Fatalf("negative offset error = %v, want ErrOffsetOutOfRange", err)
	}
	if err := s.WriteChunk(blobDigest, 8, []byte("abcd")); !errors.Is(err, impl.ErrOffsetOutOfRange) {
		t.Fatalf("past end error = %v, want ErrOffsetOutOfRange", err)
	}
	if err := s.WriteChunk(blobDigest, 11, []byte("a")); !errors.Is(err, impl.ErrOffsetOutOfRange) {
		t.Fatalf("offset beyond size error = %v, want ErrOffsetOutOfRange", err)
	}
	task, _ := s.Task(blobDigest)
	if task.Written != 0 {
		t.Fatalf("written = %d, want 0 after rejected chunks", task.Written)
	}
}

func TestWriteChunkRequiresActiveTask(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	if err := s.WriteChunk(blobDigest, 0, []byte("abcd")); !errors.Is(err, impl.ErrTaskNotActive) {
		t.Fatalf("queued write error = %v, want ErrTaskNotActive", err)
	}
	if err := s.WriteChunk(strings.Repeat("e", 64), 0, []byte("abcd")); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("unknown write error = %v, want ErrTaskNotFound", err)
	}
}

func TestWriteChunkEnforcesStagingLimit(t *testing.T) {
	s := impl.NewBlobFetchScheduler(impl.SchedulerOptions{
		MaxActive:    2,
		MaxBlobSize:  64,
		StagingLimit: 8,
		DiskFree:     1 << 40,
	})

	mustEnqueue(t, s, blobDigest, 16, "owner-1")
	mustStart(t, s, blobDigest)
	if err := s.WriteChunk(blobDigest, 0, []byte("abcdefgh")); err != nil {
		t.Fatalf("first chunk failed: %v", err)
	}
	if err := s.WriteChunk(blobDigest, 8, []byte("ijkl")); !errors.Is(err, impl.ErrStagingLimit) {
		t.Fatalf("staging error = %v, want ErrStagingLimit", err)
	}
	task, _ := s.Task(blobDigest)
	if task.Written != 8 {
		t.Fatalf("written = %d, want 8", task.Written)
	}
	if stats := s.Stats(); stats.StagedBytes != 8 {
		t.Fatalf("staged bytes = %d, want 8", stats.StagedBytes)
	}
}

func TestVerifyRejectsIncompleteBlob(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	mustStart(t, s, blobDigest)
	if err := s.WriteChunk(blobDigest, 0, []byte("abcd")); err != nil {
		t.Fatalf("chunk failed: %v", err)
	}
	if _, err := s.Verify(blobDigest, blobDigest); !errors.Is(err, impl.ErrIncomplete) {
		t.Fatalf("incomplete verify error = %v, want ErrIncomplete", err)
	}
	task, _ := s.Task(blobDigest)
	if task.State != impl.TaskActive || task.Verified != 0 {
		t.Fatalf("task after rejected verify = %+v, want active unverified", task)
	}
	if stats := s.Stats(); stats.Verified != 0 {
		t.Fatalf("verified count = %d, want 0", stats.Verified)
	}
}

func TestVerifyMarksTaskVerified(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	mustStart(t, s, blobDigest)
	if err := s.WriteChunk(blobDigest, 0, []byte("abcdefghij")); err != nil {
		t.Fatalf("chunk failed: %v", err)
	}
	task, err := s.Verify(blobDigest, blobDigest)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if task.State != impl.TaskVerified || task.Verified != 10 {
		t.Fatalf("task after verify = %+v, want verified with 10 bytes", task)
	}
	stats := s.Stats()
	if stats.Verified != 1 || stats.StagedBytes != 0 || stats.Active != 0 {
		t.Fatalf("stats after verify = %+v", stats)
	}
}

func TestSnapshotRestoreContinuesTask(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	mustStart(t, s, blobDigest)
	if err := s.WriteChunk(blobDigest, 0, []byte("abcd")); err != nil {
		t.Fatalf("chunk failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newScheduler()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	task, ok := restored.Task(blobDigest)
	if !ok || task.State != impl.TaskActive || task.Written != 4 || task.Waiters != 1 {
		t.Fatalf("restored task = %+v ok=%v", task, ok)
	}
	if err := restored.WriteChunk(blobDigest, 4, []byte("efghij")); err != nil {
		t.Fatalf("write after restore failed: %v", err)
	}
	if _, err := restored.Verify(blobDigest, blobDigest); err != nil {
		t.Fatalf("verify after restore failed: %v", err)
	}

	if err := restored.Restore([]byte("broken snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Task(blobDigest); !ok {
		t.Fatal("rejected restore damaged the existing task")
	}
}

func TestCancelRemovesLastWaiter(t *testing.T) {
	s := newScheduler()

	mustEnqueue(t, s, blobDigest, 10, "owner-1")
	if _, err := s.Cancel(blobDigest, "other"); !errors.Is(err, impl.ErrNotWaiter) {
		t.Fatalf("foreign cancel error = %v, want ErrNotWaiter", err)
	}
	task, err := s.Cancel(blobDigest, "owner-1")
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if task.State != impl.TaskCancelled || task.Waiters != 0 {
		t.Fatalf("task after cancel = %+v, want cancelled without waiters", task)
	}
	if stats := s.Stats(); stats.Cancelled != 1 {
		t.Fatalf("cancelled count = %d, want 1", stats.Cancelled)
	}
	if _, err := s.Cancel(strings.Repeat("f", 64), "owner-1"); !errors.Is(err, impl.ErrTaskNotFound) {
		t.Fatalf("unknown cancel error = %v, want ErrTaskNotFound", err)
	}
}
