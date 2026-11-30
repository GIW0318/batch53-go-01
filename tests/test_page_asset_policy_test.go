package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-data-crawl2-03"
)

func newAssetPolicy(t *testing.T) *impl.AssetPolicy {
	t.Helper()
	return impl.NewAssetPolicy(impl.PolicyConfig{
		MaxRulesPerSite:   4,
		MaxCriticalAssets: 2,
		MaxFallbacks:      2,
	})
}

func mustSetPolicy(t *testing.T, p *impl.AssetPolicy, site string, policy impl.SitePolicy) {
	t.Helper()
	if err := p.SetPolicy(site, policy); err != nil {
		t.Fatalf("SetPolicy(%s) failed: %v", site, err)
	}
}

func mustCritical(t *testing.T, p *impl.AssetPolicy, site string, urls []string) {
	t.Helper()
	if err := p.MarkCritical(site, urls); err != nil {
		t.Fatalf("MarkCritical(%s) failed: %v", site, err)
	}
}

func TestSetPolicyValidatesSiteAndRules(t *testing.T) {
	p := newAssetPolicy(t)

	if err := p.SetPolicy("   ", impl.SitePolicy{}); !errors.Is(err, impl.ErrInvalidSite) {
		t.Fatalf("blank site error = %v, want ErrInvalidSite", err)
	}
	tooMany := impl.SitePolicy{
		BlockedKinds:   []impl.AssetKind{impl.AssetImage, impl.AssetFont, impl.AssetMedia, impl.AssetScript},
		BlockedDomains: []string{"cdn.example"},
	}
	if err := p.SetPolicy("shop", tooMany); !errors.Is(err, impl.ErrTooManyRules) {
		t.Fatalf("rule overflow error = %v, want ErrTooManyRules", err)
	}
	if err := p.SetPolicy("shop", impl.SitePolicy{BlockedDomains: []string{"   "}}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("blank domain error = %v, want ErrInvalidRule", err)
	}
	if err := p.SetPolicy("shop", impl.SitePolicy{BlockedPaths: []string{"  "}}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("blank path error = %v, want ErrInvalidRule", err)
	}
	if err := p.SetPolicy("shop", impl.SitePolicy{BlockedKinds: []impl.AssetKind{impl.AssetKind(9)}}); !errors.Is(err, impl.ErrInvalidKind) {
		t.Fatalf("unknown kind error = %v, want ErrInvalidKind", err)
	}
}

func TestSetPolicyReplacesAndKeepsCritical(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{BlockedKinds: []impl.AssetKind{impl.AssetImage}})
	mustCritical(t, p, "shop", []string{"https://static.example/app.css"})

	mustSetPolicy(t, p, "shop", impl.SitePolicy{BlockedKinds: []impl.AssetKind{impl.AssetFont}})
	report, err := p.Verify("shop", []impl.LoadedAsset{{URL: "https://static.example/app.css"}})
	if err != nil {
		t.Fatalf("critical list was lost on policy replacement: %v", err)
	}
	if report.Checked != 1 || !report.OK {
		t.Fatalf("report after policy replacement = %+v, want one checked critical asset", report)
	}
	policy, err := p.Query("shop")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(policy.BlockedKinds) != 1 || policy.BlockedKinds[0] != impl.AssetFont {
		t.Fatalf("installed policy = %+v, want the replacement policy", policy)
	}
	stats, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.CriticalAssets != 1 {
		t.Fatalf("critical asset count = %d, want 1", stats.CriticalAssets)
	}
}

func TestDecideBlocksByKind(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{BlockedKinds: []impl.AssetKind{impl.AssetImage}})

	decision, err := p.Decide("shop", "https://static.example/hero.png", impl.AssetImage)
	if err != nil {
		t.Fatalf("Decide(image) failed: %v", err)
	}
	if decision.Allowed || decision.Reason != impl.ReasonBlockedKind {
		t.Fatalf("image decision = %+v, want blocked_kind", decision)
	}
	if decision.Site != "shop" || decision.URL != "https://static.example/hero.png" || decision.Kind != impl.AssetImage {
		t.Fatalf("decision identity = %+v, want the requested resource", decision)
	}

	allowed, err := p.Decide("shop", "https://static.example/app.js", impl.AssetScript)
	if err != nil {
		t.Fatalf("Decide(script) failed: %v", err)
	}
	if !allowed.Allowed || allowed.Reason != impl.ReasonAllowed {
		t.Fatalf("script decision = %+v, want allowed", allowed)
	}
}

func TestDecideBlocksByDomain(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{BlockedDomains: []string{"third.example"}})

	blocked, err := p.Decide("shop", "https://cdn.third.example/lib.js", impl.AssetScript)
	if err != nil {
		t.Fatalf("Decide(third party) failed: %v", err)
	}
	if blocked.Allowed || blocked.Reason != impl.ReasonBlockedDomain {
		t.Fatalf("third party decision = %+v, want blocked_domain", blocked)
	}
	allowed, err := p.Decide("shop", "https://own.example/app.js", impl.AssetScript)
	if err != nil {
		t.Fatalf("Decide(own domain) failed: %v", err)
	}
	if !allowed.Allowed || allowed.Reason != impl.ReasonAllowed {
		t.Fatalf("own domain decision = %+v, want allowed", allowed)
	}
}

func TestDecideBlocksByPath(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{BlockedPaths: []string{"/assets/fonts/"}})

	blocked, err := p.Decide("shop", "https://static.example/assets/fonts/text.woff2", impl.AssetFont)
	if err != nil {
		t.Fatalf("Decide(font path) failed: %v", err)
	}
	if blocked.Allowed || blocked.Reason != impl.ReasonBlockedPath {
		t.Fatalf("font path decision = %+v, want blocked_path", blocked)
	}
	allowed, err := p.Decide("shop", "https://static.example/assets/icons/search.svg", impl.AssetImage)
	if err != nil {
		t.Fatalf("Decide(icon path) failed: %v", err)
	}
	if !allowed.Allowed || allowed.Reason != impl.ReasonAllowed {
		t.Fatalf("icon path decision = %+v, want allowed", allowed)
	}
}

func TestDecideValidatesInput(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{})

	if _, err := p.Decide("shop", "   ", impl.AssetScript); !errors.Is(err, impl.ErrInvalidURL) {
		t.Fatalf("blank url error = %v, want ErrInvalidURL", err)
	}
	if _, err := p.Decide("shop", "https://static.example/x", impl.AssetUnknown); !errors.Is(err, impl.ErrInvalidKind) {
		t.Fatalf("unknown kind error = %v, want ErrInvalidKind", err)
	}
	if _, err := p.Decide("missing", "https://static.example/x", impl.AssetScript); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site decide error = %v, want ErrSiteNotFound", err)
	}
	if _, err := p.Query("missing"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site query error = %v, want ErrSiteNotFound", err)
	}
}

func TestMarkCriticalValidatesAndIsIdempotent(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{})

	if err := p.MarkCritical("shop", []string{"  "}); !errors.Is(err, impl.ErrInvalidURL) {
		t.Fatalf("blank critical url error = %v, want ErrInvalidURL", err)
	}
	urls := []string{"https://static.example/app.css", "https://static.example/app.js"}
	mustCritical(t, p, "shop", urls)
	mustCritical(t, p, "shop", urls)
	stats, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.CriticalAssets != 2 {
		t.Fatalf("critical asset count = %d, want 2 after repeated marks", stats.CriticalAssets)
	}
	if err := p.MarkCritical("shop", []string{"https://static.example/extra.css"}); !errors.Is(err, impl.ErrTooManyCritical) {
		t.Fatalf("critical overflow error = %v, want ErrTooManyCritical", err)
	}
	if err := p.MarkCritical("missing", []string{"https://static.example/app.css"}); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site critical error = %v, want ErrSiteNotFound", err)
	}
}

func TestVerifyPassesWhenCriticalPresent(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{
		Digests: map[string]string{"https://static.example/app.css": "sha256:abc"},
	})
	mustCritical(t, p, "shop", []string{"https://static.example/app.js"})

	report, err := p.Verify("shop", []impl.LoadedAsset{
		{URL: "https://static.example/app.css", Kind: impl.AssetFont, Digest: "sha256:abc"},
		{URL: "https://static.example/app.js", Kind: impl.AssetScript, Digest: "whatever"},
	})
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !report.OK || report.Checked != 2 {
		t.Fatalf("report = %+v, want two checked and OK", report)
	}
	if len(report.Missing) != 0 || len(report.Mismatched) != 0 || len(report.TimedOut) != 0 {
		t.Fatalf("report problems = %+v, want none", report)
	}
}

func TestVerifyReportsMissingCritical(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{
		Digests: map[string]string{"https://static.example/app.css": "sha256:abc"},
	})

	report, err := p.Verify("shop", nil)
	if !errors.Is(err, impl.ErrCriticalMissing) {
		t.Fatalf("missing critical error = %v, want ErrCriticalMissing", err)
	}
	if report.Checked != 1 || report.OK {
		t.Fatalf("report = %+v, want one checked and not OK", report)
	}
	if len(report.Missing) != 1 || report.Missing[0] != "https://static.example/app.css" {
		t.Fatalf("missing list = %+v, want the declared digest asset", report.Missing)
	}
	stats, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Failures != 1 || stats.Verified != 1 {
		t.Fatalf("stats after failed verify = %+v, want verified 1 and failures 1", stats)
	}
}

func TestVerifyReportsTimeout(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{})
	mustCritical(t, p, "shop", []string{"https://static.example/app.js"})

	report, err := p.Verify("shop", []impl.LoadedAsset{
		{URL: "https://static.example/app.js", Kind: impl.AssetScript, TimedOut: true},
	})
	if !errors.Is(err, impl.ErrCriticalMissing) {
		t.Fatalf("timeout critical error = %v, want ErrCriticalMissing", err)
	}
	if len(report.TimedOut) != 1 || report.TimedOut[0] != "https://static.example/app.js" {
		t.Fatalf("timeout list = %+v, want the timed out asset", report.TimedOut)
	}
	if len(report.Missing) != 0 {
		t.Fatalf("missing list = %+v, want empty for a timed out asset", report.Missing)
	}
}

func TestFallbackReturnsFullPlan(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{BlockedKinds: []impl.AssetKind{impl.AssetImage}})

	if _, err := p.Fallback("shop", "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	plan, err := p.Fallback("shop", "critical timeout")
	if err != nil {
		t.Fatalf("Fallback failed: %v", err)
	}
	if plan.Site != "shop" || plan.Mode != impl.LoadFull || !plan.Reload || plan.Reason != "critical timeout" {
		t.Fatalf("fallback plan = %+v, want a full reload plan with the given reason", plan)
	}
	stats, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Fallbacks != 1 {
		t.Fatalf("fallback count = %d, want 1", stats.Fallbacks)
	}
	if _, err := p.Fallback("missing", "timeout"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site fallback error = %v, want ErrSiteNotFound", err)
	}
}

func TestFallbackLimitEnforced(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{})

	for i := 0; i < 2; i++ {
		if _, err := p.Fallback("shop", "digest mismatch"); err != nil {
			t.Fatalf("Fallback %d failed: %v", i+1, err)
		}
	}
	if _, err := p.Fallback("shop", "digest mismatch"); !errors.Is(err, impl.ErrFallbackLimit) {
		t.Fatalf("fallback overflow error = %v, want ErrFallbackLimit", err)
	}
	stats, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Fallbacks != 2 {
		t.Fatalf("fallback count after overflow = %d, want 2", stats.Fallbacks)
	}
}

func TestStatsAndReset(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{
		BlockedKinds: []impl.AssetKind{impl.AssetImage},
		Digests:      map[string]string{"https://static.example/app.css": "sha256:abc"},
	})
	mustCritical(t, p, "shop", []string{"https://static.example/app.css"})

	if _, err := p.Decide("shop", "https://static.example/hero.png", impl.AssetImage); err != nil {
		t.Fatalf("Decide(image) failed: %v", err)
	}
	if _, err := p.Decide("shop", "https://static.example/app.js", impl.AssetScript); err != nil {
		t.Fatalf("Decide(script) failed: %v", err)
	}
	if _, err := p.Verify("shop", []impl.LoadedAsset{
		{URL: "https://static.example/app.css", Kind: impl.AssetFont, Digest: "sha256:abc"},
	}); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if _, err := p.Fallback("shop", "critical timeout"); err != nil {
		t.Fatalf("Fallback failed: %v", err)
	}

	want := impl.AssetStats{
		Site:           "shop",
		Decisions:      2,
		Allowed:        1,
		Blocked:        1,
		CriticalAssets: 1,
		Fallbacks:      1,
		Verified:       1,
		Failures:       0,
	}
	stats, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats != want {
		t.Fatalf("stats = %+v, want %+v", stats, want)
	}

	if err := p.Reset("shop"); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if _, err := p.Stats("shop"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("stats after reset error = %v, want ErrSiteNotFound", err)
	}
	if err := p.Reset("shop"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("second reset error = %v, want ErrSiteNotFound", err)
	}
	if err := p.Reset("missing"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site reset error = %v, want ErrSiteNotFound", err)
	}
}

func TestSnapshotRestoreKeepsPolicyAndCounters(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{
		BlockedKinds: []impl.AssetKind{impl.AssetImage},
		Digests:      map[string]string{"https://static.example/app.css": "sha256:abc"},
	})
	mustCritical(t, p, "shop", []string{"https://static.example/app.css"})
	if _, err := p.Decide("shop", "https://static.example/hero.png", impl.AssetImage); err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if _, err := p.Verify("shop", []impl.LoadedAsset{
		{URL: "https://static.example/app.css", Kind: impl.AssetFont, Digest: "sha256:abc"},
	}); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if _, err := p.Fallback("shop", "critical timeout"); err != nil {
		t.Fatalf("Fallback failed: %v", err)
	}
	before, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats before snapshot failed: %v", err)
	}
	payload, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := newAssetPolicy(t)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Stats("shop")
	if err != nil {
		t.Fatalf("Stats after restore failed: %v", err)
	}
	if after != before {
		t.Fatalf("stats after restore = %+v, want %+v", after, before)
	}
	report, err := restored.Verify("shop", []impl.LoadedAsset{
		{URL: "https://static.example/app.css", Kind: impl.AssetFont, Digest: "sha256:abc"},
	})
	if err != nil || !report.OK {
		t.Fatalf("verify after restore = %+v, %v; want OK", report, err)
	}

	other := newAssetPolicy(t)
	mustSetPolicy(t, other, "keep", impl.SitePolicy{})
	if err := other.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
	if _, err := other.Stats("keep"); err != nil {
		t.Fatalf("state was damaged by failed restore: %v", err)
	}
}

func TestConcurrentDecideSerializesPerSite(t *testing.T) {
	p := newAssetPolicy(t)
	mustSetPolicy(t, p, "shop", impl.SitePolicy{BlockedKinds: []impl.AssetKind{impl.AssetImage}})

	const workers = 50
	var wg sync.WaitGroup
	results := make([]impl.Decision, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = p.Decide("shop", "https://static.example/hero.png", impl.AssetImage)
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent Decide failed: %v", errs[i])
		}
		if results[i].Allowed || results[i].Reason != impl.ReasonBlockedKind {
			t.Fatalf("decision %d = %+v, want blocked_kind", i, results[i])
		}
	}
	stats, err := p.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Decisions != workers || stats.Blocked != workers {
		t.Fatalf("stats = %+v, want %d decisions and %d blocked", stats, workers, workers)
	}
}
