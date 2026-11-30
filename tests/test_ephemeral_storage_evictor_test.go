package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-infra-cloud-01"
)

var evictBase = time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)

func evictorConfig() impl.EvictorConfig {
	return impl.EvictorConfig{
		SoftBytes:     1000,
		HardBytes:     2000,
		MaxWorkloads:  16,
		MaxCandidates: 32,
		MaxEpisodes:   8,
		DefaultGrace:  time.Minute,
	}
}

func newEvictor(cfg impl.EvictorConfig) *impl.EphemeralStorageEvictor {
	e := impl.NewEphemeralStorageEvictor(cfg)
	e.SetNow(evictBase)
	return e
}

func mustReport(t *testing.T, e *impl.EphemeralStorageEvictor, name, qos string, bytes, seq int64) {
	t.Helper()
	if err := e.ReportUsage(name, qos, bytes, seq); err != nil {
		t.Fatalf("ReportUsage(%s) failed: %v", name, err)
	}
}

func TestEvictorStartsInNormalBand(t *testing.T) {
	e := newEvictor(evictorConfig())

	rep, err := e.Pressure()
	if err != nil {
		t.Fatalf("Pressure failed: %v", err)
	}
	if rep.Level != impl.PressureNormal {
		t.Fatalf("initial level = %q, want %q", rep.Level, impl.PressureNormal)
	}
	if rep.SoftBytes != 1000 || rep.HardBytes != 2000 || rep.Usage != 0 {
		t.Fatalf("initial report = %+v, want soft=1000 hard=2000 usage=0", rep)
	}
}

func TestReportUsageRejectsInvalidSamples(t *testing.T) {
	e := newEvictor(evictorConfig())

	if err := e.ReportUsage("  ", impl.QoBBestEffort, 10, 1); !errors.Is(err, impl.ErrInvalidWorkload) {
		t.Fatalf("blank name error = %v, want ErrInvalidWorkload", err)
	}
	if err := e.ReportUsage("web", impl.QoBBestEffort, -1, 1); !errors.Is(err, impl.ErrInvalidUsage) {
		t.Fatalf("negative bytes error = %v, want ErrInvalidUsage", err)
	}
	if err := e.ReportUsage("web", "gold", 10, 1); !errors.Is(err, impl.ErrInvalidQoS) {
		t.Fatalf("unknown qos error = %v, want ErrInvalidQoS", err)
	}
	if _, ok := e.Workload("web"); ok {
		t.Fatal("rejected sample created a ledger row")
	}
}

func TestReportUsageRejectsStaleSequence(t *testing.T) {
	e := newEvictor(evictorConfig())
	mustReport(t, e, "web", impl.QoBBurstable, 100, 5)

	if err := e.ReportUsage("web", impl.QoBBurstable, 50, 3); !errors.Is(err, impl.ErrStaleReport) {
		t.Fatalf("stale report error = %v, want ErrStaleReport", err)
	}
	w, ok := e.Workload("web")
	if !ok {
		t.Fatal("web row missing")
	}
	if w.UsageBytes != 100 || w.Seq != 5 {
		t.Fatalf("row after stale report = %+v, want usage=100 seq=5", w)
	}
}

func TestReportUsageRejectsWorkloadBeyondCapacity(t *testing.T) {
	cfg := evictorConfig()
	cfg.MaxWorkloads = 2
	e := newEvictor(cfg)

	mustReport(t, e, "a", impl.QoBBestEffort, 100, 1)
	mustReport(t, e, "b", impl.QoBBestEffort, 100, 1)
	if err := e.ReportUsage("c", impl.QoBBestEffort, 100, 1); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("third workload error = %v, want ErrLimitExceeded", err)
	}
	if _, ok := e.Workload("c"); ok {
		t.Fatal("workload beyond capacity entered the ledger")
	}
	mustReport(t, e, "a", impl.QoBBestEffort, 250, 2)
	if w, _ := e.Workload("a"); w.UsageBytes != 250 {
		t.Fatalf("existing workload update = %d, want 250", w.UsageBytes)
	}
}

func TestSetThresholdsRequiresAscendingBounds(t *testing.T) {
	e := newEvictor(evictorConfig())

	if err := e.SetThresholds(0, 2000); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("zero soft error = %v, want ErrInvalidThreshold", err)
	}
	if err := e.SetThresholds(1500, 1500); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("equal bounds error = %v, want ErrInvalidThreshold", err)
	}
	if th := e.Thresholds(); th.SoftBytes != 1000 || th.HardBytes != 2000 {
		t.Fatalf("thresholds after rejects = %+v, want 1000/2000", th)
	}
	if err := e.SetThresholds(800, 2400); err != nil {
		t.Fatalf("valid SetThresholds failed: %v", err)
	}
	if th := e.Thresholds(); th.SoftBytes != 800 || th.HardBytes != 2400 {
		t.Fatalf("thresholds after update = %+v, want 800/2400", th)
	}
}

func TestEvaluateSoftBandBelowHard(t *testing.T) {
	e := newEvictor(evictorConfig())
	mustReport(t, e, "worker", impl.QoBBurstable, 1200, 1)

	rep, err := e.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if rep.Level != impl.PressureSoft {
		t.Fatalf("level = %q, want %q", rep.Level, impl.PressureSoft)
	}
	if rep.Usage != 1200 {
		t.Fatalf("usage = %d, want 1200", rep.Usage)
	}
	if rep.Episode == 0 {
		t.Fatal("soft band did not open a pressure episode")
	}
}

func TestEvaluateHardBandAboveHard(t *testing.T) {
	e := newEvictor(evictorConfig())
	mustReport(t, e, "worker", impl.QoBBurstable, 2500, 1)

	rep, err := e.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if rep.Level != impl.PressureHard || rep.Usage != 2500 {
		t.Fatalf("evaluate = %+v, want hard with usage 2500", rep)
	}
}

func TestSoftBandOrdersBestEffortBeforeBurstable(t *testing.T) {
	cfg := evictorConfig()
	cfg.HardBytes = 5000
	e := newEvictor(cfg)
	mustReport(t, e, "be-a", impl.QoBBestEffort, 200, 1)
	mustReport(t, e, "be-b", impl.QoBBestEffort, 300, 1)
	mustReport(t, e, "bu", impl.QoBBurstable, 700, 1)

	if _, err := e.Evaluate(); err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	cands, err := e.EvictionCandidates()
	if err != nil {
		t.Fatalf("EvictionCandidates failed: %v", err)
	}
	want := []string{"be-b", "be-a", "bu"}
	if len(cands) != len(want) {
		t.Fatalf("candidates = %+v, want %v", cands, want)
	}
	for i, name := range want {
		if cands[i].Workload != name {
			t.Fatalf("candidate[%d] = %q, want %q (all %+v)", i, cands[i].Workload, name, cands)
		}
	}
	res, err := e.Evict("be-b")
	if err != nil {
		t.Fatalf("Evict failed: %v", err)
	}
	if !res.Evicted || res.Deferred {
		t.Fatalf("eviction result = %+v, want evicted without defer", res)
	}
}

func TestHardBandOrdersAcrossQoSClasses(t *testing.T) {
	cfg := evictorConfig()
	cfg.SoftBytes = 500
	cfg.HardBytes = 800
	e := newEvictor(cfg)
	mustReport(t, e, "e1", impl.QoBBestEffort, 100, 1)
	mustReport(t, e, "e2", impl.QoBBestEffort, 300, 1)
	mustReport(t, e, "b1", impl.QoBBurstable, 500, 1)

	rep, err := e.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if rep.Level != impl.PressureHard {
		t.Fatalf("level = %q, want hard", rep.Level)
	}
	cands, err := e.EvictionCandidates()
	if err != nil {
		t.Fatalf("EvictionCandidates failed: %v", err)
	}
	want := []string{"e2", "e1", "b1"}
	if len(cands) != len(want) {
		t.Fatalf("candidates = %+v, want %v", cands, want)
	}
	for i, name := range want {
		if cands[i].Workload != name {
			t.Fatalf("candidate[%d] = %q, want %q (all %+v)", i, cands[i].Workload, name, cands)
		}
	}
}

func TestEvictDefersInsideGracePeriod(t *testing.T) {
	cfg := evictorConfig()
	cfg.SoftBytes = 100
	cfg.HardBytes = 1000
	e := newEvictor(cfg)
	mustReport(t, e, "batch", impl.QoBBestEffort, 150, 1)
	if _, err := e.Evaluate(); err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if err := e.SetGrace("batch", 5*time.Minute); err != nil {
		t.Fatalf("SetGrace failed: %v", err)
	}

	e.SetNow(evictBase.Add(time.Minute))
	res, err := e.Evict("batch")
	if err != nil {
		t.Fatalf("Evict inside grace failed: %v", err)
	}
	if !res.Deferred || res.Evicted {
		t.Fatalf("result inside grace = %+v, want deferred and not evicted", res)
	}
	if w, _ := e.Workload("batch"); w.Evicted {
		t.Fatal("workload marked evicted inside grace period")
	}

	e.SetNow(evictBase.Add(6 * time.Minute))
	res, err = e.Evict("batch")
	if err != nil {
		t.Fatalf("Evict after grace failed: %v", err)
	}
	if !res.Evicted || res.Deferred {
		t.Fatalf("result after grace = %+v, want evicted", res)
	}
}

func TestEvictRejectsUnknownWorkload(t *testing.T) {
	e := newEvictor(evictorConfig())
	if _, err := e.Evict("missing"); !errors.Is(err, impl.ErrUnknownWorkload) {
		t.Fatalf("Evict(missing) error = %v, want ErrUnknownWorkload", err)
	}
}

func TestRegisterReclaimRequiresEvictedWorkload(t *testing.T) {
	e := newEvictor(evictorConfig())
	mustReport(t, e, "web", impl.QoBBestEffort, 100, 1)

	if err := e.RegisterReclaim("web", 10); !errors.Is(err, impl.ErrNotEvicted) {
		t.Fatalf("reclaim of live workload error = %v, want ErrNotEvicted", err)
	}
	if err := e.RegisterReclaim("missing", 10); !errors.Is(err, impl.ErrUnknownWorkload) {
		t.Fatalf("reclaim of missing workload error = %v, want ErrUnknownWorkload", err)
	}
}

func TestRecoveryNeedsSecondSampleBelowSoft(t *testing.T) {
	cfg := evictorConfig()
	cfg.SoftBytes = 500
	cfg.HardBytes = 900
	e := newEvictor(cfg)
	mustReport(t, e, "web", impl.QoBBestEffort, 600, 1)

	if rep, err := e.Evaluate(); err != nil || rep.Level != impl.PressureSoft {
		t.Fatalf("first Evaluate = %+v, %v, want soft", rep, err)
	}
	if _, err := e.Evict("web"); err != nil {
		t.Fatalf("Evict failed: %v", err)
	}
	if err := e.RegisterReclaim("web", 600); err != nil {
		t.Fatalf("RegisterReclaim failed: %v", err)
	}

	rep, err := e.Evaluate()
	if err != nil {
		t.Fatalf("recovery Evaluate failed: %v", err)
	}
	if rep.Level != impl.PressureRecovering {
		t.Fatalf("level after reclaim = %q, want %q", rep.Level, impl.PressureRecovering)
	}

	rep, err = e.Evaluate()
	if err != nil {
		t.Fatalf("second recovery Evaluate failed: %v", err)
	}
	if rep.Level != impl.PressureNormal {
		t.Fatalf("level on second sample = %q, want %q", rep.Level, impl.PressureNormal)
	}
}

func TestConcurrentUsageReportsKeepTotal(t *testing.T) {
	e := newEvictor(evictorConfig())

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "w-" + string(rune('a'+i))
			errs <- e.ReportUsage(name, impl.QoBBestEffort, 100, 1)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent ReportUsage failed: %v", err)
		}
	}
	rep, err := e.Pressure()
	if err != nil {
		t.Fatalf("Pressure failed: %v", err)
	}
	if rep.Usage != 800 {
		t.Fatalf("usage after concurrent reports = %d, want 800", rep.Usage)
	}
}

func TestSnapshotRestoreKeepsUsageAndThresholds(t *testing.T) {
	e := newEvictor(evictorConfig())
	mustReport(t, e, "cache", impl.QoBBurstable, 400, 7)

	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newEvictor(impl.EvictorConfig{
		SoftBytes:     100,
		HardBytes:     200,
		MaxWorkloads:  4,
		MaxCandidates: 4,
		MaxEpisodes:   2,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	w, ok := restored.Workload("cache")
	if !ok {
		t.Fatal("restored ledger lost cache row")
	}
	if w.UsageBytes != 400 || w.Seq != 7 {
		t.Fatalf("restored row = %+v, want usage=400 seq=7", w)
	}
	if th := restored.Thresholds(); th.SoftBytes != 1000 || th.HardBytes != 2000 {
		t.Fatalf("restored thresholds = %+v, want 1000/2000", th)
	}
	rep, err := restored.Pressure()
	if err != nil {
		t.Fatalf("restored Pressure failed: %v", err)
	}
	if rep.Level != impl.PressureNormal || rep.Usage != 400 {
		t.Fatalf("restored pressure = %+v, want normal with usage 400", rep)
	}
}
