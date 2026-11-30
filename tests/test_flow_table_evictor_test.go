package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-sys-virt-03"
)

var flowBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newFlowTable(t *testing.T, cfg impl.FlowConfig) *impl.FlowTableEvictor {
	t.Helper()
	if cfg.Capacity == 0 {
		cfg.Capacity = 8
	}
	if cfg.MaxMatchFields == 0 {
		cfg.MaxMatchFields = 5
	}
	if cfg.MaxReorg == 0 {
		cfg.MaxReorg = 16
	}
	if cfg.MaxEvictions == 0 {
		cfg.MaxEvictions = 16
	}
	if cfg.DefaultIdle == 0 {
		cfg.DefaultIdle = 10 * time.Minute
	}
	if cfg.DefaultHard == 0 {
		cfg.DefaultHard = time.Hour
	}
	table, err := impl.NewFlowTableEvictor(cfg)
	if err != nil {
		t.Fatalf("NewFlowTableEvictor failed: %v", err)
	}
	table.SetNow(flowBase)
	return table
}

func flowKey(port int) impl.FlowKey {
	return impl.FlowKey{InPort: port}
}

func mustInstallFlow(t *testing.T, table *impl.FlowTableEvictor, spec impl.FlowSpec) impl.InstallResult {
	t.Helper()
	result, err := table.Install(spec)
	if err != nil {
		t.Fatalf("Install(%+v) failed: %v", spec.Key, err)
	}
	return result
}

func TestNewFlowTableValidatesConfig(t *testing.T) {
	cases := []impl.FlowConfig{
		{},
		{Capacity: 4, MaxMatchFields: 6, MaxReorg: 2, MaxEvictions: 2, DefaultIdle: time.Minute, DefaultHard: time.Hour},
		{Capacity: 4, MaxMatchFields: 2, MaxReorg: 0, MaxEvictions: 2, DefaultIdle: time.Minute, DefaultHard: time.Hour},
		{Capacity: 4, MaxMatchFields: 2, MaxReorg: 2, MaxEvictions: 2, DefaultIdle: 0, DefaultHard: time.Hour},
	}
	for i, cfg := range cases {
		if _, err := impl.NewFlowTableEvictor(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d: error = %v, want ErrInvalidConfig", i, err)
		}
	}
}

func TestInstallAssignsDefaultsAndGeneration(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	result := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(1), Priority: 5})

	entry := result.Entry
	if entry.ID == "" || entry.Priority != 5 || entry.State != impl.FlowInstalled {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.PolicyGeneration != 1 {
		t.Fatalf("policy generation = %d, want 1", entry.PolicyGeneration)
	}
	if !entry.InstalledAt.Equal(flowBase) || !entry.LastHit.Equal(flowBase) {
		t.Fatalf("times = %v/%v, want %v", entry.InstalledAt, entry.LastHit, flowBase)
	}
	if entry.Hits != 0 || result.Replaced || result.Reason != impl.InstallFresh {
		t.Fatalf("result = %+v", result)
	}
	if entry.IdleTimeout != 10*time.Minute || entry.HardTimeout != time.Hour {
		t.Fatalf("timeouts = %v/%v, want defaults", entry.IdleTimeout, entry.HardTimeout)
	}
	capacity := table.Capacity()
	if capacity.Used != 1 || capacity.Capacity != 8 || capacity.Reorg != 0 || capacity.PolicyGeneration != 1 {
		t.Fatalf("capacity = %+v", capacity)
	}
	if stats := table.Stats(); stats.Installed != 1 || stats.Idle != 0 || stats.Hits != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestInstallRejectsInvalidSpec(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{MaxMatchFields: 2})

	if _, err := table.Install(impl.FlowSpec{Key: impl.FlowKey{}, Priority: 1}); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("empty key error = %v, want ErrInvalidKey", err)
	}
	wide := impl.FlowKey{InPort: 1, SrcIP: "10.0.0.1", DstIP: "10.0.0.2"}
	if _, err := table.Install(impl.FlowSpec{Key: wide, Priority: 1}); !errors.Is(err, impl.ErrTooManyFields) {
		t.Fatalf("wide key error = %v, want ErrTooManyFields", err)
	}
	if _, err := table.Install(impl.FlowSpec{Key: flowKey(2), Priority: -1}); !errors.Is(err, impl.ErrInvalidPriority) {
		t.Fatalf("negative priority error = %v, want ErrInvalidPriority", err)
	}
	if _, err := table.Install(impl.FlowSpec{Key: flowKey(3), Priority: 1, IdleTimeout: -time.Second}); !errors.Is(err, impl.ErrInvalidTimeout) {
		t.Fatalf("negative timeout error = %v, want ErrInvalidTimeout", err)
	}
}

func TestHigherPriorityReplacesFlow(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	first := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(1), Priority: 5})
	table.SetNow(flowBase.Add(time.Minute))
	second := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(1), Priority: 7})

	if !second.Replaced || second.ReplacedID != first.Entry.ID {
		t.Fatalf("second = %+v, want replacement of %s", second, first.Entry.ID)
	}
	if second.Reason != impl.InstallReplaced {
		t.Fatalf("reason = %q, want %q", second.Reason, impl.InstallReplaced)
	}
	if second.Entry.Priority != 7 || second.Entry.Hits != 0 || !second.Entry.InstalledAt.Equal(flowBase.Add(time.Minute)) {
		t.Fatalf("replacement entry = %+v", second.Entry)
	}
	if got := table.Capacity().Used; got != 1 {
		t.Fatalf("used = %d, want 1", got)
	}
}

func TestLowerPriorityInstallRejected(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	installed := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(1), Priority: 7})
	if _, err := table.Hit(flowKey(1)); err != nil {
		t.Fatalf("Hit failed: %v", err)
	}
	if _, err := table.Install(impl.FlowSpec{Key: flowKey(1), Priority: 5}); !errors.Is(err, impl.ErrLowerPriority) {
		t.Fatalf("lower priority error = %v, want ErrLowerPriority", err)
	}
	entry, ok := table.Flow(flowKey(1))
	if !ok || entry.ID != installed.Entry.ID || entry.Priority != 7 {
		t.Fatalf("flow after rejection = %+v ok=%v", entry, ok)
	}
	if entry.Hits != 1 {
		t.Fatalf("hits = %d, want 1", entry.Hits)
	}
}

func TestRemoveFlow(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(4), Priority: 1})
	if err := table.Remove(flowKey(4)); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if _, ok := table.Flow(flowKey(4)); ok {
		t.Fatal("flow still visible after remove")
	}
	if err := table.Remove(flowKey(4)); !errors.Is(err, impl.ErrFlowNotFound) {
		t.Fatalf("second remove error = %v, want ErrFlowNotFound", err)
	}
	if stats := table.Stats(); stats.Installed != 0 {
		t.Fatalf("installed stats = %d, want 0", stats.Installed)
	}
}

func TestHitUpdatesCounters(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(2), Priority: 3})

	table.SetNow(flowBase.Add(30 * time.Second))
	if _, err := table.Hit(flowKey(2)); err != nil {
		t.Fatalf("first Hit failed: %v", err)
	}
	table.SetNow(flowBase.Add(time.Minute))
	entry, err := table.Hit(flowKey(2))
	if err != nil {
		t.Fatalf("second Hit failed: %v", err)
	}
	if entry.Hits != 2 || !entry.LastHit.Equal(flowBase.Add(time.Minute)) {
		t.Fatalf("entry after hits = %+v", entry)
	}
	if got := table.Stats().Hits; got != 2 {
		t.Fatalf("total hits = %d, want 2", got)
	}
}

func TestHitUnknownFlow(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	if _, err := table.Hit(flowKey(99)); !errors.Is(err, impl.ErrFlowNotFound) {
		t.Fatalf("unknown hit error = %v, want ErrFlowNotFound", err)
	}
	if _, ok := table.Flow(flowKey(99)); ok {
		t.Fatal("unknown flow became visible after hit")
	}
}

func TestHitAfterIdleTimeoutFails(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	installed := mustInstallFlow(t, table, impl.FlowSpec{
		Key: flowKey(3), Priority: 2, IdleTimeout: time.Minute, HardTimeout: 10 * time.Minute,
	})
	table.SetNow(flowBase.Add(61 * time.Second))
	if _, err := table.Hit(flowKey(3)); !errors.Is(err, impl.ErrFlowExpired) {
		t.Fatalf("expired hit error = %v, want ErrFlowExpired", err)
	}
	if _, ok := table.Flow(flowKey(3)); ok {
		t.Fatalf("expired flow %s still visible", installed.Entry.ID)
	}
	if got := table.Stats().Evictions; got != 1 {
		t.Fatalf("evictions = %d, want 1", got)
	}
}

func TestSetTimeoutControlsExpiry(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	installed := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(5), Priority: 1})

	if err := table.SetTimeout(flowKey(99), time.Minute, time.Hour); !errors.Is(err, impl.ErrFlowNotFound) {
		t.Fatalf("missing flow timeout error = %v, want ErrFlowNotFound", err)
	}
	if err := table.SetTimeout(flowKey(5), 0, time.Hour); !errors.Is(err, impl.ErrInvalidTimeout) {
		t.Fatalf("zero timeout error = %v, want ErrInvalidTimeout", err)
	}
	if err := table.SetTimeout(flowKey(5), 10*time.Second, time.Minute); err != nil {
		t.Fatalf("SetTimeout failed: %v", err)
	}
	table.SetNow(flowBase.Add(11 * time.Second))
	evicted, err := table.EvictExpired()
	if err != nil {
		t.Fatalf("EvictExpired failed: %v", err)
	}
	if len(evicted) != 1 || evicted[0] != installed.Entry.ID {
		t.Fatalf("evicted = %v, want [%s]", evicted, installed.Entry.ID)
	}
	if _, ok := table.Flow(flowKey(5)); ok {
		t.Fatal("flow still present after expiry")
	}
}

func TestFlowMarksIdleState(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(6), Priority: 4, IdleTimeout: 30 * time.Second})
	table.SetNow(flowBase.Add(31 * time.Second))
	entry, ok := table.Flow(flowKey(6))
	if !ok {
		t.Fatal("flow missing while idle")
	}
	if entry.State != impl.FlowIdle {
		t.Fatalf("state = %q, want %q", entry.State, impl.FlowIdle)
	}
	if got := table.Stats().Idle; got != 1 {
		t.Fatalf("idle stats = %d, want 1", got)
	}
}

func TestEvictExpiredOrdersByPriorityAndAge(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{MaxEvictions: 8})
	a := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(1), Priority: 1, IdleTimeout: time.Minute, HardTimeout: time.Hour})
	b := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(2), Priority: 5, IdleTimeout: time.Minute, HardTimeout: time.Hour})
	c := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(3), Priority: 1, IdleTimeout: time.Hour, HardTimeout: 2 * time.Hour})
	d := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(4), Priority: 1, IdleTimeout: time.Minute, HardTimeout: time.Hour})

	table.SetNow(flowBase.Add(30 * time.Second))
	if _, err := table.Hit(flowKey(4)); err != nil {
		t.Fatalf("Hit(d) failed: %v", err)
	}
	table.SetNow(flowBase.Add(2 * time.Minute))
	evicted, err := table.EvictExpired()
	if err != nil {
		t.Fatalf("EvictExpired failed: %v", err)
	}
	want := []string{a.Entry.ID, d.Entry.ID, b.Entry.ID}
	if len(evicted) != len(want) {
		t.Fatalf("evicted = %v, want %v", evicted, want)
	}
	for i := range want {
		if evicted[i] != want[i] {
			t.Fatalf("evicted[%d] = %s, want %s (order %v)", i, evicted[i], want[i], evicted)
		}
	}
	if _, ok := table.Flow(flowKey(3)); !ok || c.Entry.ID == "" {
		t.Fatal("unexpired flow was evicted")
	}
	if got := table.Stats().Evictions; got != 3 {
		t.Fatalf("evictions = %d, want 3", got)
	}
}

func TestAdvancePolicyAssignsNewGeneration(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(1), Priority: 1})
	generation, err := table.AdvancePolicy()
	if err != nil {
		t.Fatalf("AdvancePolicy failed: %v", err)
	}
	if generation != 2 {
		t.Fatalf("generation = %d, want 2", generation)
	}
	result := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(2), Priority: 1})
	if result.Entry.PolicyGeneration != 2 {
		t.Fatalf("new flow generation = %d, want 2", result.Entry.PolicyGeneration)
	}
	capacity := table.Capacity()
	if capacity.PolicyGeneration != 2 || capacity.Used != 2 {
		t.Fatalf("capacity = %+v, want generation 2 used 2", capacity)
	}
}

func TestConcurrentHitCountsAll(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	installed := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(7), Priority: 2})

	const workers = 40
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := table.Hit(flowKey(7)); err != nil {
				t.Errorf("concurrent Hit failed: %v", err)
			}
		}()
	}
	wg.Wait()

	entry, ok := table.Flow(flowKey(7))
	if !ok || entry.ID != installed.Entry.ID {
		t.Fatalf("flow after concurrent hits = %+v ok=%v", entry, ok)
	}
	if entry.Hits != workers {
		t.Fatalf("hits = %d, want %d", entry.Hits, workers)
	}
	if got := table.Stats().Hits; got != workers {
		t.Fatalf("stats hits = %d, want %d", got, workers)
	}
}

func TestSnapshotRestoreKeepsFlows(t *testing.T) {
	table := newFlowTable(t, impl.FlowConfig{})
	keep := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(8), Priority: 2, IdleTimeout: time.Hour, HardTimeout: 2 * time.Hour})
	gone := mustInstallFlow(t, table, impl.FlowSpec{Key: flowKey(9), Priority: 1, IdleTimeout: time.Minute, HardTimeout: time.Hour})

	table.SetNow(flowBase.Add(2 * time.Minute))
	evicted, err := table.EvictExpired()
	if err != nil {
		t.Fatalf("EvictExpired failed: %v", err)
	}
	if len(evicted) != 1 || evicted[0] != gone.Entry.ID {
		t.Fatalf("evicted = %v, want [%s]", evicted, gone.Entry.ID)
	}
	data, err := table.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newFlowTable(t, impl.FlowConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	entry, ok := restored.Flow(flowKey(8))
	if !ok || entry.ID != keep.Entry.ID || entry.Priority != 2 {
		t.Fatalf("restored flow = %+v ok=%v", entry, ok)
	}
	if _, ok := restored.Flow(flowKey(9)); ok {
		t.Fatal("evicted flow revived by restore")
	}
	capacity := restored.Capacity()
	if capacity.Used != 1 || capacity.PolicyGeneration != 1 {
		t.Fatalf("restored capacity = %+v", capacity)
	}
}
