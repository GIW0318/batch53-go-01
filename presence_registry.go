package task

import (
	"errors"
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

// PresenceRegistry owns the multi device sessions of every player.
type PresenceRegistry struct {
	cfg PresenceConfig
	now time.Time
}

// NewPresenceRegistry builds an empty registry with the given budgets.
func NewPresenceRegistry(cfg PresenceConfig) *PresenceRegistry {
	return &PresenceRegistry{cfg: cfg}
}

// SetNow injects the clock used by heartbeat and grace evaluation.
func (r *PresenceRegistry) SetNow(now time.Time) {
}

// Connect opens a session for a player on a device.
func (r *PresenceRegistry) Connect(playerID, deviceID, sessionID string) (Session, error) {
	return Session{}, errNotImplemented
}

// Heartbeat refreshes the liveness of one session.
func (r *PresenceRegistry) Heartbeat(playerID, sessionID string) error {
	return errNotImplemented
}

// Disconnect closes one session and reports the resulting presence.
func (r *PresenceRegistry) Disconnect(playerID, sessionID string) (PresenceView, error) {
	return PresenceView{}, errNotImplemented
}

// SetVisibility changes whether a session is exposed to other players.
func (r *PresenceRegistry) SetVisibility(playerID, sessionID, visibility string) (Session, error) {
	return Session{}, errNotImplemented
}

// Query reports the owner view of a player.
func (r *PresenceRegistry) Query(playerID string) (PresenceView, error) {
	return PresenceView{}, errNotImplemented
}

// VisibleTo reports the projection of a player seen by another player.
func (r *PresenceRegistry) VisibleTo(viewerID, playerID string) (PresenceView, error) {
	return PresenceView{}, errNotImplemented
}

// Subscribe registers an observer for a player's state changes.
func (r *PresenceRegistry) Subscribe(observerID, playerID string) error {
	return errNotImplemented
}

// Transfer promotes one session of a player and demotes the previous primary.
func (r *PresenceRegistry) Transfer(playerID, fromSessionID, toSessionID string) (Session, error) {
	return Session{}, errNotImplemented
}

// Expire drops sessions and players whose grace window has elapsed.
func (r *PresenceRegistry) Expire(now time.Time) int {
	return 0
}

// QuerySession returns one session by identifier.
func (r *PresenceRegistry) QuerySession(sessionID string) (Session, bool) {
	return Session{}, false
}

// Events returns the queued state changes of a player.
func (r *PresenceRegistry) Events(playerID string) []PresenceEvent {
	return nil
}

// Snapshot serialises sessions, states, visibility and expiry times.
func (r *PresenceRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the registry from a snapshot payload.
func (r *PresenceRegistry) Restore(data []byte) error {
	return errNotImplemented
}
