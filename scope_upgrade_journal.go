package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidGrant      = errors.New("invalid grant request")
	ErrInvalidClient     = errors.New("invalid client")
	ErrAlreadyAuthorized = errors.New("grant already authorized")
	ErrNotAuthorized     = errors.New("user not authorized for client")
	ErrInvalidUpgrade    = errors.New("invalid upgrade request")
	ErrNothingToUpgrade  = errors.New("no new scope to upgrade")
	ErrScopeLimit        = errors.New("scope limit reached")
	ErrVersionLimit      = errors.New("consent version limit reached")
	ErrPendingLimit      = errors.New("pending upgrade limit reached")
	ErrDuplicateRequest  = errors.New("duplicate upgrade request id")
	ErrRequestNotFound   = errors.New("upgrade request not found")
	ErrNotPending        = errors.New("upgrade request is not pending")
	ErrClientInactive    = errors.New("client is inactive")
	ErrScopeNotGranted   = errors.New("scope not granted")
	ErrReasonRequired    = errors.New("rejection reason required")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds size limit")
)

// Upgrade request states reported by RequestUpgrade and Confirm.
const (
	UpgradePending  = "pending"
	UpgradeExtended = "extended"
	UpgradeRejected = "rejected"
	UpgradeClosed   = "closed"
)

// Consent version kinds recorded in the history.
const (
	ConsentKindAuthorize = "authorize"
	ConsentKindUpgrade   = "upgrade"
	ConsentKindRevoke    = "revoke"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxScopesPerGrant  = 8
	DefaultMaxConsentVersions = 5
	DefaultMaxPendingUpgrades = 2
	DefaultJournalSnapshot    = 128 * 1024
)

// JournalConfig carries the limits of the consent journal.
type JournalConfig struct {
	MaxScopesPerGrant  int
	MaxConsentVersions int
	MaxPendingUpgrades int
	SnapshotLimit      int
}

// GrantRequest is the first authorization of one user for one client.
type GrantRequest struct {
	UserID   string
	ClientID string
	Scopes   []string
}

// UpgradeRequest asks to extend an existing grant.
type UpgradeRequest struct {
	RequestID string
	UserID    string
	ClientID  string
	Scopes    []string
}

// GrantState is the current consent set and version of one grant.
type GrantState struct {
	UserID    string
	ClientID  string
	Scopes    []string
	Version   int
	UpdatedAt time.Time
}

// UpgradeState is the outcome of one upgrade request.
type UpgradeState struct {
	RequestID string
	UserID    string
	ClientID  string
	Added     []string
	Already   []string
	State     string
	Version   int
	Reason    string
}

// ConsentVersion is one entry of the consent history.
type ConsentVersion struct {
	Version int
	Kind    string
	Scopes  []string
	At      time.Time
}

type grantRecord struct {
	state   GrantState
	history []ConsentVersion
}

type upgradeRecord struct {
	state  UpgradeState
	scopes []string
}

// ScopeUpgradeJournal holds grants, consent versions and upgrade requests.
type ScopeUpgradeJournal struct {
	cfg      JournalConfig
	now      time.Time
	grants   map[string]*grantRecord
	requests map[string]*upgradeRecord
	clients  map[string]bool
	mu       sync.Mutex
}

// NewScopeUpgradeJournal builds an empty journal.
func NewScopeUpgradeJournal(cfg JournalConfig) *ScopeUpgradeJournal {
	return &ScopeUpgradeJournal{cfg: normalizeJournalConfig(cfg)}
}

func normalizeJournalConfig(cfg JournalConfig) JournalConfig {
	if cfg.MaxScopesPerGrant <= 0 {
		cfg.MaxScopesPerGrant = DefaultMaxScopesPerGrant
	}
	if cfg.MaxConsentVersions <= 0 {
		cfg.MaxConsentVersions = DefaultMaxConsentVersions
	}
	if cfg.MaxPendingUpgrades <= 0 {
		cfg.MaxPendingUpgrades = DefaultMaxPendingUpgrades
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultJournalSnapshot
	}
	return cfg
}

// SetNow injects the clock used for consent versions and snapshots.
func (j *ScopeUpgradeJournal) SetNow(now time.Time) {
}

// SetClientActive enables or disables upgrades for one client.
func (j *ScopeUpgradeJournal) SetClientActive(clientID string, active bool) error {
	return errNotImplemented
}

// Authorize records the first authorization of one user for one client.
func (j *ScopeUpgradeJournal) Authorize(req GrantRequest) (GrantState, error) {
	return GrantState{}, errNotImplemented
}

// RequestUpgrade accepts one incremental scope upgrade request.
func (j *ScopeUpgradeJournal) RequestUpgrade(req UpgradeRequest) (UpgradeState, error) {
	return UpgradeState{}, errNotImplemented
}

// Diff reports the new scopes of one upgrade request.
func (j *ScopeUpgradeJournal) Diff(requestID string) ([]string, error) {
	return nil, errNotImplemented
}

// Confirm commits one pending upgrade request.
func (j *ScopeUpgradeJournal) Confirm(userID, clientID, requestID string) (UpgradeState, error) {
	return UpgradeState{}, errNotImplemented
}

// Reject closes one pending upgrade request without changing the grant.
func (j *ScopeUpgradeJournal) Reject(userID, clientID, requestID, reason string) (UpgradeState, error) {
	return UpgradeState{}, errNotImplemented
}

// Revoke removes scopes from the current grant.
func (j *ScopeUpgradeJournal) Revoke(userID, clientID string, scopes []string) (GrantState, error) {
	return GrantState{}, errNotImplemented
}

// Scopes reports the current grant of one user and client.
func (j *ScopeUpgradeJournal) Scopes(userID, clientID string) (GrantState, bool) {
	return GrantState{}, false
}

// History lists the consent versions of one grant in ascending order.
func (j *ScopeUpgradeJournal) History(userID, clientID string) []ConsentVersion {
	return nil
}

// PendingUpgrades lists the pending upgrade requests of one grant.
func (j *ScopeUpgradeJournal) PendingUpgrades(userID, clientID string) []UpgradeState {
	return nil
}

// PurgeClient removes every grant and request of one client.
func (j *ScopeUpgradeJournal) PurgeClient(clientID string) int {
	return 0
}

// Snapshot exports grants, consent versions and upgrade requests.
func (j *ScopeUpgradeJournal) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the journal state from a snapshot payload.
func (j *ScopeUpgradeJournal) Restore(data []byte) error {
	return errNotImplemented
}
