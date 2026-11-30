package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig    = errors.New("invalid rescue configuration")
	ErrEmptyID          = errors.New("empty identifier")
	ErrDuplicatePlayer  = errors.New("player already registered")
	ErrUnknownPlayer    = errors.New("unknown player")
	ErrInvalidMaxHP     = errors.New("max hp must be positive")
	ErrInvalidSkill     = errors.New("rescue skill must be positive")
	ErrInvalidState     = errors.New("player state does not allow the operation")
	ErrNotDowned        = errors.New("target is not downed")
	ErrAlreadyRevived   = errors.New("target already revived")
	ErrEliminated       = errors.New("target already eliminated")
	ErrDownLimit        = errors.New("knockdown limit reached")
	ErrRescueFull       = errors.New("rescue helper limit reached")
	ErrNotPrimary       = errors.New("only the primary rescuer may advance")
	ErrInvalidTicks     = errors.New("ticks must be positive")
	ErrNoRescue         = errors.New("no active rescue session")
	ErrRescueIncomplete = errors.New("rescue progress incomplete")
	ErrReasonRequired   = errors.New("reason required")
	ErrPickupClaimed    = errors.New("pickup already claimed")
	ErrPickupExpired    = errors.New("pickup window expired")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// PlayerState is the lifecycle state of one player in the encounter.
type PlayerState string

const (
	StateActive     PlayerState = "active"
	StateDowned     PlayerState = "downed"
	StateEliminated PlayerState = "eliminated"
)

// RescueConfig carries the per-board limits and progress settings.
type RescueConfig struct {
	BleedoutTicks      int64
	PickupTicks        int64
	MaxRescuers        int
	MaxDowns           int
	RequiredProgress   int64
	HelperBonusPerTick int64
}

// RescueSession is one active rescue attempt on a downed target.
type RescueSession struct {
	TargetID    string
	PrimaryID   string
	Helpers     []string
	Progress    int64
	Required    int64
	StartedAt   int64
	LastAdvance int64
}

// RescueProgress reports the progress after one advance call.
type RescueProgress struct {
	TargetID  string
	Progress  int64
	Required  int64
	Completed bool
}

// DownedInfo is the player facing projection used by queries.
type DownedInfo struct {
	PlayerID     string
	State        PlayerState
	HP           int
	Downs        int
	BleedoutLeft int64
	PickupLeft   int64
	InRescue     bool
	PrimaryID    string
	Helpers      int
	Progress     int64
}

// ReviveResult is returned when a rescue completes.
type ReviveResult struct {
	TargetID  string
	PrimaryID string
	Downs     int
}

// PickupResult reports a corpse pickup claim.
type PickupResult struct {
	TargetID string
	Claimed  bool
	At       int64
}

// DownedRescueBoard keeps knockdown records and rescue sessions for one match.
type DownedRescueBoard struct {
	cfg RescueConfig
}

// NewDownedRescueBoard validates the configuration and returns an empty board.
func NewDownedRescueBoard(cfg RescueConfig) (*DownedRescueBoard, error) {
	return nil, errNotImplemented
}

// RegisterPlayer adds a participant with a max health and rescue skill.
func (b *DownedRescueBoard) RegisterPlayer(id string, maxHP int, rescueSkill int64) error {
	return errNotImplemented
}

// KnockDown moves an active player into the downed state.
func (b *DownedRescueBoard) KnockDown(playerID string, at int64) (DownedInfo, error) {
	return DownedInfo{}, errNotImplemented
}

// BeginRescue joins a rescuer to the target, assigning the primary slot first.
func (b *DownedRescueBoard) BeginRescue(targetID, rescuerID string, at int64) (RescueSession, error) {
	return RescueSession{}, errNotImplemented
}

// AdvanceRescue advances progress for the primary rescuer only.
func (b *DownedRescueBoard) AdvanceRescue(targetID, rescuerID string, ticks int64) (RescueProgress, error) {
	return RescueProgress{}, errNotImplemented
}

// InterruptRescue drops an active session and releases the primary slot.
func (b *DownedRescueBoard) InterruptRescue(targetID, reason string) (RescueSession, error) {
	return RescueSession{}, errNotImplemented
}

// Revive completes a rescue and returns the target to active state.
func (b *DownedRescueBoard) Revive(targetID string) (ReviveResult, error) {
	return ReviveResult{}, errNotImplemented
}

// Eliminate removes a downed player and opens the corpse pickup window.
func (b *DownedRescueBoard) Eliminate(targetID string, at int64) (DownedInfo, error) {
	return DownedInfo{}, errNotImplemented
}

// TickBleedout eliminates every downed player whose bleedout has expired.
func (b *DownedRescueBoard) TickBleedout(now int64) ([]string, error) {
	return nil, errNotImplemented
}

// ClaimPickup claims the corpse pickup for an eliminated player.
func (b *DownedRescueBoard) ClaimPickup(targetID string, at int64) (PickupResult, error) {
	return PickupResult{}, errNotImplemented
}

// Query returns the current projection for one player.
func (b *DownedRescueBoard) Query(playerID string) (DownedInfo, error) {
	return DownedInfo{}, errNotImplemented
}

// Snapshot serialises the board state.
func (b *DownedRescueBoard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the board state from a snapshot payload.
func (b *DownedRescueBoard) Restore(data []byte) error {
	return errNotImplemented
}
