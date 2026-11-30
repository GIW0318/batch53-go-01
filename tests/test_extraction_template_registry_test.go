package task

import (
	"errors"
	"strconv"
	"testing"
	"time"

	impl "gsb/batch53-go-data-crawl-01"
)

var registryBase = time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)

func newRegistry(t *testing.T) *impl.ExtractionTemplateRegistry {
	t.Helper()
	r := impl.NewExtractionTemplateRegistry(impl.RegistryConfig{
		MaxVersionsPerSite: 4,
		MaxSelectors:       3,
		MinCanaryPercent:   20,
		MinHitRate:         0.90,
		MaxMissingRate:     0.05,
		MaxHistory:         5,
	})
	r.SetNow(registryBase)
	return r
}

func selectorList(n int) []impl.SelectorSpec {
	out := make([]impl.SelectorSpec, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, impl.SelectorSpec{
			Name:     "field-" + strconv.Itoa(i),
			Expr:     "css:.field-" + strconv.Itoa(i),
			Required: i == 0,
		})
	}
	return out
}

func mustTemplate(t *testing.T, r *impl.ExtractionTemplateRegistry, site, version string) impl.Template {
	t.Helper()
	tpl, err := r.CreateTemplate(impl.TemplateSpec{Site: site, Version: version, Selectors: selectorList(2)})
	if err != nil {
		t.Fatalf("CreateTemplate(%s,%s) failed: %v", site, version, err)
	}
	return tpl
}

func mustVerified(t *testing.T, r *impl.ExtractionTemplateRegistry, site, version string) {
	t.Helper()
	if err := r.Publish(site, version); err != nil {
		t.Fatalf("Publish(%s,%s) failed: %v", site, version, err)
	}
	run, err := r.Canary(site, version, 50, 0.95, 0.01)
	if err != nil {
		t.Fatalf("Canary(%s,%s) failed: %v", site, version, err)
	}
	if !run.Passed {
		t.Fatalf("canary run for %s/%s did not pass: %+v", site, version, run)
	}
}

func mustActive(t *testing.T, r *impl.ExtractionTemplateRegistry, site, version string) {
	t.Helper()
	mustTemplate(t, r, site, version)
	mustVerified(t, r, site, version)
	if err := r.Activate(site, version, "", false); err != nil {
		t.Fatalf("Activate(%s,%s) failed: %v", site, version, err)
	}
}

func TestCreateTemplateRejectsBlankSite(t *testing.T) {
	r := newRegistry(t)

	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "   ", Version: "v1", Selectors: selectorList(1)}); !errors.Is(err, impl.ErrInvalidSite) {
		t.Fatalf("blank site error = %v, want ErrInvalidSite", err)
	}
	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "shop.example", Version: "  ", Selectors: selectorList(1)}); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("blank version error = %v, want ErrInvalidVersion", err)
	}
}

func TestCreateTemplateRejectsEmptySelectors(t *testing.T) {
	r := newRegistry(t)

	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "shop.example", Version: "v1"}); !errors.Is(err, impl.ErrEmptySelectors) {
		t.Fatalf("empty selector error = %v, want ErrEmptySelectors", err)
	}
	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "shop.example", Version: "v1", Selectors: []impl.SelectorSpec{}}); !errors.Is(err, impl.ErrEmptySelectors) {
		t.Fatalf("empty selector slice error = %v, want ErrEmptySelectors", err)
	}
}

func TestCreateTemplateRejectsDuplicateVersion(t *testing.T) {
	r := newRegistry(t)
	mustTemplate(t, r, "shop.example", "v1")

	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "shop.example", Version: "v1", Selectors: selectorList(1)}); !errors.Is(err, impl.ErrDuplicateVersion) {
		t.Fatalf("duplicate version error = %v, want ErrDuplicateVersion", err)
	}
}

func TestCreateTemplateEnforcesSelectorLimit(t *testing.T) {
	r := impl.NewExtractionTemplateRegistry(impl.RegistryConfig{MaxSelectors: 2, MaxVersionsPerSite: 3})
	r.SetNow(registryBase)

	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "shop.example", Version: "v1", Selectors: selectorList(3)}); !errors.Is(err, impl.ErrSelectorLimit) {
		t.Fatalf("selector limit error = %v, want ErrSelectorLimit", err)
	}
	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "shop.example", Version: "v1", Selectors: selectorList(2)}); err != nil {
		t.Fatalf("CreateTemplate at selector limit failed: %v", err)
	}
}

func TestCreateTemplateEnforcesVersionLimit(t *testing.T) {
	r := impl.NewExtractionTemplateRegistry(impl.RegistryConfig{MaxVersionsPerSite: 2, MaxSelectors: 4})
	r.SetNow(registryBase)

	mustTemplate(t, r, "shop.example", "v1")
	mustTemplate(t, r, "shop.example", "v2")
	if _, err := r.CreateTemplate(impl.TemplateSpec{Site: "shop.example", Version: "v3", Selectors: selectorList(1)}); !errors.Is(err, impl.ErrVersionLimit) {
		t.Fatalf("version limit error = %v, want ErrVersionLimit", err)
	}
	versions, err := r.Query("shop.example")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("versions after limit error = %d, want 2", len(versions))
	}
}

func TestCreateTemplateStartsDraft(t *testing.T) {
	r := newRegistry(t)
	tpl := mustTemplate(t, r, "shop.example", "v1")

	if tpl.Site != "shop.example" || tpl.Version != "v1" {
		t.Fatalf("template identity = %q/%q", tpl.Site, tpl.Version)
	}
	if tpl.State != impl.TemplateDraft {
		t.Fatalf("fresh state = %q, want %q", tpl.State, impl.TemplateDraft)
	}
	if len(tpl.Selectors) != 2 || tpl.Selectors[0].Name != "field-0" || !tpl.Selectors[0].Required {
		t.Fatalf("selectors = %+v", tpl.Selectors)
	}
	if !tpl.CreatedAt.Equal(registryBase) {
		t.Fatalf("CreatedAt = %v, want %v", tpl.CreatedAt, registryBase)
	}
	second := mustTemplate(t, r, "shop.example", "v2")
	if second.CreatedOrder <= tpl.CreatedOrder {
		t.Fatalf("creation order v2=%d v1=%d, want increasing", second.CreatedOrder, tpl.CreatedOrder)
	}
}

func TestPublishOnlyFromDraft(t *testing.T) {
	r := newRegistry(t)
	mustTemplate(t, r, "shop.example", "v1")

	if err := r.Publish("shop.example", "v1"); err != nil {
		t.Fatalf("first Publish failed: %v", err)
	}
	if err := r.Publish("shop.example", "v1"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second Publish error = %v, want ErrInvalidState", err)
	}
	if err := r.Publish("shop.example", "v9"); !errors.Is(err, impl.ErrVersionNotFound) {
		t.Fatalf("unknown Publish error = %v, want ErrVersionNotFound", err)
	}
	versions, err := r.Query("shop.example")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(versions) != 1 || versions[0].State != impl.TemplateCanary {
		t.Fatalf("state after publish = %+v", versions)
	}
}

func TestCanaryRecordsResult(t *testing.T) {
	r := newRegistry(t)
	mustTemplate(t, r, "shop.example", "v1")
	if err := r.Publish("shop.example", "v1"); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}

	run, err := r.Canary("shop.example", "v1", 40, 0.97, 0.02)
	if err != nil {
		t.Fatalf("Canary failed: %v", err)
	}
	if run.Version != "v1" || run.TrafficPercent != 40 || run.HitRate != 0.97 || run.MissingRate != 0.02 {
		t.Fatalf("canary run = %+v", run)
	}
	if !run.Passed {
		t.Fatalf("canary run should pass: %+v", run)
	}
	if !run.RecordedAt.Equal(registryBase) {
		t.Fatalf("RecordedAt = %v, want %v", run.RecordedAt, registryBase)
	}
	versions, err := r.Query("shop.example")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(versions) != 1 || versions[0].LastCanary.TrafficPercent != 40 || !versions[0].CanaryPassed {
		t.Fatalf("template after canary = %+v", versions)
	}
}

func TestCanaryRejectsInvalidInput(t *testing.T) {
	r := newRegistry(t)
	mustTemplate(t, r, "shop.example", "v1")
	mustTemplate(t, r, "shop.example", "v2")
	if err := r.Publish("shop.example", "v1"); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}

	if _, err := r.Canary("shop.example", "v9", 50, 0.95, 0.01); !errors.Is(err, impl.ErrVersionNotFound) {
		t.Fatalf("unknown canary error = %v, want ErrVersionNotFound", err)
	}
	if _, err := r.Canary("shop.example", "v1", 0, 0.95, 0.01); !errors.Is(err, impl.ErrInvalidTraffic) {
		t.Fatalf("zero traffic error = %v, want ErrInvalidTraffic", err)
	}
	if _, err := r.Canary("shop.example", "v1", 101, 0.95, 0.01); !errors.Is(err, impl.ErrInvalidTraffic) {
		t.Fatalf("traffic over hundred error = %v, want ErrInvalidTraffic", err)
	}
	if _, err := r.Canary("shop.example", "v1", 50, 1.20, 0.01); !errors.Is(err, impl.ErrInvalidRate) {
		t.Fatalf("invalid hit rate error = %v, want ErrInvalidRate", err)
	}
	if _, err := r.Canary("shop.example", "v2", 50, 0.95, 0.01); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("canary on draft error = %v, want ErrInvalidState", err)
	}
}

func TestValidateRequiresCanaryRun(t *testing.T) {
	r := newRegistry(t)
	mustTemplate(t, r, "shop.example", "v1")

	ok, err := r.Validate("shop.example", "v1")
	if !errors.Is(err, impl.ErrInvalidState) || ok {
		t.Fatalf("validate draft = (%v,%v), want (false, ErrInvalidState)", ok, err)
	}
	if err := r.Publish("shop.example", "v1"); err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	ok, err = r.Validate("shop.example", "v1")
	if err != nil || ok {
		t.Fatalf("validate without run = (%v,%v), want (false,nil)", ok, err)
	}
	run, err := r.Canary("shop.example", "v1", 10, 0.99, 0.0)
	if err != nil {
		t.Fatalf("Canary failed: %v", err)
	}
	if run.Passed {
		t.Fatalf("canary below traffic floor passed: %+v", run)
	}
	ok, err = r.Validate("shop.example", "v1")
	if err != nil || ok {
		t.Fatalf("validate below floor = (%v,%v), want (false,nil)", ok, err)
	}
	if _, err := r.Canary("shop.example", "v1", 50, 0.95, 0.01); err != nil {
		t.Fatalf("passing Canary failed: %v", err)
	}
	ok, err = r.Validate("shop.example", "v1")
	if err != nil || !ok {
		t.Fatalf("validate passing run = (%v,%v), want (true,nil)", ok, err)
	}
}

func TestActivateRejectsDraft(t *testing.T) {
	r := newRegistry(t)
	mustTemplate(t, r, "shop.example", "v1")

	if err := r.Activate("shop.example", "v1", "", false); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("activate draft error = %v, want ErrInvalidState", err)
	}
	if err := r.Activate("shop.example", "v9", "", false); !errors.Is(err, impl.ErrVersionNotFound) {
		t.Fatalf("activate unknown error = %v, want ErrVersionNotFound", err)
	}
}

func TestActivateSwitchesActiveVersion(t *testing.T) {
	r := newRegistry(t)
	mustActive(t, r, "shop.example", "v1")

	active, err := r.Resolve("shop.example")
	if err != nil {
		t.Fatalf("Resolve after activation failed: %v", err)
	}
	if active.Version != "v1" || active.State != impl.TemplateActive {
		t.Fatalf("active template = %+v", active)
	}

	mustTemplate(t, r, "shop.example", "v2")
	mustVerified(t, r, "shop.example", "v2")
	if err := r.Activate("shop.example", "v2", "", false); err != nil {
		t.Fatalf("Activate v2 failed: %v", err)
	}
	active, err = r.Resolve("shop.example")
	if err != nil {
		t.Fatalf("Resolve v2 failed: %v", err)
	}
	if active.Version != "v2" {
		t.Fatalf("active version = %q, want v2", active.Version)
	}
	versions, err := r.Query("shop.example")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	states := map[string]string{}
	for _, v := range versions {
		states[v.Version] = v.State
	}
	if states["v1"] != impl.TemplateRetired {
		t.Fatalf("v1 state = %q, want %q", states["v1"], impl.TemplateRetired)
	}
	if states["v2"] != impl.TemplateActive {
		t.Fatalf("v2 state = %q, want %q", states["v2"], impl.TemplateActive)
	}
	if err := r.Activate("shop.example", "v2", "", false); err != nil {
		t.Fatalf("idempotent Activate failed: %v", err)
	}
}

func TestRollbackGuardErrors(t *testing.T) {
	r := newRegistry(t)
	mustActive(t, r, "shop.example", "v1")

	if _, err := r.Rollback("shop.example", "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank rollback reason error = %v, want ErrReasonRequired", err)
	}
	if _, err := r.Rollback("shop.example", "restore previous"); !errors.Is(err, impl.ErrNoRollbackTarget) {
		t.Fatalf("rollback without target error = %v, want ErrNoRollbackTarget", err)
	}
	if _, err := r.Rollback("missing.example", "restore previous"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("rollback unknown site error = %v, want ErrSiteNotFound", err)
	}
}

func TestQueryListsVersionsInCreationOrder(t *testing.T) {
	r := newRegistry(t)
	mustTemplate(t, r, "shop.example", "v1")
	mustTemplate(t, r, "shop.example", "v3")
	mustTemplate(t, r, "shop.example", "v2")

	versions, err := r.Query("shop.example")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(versions) != 3 {
		t.Fatalf("version count = %d, want 3", len(versions))
	}
	want := []string{"v1", "v3", "v2"}
	for i, version := range want {
		if versions[i].Version != version {
			t.Fatalf("versions[%d] = %q, want %q", i, versions[i].Version, version)
		}
		if versions[i].State != impl.TemplateDraft {
			t.Fatalf("versions[%d] state = %q, want draft", i, versions[i].State)
		}
	}
	if _, err := r.Query("missing.example"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("query unknown site error = %v, want ErrSiteNotFound", err)
	}
}

func TestSnapshotRestoreKeepsActivePointer(t *testing.T) {
	r := newRegistry(t)
	mustActive(t, r, "shop.example", "v1")

	snapshot, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snapshot) == 0 {
		t.Fatalf("snapshot payload is empty")
	}

	mustActive(t, r, "shop.example", "v2")
	if active, err := r.Resolve("shop.example"); err != nil || active.Version != "v2" {
		t.Fatalf("active before restore = (%q,%v), want v2", active.Version, err)
	}

	if err := r.Restore(snapshot); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	active, err := r.Resolve("shop.example")
	if err != nil {
		t.Fatalf("Resolve after restore failed: %v", err)
	}
	if active.Version != "v1" || active.State != impl.TemplateActive {
		t.Fatalf("active after restore = %+v, want v1 active", active)
	}
	versions, err := r.Query("shop.example")
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if len(versions) != 1 {
		t.Fatalf("versions after restore = %d, want 1", len(versions))
	}
	if err := r.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
	active, err = r.Resolve("shop.example")
	if err != nil || active.Version != "v1" {
		t.Fatalf("active after failed restore = (%q,%v), want v1", active.Version, err)
	}
}
