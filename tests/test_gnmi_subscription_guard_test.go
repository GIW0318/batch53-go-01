package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-net2-05"
)

const gnmiSubscriber = "alice"

func newGnmiGuard(limits impl.Limits) *impl.GnmiSubscriptionGuard {
	return impl.NewGnmiSubscriptionGuard(limits)
}

func mustGrantGnmi(t *testing.T, g *impl.GnmiSubscriptionGuard, subscriber, subtree string) {
	t.Helper()
	if err := g.GrantSubtree(subscriber, subtree); err != nil {
		t.Fatalf("GrantSubtree(%s, %s) failed: %v", subscriber, subtree, err)
	}
}

func mustSubscribeGnmi(t *testing.T, g *impl.GnmiSubscriptionGuard, subscriber, requestID string, paths []string) impl.SubscriptionInfo {
	t.Helper()
	info, err := g.Subscribe(impl.SubscribeRequest{Subscriber: subscriber, RequestID: requestID, Paths: paths})
	if err != nil {
		t.Fatalf("Subscribe(%s, %s) failed: %v", subscriber, requestID, err)
	}
	return info
}

func mustSyncGnmi(t *testing.T, g *impl.GnmiSubscriptionGuard, id string) impl.SyncOutcome {
	t.Helper()
	out, err := g.CompleteSync(id)
	if err != nil {
		t.Fatalf("CompleteSync(%s) failed: %v", id, err)
	}
	return out
}

func gnmiUpdate(id string, seq uint64, path, value string) impl.Update {
	return impl.Update{SubscriptionID: id, Seq: seq, Path: path, Value: value}
}

func TestGrantSubtreeValidatesInput(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})

	if err := g.GrantSubtree("  ", "/interfaces"); !errors.Is(err, impl.ErrInvalidSubscriber) {
		t.Fatalf("blank subscriber error = %v, want ErrInvalidSubscriber", err)
	}
	if err := g.GrantSubtree(gnmiSubscriber, ""); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("empty subtree error = %v, want ErrInvalidPath", err)
	}
	if err := g.GrantSubtree(gnmiSubscriber, "interfaces"); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("relative subtree error = %v, want ErrInvalidPath", err)
	}
	mustGrantGnmi(t, g, gnmiSubscriber, "/interfaces")
	if !g.Authorized(gnmiSubscriber, "/interfaces/interface/state") {
		t.Fatal("granted subtree did not authorize a child path")
	}
	if g.Authorized(gnmiSubscriber, "/system/state") {
		t.Fatal("unrelated path reported authorized")
	}
	if g.Authorized("bob", "/interfaces/interface/state") {
		t.Fatal("another subscriber inherited the grant")
	}
}

func TestSubscribeValidatesRequest(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")

	if _, err := g.Subscribe(impl.SubscribeRequest{Subscriber: " ", RequestID: "r1", Paths: []string{"/a"}}); !errors.Is(err, impl.ErrInvalidSubscriber) {
		t.Fatalf("blank subscriber error = %v, want ErrInvalidSubscriber", err)
	}
	if _, err := g.Subscribe(impl.SubscribeRequest{Subscriber: gnmiSubscriber, RequestID: " ", Paths: []string{"/a"}}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank request id error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.Subscribe(impl.SubscribeRequest{Subscriber: gnmiSubscriber, RequestID: "r1"}); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("empty paths error = %v, want ErrInvalidPath", err)
	}
	if _, err := g.Subscribe(impl.SubscribeRequest{Subscriber: gnmiSubscriber, RequestID: "r1", Paths: []string{"a/b"}}); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("relative path error = %v, want ErrInvalidPath", err)
	}
}

func TestSubscribeRejectsPathOutsideSubtree(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/interfaces")

	_, err := g.Subscribe(impl.SubscribeRequest{Subscriber: gnmiSubscriber, RequestID: "r1", Paths: []string{"/system/state"}})
	if !errors.Is(err, impl.ErrUnauthorizedPath) {
		t.Fatalf("outside subtree error = %v, want ErrUnauthorizedPath", err)
	}
	if list := g.Subscriptions(gnmiSubscriber); len(list) != 0 {
		t.Fatalf("subscriptions after rejection = %d, want 0", len(list))
	}
}

func TestSubscribePrefixMatchesBySegment(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/interfaces")

	inside := mustSubscribeGnmi(t, g, gnmiSubscriber, "r-inside", []string{"/interfaces/interface/state"})
	if inside.State != impl.SubSyncing {
		t.Fatalf("inside subscription state = %q, want syncing", inside.State)
	}
	_, err := g.Subscribe(impl.SubscribeRequest{Subscriber: gnmiSubscriber, RequestID: "r-outside", Paths: []string{"/interfacesExtra/state"}})
	if !errors.Is(err, impl.ErrUnauthorizedPath) {
		t.Fatalf("sibling prefix error = %v, want ErrUnauthorizedPath", err)
	}
}

func TestSubscribeRespectsSubscriptionLimit(t *testing.T) {
	g := newGnmiGuard(impl.Limits{MaxSubscriptions: 2})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	first := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})
	second := mustSubscribeGnmi(t, g, gnmiSubscriber, "r2", []string{"/b"})

	if _, err := g.Subscribe(impl.SubscribeRequest{Subscriber: gnmiSubscriber, RequestID: "r3", Paths: []string{"/c"}}); !errors.Is(err, impl.ErrSubscriptionLimit) {
		t.Fatalf("third subscription error = %v, want ErrSubscriptionLimit", err)
	}
	if _, ok := g.Lookup(first.ID); !ok {
		t.Fatal("first subscription disappeared after limit rejection")
	}
	if _, ok := g.Lookup(second.ID); !ok {
		t.Fatal("second subscription disappeared after limit rejection")
	}
}

func TestSubscribeRespectsPathLimit(t *testing.T) {
	g := newGnmiGuard(impl.Limits{MaxPaths: 2})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")

	if _, err := g.Subscribe(impl.SubscribeRequest{Subscriber: gnmiSubscriber, RequestID: "r-big", Paths: []string{"/a", "/b", "/c"}}); !errors.Is(err, impl.ErrPathLimit) {
		t.Fatalf("too many paths error = %v, want ErrPathLimit", err)
	}
	info := mustSubscribeGnmi(t, g, gnmiSubscriber, "r-ok", []string{"/a", "/b"})
	if len(info.Paths) != 2 || info.State != impl.SubSyncing {
		t.Fatalf("boundary subscription = %+v, want two paths syncing", info)
	}
}

func TestSubscribeDeduplicatesByRequestID(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	paths := []string{"/interfaces/interface/state"}

	first := mustSubscribeGnmi(t, g, gnmiSubscriber, "req-same", paths)
	second := mustSubscribeGnmi(t, g, gnmiSubscriber, "req-same", paths)
	if second.ID != first.ID {
		t.Fatalf("deduplicated subscription id = %s, want %s", second.ID, first.ID)
	}
	if list := g.Subscriptions(gnmiSubscriber); len(list) != 1 {
		t.Fatalf("subscription count = %d, want 1", len(list))
	}
	if stats := g.Stats(); stats.Subscriptions != 1 {
		t.Fatalf("stats subscriptions = %d, want 1", stats.Subscriptions)
	}
}

func TestSubscribeStartsSyncing(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")

	info := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})
	if info.ID == "" || info.State != impl.SubSyncing || info.Synced || info.LastSeq != 0 || info.Pending != 0 {
		t.Fatalf("fresh subscription = %+v, want syncing with zero sequence", info)
	}
	if info.Generation < 1 {
		t.Fatalf("subscription generation = %d, want at least 1", info.Generation)
	}
	stored, ok := g.Lookup(info.ID)
	if !ok || stored.Subscriber != gnmiSubscriber || len(stored.Paths) != 1 || stored.Paths[0] != "/a" {
		t.Fatalf("stored subscription = %+v ok=%v", stored, ok)
	}
}

func TestCompleteSyncActivatesSubscription(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	info := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})

	out := mustSyncGnmi(t, g, info.ID)
	if out.Delivered != 0 || out.Dropped != 0 {
		t.Fatalf("sync outcome = %+v, want nothing buffered", out)
	}
	stored, ok := g.Lookup(info.ID)
	if !ok || stored.State != impl.SubActive || !stored.Synced {
		t.Fatalf("subscription after sync = %+v ok=%v, want active", stored, ok)
	}
	if pending, err := g.Pending(info.ID); err != nil || pending != 0 {
		t.Fatalf("Pending = %d err=%v, want 0", pending, err)
	}
}

func TestPushSequenceMustBeConsecutive(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	info := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})
	mustSyncGnmi(t, g, info.ID)

	out, err := g.PushUpdate(gnmiUpdate(info.ID, 1, "/a", "one"))
	if err != nil {
		t.Fatalf("first push failed: %v", err)
	}
	if !out.Accepted || out.LastSeq != 1 {
		t.Fatalf("first push outcome = %+v, want accepted at seq 1", out)
	}
	if _, err := g.PushUpdate(gnmiUpdate(info.ID, 3, "/a", "three")); !errors.Is(err, impl.ErrSequenceGap) {
		t.Fatalf("gap push error = %v, want ErrSequenceGap", err)
	}
	stored, ok := g.Lookup(info.ID)
	if !ok || stored.LastSeq != 1 {
		t.Fatalf("subscription after gap = %+v ok=%v, want last seq 1", stored, ok)
	}
	if stats := g.Stats(); stats.Pushed != 1 || stats.Rejected != 1 {
		t.Fatalf("stats after gap = %+v, want one pushed one rejected", stats)
	}
}

func TestDuplicateSequenceRejected(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	info := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})
	mustSyncGnmi(t, g, info.ID)
	if _, err := g.PushUpdate(gnmiUpdate(info.ID, 1, "/a", "one")); err != nil {
		t.Fatalf("first push failed: %v", err)
	}

	if _, err := g.PushUpdate(gnmiUpdate(info.ID, 1, "/a", "again")); !errors.Is(err, impl.ErrSequenceConflict) {
		t.Fatalf("duplicate sequence error = %v, want ErrSequenceConflict", err)
	}
	if _, err := g.PushUpdate(gnmiUpdate("sub-missing", 1, "/a", "value")); !errors.Is(err, impl.ErrSubscriptionNotFound) {
		t.Fatalf("unknown subscription push error = %v, want ErrSubscriptionNotFound", err)
	}
}

func TestCancelRemovesSubscription(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	info := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})
	mustSyncGnmi(t, g, info.ID)

	out, err := g.Cancel(info.ID, "operator request")
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if out.SubscriptionID != info.ID || !out.Reclaimed || out.Generation < info.Generation {
		t.Fatalf("cancel outcome = %+v", out)
	}
	if _, ok := g.Lookup(info.ID); ok {
		t.Fatal("cancelled subscription still visible")
	}
	if list := g.Subscriptions(gnmiSubscriber); len(list) != 0 {
		t.Fatalf("live subscriptions = %d, want 0", len(list))
	}
	if _, err := g.Cancel(info.ID, "again"); !errors.Is(err, impl.ErrSubscriptionNotFound) {
		t.Fatalf("second cancel error = %v, want ErrSubscriptionNotFound", err)
	}
}

func TestReconnectClearsSubscriberSubscriptions(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	mustGrantGnmi(t, g, "bob", "/")
	mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})
	mustSubscribeGnmi(t, g, gnmiSubscriber, "r2", []string{"/b"})
	bob := mustSubscribeGnmi(t, g, "bob", "r1", []string{"/a"})

	count, err := g.Reconnect(gnmiSubscriber)
	if err != nil {
		t.Fatalf("Reconnect failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("reconnect count = %d, want 2", count)
	}
	if list := g.Subscriptions(gnmiSubscriber); len(list) != 0 {
		t.Fatalf("subscriptions after reconnect = %d, want 0", len(list))
	}
	if _, ok := g.Lookup(bob.ID); !ok {
		t.Fatal("other subscriber subscription removed by reconnect")
	}
	if _, err := g.Reconnect(" "); !errors.Is(err, impl.ErrInvalidSubscriber) {
		t.Fatalf("blank reconnect error = %v, want ErrInvalidSubscriber", err)
	}
}

func TestSnapshotRestoreKeepsLastSequence(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/interfaces")
	info := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/interfaces/interface/state"})
	mustSyncGnmi(t, g, info.ID)
	if _, err := g.PushUpdate(gnmiUpdate(info.ID, 1, "/interfaces/interface/state", "up")); err != nil {
		t.Fatalf("push failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newGnmiGuard(impl.Limits{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if !restored.Authorized(gnmiSubscriber, "/interfaces/interface/state") {
		t.Fatal("restored guard lost the granted subtree")
	}
	stored, ok := restored.Lookup(info.ID)
	if !ok || stored.LastSeq != 1 || stored.State != impl.SubActive {
		t.Fatalf("restored subscription = %+v ok=%v, want active at seq 1", stored, ok)
	}
	if out, err := restored.PushUpdate(gnmiUpdate(info.ID, 2, "/interfaces/interface/state", "down")); err != nil || out.LastSeq != 2 {
		t.Fatalf("push after restore = %+v err=%v", out, err)
	}
	if _, err := restored.PushUpdate(gnmiUpdate(info.ID, 1, "/interfaces/interface/state", "old")); !errors.Is(err, impl.ErrSequenceConflict) {
		t.Fatalf("old sequence after restore error = %v, want ErrSequenceConflict", err)
	}
}

func TestStatsCountsSubscriptionsAndPushes(t *testing.T) {
	g := newGnmiGuard(impl.Limits{})
	mustGrantGnmi(t, g, gnmiSubscriber, "/")
	first := mustSubscribeGnmi(t, g, gnmiSubscriber, "r1", []string{"/a"})
	second := mustSubscribeGnmi(t, g, gnmiSubscriber, "r2", []string{"/b"})
	mustSyncGnmi(t, g, first.ID)
	if _, err := g.PushUpdate(gnmiUpdate(first.ID, 1, "/a", "one")); err != nil {
		t.Fatalf("first push failed: %v", err)
	}
	if _, err := g.PushUpdate(gnmiUpdate(first.ID, 2, "/a", "two")); err != nil {
		t.Fatalf("second push failed: %v", err)
	}

	stats := g.Stats()
	if stats.Subscriptions != 2 || stats.Active != 1 || stats.Syncing != 1 || stats.Subscribers != 1 {
		t.Fatalf("subscription stats = %+v", stats)
	}
	if stats.Pushed != 2 || stats.Rejected != 0 || stats.Cancelled != 0 {
		t.Fatalf("push stats = %+v", stats)
	}
	if _, err := g.Cancel(second.ID, "cleanup"); err != nil {
		t.Fatalf("Cancel(second) failed: %v", err)
	}
	stats = g.Stats()
	if stats.Subscriptions != 1 || stats.Active != 1 || stats.Syncing != 0 || stats.Cancelled != 1 {
		t.Fatalf("stats after cancel = %+v", stats)
	}
}
