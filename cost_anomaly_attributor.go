package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSeries   = errors.New("invalid cost series")
	ErrInvalidPeriod   = errors.New("invalid billing period")
	ErrInvalidAmount   = errors.New("invalid cost amount")
	ErrSeriesLimit     = errors.New("cost series limit reached")
	ErrTooManyLabels   = errors.New("too many label dimensions")
	ErrNoEvent         = errors.New("no cost anomaly event")
	ErrNotConfirmed    = errors.New("anomaly is not consecutive enough to confirm")
	ErrOverAttribution = errors.New("attribution exceeds the anomaly amount")
	ErrInvalidSplit    = errors.New("invalid attribution split")
	ErrAlreadyResolved = errors.New("anomaly already resolved")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Anomaly event states.
const (
	EventSuspected  = "suspected"
	EventConfirmed  = "confirmed"
	EventResolved   = "resolved"
	EventSuppressed = "suppressed"
)

// AttributorConfig bounds the evaluation windows and resources.
type AttributorConfig struct {
	BaselineWindow int
	BandPercent    int
	ConfirmPeriods int
	MaxSeries      int
	MaxLabels      int
	MaxEvents      int
}

// CostSplit is one attribution slice of an anomaly increment.
type CostSplit struct {
	Service string
	Tag     string
	Amount  int64
}

// CostEvent is one detected anomaly of a cost series.
type CostEvent struct {
	Series      string
	Period      int64
	Baseline    int64
	Actual      int64
	Anomaly     int64
	Status      string
	Breaches    int
	Attributed  int64
	Unallocated int64
	Suppressed  bool
	Reason      string
}

// Attribution is the attribution result of one cost event.
type Attribution struct {
	Anomaly     int64
	Attributed  int64
	Unallocated int64
	Splits      []CostSplit
}

// CostStats reports the attributor counters.
type CostStats struct {
	Series     int
	Periods    int
	Events     int
	Confirmed  int
	Suppressed int
}

// CostAnomalyAttributor keeps cost series, baselines and anomaly events.
type CostAnomalyAttributor struct {
	cfg AttributorConfig
}

// NewCostAnomalyAttributor builds an empty attributor.
func NewCostAnomalyAttributor(cfg AttributorConfig) *CostAnomalyAttributor {
	return &CostAnomalyAttributor{cfg: cfg}
}

// Ingest records the cost amount of a series for one billing period.
func (a *CostAnomalyAttributor) Ingest(seriesID string, period int64, amount int64, labels map[string]string) error {
	return errNotImplemented
}

// Evaluate detects anomalies of one billing period against prior periods.
func (a *CostAnomalyAttributor) Evaluate(period int64) ([]CostEvent, error) {
	return nil, errNotImplemented
}

// Confirm promotes the latest suspected event once it is consecutive enough.
func (a *CostAnomalyAttributor) Confirm(seriesID string) (CostEvent, error) {
	return CostEvent{}, errNotImplemented
}

// Attribute splits the anomaly increment of an event across services and tags.
func (a *CostAnomalyAttributor) Attribute(seriesID string, period int64, splits []CostSplit) (Attribution, error) {
	return Attribution{}, errNotImplemented
}

// Suppress marks a billing period as covered by a global price adjustment.
func (a *CostAnomalyAttributor) Suppress(period int64, reason string) error {
	return errNotImplemented
}

// Resolve closes an anomaly event.
func (a *CostAnomalyAttributor) Resolve(seriesID string, period int64, reason string) error {
	return errNotImplemented
}

// Event returns one stored event, including suppressed raw records.
func (a *CostAnomalyAttributor) Event(seriesID string, period int64) (CostEvent, bool) {
	return CostEvent{}, false
}

// Events lists the stored events ordered by period then series.
func (a *CostAnomalyAttributor) Events() []CostEvent {
	return nil
}

// Stats returns the attributor counters.
func (a *CostAnomalyAttributor) Stats() CostStats {
	return CostStats{}
}

// Snapshot serialises baselines, events and attribution results.
func (a *CostAnomalyAttributor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the attributor state from a snapshot payload.
func (a *CostAnomalyAttributor) Restore(data []byte) error {
	return errNotImplemented
}
