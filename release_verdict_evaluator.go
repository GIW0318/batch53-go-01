package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// ReleaseVerdictEvaluator holds release evaluations, their samples and verdicts.
type ReleaseVerdictEvaluator struct {
	cfg EvaluatorConfig
}

// NewReleaseVerdictEvaluator builds an empty ledger with the given limits.
func NewReleaseVerdictEvaluator(cfg EvaluatorConfig) *ReleaseVerdictEvaluator {
	return &ReleaseVerdictEvaluator{cfg: cfg}
}

// SetNow injects the clock used for window and verdict time checks.
func (e *ReleaseVerdictEvaluator) SetNow(now time.Time) {
}

// BeginEvaluation opens a sampling evaluation for one release.
func (e *ReleaseVerdictEvaluator) BeginEvaluation(release string, w ObservationWindow) (Evaluation, error) {
	return Evaluation{}, errNotImplemented
}

// ConfigureMetric registers one metric, its direction and its minimum samples.
func (e *ReleaseVerdictEvaluator) ConfigureMetric(release string, spec MetricSpec) error {
	return errNotImplemented
}

// RecordSample accepts one observation of a configured metric.
func (e *ReleaseVerdictEvaluator) RecordSample(release string, s Sample) error {
	return errNotImplemented
}

// Sufficiency reports per metric sample coverage of an evaluation.
func (e *ReleaseVerdictEvaluator) Sufficiency(release string) (Sufficiency, error) {
	return Sufficiency{}, errNotImplemented
}

// SubmitVerdict records the single final verdict of an evaluation.
func (e *ReleaseVerdictEvaluator) SubmitVerdict(release string, requested DecisionAction) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// RevokeEvaluation drops a still sampling evaluation with a reason.
func (e *ReleaseVerdictEvaluator) RevokeEvaluation(release, reason string) error {
	return errNotImplemented
}

// Verdict returns the final verdict of a release when one exists.
func (e *ReleaseVerdictEvaluator) Verdict(release string) (Verdict, bool) {
	return Verdict{}, false
}

// Guardrails lists the guardrail metrics of an evaluation in name order.
func (e *ReleaseVerdictEvaluator) Guardrails(release string) ([]GuardrailStatus, error) {
	return nil, errNotImplemented
}

// Stats reports the ledger wide counters.
func (e *ReleaseVerdictEvaluator) Stats() Stats {
	return Stats{}
}

// Snapshot serialises evaluations, metrics, samples and verdicts.
func (e *ReleaseVerdictEvaluator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (e *ReleaseVerdictEvaluator) Restore(data []byte) error {
	return errNotImplemented
}
