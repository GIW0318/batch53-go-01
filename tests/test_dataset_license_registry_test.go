package task

import (
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other2-04"
)

var dsNow = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

func newRegistry(cfg impl.RegistryConfig) *impl.DatasetLicenseRegistry {
	r := impl.NewDatasetLicenseRegistry(cfg)
	r.SetNow(dsNow)
	return r
}

func mustDataset(t *testing.T, r *impl.DatasetLicenseRegistry, tenant, id, version string) impl.Dataset {
	t.Helper()
	ds, err := r.RegisterDataset(tenant, impl.DatasetSpec{ID: id, Name: "corpus", Version: version})
	if err != nil {
		t.Fatalf("RegisterDataset(%s,%s,%s) failed: %v", tenant, id, version, err)
	}
	return ds
}

func baseTerms() impl.LicenseTerms {
	return impl.LicenseTerms{
		Type:                "internal-use",
		AllowedPurposes:     []string{"research", "training"},
		Redistribution:      true,
		AttributionRequired: true,
		ValidFrom:           dsNow.Add(-24 * time.Hour),
		ValidUntil:          dsNow.Add(24 * time.Hour),
		Territories:         []string{"SG", "MY"},
	}
}

func mustBind(t *testing.T, r *impl.DatasetLicenseRegistry, tenant, id, version string, terms impl.LicenseTerms) impl.License {
	t.Helper()
	lic, err := r.BindLicense(tenant, id, version, terms)
	if err != nil {
		t.Fatalf("BindLicense(%s,%s,%s) failed: %v", tenant, id, version, err)
	}
	return lic
}

func mustUse(t *testing.T, r *impl.DatasetLicenseRegistry, tenant string, req impl.UseRequest) impl.Grant {
	t.Helper()
	grant, err := r.ApplyUse(tenant, req)
	if err != nil {
		t.Fatalf("ApplyUse(%s,%s,%s) failed: %v", tenant, req.DatasetID, req.Purpose, err)
	}
	return grant
}

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func TestRegisterDatasetRejectsBlankFields(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	if _, err := r.RegisterDataset("  ", impl.DatasetSpec{ID: "ds-1", Version: "v1"}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := r.RegisterDataset("tenant-a", impl.DatasetSpec{Version: "v1"}); !errors.Is(err, impl.ErrInvalidDataset) {
		t.Fatalf("blank dataset id error = %v, want ErrInvalidDataset", err)
	}
	if _, err := r.RegisterDataset("tenant-a", impl.DatasetSpec{ID: "ds-1"}); !errors.Is(err, impl.ErrInvalidDataset) {
		t.Fatalf("blank version error = %v, want ErrInvalidDataset", err)
	}
}

func TestRegisterDatasetRejectsDuplicateVersion(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	if _, err := r.RegisterDataset("tenant-a", impl.DatasetSpec{ID: "ds-1", Name: "corpus", Version: "v1"}); !errors.Is(err, impl.ErrDuplicateDataset) {
		t.Fatalf("duplicate version error = %v, want ErrDuplicateDataset", err)
	}
	if _, ok := r.DatasetOf("tenant-a", "ds-1", "v1"); !ok {
		t.Fatal("existing dataset dropped after duplicate rejection")
	}
}

func TestDatasetCapacityRejectsNewRegistration(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{MaxDatasetsPerTenant: 1, MaxDerivationDepth: 3})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	if _, err := r.RegisterDataset("tenant-a", impl.DatasetSpec{ID: "ds-2", Name: "other", Version: "v1"}); !errors.Is(err, impl.ErrDatasetCapacity) {
		t.Fatalf("over capacity error = %v, want ErrDatasetCapacity", err)
	}
	if _, ok := r.DatasetOf("tenant-a", "ds-1", "v1"); !ok {
		t.Fatal("existing dataset dropped after capacity rejection")
	}
}

func TestBindLicenseRequiresDataset(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	if _, err := r.BindLicense("tenant-a", "ds-missing", "v1", baseTerms()); !errors.Is(err, impl.ErrDatasetNotFound) {
		t.Fatalf("missing dataset error = %v, want ErrDatasetNotFound", err)
	}
}

func TestApplyUseRequiresBoundLicense(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	_, err := r.ApplyUse("tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})
	if !errors.Is(err, impl.ErrLicenseMissing) {
		t.Fatalf("unbound license error = %v, want ErrLicenseMissing", err)
	}
}

func TestApplyUseRejectsPurposeNotAllowed(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	mustBind(t, r, "tenant-a", "ds-1", "v1", baseTerms())
	_, err := r.ApplyUse("tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "marketing", Territory: "SG", At: dsNow,
	})
	if !errors.Is(err, impl.ErrPurposeNotAllowed) {
		t.Fatalf("purpose error = %v, want ErrPurposeNotAllowed", err)
	}
}

func TestApplyUseRejectsTerritoryNotAllowed(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	mustBind(t, r, "tenant-a", "ds-1", "v1", baseTerms())
	_, err := r.ApplyUse("tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "US", At: dsNow,
	})
	if !errors.Is(err, impl.ErrTerritoryNotAllowed) {
		t.Fatalf("territory error = %v, want ErrTerritoryNotAllowed", err)
	}
}

func TestApplyUseRejectsExpiredLicense(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	terms := baseTerms()
	terms.ValidFrom = dsNow.Add(-48 * time.Hour)
	terms.ValidUntil = dsNow.Add(-time.Hour)
	mustBind(t, r, "tenant-a", "ds-1", "v1", terms)
	_, err := r.ApplyUse("tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})
	if !errors.Is(err, impl.ErrLicenseExpired) {
		t.Fatalf("expired license error = %v, want ErrLicenseExpired", err)
	}
}

func TestApplyUseRejectsRedistributionWithoutRight(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	terms := baseTerms()
	terms.Redistribution = false
	mustBind(t, r, "tenant-a", "ds-1", "v1", terms)
	_, err := r.ApplyUse("tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
		Redistribute: true, AttributionOffered: true,
	})
	if !errors.Is(err, impl.ErrRedistributionDenied) {
		t.Fatalf("redistribution error = %v, want ErrRedistributionDenied", err)
	}
}

func TestRedistributionRequiresAttribution(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	mustBind(t, r, "tenant-a", "ds-1", "v1", baseTerms())
	_, err := r.ApplyUse("tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
		Redistribute: true, AttributionOffered: false,
	})
	if !errors.Is(err, impl.ErrAttributionRequired) {
		t.Fatalf("attribution error = %v, want ErrAttributionRequired", err)
	}
}

func TestDerivativeInheritsStrictestTerms(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	base := baseTerms()
	mustBind(t, r, "tenant-a", "ds-1", "v1", base)
	parent := mustUse(t, r, "tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})

	derived, err := r.RegisterDerivative("tenant-a", impl.DerivativeRequest{
		ChildID: "ds-child", Version: "v1", Name: "derived corpus", ParentGrants: []string{parent.ID},
	})
	if err != nil {
		t.Fatalf("RegisterDerivative failed: %v", err)
	}
	if derived.Depth != 1 {
		t.Fatalf("derivative depth = %d, want 1", derived.Depth)
	}
	if got := sortedCopy(derived.Terms.AllowedPurposes); len(got) != 2 || got[0] != "research" || got[1] != "training" {
		t.Fatalf("derived purposes = %v, want [research training]", got)
	}
	if !derived.Terms.Redistribution || !derived.Terms.AttributionRequired {
		t.Fatalf("derived obligations = %+v, want redistribution and attribution", derived.Terms)
	}
	if !derived.Terms.ValidUntil.Equal(base.ValidUntil) {
		t.Fatalf("derived ValidUntil = %v, want %v", derived.Terms.ValidUntil, base.ValidUntil)
	}
	ds, ok := r.DatasetOf("tenant-a", "ds-child", "v1")
	if !ok || ds.Status != impl.DatasetDerived || ds.Depth != 1 {
		t.Fatalf("derived dataset = %+v ok=%v", ds, ok)
	}
	if _, ok := r.LicenseOf("tenant-a", "ds-child", "v1"); !ok {
		t.Fatal("derived dataset has no inherited license")
	}
}

func TestDerivationDepthLimit(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{MaxDatasetsPerTenant: 20, MaxDerivationDepth: 1})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	mustBind(t, r, "tenant-a", "ds-1", "v1", baseTerms())
	parent := mustUse(t, r, "tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})
	child, err := r.RegisterDerivative("tenant-a", impl.DerivativeRequest{
		ChildID: "ds-child-1", Version: "v1", Name: "first", ParentGrants: []string{parent.ID},
	})
	if err != nil {
		t.Fatalf("RegisterDerivative(first) failed: %v", err)
	}
	if child.Depth != 1 {
		t.Fatalf("first derivative depth = %d, want 1", child.Depth)
	}

	childGrant := mustUse(t, r, "tenant-a", impl.UseRequest{
		DatasetID: "ds-child-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})
	if _, err := r.RegisterDerivative("tenant-a", impl.DerivativeRequest{
		ChildID: "ds-child-2", Version: "v1", Name: "second", ParentGrants: []string{childGrant.ID},
	}); !errors.Is(err, impl.ErrDerivationDepth) {
		t.Fatalf("over depth error = %v, want ErrDerivationDepth", err)
	}
}

func TestRevokeBlocksNewUse(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	mustBind(t, r, "tenant-a", "ds-1", "v1", baseTerms())
	mustUse(t, r, "tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})

	if err := r.RevokeLicense("tenant-a", "ds-1", "v1", "licensor recall"); err != nil {
		t.Fatalf("RevokeLicense failed: %v", err)
	}
	_, err := r.ApplyUse("tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})
	if !errors.Is(err, impl.ErrLicenseRevoked) {
		t.Fatalf("use after revoke error = %v, want ErrLicenseRevoked", err)
	}
	lic, ok := r.LicenseOf("tenant-a", "ds-1", "v1")
	if !ok || lic.Status != impl.LicenseRevoke {
		t.Fatalf("license after revoke = %+v ok=%v", lic, ok)
	}
}

func TestConcurrentUseSameLicenseVersion(t *testing.T) {
	r := newRegistry(impl.RegistryConfig{})

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	mustBind(t, r, "tenant-a", "ds-1", "v1", baseTerms())

	const workers = 8
	grants := make([]impl.Grant, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			grants[i], errs[i] = r.ApplyUse("tenant-a", impl.UseRequest{
				DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
			})
		}(i)
	}
	wg.Wait()

	seen := map[string]bool{}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if grants[i].LicenseVersion != 1 {
			t.Fatalf("worker %d license version = %d, want 1", i, grants[i].LicenseVersion)
		}
		if grants[i].ID == "" || seen[grants[i].ID] {
			t.Fatalf("worker %d grant id = %q duplicated=%v", i, grants[i].ID, seen[grants[i].ID])
		}
		seen[grants[i].ID] = true
	}
	stored := r.Grants("tenant-a", "ds-1", "v1")
	if len(stored) != workers {
		t.Fatalf("stored grants = %d, want %d", len(stored), workers)
	}
}

func TestSnapshotRestoreKeepsLicenseAndDerivative(t *testing.T) {
	cfg := impl.RegistryConfig{MaxDatasetsPerTenant: 10, MaxDerivationDepth: 3}
	r := newRegistry(cfg)

	mustDataset(t, r, "tenant-a", "ds-1", "v1")
	mustBind(t, r, "tenant-a", "ds-1", "v1", baseTerms())
	parent := mustUse(t, r, "tenant-a", impl.UseRequest{
		DatasetID: "ds-1", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})
	if _, err := r.RegisterDerivative("tenant-a", impl.DerivativeRequest{
		ChildID: "ds-child", Version: "v1", Name: "derived", ParentGrants: []string{parent.ID},
	}); err != nil {
		t.Fatalf("RegisterDerivative failed: %v", err)
	}

	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newRegistry(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	lic, ok := restored.LicenseOf("tenant-a", "ds-1", "v1")
	if !ok || lic.Status != impl.LicenseActive {
		t.Fatalf("restored license = %+v ok=%v", lic, ok)
	}
	ds, ok := restored.DatasetOf("tenant-a", "ds-child", "v1")
	if !ok || ds.Status != impl.DatasetDerived || ds.Depth != 1 {
		t.Fatalf("restored derivative dataset = %+v ok=%v", ds, ok)
	}
	if got := len(restored.Grants("tenant-a", "ds-1", "v1")); got != 1 {
		t.Fatalf("restored grants = %d, want 1", got)
	}
	childGrant := mustUse(t, restored, "tenant-a", impl.UseRequest{
		DatasetID: "ds-child", Version: "v1", Purpose: "research", Territory: "SG", At: dsNow,
	})
	if childGrant.LicenseVersion != 1 {
		t.Fatalf("restored child license version = %d, want 1", childGrant.LicenseVersion)
	}
}
