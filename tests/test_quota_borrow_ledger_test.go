package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-cloud2-05"
)

func res(cpu, memory int64) impl.Resource {
	return impl.Resource{CPU: cpu, Memory: memory}
}

func newLedger() *impl.QuotaBorrowLedger {
	return impl.NewQuotaBorrowLedger(impl.LedgerConfig{Pool: res(1000, 1000)})
}

func mustNamespace(t *testing.T, l *impl.QuotaBorrowLedger, namespace string, cpu, memory int64) {
	t.Helper()
	if err := l.SetQuota(namespace, res(cpu, memory)); err != nil {
		t.Fatalf("SetQuota(%s) failed: %v", namespace, err)
	}
}

func mustBorrow(t *testing.T, l *impl.QuotaBorrowLedger, namespace string, cpu, memory int64, priority int) impl.Lease {
	t.Helper()
	lease, err := l.Borrow(namespace, res(cpu, memory), priority)
	if err != nil {
		t.Fatalf("Borrow(%s) failed: %v", namespace, err)
	}
	return lease
}

func TestSetSharedPoolValidation(t *testing.T) {
	l := newLedger()

	if err := l.SetSharedPool(res(-1, 0)); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("negative pool error = %v, want ErrInvalidResource", err)
	}
	mustNamespace(t, l, "a", 100, 100)
	mustBorrow(t, l, "a", 20, 20, 0)
	if err := l.SetSharedPool(res(10, 100)); !errors.Is(err, impl.ErrPoolTooLow) {
		t.Fatalf("shrunken pool error = %v, want ErrPoolTooLow", err)
	}
	pool := l.SharedPool()
	if pool.CPU != 1000 || pool.Memory != 1000 {
		t.Fatalf("SharedPool = %+v, want 1000/1000", pool)
	}
	if err := l.SetSharedPool(res(2000, 2000)); err != nil {
		t.Fatalf("growing pool failed: %v", err)
	}
	if pool := l.SharedPool(); pool.CPU != 2000 || pool.Memory != 2000 {
		t.Fatalf("SharedPool = %+v, want 2000/2000", pool)
	}
}

func TestSetQuotaValidatesAndEnforcesNamespaceLimit(t *testing.T) {
	l := impl.NewQuotaBorrowLedger(impl.LedgerConfig{Pool: res(1000, 1000), MaxNamespaces: 1})

	if err := l.SetQuota(" ", res(1, 1)); !errors.Is(err, impl.ErrInvalidNamespace) {
		t.Fatalf("blank namespace error = %v, want ErrInvalidNamespace", err)
	}
	if err := l.SetQuota("a", res(-1, 0)); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("negative quota error = %v, want ErrInvalidResource", err)
	}
	mustNamespace(t, l, "a", 10, 20)
	quota, ok := l.Quota("a")
	if !ok || quota.CPU != 10 || quota.Memory != 20 {
		t.Fatalf("Quota(a) = %+v ok=%v, want 10/20", quota, ok)
	}
	if err := l.SetQuota("b", res(1, 1)); !errors.Is(err, impl.ErrNamespaceLimit) {
		t.Fatalf("namespace limit error = %v, want ErrNamespaceLimit", err)
	}
}

func TestSetQuotaRejectsBelowOutstanding(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)
	mustBorrow(t, l, "a", 3, 3, 0)

	if err := l.SetQuota("a", res(2, 10)); !errors.Is(err, impl.ErrQuotaTooLow) {
		t.Fatalf("shrinking quota error = %v, want ErrQuotaTooLow", err)
	}
	quota, ok := l.Quota("a")
	if !ok || quota.CPU != 10 {
		t.Fatalf("Quota(a) = %+v ok=%v, want cpu 10", quota, ok)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 7 || available.Memory != 7 {
		t.Fatalf("Available = %+v, want 7/7", available)
	}
}

func TestBorrowDeductsFromPoolAndNamespace(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 20)

	lease := mustBorrow(t, l, "a", 3, 4, 2)
	if lease.ID == "" || lease.Namespace != "a" || lease.Priority != 2 || !lease.Active || lease.CreatedAt == 0 {
		t.Fatalf("lease = %+v, want bound active lease", lease)
	}
	if lease.Amount.CPU != 3 || lease.Amount.Memory != 4 {
		t.Fatalf("lease amount = %+v, want 3/4", lease.Amount)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 7 || available.Memory != 16 {
		t.Fatalf("Available = %+v, want 7/16", available)
	}
	usage, err := l.Usage("a")
	if err != nil {
		t.Fatalf("Usage failed: %v", err)
	}
	if usage.Quota.CPU != 10 || usage.Quota.Memory != 20 || usage.Borrowed.CPU != 3 || usage.Borrowed.Memory != 4 || usage.Available.CPU != 7 || usage.Available.Memory != 16 {
		t.Fatalf("Usage = %+v, want quota 10/20 borrowed 3/4 available 7/16", usage)
	}
}

func TestBorrowRejectsUnknownNamespaceAndInvalidRequest(t *testing.T) {
	l := newLedger()
	if _, err := l.Borrow("ghost", res(1, 1), 0); !errors.Is(err, impl.ErrNamespaceUnknown) {
		t.Fatalf("unknown namespace error = %v, want ErrNamespaceUnknown", err)
	}
	mustNamespace(t, l, "a", 10, 10)
	if _, err := l.Borrow("a", res(0, 0), 0); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("zero request error = %v, want ErrInvalidResource", err)
	}
	if _, err := l.Borrow("a", res(-1, 1), 0); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("negative request error = %v, want ErrInvalidResource", err)
	}
	if _, err := l.Borrow("a", res(1, 1), 10); !errors.Is(err, impl.ErrPriorityRange) {
		t.Fatalf("high priority error = %v, want ErrPriorityRange", err)
	}
	if _, err := l.Borrow("a", res(1, 1), -1); !errors.Is(err, impl.ErrPriorityRange) {
		t.Fatalf("negative priority error = %v, want ErrPriorityRange", err)
	}
}

func TestBorrowRejectsOverNamespaceQuota(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 5, 5)
	mustBorrow(t, l, "a", 3, 3, 0)

	if _, err := l.Borrow("a", res(3, 3), 0); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("over quota error = %v, want ErrQuotaExceeded", err)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 2 || available.Memory != 2 {
		t.Fatalf("Available = %+v, want 2/2", available)
	}
	usage, err := l.Usage("a")
	if err != nil {
		t.Fatalf("Usage failed: %v", err)
	}
	if usage.Borrowed.CPU != 3 || usage.Borrowed.Memory != 3 {
		t.Fatalf("Borrowed = %+v, want 3/3", usage.Borrowed)
	}
}

func TestReturnReleasesLease(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)
	lease := mustBorrow(t, l, "a", 3, 3, 0)

	if err := l.Return(lease.ID); err != nil {
		t.Fatalf("Return failed: %v", err)
	}
	got, ok := l.Lease(lease.ID)
	if !ok || got.Active {
		t.Fatalf("returned lease = %+v ok=%v, want inactive", got, ok)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 10 || available.Memory != 10 {
		t.Fatalf("Available = %+v, want 10/10", available)
	}
	if err := l.Return("ghost"); !errors.Is(err, impl.ErrLeaseNotFound) {
		t.Fatalf("unknown return error = %v, want ErrLeaseNotFound", err)
	}
}

func TestLeaseLookupAndListing(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)
	first := mustBorrow(t, l, "a", 1, 1, 2)
	second := mustBorrow(t, l, "a", 2, 2, 1)

	got, ok := l.Lease(first.ID)
	if !ok || got.ID != first.ID || got.Namespace != "a" || got.Priority != 2 || !got.Active {
		t.Fatalf("Lease(first) = %+v ok=%v", got, ok)
	}
	list := l.Leases()
	if len(list) != 2 {
		t.Fatalf("Leases length = %d, want 2", len(list))
	}
	if list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("Leases order = [%s %s], want [%s %s]", list[0].ID, list[1].ID, first.ID, second.ID)
	}
}

func TestReclaimReleasesEligibleLease(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)
	lease := mustBorrow(t, l, "a", 4, 4, 3)

	ids, err := l.Reclaim(3)
	if err != nil {
		t.Fatalf("Reclaim failed: %v", err)
	}
	if len(ids) != 1 || ids[0] != lease.ID {
		t.Fatalf("Reclaim = %v, want [%s]", ids, lease.ID)
	}
	got, ok := l.Lease(lease.ID)
	if !ok || got.Active {
		t.Fatalf("reclaimed lease = %+v ok=%v, want inactive", got, ok)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 10 || available.Memory != 10 {
		t.Fatalf("Available = %+v, want 10/10", available)
	}
	again, err := l.Reclaim(3)
	if err != nil || len(again) != 0 {
		t.Fatalf("second Reclaim = (%v,%v), want empty", again, err)
	}
}

func TestReclaimKeepsHigherPriorityBorrow(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)
	low := mustBorrow(t, l, "a", 2, 2, 1)
	high := mustBorrow(t, l, "a", 3, 3, 5)

	ids, err := l.Reclaim(3)
	if err != nil {
		t.Fatalf("Reclaim failed: %v", err)
	}
	if len(ids) != 1 || ids[0] != low.ID {
		t.Fatalf("Reclaim = %v, want only the low priority lease", ids)
	}
	got, ok := l.Lease(high.ID)
	if !ok || !got.Active {
		t.Fatalf("high priority lease = %+v ok=%v, want active", got, ok)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 7 || available.Memory != 7 {
		t.Fatalf("Available = %+v, want 7/7", available)
	}
}

func TestLeaseLimit(t *testing.T) {
	l := impl.NewQuotaBorrowLedger(impl.LedgerConfig{Pool: res(1000, 1000), MaxLeases: 1})
	mustNamespace(t, l, "a", 100, 100)
	mustBorrow(t, l, "a", 1, 1, 0)

	if _, err := l.Borrow("a", res(1, 1), 0); !errors.Is(err, impl.ErrLeaseLimit) {
		t.Fatalf("lease limit error = %v, want ErrLeaseLimit", err)
	}
}

func TestSnapshotRestoreKeepsActiveLeases(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)
	lease := mustBorrow(t, l, "a", 4, 4, 1)
	snap, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Return(lease.ID); err != nil {
		t.Fatalf("Return failed: %v", err)
	}
	if err := l.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, ok := l.Lease(lease.ID)
	if !ok || !got.Active {
		t.Fatalf("restored lease = %+v ok=%v, want active", got, ok)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 6 || available.Memory != 6 {
		t.Fatalf("Available = %+v, want 6/6", available)
	}
	if err := l.Return(lease.ID); err != nil {
		t.Fatalf("Return after restore failed: %v", err)
	}
	available, err = l.Available("a")
	if err != nil {
		t.Fatalf("Available after return failed: %v", err)
	}
	if available.CPU != 10 || available.Memory != 10 {
		t.Fatalf("Available after return = %+v, want 10/10", available)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)
	lease := mustBorrow(t, l, "a", 4, 4, 1)

	if err := l.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	got, ok := l.Lease(lease.ID)
	if !ok || !got.Active {
		t.Fatalf("lease after bad restore = %+v ok=%v, want active", got, ok)
	}
}

func TestAvailableUsesSmallerOfPoolAndQuota(t *testing.T) {
	l := impl.NewQuotaBorrowLedger(impl.LedgerConfig{Pool: res(5, 5)})
	mustNamespace(t, l, "a", 100, 100)

	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 5 || available.Memory != 5 {
		t.Fatalf("Available = %+v, want 5/5 from the pool", available)
	}
	mustBorrow(t, l, "a", 2, 2, 0)
	available, err = l.Available("a")
	if err != nil {
		t.Fatalf("Available after borrow failed: %v", err)
	}
	if available.CPU != 3 || available.Memory != 3 {
		t.Fatalf("Available = %+v, want 3/3", available)
	}
	if err := l.SetSharedPool(res(50, 50)); err != nil {
		t.Fatalf("SetSharedPool failed: %v", err)
	}
	available, err = l.Available("a")
	if err != nil {
		t.Fatalf("Available after pool growth failed: %v", err)
	}
	if available.CPU != 48 || available.Memory != 48 {
		t.Fatalf("Available = %+v, want 48/48 from the pool", available)
	}
}

func TestConcurrentBorrowsWithinNamespaceDoNotOversell(t *testing.T) {
	l := newLedger()
	mustNamespace(t, l, "a", 10, 10)

	var wg sync.WaitGroup
	leases := make(chan impl.Lease, 20)
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := l.Borrow("a", res(1, 1), 0)
			if err != nil {
				errs <- err
				return
			}
			leases <- lease
		}()
	}
	wg.Wait()
	close(leases)
	close(errs)

	success := 0
	for range leases {
		success++
	}
	if success != 10 {
		t.Fatalf("successful borrows = %d, want exactly 10", success)
	}
	failures := 0
	for err := range errs {
		if !errors.Is(err, impl.ErrQuotaExceeded) {
			t.Fatalf("unexpected borrow error: %v", err)
		}
		failures++
	}
	if failures != 10 {
		t.Fatalf("rejected borrows = %d, want exactly 10", failures)
	}
	available, err := l.Available("a")
	if err != nil {
		t.Fatalf("Available failed: %v", err)
	}
	if available.CPU != 0 || available.Memory != 0 {
		t.Fatalf("Available = %+v, want 0/0", available)
	}
	if got := len(l.Leases()); got != 10 {
		t.Fatalf("Leases length = %d, want 10", got)
	}
}
