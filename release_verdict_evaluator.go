package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidRelease is returned when the release identifier is blank.
	ErrInvalidRelease = errors.New("invalid release id")
	// ErrInvalidWindow is returned when the observation window is not usable.
	ErrInvalidWindow = errors.New("invalid observation window")
	// ErrEvaluationExists is returned when the release already owns an evaluation.
	ErrEvaluationExists = errors.New("evaluation already exists")
	// ErrEvaluationNotFound is returned when no evaluation is retained for a release.
	ErrEvaluationNotFound = errors.New("evaluation not found")
	// ErrEvaluationLimit is returned when the retained evaluation limit is reached.
	ErrEvaluationLimit = errors.New("retained evaluation limit reached")
	// ErrInvalidMetric is returned when a metric specification is not usable.
	ErrInvalidMetric = errors.New("invalid metric specification")
	// ErrMetricExists is returned when a metric name is configured twice.
	ErrMetricExists = errors.New("metric already configured")
	// ErrMetricLimit is returned when the per-evaluation metric limit is reached.
	ErrMetricLimit = errors.New("metric limit reached")
	// ErrUnknownMetric is returned when a sample names a metric not configured.
	ErrUnknownMetric = errors.New("metric not configured")
	// ErrInvalidGroup is returned when a sample names an unknown population.
	ErrInvalidGroup = errors.New("invalid sample group")
	// ErrInvalidSample is returned when the sample payload itself is not usable.
	ErrInvalidSample = errors.New("invalid sample")
	// ErrSampleLimit is returned when one population already holds the maximum samples.
	ErrSampleLimit = errors.New("sample limit reached for group")
	// ErrSamplesInsufficient is returned when a verdict is requested too early.
	ErrSamplesInsufficient = errors.New("insufficient samples")
	// ErrMetricRegressed is returned when a primary metric got worse than the baseline.
	ErrMetricRegressed = errors.New("primary metric regressed")
	// ErrInvalidDecision is returned when the requested action is unknown.
	ErrInvalidDecision = errors.New("invalid requested decision")
	// ErrVerdictFinal is returned when a decided evaluation is touched again.
	ErrVerdictFinal = errors.New("evaluation already decided")
	// ErrReasonRequired is returned when a revocation carries no reason.
	ErrReasonRequired = errors.New("reason required")
	// ErrBadSnapshot is returned when a snapshot payload cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// Group names one population of an evaluation.
type Group string

const (
	// GroupBaseline is the control population kept on the old version.
	GroupBaseline Group = "baseline"
	// GroupTreatment is the experiment population receiving the release.
	GroupTreatment Group = "treatment"
)

// Direction states which way a metric is considered healthy.
type Direction string

const (
	// HigherIsBetter means a larger group score is healthier.
	HigherIsBetter Direction = "higher_is_better"
	// LowerIsBetter means a smaller group score is healthier.
	LowerIsBetter Direction = "lower_is_better"
)

// DecisionAction is the action a release owner asks the ledger to confirm.
type DecisionAction string

const (
	// ActionRollout asks for a full rollout.
	ActionRollout DecisionAction = "rollout"
	// ActionRollback asks for a rollback.
	ActionRollback DecisionAction = "rollback"
)

// EvaluationState is the lifecycle state of one release evaluation.
type EvaluationState string

const (
	// StateSampling means samples are still being collected.
	StateSampling EvaluationState = "sampling"
	// StateInsufficient means at least one metric is short of samples.
	StateInsufficient EvaluationState = "insufficient"
	// StateDecided means the single final verdict has been recorded.
	StateDecided EvaluationState = "decided"
)

// ObservationWindow is the interval the release owners agreed to observe.
type ObservationWindow struct {
	Start time.Time
	End   time.Time
}

// EvaluatorConfig carries the hard limits of the ledger.
type EvaluatorConfig struct {
	MaxMetrics         int
	MaxSamplesPerGroup int
	MaxEvaluations     int
}

// MetricSpec describes one metric tracked by an evaluation.
type MetricSpec struct {
	Name               string
	Direction          Direction
	Guardrail          bool
	MinSamplesPerGroup int
	GuardrailMin       float64
	GuardrailMax       float64
}

// Sample is one reported observation of a metric inside one population.
type Sample struct {
	UnitID string
	Group  Group
	Metric string
	Value  float64
	At     time.Time
}

// Evaluation is the public view of one release evaluation.
type Evaluation struct {
	Release     string
	Window      ObservationWindow
	State       EvaluationState
	MetricCount int
	SampleCount int
}

// MetricSufficiency reports how far one metric is from its minimum sample count.
type MetricSufficiency struct {
	Metric    string
	Baseline  int
	Treatment int
	Required  int
	Ready     bool
}

// Sufficiency is the whole evaluation sampling report.
type Sufficiency struct {
	Release        string
	State          EvaluationState
	WindowComplete bool
	Ready          bool
	Metrics        []MetricSufficiency
}

// Verdict is the single final outcome of a decided evaluation.
type Verdict struct {
	Release           string
	Action            DecisionAction
	DecidedAt         time.Time
	GuardrailBreached []string
}

// GuardrailStatus reports one guardrail metric of an evaluation.
type GuardrailStatus struct {
	Metric   string
	Breached bool
}

// Stats reports the ledger wide counters.
type Stats struct {
	Evaluations int
	Decided     int
	Samples     int
}

type sampleIdentity struct {
	Metric string
	Group  Group
	UnitID string
}

type evaluationRecord struct {
	release    string
	window     ObservationWindow
	state      EvaluationState
	metrics    map[string]MetricSpec
	samples    []Sample
	seen       map[sampleIdentity]struct{}
	groupCount map[Group]int
	verdict    *Verdict
}

// ReleaseVerdictEvaluator holds release evaluations, their samples and verdicts.
type ReleaseVerdictEvaluator struct {
	mu    sync.Mutex
	cfg   EvaluatorConfig
	now   time.Time
	evals map[string]*evaluationRecord
}

// NewReleaseVerdictEvaluator builds an empty ledger with the given limits.
func NewReleaseVerdictEvaluator(cfg EvaluatorConfig) *ReleaseVerdictEvaluator {
	return &ReleaseVerdictEvaluator{
		cfg:   cfg,
		now:   time.Now(),
		evals: make(map[string]*evaluationRecord),
	}
}

// SetNow injects the clock used for window and verdict time checks.
func (e *ReleaseVerdictEvaluator) SetNow(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = now
}

// BeginEvaluation opens a sampling evaluation for one release.
func (e *ReleaseVerdictEvaluator) BeginEvaluation(release string, w ObservationWindow) (Evaluation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if strings.TrimSpace(release) == "" {
		return Evaluation{}, ErrInvalidRelease
	}
	if !w.End.After(w.Start) {
		return Evaluation{}, ErrInvalidWindow
	}
	if _, exists := e.evals[release]; exists {
		return Evaluation{}, ErrEvaluationExists
	}
	if len(e.evals) >= e.cfg.MaxEvaluations {
		return Evaluation{}, ErrEvaluationLimit
	}

	rec := &evaluationRecord{
		release:    release,
		window:     w,
		state:      StateSampling,
		metrics:    make(map[string]MetricSpec),
		seen:       make(map[sampleIdentity]struct{}),
		groupCount: make(map[Group]int),
	}
	e.evals[release] = rec
	return rec.view(), nil
}

// ConfigureMetric registers one metric, its direction and its minimum samples.
func (e *ReleaseVerdictEvaluator) ConfigureMetric(release string, spec MetricSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	rec, ok := e.evals[release]
	if !ok {
		return ErrEvaluationNotFound
	}
	if rec.verdict != nil {
		return ErrVerdictFinal
	}
	if !validMetricSpec(spec) {
		return ErrInvalidMetric
	}
	if _, exists := rec.metrics[spec.Name]; exists {
		return ErrMetricExists
	}
	if len(rec.metrics) >= e.cfg.MaxMetrics {
		return ErrMetricLimit
	}

	rec.metrics[spec.Name] = spec
	return nil
}

// RecordSample accepts one observation of a configured metric.
func (e *ReleaseVerdictEvaluator) RecordSample(release string, s Sample) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	rec, ok := e.evals[release]
	if !ok {
		return ErrEvaluationNotFound
	}
	if rec.verdict != nil {
		return ErrVerdictFinal
	}
	if _, ok := rec.metrics[s.Metric]; !ok {
		return ErrUnknownMetric
	}
	if s.Group != GroupBaseline && s.Group != GroupTreatment {
		return ErrInvalidGroup
	}
	if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) || strings.TrimSpace(s.UnitID) == "" {
		return ErrInvalidSample
	}

	key := sampleIdentity{Metric: s.Metric, Group: s.Group, UnitID: s.UnitID}
	if _, exists := rec.seen[key]; exists {
		return nil
	}
	if rec.groupCount[s.Group] >= e.cfg.MaxSamplesPerGroup {
		return ErrSampleLimit
	}

	rec.samples = append(rec.samples, s)
	rec.seen[key] = struct{}{}
	rec.groupCount[s.Group]++
	return nil
}

// Sufficiency reports per metric sample coverage of an evaluation.
func (e *ReleaseVerdictEvaluator) Sufficiency(release string) (Sufficiency, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	rec, ok := e.evals[release]
	if !ok {
		return Sufficiency{}, ErrEvaluationNotFound
	}
	suff := rec.sufficiency(e.now)
	if rec.verdict == nil {
		rec.state = suff.State
	}
	return suff, nil
}

// SubmitVerdict records the single final verdict of an evaluation.
func (e *ReleaseVerdictEvaluator) SubmitVerdict(release string, requested DecisionAction) (Verdict, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	rec, ok := e.evals[release]
	if !ok {
		return Verdict{}, ErrEvaluationNotFound
	}
	if rec.verdict != nil {
		return Verdict{}, ErrVerdictFinal
	}
	if requested != ActionRollout && requested != ActionRollback {
		return Verdict{}, ErrInvalidDecision
	}

	suff := rec.sufficiency(e.now)
	if !suff.WindowComplete || !suff.Ready {
		rec.state = StateInsufficient
		return Verdict{}, ErrSamplesInsufficient
	}

	breaches := rec.guardrailBreaches()
	action := requested
	if requested == ActionRollout {
		if len(breaches) > 0 {
			action = ActionRollback
		} else if rec.primaryRegressed() {
			rec.state = StateSampling
			return Verdict{}, ErrMetricRegressed
		}
	}

	verdict := Verdict{
		Release:           release,
		Action:            action,
		DecidedAt:         e.now,
		GuardrailBreached: append([]string(nil), breaches...),
	}
	rec.verdict = &verdict
	rec.state = StateDecided
	return copyVerdict(verdict), nil
}

// RevokeEvaluation drops a still sampling evaluation with a reason.
func (e *ReleaseVerdictEvaluator) RevokeEvaluation(release, reason string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	rec, ok := e.evals[release]
	if !ok {
		return ErrEvaluationNotFound
	}
	if rec.verdict != nil {
		return ErrVerdictFinal
	}
	if strings.TrimSpace(reason) == "" {
		return ErrReasonRequired
	}

	delete(e.evals, release)
	return nil
}

// Verdict returns the final verdict of a release when one exists.
func (e *ReleaseVerdictEvaluator) Verdict(release string) (Verdict, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	rec, ok := e.evals[release]
	if !ok || rec.verdict == nil {
		return Verdict{}, false
	}
	return copyVerdict(*rec.verdict), true
}

// Guardrails lists the guardrail metrics of an evaluation in name order.
func (e *ReleaseVerdictEvaluator) Guardrails(release string) ([]GuardrailStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	rec, ok := e.evals[release]
	if !ok {
		return nil, ErrEvaluationNotFound
	}

	names := rec.guardrailNames()
	breached := make(map[string]bool, len(names))
	if rec.verdict != nil {
		for _, name := range rec.verdict.GuardrailBreached {
			breached[name] = true
		}
	} else {
		for _, name := range rec.guardrailBreaches() {
			breached[name] = true
		}
	}

	statuses := make([]GuardrailStatus, 0, len(names))
	for _, name := range names {
		statuses = append(statuses, GuardrailStatus{Metric: name, Breached: breached[name]})
	}
	return statuses, nil
}

// Stats reports the ledger wide counters.
func (e *ReleaseVerdictEvaluator) Stats() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()

	stats := Stats{Evaluations: len(e.evals)}
	for _, rec := range e.evals {
		if rec.verdict != nil {
			stats.Decided++
		}
		stats.Samples += len(rec.samples)
	}
	return stats
}

type snapshotPayload struct {
	Version     int                  `json:"version"`
	Evaluations []snapshotEvaluation `json:"evaluations"`
	Checksum    string               `json:"checksum"`
}

type snapshotEvaluation struct {
	Release string            `json:"release"`
	Window  ObservationWindow `json:"window"`
	State   EvaluationState   `json:"state"`
	Metrics []MetricSpec      `json:"metrics"`
	Samples []Sample          `json:"samples"`
	Verdict *Verdict          `json:"verdict,omitempty"`
}

// Snapshot serialises evaluations, metrics, samples and verdicts.
func (e *ReleaseVerdictEvaluator) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	releases := make([]string, 0, len(e.evals))
	for release := range e.evals {
		releases = append(releases, release)
	}
	sort.Strings(releases)

	payload := snapshotPayload{
		Version:     1,
		Evaluations: make([]snapshotEvaluation, 0, len(releases)),
	}
	for _, release := range releases {
		rec := e.evals[release]
		metricNames := make([]string, 0, len(rec.metrics))
		for name := range rec.metrics {
			metricNames = append(metricNames, name)
		}
		sort.Strings(metricNames)
		metrics := make([]MetricSpec, 0, len(metricNames))
		for _, name := range metricNames {
			metrics = append(metrics, rec.metrics[name])
		}

		item := snapshotEvaluation{
			Release: rec.release,
			Window:  rec.window,
			State:   rec.state,
			Metrics: metrics,
			Samples: append([]Sample(nil), rec.samples...),
		}
		if rec.verdict != nil {
			v := copyVerdict(*rec.verdict)
			item.Verdict = &v
		}
		payload.Evaluations = append(payload.Evaluations, item)
	}

	payload.Checksum = ""
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	payload.Checksum = fmtHex(sum[:])
	return json.Marshal(payload)
}

// Restore replaces the ledger from a snapshot payload.
func (e *ReleaseVerdictEvaluator) Restore(data []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != 1 {
		return ErrBadSnapshot
	}
	checksum := payload.Checksum
	payload.Checksum = ""
	raw, err := json.Marshal(payload)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(raw)
	if checksum != fmtHex(sum[:]) {
		return ErrBadSnapshot
	}
	if len(payload.Evaluations) > e.cfg.MaxEvaluations {
		return ErrBadSnapshot
	}

	restored := make(map[string]*evaluationRecord, len(payload.Evaluations))
	for _, item := range payload.Evaluations {
		if strings.TrimSpace(item.Release) == "" || !item.Window.End.After(item.Window.Start) {
			return ErrBadSnapshot
		}
		if _, exists := restored[item.Release]; exists {
			return ErrBadSnapshot
		}
		if item.State != StateSampling && item.State != StateInsufficient && item.State != StateDecided {
			return ErrBadSnapshot
		}
		if len(item.Metrics) > e.cfg.MaxMetrics {
			return ErrBadSnapshot
		}

		rec := &evaluationRecord{
			release:    item.Release,
			window:     item.Window,
			state:      item.State,
			metrics:    make(map[string]MetricSpec, len(item.Metrics)),
			seen:       make(map[sampleIdentity]struct{}),
			groupCount: make(map[Group]int),
		}
		for _, spec := range item.Metrics {
			if !validMetricSpec(spec) {
				return ErrBadSnapshot
			}
			if _, exists := rec.metrics[spec.Name]; exists {
				return ErrBadSnapshot
			}
			rec.metrics[spec.Name] = spec
		}

		for _, sample := range item.Samples {
			if _, ok := rec.metrics[sample.Metric]; !ok {
				return ErrBadSnapshot
			}
			if sample.Group != GroupBaseline && sample.Group != GroupTreatment {
				return ErrBadSnapshot
			}
			if math.IsNaN(sample.Value) || math.IsInf(sample.Value, 0) || strings.TrimSpace(sample.UnitID) == "" {
				return ErrBadSnapshot
			}
			key := sampleIdentity{Metric: sample.Metric, Group: sample.Group, UnitID: sample.UnitID}
			if _, exists := rec.seen[key]; exists {
				return ErrBadSnapshot
			}
			rec.groupCount[sample.Group]++
			if rec.groupCount[sample.Group] > e.cfg.MaxSamplesPerGroup {
				return ErrBadSnapshot
			}
			rec.samples = append(rec.samples, sample)
			rec.seen[key] = struct{}{}
		}

		if item.Verdict != nil {
			if item.State != StateDecided {
				return ErrBadSnapshot
			}
			if item.Verdict.Release != item.Release {
				return ErrBadSnapshot
			}
			if item.Verdict.Action != ActionRollout && item.Verdict.Action != ActionRollback {
				return ErrBadSnapshot
			}
			for _, name := range item.Verdict.GuardrailBreached {
				spec, ok := rec.metrics[name]
				if !ok || !spec.Guardrail {
					return ErrBadSnapshot
				}
			}
			v := copyVerdict(*item.Verdict)
			rec.verdict = &v
		} else if item.State == StateDecided {
			return ErrBadSnapshot
		}

		restored[item.Release] = rec
	}

	e.evals = restored
	return nil
}

func (r *evaluationRecord) view() Evaluation {
	return Evaluation{
		Release:     r.release,
		Window:      r.window,
		State:       r.state,
		MetricCount: len(r.metrics),
		SampleCount: len(r.samples),
	}
}

func (r *evaluationRecord) sufficiency(now time.Time) Sufficiency {
	names := make([]string, 0, len(r.metrics))
	for name := range r.metrics {
		names = append(names, name)
	}
	sort.Strings(names)

	windowComplete := !now.Before(r.window.End)
	allReady := true
	metrics := make([]MetricSufficiency, 0, len(names))
	for _, name := range names {
		spec := r.metrics[name]
		baseline, treatment := r.metricCounts(name)
		ready := baseline >= spec.MinSamplesPerGroup && treatment >= spec.MinSamplesPerGroup
		if !ready {
			allReady = false
		}
		metrics = append(metrics, MetricSufficiency{
			Metric:    name,
			Baseline:  baseline,
			Treatment: treatment,
			Required:  spec.MinSamplesPerGroup,
			Ready:     ready,
		})
	}

	ready := windowComplete && allReady
	state := StateInsufficient
	if r.verdict != nil {
		state = StateDecided
	} else if ready {
		state = StateSampling
	}
	return Sufficiency{
		Release:        r.release,
		State:          state,
		WindowComplete: windowComplete,
		Ready:          ready,
		Metrics:        metrics,
	}
}

func (r *evaluationRecord) metricCounts(metric string) (int, int) {
	baseline, treatment := 0, 0
	for _, sample := range r.samples {
		if sample.Metric != metric {
			continue
		}
		switch sample.Group {
		case GroupBaseline:
			baseline++
		case GroupTreatment:
			treatment++
		}
	}
	return baseline, treatment
}

func (r *evaluationRecord) guardrailNames() []string {
	names := make([]string, 0)
	for name, spec := range r.metrics {
		if spec.Guardrail {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (r *evaluationRecord) guardrailBreaches() []string {
	breaches := make([]string, 0)
	for _, name := range r.guardrailNames() {
		spec := r.metrics[name]
		for _, sample := range r.samples {
			if sample.Metric == name && sample.Group == GroupTreatment &&
				(sample.Value < spec.GuardrailMin || sample.Value > spec.GuardrailMax) {
				breaches = append(breaches, name)
				break
			}
		}
	}
	return breaches
}

func (r *evaluationRecord) primaryRegressed() bool {
	for name, spec := range r.metrics {
		if spec.Guardrail {
			continue
		}
		var baselineSum, treatmentSum float64
		baseline, treatment := 0, 0
		for _, sample := range r.samples {
			if sample.Metric != name {
				continue
			}
			switch sample.Group {
			case GroupBaseline:
				baselineSum += sample.Value
				baseline++
			case GroupTreatment:
				treatmentSum += sample.Value
				treatment++
			}
		}
		if baseline == 0 || treatment == 0 {
			continue
		}
		baselineAvg := baselineSum / float64(baseline)
		treatmentAvg := treatmentSum / float64(treatment)
		switch spec.Direction {
		case HigherIsBetter:
			if treatmentAvg < baselineAvg {
				return true
			}
		case LowerIsBetter:
			if treatmentAvg > baselineAvg {
				return true
			}
		}
	}
	return false
}

func validMetricSpec(spec MetricSpec) bool {
	if strings.TrimSpace(spec.Name) == "" {
		return false
	}
	if spec.Direction != HigherIsBetter && spec.Direction != LowerIsBetter {
		return false
	}
	if spec.MinSamplesPerGroup < 1 {
		return false
	}
	if spec.Guardrail && !(spec.GuardrailMin < spec.GuardrailMax) {
		return false
	}
	return true
}

func copyVerdict(v Verdict) Verdict {
	copy := v
	if v.GuardrailBreached != nil {
		copy.GuardrailBreached = append([]string(nil), v.GuardrailBreached...)
	}
	return copy
}

func fmtHex(data []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(data)*2)
	for i, b := range data {
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&0x0f]
	}
	return string(out)
}
