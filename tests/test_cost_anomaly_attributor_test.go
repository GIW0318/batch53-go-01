package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-sre2-03"
)

func costConfig() impl.AttributorConfig {
	return impl.AttributorConfig{
		BaselineWindow: 3,
		BandPercent:    20,
		ConfirmPeriods: 2,
		MaxSeries:      8,
		MaxLabels:      4,
		MaxEvents:      32,
	}
}

func mustIngest(t *testing.T, a *impl.CostAnomalyAttributor, series string, period, amount int64) {
	t.Helper()
	if err := a.Ingest(series, period, amount, map[string]string{"team": "pay"}); err != nil {
		t.Fatalf("Ingest(%s,%d,%d) failed: %v", series, period, amount, err)
	}
}

func ingestStableBaseline(t *testing.T, a *impl.CostAnomalyAttributor, series string, periods int) {
	t.Helper()
	for p := 1; p <= periods; p++ {
		mustIngest(t, a, series, int64(p), 100)
	}
}

func seedConfirmedEvent(t *testing.T, a *impl.CostAnomalyAttributor, series string) {
	t.Helper()
	ingestStableBaseline(t, a, series, 3)
	mustIngest(t, a, series, 4, 200)
	mustIngest(t, a, series, 5, 200)
	if _, err := a.Evaluate(4); err != nil {
		t.Fatalf("Evaluate(4) failed: %v", err)
	}
	if _, err := a.Evaluate(5); err != nil {
		t.Fatalf("Evaluate(5) failed: %v", err)
	}
	if _, err := a.Confirm(series); err != nil {
		t.Fatalf("Confirm(%s) failed: %v", series, err)
	}
}

func TestIngestTracksSeriesAndPeriods(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	for p := int64(1); p <= 3; p++ {
		mustIngest(t, a, "svc-a", p, int64(100*p))
	}
	stats := a.Stats()
	if stats.Series != 1 || stats.Periods != 3 {
		t.Fatalf("stats = %+v, want one series with three periods", stats)
	}
	if events := a.Events(); len(events) != 0 {
		t.Fatalf("events = %+v, want none before evaluation", events)
	}
}

func TestBaselineExcludesCurrentPeriod(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	ingestStableBaseline(t, a, "svc-a", 3)
	mustIngest(t, a, "svc-a", 4, 200)

	events, err := a.Evaluate(4)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v, want one anomaly", events)
	}
	ev := events[0]
	if ev.Baseline != 100 || ev.Actual != 200 || ev.Anomaly != 100 {
		t.Fatalf("event = %+v, want baseline 100 actual 200 anomaly 100", ev)
	}
	if ev.Status != impl.EventSuspected || ev.Breaches != 1 {
		t.Fatalf("event status = %s breaches %d, want suspected with one breach", ev.Status, ev.Breaches)
	}
}

func TestBaselineWindowMustBeComplete(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	mustIngest(t, a, "svc-a", 1, 100)
	mustIngest(t, a, "svc-a", 2, 100)
	mustIngest(t, a, "svc-a", 3, 200)

	events, err := a.Evaluate(3)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v, want none with an incomplete baseline window", events)
	}
	if _, ok := a.Event("svc-a", 3); ok {
		t.Fatalf("stored event for an incomplete baseline window")
	}
}

func TestConfirmAfterConsecutiveBreaches(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	ingestStableBaseline(t, a, "svc-a", 3)
	mustIngest(t, a, "svc-a", 4, 200)
	mustIngest(t, a, "svc-a", 5, 200)
	if _, err := a.Evaluate(4); err != nil {
		t.Fatalf("Evaluate(4) failed: %v", err)
	}
	if _, err := a.Evaluate(5); err != nil {
		t.Fatalf("Evaluate(5) failed: %v", err)
	}

	ev, err := a.Confirm("svc-a")
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if ev.Status != impl.EventConfirmed || ev.Period != 5 || ev.Breaches != 2 {
		t.Fatalf("confirmed event = %+v, want period 5 with two breaches", ev)
	}
}

func TestAttributeRejectsOverAttribution(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	seedConfirmedEvent(t, a, "svc-a")

	_, err := a.Attribute("svc-a", 5, []impl.CostSplit{
		{Service: "checkout", Tag: "prod", Amount: 60},
		{Service: "search", Tag: "prod", Amount: 50},
	})
	if !errors.Is(err, impl.ErrOverAttribution) {
		t.Fatalf("Attribute error = %v, want ErrOverAttribution", err)
	}
}

func TestAttributeKeepsUnallocatedRemainder(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	seedConfirmedEvent(t, a, "svc-a")

	attribution, err := a.Attribute("svc-a", 5, []impl.CostSplit{
		{Service: "checkout", Tag: "prod", Amount: 40},
		{Service: "search", Tag: "prod", Amount: 30},
	})
	if err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	if attribution.Anomaly != 100 || attribution.Attributed != 70 || attribution.Unallocated != 30 {
		t.Fatalf("attribution = %+v, want 100 split into 70 and 30", attribution)
	}
	ev, ok := a.Event("svc-a", 5)
	if !ok || ev.Attributed != 70 || ev.Unallocated != 30 {
		t.Fatalf("stored event = %+v present %v, want attribution kept", ev, ok)
	}
}

func TestAttributeExactSplitLeavesNothingUnallocated(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	seedConfirmedEvent(t, a, "svc-a")

	attribution, err := a.Attribute("svc-a", 5, []impl.CostSplit{
		{Service: "checkout", Tag: "prod", Amount: 60},
		{Service: "search", Tag: "prod", Amount: 40},
	})
	if err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	if attribution.Unallocated != 0 || attribution.Attributed != 100 {
		t.Fatalf("attribution = %+v, want a complete split", attribution)
	}
}

func TestSuppressedPeriodReportsNoServiceAnomaly(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	ingestStableBaseline(t, a, "svc-a", 4)
	mustIngest(t, a, "svc-a", 5, 300)
	if err := a.Suppress(5, "global price table update"); err != nil {
		t.Fatalf("Suppress failed: %v", err)
	}

	events, err := a.Evaluate(5)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v, want no per-service anomaly under a global adjustment", events)
	}
}

func TestResolveClosesEvent(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	seedConfirmedEvent(t, a, "svc-a")

	if err := a.Resolve("svc-a", 5, "scale-out finished"); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	ev, ok := a.Event("svc-a", 5)
	if !ok || ev.Status != impl.EventResolved || ev.Reason != "scale-out finished" {
		t.Fatalf("event = %+v present %v, want resolved with reason", ev, ok)
	}
}

func TestEventsSortedByPeriodThenSeries(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	for _, series := range []string{"svc-b", "svc-a"} {
		ingestStableBaseline(t, a, series, 3)
		mustIngest(t, a, series, 4, 200)
	}
	if _, err := a.Evaluate(4); err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	events := a.Events()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want two", events)
	}
	if events[0].Series != "svc-a" || events[1].Series != "svc-b" {
		t.Fatalf("event order = %s,%s, want svc-a then svc-b", events[0].Series, events[1].Series)
	}
}

func TestSeriesAndLabelLimits(t *testing.T) {
	cfg := costConfig()
	cfg.MaxSeries = 2
	cfg.MaxLabels = 2
	a := impl.NewCostAnomalyAttributor(cfg)
	if err := a.Ingest("svc-a", 1, 100, map[string]string{"team": "pay", "env": "prod"}); err != nil {
		t.Fatalf("Ingest svc-a failed: %v", err)
	}
	if err := a.Ingest("svc-b", 1, 100, map[string]string{"team": "pay", "env": "prod"}); err != nil {
		t.Fatalf("Ingest svc-b failed: %v", err)
	}
	if err := a.Ingest("svc-c", 1, 100, map[string]string{"team": "pay", "env": "prod"}); !errors.Is(err, impl.ErrSeriesLimit) {
		t.Fatalf("third series error = %v, want ErrSeriesLimit", err)
	}

	b := impl.NewCostAnomalyAttributor(cfg)
	err := b.Ingest("svc-a", 1, 100, map[string]string{"a": "1", "b": "2", "c": "3"})
	if !errors.Is(err, impl.ErrTooManyLabels) {
		t.Fatalf("label limit error = %v, want ErrTooManyLabels", err)
	}
}

func TestEventRetentionEvictsOldest(t *testing.T) {
	cfg := costConfig()
	cfg.MaxEvents = 2
	a := impl.NewCostAnomalyAttributor(cfg)
	ingestStableBaseline(t, a, "svc-a", 3)
	for p := int64(4); p <= 6; p++ {
		mustIngest(t, a, "svc-a", p, 200)
		if _, err := a.Evaluate(p); err != nil {
			t.Fatalf("Evaluate(%d) failed: %v", p, err)
		}
	}
	events := a.Events()
	if len(events) != 2 {
		t.Fatalf("events = %+v, want retention capped at two", events)
	}
	if events[0].Period != 5 || events[1].Period != 6 {
		t.Fatalf("retained periods = %d,%d, want 5 and 6", events[0].Period, events[1].Period)
	}
}

func TestConcurrentIngestAndEvaluateOneEventPerSeries(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	series := []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8"}
	for _, id := range series {
		ingestStableBaseline(t, a, id, 3)
	}

	var wg sync.WaitGroup
	for _, id := range series {
		wg.Add(1)
		go func(seriesID string) {
			defer wg.Done()
			_ = a.Ingest(seriesID, 4, 200, map[string]string{"team": "pay"})
			_, _ = a.Evaluate(4)
		}(id)
	}
	wg.Wait()
	if _, err := a.Evaluate(4); err != nil {
		t.Fatalf("final Evaluate failed: %v", err)
	}
	events := a.Events()
	if len(events) != len(series) {
		t.Fatalf("events = %d, want exactly one per series (%d)", len(events), len(series))
	}
	for _, ev := range events {
		if ev.Period != 4 || ev.Status != impl.EventSuspected {
			t.Fatalf("event = %+v, want one suspected event per series for period 4", ev)
		}
	}
}

func TestSnapshotRestoreKeepsBaselineEventAndAttribution(t *testing.T) {
	cfg := costConfig()
	a := impl.NewCostAnomalyAttributor(cfg)
	seedConfirmedEvent(t, a, "svc-a")
	if _, err := a.Attribute("svc-a", 5, []impl.CostSplit{
		{Service: "checkout", Tag: "prod", Amount: 40},
		{Service: "search", Tag: "prod", Amount: 30},
	}); err != nil {
		t.Fatalf("Attribute failed: %v", err)
	}
	snap, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewCostAnomalyAttributor(cfg)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	ev, ok := restored.Event("svc-a", 5)
	if !ok || ev.Status != impl.EventConfirmed || ev.Unallocated != 30 {
		t.Fatalf("restored event = %+v present %v, want confirmed with unallocated 30", ev, ok)
	}
	mustIngest(t, restored, "svc-a", 6, 200)
	next, err := restored.Evaluate(6)
	if err != nil {
		t.Fatalf("Evaluate after restore failed: %v", err)
	}
	if len(next) != 1 || next[0].Breaches != 3 {
		t.Fatalf("events after restore = %+v, want a third consecutive breach", next)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	a := impl.NewCostAnomalyAttributor(costConfig())
	seedConfirmedEvent(t, a, "svc-a")

	if err := a.Restore([]byte("not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	ev, ok := a.Event("svc-a", 5)
	if !ok || ev.Status != impl.EventConfirmed {
		t.Fatalf("event = %+v present %v, want confirmed event kept", ev, ok)
	}
}
