package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPlayer       = errors.New("invalid player identifier")
	ErrInvalidDevice       = errors.New("invalid device identifier")
	ErrInvalidSession      = errors.New("invalid session identifier")
	ErrDuplicateSession    = errors.New("duplicate session identifier")
	ErrSessionNotFound     = errors.New("session not found")
	ErrPlayerNotFound      = errors.New("player not found")
	ErrSessionLimit        = errors.New("per player session limit reached")
	ErrGlobalSessionLimit  = errors.New("global session limit reached")
	ErrSubscriberLimit     = errors.New("subscriber limit reached")
	ErrInvalidVisibility   = errors.New("invalid visibility value")
	ErrHeartbeatRegression = errors.New("heartbeat time moved backwards")
	ErrBadSnapshot         = errors.New("malformed presence snapshot")
)

// Presence states.
const (
	StateOnline  = "online"
	StateAway    = "away"
	StateOffline = "offline"
)

// Visibility values.
const (
	VisibilityVisible   = "visible"
	VisibilityInvisible = "invisible"
)

// Event kinds emitted for subscriber fanout.
const (
	EventOnline   = "online"
	EventAway     = "away"
	EventOffline  = "offline"
	EventTransfer = "transfer"
)

// Defaults applied to unset configuration fields.
const (
	DefaultMaxSessionsPerPlayer = 4
	DefaultMaxSessions          = 64
	DefaultMaxSubscribers       = 8
	DefaultHeartbeatTimeout     = 30 * time.Second
	DefaultGracePeriod          = 2 * time.Minute
	DefaultEventQueue           = 64
)

// PresenceConfig carries the session and event budgets.
type PresenceConfig struct {
	MaxSessionsPerPlayer int
	MaxSessions          int
	MaxSubscribers       int
	HeartbeatTimeout     time.Duration
	GracePeriod          time.Duration
	EventQueue           int
}

// Session is one connected client of a player.
type Session struct {
	ID            string
	PlayerID      string
	DeviceID      string
	Primary       bool
	Visibility    string
	ConnectedAt   time.Time
	LastHeartbeat time.Time
	ExpiresAt     time.Time
}

// PresenceView is the externally reported state of one player.
type PresenceView struct {
	PlayerID       string
	State          string
	Visible        bool
	Sessions       int
	PrimarySession string
}

// PresenceEvent is one state change delivered to subscribers.
type PresenceEvent struct {
	PlayerID string
	Kind     string
	At       time.Time
}

type sessionRecord struct {
	Session
	connected bool
}

type playerRecord struct {
	id          string
	sessions    map[string]*sessionRecord
	subscribers map[string]struct{}
	events      []PresenceEvent
	state       string
}

// PresenceRegistry owns the multi device sessions of every player.
type PresenceRegistry struct {
	mu       sync.Mutex
	cfg      PresenceConfig
	now      time.Time
	players  map[string]*playerRecord
	sessions map[string]*sessionRecord
}

// NewPresenceRegistry builds an empty registry with the given budgets.
func NewPresenceRegistry(cfg PresenceConfig) *PresenceRegistry {
	return &PresenceRegistry{
		cfg:      normalizeConfig(cfg),
		now:      time.Now(),
		players:  make(map[string]*playerRecord),
		sessions: make(map[string]*sessionRecord),
	}
}

func normalizeConfig(cfg PresenceConfig) PresenceConfig {
	if cfg.MaxSessionsPerPlayer <= 0 {
		cfg.MaxSessionsPerPlayer = DefaultMaxSessionsPerPlayer
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = DefaultMaxSessions
	}
	if cfg.MaxSubscribers <= 0 {
		cfg.MaxSubscribers = DefaultMaxSubscribers
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = DefaultHeartbeatTimeout
	}
	if cfg.GracePeriod <= 0 {
		cfg.GracePeriod = DefaultGracePeriod
	}
	if cfg.EventQueue <= 0 {
		cfg.EventQueue = DefaultEventQueue
	}
	return cfg
}

func validIdentifier(value string) bool {
	return strings.TrimSpace(value) != ""
}

func validVisibility(value string) bool {
	return value == VisibilityVisible || value == VisibilityInvisible
}

// SetNow injects the clock used by heartbeat and grace evaluation.
func (r *PresenceRegistry) SetNow(now time.Time) {
	r.mu.Lock()
	r.now = now
	r.mu.Unlock()
}

// Connect opens a session for a player on a device.
func (r *PresenceRegistry) Connect(playerID, deviceID, sessionID string) (Session, error) {
	if !validIdentifier(playerID) {
		return Session{}, ErrInvalidPlayer
	}
	if !validIdentifier(deviceID) {
		return Session{}, ErrInvalidDevice
	}
	if !validIdentifier(sessionID) {
		return Session{}, ErrInvalidSession
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now
	if existing, ok := r.sessions[sessionID]; ok {
		if existing.PlayerID != playerID {
			return Session{}, ErrDuplicateSession
		}
		if existing.connected {
			return Session{}, ErrDuplicateSession
		}
		if existing.ExpiresAt.After(now) {
			p := r.players[playerID]
			if p == nil {
				return Session{}, ErrSessionNotFound
			}
			r.advancePlayerLocked(p, now, false)
			before := p.state

			existing.connected = true
			existing.DeviceID = deviceID
			existing.LastHeartbeat = now
			existing.ExpiresAt = r.sessionExpiryLocked(now)
			r.normalizePrimaryLocked(p, "")

			suppressOnline := before == StateOffline
			r.advancePlayerLocked(p, now, suppressOnline)
			return existing.Session, nil
		}
		// An expired record no longer occupies the global session slot.
		r.removeSessionLocked(playerID, existing, false)
	}

	p := r.players[playerID]
	perPlayerCount := 0
	if p != nil {
		perPlayerCount = len(p.sessions)
	}
	if perPlayerCount >= r.cfg.MaxSessionsPerPlayer {
		return Session{}, ErrSessionLimit
	}
	if len(r.sessions) >= r.cfg.MaxSessions {
		return Session{}, ErrGlobalSessionLimit
	}

	if p == nil {
		p = &playerRecord{
			id:          playerID,
			sessions:    make(map[string]*sessionRecord),
			subscribers: make(map[string]struct{}),
		}
		r.players[playerID] = p
	} else {
		r.advancePlayerLocked(p, now, false)
	}
	before := p.state
	hadRetainedSessions := len(p.sessions) > 0

	session := &sessionRecord{
		Session: Session{
			ID:            sessionID,
			PlayerID:      playerID,
			DeviceID:      deviceID,
			Visibility:    VisibilityVisible,
			ConnectedAt:   now,
			LastHeartbeat: now,
			ExpiresAt:     r.sessionExpiryLocked(now),
		},
		connected: true,
	}
	p.sessions[sessionID] = session
	r.sessions[sessionID] = session
	r.normalizePrimaryLocked(p, "")

	suppressOnline := hadRetainedSessions && before == StateOffline
	r.advancePlayerLocked(p, now, suppressOnline)
	return session.Session, nil
}

// Heartbeat refreshes the liveness of one session.
func (r *PresenceRegistry) Heartbeat(playerID, sessionID string) error {
	if !validIdentifier(playerID) {
		return ErrInvalidPlayer
	}
	if !validIdentifier(sessionID) {
		return ErrInvalidSession
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	session, ok := r.sessions[sessionID]
	if !ok || session.PlayerID != playerID || !session.connected {
		return ErrSessionNotFound
	}
	now := r.now
	if now.Before(session.LastHeartbeat) {
		return ErrHeartbeatRegression
	}

	p := r.players[playerID]
	if p == nil {
		return ErrSessionNotFound
	}
	r.advancePlayerLocked(p, now, false)

	session.LastHeartbeat = now
	session.ExpiresAt = r.sessionExpiryLocked(now)
	r.normalizePrimaryLocked(p, "")
	r.advancePlayerLocked(p, now, false)
	return nil
}

// Disconnect closes one session and reports the resulting presence.
func (r *PresenceRegistry) Disconnect(playerID, sessionID string) (PresenceView, error) {
	if !validIdentifier(playerID) {
		return PresenceView{}, ErrInvalidPlayer
	}
	if !validIdentifier(sessionID) {
		return PresenceView{}, ErrInvalidSession
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	session, ok := r.sessions[sessionID]
	if !ok || session.PlayerID != playerID || !session.connected {
		return PresenceView{}, ErrSessionNotFound
	}
	p := r.players[playerID]
	if p == nil {
		return PresenceView{}, ErrSessionNotFound
	}
	now := r.now
	r.advancePlayerLocked(p, now, false)

	session.connected = false
	if !r.hasConnectedSessionsLocked(p) {
		session.ExpiresAt = now.Add(r.cfg.GracePeriod)
	}
	r.normalizePrimaryLocked(p, "")
	r.advancePlayerLocked(p, now, false)
	return r.playerViewLocked(p), nil
}

// SetVisibility changes whether a session is exposed to other players.
func (r *PresenceRegistry) SetVisibility(playerID, sessionID, visibility string) (Session, error) {
	if !validIdentifier(playerID) {
		return Session{}, ErrInvalidPlayer
	}
	if !validIdentifier(sessionID) {
		return Session{}, ErrInvalidSession
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	session, ok := r.sessions[sessionID]
	if !ok || session.PlayerID != playerID {
		return Session{}, ErrSessionNotFound
	}
	if !validVisibility(visibility) {
		return Session{}, ErrInvalidVisibility
	}
	if p := r.players[playerID]; p != nil {
		r.advancePlayerLocked(p, r.now, false)
	}
	session.Visibility = visibility
	return session.Session, nil
}

// Query reports the owner view of a player.
func (r *PresenceRegistry) Query(playerID string) (PresenceView, error) {
	if !validIdentifier(playerID) {
		return PresenceView{}, ErrInvalidPlayer
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	p := r.players[playerID]
	if p == nil {
		return PresenceView{}, ErrPlayerNotFound
	}
	r.advancePlayerLocked(p, r.now, false)
	return r.playerViewLocked(p), nil
}

// VisibleTo reports the projection of a player seen by another player.
func (r *PresenceRegistry) VisibleTo(viewerID, playerID string) (PresenceView, error) {
	if !validIdentifier(viewerID) {
		return PresenceView{}, ErrInvalidPlayer
	}
	if !validIdentifier(playerID) {
		return PresenceView{}, ErrPlayerNotFound
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	p := r.players[playerID]
	if p == nil {
		return PresenceView{}, ErrPlayerNotFound
	}
	r.advancePlayerLocked(p, r.now, false)
	if !r.playerVisibleLocked(p) && viewerID != playerID {
		return PresenceView{
			PlayerID: playerID,
			State:    StateOffline,
			Visible:  false,
		}, nil
	}
	view := r.playerViewLocked(p)
	view.Visible = r.playerVisibleLocked(p)
	return view, nil
}

// Subscribe registers an observer for a player's state changes.
func (r *PresenceRegistry) Subscribe(observerID, playerID string) error {
	if !validIdentifier(observerID) {
		return ErrInvalidPlayer
	}
	if !validIdentifier(playerID) {
		return ErrPlayerNotFound
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	p := r.players[playerID]
	if p == nil {
		return ErrPlayerNotFound
	}
	if _, ok := p.subscribers[observerID]; ok {
		return nil
	}
	if len(p.subscribers) >= r.cfg.MaxSubscribers {
		return ErrSubscriberLimit
	}
	p.subscribers[observerID] = struct{}{}
	return nil
}

// Transfer promotes one session of a player and demotes the previous primary.
func (r *PresenceRegistry) Transfer(playerID, fromSessionID, toSessionID string) (Session, error) {
	if !validIdentifier(playerID) {
		return Session{}, ErrInvalidPlayer
	}
	if !validIdentifier(fromSessionID) || !validIdentifier(toSessionID) {
		return Session{}, ErrSessionNotFound
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	p := r.players[playerID]
	if p == nil {
		return Session{}, ErrPlayerNotFound
	}
	r.advancePlayerLocked(p, r.now, false)

	from, ok := p.sessions[fromSessionID]
	if !ok || !from.connected {
		return Session{}, ErrSessionNotFound
	}
	to, ok := p.sessions[toSessionID]
	if !ok || !to.connected {
		return Session{}, ErrSessionNotFound
	}

	previousPrimary := r.primarySessionIDLocked(p)
	r.normalizePrimaryLocked(p, toSessionID)
	if previousPrimary != "" && previousPrimary != toSessionID && len(p.subscribers) > 0 {
		r.appendEventLocked(p, PresenceEvent{
			PlayerID: playerID,
			Kind:     EventTransfer,
			At:       r.now,
		})
	}
	return to.Session, nil
}

// Expire drops sessions and players whose grace window has elapsed.
func (r *PresenceRegistry) Expire(now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.now = now
	expiredCount := 0
	for playerID, p := range r.players {
		r.advancePlayerLocked(p, now, false)

		expired := make([]*sessionRecord, 0)
		for _, session := range p.sessions {
			if !session.ExpiresAt.After(now) {
				expired = append(expired, session)
			}
		}
		for _, session := range expired {
			delete(p.sessions, session.ID)
			delete(r.sessions, session.ID)
			expiredCount++
		}
		if len(expired) == 0 {
			continue
		}
		if len(p.sessions) == 0 {
			delete(r.players, playerID)
			continue
		}
		r.normalizePrimaryLocked(p, "")
		r.advancePlayerLocked(p, now, false)
	}
	return expiredCount
}

// QuerySession returns one session by identifier.
func (r *PresenceRegistry) QuerySession(sessionID string) (Session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validIdentifier(sessionID) {
		return Session{}, false
	}
	session, ok := r.sessions[sessionID]
	if !ok {
		return Session{}, false
	}
	return session.Session, true
}

// Events returns the queued state changes of a player.
func (r *PresenceRegistry) Events(playerID string) []PresenceEvent {
	r.mu.Lock()
	defer r.mu.Unlock()

	p := r.players[playerID]
	if p == nil || len(p.events) == 0 {
		return nil
	}
	out := make([]PresenceEvent, len(p.events))
	copy(out, p.events)
	return out
}

func (r *PresenceRegistry) sessionExpiryLocked(now time.Time) time.Time {
	return now.Add(r.cfg.HeartbeatTimeout).Add(r.cfg.GracePeriod)
}

func (r *PresenceRegistry) hasConnectedSessionsLocked(p *playerRecord) bool {
	for _, session := range p.sessions {
		if session.connected {
			return true
		}
	}
	return false
}

func (r *PresenceRegistry) computeStateLocked(p *playerRecord, now time.Time) string {
	connected := 0
	fresh := 0
	for _, session := range p.sessions {
		if !session.connected {
			continue
		}
		connected++
		if !now.After(session.LastHeartbeat.Add(r.cfg.HeartbeatTimeout)) {
			fresh++
		}
	}
	if connected == 0 {
		return StateOffline
	}
	if fresh == 0 {
		return StateAway
	}
	return StateOnline
}

func (r *PresenceRegistry) advancePlayerLocked(p *playerRecord, now time.Time, suppressOnline bool) {
	next := r.computeStateLocked(p, now)
	previous := p.state
	if previous == "" {
		if !suppressOnline {
			r.appendEventLocked(p, PresenceEvent{PlayerID: p.id, Kind: next, At: now})
		}
	} else if previous != next {
		if !(suppressOnline && previous == StateOffline && next == StateOnline) {
			r.appendEventLocked(p, PresenceEvent{PlayerID: p.id, Kind: next, At: now})
		}
	}
	p.state = next
}

func (r *PresenceRegistry) appendEventLocked(p *playerRecord, event PresenceEvent) {
	if len(p.subscribers) == 0 {
		return
	}
	if len(p.events) >= r.cfg.EventQueue {
		return
	}
	p.events = append(p.events, event)
}

func (r *PresenceRegistry) playerViewLocked(p *playerRecord) PresenceView {
	connected := 0
	for _, session := range p.sessions {
		if session.connected {
			connected++
		}
	}
	return PresenceView{
		PlayerID:       p.id,
		State:          p.state,
		Visible:        r.playerVisibleLocked(p),
		Sessions:       connected,
		PrimarySession: r.primarySessionIDLocked(p),
	}
}

func (r *PresenceRegistry) playerVisibleLocked(p *playerRecord) bool {
	if len(p.sessions) == 0 {
		return true
	}
	for _, session := range p.sessions {
		if session.Visibility == VisibilityVisible {
			return true
		}
	}
	return false
}

func (r *PresenceRegistry) primarySessionIDLocked(p *playerRecord) string {
	for _, session := range p.sessions {
		if session.connected && session.Primary {
			return session.ID
		}
	}
	return ""
}

func (r *PresenceRegistry) normalizePrimaryLocked(p *playerRecord, preferredID string) {
	var chosen *sessionRecord
	if preferredID != "" {
		if session, ok := p.sessions[preferredID]; ok && session.connected {
			chosen = session
		}
	}
	if chosen == nil {
		for _, session := range p.sessions {
			if session.connected && session.Primary {
				if chosen == nil || session.ConnectedAt.Before(chosen.ConnectedAt) ||
					(session.ConnectedAt.Equal(chosen.ConnectedAt) && session.ID < chosen.ID) {
					chosen = session
				}
			}
		}
	}
	if chosen == nil {
		for _, session := range p.sessions {
			if session.connected {
				if chosen == nil || session.ConnectedAt.Before(chosen.ConnectedAt) ||
					(session.ConnectedAt.Equal(chosen.ConnectedAt) && session.ID < chosen.ID) {
					chosen = session
				}
			}
		}
	}
	if chosen == nil {
		for _, session := range p.sessions {
			if !session.Primary {
				continue
			}
			if chosen == nil || session.ConnectedAt.Before(chosen.ConnectedAt) ||
				(session.ConnectedAt.Equal(chosen.ConnectedAt) && session.ID < chosen.ID) {
				chosen = session
			}
		}
	}
	if chosen == nil {
		for _, session := range p.sessions {
			if chosen == nil || session.ConnectedAt.Before(chosen.ConnectedAt) ||
				(session.ConnectedAt.Equal(chosen.ConnectedAt) && session.ID < chosen.ID) {
				chosen = session
			}
		}
	}
	for _, session := range p.sessions {
		session.Primary = session == chosen
	}
}

func (r *PresenceRegistry) removeSessionLocked(playerID string, session *sessionRecord, emit bool) {
	p := r.players[playerID]
	if p != nil {
		if emit {
			r.advancePlayerLocked(p, r.now, false)
		}
		delete(p.sessions, session.ID)
		if len(p.sessions) == 0 {
			delete(r.players, playerID)
		} else {
			r.normalizePrimaryLocked(p, "")
		}
	}
	delete(r.sessions, session.ID)
}

type snapshotSession struct {
	ID            string    `json:"id"`
	PlayerID      string    `json:"player_id"`
	DeviceID      string    `json:"device_id"`
	Primary       bool      `json:"primary"`
	Visibility    string    `json:"visibility"`
	Connected     bool      `json:"connected"`
	ConnectedAt   time.Time `json:"connected_at"`
	LastHeartbeat time.Time `json:"last_heartbeat"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type snapshotPlayer struct {
	ID          string          `json:"id"`
	State       string          `json:"state"`
	Subscribers []string        `json:"subscribers"`
	Events      []PresenceEvent `json:"events"`
}

type presenceSnapshot struct {
	Version  int               `json:"version"`
	Config   PresenceConfig    `json:"config"`
	Now      time.Time         `json:"now"`
	Sessions []snapshotSession `json:"sessions"`
	Players  []snapshotPlayer  `json:"players"`
}

const presenceSnapshotVersion = 1

// Snapshot serialises sessions, states, visibility and expiry times.
func (r *PresenceRegistry) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, p := range r.players {
		r.advancePlayerLocked(p, r.now, false)
	}

	playerIDs := make([]string, 0, len(r.players))
	for playerID := range r.players {
		playerIDs = append(playerIDs, playerID)
	}
	sort.Strings(playerIDs)

	sessionIDs := make([]string, 0, len(r.sessions))
	for sessionID := range r.sessions {
		sessionIDs = append(sessionIDs, sessionID)
	}
	sort.Strings(sessionIDs)

	snapshot := presenceSnapshot{
		Version:  presenceSnapshotVersion,
		Config:   r.cfg,
		Now:      r.now,
		Sessions: make([]snapshotSession, 0, len(r.sessions)),
		Players:  make([]snapshotPlayer, 0, len(r.players)),
	}
	for _, sessionID := range sessionIDs {
		session := r.sessions[sessionID]
		snapshot.Sessions = append(snapshot.Sessions, snapshotSession{
			ID:            session.ID,
			PlayerID:      session.PlayerID,
			DeviceID:      session.DeviceID,
			Primary:       session.Primary,
			Visibility:    session.Visibility,
			Connected:     session.connected,
			ConnectedAt:   session.ConnectedAt,
			LastHeartbeat: session.LastHeartbeat,
			ExpiresAt:     session.ExpiresAt,
		})
	}
	for _, playerID := range playerIDs {
		p := r.players[playerID]
		subscribers := make([]string, 0, len(p.subscribers))
		for observerID := range p.subscribers {
			subscribers = append(subscribers, observerID)
		}
		sort.Strings(subscribers)
		events := make([]PresenceEvent, len(p.events))
		copy(events, p.events)
		snapshot.Players = append(snapshot.Players, snapshotPlayer{
			ID:          playerID,
			State:       p.state,
			Subscribers: subscribers,
			Events:      events,
		})
	}

	return json.Marshal(snapshot)
}

// Restore replaces the registry from a snapshot payload.
func (r *PresenceRegistry) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	var snapshot presenceSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != presenceSnapshotVersion {
		return ErrBadSnapshot
	}
	cfg := normalizeConfig(snapshot.Config)
	now := snapshot.Now
	if now.IsZero() {
		now = time.Now()
	}

	players := make(map[string]*playerRecord, len(snapshot.Players))
	for _, savedPlayer := range snapshot.Players {
		if !validIdentifier(savedPlayer.ID) {
			return ErrBadSnapshot
		}
		if _, ok := players[savedPlayer.ID]; ok {
			return ErrBadSnapshot
		}
		if savedPlayer.State != "" && savedPlayer.State != StateOnline &&
			savedPlayer.State != StateAway && savedPlayer.State != StateOffline {
			return ErrBadSnapshot
		}
		if len(savedPlayer.Subscribers) > cfg.MaxSubscribers {
			return ErrBadSnapshot
		}
		if len(savedPlayer.Events) > cfg.EventQueue {
			return ErrBadSnapshot
		}
		p := &playerRecord{
			id:          savedPlayer.ID,
			sessions:    make(map[string]*sessionRecord),
			subscribers: make(map[string]struct{}),
			state:       savedPlayer.State,
			events:      make([]PresenceEvent, len(savedPlayer.Events)),
		}
		for _, observerID := range savedPlayer.Subscribers {
			if !validIdentifier(observerID) {
				return ErrBadSnapshot
			}
			if _, ok := p.subscribers[observerID]; ok {
				return ErrBadSnapshot
			}
			p.subscribers[observerID] = struct{}{}
		}
		copy(p.events, savedPlayer.Events)
		for _, event := range p.events {
			if event.PlayerID != p.id {
				return ErrBadSnapshot
			}
		}
		players[p.id] = p
	}

	sessions := make(map[string]*sessionRecord, len(snapshot.Sessions))
	for _, savedSession := range snapshot.Sessions {
		if !validIdentifier(savedSession.ID) || !validIdentifier(savedSession.PlayerID) ||
			!validIdentifier(savedSession.DeviceID) {
			return ErrBadSnapshot
		}
		if _, ok := sessions[savedSession.ID]; ok {
			return ErrBadSnapshot
		}
		if !validVisibility(savedSession.Visibility) {
			return ErrBadSnapshot
		}
		p := players[savedSession.PlayerID]
		if p == nil {
			p = &playerRecord{
				id:          savedSession.PlayerID,
				sessions:    make(map[string]*sessionRecord),
				subscribers: make(map[string]struct{}),
			}
			players[p.id] = p
		}
		if len(p.sessions) >= cfg.MaxSessionsPerPlayer {
			return ErrBadSnapshot
		}
		if len(sessions) >= cfg.MaxSessions {
			return ErrBadSnapshot
		}
		session := &sessionRecord{
			Session: Session{
				ID:            savedSession.ID,
				PlayerID:      savedSession.PlayerID,
				DeviceID:      savedSession.DeviceID,
				Primary:       savedSession.Primary,
				Visibility:    savedSession.Visibility,
				ConnectedAt:   savedSession.ConnectedAt,
				LastHeartbeat: savedSession.LastHeartbeat,
				ExpiresAt:     savedSession.ExpiresAt,
			},
			connected: savedSession.Connected,
		}
		p.sessions[session.ID] = session
		sessions[session.ID] = session
	}

	for _, p := range players {
		if p.state == "" {
			p.state = r.computeStateAtLocked(p, now, cfg)
		}
		primaries := 0
		for _, session := range p.sessions {
			if session.Primary {
				primaries++
			}
		}
		if primaries > 1 {
			return ErrBadSnapshot
		}
	}

	r.cfg = cfg
	r.now = now
	r.players = players
	r.sessions = sessions
	return nil
}

func (r *PresenceRegistry) computeStateAtLocked(p *playerRecord, now time.Time, cfg PresenceConfig) string {
	connected := 0
	fresh := 0
	for _, session := range p.sessions {
		if !session.connected {
			continue
		}
		connected++
		if !now.After(session.LastHeartbeat.Add(cfg.HeartbeatTimeout)) {
			fresh++
		}
	}
	if connected == 0 {
		return StateOffline
	}
	if fresh == 0 {
		return StateAway
	}
	return StateOnline
}
