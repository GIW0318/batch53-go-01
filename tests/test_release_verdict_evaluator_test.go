package task

import (
	"errors"
	"math"
	"testing"
	"time"

	impl "gsb/batch53-go-infra-sre-01"
)

var evalBase = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

func newEvaluator() *impl.ReleaseVerdictEvaluator {
	e := impl.NewReleaseVerdictEvaluator(impl.EvaluatorConfig{
		MaxMetrics:         6,
		MaxSamplesPerGroup: 50,
		MaxEvaluations:     8,
	})
	e.SetNow(evalBase.Add(30 * time.Minute))
	return e
}

func mustBegin(t *testing.T, e *impl.ReleaseVerdictEvaluator, release string, w impl.ObservationWindow) impl.Evaluation {
	t.Helper()
	ev, err := e.BeginEvaluation(release, w)
	if err != nil {
		t.Fatalf("BeginEvaluation(%s) failed: %v", release, err)
	}
	return ev
}

func mustConfigure(t *testing.T, e *impl.ReleaseVerdictEvaluator, release string, spec impl.MetricSpec) {
	t.Helper()
	if err := e.ConfigureMetric(release, spec); err != nil {
		t.Fatalf("ConfigureMetric(%s) failed: %v", spec.Name, err)
	}
}

func mustRecord(t *testing.T, e *impl.ReleaseVerdictEvaluator, release string, s impl.Sample) {
	t.Helper()
	if err := e.RecordSample(release, s); err != nil {
		t.Fatalf("RecordSample(%s/%s) failed: %v", s.Metric, s.UnitID, err)
	}
}

func decidedEvaluator(t *testing.T, action impl.DecisionAction) *impl.ReleaseVerdictEvaluator {
	t.Helper()
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(10 * time.Minute)}
	mustBegin(t, e, "rel-main", w)
	mustConfigure(t, e, "rel-main", impl.MetricSpec{Name: "success", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 1})
	mustRecord(t, e, "rel-main", impl.Sample{UnitID: "u1", Group: impl.GroupBaseline, Metric: "success", Value: 0.80, At: evalBase.Add(time.Minute)})
	mustRecord(t, e, "rel-main", impl.Sample{UnitID: "u1", Group: impl.GroupTreatment, Metric: "success", Value: 0.90, At: evalBase.Add(time.Minute)})
	if _, err := e.SubmitVerdict("rel-main", action); err != nil {
		t.Fatalf("SubmitVerdict(%s) failed: %v", action, err)
	}
	return e
}

func TestBeginEvaluationBindsReleaseAndWindow(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(2 * time.Hour)}

	ev, err := e.BeginEvaluation("rel-alpha", w)
	if err != nil {
		t.Fatalf("BeginEvaluation failed: %v", err)
	}
	if ev.Release != "rel-alpha" {
		t.Fatalf("Release = %q, want rel-alpha", ev.Release)
	}
	if ev.State != impl.StateSampling {
		t.Fatalf("State = %q, want %q", ev.State, impl.StateSampling)
	}
	if !ev.Window.Start.Equal(w.Start) || !ev.Window.End.Equal(w.End) {
		t.Fatalf("Window = %+v, want %+v", ev.Window, w)
	}
	if ev.MetricCount != 0 || ev.SampleCount != 0 {
		t.Fatalf("initial counts = %d/%d, want 0/0", ev.MetricCount, ev.SampleCount)
	}
}

func TestBeginEvaluationValidatesReleaseAndWindow(t *testing.T) {
	e := newEvaluator()
	ok := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(time.Hour)}

	if _, err := e.BeginEvaluation("   ", ok); !errors.Is(err, impl.ErrInvalidRelease) {
		t.Fatalf("blank release error = %v, want ErrInvalidRelease", err)
	}
	if _, err := e.BeginEvaluation("rel-x", impl.ObservationWindow{Start: evalBase, End: evalBase}); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("empty window error = %v, want ErrInvalidWindow", err)
	}
	if _, err := e.BeginEvaluation("rel-y", impl.ObservationWindow{}); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("zero window error = %v, want ErrInvalidWindow", err)
	}
	if _, err := e.Sufficiency("rel-x"); !errors.Is(err, impl.ErrEvaluationNotFound) {
		t.Fatalf("rejected release retained an evaluation, error = %v", err)
	}
}

func TestBeginEvaluationRejectsDuplicateAndLimit(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(time.Hour)}
	mustBegin(t, e, "rel-alpha", w)

	if _, err := e.BeginEvaluation("rel-alpha", w); !errors.Is(err, impl.ErrEvaluationExists) {
		t.Fatalf("duplicate begin error = %v, want ErrEvaluationExists", err)
	}

	small := impl.NewReleaseVerdictEvaluator(impl.EvaluatorConfig{MaxMetrics: 2, MaxSamplesPerGroup: 10, MaxEvaluations: 2})
	small.SetNow(evalBase.Add(30 * time.Minute))
	mustBegin(t, small, "rel-1", w)
	mustBegin(t, small, "rel-2", w)
	if _, err := small.BeginEvaluation("rel-3", w); !errors.Is(err, impl.ErrEvaluationLimit) {
		t.Fatalf("third evaluation error = %v, want ErrEvaluationLimit", err)
	}
}

func TestConfigureMetricValidatesSpec(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(time.Hour)}
	mustBegin(t, e, "rel-alpha", w)

	if err := e.ConfigureMetric("rel-alpha", impl.MetricSpec{Name: "  ", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 1}); !errors.Is(err, impl.ErrInvalidMetric) {
		t.Fatalf("blank metric error = %v, want ErrInvalidMetric", err)
	}
	if err := e.ConfigureMetric("rel-alpha", impl.MetricSpec{Name: "latency", Direction: "sideways", MinSamplesPerGroup: 1}); !errors.Is(err, impl.ErrInvalidMetric) {
		t.Fatalf("bad direction error = %v, want ErrInvalidMetric", err)
	}
	if err := e.ConfigureMetric("rel-alpha", impl.MetricSpec{Name: "latency", Direction: impl.LowerIsBetter, MinSamplesPerGroup: 0}); !errors.Is(err, impl.ErrInvalidMetric) {
		t.Fatalf("zero minimum error = %v, want ErrInvalidMetric", err)
	}
	if err := e.ConfigureMetric("rel-alpha", impl.MetricSpec{Name: "errors", Direction: impl.LowerIsBetter, Guardrail: true, MinSamplesPerGroup: 1, GuardrailMin: 0.5, GuardrailMax: 0.5}); !errors.Is(err, impl.ErrInvalidMetric) {
		t.Fatalf("guardrail bounds error = %v, want ErrInvalidMetric", err)
	}

	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "latency", Direction: impl.LowerIsBetter, MinSamplesPerGroup: 2})
	if err := e.ConfigureMetric("rel-alpha", impl.MetricSpec{Name: "latency", Direction: impl.LowerIsBetter, MinSamplesPerGroup: 3}); !errors.Is(err, impl.ErrMetricExists) {
		t.Fatalf("duplicate metric error = %v, want ErrMetricExists", err)
	}
}

func TestConfigureMetricRejectsAfterVerdict(t *testing.T) {
	e := decidedEvaluator(t, impl.ActionRollback)

	if err := e.ConfigureMetric("rel-main", impl.MetricSpec{Name: "error_rate", Direction: impl.LowerIsBetter, MinSamplesPerGroup: 1}); !errors.Is(err, impl.ErrVerdictFinal) {
		t.Fatalf("configure after verdict error = %v, want ErrVerdictFinal", err)
	}
}

func TestRecordSampleRequiresEvaluation(t *testing.T) {
	e := newEvaluator()
	s := impl.Sample{UnitID: "u1", Group: impl.GroupBaseline, Metric: "success", Value: 0.9, At: evalBase}

	if err := e.RecordSample("rel-missing", s); !errors.Is(err, impl.ErrEvaluationNotFound) {
		t.Fatalf("unknown evaluation error = %v, want ErrEvaluationNotFound", err)
	}
}

func TestRecordSampleValidatesPayload(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(10 * time.Minute)}
	mustBegin(t, e, "rel-alpha", w)
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "success", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 1})

	at := evalBase.Add(time.Minute)
	if err := e.RecordSample("rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupBaseline, Metric: "unknown", Value: 1, At: at}); !errors.Is(err, impl.ErrUnknownMetric) {
		t.Fatalf("unknown metric error = %v, want ErrUnknownMetric", err)
	}
	if err := e.RecordSample("rel-alpha", impl.Sample{UnitID: "u1", Group: "control", Metric: "success", Value: 1, At: at}); !errors.Is(err, impl.ErrInvalidGroup) {
		t.Fatalf("invalid group error = %v, want ErrInvalidGroup", err)
	}
	if err := e.RecordSample("rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupBaseline, Metric: "success", Value: math.NaN(), At: at}); !errors.Is(err, impl.ErrInvalidSample) {
		t.Fatalf("NaN sample error = %v, want ErrInvalidSample", err)
	}
	if err := e.RecordSample("rel-alpha", impl.Sample{UnitID: " ", Group: impl.GroupBaseline, Metric: "success", Value: 1, At: at}); !errors.Is(err, impl.ErrInvalidSample) {
		t.Fatalf("blank unit error = %v, want ErrInvalidSample", err)
	}

	suff, err := e.Sufficiency("rel-alpha")
	if err != nil {
		t.Fatalf("Sufficiency failed: %v", err)
	}
	if len(suff.Metrics) != 1 || suff.Metrics[0].Baseline != 0 || suff.Metrics[0].Treatment != 0 {
		t.Fatalf("rejected samples were counted: %+v", suff.Metrics)
	}
}

func TestSampleLimitPerGroupEnforced(t *testing.T) {
	e := impl.NewReleaseVerdictEvaluator(impl.EvaluatorConfig{MaxMetrics: 2, MaxSamplesPerGroup: 2, MaxEvaluations: 4})
	e.SetNow(evalBase.Add(30 * time.Minute))
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(10 * time.Minute)}
	mustBegin(t, e, "rel-alpha", w)
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "success", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 1})

	at := evalBase.Add(time.Minute)
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupBaseline, Metric: "success", Value: 0.8, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u2", Group: impl.GroupBaseline, Metric: "success", Value: 0.8, At: at})
	if err := e.RecordSample("rel-alpha", impl.Sample{UnitID: "u3", Group: impl.GroupBaseline, Metric: "success", Value: 0.8, At: at}); !errors.Is(err, impl.ErrSampleLimit) {
		t.Fatalf("third baseline sample error = %v, want ErrSampleLimit", err)
	}
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupTreatment, Metric: "success", Value: 0.9, At: at})

	suff, err := e.Sufficiency("rel-alpha")
	if err != nil {
		t.Fatalf("Sufficiency failed: %v", err)
	}
	if suff.Metrics[0].Baseline != 2 || suff.Metrics[0].Treatment != 1 {
		t.Fatalf("coverage = %d/%d, want 2/1", suff.Metrics[0].Baseline, suff.Metrics[0].Treatment)
	}
	if !suff.WindowComplete || !suff.Ready || suff.State != impl.StateSampling {
		t.Fatalf("sufficiency = %+v, want complete and ready", suff)
	}
}

func TestSufficiencyReportsCoverage(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(10 * time.Minute)}
	mustBegin(t, e, "rel-alpha", w)
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "success", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 3})

	at := evalBase.Add(time.Minute)
	for _, unit := range []string{"u1", "u2", "u3"} {
		mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: unit, Group: impl.GroupBaseline, Metric: "success", Value: 0.8, At: at})
	}
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupTreatment, Metric: "success", Value: 0.9, At: at})

	suff, err := e.Sufficiency("rel-alpha")
	if err != nil {
		t.Fatalf("Sufficiency failed: %v", err)
	}
	if !suff.WindowComplete {
		t.Fatal("WindowComplete = false, want true")
	}
	if suff.Ready || suff.State != impl.StateInsufficient {
		t.Fatalf("state = %q ready = %v, want insufficient and not ready", suff.State, suff.Ready)
	}
	if len(suff.Metrics) != 1 {
		t.Fatalf("metrics = %d, want 1", len(suff.Metrics))
	}
	m := suff.Metrics[0]
	if m.Metric != "success" || m.Baseline != 3 || m.Treatment != 1 || m.Required != 3 || m.Ready {
		t.Fatalf("metric sufficiency = %+v", m)
	}

	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u2", Group: impl.GroupTreatment, Metric: "success", Value: 0.9, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u3", Group: impl.GroupTreatment, Metric: "success", Value: 0.9, At: at})

	suff, err = e.Sufficiency("rel-alpha")
	if err != nil {
		t.Fatalf("second Sufficiency failed: %v", err)
	}
	if !suff.Ready || suff.State != impl.StateSampling {
		t.Fatalf("state = %q ready = %v, want sampling and ready", suff.State, suff.Ready)
	}
	if !suff.Metrics[0].Ready || suff.Metrics[0].Treatment != 3 {
		t.Fatalf("metric after filling = %+v", suff.Metrics[0])
	}
}

func TestSubmitRolloutRecordsFinalVerdict(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(10 * time.Minute)}
	mustBegin(t, e, "rel-alpha", w)
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "success", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 2})

	at := evalBase.Add(time.Minute)
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupBaseline, Metric: "success", Value: 0.80, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u2", Group: impl.GroupBaseline, Metric: "success", Value: 0.82, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupTreatment, Metric: "success", Value: 0.90, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u2", Group: impl.GroupTreatment, Metric: "success", Value: 0.92, At: at})

	v, err := e.SubmitVerdict("rel-alpha", impl.ActionRollout)
	if err != nil {
		t.Fatalf("SubmitVerdict failed: %v", err)
	}
	if v.Release != "rel-alpha" || v.Action != impl.ActionRollout {
		t.Fatalf("verdict = %+v, want rollout for rel-alpha", v)
	}
	if len(v.GuardrailBreached) != 0 {
		t.Fatalf("guardrail breaches = %v, want none", v.GuardrailBreached)
	}
	got, ok := e.Verdict("rel-alpha")
	if !ok || got.Action != impl.ActionRollout {
		t.Fatalf("Verdict = %+v ok=%v, want rollout", got, ok)
	}
}

func TestSubmitVerdictRejectsSecondDecision(t *testing.T) {
	e := decidedEvaluator(t, impl.ActionRollback)

	if _, err := e.SubmitVerdict("rel-main", impl.ActionRollout); !errors.Is(err, impl.ErrVerdictFinal) {
		t.Fatalf("second verdict error = %v, want ErrVerdictFinal", err)
	}
	got, ok := e.Verdict("rel-main")
	if !ok || got.Action != impl.ActionRollback {
		t.Fatalf("verdict after second submit = %+v ok=%v, want rollback", got, ok)
	}
}

func TestSubmitRolloutRejectsRegressedMetric(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(10 * time.Minute)}
	mustBegin(t, e, "rel-alpha", w)
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "success", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 2})

	at := evalBase.Add(time.Minute)
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupBaseline, Metric: "success", Value: 0.90, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u2", Group: impl.GroupBaseline, Metric: "success", Value: 0.92, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u1", Group: impl.GroupTreatment, Metric: "success", Value: 0.70, At: at})
	mustRecord(t, e, "rel-alpha", impl.Sample{UnitID: "u2", Group: impl.GroupTreatment, Metric: "success", Value: 0.72, At: at})

	if _, err := e.SubmitVerdict("rel-alpha", impl.ActionRollout); !errors.Is(err, impl.ErrMetricRegressed) {
		t.Fatalf("regressed rollout error = %v, want ErrMetricRegressed", err)
	}
	if _, ok := e.Verdict("rel-alpha"); ok {
		t.Fatal("regressed rollout still produced a verdict")
	}
}

func TestRevokeEvaluationDropsSamplingState(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(time.Hour)}
	mustBegin(t, e, "rel-alpha", w)

	if err := e.RevokeEvaluation("rel-alpha", "  "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if err := e.RevokeEvaluation("rel-alpha", "baseline polluted"); err != nil {
		t.Fatalf("RevokeEvaluation failed: %v", err)
	}
	if _, err := e.Sufficiency("rel-alpha"); !errors.Is(err, impl.ErrEvaluationNotFound) {
		t.Fatalf("revoked evaluation still present, error = %v", err)
	}
	if _, ok := e.Verdict("rel-alpha"); ok {
		t.Fatal("revoked evaluation still has a verdict")
	}

	if _, err := e.BeginEvaluation("rel-alpha", w); err != nil {
		t.Fatalf("BeginEvaluation after revoke failed: %v", err)
	}
}

func TestGuardrailsListsGuardrailMetricsInOrder(t *testing.T) {
	e := newEvaluator()
	w := impl.ObservationWindow{Start: evalBase, End: evalBase.Add(time.Hour)}
	mustBegin(t, e, "rel-alpha", w)
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "success", Direction: impl.HigherIsBetter, MinSamplesPerGroup: 1})
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "cpu_saturation", Direction: impl.LowerIsBetter, Guardrail: true, MinSamplesPerGroup: 1, GuardrailMin: 0, GuardrailMax: 0.8})
	mustConfigure(t, e, "rel-alpha", impl.MetricSpec{Name: "error_budget_burn", Direction: impl.LowerIsBetter, Guardrail: true, MinSamplesPerGroup: 1, GuardrailMin: 0, GuardrailMax: 2})

	list, err := e.Guardrails("rel-alpha")
	if err != nil {
		t.Fatalf("Guardrails failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("guardrails = %d, want 2", len(list))
	}
	if list[0].Metric != "cpu_saturation" || list[1].Metric != "error_budget_burn" {
		t.Fatalf("guardrail order = [%s %s], want cpu_saturation then error_budget_burn", list[0].Metric, list[1].Metric)
	}
	if list[0].Breached || list[1].Breached {
		t.Fatalf("guardrails reported breached without samples: %+v", list)
	}
}

func TestSnapshotRestoreKeepsVerdictFinal(t *testing.T) {
	e := decidedEvaluator(t, impl.ActionRollout)

	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewReleaseVerdictEvaluator(impl.EvaluatorConfig{MaxMetrics: 3, MaxSamplesPerGroup: 20, MaxEvaluations: 5})
	restored.SetNow(evalBase.Add(30 * time.Minute))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	got, ok := restored.Verdict("rel-main")
	if !ok || got.Action != impl.ActionRollout {
		t.Fatalf("restored verdict = %+v ok=%v, want rollout", got, ok)
	}
	stats := restored.Stats()
	if stats.Samples != 2 || stats.Decided != 1 || stats.Evaluations != 1 {
		t.Fatalf("restored stats = %+v, want samples=2 decided=1 evaluations=1", stats)
	}
	if _, err := restored.BeginEvaluation("rel-main", impl.ObservationWindow{Start: evalBase, End: evalBase.Add(time.Hour)}); !errors.Is(err, impl.ErrEvaluationExists) {
		t.Fatalf("restored decided release reopened, error = %v", err)
	}
}
