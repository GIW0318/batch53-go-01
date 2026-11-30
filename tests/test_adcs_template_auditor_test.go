package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-vuln-03"
)

func newAdcsAuditor() *impl.AdcsTemplateAuditor {
	return impl.NewAdcsTemplateAuditor(impl.RiskConfig{
		MaxTemplates:     32,
		MaxRights:        32,
		MaxAgentChain:    8,
		MaxSnapshotBytes: 1 << 20,
	})
}

func mustTemplate(t *testing.T, a *impl.AdcsTemplateAuditor, spec impl.TemplateSpec) {
	t.Helper()
	if err := a.RegisterTemplate(spec); err != nil {
		t.Fatalf("RegisterTemplate(%s) failed: %v", spec.ID, err)
	}
}

func mustRight(t *testing.T, a *impl.AdcsTemplateAuditor, templateID string, p impl.Principal, allowed bool) {
	t.Helper()
	if err := a.RegisterEnrollmentRight(templateID, impl.EnrollmentRight{Principal: p, Allowed: allowed}); err != nil {
		t.Fatalf("RegisterEnrollmentRight(%s,%s) failed: %v", templateID, p.Name, err)
	}
}

func hasFinding(verdict impl.RiskVerdict, code string) bool {
	for _, f := range verdict.Findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

func TestRegisterRejectsBlankTemplateID(t *testing.T) {
	a := newAdcsAuditor()
	err := a.RegisterTemplate(impl.TemplateSpec{ID: "  ", SubjectNameSource: impl.SubjectSupplied})
	if !errors.Is(err, impl.ErrInvalidTemplate) {
		t.Fatalf("blank template error = %v, want ErrInvalidTemplate", err)
	}
}

func TestRegisterMergesDuplicateTemplate(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{
		ID:                "T-1",
		SubjectNameSource: impl.SubjectSupplied,
		Extensions:        []string{impl.ExtClientAuth},
	})
	mustTemplate(t, a, impl.TemplateSpec{
		ID:                "T-1",
		SubjectNameSource: impl.SubjectBuildFromAD,
		Extensions:        []string{impl.ExtServerAuth, impl.ExtClientAuth},
	})
	exts, err := a.CheckExtensions("T-1")
	if err != nil {
		t.Fatalf("CheckExtensions failed: %v", err)
	}
	if len(exts) != 2 || exts[0] != impl.ExtClientAuth || exts[1] != impl.ExtServerAuth {
		t.Fatalf("merged extensions = %v, want [client_auth server_auth]", exts)
	}
	src, err := a.SubjectNameSource("T-1")
	if err != nil {
		t.Fatalf("SubjectNameSource failed: %v", err)
	}
	if src != impl.SubjectBuildFromAD {
		t.Fatalf("subject source = %q, want last non-empty declaration", src)
	}
	risks := a.TemplateRisks()
	if len(risks) != 1 || risks[0].Template != "T-1" {
		t.Fatalf("template risks = %+v, want one entry for T-1", risks)
	}
}

func TestRegisterRejectsBlankPrincipal(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectSupplied, Extensions: []string{impl.ExtClientAuth}})
	err := a.RegisterEnrollmentRight("T-1", impl.EnrollmentRight{Principal: impl.Principal{Name: "  "}, Allowed: true})
	if !errors.Is(err, impl.ErrInvalidPrincipal) {
		t.Fatalf("blank principal error = %v, want ErrInvalidPrincipal", err)
	}
}

func TestMinimumEnrollmentPrincipalPrefersLowPrivileged(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectSupplied, Extensions: []string{impl.ExtClientAuth}})
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Admins", Kind: "group"}, true)
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Users", Kind: "group", LowPrivileged: true}, true)
	mustRight(t, a, "T-1", impl.Principal{Name: "Everyone", Kind: "group", LowPrivileged: true}, true)
	p, err := a.MinimumEnrollmentPrincipal("T-1")
	if err != nil {
		t.Fatalf("MinimumEnrollmentPrincipal failed: %v", err)
	}
	if p.Name != "Domain Users" || !p.LowPrivileged {
		t.Fatalf("minimum principal = %+v, want Domain Users", p)
	}
}

func TestMinimumEnrollmentPrincipalSkipsDenied(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectSupplied, Extensions: []string{impl.ExtClientAuth}})
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Admins", Kind: "group"}, true)
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Users", Kind: "group", LowPrivileged: true}, false)
	p, err := a.MinimumEnrollmentPrincipal("T-1")
	if err != nil {
		t.Fatalf("MinimumEnrollmentPrincipal failed: %v", err)
	}
	if p.Name != "Domain Admins" {
		t.Fatalf("minimum principal = %+v, want Domain Admins", p)
	}
}

func TestNoEnrollmentRightReturnsError(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectSupplied, Extensions: []string{impl.ExtClientAuth}})
	if _, err := a.MinimumEnrollmentPrincipal("T-1"); !errors.Is(err, impl.ErrNoEnrollmentRight) {
		t.Fatalf("empty rights error = %v, want ErrNoEnrollmentRight", err)
	}
}

func TestLowPrivSuppliedSubjectIsHighRisk(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectSupplied, Extensions: []string{impl.ExtClientAuth}})
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Users", Kind: "group", LowPrivileged: true}, true)
	verdict, err := a.RiskVerdict("T-1")
	if err != nil {
		t.Fatalf("RiskVerdict failed: %v", err)
	}
	if verdict.Level != impl.LevelHigh {
		t.Fatalf("level = %q, want high", verdict.Level)
	}
	if !hasFinding(verdict, impl.FindingLowPrivSuppliedSubject) {
		t.Fatalf("findings = %+v, want %s", verdict.Findings, impl.FindingLowPrivSuppliedSubject)
	}
}

func TestBuildFromADSubjectIsNotHighRisk(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectBuildFromAD, Extensions: []string{impl.ExtClientAuth}})
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Users", Kind: "group", LowPrivileged: true}, true)
	verdict, err := a.RiskVerdict("T-1")
	if err != nil {
		t.Fatalf("RiskVerdict failed: %v", err)
	}
	if verdict.Level == impl.LevelHigh {
		t.Fatalf("level = %q, want below high", verdict.Level)
	}
	if hasFinding(verdict, impl.FindingLowPrivSuppliedSubject) {
		t.Fatalf("findings = %+v, unexpected low privilege subject finding", verdict.Findings)
	}
}

func TestExtensionsStackClientAndServerAuth(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{
		ID:                "T-1",
		SubjectNameSource: impl.SubjectSupplied,
		Extensions:        []string{impl.ExtClientAuth, impl.ExtServerAuth},
	})
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Admins", Kind: "group"}, true)
	verdict, err := a.RiskVerdict("T-1")
	if err != nil {
		t.Fatalf("RiskVerdict failed: %v", err)
	}
	if verdict.Level != impl.LevelMedium {
		t.Fatalf("level = %q, want medium", verdict.Level)
	}
	if !hasFinding(verdict, impl.FindingClientAuth) || !hasFinding(verdict, impl.FindingServerAuth) {
		t.Fatalf("findings = %+v, want both client and server auth", verdict.Findings)
	}
	if len(verdict.Findings) != 2 {
		t.Fatalf("finding count = %d, want 2 stacked usages", len(verdict.Findings))
	}
}

func TestSubjectNameSourceNormalized(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-blank", Extensions: []string{impl.ExtClientAuth}})
	src, err := a.SubjectNameSource("T-blank")
	if err != nil {
		t.Fatalf("SubjectNameSource failed: %v", err)
	}
	if src != impl.SubjectNone {
		t.Fatalf("blank subject source = %q, want none", src)
	}
	if err := a.RegisterTemplate(impl.TemplateSpec{ID: "T-bad", SubjectNameSource: "requester_supplied", Extensions: []string{impl.ExtClientAuth}}); !errors.Is(err, impl.ErrInvalidSubjectSource) {
		t.Fatalf("unknown subject source error = %v, want ErrInvalidSubjectSource", err)
	}
}

func TestCheckExtensionsDedupesInOrder(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{
		ID:                "T-1",
		SubjectNameSource: impl.SubjectSupplied,
		Extensions:        []string{impl.ExtServerAuth, impl.ExtClientAuth, impl.ExtServerAuth},
	})
	exts, err := a.CheckExtensions("T-1")
	if err != nil {
		t.Fatalf("CheckExtensions failed: %v", err)
	}
	if len(exts) != 2 || exts[0] != impl.ExtServerAuth || exts[1] != impl.ExtClientAuth {
		t.Fatalf("extensions = %v, want [server_auth client_auth]", exts)
	}
}

func TestAgentChainTooDeep(t *testing.T) {
	a := impl.NewAdcsTemplateAuditor(impl.RiskConfig{MaxTemplates: 8, MaxRights: 8, MaxAgentChain: 2, MaxSnapshotBytes: 1 << 12})
	mustTemplate(t, a, impl.TemplateSpec{
		ID:                       "T-1",
		SubjectNameSource:        impl.SubjectSupplied,
		Extensions:               []string{impl.ExtClientAuth},
		EnrollmentAgentTemplates: []string{"T-Agent"},
	})
	chain := []impl.Principal{
		{Name: "svc-enroll", Kind: "user"},
		{Name: "helpdesk", Kind: "group"},
		{Name: "requester", Kind: "user"},
	}
	path, err := a.AnalyzeEnrollmentAgent("T-1", chain)
	if !errors.Is(err, impl.ErrAgentChainTooDeep) {
		t.Fatalf("depth error = %v, want ErrAgentChainTooDeep", err)
	}
	if len(path.Hops) != 2 {
		t.Fatalf("partial hops = %d, want 2", len(path.Hops))
	}
}

func TestAgentChainReachesFinalPrincipal(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{
		ID:                       "T-1",
		SubjectNameSource:        impl.SubjectSupplied,
		Extensions:               []string{impl.ExtClientAuth},
		EnrollmentAgentTemplates: []string{"T-Agent"},
	})
	chain := []impl.Principal{
		{Name: "svc-enroll", Kind: "user", LowPrivileged: true},
		{Name: "requester", Kind: "user"},
	}
	path, err := a.AnalyzeEnrollmentAgent("T-1", chain)
	if err != nil {
		t.Fatalf("AnalyzeEnrollmentAgent failed: %v", err)
	}
	if !path.Reached || path.Template != "T-1" {
		t.Fatalf("path = %+v, want reached for T-1", path)
	}
	if len(path.Hops) != 2 || path.Final.Name != "requester" {
		t.Fatalf("path = %+v, want two hops ending at requester", path)
	}
	if _, err := a.AnalyzeEnrollmentAgent("T-1", nil); !errors.Is(err, impl.ErrInvalidPrincipal) {
		t.Fatalf("empty chain error = %v, want ErrInvalidPrincipal", err)
	}
}

func TestRightLimitEnforced(t *testing.T) {
	a := impl.NewAdcsTemplateAuditor(impl.RiskConfig{MaxTemplates: 8, MaxRights: 1, MaxAgentChain: 4, MaxSnapshotBytes: 1 << 12})
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectSupplied, Extensions: []string{impl.ExtClientAuth}})
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Admins", Kind: "group"}, true)
	err := a.RegisterEnrollmentRight("T-1", impl.EnrollmentRight{Principal: impl.Principal{Name: "Domain Users", Kind: "group", LowPrivileged: true}, Allowed: true})
	if !errors.Is(err, impl.ErrRightLimit) {
		t.Fatalf("right limit error = %v, want ErrRightLimit", err)
	}
	p, err := a.MinimumEnrollmentPrincipal("T-1")
	if err != nil {
		t.Fatalf("MinimumEnrollmentPrincipal failed: %v", err)
	}
	if p.Name != "Domain Admins" {
		t.Fatalf("minimum principal after rejected right = %+v, want Domain Admins", p)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	a := newAdcsAuditor()
	mustTemplate(t, a, impl.TemplateSpec{ID: "T-1", SubjectNameSource: impl.SubjectSupplied, Extensions: []string{impl.ExtClientAuth, impl.ExtServerAuth}})
	mustRight(t, a, "T-1", impl.Principal{Name: "Domain Users", Kind: "group", LowPrivileged: true}, true)
	data, err := a.ExportSnapshot()
	if err != nil {
		t.Fatalf("ExportSnapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("empty snapshot payload")
	}
	restored := newAdcsAuditor()
	if err := restored.RestoreSnapshot(data); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	verdict, err := restored.RiskVerdict("T-1")
	if err != nil {
		t.Fatalf("restored RiskVerdict failed: %v", err)
	}
	if verdict.Level != impl.LevelHigh {
		t.Fatalf("restored level = %q, want high", verdict.Level)
	}
	exts, err := restored.CheckExtensions("T-1")
	if err != nil || len(exts) != 2 {
		t.Fatalf("restored extensions = %v err=%v", exts, err)
	}
	p, err := restored.MinimumEnrollmentPrincipal("T-1")
	if err != nil || p.Name != "Domain Users" {
		t.Fatalf("restored minimum principal = %+v err=%v", p, err)
	}
}
