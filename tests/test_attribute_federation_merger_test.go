package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth-01"
)

var merBase = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func newMerger(cfg impl.MergerConfig) *impl.AttributeFederationMerger {
	m := impl.NewAttributeFederationMerger(cfg)
	m.SetNow(merBase)
	return m
}

func copyAttrs(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func okSpec(id, audience string, priority int, attrs map[string]string) impl.SourceSpec {
	return impl.SourceSpec{
		ID:       id,
		Audience: audience,
		Priority: priority,
		MaxAge:   time.Hour,
		Fetch: func(subject string, required []string) (impl.Envelope, error) {
			return impl.Envelope{
				SourceID:   id,
				Subject:    subject,
				Audience:   audience,
				IssuedAt:   merBase.Add(-time.Minute),
				ExpiresAt:  merBase.Add(30 * time.Minute),
				Attributes: copyAttrs(attrs),
			}, nil
		},
		Verify: func(impl.Envelope) error { return nil },
	}
}

func mustRegister(t *testing.T, m *impl.AttributeFederationMerger, spec impl.SourceSpec) {
	t.Helper()
	if err := m.RegisterSource(spec); err != nil {
		t.Fatalf("RegisterSource(%s) failed: %v", spec.ID, err)
	}
}

func mustAggregate(t *testing.T, m *impl.AttributeFederationMerger, req impl.AggregateRequest) impl.AggregateResult {
	t.Helper()
	res, err := m.Aggregate(req)
	if err != nil {
		t.Fatalf("Aggregate(%s) failed: %v", req.Subject, err)
	}
	return res
}

func outcomeByID(t *testing.T, res impl.AggregateResult, id string) impl.SourceOutcome {
	t.Helper()
	for _, o := range res.Sources {
		if o.SourceID == id {
			return o
		}
	}
	t.Fatalf("source outcome %s missing from %+v", id, res.Sources)
	return impl.SourceOutcome{}
}

func TestMergerZeroConfigDefaultsAndSourceLimit(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	cfg := m.Config()
	if cfg.SourceLimit != impl.DefaultSourceLimit || cfg.CacheLimit != impl.DefaultCacheLimit {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.SourceTimeout != impl.DefaultSourceTimeout || cfg.SnapshotLimit != impl.DefaultSnapshotLimit {
		t.Fatalf("defaults = %+v", cfg)
	}
	for i := 0; i < impl.DefaultSourceLimit; i++ {
		mustRegister(t, m, okSpec("s"+string(rune('a'+i)), "aud", i+1, map[string]string{"k": "v"}))
	}
	extra := okSpec("overflow", "aud", 50, map[string]string{"k": "v"})
	if err := m.RegisterSource(extra); !errors.Is(err, impl.ErrSourceLimit) {
		t.Fatalf("source %d error = %v, want ErrSourceLimit", impl.DefaultSourceLimit+1, err)
	}
}

func TestRegisterSourceValidationAndDuplicate(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	good := okSpec("hr", "aud", 1, map[string]string{"dept": "eng"})

	bad := good
	bad.ID = " "
	if err := m.RegisterSource(bad); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("blank id error = %v, want ErrInvalidSource", err)
	}
	bad = good
	bad.Priority = 0
	if err := m.RegisterSource(bad); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("priority error = %v, want ErrInvalidSource", err)
	}
	bad = good
	bad.Audience = ""
	if err := m.RegisterSource(bad); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("audience error = %v, want ErrInvalidSource", err)
	}
	bad = good
	bad.Fetch = nil
	if err := m.RegisterSource(bad); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("fetch error = %v, want ErrInvalidSource", err)
	}
	bad = good
	bad.Verify = nil
	if err := m.RegisterSource(bad); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("verify error = %v, want ErrInvalidSource", err)
	}

	mustRegister(t, m, good)
	if err := m.RegisterSource(good); !errors.Is(err, impl.ErrDuplicateSource) {
		t.Fatalf("duplicate error = %v, want ErrDuplicateSource", err)
	}
}

func TestSourceLimitEnforced(t *testing.T) {
	m := newMerger(impl.MergerConfig{SourceLimit: 2})
	mustRegister(t, m, okSpec("one", "aud", 1, map[string]string{"a": "1"}))
	mustRegister(t, m, okSpec("two", "aud", 2, map[string]string{"b": "2"}))
	if err := m.RegisterSource(okSpec("three", "aud", 3, map[string]string{"c": "3"})); !errors.Is(err, impl.ErrSourceLimit) {
		t.Fatalf("third source error = %v, want ErrSourceLimit", err)
	}
	if got := len(m.Sources()); got != 2 {
		t.Fatalf("Sources length = %d, want 2", got)
	}
}

func TestRetireSourceRemovesFromAggregation(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	mustRegister(t, m, okSpec("active", "aud", 1, map[string]string{"email": "a@x"}))
	mustRegister(t, m, okSpec("gone", "aud", 2, map[string]string{"dept": "eng"}))

	if err := m.RetireSource("gone"); err != nil {
		t.Fatalf("RetireSource failed: %v", err)
	}
	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice"})
	if _, ok := res.Attributes["dept"]; ok {
		t.Fatalf("retired source contributed attributes: %+v", res.Attributes)
	}
	if res.Attributes["email"] != "a@x" {
		t.Fatalf("active attribute = %q, want a@x", res.Attributes["email"])
	}
	states := m.Sources()
	if len(states) != 2 || states[0].State != impl.SourceStateActive || states[1].State != impl.SourceStateRetired {
		t.Fatalf("source states = %+v", states)
	}
	if err := m.RetireSource("missing"); !errors.Is(err, impl.ErrSourceNotFound) {
		t.Fatalf("unknown retire error = %v, want ErrSourceNotFound", err)
	}
}

func TestAggregateRejectsBadAudienceAndExpiredEnvelope(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	badAudience := okSpec("bad-audience", "aud-a", 1, map[string]string{"role": "admin"})
	badAudience.Fetch = func(subject string, required []string) (impl.Envelope, error) {
		return impl.Envelope{
			SourceID:   "bad-audience",
			Subject:    subject,
			Audience:   "another-aud",
			IssuedAt:   merBase.Add(-time.Minute),
			ExpiresAt:  merBase.Add(10 * time.Minute),
			Attributes: map[string]string{"role": "admin"},
		}, nil
	}
	expired := okSpec("expired", "aud", 2, map[string]string{"email": "a@x"})
	expired.Fetch = func(subject string, required []string) (impl.Envelope, error) {
		return impl.Envelope{
			SourceID:   "expired",
			Subject:    subject,
			Audience:   "aud",
			IssuedAt:   merBase.Add(-time.Hour),
			ExpiresAt:  merBase.Add(-time.Minute),
			Attributes: map[string]string{"email": "a@x"},
		}, nil
	}
	mustRegister(t, m, badAudience)
	mustRegister(t, m, expired)

	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"role"}})
	if len(res.Attributes) != 0 {
		t.Fatalf("attributes from rejected sources = %+v", res.Attributes)
	}
	if res.Complete {
		t.Fatalf("result marked complete")
	}
	if len(res.Missing) != 1 || res.Missing[0] != "role" {
		t.Fatalf("Missing = %v, want [role]", res.Missing)
	}
	if got := outcomeByID(t, res, "bad-audience").Status; got != impl.OutcomeRejected {
		t.Fatalf("bad audience status = %q, want %q", got, impl.OutcomeRejected)
	}
	if got := outcomeByID(t, res, "expired").Status; got != impl.OutcomeRejected {
		t.Fatalf("expired status = %q, want %q", got, impl.OutcomeRejected)
	}
}

func TestAggregateVerifyFailureIsolated(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	unsigned := okSpec("unsigned", "aud", 1, map[string]string{"role": "admin"})
	unsigned.Verify = func(impl.Envelope) error { return errors.New("signature mismatch") }
	signed := okSpec("signed", "aud", 2, map[string]string{"email": "a@x"})
	mustRegister(t, m, unsigned)
	mustRegister(t, m, signed)

	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"email"}})
	if !res.Complete {
		t.Fatalf("result should be complete: %+v", res)
	}
	if res.Attributes["email"] != "a@x" {
		t.Fatalf("email = %q, want a@x", res.Attributes["email"])
	}
	if _, ok := res.Attributes["role"]; ok {
		t.Fatalf("failed verification still merged role: %+v", res.Attributes)
	}
	out := outcomeByID(t, res, "unsigned")
	if out.Status != impl.OutcomeRejected || out.Err == "" {
		t.Fatalf("unsigned outcome = %+v", out)
	}
}

func TestAggregatePriorityWinsConflict(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	mustRegister(t, m, okSpec("primary", "aud", 1, map[string]string{"role": "admin", "email": "a@x"}))
	mustRegister(t, m, okSpec("secondary", "aud", 5, map[string]string{"role": "viewer", "dept": "eng"}))

	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"role", "email", "dept"}})
	if !res.Complete {
		t.Fatalf("result incomplete: %+v", res)
	}
	if res.Attributes["role"] != "admin" {
		t.Fatalf("role = %q, want admin", res.Attributes["role"])
	}
	if res.Origins["role"] != "primary" {
		t.Fatalf("role origin = %q, want primary", res.Origins["role"])
	}
	if res.Attributes["dept"] != "eng" {
		t.Fatalf("dept = %q, want eng", res.Attributes["dept"])
	}
	view, ok := m.Merged("alice")
	if !ok {
		t.Fatalf("Merged(alice) missing")
	}
	role, ok := view.Values["role"]
	if !ok || role.Value != "admin" || role.SourceID != "primary" || role.Priority != 1 || !role.Conflict {
		t.Fatalf("merged role = %+v", role)
	}
}

func TestAggregateRequiredMissingIncomplete(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	mustRegister(t, m, okSpec("hr", "aud", 1, map[string]string{"email": "a@x"}))

	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"email", "dept"}})
	if res.Complete {
		t.Fatalf("result marked complete without dept")
	}
	if len(res.Missing) != 1 || res.Missing[0] != "dept" {
		t.Fatalf("Missing = %v, want [dept]", res.Missing)
	}
	cached, ok := m.LastResult("alice")
	if !ok {
		t.Fatalf("LastResult missing")
	}
	if cached.Complete || len(cached.Missing) != 1 || cached.Missing[0] != "dept" {
		t.Fatalf("cached result = %+v", cached)
	}
}

func TestAggregateTimeoutDoesNotBlockOthers(t *testing.T) {
	m := newMerger(impl.MergerConfig{SourceTimeout: 100 * time.Millisecond})
	release := make(chan struct{})
	defer close(release)

	slow := okSpec("slow", "aud", 1, map[string]string{"dept": "eng"})
	slow.Fetch = func(subject string, required []string) (impl.Envelope, error) {
		select {
		case <-release:
		case <-time.After(700 * time.Millisecond):
		}
		return impl.Envelope{
			SourceID:   "slow",
			Subject:    subject,
			Audience:   "aud",
			IssuedAt:   merBase.Add(-time.Minute),
			ExpiresAt:  merBase.Add(30 * time.Minute),
			Attributes: map[string]string{"dept": "eng"},
		}, nil
	}
	mustRegister(t, m, slow)
	mustRegister(t, m, okSpec("fast", "aud", 2, map[string]string{"email": "a@x"}))

	start := time.Now()
	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"email", "dept"}})
	elapsed := time.Since(start)

	if elapsed > 500*time.Millisecond {
		t.Fatalf("aggregate blocked for %v, want timeout isolation", elapsed)
	}
	if res.Attributes["email"] != "a@x" {
		t.Fatalf("fast source missing: %+v", res.Attributes)
	}
	if res.Complete {
		t.Fatalf("result complete although required dept timed out")
	}
	if got := outcomeByID(t, res, "slow").Status; got != impl.OutcomeTimeout {
		t.Fatalf("slow status = %q, want %q", got, impl.OutcomeTimeout)
	}
}

func TestAggregateRejectsForeignSubjectEnvelope(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	foreign := okSpec("foreign", "aud", 1, map[string]string{"role": "admin"})
	foreign.Fetch = func(subject string, required []string) (impl.Envelope, error) {
		return impl.Envelope{
			SourceID:   "foreign",
			Subject:    "bob",
			Audience:   "aud",
			IssuedAt:   merBase.Add(-time.Minute),
			ExpiresAt:  merBase.Add(10 * time.Minute),
			Attributes: map[string]string{"role": "admin"},
		}, nil
	}
	mustRegister(t, m, foreign)

	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice"})
	if len(res.Attributes) != 0 {
		t.Fatalf("foreign envelope merged: %+v", res.Attributes)
	}
	if got := outcomeByID(t, res, "foreign").Status; got != impl.OutcomeRejected {
		t.Fatalf("foreign status = %q, want %q", got, impl.OutcomeRejected)
	}
}

func TestLastResultAndSourceLast(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	mustRegister(t, m, okSpec("hr", "aud", 1, map[string]string{"email": "a@x"}))

	mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"email"}})

	cached, ok := m.LastResult("alice")
	if !ok || cached.Attributes["email"] != "a@x" {
		t.Fatalf("LastResult = %+v, %v", cached, ok)
	}
	out, ok := m.SourceLast("hr", "alice")
	if !ok || out.Status != impl.OutcomeOK || out.Attributes["email"] != "a@x" {
		t.Fatalf("SourceLast = %+v, %v", out, ok)
	}
	if _, ok := m.SourceLast("hr", "bob"); ok {
		t.Fatalf("SourceLast returned a record for an unaggregated subject")
	}
	if _, ok := m.LastResult("bob"); ok {
		t.Fatalf("LastResult returned a record for an unaggregated subject")
	}
}

func TestPurgeSubjectClearsCacheButKeepsSources(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	mustRegister(t, m, okSpec("hr", "aud", 1, map[string]string{"email": "a@x"}))
	mustAggregate(t, m, impl.AggregateRequest{Subject: "alice"})

	if err := m.PurgeSubject("alice"); err != nil {
		t.Fatalf("PurgeSubject failed: %v", err)
	}
	if _, ok := m.LastResult("alice"); ok {
		t.Fatalf("cache survived PurgeSubject")
	}
	if got := len(m.Sources()); got != 1 {
		t.Fatalf("sources after purge = %d, want 1", got)
	}
	res := mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"email"}})
	if !res.Complete || res.Attributes["email"] != "a@x" {
		t.Fatalf("aggregate after purge = %+v", res)
	}
}

func TestCacheLimitEvictsLeastRecentSubject(t *testing.T) {
	m := newMerger(impl.MergerConfig{CacheLimit: 1})
	mustRegister(t, m, okSpec("hr", "aud", 1, map[string]string{"email": "a@x"}))

	mustAggregate(t, m, impl.AggregateRequest{Subject: "alice"})
	mustAggregate(t, m, impl.AggregateRequest{Subject: "bob"})

	if _, ok := m.LastResult("alice"); ok {
		t.Fatalf("alice record survived cache limit 1")
	}
	if _, ok := m.LastResult("bob"); !ok {
		t.Fatalf("bob record missing")
	}
}

func TestSnapshotRestoreKeepsSourcesAndCache(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	mustRegister(t, m, okSpec("hr", "aud", 1, map[string]string{"email": "a@x"}))
	mustAggregate(t, m, impl.AggregateRequest{Subject: "alice", Required: []string{"email"}})

	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}

	restored := newMerger(impl.MergerConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := len(restored.Sources()); got != 1 {
		t.Fatalf("restored sources = %d, want 1", got)
	}
	cached, ok := restored.LastResult("alice")
	if !ok || cached.Attributes["email"] != "a@x" {
		t.Fatalf("restored cache = %+v, %v", cached, ok)
	}

	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.LastResult("alice"); !ok {
		t.Fatalf("bad restore damaged existing cache")
	}
}

func TestConcurrentAggregateSameSubjectConsistent(t *testing.T) {
	m := newMerger(impl.MergerConfig{})
	mustRegister(t, m, okSpec("hr", "aud", 1, map[string]string{"email": "a@x", "dept": "eng"}))

	const workers = 8
	var wg sync.WaitGroup
	results := make([]impl.AggregateResult, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = m.Aggregate(impl.AggregateRequest{Subject: "alice", Required: []string{"email"}})
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if !results[i].Complete || results[i].Attributes["email"] != "a@x" || results[i].Attributes["dept"] != "eng" {
			t.Fatalf("worker %d result = %+v", i, results[i])
		}
	}
	cached, ok := m.LastResult("alice")
	if !ok || cached.Attributes["email"] != "a@x" {
		t.Fatalf("cached result = %+v, %v", cached, ok)
	}
}
