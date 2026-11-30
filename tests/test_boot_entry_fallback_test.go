package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-sys-virt2-05"
)

func newFallback() *impl.BootEntryFallback {
	return impl.NewBootEntryFallback(impl.FallbackOptions{
		MaxEntries:       8,
		MaxAttempts:      3,
		MaxFallbackDepth: 4,
	})
}

func mustAddEntry(t *testing.T, b *impl.BootEntryFallback, entry impl.BootEntry) {
	t.Helper()
	if err := b.AddEntry(entry); err != nil {
		t.Fatalf("AddEntry(%s) failed: %v", entry.ID, err)
	}
}

func mustBegin(t *testing.T, b *impl.BootEntryFallback) impl.BootAttempt {
	t.Helper()
	attempt, err := b.BeginBoot()
	if err != nil {
		t.Fatalf("BeginBoot failed: %v", err)
	}
	return attempt
}

func mustReport(t *testing.T, b *impl.BootEntryFallback, token string, success bool) impl.BootOutcome {
	t.Helper()
	outcome, err := b.ReportResult(token, success)
	if err != nil {
		t.Fatalf("ReportResult failed: %v", err)
	}
	return outcome
}

func TestAddEntryRegistersEntry(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	entries := b.Entries()
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if entries[0].ID != "e1" || entries[0].Label != "primary" {
		t.Fatalf("entry = %+v", entries[0])
	}
	if entries[0].MaxAttempts != 3 {
		t.Fatalf("default attempts = %d, want 3", entries[0].MaxAttempts)
	}
	if entries[0].OneTime {
		t.Fatalf("entry marked one time unexpectedly: %+v", entries[0])
	}
}

func TestAddEntryRejectsDuplicate(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	if err := b.AddEntry(impl.BootEntry{ID: "e1", Label: "secondary"}); !errors.Is(err, impl.ErrDuplicateEntry) {
		t.Fatalf("duplicate error = %v, want ErrDuplicateEntry", err)
	}
	if entries := b.Entries(); len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
}

func TestAddEntryRejectsInvalidEntry(t *testing.T) {
	b := newFallback()

	if err := b.AddEntry(impl.BootEntry{ID: " ", Label: "primary"}); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("blank id error = %v, want ErrInvalidEntry", err)
	}
	if err := b.AddEntry(impl.BootEntry{ID: "e1", Label: "  "}); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("blank label error = %v, want ErrInvalidEntry", err)
	}
	if err := b.AddEntry(impl.BootEntry{ID: "e2", Label: "secondary", MaxAttempts: -1}); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("negative attempts error = %v, want ErrInvalidEntry", err)
	}
	if entries := b.Entries(); len(entries) != 0 {
		t.Fatalf("entries = %d, want 0", len(entries))
	}
}

func TestAddEntryEnforcesLimit(t *testing.T) {
	b := impl.NewBootEntryFallback(impl.FallbackOptions{MaxEntries: 2, MaxAttempts: 2, MaxFallbackDepth: 2})

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	if err := b.AddEntry(impl.BootEntry{ID: "e3", Label: "third"}); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("third entry error = %v, want ErrEntryLimit", err)
	}
	if entries := b.Entries(); len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
}

func TestSetOrderRejectsUnknownEntry(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	if err := b.SetOrder([]string{"ghost"}); !errors.Is(err, impl.ErrUnknownEntry) {
		t.Fatalf("unknown order error = %v, want ErrUnknownEntry", err)
	}
	if attempt := mustBegin(t, b); attempt.EntryID != "e1" {
		t.Fatalf("boot entry after rejected order = %q, want e1", attempt.EntryID)
	}
}

func TestSetOrderRejectsDuplicatesAndEmpty(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	if err := b.SetOrder([]string{"e1", "e1"}); !errors.Is(err, impl.ErrInvalidOrder) {
		t.Fatalf("duplicate order error = %v, want ErrInvalidOrder", err)
	}
	if err := b.SetOrder(nil); !errors.Is(err, impl.ErrInvalidOrder) {
		t.Fatalf("empty order error = %v, want ErrInvalidOrder", err)
	}
}

func TestSetOrderEnforcesDepth(t *testing.T) {
	b := impl.NewBootEntryFallback(impl.FallbackOptions{MaxEntries: 4, MaxAttempts: 2, MaxFallbackDepth: 2})

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e3", Label: "third"})
	if err := b.SetOrder([]string{"e1", "e2", "e3"}); !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("deep order error = %v, want ErrDepthExceeded", err)
	}
	if attempt := mustBegin(t, b); attempt.EntryID != "e1" {
		t.Fatalf("boot entry after rejected order = %q, want e1", attempt.EntryID)
	}
}

func TestBeginBootPicksFirstEntry(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	attempt := mustBegin(t, b)
	if attempt.EntryID != "e1" {
		t.Fatalf("entry = %q, want e1", attempt.EntryID)
	}
	if attempt.Token == "" {
		t.Fatal("BeginBoot returned an empty token")
	}
	if attempt.Generation != 1 {
		t.Fatalf("generation = %d, want 1", attempt.Generation)
	}
}

func TestBeginBootFollowsConfiguredOrder(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	if err := b.SetOrder([]string{"e2", "e1"}); err != nil {
		t.Fatalf("SetOrder failed: %v", err)
	}
	if attempt := mustBegin(t, b); attempt.EntryID != "e2" {
		t.Fatalf("entry = %q, want e2", attempt.EntryID)
	}
}

func TestReportFailureFallsBackInOrder(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	first := mustBegin(t, b)
	outcome := mustReport(t, b, first.Token, false)
	if outcome.EntryID != "e1" || outcome.Success {
		t.Fatalf("outcome = %+v, want failed e1", outcome)
	}
	if outcome.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", outcome.Attempts)
	}
	if next := mustBegin(t, b); next.EntryID != "e2" {
		t.Fatalf("fallback entry = %q, want e2", next.EntryID)
	}
}

func TestReportSuccessUpdatesLastGood(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	attempt := mustBegin(t, b)
	outcome := mustReport(t, b, attempt.Token, true)
	if !outcome.Success || outcome.EntryID != "e1" || outcome.LastGood != "e1" {
		t.Fatalf("outcome = %+v, want successful e1 as last good", outcome)
	}
	good, ok := b.LastGood()
	if !ok || good != "e1" {
		t.Fatalf("LastGood() = %q ok=%v, want e1", good, ok)
	}
}

func TestReportRejectsStaleToken(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	attempt := mustBegin(t, b)
	mustReport(t, b, attempt.Token, true)
	if _, err := b.ReportResult(attempt.Token, false); !errors.Is(err, impl.ErrStaleAttempt) {
		t.Fatalf("repeated token error = %v, want ErrStaleAttempt", err)
	}
}

func TestExhaustedEntryIsSkipped(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary", MaxAttempts: 1})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary", MaxAttempts: 2})

	first := mustBegin(t, b)
	mustReport(t, b, first.Token, false)
	second := mustBegin(t, b)
	mustReport(t, b, second.Token, false)
	third := mustBegin(t, b)
	if third.EntryID != "e2" {
		t.Fatalf("third entry = %q, want e2 because e1 is exhausted", third.EntryID)
	}
	outcome := mustReport(t, b, third.Token, false)
	if outcome.Attempts != 2 {
		t.Fatalf("e2 attempts = %d, want 2", outcome.Attempts)
	}
}

func TestMarkGoodValidatesEntry(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	if _, ok := b.LastGood(); ok {
		t.Fatal("LastGood reported a value before any success")
	}
	if err := b.MarkGood("e2"); err != nil {
		t.Fatalf("MarkGood failed: %v", err)
	}
	if good, ok := b.LastGood(); !ok || good != "e2" {
		t.Fatalf("LastGood() = %q ok=%v, want e2", good, ok)
	}
	if err := b.MarkGood("ghost"); !errors.Is(err, impl.ErrUnknownEntry) {
		t.Fatalf("unknown mark error = %v, want ErrUnknownEntry", err)
	}
}

func TestSnapshotRestoreKeepsAttempts(t *testing.T) {
	b := newFallback()

	mustAddEntry(t, b, impl.BootEntry{ID: "e1", Label: "primary"})
	mustAddEntry(t, b, impl.BootEntry{ID: "e2", Label: "secondary"})
	first := mustBegin(t, b)
	mustReport(t, b, first.Token, false)
	second := mustBegin(t, b)
	mustReport(t, b, second.Token, true)

	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newFallback()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if good, ok := restored.LastGood(); !ok || good != "e2" {
		t.Fatalf("restored LastGood = %q ok=%v, want e2", good, ok)
	}
	entries := restored.Entries()
	if len(entries) != 2 {
		t.Fatalf("restored entries = %d, want 2", len(entries))
	}
	if entries[0].ID != "e1" || entries[0].MaxAttempts != 3 {
		t.Fatalf("restored first entry = %+v", entries[0])
	}
	if next := mustBegin(t, restored); next.EntryID != "e1" {
		t.Fatalf("next boot after restore = %q, want e1", next.EntryID)
	}

	if err := restored.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if entries := restored.Entries(); len(entries) != 2 {
		t.Fatalf("rejected restore damaged entries: %d", len(entries))
	}
}
