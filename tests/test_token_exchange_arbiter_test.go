package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth-04"
)

var txBase = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func newArbiter(cfg impl.ExchangeConfig) *impl.TokenExchangeArbiter {
	a := impl.NewTokenExchangeArbiter(cfg)
	a.SetNow(txBase)
	return a
}

func mustType(t *testing.T, a *impl.TokenExchangeArbiter, name string, policy impl.TypePolicy) {
	t.Helper()
	if err := a.RegisterType(name, policy); err != nil {
		t.Fatalf("RegisterType(%s) failed: %v", name, err)
	}
}

func standardArbiter(t *testing.T, cfg impl.ExchangeConfig) *impl.TokenExchangeArbiter {
	t.Helper()
	a := newArbiter(cfg)
	mustType(t, a, "access", impl.TypePolicy{AllowsSubject: true})
	mustType(t, a, "actor", impl.TypePolicy{AllowsActor: true})
	return a
}

func subjectToken(id string, ttl time.Duration) impl.PresentedToken {
	return impl.PresentedToken{
		ID:        id,
		Type:      "access",
		Subject:   "alice",
		Audiences: []string{"api", "mail"},
		Scopes:    []string{"read", "write"},
		IssuedAt:  txBase.Add(-time.Minute),
		ExpiresAt: txBase.Add(ttl),
	}
}

func actorToken(id string, ttl time.Duration) impl.PresentedToken {
	return impl.PresentedToken{
		ID:        id,
		Type:      "actor",
		Subject:   "svc-bot",
		Audiences: []string{"api", "calendar"},
		Scopes:    []string{"read", "write", "admin"},
		IssuedAt:  txBase.Add(-time.Minute),
		ExpiresAt: txBase.Add(ttl),
	}
}

func presentDerived(d impl.DerivedToken) impl.PresentedToken {
	return impl.PresentedToken{
		ID:        d.ID,
		Type:      impl.DerivedType,
		Subject:   d.Subject,
		Audiences: []string{d.Audience},
		Scopes:    d.Scopes,
		IssuedAt:  d.IssuedAt,
		ExpiresAt: d.ExpiresAt,
	}
}

func mustExchange(t *testing.T, a *impl.TokenExchangeArbiter, req impl.ExchangeRequest) impl.DerivedToken {
	t.Helper()
	d, err := a.Submit(req)
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	return d
}

func TestRegisterTypeValidationAndListing(t *testing.T) {
	a := newArbiter(impl.ExchangeConfig{MaxTypes: 2})
	if err := a.RegisterType(" ", impl.TypePolicy{AllowsSubject: true}); !errors.Is(err, impl.ErrInvalidType) {
		t.Fatalf("blank type error = %v, want ErrInvalidType", err)
	}
	if err := a.RegisterType("empty", impl.TypePolicy{}); !errors.Is(err, impl.ErrInvalidType) {
		t.Fatalf("roleless type error = %v, want ErrInvalidType", err)
	}
	mustType(t, a, "access", impl.TypePolicy{AllowsSubject: true, AllowsActor: true})
	if err := a.RegisterType("access", impl.TypePolicy{AllowsSubject: true}); !errors.Is(err, impl.ErrDuplicateType) {
		t.Fatalf("duplicate type error = %v, want ErrDuplicateType", err)
	}
	mustType(t, a, "actor", impl.TypePolicy{AllowsActor: true})
	if err := a.RegisterType("third", impl.TypePolicy{AllowsActor: true}); !errors.Is(err, impl.ErrTypeLimit) {
		t.Fatalf("type limit error = %v, want ErrTypeLimit", err)
	}
	types := a.Types()
	if len(types) != 2 || types[0] != "access" || types[1] != "actor" {
		t.Fatalf("Types = %v, want [access actor]", types)
	}
}

func TestSubmitDerivesNarrowToken(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	d := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read", "write"},
	})
	if d.Type != impl.DerivedType || d.Subject != "alice" || d.ActorSubject != "svc-bot" {
		t.Fatalf("derived token = %+v", d)
	}
	if d.Audience != "api" {
		t.Fatalf("audience = %q, want api", d.Audience)
	}
	if len(d.Scopes) != 2 || d.Scopes[0] != "read" || d.Scopes[1] != "write" {
		t.Fatalf("scopes = %v", d.Scopes)
	}
	if d.Depth != 1 || d.ParentID != "" || d.RootID != d.ID {
		t.Fatalf("lineage = depth %d parent %q root %q id %q", d.Depth, d.ParentID, d.RootID, d.ID)
	}
	wantExpiry := txBase.Add(5 * time.Minute)
	if !d.ExpiresAt.Equal(wantExpiry) {
		t.Fatalf("expiry = %v, want %v", d.ExpiresAt, wantExpiry)
	}
}

func TestSubmitRejectsUnknownAndWrongRoleTypes(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})

	badSubject := subjectToken("st", 10*time.Minute)
	badSubject.Type = "actor"
	if _, err := a.Submit(impl.ExchangeRequest{SubjectToken: badSubject, ActorToken: actorToken("at", 5*time.Minute), Audience: "api", Scopes: []string{"read"}}); !errors.Is(err, impl.ErrRoleMismatch) {
		t.Fatalf("actor as subject error = %v, want ErrRoleMismatch", err)
	}

	badActor := actorToken("at", 5*time.Minute)
	badActor.Type = "access"
	if _, err := a.Submit(impl.ExchangeRequest{SubjectToken: subjectToken("st", 10*time.Minute), ActorToken: badActor, Audience: "api", Scopes: []string{"read"}}); !errors.Is(err, impl.ErrRoleMismatch) {
		t.Fatalf("subject type as actor error = %v, want ErrRoleMismatch", err)
	}

	ghost := subjectToken("st", 10*time.Minute)
	ghost.Type = "ghost"
	if _, err := a.Submit(impl.ExchangeRequest{SubjectToken: ghost, ActorToken: actorToken("at", 5*time.Minute), Audience: "api", Scopes: []string{"read"}}); !errors.Is(err, impl.ErrUnknownType) {
		t.Fatalf("unknown subject type error = %v, want ErrUnknownType", err)
	}
}

func TestSubmitRejectsExpiredOrInactiveTokens(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})

	expired := subjectToken("st", -time.Minute)
	if _, err := a.Submit(impl.ExchangeRequest{SubjectToken: expired, ActorToken: actorToken("at", 5*time.Minute), Audience: "api", Scopes: []string{"read"}}); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired subject error = %v, want ErrTokenExpired", err)
	}

	future := actorToken("at", 5*time.Minute)
	future.IssuedAt = txBase.Add(time.Minute)
	if _, err := a.Submit(impl.ExchangeRequest{SubjectToken: subjectToken("st", 10*time.Minute), ActorToken: future, Audience: "api", Scopes: []string{"read"}}); !errors.Is(err, impl.ErrTokenInactive) {
		t.Fatalf("future actor error = %v, want ErrTokenInactive", err)
	}
}

func TestSubmitRejectsAudienceWidening(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	for _, audience := range []string{"mail", "calendar", "other"} {
		req := impl.ExchangeRequest{
			SubjectToken: subjectToken("st", 10*time.Minute),
			ActorToken:   actorToken("at", 5*time.Minute),
			Audience:     audience,
			Scopes:       []string{"read"},
		}
		if _, err := a.Submit(req); !errors.Is(err, impl.ErrAudienceWidening) {
			t.Fatalf("audience %q error = %v, want ErrAudienceWidening", audience, err)
		}
	}
}

func TestSubmitRejectsScopeEscalation(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	for _, scope := range []string{"admin", "write-special"} {
		req := impl.ExchangeRequest{
			SubjectToken: subjectToken("st", 10*time.Minute),
			ActorToken:   actorToken("at", 5*time.Minute),
			Audience:     "api",
			Scopes:       []string{"read", scope},
		}
		if _, err := a.Submit(req); !errors.Is(err, impl.ErrScopeEscalation) {
			t.Fatalf("scope %q error = %v, want ErrScopeEscalation", scope, err)
		}
	}
}

func TestSubmitScopeIntersectionIsSorted(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	sub := subjectToken("st", 10*time.Minute)
	sub.Scopes = []string{"write", "read", "read"}
	act := actorToken("at", 5*time.Minute)
	act.Scopes = []string{"read", "write", "admin"}

	d := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: sub,
		ActorToken:   act,
		Audience:     "api",
		Scopes:       []string{"write", "read", "read"},
	})
	if len(d.Scopes) != 2 || d.Scopes[0] != "read" || d.Scopes[1] != "write" {
		t.Fatalf("scopes = %v, want [read write]", d.Scopes)
	}
}

func TestDerivedChainTracksLineage(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	first := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})
	second := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: presentDerived(first),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     first.Audience,
		Scopes:       first.Scopes,
	})
	if second.Depth != 2 || second.ParentID != first.ID || second.RootID != first.RootID {
		t.Fatalf("second lineage = depth %d parent %q root %q", second.Depth, second.ParentID, second.RootID)
	}
	if second.Subject != "alice" {
		t.Fatalf("second subject = %q", second.Subject)
	}
	if got := a.CountBySubject("alice"); got != 2 {
		t.Fatalf("CountBySubject = %d, want 2", got)
	}
	descendants := a.Descendants(first.RootID)
	if len(descendants) != 1 || descendants[0].ID != second.ID {
		t.Fatalf("Descendants = %+v", descendants)
	}
}

func TestDepthLimitEnforced(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{MaxDepth: 1})
	first := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})
	req := impl.ExchangeRequest{
		SubjectToken: presentDerived(first),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     first.Audience,
		Scopes:       first.Scopes,
	}
	if _, err := a.Submit(req); !errors.Is(err, impl.ErrDepthLimit) {
		t.Fatalf("depth limit error = %v, want ErrDepthLimit", err)
	}
}

func TestChainNodeLimitEnforced(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{MaxDepth: 4, MaxChainNodes: 2})
	first := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})
	req := impl.ExchangeRequest{
		SubjectToken: presentDerived(first),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     first.Audience,
		Scopes:       first.Scopes,
	}
	if _, err := a.Submit(req); !errors.Is(err, impl.ErrChainLimit) {
		t.Fatalf("chain limit error = %v, want ErrChainLimit", err)
	}
}

func TestPerSubjectLimitEnforced(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{MaxPerSubject: 1})
	mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})
	req := impl.ExchangeRequest{
		SubjectToken: subjectToken("st-2", 10*time.Minute),
		ActorToken:   actorToken("at-2", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	}
	if _, err := a.Submit(req); !errors.Is(err, impl.ErrSubjectLimit) {
		t.Fatalf("subject limit error = %v, want ErrSubjectLimit", err)
	}
}

func TestRevokeCascadesThroughSubtree(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	first := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})
	second := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: presentDerived(first),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     first.Audience,
		Scopes:       first.Scopes,
	})
	third := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: presentDerived(second),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     first.Audience,
		Scopes:       first.Scopes,
	})

	descendants := a.Descendants(first.ID)
	if len(descendants) != 2 || descendants[0].ID != second.ID || descendants[1].ID != third.ID {
		t.Fatalf("Descendants = %+v", descendants)
	}
	count, err := a.Revoke(first.ID)
	if err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if count != 3 {
		t.Fatalf("revoked count = %d, want 3", count)
	}
	for _, id := range []string{first.ID, second.ID, third.ID} {
		got, ok := a.Derived(id)
		if !ok || !got.Revoked {
			t.Fatalf("token %s not revoked: %+v, %v", id, got, ok)
		}
	}
	if _, err := a.Revoke("missing"); !errors.Is(err, impl.ErrNotFound) {
		t.Fatalf("unknown revoke error = %v, want ErrNotFound", err)
	}
}

func TestPurgeExpiredRespectsBatch(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{DerivedLifetime: time.Minute})
	first := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})
	second := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st-2", 10*time.Minute),
		ActorToken:   actorToken("at-2", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})

	a.SetNow(txBase.Add(2 * time.Minute))
	if got, err := a.PurgeExpired(0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("limit 0 = %d, %v, want ErrInvalidRequest", got, err)
	}
	if got, err := a.PurgeExpired(1); err != nil || got != 1 {
		t.Fatalf("first purge = %d, %v, want 1", got, err)
	}
	if got, err := a.PurgeExpired(1); err != nil || got != 1 {
		t.Fatalf("second purge = %d, %v, want 1", got, err)
	}
	if _, ok := a.Derived(first.ID); ok {
		t.Fatalf("first token survived purge")
	}
	if _, ok := a.Derived(second.ID); ok {
		t.Fatalf("second token survived purge")
	}
}

func TestSnapshotRestoreKeepsLineage(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	first := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: subjectToken("st", 10*time.Minute),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     "api",
		Scopes:       []string{"read"},
	})
	second := mustExchange(t, a, impl.ExchangeRequest{
		SubjectToken: presentDerived(first),
		ActorToken:   actorToken("at", 5*time.Minute),
		Audience:     first.Audience,
		Scopes:       first.Scopes,
	})

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newArbiter(impl.ExchangeConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.CountBySubject("alice"); got != 2 {
		t.Fatalf("restored count = %d, want 2", got)
	}
	got, ok := restored.Derived(second.ID)
	if !ok || got.ParentID != first.ID || got.Depth != 2 {
		t.Fatalf("restored second = %+v, %v", got, ok)
	}
	if descendants := restored.Descendants(first.ID); len(descendants) != 1 {
		t.Fatalf("restored descendants = %+v", descendants)
	}

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.CountBySubject("alice"); got != 2 {
		t.Fatalf("bad restore changed count to %d", got)
	}
}

func TestConcurrentExchangesProduceDistinctTokens(t *testing.T) {
	a := standardArbiter(t, impl.ExchangeConfig{})
	const workers = 6
	var wg sync.WaitGroup
	ids := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			d, err := a.Submit(impl.ExchangeRequest{
				SubjectToken: subjectToken("st", 10*time.Minute),
				ActorToken:   actorToken("at", 5*time.Minute),
				Audience:     "api",
				Scopes:       []string{"read"},
			})
			errs[idx] = err
			ids[idx] = d.ID
		}(i)
	}
	wg.Wait()

	seen := map[string]bool{}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if ids[i] == "" || seen[ids[i]] {
			t.Fatalf("worker %d id = %q, duplicate or empty", i, ids[i])
		}
		seen[ids[i]] = true
	}
	if got := a.CountBySubject("alice"); got != workers {
		t.Fatalf("CountBySubject = %d, want %d", got, workers)
	}
}
