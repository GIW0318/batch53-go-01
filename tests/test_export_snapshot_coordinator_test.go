package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-data-analysis2-04"
)

func newCoordinator(cfg impl.CoordinatorConfig) *impl.ExportSnapshotCoordinator {
	c := impl.NewExportSnapshotCoordinator(cfg)
	c.SetNow(time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	return c
}

func mustAdvance(t *testing.T, c *impl.ExportSnapshotCoordinator, version int64) {
	t.Helper()
	if err := c.AdvanceVersion(version); err != nil {
		t.Fatalf("AdvanceVersion(%d) failed: %v", version, err)
	}
}

func mustRegisterShard(t *testing.T, c *impl.ExportSnapshotCoordinator, id string, version int64, payload string) {
	t.Helper()
	if err := c.RegisterShard(id, version, []byte(payload)); err != nil {
		t.Fatalf("RegisterShard(%q) failed: %v", id, err)
	}
}

func mustBegin(t *testing.T, c *impl.ExportSnapshotCoordinator, exportID string, shards []string) impl.ExportSession {
	t.Helper()
	sess, err := c.Begin(exportID, shards)
	if err != nil {
		t.Fatalf("Begin(%q) failed: %v", exportID, err)
	}
	return sess
}

func mustPin(t *testing.T, c *impl.ExportSnapshotCoordinator, exportID, shardID string) {
	t.Helper()
	if err := c.PinShard(exportID, shardID); err != nil {
		t.Fatalf("PinShard(%s,%s) failed: %v", exportID, shardID, err)
	}
}

func TestRegisterShardValidatesDeclaration(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})

	if err := c.RegisterShard("  ", 1, []byte("x")); !errors.Is(err, impl.ErrInvalidShard) {
		t.Fatalf("blank shard error = %v, want ErrInvalidShard", err)
	}
	if err := c.RegisterShard("s1", 0, []byte("x")); !errors.Is(err, impl.ErrInvalidShard) {
		t.Fatalf("zero version error = %v, want ErrInvalidShard", err)
	}
	if err := c.RegisterShard("s1", 1, []byte("x")); err != nil {
		t.Fatalf("RegisterShard failed: %v", err)
	}
	if err := c.RegisterShard("s1", 1, []byte("y")); !errors.Is(err, impl.ErrDuplicateShardID) {
		t.Fatalf("duplicate shard error = %v, want ErrDuplicateShardID", err)
	}
}

func TestBeginCapturesCurrentVersion(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 7)
	if got := c.CurrentVersion(); got != 7 {
		t.Fatalf("CurrentVersion = %d, want 7", got)
	}
	mustRegisterShard(t, c, "s1", 7, "abc")
	mustRegisterShard(t, c, "s2", 7, "de")

	sess := mustBegin(t, c, "exp-1", []string{"s1", "s2"})
	if sess.Version != 7 || sess.State != impl.StateOpen {
		t.Fatalf("session = %+v, want version 7 open", sess)
	}
	if len(sess.Shards) != 2 || sess.Shards[0] != "s1" || sess.Shards[1] != "s2" {
		t.Fatalf("session shards = %v, want [s1 s2]", sess.Shards)
	}
	if len(sess.Pinned) != 0 || sess.Bytes != 0 || sess.Reads != 0 {
		t.Fatalf("fresh session counters = %+v", sess)
	}
}

func TestBeginValidatesExportIDAndShards(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 3)
	mustRegisterShard(t, c, "s1", 3, "abc")

	if _, err := c.Begin("  ", []string{"s1"}); !errors.Is(err, impl.ErrInvalidExportID) {
		t.Fatalf("blank export id error = %v, want ErrInvalidExportID", err)
	}
	if _, err := c.Begin("exp-1", nil); !errors.Is(err, impl.ErrNoShards) {
		t.Fatalf("empty shard list error = %v, want ErrNoShards", err)
	}
	if _, err := c.Begin("exp-1", []string{"s1", "s1"}); !errors.Is(err, impl.ErrDuplicateShard) {
		t.Fatalf("duplicate shard error = %v, want ErrDuplicateShard", err)
	}
	if _, err := c.Begin("exp-1", []string{"s1", "s9"}); !errors.Is(err, impl.ErrUnknownShard) {
		t.Fatalf("unknown shard error = %v, want ErrUnknownShard", err)
	}
}

func TestBeginEnforcesShardLimit(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{MaxShardsPerExport: 2})
	mustAdvance(t, c, 4)
	mustRegisterShard(t, c, "s1", 4, "a")
	mustRegisterShard(t, c, "s2", 4, "b")
	mustRegisterShard(t, c, "s3", 4, "c")

	if _, err := c.Begin("exp-1", []string{"s1", "s2", "s3"}); !errors.Is(err, impl.ErrShardLimit) {
		t.Fatalf("shard limit error = %v, want ErrShardLimit", err)
	}
}

func TestBeginEnforcesConcurrentExportLimit(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{MaxConcurrentExports: 2})
	mustAdvance(t, c, 5)
	mustRegisterShard(t, c, "s1", 5, "a")

	mustBegin(t, c, "exp-1", []string{"s1"})
	mustBegin(t, c, "exp-2", []string{"s1"})
	if _, err := c.Begin("exp-3", []string{"s1"}); !errors.Is(err, impl.ErrExportLimit) {
		t.Fatalf("export limit error = %v, want ErrExportLimit", err)
	}
}

func TestPinShardRejectsUnrequestedShard(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 6)
	mustRegisterShard(t, c, "s1", 6, "a")
	mustRegisterShard(t, c, "s2", 6, "b")
	mustBegin(t, c, "exp-1", []string{"s1"})

	if err := c.PinShard("exp-1", "s2"); !errors.Is(err, impl.ErrUnknownShard) {
		t.Fatalf("unrequested shard error = %v, want ErrUnknownShard", err)
	}
	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if sess.State != impl.StateOpen || len(sess.Pinned) != 0 {
		t.Fatalf("session after rejected pin = %+v, want open with no pins", sess)
	}
}

func TestPinShardVersionMismatchAbortsSession(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 7)
	mustRegisterShard(t, c, "s1", 7, "a")
	mustRegisterShard(t, c, "s2", 6, "b")
	mustBegin(t, c, "exp-1", []string{"s1", "s2"})

	mustPin(t, c, "exp-1", "s1")
	if err := c.PinShard("exp-1", "s2"); !errors.Is(err, impl.ErrShardVersionMismatch) {
		t.Fatalf("version mismatch error = %v, want ErrShardVersionMismatch", err)
	}
	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if sess.State != impl.StateAborted {
		t.Fatalf("session state = %q, want aborted", sess.State)
	}
	if err := c.PinShard("exp-1", "s1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("pin after abort error = %v, want ErrSessionClosed", err)
	}
}

func TestPinShardIsIdempotent(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 8)
	mustRegisterShard(t, c, "s1", 8, "a")
	mustBegin(t, c, "exp-1", []string{"s1"})

	mustPin(t, c, "exp-1", "s1")
	mustPin(t, c, "exp-1", "s1")
	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if len(sess.Pinned) != 1 || sess.Pinned[0] != "s1" {
		t.Fatalf("pinned list = %v, want [s1]", sess.Pinned)
	}
}

func TestReadShardRequiresPin(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 9)
	mustRegisterShard(t, c, "s1", 9, "abcd")
	mustBegin(t, c, "exp-1", []string{"s1"})

	if _, err := c.ReadShard("exp-1", "s1"); !errors.Is(err, impl.ErrNotPinned) {
		t.Fatalf("unpinned read error = %v, want ErrNotPinned", err)
	}
}

func TestReadShardPagesThroughPayload(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{PageSize: 4})
	mustAdvance(t, c, 10)
	mustRegisterShard(t, c, "s1", 10, "0123456789")
	mustBegin(t, c, "exp-1", []string{"s1"})
	mustPin(t, c, "exp-1", "s1")

	wantOffsets := []int64{0, 4, 8}
	wantData := []string{"0123", "4567", "89"}
	wantDone := []bool{false, false, true}
	for i := 0; i < 3; i++ {
		chunk, err := c.ReadShard("exp-1", "s1")
		if err != nil {
			t.Fatalf("ReadShard %d failed: %v", i, err)
		}
		if chunk.Offset != wantOffsets[i] || string(chunk.Data) != wantData[i] || chunk.Done != wantDone[i] {
			t.Fatalf("chunk %d = %+v, want offset %d data %q done %v", i, chunk, wantOffsets[i], wantData[i], wantDone[i])
		}
		if chunk.Shard != "s1" || chunk.ExportID != "exp-1" {
			t.Fatalf("chunk %d binding = %+v", i, chunk)
		}
	}

	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if sess.Reads != 3 || sess.Bytes != 10 {
		t.Fatalf("session counters = reads %d bytes %d, want 3/10", sess.Reads, sess.Bytes)
	}
	if _, err := c.ReadShard("exp-1", "s1"); !errors.Is(err, impl.ErrShardExhausted) {
		t.Fatalf("exhausted read error = %v, want ErrShardExhausted", err)
	}
}

func TestReadShardEnforcesByteBudget(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{PageSize: 4, MaxBytesPerExport: 5})
	mustAdvance(t, c, 11)
	mustRegisterShard(t, c, "s1", 11, "0123456789")
	mustBegin(t, c, "exp-1", []string{"s1"})
	mustPin(t, c, "exp-1", "s1")

	if _, err := c.ReadShard("exp-1", "s1"); err != nil {
		t.Fatalf("first read failed: %v", err)
	}
	if _, err := c.ReadShard("exp-1", "s1"); !errors.Is(err, impl.ErrByteLimit) {
		t.Fatalf("over budget read error = %v, want ErrByteLimit", err)
	}
	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if sess.Bytes != 4 || sess.State != impl.StateOpen {
		t.Fatalf("session after byte limit = %+v, want open with 4 bytes", sess)
	}
}

func TestCommitRequiresAllShardsPinned(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 12)
	mustRegisterShard(t, c, "s1", 12, "a")
	mustRegisterShard(t, c, "s2", 12, "b")
	mustBegin(t, c, "exp-1", []string{"s1", "s2"})
	mustPin(t, c, "exp-1", "s1")

	if _, err := c.Commit("exp-1"); !errors.Is(err, impl.ErrIncomplete) {
		t.Fatalf("incomplete commit error = %v, want ErrIncomplete", err)
	}
	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if sess.State != impl.StateOpen {
		t.Fatalf("session after incomplete commit = %q, want open", sess.State)
	}
}

func TestCommitWritesManifestAndClosesSession(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 13)
	mustRegisterShard(t, c, "s1", 13, "abcd")
	mustRegisterShard(t, c, "s2", 13, "ef")
	mustBegin(t, c, "exp-1", []string{"s1", "s2"})
	mustPin(t, c, "exp-1", "s1")
	mustPin(t, c, "exp-1", "s2")

	if _, err := c.ReadShard("exp-1", "s1"); err != nil {
		t.Fatalf("ReadShard failed: %v", err)
	}
	manifest, err := c.Commit("exp-1")
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if manifest.ExportID != "exp-1" || manifest.Version != 13 || manifest.Bytes != 4 {
		t.Fatalf("manifest = %+v, want exp-1 version 13 bytes 4", manifest)
	}
	if len(manifest.Shards) != 2 || manifest.Shards[0] != "s1" || manifest.Shards[1] != "s2" {
		t.Fatalf("manifest shards = %v, want [s1 s2]", manifest.Shards)
	}

	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if sess.State != impl.StateCommitted {
		t.Fatalf("session state = %q, want committed", sess.State)
	}
	if _, err := c.ReadShard("exp-1", "s1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("read after commit error = %v, want ErrSessionClosed", err)
	}
	stored, ok := c.ManifestOf("exp-1")
	if !ok || stored.Bytes != 4 || stored.Version != 13 {
		t.Fatalf("stored manifest = %+v ok=%v", stored, ok)
	}
}

func TestAbortClosesSession(t *testing.T) {
	c := newCoordinator(impl.CoordinatorConfig{})
	mustAdvance(t, c, 14)
	mustRegisterShard(t, c, "s1", 14, "a")
	mustBegin(t, c, "exp-1", []string{"s1"})

	if err := c.Abort("exp-1"); err != nil {
		t.Fatalf("Abort failed: %v", err)
	}
	sess, err := c.Status("exp-1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if sess.State != impl.StateAborted {
		t.Fatalf("session state = %q, want aborted", sess.State)
	}
	if err := c.PinShard("exp-1", "s1"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("pin after abort error = %v, want ErrSessionClosed", err)
	}
	if err := c.Abort("exp-1"); !errors.Is(err, impl.ErrAlreadyAborted) {
		t.Fatalf("second abort error = %v, want ErrAlreadyAborted", err)
	}
}

func TestSnapshotRestoreResumesOpenSession(t *testing.T) {
	cfg := impl.CoordinatorConfig{MaxShardsPerExport: 4, PageSize: 8}
	c := newCoordinator(cfg)
	mustAdvance(t, c, 5)
	mustRegisterShard(t, c, "s1", 5, "abcd")
	mustRegisterShard(t, c, "s2", 5, "efgh")
	mustBegin(t, c, "exp-1", []string{"s1", "s2"})
	mustPin(t, c, "exp-1", "s1")

	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newCoordinator(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	sess, err := restored.Status("exp-1")
	if err != nil {
		t.Fatalf("Status after restore failed: %v", err)
	}
	if sess.State != impl.StateOpen || len(sess.Pinned) != 1 || sess.Pinned[0] != "s1" {
		t.Fatalf("restored session = %+v, want open with s1 pinned", sess)
	}
	mustPin(t, restored, "exp-1", "s2")
	manifest, err := restored.Commit("exp-1")
	if err != nil {
		t.Fatalf("Commit after restore failed: %v", err)
	}
	if manifest.Version != 5 || len(manifest.Shards) != 2 {
		t.Fatalf("manifest after restore = %+v, want version 5 with 2 shards", manifest)
	}
}
