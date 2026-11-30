package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth2-03"
)

var acrBase = time.Date(2026, 5, 4, 8, 0, 0, 0, time.UTC)

func newMapper(cfg impl.MapperConfig) *impl.AcrAssuranceMapper {
	m := impl.NewAcrAssuranceMapper(cfg)
	m.SetNow(acrBase)
	return m
}

func issuerSpec(name string, mappings map[string]impl.AssuranceLevel) impl.IssuerSpec {
	return impl.IssuerSpec{Issuer: name, Mappings: mappings}
}

func mustRegisterIssuer(t *testing.T, m *impl.AcrAssuranceMapper, spec impl.IssuerSpec) {
	t.Helper()
	if err := m.RegisterIssuer(spec); err != nil {
		t.Fatalf("RegisterIssuer(%s) failed: %v", spec.Issuer, err)
	}
}

func mustAcceptACR(t *testing.T, m *impl.AcrAssuranceMapper, req impl.AuthRequest) impl.RequestTicket {
	t.Helper()
	ticket, err := m.AcceptRequest(req)
	if err != nil {
		t.Fatalf("AcceptRequest(%s) failed: %v", req.RequestID, err)
	}
	return ticket
}

func mustEvaluateACR(t *testing.T, m *impl.AcrAssuranceMapper, ticketID string, assertion impl.Assertion) impl.AssuranceDecision {
	t.Helper()
	decision, err := m.Evaluate(ticketID, assertion)
	if err != nil {
		t.Fatalf("Evaluate(%s) failed: %v", ticketID, err)
	}
	return decision
}

func TestRegisterIssuerValidation(t *testing.T) {
	m := newMapper(impl.MapperConfig{MaxIssuers: 1})

	if err := m.RegisterIssuer(issuerSpec(" ", map[string]impl.AssuranceLevel{"acr": impl.LevelLow})); !errors.Is(err, impl.ErrInvalidIssuer) {
		t.Fatalf("blank issuer error = %v, want ErrInvalidIssuer", err)
	}
	if err := m.RegisterIssuer(impl.IssuerSpec{Issuer: "issuer-a"}); !errors.Is(err, impl.ErrInvalidIssuer) {
		t.Fatalf("empty mapping error = %v, want ErrInvalidIssuer", err)
	}
	if err := m.RegisterIssuer(issuerSpec("issuer-a", map[string]impl.AssuranceLevel{" ": impl.LevelLow})); !errors.Is(err, impl.ErrInvalidIssuer) {
		t.Fatalf("blank acr error = %v, want ErrInvalidIssuer", err)
	}
	if err := m.RegisterIssuer(issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acr": 0})); !errors.Is(err, impl.ErrInvalidIssuer) {
		t.Fatalf("zero level error = %v, want ErrInvalidIssuer", err)
	}
	if err := m.RegisterIssuer(issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acr": 4})); !errors.Is(err, impl.ErrInvalidIssuer) {
		t.Fatalf("level above range error = %v, want ErrInvalidIssuer", err)
	}

	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acr": impl.LevelLow}))
	if err := m.RegisterIssuer(issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acr": impl.LevelLow})); !errors.Is(err, impl.ErrDuplicateIssuer) {
		t.Fatalf("duplicate issuer error = %v, want ErrDuplicateIssuer", err)
	}
	if err := m.RegisterIssuer(issuerSpec("issuer-b", map[string]impl.AssuranceLevel{"acr": impl.LevelLow})); !errors.Is(err, impl.ErrIssuerLimit) {
		t.Fatalf("second issuer error = %v, want ErrIssuerLimit", err)
	}
}

func TestPutMappingBumpsVersion(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acr1": impl.LevelLow}))

	if err := m.PutMapping("issuer-a", "acr2", impl.LevelMedium); err != nil {
		t.Fatalf("PutMapping(acr2) failed: %v", err)
	}
	info, ok := m.Mappings("issuer-a")
	if !ok || info.Version != 2 || len(info.Mappings) != 2 || info.Mappings["acr2"] != impl.LevelMedium {
		t.Fatalf("Mappings after insert = %+v, %v, want version 2 with acr2 at medium", info, ok)
	}
	if err := m.PutMapping("issuer-a", "acr1", impl.LevelHigh); err != nil {
		t.Fatalf("PutMapping(acr1 replace) failed: %v", err)
	}
	info, _ = m.Mappings("issuer-a")
	if info.Version != 3 || info.Mappings["acr1"] != impl.LevelHigh {
		t.Fatalf("Mappings after replace = %+v, want version 3 with acr1 at high", info)
	}
	if err := m.PutMapping("issuer-x", "acr1", impl.LevelLow); !errors.Is(err, impl.ErrUnknownIssuer) {
		t.Fatalf("unknown issuer mapping error = %v, want ErrUnknownIssuer", err)
	}
	if err := m.PutMapping("issuer-a", "acr3", 0); !errors.Is(err, impl.ErrInvalidMapping) {
		t.Fatalf("invalid mapping level error = %v, want ErrInvalidMapping", err)
	}
	if info, _ := m.Mappings("issuer-a"); info.Version != 3 {
		t.Fatalf("mapping version after rejected put = %d, want 3", info.Version)
	}
}

func TestMappingLimitKeepsExisting(t *testing.T) {
	m := newMapper(impl.MapperConfig{MaxMappingsPerIssuer: 2})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{
		"acr1": impl.LevelLow,
		"acr2": impl.LevelMedium,
	}))

	if err := m.PutMapping("issuer-a", "acr3", impl.LevelHigh); !errors.Is(err, impl.ErrMappingLimit) {
		t.Fatalf("third mapping error = %v, want ErrMappingLimit", err)
	}
	info, _ := m.Mappings("issuer-a")
	if info.Version != 1 || len(info.Mappings) != 2 {
		t.Fatalf("Mappings after limit rejection = %+v, want version 1 with two entries", info)
	}
	if info.Mappings["acr2"] != impl.LevelMedium {
		t.Fatalf("existing mapping acr2 = %v, want medium", info.Mappings["acr2"])
	}
}

func TestSetDefaultLevel(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acr1": impl.LevelLow}))

	if err := m.SetDefaultLevel("issuer-a", impl.LevelLow); err != nil {
		t.Fatalf("SetDefaultLevel failed: %v", err)
	}
	info, _ := m.Mappings("issuer-a")
	if info.DefaultLevel != impl.LevelLow {
		t.Fatalf("Mappings after default = %+v, want low default", info)
	}
	if err := m.SetDefaultLevel("issuer-a", 0); !errors.Is(err, impl.ErrInvalidMapping) {
		t.Fatalf("zero default level error = %v, want ErrInvalidMapping", err)
	}
	if err := m.SetDefaultLevel("issuer-x", impl.LevelLow); !errors.Is(err, impl.ErrUnknownIssuer) {
		t.Fatalf("unknown issuer default error = %v, want ErrUnknownIssuer", err)
	}
}

func TestAcceptRequestValidation(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelLow}))

	if _, err := m.AcceptRequest(impl.AuthRequest{RequestID: "r0", Issuer: "issuer-x", Subject: "u1", RequestedACR: "acrA"}); !errors.Is(err, impl.ErrUnknownIssuer) {
		t.Fatalf("unknown issuer request error = %v, want ErrUnknownIssuer", err)
	}
	if _, err := m.AcceptRequest(impl.AuthRequest{RequestID: " ", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank request id error = %v, want ErrInvalidRequest", err)
	}
	if _, err := m.AcceptRequest(impl.AuthRequest{RequestID: "r0", Issuer: "issuer-a", Subject: " ", RequestedACR: "acrA"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank subject error = %v, want ErrInvalidRequest", err)
	}
	if _, err := m.AcceptRequest(impl.AuthRequest{RequestID: "r0", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acr-unknown"}); !errors.Is(err, impl.ErrUnknownACR) {
		t.Fatalf("unknown requested acr error = %v, want ErrUnknownACR", err)
	}
	if _, err := m.AcceptRequest(impl.AuthRequest{RequestID: "r0", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA", MaxAuthAge: -time.Minute}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative max age error = %v, want ErrInvalidRequest", err)
	}

	ticket := mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})
	if ticket.RequestedLevel != impl.LevelLow || ticket.MappingVersion != 1 || !ticket.AcceptedAt.Equal(acrBase) {
		t.Fatalf("ticket = %+v, want low level pinned at version 1", ticket)
	}
	if _, err := m.AcceptRequest(impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"}); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("duplicate request id error = %v, want ErrDuplicateRequest", err)
	}
}

func TestAcceptRequestLimit(t *testing.T) {
	m := newMapper(impl.MapperConfig{MaxRequestsPerIssuer: 2})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelLow}))

	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r2", Issuer: "issuer-a", Subject: "u2", RequestedACR: "acrA"})
	if _, err := m.AcceptRequest(impl.AuthRequest{RequestID: "r3", Issuer: "issuer-a", Subject: "u3", RequestedACR: "acrA"}); !errors.Is(err, impl.ErrRequestLimit) {
		t.Fatalf("third request error = %v, want ErrRequestLimit", err)
	}

	decision := mustEvaluateACR(t, m, "r1", impl.Assertion{Issuer: "issuer-a", Subject: "u1", ACR: "acrA", AuthTime: acrBase, Methods: []string{impl.MethodPassword}})
	if !decision.Satisfied || decision.Level != impl.LevelLow {
		t.Fatalf("decision for first ticket = %+v, want satisfied at low level", decision)
	}
}

func TestEvaluateSatisfied(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelMedium}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA", MaxAuthAge: time.Hour})

	decision := mustEvaluateACR(t, m, "r1", impl.Assertion{
		Issuer:   "issuer-a",
		Subject:  "u1",
		ACR:      "acrA",
		AuthTime: acrBase.Add(-5 * time.Minute),
		Methods:  []string{impl.MethodOTP},
	})
	if decision.State != impl.AssuranceSatisfied || !decision.Satisfied || decision.Denied || decision.Reauth {
		t.Fatalf("decision = %+v, want satisfied", decision)
	}
	if decision.Level != impl.LevelMedium || decision.RequestedLevel != impl.LevelMedium || decision.Version != 1 || decision.Reason != "" {
		t.Fatalf("decision levels = %+v, want medium at version 1 without reason", decision)
	}
}

func TestEvaluateLevelInsufficient(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{
		"acrHigh": impl.LevelHigh,
		"acrLow":  impl.LevelLow,
	}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrHigh"})

	decision := mustEvaluateACR(t, m, "r1", impl.Assertion{
		Issuer:   "issuer-a",
		Subject:  "u1",
		ACR:      "acrLow",
		AuthTime: acrBase,
		Methods:  []string{impl.MethodWebAuthn},
	})
	if !decision.Denied || decision.Satisfied || decision.Reason != impl.ReasonLevelInsufficient {
		t.Fatalf("decision = %+v, want denial for insufficient level", decision)
	}
	if decision.Level != impl.LevelLow || decision.RequestedLevel != impl.LevelHigh {
		t.Fatalf("decision levels = %+v, want low effective against high request", decision)
	}
}

func TestEvaluateMethodsInsufficient(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelMedium}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})

	decision := mustEvaluateACR(t, m, "r1", impl.Assertion{
		Issuer:   "issuer-a",
		Subject:  "u1",
		ACR:      "acrA",
		AuthTime: acrBase,
		Methods:  []string{impl.MethodPassword},
	})
	if !decision.Denied || decision.Reason != impl.ReasonMethodsInsufficient {
		t.Fatalf("decision = %+v, want denial for insufficient method", decision)
	}

	if strength, err := m.MethodStrength([]string{impl.MethodPassword}); err != nil || strength != int(impl.LevelLow) {
		t.Fatalf("MethodStrength(password) = %d, %v, want low", strength, err)
	}
	if strength, err := m.MethodStrength([]string{impl.MethodOTP}); err != nil || strength != int(impl.LevelMedium) {
		t.Fatalf("MethodStrength(otp) = %d, %v, want medium", strength, err)
	}
	if strength, err := m.MethodStrength([]string{impl.MethodWebAuthn}); err != nil || strength != int(impl.LevelHigh) {
		t.Fatalf("MethodStrength(webauthn) = %d, %v, want high", strength, err)
	}
	if _, err := m.MethodStrength(nil); !errors.Is(err, impl.ErrNoAuthMethod) {
		t.Fatalf("MethodStrength(empty) error = %v, want ErrNoAuthMethod", err)
	}
	if _, err := m.MethodStrength([]string{"sms"}); !errors.Is(err, impl.ErrUnknownMethod) {
		t.Fatalf("MethodStrength(unknown) error = %v, want ErrUnknownMethod", err)
	}
}

func TestEvaluateMaxAuthAge(t *testing.T) {
	m := newMapper(impl.MapperConfig{ClockSkew: 0})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelLow}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA", MaxAuthAge: 20 * time.Minute})
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r2", Issuer: "issuer-a", Subject: "u2", RequestedACR: "acrA", MaxAuthAge: 20 * time.Minute})

	fresh := mustEvaluateACR(t, m, "r1", impl.Assertion{Issuer: "issuer-a", Subject: "u1", ACR: "acrA", AuthTime: acrBase.Add(-10 * time.Minute), Methods: []string{impl.MethodPassword}})
	if !fresh.Satisfied || fresh.Reauth {
		t.Fatalf("fresh decision = %+v, want satisfied", fresh)
	}
	stale := mustEvaluateACR(t, m, "r2", impl.Assertion{Issuer: "issuer-a", Subject: "u2", ACR: "acrA", AuthTime: acrBase.Add(-40 * time.Minute), Methods: []string{impl.MethodPassword}})
	if !stale.Reauth || stale.State != impl.AssuranceReauth || stale.Reason != impl.ReasonAuthAge || stale.Denied {
		t.Fatalf("stale decision = %+v, want reauthentication for auth age", stale)
	}

	if ok, err := m.WithinMaxAge(acrBase.Add(-10*time.Minute), acrBase, 20*time.Minute); err != nil || !ok {
		t.Fatalf("WithinMaxAge(fresh) = %v, %v, want true", ok, err)
	}
	if ok, err := m.WithinMaxAge(acrBase.Add(-40*time.Minute), acrBase, 20*time.Minute); err != nil || ok {
		t.Fatalf("WithinMaxAge(stale) = %v, %v, want false", ok, err)
	}
	if _, err := m.WithinMaxAge(acrBase, acrBase, -time.Minute); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("WithinMaxAge(negative) error = %v, want ErrInvalidRequest", err)
	}
}

func TestEvaluateIdentityMismatch(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelLow}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r2", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})

	subject := mustEvaluateACR(t, m, "r1", impl.Assertion{Issuer: "issuer-a", Subject: "u2", ACR: "acrA", AuthTime: acrBase, Methods: []string{impl.MethodPassword}})
	if !subject.Denied || subject.Reason != impl.ReasonSubjectMismatch {
		t.Fatalf("subject mismatch decision = %+v, want subject denial", subject)
	}
	issuer := mustEvaluateACR(t, m, "r2", impl.Assertion{Issuer: "issuer-other", Subject: "u1", ACR: "acrA", AuthTime: acrBase, Methods: []string{impl.MethodPassword}})
	if !issuer.Denied || issuer.Reason != impl.ReasonIssuerMismatch {
		t.Fatalf("issuer mismatch decision = %+v, want issuer denial", issuer)
	}
}

func TestEvaluateUnknownAssertionACR(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelLow}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})

	decision := mustEvaluateACR(t, m, "r1", impl.Assertion{Issuer: "issuer-a", Subject: "u1", ACR: "acr-unknown", AuthTime: acrBase, Methods: []string{impl.MethodPassword}})
	if !decision.Denied || decision.Reason != impl.ReasonUnknownACR {
		t.Fatalf("unknown assertion acr decision = %+v, want unknown acr denial", decision)
	}
}

func TestPinnedMappingVersion(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelMedium}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})

	if err := m.PutMapping("issuer-a", "acrA", impl.LevelLow); err != nil {
		t.Fatalf("PutMapping replacement failed: %v", err)
	}
	old := mustEvaluateACR(t, m, "r1", impl.Assertion{Issuer: "issuer-a", Subject: "u1", ACR: "acrA", AuthTime: acrBase, Methods: []string{impl.MethodOTP}})
	if !old.Satisfied || old.Level != impl.LevelMedium || old.Version != 1 {
		t.Fatalf("old ticket decision = %+v, want medium at pinned version 1", old)
	}

	ticket := mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r2", Issuer: "issuer-a", Subject: "u2", RequestedACR: "acrA"})
	if ticket.RequestedLevel != impl.LevelLow || ticket.MappingVersion != 2 {
		t.Fatalf("new ticket = %+v, want low level at mapping version 2", ticket)
	}
	fresh := mustEvaluateACR(t, m, "r2", impl.Assertion{Issuer: "issuer-a", Subject: "u2", ACR: "acrA", AuthTime: acrBase, Methods: []string{impl.MethodPassword}})
	if !fresh.Satisfied || fresh.Level != impl.LevelLow || fresh.Version != 2 {
		t.Fatalf("new ticket decision = %+v, want low level at version 2", fresh)
	}
}

func TestConcurrentEvaluateSettlesOnce(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelMedium}))
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrA"})

	assertion := impl.Assertion{Issuer: "issuer-a", Subject: "u1", ACR: "acrA", AuthTime: acrBase, Methods: []string{impl.MethodOTP}}
	const workers = 8
	decisions := make([]impl.AssuranceDecision, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			decisions[idx], errs[idx] = m.Evaluate("r1", assertion)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent evaluate %d error = %v", i, err)
		}
		if decisions[i].State != impl.AssuranceSatisfied || decisions[i].Level != impl.LevelMedium {
			t.Fatalf("concurrent decision %d = %+v, want satisfied at medium", i, decisions[i])
		}
	}
	stats, err := m.Stats("issuer-a")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Requests != 1 || stats.Evaluated != 1 || stats.Satisfied != 1 || stats.Denied != 0 || stats.Reauth != 0 {
		t.Fatalf("Stats = %+v, want one request evaluated once as satisfied", stats)
	}
}

func TestSnapshotRestoresMappingVersionAndStats(t *testing.T) {
	m := newMapper(impl.MapperConfig{})
	mustRegisterIssuer(t, m, issuerSpec("issuer-a", map[string]impl.AssuranceLevel{"acrA": impl.LevelLow}))
	if err := m.PutMapping("issuer-a", "acrB", impl.LevelMedium); err != nil {
		t.Fatalf("PutMapping(acrB) failed: %v", err)
	}
	mustAcceptACR(t, m, impl.AuthRequest{RequestID: "r1", Issuer: "issuer-a", Subject: "u1", RequestedACR: "acrB"})
	mustEvaluateACR(t, m, "r1", impl.Assertion{Issuer: "issuer-a", Subject: "u1", ACR: "acrB", AuthTime: acrBase, Methods: []string{impl.MethodOTP}})

	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAcrAssuranceMapper(impl.MapperConfig{})
	restored.SetNow(acrBase.Add(time.Hour))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	info, ok := restored.Mappings("issuer-a")
	if !ok || info.Version != 2 || info.Mappings["acrB"] != impl.LevelMedium {
		t.Fatalf("restored mappings = %+v, %v, want version 2 with acrB medium", info, ok)
	}
	again := mustEvaluateACR(t, restored, "r1", impl.Assertion{Issuer: "issuer-a", Subject: "u1", ACR: "acrB", AuthTime: acrBase, Methods: []string{impl.MethodOTP}})
	if again.State != impl.AssuranceSatisfied || again.Version != 2 {
		t.Fatalf("restored decision = %+v, want satisfied at version 2", again)
	}
	stats, err := restored.Stats("issuer-a")
	if err != nil || stats.Requests != 1 || stats.Satisfied != 1 || stats.Evaluated != 1 {
		t.Fatalf("restored Stats = %+v, %v, want one satisfied request", stats, err)
	}
	if _, err := restored.Stats("issuer-x"); !errors.Is(err, impl.ErrUnknownIssuer) {
		t.Fatalf("Stats(unknown) error = %v, want ErrUnknownIssuer", err)
	}

	if err := restored.Restore([]byte("null")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	stats, _ = restored.Stats("issuer-a")
	if stats.Requests != 1 || stats.Satisfied != 1 {
		t.Fatalf("Stats after corrupt restore = %+v, want unchanged", stats)
	}
}
