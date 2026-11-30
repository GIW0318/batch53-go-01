package task

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync"
)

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

const snapshotVersion = 1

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

type costPoint struct {
	amount int64
	labels map[string]string
}

type seriesState struct {
	points           map[int64]costPoint
	evaluated        map[int64]bool
	breachCount      int
	lastBreachPeriod int64
	baseline         int64
	baselineSet      bool
}

type eventRecord struct {
	data   CostEvent
	splits []CostSplit
}

type splitKey struct {
	service string
	tag     string
}

type eventKey struct {
	series string
	period int64
}

// CostAnomalyAttributor keeps cost series, baselines and anomaly events.
type CostAnomalyAttributor struct {
	mu         sync.RWMutex
	cfg        AttributorConfig
	series     map[string]*seriesState
	events     []eventRecord
	suppressed map[int64]string
}

// NewCostAnomalyAttributor builds an empty attributor.
func NewCostAnomalyAttributor(cfg AttributorConfig) *CostAnomalyAttributor {
	return &CostAnomalyAttributor{
		cfg:        normalizeConfig(cfg),
		series:     make(map[string]*seriesState),
		suppressed: make(map[int64]string),
	}
}

func normalizeConfig(cfg AttributorConfig) AttributorConfig {
	if cfg.BaselineWindow <= 0 {
		cfg.BaselineWindow = 3
	}
	if cfg.BandPercent < 0 {
		cfg.BandPercent = 20
	}
	if cfg.ConfirmPeriods <= 0 {
		cfg.ConfirmPeriods = 1
	}
	if cfg.MaxSeries <= 0 {
		cfg.MaxSeries = 1024
	}
	if cfg.MaxLabels <= 0 {
		cfg.MaxLabels = 16
	}
	if cfg.MaxEvents <= 0 {
		cfg.MaxEvents = 1024
	}
	return cfg
}

// Ingest records the cost amount of a series for one billing period.
func (a *CostAnomalyAttributor) Ingest(seriesID string, period int64, amount int64, labels map[string]string) error {
	if seriesID == "" {
		return ErrInvalidSeries
	}
	if period <= 0 {
		return ErrInvalidPeriod
	}
	if amount < 0 {
		return ErrInvalidAmount
	}
	if len(labels) > a.cfg.MaxLabels {
		return ErrTooManyLabels
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	series, ok := a.series[seriesID]
	if !ok {
		if len(a.series) >= a.cfg.MaxSeries {
			return ErrSeriesLimit
		}
		series = &seriesState{
			points:    make(map[int64]costPoint),
			evaluated: make(map[int64]bool),
		}
		a.series[seriesID] = series
	}
	series.points[period] = costPoint{
		amount: amount,
		labels: cloneLabels(labels),
	}

	if reason, suppressed := a.suppressed[period]; suppressed {
		a.upsertSuppressedLocked(seriesID, period, series, amount, reason)
	}
	return nil
}

// Evaluate detects anomalies of one billing period against prior periods.
func (a *CostAnomalyAttributor) Evaluate(period int64) ([]CostEvent, error) {
	if period <= 0 {
		return nil, ErrInvalidPeriod
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	ids := make([]string, 0, len(a.series))
	for id := range a.series {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	reason, suppressedPeriod := a.suppressed[period]
	result := make([]CostEvent, 0)
	for _, id := range ids {
		series := a.series[id]
		point, ok := series.points[period]
		if !ok {
			continue
		}

		if suppressedPeriod {
			a.upsertSuppressedLocked(id, period, series, point.amount, reason)
			series.evaluated[period] = true
			if series.lastBreachPeriod <= period {
				series.breachCount = 0
				series.lastBreachPeriod = 0
			}
			continue
		}

		if idx := a.findEventIndexLocked(id, period); idx >= 0 {
			rec := a.events[idx]
			if rec.data.Status != EventSuppressed && rec.data.Status != EventResolved {
				result = append(result, rec.data)
			}
			continue
		}
		if series.evaluated[period] {
			continue
		}

		baseline, complete := a.baselineLocked(series, period)
		if !complete {
			continue
		}
		series.baseline = baseline
		series.baselineSet = true

		upper, lower := bandBounds(baseline, a.cfg.BandPercent)
		if point.amount > upper || point.amount < lower {
			breaches := 1
			if series.lastBreachPeriod == period-1 {
				breaches = series.breachCount + 1
			}
			if period >= series.lastBreachPeriod {
				series.breachCount = breaches
				series.lastBreachPeriod = period
			}

			anomaly := absoluteDifference(point.amount, baseline)
			event := CostEvent{
				Series:      id,
				Period:      period,
				Baseline:    baseline,
				Actual:      point.amount,
				Anomaly:     anomaly,
				Status:      EventSuspected,
				Breaches:    breaches,
				Unallocated: anomaly,
			}
			rec := eventRecord{data: event}
			a.addEventLocked(rec)
			result = append(result, event)
		} else if series.lastBreachPeriod < period {
			series.breachCount = 0
			series.lastBreachPeriod = 0
		}
		series.evaluated[period] = true
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].Period != result[j].Period {
			return result[i].Period < result[j].Period
		}
		return result[i].Series < result[j].Series
	})
	return result, nil
}

// Confirm promotes the latest suspected event once it is consecutive enough.
func (a *CostAnomalyAttributor) Confirm(seriesID string) (CostEvent, error) {
	if seriesID == "" {
		return CostEvent{}, ErrInvalidSeries
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	idx := a.latestEventIndexLocked(seriesID)
	if idx < 0 {
		return CostEvent{}, ErrNoEvent
	}

	event := a.events[idx].data
	switch event.Status {
	case EventResolved:
		return CostEvent{}, ErrAlreadyResolved
	case EventConfirmed:
		return event, nil
	case EventSuspected:
		if event.Breaches < a.cfg.ConfirmPeriods {
			return CostEvent{}, ErrNotConfirmed
		}
		a.events[idx].data.Status = EventConfirmed
		return a.events[idx].data, nil
	default:
		return CostEvent{}, ErrNotConfirmed
	}
}

// Attribute splits the anomaly increment of an event across services and tags.
func (a *CostAnomalyAttributor) Attribute(seriesID string, period int64, splits []CostSplit) (Attribution, error) {
	if seriesID == "" {
		return Attribution{}, ErrInvalidSeries
	}
	if period <= 0 {
		return Attribution{}, ErrInvalidPeriod
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	idx := a.findEventIndexLocked(seriesID, period)
	if idx < 0 {
		return Attribution{}, ErrNoEvent
	}
	rec := &a.events[idx]
	if rec.data.Status == EventResolved {
		return Attribution{}, ErrAlreadyResolved
	}
	if rec.data.Status == EventSuppressed {
		return Attribution{}, ErrNoEvent
	}

	normalized := make([]CostSplit, 0, len(splits))
	seen := make(map[splitKey]bool, len(splits))
	var attributed int64
	for _, split := range splits {
		if split.Amount < 0 {
			return Attribution{}, ErrInvalidSplit
		}
		if strings.TrimSpace(split.Service) == "" && strings.TrimSpace(split.Tag) == "" {
			return Attribution{}, ErrInvalidSplit
		}
		key := splitKey{service: split.Service, tag: split.Tag}
		if seen[key] {
			continue
		}
		seen[key] = true
		if split.Amount > rec.data.Anomaly-attributed {
			return Attribution{}, ErrOverAttribution
		}
		attributed += split.Amount
		normalized = append(normalized, split)
	}

	unallocated := rec.data.Anomaly - attributed
	rec.splits = cloneSplits(normalized)
	rec.data.Attributed = attributed
	rec.data.Unallocated = unallocated

	return Attribution{
		Anomaly:     rec.data.Anomaly,
		Attributed:  attributed,
		Unallocated: unallocated,
		Splits:      cloneSplits(normalized),
	}, nil
}

// Suppress marks a billing period as covered by a global price adjustment.
func (a *CostAnomalyAttributor) Suppress(period int64, reason string) error {
	if period <= 0 {
		return ErrInvalidPeriod
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.suppressed[period] = reason
	ids := make([]string, 0, len(a.series))
	for id := range a.series {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		series := a.series[id]
		point, ok := series.points[period]
		if !ok {
			continue
		}
		a.upsertSuppressedLocked(id, period, series, point.amount, reason)
		series.evaluated[period] = true
		if series.lastBreachPeriod <= period {
			series.breachCount = 0
			series.lastBreachPeriod = 0
		}
	}
	return nil
}

// Resolve closes an anomaly event.
func (a *CostAnomalyAttributor) Resolve(seriesID string, period int64, reason string) error {
	if seriesID == "" {
		return ErrInvalidSeries
	}
	if period <= 0 {
		return ErrInvalidPeriod
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	idx := a.findEventIndexLocked(seriesID, period)
	if idx < 0 {
		return ErrNoEvent
	}
	event := &a.events[idx].data
	if event.Status == EventResolved {
		return ErrAlreadyResolved
	}
	if event.Status != EventConfirmed {
		return ErrNotConfirmed
	}
	event.Status = EventResolved
	event.Reason = reason
	return nil
}

// Event returns one stored event, including suppressed raw records.
func (a *CostAnomalyAttributor) Event(seriesID string, period int64) (CostEvent, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	idx := a.findEventIndexLocked(seriesID, period)
	if idx < 0 {
		return CostEvent{}, false
	}
	return a.events[idx].data, true
}

// Events lists the stored events ordered by period then series.
func (a *CostAnomalyAttributor) Events() []CostEvent {
	a.mu.RLock()
	defer a.mu.RUnlock()

	events := make([]CostEvent, 0, len(a.events))
	for _, rec := range a.events {
		events = append(events, rec.data)
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].Period != events[j].Period {
			return events[i].Period < events[j].Period
		}
		return events[i].Series < events[j].Series
	})
	return events
}

// Stats returns the attributor counters.
func (a *CostAnomalyAttributor) Stats() CostStats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stats := CostStats{Series: len(a.series), Events: len(a.events)}
	for _, series := range a.series {
		stats.Periods += len(series.points)
	}
	for _, rec := range a.events {
		switch rec.data.Status {
		case EventConfirmed:
			stats.Confirmed++
		case EventSuppressed:
			stats.Suppressed++
		}
	}
	return stats
}

// Snapshot serialises baselines, events and attribution results.
func (a *CostAnomalyAttributor) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{Version: snapshotVersion}

	ids := make([]string, 0, len(a.series))
	for id := range a.series {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		series := a.series[id]
		entry := snapshotSeries{
			ID:               id,
			BreachCount:      series.breachCount,
			LastBreachPeriod: series.lastBreachPeriod,
			Baseline:         series.baseline,
			BaselineSet:      series.baselineSet,
		}
		periods := make([]int64, 0, len(series.points))
		for period := range series.points {
			periods = append(periods, period)
		}
		sort.Slice(periods, func(i, j int) bool { return periods[i] < periods[j] })
		for _, period := range periods {
			point := series.points[period]
			entry.Points = append(entry.Points, snapshotPoint{
				Period: period,
				Amount: point.amount,
				Labels: cloneLabels(point.labels),
			})
		}
		evaluated := make([]int64, 0, len(series.evaluated))
		for period, ok := range series.evaluated {
			if ok {
				evaluated = append(evaluated, period)
			}
		}
		sort.Slice(evaluated, func(i, j int) bool { return evaluated[i] < evaluated[j] })
		entry.Evaluated = evaluated
		payload.Series = append(payload.Series, entry)
	}

	records := append([]eventRecord(nil), a.events...)
	sort.Slice(records, func(i, j int) bool {
		if records[i].data.Period != records[j].data.Period {
			return records[i].data.Period < records[j].data.Period
		}
		return records[i].data.Series < records[j].data.Series
	})
	for _, rec := range records {
		payload.Events = append(payload.Events, snapshotEvent{
			Event:  rec.data,
			Splits: cloneSplits(rec.splits),
		})
	}

	periods := make([]int64, 0, len(a.suppressed))
	for period := range a.suppressed {
		periods = append(periods, period)
	}
	sort.Slice(periods, func(i, j int) bool { return periods[i] < periods[j] })
	for _, period := range periods {
		payload.Suppressed = append(payload.Suppressed, snapshotSuppressed{
			Period: period,
			Reason: a.suppressed[period],
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the attributor state from a snapshot payload.
func (a *CostAnomalyAttributor) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if len(payload.Series) > a.cfg.MaxSeries || len(payload.Events) > a.cfg.MaxEvents {
		return ErrBadSnapshot
	}

	nextSeries := make(map[string]*seriesState, len(payload.Series))
	for _, entry := range payload.Series {
		if entry.ID == "" {
			return ErrBadSnapshot
		}
		if _, exists := nextSeries[entry.ID]; exists {
			return ErrBadSnapshot
		}
		if entry.BreachCount < 0 || entry.LastBreachPeriod < 0 || entry.Baseline < 0 {
			return ErrBadSnapshot
		}
		series := &seriesState{
			points:           make(map[int64]costPoint, len(entry.Points)),
			evaluated:        make(map[int64]bool, len(entry.Evaluated)),
			breachCount:      entry.BreachCount,
			lastBreachPeriod: entry.LastBreachPeriod,
			baseline:         entry.Baseline,
			baselineSet:      entry.BaselineSet,
		}
		for _, point := range entry.Points {
			if point.Period <= 0 || point.Amount < 0 || len(point.Labels) > a.cfg.MaxLabels {
				return ErrBadSnapshot
			}
			if _, exists := series.points[point.Period]; exists {
				return ErrBadSnapshot
			}
			series.points[point.Period] = costPoint{
				amount: point.Amount,
				labels: cloneLabels(point.Labels),
			}
		}
		for _, period := range entry.Evaluated {
			if period <= 0 {
				return ErrBadSnapshot
			}
			if _, exists := series.evaluated[period]; exists {
				return ErrBadSnapshot
			}
			series.evaluated[period] = true
		}
		nextSeries[entry.ID] = series
	}

	nextEvents := make([]eventRecord, 0, len(payload.Events))
	seenEvents := make(map[eventKey]bool, len(payload.Events))
	for _, entry := range payload.Events {
		event := entry.Event
		if event.Series == "" || event.Period <= 0 {
			return ErrBadSnapshot
		}
		series, ok := nextSeries[event.Series]
		if !ok {
			return ErrBadSnapshot
		}
		if _, ok := series.points[event.Period]; !ok {
			return ErrBadSnapshot
		}
		if event.Baseline < 0 || event.Actual < 0 || event.Anomaly < 0 ||
			event.Breaches < 0 || event.Attributed < 0 || event.Unallocated < 0 {
			return ErrBadSnapshot
		}
		if !validEventStatus(event.Status) {
			return ErrBadSnapshot
		}
		if event.Attributed > event.Anomaly ||
			event.Unallocated != event.Anomaly-event.Attributed {
			return ErrBadSnapshot
		}
		key := eventKey{series: event.Series, period: event.Period}
		if seenEvents[key] {
			return ErrBadSnapshot
		}
		seenEvents[key] = true

		normalized := make([]CostSplit, 0, len(entry.Splits))
		splitSeen := make(map[splitKey]bool, len(entry.Splits))
		var attributed int64
		for _, split := range entry.Splits {
			if split.Amount < 0 ||
				(strings.TrimSpace(split.Service) == "" && strings.TrimSpace(split.Tag) == "") {
				return ErrBadSnapshot
			}
			splitID := splitKey{service: split.Service, tag: split.Tag}
			if splitSeen[splitID] {
				return ErrBadSnapshot
			}
			splitSeen[splitID] = true
			if split.Amount > event.Anomaly-attributed {
				return ErrBadSnapshot
			}
			attributed += split.Amount
			normalized = append(normalized, split)
		}
		if attributed != event.Attributed {
			return ErrBadSnapshot
		}
		nextEvents = append(nextEvents, eventRecord{data: event, splits: normalized})
	}

	nextSuppressed := make(map[int64]string, len(payload.Suppressed))
	for _, entry := range payload.Suppressed {
		if entry.Period <= 0 {
			return ErrBadSnapshot
		}
		if _, exists := nextSuppressed[entry.Period]; exists {
			return ErrBadSnapshot
		}
		nextSuppressed[entry.Period] = entry.Reason
	}

	a.series = nextSeries
	a.events = nextEvents
	a.suppressed = nextSuppressed
	return nil
}

func cloneLabels(labels map[string]string) map[string]string {
	if labels == nil {
		return nil
	}
	cloned := make(map[string]string, len(labels))
	for key, value := range labels {
		cloned[key] = value
	}
	return cloned
}

func cloneSplits(splits []CostSplit) []CostSplit {
	if splits == nil {
		return nil
	}
	return append([]CostSplit(nil), splits...)
}

func (a *CostAnomalyAttributor) baselineLocked(series *seriesState, period int64) (int64, bool) {
	window := a.cfg.BaselineWindow
	if window <= 0 || period <= int64(window) {
		return 0, false
	}

	sum := new(big.Int)
	value := new(big.Int)
	count := int64(0)
	for p := period - int64(window); p < period; p++ {
		point, ok := series.points[p]
		if !ok {
			return 0, false
		}
		if series.baselineSet {
			upper, lower := bandBounds(series.baseline, a.cfg.BandPercent)
			if point.amount > upper || point.amount < lower {
				continue
			}
		}
		value.SetInt64(point.amount)
		sum.Add(sum, value)
		count++
	}
	if count == 0 {
		if series.baselineSet {
			return series.baseline, true
		}
		return 0, false
	}
	sum.Quo(sum, big.NewInt(count))
	if !sum.IsInt64() {
		return 0, false
	}
	return sum.Int64(), true
}

func bandBounds(baseline int64, percent int) (int64, int64) {
	if percent < 0 {
		percent = 0
	}
	p := int64(percent)
	delta := (baseline/100)*p + (baseline%100)*p/100
	upper := baseline
	if delta > math.MaxInt64-baseline {
		upper = math.MaxInt64
	} else {
		upper += delta
	}
	lower := int64(0)
	if delta < baseline {
		lower = baseline - delta
	}
	return upper, lower
}

func absoluteDifference(left, right int64) int64 {
	if left >= right {
		return left - right
	}
	return right - left
}

func validEventStatus(status string) bool {
	switch status {
	case EventSuspected, EventConfirmed, EventResolved, EventSuppressed:
		return true
	default:
		return false
	}
}

func (a *CostAnomalyAttributor) findEventIndexLocked(seriesID string, period int64) int {
	for idx := range a.events {
		event := a.events[idx].data
		if event.Series == seriesID && event.Period == period {
			return idx
		}
	}
	return -1
}

func (a *CostAnomalyAttributor) latestEventIndexLocked(seriesID string) int {
	latest := -1
	for idx := range a.events {
		event := a.events[idx].data
		if event.Series != seriesID {
			continue
		}
		if latest < 0 || event.Period > a.events[latest].data.Period {
			latest = idx
		}
	}
	return latest
}

func (a *CostAnomalyAttributor) addEventLocked(rec eventRecord) {
	if idx := a.findEventIndexLocked(rec.data.Series, rec.data.Period); idx >= 0 {
		a.events[idx] = rec
		return
	}
	for len(a.events) >= a.cfg.MaxEvents {
		oldest := 0
		for idx := 1; idx < len(a.events); idx++ {
			left := a.events[idx].data
			right := a.events[oldest].data
			if left.Period < right.Period ||
				(left.Period == right.Period && left.Series < right.Series) {
				oldest = idx
			}
		}
		a.events = append(a.events[:oldest], a.events[oldest+1:]...)
	}
	a.events = append(a.events, rec)
}

func (a *CostAnomalyAttributor) upsertSuppressedLocked(seriesID string, period int64, series *seriesState, amount int64, reason string) {
	idx := a.findEventIndexLocked(seriesID, period)
	if idx >= 0 {
		event := &a.events[idx].data
		if event.Status == EventResolved {
			return
		}
		event.Status = EventSuppressed
		event.Suppressed = true
		event.Reason = reason
		return
	}

	baseline := int64(0)
	anomaly := int64(0)
	if value, complete := a.baselineLocked(series, period); complete {
		baseline = value
		anomaly = absoluteDifference(amount, baseline)
	}
	rec := eventRecord{data: CostEvent{
		Series:      seriesID,
		Period:      period,
		Baseline:    baseline,
		Actual:      amount,
		Anomaly:     anomaly,
		Status:      EventSuppressed,
		Unallocated: anomaly,
		Suppressed:  true,
		Reason:      reason,
	}}
	a.addEventLocked(rec)
}

type snapshotPayload struct {
	Version    int                  `json:"version"`
	Series     []snapshotSeries     `json:"series,omitempty"`
	Events     []snapshotEvent      `json:"events,omitempty"`
	Suppressed []snapshotSuppressed `json:"suppressed,omitempty"`
}

type snapshotSeries struct {
	ID               string          `json:"id"`
	Points           []snapshotPoint `json:"points,omitempty"`
	Evaluated        []int64         `json:"evaluated,omitempty"`
	BreachCount      int             `json:"breach_count,omitempty"`
	LastBreachPeriod int64           `json:"last_breach_period,omitempty"`
	Baseline         int64           `json:"baseline,omitempty"`
	BaselineSet      bool            `json:"baseline_set,omitempty"`
}

type snapshotPoint struct {
	Period int64             `json:"period"`
	Amount int64             `json:"amount"`
	Labels map[string]string `json:"labels,omitempty"`
}

type snapshotEvent struct {
	Event  CostEvent   `json:"event"`
	Splits []CostSplit `json:"splits,omitempty"`
}

type snapshotSuppressed struct {
	Period int64  `json:"period"`
	Reason string `json:"reason,omitempty"`
}
