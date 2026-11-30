package task

import (
	"errors"
	"fmt"
	"testing"
	"time"

	impl "gsb/batch53-go-app-server-04"
)

var dispatcherBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func dispatcherConfig() impl.QueueConfig {
	return impl.QueueConfig{
		MaxPerTenant:  10,
		MaxTotal:      100,
		MaxInFlight:   4,
		MaxTenants:    8,
		DefaultWeight: 1,
	}
}

func mustEnqueue(t *testing.T, d *impl.FairQueueDispatcher, id, tenant string) {
	t.Helper()
	if err := d.Enqueue(impl.Request{ID: id, Tenant: tenant}); err != nil {
		t.Fatalf("Enqueue(%q,%q) failed: %v", id, tenant, err)
	}
}

func mustDequeue(t *testing.T, d *impl.FairQueueDispatcher) impl.Lease {
	t.Helper()
	lease, ok, err := d.Dequeue()
	if err != nil {
		t.Fatalf("Dequeue failed: %v", err)
	}
	if !ok {
		t.Fatal("Dequeue reported an empty queue")
	}
	return lease
}

func TestEnqueueRejectsBlankAndDuplicate(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())

	if err := d.Enqueue(impl.Request{ID: "", Tenant: "tenant-a"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank id error = %v, want ErrInvalidRequest", err)
	}
	if err := d.Enqueue(impl.Request{ID: "r1", Tenant: "  "}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidRequest", err)
	}
	mustEnqueue(t, d, "r1", "tenant-a")
	if err := d.Enqueue(impl.Request{ID: "r1", Tenant: "tenant-a"}); !errors.Is(err, impl.ErrRequestExists) {
		t.Fatalf("duplicate request error = %v, want ErrRequestExists", err)
	}
}

func TestEnqueueEnforcesPerTenantCap(t *testing.T) {
	cfg := dispatcherConfig()
	cfg.MaxPerTenant = 2
	d := impl.NewFairQueueDispatcher(cfg)
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")

	if err := d.Enqueue(impl.Request{ID: "r3", Tenant: "tenant-a"}); !errors.Is(err, impl.ErrTenantQueueFull) {
		t.Fatalf("third tenant request error = %v, want ErrTenantQueueFull", err)
	}
	usage := d.Usage("tenant-a")
	if usage.Queued != 2 {
		t.Fatalf("queued = %d, want 2", usage.Queued)
	}
}

func TestEnqueueEnforcesTotalCapAndTenantLimit(t *testing.T) {
	cfg := dispatcherConfig()
	cfg.MaxTotal = 2
	cfg.MaxPerTenant = 5
	cfg.MaxTenants = 2
	d := impl.NewFairQueueDispatcher(cfg)
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-b")
	if err := d.Enqueue(impl.Request{ID: "r3", Tenant: "tenant-c"}); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("over-total error = %v, want ErrQueueFull", err)
	}

	tenantCfg := dispatcherConfig()
	tenantCfg.MaxPerTenant = 5
	tenantCfg.MaxTenants = 1
	limited := impl.NewFairQueueDispatcher(tenantCfg)
	mustEnqueue(t, limited, "s1", "tenant-a")
	if err := limited.Enqueue(impl.Request{ID: "s2", Tenant: "tenant-b"}); !errors.Is(err, impl.ErrTenantLimit) {
		t.Fatalf("new tenant error = %v, want ErrTenantLimit", err)
	}
}

func TestQuotaLoweringKeepsQueuedAndBlocksNew(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")
	mustEnqueue(t, d, "r3", "tenant-a")

	if err := d.SetQuota("tenant-a", 1); err != nil {
		t.Fatalf("SetQuota failed: %v", err)
	}
	if usage := d.Usage("tenant-a"); usage.Queued != 3 {
		t.Fatalf("queued after quota lowering = %d, want 3", usage.Queued)
	}
	if err := d.Enqueue(impl.Request{ID: "r4", Tenant: "tenant-a"}); !errors.Is(err, impl.ErrTenantQueueFull) {
		t.Fatalf("enqueue over lowered quota error = %v, want ErrTenantQueueFull", err)
	}
	lease := mustDequeue(t, d)
	if err := d.Complete(lease.RequestID); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if err := d.Enqueue(impl.Request{ID: "r5", Tenant: "tenant-a"}); !errors.Is(err, impl.ErrTenantQueueFull) {
		t.Fatalf("enqueue over lowered quota after drain error = %v, want ErrTenantQueueFull", err)
	}
	if err := d.SetQuota("tenant-ghost", 1); !errors.Is(err, impl.ErrUnknownTenant) {
		t.Fatalf("unknown tenant quota error = %v, want ErrUnknownTenant", err)
	}
}

func TestDequeueReturnsLeaseOnce(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")

	lease := mustDequeue(t, d)
	if lease.RequestID != "r1" || lease.Tenant != "tenant-a" {
		t.Fatalf("lease = %+v, want r1 of tenant-a", lease)
	}
	if state, ok := d.State("r1"); !ok || state != impl.RequestLeased {
		t.Fatalf("state after lease = %q,%v want leased,true", state, ok)
	}
	if _, ok := d.Position("r1"); ok {
		t.Fatal("leased request still reports a queue position")
	}
	_, ok, err := d.Dequeue()
	if err != nil {
		t.Fatalf("second Dequeue failed: %v", err)
	}
	if ok {
		t.Fatal("second Dequeue returned a request from an empty queue")
	}
}

func TestCompleteAndFailEndLease(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")

	first := mustDequeue(t, d)
	if err := d.Complete(first.RequestID); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if state, _ := d.State(first.RequestID); state != impl.RequestCompleted {
		t.Fatalf("state after Complete = %q, want completed", state)
	}
	if err := d.Complete(first.RequestID); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("repeat Complete error = %v, want ErrInvalidState", err)
	}

	second := mustDequeue(t, d)
	if err := d.Fail(second.RequestID); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	if state, _ := d.State(second.RequestID); state != impl.RequestFailed {
		t.Fatalf("state after Fail = %q, want failed", state)
	}
	if err := d.Complete("missing"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("Complete on missing error = %v, want ErrRequestNotFound", err)
	}
}

func TestCancelQueuedRequest(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")

	if err := d.Cancel("r1"); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if state, _ := d.State("r1"); state != impl.RequestCancelled {
		t.Fatalf("state after Cancel = %q, want cancelled", state)
	}
	lease := mustDequeue(t, d)
	if lease.RequestID != "r2" {
		t.Fatalf("dequeued %q, want r2", lease.RequestID)
	}
	if err := d.Cancel("r1"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("repeat Cancel error = %v, want ErrInvalidState", err)
	}
	if err := d.Cancel("missing"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("Cancel on missing error = %v, want ErrRequestNotFound", err)
	}
}

func TestInFlightCapRejectsExtraDequeue(t *testing.T) {
	cfg := dispatcherConfig()
	cfg.MaxInFlight = 2
	cfg.MaxPerTenant = 5
	d := impl.NewFairQueueDispatcher(cfg)
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")
	mustEnqueue(t, d, "r3", "tenant-a")

	first := mustDequeue(t, d)
	mustDequeue(t, d)
	_, ok, err := d.Dequeue()
	if !errors.Is(err, impl.ErrInFlightFull) {
		t.Fatalf("over in-flight Dequeue error = %v, want ErrInFlightFull", err)
	}
	if ok {
		t.Fatal("over in-flight Dequeue returned a lease")
	}

	if err := d.Complete(first.RequestID); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	lease := mustDequeue(t, d)
	if lease.RequestID != "r3" {
		t.Fatalf("dequeued %q after freeing a slot, want r3", lease.RequestID)
	}
}

func TestWeightsRequirePositiveValue(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")

	if err := d.SetWeight("tenant-a", 0); !errors.Is(err, impl.ErrInvalidWeight) {
		t.Fatalf("zero weight error = %v, want ErrInvalidWeight", err)
	}
	if err := d.SetWeight("tenant-ghost", 2); !errors.Is(err, impl.ErrUnknownTenant) {
		t.Fatalf("unknown tenant weight error = %v, want ErrUnknownTenant", err)
	}
	if err := d.SetWeight("tenant-a", 3); err != nil {
		t.Fatalf("SetWeight failed: %v", err)
	}
	if usage := d.Usage("tenant-a"); usage.Weight != 3 {
		t.Fatalf("tenant weight = %d, want 3", usage.Weight)
	}
}

func TestWeightedSharesOverManyDequeues(t *testing.T) {
	cfg := impl.QueueConfig{
		MaxPerTenant:  100,
		MaxTotal:      400,
		MaxInFlight:   1,
		MaxTenants:    3,
		DefaultWeight: 1,
	}
	d := impl.NewFairQueueDispatcher(cfg)
	tenants := []string{"tenant-a", "tenant-b", "tenant-c"}
	weights := map[string]int{"tenant-a": 1, "tenant-b": 2, "tenant-c": 4}
	for _, tenant := range tenants {
		mustEnqueue(t, d, tenant+"-seed", tenant)
		if err := d.SetWeight(tenant, weights[tenant]); err != nil {
			t.Fatalf("SetWeight(%s) failed: %v", tenant, err)
		}
	}
	for _, tenant := range tenants {
		for i := 0; i < 27; i++ {
			mustEnqueue(t, d, fmt.Sprintf("%s-%02d", tenant, i), tenant)
		}
	}

	counts := map[string]int{}
	last := ""
	run := 0
	maxRun := 0
	for i := 0; i < 84; i++ {
		lease := mustDequeue(t, d)
		counts[lease.Tenant]++
		if lease.Tenant == last {
			run++
		} else {
			last = lease.Tenant
			run = 1
		}
		if run > maxRun {
			maxRun = run
		}
		if err := d.Complete(lease.RequestID); err != nil {
			t.Fatalf("Complete failed: %v", err)
		}
	}

	if maxRun > 3 {
		t.Fatalf("longest single-tenant run = %d, want at most 3", maxRun)
	}
	if counts["tenant-a"] < 8 || counts["tenant-a"] > 16 {
		t.Fatalf("tenant-a share = %d, want about 12", counts["tenant-a"])
	}
	if counts["tenant-b"] < 18 || counts["tenant-b"] > 30 {
		t.Fatalf("tenant-b share = %d, want about 24", counts["tenant-b"])
	}
	if counts["tenant-c"] < 40 || counts["tenant-c"] > 54 {
		t.Fatalf("tenant-c share = %d, want about 48", counts["tenant-c"])
	}
}

func TestPositionAndUsage(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")
	mustEnqueue(t, d, "r3", "tenant-a")

	if position, ok := d.Position("r1"); !ok || position != 0 {
		t.Fatalf("Position(r1) = %d,%v want 0,true", position, ok)
	}
	if position, ok := d.Position("r2"); !ok || position != 1 {
		t.Fatalf("Position(r2) = %d,%v want 1,true", position, ok)
	}
	if position, ok := d.Position("r3"); !ok || position != 2 {
		t.Fatalf("Position(r3) = %d,%v want 2,true", position, ok)
	}

	lease := mustDequeue(t, d)
	if lease.RequestID != "r1" {
		t.Fatalf("first lease = %q, want r1", lease.RequestID)
	}
	if position, ok := d.Position("r2"); !ok || position != 0 {
		t.Fatalf("Position(r2) after dequeue = %d,%v want 0,true", position, ok)
	}
	usage := d.Usage("tenant-a")
	if usage.Queued != 2 || usage.InFlight != 1 || usage.Weight != 1 {
		t.Fatalf("usage = %+v, want queued 2, in-flight 1, weight 1", usage)
	}
}

func TestExpireReleasesInFlightSlots(t *testing.T) {
	cfg := dispatcherConfig()
	cfg.MaxInFlight = 1
	d := impl.NewFairQueueDispatcher(cfg)
	mustEnqueue(t, d, "r1", "tenant-a")
	if err := d.SetDeadline("r1", dispatcherBase.Add(10*time.Second)); err != nil {
		t.Fatalf("SetDeadline failed: %v", err)
	}
	mustDequeue(t, d)

	if expired := d.Expire(dispatcherBase.Add(5 * time.Second)); expired != 0 {
		t.Fatalf("early Expire removed %d requests, want 0", expired)
	}
	if expired := d.Expire(dispatcherBase.Add(20 * time.Second)); expired != 1 {
		t.Fatalf("late Expire removed %d requests, want 1", expired)
	}
	if state, ok := d.State("r1"); !ok || state != impl.RequestExpired {
		t.Fatalf("state after expiry = %q,%v want expired,true", state, ok)
	}
	mustEnqueue(t, d, "r2", "tenant-a")
	lease := mustDequeue(t, d)
	if lease.RequestID != "r2" {
		t.Fatalf("lease after expiry = %q, want r2", lease.RequestID)
	}
	if err := d.SetDeadline("missing", dispatcherBase); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("SetDeadline on missing error = %v, want ErrRequestNotFound", err)
	}
}

func TestExportRestoreKeepsQueueAndWeights(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")
	mustEnqueue(t, d, "r3", "tenant-a")
	if err := d.SetWeight("tenant-a", 2); err != nil {
		t.Fatalf("SetWeight failed: %v", err)
	}
	leased := mustDequeue(t, d)

	data, err := d.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	restored := impl.NewFairQueueDispatcher(dispatcherConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	usage := restored.Usage("tenant-a")
	if usage.Weight != 2 || usage.Queued != 2 || usage.InFlight != 1 {
		t.Fatalf("restored usage = %+v, want weight 2, queued 2, in-flight 1", usage)
	}
	if state, ok := restored.State(leased.RequestID); !ok || state != impl.RequestLeased {
		t.Fatalf("restored leased state = %q,%v want leased,true", state, ok)
	}
	next := mustDequeue(t, restored)
	if next.RequestID != "r2" {
		t.Fatalf("first dequeue after restore = %q, want r2", next.RequestID)
	}
	if err := restored.Complete(next.RequestID); err != nil {
		t.Fatalf("Complete after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")

	if err := d.Restore([]byte("not-a-queue-snapshot")); !errors.Is(err, impl.ErrBadDispatcherSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadDispatcherSnapshot", err)
	}
	if state, ok := d.State("r1"); !ok || state != impl.RequestQueued {
		t.Fatalf("state after failed Restore = %q,%v want queued,true", state, ok)
	}
	if usage := d.Usage("tenant-a"); usage.Queued != 1 {
		t.Fatalf("queued after failed Restore = %d, want 1", usage.Queued)
	}
}

func TestStateTransitionsReportLifecycle(t *testing.T) {
	d := impl.NewFairQueueDispatcher(dispatcherConfig())
	mustEnqueue(t, d, "r1", "tenant-a")
	mustEnqueue(t, d, "r2", "tenant-a")
	mustEnqueue(t, d, "r3", "tenant-a")

	if state, _ := d.State("r1"); state != impl.RequestQueued {
		t.Fatalf("initial state = %q, want queued", state)
	}
	first := mustDequeue(t, d)
	if state, _ := d.State(first.RequestID); state != impl.RequestLeased {
		t.Fatalf("state after dequeue = %q, want leased", state)
	}
	if err := d.Complete(first.RequestID); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if state, _ := d.State(first.RequestID); state != impl.RequestCompleted {
		t.Fatalf("state after completion = %q, want completed", state)
	}

	if err := d.Cancel("r2"); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if state, _ := d.State("r2"); state != impl.RequestCancelled {
		t.Fatalf("state after cancel = %q, want cancelled", state)
	}

	third := mustDequeue(t, d)
	if third.RequestID != "r3" {
		t.Fatalf("third lease = %q, want r3", third.RequestID)
	}
	if err := d.Fail(third.RequestID); err != nil {
		t.Fatalf("Fail failed: %v", err)
	}
	if state, _ := d.State(third.RequestID); state != impl.RequestFailed {
		t.Fatalf("state after failure = %q, want failed", state)
	}
	if _, ok := d.State("missing"); ok {
		t.Fatal("State(missing) reported a request")
	}
}
