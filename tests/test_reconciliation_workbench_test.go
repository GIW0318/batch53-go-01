package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-data-analysis-02"
)

func newBench(cfg impl.WorkbenchConfig) *impl.ReconciliationWorkbench {
	return impl.NewReconciliationWorkbench(cfg)
}

func mustOpen(t *testing.T, wb *impl.ReconciliationWorkbench, period string) {
	t.Helper()
	if err := wb.OpenPeriod(period); err != nil {
		t.Fatalf("OpenPeriod(%q) = %v", period, err)
	}
}

func mustImport(t *testing.T, wb *impl.ReconciliationWorkbench, period string, side impl.Side, batch int, records []impl.Record) impl.ImportResult {
	t.Helper()
	res, err := wb.Import(period, side, batch, records)
	if err != nil {
		t.Fatalf("Import(%s,%d,%d) = %v", period, side, batch, err)
	}
	return res
}

func mustMatch(t *testing.T, wb *impl.ReconciliationWorkbench, period string) impl.MatchResult {
	t.Helper()
	res, err := wb.Match(period)
	if err != nil {
		t.Fatalf("Match(%s) = %v", period, err)
	}
	return res
}

func onlyPendingCase(t *testing.T, wb *impl.ReconciliationWorkbench, period string) impl.Case {
	t.Helper()
	cases := wb.ListCases(period, impl.CasePending)
	if len(cases) != 1 {
		t.Fatalf("pending cases in %s = %d, want 1", period, len(cases))
	}
	return cases[0]
}

func TestOpenPeriodRejectsBlankAndDuplicate(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})

	if err := wb.OpenPeriod("  "); !errors.Is(err, impl.ErrInvalidPeriod) {
		t.Fatalf("blank period error = %v, want ErrInvalidPeriod", err)
	}
	mustOpen(t, wb, "2026-11")
	if err := wb.OpenPeriod("2026-11"); !errors.Is(err, impl.ErrPeriodExists) {
		t.Fatalf("duplicate period error = %v, want ErrPeriodExists", err)
	}
}

func TestImportUnknownPeriodRejected(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})

	_, err := wb.Import("2099-01", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	if !errors.Is(err, impl.ErrUnknownPeriod) {
		t.Fatalf("unknown period error = %v, want ErrUnknownPeriod", err)
	}
}

func TestImportBatchSequenceMustIncrease(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})

	_, err := wb.Import("2026-11", impl.SideLeft, 1, []impl.Record{{Key: "b", Amount: 50, Currency: "CNY"}})
	if !errors.Is(err, impl.ErrBatchOutOfOrder) {
		t.Fatalf("out of order batch error = %v, want ErrBatchOutOfOrder", err)
	}
}

func TestMatchWithinToleranceCreatesNoCase(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{Tolerance: map[string]int64{"CNY": 2}})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 102, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})

	res := mustMatch(t, wb, "2026-11")
	if res.Union != 1 || res.Matched != 1 || res.Cases != 0 {
		t.Fatalf("match result = %+v, want union 1 matched 1 cases 0", res)
	}
	if res.RetainedDiff != 2 {
		t.Fatalf("retained diff = %d, want 2", res.RetainedDiff)
	}
	if got := len(wb.ListCases("2026-11", impl.CasePending)); got != 0 {
		t.Fatalf("pending cases = %d, want 0", got)
	}
}

func TestMatchBeyondToleranceCreatesCase(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{Tolerance: map[string]int64{"CNY": 2}})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 105, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})

	res := mustMatch(t, wb, "2026-11")
	if res.Matched != 0 || res.Cases != 1 || res.Union != 1 {
		t.Fatalf("match result = %+v", res)
	}
	c := onlyPendingCase(t, wb, "2026-11")
	if c.Key != "a" || c.Diff != 5 || c.LeftAmount != 105 || c.RightAmount != 100 {
		t.Fatalf("case = %+v", c)
	}
	if c.Status != impl.CasePending {
		t.Fatalf("case status = %q, want pending", c.Status)
	}
}

func TestMatchCountsUnionAndCases(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{
		{Key: "a", Amount: 100, Currency: "CNY"},
		{Key: "b", Amount: 200, Currency: "CNY"},
		{Key: "c", Amount: 300, Currency: "CNY"},
	})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{
		{Key: "a", Amount: 100, Currency: "CNY"},
		{Key: "b", Amount: 201, Currency: "CNY"},
	})

	res := mustMatch(t, wb, "2026-11")
	if res.Union != 3 {
		t.Fatalf("union = %d, want 3", res.Union)
	}
	if res.Matched != 1 || res.Cases != 2 {
		t.Fatalf("matched/cases = %d/%d, want 1/2", res.Matched, res.Cases)
	}
	if res.Matched+res.Cases != res.Union {
		t.Fatalf("matched+cases = %d, union = %d", res.Matched+res.Cases, res.Union)
	}
}

func TestListCasesFiltersByStatus(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 101, Currency: "CNY"}})
	mustMatch(t, wb, "2026-11")

	if got := len(wb.ListCases("2026-11", impl.CasePending)); got != 1 {
		t.Fatalf("pending cases = %d, want 1", got)
	}
	if got := len(wb.ListCases("2026-11", impl.CaseClosed)); got != 0 {
		t.Fatalf("closed cases = %d, want 0", got)
	}
}

func TestAssignMovesCaseToHandling(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 101, Currency: "CNY"}})
	mustMatch(t, wb, "2026-11")
	c := onlyPendingCase(t, wb, "2026-11")

	if err := wb.Assign(c.ID, "alice"); err != nil {
		t.Fatalf("Assign = %v", err)
	}
	got, ok := wb.GetCase(c.ID)
	if !ok {
		t.Fatalf("case %s missing after assign", c.ID)
	}
	if got.Status != impl.CaseHandling || got.Owner != "alice" {
		t.Fatalf("assigned case = %+v", got)
	}
}

func TestExemptRequiresReason(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 101, Currency: "CNY"}})
	mustMatch(t, wb, "2026-11")
	c := onlyPendingCase(t, wb, "2026-11")

	if err := wb.Exempt(c.ID, "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if err := wb.Exempt(c.ID, "duplicate invoice"); err != nil {
		t.Fatalf("Exempt = %v", err)
	}
	got, _ := wb.GetCase(c.ID)
	if got.Status != impl.CaseExempt || got.ExemptReason != "duplicate invoice" {
		t.Fatalf("exempted case = %+v", got)
	}
}

func TestCloseCaseFromHandling(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 101, Currency: "CNY"}})
	mustMatch(t, wb, "2026-11")
	c := onlyPendingCase(t, wb, "2026-11")

	if err := wb.Assign(c.ID, "alice"); err != nil {
		t.Fatalf("Assign = %v", err)
	}
	if err := wb.CloseCase(c.ID); err != nil {
		t.Fatalf("CloseCase = %v", err)
	}
	got, _ := wb.GetCase(c.ID)
	if got.Status != impl.CaseClosed {
		t.Fatalf("closed case status = %q, want closed", got.Status)
	}
	if closed := len(wb.ListCases("2026-11", impl.CaseClosed)); closed != 1 {
		t.Fatalf("closed cases = %d, want 1", closed)
	}
}

func TestClosePeriodBlocksImport(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	if err := wb.ClosePeriod("2026-11"); err != nil {
		t.Fatalf("ClosePeriod = %v", err)
	}

	_, err := wb.Import("2026-11", impl.SideLeft, 2, []impl.Record{{Key: "b", Amount: 50, Currency: "CNY"}})
	if !errors.Is(err, impl.ErrPeriodClosed) {
		t.Fatalf("import to closed period error = %v, want ErrPeriodClosed", err)
	}
}

func TestRerunKeepsCaseCount(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 101, Currency: "CNY"}})
	first := mustMatch(t, wb, "2026-11")
	if first.Cases != 1 {
		t.Fatalf("first match cases = %d, want 1", first.Cases)
	}

	second, err := wb.Rerun("2026-11")
	if err != nil {
		t.Fatalf("Rerun = %v", err)
	}
	if second.Union != 1 || second.Matched != 0 || second.Cases != 1 {
		t.Fatalf("rerun result = %+v", second)
	}
	if got := len(wb.ListCases("2026-11", impl.CasePending)); got != 1 {
		t.Fatalf("pending cases after rerun = %d, want 1", got)
	}
}

func TestSummaryCountsKeysAndCases(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{
		{Key: "a", Amount: 100, Currency: "CNY"},
		{Key: "b", Amount: 200, Currency: "CNY"},
	})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{
		{Key: "a", Amount: 100, Currency: "CNY"},
		{Key: "b", Amount: 201, Currency: "CNY"},
		{Key: "c", Amount: 300, Currency: "CNY"},
	})
	mustMatch(t, wb, "2026-11")

	sum, err := wb.Summary("2026-11")
	if err != nil {
		t.Fatalf("Summary = %v", err)
	}
	if sum.LeftKeys != 2 || sum.RightKeys != 3 {
		t.Fatalf("key counts = %d/%d, want 2/3", sum.LeftKeys, sum.RightKeys)
	}
	if sum.Matched != 1 || sum.OpenCases != 2 {
		t.Fatalf("matched/open = %d/%d, want 1/2", sum.Matched, sum.OpenCases)
	}
	if sum.Status != impl.PeriodOpen {
		t.Fatalf("period status = %q, want open", sum.Status)
	}
}

func TestCaseLimitFailsWholeMatch(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{MaxCases: 1})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{
		{Key: "a", Amount: 100, Currency: "CNY"},
		{Key: "b", Amount: 200, Currency: "CNY"},
	})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{
		{Key: "a", Amount: 50, Currency: "CNY"},
		{Key: "b", Amount: 50, Currency: "CNY"},
	})

	_, err := wb.Match("2026-11")
	if !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("case limit error = %v, want ErrLimitExceeded", err)
	}
	if got := len(wb.ListCases("2026-11", impl.CasePending)); got != 0 {
		t.Fatalf("pending cases after failed match = %d, want 0", got)
	}
}

func TestSnapshotRestoreKeepsCases(t *testing.T) {
	wb := newBench(impl.WorkbenchConfig{Tolerance: map[string]int64{"CNY": 1}})
	mustOpen(t, wb, "2026-11")
	mustImport(t, wb, "2026-11", impl.SideLeft, 1, []impl.Record{{Key: "a", Amount: 100, Currency: "CNY"}})
	mustImport(t, wb, "2026-11", impl.SideRight, 1, []impl.Record{{Key: "a", Amount: 110, Currency: "CNY"}})
	mustMatch(t, wb, "2026-11")

	data, err := wb.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot = %v", err)
	}
	restored := newBench(impl.WorkbenchConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if got := len(restored.ListCases("2026-11", impl.CasePending)); got != 1 {
		t.Fatalf("restored pending cases = %d, want 1", got)
	}
	sum, err := restored.Summary("2026-11")
	if err != nil {
		t.Fatalf("restored Summary = %v", err)
	}
	if sum.Status != impl.PeriodOpen || sum.OpenCases != 1 {
		t.Fatalf("restored summary = %+v", sum)
	}
}
