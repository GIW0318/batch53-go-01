package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig            = errors.New("invalid wanted configuration")
	ErrEmptyID                  = errors.New("empty identifier")
	ErrDuplicatePlayer          = errors.New("player already registered")
	ErrUnknownPlayer            = errors.New("unknown player")
	ErrTargetDead               = errors.New("target is dead")
	ErrDuplicateWitness         = errors.New("witness already registered")
	ErrUnknownWitness           = errors.New("unknown witness")
	ErrInvalidWitness           = errors.New("invalid witness")
	ErrUnknownJurisdiction      = errors.New("unknown jurisdiction")
	ErrWitnessOutOfJurisdiction = errors.New("witness does not belong to the jurisdiction")
	ErrWitnessTooFar            = errors.New("witness is out of sight range")
	ErrWitnessBlocked           = errors.New("witness view is occluded")
	ErrInvalidCrime             = errors.New("invalid crime report")
	ErrEvidenceLimit            = errors.New("evidence limit reached")
	ErrJurisdictionLimit        = errors.New("jurisdiction limit reached")
	ErrIncidentNotFound         = errors.New("incident not found")
	ErrInvalidMerge             = errors.New("invalid incident merge")
	ErrAlreadyClean             = errors.New("player already clean in jurisdiction")
	ErrBadSnapshot              = errors.New("malformed snapshot payload")
)

// Wanted status values.
const (
	StatusClean     = "clean"
	StatusSuspected = "suspected"
	StatusWanted    = "wanted"
)

// WantedConfig carries the limits and the decay settings.
type WantedConfig struct {
	MaxLevel          int
	LevelStep         int64
	SeverityUnit      int64
	WitnessBonus      int64
	DecayPerTick      int64
	MinDwellTicks     int64
	MaxEvidence       int
	MaxJurisdictions  int
	MaxBounty         int64
	BountyPerSeverity int64
}

// Witness is a registered observer with a view range.
type Witness struct {
	ID           string
	Jurisdiction string
	X            int
	Y            int
	Sight        int
}

// CrimeReport is one witness report of a crime.
type CrimeReport struct {
	CrimeID      string
	PlayerID     string
	Jurisdiction string
	Kind         string
	Severity     int
	X            int
	Y            int
	At           int64
	WitnessID    string
	Occluded     bool
}

// Incident is one merged crime record.
type Incident struct {
	ID           string
	PlayerID     string
	Jurisdiction string
	Severity     int
	Strength     int64
	Bounty       int64
	Witnesses    []string
	CreatedAt    int64
}

// WantedState is the projection for one player inside one jurisdiction.
type WantedState struct {
	PlayerID     string
	Jurisdiction string
	Status       string
	Level        int
	Wanted       int64
	Evidence     int
	Witnesses    int
	Bounty       int64
}

// DecayResult reports one record changed by a decay pass.
type DecayResult struct {
	PlayerID     string
	Jurisdiction string
	Before       int64
	After        int64
	Level        int
}

// BountyPayout is one witness share paid on arrest or surrender.
type BountyPayout struct {
	WitnessID string
	Amount    int64
}

// ArrestResult reports a cleared jurisdiction and its bounty payouts.
type ArrestResult struct {
	PlayerID     string
	Jurisdiction string
	Cleared      bool
	Payouts      []BountyPayout
	TotalBounty  int64
}

// PlayerWanted aggregates every jurisdiction of one player.
type PlayerWanted struct {
	PlayerID      string
	TotalWanted   int64
	MaxLevel      int
	Evidence      int
	TotalBounty   int64
	Jurisdictions []WantedState
}

// WantedLevelTracker keeps witness reports and wanted records.
type WantedLevelTracker struct {
	cfg WantedConfig
}

// NewWantedLevelTracker validates the configuration.
func NewWantedLevelTracker(cfg WantedConfig) (*WantedLevelTracker, error) {
	return nil, errNotImplemented
}

// RegisterPlayer adds a living player with no record.
func (t *WantedLevelTracker) RegisterPlayer(playerID string) error {
	return errNotImplemented
}

// MarkDead marks a player as dead so arrest and surrender are rejected.
func (t *WantedLevelTracker) MarkDead(playerID string) error {
	return errNotImplemented
}

// RegisterWitness adds an observer to a jurisdiction.
func (t *WantedLevelTracker) RegisterWitness(w Witness) error {
	return errNotImplemented
}

// ReportCrime validates the witness view and records or merges the crime.
func (t *WantedLevelTracker) ReportCrime(report CrimeReport) (WantedState, error) {
	return WantedState{}, errNotImplemented
}

// MergeIncident folds one incident into another of the same player.
func (t *WantedLevelTracker) MergeIncident(playerID, jurisdiction, fromID, intoID string) (Incident, error) {
	return Incident{}, errNotImplemented
}

// WantedLevel returns the effective level in one jurisdiction.
func (t *WantedLevelTracker) WantedLevel(playerID, jurisdiction string) (int, error) {
	return 0, errNotImplemented
}

// Decay reduces wanted values after the minimum dwell time.
func (t *WantedLevelTracker) Decay(now int64) ([]DecayResult, error) {
	return nil, errNotImplemented
}

// Arrest clears the jurisdiction record and pays the witnesses.
func (t *WantedLevelTracker) Arrest(playerID, jurisdiction string) (ArrestResult, error) {
	return ArrestResult{}, errNotImplemented
}

// Surrender clears the jurisdiction record and pays the witnesses.
func (t *WantedLevelTracker) Surrender(playerID, jurisdiction string) (ArrestResult, error) {
	return ArrestResult{}, errNotImplemented
}

// Bounty returns the total bounty owed for one player.
func (t *WantedLevelTracker) Bounty(playerID string) int64 {
	return 0
}

// Query aggregates all jurisdiction records of one player.
func (t *WantedLevelTracker) Query(playerID string) (PlayerWanted, error) {
	return PlayerWanted{}, errNotImplemented
}

// CrossJurisdiction converts part of a record into the destination jurisdiction.
func (t *WantedLevelTracker) CrossJurisdiction(playerID, from, to string, at int64) (WantedState, error) {
	return WantedState{}, errNotImplemented
}

// Snapshot serialises every player, witness and incident.
func (t *WantedLevelTracker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the tracker state from a snapshot payload.
func (t *WantedLevelTracker) Restore(data []byte) error {
	return errNotImplemented
}
