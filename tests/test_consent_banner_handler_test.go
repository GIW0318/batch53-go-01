package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-data-crawl-04"
)

var consentBase = time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)

func newHandler(t *testing.T) *impl.ConsentBannerHandler {
	t.Helper()
	h := impl.NewConsentBannerHandler(impl.HandlerConfig{
		MaxSites:      3,
		MaxAttempts:   2,
		MaxLayer:      2,
		MaxCategories: 3,
		MaxMemory:     2,
	})
	h.SetNow(consentBase)
	return h
}

func consentPolicy(site, jurisdiction, mode string) impl.ConsentPolicy {
	return impl.ConsentPolicy{
		Site:         site,
		Jurisdiction: jurisdiction,
		Mode:         mode,
		Categories:   []string{"analytics", "ads"},
	}
}

func mustPolicy(t *testing.T, h *impl.ConsentBannerHandler, site, jurisdiction, mode string) {
	t.Helper()
	if err := h.SetPolicy(consentPolicy(site, jurisdiction, mode)); err != nil {
		t.Fatalf("SetPolicy(%s,%s,%s) failed: %v", site, jurisdiction, mode, err)
	}
}

func pageProbe() impl.BannerProbe {
	return impl.BannerProbe{
		Layer: 1,
		Elements: []impl.BannerElement{
			{Selector: "#accept-all", Categories: []string{"analytics", "ads"}, Visible: true, Clickable: true, InShadowDOM: true},
			{Selector: "#essential-only", Categories: []string{"essential"}, Visible: true, Clickable: true},
		},
	}
}

func mustDetect(t *testing.T, h *impl.ConsentBannerHandler, site string) impl.DetectedBanner {
	t.Helper()
	banner, err := h.Detect(site, pageProbe())
	if err != nil {
		t.Fatalf("Detect(%s) failed: %v", site, err)
	}
	return banner
}

func mustChoose(t *testing.T, h *impl.ConsentBannerHandler, site, mode string, categories []string) impl.ConsentChoice {
	t.Helper()
	choice, err := h.Choose(site, mode, categories)
	if err != nil {
		t.Fatalf("Choose(%s,%s) failed: %v", site, mode, err)
	}
	return choice
}

func TestSetPolicyRejectsBlankSite(t *testing.T) {
	h := newHandler(t)

	if err := h.SetPolicy(consentPolicy("   ", impl.JurisdictionEU, impl.ConsentAcceptAll)); !errors.Is(err, impl.ErrInvalidSite) {
		t.Fatalf("blank policy site error = %v, want ErrInvalidSite", err)
	}
}

func TestSetPolicyRejectsUnknownJurisdiction(t *testing.T) {
	h := newHandler(t)

	if err := h.SetPolicy(consentPolicy("site-a", "ZZ", impl.ConsentAcceptAll)); !errors.Is(err, impl.ErrUnknownJurisdiction) {
		t.Fatalf("unknown jurisdiction error = %v, want ErrUnknownJurisdiction", err)
	}
	if err := h.SetPolicy(consentPolicy("site-a", "  ", impl.ConsentAcceptAll)); !errors.Is(err, impl.ErrUnknownJurisdiction) {
		t.Fatalf("blank jurisdiction error = %v, want ErrUnknownJurisdiction", err)
	}
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
}

func TestSetPolicyRejectsInvalidMode(t *testing.T) {
	h := newHandler(t)

	if err := h.SetPolicy(consentPolicy("site-a", impl.JurisdictionEU, "maybe")); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("invalid mode error = %v, want ErrInvalidMode", err)
	}
}

func TestSetPolicyEnforcesSiteLimit(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
	mustPolicy(t, h, "site-b", impl.JurisdictionCalifornia, impl.ConsentEssentialOnly)
	mustPolicy(t, h, "site-c", impl.JurisdictionBrazil, impl.ConsentReject)

	if err := h.SetPolicy(consentPolicy("site-d", impl.JurisdictionChina, impl.ConsentAcceptAll)); !errors.Is(err, impl.ErrSiteLimit) {
		t.Fatalf("site limit error = %v, want ErrSiteLimit", err)
	}
}

func TestSetPolicyOverwriteReplaces(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
	mustPolicy(t, h, "site-a", impl.JurisdictionCalifornia, impl.ConsentReject)
	mustDetect(t, h, "site-a")

	choice := mustChoose(t, h, "site-a", "", nil)
	if choice.Mode != impl.ConsentReject {
		t.Fatalf("mode after overwrite = %q, want %q", choice.Mode, impl.ConsentReject)
	}
}

func TestDetectRequiresPolicy(t *testing.T) {
	h := newHandler(t)

	if _, err := h.Detect("site-a", pageProbe()); !errors.Is(err, impl.ErrPolicyNotFound) {
		t.Fatalf("detect without policy error = %v, want ErrPolicyNotFound", err)
	}
}

func TestDetectFindsVisibleClickableButtons(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)

	banner := mustDetect(t, h, "site-a")
	if banner.Site != "site-a" || banner.Layer != 1 || banner.Buttons != 2 {
		t.Fatalf("detected banner = %+v", banner)
	}
	want := []string{"ads", "analytics", "essential"}
	if len(banner.Categories) != len(want) {
		t.Fatalf("banner categories = %v, want %v", banner.Categories, want)
	}
	for i, category := range want {
		if banner.Categories[i] != category {
			t.Fatalf("banner categories[%d] = %q, want %q", i, banner.Categories[i], category)
		}
	}
}

func TestDetectRejectsInvalidLayer(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)

	negative := pageProbe()
	negative.Layer = -1
	if _, err := h.Detect("site-a", negative); !errors.Is(err, impl.ErrInvalidLayer) {
		t.Fatalf("negative layer error = %v, want ErrInvalidLayer", err)
	}
	tooDeep := pageProbe()
	tooDeep.Layer = 3
	if _, err := h.Detect("site-a", tooDeep); !errors.Is(err, impl.ErrInvalidLayer) {
		t.Fatalf("deep layer error = %v, want ErrInvalidLayer", err)
	}
}

func TestChooseRequiresDetectedBanner(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)

	if _, err := h.Choose("site-a", impl.ConsentAcceptAll, nil); !errors.Is(err, impl.ErrBannerNotDetected) {
		t.Fatalf("choose without detection error = %v, want ErrBannerNotDetected", err)
	}
}

func TestChooseRejectsInvalidCategory(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentEssentialOnly)
	mustDetect(t, h, "site-a")

	if _, err := h.Choose("site-a", impl.ConsentEssentialOnly, []string{"marketing"}); !errors.Is(err, impl.ErrInvalidCategory) {
		t.Fatalf("invalid category error = %v, want ErrInvalidCategory", err)
	}
	choice := mustChoose(t, h, "site-a", impl.ConsentEssentialOnly, []string{"ads"})
	if len(choice.Categories) != 1 || choice.Categories[0] != "ads" {
		t.Fatalf("chosen categories = %v, want [ads]", choice.Categories)
	}
}

func TestChooseEnforcesAttemptLimit(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
	mustDetect(t, h, "site-a")

	first := mustChoose(t, h, "site-a", impl.ConsentAcceptAll, nil)
	if first.Attempt != 1 {
		t.Fatalf("first attempt number = %d, want 1", first.Attempt)
	}
	second := mustChoose(t, h, "site-a", impl.ConsentAcceptAll, nil)
	if second.Attempt != 2 {
		t.Fatalf("second attempt number = %d, want 2", second.Attempt)
	}
	if _, err := h.Choose("site-a", impl.ConsentAcceptAll, nil); !errors.Is(err, impl.ErrAttemptsExhausted) {
		t.Fatalf("attempt limit error = %v, want ErrAttemptsExhausted", err)
	}
}

func TestChooseRespectsPolicyMode(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
	mustDetect(t, h, "site-a")

	if _, err := h.Choose("site-a", impl.ConsentReject, nil); !errors.Is(err, impl.ErrModeNotAllowed) {
		t.Fatalf("mode mismatch error = %v, want ErrModeNotAllowed", err)
	}
	if _, err := h.Choose("site-a", "nonsense", nil); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("invalid choose mode error = %v, want ErrInvalidMode", err)
	}
	choice := mustChoose(t, h, "site-a", "", nil)
	if choice.Mode != impl.ConsentAcceptAll || choice.Attempt != 1 {
		t.Fatalf("default mode choice = %+v", choice)
	}
}

func TestVerifyRecordsMemoryAndCloses(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
	mustDetect(t, h, "site-a")
	mustChoose(t, h, "site-a", impl.ConsentAcceptAll, nil)

	if err := h.Verify("site-a", true, ""); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	memory, err := h.Remember("site-a")
	if err != nil {
		t.Fatalf("Remember failed: %v", err)
	}
	if memory.Site != "site-a" || memory.Mode != impl.ConsentAcceptAll {
		t.Fatalf("memory = %+v", memory)
	}
	if !memory.VerifiedAt.Equal(consentBase) {
		t.Fatalf("memory verified at = %v, want %v", memory.VerifiedAt, consentBase)
	}
	state, err := h.Query("site-a")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if !state.Closed || state.Open || !state.HasMemory || state.Attempts != 1 {
		t.Fatalf("state after verify = %+v", state)
	}
	if _, err := h.Choose("site-a", impl.ConsentAcceptAll, nil); !errors.Is(err, impl.ErrAlreadyClosed) {
		t.Fatalf("choose after close error = %v, want ErrAlreadyClosed", err)
	}
}

func TestReopenRequiresMemory(t *testing.T) {
	h := newHandler(t)

	if err := h.Reopen("   "); !errors.Is(err, impl.ErrInvalidSite) {
		t.Fatalf("blank reopen site error = %v, want ErrInvalidSite", err)
	}
	if err := h.Reopen("site-a"); !errors.Is(err, impl.ErrNoMemory) {
		t.Fatalf("reopen without memory error = %v, want ErrNoMemory", err)
	}
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
	if _, err := h.Query("ghost"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("query unknown site error = %v, want ErrSiteNotFound", err)
	}
}

func TestSnapshotRestoreKeepsPoliciesAndMemory(t *testing.T) {
	h := newHandler(t)
	mustPolicy(t, h, "site-a", impl.JurisdictionEU, impl.ConsentAcceptAll)
	mustDetect(t, h, "site-a")
	mustChoose(t, h, "site-a", impl.ConsentAcceptAll, nil)
	if err := h.Verify("site-a", true, ""); err != nil {
		t.Fatalf("Verify failed: %v", err)
	}

	snapshot, err := h.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snapshot) == 0 {
		t.Fatalf("snapshot payload is empty")
	}

	restored := newHandler(t)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restored.Query("site-a")
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if !state.PolicySet || !state.HasMemory || !state.Closed {
		t.Fatalf("restored state = %+v", state)
	}
	memory, err := restored.Remember("site-a")
	if err != nil || memory.Mode != impl.ConsentAcceptAll {
		t.Fatalf("restored memory = (%+v,%v)", memory, err)
	}
	if err := restored.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	state, err = restored.Query("site-a")
	if err != nil || !state.HasMemory {
		t.Fatalf("state after failed restore = (%+v,%v)", state, err)
	}
}
