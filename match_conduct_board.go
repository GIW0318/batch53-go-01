package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid match configuration")
	ErrEmptyMatchID    = errors.New("match id required")
	ErrInvalidRoster   = errors.New("invalid roster")
	ErrDuplicatePlayer = errors.New("duplicate player")
	ErrRosterLimit     = errors.New("roster limit reached")
	ErrAlreadyStarted  = errors.New("match already started")
	ErrWrongState      = errors.New("match state does not allow the operation")
	ErrUnknownTeam     = errors.New("unknown team")
	ErrUnknownPlayer   = errors.New("unknown player")
	ErrInvalidPoints   = errors.New("invalid score points")
	ErrClockBackwards  = errors.New("match clock cannot move backwards")
	ErrClockOverrun    = errors.New("match clock would exceed full time")
	ErrPlayerEjected   = errors.New("player already ejected")
	ErrInvalidCard     = errors.New("invalid card")
	ErrBallInPlay      = errors.New("substitution requires a dead ball")
	ErrSubLimit        = errors.New("substitution limit reached")
	ErrNotInRoster     = errors.New("player is not on the roster")
	ErrTimeoutLimit    = errors.New("timeout limit reached")
	ErrReasonRequired  = errors.New("reason required")
	ErrEventLimit      = errors.New("match event limit reached")
	ErrInvalidSeq      = errors.New("invalid event sequence cursor")
	ErrFrozen          = errors.New("match result is frozen")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Match lifecycle states.
const (
	MatchScheduled    = "scheduled"
	MatchLive         = "live"
	MatchIntermission = "intermission"
	MatchCompleted    = "completed"
	MatchAbandoned    = "abandoned"
)

// Team identifiers used by reports and views.
const (
	TeamHome = "home"
	TeamAway = "away"
)

// Card kinds.
const (
	CardYellow = "yellow"
	CardRed    = "red"
)

// Winner values reported by a finished or abandoned match.
const (
	WinnerHome = "home"
	WinnerAway = "away"
	WinnerDraw = "draw"
)

// Match event kinds written to the replay log.
const (
	EventStart   = "start"
	EventScore   = "score"
	EventFoul    = "foul"
	EventCard    = "card"
	EventSub     = "sub"
	EventTimeout = "timeout"
	EventFinish  = "finish"
	EventAbandon = "abandon"
	EventFreeze  = "freeze"
)

// MatchConfig carries the match clock, roster and discipline limits.
type MatchConfig struct {
	MatchSeconds     int
	MaxRoster        int
	MaxSubs          int
	MaxTimeouts      int
	MaxEvents        int
	FoulsPerEjection int
	AppealWindow     int
}

// FoulReport is one foul committed by a roster player.
type FoulReport struct {
	PlayerID string
	Team     string
	Kind     string
	At       int
}

// CardReport is one disciplinary card.
type CardReport struct {
	PlayerID string
	Team     string
	Card     string
	At       int
}

// MatchEvent is one replayable event in match order.
type MatchEvent struct {
	Seq    int64
	Kind   string
	Team   string
	Player string
	Detail string
	At     int
	Points int
}

// MatchClock is the current match clock projection.
type MatchClock struct {
	Seconds int
	Running bool
}

// Scoreboard is the current score.
type Scoreboard struct {
	Home int
	Away int
}

// FoulState reports the foul accumulation of one player.
type FoulState struct {
	PlayerID       string
	Team           string
	Fouls          int
	Ejected        bool
	SuspensionNext bool
}

// CardState reports the card accumulation of one player.
type CardState struct {
	PlayerID       string
	Team           string
	Yellow         int
	Red            bool
	Ejected        bool
	SuspensionNext bool
}

// MatchResult is the frozen or final result projection.
type MatchResult struct {
	MatchID     string
	Home        int
	Away        int
	Winner      string
	State       string
	AbandonedBy string
	Frozen      bool
}

// MatchView aggregates the visible match state.
type MatchView struct {
	MatchID    string
	State      string
	Clock      MatchClock
	Score      Scoreboard
	HomeRoster []string
	AwayRoster []string
	Subs       map[string]int
	Timeouts   map[string]int
	Frozen     bool
	DeadBall   bool
	EventCount int
}

// MatchConductBoard maintains one match clock, score and conduct log.
type MatchConductBoard struct {
	cfg MatchConfig
}

// NewMatchConductBoard validates the configuration.
func NewMatchConductBoard(cfg MatchConfig) (*MatchConductBoard, error) {
	return nil, errNotImplemented
}

// StartMatch moves a scheduled match into the live state.
func (b *MatchConductBoard) StartMatch(matchID string, home, away []string) error {
	return errNotImplemented
}

// AdvanceClock advances the match clock by the given seconds.
func (b *MatchConductBoard) AdvanceClock(seconds int64) error {
	return errNotImplemented
}

// Clock returns the current match clock.
func (b *MatchConductBoard) Clock() MatchClock {
	return MatchClock{}
}

// ReportScore adds points to one team while the match is live.
func (b *MatchConductBoard) ReportScore(team string, points, at int) (Scoreboard, error) {
	return Scoreboard{}, errNotImplemented
}

// Score returns the current score.
func (b *MatchConductBoard) Score() Scoreboard {
	return Scoreboard{}
}

// ReportFoul records a foul and applies automatic ejection.
func (b *MatchConductBoard) ReportFoul(report FoulReport) (FoulState, error) {
	return FoulState{}, errNotImplemented
}

// Card records a yellow or red card.
func (b *MatchConductBoard) Card(report CardReport) (CardState, error) {
	return CardState{}, errNotImplemented
}

// Substitute swaps one roster player for another during a dead ball.
func (b *MatchConductBoard) Substitute(team, outPlayer, inPlayer string, at int) error {
	return errNotImplemented
}

// SetDeadBall updates the dead ball flag used by substitutions.
func (b *MatchConductBoard) SetDeadBall(dead bool) error {
	return errNotImplemented
}

// SetIntermission toggles the intermission state.
func (b *MatchConductBoard) SetIntermission(on bool) error {
	return errNotImplemented
}

// Timeout records a team timeout.
func (b *MatchConductBoard) Timeout(team string, at int) error {
	return errNotImplemented
}

// Finish completes a live or intermission match and returns the result.
func (b *MatchConductBoard) Finish() (MatchResult, error) {
	return MatchResult{}, errNotImplemented
}

// Abandon ends the match because one team abandons it.
func (b *MatchConductBoard) Abandon(team, reason string, at int) (MatchResult, error) {
	return MatchResult{}, errNotImplemented
}

// FreezeResult locks the final result snapshot.
func (b *MatchConductBoard) FreezeResult() (MatchResult, error) {
	return MatchResult{}, errNotImplemented
}

// Query returns the aggregate match view.
func (b *MatchConductBoard) Query() MatchView {
	return MatchView{}
}

// Events returns every event after the given sequence cursor.
func (b *MatchConductBoard) Events(afterSeq int64) ([]MatchEvent, error) {
	return nil, errNotImplemented
}

// Snapshot serialises the match state and event log.
func (b *MatchConductBoard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the match state from a snapshot payload.
func (b *MatchConductBoard) Restore(data []byte) error {
	return errNotImplemented
}
