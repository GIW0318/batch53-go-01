package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidKey          = errors.New("invalid key specification")
	ErrDuplicateKey        = errors.New("duplicate key")
	ErrKeyLimit            = errors.New("key limit reached")
	ErrKeyNotFound         = errors.New("key not found")
	ErrKeyRevoked          = errors.New("key revoked")
	ErrKeyExpired          = errors.New("key expired")
	ErrKeyNotYetValid      = errors.New("key not yet valid")
	ErrInvalidRequest      = errors.New("invalid sign request")
	ErrDuplicateRequest    = errors.New("request id reused with different content")
	ErrRequestNotFound     = errors.New("request not found")
	ErrNotPending          = errors.New("request is not pending")
	ErrConfirmWindowClosed = errors.New("confirmation window closed")
	ErrTargetMismatch      = errors.New("target not registered for key")
	ErrSignLimit           = errors.New("signature limit reached")
	ErrPendingLimit        = errors.New("pending request limit reached")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge    = errors.New("snapshot exceeds size limit")
)

// Key states reported by Keys.
const (
	KeyStateActive      = "active"
	KeyStateNotYetValid = "not_yet_valid"
	KeyStateExpired     = "expired"
	KeyStateRevoked     = "revoked"
)

// Decision states reported for a sign request.
const (
	SignSigned  = "signed"
	SignPending = "pending"
	SignDenied  = "denied"
	SignExpired = "expired"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxKeys          = 8
	DefaultMaxSignsPerKey   = 100
	DefaultMaxPending       = 16
	DefaultConfirmWindow    = 2 * time.Minute
	DefaultKeySnapshotLimit = 64 * 1024
)

// CustodianConfig carries the limits of the agent key store.
type CustodianConfig struct {
	MaxKeys        int
	MaxSignsPerKey int
	MaxPending     int
	ConfirmWindow  time.Duration
	SnapshotLimit  int
}

// KeySpec declares one key available for signing.
type KeySpec struct {
	ID                   string
	Targets              []string
	NotBefore            time.Time
	NotAfter             time.Time
	RequiresConfirmation bool
}

// KeyInfo is the public summary of one key.
type KeyInfo struct {
	ID                   string
	Targets              []string
	RequiresConfirmation bool
	State                string
	Signs                int
}

// SignRequest asks the custodian for one signature.
type SignRequest struct {
	RequestID string
	KeyID     string
	Target    string
	Chain     []string
	Payload   string
}

// SignDecision is the outcome of a sign request.
type SignDecision struct {
	RequestID string
	KeyID     string
	State     string
	Signature string
	Reason    string
}

// PendingRequest is one request waiting for confirmation.
type PendingRequest struct {
	RequestID   string
	KeyID       string
	Target      string
	SubmittedAt time.Time
	Deadline    time.Time
}

// AgentKeyCustodian holds the signing keys and their pending requests.
type AgentKeyCustodian struct {
	cfg CustodianConfig
}

// NewAgentKeyCustodian builds an empty custodian.
func NewAgentKeyCustodian(cfg CustodianConfig) *AgentKeyCustodian {
	return &AgentKeyCustodian{cfg: normalizeCustodianConfig(cfg)}
}

func normalizeCustodianConfig(cfg CustodianConfig) CustodianConfig {
	if cfg.MaxKeys <= 0 {
		cfg.MaxKeys = DefaultMaxKeys
	}
	if cfg.MaxSignsPerKey <= 0 {
		cfg.MaxSignsPerKey = DefaultMaxSignsPerKey
	}
	if cfg.MaxPending <= 0 {
		cfg.MaxPending = DefaultMaxPending
	}
	if cfg.ConfirmWindow <= 0 {
		cfg.ConfirmWindow = DefaultConfirmWindow
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultKeySnapshotLimit
	}
	return cfg
}

// Config reports the effective limits.
func (c *AgentKeyCustodian) Config() CustodianConfig {
	return c.cfg
}

// SetNow injects the clock used by key validity and confirmation windows.
func (c *AgentKeyCustodian) SetNow(now time.Time) {
}

// LoadKey registers one signing key.
func (c *AgentKeyCustodian) LoadKey(spec KeySpec) error {
	return errNotImplemented
}

// RevokeKey permanently disables a key.
func (c *AgentKeyCustodian) RevokeKey(keyID string) error {
	return errNotImplemented
}

// Keys lists every loaded key with its current state.
func (c *AgentKeyCustodian) Keys() []KeyInfo {
	return nil
}

// Submit evaluates one sign request.
func (c *AgentKeyCustodian) Submit(req SignRequest) (SignDecision, error) {
	return SignDecision{}, errNotImplemented
}

// Confirm approves one pending request.
func (c *AgentKeyCustodian) Confirm(requestID string) (SignDecision, error) {
	return SignDecision{}, errNotImplemented
}

// Deny rejects one pending request.
func (c *AgentKeyCustodian) Deny(requestID, reason string) (SignDecision, error) {
	return SignDecision{}, errNotImplemented
}

// SignCount reports how many signatures a key has produced.
func (c *AgentKeyCustodian) SignCount(keyID string) (int, error) {
	return 0, errNotImplemented
}

// Pending lists the requests waiting for confirmation.
func (c *AgentKeyCustodian) Pending() []PendingRequest {
	return nil
}

// Snapshot exports keys, counters, decisions and pending requests.
func (c *AgentKeyCustodian) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the custodian state from a snapshot payload.
func (c *AgentKeyCustodian) Restore(data []byte) error {
	return errNotImplemented
}
