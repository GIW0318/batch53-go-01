package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other2-01"
)

var gateNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func newGate(cfg impl.GateConfig) *impl.ExportControlGate {
	g := impl.NewExportControlGate(cfg)
	g.SetNow(gateNow)
	return g
}

func mustRegisterItem(t *testing.T, g *impl.ExportControlGate, tenant, id string) impl.Item {
	t.Helper()
	item, err := g.RegisterItem(tenant, impl.ItemSpec{ID: id, Name: "industrial controller", ECCN: "3A001"})
	if err != nil {
		t.Fatalf("RegisterItem(%s,%s) failed: %v", tenant, id, err)
	}
	return item
}

func mustClassify(t *testing.T, g *impl.ExportControlGate, tenant, id string, class impl.ClassCode, jurisdiction string) impl.Classification {
	t.Helper()
	c, err := g.ClassifyItem(tenant, id, class, jurisdiction)
	if err != nil {
		t.Fatalf("ClassifyItem(%s,%s) failed: %v", tenant, id, err)
	}
	return c
}

func mustVerifyEndUser(t *testing.T, g *impl.ExportControlGate, tenant, user string) {
	t.Helper()
	if err := g.VerifyEndUser(tenant, user); err != nil {
		t.Fatalf("VerifyEndUser(%s,%s) failed: %v", tenant, user, err)
	}
}

func mustSubmitDelivery(t *testing.T, g *impl.ExportControlGate, tenant string, req impl.DeliveryRequest) impl.Delivery {
	t.Helper()
	d, err := g.SubmitDelivery(tenant, req)
	if err != nil {
		t.Fatalf("SubmitDelivery(%s,%s) failed: %v", tenant, req.ID, err)
	}
	return d
}

func TestRegisterRejectsBlankTenantOrItemID(t *testing.T) {
	g := newGate(impl.GateConfig{})

	if _, err := g.RegisterItem("  ", impl.ItemSpec{ID: "item-1", Name: "controller"}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := g.RegisterItem("tenant-a", impl.ItemSpec{Name: "controller"}); !errors.Is(err, impl.ErrInvalidItem) {
		t.Fatalf("blank item id error = %v, want ErrInvalidItem", err)
	}
}

func TestRegisterItemBindsFieldsAndInitialState(t *testing.T) {
	g := newGate(impl.GateConfig{})

	item := mustRegisterItem(t, g, "tenant-a", "item-1")
	if item.Tenant != "tenant-a" || item.ID != "item-1" {
		t.Fatalf("item identity = %+v", item)
	}
	if item.Name != "industrial controller" || item.ECCN != "3A001" {
		t.Fatalf("item payload = %+v", item)
	}
	if item.Status != impl.ItemRegistered {
		t.Fatalf("item status = %q, want %q", item.Status, impl.ItemRegistered)
	}
	if item.ClassVersion != 0 || item.Strictest != impl.ClassNotListed {
		t.Fatalf("fresh classification = version %d class %d, want 0/%d", item.ClassVersion, item.Strictest, impl.ClassNotListed)
	}
	if got := g.Stats("tenant-a").Items; got != 1 {
		t.Fatalf("Stats.Items = %d, want 1", got)
	}
}

func TestRegisterRejectsDuplicateItemID(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	if _, err := g.RegisterItem("tenant-a", impl.ItemSpec{ID: "item-1", Name: "controller"}); !errors.Is(err, impl.ErrDuplicateItem) {
		t.Fatalf("duplicate item error = %v, want ErrDuplicateItem", err)
	}
	if got := g.Stats("tenant-a").Items; got != 1 {
		t.Fatalf("Stats.Items after duplicate = %d, want 1", got)
	}
}

func TestTenantItemCapacityRejectsNewItem(t *testing.T) {
	g := newGate(impl.GateConfig{MaxItemsPerTenant: 1, MaxPendingPerTenant: 5})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	if _, err := g.RegisterItem("tenant-a", impl.ItemSpec{ID: "item-2", Name: "sensor"}); !errors.Is(err, impl.ErrTenantCapacity) {
		t.Fatalf("over capacity error = %v, want ErrTenantCapacity", err)
	}
	if _, ok := g.Item("tenant-a", "item-1"); !ok {
		t.Fatal("existing item dropped after capacity rejection")
	}
	if got := g.Stats("tenant-a").Items; got != 1 {
		t.Fatalf("Stats.Items = %d, want 1", got)
	}
}

func TestClassifyIncrementsVersionAndUpdatesStrictest(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	first := mustClassify(t, g, "tenant-a", "item-1", impl.ClassDualUse, "CN")
	if first.Version != 1 || first.Class != impl.ClassDualUse {
		t.Fatalf("first classification = %+v, want version 1 dual use", first)
	}
	second := mustClassify(t, g, "tenant-a", "item-1", impl.ClassMunitions, "US")
	if second.Version != 2 || second.Class != impl.ClassMunitions {
		t.Fatalf("second classification = %+v, want version 2 munitions", second)
	}

	item, ok := g.Item("tenant-a", "item-1")
	if !ok {
		t.Fatal("item missing after classification")
	}
	if item.ClassVersion != 2 {
		t.Fatalf("item ClassVersion = %d, want 2", item.ClassVersion)
	}
	if item.Strictest != impl.ClassMunitions {
		t.Fatalf("item Strictest = %d, want %d", item.Strictest, impl.ClassMunitions)
	}
	if item.Status != impl.ItemClassified {
		t.Fatalf("item status = %q, want %q", item.Status, impl.ItemClassified)
	}
}

func TestStrictestClassificationForcesLicense(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassMunitions, "US")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassNotListed, "CN")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: false}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-1", EndUse: "assembly",
	})

	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryDenied || decision.Reason != impl.ReasonLicenseRequired {
		t.Fatalf("decision = %+v, want denied/%s", decision, impl.ReasonLicenseRequired)
	}
	if decision.ClassVersion != 2 {
		t.Fatalf("decision ClassVersion = %d, want 2", decision.ClassVersion)
	}
}

func TestUnclassifiedDeliveryStaysPending(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: false}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-1", EndUse: "assembly",
	})

	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryPending || decision.Reason != impl.ReasonNotClassified {
		t.Fatalf("decision = %+v, want pending/%s", decision, impl.ReasonNotClassified)
	}
}

func TestMissingDeclarationStaysPending(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassNotListed, "CN")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: false}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-1",
	})

	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryPending || decision.Reason != impl.ReasonMissingDeclaration {
		t.Fatalf("decision = %+v, want pending/%s", decision, impl.ReasonMissingDeclaration)
	}
}

func TestUnverifiedEndUserStaysPending(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassNotListed, "CN")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: false}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-9", EndUse: "assembly",
	})

	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryPending || decision.Reason != impl.ReasonEndUserUnverified {
		t.Fatalf("decision = %+v, want pending/%s", decision, impl.ReasonEndUserUnverified)
	}
}

func TestEmbargoDestinationDenied(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassNotListed, "CN")
	if err := g.SetDestinationRule("tenant-a", "IR", impl.DestinationRule{Embargoed: true, LicenseRequired: false}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "IR", EndUser: "user-1", EndUse: "assembly",
	})

	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryDenied || decision.Reason != impl.ReasonEmbargo {
		t.Fatalf("decision = %+v, want denied/%s", decision, impl.ReasonEmbargo)
	}
}

func TestLicenseExceptionReleasesControlledItem(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassDualUse, "US")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: true}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	if err := g.RegisterLicenseException("tenant-a", impl.LicenseException{
		ID: "ex-1", Tenant: "tenant-a", Destination: "SG", MaxClass: impl.ClassDualUse, ExpiresAt: gateNow.Add(24 * time.Hour),
	}); err != nil {
		t.Fatalf("RegisterLicenseException failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-1", EndUse: "assembly",
	})

	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryReleased || decision.Reason != impl.ReasonLicenseException {
		t.Fatalf("decision = %+v, want released/%s", decision, impl.ReasonLicenseException)
	}
}

func TestExpiredLicenseExceptionDenied(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassDualUse, "US")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: true}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	if err := g.RegisterLicenseException("tenant-a", impl.LicenseException{
		ID: "ex-1", Tenant: "tenant-a", Destination: "SG", MaxClass: impl.ClassDualUse, ExpiresAt: gateNow.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("RegisterLicenseException failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-1", EndUse: "assembly",
	})

	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryDenied || decision.Reason != impl.ReasonLicenseRequired {
		t.Fatalf("decision = %+v, want denied/%s", decision, impl.ReasonLicenseRequired)
	}
}

func TestPendingCapacityRejectsSubmission(t *testing.T) {
	g := newGate(impl.GateConfig{MaxItemsPerTenant: 5, MaxPendingPerTenant: 1})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{ID: "del-1", ItemID: "item-1", Destination: "SG"})
	if _, err := g.SubmitDelivery("tenant-a", impl.DeliveryRequest{ID: "del-2", ItemID: "item-1", Destination: "SG"}); !errors.Is(err, impl.ErrPendingCapacity) {
		t.Fatalf("second submission error = %v, want ErrPendingCapacity", err)
	}
	if got := g.PendingDeliveries("tenant-a"); got != 1 {
		t.Fatalf("PendingDeliveries = %d, want 1", got)
	}
}

func TestConcurrentAdjudicationUsesSameClassVersion(t *testing.T) {
	g := newGate(impl.GateConfig{})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassNotListed, "CN")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: false}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-1", EndUse: "assembly",
	})
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-2", ItemID: "item-1", Destination: "SG", EndUser: "user-1", EndUse: "assembly",
	})

	ids := []string{"del-1", "del-2"}
	decisions := make([]impl.Decision, len(ids))
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			decisions[i], errs[i] = g.Adjudicate("tenant-a", id)
		}(i, id)
	}
	wg.Wait()

	for i := range ids {
		if errs[i] != nil {
			t.Fatalf("Adjudicate(%s) failed: %v", ids[i], errs[i])
		}
		if decisions[i].Status != impl.DeliveryReleased {
			t.Fatalf("decision[%d] status = %q, want released", i, decisions[i].Status)
		}
		if decisions[i].ClassVersion != 1 {
			t.Fatalf("decision[%d] ClassVersion = %d, want 1", i, decisions[i].ClassVersion)
		}
	}
	if got := g.Stats("tenant-a").Released; got != 2 {
		t.Fatalf("Stats.Released = %d, want 2", got)
	}
}

func TestSnapshotRestoreKeepsVersionAndDeliveredState(t *testing.T) {
	g := newGate(impl.GateConfig{MaxItemsPerTenant: 10, MaxPendingPerTenant: 10})

	mustRegisterItem(t, g, "tenant-a", "item-1")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassNotListed, "CN")
	mustClassify(t, g, "tenant-a", "item-1", impl.ClassDualUse, "US")
	if err := g.SetDestinationRule("tenant-a", "SG", impl.DestinationRule{LicenseRequired: false}); err != nil {
		t.Fatalf("SetDestinationRule failed: %v", err)
	}
	mustVerifyEndUser(t, g, "tenant-a", "user-1")
	mustSubmitDelivery(t, g, "tenant-a", impl.DeliveryRequest{
		ID: "del-1", ItemID: "item-1", Destination: "SG", EndUser: "user-1", EndUse: "assembly",
	})
	decision, err := g.Adjudicate("tenant-a", "del-1")
	if err != nil {
		t.Fatalf("Adjudicate failed: %v", err)
	}
	if decision.Status != impl.DeliveryReleased || decision.ClassVersion != 2 {
		t.Fatalf("decision = %+v, want released version 2", decision)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newGate(impl.GateConfig{MaxItemsPerTenant: 10, MaxPendingPerTenant: 10})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	item, ok := restored.Item("tenant-a", "item-1")
	if !ok || item.ClassVersion != 2 || item.Strictest != impl.ClassDualUse {
		t.Fatalf("restored item = %+v ok=%v, want class version 2 dual use", item, ok)
	}
	delivery, ok := restored.Delivery("tenant-a", "del-1")
	if !ok || delivery.Status != impl.DeliveryReleased || delivery.ClassVersion != 2 {
		t.Fatalf("restored delivery = %+v ok=%v, want released version 2", delivery, ok)
	}
	if got := restored.Stats("tenant-a").Released; got != 1 {
		t.Fatalf("restored Stats.Released = %d, want 1", got)
	}
	if _, err := restored.Adjudicate("tenant-a", "del-1"); !errors.Is(err, impl.ErrAlreadyDecided) {
		t.Fatalf("re-adjudicate released delivery error = %v, want ErrAlreadyDecided", err)
	}
}
