package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// EncounterPacingDirector maintains pacing for one encounter at a time.
type EncounterPacingDirector struct {
	cfg PacingConfig
}

// NewEncounterPacingDirector validates the configuration.
func NewEncounterPacingDirector(cfg PacingConfig) (*EncounterPacingDirector, error) {
	return nil, errNotImplemented
}

// BeginEncounter starts a fresh encounter with the given party.
func (d *EncounterPacingDirector) BeginEncounter(encounterID string, members []string) error {
	return errNotImplemented
}

// ReportEvent adds one performance sample to the sliding window.
func (d *EncounterPacingDirector) ReportEvent(event PacingEvent) error {
	return errNotImplemented
}

// SetNow advances the pacing clock used for window pruning and cooldowns.
func (d *EncounterPacingDirector) SetNow(now int64) error {
	return errNotImplemented
}

// Window returns the aggregated sliding window.
func (d *EncounterPacingDirector) Window() WindowSummary {
	return WindowSummary{}
}

// Tier returns the currently effective difficulty tier.
func (d *EncounterPacingDirector) Tier() int {
	return 0
}

// Adjust evaluates the window and applies at most one tier change.
func (d *EncounterPacingDirector) Adjust() (TierChange, error) {
	return TierChange{}, errNotImplemented
}

// Freeze locks the encounter pacing and stops further reports.
func (d *EncounterPacingDirector) Freeze() error {
	return errNotImplemented
}

// Reset replaces the encounter and clears the window.
func (d *EncounterPacingDirector) Reset(encounterID string, members []string) error {
	return errNotImplemented
}

// PartyChanged replaces the party and reweights the existing window.
func (d *EncounterPacingDirector) PartyChanged(members []string) error {
	return errNotImplemented
}

// Explain returns aggregate metrics and the reasons behind the tier.
func (d *EncounterPacingDirector) Explain() Explanation {
	return Explanation{}
}

// Snapshot serialises the encounter pacing state.
func (d *EncounterPacingDirector) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the pacing state from a snapshot payload.
func (d *EncounterPacingDirector) Restore(data []byte) error {
	return errNotImplemented
}
