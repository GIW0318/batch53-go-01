package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-data-analysis-03"
)

var heldAt = time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

func newBoard(cfg impl.BoardConfig) *impl.QualityExceptionBoard {
	return impl.NewQualityExceptionBoard(cfg)
}

func mustDefine(t *testing.T, b *impl.QualityExceptionBoard, ruleID string) {
	t.Helper()
	if err := b.DefineRule(ruleID); err != nil {
		t.Fatalf("DefineRule(%q) = %v", ruleID, err)
	}
}

func mustPublishVersion(t *testing.T, b *impl.QualityExceptionBoard, ruleID, version string) {
	t.Helper()
	if err := b.PublishVersion(ruleID, version); err != nil {
		t.Fatalf("PublishVersion(%s,%s) = %v", ruleID, version, err)
	}
}

func mustBind(t *testing.T, b *impl.QualityExceptionBoard, dataset, partition, ruleID, version string) {
	t.Helper()
	if err := b.Bind(dataset, partition, ruleID, version); err != nil {
		t.Fatalf("Bind(%s,%s,%s,%s) = %v", dataset, partition, ruleID, version, err)
	}
}

func mustRun(t *testing.T, b *impl.QualityExceptionBoard, dataset, partition string, records []impl.Record) impl.CheckResult {
	t.Helper()
	res, err := b.RunCheck(dataset, partition, records)
	if err != nil {
		t.Fatalf("RunCheck(%s,%s) = %v", dataset, partition, err)
	}
	return res
}

func onlyException(t *testing.T, b *impl.QualityExceptionBoard, dataset, partition string) impl.Exception {
	t.Helper()
	items := b.Exceptions(dataset, partition)
	if len(items) != 1 {
		t.Fatalf("exceptions in %s/%s = %d, want 1", dataset, partition, len(items))
	}
	return items[0]
}

func TestDefineRuleRejectsBlankAndDuplicate(t *testing.T) {
	b := newBoard(impl.BoardConfig{})

	if err := b.DefineRule("  "); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("blank rule error = %v, want ErrInvalidRule", err)
	}
	mustDefine(t, b, "null_check")
	if err := b.DefineRule("null_check"); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate rule error = %v, want ErrRuleExists", err)
	}
}

func TestPublishVersionDisablesPrevious(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustPublishVersion(t, b, "null_check", "v2")

	if status, ok := b.RuleVersionStatus("null_check", "v1"); !ok || status != impl.RuleDisabled {
		t.Fatalf("v1 status = %q/%v, want disabled", status, ok)
	}
	if status, ok := b.RuleVersionStatus("null_check", "v2"); !ok || status != impl.RuleEnabled {
		t.Fatalf("v2 status = %q/%v, want enabled", status, ok)
	}
}

func TestBindRequiresEnabledVersion(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	if err := b.DisableVersion("null_check", "v1"); err != nil {
		t.Fatalf("DisableVersion = %v", err)
	}

	err := b.Bind("orders", "p0", "null_check", "v1")
	if !errors.Is(err, impl.ErrVersionNotEnabled) {
		t.Fatalf("bind disabled version error = %v, want ErrVersionNotEnabled", err)
	}
}

func TestRunCheckRequiresBinding(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")

	_, err := b.RunCheck("orders", "p0", []impl.Record{{Key: "a"}})
	if !errors.Is(err, impl.ErrBindingMissing) {
		t.Fatalf("missing binding error = %v, want ErrBindingMissing", err)
	}
}

func TestRunCheckUsesBoundVersionAfterNewPublish(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustPublishVersion(t, b, "null_check", "v2")

	res := mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	if res.RuleVersion != "v1" {
		t.Fatalf("executed version = %q, want v1", res.RuleVersion)
	}
	e := onlyException(t, b, "orders", "p0")
	if e.RuleVersion != "v1" {
		t.Fatalf("exception version = %q, want v1", e.RuleVersion)
	}
	if status, _ := b.RuleVersionStatus("null_check", "v1"); status != impl.RuleDisabled {
		t.Fatalf("v1 status = %q, want disabled", status)
	}
}

func TestRunCheckCreatesExceptionsPerRecord(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")

	res := mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}, {Key: "b"}})
	if res.Checked != 2 || res.Created != 2 || res.Hits != 0 {
		t.Fatalf("check result = %+v", res)
	}
	if got := len(b.Exceptions("orders", "p0")); got != 2 {
		t.Fatalf("exceptions = %d, want 2", got)
	}
}

func TestRepeatRunIncrementsHits(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})

	res := mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	if res.Created != 0 || res.Hits != 1 {
		t.Fatalf("second run result = %+v", res)
	}
	e := onlyException(t, b, "orders", "p0")
	if e.Hits != 2 {
		t.Fatalf("hits = %d, want 2", e.Hits)
	}
}

func TestHoldMovesExceptionToHeld(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	e := onlyException(t, b, "orders", "p0")

	if err := b.Hold(e.ID, "alice", heldAt.Add(time.Hour)); err != nil {
		t.Fatalf("Hold = %v", err)
	}
	got, _ := b.Exception(e.ID)
	if got.Status != impl.ExceptionHeld || got.Owner != "alice" {
		t.Fatalf("held exception = %+v", got)
	}
}

func TestReleaseHoldReturnsToNew(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	e := onlyException(t, b, "orders", "p0")
	if err := b.Hold(e.ID, "alice", heldAt.Add(time.Hour)); err != nil {
		t.Fatalf("Hold = %v", err)
	}

	if err := b.ReleaseHold(e.ID); err != nil {
		t.Fatalf("ReleaseHold = %v", err)
	}
	got, _ := b.Exception(e.ID)
	if got.Status != impl.ExceptionNew {
		t.Fatalf("status after release hold = %q, want new", got.Status)
	}
}

func TestRequestExemptionRequiresReason(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	e := onlyException(t, b, "orders", "p0")

	if err := b.RequestExemption(e.ID, "alice", "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if err := b.RequestExemption(e.ID, "alice", "batch fixture"); err != nil {
		t.Fatalf("RequestExemption = %v", err)
	}
	got, _ := b.Exception(e.ID)
	if got.Applicant != "alice" || got.ExemptReason != "batch fixture" {
		t.Fatalf("exemption request = %+v", got)
	}
}

func TestApproveExemptionConsumesBudget(t *testing.T) {
	b := newBoard(impl.BoardConfig{MaxApprovals: 2})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	e := onlyException(t, b, "orders", "p0")
	if err := b.RequestExemption(e.ID, "alice", "batch fixture"); err != nil {
		t.Fatalf("RequestExemption = %v", err)
	}
	if got := b.ApprovalBudget(); got != 2 {
		t.Fatalf("budget before approval = %d, want 2", got)
	}

	if err := b.ApproveExemption(e.ID, "bob"); err != nil {
		t.Fatalf("ApproveExemption = %v", err)
	}
	got, _ := b.Exception(e.ID)
	if got.Status != impl.ExceptionExempted || got.ApprovedBy != "bob" {
		t.Fatalf("approved exception = %+v", got)
	}
	if budget := b.ApprovalBudget(); budget != 1 {
		t.Fatalf("budget after approval = %d, want 1", budget)
	}
}

func TestReleaseMovesExceptionToReleased(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	e := onlyException(t, b, "orders", "p0")

	if err := b.Release(e.ID, "alice", "bob"); err != nil {
		t.Fatalf("Release = %v", err)
	}
	got, _ := b.Exception(e.ID)
	if got.Status != impl.ExceptionReleased || got.ApprovedBy != "bob" {
		t.Fatalf("released exception = %+v", got)
	}
}

func TestAssignSetsOwnerOnly(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	e := onlyException(t, b, "orders", "p0")

	if err := b.Assign(e.ID, "alice"); err != nil {
		t.Fatalf("Assign = %v", err)
	}
	got, _ := b.Exception(e.ID)
	if got.Owner != "alice" || got.Status != impl.ExceptionNew {
		t.Fatalf("assigned exception = %+v", got)
	}
}

func TestRunCheckLimitFailsWholeRun(t *testing.T) {
	b := newBoard(impl.BoardConfig{MaxExceptions: 2})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")

	_, err := b.RunCheck("orders", "p0", []impl.Record{{Key: "a"}, {Key: "b"}, {Key: "c"}})
	if !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("exception limit error = %v, want ErrLimitExceeded", err)
	}
	if got := len(b.Exceptions("orders", "p0")); got != 0 {
		t.Fatalf("exceptions after failed run = %d, want 0", got)
	}
}

func TestSnapshotRestoreKeepsBlocking(t *testing.T) {
	b := newBoard(impl.BoardConfig{})
	mustDefine(t, b, "null_check")
	mustPublishVersion(t, b, "null_check", "v1")
	mustBind(t, b, "orders", "p0", "null_check", "v1")
	mustRun(t, b, "orders", "p0", []impl.Record{{Key: "a"}})
	if blocked, count := b.BoardBlocked("orders", "p0"); !blocked || count != 1 {
		t.Fatalf("blocked/count = %v/%d, want true/1", blocked, count)
	}

	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot = %v", err)
	}
	restored := newBoard(impl.BoardConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if blocked, count := restored.BoardBlocked("orders", "p0"); !blocked || count != 1 {
		t.Fatalf("restored blocked/count = %v/%d, want true/1", blocked, count)
	}
	if got := len(restored.Exceptions("orders", "p0")); got != 1 {
		t.Fatalf("restored exceptions = %d, want 1", got)
	}
}
