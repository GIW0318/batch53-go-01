package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth2-05"
)

var mfaBase = time.Date(2026, 7, 7, 7, 0, 0, 0, time.UTC)

func newMfa(cfg impl.PolicyConfig) *impl.MfaEnforcementPolicy {
	m := impl.NewMfaEnforcementPolicy(cfg)
	m.SetNow(mfaBase)
	return m
}

func requiredPolicy(grace time.Duration) impl.TenantPolicy {
	return impl.TenantPolicy{Required: true, GracePeriod: grace}
}

func mustSetPolicy(t *testing.T, m *impl.MfaEnforcementPolicy, tenant string, spec impl.TenantPolicy) {
	t.Helper()
	if err := m.SetTenantPolicy(tenant, spec); err != nil {
		t.Fatalf("SetTenantPolicy(%s) failed: %v", tenant, err)
	}
}

func loginAttempt(loginID, tenant, user, role string) impl.LoginAttempt {
	return impl.LoginAttempt{LoginID: loginID, TenantID: tenant, UserID: user, Role: role}
}

func mustEvaluateMfa(t *testing.T, m *impl.MfaEnforcementPolicy, attempt impl.LoginAttempt) impl.MfaDecision {
	t.Helper()
	decision, err := m.EvaluateLogin(attempt)
	if err != nil {
		t.Fatalf("EvaluateLogin(%s) failed: %v", attempt.LoginID, err)
	}
	return decision
}

func TestSetTenantPolicyValidation(t *testing.T) {
	m := newMfa(impl.PolicyConfig{DefaultGracePeriod: 10 * time.Minute})

	if err := m.SetTenantPolicy(" ", requiredPolicy(time.Minute)); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidPolicy", err)
	}
	blankRole := impl.TenantPolicy{Required: true, RequiredRoles: []string{" "}}
	if err := m.SetTenantPolicy("t1", blankRole); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("blank role error = %v, want ErrInvalidPolicy", err)
	}
	duplicateRole := impl.TenantPolicy{Required: true, RequiredRoles: []string{"admin", "admin"}}
	if err := m.SetTenantPolicy("t1", duplicateRole); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("duplicate role error = %v, want ErrInvalidPolicy", err)
	}
	negativeGrace := impl.TenantPolicy{Required: true, GracePeriod: -time.Minute}
	if err := m.SetTenantPolicy("t1", negativeGrace); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative grace error = %v, want ErrInvalidPolicy", err)
	}

	mustSetPolicy(t, m, "t1", requiredPolicy(0))
	history := m.PolicyHistory("t1")
	if len(history) != 1 {
		t.Fatalf("PolicyHistory(t1) length = %d, want 1", len(history))
	}
	if history[0].Version != 1 || !history[0].Required || history[0].GracePeriod != 10*time.Minute {
		t.Fatalf("first policy version = %+v, want required with default grace at version 1", history[0])
	}
}

func TestPolicyVersionRetention(t *testing.T) {
	m := newMfa(impl.PolicyConfig{MaxPolicyVersions: 2})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))
	mustSetPolicy(t, m, "t1", requiredPolicy(20*time.Minute))
	mustSetPolicy(t, m, "t1", requiredPolicy(30*time.Minute))

	history := m.PolicyHistory("t1")
	if len(history) != 2 {
		t.Fatalf("PolicyHistory(t1) length = %d, want 2 retained versions", len(history))
	}
	if history[0].Version != 2 || history[1].Version != 3 {
		t.Fatalf("retained versions = [%d %d], want [2 3]", history[0].Version, history[1].Version)
	}
	if history[1].GracePeriod != 30*time.Minute {
		t.Fatalf("latest grace = %v, want 30m", history[1].GracePeriod)
	}
}

func TestEnrollAndRemoveFactor(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})

	if err := m.EnrollFactor(" ", "f1"); !errors.Is(err, impl.ErrInvalidFactor) {
		t.Fatalf("blank user factor error = %v, want ErrInvalidFactor", err)
	}
	if err := m.EnrollFactor("u1", " "); !errors.Is(err, impl.ErrInvalidFactor) {
		t.Fatalf("blank factor id error = %v, want ErrInvalidFactor", err)
	}
	if err := m.EnrollFactor("u1", "f1"); err != nil {
		t.Fatalf("EnrollFactor(u1,f1) failed: %v", err)
	}
	if err := m.EnrollFactor("u1", "f1"); err != nil {
		t.Fatalf("duplicate EnrollFactor(u1,f1) failed: %v", err)
	}
	if factors := m.Factors("u1"); len(factors) != 1 || factors[0] != "f1" {
		t.Fatalf("Factors(u1) = %v, want [f1]", factors)
	}
	if err := m.EnrollFactor("u1", "f2"); err != nil {
		t.Fatalf("EnrollFactor(u1,f2) failed: %v", err)
	}
	if factors := m.Factors("u1"); len(factors) != 2 || factors[0] != "f1" || factors[1] != "f2" {
		t.Fatalf("Factors(u1) = %v, want [f1 f2]", factors)
	}
	if err := m.RemoveFactor("u1", "f1"); err != nil {
		t.Fatalf("RemoveFactor(u1,f1) failed: %v", err)
	}
	if err := m.RemoveFactor("u1", "f1"); !errors.Is(err, impl.ErrFactorNotFound) {
		t.Fatalf("second RemoveFactor error = %v, want ErrFactorNotFound", err)
	}
	if factors := m.Factors("u1"); len(factors) != 1 || factors[0] != "f2" {
		t.Fatalf("Factors(u1) after removal = %v, want [f2]", factors)
	}
}

func TestEvaluateOptionalPolicyAndValidation(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})

	if _, err := m.EvaluateLogin(loginAttempt("l0", "tenant-x", "u1", "admin")); !errors.Is(err, impl.ErrUnknownTenant) {
		t.Fatalf("unknown tenant login error = %v, want ErrUnknownTenant", err)
	}
	mustSetPolicy(t, m, "t1", impl.TenantPolicy{Required: false})

	if _, err := m.EvaluateLogin(loginAttempt(" ", "t1", "u1", "admin")); !errors.Is(err, impl.ErrInvalidLogin) {
		t.Fatalf("blank login id error = %v, want ErrInvalidLogin", err)
	}
	if _, err := m.EvaluateLogin(loginAttempt("l1", "t1", " ", "admin")); !errors.Is(err, impl.ErrInvalidLogin) {
		t.Fatalf("blank user error = %v, want ErrInvalidLogin", err)
	}
	if _, err := m.EvaluateLogin(loginAttempt("l1", "t1", "u1", " ")); !errors.Is(err, impl.ErrInvalidLogin) {
		t.Fatalf("blank role error = %v, want ErrInvalidLogin", err)
	}

	decision := mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "admin"))
	if decision.State != impl.MfaNotRequired || decision.Reason != impl.MfaReasonOptional || decision.PolicyVersion != 1 {
		t.Fatalf("optional decision = %+v, want not required at version 1", decision)
	}
	if !decision.GraceUntil.IsZero() {
		t.Fatalf("optional decision grace until = %v, want zero", decision.GraceUntil)
	}
	if stats := m.Stats("t1"); stats != (impl.TenantStats{}) {
		t.Fatalf("Stats(t1) = %+v, want empty", stats)
	}
	status, ok := m.Status("u1", "t1")
	if !ok || status.State != impl.MfaNotRequired || status.Factors != 0 {
		t.Fatalf("Status(u1,t1) = %+v, %v, want not required without factors", status, ok)
	}
	if _, ok := m.Status("u9", "t1"); ok {
		t.Fatalf("Status(u9,t1) ok = true, want false before evaluation")
	}
}

func TestEvaluateRoleOutsideRequirement(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", impl.TenantPolicy{Required: true, RequiredRoles: []string{"admin"}, GracePeriod: 10 * time.Minute})

	viewer := mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "viewer"))
	if viewer.State != impl.MfaNotRequired || viewer.Reason != impl.MfaReasonRole {
		t.Fatalf("viewer decision = %+v, want not required for role", viewer)
	}
	if !viewer.GraceUntil.IsZero() {
		t.Fatalf("viewer grace until = %v, want zero", viewer.GraceUntil)
	}
	admin := mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u1", "admin"))
	if admin.State != impl.MfaGrace || !admin.GraceUntil.Equal(mfaBase.Add(10*time.Minute)) {
		t.Fatalf("admin decision = %+v, want grace until base+10m", admin)
	}
}

func TestFirstLoginStartsGrace(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))

	decision := mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))
	if decision.State != impl.MfaGrace || decision.Reason != impl.MfaReasonGrace {
		t.Fatalf("first login = %+v, want grace", decision)
	}
	if !decision.GraceUntil.Equal(mfaBase.Add(10*time.Minute)) || decision.PolicyVersion != 1 {
		t.Fatalf("first login = %+v, want deadline base+10m at version 1", decision)
	}
}

func TestRepeatedLoginDoesNotExtendGrace(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))
	first := mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))

	m.SetNow(mfaBase.Add(5 * time.Minute))
	second := mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u1", "staff"))
	if second.State != impl.MfaGrace {
		t.Fatalf("second login state = %q, want grace", second.State)
	}
	if !second.GraceUntil.Equal(first.GraceUntil) {
		t.Fatalf("second login grace until = %v, want unchanged %v", second.GraceUntil, first.GraceUntil)
	}
	if !second.GraceUntil.Equal(mfaBase.Add(10 * time.Minute)) {
		t.Fatalf("second login grace until = %v, want base+10m", second.GraceUntil)
	}
}

func TestGraceExpiryForcesEnrollment(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))
	mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))

	m.SetNow(mfaBase.Add(10*time.Minute + time.Second))
	decision := mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u1", "staff"))
	if decision.State != impl.MfaEnroll || decision.Reason != impl.MfaReasonGraceExpired {
		t.Fatalf("expired grace decision = %+v, want enrollment required", decision)
	}
}

func TestEnrollSatisfies(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))
	mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))

	m.SetNow(mfaBase.Add(11 * time.Minute))
	if err := m.EnrollFactor("u1", "yubikey"); err != nil {
		t.Fatalf("EnrollFactor failed: %v", err)
	}
	decision := mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u1", "staff"))
	if decision.State != impl.MfaSatisfied || decision.Reason != impl.MfaReasonEnrolled {
		t.Fatalf("enrolled decision = %+v, want satisfied", decision)
	}
	stats := m.Stats("t1")
	if stats.Satisfied != 1 || stats.Graced != 0 {
		t.Fatalf("Stats(t1) = %+v, want one satisfied user", stats)
	}
}

func TestFactorRemovalReentersEnrollment(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))
	mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))

	m.SetNow(mfaBase.Add(11 * time.Minute))
	if err := m.EnrollFactor("u1", "totp"); err != nil {
		t.Fatalf("EnrollFactor failed: %v", err)
	}
	if decision := mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u1", "staff")); decision.State != impl.MfaSatisfied {
		t.Fatalf("decision after enroll = %+v, want satisfied", decision)
	}
	if err := m.RemoveFactor("u1", "totp"); err != nil {
		t.Fatalf("RemoveFactor failed: %v", err)
	}
	decision := mustEvaluateMfa(t, m, loginAttempt("l3", "t1", "u1", "staff"))
	if decision.State != impl.MfaEnroll {
		t.Fatalf("decision after factor removal = %+v, want enrollment required", decision)
	}
}

func TestExemptionBypassesAndExpires(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))

	exemption, err := m.GrantExemption("u1", "t1", "incident", time.Hour)
	if err != nil {
		t.Fatalf("GrantExemption failed: %v", err)
	}
	if !exemption.ExpiresAt.Equal(mfaBase.Add(time.Hour)) {
		t.Fatalf("exemption expires at = %v, want base+1h", exemption.ExpiresAt)
	}
	decision := mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))
	if decision.State != impl.MfaExempt || decision.Reason != impl.MfaReasonExempt || !decision.ExemptUntil.Equal(mfaBase.Add(time.Hour)) {
		t.Fatalf("exempt decision = %+v, want exemption until base+1h", decision)
	}

	m.SetNow(mfaBase.Add(2 * time.Hour))
	after := mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u1", "staff"))
	if after.State != impl.MfaGrace {
		t.Fatalf("decision after exemption expiry = %+v, want grace", after)
	}
	if !after.GraceUntil.Equal(mfaBase.Add(2*time.Hour + 10*time.Minute)) {
		t.Fatalf("grace after exemption expiry = %v, want two hours plus grace", after.GraceUntil)
	}
}

func TestExemptionLimitsAndRevoke(t *testing.T) {
	m := newMfa(impl.PolicyConfig{MaxExemptionsPerTenant: 1})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))

	if _, err := m.GrantExemption("u1", "t1", " ", time.Hour); !errors.Is(err, impl.ErrInvalidExemption) {
		t.Fatalf("blank reason error = %v, want ErrInvalidExemption", err)
	}
	if _, err := m.GrantExemption("u1", "t1", "incident", 0); !errors.Is(err, impl.ErrInvalidExemption) {
		t.Fatalf("zero ttl error = %v, want ErrInvalidExemption", err)
	}
	if _, err := m.GrantExemption("u1", "tenant-x", "incident", time.Hour); !errors.Is(err, impl.ErrUnknownTenant) {
		t.Fatalf("unknown tenant exemption error = %v, want ErrUnknownTenant", err)
	}
	if _, err := m.GrantExemption("u1", "t1", "incident", time.Hour); err != nil {
		t.Fatalf("first exemption failed: %v", err)
	}
	if _, err := m.GrantExemption("u2", "t1", "incident", time.Hour); !errors.Is(err, impl.ErrExemptionLimit) {
		t.Fatalf("second exemption error = %v, want ErrExemptionLimit", err)
	}
	if err := m.RevokeExemption("u2", "t1"); !errors.Is(err, impl.ErrNoExemption) {
		t.Fatalf("revoke missing exemption error = %v, want ErrNoExemption", err)
	}
	if err := m.RevokeExemption("u1", "t1"); err != nil {
		t.Fatalf("RevokeExemption(u1) failed: %v", err)
	}
	if _, err := m.GrantExemption("u2", "t1", "incident", time.Hour); err != nil {
		t.Fatalf("exemption after revoke failed: %v", err)
	}
	m.SetNow(mfaBase.Add(2 * time.Hour))
	if _, err := m.GrantExemption("u3", "t1", "incident", time.Hour); err != nil {
		t.Fatalf("exemption after existing ones expired failed: %v", err)
	}
}

func TestConcurrentLoginSingleGrace(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))

	const workers = 8
	decisions := make([]impl.MfaDecision, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			decisions[idx], errs[idx] = m.EvaluateLogin(loginAttempt("l"+string(rune('a'+idx)), "t1", "u1", "staff"))
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent login %d error = %v", i, err)
		}
		if decisions[i].State != impl.MfaGrace {
			t.Fatalf("concurrent decision %d state = %q, want grace", i, decisions[i].State)
		}
		if !decisions[i].GraceUntil.Equal(mfaBase.Add(10 * time.Minute)) {
			t.Fatalf("concurrent decision %d grace until = %v, want base+10m", i, decisions[i].GraceUntil)
		}
	}
	stats := m.Stats("t1")
	if stats.Graced != 1 || stats.Satisfied != 0 || stats.Exempt != 0 {
		t.Fatalf("Stats(t1) after concurrent logins = %+v, want one graced user", stats)
	}
}

func TestSnapshotRestoresGraceAndExemptions(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))
	mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))
	if _, err := m.GrantExemption("u2", "t1", "incident", time.Hour); err != nil {
		t.Fatalf("GrantExemption failed: %v", err)
	}
	mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u2", "staff"))

	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewMfaEnforcementPolicy(impl.PolicyConfig{})
	restored.SetNow(mfaBase.Add(5 * time.Minute))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	graced := mustEvaluateMfa(t, restored, loginAttempt("l3", "t1", "u1", "staff"))
	if graced.State != impl.MfaGrace || !graced.GraceUntil.Equal(mfaBase.Add(10*time.Minute)) {
		t.Fatalf("restored grace decision = %+v, want original deadline", graced)
	}
	exempt := mustEvaluateMfa(t, restored, loginAttempt("l4", "t1", "u2", "staff"))
	if exempt.State != impl.MfaExempt || !exempt.ExemptUntil.Equal(mfaBase.Add(time.Hour)) {
		t.Fatalf("restored exemption decision = %+v, want exemption until base+1h", exempt)
	}
	stats := restored.Stats("t1")
	if stats.Graced != 1 || stats.Exempt != 1 {
		t.Fatalf("restored Stats(t1) = %+v, want one graced and one exempt", stats)
	}

	if err := restored.Restore([]byte("broken-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	stats = restored.Stats("t1")
	if stats.Graced != 1 || stats.Exempt != 1 {
		t.Fatalf("Stats after corrupt restore = %+v, want unchanged", stats)
	}
}

func TestStatusAndTenantStats(t *testing.T) {
	m := newMfa(impl.PolicyConfig{})
	mustSetPolicy(t, m, "t1", requiredPolicy(10*time.Minute))

	mustEvaluateMfa(t, m, loginAttempt("l1", "t1", "u1", "staff"))
	if err := m.EnrollFactor("u2", "totp"); err != nil {
		t.Fatalf("EnrollFactor(u2) failed: %v", err)
	}
	mustEvaluateMfa(t, m, loginAttempt("l2", "t1", "u2", "staff"))
	if _, err := m.GrantExemption("u3", "t1", "incident", time.Hour); err != nil {
		t.Fatalf("GrantExemption(u3) failed: %v", err)
	}
	mustEvaluateMfa(t, m, loginAttempt("l3", "t1", "u3", "staff"))

	stats := m.Stats("t1")
	if stats.Graced != 1 || stats.Satisfied != 1 || stats.Exempt != 1 || stats.Enforced != 0 {
		t.Fatalf("Stats(t1) = %+v, want one graced, one satisfied, one exempt", stats)
	}
	first, ok := m.Status("u1", "t1")
	if !ok || first.State != impl.MfaGrace || first.Factors != 0 || !first.GraceUntil.Equal(mfaBase.Add(10*time.Minute)) {
		t.Fatalf("Status(u1,t1) = %+v, %v, want grace until base+10m", first, ok)
	}
	second, ok := m.Status("u2", "t1")
	if !ok || second.State != impl.MfaSatisfied || second.Factors != 1 {
		t.Fatalf("Status(u2,t1) = %+v, %v, want satisfied with one factor", second, ok)
	}
	third, ok := m.Status("u3", "t1")
	if !ok || third.State != impl.MfaExempt || !third.ExemptUntil.Equal(mfaBase.Add(time.Hour)) {
		t.Fatalf("Status(u3,t1) = %+v, %v, want exempt until base+1h", third, ok)
	}
}
