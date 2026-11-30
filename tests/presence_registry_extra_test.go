package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other-02"
)

func TestExtraVisibilityAndGraceReconnect(t *testing.T) {
	cfg := presenceConfig()
	r := newPresence(cfg)
	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Subscribe("bob", "alice"); err != nil {
		t.Fatal(err)
	}
	before, _ := r.QuerySession("s1")
	after, err := r.SetVisibility("alice", "s1", impl.VisibilityInvisible)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ExpiresAt.Equal(before.ExpiresAt) || !after.LastHeartbeat.Equal(before.LastHeartbeat) {
		t.Fatalf("visibility changed timing: before=%+v after=%+v", before, after)
	}
	owner, _ := r.Query("alice")
	if owner.State != impl.StateOnline || owner.Sessions != 1 {
		t.Fatalf("owner view = %+v", owner)
	}
	other, _ := r.VisibleTo("bob", "alice")
	if other.Visible || other.State != impl.StateOffline || other.Sessions != 0 {
		t.Fatalf("external view = %+v", other)
	}

	if _, err := r.Disconnect("alice", "s1"); err != nil {
		t.Fatal(err)
	}
	r.SetNow(presenceBase.Add(10 * time.Second))
	if _, err := r.Connect("alice", "tablet", "s1"); err != nil {
		t.Fatal(err)
	}
	for _, event := range r.Events("alice") {
		if event.Kind == impl.EventOnline {
			t.Fatalf("reconnect emitted duplicate online: %+v", r.Events("alice"))
		}
	}
	if q, _ := r.QuerySession("s1"); q.Visibility != impl.VisibilityInvisible || q.DeviceID != "tablet" {
		t.Fatalf("reconnected session = %+v", q)
	}
}

func TestExtraEventQueueRejectsOverflow(t *testing.T) {
	cfg := presenceConfig()
	cfg.EventQueue = 2
	r := newPresence(cfg)
	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Subscribe("bob", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Disconnect("alice", "s1"); err != nil {
		t.Fatal(err)
	}
	r.SetNow(presenceBase.Add(10 * time.Second))
	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Disconnect("alice", "s1"); err != nil {
		t.Fatal(err)
	}
	events := r.Events("alice")
	if len(events) != cfg.EventQueue {
		t.Fatalf("events len = %d, want %d: %+v", len(events), cfg.EventQueue, events)
	}
	if events[0].Kind != impl.EventOffline {
		t.Fatalf("old event was overwritten: %+v", events)
	}
}

func TestExtraTransferKeepsOldSessionAndOnePrimary(t *testing.T) {
	r := newPresence(presenceConfig())
	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatal(err)
	}
	r.SetNow(presenceBase.Add(time.Second))
	if _, err := r.Connect("alice", "tablet", "s2"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Transfer("alice", "s1", "s2"); err != nil {
		t.Fatal(err)
	}
	old, ok := r.QuerySession("s1")
	if !ok || old.Primary {
		t.Fatalf("old session = %+v ok=%v", old, ok)
	}
	newer, ok := r.QuerySession("s2")
	if !ok || !newer.Primary {
		t.Fatalf("new session = %+v ok=%v", newer, ok)
	}
	count := 0
	for _, id := range []string{"s1", "s2"} {
		if s, _ := r.QuerySession(id); s.Primary {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("primaries = %d", count)
	}
	if n := r.Expire(presenceBase.Add(time.Second)); n != 0 {
		t.Fatalf("expired %d immediately", n)
	}
}

func TestExtraExpireGrace(t *testing.T) {
	r := newPresence(presenceConfig())
	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Disconnect("alice", "s1"); err != nil {
		t.Fatal(err)
	}
	if n := r.Expire(presenceBase.Add(59 * time.Second)); n != 0 {
		t.Fatalf("expired inside grace: %d", n)
	}
	if _, ok := r.QuerySession("s1"); !ok {
		t.Fatal("grace session disappeared")
	}
	if n := r.Expire(presenceBase.Add(61 * time.Second)); n != 1 {
		t.Fatalf("expired after grace = %d", n)
	}
	if _, ok := r.QuerySession("s1"); ok {
		t.Fatal("expired session still present")
	}
	if _, err := r.Query("alice"); !errors.Is(err, impl.ErrPlayerNotFound) {
		t.Fatalf("query after expiry error = %v", err)
	}
}

func TestExtraSnapshotRestoresEventsSubscribersAndCounts(t *testing.T) {
	cfg := presenceConfig()
	cfg.EventQueue = 2
	r := newPresence(cfg)
	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Subscribe("bob", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Disconnect("alice", "s1"); err != nil {
		t.Fatal(err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := newPresence(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if len(restored.Events("alice")) != len(r.Events("alice")) {
		t.Fatalf("event counts differ: %d vs %d", len(restored.Events("alice")), len(r.Events("alice")))
	}
	if _, err := restored.Connect("alice", "brand-new", "s2"); err != nil {
		t.Fatal(err)
	}
	if events := restored.Events("alice"); len(events) != 1 {
		t.Fatalf("reconnect after restore emitted duplicate online: %+v", events)
	}
}

func TestExtraConcurrentMixedOperations(t *testing.T) {
	r := newPresence(presenceConfig())
	for _, id := range []string{"s1", "s2", "s3"} {
		if _, err := r.Connect("alice", id, id); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				switch (i + j) % 4 {
				case 0:
					_ = r.Heartbeat("alice", "s1")
				case 1:
					_, _ = r.Query("alice")
				case 2:
					_, _ = r.Transfer("alice", "s3", "s2")
				case 3:
					_, _ = r.SetVisibility("alice", "s3", impl.VisibilityInvisible)
				}
			}
		}(i)
	}
	wg.Wait()
	view, err := r.Query("alice")
	if err != nil {
		t.Fatal(err)
	}
	if view.Sessions != 3 {
		t.Fatalf("view = %+v", view)
	}
}

func TestExtraRestorePreservesLimitsAndIsTransactional(t *testing.T) {
	cfg := presenceConfig()
	cfg.MaxSessions = 2
	cfg.MaxSessionsPerPlayer = 2
	cfg.EventQueue = 1
	r := newPresence(cfg)
	for _, id := range []string{"s1", "s2"} {
		if _, err := r.Connect("alice", id, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Subscribe("bob", "alice"); err != nil {
		t.Fatal(err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := newPresence(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Connect("alice", "three", "s3"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("per-player limit after restore = %v", err)
	}
	if _, err := restored.Connect("bob", "phone", "sb"); !errors.Is(err, impl.ErrGlobalSessionLimit) {
		t.Fatalf("global limit after restore = %v", err)
	}

	before, _ := restored.QuerySession("s1")
	if err := restored.Restore([]byte(`{"version":1,"sessions":[{"id":"bad"}]}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v", err)
	}
	after, ok := restored.QuerySession("s1")
	if !ok || !after.ExpiresAt.Equal(before.ExpiresAt) || after.Primary != before.Primary {
		t.Fatalf("bad restore mutated state: before=%+v after=%+v ok=%v", before, after, ok)
	}
}

func TestExtraEventTransitionsAndAway(t *testing.T) {
	r := newPresence(presenceConfig())
	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Subscribe("bob", "alice"); err != nil {
		t.Fatal(err)
	}
	r.SetNow(presenceBase.Add(31 * time.Second))
	if _, err := r.Query("alice"); err != nil {
		t.Fatal(err)
	}
	events := r.Events("alice")
	if len(events) != 1 || events[0].Kind != impl.EventAway {
		t.Fatalf("away events = %+v", events)
	}
	if err := r.Heartbeat("alice", "s1"); err != nil {
		t.Fatal(err)
	}
	events = r.Events("alice")
	if len(events) != 2 || events[1].Kind != impl.EventOnline {
		t.Fatalf("online events = %+v", events)
	}
}
