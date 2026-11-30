package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-infra-sre-04"
)

func newPool() *impl.ConnectionPoolGovernor {
	return impl.NewConnectionPoolGovernor(impl.PoolConfig{MaxSize: 3, MaxWaiters: 8, MaxLifetimeMillis: 3600000})
}

func registerPoolTenant(t *testing.T, p *impl.ConnectionPoolGovernor, tenant string, quota int) {
	t.Helper()
	if err := p.SetTenantQuota(tenant, quota); err != nil {
		t.Fatalf("SetTenantQuota(%s) failed: %v", tenant, err)
	}
}

func mustAcquire(t *testing.T, p *impl.ConnectionPoolGovernor, tenant string) impl.Lease {
	t.Helper()
	lease, err := p.Acquire(tenant)
	if err != nil {
		t.Fatalf("Acquire(%s) failed: %v", tenant, err)
	}
	return lease
}

func mustReserve(t *testing.T, p *impl.ConnectionPoolGovernor, tenant string) impl.Ticket {
	t.Helper()
	ticket, err := p.Reserve(tenant)
	if err != nil {
		t.Fatalf("Reserve(%s) failed: %v", tenant, err)
	}
	return ticket
}

func TestAcquireCreatesUpToMaxSize(t *testing.T) {
	p := impl.NewConnectionPoolGovernor(impl.PoolConfig{MaxSize: 2, MaxWaiters: 4, MaxLifetimeMillis: 3600000})
	registerPoolTenant(t, p, "acme", 5)

	first := mustAcquire(t, p, "acme")
	second := mustAcquire(t, p, "acme")
	if first.ConnID == 0 || second.ConnID == 0 || first.ConnID == second.ConnID {
		t.Fatalf("connection ids = %d/%d, want two distinct positive ids", first.ConnID, second.ConnID)
	}
	if _, err := p.Acquire("acme"); !errors.Is(err, impl.ErrPoolExhausted) {
		t.Fatalf("third acquire error = %v, want ErrPoolExhausted", err)
	}
	stats := p.Stats()
	if stats.Total != 2 || stats.Leased != 2 || stats.Idle != 0 {
		t.Fatalf("stats = %+v, want total=2 leased=2 idle=0", stats)
	}
}

func TestAcquireValidatesTenant(t *testing.T) {
	p := newPool()

	if _, err := p.Acquire("  "); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := p.Acquire("ghost"); !errors.Is(err, impl.ErrTenantUnknown) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantUnknown", err)
	}
}

func TestReleaseReturnsConnectionToIdle(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 2)
	lease := mustAcquire(t, p, "acme")

	grant, err := p.Release(lease.ID, true)
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if grant.Granted {
		t.Fatalf("grant without waiters = %+v, want not granted", grant)
	}
	stats := p.Stats()
	if stats.Idle != 1 || stats.Leased != 0 {
		t.Fatalf("stats = %+v, want idle=1 leased=0", stats)
	}
	idle := p.Idle()
	if len(idle) != 1 || idle[0].ID != lease.ConnID {
		t.Fatalf("idle = %+v, want connection %d", idle, lease.ConnID)
	}

	again := mustAcquire(t, p, "acme")
	if again.ConnID != lease.ConnID {
		t.Fatalf("reacquired connection = %d, want idle connection %d", again.ConnID, lease.ConnID)
	}
}

func TestReleaseUnknownLeaseRejected(t *testing.T) {
	p := newPool()

	if _, err := p.Release(999, true); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("unknown lease error = %v, want ErrLeaseNotFound", err)
	}
	if _, err := p.Release(-1, false); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("negative lease error = %v, want ErrLeaseNotFound", err)
	}
}

func TestTenantQuotaLimitsLeases(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 1)
	registerPoolTenant(t, p, "globex", 1)

	mustAcquire(t, p, "acme")
	if _, err := p.Acquire("acme"); !errors.Is(err, impl.ErrTenantQuotaExceeded) {
		t.Fatalf("second acme lease error = %v, want ErrTenantQuotaExceeded", err)
	}
	mustAcquire(t, p, "globex")
	if stats := p.Stats(); stats.Leased != 2 {
		t.Fatalf("Leased = %d, want 2", stats.Leased)
	}
}

func TestSetTenantQuotaLoweringKeepsLeases(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 3)
	mustAcquire(t, p, "acme")
	mustAcquire(t, p, "acme")

	if err := p.SetTenantQuota("acme", 1); err != nil {
		t.Fatalf("SetTenantQuota lowering failed: %v", err)
	}
	if stats := p.Stats(); stats.Leased != 2 {
		t.Fatalf("Leased after lowering = %d, want 2", stats.Leased)
	}
	if _, err := p.Acquire("acme"); !errors.Is(err, impl.ErrTenantQuotaExceeded) {
		t.Fatalf("acquire after lowering error = %v, want ErrTenantQuotaExceeded", err)
	}
	if err := p.SetTenantQuota("  ", 1); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if err := p.SetTenantQuota("acme", 0); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("zero quota error = %v, want ErrInvalidQuota", err)
	}
}

func TestSetMaxSizeReclaimsIdleAndBumpsGeneration(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 5)
	first := mustAcquire(t, p, "acme")
	mustAcquire(t, p, "acme")
	mustAcquire(t, p, "acme")
	if _, err := p.Release(first.ID, true); err != nil {
		t.Fatalf("Release(first) failed: %v", err)
	}
	generationBefore := p.Stats().Generation

	if err := p.SetMaxSize(1); err != nil {
		t.Fatalf("SetMaxSize(1) failed: %v", err)
	}
	stats := p.Stats()
	if stats.Total != 2 || stats.Leased != 2 || stats.Idle != 0 {
		t.Fatalf("stats after lowering = %+v, want total=2 leased=2 idle=0", stats)
	}
	if stats.Generation <= generationBefore {
		t.Fatalf("Generation = %d, want greater than %d", stats.Generation, generationBefore)
	}
	if err := p.SetMaxSize(3); err != nil {
		t.Fatalf("SetMaxSize(3) failed: %v", err)
	}
	lease := mustAcquire(t, p, "acme")
	if lease.Generation != p.Stats().Generation {
		t.Fatalf("new lease generation = %d, want current %d", lease.Generation, p.Stats().Generation)
	}
	if err := p.SetMaxSize(0); !errors.Is(err, impl.ErrInvalidMaxSize) {
		t.Fatalf("zero max size error = %v, want ErrInvalidMaxSize", err)
	}
}

func TestReclaimIdleClosesLeastRecentlyUsed(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 5)
	first := mustAcquire(t, p, "acme")
	second := mustAcquire(t, p, "acme")
	third := mustAcquire(t, p, "acme")
	for _, lease := range []impl.Lease{first, second, third} {
		if _, err := p.Release(lease.ID, true); err != nil {
			t.Fatalf("Release(%d) failed: %v", lease.ID, err)
		}
	}

	if _, err := p.ReclaimIdle(-1); !errors.Is(err, impl.ErrInvalidLimit) {
		t.Fatalf("negative limit error = %v, want ErrInvalidLimit", err)
	}
	closed, err := p.ReclaimIdle(1)
	if err != nil {
		t.Fatalf("ReclaimIdle failed: %v", err)
	}
	if closed != 2 {
		t.Fatalf("closed = %d, want 2", closed)
	}
	idle := p.Idle()
	if len(idle) != 1 || idle[0].ID != third.ConnID {
		t.Fatalf("remaining idle = %+v, want most recent connection %d", idle, third.ConnID)
	}
	if stats := p.Stats(); stats.Reclaimed != 2 || stats.Total != 1 {
		t.Fatalf("stats = %+v, want reclaimed=2 total=1", stats)
	}
}

func TestReserveQueueIsFIFO(t *testing.T) {
	p := impl.NewConnectionPoolGovernor(impl.PoolConfig{MaxSize: 1, MaxWaiters: 4, MaxLifetimeMillis: 3600000})
	registerPoolTenant(t, p, "acme", 3)
	mustAcquire(t, p, "acme")

	first := mustReserve(t, p, "acme")
	second := mustReserve(t, p, "acme")
	queue := p.WaitQueue()
	if len(queue) != 2 {
		t.Fatalf("wait queue = %+v, want 2 tickets", queue)
	}
	if queue[0].ID != first.ID || queue[1].ID != second.ID {
		t.Fatalf("queue order = [%d %d], want [%d %d]", queue[0].ID, queue[1].ID, first.ID, second.ID)
	}
	if first.ID >= second.ID {
		t.Fatalf("ticket ids = %d then %d, want increasing", first.ID, second.ID)
	}
}

func TestReleaseGrantsHeadOfQueue(t *testing.T) {
	p := impl.NewConnectionPoolGovernor(impl.PoolConfig{MaxSize: 1, MaxWaiters: 4, MaxLifetimeMillis: 3600000})
	registerPoolTenant(t, p, "acme", 3)
	registerPoolTenant(t, p, "globex", 3)
	lease := mustAcquire(t, p, "acme")
	first := mustReserve(t, p, "acme")
	second := mustReserve(t, p, "globex")

	grant, err := p.Release(lease.ID, true)
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if !grant.Granted || grant.TicketID != first.ID {
		t.Fatalf("grant = %+v, want head ticket %d", grant, first.ID)
	}
	if grant.Lease.Tenant != "acme" || grant.Lease.ConnID != lease.ConnID {
		t.Fatalf("granted lease = %+v, want acme on connection %d", grant.Lease, lease.ConnID)
	}
	queue := p.WaitQueue()
	if len(queue) != 1 || queue[0].ID != second.ID {
		t.Fatalf("queue after grant = %+v, want only ticket %d", queue, second.ID)
	}
	if stats := p.Stats(); stats.Waiting != 1 || stats.Leased != 1 || stats.Idle != 0 {
		t.Fatalf("stats = %+v, want waiting=1 leased=1 idle=0", stats)
	}
}

func TestReserveQueueCapEnforced(t *testing.T) {
	p := impl.NewConnectionPoolGovernor(impl.PoolConfig{MaxSize: 1, MaxWaiters: 1, MaxLifetimeMillis: 3600000})
	registerPoolTenant(t, p, "acme", 3)
	mustAcquire(t, p, "acme")
	mustReserve(t, p, "acme")

	if _, err := p.Reserve("acme"); !errors.Is(err, impl.ErrWaitQueueFull) {
		t.Fatalf("second reservation error = %v, want ErrWaitQueueFull", err)
	}
	if queue := p.WaitQueue(); len(queue) != 1 {
		t.Fatalf("queue = %+v, want one ticket", queue)
	}
}

func TestReserveValidatesTenant(t *testing.T) {
	p := newPool()

	if _, err := p.Reserve("  "); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidTenant", err)
	}
	if _, err := p.Reserve("ghost"); !errors.Is(err, impl.ErrTenantUnknown) {
		t.Fatalf("unknown tenant error = %v, want ErrTenantUnknown", err)
	}
}

func TestDiscardClosesLeasedConnection(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 2)
	lease := mustAcquire(t, p, "acme")

	if err := p.Discard(lease.ID); err != nil {
		t.Fatalf("Discard failed: %v", err)
	}
	stats := p.Stats()
	if stats.Total != 0 || stats.Leased != 0 || stats.Closed != 1 {
		t.Fatalf("stats = %+v, want total=0 leased=0 closed=1", stats)
	}
	if err := p.Discard(lease.ID); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("second discard error = %v, want ErrLeaseNotFound", err)
	}
}

func TestDrainRejectsSecondCallAndCompletes(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 2)
	lease := mustAcquire(t, p, "acme")

	if err := p.Drain(); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	if stats := p.Stats(); !stats.Draining {
		t.Fatalf("Draining = false, want true")
	}
	if err := p.Drain(); !errors.Is(err, impl.ErrDrainInProgress) {
		t.Fatalf("second drain error = %v, want ErrDrainInProgress", err)
	}
	if _, err := p.Release(lease.ID, true); err != nil {
		t.Fatalf("Release during drain failed: %v", err)
	}
	stats := p.Stats()
	if stats.Total != 0 || stats.Leased != 0 || stats.Idle != 0 {
		t.Fatalf("stats after drain = %+v, want empty pool", stats)
	}
	if stats.Draining {
		t.Fatal("Draining = true after every lease returned, want false")
	}
}

func TestSnapshotRestoreKeepsConfigQuotasAndIdle(t *testing.T) {
	p := newPool()
	registerPoolTenant(t, p, "acme", 2)
	mustAcquire(t, p, "acme")
	second := mustAcquire(t, p, "acme")
	if _, err := p.Release(second.ID, true); err != nil {
		t.Fatalf("Release(second) failed: %v", err)
	}

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewConnectionPoolGovernor(impl.PoolConfig{MaxSize: 9, MaxWaiters: 2, MaxLifetimeMillis: 1000})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := restored.Stats()
	if stats.Total != 2 || stats.Idle != 1 || stats.Leased != 1 {
		t.Fatalf("restored stats = %+v, want total=2 idle=1 leased=1", stats)
	}
	idle := restored.Idle()
	if len(idle) != 1 || idle[0].ID != second.ConnID {
		t.Fatalf("restored idle = %+v, want connection %d", idle, second.ConnID)
	}

	mustAcquire(t, restored, "acme")
	if _, err := restored.Acquire("acme"); !errors.Is(err, impl.ErrTenantQuotaExceeded) {
		t.Fatalf("restored quota error = %v, want ErrTenantQuotaExceeded", err)
	}
}
