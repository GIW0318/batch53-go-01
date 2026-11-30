package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other2-05"
)

var intelNow = time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

func newBroker(cfg impl.BrokerConfig) *impl.IntelSharingBroker {
	b := impl.NewIntelSharingBroker(cfg)
	b.SetNow(intelNow)
	return b
}

func brokerConfig() impl.BrokerConfig {
	return impl.BrokerConfig{
		MaxRecipientsPerCircle: 20,
		MaxCopiesPerIntel:      20,
		PurgeDeadline:          24 * time.Hour,
	}
}

func mustCreateIntel(t *testing.T, b *impl.IntelSharingBroker, id string) impl.Intel {
	t.Helper()
	item, err := b.CreateIntel(impl.IntelSpec{
		ID:    id,
		Title: "beacon cluster",
		Payload: map[string]string{
			"email":   "analyst@example.test",
			"summary": "periodic beacon to update.example",
		},
		MaskedFields: []string{"email"},
	})
	if err != nil {
		t.Fatalf("CreateIntel(%s) failed: %v", id, err)
	}
	return item
}

func mustClassify(t *testing.T, b *impl.IntelSharingBroker, id string, level impl.Classification) impl.Intel {
	t.Helper()
	item, err := b.Classify(id, level)
	if err != nil {
		t.Fatalf("Classify(%s,%d) failed: %v", id, level, err)
	}
	return item
}

func mustAuthorize(t *testing.T, b *impl.IntelSharingBroker, circleID string, level impl.Classification, recipients []string) {
	t.Helper()
	if err := b.AuthorizeCircle(circleID, level, recipients); err != nil {
		t.Fatalf("AuthorizeCircle(%s) failed: %v", circleID, err)
	}
}

func mustDistribute(t *testing.T, b *impl.IntelSharingBroker, intelID, circleID string, recipients []string) []impl.Copy {
	t.Helper()
	copies, err := b.Distribute(intelID, circleID, recipients)
	if err != nil {
		t.Fatalf("Distribute(%s,%s,%v) failed: %v", intelID, circleID, recipients, err)
	}
	return copies
}

func TestCreateIntelRejectsBlankAndDuplicate(t *testing.T) {
	b := newBroker(brokerConfig())

	if _, err := b.CreateIntel(impl.IntelSpec{Title: "beacon"}); !errors.Is(err, impl.ErrInvalidIntel) {
		t.Fatalf("blank id error = %v, want ErrInvalidIntel", err)
	}
	if _, err := b.CreateIntel(impl.IntelSpec{ID: "intel-1"}); !errors.Is(err, impl.ErrInvalidIntel) {
		t.Fatalf("blank title error = %v, want ErrInvalidIntel", err)
	}
	mustCreateIntel(t, b, "intel-1")
	if _, err := b.CreateIntel(impl.IntelSpec{ID: "intel-1", Title: "beacon"}); !errors.Is(err, impl.ErrDuplicateIntel) {
		t.Fatalf("duplicate intel error = %v, want ErrDuplicateIntel", err)
	}
}

func TestClassifyRequiresDraftAndValidLevel(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	if _, err := b.Classify("intel-1", impl.ClassUnclassified); !errors.Is(err, impl.ErrInvalidClassification) {
		t.Fatalf("unclassified level error = %v, want ErrInvalidClassification", err)
	}
	if _, err := b.Classify("intel-1", impl.Classification(99)); !errors.Is(err, impl.ErrInvalidClassification) {
		t.Fatalf("out of range level error = %v, want ErrInvalidClassification", err)
	}
	item := mustClassify(t, b, "intel-1", impl.ClassConfidential)
	if item.Status != impl.IntelClassified || item.Level != impl.ClassConfidential {
		t.Fatalf("classified intel = %+v, want classified/confidential", item)
	}
	if _, err := b.Classify("intel-1", impl.ClassInternal); !errors.Is(err, impl.ErrAlreadyClassified) {
		t.Fatalf("reclassify error = %v, want ErrAlreadyClassified", err)
	}
}

func TestDistributeBeforeClassifyRejected(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustAuthorize(t, b, "circle-a", impl.ClassSecret, []string{"r1"})
	if _, err := b.Distribute("intel-1", "circle-a", []string{"r1"}); !errors.Is(err, impl.ErrIntelNotClassified) {
		t.Fatalf("draft distribution error = %v, want ErrIntelNotClassified", err)
	}
	if got := len(b.Copies("intel-1")); got != 0 {
		t.Fatalf("copies after draft rejection = %d, want 0", got)
	}
}

func TestAuthorizeCircleRejectsRecipientOverCapacity(t *testing.T) {
	cfg := brokerConfig()
	cfg.MaxRecipientsPerCircle = 3
	b := newBroker(cfg)

	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1", "r2"})
	if err := b.AuthorizeCircle("circle-a", impl.ClassInternal, []string{"r3", "r4"}); !errors.Is(err, impl.ErrRecipientCapacity) {
		t.Fatalf("over capacity error = %v, want ErrRecipientCapacity", err)
	}
	members, err := b.CircleRecipients("circle-a")
	if err != nil {
		t.Fatalf("CircleRecipients failed: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("circle members after capacity rejection = %v, want 2 members", members)
	}
}

func TestDistributeRejectsUnauthorizedRecipient(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1"})
	if _, err := b.Distribute("intel-1", "circle-a", []string{"r2"}); !errors.Is(err, impl.ErrRecipientNotAuthorized) {
		t.Fatalf("unauthorized recipient error = %v, want ErrRecipientNotAuthorized", err)
	}
	if got := len(b.Copies("intel-1")); got != 0 {
		t.Fatalf("copies after unauthorized rejection = %d, want 0", got)
	}
}

func TestDistributeRejectsLowClearanceCircle(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassConfidential)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1"})
	if _, err := b.Distribute("intel-1", "circle-a", []string{"r1"}); !errors.Is(err, impl.ErrClassificationTooHigh) {
		t.Fatalf("low clearance error = %v, want ErrClassificationTooHigh", err)
	}
	if got := len(b.Copies("intel-1")); got != 0 {
		t.Fatalf("copies after clearance rejection = %d, want 0", got)
	}
}

func TestDistributeMasksPayloadNotOriginal(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1"})

	copied, ok := b.CopyFor("intel-1", "r1")
	if !ok {
		t.Fatal("copy for r1 missing")
	}
	if copied.Payload["email"] != impl.MaskedValue {
		t.Fatalf("copy email = %q, want %q", copied.Payload["email"], impl.MaskedValue)
	}
	if copied.Payload["summary"] != "periodic beacon to update.example" {
		t.Fatalf("copy summary = %q, want original summary", copied.Payload["summary"])
	}
	item, ok := b.IntelOf("intel-1")
	if !ok {
		t.Fatal("intel missing")
	}
	if item.Payload["email"] != "analyst@example.test" {
		t.Fatalf("original payload email = %q, want unchanged", item.Payload["email"])
	}
}

func TestDistributeIsIdempotentPerRecipient(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1"})

	if got := len(b.Copies("intel-1")); got != 1 {
		t.Fatalf("copies after duplicate distribution = %d, want 1", got)
	}
}

func TestCopyCapacityRejectsNewRecipientAndKeepsCopies(t *testing.T) {
	cfg := brokerConfig()
	cfg.MaxCopiesPerIntel = 2
	b := newBroker(cfg)

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1", "r2", "r3"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1", "r2"})
	if _, err := b.Distribute("intel-1", "circle-a", []string{"r3"}); !errors.Is(err, impl.ErrCopyCapacity) {
		t.Fatalf("copy capacity error = %v, want ErrCopyCapacity", err)
	}
	if got := len(b.Copies("intel-1")); got != 2 {
		t.Fatalf("copies after capacity rejection = %d, want 2", got)
	}
	if _, ok := b.CopyFor("intel-1", "r3"); ok {
		t.Fatal("r3 copy created despite capacity rejection")
	}
}

func TestRetractRequiresSharedStateAndReason(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1"})
	if _, err := b.Retract("intel-1", "leak"); !errors.Is(err, impl.ErrIntelNotShared) {
		t.Fatalf("retract before share error = %v, want ErrIntelNotShared", err)
	}
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1"})
	if _, err := b.Retract("intel-1", "  "); !errors.Is(err, impl.ErrInvalidReason) {
		t.Fatalf("blank reason error = %v, want ErrInvalidReason", err)
	}
}

func TestRetractKeepsReceiptAndPurgeSeparate(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1", "r2"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1", "r2"})
	if err := b.ConfirmReceipt("intel-1", "r1", intelNow); err != nil {
		t.Fatalf("ConfirmReceipt failed: %v", err)
	}

	result, err := b.Retract("intel-1", "source withdrew")
	if err != nil {
		t.Fatalf("Retract failed: %v", err)
	}
	if result.Copies != 2 || result.Unconfirmed != 2 {
		t.Fatalf("retract result = %+v, want 2 copies and 2 unconfirmed", result)
	}
	report, err := b.PurgeStatus("intel-1")
	if err != nil {
		t.Fatalf("PurgeStatus failed: %v", err)
	}
	if report.Total != 2 || report.Confirmed != 0 || report.Unconfirmed != 2 {
		t.Fatalf("purge report after receipt = %+v, want 2 total 0 confirmed", report)
	}

	if err := b.ConfirmPurge("intel-1", "r1", intelNow); err != nil {
		t.Fatalf("ConfirmPurge failed: %v", err)
	}
	report, err = b.PurgeStatus("intel-1")
	if err != nil {
		t.Fatalf("PurgeStatus failed: %v", err)
	}
	if report.Confirmed != 1 || report.Unconfirmed != 1 {
		t.Fatalf("purge report after purge = %+v, want 1 confirmed 1 unconfirmed", report)
	}
}

func TestConfirmPurgeRequiresRetractedAndIsSingleShot(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1"})

	if err := b.ConfirmPurge("intel-1", "r1", intelNow); !errors.Is(err, impl.ErrNotRetracted) {
		t.Fatalf("purge before retract error = %v, want ErrNotRetracted", err)
	}
	if _, err := b.Retract("intel-1", "recall"); err != nil {
		t.Fatalf("Retract failed: %v", err)
	}
	if err := b.ConfirmPurge("intel-1", "r1", intelNow); err != nil {
		t.Fatalf("ConfirmPurge failed: %v", err)
	}
	if err := b.ConfirmPurge("intel-1", "r1", intelNow); !errors.Is(err, impl.ErrAlreadyPurged) {
		t.Fatalf("second ConfirmPurge error = %v, want ErrAlreadyPurged", err)
	}
}

func TestRetractedIntelRejectsFurtherDistribution(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1", "r2", "r3"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1", "r2"})
	if _, err := b.Retract("intel-1", "recall"); err != nil {
		t.Fatalf("Retract failed: %v", err)
	}

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.Distribute("intel-1", "circle-a", []string{"r3"})
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if !errors.Is(errs[i], impl.ErrAlreadyRetracted) {
			t.Fatalf("worker %d error = %v, want ErrAlreadyRetracted", i, errs[i])
		}
	}
	if got := len(b.Copies("intel-1")); got != 2 {
		t.Fatalf("copies after retracted distribution attempts = %d, want 2", got)
	}
}

func TestConcurrentDistributionUniqueCopies(t *testing.T) {
	b := newBroker(brokerConfig())

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	recipients := []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8"}
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, recipients)

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = b.Distribute("intel-1", "circle-a", []string{recipients[i]})
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
	}
	copies := b.Copies("intel-1")
	if len(copies) != workers {
		t.Fatalf("copies = %d, want %d", len(copies), workers)
	}
	seen := map[string]bool{}
	for _, c := range copies {
		if c.ID == "" || seen[c.ID] {
			t.Fatalf("copy id = %q duplicated=%v", c.ID, seen[c.ID])
		}
		seen[c.ID] = true
	}
}

func TestSnapshotRestoreKeepsRetractAndPurgeState(t *testing.T) {
	cfg := brokerConfig()
	b := newBroker(cfg)

	mustCreateIntel(t, b, "intel-1")
	mustClassify(t, b, "intel-1", impl.ClassInternal)
	mustAuthorize(t, b, "circle-a", impl.ClassInternal, []string{"r1", "r2"})
	mustDistribute(t, b, "intel-1", "circle-a", []string{"r1", "r2"})
	if err := b.ConfirmReceipt("intel-1", "r1", intelNow); err != nil {
		t.Fatalf("ConfirmReceipt failed: %v", err)
	}
	if _, err := b.Retract("intel-1", "recall"); err != nil {
		t.Fatalf("Retract failed: %v", err)
	}
	if err := b.ConfirmPurge("intel-1", "r1", intelNow); err != nil {
		t.Fatalf("ConfirmPurge failed: %v", err)
	}

	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newBroker(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	item, ok := restored.IntelOf("intel-1")
	if !ok || item.Status != impl.IntelRetracted {
		t.Fatalf("restored intel = %+v ok=%v, want retracted", item, ok)
	}
	report, err := restored.PurgeStatus("intel-1")
	if err != nil {
		t.Fatalf("PurgeStatus after restore failed: %v", err)
	}
	if report.Total != 2 || report.Confirmed != 1 || report.Unconfirmed != 1 {
		t.Fatalf("restored purge report = %+v, want 2 total 1 confirmed", report)
	}
	if _, err := restored.Distribute("intel-1", "circle-a", []string{"r2"}); !errors.Is(err, impl.ErrAlreadyRetracted) {
		t.Fatalf("distribution after restore error = %v, want ErrAlreadyRetracted", err)
	}
}
