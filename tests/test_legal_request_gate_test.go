package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other2-03"
)

var legalNow = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)

func legalConfig() impl.RequestGateConfig {
	return impl.RequestGateConfig{
		AllowedAuthorities:   []string{"agency-a"},
		AllowedLegalBases:    []string{"warrant"},
		AllowedJurisdictions: []string{"SG"},
		MaxIdentifiers:       10,
		MaxTimeSpan:          72 * time.Hour,
		MaxPackageRecords:    10,
	}
}

func newLegalGate(cfg impl.RequestGateConfig) *impl.LegalRequestGate {
	g := impl.NewLegalRequestGate(cfg)
	g.SetNow(legalNow)
	return g
}

func baseSpec(id string) impl.RequestSpec {
	return impl.RequestSpec{
		ID:                     id,
		Authority:              "agency-a",
		LegalBasis:             "warrant",
		Jurisdiction:           "SG",
		StartAt:                legalNow.Add(-time.Hour),
		EndAt:                  legalNow,
		Identifiers:            []string{"id-1"},
		Fields:                 []string{"email"},
		AuthorizationExpiresAt: legalNow.Add(24 * time.Hour),
	}
}

func mustAccept(t *testing.T, g *impl.LegalRequestGate, spec impl.RequestSpec) impl.Request {
	t.Helper()
	req, err := g.AcceptRequest(spec)
	if err != nil {
		t.Fatalf("AcceptRequest(%s) failed: %v", spec.ID, err)
	}
	return req
}

func mustVerify(t *testing.T, g *impl.LegalRequestGate, id string) impl.Verification {
	t.Helper()
	v, err := g.VerifyAuthorization(id)
	if err != nil {
		t.Fatalf("VerifyAuthorization(%s) failed: %v", id, err)
	}
	return v
}

func mustApprove(t *testing.T, g *impl.LegalRequestGate, id string) impl.Request {
	t.Helper()
	req, err := g.Approve(id, "reviewer-1")
	if err != nil {
		t.Fatalf("Approve(%s) failed: %v", id, err)
	}
	return req
}

func TestAcceptRequestRejectsBlankFields(t *testing.T) {
	g := newLegalGate(legalConfig())

	spec := baseSpec("req-1")
	spec.ID = "  "
	if _, err := g.AcceptRequest(spec); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank id error = %v, want ErrInvalidRequest", err)
	}
	spec = baseSpec("req-1")
	spec.Authority = ""
	if _, err := g.AcceptRequest(spec); !errors.Is(err, impl.ErrInvalidAuthority) {
		t.Fatalf("blank authority error = %v, want ErrInvalidAuthority", err)
	}
	spec = baseSpec("req-1")
	spec.LegalBasis = ""
	if _, err := g.AcceptRequest(spec); !errors.Is(err, impl.ErrInvalidLegalBasis) {
		t.Fatalf("blank legal basis error = %v, want ErrInvalidLegalBasis", err)
	}
	spec = baseSpec("req-1")
	spec.Jurisdiction = ""
	if _, err := g.AcceptRequest(spec); !errors.Is(err, impl.ErrInvalidJurisdiction) {
		t.Fatalf("blank jurisdiction error = %v, want ErrInvalidJurisdiction", err)
	}
}

func TestAcceptRequestRejectsInvalidTimeRange(t *testing.T) {
	g := newLegalGate(legalConfig())

	spec := baseSpec("req-1")
	spec.EndAt = spec.StartAt
	if _, err := g.AcceptRequest(spec); !errors.Is(err, impl.ErrInvalidTimeRange) {
		t.Fatalf("zero span error = %v, want ErrInvalidTimeRange", err)
	}
	spec = baseSpec("req-1")
	spec.EndAt = spec.StartAt.Add(-time.Minute)
	if _, err := g.AcceptRequest(spec); !errors.Is(err, impl.ErrInvalidTimeRange) {
		t.Fatalf("inverted span error = %v, want ErrInvalidTimeRange", err)
	}
}

func TestAcceptRequestDeduplicatesSameID(t *testing.T) {
	g := newLegalGate(legalConfig())

	first := mustAccept(t, g, baseSpec("req-1"))
	if first.Duplicate {
		t.Fatal("first submission marked duplicate")
	}
	second := mustAccept(t, g, baseSpec("req-1"))
	if !second.Duplicate || second.ID != "req-1" {
		t.Fatalf("second submission = %+v, want duplicate req-1", second)
	}
	if got := g.Requests(); got != 1 {
		t.Fatalf("Requests = %d, want 1", got)
	}
}

func TestVerifyRejectsUnknownAuthority(t *testing.T) {
	g := newLegalGate(legalConfig())

	spec := baseSpec("req-1")
	spec.Authority = "agency-x"
	mustAccept(t, g, spec)

	if _, err := g.VerifyAuthorization("req-1"); !errors.Is(err, impl.ErrInvalidAuthority) {
		t.Fatalf("unknown authority error = %v, want ErrInvalidAuthority", err)
	}
	req, ok := g.RequestOf("req-1")
	if !ok || req.Status == impl.RequestVerified {
		t.Fatalf("request after failed verification = %+v ok=%v", req, ok)
	}
}

func TestVerifyRejectsExpiredAuthorization(t *testing.T) {
	g := newLegalGate(legalConfig())

	spec := baseSpec("req-1")
	spec.AuthorizationExpiresAt = legalNow.Add(-time.Hour)
	mustAccept(t, g, spec)

	if _, err := g.VerifyAuthorization("req-1"); !errors.Is(err, impl.ErrAuthorizationExpired) {
		t.Fatalf("expired authorization error = %v, want ErrAuthorizationExpired", err)
	}
}

func TestApproveRequiresVerifiedAndApprover(t *testing.T) {
	g := newLegalGate(legalConfig())

	mustAccept(t, g, baseSpec("req-1"))
	if _, err := g.Approve("req-1", "reviewer-1"); !errors.Is(err, impl.ErrNotVerified) {
		t.Fatalf("approve before verify error = %v, want ErrNotVerified", err)
	}
	mustVerify(t, g, "req-1")
	if _, err := g.Approve("req-1", "  "); !errors.Is(err, impl.ErrInvalidApprover) {
		t.Fatalf("blank approver error = %v, want ErrInvalidApprover", err)
	}
	req := mustApprove(t, g, "req-1")
	if req.Status != impl.RequestApproved {
		t.Fatalf("approved request status = %q, want %q", req.Status, impl.RequestApproved)
	}
}

func TestAcceptRejectsTooManyIdentifiers(t *testing.T) {
	cfg := legalConfig()
	cfg.MaxIdentifiers = 2
	g := newLegalGate(cfg)

	spec := baseSpec("req-1")
	spec.Identifiers = []string{"id-1", "id-2", "id-3"}
	if _, err := g.AcceptRequest(spec); !errors.Is(err, impl.ErrScopeTooLarge) {
		t.Fatalf("too many identifiers error = %v, want ErrScopeTooLarge", err)
	}
	if got := g.Requests(); got != 0 {
		t.Fatalf("Requests after rejection = %d, want 0", got)
	}
}

func TestResolveScopeRejectsSpanOverLimit(t *testing.T) {
	cfg := legalConfig()
	cfg.MaxTimeSpan = 24 * time.Hour
	g := newLegalGate(cfg)

	spec := baseSpec("req-1")
	spec.StartAt = legalNow.Add(-48 * time.Hour)
	spec.EndAt = legalNow
	mustAccept(t, g, spec)
	mustVerify(t, g, "req-1")
	mustApprove(t, g, "req-1")

	if _, err := g.ResolveScope("req-1"); !errors.Is(err, impl.ErrScopeTooLarge) {
		t.Fatalf("oversized span error = %v, want ErrScopeTooLarge", err)
	}
}

func TestSubmitDeliveryMinimizesFields(t *testing.T) {
	g := newLegalGate(legalConfig())

	mustAccept(t, g, baseSpec("req-1"))
	mustVerify(t, g, "req-1")
	mustApprove(t, g, "req-1")

	records := []impl.Record{{
		Identifier: "id-1",
		SubjectID:  "person-1",
		At:         legalNow.Add(-30 * time.Minute),
		Fields:     map[string]string{"email": "a@example.test", "phone": "+65-0000"},
	}}
	pkg, err := g.SubmitDelivery("req-1", records)
	if err != nil {
		t.Fatalf("SubmitDelivery failed: %v", err)
	}
	if pkg.RequestID != "req-1" || pkg.Status != impl.PackagePrepared {
		t.Fatalf("package = %+v, want prepared for req-1", pkg)
	}
	if len(pkg.Records) != 1 {
		t.Fatalf("package record count = %d, want 1", len(pkg.Records))
	}
	fields := pkg.Records[0].Fields
	if len(fields) != 1 || fields["email"] != "a@example.test" {
		t.Fatalf("minimized fields = %v, want only email", fields)
	}
	if _, ok := fields["phone"]; ok {
		t.Fatalf("unrequested phone field leaked into package: %v", fields)
	}
	if _, ok := g.PackageOf("req-1"); !ok {
		t.Fatal("prepared package not stored")
	}
}

func TestSubmitDeliveryRejectsOutOfScopeRecord(t *testing.T) {
	g := newLegalGate(legalConfig())

	mustAccept(t, g, baseSpec("req-1"))
	mustVerify(t, g, "req-1")
	mustApprove(t, g, "req-1")

	wrongID := []impl.Record{{
		Identifier: "id-2",
		SubjectID:  "person-2",
		At:         legalNow.Add(-30 * time.Minute),
		Fields:     map[string]string{"email": "b@example.test"},
	}}
	if _, err := g.SubmitDelivery("req-1", wrongID); !errors.Is(err, impl.ErrOutOfScope) {
		t.Fatalf("foreign identifier error = %v, want ErrOutOfScope", err)
	}
	wrongTime := []impl.Record{{
		Identifier: "id-1",
		SubjectID:  "person-1",
		At:         legalNow.Add(-3 * time.Hour),
		Fields:     map[string]string{"email": "a@example.test"},
	}}
	if _, err := g.SubmitDelivery("req-1", wrongTime); !errors.Is(err, impl.ErrOutOfScope) {
		t.Fatalf("out of range timestamp error = %v, want ErrOutOfScope", err)
	}
	if _, ok := g.PackageOf("req-1"); ok {
		t.Fatal("half package stored after out of scope rejection")
	}
}

func TestSubmitDeliveryRejectsTooManyRecords(t *testing.T) {
	cfg := legalConfig()
	cfg.MaxPackageRecords = 1
	g := newLegalGate(cfg)

	mustAccept(t, g, baseSpec("req-1"))
	mustVerify(t, g, "req-1")
	mustApprove(t, g, "req-1")

	records := []impl.Record{
		{Identifier: "id-1", SubjectID: "person-1", At: legalNow.Add(-30 * time.Minute), Fields: map[string]string{"email": "a@example.test"}},
		{Identifier: "id-1", SubjectID: "person-1", At: legalNow.Add(-20 * time.Minute), Fields: map[string]string{"email": "a@example.test"}},
	}
	if _, err := g.SubmitDelivery("req-1", records); !errors.Is(err, impl.ErrPackageTooLarge) {
		t.Fatalf("oversized package error = %v, want ErrPackageTooLarge", err)
	}
	if _, ok := g.PackageOf("req-1"); ok {
		t.Fatal("oversized package was stored")
	}
	if _, err := g.Deliver("req-1"); !errors.Is(err, impl.ErrNoPackage) {
		t.Fatalf("Deliver without package error = %v, want ErrNoPackage", err)
	}
}

func TestDeliverRequiresPackageAndIsSingleShot(t *testing.T) {
	g := newLegalGate(legalConfig())

	mustAccept(t, g, baseSpec("req-1"))
	mustVerify(t, g, "req-1")
	mustApprove(t, g, "req-1")

	if _, err := g.Deliver("req-1"); !errors.Is(err, impl.ErrNoPackage) {
		t.Fatalf("Deliver before package error = %v, want ErrNoPackage", err)
	}
	records := []impl.Record{{
		Identifier: "id-1",
		SubjectID:  "person-1",
		At:         legalNow.Add(-30 * time.Minute),
		Fields:     map[string]string{"email": "a@example.test"},
	}}
	if _, err := g.SubmitDelivery("req-1", records); err != nil {
		t.Fatalf("SubmitDelivery failed: %v", err)
	}
	receipt, err := g.Deliver("req-1")
	if err != nil {
		t.Fatalf("Deliver failed: %v", err)
	}
	if receipt.RequestID != "req-1" || receipt.RecordCount != 1 || receipt.PackageID == "" {
		t.Fatalf("receipt = %+v, want req-1 with 1 record", receipt)
	}
	if _, err := g.Deliver("req-1"); !errors.Is(err, impl.ErrAlreadyDelivered) {
		t.Fatalf("second Deliver error = %v, want ErrAlreadyDelivered", err)
	}
	req, ok := g.RequestOf("req-1")
	if !ok || req.Status != impl.RequestDelivered {
		t.Fatalf("request after delivery = %+v ok=%v", req, ok)
	}
}

func TestNotificationBlockedDuringGag(t *testing.T) {
	g := newLegalGate(legalConfig())

	spec := baseSpec("req-1")
	spec.Gagged = true
	spec.GagUntil = legalNow.Add(time.Hour)
	mustAccept(t, g, spec)

	if _, err := g.RequestNotification("req-1", legalNow); !errors.Is(err, impl.ErrGagged) {
		t.Fatalf("notification during gag error = %v, want ErrGagged", err)
	}
}

func TestConcurrentApproveSingleWinner(t *testing.T) {
	g := newLegalGate(legalConfig())

	mustAccept(t, g, baseSpec("req-1"))
	mustVerify(t, g, "req-1")

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = g.Approve("req-1", "reviewer-"+string(rune('a'+i)))
		}(i)
	}
	wg.Wait()

	wins := 0
	for i := 0; i < workers; i++ {
		if errs[i] == nil {
			wins++
			continue
		}
		if !errors.Is(errs[i], impl.ErrAlreadyApproved) {
			t.Fatalf("worker %d error = %v, want ErrAlreadyApproved", i, errs[i])
		}
	}
	if wins != 1 {
		t.Fatalf("approval winners = %d, want 1", wins)
	}
	req, ok := g.RequestOf("req-1")
	if !ok || req.Status != impl.RequestApproved {
		t.Fatalf("request after concurrent approval = %+v ok=%v", req, ok)
	}
}

func TestSnapshotRestoreKeepsApprovedPackage(t *testing.T) {
	cfg := legalConfig()
	g := newLegalGate(cfg)

	mustAccept(t, g, baseSpec("req-1"))
	mustVerify(t, g, "req-1")
	mustApprove(t, g, "req-1")
	records := []impl.Record{{
		Identifier: "id-1",
		SubjectID:  "person-1",
		At:         legalNow.Add(-30 * time.Minute),
		Fields:     map[string]string{"email": "a@example.test", "phone": "+65-0000"},
	}}
	if _, err := g.SubmitDelivery("req-1", records); err != nil {
		t.Fatalf("SubmitDelivery failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newLegalGate(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	req, ok := restored.RequestOf("req-1")
	if !ok || req.Status != impl.RequestApproved {
		t.Fatalf("restored request = %+v ok=%v, want approved", req, ok)
	}
	pkg, ok := restored.PackageOf("req-1")
	if !ok || len(pkg.Records) != 1 || len(pkg.Records[0].Fields) != 1 {
		t.Fatalf("restored package = %+v ok=%v, want one minimized record", pkg, ok)
	}
	receipt, err := restored.Deliver("req-1")
	if err != nil {
		t.Fatalf("Deliver after restore failed: %v", err)
	}
	if receipt.RecordCount != 1 {
		t.Fatalf("restored receipt record count = %d, want 1", receipt.RecordCount)
	}
	stats, err := restored.Stats("req-1")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if !stats.Delivered || stats.Packages != 1 {
		t.Fatalf("restored stats = %+v, want delivered with one package", stats)
	}
}
