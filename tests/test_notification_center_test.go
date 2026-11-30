package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other-03"
)

var notifyBase = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func notifyConfig() impl.NotifyConfig {
	return impl.NotifyConfig{
		MaxPending:      6,
		MaxEntries:      20,
		MaxMergeCount:   9,
		DisplayDuration: 5 * time.Second,
		MaxRetries:      2,
	}
}

func newCenter(cfg impl.NotifyConfig) *impl.NotificationCenter {
	c := impl.NewNotificationCenter(cfg)
	c.SetNow(notifyBase)
	return c
}

func note(id, key string, priority int, createdAt time.Time, ttl time.Duration) impl.Notification {
	return impl.Notification{
		ID:        id,
		PlayerID:  "alice",
		Key:       key,
		Title:     "Season reward",
		Body:      "Your season reward is ready",
		Priority:  priority,
		CreatedAt: createdAt,
		ExpiresAt: createdAt.Add(ttl),
	}
}

func TestPushRejectsMissingFields(t *testing.T) {
	c := newCenter(notifyConfig())

	bad := note("", "reward", 3, notifyBase, time.Hour)
	if _, err := c.Push(bad); !errors.Is(err, impl.ErrInvalidNotification) {
		t.Fatalf("missing id error = %v, want ErrInvalidNotification", err)
	}

	bad = note("n1", "reward", 3, notifyBase, time.Hour)
	bad.PlayerID = "  "
	if _, err := c.Push(bad); !errors.Is(err, impl.ErrInvalidNotification) {
		t.Fatalf("missing player error = %v, want ErrInvalidNotification", err)
	}

	bad = note("n1", " ", 3, notifyBase, time.Hour)
	if _, err := c.Push(bad); !errors.Is(err, impl.ErrInvalidNotification) {
		t.Fatalf("missing key error = %v, want ErrInvalidNotification", err)
	}
}

func TestPushRejectsInvalidPriority(t *testing.T) {
	c := newCenter(notifyConfig())

	low := note("n1", "reward", -1, notifyBase, time.Hour)
	if _, err := c.Push(low); !errors.Is(err, impl.ErrInvalidPriority) {
		t.Fatalf("negative priority error = %v, want ErrInvalidPriority", err)
	}
	high := note("n2", "reward", impl.MaxPriority+1, notifyBase, time.Hour)
	if _, err := c.Push(high); !errors.Is(err, impl.ErrInvalidPriority) {
		t.Fatalf("too high priority error = %v, want ErrInvalidPriority", err)
	}
}

func TestPushRejectsExpiryBeforeCreation(t *testing.T) {
	c := newCenter(notifyConfig())

	bad := note("n1", "reward", 3, notifyBase, time.Hour)
	bad.ExpiresAt = notifyBase.Add(-time.Second)
	if _, err := c.Push(bad); !errors.Is(err, impl.ErrInvalidNotification) {
		t.Fatalf("expired window error = %v, want ErrInvalidNotification", err)
	}
}

func TestPushRejectsDuplicateID(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Push(note("n1", "reward", 3, notifyBase, time.Hour)); err != nil {
		t.Fatalf("first Push failed: %v", err)
	}
	dup := note("n1", "other-key", 4, notifyBase.Add(time.Second), time.Hour)
	if _, err := c.Push(dup); !errors.Is(err, impl.ErrDuplicateNotification) {
		t.Fatalf("duplicate id error = %v, want ErrDuplicateNotification", err)
	}
}

func TestPushEnforcesPendingLimit(t *testing.T) {
	cfg := notifyConfig()
	cfg.MaxPending = 2
	cfg.MaxEntries = 10
	c := newCenter(cfg)

	if _, err := c.Push(note("n1", "k1", 3, notifyBase, time.Hour)); err != nil {
		t.Fatalf("first Push failed: %v", err)
	}
	if _, err := c.Push(note("n2", "k2", 3, notifyBase, time.Hour)); err != nil {
		t.Fatalf("second Push failed: %v", err)
	}
	if _, err := c.Push(note("n3", "k3", 3, notifyBase, time.Hour)); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("third Push error = %v, want ErrPendingLimit", err)
	}
}

func TestPushEnforcesEntryLimit(t *testing.T) {
	cfg := notifyConfig()
	cfg.MaxPending = 10
	cfg.MaxEntries = 2
	c := newCenter(cfg)

	if _, err := c.Push(note("n1", "k1", 3, notifyBase, time.Hour)); err != nil {
		t.Fatalf("first Push failed: %v", err)
	}
	if _, err := c.Push(note("n2", "k2", 3, notifyBase, time.Hour)); err != nil {
		t.Fatalf("second Push failed: %v", err)
	}
	if _, err := c.Push(note("n3", "k3", 3, notifyBase, time.Hour)); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("third Push error = %v, want ErrEntryLimit", err)
	}
}

func TestShowReturnsHighestPriority(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Push(note("low", "k-low", 1, notifyBase, time.Hour)); err != nil {
		t.Fatalf("low Push failed: %v", err)
	}
	if _, err := c.Push(note("high", "k-high", 7, notifyBase.Add(time.Second), time.Hour)); err != nil {
		t.Fatalf("high Push failed: %v", err)
	}
	if _, err := c.Push(note("mid", "k-mid", 3, notifyBase.Add(2*time.Second), time.Hour)); err != nil {
		t.Fatalf("mid Push failed: %v", err)
	}

	shown, err := c.Show("alice")
	if err != nil {
		t.Fatalf("Show failed: %v", err)
	}
	if shown.ID != "high" || shown.State != impl.NotificationShown {
		t.Fatalf("shown notification = %+v, want high shown", shown)
	}
}

func TestShowUnknownPlayer(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Show("nobody"); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("empty show error = %v, want ErrNotificationNotFound", err)
	}
}

func TestDismissMarksEntryDismissed(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Push(note("n1", "k1", 5, notifyBase, time.Hour)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if _, err := c.Show("alice"); err != nil {
		t.Fatalf("Show failed: %v", err)
	}
	if err := c.Dismiss("alice", "n1"); err != nil {
		t.Fatalf("Dismiss failed: %v", err)
	}
	found := false
	for _, n := range c.Query("alice") {
		if n.ID == "n1" {
			found = true
			if n.State != impl.NotificationDismissed {
				t.Fatalf("dismissed entry state = %q, want dismissed", n.State)
			}
		}
	}
	if !found {
		t.Fatalf("dismissed notification n1 disappeared from the queue")
	}
	if err := c.Dismiss("alice", "missing"); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("dismiss missing error = %v, want ErrNotificationNotFound", err)
	}
}

func TestExpireRemovesExpiredEntries(t *testing.T) {
	cfg := notifyConfig()
	cfg.MaxPending = 10
	cfg.MaxEntries = 10
	c := newCenter(cfg)

	if _, err := c.Push(note("n1", "k1", 3, notifyBase, 10*time.Second)); err != nil {
		t.Fatalf("first Push failed: %v", err)
	}
	if _, err := c.Push(note("n2", "k2", 4, notifyBase, 10*time.Second)); err != nil {
		t.Fatalf("second Push failed: %v", err)
	}
	c.SetNow(notifyBase.Add(11 * time.Second))
	if removed := c.Expire(notifyBase.Add(11 * time.Second)); removed != 2 {
		t.Fatalf("Expire removed %d, want 2", removed)
	}
	if got := len(c.Query("alice")); got != 0 {
		t.Fatalf("queue length after expiry = %d, want 0", got)
	}
}

func TestExpiredNotificationCannotBeShown(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Push(note("n1", "k1", 3, notifyBase, 10*time.Second)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	c.SetNow(notifyBase.Add(11 * time.Second))
	if _, err := c.Show("alice"); !errors.Is(err, impl.ErrNotificationExpired) {
		t.Fatalf("expired show error = %v, want ErrNotificationExpired", err)
	}
}

func TestMarkReadRejectsUnknownNotification(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Push(note("n1", "k1", 3, notifyBase, time.Hour)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if err := c.MarkRead("alice", "missing"); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("mark read missing error = %v, want ErrNotificationNotFound", err)
	}
}

func TestQueryOrderIsDeterministic(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Push(note("a", "k-a", 5, notifyBase, time.Hour)); err != nil {
		t.Fatalf("Push a failed: %v", err)
	}
	if _, err := c.Push(note("b", "k-b", 7, notifyBase.Add(time.Second), time.Hour)); err != nil {
		t.Fatalf("Push b failed: %v", err)
	}
	if _, err := c.Push(note("c", "k-c", 5, notifyBase.Add(2*time.Second), time.Hour)); err != nil {
		t.Fatalf("Push c failed: %v", err)
	}

	list := c.Query("alice")
	if len(list) != 3 {
		t.Fatalf("query length = %d, want 3", len(list))
	}
	want := []string{"b", "a", "c"}
	for i, id := range want {
		if list[i].ID != id {
			t.Fatalf("query[%d] = %s, want %s (order %v)", i, list[i].ID, id, want)
		}
	}
}

func TestSnapshotRestoreDoesNotReshowExpired(t *testing.T) {
	c := newCenter(notifyConfig())

	if _, err := c.Push(note("n1", "k1", 3, notifyBase, 10*time.Second)); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	c.SetNow(notifyBase.Add(11 * time.Second))
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCenter(notifyConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	for _, n := range restored.Query("alice") {
		if n.ID == "n1" && (n.State == impl.NotificationPending || n.State == impl.NotificationShown) {
			t.Fatalf("expired notification came back as %q after restore", n.State)
		}
	}
	if _, err := restored.Show("alice"); err == nil {
		t.Fatal("Show after restore returned an expired notification")
	}
}

func TestConcurrentPushRespectsPendingLimit(t *testing.T) {
	cfg := notifyConfig()
	cfg.MaxPending = 5
	cfg.MaxEntries = 20
	c := newCenter(cfg)

	const workers = 12
	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		accepted   int
		rejected   int
		unexpected int
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			n := note("n-"+string(rune('a'+i)), "k-"+string(rune('a'+i)), 3, notifyBase, time.Hour)
			_, err := c.Push(n)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				accepted++
			case errors.Is(err, impl.ErrPendingLimit):
				rejected++
			default:
				unexpected++
			}
		}(i)
	}
	wg.Wait()

	if accepted != 5 || rejected != 7 || unexpected != 0 {
		t.Fatalf("concurrent push accepted=%d rejected=%d unexpected=%d, want 5/7/0", accepted, rejected, unexpected)
	}
	if got := len(c.Query("alice")); got != 5 {
		t.Fatalf("queue length = %d, want 5", got)
	}
}
