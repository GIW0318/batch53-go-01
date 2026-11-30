package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other-01"
)

var holdBase = time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)

func holdConfig() impl.RetentionConfig {
	return impl.RetentionConfig{
		MaxPlans:           4,
		MaxObjectsPerClass: 4,
		MaxHolds:           4,
		MaxSnapshotBytes:   1 << 20,
	}
}

func mustPlan(t *testing.T, c *impl.RetentionHoldController, class string, retain time.Duration) {
	t.Helper()
	if err := c.RegisterPlan(impl.RetentionPlan{Class: class, RetainFor: retain}); err != nil {
		t.Fatalf("RegisterPlan(%q) failed: %v", class, err)
	}
}

func mustClassify(t *testing.T, c *impl.RetentionHoldController, dataset, objectID, class string, storedAt time.Time) {
	t.Helper()
	if err := c.ClassifyObject(dataset, objectID, class, storedAt); err != nil {
		t.Fatalf("ClassifyObject(%q) failed: %v", objectID, err)
	}
}

func mustDue(t *testing.T, c *impl.RetentionHoldController, objectID string) time.Time {
	t.Helper()
	due, ok, err := c.DueDate(objectID)
	if err != nil {
		t.Fatalf("DueDate(%q) failed: %v", objectID, err)
	}
	if !ok {
		t.Fatalf("DueDate(%q) reported no due date", objectID)
	}
	return due
}

func TestRegisterPlanRejectsInvalidAndDuplicate(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())

	if err := c.RegisterPlan(impl.RetentionPlan{Class: " ", RetainFor: time.Hour}); !errors.Is(err, impl.ErrInvalidPlan) {
		t.Fatalf("blank class error = %v, want ErrInvalidPlan", err)
	}
	if err := c.RegisterPlan(impl.RetentionPlan{Class: "finance", RetainFor: 0}); !errors.Is(err, impl.ErrInvalidPlan) {
		t.Fatalf("zero duration error = %v, want ErrInvalidPlan", err)
	}
	mustPlan(t, c, "finance", 10*24*time.Hour)
	if err := c.RegisterPlan(impl.RetentionPlan{Class: "finance", RetainFor: time.Hour}); !errors.Is(err, impl.ErrPlanExists) {
		t.Fatalf("duplicate plan error = %v, want ErrPlanExists", err)
	}
}

func TestRegisterPlanEnforcesLimit(t *testing.T) {
	cfg := holdConfig()
	cfg.MaxPlans = 1
	c := impl.NewRetentionHoldController(cfg)

	mustPlan(t, c, "finance", time.Hour)
	if err := c.RegisterPlan(impl.RetentionPlan{Class: "audit", RetainFor: time.Hour}); !errors.Is(err, impl.ErrPlanLimit) {
		t.Fatalf("second plan error = %v, want ErrPlanLimit", err)
	}
}

func TestClassifyObjectComputesDueDate(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", 10*24*time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)
	mustClassify(t, c, "ledger", "obj-2", "finance", holdBase.Add(48*time.Hour))

	if got := mustDue(t, c, "obj-1"); !got.Equal(holdBase.Add(240 * time.Hour)) {
		t.Fatalf("obj-1 due = %v, want %v", got, holdBase.Add(240*time.Hour))
	}
	if got := mustDue(t, c, "obj-2"); !got.Equal(holdBase.Add(288 * time.Hour)) {
		t.Fatalf("obj-2 due = %v, want %v", got, holdBase.Add(288*time.Hour))
	}
	rec, ok := c.ObjectRecord("obj-1")
	if !ok {
		t.Fatal("ObjectRecord(obj-1) missing")
	}
	if rec.Dataset != "ledger" || rec.Class != "finance" || rec.Status != impl.ObjectStatusActive {
		t.Fatalf("object record = %+v", rec)
	}
	if len(rec.HoldIDs) != 0 {
		t.Fatalf("fresh object holds = %v, want none", rec.HoldIDs)
	}
}

func TestClassifyObjectRejectsUnknownAndBlank(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", time.Hour)

	if err := c.ClassifyObject("ledger", "obj-1", "unknown", holdBase); !errors.Is(err, impl.ErrUnknownClass) {
		t.Fatalf("unknown class error = %v, want ErrUnknownClass", err)
	}
	if err := c.ClassifyObject(" ", "obj-1", "finance", holdBase); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("blank dataset error = %v, want ErrInvalidObject", err)
	}
	if err := c.ClassifyObject("ledger", "  ", "finance", holdBase); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("blank object id error = %v, want ErrInvalidObject", err)
	}
	if err := c.ClassifyObject("ledger", "obj-1", "finance", time.Time{}); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("zero stored time error = %v, want ErrInvalidObject", err)
	}
}

func TestClassifyObjectEnforcesClassLimit(t *testing.T) {
	cfg := holdConfig()
	cfg.MaxObjectsPerClass = 2
	c := impl.NewRetentionHoldController(cfg)
	mustPlan(t, c, "finance", time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)
	mustClassify(t, c, "ledger", "obj-2", "finance", holdBase)

	if err := c.ClassifyObject("ledger", "obj-3", "finance", holdBase); !errors.Is(err, impl.ErrObjectLimit) {
		t.Fatalf("third object error = %v, want ErrObjectLimit", err)
	}
	if err := c.ClassifyObject("ledger", "obj-1", "finance", holdBase); !errors.Is(err, impl.ErrObjectExists) {
		t.Fatalf("duplicate object error = %v, want ErrObjectExists", err)
	}
}

func TestExtendRetentionMovesDueDates(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", 5*24*time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)
	mustClassify(t, c, "ledger", "obj-2", "finance", holdBase.Add(24*time.Hour))

	if err := c.ExtendRetention("finance", 48*time.Hour); err != nil {
		t.Fatalf("ExtendRetention failed: %v", err)
	}
	if got := mustDue(t, c, "obj-1"); !got.Equal(holdBase.Add(168 * time.Hour)) {
		t.Fatalf("obj-1 due after extension = %v, want %v", got, holdBase.Add(168*time.Hour))
	}
	if got := mustDue(t, c, "obj-2"); !got.Equal(holdBase.Add(192 * time.Hour)) {
		t.Fatalf("obj-2 due after extension = %v, want %v", got, holdBase.Add(192*time.Hour))
	}
	if err := c.ExtendRetention("missing", time.Hour); !errors.Is(err, impl.ErrUnknownClass) {
		t.Fatalf("unknown class extension error = %v, want ErrUnknownClass", err)
	}
}

func TestExtendRetentionRejectsNonPositive(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", 2*time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)
	before := mustDue(t, c, "obj-1")

	if err := c.ExtendRetention("finance", 0); !errors.Is(err, impl.ErrRetentionShrink) {
		t.Fatalf("zero extension error = %v, want ErrRetentionShrink", err)
	}
	if err := c.ExtendRetention("finance", -time.Hour); !errors.Is(err, impl.ErrRetentionShrink) {
		t.Fatalf("negative extension error = %v, want ErrRetentionShrink", err)
	}
	if got := mustDue(t, c, "obj-1"); !got.Equal(before) {
		t.Fatalf("due date changed by rejected extension: %v, want %v", got, before)
	}
}

func TestPlaceHoldBlocksDisposition(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)

	if err := c.PlaceHold(impl.LegalHold{ID: "hold-1", ObjectID: "obj-1", Reason: "litigation", PlacedAt: holdBase}); err != nil {
		t.Fatalf("PlaceHold failed: %v", err)
	}
	list, err := c.ScanDue(holdBase.Add(2 * time.Hour))
	if err != nil {
		t.Fatalf("ScanDue failed: %v", err)
	}
	if len(list) != 1 || list[0].ObjectID != "obj-1" || list[0].Outcome != impl.DispositionBlockedHold {
		t.Fatalf("scan with hold = %+v, want one blocked_hold for obj-1", list)
	}
	rec, ok := c.ObjectRecord("obj-1")
	if !ok {
		t.Fatal("ObjectRecord(obj-1) missing")
	}
	if rec.Status == impl.ObjectStatusDisposed {
		t.Fatalf("held object status = %q, must not be disposed", rec.Status)
	}
	if len(rec.HoldIDs) != 1 || rec.HoldIDs[0] != "hold-1" {
		t.Fatalf("object holds = %v, want [hold-1]", rec.HoldIDs)
	}
	dispose := impl.Disposition{ObjectID: "obj-1", Class: "finance", Outcome: impl.DispositionDisposed, At: holdBase.Add(2 * time.Hour)}
	if err := c.RecordDisposition(dispose); !errors.Is(err, impl.ErrObjectHeld) {
		t.Fatalf("dispose under hold error = %v, want ErrObjectHeld", err)
	}
}

func TestReleaseHoldKeepsOriginalDueDate(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)
	before := mustDue(t, c, "obj-1")

	if err := c.PlaceHold(impl.LegalHold{ID: "hold-1", ObjectID: "obj-1", Reason: "litigation", PlacedAt: holdBase}); err != nil {
		t.Fatalf("PlaceHold failed: %v", err)
	}
	if err := c.ReleaseHold("hold-1", holdBase.Add(30*time.Minute)); err != nil {
		t.Fatalf("ReleaseHold failed: %v", err)
	}
	if got := mustDue(t, c, "obj-1"); !got.Equal(before) {
		t.Fatalf("due date after release = %v, want original %v", got, before)
	}
	list, err := c.ScanDue(holdBase.Add(2 * time.Hour))
	if err != nil {
		t.Fatalf("ScanDue failed: %v", err)
	}
	if len(list) != 1 || list[0].Outcome != impl.DispositionDisposed {
		t.Fatalf("scan after release = %+v, want one disposed entry", list)
	}
	if err := c.RecordDisposition(list[0]); err != nil {
		t.Fatalf("RecordDisposition failed: %v", err)
	}
	rec, ok := c.ObjectRecord("obj-1")
	if !ok || rec.Status != impl.ObjectStatusDisposed {
		t.Fatalf("object after disposal = %+v ok=%v", rec, ok)
	}
}

func TestScanDueSelectsOnlyExpiredObjects(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "short", time.Hour)
	mustPlan(t, c, "long", 24*time.Hour)
	mustClassify(t, c, "ledger", "obj-short", "short", holdBase)
	mustClassify(t, c, "ledger", "obj-long", "long", holdBase)

	list, err := c.ScanDue(holdBase.Add(2 * time.Hour))
	if err != nil {
		t.Fatalf("ScanDue failed: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("scan entries = %d, want 1", len(list))
	}
	if list[0].ObjectID != "obj-short" || list[0].Outcome != impl.DispositionDisposed || list[0].Class != "short" {
		t.Fatalf("scan entry = %+v, want obj-short disposed", list[0])
	}
}

func TestScanDueSkipsDisposedObjects(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)

	first, err := c.ScanDue(holdBase.Add(2 * time.Hour))
	if err != nil || len(first) != 1 {
		t.Fatalf("first scan = %+v err=%v, want one entry", first, err)
	}
	if err := c.RecordDisposition(first[0]); err != nil {
		t.Fatalf("RecordDisposition failed: %v", err)
	}
	second, err := c.ScanDue(holdBase.Add(3 * time.Hour))
	if err != nil {
		t.Fatalf("second ScanDue failed: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("second scan = %+v, want no entries", second)
	}
	if err := c.RecordDisposition(first[0]); !errors.Is(err, impl.ErrAlreadyDisposed) {
		t.Fatalf("repeat disposition error = %v, want ErrAlreadyDisposed", err)
	}
}

func TestRecordDispositionFailureKeepsObject(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)

	failed := impl.Disposition{ObjectID: "obj-1", Class: "finance", Outcome: impl.DispositionFailed, Reason: "storage offline", At: holdBase.Add(2 * time.Hour)}
	if err := c.RecordDisposition(failed); err != nil {
		t.Fatalf("RecordDisposition(failed) failed: %v", err)
	}
	rec, ok := c.ObjectRecord("obj-1")
	if !ok {
		t.Fatal("object removed after failed disposition")
	}
	if rec.Status != impl.ObjectStatusFailed || rec.LastReason != "storage offline" {
		t.Fatalf("object after failure = %+v", rec)
	}
	list, err := c.ScanDue(holdBase.Add(3 * time.Hour))
	if err != nil || len(list) != 1 || list[0].ObjectID != "obj-1" {
		t.Fatalf("scan after failure = %+v err=%v, want obj-1 still due", list, err)
	}
	if err := c.RecordDisposition(impl.Disposition{ObjectID: "obj-1", Outcome: impl.DispositionFailed, Reason: " ", At: holdBase.Add(3 * time.Hour)}); !errors.Is(err, impl.ErrInvalidDisposition) {
		t.Fatalf("blank failure reason error = %v, want ErrInvalidDisposition", err)
	}
	if err := c.RecordDisposition(impl.Disposition{ObjectID: "obj-1", Outcome: "purged", At: holdBase.Add(3 * time.Hour)}); !errors.Is(err, impl.ErrInvalidDisposition) {
		t.Fatalf("unknown outcome error = %v, want ErrInvalidDisposition", err)
	}
	if err := c.RecordDisposition(impl.Disposition{ObjectID: "obj-1", Outcome: impl.DispositionDisposed, At: holdBase.Add(30 * time.Minute)}); !errors.Is(err, impl.ErrInvalidDisposition) {
		t.Fatalf("early disposal error = %v, want ErrInvalidDisposition", err)
	}
	if err := c.RecordDisposition(impl.Disposition{ObjectID: "obj-missing", Outcome: impl.DispositionFailed, Reason: "x", At: holdBase.Add(3 * time.Hour)}); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("missing object error = %v, want ErrObjectNotFound", err)
	}
}

func TestPlaceHoldValidatesAndEnforcesLimit(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)
	mustClassify(t, c, "ledger", "obj-2", "finance", holdBase)

	if err := c.PlaceHold(impl.LegalHold{ID: " ", ObjectID: "obj-1", Reason: "x", PlacedAt: holdBase}); !errors.Is(err, impl.ErrInvalidHold) {
		t.Fatalf("blank hold id error = %v, want ErrInvalidHold", err)
	}
	if err := c.PlaceHold(impl.LegalHold{ID: "hold-x", ObjectID: "obj-1", Reason: " ", PlacedAt: holdBase}); !errors.Is(err, impl.ErrInvalidHold) {
		t.Fatalf("blank hold reason error = %v, want ErrInvalidHold", err)
	}
	if err := c.PlaceHold(impl.LegalHold{ID: "hold-x", ObjectID: "obj-missing", Reason: "x", PlacedAt: holdBase}); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("missing object hold error = %v, want ErrObjectNotFound", err)
	}
	if err := c.PlaceHold(impl.LegalHold{ID: "hold-1", ObjectID: "obj-1", Reason: "x", PlacedAt: holdBase}); err != nil {
		t.Fatalf("PlaceHold failed: %v", err)
	}
	if err := c.PlaceHold(impl.LegalHold{ID: "hold-1", ObjectID: "obj-2", Reason: "y", PlacedAt: holdBase}); !errors.Is(err, impl.ErrHoldExists) {
		t.Fatalf("duplicate hold error = %v, want ErrHoldExists", err)
	}

	limitedCfg := holdConfig()
	limitedCfg.MaxHolds = 1
	limited := impl.NewRetentionHoldController(limitedCfg)
	mustPlan(t, limited, "finance", time.Hour)
	mustClassify(t, limited, "ledger", "obj-1", "finance", holdBase)
	mustClassify(t, limited, "ledger", "obj-2", "finance", holdBase)
	if err := limited.PlaceHold(impl.LegalHold{ID: "hold-1", ObjectID: "obj-1", Reason: "x", PlacedAt: holdBase}); err != nil {
		t.Fatalf("first hold failed: %v", err)
	}
	if err := limited.PlaceHold(impl.LegalHold{ID: "hold-2", ObjectID: "obj-2", Reason: "x", PlacedAt: holdBase}); !errors.Is(err, impl.ErrHoldLimit) {
		t.Fatalf("second hold error = %v, want ErrHoldLimit", err)
	}
}

func TestSnapshotRestoreKeepsState(t *testing.T) {
	c := impl.NewRetentionHoldController(holdConfig())
	mustPlan(t, c, "finance", 10*24*time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)
	mustClassify(t, c, "ledger", "obj-2", "finance", holdBase.Add(24*time.Hour))
	if err := c.PlaceHold(impl.LegalHold{ID: "hold-1", ObjectID: "obj-1", Reason: "litigation", PlacedAt: holdBase}); err != nil {
		t.Fatalf("PlaceHold failed: %v", err)
	}
	if err := c.RecordDisposition(impl.Disposition{ObjectID: "obj-2", Class: "finance", Outcome: impl.DispositionFailed, Reason: "checksum mismatch", At: holdBase.Add(300 * time.Hour)}); err != nil {
		t.Fatalf("RecordDisposition failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewRetentionHoldController(holdConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := mustDue(t, restored, "obj-1"); !got.Equal(holdBase.Add(240 * time.Hour)) {
		t.Fatalf("restored obj-1 due = %v, want %v", got, holdBase.Add(240*time.Hour))
	}
	rec, ok := restored.ObjectRecord("obj-1")
	if !ok || len(rec.HoldIDs) != 1 || rec.HoldIDs[0] != "hold-1" {
		t.Fatalf("restored hold = %+v ok=%v", rec, ok)
	}
	failed, ok := restored.ObjectRecord("obj-2")
	if !ok || failed.Status != impl.ObjectStatusFailed || failed.LastReason != "checksum mismatch" {
		t.Fatalf("restored failure record = %+v ok=%v", failed, ok)
	}
	if err := restored.ReleaseHold("hold-1", holdBase.Add(time.Hour)); err != nil {
		t.Fatalf("ReleaseHold after restore failed: %v", err)
	}
}

func TestSnapshotRejectsOversizeAndMalformed(t *testing.T) {
	cfg := holdConfig()
	cfg.MaxSnapshotBytes = 16
	c := impl.NewRetentionHoldController(cfg)
	mustPlan(t, c, "finance", time.Hour)
	mustClassify(t, c, "ledger", "obj-1", "finance", holdBase)

	if _, err := c.Snapshot(); !errors.Is(err, impl.ErrSnapshotTooLarge) {
		t.Fatalf("oversize snapshot error = %v, want ErrSnapshotTooLarge", err)
	}
	fresh := impl.NewRetentionHoldController(holdConfig())
	if err := fresh.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
}
