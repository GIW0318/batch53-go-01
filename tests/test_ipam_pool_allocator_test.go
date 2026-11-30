package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-infra-cloud-03"
)

var ipamBase = time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)

func ipamConfig() impl.AllocatorConfig {
	return impl.AllocatorConfig{
		QuarantinePeriod: 10 * time.Minute,
		MaxBlocksPerPool: 256,
		MaxQuarantine:    32,
		MaxReservations:  32,
	}
}

func newIpam(cfg impl.AllocatorConfig) *impl.IpamPoolAllocator {
	a := impl.NewIpamPoolAllocator(cfg)
	a.SetNow(ipamBase)
	return a
}

func ipv4Pool(name string) impl.PoolSpec {
	return impl.PoolSpec{Name: name, IPv4CIDR: "10.0.0.0/24", IPv4Prefix: 26}
}

func mustCreatePool(t *testing.T, a *impl.IpamPoolAllocator, spec impl.PoolSpec) {
	t.Helper()
	if err := a.CreatePool(spec); err != nil {
		t.Fatalf("CreatePool(%s) failed: %v", spec.Name, err)
	}
}

func TestCreatePoolRejectsBlankName(t *testing.T) {
	a := newIpam(ipamConfig())
	if err := a.CreatePool(impl.PoolSpec{Name: "  ", IPv4CIDR: "10.0.0.0/24", IPv4Prefix: 26}); !errors.Is(err, impl.ErrInvalidPool) {
		t.Fatalf("blank pool name error = %v, want ErrInvalidPool", err)
	}
	if _, err := a.PoolStatus("  "); !errors.Is(err, impl.ErrPoolNotFound) {
		t.Fatalf("status of rejected pool error = %v, want ErrPoolNotFound", err)
	}
}

func TestCreatePoolRejectsMalformedCIDR(t *testing.T) {
	a := newIpam(ipamConfig())
	if err := a.CreatePool(impl.PoolSpec{Name: "bad", IPv4CIDR: "10.0.0.0/33", IPv4Prefix: 26}); !errors.Is(err, impl.ErrInvalidCIDR) {
		t.Fatalf("prefix 33 cidr error = %v, want ErrInvalidCIDR", err)
	}
	if err := a.CreatePool(impl.PoolSpec{Name: "worse", IPv4CIDR: "not-a-cidr", IPv4Prefix: 26}); !errors.Is(err, impl.ErrInvalidCIDR) {
		t.Fatalf("garbage cidr error = %v, want ErrInvalidCIDR", err)
	}
}

func TestCreatePoolRejectsPrefixOutsideRange(t *testing.T) {
	a := newIpam(ipamConfig())
	if err := a.CreatePool(impl.PoolSpec{Name: "p", IPv4CIDR: "10.0.0.0/24", IPv4Prefix: 20}); !errors.Is(err, impl.ErrInvalidPrefix) {
		t.Fatalf("prefix shorter than pool error = %v, want ErrInvalidPrefix", err)
	}
	if err := a.CreatePool(impl.PoolSpec{Name: "p", IPv4CIDR: "10.0.0.0/24", IPv4Prefix: 40}); !errors.Is(err, impl.ErrInvalidPrefix) {
		t.Fatalf("prefix beyond family error = %v, want ErrInvalidPrefix", err)
	}
	mustCreatePool(t, a, ipv4Pool("p"))
}

func TestCreatePoolRejectsDuplicateName(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))
	if err := a.CreatePool(ipv4Pool("p")); !errors.Is(err, impl.ErrPoolExists) {
		t.Fatalf("duplicate pool error = %v, want ErrPoolExists", err)
	}
	status, err := a.PoolStatus("p")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.TotalBlocks != 4 || status.FreeBlocks != 4 {
		t.Fatalf("status after duplicate = %+v, want total=4 free=4", status)
	}
}

func TestCreatePoolSplitsBlocksByPrefix(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))

	status, err := a.PoolStatus("p")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.Name != "p" || status.TotalBlocks != 4 || status.FreeBlocks != 4 {
		t.Fatalf("status = %+v, want total=4 free=4", status)
	}
	blocks, err := a.Blocks("p", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("Blocks failed: %v", err)
	}
	if len(blocks) != 4 {
		t.Fatalf("block count = %d, want 4", len(blocks))
	}
	seen := make(map[string]bool)
	for _, b := range blocks {
		if b.Family != impl.FamilyIPv4 || b.State != impl.BlockFree {
			t.Fatalf("block = %+v, want free ipv4 block", b)
		}
		if seen[b.CIDR] {
			t.Fatalf("duplicate block cidr %s", b.CIDR)
		}
		seen[b.CIDR] = true
	}
}

func TestDelegateAllocatesWholeBlock(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))

	d, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("Delegate failed: %v", err)
	}
	if d.ID == "" || d.Pool != "p" || d.Tenant != "tenant-a" || d.State != impl.DelegationActive {
		t.Fatalf("delegation = %+v, want active delegation of tenant-a", d)
	}
	if len(d.Blocks) != 1 || d.Blocks[0] == "" || d.IPv4Block != d.Blocks[0] {
		t.Fatalf("delegation blocks = %+v, want one ipv4 block", d)
	}
	status, err := a.PoolStatus("p")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.FreeBlocks != 3 || status.DelegatedBlocks != 1 {
		t.Fatalf("status after delegate = %+v, want free=3 delegated=1", status)
	}
}

func TestDelegateRejectsUnknownPoolOrFamily(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))

	if _, err := a.Delegate("missing", "t", impl.FamilyIPv4); !errors.Is(err, impl.ErrPoolNotFound) {
		t.Fatalf("unknown pool error = %v, want ErrPoolNotFound", err)
	}
	if _, err := a.Delegate("p", "t", "ipx"); !errors.Is(err, impl.ErrInvalidFamily) {
		t.Fatalf("unknown family error = %v, want ErrInvalidFamily", err)
	}
	if _, err := a.Delegate("p", "t", impl.FamilyIPv6); !errors.Is(err, impl.ErrInvalidFamily) {
		t.Fatalf("absent family error = %v, want ErrInvalidFamily", err)
	}
}

func TestDelegateFailsWhenNoFreeBlock(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))

	for i := 0; i < 4; i++ {
		if _, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4); err != nil {
			t.Fatalf("Delegate %d failed: %v", i, err)
		}
	}
	if _, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4); !errors.Is(err, impl.ErrNoFreeBlock) {
		t.Fatalf("exhausted pool error = %v, want ErrNoFreeBlock", err)
	}
	status, err := a.PoolStatus("p")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.FreeBlocks != 0 || status.DelegatedBlocks != 4 {
		t.Fatalf("status after exhaustion = %+v, want free=0 delegated=4", status)
	}
}

func TestDelegateDualStackReturnsPairedBlocks(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, impl.PoolSpec{
		Name:       "ds",
		IPv4CIDR:   "10.1.0.0/30",
		IPv4Prefix: 31,
		IPv6CIDR:   "2001:db8::/126",
		IPv6Prefix: 127,
	})

	d, err := a.DelegateDualStack("ds", "tenant-dual")
	if err != nil {
		t.Fatalf("DelegateDualStack failed: %v", err)
	}
	if d.IPv4Block == "" || d.IPv6Block == "" {
		t.Fatalf("dual stack delegation = %+v, want both families", d)
	}
	if len(d.Blocks) != 2 {
		t.Fatalf("dual stack block count = %d, want 2", len(d.Blocks))
	}
	status, err := a.PoolStatus("ds")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.TotalBlocks != 4 || status.DelegatedBlocks != 2 || status.FreeBlocks != 2 {
		t.Fatalf("dual stack status = %+v, want total=4 delegated=2 free=2", status)
	}
}

func TestReserveRejectsOverlapWithDelegatedBlock(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))
	d, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("Delegate failed: %v", err)
	}

	if _, err := a.Reserve("p", impl.FamilyIPv4, d.Blocks[0]); !errors.Is(err, impl.ErrOverlap) {
		t.Fatalf("reserve delegated block error = %v, want ErrOverlap", err)
	}
	status, err := a.PoolStatus("p")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.ReservedBlocks != 0 {
		t.Fatalf("reserved blocks = %d, want 0", status.ReservedBlocks)
	}
}

func TestReservedBlockIsNotDelegated(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))
	free, err := a.FreeBlocks("p", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("FreeBlocks failed: %v", err)
	}
	if len(free) != 4 {
		t.Fatalf("free block count = %d, want 4", len(free))
	}
	reserved := free[1].CIDR
	if _, err := a.Reserve("p", impl.FamilyIPv4, reserved); err != nil {
		t.Fatalf("Reserve failed: %v", err)
	}

	got := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		d, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4)
		if err != nil {
			t.Fatalf("Delegate %d failed: %v", i, err)
		}
		if d.Blocks[0] == reserved {
			t.Fatalf("delegated the reserved block %s", reserved)
		}
		got = append(got, d.Blocks[0])
	}
	if _, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4); !errors.Is(err, impl.ErrNoFreeBlock) {
		t.Fatalf("delegate after reserved error = %v, want ErrNoFreeBlock", err)
	}
	status, err := a.PoolStatus("p")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.DelegatedBlocks != 3 || status.ReservedBlocks != 1 {
		t.Fatalf("status = %+v, want delegated=3 reserved=1", status)
	}
}

func TestReleaseMovesBlockToQuarantine(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))
	d, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("Delegate failed: %v", err)
	}

	res, err := a.Release(d.ID)
	if err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if res.DelegationID != d.ID || len(res.Blocks) != 1 || res.Blocks[0] != d.Blocks[0] {
		t.Fatalf("release result = %+v, want block %s", res, d.Blocks[0])
	}
	if !res.QuarantinedUntil.Equal(ipamBase.Add(10 * time.Minute)) {
		t.Fatalf("quarantine deadline = %v, want %v", res.QuarantinedUntil, ipamBase.Add(10*time.Minute))
	}
	if res.AlreadyReleased {
		t.Fatal("first release reported as already released")
	}
	status, err := a.PoolStatus("p")
	if err != nil {
		t.Fatalf("PoolStatus failed: %v", err)
	}
	if status.DelegatedBlocks != 0 || status.QuarantinedBlocks != 1 || status.FreeBlocks != 3 {
		t.Fatalf("status after release = %+v, want delegated=0 quarantined=1 free=3", status)
	}
}

func TestSweepQuarantineFreesExpiredBlock(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))
	d, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("Delegate failed: %v", err)
	}
	if _, err := a.Release(d.ID); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	a.SetNow(ipamBase.Add(5 * time.Minute))
	n, err := a.SweepQuarantine()
	if err != nil {
		t.Fatalf("early SweepQuarantine failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("early sweep freed %d blocks, want 0", n)
	}
	if status, _ := a.PoolStatus("p"); status.QuarantinedBlocks != 1 || status.FreeBlocks != 3 {
		t.Fatalf("status before expiry = %+v, want quarantined=1 free=3", status)
	}

	a.SetNow(ipamBase.Add(11 * time.Minute))
	n, err = a.SweepQuarantine()
	if err != nil {
		t.Fatalf("late SweepQuarantine failed: %v", err)
	}
	if n != 1 {
		t.Fatalf("late sweep freed %d blocks, want 1", n)
	}
	if status, _ := a.PoolStatus("p"); status.QuarantinedBlocks != 0 || status.FreeBlocks != 4 {
		t.Fatalf("status after expiry = %+v, want quarantined=0 free=4", status)
	}
}

func TestSnapshotRestoreKeepsDelegatedBlocks(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))
	first, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("Delegate failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newIpam(ipamConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	status, err := restored.PoolStatus("p")
	if err != nil {
		t.Fatalf("restored PoolStatus failed: %v", err)
	}
	if status.DelegatedBlocks != 1 || status.FreeBlocks != 3 {
		t.Fatalf("restored status = %+v, want delegated=1 free=3", status)
	}
	second, err := restored.Delegate("p", "tenant-b", impl.FamilyIPv4)
	if err != nil {
		t.Fatalf("Delegate after restore failed: %v", err)
	}
	if second.Blocks[0] == first.Blocks[0] {
		t.Fatalf("restored pool reissued delegated block %s", first.Blocks[0])
	}
	if status, _ := restored.PoolStatus("p"); status.DelegatedBlocks != 2 || status.FreeBlocks != 2 {
		t.Fatalf("status after second delegate = %+v, want delegated=2 free=2", status)
	}
}

func TestConcurrentDelegateNeverOverIssuesBlock(t *testing.T) {
	a := newIpam(ipamConfig())
	mustCreatePool(t, a, ipv4Pool("p"))

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	issued := make([]string, 0, 4)
	exhausted := 0
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d, err := a.Delegate("p", "tenant-a", impl.FamilyIPv4)
			if err != nil {
				if errors.Is(err, impl.ErrNoFreeBlock) {
					mu.Lock()
					exhausted++
					mu.Unlock()
					return
				}
				errs <- err
				return
			}
			mu.Lock()
			issued = append(issued, d.Blocks[0])
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Delegate failed: %v", err)
	}
	if len(issued) != 4 || exhausted != 4 {
		t.Fatalf("issued=%d exhausted=%d, want 4 and 4", len(issued), exhausted)
	}
	seen := make(map[string]bool)
	for _, cidr := range issued {
		if seen[cidr] {
			t.Fatalf("block %s issued twice", cidr)
		}
		seen[cidr] = true
	}
	if status, _ := a.PoolStatus("p"); status.DelegatedBlocks != 4 || status.FreeBlocks != 0 {
		t.Fatalf("status after concurrent delegates = %+v, want delegated=4 free=0", status)
	}
}
