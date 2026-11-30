package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth2-01"
)

var releaseBase = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)

func newPlanner(cfg impl.PlannerConfig) *impl.ClaimReleasePlanner {
	p := impl.NewClaimReleasePlanner(cfg)
	p.SetNow(releaseBase)
	return p
}

func simplePolicy(client string, version int) impl.ClientPolicySpec {
	return impl.ClientPolicySpec{
		ClientID: client,
		Version:  version,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
		},
		Scopes: map[string][]string{
			"openid": {"sub"},
		},
	}
}

func fullPolicy(client string, version int) impl.ClientPolicySpec {
	return impl.ClientPolicySpec{
		ClientID: client,
		Version:  version,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
			{Name: "email", Target: impl.ClaimTargetUserInfo, Essential: true, NeedsConsent: true},
			{Name: "phone", Target: impl.ClaimTargetIDToken, NeedsConsent: true},
		},
		Scopes: map[string][]string{
			"openid": {"sub", "email"},
			"phone":  {"phone"},
		},
	}
}

func mustRegisterPlanner(t *testing.T, p *impl.ClaimReleasePlanner, spec impl.ClientPolicySpec) {
	t.Helper()
	if err := p.RegisterClientPolicy(spec); err != nil {
		t.Fatalf("RegisterClientPolicy(%s v%d) failed: %v", spec.ClientID, spec.Version, err)
	}
}

func mustAcceptPlanner(t *testing.T, p *impl.ClaimReleasePlanner, req impl.ClaimRequest) impl.RequestTicket {
	t.Helper()
	ticket, err := p.AcceptRequest(req)
	if err != nil {
		t.Fatalf("AcceptRequest(%s) failed: %v", req.RequestID, err)
	}
	return ticket
}

func mustConsentPlanner(t *testing.T, p *impl.ClaimReleasePlanner, rec impl.ConsentRecord) {
	t.Helper()
	if err := p.RecordConsent(rec); err != nil {
		t.Fatalf("RecordConsent(%s) failed: %v", rec.ConsentID, err)
	}
}

func TestRegisterClientPolicyValidation(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})

	blankClient := impl.ClientPolicySpec{ClientID: " ", Version: 1, Policies: []impl.ClaimSpec{{Name: "sub", Target: impl.ClaimTargetIDToken}}}
	if err := p.RegisterClientPolicy(blankClient); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("blank client error = %v, want ErrInvalidPolicy", err)
	}
	noClaims := impl.ClientPolicySpec{ClientID: "c1", Version: 1}
	if err := p.RegisterClientPolicy(noClaims); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("empty claim table error = %v, want ErrInvalidPolicy", err)
	}
	blankClaim := impl.ClientPolicySpec{ClientID: "c1", Version: 1, Policies: []impl.ClaimSpec{{Name: " ", Target: impl.ClaimTargetIDToken}}}
	if err := p.RegisterClientPolicy(blankClaim); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("blank claim name error = %v, want ErrInvalidPolicy", err)
	}
	badTarget := impl.ClientPolicySpec{ClientID: "c1", Version: 1, Policies: []impl.ClaimSpec{{Name: "sub", Target: "cookie"}}}
	if err := p.RegisterClientPolicy(badTarget); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("unknown target error = %v, want ErrInvalidPolicy", err)
	}
	unknownScope := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  1,
		Policies: []impl.ClaimSpec{{Name: "sub", Target: impl.ClaimTargetIDToken}},
		Scopes:   map[string][]string{"openid": {"email"}},
	}
	if err := p.RegisterClientPolicy(unknownScope); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("scope with unregistered claim error = %v, want ErrInvalidPolicy", err)
	}
	zeroVersion := fullPolicy("c1", 0)
	if err := p.RegisterClientPolicy(zeroVersion); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("zero version error = %v, want ErrInvalidPolicy", err)
	}

	mustRegisterPlanner(t, p, fullPolicy("c1", 1))
	got, ok := p.ClientPolicy("c1")
	if !ok {
		t.Fatalf("ClientPolicy(c1) not found after registration")
	}
	if got.Version != 1 || got.ClientID != "c1" || len(got.Policies) != 3 {
		t.Fatalf("ClientPolicy(c1) = %+v, want version 1 with 3 claims", got)
	}
}

func TestRegisterClientPolicyVersioning(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustRegisterPlanner(t, p, fullPolicy("c1", 2))

	if err := p.RegisterClientPolicy(fullPolicy("c1", 2)); !errors.Is(err, impl.ErrStalePolicy) {
		t.Fatalf("equal version error = %v, want ErrStalePolicy", err)
	}
	if err := p.RegisterClientPolicy(fullPolicy("c1", 1)); !errors.Is(err, impl.ErrStalePolicy) {
		t.Fatalf("older version error = %v, want ErrStalePolicy", err)
	}

	v3 := fullPolicy("c1", 3)
	v3.Policies = append(v3.Policies, impl.ClaimSpec{Name: "name", Target: impl.ClaimTargetUserInfo})
	v3.Scopes["profile"] = []string{"name"}
	mustRegisterPlanner(t, p, v3)

	got, ok := p.ClientPolicy("c1")
	if !ok {
		t.Fatalf("ClientPolicy(c1) not found")
	}
	if got.Version != 3 || len(got.Policies) != 4 {
		t.Fatalf("ClientPolicy(c1) = version %d with %d claims, want version 3 with 4 claims", got.Version, len(got.Policies))
	}
}

func TestClientLimitKeepsInUsePolicy(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{MaxClients: 2})
	mustRegisterPlanner(t, p, simplePolicy("a", 1))
	mustRegisterPlanner(t, p, simplePolicy("b", 1))

	ticket := mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "a", Subject: "u1", Scopes: []string{"openid"}})
	if ticket.PolicyVersion != 1 {
		t.Fatalf("ticket policy version = %d, want 1", ticket.PolicyVersion)
	}

	if err := p.RegisterClientPolicy(simplePolicy("c", 1)); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("third client error = %v, want ErrClientLimit", err)
	}
	if err := p.RegisterClientPolicy(simplePolicy("a", 2)); err != nil {
		t.Fatalf("replace existing client at limit failed: %v", err)
	}

	plan, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed after client limit rejection: %v", err)
	}
	if plan.PolicyVersion != 1 || plan.Denied || len(plan.IDToken) != 1 {
		t.Fatalf("Plan(r1) = version %d denied=%v claims=%d, want pinned version 1 with one granted claim", plan.PolicyVersion, plan.Denied, len(plan.IDToken))
	}
	if _, ok := p.ClientPolicy("b"); !ok {
		t.Fatalf("existing client b was evicted by client limit")
	}
}

func TestAcceptRequestValidation(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustRegisterPlanner(t, p, simplePolicy("c1", 1))

	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: "r0", ClientID: "c2", Subject: "u1", Scopes: []string{"openid"}}); !errors.Is(err, impl.ErrUnknownClient) {
		t.Fatalf("unknown client error = %v, want ErrUnknownClient", err)
	}
	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: " ", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank request id error = %v, want ErrInvalidRequest", err)
	}
	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: "r0", ClientID: "c1", Subject: " ", Scopes: []string{"openid"}}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank subject error = %v, want ErrInvalidRequest", err)
	}
	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: "r0", ClientID: "c1", Subject: "u1", Scopes: []string{"admin"}}); !errors.Is(err, impl.ErrUnknownScope) {
		t.Fatalf("unknown scope error = %v, want ErrUnknownScope", err)
	}
	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: "r0", ClientID: "c1", Subject: "u1", Claims: []string{"email"}}); !errors.Is(err, impl.ErrUnknownClaim) {
		t.Fatalf("unknown claim parameter error = %v, want ErrUnknownClaim", err)
	}
	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: "r0", ClientID: "c1", Subject: "u1"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty request error = %v, want ErrInvalidRequest", err)
	}

	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})
	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}}); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("duplicate request id error = %v, want ErrDuplicateRequest", err)
	}
}

func TestAcceptRequestClaimLimit(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{MaxClaimsPerRequest: 3})
	policy := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  1,
		Policies: []impl.ClaimSpec{
			{Name: "c1", Target: impl.ClaimTargetIDToken},
			{Name: "c2", Target: impl.ClaimTargetIDToken},
			{Name: "c3", Target: impl.ClaimTargetIDToken},
			{Name: "c4", Target: impl.ClaimTargetIDToken},
			{Name: "c5", Target: impl.ClaimTargetIDToken},
		},
		Scopes: map[string][]string{"all": {"c1", "c2", "c3", "c4", "c5"}},
	}
	mustRegisterPlanner(t, p, policy)

	if _, err := p.AcceptRequest(impl.ClaimRequest{RequestID: "r0", ClientID: "c1", Subject: "u1", Scopes: []string{"all"}}); !errors.Is(err, impl.ErrClaimLimit) {
		t.Fatalf("over claim limit error = %v, want ErrClaimLimit", err)
	}
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Claims: []string{"c1", "c2"}})
	plan, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if plan.Denied || len(plan.IDToken) != 2 {
		t.Fatalf("Plan(r1) denied=%v claims=%d, want two granted claims", plan.Denied, len(plan.IDToken))
	}
}

func TestPlanDeniesOnEssentialConsentGap(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	policy := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  1,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
			{Name: "email", Target: impl.ClaimTargetUserInfo, Essential: true, NeedsConsent: true},
		},
		Scopes: map[string][]string{"openid": {"sub", "email"}},
	}
	mustRegisterPlanner(t, p, policy)
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})

	plan, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if !plan.Denied || plan.Reason != impl.ReasonEssentialConsent {
		t.Fatalf("Plan(r1) denied=%v reason=%q, want denial with %q", plan.Denied, plan.Reason, impl.ReasonEssentialConsent)
	}
	if _, err := p.Release("r1"); !errors.Is(err, impl.ErrReleaseDenied) {
		t.Fatalf("Release(r1) error = %v, want ErrReleaseDenied", err)
	}
	state, ok := p.RequestState("r1")
	if !ok || state != impl.RequestDenied {
		t.Fatalf("RequestState(r1) = %q, %v, want denied", state, ok)
	}
}

func TestPlanOmitsOptionalWithoutConsent(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	policy := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  1,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
			{Name: "phone", Target: impl.ClaimTargetIDToken, NeedsConsent: true},
		},
		Scopes: map[string][]string{
			"openid": {"sub"},
			"phone":  {"phone"},
		},
	}
	mustRegisterPlanner(t, p, policy)
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid", "phone"}})

	plan, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if plan.Denied {
		t.Fatalf("Plan(r1) denied with reason %q, want optional omission only", plan.Reason)
	}
	if len(plan.Omitted) != 1 || plan.Omitted[0] != "phone" {
		t.Fatalf("Plan(r1) omitted = %v, want [phone]", plan.Omitted)
	}
	if len(plan.IDToken) != 1 || plan.IDToken[0].Name != "sub" || !plan.IDToken[0].Granted {
		t.Fatalf("Plan(r1) id token claims = %+v, want granted sub only", plan.IDToken)
	}
	if len(plan.UserInfo) != 0 {
		t.Fatalf("Plan(r1) userinfo claims = %+v, want none", plan.UserInfo)
	}
}

func TestRecordConsentValidation(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustRegisterPlanner(t, p, fullPolicy("c1", 1))

	blankID := impl.ConsentRecord{ConsentID: " ", ClientID: "c1", Subject: "u1", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)}
	if err := p.RecordConsent(blankID); !errors.Is(err, impl.ErrInvalidConsent) {
		t.Fatalf("blank consent id error = %v, want ErrInvalidConsent", err)
	}
	unknownClient := impl.ConsentRecord{ConsentID: "k0", ClientID: "c2", Subject: "u1", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)}
	if err := p.RecordConsent(unknownClient); !errors.Is(err, impl.ErrUnknownClient) {
		t.Fatalf("unknown client consent error = %v, want ErrUnknownClient", err)
	}
	unknownClaim := impl.ConsentRecord{ConsentID: "k0", ClientID: "c1", Subject: "u1", Claims: []string{"address"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)}
	if err := p.RecordConsent(unknownClaim); !errors.Is(err, impl.ErrUnknownClaim) {
		t.Fatalf("unknown claim consent error = %v, want ErrUnknownClaim", err)
	}
	emptyClaims := impl.ConsentRecord{ConsentID: "k0", ClientID: "c1", Subject: "u1", GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)}
	if err := p.RecordConsent(emptyClaims); !errors.Is(err, impl.ErrInvalidConsent) {
		t.Fatalf("empty consent claims error = %v, want ErrInvalidConsent", err)
	}
	backwards := impl.ConsentRecord{ConsentID: "k0", ClientID: "c1", Subject: "u1", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase}
	if err := p.RecordConsent(backwards); !errors.Is(err, impl.ErrInvalidConsent) {
		t.Fatalf("consent with non-positive window error = %v, want ErrInvalidConsent", err)
	}

	good := impl.ConsentRecord{ConsentID: "k1", ClientID: "c1", Subject: "u1", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)}
	mustConsentPlanner(t, p, good)
	if err := p.RecordConsent(good); !errors.Is(err, impl.ErrDuplicateConsent) {
		t.Fatalf("duplicate consent id error = %v, want ErrDuplicateConsent", err)
	}

	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})
	plan, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if plan.Denied || len(plan.UserInfo) != 1 || plan.UserInfo[0].Name != "email" || !plan.UserInfo[0].Granted {
		t.Fatalf("Plan(r1) = denied %v userinfo %+v, want granted email", plan.Denied, plan.UserInfo)
	}
}

func TestConsentExpiryAtPlanTime(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustRegisterPlanner(t, p, fullPolicy("c1", 1))

	mustConsentPlanner(t, p, impl.ConsentRecord{ConsentID: "k1", ClientID: "c1", Subject: "u1", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)})
	mustConsentPlanner(t, p, impl.ConsentRecord{ConsentID: "k2", ClientID: "c1", Subject: "u2", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(3 * time.Hour)})

	p.SetNow(releaseBase.Add(2 * time.Hour))
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r2", ClientID: "c1", Subject: "u2", Scopes: []string{"openid"}})

	expired, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if !expired.Denied || expired.Reason != impl.ReasonEssentialConsent {
		t.Fatalf("expired consent plan denied=%v reason=%q, want essential consent denial", expired.Denied, expired.Reason)
	}
	valid, err := p.Plan("r2")
	if err != nil {
		t.Fatalf("Plan(r2) failed: %v", err)
	}
	if valid.Denied || len(valid.UserInfo) != 1 || !valid.UserInfo[0].Granted {
		t.Fatalf("valid consent plan = denied %v userinfo %+v, want granted email", valid.Denied, valid.UserInfo)
	}
}

func TestExplainReportsBasisAndTarget(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	policy := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  1,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
			{Name: "email", Target: impl.ClaimTargetUserInfo, NeedsConsent: true},
			{Name: "phone", Target: impl.ClaimTargetIDToken, NeedsConsent: true},
		},
		Scopes: map[string][]string{"openid": {"email"}},
	}
	mustRegisterPlanner(t, p, policy)
	mustConsentPlanner(t, p, impl.ConsentRecord{ConsentID: "k1", ClientID: "c1", Subject: "u1", Claims: []string{"email", "phone"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)})
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}, Claims: []string{"phone"}})

	email, err := p.Explain("r1", "email")
	if err != nil {
		t.Fatalf("Explain(email) failed: %v", err)
	}
	if email.Basis != impl.ClaimBasisScope || email.Target != impl.ClaimTargetUserInfo || !email.Granted {
		t.Fatalf("Explain(email) = %+v, want granted scope-based userinfo claim", email)
	}
	phone, err := p.Explain("r1", "phone")
	if err != nil {
		t.Fatalf("Explain(phone) failed: %v", err)
	}
	if phone.Basis != impl.ClaimBasisRequest || phone.Target != impl.ClaimTargetIDToken || !phone.Granted {
		t.Fatalf("Explain(phone) = %+v, want granted request-based id token claim", phone)
	}
	if _, err := p.Explain("r1", "sub"); !errors.Is(err, impl.ErrClaimNotRequested) {
		t.Fatalf("Explain(unrequested) error = %v, want ErrClaimNotRequested", err)
	}

	plan, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if len(plan.IDToken) != 1 || len(plan.UserInfo) != 1 {
		t.Fatalf("Plan(r1) split = %d id token and %d userinfo claims, want 1 and 1", len(plan.IDToken), len(plan.UserInfo))
	}
}

func TestReleaseSplitsTargetsAndReplays(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	policy := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  1,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
			{Name: "email", Target: impl.ClaimTargetUserInfo},
			{Name: "phone", Target: impl.ClaimTargetIDToken},
		},
		Scopes: map[string][]string{"all": {"sub", "email", "phone"}},
	}
	mustRegisterPlanner(t, p, policy)
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"all"}})

	plan, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if len(plan.IDToken) != 2 || len(plan.UserInfo) != 1 {
		t.Fatalf("Plan(r1) split = %d id token and %d userinfo claims, want 2 and 1", len(plan.IDToken), len(plan.UserInfo))
	}

	first, err := p.Release("r1")
	if err != nil {
		t.Fatalf("Release(r1) failed: %v", err)
	}
	if first.Released != 3 || first.Replayed {
		t.Fatalf("Release(r1) = %+v, want 3 claims released once", first)
	}
	second, err := p.Release("r1")
	if err != nil {
		t.Fatalf("replayed Release(r1) failed: %v", err)
	}
	if second.Released != 3 || !second.Replayed {
		t.Fatalf("replayed Release(r1) = %+v, want 3 claims marked replayed", second)
	}
	state, ok := p.RequestState("r1")
	if !ok || state != impl.RequestReleased {
		t.Fatalf("RequestState(r1) = %q, %v, want released", state, ok)
	}
}

func TestPlanFrozenAfterFirstBuild(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	policy := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  1,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
			{Name: "email", Target: impl.ClaimTargetUserInfo, Essential: true, NeedsConsent: true},
		},
		Scopes: map[string][]string{"openid": {"sub", "email"}},
	}
	mustRegisterPlanner(t, p, policy)
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})

	first, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("Plan(r1) failed: %v", err)
	}
	if !first.Denied {
		t.Fatalf("Plan(r1) denied = false, want denial before consent")
	}

	mustConsentPlanner(t, p, impl.ConsentRecord{ConsentID: "k1", ClientID: "c1", Subject: "u1", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)})
	again, err := p.Plan("r1")
	if err != nil {
		t.Fatalf("second Plan(r1) failed: %v", err)
	}
	if !again.Denied || again.PolicyVersion != 1 {
		t.Fatalf("second Plan(r1) denied=%v version=%d, want frozen denial at version 1", again.Denied, again.PolicyVersion)
	}

	v2 := impl.ClientPolicySpec{
		ClientID: "c1",
		Version:  2,
		Policies: []impl.ClaimSpec{
			{Name: "sub", Target: impl.ClaimTargetIDToken},
			{Name: "email", Target: impl.ClaimTargetIDToken, Essential: true, NeedsConsent: true},
		},
		Scopes: map[string][]string{"openid": {"sub", "email"}},
	}
	mustRegisterPlanner(t, p, v2)
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r2", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})
	fresh, err := p.Plan("r2")
	if err != nil {
		t.Fatalf("Plan(r2) failed: %v", err)
	}
	if fresh.PolicyVersion != 2 || fresh.Denied || len(fresh.IDToken) != 2 {
		t.Fatalf("Plan(r2) version=%d denied=%v claims=%d, want version 2 with two granted id token claims", fresh.PolicyVersion, fresh.Denied, len(fresh.IDToken))
	}
}

func TestPurgeClientIsolatesOtherClients(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustRegisterPlanner(t, p, simplePolicy("a", 1))
	mustRegisterPlanner(t, p, simplePolicy("b", 1))
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "a", Subject: "u1", Scopes: []string{"openid"}})
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r2", ClientID: "a", Subject: "u2", Scopes: []string{"openid"}})
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r3", ClientID: "b", Subject: "u1", Scopes: []string{"openid"}})

	if removed := p.PurgeClient("a"); removed != 2 {
		t.Fatalf("PurgeClient(a) = %d, want 2 removed requests", removed)
	}
	if _, ok := p.ClientPolicy("a"); ok {
		t.Fatalf("ClientPolicy(a) still present after purge")
	}
	if _, err := p.Plan("r1"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("Plan(r1) after purge error = %v, want ErrRequestNotFound", err)
	}
	plan, err := p.Plan("r3")
	if err != nil {
		t.Fatalf("Plan(r3) failed after purging another client: %v", err)
	}
	if plan.ClientID != "b" || plan.Denied || len(plan.IDToken) != 1 {
		t.Fatalf("Plan(r3) = %+v, want untouched client b plan", plan)
	}
	if removed := p.PurgeClient("a"); removed != 0 {
		t.Fatalf("PurgeClient(a) second = %d, want 0", removed)
	}
}

func TestSnapshotRestoresPinnedPolicyAndConsents(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustRegisterPlanner(t, p, fullPolicy("c1", 2))
	mustConsentPlanner(t, p, impl.ConsentRecord{ConsentID: "k1", ClientID: "c1", Subject: "u1", Claims: []string{"email"}, GrantedAt: releaseBase, ExpiresAt: releaseBase.Add(time.Hour)})
	mustAcceptPlanner(t, p, impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})
	if _, err := p.Release("r1"); err != nil {
		t.Fatalf("Release(r1) failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewClaimReleasePlanner(impl.PlannerConfig{})
	restored.SetNow(releaseBase.Add(30 * time.Minute))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	policy, ok := restored.ClientPolicy("c1")
	if !ok || policy.Version != 2 {
		t.Fatalf("restored ClientPolicy(c1) = %+v, %v, want version 2", policy, ok)
	}
	plan, err := restored.Plan("r1")
	if err != nil {
		t.Fatalf("restored Plan(r1) failed: %v", err)
	}
	if plan.PolicyVersion != 2 || plan.Denied || len(plan.IDToken) != 1 || len(plan.UserInfo) != 1 {
		t.Fatalf("restored Plan(r1) = %+v, want pinned version 2 with one claim per endpoint", plan)
	}
	replay, err := restored.Release("r1")
	if err != nil {
		t.Fatalf("restored Release(r1) failed: %v", err)
	}
	if replay.Released != 2 || !replay.Replayed {
		t.Fatalf("restored Release(r1) = %+v, want replayed release of 2 claims", replay)
	}

	if err := restored.Restore([]byte("{not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	if state, ok := restored.RequestState("r1"); !ok || state != impl.RequestReleased {
		t.Fatalf("state after corrupt restore = %q, %v, want released intact", state, ok)
	}
}

func TestConcurrentAcceptAndRelease(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	mustRegisterPlanner(t, p, simplePolicy("c1", 1))

	const workers = 8
	acceptErrs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, acceptErrs[idx] = p.AcceptRequest(impl.ClaimRequest{RequestID: "r1", ClientID: "c1", Subject: "u1", Scopes: []string{"openid"}})
		}(i)
	}
	wg.Wait()

	accepted := 0
	for _, err := range acceptErrs {
		if err == nil {
			accepted++
			continue
		}
		if !errors.Is(err, impl.ErrDuplicateRequest) {
			t.Fatalf("concurrent accept error = %v, want nil or ErrDuplicateRequest", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("concurrent accept successes = %d, want exactly 1", accepted)
	}

	results := make([]impl.ReleaseResult, workers)
	releaseErrs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], releaseErrs[idx] = p.Release("r1")
		}(i)
	}
	wg.Wait()

	real := 0
	for i, err := range releaseErrs {
		if err != nil {
			t.Fatalf("concurrent release error = %v", err)
		}
		if results[i].Released != 1 {
			t.Fatalf("concurrent release count = %d, want 1", results[i].Released)
		}
		if !results[i].Replayed {
			real++
		}
	}
	if real != 1 {
		t.Fatalf("concurrent non-replayed releases = %d, want exactly 1", real)
	}
	if state, ok := p.RequestState("r1"); !ok || state != impl.RequestReleased {
		t.Fatalf("RequestState(r1) = %q, %v, want released", state, ok)
	}
}
