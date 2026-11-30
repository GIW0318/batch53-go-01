package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPolicy    = errors.New("invalid tenant mfa policy")
	ErrInvalidLogin     = errors.New("invalid login attempt")
	ErrUnknownTenant    = errors.New("unknown tenant")
	ErrInvalidFactor    = errors.New("invalid factor")
	ErrFactorNotFound   = errors.New("factor not found")
	ErrInvalidExemption = errors.New("invalid exemption")
	ErrExemptionLimit   = errors.New("exemption limit reached")
	ErrNoExemption      = errors.New("exemption not found")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge = errors.New("snapshot exceeds size limit")
)

// Login decision states.
const (
	MfaNotRequired = "not_required"
	MfaExempt      = "exempt"
	MfaGrace       = "grace"
	MfaEnroll      = "enroll_required"
	MfaSatisfied   = "satisfied"
)

// Decision reasons.
const (
	MfaReasonOptional     = "policy_optional"
	MfaReasonRole         = "role_not_required"
	MfaReasonEnrolled     = "factor_enrolled"
	MfaReasonGrace        = "grace_active"
	MfaReasonGraceExpired = "grace_expired"
	MfaReasonExempt       = "exemption_active"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxExemptionsPerTenant = 3
	DefaultMaxPolicyVersions      = 5
	DefaultGracePeriod            = 10 * time.Minute
	DefaultMfaSnapshotLimit       = 256 * 1024
)

// PolicyConfig carries the limits of the enforcement ledger.
type PolicyConfig struct {
	MaxExemptionsPerTenant int
	MaxPolicyVersions      int
	DefaultGracePeriod     time.Duration
	SnapshotLimit          int
}

// TenantPolicy is one version of a tenant enforcement policy.
type TenantPolicy struct {
	Required      bool
	RequiredRoles []string
	GracePeriod   time.Duration
}

// PolicyVersionInfo is one retained policy version.
type PolicyVersionInfo struct {
	Version     int
	Required    bool
	GracePeriod time.Duration
	SetAt       time.Time
}

// LoginAttempt is one login to evaluate.
type LoginAttempt struct {
	LoginID  string
	TenantID string
	UserID   string
	Role     string
}

// MfaDecision is the outcome of one login evaluation.
type MfaDecision struct {
	LoginID       string
	TenantID      string
	UserID        string
	State         string
	Reason        string
	GraceUntil    time.Time
	ExemptUntil   time.Time
	PolicyVersion int
}

// Exemption is one temporary bypass of enforcement.
type Exemption struct {
	UserID    string
	TenantID  string
	Reason    string
	GrantedAt time.Time
	ExpiresAt time.Time
}

// UserStatus is the last evaluation state of one user.
type UserStatus struct {
	UserID      string
	TenantID    string
	State       string
	Factors     int
	GraceUntil  time.Time
	ExemptUntil time.Time
}

// TenantStats counts the users currently in each enforcement state.
type TenantStats struct {
	Enforced  int
	Graced    int
	Satisfied int
	Exempt    int
}

type tenantRecord struct {
	policy     TenantPolicy
	version    int
	history    []PolicyVersionInfo
	exemptions map[string]Exemption
}

// MfaEnforcementPolicy holds tenant policies, factors and exemptions.
type MfaEnforcementPolicy struct {
	cfg       PolicyConfig
	now       time.Time
	tenants   map[string]*tenantRecord
	factors   map[string]map[string]bool
	grace     map[string]time.Time
	lastState map[string]string
	mu        sync.Mutex
}

// NewMfaEnforcementPolicy builds an empty enforcement ledger.
func NewMfaEnforcementPolicy(cfg PolicyConfig) *MfaEnforcementPolicy {
	return &MfaEnforcementPolicy{cfg: normalizePolicyConfig(cfg)}
}

func normalizePolicyConfig(cfg PolicyConfig) PolicyConfig {
	if cfg.MaxExemptionsPerTenant <= 0 {
		cfg.MaxExemptionsPerTenant = DefaultMaxExemptionsPerTenant
	}
	if cfg.MaxPolicyVersions <= 0 {
		cfg.MaxPolicyVersions = DefaultMaxPolicyVersions
	}
	if cfg.DefaultGracePeriod <= 0 {
		cfg.DefaultGracePeriod = DefaultGracePeriod
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultMfaSnapshotLimit
	}
	return cfg
}

// SetNow injects the clock used for grace, exemptions and policy versions.
func (m *MfaEnforcementPolicy) SetNow(now time.Time) {
}

// SetTenantPolicy records a new policy version for one tenant.
func (m *MfaEnforcementPolicy) SetTenantPolicy(tenant string, spec TenantPolicy) error {
	return errNotImplemented
}

// PolicyHistory lists the retained policy versions of one tenant.
func (m *MfaEnforcementPolicy) PolicyHistory(tenant string) []PolicyVersionInfo {
	return nil
}

// EnrollFactor adds one authentication factor to a user.
func (m *MfaEnforcementPolicy) EnrollFactor(userID, factorID string) error {
	return errNotImplemented
}

// RemoveFactor removes one authentication factor from a user.
func (m *MfaEnforcementPolicy) RemoveFactor(userID, factorID string) error {
	return errNotImplemented
}

// Factors lists the registered factors of one user.
func (m *MfaEnforcementPolicy) Factors(userID string) []string {
	return nil
}

// EvaluateLogin decides the enforcement state of one login.
func (m *MfaEnforcementPolicy) EvaluateLogin(attempt LoginAttempt) (MfaDecision, error) {
	return MfaDecision{}, errNotImplemented
}

// GrantExemption grants one temporary enforcement bypass.
func (m *MfaEnforcementPolicy) GrantExemption(userID, tenant, reason string, ttl time.Duration) (Exemption, error) {
	return Exemption{}, errNotImplemented
}

// RevokeExemption removes one temporary enforcement bypass.
func (m *MfaEnforcementPolicy) RevokeExemption(userID, tenant string) error {
	return errNotImplemented
}

// Status reports the last evaluation state of one user.
func (m *MfaEnforcementPolicy) Status(userID, tenant string) (UserStatus, bool) {
	return UserStatus{}, false
}

// Stats counts the users currently in each state of one tenant.
func (m *MfaEnforcementPolicy) Stats(tenant string) TenantStats {
	return TenantStats{}
}

// Snapshot exports policies, factors, grace deadlines and exemptions.
func (m *MfaEnforcementPolicy) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the policy state from a snapshot payload.
func (m *MfaEnforcementPolicy) Restore(data []byte) error {
	return errNotImplemented
}
