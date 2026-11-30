package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other2-04"
)

var launcherBase = time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)

func newLauncher(cfg impl.HandoffConfig) *impl.LauncherUpdateHandoff {
	l := impl.NewLauncherUpdateHandoff(cfg)
	l.SetNow(launcherBase)
	return l
}

func testRelease(version string, sizes ...int) impl.Release {
	chunks := make([]impl.ChunkSpec, len(sizes))
	for i, size := range sizes {
		chunks[i] = impl.ChunkSpec{Index: i, Size: size, Hash: fmt.Sprintf("hash-%s-%d", version, i)}
	}
	return impl.Release{Version: version, Chunks: chunks, Signature: impl.ComputeSignature(version, chunks)}
}

func mustPublish(t *testing.T, l *impl.LauncherUpdateHandoff, rel impl.Release) {
	t.Helper()
	if err := l.Publish(rel); err != nil {
		t.Fatalf("Publish(%s) failed: %v", rel.Version, err)
	}
}

func mustPlan(t *testing.T, l *impl.LauncherUpdateHandoff, current string) impl.Plan {
	t.Helper()
	p, err := l.Check(current)
	if err != nil {
		t.Fatalf("Check(%s) failed: %v", current, err)
	}
	return p
}

func mustDownload(t *testing.T, l *impl.LauncherUpdateHandoff, planID string) {
	t.Helper()
	if err := l.Download(planID); err != nil {
		t.Fatalf("Download(%s) failed: %v", planID, err)
	}
}

func mustVerify(t *testing.T, l *impl.LauncherUpdateHandoff, planID string) {
	t.Helper()
	ok, err := l.Verify(planID)
	if err != nil {
		t.Fatalf("Verify(%s) failed: %v", planID, err)
	}
	if !ok {
		t.Fatalf("Verify(%s) = false, want true", planID)
	}
}

func mustStage(t *testing.T, l *impl.LauncherUpdateHandoff, planID string) {
	t.Helper()
	if err := l.Stage(planID); err != nil {
		t.Fatalf("Stage(%s) failed: %v", planID, err)
	}
}

func mustCommit(t *testing.T, l *impl.LauncherUpdateHandoff, planID string) {
	t.Helper()
	if err := l.Commit(planID); err != nil {
		t.Fatalf("Commit(%s) failed: %v", planID, err)
	}
}

func mustState(t *testing.T, l *impl.LauncherUpdateHandoff) impl.LauncherState {
	t.Helper()
	st, err := l.State()
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	return st
}

func mustPlanRecord(t *testing.T, l *impl.LauncherUpdateHandoff, planID string) impl.Plan {
	t.Helper()
	p, ok := l.Plan(planID)
	if !ok {
		t.Fatalf("Plan(%s) missing", planID)
	}
	return p
}

func TestPublishValidatesReleaseFields(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})

	if err := l.Publish(impl.Release{Version: "  ", Chunks: []impl.ChunkSpec{{Index: 0, Size: 10, Hash: "h"}}}); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("blank version error = %v, want ErrInvalidVersion", err)
	}
	if err := l.Publish(impl.Release{Version: "1.0.0"}); !errors.Is(err, impl.ErrInvalidChunk) {
		t.Fatalf("empty chunk table error = %v, want ErrInvalidChunk", err)
	}
	if err := l.Publish(impl.Release{Version: "1.0.0", Chunks: []impl.ChunkSpec{{Index: 0, Size: 10, Hash: "a"}, {Index: 2, Size: 10, Hash: "b"}}}); !errors.Is(err, impl.ErrInvalidChunk) {
		t.Fatalf("chunk gap error = %v, want ErrInvalidChunk", err)
	}
	if err := l.Publish(impl.Release{Version: "1.0.0", Chunks: []impl.ChunkSpec{{Index: 0, Size: 10, Hash: "a"}, {Index: 0, Size: 10, Hash: "b"}}}); !errors.Is(err, impl.ErrInvalidChunk) {
		t.Fatalf("duplicate chunk index error = %v, want ErrInvalidChunk", err)
	}
	if err := l.Publish(impl.Release{Version: "1.0.0", Chunks: []impl.ChunkSpec{{Index: 0, Size: 0, Hash: "a"}}}); !errors.Is(err, impl.ErrInvalidChunk) {
		t.Fatalf("zero size chunk error = %v, want ErrInvalidChunk", err)
	}
	if err := l.Publish(impl.Release{Version: "1.0.0", Chunks: []impl.ChunkSpec{{Index: 0, Size: 10, Hash: " "}}}); !errors.Is(err, impl.ErrInvalidChunk) {
		t.Fatalf("blank chunk hash error = %v, want ErrInvalidChunk", err)
	}

	mustPublish(t, l, testRelease("1.0.0", 10))
	if err := l.Publish(testRelease(" 1.0.0 ", 10)); !errors.Is(err, impl.ErrVersionExists) {
		t.Fatalf("duplicate version error = %v, want ErrVersionExists", err)
	}
}

func TestPublishEnforcesVersionAndChunkLimits(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{MaxVersions: 2, MaxChunksPerRelease: 2})

	if err := l.Publish(testRelease("1.0.0", 10, 20, 30)); !errors.Is(err, impl.ErrChunkLimit) {
		t.Fatalf("chunk limit error = %v, want ErrChunkLimit", err)
	}
	mustPublish(t, l, testRelease("1.0.0", 10, 20))
	mustPublish(t, l, testRelease("2.0.0", 30))
	if err := l.Publish(testRelease("3.0.0", 40)); !errors.Is(err, impl.ErrVersionLimit) {
		t.Fatalf("version limit error = %v, want ErrVersionLimit", err)
	}
	versions := l.Versions()
	if len(versions) != 2 || versions[0] != "1.0.0" || versions[1] != "2.0.0" {
		t.Fatalf("Versions() = %v, want [1.0.0 2.0.0]", versions)
	}
}

func TestCheckRejectsUnknownVersionAndReportsUpToDate(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})

	if _, err := l.Check("  "); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("blank current error = %v, want ErrInvalidVersion", err)
	}
	if _, err := l.Check("9.9.9"); !errors.Is(err, impl.ErrUnknownVersion) {
		t.Fatalf("unknown current error = %v, want ErrUnknownVersion", err)
	}
	mustPublish(t, l, testRelease("1.0.0", 10))
	p := mustPlan(t, l, "1.0.0")
	if !p.UpToDate || p.State != impl.PlanUpToDate {
		t.Fatalf("up to date plan = %+v", p)
	}
	if p.FromVersion != "1.0.0" || p.ToVersion != "1.0.0" {
		t.Fatalf("up to date versions = %s -> %s", p.FromVersion, p.ToVersion)
	}
}

func TestCheckBuildsStablePlan(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 100, 200))
	mustPublish(t, l, testRelease("2.0.0", 50, 60, 70))

	p := mustPlan(t, l, "1.0.0")
	if p.ID == "" {
		t.Fatal("plan id is empty")
	}
	if p.FromVersion != "1.0.0" || p.ToVersion != "2.0.0" {
		t.Fatalf("plan versions = %s -> %s", p.FromVersion, p.ToVersion)
	}
	if p.ChunkCount != 3 || p.TotalBytes != 180 {
		t.Fatalf("plan chunks = %d bytes = %d, want 3/180", p.ChunkCount, p.TotalBytes)
	}
	if p.State != impl.PlanAvailable || p.UpToDate {
		t.Fatalf("plan state = %s upToDate = %v", p.State, p.UpToDate)
	}
	again := mustPlan(t, l, "1.0.0")
	if again.ID != p.ID {
		t.Fatalf("repeated Check returned %s, want %s", again.ID, p.ID)
	}
}

func TestCheckEnforcesPlanLimit(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{MaxPlans: 1})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 10))
	mustPublish(t, l, testRelease("3.0.0", 10))

	if _, err := l.Check("1.0.0"); err != nil {
		t.Fatalf("first Check failed: %v", err)
	}
	if _, err := l.Check("2.0.0"); !errors.Is(err, impl.ErrPlanLimit) {
		t.Fatalf("second Check error = %v, want ErrPlanLimit", err)
	}
}

func TestDownloadAdvancesChunkProgress(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20, 30))
	p := mustPlan(t, l, "1.0.0")

	mustDownload(t, l, p.ID)
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanDownloaded {
		t.Fatalf("plan state = %s, want downloaded", got.State)
	}
	chunks, err := l.Chunks(p.ID)
	if err != nil {
		t.Fatalf("Chunks failed: %v", err)
	}
	if len(chunks) != 2 {
		t.Fatalf("chunk progress entries = %d, want 2", len(chunks))
	}
	wantSizes := []int{20, 30}
	for i, chunk := range chunks {
		if chunk.Index != i || chunk.Size != wantSizes[i] {
			t.Fatalf("chunk[%d] = %+v, want index %d size %d", i, chunk, i, wantSizes[i])
		}
		if !chunk.Downloaded || chunk.Fetches != 1 {
			t.Fatalf("chunk[%d] = %+v, want downloaded once", i, chunk)
		}
	}

	if err := l.Download("no-such-plan"); !errors.Is(err, impl.ErrUnknownPlan) {
		t.Fatalf("unknown plan error = %v, want ErrUnknownPlan", err)
	}
	if err := l.Download("  "); !errors.Is(err, impl.ErrUnknownPlan) {
		t.Fatalf("blank plan error = %v, want ErrUnknownPlan", err)
	}
}

func TestVerifyDetectsSignatureMismatch(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20, 30))

	p := mustPlan(t, l, "1.0.0")
	if _, err := l.Verify(p.ID); !errors.Is(err, impl.ErrNotDownloaded) {
		t.Fatalf("verify before download error = %v, want ErrNotDownloaded", err)
	}
	mustDownload(t, l, p.ID)
	mustVerify(t, l, p.ID)
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanVerified {
		t.Fatalf("plan state = %s, want verified", got.State)
	}

	bad := testRelease("3.0.0", 40)
	bad.Signature = "corrupted-signature"
	mustPublish(t, l, bad)
	badPlan := mustPlan(t, l, "2.0.0")
	mustDownload(t, l, badPlan.ID)
	ok, err := l.Verify(badPlan.ID)
	if err != nil {
		t.Fatalf("Verify(bad) failed: %v", err)
	}
	if ok {
		t.Fatal("Verify accepted a mismatched signature")
	}
	if got := mustPlanRecord(t, l, badPlan.ID); got.State != impl.PlanDownloaded {
		t.Fatalf("plan state after bad verify = %s, want downloaded", got.State)
	}
	if err := l.Stage(badPlan.ID); !errors.Is(err, impl.ErrNotVerified) {
		t.Fatalf("stage after bad verify error = %v, want ErrNotVerified", err)
	}
	if err := l.Commit(badPlan.ID); !errors.Is(err, impl.ErrNotStaged) {
		t.Fatalf("commit after bad verify error = %v, want ErrNotStaged", err)
	}
}

func TestStageRequiresVerified(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20))
	p := mustPlan(t, l, "1.0.0")
	mustDownload(t, l, p.ID)

	if err := l.Stage(p.ID); !errors.Is(err, impl.ErrNotVerified) {
		t.Fatalf("stage before verify error = %v, want ErrNotVerified", err)
	}
	mustVerify(t, l, p.ID)
	mustStage(t, l, p.ID)
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanStaged {
		t.Fatalf("plan state = %s, want staged", got.State)
	}
	if err := l.Stage(p.ID); err != nil {
		t.Fatalf("repeated Stage failed: %v", err)
	}
}

func TestCommitSwitchesVersionWhenClientIdle(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20))
	p := mustPlan(t, l, "1.0.0")
	mustDownload(t, l, p.ID)
	mustVerify(t, l, p.ID)
	mustStage(t, l, p.ID)

	mustCommit(t, l, p.ID)
	st := mustState(t, l)
	if st.CurrentVersion != "2.0.0" || st.PendingRestart {
		t.Fatalf("state after commit = %+v, want current 2.0.0 without pending restart", st)
	}
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanCommitted {
		t.Fatalf("plan state = %s, want committed", got.State)
	}
	if err := l.Commit(p.ID); !errors.Is(err, impl.ErrAlreadyCommitted) {
		t.Fatalf("repeated commit error = %v, want ErrAlreadyCommitted", err)
	}
}

func TestCommitDefersSwitchWhileClientRunning(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20))
	p := mustPlan(t, l, "1.0.0")
	mustDownload(t, l, p.ID)
	mustVerify(t, l, p.ID)
	mustStage(t, l, p.ID)

	if err := l.SetClientRunning(true); err != nil {
		t.Fatalf("SetClientRunning(true) failed: %v", err)
	}
	mustCommit(t, l, p.ID)
	st := mustState(t, l)
	if st.CurrentVersion != "1.0.0" || !st.PendingRestart || st.PendingVersion != "2.0.0" {
		t.Fatalf("state while client running = %+v", st)
	}
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanPendingRestart {
		t.Fatalf("plan state = %s, want pending_restart", got.State)
	}
	if err := l.Commit(p.ID); !errors.Is(err, impl.ErrAlreadyCommitted) {
		t.Fatalf("second commit error = %v, want ErrAlreadyCommitted", err)
	}

	if err := l.SetClientRunning(false); err != nil {
		t.Fatalf("SetClientRunning(false) failed: %v", err)
	}
	st = mustState(t, l)
	if st.CurrentVersion != "2.0.0" || st.PendingRestart || st.PendingVersion != "" {
		t.Fatalf("state after client exit = %+v", st)
	}
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanCommitted {
		t.Fatalf("plan state after handoff = %s, want committed", got.State)
	}
}

func TestConcurrentCommitSucceedsOnce(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20))
	p := mustPlan(t, l, "1.0.0")
	mustDownload(t, l, p.ID)
	mustVerify(t, l, p.ID)
	mustStage(t, l, p.ID)

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = l.Commit(p.ID)
		}(i)
	}
	wg.Wait()

	committed := 0
	for i, err := range errs {
		if err == nil {
			committed++
			continue
		}
		if !errors.Is(err, impl.ErrAlreadyCommitted) {
			t.Fatalf("commit %d error = %v, want ErrAlreadyCommitted", i, err)
		}
	}
	if committed != 1 {
		t.Fatalf("successful commits = %d, want 1", committed)
	}
	if st := mustState(t, l); st.CurrentVersion != "2.0.0" {
		t.Fatalf("current version = %s, want 2.0.0", st.CurrentVersion)
	}
}

func TestRollbackRestoresPreviousVersion(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20))
	p := mustPlan(t, l, "1.0.0")
	mustDownload(t, l, p.ID)
	mustVerify(t, l, p.ID)
	mustStage(t, l, p.ID)
	mustCommit(t, l, p.ID)

	if err := l.Rollback(p.ID); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if st := mustState(t, l); st.CurrentVersion != "1.0.0" {
		t.Fatalf("current version after rollback = %s, want 1.0.0", st.CurrentVersion)
	}
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanRolledBack {
		t.Fatalf("plan state = %s, want rolled_back", got.State)
	}
	if err := l.Rollback(p.ID); !errors.Is(err, impl.ErrNotCommitted) {
		t.Fatalf("repeated rollback error = %v, want ErrNotCommitted", err)
	}
}

func TestRollbackRequiresCommittedPlan(t *testing.T) {
	staged := newLauncher(impl.HandoffConfig{})
	mustPublish(t, staged, testRelease("1.0.0", 10))
	mustPublish(t, staged, testRelease("2.0.0", 20))
	p := mustPlan(t, staged, "1.0.0")
	mustDownload(t, staged, p.ID)
	mustVerify(t, staged, p.ID)
	mustStage(t, staged, p.ID)
	if err := staged.Rollback(p.ID); !errors.Is(err, impl.ErrNotCommitted) {
		t.Fatalf("rollback of staged plan error = %v, want ErrNotCommitted", err)
	}

	deferred := newLauncher(impl.HandoffConfig{})
	mustPublish(t, deferred, testRelease("1.0.0", 10))
	mustPublish(t, deferred, testRelease("2.0.0", 20))
	dp := mustPlan(t, deferred, "1.0.0")
	mustDownload(t, deferred, dp.ID)
	mustVerify(t, deferred, dp.ID)
	mustStage(t, deferred, dp.ID)
	if err := deferred.SetClientRunning(true); err != nil {
		t.Fatalf("SetClientRunning(true) failed: %v", err)
	}
	mustCommit(t, deferred, dp.ID)
	if err := deferred.Rollback(dp.ID); !errors.Is(err, impl.ErrNotCommitted) {
		t.Fatalf("rollback before handoff error = %v, want ErrNotCommitted", err)
	}
}

func TestSnapshotRestoreKeepsDownloadProgress(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20, 30))
	p := mustPlan(t, l, "1.0.0")
	mustDownload(t, l, p.ID)
	mustVerify(t, l, p.ID)

	snap, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newLauncher(impl.HandoffConfig{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := mustPlanRecord(t, restored, p.ID); got.State != impl.PlanVerified {
		t.Fatalf("restored plan state = %s, want verified", got.State)
	}
	chunks, err := restored.Chunks(p.ID)
	if err != nil {
		t.Fatalf("Chunks after restore failed: %v", err)
	}
	if len(chunks) != 2 || !chunks[0].Downloaded || !chunks[1].Downloaded {
		t.Fatalf("restored chunk progress = %+v", chunks)
	}
	mustStage(t, restored, p.ID)
	mustCommit(t, restored, p.ID)
	if st := mustState(t, restored); st.CurrentVersion != "2.0.0" {
		t.Fatalf("current version after restored commit = %s, want 2.0.0", st.CurrentVersion)
	}
}

func TestRestoreRejectsCorruptPayload(t *testing.T) {
	l := newLauncher(impl.HandoffConfig{})
	mustPublish(t, l, testRelease("1.0.0", 10))
	mustPublish(t, l, testRelease("2.0.0", 20))
	p := mustPlan(t, l, "1.0.0")
	mustDownload(t, l, p.ID)

	if err := l.Restore([]byte("{broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt payload error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil payload error = %v, want ErrBadSnapshot", err)
	}
	if got := mustPlanRecord(t, l, p.ID); got.State != impl.PlanDownloaded {
		t.Fatalf("failed restore damaged plan, state = %s", got.State)
	}
	chunks, err := l.Chunks(p.ID)
	if err != nil {
		t.Fatalf("Chunks after failed restore failed: %v", err)
	}
	if len(chunks) != 1 || !chunks[0].Downloaded {
		t.Fatalf("failed restore damaged chunk progress: %+v", chunks)
	}
}
