package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

var (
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
	mu sync.Mutex

	cfg       MatchConfig
	state     string
	matchID   string
	clockSecs int
	running   bool
	deadBall  bool

	homeRoster []string
	awayRoster []string
	score      Scoreboard
	fouls      map[string]FoulState
	cards      map[string]CardState
	subs       map[string]int
	timeouts   map[string]int
	events     []MatchEvent
	result     *MatchResult
}

const snapshotVersion = 1

type matchSnapshot struct {
	Version    int                  `json:"version"`
	Config     MatchConfig          `json:"config"`
	State      string               `json:"state"`
	MatchID    string               `json:"match_id"`
	ClockSecs  int                  `json:"clock_seconds"`
	Running    bool                 `json:"running"`
	DeadBall   bool                 `json:"dead_ball"`
	HomeRoster []string             `json:"home_roster"`
	AwayRoster []string             `json:"away_roster"`
	Score      Scoreboard           `json:"score"`
	Fouls      map[string]FoulState `json:"fouls"`
	Cards      map[string]CardState `json:"cards"`
	Subs       map[string]int       `json:"subs"`
	Timeouts   map[string]int       `json:"timeouts"`
	Events     []MatchEvent         `json:"events"`
	Result     *MatchResult         `json:"result,omitempty"`
}

// NewMatchConductBoard validates the configuration.
func NewMatchConductBoard(cfg MatchConfig) (*MatchConductBoard, error) {
	if !validConfig(cfg) {
		return nil, ErrInvalidConfig
	}
	return &MatchConductBoard{
		cfg:        cfg,
		state:      MatchScheduled,
		fouls:      make(map[string]FoulState),
		cards:      make(map[string]CardState),
		subs:       map[string]int{TeamHome: 0, TeamAway: 0},
		timeouts:   map[string]int{TeamHome: 0, TeamAway: 0},
		homeRoster: []string{},
		awayRoster: []string{},
		events:     []MatchEvent{},
	}, nil
}

// StartMatch moves a scheduled match into the live state.
func (b *MatchConductBoard) StartMatch(matchID string, home, away []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchScheduled {
		return ErrAlreadyStarted
	}
	if strings.TrimSpace(matchID) == "" {
		return ErrEmptyMatchID
	}
	if !validRoster(home) || !validRoster(away) {
		return ErrInvalidRoster
	}
	if hasDuplicatePlayers(home, away) {
		return ErrDuplicatePlayer
	}
	if len(home) > b.cfg.MaxRoster || len(away) > b.cfg.MaxRoster {
		return ErrRosterLimit
	}

	if err := b.appendEventLocked(EventStart, "", "", matchID, 0, 0); err != nil {
		return err
	}
	b.state = MatchLive
	b.matchID = matchID
	b.clockSecs = 0
	b.running = true
	b.deadBall = false
	b.homeRoster = append([]string(nil), home...)
	b.awayRoster = append([]string(nil), away...)
	b.score = Scoreboard{}
	b.fouls = make(map[string]FoulState)
	b.cards = make(map[string]CardState)
	b.subs = map[string]int{TeamHome: 0, TeamAway: 0}
	b.timeouts = map[string]int{TeamHome: 0, TeamAway: 0}
	b.result = nil
	return nil
}

// AdvanceClock advances the match clock by the given seconds.
func (b *MatchConductBoard) AdvanceClock(seconds int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchLive {
		return ErrWrongState
	}
	if seconds < 0 {
		return ErrClockBackwards
	}
	remaining := int64(b.cfg.MatchSeconds - b.clockSecs)
	if seconds > remaining {
		return ErrClockOverrun
	}
	b.clockSecs += int(seconds)
	return nil
}

// Clock returns the current match clock.
func (b *MatchConductBoard) Clock() MatchClock {
	b.mu.Lock()
	defer b.mu.Unlock()
	return MatchClock{Seconds: b.clockSecs, Running: b.running}
}

// ReportScore adds points to one team while the match is live.
func (b *MatchConductBoard) ReportScore(team string, points, at int) (Scoreboard, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchLive {
		return Scoreboard{}, ErrWrongState
	}
	if !validTeam(team) {
		return Scoreboard{}, ErrUnknownTeam
	}
	if points < 1 || points > 3 {
		return Scoreboard{}, ErrInvalidPoints
	}
	if err := b.validateEventTimeLocked(at); err != nil {
		return Scoreboard{}, err
	}
	if err := b.appendEventLocked(EventScore, team, "", "", at, points); err != nil {
		return Scoreboard{}, err
	}
	if team == TeamHome {
		b.score.Home += points
	} else {
		b.score.Away += points
	}
	return b.score, nil
}

// Score returns the current score.
func (b *MatchConductBoard) Score() Scoreboard {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.score
}

// ReportFoul records a foul and applies automatic ejection.
func (b *MatchConductBoard) ReportFoul(report FoulReport) (FoulState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchLive && b.state != MatchCompleted {
		return FoulState{}, ErrWrongState
	}
	if !validTeam(report.Team) {
		return FoulState{}, ErrUnknownTeam
	}
	if !b.playerOnTeamLocked(report.PlayerID, report.Team) {
		return FoulState{}, ErrUnknownPlayer
	}
	if b.playerEjectedLocked(report.PlayerID) {
		return FoulState{}, ErrPlayerEjected
	}
	if err := b.validateEventTimeLocked(report.At); err != nil {
		return FoulState{}, err
	}
	if err := b.appendEventLocked(EventFoul, report.Team, report.PlayerID, report.Kind, report.At, 0); err != nil {
		return FoulState{}, err
	}

	state := b.fouls[report.PlayerID]
	state.PlayerID = report.PlayerID
	state.Team = report.Team
	state.Fouls++
	if state.Fouls >= b.cfg.FoulsPerEjection {
		state.Ejected = true
		state.SuspensionNext = true
	}
	b.fouls[report.PlayerID] = state
	if state.Ejected {
		b.markEjectedLocked(report.PlayerID)
	}
	return state, nil
}

// Card records a yellow or red card.
func (b *MatchConductBoard) Card(report CardReport) (CardState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchLive && b.state != MatchCompleted {
		return CardState{}, ErrWrongState
	}
	if !validTeam(report.Team) {
		return CardState{}, ErrUnknownTeam
	}
	if report.Card != CardYellow && report.Card != CardRed {
		return CardState{}, ErrInvalidCard
	}
	if !b.playerOnTeamLocked(report.PlayerID, report.Team) {
		return CardState{}, ErrUnknownPlayer
	}
	if b.playerEjectedLocked(report.PlayerID) {
		return CardState{}, ErrPlayerEjected
	}
	if err := b.validateEventTimeLocked(report.At); err != nil {
		return CardState{}, err
	}
	if err := b.appendEventLocked(EventCard, report.Team, report.PlayerID, report.Card, report.At, 0); err != nil {
		return CardState{}, err
	}

	state := b.cards[report.PlayerID]
	state.PlayerID = report.PlayerID
	state.Team = report.Team
	if report.Card == CardYellow {
		state.Yellow++
		if state.Yellow >= 2 {
			state.Ejected = true
			state.SuspensionNext = true
		}
	} else {
		state.Red = true
		state.Ejected = true
		state.SuspensionNext = true
	}
	b.cards[report.PlayerID] = state
	if state.Ejected {
		b.markEjectedLocked(report.PlayerID)
	}
	return state, nil
}

// Substitute swaps one roster player for another during a dead ball.
func (b *MatchConductBoard) Substitute(team, outPlayer, inPlayer string, at int) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchLive && b.state != MatchIntermission {
		return ErrWrongState
	}
	if !validTeam(team) {
		return ErrUnknownTeam
	}
	if b.state == MatchLive && !b.deadBall {
		return ErrBallInPlay
	}
	if strings.TrimSpace(outPlayer) == "" || strings.TrimSpace(inPlayer) == "" {
		return ErrInvalidRoster
	}
	if err := b.validateEventTimeLocked(at); err != nil {
		return err
	}

	roster := b.rosterForTeamLocked(team)
	index := -1
	for i, player := range roster {
		if player == outPlayer {
			index = i
			break
		}
	}
	if index < 0 {
		return ErrNotInRoster
	}
	if rosterContains(roster, inPlayer) {
		return ErrDuplicatePlayer
	}
	if b.subs[team] >= b.cfg.MaxSubs {
		return ErrSubLimit
	}
	if err := b.appendEventLocked(EventSub, team, inPlayer, outPlayer+"->"+inPlayer, at, 0); err != nil {
		return err
	}

	roster[index] = inPlayer
	if team == TeamHome {
		b.homeRoster = roster
	} else {
		b.awayRoster = roster
	}
	b.subs[team]++
	return nil
}

// SetDeadBall updates the dead ball flag used by substitutions.
func (b *MatchConductBoard) SetDeadBall(dead bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state != MatchLive && b.state != MatchIntermission {
		return ErrWrongState
	}
	b.deadBall = dead
	return nil
}

// SetIntermission toggles the intermission state.
func (b *MatchConductBoard) SetIntermission(on bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if on {
		if b.state == MatchIntermission {
			return nil
		}
		if b.state != MatchLive {
			return ErrWrongState
		}
		b.state = MatchIntermission
		b.running = false
		return nil
	}
	if b.state == MatchLive {
		return nil
	}
	if b.state != MatchIntermission {
		return ErrWrongState
	}
	b.state = MatchLive
	b.running = true
	return nil
}

// Timeout records a team timeout.
func (b *MatchConductBoard) Timeout(team string, at int) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchLive {
		return ErrWrongState
	}
	if !validTeam(team) {
		return ErrUnknownTeam
	}
	if err := b.validateEventTimeLocked(at); err != nil {
		return err
	}
	if b.timeouts[team] >= b.cfg.MaxTimeouts {
		return ErrTimeoutLimit
	}
	if err := b.appendEventLocked(EventTimeout, team, "", "", at, 0); err != nil {
		return err
	}
	b.timeouts[team]++
	return nil
}

// Finish completes a live or intermission match and returns the result.
func (b *MatchConductBoard) Finish() (MatchResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == MatchCompleted && b.result != nil {
		return cloneResult(*b.result), nil
	}
	if b.state != MatchLive && b.state != MatchIntermission {
		return MatchResult{}, ErrWrongState
	}
	if err := b.appendEventLocked(EventFinish, "", "", "", b.clockSecs, 0); err != nil {
		return MatchResult{}, err
	}

	result := MatchResult{
		MatchID: b.matchID,
		Home:    b.score.Home,
		Away:    b.score.Away,
		Winner:  winnerForScore(b.score),
		State:   MatchCompleted,
	}
	b.state = MatchCompleted
	b.running = false
	b.result = &result
	return cloneResult(result), nil
}

// Abandon ends the match because one team abandons it.
func (b *MatchConductBoard) Abandon(team, reason string, at int) (MatchResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != MatchScheduled && b.state != MatchLive && b.state != MatchIntermission {
		return MatchResult{}, ErrWrongState
	}
	if !validTeam(team) {
		return MatchResult{}, ErrUnknownTeam
	}
	if strings.TrimSpace(reason) == "" {
		return MatchResult{}, ErrReasonRequired
	}
	if err := b.validateEventTimeLocked(at); err != nil {
		return MatchResult{}, err
	}
	if err := b.appendEventLocked(EventAbandon, team, "", reason, at, 0); err != nil {
		return MatchResult{}, err
	}

	winner := WinnerAway
	if team == TeamAway {
		winner = WinnerHome
	}
	result := MatchResult{
		MatchID:     b.matchID,
		Home:        b.score.Home,
		Away:        b.score.Away,
		Winner:      winner,
		State:       MatchAbandoned,
		AbandonedBy: team,
	}
	b.state = MatchAbandoned
	b.running = false
	b.result = &result
	return cloneResult(result), nil
}

// FreezeResult locks the final result snapshot.
func (b *MatchConductBoard) FreezeResult() (MatchResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.result == nil {
		return MatchResult{}, ErrWrongState
	}
	if b.result.Frozen {
		return cloneResult(*b.result), nil
	}
	if err := b.appendEventLocked(EventFreeze, "", "", "", b.clockSecs, 0); err != nil {
		return MatchResult{}, err
	}
	b.result.Frozen = true
	return cloneResult(*b.result), nil
}

// Query returns the aggregate match view.
func (b *MatchConductBoard) Query() MatchView {
	b.mu.Lock()
	defer b.mu.Unlock()

	frozen := b.result != nil && b.result.Frozen
	return MatchView{
		MatchID:    b.matchID,
		State:      b.state,
		Clock:      MatchClock{Seconds: b.clockSecs, Running: b.running},
		Score:      b.score,
		HomeRoster: append([]string(nil), b.homeRoster...),
		AwayRoster: append([]string(nil), b.awayRoster...),
		Subs:       cloneCounts(b.subs),
		Timeouts:   cloneCounts(b.timeouts),
		Frozen:     frozen,
		DeadBall:   b.deadBall,
		EventCount: len(b.events),
	}
}

// Events returns every event after the given sequence cursor.
func (b *MatchConductBoard) Events(afterSeq int64) ([]MatchEvent, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if afterSeq < 0 {
		return nil, ErrInvalidSeq
	}
	events := make([]MatchEvent, 0)
	for _, event := range b.events {
		if event.Seq > afterSeq {
			events = append(events, event)
		}
	}
	return events, nil
}

// Snapshot serialises the match state and event log.
func (b *MatchConductBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	data, err := json.Marshal(matchSnapshot{
		Version:    snapshotVersion,
		Config:     b.cfg,
		State:      b.state,
		MatchID:    b.matchID,
		ClockSecs:  b.clockSecs,
		Running:    b.running,
		DeadBall:   b.deadBall,
		HomeRoster: append([]string(nil), b.homeRoster...),
		AwayRoster: append([]string(nil), b.awayRoster...),
		Score:      b.score,
		Fouls:      cloneFouls(b.fouls),
		Cards:      cloneCards(b.cards),
		Subs:       cloneCounts(b.subs),
		Timeouts:   cloneCounts(b.timeouts),
		Events:     append([]MatchEvent(nil), b.events...),
		Result:     cloneResultPtr(b.result),
	})
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the match state from a snapshot payload.
func (b *MatchConductBoard) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil || !validSnapshot(snapshot) {
		return ErrBadSnapshot
	}

	restored := &MatchConductBoard{
		cfg:        snapshot.Config,
		state:      snapshot.State,
		matchID:    snapshot.MatchID,
		clockSecs:  snapshot.ClockSecs,
		running:    snapshot.Running,
		deadBall:   snapshot.DeadBall,
		homeRoster: append([]string(nil), snapshot.HomeRoster...),
		awayRoster: append([]string(nil), snapshot.AwayRoster...),
		score:      snapshot.Score,
		fouls:      cloneFouls(snapshot.Fouls),
		cards:      cloneCards(snapshot.Cards),
		subs:       cloneCounts(snapshot.Subs),
		timeouts:   cloneCounts(snapshot.Timeouts),
		events:     append([]MatchEvent(nil), snapshot.Events...),
		result:     cloneResultPtr(snapshot.Result),
	}
	b.mu.Lock()
	b.cfg = restored.cfg
	b.state = restored.state
	b.matchID = restored.matchID
	b.clockSecs = restored.clockSecs
	b.running = restored.running
	b.deadBall = restored.deadBall
	b.homeRoster = restored.homeRoster
	b.awayRoster = restored.awayRoster
	b.score = restored.score
	b.fouls = restored.fouls
	b.cards = restored.cards
	b.subs = restored.subs
	b.timeouts = restored.timeouts
	b.events = restored.events
	b.result = restored.result
	b.mu.Unlock()
	return nil
}

func validConfig(cfg MatchConfig) bool {
	return cfg.MatchSeconds > 0 &&
		cfg.MaxRoster > 0 &&
		cfg.MaxSubs > 0 &&
		cfg.MaxTimeouts > 0 &&
		cfg.MaxEvents > 0 &&
		cfg.FoulsPerEjection > 0
}

func validTeam(team string) bool {
	return team == TeamHome || team == TeamAway
}

func validState(state string) bool {
	switch state {
	case MatchScheduled, MatchLive, MatchIntermission, MatchCompleted, MatchAbandoned:
		return true
	default:
		return false
	}
}

func validRoster(roster []string) bool {
	if len(roster) == 0 {
		return false
	}
	for _, player := range roster {
		if strings.TrimSpace(player) == "" {
			return false
		}
	}
	return true
}

func hasDuplicatePlayers(home, away []string) bool {
	seen := make(map[string]struct{}, len(home)+len(away))
	for _, player := range append(append([]string(nil), home...), away...) {
		if _, exists := seen[player]; exists {
			return true
		}
		seen[player] = struct{}{}
	}
	return false
}

func rosterContains(roster []string, player string) bool {
	for _, candidate := range roster {
		if candidate == player {
			return true
		}
	}
	return false
}

func (b *MatchConductBoard) rosterForTeamLocked(team string) []string {
	if team == TeamHome {
		return append([]string(nil), b.homeRoster...)
	}
	return append([]string(nil), b.awayRoster...)
}

func (b *MatchConductBoard) playerOnTeamLocked(player, team string) bool {
	if team == TeamHome {
		return rosterContains(b.homeRoster, player)
	}
	return rosterContains(b.awayRoster, player)
}

func (b *MatchConductBoard) playerEjectedLocked(player string) bool {
	if state, ok := b.fouls[player]; ok && state.Ejected {
		return true
	}
	if state, ok := b.cards[player]; ok && state.Ejected {
		return true
	}
	return false
}

func (b *MatchConductBoard) markEjectedLocked(player string) {
	if state, ok := b.fouls[player]; ok {
		state.Ejected = true
		state.SuspensionNext = true
		b.fouls[player] = state
	}
	if state, ok := b.cards[player]; ok {
		state.Ejected = true
		state.SuspensionNext = true
		b.cards[player] = state
	}
}

func (b *MatchConductBoard) validateEventTimeLocked(at int) error {
	if at < 0 || at > b.clockSecs {
		return ErrClockBackwards
	}
	if len(b.events) > 0 && at < b.events[len(b.events)-1].At {
		return ErrClockBackwards
	}
	return nil
}

func (b *MatchConductBoard) appendEventLocked(kind, team, player, detail string, at, points int) error {
	if len(b.events) >= b.cfg.MaxEvents {
		return ErrEventLimit
	}
	b.events = append(b.events, MatchEvent{
		Seq:    int64(len(b.events) + 1),
		Kind:   kind,
		Team:   team,
		Player: player,
		Detail: detail,
		At:     at,
		Points: points,
	})
	return nil
}

func winnerForScore(score Scoreboard) string {
	switch {
	case score.Home > score.Away:
		return WinnerHome
	case score.Away > score.Home:
		return WinnerAway
	default:
		return WinnerDraw
	}
}

func cloneResult(result MatchResult) MatchResult {
	return result
}

func cloneResultPtr(result *MatchResult) *MatchResult {
	if result == nil {
		return nil
	}
	cloned := cloneResult(*result)
	return &cloned
}

func cloneCounts(counts map[string]int) map[string]int {
	cloned := map[string]int{TeamHome: 0, TeamAway: 0}
	for team, count := range counts {
		cloned[team] = count
	}
	return cloned
}

func cloneFouls(states map[string]FoulState) map[string]FoulState {
	cloned := make(map[string]FoulState, len(states))
	for player, state := range states {
		cloned[player] = state
	}
	return cloned
}

func cloneCards(states map[string]CardState) map[string]CardState {
	cloned := make(map[string]CardState, len(states))
	for player, state := range states {
		cloned[player] = state
	}
	return cloned
}

func decodeSnapshot(data []byte) (*matchSnapshot, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, ErrBadSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snapshot matchSnapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, ErrBadSnapshot
	}
	return &snapshot, nil
}

func validSnapshot(snapshot *matchSnapshot) bool {
	if snapshot == nil || snapshot.Version != snapshotVersion || !validConfig(snapshot.Config) || !validState(snapshot.State) {
		return false
	}
	if snapshot.ClockSecs < 0 || snapshot.ClockSecs > snapshot.Config.MatchSeconds {
		return false
	}
	if snapshot.Running != (snapshot.State == MatchLive) {
		return false
	}
	if snapshot.Score.Home < 0 || snapshot.Score.Away < 0 {
		return false
	}
	if len(snapshot.Events) > snapshot.Config.MaxEvents {
		return false
	}

	started := false
	if len(snapshot.Events) > 0 {
		first := snapshot.Events[0]
		if first.Seq != 1 {
			return false
		}
		switch first.Kind {
		case EventStart:
			started = true
		case EventAbandon:
			if snapshot.State != MatchAbandoned {
				return false
			}
		default:
			return false
		}
	}
	if snapshot.State == MatchScheduled && (len(snapshot.Events) != 0 || snapshot.Result != nil) {
		return false
	}
	if snapshot.State == MatchScheduled {
		if snapshot.MatchID != "" || snapshot.ClockSecs != 0 || snapshot.DeadBall ||
			snapshot.Score != (Scoreboard{}) || len(snapshot.HomeRoster) != 0 || len(snapshot.AwayRoster) != 0 ||
			len(snapshot.Fouls) != 0 || len(snapshot.Cards) != 0 ||
			snapshot.Subs[TeamHome] != 0 || snapshot.Subs[TeamAway] != 0 ||
			snapshot.Timeouts[TeamHome] != 0 || snapshot.Timeouts[TeamAway] != 0 {
			return false
		}
	}
	if snapshot.State != MatchScheduled && snapshot.State != MatchAbandoned && !started {
		return false
	}
	if started {
		if strings.TrimSpace(snapshot.MatchID) == "" || !validRoster(snapshot.HomeRoster) || !validRoster(snapshot.AwayRoster) {
			return false
		}
		if len(snapshot.HomeRoster) > snapshot.Config.MaxRoster || len(snapshot.AwayRoster) > snapshot.Config.MaxRoster {
			return false
		}
		if hasDuplicatePlayers(snapshot.HomeRoster, snapshot.AwayRoster) {
			return false
		}
	} else if snapshot.State == MatchAbandoned {
		if len(snapshot.HomeRoster) != 0 || len(snapshot.AwayRoster) != 0 || snapshot.Score != (Scoreboard{}) {
			return false
		}
	}

	var homeScore, awayScore int
	freezeEvents := 0
	finishEvents := 0
	abandonEvents := 0
	foulCounts := make(map[string]int)
	yellowCounts := make(map[string]int)
	redCards := make(map[string]bool)
	subCounts := map[string]int{TeamHome: 0, TeamAway: 0}
	timeoutCounts := map[string]int{TeamHome: 0, TeamAway: 0}
	previousAt := 0
	for i, event := range snapshot.Events {
		if event.Seq != int64(i+1) || event.At < 0 || event.At > snapshot.ClockSecs {
			return false
		}
		if i > 0 && event.At < previousAt {
			return false
		}
		previousAt = event.At
		if !started && event.Kind != EventAbandon && event.Kind != EventFreeze {
			return false
		}
		switch event.Kind {
		case EventStart:
			if i != 0 || event.At != 0 {
				return false
			}
		case EventScore:
			if !validTeam(event.Team) || event.Points < 1 || event.Points > 3 {
				return false
			}
			if event.Team == TeamHome {
				homeScore += event.Points
			} else {
				awayScore += event.Points
			}
		case EventFoul:
			if !validTeam(event.Team) || event.Player == "" {
				return false
			}
			foulCounts[event.Player]++
		case EventCard:
			if !validTeam(event.Team) || event.Player == "" || (event.Detail != CardYellow && event.Detail != CardRed) {
				return false
			}
			if event.Detail == CardYellow {
				yellowCounts[event.Player]++
			} else {
				redCards[event.Player] = true
			}
		case EventSub:
			if !validTeam(event.Team) || event.Player == "" {
				return false
			}
			subCounts[event.Team]++
		case EventTimeout:
			if !validTeam(event.Team) {
				return false
			}
			timeoutCounts[event.Team]++
		case EventFinish:
			finishEvents++
		case EventAbandon:
			abandonEvents++
			if !validTeam(event.Team) {
				return false
			}
		case EventFreeze:
			freezeEvents++
		default:
			return false
		}
	}
	if homeScore != snapshot.Score.Home || awayScore != snapshot.Score.Away {
		return false
	}

	for player, state := range snapshot.Fouls {
		if player == "" || state.PlayerID != player || !validTeam(state.Team) || state.Fouls < 0 {
			return false
		}
		if state.Fouls != foulCounts[player] || (state.Ejected && !state.SuspensionNext) {
			return false
		}
	}
	if len(snapshot.Fouls) != len(foulCounts) {
		return false
	}
	for player, state := range snapshot.Cards {
		if player == "" || state.PlayerID != player || !validTeam(state.Team) || state.Yellow < 0 {
			return false
		}
		if state.Yellow != yellowCounts[player] || state.Red != redCards[player] || (!state.Red && state.Yellow == 0) {
			return false
		}
		if state.Ejected && !state.SuspensionNext {
			return false
		}
	}
	if len(snapshot.Cards) != len(yellowCounts)+len(redCards)-countOverlap(yellowCounts, redCards) {
		return false
	}
	for team, count := range snapshot.Subs {
		if !validTeam(team) || count < 0 || count > snapshot.Config.MaxSubs || count != subCounts[team] {
			return false
		}
	}
	for team, count := range snapshot.Timeouts {
		if !validTeam(team) || count < 0 || count > snapshot.Config.MaxTimeouts || count != timeoutCounts[team] {
			return false
		}
	}
	if snapshot.Subs[TeamHome] != subCounts[TeamHome] || snapshot.Subs[TeamAway] != subCounts[TeamAway] ||
		snapshot.Timeouts[TeamHome] != timeoutCounts[TeamHome] || snapshot.Timeouts[TeamAway] != timeoutCounts[TeamAway] {
		return false
	}

	switch snapshot.State {
	case MatchCompleted:
		if snapshot.Result == nil || snapshot.Result.State != MatchCompleted || finishEvents != 1 || abandonEvents != 0 {
			return false
		}
	case MatchAbandoned:
		if snapshot.Result == nil || snapshot.Result.State != MatchAbandoned || abandonEvents != 1 || finishEvents != 0 {
			return false
		}
	default:
		if snapshot.Result != nil || finishEvents != 0 || abandonEvents != 0 {
			return false
		}
	}
	if snapshot.Result != nil {
		if snapshot.Result.MatchID != snapshot.MatchID ||
			snapshot.Result.Home != snapshot.Score.Home ||
			snapshot.Result.Away != snapshot.Score.Away ||
			!validTeam(snapshot.Result.AbandonedBy) && snapshot.Result.AbandonedBy != "" {
			return false
		}
		if snapshot.State == MatchCompleted {
			if snapshot.Result.Winner != winnerForScore(snapshot.Score) || snapshot.Result.AbandonedBy != "" {
				return false
			}
		}
		if snapshot.State == MatchAbandoned {
			expected := WinnerAway
			if snapshot.Result.AbandonedBy == TeamAway {
				expected = WinnerHome
			}
			if !validTeam(snapshot.Result.AbandonedBy) || snapshot.Result.Winner != expected {
				return false
			}
		}
		if snapshot.Result.Frozen != (freezeEvents == 1) {
			return false
		}
	} else if freezeEvents != 0 {
		return false
	}

	return true
}

func countOverlap(yellow map[string]int, red map[string]bool) int {
	overlap := 0
	for player := range yellow {
		if red[player] {
			overlap++
		}
	}
	return overlap
}
