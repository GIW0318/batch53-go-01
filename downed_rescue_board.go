package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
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

type playerRecord struct {
	ID                string
	State             PlayerState
	MaxHP             int
	HP                int
	RescueSkill       int64
	Downs             int
	BleedoutAt        int64
	PickupExpiresAt   int64
	PickupClaimed     bool
	PickupClaimedAt   int64
	PreviouslyRevived bool
}

type rescueRecord struct {
	TargetID    string
	PrimaryID   string
	Helpers     []string
	Progress    int64
	Required    int64
	StartedAt   int64
	LastAdvance int64
}

// DownedRescueBoard keeps knockdown records and rescue sessions for one match.
type DownedRescueBoard struct {
	mu      sync.RWMutex
	cfg     RescueConfig
	players map[string]*playerRecord
	rescues map[string]*rescueRecord
	now     int64
}

const snapshotVersion = 1

type snapshotPlayer struct {
	ID                string      `json:"id"`
	State             PlayerState `json:"state"`
	MaxHP             int         `json:"max_hp"`
	HP                int         `json:"hp"`
	RescueSkill       int64       `json:"rescue_skill"`
	Downs             int         `json:"downs"`
	BleedoutAt        int64       `json:"bleedout_at"`
	PickupExpiresAt   int64       `json:"pickup_expires_at"`
	PickupClaimed     bool        `json:"pickup_claimed"`
	PickupClaimedAt   int64       `json:"pickup_claimed_at"`
	PreviouslyRevived bool        `json:"previously_revived"`
}

type snapshotRescue struct {
	TargetID    string   `json:"target_id"`
	PrimaryID   string   `json:"primary_id"`
	Helpers     []string `json:"helpers"`
	Progress    int64    `json:"progress"`
	Required    int64    `json:"required"`
	StartedAt   int64    `json:"started_at"`
	LastAdvance int64    `json:"last_advance"`
}

type boardSnapshot struct {
	Version int              `json:"version"`
	Config  RescueConfig     `json:"config"`
	Now     int64            `json:"now"`
	Players []snapshotPlayer `json:"players"`
	Rescues []snapshotRescue `json:"rescues"`
}

// NewDownedRescueBoard validates the configuration and returns an empty board.
func NewDownedRescueBoard(cfg RescueConfig) (*DownedRescueBoard, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return &DownedRescueBoard{
		cfg:     cfg,
		players: make(map[string]*playerRecord),
		rescues: make(map[string]*rescueRecord),
	}, nil
}

// RegisterPlayer adds a participant with a max health and rescue skill.
func (b *DownedRescueBoard) RegisterPlayer(id string, maxHP int, rescueSkill int64) error {
	if isBlank(id) {
		return ErrEmptyID
	}
	if maxHP <= 0 {
		return ErrInvalidMaxHP
	}
	if rescueSkill <= 0 {
		return ErrInvalidSkill
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.players[id]; exists {
		return ErrDuplicatePlayer
	}
	b.players[id] = &playerRecord{
		ID:          id,
		State:       StateActive,
		MaxHP:       maxHP,
		HP:          maxHP,
		RescueSkill: rescueSkill,
	}
	return nil
}

// KnockDown moves an active player into the downed state.
func (b *DownedRescueBoard) KnockDown(playerID string, at int64) (DownedInfo, error) {
	if isBlank(playerID) {
		return DownedInfo{}, ErrEmptyID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	p, ok := b.players[playerID]
	if !ok {
		return DownedInfo{}, ErrUnknownPlayer
	}
	switch p.State {
	case StateEliminated:
		return DownedInfo{}, ErrEliminated
	case StateDowned:
		return DownedInfo{}, ErrInvalidState
	case StateActive:
	default:
		return DownedInfo{}, ErrInvalidState
	}
	if p.Downs >= b.cfg.MaxDowns {
		return DownedInfo{}, ErrDownLimit
	}

	p.State = StateDowned
	p.HP = 0
	p.Downs++
	p.BleedoutAt = satAdd(at, b.cfg.BleedoutTicks)
	p.PickupExpiresAt = 0
	p.PickupClaimed = false
	p.PickupClaimedAt = 0
	p.PreviouslyRevived = false
	delete(b.rescues, playerID)
	b.observe(at)

	return b.infoLocked(p), nil
}

// BeginRescue joins a rescuer to the target, assigning the primary slot first.
func (b *DownedRescueBoard) BeginRescue(targetID, rescuerID string, at int64) (RescueSession, error) {
	if isBlank(targetID) || isBlank(rescuerID) {
		return RescueSession{}, ErrEmptyID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	target, ok := b.players[targetID]
	if !ok {
		return RescueSession{}, ErrUnknownPlayer
	}
	rescuer, ok := b.players[rescuerID]
	if !ok {
		return RescueSession{}, ErrUnknownPlayer
	}
	if target.State != StateDowned {
		return RescueSession{}, ErrNotDowned
	}
	if at >= target.BleedoutAt {
		return RescueSession{}, ErrNotDowned
	}
	if rescuer.State != StateActive {
		return RescueSession{}, ErrInvalidState
	}

	session, exists := b.rescues[targetID]
	if !exists {
		session = &rescueRecord{
			TargetID:    targetID,
			PrimaryID:   rescuerID,
			Helpers:     make([]string, 0),
			Required:    b.cfg.RequiredProgress,
			StartedAt:   at,
			LastAdvance: at,
		}
		b.rescues[targetID] = session
		b.observe(at)
		return copyRescueSession(session), nil
	}

	if session.PrimaryID == rescuerID || containsID(session.Helpers, rescuerID) {
		return copyRescueSession(session), nil
	}
	if 1+len(session.Helpers) >= b.cfg.MaxRescuers {
		return RescueSession{}, ErrRescueFull
	}

	session.Helpers = append(session.Helpers, rescuerID)
	b.observe(at)
	return copyRescueSession(session), nil
}

// AdvanceRescue advances progress for the primary rescuer only.
func (b *DownedRescueBoard) AdvanceRescue(targetID, rescuerID string, ticks int64) (RescueProgress, error) {
	if isBlank(targetID) || isBlank(rescuerID) {
		return RescueProgress{}, ErrEmptyID
	}
	if ticks <= 0 {
		return RescueProgress{}, ErrInvalidTicks
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	target, ok := b.players[targetID]
	if !ok {
		return RescueProgress{}, ErrUnknownPlayer
	}
	if _, ok := b.players[rescuerID]; !ok {
		return RescueProgress{}, ErrUnknownPlayer
	}
	session, ok := b.rescues[targetID]
	if !ok || target.State != StateDowned {
		return RescueProgress{}, ErrNoRescue
	}
	if session.PrimaryID != rescuerID {
		return RescueProgress{}, ErrNotPrimary
	}

	if session.Progress < session.Required {
		primary := b.players[session.PrimaryID]
		perTick := satAdd(primary.RescueSkill, satMul(int64(len(session.Helpers)), b.cfg.HelperBonusPerTick))
		gain := satMul(perTick, ticks)
		session.Progress = satAdd(session.Progress, gain)
		if session.Progress > session.Required {
			session.Progress = session.Required
		}
	}
	session.LastAdvance = satAdd(session.LastAdvance, ticks)

	return RescueProgress{
		TargetID:  targetID,
		Progress:  session.Progress,
		Required:  session.Required,
		Completed: session.Progress >= session.Required,
	}, nil
}

// InterruptRescue drops an active session and releases the primary slot.
func (b *DownedRescueBoard) InterruptRescue(targetID, reason string) (RescueSession, error) {
	if isBlank(targetID) {
		return RescueSession{}, ErrEmptyID
	}
	if isBlank(reason) {
		return RescueSession{}, ErrReasonRequired
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.players[targetID]; !ok {
		return RescueSession{}, ErrUnknownPlayer
	}
	session, ok := b.rescues[targetID]
	if !ok {
		return RescueSession{}, ErrNoRescue
	}

	result := copyRescueSession(session)
	delete(b.rescues, targetID)
	return result, nil
}

// Revive completes a rescue and returns the target to active state.
func (b *DownedRescueBoard) Revive(targetID string) (ReviveResult, error) {
	if isBlank(targetID) {
		return ReviveResult{}, ErrEmptyID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	target, ok := b.players[targetID]
	if !ok {
		return ReviveResult{}, ErrUnknownPlayer
	}
	switch target.State {
	case StateActive:
		if target.PreviouslyRevived {
			return ReviveResult{}, ErrAlreadyRevived
		}
		return ReviveResult{}, ErrInvalidState
	case StateEliminated:
		return ReviveResult{}, ErrInvalidState
	case StateDowned:
	default:
		return ReviveResult{}, ErrInvalidState
	}

	session, ok := b.rescues[targetID]
	if !ok {
		return ReviveResult{}, ErrNoRescue
	}
	if session.Progress < session.Required {
		return ReviveResult{}, ErrRescueIncomplete
	}

	result := ReviveResult{
		TargetID:  targetID,
		PrimaryID: session.PrimaryID,
		Downs:     target.Downs,
	}
	target.State = StateActive
	target.HP = target.MaxHP
	target.BleedoutAt = 0
	target.PreviouslyRevived = true
	delete(b.rescues, targetID)
	return result, nil
}

// Eliminate removes a downed player and opens the corpse pickup window.
func (b *DownedRescueBoard) Eliminate(targetID string, at int64) (DownedInfo, error) {
	if isBlank(targetID) {
		return DownedInfo{}, ErrEmptyID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	target, ok := b.players[targetID]
	if !ok {
		return DownedInfo{}, ErrUnknownPlayer
	}
	if target.State != StateDowned {
		return DownedInfo{}, ErrInvalidState
	}

	b.eliminateLocked(target, at)
	b.observe(at)
	return b.infoLocked(target), nil
}

// TickBleedout eliminates every downed player whose bleedout has expired.
func (b *DownedRescueBoard) TickBleedout(now int64) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.observe(now)
	expired := make([]string, 0)
	for id, p := range b.players {
		if p.State == StateDowned && p.BleedoutAt <= b.now {
			eliminationAt := p.BleedoutAt
			b.eliminateLocked(p, eliminationAt)
			expired = append(expired, id)
		}
	}
	sort.Strings(expired)
	return expired, nil
}

// ClaimPickup claims the corpse pickup for an eliminated player.
func (b *DownedRescueBoard) ClaimPickup(targetID string, at int64) (PickupResult, error) {
	if isBlank(targetID) {
		return PickupResult{}, ErrEmptyID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	target, ok := b.players[targetID]
	if !ok {
		return PickupResult{}, ErrUnknownPlayer
	}
	if target.State != StateEliminated {
		return PickupResult{}, ErrInvalidState
	}
	if target.PickupClaimed {
		return PickupResult{}, ErrPickupClaimed
	}
	if at >= target.PickupExpiresAt {
		return PickupResult{}, ErrPickupExpired
	}

	target.PickupClaimed = true
	target.PickupClaimedAt = at
	b.observe(at)
	return PickupResult{TargetID: targetID, Claimed: true, At: at}, nil
}

// Query returns the current projection for one player.
func (b *DownedRescueBoard) Query(playerID string) (DownedInfo, error) {
	if isBlank(playerID) {
		return DownedInfo{}, ErrEmptyID
	}

	b.mu.RLock()
	defer b.mu.RUnlock()

	p, ok := b.players[playerID]
	if !ok {
		return DownedInfo{}, ErrUnknownPlayer
	}
	return b.infoLocked(p), nil
}

// Snapshot serialises the board state.
func (b *DownedRescueBoard) Snapshot() ([]byte, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	snap := boardSnapshot{
		Version: snapshotVersion,
		Config:  b.cfg,
		Now:     b.now,
		Players: make([]snapshotPlayer, 0, len(b.players)),
		Rescues: make([]snapshotRescue, 0, len(b.rescues)),
	}
	for _, p := range b.players {
		snap.Players = append(snap.Players, snapshotPlayer{
			ID:                p.ID,
			State:             p.State,
			MaxHP:             p.MaxHP,
			HP:                p.HP,
			RescueSkill:       p.RescueSkill,
			Downs:             p.Downs,
			BleedoutAt:        p.BleedoutAt,
			PickupExpiresAt:   p.PickupExpiresAt,
			PickupClaimed:     p.PickupClaimed,
			PickupClaimedAt:   p.PickupClaimedAt,
			PreviouslyRevived: p.PreviouslyRevived,
		})
	}
	sort.Slice(snap.Players, func(i, j int) bool { return snap.Players[i].ID < snap.Players[j].ID })

	for _, s := range b.rescues {
		snap.Rescues = append(snap.Rescues, snapshotRescue{
			TargetID:    s.TargetID,
			PrimaryID:   s.PrimaryID,
			Helpers:     append([]string(nil), s.Helpers...),
			Progress:    s.Progress,
			Required:    s.Required,
			StartedAt:   s.StartedAt,
			LastAdvance: s.LastAdvance,
		})
	}
	sort.Slice(snap.Rescues, func(i, j int) bool { return snap.Rescues[i].TargetID < snap.Rescues[j].TargetID })

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the board state from a snapshot payload.
func (b *DownedRescueBoard) Restore(data []byte) error {
	var snap boardSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snap); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureEOF(decoder); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion || validateConfig(snap.Config) != nil {
		return ErrBadSnapshot
	}

	players := make(map[string]*playerRecord, len(snap.Players))
	for _, sp := range snap.Players {
		if !validSnapshotPlayer(sp, snap.Config) {
			return ErrBadSnapshot
		}
		if _, exists := players[sp.ID]; exists {
			return ErrBadSnapshot
		}
		players[sp.ID] = &playerRecord{
			ID:                sp.ID,
			State:             sp.State,
			MaxHP:             sp.MaxHP,
			HP:                sp.HP,
			RescueSkill:       sp.RescueSkill,
			Downs:             sp.Downs,
			BleedoutAt:        sp.BleedoutAt,
			PickupExpiresAt:   sp.PickupExpiresAt,
			PickupClaimed:     sp.PickupClaimed,
			PickupClaimedAt:   sp.PickupClaimedAt,
			PreviouslyRevived: sp.PreviouslyRevived,
		}
	}

	rescues := make(map[string]*rescueRecord, len(snap.Rescues))
	for _, ss := range snap.Rescues {
		if !validSnapshotRescue(ss, snap.Config, players) {
			return ErrBadSnapshot
		}
		if _, exists := rescues[ss.TargetID]; exists {
			return ErrBadSnapshot
		}
		rescues[ss.TargetID] = &rescueRecord{
			TargetID:    ss.TargetID,
			PrimaryID:   ss.PrimaryID,
			Helpers:     append([]string(nil), ss.Helpers...),
			Progress:    ss.Progress,
			Required:    ss.Required,
			StartedAt:   ss.StartedAt,
			LastAdvance: ss.LastAdvance,
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = snap.Config
	b.players = players
	b.rescues = rescues
	b.now = snap.Now
	return nil
}

func validateConfig(cfg RescueConfig) error {
	if cfg.BleedoutTicks <= 0 ||
		cfg.PickupTicks <= 0 ||
		cfg.MaxRescuers <= 0 ||
		cfg.MaxDowns <= 0 ||
		cfg.RequiredProgress <= 0 ||
		cfg.HelperBonusPerTick <= 0 {
		return ErrInvalidConfig
	}
	return nil
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func containsID(ids []string, id string) bool {
	for _, existing := range ids {
		if existing == id {
			return true
		}
	}
	return false
}

func copyRescueSession(session *rescueRecord) RescueSession {
	helpers := append([]string(nil), session.Helpers...)
	if helpers == nil {
		helpers = make([]string, 0)
	}
	return RescueSession{
		TargetID:    session.TargetID,
		PrimaryID:   session.PrimaryID,
		Helpers:     helpers,
		Progress:    session.Progress,
		Required:    session.Required,
		StartedAt:   session.StartedAt,
		LastAdvance: session.LastAdvance,
	}
}

func (b *DownedRescueBoard) observe(at int64) {
	if at > b.now {
		b.now = at
	}
}

func (b *DownedRescueBoard) eliminateLocked(target *playerRecord, at int64) {
	target.State = StateEliminated
	target.HP = 0
	target.BleedoutAt = 0
	target.PickupExpiresAt = satAdd(at, b.cfg.PickupTicks)
	target.PickupClaimed = false
	target.PickupClaimedAt = 0
	target.PreviouslyRevived = false
	delete(b.rescues, target.ID)
}

func (b *DownedRescueBoard) infoLocked(target *playerRecord) DownedInfo {
	info := DownedInfo{
		PlayerID: target.ID,
		State:    target.State,
		HP:       target.HP,
		Downs:    target.Downs,
	}
	switch target.State {
	case StateDowned:
		info.BleedoutLeft = remaining(target.BleedoutAt, b.now)
	case StateEliminated:
		info.PickupLeft = remaining(target.PickupExpiresAt, b.now)
	}

	if session, ok := b.rescues[target.ID]; ok && target.State == StateDowned {
		info.InRescue = true
		info.PrimaryID = session.PrimaryID
		info.Helpers = len(session.Helpers)
		info.Progress = session.Progress
	}
	return info
}

func remaining(deadline, now int64) int64 {
	if deadline <= now {
		return 0
	}
	return deadline - now
}

func satAdd(a, b int64) int64 {
	if b > 0 && a > int64(^uint64(0)>>1)-b {
		return int64(^uint64(0) >> 1)
	}
	if b < 0 && a < -int64(^uint64(0)>>1)-1-b {
		return -int64(^uint64(0)>>1) - 1
	}
	return a + b
}

func satMul(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	maxInt64 := int64(^uint64(0) >> 1)
	minInt64 := -maxInt64 - 1
	if a > 0 {
		if b > 0 {
			if a > maxInt64/b {
				return maxInt64
			}
			return a * b
		}
		if b < minInt64/a {
			return minInt64
		}
		return a * b
	}
	if b > 0 {
		if a < minInt64/b {
			return minInt64
		}
		return a * b
	}
	if a < maxInt64/b {
		return maxInt64
	}
	return a * b
}

func ensureEOF(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return errors.New("trailing JSON value")
	}
	return err
}

func validSnapshotPlayer(p snapshotPlayer, cfg RescueConfig) bool {
	if isBlank(p.ID) || p.MaxHP <= 0 || p.RescueSkill <= 0 || p.Downs < 0 || p.Downs > cfg.MaxDowns {
		return false
	}
	switch p.State {
	case StateActive:
		return p.HP == p.MaxHP && p.BleedoutAt == 0 && p.PickupExpiresAt == 0 && !p.PickupClaimed
	case StateDowned:
		return p.HP == 0 && p.PickupExpiresAt == 0 && !p.PickupClaimed && p.Downs > 0
	case StateEliminated:
		return p.HP == 0 && p.BleedoutAt == 0 && p.Downs > 0
	default:
		return false
	}
}

func validSnapshotRescue(s snapshotRescue, cfg RescueConfig, players map[string]*playerRecord) bool {
	if isBlank(s.TargetID) || isBlank(s.PrimaryID) || len(s.Helpers) > cfg.MaxRescuers-1 {
		return false
	}
	if s.Required != cfg.RequiredProgress || s.Progress < 0 || s.Progress > s.Required {
		return false
	}
	target, ok := players[s.TargetID]
	if !ok || target.State != StateDowned {
		return false
	}
	if s.PrimaryID == s.TargetID {
		return false
	}
	if _, ok := players[s.PrimaryID]; !ok {
		return false
	}
	seen := map[string]bool{s.PrimaryID: true}
	for _, helperID := range s.Helpers {
		if isBlank(helperID) || helperID == s.TargetID || seen[helperID] {
			return false
		}
		if _, ok := players[helperID]; !ok {
			return false
		}
		seen[helperID] = true
	}
	return true
}
