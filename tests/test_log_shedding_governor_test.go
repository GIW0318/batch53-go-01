package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-infra-sre-03"
)

func newGovernor() *impl.LogSheddingGovernor {
	return impl.NewLogSheddingGovernor(impl.GovernorConfig{
		SharedLimit:     1000,
		CriticalReserve: 200,
		MaxBatchLines:   500,
		MaxTenants:      8,
		DropRecordLimit: 10,
		RecoverAfter:    2,
	})
}

func registerTenant(t *testing.T, g *impl.LogSheddingGovernor, tenant string, own int) {
	t.Helper()
	if err := g.RegisterTenant(tenant, impl.TenantQuota{OwnLimit: own}); err != nil {
		t.Fatalf("RegisterTenant(%s) failed: %v", tenant, err)
	}
}

func submitBatch(t *testing.T, g *impl.LogSheddingGovernor, tenant, batch, cycle string, seq int64, p impl.Priority, lines int) impl.BatchDecision {
	t.Helper()
	d, err := g.SubmitBatch(tenant, batch, cycle, seq, p, lines)
	if err != nil {
		t.Fatalf("SubmitBatch(%s/%s) failed: %v", tenant, batch, err)
	}
	return d
}

func mustUsage(t *testing.T, g *impl.LogSheddingGovernor, tenant string) impl.Usage {
	t.Helper()
	u, err := g.Usage(tenant)
	if err != nil {
		t.Fatalf("Usage(%s) failed: %v", tenant, err)
	}
	return u
}

func TestRegisterTenantValidatesAndInitializes(t *testing.T) {
	g := newGovernor()

	if err := g.RegisterTenant("  ", impl.TenantQuota{OwnLimit: 10}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if err := g.RegisterTenant("acme", impl.TenantQuota{OwnLimit: 0}); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("zero quota error = %v, want ErrInvalidQuota", err)
	}
	registerTenant(t, g, "acme", 50)
	if err := g.RegisterTenant("acme", impl.TenantQuota{OwnLimit: 60}); !errors.Is(err, impl.ErrTenantExists) {
		t.Fatalf("duplicate tenant error = %v, want ErrTenantExists", err)
	}

	u := mustUsage(t, g, "acme")
	if u.Cycle != impl.DefaultCycle {
		t.Fatalf("Cycle = %q, want %q", u.Cycle, impl.DefaultCycle)
	}
	if u.OwnLimit != 50 || u.OwnUsed != 0 || u.SharedUsed != 0 {
		t.Fatalf("initial usage = %+v, want own 50 used 0", u)
	}
	if u.State != impl.StateNormal {
		t.Fatalf("State = %q, want normal", u.State)
	}
}

func TestTenantCountLimitEnforced(t *testing.T) {
	g := impl.NewLogSheddingGovernor(impl.GovernorConfig{SharedLimit: 100, CriticalReserve: 0, MaxBatchLines: 10, MaxTenants: 1, DropRecordLimit: 4, RecoverAfter: 1})
	registerTenant(t, g, "only", 10)

	if err := g.RegisterTenant("second", impl.TenantQuota{OwnLimit: 10}); !errors.Is(err, impl.ErrTenantLimit) {
		t.Fatalf("second tenant error = %v, want ErrTenantLimit", err)
	}
	if stats := g.Stats(); stats.Tenants != 1 {
		t.Fatalf("Tenants = %d, want 1", stats.Tenants)
	}
}

func TestSubmitBatchChargesOwnQuotaFirst(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 100)

	d := submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 30)
	if !d.Admitted || d.OwnCharged != 30 || d.SharedCharged != 0 {
		t.Fatalf("decision = %+v, want admitted with own charge 30", d)
	}
	u := mustUsage(t, g, "acme")
	if u.OwnUsed != 30 || u.SharedUsed != 0 || u.Admitted != 30 || u.Dropped != 0 {
		t.Fatalf("usage = %+v, want own=30 admitted=30", u)
	}
	if u.State != impl.StateNormal {
		t.Fatalf("State = %q, want normal", u.State)
	}
}

func TestSubmitBatchUsesSharedWhenOwnExhausted(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 10)

	d := submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 20)
	if !d.Admitted || d.OwnCharged != 10 || d.SharedCharged != 10 {
		t.Fatalf("decision = %+v, want own=10 shared=10", d)
	}
	u := mustUsage(t, g, "acme")
	if u.OwnUsed != 10 || u.SharedUsed != 10 || u.Admitted != 20 {
		t.Fatalf("usage = %+v, want own=10 shared=10 admitted=20", u)
	}
	if u.State != impl.StateThrottled {
		t.Fatalf("State = %q, want throttled", u.State)
	}
}

func TestSubmitBatchRejectsWholeBatchWhenSharedInsufficient(t *testing.T) {
	g := impl.NewLogSheddingGovernor(impl.GovernorConfig{SharedLimit: 15, CriticalReserve: 0, MaxBatchLines: 100, MaxTenants: 4, DropRecordLimit: 4, RecoverAfter: 1})
	registerTenant(t, g, "acme", 10)

	d := submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 30)
	if d.Admitted {
		t.Fatalf("oversized batch admitted: %+v", d)
	}
	if d.OwnCharged != 0 || d.SharedCharged != 0 {
		t.Fatalf("rejected batch charged own=%d shared=%d, want 0/0", d.OwnCharged, d.SharedCharged)
	}
	u := mustUsage(t, g, "acme")
	if u.OwnUsed != 0 || u.SharedUsed != 0 {
		t.Fatalf("usage after rejection = %+v, want no charge", u)
	}
	if u.Dropped != 30 || u.Admitted != 0 {
		t.Fatalf("counters = dropped %d admitted %d, want 30/0", u.Dropped, u.Admitted)
	}
	if u.State != impl.StateShedding {
		t.Fatalf("State = %q, want shedding", u.State)
	}
}

func TestSubmitBatchValidatesInputs(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 100)

	if _, err := g.SubmitBatch("ghost", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 1); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantNotFound", err)
	}
	if _, err := g.SubmitBatch("acme", "  ", impl.DefaultCycle, 1, impl.PriorityInfo, 1); !errors.Is(err, impl.ErrInvalidBatch) {
		t.Fatalf("blank batch error = %v, want ErrInvalidBatch", err)
	}
	if _, err := g.SubmitBatch("acme", "b2", " ", 1, impl.PriorityInfo, 1); !errors.Is(err, impl.ErrInvalidCycle) {
		t.Fatalf("blank cycle error = %v, want ErrInvalidCycle", err)
	}
	if _, err := g.SubmitBatch("acme", "b3", impl.DefaultCycle, 1, impl.PriorityInfo, 0); !errors.Is(err, impl.ErrInvalidBatchSize) {
		t.Fatalf("zero lines error = %v, want ErrInvalidBatchSize", err)
	}
	if _, err := g.SubmitBatch("acme", "b4", impl.DefaultCycle, 1, impl.Priority("trace"), 1); !errors.Is(err, impl.ErrInvalidPriority) {
		t.Fatalf("bad priority error = %v, want ErrInvalidPriority", err)
	}
	if _, err := g.SubmitBatch("acme", "b5", impl.DefaultCycle, 0, impl.PriorityInfo, 1); !errors.Is(err, impl.ErrInvalidSeq) {
		t.Fatalf("zero sequence error = %v, want ErrInvalidSeq", err)
	}
}

func TestBatchLineLimitEnforced(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 1000)

	if _, err := g.SubmitBatch("acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 501); !errors.Is(err, impl.ErrInvalidBatchSize) {
		t.Fatalf("over limit error = %v, want ErrInvalidBatchSize", err)
	}
	d := submitBatch(t, g, "acme", "b2", impl.DefaultCycle, 2, impl.PriorityInfo, 500)
	if !d.Admitted || d.Lines != 500 {
		t.Fatalf("at limit decision = %+v, want admitted 500", d)
	}
}

func TestRegisterDropRecordsAndCounters(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 10)

	if err := g.RegisterDrop("acme", "b1", "shared exhausted", 3); err != nil {
		t.Fatalf("RegisterDrop failed: %v", err)
	}
	u := mustUsage(t, g, "acme")
	if u.Dropped != 3 {
		t.Fatalf("Dropped = %d, want 3", u.Dropped)
	}
	drops := g.Drops("acme")
	if len(drops) != 1 || drops[0].BatchID != "b1" || drops[0].Lines != 3 || drops[0].Reason != "shared exhausted" {
		t.Fatalf("drops = %+v", drops)
	}

	if err := g.RegisterDrop("acme", "b2", " ", 1); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if err := g.RegisterDrop("acme", " ", "late", 1); !errors.Is(err, impl.ErrInvalidBatch) {
		t.Fatalf("blank batch error = %v, want ErrInvalidBatch", err)
	}
	if err := g.RegisterDrop("acme", "b3", "late", 0); !errors.Is(err, impl.ErrInvalidBatchSize) {
		t.Fatalf("zero lines error = %v, want ErrInvalidBatchSize", err)
	}
	if err := g.RegisterDrop("ghost", "b4", "late", 1); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantNotFound", err)
	}
	if u := mustUsage(t, g, "acme"); u.Dropped != 3 {
		t.Fatalf("Dropped after rejected records = %d, want 3", u.Dropped)
	}
}

func TestDropRecordLimitEnforced(t *testing.T) {
	g := impl.NewLogSheddingGovernor(impl.GovernorConfig{SharedLimit: 100, CriticalReserve: 0, MaxBatchLines: 50, MaxTenants: 4, DropRecordLimit: 2, RecoverAfter: 1})
	registerTenant(t, g, "acme", 10)

	if err := g.RegisterDrop("acme", "b1", "late", 2); err != nil {
		t.Fatalf("first drop failed: %v", err)
	}
	if err := g.RegisterDrop("acme", "b2", "late", 3); err != nil {
		t.Fatalf("second drop failed: %v", err)
	}
	if err := g.RegisterDrop("acme", "b3", "late", 4); !errors.Is(err, impl.ErrDropRecordLimit) {
		t.Fatalf("third drop error = %v, want ErrDropRecordLimit", err)
	}
	if drops := g.Drops("acme"); len(drops) != 2 {
		t.Fatalf("retained drops = %d, want 2", len(drops))
	}
	if u := mustUsage(t, g, "acme"); u.Dropped < 5 {
		t.Fatalf("Dropped = %d, want at least the two accepted records (5)", u.Dropped)
	}
}

func TestSetQuotaDoesNotClawBackUsage(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 10)
	submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 5)

	if err := g.SetQuota("acme", impl.TenantQuota{OwnLimit: 3}); err != nil {
		t.Fatalf("SetQuota failed: %v", err)
	}
	u := mustUsage(t, g, "acme")
	if u.OwnLimit != 3 || u.OwnUsed != 5 {
		t.Fatalf("usage after lowering = %+v, want limit 3 used 5", u)
	}
	if err := g.SetQuota("acme", impl.TenantQuota{OwnLimit: 0}); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("zero quota error = %v, want ErrInvalidQuota", err)
	}
	if err := g.SetQuota("ghost", impl.TenantQuota{OwnLimit: 5}); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantNotFound", err)
	}
}

func TestResetCycleClearsUsageAndAdvances(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 10)
	submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 4)
	submitBatch(t, g, "acme", "b2", impl.DefaultCycle, 2, impl.PriorityInfo, 4)

	if err := g.ResetCycle("acme", "c2"); err != nil {
		t.Fatalf("ResetCycle failed: %v", err)
	}
	u := mustUsage(t, g, "acme")
	if u.Cycle != "c2" || u.OwnUsed != 0 || u.SharedUsed != 0 {
		t.Fatalf("usage after reset = %+v, want cycle c2 with zero usage", u)
	}
	d := submitBatch(t, g, "acme", "b3", "c2", 3, impl.PriorityInfo, 2)
	if !d.Admitted {
		t.Fatalf("batch in new cycle rejected: %+v", d)
	}
	if err := g.ResetCycle("acme", "c2"); !errors.Is(err, impl.ErrCycleUnchanged) {
		t.Fatalf("same cycle error = %v, want ErrCycleUnchanged", err)
	}
	if err := g.ResetCycle("acme", " "); !errors.Is(err, impl.ErrInvalidCycle) {
		t.Fatalf("blank cycle error = %v, want ErrInvalidCycle", err)
	}
}

func TestRecoveringRequiresCriticalBatches(t *testing.T) {
	g := impl.NewLogSheddingGovernor(impl.GovernorConfig{SharedLimit: 5, CriticalReserve: 0, MaxBatchLines: 100, MaxTenants: 4, DropRecordLimit: 4, RecoverAfter: 1})
	registerTenant(t, g, "acme", 5)

	rejected := submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 20)
	if rejected.Admitted {
		t.Fatalf("batch should have been shed: %+v", rejected)
	}
	if u := mustUsage(t, g, "acme"); u.State != impl.StateShedding {
		t.Fatalf("State = %q, want shedding", u.State)
	}

	if err := g.ResetCycle("acme", "c2"); err != nil {
		t.Fatalf("ResetCycle failed: %v", err)
	}
	if state, err := g.State("acme"); err != nil || state != impl.StateRecovering {
		t.Fatalf("state after reset = %q err=%v, want recovering", state, err)
	}
	if _, err := g.SubmitBatch("acme", "b2", "c2", 2, impl.PriorityInfo, 1); !errors.Is(err, impl.ErrRecovering) {
		t.Fatalf("info during recovery error = %v, want ErrRecovering", err)
	}
	d := submitBatch(t, g, "acme", "b3", "c2", 3, impl.PriorityAudit, 1)
	if !d.Admitted {
		t.Fatalf("audit during recovery rejected: %+v", d)
	}
	if state, _ := g.State("acme"); state != impl.StateNormal {
		t.Fatalf("State = %q, want normal after recovery batches", state)
	}
	submitBatch(t, g, "acme", "b4", "c2", 4, impl.PriorityInfo, 1)
}

func TestSetPriorityRelabelsWithoutUsageChange(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 100)
	submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 4)

	if err := g.SetPriority("acme", "b1", impl.PriorityAudit); err != nil {
		t.Fatalf("SetPriority failed: %v", err)
	}
	if err := g.SetPriority("acme", "b1", impl.Priority("trace")); !errors.Is(err, impl.ErrInvalidPriority) {
		t.Fatalf("bad priority error = %v, want ErrInvalidPriority", err)
	}
	if err := g.SetPriority("acme", "b-missing", impl.PriorityError); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("unknown batch error = %v, want ErrBatchNotFound", err)
	}
	if err := g.SetPriority("ghost", "b1", impl.PriorityError); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantNotFound", err)
	}
	if u := mustUsage(t, g, "acme"); u.OwnUsed != 4 || u.Admitted != 4 {
		t.Fatalf("usage changed by relabel: %+v", u)
	}
}

func TestUsageReportsCountersAndState(t *testing.T) {
	g := newGovernor()
	registerTenant(t, g, "acme", 100)
	submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 10)
	submitBatch(t, g, "acme", "b2", impl.DefaultCycle, 2, impl.PriorityWarning, 5)

	u := mustUsage(t, g, "acme")
	if u.Admitted != 15 || u.Dropped != 0 || u.Late != 0 {
		t.Fatalf("usage = %+v, want admitted 15 dropped 0 late 0", u)
	}
	state, err := g.State("acme")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if state != impl.StateNormal {
		t.Fatalf("State = %q, want normal", state)
	}
	if _, err := g.Usage("ghost"); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown usage error = %v, want ErrTenantNotFound", err)
	}
	if _, err := g.State("ghost"); !errors.Is(err, impl.ErrTenantNotFound) {
		t.Fatalf("unknown state error = %v, want ErrTenantNotFound", err)
	}
}

func TestSnapshotRestoreKeepsCycleCountersAndState(t *testing.T) {
	g := impl.NewLogSheddingGovernor(impl.GovernorConfig{SharedLimit: 10, CriticalReserve: 0, MaxBatchLines: 100, MaxTenants: 4, DropRecordLimit: 5, RecoverAfter: 1})
	registerTenant(t, g, "acme", 5)
	submitBatch(t, g, "acme", "b1", impl.DefaultCycle, 1, impl.PriorityInfo, 3)
	rejected := submitBatch(t, g, "acme", "b2", impl.DefaultCycle, 2, impl.PriorityInfo, 20)
	if rejected.Admitted {
		t.Fatalf("second batch should have been shed: %+v", rejected)
	}
	if err := g.RegisterDrop("acme", "b3", "upstream overflow", 2); err != nil {
		t.Fatalf("RegisterDrop failed: %v", err)
	}
	before := mustUsage(t, g, "acme")

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewLogSheddingGovernor(impl.GovernorConfig{SharedLimit: 99, CriticalReserve: 9, MaxBatchLines: 9, MaxTenants: 2, DropRecordLimit: 1, RecoverAfter: 5})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after := mustUsage(t, restored, "acme")
	if after.Cycle != before.Cycle || after.OwnLimit != before.OwnLimit || after.OwnUsed != before.OwnUsed {
		t.Fatalf("restored usage = %+v, want %+v", after, before)
	}
	if after.Admitted != before.Admitted || after.Dropped != before.Dropped || after.State != before.State {
		t.Fatalf("restored counters = %+v, want %+v", after, before)
	}
	if drops := restored.Drops("acme"); len(drops) != 1 || drops[0].BatchID != "b3" {
		t.Fatalf("restored drops = %+v", drops)
	}
}
