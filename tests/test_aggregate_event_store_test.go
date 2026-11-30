package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-app-server-01"
)

func storeConfig() impl.EventStoreConfig {
	return impl.EventStoreConfig{
		MaxEventsPerStream: 16,
		MaxEventsPerAppend: 4,
		MaxSnapshots:       4,
		MaxStreams:         8,
	}
}

func mustCreateStream(t *testing.T, s *impl.AggregateEventStore, id string) {
	t.Helper()
	if err := s.CreateStream(id); err != nil {
		t.Fatalf("CreateStream(%q) failed: %v", id, err)
	}
}

func mustAppend(t *testing.T, s *impl.AggregateEventStore, id, commandID string, expectedVersion int, kinds ...string) int {
	t.Helper()
	events := make([]impl.Event, 0, len(kinds))
	for _, kind := range kinds {
		events = append(events, impl.Event{Kind: kind, Payload: kind + "-body"})
	}
	version, err := s.Append(id, commandID, expectedVersion, events)
	if err != nil {
		t.Fatalf("Append(%q,%q,%d) failed: %v", id, commandID, expectedVersion, err)
	}
	return version
}

func TestCreateStreamAndDuplicateRejected(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())

	if err := s.CreateStream("order-1"); err != nil {
		t.Fatalf("CreateStream(order-1) failed: %v", err)
	}
	if err := s.CreateStream("order-1"); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("duplicate CreateStream error = %v, want ErrStreamExists", err)
	}
	if err := s.CreateStream("   "); !errors.Is(err, impl.ErrInvalidAggregateID) {
		t.Fatalf("blank CreateStream error = %v, want ErrInvalidAggregateID", err)
	}
	if version, ok := s.StreamVersion("order-1"); !ok || version != 0 {
		t.Fatalf("StreamVersion(order-1) = %d,%v want 0,true", version, ok)
	}
}

func TestAppendAssignsContiguousVersions(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "order-1")

	if got := mustAppend(t, s, "order-1", "cmd-1", 0, "created", "updated"); got != 2 {
		t.Fatalf("first Append version = %d, want 2", got)
	}
	if got := mustAppend(t, s, "order-1", "cmd-2", 2, "updated"); got != 3 {
		t.Fatalf("second Append version = %d, want 3", got)
	}

	events, err := s.EventsAfter("order-1", 0)
	if err != nil {
		t.Fatalf("EventsAfter failed: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("event count = %d, want 3", len(events))
	}
	for i, event := range events {
		if event.Version != i+1 {
			t.Fatalf("events[%d].Version = %d, want %d", i, event.Version, i+1)
		}
		if event.AggregateID != "order-1" {
			t.Fatalf("events[%d].AggregateID = %q, want order-1", i, event.AggregateID)
		}
	}
	if events[0].Kind != "created" || events[2].Kind != "updated" {
		t.Fatalf("event kinds = %q..%q, want created..updated", events[0].Kind, events[2].Kind)
	}
}

func TestAppendVersionConflictWritesNothing(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened")

	_, err := s.Append("acct-1", "cmd-2", 5, []impl.Event{{Kind: "deposit"}})
	if !errors.Is(err, impl.ErrVersionConflict) {
		t.Fatalf("stale Append error = %v, want ErrVersionConflict", err)
	}
	if version, ok := s.StreamVersion("acct-1"); !ok || version != 1 {
		t.Fatalf("StreamVersion after conflict = %d,%v want 1,true", version, ok)
	}
	events, err := s.EventsAfter("acct-1", 0)
	if err != nil {
		t.Fatalf("EventsAfter failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("event count after conflict = %d, want 1", len(events))
	}
}

func TestAppendAfterConflictSucceeds(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened")

	if _, err := s.Append("acct-1", "cmd-2", 3, []impl.Event{{Kind: "deposit"}}); !errors.Is(err, impl.ErrVersionConflict) {
		t.Fatalf("stale Append error = %v, want ErrVersionConflict", err)
	}
	version, err := s.Append("acct-1", "cmd-3", 1, []impl.Event{{Kind: "deposit", Payload: "50"}})
	if err != nil {
		t.Fatalf("Append with correct version failed: %v", err)
	}
	if version != 2 {
		t.Fatalf("Append version = %d, want 2", version)
	}
	events, err := s.EventsAfter("acct-1", 0)
	if err != nil {
		t.Fatalf("EventsAfter failed: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("event count = %d, want 2", len(events))
	}
}

func TestEventsAfterFiltersByVersion(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened", "credited")
	mustAppend(t, s, "acct-1", "cmd-2", 2, "debited")

	tail, err := s.EventsAfter("acct-1", 1)
	if err != nil {
		t.Fatalf("EventsAfter(1) failed: %v", err)
	}
	if len(tail) != 2 || tail[0].Version != 2 || tail[1].Version != 3 {
		t.Fatalf("tail = %+v, want versions 2 and 3", tail)
	}
	empty, err := s.EventsAfter("acct-1", 3)
	if err != nil {
		t.Fatalf("EventsAfter(3) failed: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("tail after latest = %d events, want 0", len(empty))
	}
	if _, err := s.EventsAfter("missing", 0); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("EventsAfter on missing stream error = %v, want ErrStreamNotFound", err)
	}
}

func TestAppendRejectsEmptyBatch(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")

	if _, err := s.Append("acct-1", "cmd-1", 0, nil); !errors.Is(err, impl.ErrAppendEmpty) {
		t.Fatalf("empty Append error = %v, want ErrAppendEmpty", err)
	}
	if version, ok := s.StreamVersion("acct-1"); !ok || version != 0 {
		t.Fatalf("StreamVersion after empty Append = %d,%v want 0,true", version, ok)
	}
}

func TestAppendRejectsOversizedBatch(t *testing.T) {
	cfg := storeConfig()
	cfg.MaxEventsPerAppend = 2
	s := impl.NewAggregateEventStore(cfg)
	mustCreateStream(t, s, "acct-1")

	batch := []impl.Event{{Kind: "a"}, {Kind: "b"}, {Kind: "c"}}
	if _, err := s.Append("acct-1", "cmd-1", 0, batch); !errors.Is(err, impl.ErrAppendBatchTooLarge) {
		t.Fatalf("oversized Append error = %v, want ErrAppendBatchTooLarge", err)
	}
	if version, ok := s.StreamVersion("acct-1"); !ok || version != 0 {
		t.Fatalf("StreamVersion after oversized Append = %d,%v want 0,true", version, ok)
	}
}

func TestStreamEventCapacityRejectsAndKeepsExisting(t *testing.T) {
	cfg := storeConfig()
	cfg.MaxEventsPerStream = 3
	s := impl.NewAggregateEventStore(cfg)
	mustCreateStream(t, s, "acct-1")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "a", "b")

	if _, err := s.Append("acct-1", "cmd-2", 2, []impl.Event{{Kind: "c"}, {Kind: "d"}}); !errors.Is(err, impl.ErrStreamCapacity) {
		t.Fatalf("over-capacity Append error = %v, want ErrStreamCapacity", err)
	}
	if version, ok := s.StreamVersion("acct-1"); !ok || version != 2 {
		t.Fatalf("StreamVersion after rejection = %d,%v want 2,true", version, ok)
	}
	events, err := s.EventsAfter("acct-1", 0)
	if err != nil {
		t.Fatalf("EventsAfter failed: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("retained events = %d, want 2", len(events))
	}
}

func TestStreamCapacityRejectsNewStream(t *testing.T) {
	cfg := storeConfig()
	cfg.MaxStreams = 2
	s := impl.NewAggregateEventStore(cfg)
	mustCreateStream(t, s, "acct-1")
	mustCreateStream(t, s, "acct-2")

	if err := s.CreateStream("acct-3"); !errors.Is(err, impl.ErrStreamLimit) {
		t.Fatalf("third CreateStream error = %v, want ErrStreamLimit", err)
	}
	streams := s.Streams()
	if len(streams) != 2 {
		t.Fatalf("Streams length = %d, want 2", len(streams))
	}
	seen := map[string]bool{}
	for _, id := range streams {
		seen[id] = true
	}
	if !seen["acct-1"] || !seen["acct-2"] {
		t.Fatalf("Streams = %v, want acct-1 and acct-2", streams)
	}
}

func TestSaveSnapshotCapturesVersionWithoutBumpingStream(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened", "credited")

	snap, err := s.SaveSnapshot("acct-1", 2)
	if err != nil {
		t.Fatalf("SaveSnapshot failed: %v", err)
	}
	if snap.AggregateID != "acct-1" || snap.Version != 2 {
		t.Fatalf("snapshot = %+v, want acct-1 at version 2", snap)
	}
	if len(snap.Events) != 2 {
		t.Fatalf("snapshot events = %d, want 2", len(snap.Events))
	}
	if version, ok := s.StreamVersion("acct-1"); !ok || version != 2 {
		t.Fatalf("StreamVersion after snapshot = %d,%v want 2,true", version, ok)
	}
	loaded, ok := s.LoadSnapshot("acct-1")
	if !ok || loaded.Version != 2 {
		t.Fatalf("LoadSnapshot = %+v,%v want version 2", loaded, ok)
	}
}

func TestSnapshotCapacityRejectsExtraSnapshots(t *testing.T) {
	cfg := storeConfig()
	cfg.MaxSnapshots = 1
	s := impl.NewAggregateEventStore(cfg)
	mustCreateStream(t, s, "acct-1")
	mustCreateStream(t, s, "acct-2")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened")
	mustAppend(t, s, "acct-2", "cmd-2", 0, "opened")

	if _, err := s.SaveSnapshot("acct-1", 1); err != nil {
		t.Fatalf("first SaveSnapshot failed: %v", err)
	}
	if _, err := s.SaveSnapshot("acct-2", 1); !errors.Is(err, impl.ErrSnapshotLimit) {
		t.Fatalf("second snapshot error = %v, want ErrSnapshotLimit", err)
	}
	if _, ok := s.LoadSnapshot("acct-2"); ok {
		t.Fatal("snapshot for acct-2 stored despite limit")
	}
}

func TestReplayAppliesSnapshotThenTail(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened", "credited")
	if _, err := s.SaveSnapshot("acct-1", 1); err != nil {
		t.Fatalf("SaveSnapshot failed: %v", err)
	}
	mustAppend(t, s, "acct-1", "cmd-2", 2, "debited")

	events, err := s.Replay("acct-1")
	if err != nil {
		t.Fatalf("Replay failed: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("replayed events = %d, want 3", len(events))
	}
	for i, event := range events {
		if event.Version != i+1 {
			t.Fatalf("replayed[%d].Version = %d, want %d", i, event.Version, i+1)
		}
	}
}

func TestExportRestoreKeepsVersionsAndOrder(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")
	mustCreateStream(t, s, "acct-2")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened", "credited")
	mustAppend(t, s, "acct-2", "cmd-2", 0, "opened")
	if _, err := s.SaveSnapshot("acct-1", 1); err != nil {
		t.Fatalf("SaveSnapshot failed: %v", err)
	}

	data, err := s.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	restored := impl.NewAggregateEventStore(storeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if version, ok := restored.StreamVersion("acct-1"); !ok || version != 2 {
		t.Fatalf("restored acct-1 version = %d,%v want 2,true", version, ok)
	}
	if version, ok := restored.StreamVersion("acct-2"); !ok || version != 1 {
		t.Fatalf("restored acct-2 version = %d,%v want 1,true", version, ok)
	}
	events, err := restored.EventsAfter("acct-1", 0)
	if err != nil {
		t.Fatalf("EventsAfter after Restore failed: %v", err)
	}
	if len(events) != 2 || events[0].Version != 1 || events[1].Version != 2 {
		t.Fatalf("restored events = %+v, want versions 1 and 2", events)
	}
	if _, ok := restored.LoadSnapshot("acct-1"); !ok {
		t.Fatal("snapshot lost after Restore")
	}
	if got, want := restored.Stats().Events, s.Stats().Events; got != want {
		t.Fatalf("restored event count = %d, want %d", got, want)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")
	mustAppend(t, s, "acct-1", "cmd-1", 0, "opened")

	if err := s.Restore([]byte("{not a snapshot")); !errors.Is(err, impl.ErrBadStoreSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadStoreSnapshot", err)
	}
	if version, ok := s.StreamVersion("acct-1"); !ok || version != 1 {
		t.Fatalf("stream lost after failed Restore: %d,%v", version, ok)
	}
	events, err := s.EventsAfter("acct-1", 0)
	if err != nil {
		t.Fatalf("EventsAfter after failed Restore failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events after failed Restore = %d, want 1", len(events))
	}
}

func TestConcurrentAppendSameExpectedVersionHasSingleWinner(t *testing.T) {
	s := impl.NewAggregateEventStore(storeConfig())
	mustCreateStream(t, s, "acct-1")

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := make([]int, 0, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			version, err := s.Append("acct-1", fmt.Sprintf("cmd-%d", i), 0, []impl.Event{{Kind: "deposit"}})
			if err == nil {
				mu.Lock()
				winners = append(winners, version)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()

	if len(winners) != 1 {
		t.Fatalf("concurrent winners = %d %v, want exactly 1", len(winners), winners)
	}
	if winners[0] != 1 {
		t.Fatalf("winning version = %d, want 1", winners[0])
	}
	if version, ok := s.StreamVersion("acct-1"); !ok || version != 1 {
		t.Fatalf("StreamVersion after race = %d,%v want 1,true", version, ok)
	}
	events, err := s.EventsAfter("acct-1", 0)
	if err != nil {
		t.Fatalf("EventsAfter after race failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events after race = %d, want 1", len(events))
	}
}
