package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-vuln2-04"
)

func newCSSAuditor() *impl.CssExfilAuditor {
	return impl.NewCssExfilAuditor(impl.AuditConfig{
		MaxRules:        8,
		MaxDeclarations: 16,
		MaxExternalRefs: 8,
		MaxSheetBytes:   4096,
		MaxSheets:       8,
	})
}

func mustIngest(t *testing.T, a *impl.CssExfilAuditor, sheetID, site string, version int, text string) {
	t.Helper()
	if err := a.IngestSheet(sheetID, site, version, text); err != nil {
		t.Fatalf("IngestSheet(%s) failed: %v", sheetID, err)
	}
}

func mustAnalyze(t *testing.T, a *impl.CssExfilAuditor, sheetID string) {
	t.Helper()
	if _, err := a.ParseRules(sheetID); err != nil {
		t.Fatalf("ParseRules(%s) failed: %v", sheetID, err)
	}
	if _, err := a.ExternalRefs(sheetID); err != nil {
		t.Fatalf("ExternalRefs(%s) failed: %v", sheetID, err)
	}
	if _, err := a.Findings(sheetID); err != nil {
		t.Fatalf("Findings(%s) failed: %v", sheetID, err)
	}
}

func findingCodes(findings []impl.Finding) []string {
	codes := make([]string, 0, len(findings))
	for _, f := range findings {
		codes = append(codes, f.Code)
	}
	return codes
}

func TestIngestSheetRejectsEmptyText(t *testing.T) {
	a := newCSSAuditor()

	for _, text := range []string{"", "   ", "\n\t "} {
		if err := a.IngestSheet("sheet-1", "shop.example.com", 1, text); !errors.Is(err, impl.ErrEmptySheet) {
			t.Fatalf("IngestSheet(%q) error = %v, want ErrEmptySheet", text, err)
		}
	}
	if err := a.IngestSheet(" ", "shop.example.com", 1, ".a{color:red}"); !errors.Is(err, impl.ErrInvalidSheet) {
		t.Fatalf("blank id error = %v, want ErrInvalidSheet", err)
	}
}

func TestIngestSheetRejectsDuplicateID(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1, ".a{color:red}")

	if err := a.IngestSheet("sheet-1", "shop.example.com", 2, ".b{color:blue}"); !errors.Is(err, impl.ErrDuplicateSheet) {
		t.Fatalf("duplicate sheet error = %v, want ErrDuplicateSheet", err)
	}
}

func TestIngestSheetRejectsOversizeText(t *testing.T) {
	cfg := impl.AuditConfig{MaxRules: 8, MaxDeclarations: 16, MaxExternalRefs: 8, MaxSheetBytes: 32, MaxSheets: 8}
	a := impl.NewCssExfilAuditor(cfg)
	text := ".very-long-selector-name{color:red;background:blue}"
	if len(text) <= 32 {
		t.Fatalf("test text length = %d, want greater than 32", len(text))
	}
	if err := a.IngestSheet("sheet-1", "shop.example.com", 1, text); !errors.Is(err, impl.ErrSheetTooLarge) {
		t.Fatalf("oversize error = %v, want ErrSheetTooLarge", err)
	}
}

func TestParseRulesReturnsRulesAndStripsComments(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1, "/* banner */ .a { color: red; }\n.b { margin: 0; padding: 4px; }")

	rules, err := a.ParseRules("sheet-1")
	if err != nil {
		t.Fatalf("ParseRules failed: %v", err)
	}
	if len(rules) != 2 {
		t.Fatalf("rules = %+v, want 2", rules)
	}
	if rules[0].Selector != ".a" || len(rules[0].Declarations) != 1 {
		t.Fatalf("first rule = %+v, want .a with 1 declaration", rules[0])
	}
	if rules[0].Declarations[0].Property != "color" || rules[0].Declarations[0].Value != "red" {
		t.Fatalf("first declaration = %+v, want color: red", rules[0].Declarations[0])
	}
	if rules[1].Selector != ".b" || len(rules[1].Declarations) != 2 {
		t.Fatalf("second rule = %+v, want .b with 2 declarations", rules[1])
	}
}

func TestParseRulesRejectsRuleLimit(t *testing.T) {
	cfg := impl.AuditConfig{MaxRules: 1, MaxDeclarations: 16, MaxExternalRefs: 8, MaxSheetBytes: 4096, MaxSheets: 8}
	a := impl.NewCssExfilAuditor(cfg)
	mustIngest(t, a, "sheet-1", "shop.example.com", 1, ".a{color:red} .b{color:blue}")

	if _, err := a.ParseRules("sheet-1"); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("ParseRules error = %v, want ErrRuleLimit", err)
	}
}

func TestExternalRefsImageKindAndRelativeIgnored(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1,
		`.hero { background-image: url("https://cdn.evil.example/x.png"); }
.local { background-image: url(/img/x.png); mask-image: url(data:image/png;base64,AAAA); }`)
	if _, err := a.ParseRules("sheet-1"); err != nil {
		t.Fatalf("ParseRules failed: %v", err)
	}

	refs, err := a.ExternalRefs("sheet-1")
	if err != nil {
		t.Fatalf("ExternalRefs failed: %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("refs = %+v, want exactly 1", refs)
	}
	if refs[0].URL != "https://cdn.evil.example/x.png" || refs[0].Kind != impl.RefImage || refs[0].Rule != ".hero" {
		t.Fatalf("ref = %+v, want image ref from .hero", refs[0])
	}
}

func TestExternalRefsImportKind(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1, `@import url("https://evil.example/a.css"); .a{color:red}`)
	if _, err := a.ParseRules("sheet-1"); err != nil {
		t.Fatalf("ParseRules failed: %v", err)
	}

	refs, err := a.ExternalRefs("sheet-1")
	if err != nil {
		t.Fatalf("ExternalRefs failed: %v", err)
	}
	if len(refs) != 1 || refs[0].Kind != impl.RefStylesheet || refs[0].URL != "https://evil.example/a.css" {
		t.Fatalf("refs = %+v, want one stylesheet ref", refs)
	}
}

func TestExternalRefsFontFaceKind(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1, `@font-face { font-family: Brand; src: url(https://fonts.example/f.woff2); }`)
	if _, err := a.ParseRules("sheet-1"); err != nil {
		t.Fatalf("ParseRules failed: %v", err)
	}

	refs, err := a.ExternalRefs("sheet-1")
	if err != nil {
		t.Fatalf("ExternalRefs failed: %v", err)
	}
	if len(refs) != 1 || refs[0].Kind != impl.RefFont || refs[0].URL != "https://fonts.example/f.woff2" {
		t.Fatalf("refs = %+v, want one font ref", refs)
	}
}

func TestExternalRefsDedupesSameURL(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1,
		`.a { background: url(https://cdn.evil.example/a.png); } .b { background: url(https://cdn.evil.example/a.png); }`)
	if _, err := a.ParseRules("sheet-1"); err != nil {
		t.Fatalf("ParseRules failed: %v", err)
	}

	refs, err := a.ExternalRefs("sheet-1")
	if err != nil {
		t.Fatalf("ExternalRefs failed: %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("refs = %+v, want one deduped ref", refs)
	}
	if refs[0].Count != 2 {
		t.Fatalf("ref count = %d, want 2", refs[0].Count)
	}
}

func TestFindingsAttrSubstringSelector(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1, `[data-token^="abc"] { color: red; }`)
	mustAnalyze(t, a, "sheet-1")

	findings, err := a.Findings("sheet-1")
	if err != nil {
		t.Fatalf("Findings failed: %v", err)
	}
	if len(findings) != 1 || findings[0].Code != impl.FindingAttrSubstring || findings[0].Level != impl.LevelHigh {
		t.Fatalf("findings = %+v, want one high attr_substring_selector", findings)
	}
	if findings[0].Detail != `[data-token^="abc"]` {
		t.Fatalf("detail = %q, want the selector", findings[0].Detail)
	}
}

func TestFindingsExternalRefHighRiskAndReport(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 3, `.hero { background: url(https://evil.example/x.png); }`)
	mustAnalyze(t, a, "sheet-1")

	findings, err := a.Findings("sheet-1")
	if err != nil {
		t.Fatalf("Findings failed: %v", err)
	}
	if !containsString(findingCodes(findings), impl.FindingExternalRef) {
		t.Fatalf("findings = %v, want %q", findingCodes(findings), impl.FindingExternalRef)
	}
	report, err := a.Report("sheet-1")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if report.Version != 3 || report.Rules != 1 || report.Refs != 1 || report.Level != impl.LevelHigh || report.State != impl.SheetJudged {
		t.Fatalf("report = %+v, want version=3 rules=1 refs=1 high judged", report)
	}
}

func TestSanitizeRemovesExternalRefsIdempotently(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1,
		`.hero{background:url(https://evil.example/x.png)} .ok{color:red}`)
	mustAnalyze(t, a, "sheet-1")

	clean, err := a.Sanitize("sheet-1")
	if err != nil {
		t.Fatalf("Sanitize failed: %v", err)
	}
	if strings.Contains(clean, "evil.example") {
		t.Fatalf("sanitized output still contains the external address: %q", clean)
	}
	if !strings.Contains(clean, ".hero") || !strings.Contains(clean, ".ok") {
		t.Fatalf("sanitized output lost selectors: %q", clean)
	}

	mustIngest(t, a, "sheet-2", "shop.example.com", 1, clean)
	mustAnalyze(t, a, "sheet-2")
	again, err := a.Sanitize("sheet-2")
	if err != nil {
		t.Fatalf("second Sanitize failed: %v", err)
	}
	if again != clean {
		t.Fatalf("sanitize is not idempotent:\nfirst  = %q\nsecond = %q", clean, again)
	}
}

func TestPurgeSiteRemovesOnlySiteSheets(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 1, ".a{color:red}")
	mustIngest(t, a, "sheet-2", "news.example.net", 1, ".b{color:blue}")

	if removed := a.PurgeSite("shop.example.com"); removed != 1 {
		t.Fatalf("PurgeSite removed %d, want 1", removed)
	}
	if _, err := a.ParseRules("sheet-1"); !errors.Is(err, impl.ErrUnknownSheet) {
		t.Fatalf("purged sheet ParseRules error = %v, want ErrUnknownSheet", err)
	}
	if _, err := a.ParseRules("sheet-2"); err != nil {
		t.Fatalf("surviving sheet ParseRules failed: %v", err)
	}
}

func TestSnapshotRestoreKeepsFindings(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 2, `.hero { background: url(https://evil.example/x.png); }`)
	mustAnalyze(t, a, "sheet-1")

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newCSSAuditor()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	findings, err := restored.Findings("sheet-1")
	if err != nil {
		t.Fatalf("restored Findings failed: %v", err)
	}
	if !containsString(findingCodes(findings), impl.FindingExternalRef) {
		t.Fatalf("restored findings = %v, want %q", findingCodes(findings), impl.FindingExternalRef)
	}
	report, err := restored.Report("sheet-1")
	if err != nil {
		t.Fatalf("restored Report failed: %v", err)
	}
	if report.Version != 2 || report.Level != impl.LevelHigh || report.State != impl.SheetJudged {
		t.Fatalf("restored report = %+v, want version=2 high judged", report)
	}
}

func TestConcurrentAnalysisKeepsVersion(t *testing.T) {
	a := newCSSAuditor()
	mustIngest(t, a, "sheet-1", "shop.example.com", 7,
		`[data-token^="abc"]{color:red} .hero{background:url(https://evil.example/x.png)}`)
	if _, err := a.ParseRules("sheet-1"); err != nil {
		t.Fatalf("ParseRules failed: %v", err)
	}
	if _, err := a.ExternalRefs("sheet-1"); err != nil {
		t.Fatalf("ExternalRefs failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.Findings("sheet-1"); err != nil {
				t.Errorf("concurrent Findings failed: %v", err)
				return
			}
			report, err := a.Report("sheet-1")
			if err != nil {
				t.Errorf("concurrent Report failed: %v", err)
				return
			}
			if report.Version != 7 {
				t.Errorf("concurrent version = %d, want 7", report.Version)
			}
			if report.Rules != 2 || report.Refs != 1 {
				t.Errorf("concurrent report = %+v, want rules=2 refs=1", report)
			}
		}()
	}
	wg.Wait()
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
