package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other-02"
)

var presenceBase = time.Date(2026, 11, 5, 20, 0, 0, 0, time.UTC)

func presenceConfig() impl.PresenceConfig {
	return impl.PresenceConfig{
		MaxSessionsPerPlayer: 3,
		MaxSessions:          10,
		MaxSubscribers:       2,
		HeartbeatTimeout:     30 * time.Second,
		GracePeriod:          60 * time.Second,
		EventQueue:           16,
	}
}

func newPresence(cfg impl.PresenceConfig) *impl.PresenceRegistry {
	r := impl.NewPresenceRegistry(cfg)
	r.SetNow(presenceBase)
	return r
}

func TestConnectFirstSessionOnlineAndPrimary(t *testing.T) {
	r := newPresence(presenceConfig())

	session, err := r.Connect("alice", "phone", "s1")
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if !session.Primary || session.Visibility != impl.VisibilityVisible {
		t.Fatalf("first session = %+v, want primary visible", session)
	}
	if !session.LastHeartbeat.Equal(presenceBase) || !session.ConnectedAt.Equal(presenceBase) {
		t.Fatalf("session times = %v/%v, want %v", session.ConnectedAt, session.LastHeartbeat, presenceBase)
	}

	view, err := r.Query("alice")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if view.State != impl.StateOnline || view.Sessions != 1 || view.PrimarySession != "s1" {
		t.Fatalf("presence = %+v, want online/1/s1", view)
	}
}

func TestConnectRejectsBlankIdentifiers(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("  ", "phone", "s1"); !errors.Is(err, impl.ErrInvalidPlayer) {
		t.Fatalf("blank player error = %v, want ErrInvalidPlayer", err)
	}
	if _, err := r.Connect("alice", " ", "s1"); !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("blank device error = %v, want ErrInvalidDevice", err)
	}
	if _, err := r.Connect("alice", "phone", " "); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank session error = %v, want ErrInvalidSession", err)
	}
}

func TestConnectRejectsDuplicateSessionIDAcrossPlayers(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "shared"); err != nil {
		t.Fatalf("first Connect failed: %v", err)
	}
	if _, err := r.Connect("bob", "tablet", "shared"); !errors.Is(err, impl.ErrDuplicateSession) {
		t.Fatalf("duplicate session error = %v, want ErrDuplicateSession", err)
	}
}

func TestConnectEnforcesPerPlayerLimit(t *testing.T) {
	cfg := presenceConfig()
	cfg.MaxSessionsPerPlayer = 2
	r := newPresence(cfg)

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("first Connect failed: %v", err)
	}
	if _, err := r.Connect("alice", "tablet", "s2"); err != nil {
		t.Fatalf("second Connect failed: %v", err)
	}
	if _, err := r.Connect("alice", "console", "s3"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("third Connect error = %v, want ErrSessionLimit", err)
	}
}

func TestConnectEnforcesGlobalSessionLimit(t *testing.T) {
	cfg := presenceConfig()
	cfg.MaxSessions = 2
	r := newPresence(cfg)

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("alice Connect failed: %v", err)
	}
	if _, err := r.Connect("bob", "phone", "s2"); err != nil {
		t.Fatalf("bob Connect failed: %v", err)
	}
	if _, err := r.Connect("carol", "phone", "s3"); !errors.Is(err, impl.ErrGlobalSessionLimit) {
		t.Fatalf("carol Connect error = %v, want ErrGlobalSessionLimit", err)
	}
}

func TestHeartbeatRegressionRejected(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	r.SetNow(presenceBase.Add(10 * time.Second))
	if err := r.Heartbeat("alice", "s1"); err != nil {
		t.Fatalf("Heartbeat failed: %v", err)
	}
	r.SetNow(presenceBase.Add(5 * time.Second))
	if err := r.Heartbeat("alice", "s1"); !errors.Is(err, impl.ErrHeartbeatRegression) {
		t.Fatalf("backwards heartbeat error = %v, want ErrHeartbeatRegression", err)
	}
}

func TestHeartbeatKeepsPlayerOnline(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	r.SetNow(presenceBase.Add(20 * time.Second))
	if err := r.Heartbeat("alice", "s1"); err != nil {
		t.Fatalf("Heartbeat failed: %v", err)
	}
	view, err := r.Query("alice")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if view.State != impl.StateOnline {
		t.Fatalf("state after fresh heartbeat = %q, want online", view.State)
	}
}

func TestQueryReportsAwayWhenHeartbeatStale(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	r.SetNow(presenceBase.Add(31 * time.Second))
	view, err := r.Query("alice")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if view.State != impl.StateAway {
		t.Fatalf("state after stale heartbeat = %q, want away", view.State)
	}
	if view.Sessions != 1 {
		t.Fatalf("session count while away = %d, want 1", view.Sessions)
	}
}

func TestDisconnectLastSessionGivesOffline(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	view, err := r.Disconnect("alice", "s1")
	if err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if view.State != impl.StateOffline {
		t.Fatalf("view after last disconnect = %+v, want offline", view)
	}
	again, err := r.Query("alice")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if again.State != impl.StateOffline {
		t.Fatalf("queried state = %q, want offline", again.State)
	}
}

func TestDisconnectOneOfTwoKeepsOnline(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("first Connect failed: %v", err)
	}
	r.SetNow(presenceBase.Add(time.Second))
	if _, err := r.Connect("alice", "tablet", "s2"); err != nil {
		t.Fatalf("second Connect failed: %v", err)
	}
	view, err := r.Disconnect("alice", "s1")
	if err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if view.State != impl.StateOnline || view.Sessions != 1 {
		t.Fatalf("view after one disconnect = %+v, want online/1", view)
	}
}

func TestSetVisibilityRejectsInvalidValue(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if _, err := r.SetVisibility("alice", "s1", "hidden"); !errors.Is(err, impl.ErrInvalidVisibility) {
		t.Fatalf("invalid visibility error = %v, want ErrInvalidVisibility", err)
	}
	if _, err := r.SetVisibility("alice", "missing", impl.VisibilityInvisible); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("missing session error = %v, want ErrSessionNotFound", err)
	}
}

func TestSubscribeEnforcesSubscriberLimit(t *testing.T) {
	cfg := presenceConfig()
	cfg.MaxSubscribers = 1
	r := newPresence(cfg)

	if _, err := r.Connect("bob", "phone", "s-bob"); err != nil {
		t.Fatalf("bob Connect failed: %v", err)
	}
	if _, err := r.Connect("alice", "phone", "s-alice"); err != nil {
		t.Fatalf("alice Connect failed: %v", err)
	}
	if _, err := r.Connect("carol", "phone", "s-carol"); err != nil {
		t.Fatalf("carol Connect failed: %v", err)
	}
	if err := r.Subscribe("alice", "bob"); err != nil {
		t.Fatalf("first Subscribe failed: %v", err)
	}
	if err := r.Subscribe("carol", "bob"); !errors.Is(err, impl.ErrSubscriberLimit) {
		t.Fatalf("second Subscribe error = %v, want ErrSubscriberLimit", err)
	}
}

func TestTransferPromotesExactlyOnePrimary(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("first Connect failed: %v", err)
	}
	if _, err := r.Connect("alice", "tablet", "s2"); err != nil {
		t.Fatalf("second Connect failed: %v", err)
	}
	promoted, err := r.Transfer("alice", "s1", "s2")
	if err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}
	if !promoted.Primary || promoted.ID != "s2" {
		t.Fatalf("promoted session = %+v", promoted)
	}
	view, err := r.Query("alice")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if view.PrimarySession != "s2" || view.State != impl.StateOnline {
		t.Fatalf("view after transfer = %+v, want primary s2 online", view)
	}
	if _, err := r.Transfer("alice", "s2", "missing"); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("transfer to missing session error = %v, want ErrSessionNotFound", err)
	}
}

func TestConcurrentHeartbeatsKeepSessionConsistent(t *testing.T) {
	r := newPresence(presenceConfig())

	if _, err := r.Connect("alice", "phone", "s1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	r.SetNow(presenceBase.Add(5 * time.Second))

	const workers = 8
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		failures int
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if err := r.Heartbeat("alice", "s1"); err != nil {
					mu.Lock()
					failures++
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()

	if failures != 0 {
		t.Fatalf("concurrent heartbeat failures = %d, want 0", failures)
	}
	view, err := r.Query("alice")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if view.State != impl.StateOnline || view.Sessions != 1 {
		t.Fatalf("view after concurrent heartbeats = %+v, want online/1", view)
	}
}

func TestSnapshotRestorePreservesSessionsAndExpiry(t *testing.T) {
	r := newPresence(presenceConfig())

	first, err := r.Connect("alice", "phone", "s1")
	if err != nil {
		t.Fatalf("first Connect failed: %v", err)
	}
	r.SetNow(presenceBase.Add(2 * time.Second))
	second, err := r.Connect("alice", "tablet", "s2")
	if err != nil {
		t.Fatalf("second Connect failed: %v", err)
	}
	if _, err := r.SetVisibility("alice", "s2", impl.VisibilityInvisible); err != nil {
		t.Fatalf("SetVisibility failed: %v", err)
	}

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newPresence(presenceConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	gotFirst, ok := restored.QuerySession("s1")
	if !ok || !gotFirst.Primary || !gotFirst.ExpiresAt.Equal(first.ExpiresAt) {
		t.Fatalf("restored first session = %+v ok=%v", gotFirst, ok)
	}
	gotSecond, ok := restored.QuerySession("s2")
	if !ok || gotSecond.Visibility != impl.VisibilityInvisible || !gotSecond.ExpiresAt.Equal(second.ExpiresAt) {
		t.Fatalf("restored second session = %+v ok=%v", gotSecond, ok)
	}
	view, err := restored.Query("alice")
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if view.State != impl.StateOnline || view.Sessions != 2 || view.PrimarySession != "s1" {
		t.Fatalf("restored presence = %+v, want online/2/s1", view)
	}
}
