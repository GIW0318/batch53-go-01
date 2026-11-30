package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other2-02"
)

var vendorNow = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func newLedger(cfg impl.LedgerConfig) *impl.VendorAssuranceLedger {
	l := impl.NewVendorAssuranceLedger(cfg)
	l.SetNow(vendorNow)
	return l
}

func mustVendor(t *testing.T, l *impl.VendorAssuranceLedger, tenant, id string) impl.Vendor {
	t.Helper()
	v, err := l.RegisterVendor(tenant, impl.VendorSpec{ID: id, Name: "parts supplier"})
	if err != nil {
		t.Fatalf("RegisterVendor(%s,%s) failed: %v", tenant, id, err)
	}
	return v
}

func mustEvidence(t *testing.T, l *impl.VendorAssuranceLedger, tenant, vendorID string, ev impl.Evidence) impl.Evidence {
	t.Helper()
	got, err := l.SubmitEvidence(tenant, vendorID, ev)
	if err != nil {
		t.Fatalf("SubmitEvidence(%s,%s,%s) failed: %v", tenant, vendorID, ev.ID, err)
	}
	return got
}

func mustAssess(t *testing.T, l *impl.VendorAssuranceLedger, tenant, vendorID string) impl.Assessment {
	t.Helper()
	a, err := l.Assess(tenant, vendorID)
	if err != nil {
		t.Fatalf("Assess(%s,%s) failed: %v", tenant, vendorID, err)
	}
	return a
}

func TestRegisterVendorRejectsBlankTenantOrID(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	if _, err := l.RegisterVendor("  ", impl.VendorSpec{ID: "vendor-1"}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := l.RegisterVendor("tenant-a", impl.VendorSpec{Name: "supplier"}); !errors.Is(err, impl.ErrInvalidVendor) {
		t.Fatalf("blank vendor id error = %v, want ErrInvalidVendor", err)
	}
}

func TestRegisterVendorRejectsDuplicateAndBindsDefaults(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	v := mustVendor(t, l, "tenant-a", "vendor-1")
	if v.Tenant != "tenant-a" || v.ID != "vendor-1" || v.Name != "parts supplier" {
		t.Fatalf("vendor binding = %+v", v)
	}
	if v.Status != impl.VendorRegistered {
		t.Fatalf("vendor defaults = status %q, want %q", v.Status, impl.VendorRegistered)
	}
	if v.ConclusionVersion != 0 || v.Conclusion != impl.ConclusionNone {
		t.Fatalf("vendor conclusion defaults = %+v", v)
	}
	if _, err := l.RegisterVendor("tenant-a", impl.VendorSpec{ID: "vendor-1"}); !errors.Is(err, impl.ErrDuplicateVendor) {
		t.Fatalf("duplicate vendor error = %v, want ErrDuplicateVendor", err)
	}
}

func TestVendorCapacityRejectsNewRegistration(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxVendorsPerTenant: 1, MaxEvidencePerVendor: 5, MaxSubcontractorDepth: 3})

	mustVendor(t, l, "tenant-a", "vendor-1")
	if _, err := l.RegisterVendor("tenant-a", impl.VendorSpec{ID: "vendor-2"}); !errors.Is(err, impl.ErrVendorCapacity) {
		t.Fatalf("over capacity error = %v, want ErrVendorCapacity", err)
	}
	if _, ok := l.Vendor("tenant-a", "vendor-1"); !ok {
		t.Fatal("existing vendor dropped after capacity rejection")
	}
}

func TestSetTierRejectsInvalidTier(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	if err := l.SetTier("tenant-a", "vendor-1", impl.Tier(9)); !errors.Is(err, impl.ErrInvalidTier) {
		t.Fatalf("invalid tier error = %v, want ErrInvalidTier", err)
	}
	if err := l.SetTier("tenant-a", "vendor-1", impl.TierHigh); err != nil {
		t.Fatalf("SetTier(TierHigh) failed: %v", err)
	}
	v, ok := l.Vendor("tenant-a", "vendor-1")
	if !ok || v.Tier != impl.TierHigh {
		t.Fatalf("vendor tier = %d ok=%v, want %d", v.Tier, ok, impl.TierHigh)
	}
}

func TestSubmitEvidenceRejectsUnknownVendorAndBadGrade(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	if _, err := l.SubmitEvidence("tenant-a", "vendor-missing", impl.Evidence{ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong}); !errors.Is(err, impl.ErrVendorNotFound) {
		t.Fatalf("unknown vendor error = %v, want ErrVendorNotFound", err)
	}
	mustVendor(t, l, "tenant-a", "vendor-1")
	if _, err := l.SubmitEvidence("tenant-a", "vendor-1", impl.Evidence{ID: "ev-1", Kind: "audit", Grade: impl.EvidenceGrade("bogus")}); !errors.Is(err, impl.ErrInvalidEvidence) {
		t.Fatalf("bad grade error = %v, want ErrInvalidEvidence", err)
	}
}

func TestEvidenceCapacityRejectsNewEvidence(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxVendorsPerTenant: 5, MaxEvidencePerVendor: 2, MaxSubcontractorDepth: 3})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong})
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{ID: "ev-2", Kind: "scan", Grade: impl.GradePartial})
	if _, err := l.SubmitEvidence("tenant-a", "vendor-1", impl.Evidence{ID: "ev-3", Kind: "pen-test", Grade: impl.GradeWeak}); !errors.Is(err, impl.ErrEvidenceCapacity) {
		t.Fatalf("over evidence capacity error = %v, want ErrEvidenceCapacity", err)
	}

	a := mustAssess(t, l, "tenant-a", "vendor-1")
	if a.Conclusion != impl.ConclusionConditional || a.WeakestEvidence != "ev-2" {
		t.Fatalf("assessment after capacity rejection = %+v, want conditional driven by ev-2", a)
	}
}

func TestAssessUsesWeakestEvidence(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{ID: "ev-strong", Kind: "audit", Grade: impl.GradeStrong})
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{ID: "ev-partial", Kind: "scan", Grade: impl.GradePartial})
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{ID: "ev-weak", Kind: "pen-test", Grade: impl.GradeWeak})

	a := mustAssess(t, l, "tenant-a", "vendor-1")
	if a.Conclusion != impl.ConclusionFail {
		t.Fatalf("conclusion = %q, want %q", a.Conclusion, impl.ConclusionFail)
	}
	if a.WeakestEvidence != "ev-weak" {
		t.Fatalf("weakest evidence = %q, want ev-weak", a.WeakestEvidence)
	}
	if a.Version != 1 {
		t.Fatalf("assessment version = %d, want 1", a.Version)
	}
}

func TestAssessmentVersionIncrementsOnConclusionChange(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{ID: "ev-strong", Kind: "audit", Grade: impl.GradeStrong})

	first := mustAssess(t, l, "tenant-a", "vendor-1")
	if first.Conclusion != impl.ConclusionPass || first.Version != 1 {
		t.Fatalf("first assessment = %+v, want pass version 1", first)
	}
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{ID: "ev-weak", Kind: "pen-test", Grade: impl.GradeWeak})

	second := mustAssess(t, l, "tenant-a", "vendor-1")
	if second.Conclusion != impl.ConclusionFail || second.Version != 2 {
		t.Fatalf("second assessment = %+v, want fail version 2", second)
	}
	v, ok := l.Vendor("tenant-a", "vendor-1")
	if !ok || v.ConclusionVersion != 2 || v.Status != impl.VendorRejected {
		t.Fatalf("vendor after downgrade = %+v ok=%v", v, ok)
	}
}

func TestApprovedVendorAllowsProcurement(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{
		ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong, ExpiresAt: vendorNow.Add(24 * time.Hour),
	})
	mustAssess(t, l, "tenant-a", "vendor-1")

	allowed, err := l.ProcurementAllowed("tenant-a", "vendor-1", vendorNow)
	if err != nil {
		t.Fatalf("ProcurementAllowed failed: %v", err)
	}
	if !allowed {
		t.Fatal("approved vendor rejected for procurement")
	}
	status, err := l.VendorStatus("tenant-a", "vendor-1", vendorNow)
	if err != nil {
		t.Fatalf("VendorStatus failed: %v", err)
	}
	if status != impl.VendorApproved {
		t.Fatalf("vendor status = %q, want %q", status, impl.VendorApproved)
	}
}

func TestExpiredEvidenceBlocksNewProcurement(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{
		ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong, ExpiresAt: vendorNow.Add(time.Hour),
	})
	mustAssess(t, l, "tenant-a", "vendor-1")

	allowed, err := l.ProcurementAllowed("tenant-a", "vendor-1", vendorNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("ProcurementAllowed failed: %v", err)
	}
	if allowed {
		t.Fatal("expired evidence still allowed new procurement")
	}
	status, err := l.VendorStatus("tenant-a", "vendor-1", vendorNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("VendorStatus failed: %v", err)
	}
	if status != impl.VendorExpired {
		t.Fatalf("vendor status = %q, want %q", status, impl.VendorExpired)
	}
}

func TestExistingContractSurvivesEvidenceExpiry(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{
		ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong, ExpiresAt: vendorNow.Add(time.Hour),
	})
	mustAssess(t, l, "tenant-a", "vendor-1")

	contract, err := l.RegisterContract("tenant-a", "vendor-1", "contract-1")
	if err != nil {
		t.Fatalf("RegisterContract failed: %v", err)
	}
	if contract.Conclusion != impl.ConclusionPass || !contract.RegisteredAt.Equal(vendorNow) {
		t.Fatalf("contract = %+v, want pass at %v", contract, vendorNow)
	}

	allowed, err := l.ProcurementAllowed("tenant-a", "vendor-1", vendorNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("ProcurementAllowed failed: %v", err)
	}
	if allowed {
		t.Fatal("expired evidence allowed new procurement")
	}
	active, err := l.ContractActive("tenant-a", "contract-1", vendorNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("ContractActive failed: %v", err)
	}
	if !active {
		t.Fatal("registered contract dropped after evidence expiry")
	}
}

func TestSubcontractorDepthLimit(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxVendorsPerTenant: 5, MaxEvidencePerVendor: 5, MaxSubcontractorDepth: 2})

	mustVendor(t, l, "tenant-a", "vendor-1")
	first, err := l.RegisterSubcontractor("tenant-a", "vendor-1", impl.SubcontractorSpec{ID: "sub-1", Tier: impl.TierLow, Conclusion: impl.ConclusionPass})
	if err != nil {
		t.Fatalf("RegisterSubcontractor(sub-1) failed: %v", err)
	}
	if first.Depth != 1 {
		t.Fatalf("sub-1 depth = %d, want 1", first.Depth)
	}
	second, err := l.RegisterSubcontractor("tenant-a", "vendor-1", impl.SubcontractorSpec{ID: "sub-2", ParentID: "sub-1", Tier: impl.TierLow, Conclusion: impl.ConclusionPass})
	if err != nil {
		t.Fatalf("RegisterSubcontractor(sub-2) failed: %v", err)
	}
	if second.Depth != 2 {
		t.Fatalf("sub-2 depth = %d, want 2", second.Depth)
	}
	if _, err := l.RegisterSubcontractor("tenant-a", "vendor-1", impl.SubcontractorSpec{ID: "sub-3", ParentID: "sub-2", Tier: impl.TierLow, Conclusion: impl.ConclusionPass}); !errors.Is(err, impl.ErrSubcontractorDepth) {
		t.Fatalf("over depth error = %v, want ErrSubcontractorDepth", err)
	}
}

func TestDueForReassessmentListsExpiryAndChainChange(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{
		ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong, ExpiresAt: vendorNow.Add(time.Hour),
	})
	mustAssess(t, l, "tenant-a", "vendor-1")

	if due := l.DueForReassessment("tenant-a", vendorNow); len(due) != 0 {
		t.Fatalf("due right after assessment = %v, want none", due)
	}
	if _, err := l.RegisterSubcontractor("tenant-a", "vendor-1", impl.SubcontractorSpec{ID: "sub-1", Tier: impl.TierLow, Conclusion: impl.ConclusionPass}); err != nil {
		t.Fatalf("RegisterSubcontractor failed: %v", err)
	}
	due := l.DueForReassessment("tenant-a", vendorNow)
	if len(due) != 1 || due[0] != "vendor-1" {
		t.Fatalf("due after chain change = %v, want [vendor-1]", due)
	}

	mustAssess(t, l, "tenant-a", "vendor-1")
	if due := l.DueForReassessment("tenant-a", vendorNow); len(due) != 0 {
		t.Fatalf("due after reassessment = %v, want none", due)
	}
	due = l.DueForReassessment("tenant-a", vendorNow.Add(2*time.Hour))
	if len(due) != 1 || due[0] != "vendor-1" {
		t.Fatalf("due after evidence expiry = %v, want [vendor-1]", due)
	}
}

func TestConcurrentAssessKeepsSingleVersion(t *testing.T) {
	l := newLedger(impl.LedgerConfig{})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{
		ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong, ExpiresAt: vendorNow.Add(24 * time.Hour),
	})

	const workers = 8
	results := make([]impl.Assessment, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = l.Assess("tenant-a", "vendor-1")
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("Assess worker %d failed: %v", i, errs[i])
		}
		if results[i].Version != 1 || results[i].Conclusion != impl.ConclusionPass {
			t.Fatalf("worker %d assessment = %+v, want pass version 1", i, results[i])
		}
	}
	stored, ok := l.AssessmentOf("tenant-a", "vendor-1")
	if !ok || stored.Version != 1 {
		t.Fatalf("stored assessment = %+v ok=%v, want version 1", stored, ok)
	}
}

func TestSnapshotRestoreKeepsExpiryAndConclusionVersion(t *testing.T) {
	l := newLedger(impl.LedgerConfig{MaxVendorsPerTenant: 10, MaxEvidencePerVendor: 10, MaxSubcontractorDepth: 3})

	mustVendor(t, l, "tenant-a", "vendor-1")
	mustEvidence(t, l, "tenant-a", "vendor-1", impl.Evidence{
		ID: "ev-1", Kind: "audit", Grade: impl.GradeStrong, ExpiresAt: vendorNow.Add(time.Hour),
	})
	mustAssess(t, l, "tenant-a", "vendor-1")

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newLedger(impl.LedgerConfig{MaxVendorsPerTenant: 10, MaxEvidencePerVendor: 10, MaxSubcontractorDepth: 3})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stored, ok := restored.AssessmentOf("tenant-a", "vendor-1")
	if !ok || stored.Version != 1 || stored.Conclusion != impl.ConclusionPass {
		t.Fatalf("restored assessment = %+v ok=%v, want pass version 1", stored, ok)
	}
	allowed, err := restored.ProcurementAllowed("tenant-a", "vendor-1", vendorNow.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("ProcurementAllowed after restore failed: %v", err)
	}
	if allowed {
		t.Fatal("restored expiry did not block procurement")
	}
	due := restored.DueForReassessment("tenant-a", vendorNow.Add(2*time.Hour))
	if len(due) != 1 || due[0] != "vendor-1" {
		t.Fatalf("restored due list = %v, want [vendor-1]", due)
	}
}
