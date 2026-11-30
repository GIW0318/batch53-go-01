package task

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig    = errors.New("invalid pacing configuration")
	ErrInvalidEncounter = errors.New("encounter id required")
	ErrNoMembers        = errors.New("party must contain at least one member")
	ErrDuplicateMember  = errors.New("duplicate party member")
	ErrAlreadyStarted   = errors.New("encounter already started")
	ErrNotStarted       = errors.New("encounter not started")
	ErrFrozen           = errors.New("encounter pacing is frozen")
	ErrUnknownMember    = errors.New("player is not in the current party")
	ErrInvalidEvent     = errors.New("invalid pacing event")
	ErrWindowFull       = errors.New("pacing window event limit reached")
	ErrClockBackwards   = errors.New("pacing clock cannot move backwards")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Event kinds aggregated by the pacing window.
const (
	EventDeath        = "death"
	EventDown         = "down"
	EventMechanicFail = "mechanic_fail"
	EventHealingGap   = "healing_gap"
	EventDamage       = "damage"
	EventHeal         = "heal"
)

const pacingSnapshotVersion = 1
const maxInt64Value = int64(^uint64(0) >> 1)

// PacingConfig carries the window, threshold and adjustment limits.
type PacingConfig struct {
	WindowTicks    int64
	TierThresholds []int64
	Hysteresis     int64
	CooldownTicks  int64
	MaxAdjustments int
	MaxEvents      int
}

// PacingEvent is one performance sample reported by the encounter runtime.
type PacingEvent struct {
	Kind     string
	PlayerID string
	Impact   int64
	At       int64
}

// WindowSummary is the aggregated view of the active sliding window.
type WindowSummary struct {
	Score         int64
	Samples       int
	Members       int
	Deaths        int
	Downs         int
	MechanicFails int
	HealingGap    int64
	From          int64
	To            int64
}

// TierChange reports the outcome of one automatic adjustment attempt.
type TierChange struct {
	Tier        int
	Changed     bool
	Suggested   int
	Adjustments int
	Reason      string
}

// Explanation carries aggregate window metrics and adjustment reasons.
type Explanation struct {
	Score       int64
	Samples     int
	Tier        int
	Suggested   int
	Adjustments int
	Reasons     []string
}

type pacingSnapshot struct {
	Version       int           `json:"version"`
	Config        PacingConfig  `json:"config"`
	EncounterID   string        `json:"encounter_id"`
	Members       []string      `json:"members"`
	Events        []PacingEvent `json:"events"`
	Now           int64         `json:"now"`
	Tier          int           `json:"tier"`
	CooldownUntil int64         `json:"cooldown_until"`
	Adjustments   int           `json:"adjustments"`
	Frozen        bool          `json:"frozen"`
}

// EncounterPacingDirector maintains pacing for one encounter at a time.
type EncounterPacingDirector struct {
	mu  sync.RWMutex
	cfg PacingConfig

	started       bool
	frozen        bool
	encounterID   string
	members       []string
	memberSet     map[string]struct{}
	now           int64
	events        []PacingEvent
	tier          int
	cooldownUntil int64
	adjustments   int
}

// NewEncounterPacingDirector validates the configuration.
func NewEncounterPacingDirector(cfg PacingConfig) (*EncounterPacingDirector, error) {
	normalized, err := validateConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &EncounterPacingDirector{cfg: normalized}, nil
}

// BeginEncounter starts a fresh encounter with the given party.
func (d *EncounterPacingDirector) BeginEncounter(encounterID string, members []string) error {
	id := strings.TrimSpace(encounterID)
	if id == "" {
		return ErrInvalidEncounter
	}
	party, err := validateMembers(members)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		return ErrAlreadyStarted
	}
	d.startLocked(id, party)
	return nil
}

// ReportEvent adds one performance sample to the sliding window.
func (d *EncounterPacingDirector) ReportEvent(event PacingEvent) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.started {
		return ErrNotStarted
	}
	if d.frozen {
		return ErrFrozen
	}
	if !validEventKind(event.Kind) || event.At < 0 {
		return ErrInvalidEvent
	}
	if _, ok := d.memberSet[event.PlayerID]; !ok {
		return ErrUnknownMember
	}

	if d.isDuplicateLocked(event) {
		return ErrInvalidEvent
	}

	nextNow := d.now
	if event.At > nextNow {
		nextNow = event.At
	}
	cutoff := windowStart(nextNow, d.cfg.WindowTicks)
	// Events older than the active window are accepted but can never affect it.
	if event.At < cutoff {
		d.pruneLocked(d.now)
		return nil
	}
	if d.activeCountLocked(cutoff) >= d.cfg.MaxEvents {
		return ErrWindowFull
	}

	d.now = nextNow
	d.pruneLocked(d.now)
	d.events = append(d.events, event)
	return nil
}

// SetNow advances the pacing clock used for window pruning and cooldowns.
func (d *EncounterPacingDirector) SetNow(now int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.started {
		return ErrNotStarted
	}
	if now < d.now {
		return ErrClockBackwards
	}
	d.now = now
	d.pruneLocked(now)
	return nil
}

// Window returns the aggregated sliding window.
func (d *EncounterPacingDirector) Window() WindowSummary {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.started {
		return WindowSummary{}
	}
	return d.windowLocked()
}

// Tier returns the currently effective difficulty tier.
func (d *EncounterPacingDirector) Tier() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.tier
}

// Adjust evaluates the window and applies at most one tier change.
func (d *EncounterPacingDirector) Adjust() (TierChange, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.started {
		return TierChange{}, ErrNotStarted
	}
	if d.frozen {
		return TierChange{}, ErrFrozen
	}

	d.pruneLocked(d.now)
	summary := d.windowLocked()
	suggested, trigger := d.evaluateLocked(summary.Score)

	change := TierChange{
		Tier:        d.tier,
		Suggested:   suggested,
		Adjustments: d.adjustments,
	}
	reasons := make([]string, 0, 3)
	if trigger != "" {
		reasons = append(reasons, trigger)
	} else {
		reasons = append(reasons, "score is within the hysteresis band for tier "+strconv.Itoa(d.tier))
	}

	switch {
	case suggested == d.tier:
		// No tier boundary was crossed with enough separation.
	case d.adjustments >= d.cfg.MaxAdjustments:
		reasons = append(reasons, "adjustment limit reached")
	case d.now < d.cooldownUntil:
		reasons = append(reasons, "cooldown active until "+strconv.FormatInt(d.cooldownUntil, 10))
	default:
		d.tier = suggested
		d.adjustments++
		d.cooldownUntil = addNonNegative(d.now, d.cfg.CooldownTicks)
		change.Changed = true
		change.Tier = d.tier
		change.Adjustments = d.adjustments
	}

	change.Reason = strings.Join(reasons, "; ")
	return change, nil
}

// Freeze locks the encounter pacing and stops further reports.
func (d *EncounterPacingDirector) Freeze() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return ErrNotStarted
	}
	d.frozen = true
	return nil
}

// Reset replaces the encounter and clears the window.
func (d *EncounterPacingDirector) Reset(encounterID string, members []string) error {
	id := strings.TrimSpace(encounterID)
	if id == "" {
		return ErrInvalidEncounter
	}
	party, err := validateMembers(members)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.startLocked(id, party)
	return nil
}

// PartyChanged replaces the party and reweights the existing window.
func (d *EncounterPacingDirector) PartyChanged(members []string) error {
	party, err := validateMembers(members)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.started {
		return ErrNotStarted
	}
	d.members = party
	d.memberSet = memberSet(party)
	return nil
}

// Explain returns aggregate metrics and the reasons behind the tier.
func (d *EncounterPacingDirector) Explain() Explanation {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.started {
		return Explanation{}
	}

	summary := d.windowLocked()
	suggested, trigger := d.evaluateLocked(summary.Score)
	reasons := make([]string, 0, 3)
	if trigger != "" {
		reasons = append(reasons, trigger)
	} else {
		reasons = append(reasons, "score is within the hysteresis band for tier "+strconv.Itoa(d.tier))
	}
	if suggested != d.tier {
		if d.adjustments >= d.cfg.MaxAdjustments {
			reasons = append(reasons, "adjustment limit reached")
		}
		if d.now < d.cooldownUntil {
			reasons = append(reasons, "cooldown active until "+strconv.FormatInt(d.cooldownUntil, 10))
		}
	}

	return Explanation{
		Score:       summary.Score,
		Samples:     summary.Samples,
		Tier:        d.tier,
		Suggested:   suggested,
		Adjustments: d.adjustments,
		Reasons:     reasons,
	}
}

// Snapshot serialises the encounter pacing state.
func (d *EncounterPacingDirector) Snapshot() ([]byte, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !d.started {
		return nil, ErrNotStarted
	}

	active := d.activeEventsLocked()
	snap := pacingSnapshot{
		Version:       pacingSnapshotVersion,
		Config:        cloneConfig(d.cfg),
		EncounterID:   d.encounterID,
		Members:       append([]string(nil), d.members...),
		Events:        append([]PacingEvent(nil), active...),
		Now:           d.now,
		Tier:          d.tier,
		CooldownUntil: d.cooldownUntil,
		Adjustments:   d.adjustments,
		Frozen:        d.frozen,
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the pacing state from a snapshot payload.
func (d *EncounterPacingDirector) Restore(data []byte) error {
	var snap pacingSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != pacingSnapshotVersion {
		return ErrBadSnapshot
	}

	cfg, err := validateConfig(snap.Config)
	if err != nil {
		return ErrBadSnapshot
	}
	id := strings.TrimSpace(snap.EncounterID)
	if id == "" {
		return ErrBadSnapshot
	}
	party, err := validateMembers(snap.Members)
	if err != nil {
		return ErrBadSnapshot
	}
	if snap.Now < 0 || snap.CooldownUntil < 0 {
		return ErrBadSnapshot
	}
	if snap.CooldownUntil > snap.Now && snap.CooldownUntil-snap.Now > cfg.CooldownTicks {
		return ErrBadSnapshot
	}
	if snap.Tier < 0 || snap.Tier > len(cfg.TierThresholds) {
		return ErrBadSnapshot
	}
	if snap.Adjustments < 0 || snap.Adjustments > cfg.MaxAdjustments {
		return ErrBadSnapshot
	}
	if len(snap.Events) > cfg.MaxEvents {
		return ErrBadSnapshot
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if !sameConfig(d.cfg, cfg) {
		return ErrBadSnapshot
	}

	events := make([]PacingEvent, len(snap.Events))
	seen := make(map[PacingEvent]struct{}, len(snap.Events))
	cutoff := windowStart(snap.Now, cfg.WindowTicks)
	for i, event := range snap.Events {
		if !validEventKind(event.Kind) || event.PlayerID == "" || event.At < 0 {
			return ErrBadSnapshot
		}
		if event.At < cutoff || event.At > snap.Now {
			return ErrBadSnapshot
		}
		if _, ok := seen[event]; ok {
			return ErrBadSnapshot
		}
		seen[event] = struct{}{}
		events[i] = event
	}

	d.started = true
	d.encounterID = id
	d.members = party
	d.memberSet = memberSet(party)
	d.now = snap.Now
	d.events = events
	d.tier = snap.Tier
	d.cooldownUntil = snap.CooldownUntil
	d.adjustments = snap.Adjustments
	d.frozen = snap.Frozen
	return nil
}

func validateConfig(cfg PacingConfig) (PacingConfig, error) {
	if cfg.WindowTicks <= 0 || len(cfg.TierThresholds) == 0 ||
		cfg.Hysteresis < 0 || cfg.CooldownTicks < 0 ||
		cfg.MaxAdjustments <= 0 || cfg.MaxEvents <= 0 {
		return PacingConfig{}, ErrInvalidConfig
	}
	thresholds := append([]int64(nil), cfg.TierThresholds...)
	for i, threshold := range thresholds {
		if threshold <= 0 {
			return PacingConfig{}, ErrInvalidConfig
		}
		if i > 0 && threshold <= thresholds[i-1] {
			return PacingConfig{}, ErrInvalidConfig
		}
	}
	cfg.TierThresholds = thresholds
	return cfg, nil
}

func validateMembers(members []string) ([]string, error) {
	if len(members) == 0 {
		return nil, ErrNoMembers
	}
	party := make([]string, len(members))
	seen := make(map[string]struct{}, len(members))
	for i, member := range members {
		if strings.TrimSpace(member) == "" {
			return nil, ErrNoMembers
		}
		if _, ok := seen[member]; ok {
			return nil, ErrDuplicateMember
		}
		seen[member] = struct{}{}
		party[i] = member
	}
	return party, nil
}

func memberSet(members []string) map[string]struct{} {
	set := make(map[string]struct{}, len(members))
	for _, member := range members {
		set[member] = struct{}{}
	}
	return set
}

func validEventKind(kind string) bool {
	switch kind {
	case EventDeath, EventDown, EventMechanicFail, EventHealingGap, EventDamage, EventHeal:
		return true
	default:
		return false
	}
}

func cloneConfig(cfg PacingConfig) PacingConfig {
	cfg.TierThresholds = append([]int64(nil), cfg.TierThresholds...)
	return cfg
}

func sameConfig(a, b PacingConfig) bool {
	if a.WindowTicks != b.WindowTicks || a.Hysteresis != b.Hysteresis ||
		a.CooldownTicks != b.CooldownTicks || a.MaxAdjustments != b.MaxAdjustments ||
		a.MaxEvents != b.MaxEvents || len(a.TierThresholds) != len(b.TierThresholds) {
		return false
	}
	for i := range a.TierThresholds {
		if a.TierThresholds[i] != b.TierThresholds[i] {
			return false
		}
	}
	return true
}

func (d *EncounterPacingDirector) startLocked(id string, members []string) {
	d.started = true
	d.frozen = false
	d.encounterID = id
	d.members = members
	d.memberSet = memberSet(members)
	d.now = 0
	d.events = nil
	d.tier = 0
	d.cooldownUntil = 0
	d.adjustments = 0
}

func (d *EncounterPacingDirector) windowStartLocked() int64 {
	return windowStart(d.now, d.cfg.WindowTicks)
}

func windowStart(now, windowTicks int64) int64 {
	return now - windowTicks
}

func (d *EncounterPacingDirector) pruneLocked(now int64) {
	cutoff := windowStart(now, d.cfg.WindowTicks)
	if len(d.events) == 0 {
		return
	}
	kept := d.events[:0]
	for _, event := range d.events {
		if event.At >= cutoff {
			kept = append(kept, event)
		}
	}
	d.events = kept
}

func (d *EncounterPacingDirector) activeEventsLocked() []PacingEvent {
	cutoff := d.windowStartLocked()
	active := make([]PacingEvent, 0, len(d.events))
	for _, event := range d.events {
		if event.At >= cutoff {
			active = append(active, event)
		}
	}
	return active
}

func (d *EncounterPacingDirector) activeCountLocked(cutoff int64) int {
	count := 0
	for _, event := range d.events {
		if event.At >= cutoff {
			count++
		}
	}
	return count
}

func (d *EncounterPacingDirector) isDuplicateLocked(event PacingEvent) bool {
	for _, existing := range d.events {
		if existing == event {
			return true
		}
	}
	return false
}

func (d *EncounterPacingDirector) windowLocked() WindowSummary {
	summary := WindowSummary{
		Members: len(d.members),
		From:    d.windowStartLocked(),
		To:      d.now,
	}
	cutoff := summary.From
	var rawScore int64
	for _, event := range d.events {
		if event.At < cutoff {
			continue
		}
		summary.Samples++
		rawScore += event.Impact
		switch event.Kind {
		case EventDeath:
			summary.Deaths++
		case EventDown:
			summary.Downs++
		case EventMechanicFail:
			summary.MechanicFails++
		case EventHealingGap:
			summary.HealingGap += event.Impact
		}
	}
	if summary.Members > 0 {
		summary.Score = rawScore / int64(summary.Members)
	}
	return summary
}

func (d *EncounterPacingDirector) evaluateLocked(score int64) (int, string) {
	if d.tier < len(d.cfg.TierThresholds) {
		upper := addNonNegative(d.cfg.TierThresholds[d.tier], d.cfg.Hysteresis)
		if score >= upper {
			return d.tier + 1, "score " + strconv.FormatInt(score, 10) +
				" crossed upper threshold " + strconv.FormatInt(d.cfg.TierThresholds[d.tier], 10) +
				" with hysteresis " + strconv.FormatInt(d.cfg.Hysteresis, 10)
		}
	}
	if d.tier > 0 {
		lower := d.cfg.TierThresholds[d.tier-1] - d.cfg.Hysteresis
		if score <= lower {
			return d.tier - 1, "score " + strconv.FormatInt(score, 10) +
				" crossed lower threshold " + strconv.FormatInt(d.cfg.TierThresholds[d.tier-1], 10) +
				" with hysteresis " + strconv.FormatInt(d.cfg.Hysteresis, 10)
		}
	}
	return d.tier, ""
}

func addNonNegative(a, b int64) int64 {
	if b > maxInt64Value-a {
		return maxInt64Value
	}
	return a + b
}
