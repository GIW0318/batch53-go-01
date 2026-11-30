package task

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-sre2-01"
)

func testTailConfig() impl.TailConfig {
	return impl.TailConfig{
		MaxOpenFiles:     4,
		DedupWindow:      8,
		MaxBatchBytes:    64,
		FingerprintBytes: 16,
	}
}

func writeLogFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func appendLogFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open %s for append: %v", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("append %s: %v", path, err)
	}
}

func discoverLog(t *testing.T, c *impl.LogTailCheckpoint, path string) impl.FileHandle {
	t.Helper()
	h, err := c.Discover(path)
	if err != nil {
		t.Fatalf("Discover(%s) failed: %v", path, err)
	}
	return h
}

func TestDiscoverKeepsStableHandleForSamePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "one\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	first := discoverLog(t, c, path)
	second := discoverLog(t, c, path)

	if first.ID == "" || first.ID != second.ID {
		t.Fatalf("handle ids = %q / %q, want one stable id", first.ID, second.ID)
	}
	if first.Path != path {
		t.Fatalf("handle path = %q, want %q", first.Path, path)
	}
	if first.Identity.Inode == 0 || first.Identity.Fingerprint == "" {
		t.Fatalf("identity = %+v, want inode and fingerprint", first.Identity)
	}
	if handles := c.Handles(); len(handles) != 1 {
		t.Fatalf("Handles length = %d, want 1", len(handles))
	}
}

func TestReadBatchReturnsCompleteLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "one\ntwo\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)
	b, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch failed: %v", err)
	}
	if len(b.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(b.Records))
	}
	if b.Records[0].Line != "one" || b.Records[0].Offset != 0 || b.Records[0].Length != 4 {
		t.Fatalf("first record = %+v, want one at 0 with length 4", b.Records[0])
	}
	if b.Records[1].Line != "two" || b.Records[1].Offset != 4 {
		t.Fatalf("second record = %+v, want two at 4", b.Records[1])
	}
	if b.StartOffset != 0 || b.EndOffset != 8 || b.Bytes != 8 {
		t.Fatalf("batch span = %d..%d bytes %d, want 0..8 bytes 8", b.StartOffset, b.EndOffset, b.Bytes)
	}
	if stats := c.Stats(); stats.Records != 2 || stats.Batches != 1 {
		t.Fatalf("stats = %+v, want 2 records in 1 batch", stats)
	}
}

func TestReadBatchKeepsPartialLineForNextBatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "alpha\nbeta")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)

	first, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("first ReadBatch failed: %v", err)
	}
	if len(first.Records) != 1 || first.Records[0].Line != "alpha" {
		t.Fatalf("first batch records = %+v, want only alpha", first.Records)
	}
	if first.EndOffset != 6 {
		t.Fatalf("first EndOffset = %d, want 6", first.EndOffset)
	}

	appendLogFile(t, path, " gamma\n")
	second, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("second ReadBatch failed: %v", err)
	}
	if len(second.Records) != 1 || second.Records[0].Line != "beta gamma" {
		t.Fatalf("second batch records = %+v, want beta gamma", second.Records)
	}
	if second.Records[0].Offset != 6 || second.EndOffset != 17 {
		t.Fatalf("second span = offset %d end %d, want 6 and 17", second.Records[0].Offset, second.EndOffset)
	}
}

func TestReadBatchHonoursByteLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "aaa\nbbb\nccc\n")

	cfg := testTailConfig()
	cfg.MaxBatchBytes = 10
	c := impl.NewLogTailCheckpoint(cfg)
	h := discoverLog(t, c, path)

	first, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("first ReadBatch failed: %v", err)
	}
	if len(first.Records) != 2 || first.Bytes != 8 || first.EndOffset != 8 {
		t.Fatalf("limited batch = %+v, want 2 records, 8 bytes, end 8", first)
	}
	second, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("second ReadBatch failed: %v", err)
	}
	if len(second.Records) != 1 || second.Records[0].Line != "ccc" || second.EndOffset != 12 {
		t.Fatalf("second batch = %+v, want ccc ending at 12", second)
	}
}

func TestReadBatchRejectsOversizedLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "0123456789\n")

	cfg := testTailConfig()
	cfg.MaxBatchBytes = 8
	c := impl.NewLogTailCheckpoint(cfg)
	h := discoverLog(t, c, path)

	if _, err := c.ReadBatch(h.ID); !errors.Is(err, impl.ErrLineTooLong) {
		t.Fatalf("ReadBatch error = %v, want ErrLineTooLong", err)
	}
	if pending, err := c.Pending(h.ID); err != nil || pending != 11 {
		t.Fatalf("Pending after oversized line = %d/%v, want 11/nil", pending, err)
	}
	if stats := c.Stats(); stats.Records != 0 {
		t.Fatalf("records = %d, want none reported", stats.Records)
	}
}

func TestCommitAdvancesCommittedOffset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "aa\nbb\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)
	b, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch failed: %v", err)
	}
	pending, err := c.Pending(h.ID)
	if err != nil || pending != 6 {
		t.Fatalf("Pending before commit = %d/%v, want 6/nil", pending, err)
	}
	if err := c.Commit(b.ID); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	pending, err = c.Pending(h.ID)
	if err != nil || pending != 0 {
		t.Fatalf("Pending after commit = %d/%v, want 0/nil", pending, err)
	}
	reopened, err := c.Reopen(h.ID)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	if reopened.CommittedOffset != 6 {
		t.Fatalf("committed offset = %d, want 6", reopened.CommittedOffset)
	}
	if stats := c.Stats(); stats.CommittedBytes != 6 {
		t.Fatalf("CommittedBytes = %d, want 6", stats.CommittedBytes)
	}
}

func TestDuplicateCommitDoesNotAdvanceTwice(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "aa\nbb\ncc\n")

	cfg := testTailConfig()
	cfg.MaxBatchBytes = 6
	c := impl.NewLogTailCheckpoint(cfg)
	h := discoverLog(t, c, path)

	first, err := c.ReadBatch(h.ID)
	if err != nil || len(first.Records) != 2 {
		t.Fatalf("first batch = %+v/%v, want two records", first, err)
	}
	if err := c.Commit(first.ID); err != nil {
		t.Fatalf("first commit failed: %v", err)
	}
	second, err := c.ReadBatch(h.ID)
	if err != nil || len(second.Records) != 1 {
		t.Fatalf("second batch = %+v/%v, want one record", second, err)
	}
	if err := c.Commit(second.ID); err != nil {
		t.Fatalf("second commit failed: %v", err)
	}
	if err := c.Commit(first.ID); err != nil {
		t.Fatalf("repeated commit should be idempotent: %v", err)
	}
	if stats := c.Stats(); stats.CommittedBytes != 9 {
		t.Fatalf("CommittedBytes = %d, want 9 after repeated commit", stats.CommittedBytes)
	}
}

func TestReopenRereadsUncommittedBatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "x\ny\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)
	if _, err := c.ReadBatch(h.ID); err != nil {
		t.Fatalf("ReadBatch failed: %v", err)
	}
	if _, err := c.Reopen(h.ID); err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	again, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("reread failed: %v", err)
	}
	if len(again.Records) != 2 || again.Records[0].Line != "x" || again.Records[1].Line != "y" {
		t.Fatalf("reread records = %+v, want x and y again", again.Records)
	}
	if again.StartOffset != 0 {
		t.Fatalf("reread start = %d, want 0", again.StartOffset)
	}
}

func TestRotationOpensNewIdentityFromStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "old\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)
	b, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch failed: %v", err)
	}
	if err := c.Commit(b.ID); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatalf("rename rotated file: %v", err)
	}
	writeLogFile(t, path, "fresh\n")
	reopened, err := c.Reopen(h.ID)
	if err != nil {
		t.Fatalf("Reopen after rotation failed: %v", err)
	}
	if reopened.Identity == h.Identity {
		t.Fatalf("identity unchanged after rotation: %+v", reopened.Identity)
	}
	if reopened.CommittedOffset != 0 {
		t.Fatalf("committed offset = %d, want 0 after rotation", reopened.CommittedOffset)
	}
	next, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch after rotation failed: %v", err)
	}
	if len(next.Records) != 1 || next.Records[0].Line != "fresh" {
		t.Fatalf("records after rotation = %+v, want fresh", next.Records)
	}
	if stats := c.Stats(); stats.Resets == 0 {
		t.Fatalf("Resets = 0, want rotation counted")
	}
}

func TestTruncationResetsOffsetByFingerprint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "abcdefgh\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)
	b, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch failed: %v", err)
	}
	if err := c.Commit(b.ID); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	writeLogFile(t, path, "xy\n")
	reopened, err := c.Reopen(h.ID)
	if err != nil {
		t.Fatalf("Reopen after truncation failed: %v", err)
	}
	if reopened.CommittedOffset != 0 {
		t.Fatalf("committed offset = %d, want 0 after truncation", reopened.CommittedOffset)
	}
	if reopened.Identity.Inode != h.Identity.Inode {
		t.Fatalf("inode changed unexpectedly: %+v vs %+v", reopened.Identity, h.Identity)
	}
	next, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch after truncation failed: %v", err)
	}
	if len(next.Records) != 1 || next.Records[0].Line != "xy" {
		t.Fatalf("records after truncation = %+v, want xy", next.Records)
	}
}

func TestOpenFileLimitAndCloseReleaseSlot(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.log")
	second := filepath.Join(dir, "b.log")
	writeLogFile(t, first, "a\n")
	writeLogFile(t, second, "b\n")

	cfg := testTailConfig()
	cfg.MaxOpenFiles = 1
	c := impl.NewLogTailCheckpoint(cfg)
	h := discoverLog(t, c, first)

	if _, err := c.Discover(second); !errors.Is(err, impl.ErrTooManyFiles) {
		t.Fatalf("second Discover error = %v, want ErrTooManyFiles", err)
	}
	if err := c.Close(h.ID); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := c.Discover(second); err != nil {
		t.Fatalf("Discover after Close failed: %v", err)
	}
	if stats := c.Stats(); stats.OpenFiles != 1 {
		t.Fatalf("OpenFiles = %d, want 1", stats.OpenFiles)
	}
}

func TestConcurrentCommitAdvancesOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "a\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)
	b, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- c.Commit(b.ID)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Commit failed: %v", err)
		}
	}
	if stats := c.Stats(); stats.CommittedBytes != 2 {
		t.Fatalf("CommittedBytes = %d, want 2", stats.CommittedBytes)
	}
	if pending, err := c.Pending(h.ID); err != nil || pending != 0 {
		t.Fatalf("Pending = %d/%v, want 0/nil", pending, err)
	}
}

func TestSnapshotRestoreResumesCommittedOffset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "one\ntwo\nthree\n")

	cfg := testTailConfig()
	cfg.MaxBatchBytes = 8
	c := impl.NewLogTailCheckpoint(cfg)
	h := discoverLog(t, c, path)
	first, err := c.ReadBatch(h.ID)
	if err != nil || len(first.Records) != 2 {
		t.Fatalf("first batch = %+v/%v, want two records", first, err)
	}
	if err := c.Commit(first.ID); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	snap, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewLogTailCheckpoint(cfg)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	pending, err := restored.Pending(h.ID)
	if err != nil || pending != 6 {
		t.Fatalf("Pending after restore = %d/%v, want 6/nil", pending, err)
	}
	next, err := restored.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch after restore failed: %v", err)
	}
	if len(next.Records) != 1 || next.Records[0].Line != "three" {
		t.Fatalf("records after restore = %+v, want three", next.Records)
	}
}

func TestRestoreRejectsBadSnapshotAndKeepsLedger(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLogFile(t, path, "q\n")

	c := impl.NewLogTailCheckpoint(testTailConfig())
	h := discoverLog(t, c, path)

	if err := c.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	if handles := c.Handles(); len(handles) != 1 {
		t.Fatalf("Handles after failed restore = %d, want 1", len(handles))
	}
	b, err := c.ReadBatch(h.ID)
	if err != nil {
		t.Fatalf("ReadBatch after failed restore failed: %v", err)
	}
	if len(b.Records) != 1 || b.Records[0].Line != "q" {
		t.Fatalf("records = %+v, want q", b.Records)
	}
}

func TestUnknownHandleBatchAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	c := impl.NewLogTailCheckpoint(testTailConfig())

	if _, err := c.Discover(filepath.Join(dir, "absent.log")); !errors.Is(err, impl.ErrFileNotFound) {
		t.Fatalf("Discover missing file error = %v, want ErrFileNotFound", err)
	}
	if _, err := c.ReadBatch("no-such-handle"); !errors.Is(err, impl.ErrUnknownHandle) {
		t.Fatalf("ReadBatch unknown handle error = %v, want ErrUnknownHandle", err)
	}
	if err := c.Commit("no-such-batch"); !errors.Is(err, impl.ErrUnknownBatch) {
		t.Fatalf("Commit unknown batch error = %v, want ErrUnknownBatch", err)
	}
}
