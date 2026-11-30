package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-data-crawl-05"
)

var (
	intakeBase = time.Date(2026, 11, 26, 7, 0, 0, 0, time.UTC)
	intakeDir  = "/drop/inbox"
	intakeMod  = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
)

func newIntake(t *testing.T) *impl.DropFolderIntake {
	t.Helper()
	d := impl.NewDropFolderIntake(impl.IntakeConfig{
		MaxDirs:       2,
		MaxBatchFiles: 3,
		StableWindow:  5 * time.Second,
		QuotaBytes:    100,
		MaxRetries:    2,
	})
	d.SetNow(intakeBase)
	return d
}

func intakePath(name string) string {
	return intakeDir + "/" + name
}

func intakeObs(path string, size int64) impl.FileObservation {
	return impl.FileObservation{Dir: intakeDir, Path: path, Size: size, ModTime: intakeMod}
}

func mustScan(t *testing.T, d *impl.DropFolderIntake, dir string, files []impl.FileObservation) impl.ScanResult {
	t.Helper()
	result, err := d.Scan(dir, files)
	if err != nil {
		t.Fatalf("Scan(%s) failed: %v", dir, err)
	}
	return result
}

func mustStableFile(t *testing.T, d *impl.DropFolderIntake, name string, size int64, start time.Time) impl.FileState {
	t.Helper()
	d.SetNow(start)
	if _, err := d.Scan(intakeDir, []impl.FileObservation{intakeObs(intakePath(name), size)}); err != nil {
		t.Fatalf("first scan of %s failed: %v", name, err)
	}
	d.SetNow(start.Add(5 * time.Second))
	if _, err := d.Scan(intakeDir, []impl.FileObservation{intakeObs(intakePath(name), size)}); err != nil {
		t.Fatalf("second scan of %s failed: %v", name, err)
	}
	state, err := d.Stabilize(intakePath(name))
	if err != nil {
		t.Fatalf("Stabilize(%s) failed: %v", name, err)
	}
	if state.Status != impl.FileStable {
		t.Fatalf("%s status = %q, want %q", name, state.Status, impl.FileStable)
	}
	return state
}

func TestScanRejectsBlankDirAndEscapingPaths(t *testing.T) {
	d := newIntake(t)

	if _, err := d.Scan("   ", nil); !errors.Is(err, impl.ErrInvalidDir) {
		t.Fatalf("blank dir error = %v, want ErrInvalidDir", err)
	}
	escaping := []impl.FileObservation{{Path: intakeDir + "/../secret.csv", Size: 10, ModTime: intakeMod}}
	if _, err := d.Scan(intakeDir, escaping); !errors.Is(err, impl.ErrPathEscape) {
		t.Fatalf("escaping path error = %v, want ErrPathEscape", err)
	}
	outside := []impl.FileObservation{{Path: "/other/place/a.csv", Size: 10, ModTime: intakeMod}}
	if _, err := d.Scan(intakeDir, outside); !errors.Is(err, impl.ErrPathEscape) {
		t.Fatalf("outside path error = %v, want ErrPathEscape", err)
	}
	if _, err := d.Query(intakePath("a.csv")); !errors.Is(err, impl.ErrFileNotFound) {
		t.Fatalf("query after rejected scans error = %v, want ErrFileNotFound", err)
	}
}

func TestScanEnforcesBatchLimit(t *testing.T) {
	d := newIntake(t)
	d.SetNow(intakeBase)

	files := make([]impl.FileObservation, 0, 4)
	for _, name := range []string{"a.csv", "b.csv", "c.csv", "d.csv"} {
		files = append(files, intakeObs(intakePath(name), 10))
	}
	if _, err := d.Scan(intakeDir, files); !errors.Is(err, impl.ErrBatchLimit) {
		t.Fatalf("batch limit error = %v, want ErrBatchLimit", err)
	}
	if _, err := d.Query(intakePath("a.csv")); !errors.Is(err, impl.ErrFileNotFound) {
		t.Fatalf("query after oversized batch error = %v, want ErrFileNotFound", err)
	}
}

func TestScanEnforcesDirLimit(t *testing.T) {
	d := newIntake(t)
	if _, err := d.Scan("/drop/a", nil); err != nil {
		t.Fatalf("scan dir a failed: %v", err)
	}
	if _, err := d.Scan("/drop/b", nil); err != nil {
		t.Fatalf("scan dir b failed: %v", err)
	}
	if _, err := d.Scan("/drop/c", nil); !errors.Is(err, impl.ErrDirLimit) {
		t.Fatalf("dir limit error = %v, want ErrDirLimit", err)
	}
}

func TestScanRecordsFirstObservation(t *testing.T) {
	d := newIntake(t)
	d.SetNow(intakeBase)

	result := mustScan(t, d, intakeDir, []impl.FileObservation{intakeObs(intakePath("a.csv"), 10)})
	if result.Observed != 1 || result.Updated != 0 || result.Stable != 0 {
		t.Fatalf("first scan result = %+v", result)
	}
	state, err := d.Query(intakePath("a.csv"))
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Status != impl.FileObserved || state.Size != 10 {
		t.Fatalf("state after first scan = %+v", state)
	}
	if !state.FirstSeen.Equal(intakeBase) || !state.LastSeen.Equal(intakeBase) {
		t.Fatalf("first/last seen = %v/%v, want %v", state.FirstSeen, state.LastSeen, intakeBase)
	}

	d.SetNow(intakeBase.Add(3 * time.Second))
	result = mustScan(t, d, intakeDir, []impl.FileObservation{intakeObs(intakePath("a.csv"), 10)})
	if result.Stable != 0 {
		t.Fatalf("stable before window = %d, want 0", result.Stable)
	}
	state, err = d.Query(intakePath("a.csv"))
	if err != nil || state.Status != impl.FileObserved {
		t.Fatalf("state before window = (%+v,%v)", state, err)
	}
}

func TestStabilizeRequiresWindow(t *testing.T) {
	d := newIntake(t)
	d.SetNow(intakeBase)
	mustScan(t, d, intakeDir, []impl.FileObservation{intakeObs(intakePath("a.csv"), 10)})

	if _, err := d.Stabilize(intakePath("a.csv")); !errors.Is(err, impl.ErrUnstableFile) {
		t.Fatalf("immediate stabilize error = %v, want ErrUnstableFile", err)
	}
	d.SetNow(intakeBase.Add(3 * time.Second))
	mustScan(t, d, intakeDir, []impl.FileObservation{intakeObs(intakePath("a.csv"), 10)})
	if _, err := d.Stabilize(intakePath("a.csv")); !errors.Is(err, impl.ErrUnstableFile) {
		t.Fatalf("stabilize before window error = %v, want ErrUnstableFile", err)
	}
	d.SetNow(intakeBase.Add(5 * time.Second))
	mustScan(t, d, intakeDir, []impl.FileObservation{intakeObs(intakePath("a.csv"), 10)})
	state, err := d.Stabilize(intakePath("a.csv"))
	if err != nil {
		t.Fatalf("Stabilize after window failed: %v", err)
	}
	if state.Status != impl.FileStable {
		t.Fatalf("status after window = %q, want stable", state.Status)
	}
}

func TestStabilizeRejectsUnknownFile(t *testing.T) {
	d := newIntake(t)

	if _, err := d.Stabilize(intakePath("ghost.csv")); !errors.Is(err, impl.ErrFileNotFound) {
		t.Fatalf("unknown stabilize error = %v, want ErrFileNotFound", err)
	}
}

func TestAdmitRequiresStable(t *testing.T) {
	d := newIntake(t)
	d.SetNow(intakeBase)
	mustScan(t, d, intakeDir, []impl.FileObservation{intakeObs(intakePath("a.csv"), 10)})

	if _, err := d.Admit(intakePath("a.csv")); !errors.Is(err, impl.ErrUnstableFile) {
		t.Fatalf("admit unstable error = %v, want ErrUnstableFile", err)
	}
	state, err := d.Query(intakePath("a.csv"))
	if err != nil || state.Status != impl.FileObserved {
		t.Fatalf("state after rejected admit = (%+v,%v)", state, err)
	}
}

func TestAdmitTransitionsToAdmittedAndHoldsQuota(t *testing.T) {
	d := newIntake(t)
	mustStableFile(t, d, "a.csv", 30, intakeBase)

	state, err := d.Admit(intakePath("a.csv"))
	if err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	if state.Status != impl.FileAdmitted || state.Size != 30 {
		t.Fatalf("admitted state = %+v", state)
	}
	quota, err := d.Quota()
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if quota.Limit != 100 || quota.Used != 30 || quota.Remaining != 70 || quota.Admitted != 1 {
		t.Fatalf("quota after admit = %+v", quota)
	}
}

func TestAdmitRejectsDuplicateAdmission(t *testing.T) {
	d := newIntake(t)
	mustStableFile(t, d, "a.csv", 10, intakeBase)

	if _, err := d.Admit(intakePath("a.csv")); err != nil {
		t.Fatalf("first Admit failed: %v", err)
	}
	if _, err := d.Admit(intakePath("a.csv")); !errors.Is(err, impl.ErrDuplicateAdmit) {
		t.Fatalf("second Admit error = %v, want ErrDuplicateAdmit", err)
	}
	if _, err := d.Archive(intakePath("a.csv")); err != nil {
		t.Fatalf("Archive failed: %v", err)
	}
	if _, err := d.Admit(intakePath("a.csv")); !errors.Is(err, impl.ErrDuplicateAdmit) {
		t.Fatalf("admit archived error = %v, want ErrDuplicateAdmit", err)
	}
}

func TestAdmitRejectsUnknownFile(t *testing.T) {
	d := newIntake(t)

	if _, err := d.Admit(intakePath("ghost.csv")); !errors.Is(err, impl.ErrFileNotFound) {
		t.Fatalf("unknown admit error = %v, want ErrFileNotFound", err)
	}
}

func TestQuotaRejectsOverLimit(t *testing.T) {
	d := newIntake(t)
	mustStableFile(t, d, "a.csv", 60, intakeBase)
	mustStableFile(t, d, "b.csv", 60, intakeBase.Add(5*time.Second))

	if _, err := d.Admit(intakePath("a.csv")); err != nil {
		t.Fatalf("Admit a failed: %v", err)
	}
	if _, err := d.Admit(intakePath("b.csv")); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("quota error = %v, want ErrQuotaExceeded", err)
	}
	quota, err := d.Quota()
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if quota.Used != 60 || quota.Remaining != 40 || quota.Admitted != 1 {
		t.Fatalf("quota after rejection = %+v", quota)
	}
	state, err := d.Query(intakePath("b.csv"))
	if err != nil || state.Status != impl.FileStable {
		t.Fatalf("rejected file state = (%+v,%v), want still stable", state, err)
	}
}

func TestArchiveReleasesQuota(t *testing.T) {
	d := newIntake(t)
	mustStableFile(t, d, "a.csv", 60, intakeBase)

	if _, err := d.Admit(intakePath("a.csv")); err != nil {
		t.Fatalf("Admit failed: %v", err)
	}
	state, err := d.Archive(intakePath("a.csv"))
	if err != nil {
		t.Fatalf("Archive failed: %v", err)
	}
	if state.Status != impl.FileArchived || state.ArchiveLocation == "" {
		t.Fatalf("archived state = %+v", state)
	}
	quota, err := d.Quota()
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if quota.Used != 0 || quota.Archived != 1 {
		t.Fatalf("quota after archive = %+v", quota)
	}

	mustStableFile(t, d, "b.csv", 60, intakeBase.Add(10*time.Second))
	if _, err := d.Admit(intakePath("b.csv")); err != nil {
		t.Fatalf("Admit b after archive failed: %v", err)
	}
	quota, err = d.Quota()
	if err != nil || quota.Used != 60 {
		t.Fatalf("quota after second admit = (%+v,%v)", quota, err)
	}
}

func TestRejectRequiresReasonAndReleasesQuota(t *testing.T) {
	d := newIntake(t)
	mustStableFile(t, d, "a.csv", 20, intakeBase)
	if _, err := d.Admit(intakePath("a.csv")); err != nil {
		t.Fatalf("Admit failed: %v", err)
	}

	if _, err := d.Reject(intakePath("a.csv"), "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reject reason error = %v, want ErrReasonRequired", err)
	}
	state, err := d.Reject(intakePath("a.csv"), "corrupt payload")
	if err != nil {
		t.Fatalf("Reject failed: %v", err)
	}
	if state.Status != impl.FileRejected || state.Reason != "corrupt payload" {
		t.Fatalf("rejected state = %+v", state)
	}
	quota, err := d.Quota()
	if err != nil {
		t.Fatalf("Quota failed: %v", err)
	}
	if quota.Used != 0 || quota.Rejected != 1 {
		t.Fatalf("quota after reject = %+v", quota)
	}
	if _, err := d.Reject(intakePath("ghost.csv"), "missing"); !errors.Is(err, impl.ErrFileNotFound) {
		t.Fatalf("reject unknown error = %v, want ErrFileNotFound", err)
	}
}

func TestDedupRejectsDigestConflict(t *testing.T) {
	d := newIntake(t)
	mustStableFile(t, d, "a.csv", 20, intakeBase)
	if _, err := d.Admit(intakePath("a.csv")); err != nil {
		t.Fatalf("Admit failed: %v", err)
	}

	if _, err := d.Dedup(intakePath("a.csv"), "   "); !errors.Is(err, impl.ErrEmptyDigest) {
		t.Fatalf("empty digest error = %v, want ErrEmptyDigest", err)
	}
	result, err := d.Dedup(intakePath("a.csv"), "sha-a")
	if err != nil {
		t.Fatalf("Dedup failed: %v", err)
	}
	if result.Duplicate || result.Keeper != intakePath("a.csv") || result.Digest != "sha-a" {
		t.Fatalf("dedup result = %+v", result)
	}
	if _, err := d.Dedup(intakePath("a.csv"), "sha-b"); !errors.Is(err, impl.ErrDigestConflict) {
		t.Fatalf("digest conflict error = %v, want ErrDigestConflict", err)
	}
	state, err := d.Query(intakePath("a.csv"))
	if err != nil || state.Digest != "sha-a" {
		t.Fatalf("state after digest conflict = (%+v,%v)", state, err)
	}
}

func TestSnapshotRestoreKeepsDigestsAndQuota(t *testing.T) {
	d := newIntake(t)
	mustStableFile(t, d, "a.csv", 20, intakeBase)
	if _, err := d.Admit(intakePath("a.csv")); err != nil {
		t.Fatalf("Admit a failed: %v", err)
	}
	if _, err := d.Dedup(intakePath("a.csv"), "sha-a"); err != nil {
		t.Fatalf("Dedup failed: %v", err)
	}
	if _, err := d.Archive(intakePath("a.csv")); err != nil {
		t.Fatalf("Archive failed: %v", err)
	}
	mustStableFile(t, d, "b.csv", 30, intakeBase.Add(10*time.Second))
	if _, err := d.Admit(intakePath("b.csv")); err != nil {
		t.Fatalf("Admit b failed: %v", err)
	}

	snapshot, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snapshot) == 0 {
		t.Fatalf("snapshot payload is empty")
	}

	restored := newIntake(t)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	archived, err := restored.Query(intakePath("a.csv"))
	if err != nil {
		t.Fatalf("Query archived after restore failed: %v", err)
	}
	if archived.Status != impl.FileArchived || archived.Digest != "sha-a" || archived.ArchiveLocation == "" {
		t.Fatalf("restored archived state = %+v", archived)
	}
	admitted, err := restored.Query(intakePath("b.csv"))
	if err != nil || admitted.Status != impl.FileAdmitted {
		t.Fatalf("restored admitted state = (%+v,%v)", admitted, err)
	}
	quota, err := restored.Quota()
	if err != nil {
		t.Fatalf("Quota after restore failed: %v", err)
	}
	if quota.Used != 30 || quota.Remaining != 70 {
		t.Fatalf("restored quota = %+v", quota)
	}
	if _, err := restored.Admit(intakePath("a.csv")); !errors.Is(err, impl.ErrDuplicateAdmit) {
		t.Fatalf("admit archived after restore error = %v, want ErrDuplicateAdmit", err)
	}
	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	quota, err = restored.Quota()
	if err != nil || quota.Used != 30 {
		t.Fatalf("quota after failed restore = (%+v,%v)", quota, err)
	}
}
