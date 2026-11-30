package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-data-analysis2-01"
)

func newLedger(cfg impl.LedgerConfig) *impl.LocalDayBucketLedger {
	l := impl.NewLocalDayBucketLedger(cfg)
	l.SetNow(time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	return l
}

func registerStore(t *testing.T, l *impl.LocalDayBucketLedger, id, zone string) {
	t.Helper()
	if err := l.RegisterStore(impl.StoreSpec{ID: id, Zone: zone, RuleVersion: 4}); err != nil {
		t.Fatalf("RegisterStore(%q) failed: %v", id, err)
	}
}

func at(hour int) time.Time {
	return time.Date(2026, 11, 20, hour, 0, 0, 0, time.UTC)
}

func mustAssign(t *testing.T, l *impl.LocalDayBucketLedger, id, store string, when time.Time, amount int64) impl.BucketKey {
	t.Helper()
	key, err := l.Assign(impl.Event{ID: id, Store: store, OccurredAt: when, Amount: amount})
	if err != nil {
		t.Fatalf("Assign(%q) failed: %v", id, err)
	}
	return key
}

func TestLedgerDefaultsApplyToZeroConfig(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	limits := l.Limits()
	if limits.MaxOpenBucketsPerStore != impl.DefaultMaxOpenBuckets {
		t.Fatalf("MaxOpenBucketsPerStore = %d, want %d", limits.MaxOpenBucketsPerStore, impl.DefaultMaxOpenBuckets)
	}
	if limits.MaxPendingLate != impl.DefaultMaxPendingLate {
		t.Fatalf("MaxPendingLate = %d, want %d", limits.MaxPendingLate, impl.DefaultMaxPendingLate)
	}
}

func TestRegisterStoreValidatesDeclaration(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	if err := l.RegisterStore(impl.StoreSpec{ID: "  ", Zone: "UTC"}); !errors.Is(err, impl.ErrInvalidStore) {
		t.Fatalf("blank store error = %v, want ErrInvalidStore", err)
	}
	if err := l.RegisterStore(impl.StoreSpec{ID: "s-1", Zone: "Mars/Olympus"}); !errors.Is(err, impl.ErrUnknownZone) {
		t.Fatalf("bad zone error = %v, want ErrUnknownZone", err)
	}
	if err := l.RegisterStore(impl.StoreSpec{ID: "s-1", Zone: "UTC", RuleVersion: 2}); err != nil {
		t.Fatalf("RegisterStore failed: %v", err)
	}
	if err := l.RegisterStore(impl.StoreSpec{ID: "s-1", Zone: "UTC", RuleVersion: 3}); !errors.Is(err, impl.ErrDuplicateStore) {
		t.Fatalf("duplicate store error = %v, want ErrDuplicateStore", err)
	}
}

func TestAssignBucketsByStoreLocalDay(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "sh-1", "Asia/Shanghai")
	registerStore(t, l, "utc-1", "UTC")

	k1 := mustAssign(t, l, "e1", "sh-1", time.Date(2026, 11, 20, 23, 30, 0, 0, time.UTC), 120)
	if k1.Store != "sh-1" || k1.Day != "2026-11-21" {
		t.Fatalf("shanghai bucket = %+v, want sh-1/2026-11-21", k1)
	}
	k2 := mustAssign(t, l, "e2", "utc-1", time.Date(2026, 11, 20, 23, 30, 0, 0, time.UTC), 80)
	if k2.Store != "utc-1" || k2.Day != "2026-11-20" {
		t.Fatalf("utc bucket = %+v, want utc-1/2026-11-20", k2)
	}
}

func TestAssignAcrossDSTRepeatedHourKeepsLocalDay(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "ny-1", "America/New_York")

	// 2026-11-01 is the fall back day: 05:30Z is 01:30 EDT and 06:30Z is the
	// repeated 01:30 EST. Both instants belong to the same local day.
	first := mustAssign(t, l, "e1", "ny-1", time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC), 40)
	second := mustAssign(t, l, "e2", "ny-1", time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC), 60)
	if first.Day != "2026-11-01" || second.Day != "2026-11-01" {
		t.Fatalf("fallback day keys = %q/%q, want both 2026-11-01", first.Day, second.Day)
	}

	totals, err := l.Totals("ny-1", "2026-11-01")
	if err != nil {
		t.Fatalf("Totals failed: %v", err)
	}
	if totals.Net != 100 || totals.EventCount != 2 {
		t.Fatalf("totals = %+v, want net 100 with 2 events", totals)
	}
}

func TestAssignRejectsDuplicateEventID(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 500)

	_, err := l.Assign(impl.Event{ID: "e1", Store: "s-1", OccurredAt: at(10), Amount: 500})
	if !errors.Is(err, impl.ErrDuplicateEvent) {
		t.Fatalf("duplicate event error = %v, want ErrDuplicateEvent", err)
	}
	totals, terr := l.Totals("s-1", "2026-11-20")
	if terr != nil {
		t.Fatalf("Totals failed: %v", terr)
	}
	if totals.EventCount != 1 || totals.Net != 500 {
		t.Fatalf("totals after duplicate = %+v, want one event of 500", totals)
	}
}

func TestAssignAfterCloseQueuesPendingLate(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 100)

	if _, err := l.CloseDay("s-1", "2026-11-20"); err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}
	_, err := l.Assign(impl.Event{ID: "e2", Store: "s-1", OccurredAt: at(10), Amount: 900})
	if !errors.Is(err, impl.ErrBucketClosed) {
		t.Fatalf("late assign error = %v, want ErrBucketClosed", err)
	}

	pending, perr := l.PendingLate("s-1")
	if perr != nil {
		t.Fatalf("PendingLate failed: %v", perr)
	}
	if len(pending) != 1 {
		t.Fatalf("pending late count = %d, want 1", len(pending))
	}
	if pending[0].ID != "e2" {
		t.Fatalf("pending late event = %q, want e2", pending[0].ID)
	}

	totals, terr := l.Totals("s-1", "2026-11-20")
	if terr != nil {
		t.Fatalf("Totals failed: %v", terr)
	}
	if totals.Net != 100 || totals.EventCount != 1 || !totals.Closed {
		t.Fatalf("totals after late event = %+v, want net 100 closed with 1 event", totals)
	}
}

func TestCloseDayMarksBucketClosed(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 300)

	res, err := l.CloseDay("s-1", "2026-11-20")
	if err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}
	if !res.Bucket.Closed || res.Bucket.EventCount != 1 {
		t.Fatalf("close result = %+v, want closed bucket with 1 event", res.Bucket)
	}
	if _, err := l.CloseDay("s-1", "2026-11-20"); !errors.Is(err, impl.ErrAlreadyClosed) {
		t.Fatalf("second close error = %v, want ErrAlreadyClosed", err)
	}
}

func TestAmendRequiresClosedBucket(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 100)

	if _, err := l.Amend("s-1", "2026-11-20", "e1", -10, "entry error"); !errors.Is(err, impl.ErrNotClosed) {
		t.Fatalf("amend on open bucket error = %v, want ErrNotClosed", err)
	}
}

func TestAmendAppliesDeltaAndKeepsOriginal(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 100)
	if _, err := l.CloseDay("s-1", "2026-11-20"); err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}

	amend, err := l.Amend("s-1", "2026-11-20", "e1", -30, "price correction")
	if err != nil {
		t.Fatalf("Amend failed: %v", err)
	}
	if amend.Original != 100 || amend.Delta != -30 || amend.Total != 70 {
		t.Fatalf("amendment = %+v, want original 100 delta -30 total 70", amend)
	}
	if amend.Reason != "price correction" {
		t.Fatalf("amendment reason = %q", amend.Reason)
	}

	totals, terr := l.Totals("s-1", "2026-11-20")
	if terr != nil {
		t.Fatalf("Totals failed: %v", terr)
	}
	if totals.Gross != 100 || totals.Adjustment != -30 || totals.Net != 70 {
		t.Fatalf("totals = %+v, want gross 100 adjustment -30 net 70", totals)
	}
	bucket, berr := l.BucketOf("s-1", "2026-11-20")
	if berr != nil {
		t.Fatalf("BucketOf failed: %v", berr)
	}
	if bucket.AmendmentCount != 1 || bucket.EventCount != 1 || !bucket.Closed {
		t.Fatalf("bucket after amend = %+v", bucket)
	}
}

func TestAmendRejectsDuplicateAmendment(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 100)
	if _, err := l.CloseDay("s-1", "2026-11-20"); err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}
	if _, err := l.Amend("s-1", "2026-11-20", "e1", -10, "first correction"); err != nil {
		t.Fatalf("first Amend failed: %v", err)
	}
	if _, err := l.Amend("s-1", "2026-11-20", "e1", -5, "second correction"); !errors.Is(err, impl.ErrDuplicateAmend) {
		t.Fatalf("second amendment error = %v, want ErrDuplicateAmend", err)
	}
}

func TestAmendRequiresReason(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 100)
	if _, err := l.CloseDay("s-1", "2026-11-20"); err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}
	if _, err := l.Amend("s-1", "2026-11-20", "e1", 5, "   "); !errors.Is(err, impl.ErrAmendReason) {
		t.Fatalf("blank reason error = %v, want ErrAmendReason", err)
	}
}

func TestTotalsReportGrossAdjustmentAndNet(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 250)
	mustAssign(t, l, "e2", "s-1", at(11), 150)
	if _, err := l.CloseDay("s-1", "2026-11-20"); err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}
	if _, err := l.Amend("s-1", "2026-11-20", "e1", -50, "refund"); err != nil {
		t.Fatalf("first Amend failed: %v", err)
	}
	if _, err := l.Amend("s-1", "2026-11-20", "e2", 25, "rounding"); err != nil {
		t.Fatalf("second Amend failed: %v", err)
	}

	totals, err := l.Totals("s-1", "2026-11-20")
	if err != nil {
		t.Fatalf("Totals failed: %v", err)
	}
	if totals.Gross != 400 || totals.Adjustment != -25 || totals.Net != 375 {
		t.Fatalf("totals = %+v, want gross 400 adjustment -25 net 375", totals)
	}
	if totals.EventCount != 2 || totals.AmendmentCount != 2 {
		t.Fatalf("totals counts = %d/%d, want 2/2", totals.EventCount, totals.AmendmentCount)
	}
}

func TestOpenBucketLimitRejectsNewDay(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxOpenBucketsPerStore: 2, MaxPendingLate: 4})
	registerStore(t, l, "s-1", "UTC")

	mustAssign(t, l, "e1", "s-1", time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC), 10)
	mustAssign(t, l, "e2", "s-1", time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC), 10)
	_, err := l.Assign(impl.Event{ID: "e3", Store: "s-1", OccurredAt: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC), Amount: 10})
	if !errors.Is(err, impl.ErrBucketLimit) {
		t.Fatalf("third day error = %v, want ErrBucketLimit", err)
	}
	if _, berr := l.BucketOf("s-1", "2026-11-20"); !errors.Is(berr, impl.ErrBucketNotFound) {
		t.Fatalf("rejected day bucket error = %v, want ErrBucketNotFound", berr)
	}
}

func TestPendingLateLimitEnforced(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxOpenBucketsPerStore: 4, MaxPendingLate: 2})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 100)
	if _, err := l.CloseDay("s-1", "2026-11-20"); err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}

	for _, id := range []string{"e2", "e3"} {
		if _, err := l.Assign(impl.Event{ID: id, Store: "s-1", OccurredAt: at(10), Amount: 1}); !errors.Is(err, impl.ErrBucketClosed) {
			t.Fatalf("late assign %s error = %v, want ErrBucketClosed", id, err)
		}
	}
	if _, err := l.Assign(impl.Event{ID: "e4", Store: "s-1", OccurredAt: at(11), Amount: 1}); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("overflow assign error = %v, want ErrPendingLimit", err)
	}
	pending, err := l.PendingLate("s-1")
	if err != nil {
		t.Fatalf("PendingLate failed: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("pending late count = %d, want 2", len(pending))
	}
}

func TestSnapshotRestoreKeepsClosedBucketsAndAmendments(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxOpenBucketsPerStore: 4, MaxPendingLate: 4})
	registerStore(t, l, "s-1", "UTC")
	mustAssign(t, l, "e1", "s-1", at(9), 100)
	mustAssign(t, l, "e2", "s-1", at(10), 100)
	if _, err := l.CloseDay("s-1", "2026-11-20"); err != nil {
		t.Fatalf("CloseDay failed: %v", err)
	}
	if _, err := l.Amend("s-1", "2026-11-20", "e1", -20, "price correction"); err != nil {
		t.Fatalf("Amend failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewLocalDayBucketLedger(impl.LedgerConfig{MaxOpenBucketsPerStore: 3, MaxPendingLate: 5})
	restored.SetNow(time.Date(2026, 11, 20, 13, 0, 0, 0, time.UTC))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	totals, terr := restored.Totals("s-1", "2026-11-20")
	if terr != nil {
		t.Fatalf("Totals after restore failed: %v", terr)
	}
	if totals.Net != 180 || totals.EventCount != 2 || totals.AmendmentCount != 1 || !totals.Closed {
		t.Fatalf("restored totals = %+v, want net 180 with 2 events and 1 amendment", totals)
	}
	bucket, berr := restored.BucketOf("s-1", "2026-11-20")
	if berr != nil {
		t.Fatalf("BucketOf after restore failed: %v", berr)
	}
	if bucket.AmendmentCount != 1 || bucket.RuleVersion != 4 {
		t.Fatalf("restored bucket = %+v, want amendment count 1 and rule version 4", bucket)
	}
}
