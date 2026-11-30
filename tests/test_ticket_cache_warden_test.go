package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth-02"
)

var tktBase = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func newWarden(cfg impl.CacheConfig) *impl.TicketCacheWarden {
	w := impl.NewTicketCacheWarden(cfg)
	w.SetNow(tktBase)
	return w
}

func mustCreateCache(t *testing.T, w *impl.TicketCacheWarden, id, principal string) {
	t.Helper()
	if err := w.CreateCache(id, principal); err != nil {
		t.Fatalf("CreateCache(%s) failed: %v", id, err)
	}
}

func mustStoreTicket(t *testing.T, w *impl.TicketCacheWarden, cacheID string, ticket impl.Ticket) {
	t.Helper()
	if err := w.StoreTicket(cacheID, ticket); err != nil {
		t.Fatalf("StoreTicket(%s/%s) failed: %v", cacheID, ticket.ID, err)
	}
}

func serviceTicket(id, service string, expires time.Time) impl.Ticket {
	return impl.Ticket{
		ID:        id,
		Kind:      impl.TicketKindService,
		Service:   service,
		IssuedAt:  tktBase.Add(-time.Minute),
		ExpiresAt: expires,
		Renewable: true,
	}
}

func TestCacheDefaultsAndCreationLimits(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	cfg := w.Config()
	if cfg.MaxCaches != impl.DefaultMaxCaches || cfg.MaxTickets != impl.DefaultMaxTickets {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.PurgeBatch != impl.DefaultPurgeBatch || cfg.RenewWindow != impl.DefaultRenewWindow {
		t.Fatalf("defaults = %+v", cfg)
	}
	if err := w.CreateCache(" ", "alice"); !errors.Is(err, impl.ErrInvalidCacheID) {
		t.Fatalf("blank cache error = %v, want ErrInvalidCacheID", err)
	}
	if err := w.CreateCache("c1", "  "); !errors.Is(err, impl.ErrInvalidPrincipal) {
		t.Fatalf("blank principal error = %v, want ErrInvalidPrincipal", err)
	}

	limited := newWarden(impl.CacheConfig{MaxCaches: 2})
	mustCreateCache(t, limited, "c1", "alice")
	if err := limited.CreateCache("c1", "bob"); !errors.Is(err, impl.ErrCacheExists) {
		t.Fatalf("duplicate cache error = %v, want ErrCacheExists", err)
	}
	mustCreateCache(t, limited, "c2", "bob")
	if err := limited.CreateCache("c3", "carol"); !errors.Is(err, impl.ErrCacheLimit) {
		t.Fatalf("cache limit error = %v, want ErrCacheLimit", err)
	}
}

func TestDestroyCacheRemovesTickets(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-1", "api", tktBase.Add(20*time.Minute)))

	if err := w.DestroyCache("c1"); err != nil {
		t.Fatalf("DestroyCache failed: %v", err)
	}
	if _, ok := w.CacheInfo("c1"); ok {
		t.Fatalf("cache info survived destroy")
	}
	if _, err := w.GetTicket("c1", impl.TicketRequest{Service: "api"}); !errors.Is(err, impl.ErrCacheNotFound) {
		t.Fatalf("get after destroy error = %v, want ErrCacheNotFound", err)
	}
	if err := w.DestroyCache("c1"); !errors.Is(err, impl.ErrCacheNotFound) {
		t.Fatalf("second destroy error = %v, want ErrCacheNotFound", err)
	}
}

func TestStoreTicketBindsFieldsAndRejectsMismatch(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")

	bound := serviceTicket("svc-1", "api", tktBase.Add(20*time.Minute))
	bound.CacheID = ""
	bound.Principal = ""
	mustStoreTicket(t, w, "c1", bound)

	got, err := w.GetTicket("c1", impl.TicketRequest{Service: "api"})
	if err != nil {
		t.Fatalf("GetTicket failed: %v", err)
	}
	if got.CacheID != "c1" || got.Principal != "alice" {
		t.Fatalf("bound ticket = %+v", got)
	}

	foreignPrincipal := serviceTicket("svc-2", "api", tktBase.Add(20*time.Minute))
	foreignPrincipal.Principal = "bob"
	if err := w.StoreTicket("c1", foreignPrincipal); !errors.Is(err, impl.ErrTicketMismatch) {
		t.Fatalf("foreign principal error = %v, want ErrTicketMismatch", err)
	}
	foreignCache := serviceTicket("svc-3", "api", tktBase.Add(20*time.Minute))
	foreignCache.CacheID = "c2"
	if err := w.StoreTicket("c1", foreignCache); !errors.Is(err, impl.ErrTicketMismatch) {
		t.Fatalf("foreign cache error = %v, want ErrTicketMismatch", err)
	}
}

func TestStoreTicketValidatesShapeAndLimits(t *testing.T) {
	w := newWarden(impl.CacheConfig{MaxTickets: 2})
	mustCreateCache(t, w, "c1", "alice")

	badKind := serviceTicket("bad-kind", "api", tktBase.Add(20*time.Minute))
	badKind.Kind = "cookie"
	if err := w.StoreTicket("c1", badKind); !errors.Is(err, impl.ErrInvalidTicket) {
		t.Fatalf("bad kind error = %v, want ErrInvalidTicket", err)
	}

	tgtWithService := impl.Ticket{
		ID:        "tgt-bad",
		Kind:      impl.TicketKindTGT,
		Service:   "krbtgt",
		IssuedAt:  tktBase.Add(-time.Minute),
		ExpiresAt: tktBase.Add(2 * time.Hour),
	}
	if err := w.StoreTicket("c1", tgtWithService); !errors.Is(err, impl.ErrInvalidTicket) {
		t.Fatalf("tgt with service error = %v, want ErrInvalidTicket", err)
	}

	serviceWithoutName := serviceTicket("svc-noname", "", tktBase.Add(20*time.Minute))
	if err := w.StoreTicket("c1", serviceWithoutName); !errors.Is(err, impl.ErrInvalidTicket) {
		t.Fatalf("service without name error = %v, want ErrInvalidTicket", err)
	}

	backwards := serviceTicket("svc-backwards", "api", tktBase.Add(-time.Minute))
	if err := w.StoreTicket("c1", backwards); !errors.Is(err, impl.ErrInvalidTicket) {
		t.Fatalf("backwards lifetime error = %v, want ErrInvalidTicket", err)
	}

	expired := serviceTicket("svc-expired", "api", tktBase.Add(-time.Second))
	if err := w.StoreTicket("c1", expired); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired store error = %v, want ErrTicketExpired", err)
	}

	first := serviceTicket("svc-1", "api", tktBase.Add(20*time.Minute))
	mustStoreTicket(t, w, "c1", first)
	if err := w.StoreTicket("c1", first); !errors.Is(err, impl.ErrDuplicateTicket) {
		t.Fatalf("duplicate ticket error = %v, want ErrDuplicateTicket", err)
	}
	mustStoreTicket(t, w, "c1", serviceTicket("svc-2", "api", tktBase.Add(30*time.Minute)))
	if err := w.StoreTicket("c1", serviceTicket("svc-3", "api", tktBase.Add(40*time.Minute))); !errors.Is(err, impl.ErrTicketLimit) {
		t.Fatalf("ticket limit error = %v, want ErrTicketLimit", err)
	}
}

func TestGetTicketReturnsServiceTicket(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", impl.Ticket{
		ID:        "tgt-1",
		Kind:      impl.TicketKindTGT,
		IssuedAt:  tktBase.Add(-time.Minute),
		ExpiresAt: tktBase.Add(2 * time.Hour),
	})
	mustStoreTicket(t, w, "c1", serviceTicket("svc-db", "db:5432", tktBase.Add(20*time.Minute)))
	mustStoreTicket(t, w, "c1", serviceTicket("svc-mail", "mail:993", tktBase.Add(20*time.Minute)))

	db, err := w.GetTicket("c1", impl.TicketRequest{Service: "db:5432"})
	if err != nil || db.ID != "svc-db" {
		t.Fatalf("db ticket = %+v, %v", db, err)
	}
	mail, err := w.GetTicket("c1", impl.TicketRequest{Service: "mail:993"})
	if err != nil || mail.ID != "svc-mail" {
		t.Fatalf("mail ticket = %+v, %v", mail, err)
	}
	if _, err := w.GetTicket("c1", impl.TicketRequest{Service: "realm"}); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("missing service error = %v, want ErrTicketNotFound", err)
	}
}

func TestGetTicketRejectsExpired(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-1", "api", tktBase.Add(5*time.Minute)))

	w.SetNow(tktBase.Add(6 * time.Minute))
	if _, err := w.GetTicket("c1", impl.TicketRequest{Service: "api"}); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired get error = %v, want ErrTicketExpired", err)
	}
}

func TestGetTicketHonorsForwardableAndProxiable(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-plain", "api", tktBase.Add(20*time.Minute)))

	if _, err := w.GetTicket("c1", impl.TicketRequest{Service: "api", Forwardable: true}); !errors.Is(err, impl.ErrFlagMismatch) {
		t.Fatalf("forwardable error = %v, want ErrFlagMismatch", err)
	}
	if _, err := w.GetTicket("c1", impl.TicketRequest{Service: "api", Proxiable: true}); !errors.Is(err, impl.ErrFlagMismatch) {
		t.Fatalf("proxiable error = %v, want ErrFlagMismatch", err)
	}

	forwardable := serviceTicket("svc-forwardable", "api", tktBase.Add(20*time.Minute))
	forwardable.Forwardable = true
	mustStoreTicket(t, w, "c1", forwardable)
	got, err := w.GetTicket("c1", impl.TicketRequest{Service: "api", Forwardable: true})
	if err != nil || got.ID != "svc-forwardable" {
		t.Fatalf("forwardable ticket = %+v, %v", got, err)
	}
}

func TestGetTicketUsesEarliestExpiry(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-late", "api", tktBase.Add(30*time.Minute)))
	mustStoreTicket(t, w, "c1", serviceTicket("svc-early", "api", tktBase.Add(10*time.Minute)))

	got, err := w.GetTicket("c1", impl.TicketRequest{Service: "api"})
	if err != nil {
		t.Fatalf("GetTicket failed: %v", err)
	}
	if got.ID != "svc-early" {
		t.Fatalf("selected %s, want svc-early", got.ID)
	}
}

func TestRenewTicketExtendsWithinWindow(t *testing.T) {
	w := newWarden(impl.CacheConfig{
		RenewWindow: 5 * time.Minute,
		RenewLease:  2 * time.Hour,
		MaxLifetime: 24 * time.Hour,
	})
	mustCreateCache(t, w, "c1", "alice")
	ticket := serviceTicket("svc-1", "api", tktBase.Add(20*time.Minute))
	ticket.IssuedAt = tktBase
	mustStoreTicket(t, w, "c1", ticket)

	w.SetNow(tktBase.Add(16 * time.Minute))
	renewed, err := w.RenewTicket("c1", "svc-1")
	if err != nil {
		t.Fatalf("RenewTicket failed: %v", err)
	}
	wantExpiry := tktBase.Add(16*time.Minute + 2*time.Hour)
	if !renewed.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("renewed expiry = %v, want %v", renewed.ExpiresAt, wantExpiry)
	}
	life, err := w.Lifetime("c1", "svc-1")
	if err != nil || life != 2*time.Hour {
		t.Fatalf("lifetime = %v, %v, want 2h", life, err)
	}
}

func TestRenewTicketRejectsClosedWindowAndFlags(t *testing.T) {
	w := newWarden(impl.CacheConfig{RenewWindow: 5 * time.Minute, RenewLease: time.Hour})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-early", "api", tktBase.Add(20*time.Minute)))

	w.SetNow(tktBase.Add(10 * time.Minute))
	if _, err := w.RenewTicket("c1", "svc-early"); !errors.Is(err, impl.ErrRenewWindowClosed) {
		t.Fatalf("outside window error = %v, want ErrRenewWindowClosed", err)
	}

	fixed := serviceTicket("svc-fixed", "api", tktBase.Add(20*time.Minute))
	fixed.Renewable = false
	mustStoreTicket(t, w, "c1", fixed)
	w.SetNow(tktBase.Add(16 * time.Minute))
	if _, err := w.RenewTicket("c1", "svc-fixed"); !errors.Is(err, impl.ErrNotRenewable) {
		t.Fatalf("non renewable error = %v, want ErrNotRenewable", err)
	}

	w.SetNow(tktBase.Add(21 * time.Minute))
	if _, err := w.RenewTicket("c1", "svc-early"); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("expired renew error = %v, want ErrTicketExpired", err)
	}
}

func TestPurgeExpiredRespectsBatch(t *testing.T) {
	w := newWarden(impl.CacheConfig{PurgeBatch: 3})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-1", "api", tktBase.Add(5*time.Minute)))
	mustStoreTicket(t, w, "c1", serviceTicket("svc-2", "api", tktBase.Add(6*time.Minute)))
	mustStoreTicket(t, w, "c1", serviceTicket("svc-3", "api", tktBase.Add(7*time.Minute)))
	mustStoreTicket(t, w, "c1", serviceTicket("svc-live", "api", tktBase.Add(2*time.Hour)))

	w.SetNow(tktBase.Add(10 * time.Minute))
	if got, err := w.PurgeExpired("c1", 0); !errors.Is(err, impl.ErrInvalidPurgeLimit) {
		t.Fatalf("limit 0 = %d, %v, want ErrInvalidPurgeLimit", got, err)
	}
	if got, err := w.PurgeExpired("c1", 4); !errors.Is(err, impl.ErrInvalidPurgeLimit) {
		t.Fatalf("limit above batch = %d, %v, want ErrInvalidPurgeLimit", got, err)
	}
	if got, err := w.PurgeExpired("c1", 2); err != nil || got != 2 {
		t.Fatalf("first purge = %d, %v, want 2", got, err)
	}
	if got, err := w.PurgeExpired("c1", 2); err != nil || got != 1 {
		t.Fatalf("second purge = %d, %v, want 1", got, err)
	}
	if got, err := w.PurgeExpired("c1", 2); err != nil || got != 0 {
		t.Fatalf("third purge = %d, %v, want 0", got, err)
	}
	info, ok := w.CacheInfo("c1")
	if !ok || info.Tickets != 1 {
		t.Fatalf("cache info = %+v, %v", info, ok)
	}
	if _, err := w.GetTicket("c1", impl.TicketRequest{Service: "api"}); err != nil {
		t.Fatalf("live ticket missing after purge: %v", err)
	}
}

func TestLifetimeAndMissingTicket(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-1", "api", tktBase.Add(30*time.Minute)))

	life, err := w.Lifetime("c1", "svc-1")
	if err != nil || life != 30*time.Minute {
		t.Fatalf("lifetime = %v, %v, want 30m", life, err)
	}
	w.SetNow(tktBase.Add(10 * time.Minute))
	life, err = w.Lifetime("c1", "svc-1")
	if err != nil || life != 20*time.Minute {
		t.Fatalf("lifetime after clock = %v, %v, want 20m", life, err)
	}
	if _, err := w.Lifetime("c1", "missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("missing lifetime error = %v, want ErrTicketNotFound", err)
	}
}

func TestCachesAreIsolated(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c-alice", "alice")
	mustCreateCache(t, w, "c-bob", "bob")

	aliceTicket := serviceTicket("svc-1", "api", tktBase.Add(20*time.Minute))
	mustStoreTicket(t, w, "c-alice", aliceTicket)
	bobTicket := serviceTicket("svc-1", "api", tktBase.Add(40*time.Minute))
	mustStoreTicket(t, w, "c-bob", bobTicket)

	aliceGot, err := w.GetTicket("c-alice", impl.TicketRequest{Service: "api"})
	if err != nil || aliceGot.Principal != "alice" || !aliceGot.ExpiresAt.Equal(tktBase.Add(20*time.Minute)) {
		t.Fatalf("alice ticket = %+v, %v", aliceGot, err)
	}
	bobGot, err := w.GetTicket("c-bob", impl.TicketRequest{Service: "api"})
	if err != nil || bobGot.Principal != "bob" || !bobGot.ExpiresAt.Equal(tktBase.Add(40*time.Minute)) {
		t.Fatalf("bob ticket = %+v, %v", bobGot, err)
	}

	w.SetNow(tktBase.Add(16 * time.Minute))
	if _, err := w.RenewTicket("c-alice", "svc-1"); err != nil {
		t.Fatalf("alice renew failed: %v", err)
	}
	bobLife, err := w.Lifetime("c-bob", "svc-1")
	if err != nil || bobLife != 24*time.Minute {
		t.Fatalf("bob lifetime = %v, %v, want 24m", bobLife, err)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	w := newWarden(impl.CacheConfig{})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-1", "api", tktBase.Add(20*time.Minute)))

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newWarden(impl.CacheConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, err := restored.GetTicket("c1", impl.TicketRequest{Service: "api"})
	if err != nil || got.ID != "svc-1" {
		t.Fatalf("restored ticket = %+v, %v", got, err)
	}

	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if _, err := restored.GetTicket("c1", impl.TicketRequest{Service: "api"}); err != nil {
		t.Fatalf("bad restore damaged cache: %v", err)
	}
}

func TestConcurrentGetWhilePurge(t *testing.T) {
	w := newWarden(impl.CacheConfig{PurgeBatch: 8})
	mustCreateCache(t, w, "c1", "alice")
	mustStoreTicket(t, w, "c1", serviceTicket("svc-live", "api", tktBase.Add(time.Hour)))
	for i := 0; i < 4; i++ {
		mustStoreTicket(t, w, "c1", serviceTicket("old-"+string(rune('a'+i)), "api", tktBase.Add(5*time.Minute)))
	}
	w.SetNow(tktBase.Add(10 * time.Minute))

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := w.GetTicket("c1", impl.TicketRequest{Service: "api"})
			if err != nil {
				errs <- err
				return
			}
			if got.ID != "svc-live" {
				errs <- errors.New("wrong ticket " + got.ID)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 8; i++ {
			if _, err := w.PurgeExpired("c1", 8); err != nil {
				errs <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent get/purge failed: %v", err)
	}
}
