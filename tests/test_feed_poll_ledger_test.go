package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-data-crawl-02"
)

var ledgerBase = time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)

func newLedger(t *testing.T) *impl.FeedPollLedger {
	t.Helper()
	l := impl.NewFeedPollLedger(impl.LedgerConfig{
		MaxFeeds:          3,
		MaxEntriesPerFeed: 3,
		MaxFetchBatch:     4,
		MaxTombstones:     2,
		DefaultInterval:   10 * time.Minute,
		DefaultBackfill:   2 * time.Hour,
	})
	l.SetNow(ledgerBase)
	return l
}

func feedConfig(id string) impl.FeedConfig {
	return impl.FeedConfig{
		ID:             id,
		URL:            "https://" + id + ".example/feed",
		Interval:       10 * time.Minute,
		MaxBackoff:     40 * time.Minute,
		BackfillWindow: 2 * time.Hour,
	}
}

func mustFeed(t *testing.T, l *impl.FeedPollLedger, id string) {
	t.Helper()
	if err := l.RegisterFeed(feedConfig(id)); err != nil {
		t.Fatalf("RegisterFeed(%s) failed: %v", id, err)
	}
}

func feedItem(guid string, published, updated time.Time) impl.FeedItem {
	return impl.FeedItem{GUID: guid, Title: "title " + guid, PublishedAt: published, UpdatedAt: updated}
}

func TestRegisterFeedRejectsBlankAndDuplicate(t *testing.T) {
	l := newLedger(t)

	if err := l.RegisterFeed(impl.FeedConfig{ID: "   "}); !errors.Is(err, impl.ErrInvalidFeed) {
		t.Fatalf("blank feed error = %v, want ErrInvalidFeed", err)
	}
	mustFeed(t, l, "f1")
	if err := l.RegisterFeed(feedConfig("f1")); !errors.Is(err, impl.ErrDuplicateFeed) {
		t.Fatalf("duplicate feed error = %v, want ErrDuplicateFeed", err)
	}
}

func TestRegisterFeedRejectsInvalidBackoff(t *testing.T) {
	l := newLedger(t)

	zero := feedConfig("f1")
	zero.Interval = 0
	if err := l.RegisterFeed(zero); !errors.Is(err, impl.ErrInvalidBackoff) {
		t.Fatalf("zero interval error = %v, want ErrInvalidBackoff", err)
	}
	short := feedConfig("f1")
	short.MaxBackoff = 5 * time.Minute
	if err := l.RegisterFeed(short); !errors.Is(err, impl.ErrInvalidBackoff) {
		t.Fatalf("short backoff error = %v, want ErrInvalidBackoff", err)
	}
	negative := feedConfig("f1")
	negative.BackfillWindow = -time.Hour
	if err := l.RegisterFeed(negative); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("negative backfill error = %v, want ErrInvalidWindow", err)
	}
}

func TestRegisterFeedEnforcesFeedLimit(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")
	mustFeed(t, l, "f2")
	mustFeed(t, l, "f3")

	if err := l.RegisterFeed(feedConfig("f4")); !errors.Is(err, impl.ErrFeedLimit) {
		t.Fatalf("feed limit error = %v, want ErrFeedLimit", err)
	}
}

func TestPollRejectsUnknownFeed(t *testing.T) {
	l := newLedger(t)

	if _, err := l.Poll("missing", nil, nil); !errors.Is(err, impl.ErrFeedNotFound) {
		t.Fatalf("unknown feed poll error = %v, want ErrFeedNotFound", err)
	}
}

func TestPollCountsNewAndUpdated(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	first := []impl.FeedItem{
		feedItem("a", ledgerBase.Add(-2*time.Hour), ledgerBase.Add(-time.Hour)),
		feedItem("b", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute)),
	}
	result, err := l.Poll("f1", first, nil)
	if err != nil {
		t.Fatalf("first Poll failed: %v", err)
	}
	if result.Fetched != 2 || result.Created != 2 || result.Updated != 0 || result.Skipped != 0 {
		t.Fatalf("first poll result = %+v", result)
	}
	if !result.Cursor.Equal(ledgerBase.Add(-30 * time.Minute)) {
		t.Fatalf("cursor = %v, want %v", result.Cursor, ledgerBase.Add(-30*time.Minute))
	}

	second := []impl.FeedItem{
		feedItem("a", ledgerBase.Add(-2*time.Hour), ledgerBase.Add(-10*time.Minute)),
		feedItem("c", ledgerBase.Add(-time.Hour), ledgerBase.Add(-5*time.Minute)),
	}
	result, err = l.Poll("f1", second, nil)
	if err != nil {
		t.Fatalf("second Poll failed: %v", err)
	}
	if result.Created != 1 || result.Updated != 1 || result.Skipped != 0 {
		t.Fatalf("second poll result = %+v", result)
	}
	if !result.Cursor.Equal(ledgerBase.Add(-5 * time.Minute)) {
		t.Fatalf("cursor = %v, want %v", result.Cursor, ledgerBase.Add(-5*time.Minute))
	}
	state, err := l.Query("f1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Entries != 3 {
		t.Fatalf("entry count = %d, want 3", state.Entries)
	}
}

func TestPollSkipsUnchangedEntries(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	item := feedItem("a", ledgerBase.Add(-2*time.Hour), ledgerBase.Add(-time.Hour))
	if _, err := l.Poll("f1", []impl.FeedItem{item}, nil); err != nil {
		t.Fatalf("first Poll failed: %v", err)
	}
	result, err := l.Poll("f1", []impl.FeedItem{item}, nil)
	if err != nil {
		t.Fatalf("second Poll failed: %v", err)
	}
	if result.Skipped != 1 || result.Created != 0 || result.Updated != 0 {
		t.Fatalf("unchanged poll result = %+v", result)
	}
}

func TestPollRejectsMissingPublishedAtomically(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	missing := impl.FeedItem{GUID: "a", Title: "no time"}
	if _, err := l.Poll("f1", []impl.FeedItem{missing}, nil); !errors.Is(err, impl.ErrMissingPublished) {
		t.Fatalf("missing published error = %v, want ErrMissingPublished", err)
	}
	blank := impl.FeedItem{GUID: "  ", Title: "blank", PublishedAt: ledgerBase.Add(-time.Hour)}
	if _, err := l.Poll("f1", []impl.FeedItem{blank}, nil); !errors.Is(err, impl.ErrInvalidGUID) {
		t.Fatalf("blank guid error = %v, want ErrInvalidGUID", err)
	}
	state, err := l.Query("f1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Entries != 0 {
		t.Fatalf("entries after rejected batches = %d, want 0", state.Entries)
	}
}

func TestPollRejectsUpdatedBeforePublished(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	regressed := impl.FeedItem{
		GUID:        "a",
		Title:       "regressed",
		PublishedAt: ledgerBase.Add(-time.Hour),
		UpdatedAt:   ledgerBase.Add(-2 * time.Hour),
	}
	if _, err := l.Poll("f1", []impl.FeedItem{regressed}, nil); !errors.Is(err, impl.ErrTimeRegression) {
		t.Fatalf("regressed item error = %v, want ErrTimeRegression", err)
	}
	state, err := l.Query("f1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Entries != 0 {
		t.Fatalf("entries after rejected batch = %d, want 0", state.Entries)
	}
	good := feedItem("b", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))
	result, err := l.Poll("f1", []impl.FeedItem{good}, nil)
	if err != nil || result.Created != 1 {
		t.Fatalf("valid poll = (%+v,%v), want one created entry", result, err)
	}
}

func TestPollEnforcesBatchLimit(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	items := make([]impl.FeedItem, 0, 5)
	for i := 0; i < 5; i++ {
		items = append(items, feedItem("g"+string(rune('a'+i)), ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute)))
	}
	if _, err := l.Poll("f1", items, nil); !errors.Is(err, impl.ErrBatchLimit) {
		t.Fatalf("batch limit error = %v, want ErrBatchLimit", err)
	}
	state, err := l.Query("f1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Entries != 0 {
		t.Fatalf("entries after oversized batch = %d, want 0", state.Entries)
	}
}

func TestPollSchedulesNextRunByInterval(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	if due := l.Due(); len(due) != 0 {
		t.Fatalf("due immediately after registration = %v, want none", due)
	}
	l.SetNow(ledgerBase.Add(10 * time.Minute))
	due := l.Due()
	if len(due) != 1 || due[0] != "f1" {
		t.Fatalf("due at first interval = %v, want [f1]", due)
	}
	item := feedItem("a", ledgerBase.Add(time.Minute), ledgerBase.Add(2*time.Minute))
	if _, err := l.Poll("f1", []impl.FeedItem{item}, nil); err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	if due := l.Due(); len(due) != 0 {
		t.Fatalf("due right after successful poll = %v, want none", due)
	}
	l.SetNow(ledgerBase.Add(20 * time.Minute))
	if due := l.Due(); len(due) != 1 || due[0] != "f1" {
		t.Fatalf("due at second interval = %v, want [f1]", due)
	}
}

func TestUpsertEntryRejectsBlankGUIDAndUnknownFeed(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	blank := feedItem("  ", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))
	if _, err := l.UpsertEntry("f1", blank); !errors.Is(err, impl.ErrInvalidGUID) {
		t.Fatalf("blank upsert guid error = %v, want ErrInvalidGUID", err)
	}
	good := feedItem("a", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))
	if _, err := l.UpsertEntry("missing", good); !errors.Is(err, impl.ErrFeedNotFound) {
		t.Fatalf("unknown feed upsert error = %v, want ErrFeedNotFound", err)
	}
}

func TestUpsertEntryEnforcesEntryLimit(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")

	for _, guid := range []string{"e1", "e2", "e3"} {
		result, err := l.UpsertEntry("f1", feedItem(guid, ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute)))
		if err != nil {
			t.Fatalf("UpsertEntry(%s) failed: %v", guid, err)
		}
		if !result.Created {
			t.Fatalf("UpsertEntry(%s) = %+v, want created", guid, result)
		}
	}
	if _, err := l.UpsertEntry("f1", feedItem("e4", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("entry limit error = %v, want ErrEntryLimit", err)
	}
	state, err := l.Query("f1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Entries != 3 {
		t.Fatalf("entry count = %d, want 3", state.Entries)
	}
}

func TestTombstoneRemovesFromSince(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")
	if _, err := l.UpsertEntry("f1", feedItem("a", ledgerBase.Add(-2*time.Hour), ledgerBase.Add(-time.Hour))); err != nil {
		t.Fatalf("upsert a failed: %v", err)
	}
	if _, err := l.UpsertEntry("f1", feedItem("b", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))); err != nil {
		t.Fatalf("upsert b failed: %v", err)
	}

	entries, err := l.Since("f1", ledgerBase.Add(-3*time.Hour))
	if err != nil {
		t.Fatalf("Since failed: %v", err)
	}
	if len(entries) != 2 || entries[0].GUID != "a" || entries[1].GUID != "b" {
		t.Fatalf("initial since = %+v, want [a b]", entries)
	}
	if err := l.Tombstone("f1", "a", ledgerBase); err != nil {
		t.Fatalf("Tombstone failed: %v", err)
	}
	entries, err = l.Since("f1", ledgerBase.Add(-3*time.Hour))
	if err != nil {
		t.Fatalf("Since after tombstone failed: %v", err)
	}
	if len(entries) != 1 || entries[0].GUID != "b" {
		t.Fatalf("since after tombstone = %+v, want [b]", entries)
	}
	state, err := l.Query("f1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Entries != 1 || state.Tombstones != 1 {
		t.Fatalf("state after tombstone = %+v", state)
	}
	if err := l.Tombstone("f1", "missing", ledgerBase); !errors.Is(err, impl.ErrEntryNotFound) {
		t.Fatalf("unknown tombstone error = %v, want ErrEntryNotFound", err)
	}
}

func TestTombstoneEnforcesLimit(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")
	for _, guid := range []string{"e1", "e2", "e3"} {
		if _, err := l.UpsertEntry("f1", feedItem(guid, ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))); err != nil {
			t.Fatalf("upsert %s failed: %v", guid, err)
		}
	}
	if err := l.Tombstone("f1", "e1", ledgerBase); err != nil {
		t.Fatalf("tombstone e1 failed: %v", err)
	}
	if err := l.Tombstone("f1", "e2", ledgerBase); err != nil {
		t.Fatalf("tombstone e2 failed: %v", err)
	}
	if err := l.Tombstone("f1", "e3", ledgerBase); !errors.Is(err, impl.ErrTombstoneLimit) {
		t.Fatalf("tombstone limit error = %v, want ErrTombstoneLimit", err)
	}
	state, err := l.Query("f1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Tombstones != 2 || state.Entries != 1 {
		t.Fatalf("state at tombstone limit = %+v", state)
	}
}

func TestSnapshotRestoreKeepsCursorAndTombstones(t *testing.T) {
	l := newLedger(t)
	mustFeed(t, l, "f1")
	if _, err := l.UpsertEntry("f1", feedItem("a", ledgerBase.Add(-2*time.Hour), ledgerBase.Add(-time.Hour))); err != nil {
		t.Fatalf("upsert a failed: %v", err)
	}
	if _, err := l.UpsertEntry("f1", feedItem("b", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))); err != nil {
		t.Fatalf("upsert b failed: %v", err)
	}
	if err := l.Tombstone("f1", "a", ledgerBase); err != nil {
		t.Fatalf("Tombstone failed: %v", err)
	}

	snapshot, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snapshot) == 0 {
		t.Fatalf("snapshot payload is empty")
	}

	restored := newLedger(t)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restored.Query("f1")
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if state.Entries != 1 || state.Tombstones != 1 {
		t.Fatalf("restored state = %+v", state)
	}
	if !state.Cursor.Equal(ledgerBase.Add(-30 * time.Minute)) {
		t.Fatalf("restored cursor = %v, want %v", state.Cursor, ledgerBase.Add(-30*time.Minute))
	}

	result, err := restored.Poll("f1", []impl.FeedItem{feedItem("b", ledgerBase.Add(-time.Hour), ledgerBase.Add(-30*time.Minute))}, nil)
	if err != nil {
		t.Fatalf("poll known entry after restore failed: %v", err)
	}
	if result.Skipped != 1 || result.Created != 0 {
		t.Fatalf("known entry after restore = %+v, want skipped", result)
	}
	result, err = restored.Poll("f1", []impl.FeedItem{feedItem("a", ledgerBase.Add(-2*time.Hour), ledgerBase.Add(-time.Hour))}, nil)
	if err != nil {
		t.Fatalf("poll tombstoned entry failed: %v", err)
	}
	if result.Skipped != 1 || result.Created != 0 {
		t.Fatalf("tombstoned entry after restore = %+v, want skipped", result)
	}

	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	state, err = restored.Query("f1")
	if err != nil || state.Entries != 1 {
		t.Fatalf("state after failed restore = (%+v,%v)", state, err)
	}
}
