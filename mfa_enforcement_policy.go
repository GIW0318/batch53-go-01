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

const snapshotFormatVersion = 1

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

type userTenantKey struct {
	userID   string
	tenantID string
}

type graceRecord struct {
	until    time.Time
	consumed bool
}

// MfaEnforcementPolicy holds tenant policies, factors and exemptions.
type MfaEnforcementPolicy struct {
	cfg       PolicyConfig
	now       time.Time
	tenants   map[string]*tenantRecord
	factors   map[string]map[string]bool
	grace     map[userTenantKey]graceRecord
	lastState map[userTenantKey]UserStatus
	mu        sync.Mutex
}

// NewMfaEnforcementPolicy builds an empty enforcement ledger.
func NewMfaEnforcementPolicy(cfg PolicyConfig) *MfaEnforcementPolicy {
	return &MfaEnforcementPolicy{
		cfg:       normalizePolicyConfig(cfg),
		now:       time.Now(),
		tenants:   make(map[string]*tenantRecord),
		factors:   make(map[string]map[string]bool),
		grace:     make(map[userTenantKey]graceRecord),
		lastState: make(map[userTenantKey]UserStatus),
	}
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// SetTenantPolicy records a new policy version for one tenant.
func (m *MfaEnforcementPolicy) SetTenantPolicy(tenant string, spec TenantPolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidPolicy
	}
	normalized, err := m.normalizeTenantPolicy(spec)
	if err != nil {
		return err
	}

	rec, ok := m.tenants[tenant]
	if !ok {
		rec = &tenantRecord{exemptions: make(map[string]Exemption)}
		m.tenants[tenant] = rec
	}
	rec.version++
	rec.policy = normalized
	rec.history = append(rec.history, PolicyVersionInfo{
		Version:     rec.version,
		Required:    normalized.Required,
		GracePeriod: normalized.GracePeriod,
		SetAt:       m.now,
	})
	if excess := len(rec.history) - m.cfg.MaxPolicyVersions; excess > 0 {
		rec.history = append([]PolicyVersionInfo(nil), rec.history[excess:]...)
	}
	return nil
}

func (m *MfaEnforcementPolicy) normalizeTenantPolicy(spec TenantPolicy) (TenantPolicy, error) {
	if spec.GracePeriod < 0 {
		return TenantPolicy{}, ErrInvalidPolicy
	}
	if spec.GracePeriod == 0 {
		spec.GracePeriod = m.cfg.DefaultGracePeriod
	}

	roles := make([]string, 0, len(spec.RequiredRoles))
	seen := make(map[string]struct{}, len(spec.RequiredRoles))
	for _, role := range spec.RequiredRoles {
		role = strings.TrimSpace(role)
		if role == "" {
			return TenantPolicy{}, ErrInvalidPolicy
		}
		if _, ok := seen[role]; ok {
			return TenantPolicy{}, ErrInvalidPolicy
		}
		seen[role] = struct{}{}
		roles = append(roles, role)
	}
	spec.RequiredRoles = roles
	return spec, nil
}

// PolicyHistory lists the retained policy versions of one tenant.
func (m *MfaEnforcementPolicy) PolicyHistory(tenant string) []PolicyVersionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.tenants[tenant]
	if !ok {
		return nil
	}
	return append([]PolicyVersionInfo(nil), rec.history...)
}

// EnrollFactor adds one authentication factor to a user.
func (m *MfaEnforcementPolicy) EnrollFactor(userID, factorID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(userID) == "" || strings.TrimSpace(factorID) == "" {
		return ErrInvalidFactor
	}
	factors, ok := m.factors[userID]
	if !ok {
		factors = make(map[string]bool)
		m.factors[userID] = factors
	}
	if factors[factorID] {
		return nil
	}
	factors[factorID] = true

	// A successful enrollment consumes any outstanding grace. Keeping the
	// marker prevents a later factor removal from restarting that grace clock.
	for key, record := range m.grace {
		if key.userID == userID {
			record.consumed = true
			m.grace[key] = record
		}
	}
	return nil
}

// RemoveFactor removes one authentication factor from a user.
func (m *MfaEnforcementPolicy) RemoveFactor(userID, factorID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(userID) == "" || strings.TrimSpace(factorID) == "" {
		return ErrInvalidFactor
	}
	factors, ok := m.factors[userID]
	if !ok || !factors[factorID] {
		return ErrFactorNotFound
	}
	delete(factors, factorID)
	if len(factors) == 0 {
		delete(m.factors, userID)
	}
	return nil
}

// Factors lists the registered factors of one user.
func (m *MfaEnforcementPolicy) Factors(userID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	factors, ok := m.factors[userID]
	if !ok || len(factors) == 0 {
		return nil
	}
	result := make([]string, 0, len(factors))
	for factor := range factors {
		result = append(result, factor)
	}
	sort.Strings(result)
	return result
}

// EvaluateLogin decides the enforcement state of one login.
func (m *MfaEnforcementPolicy) EvaluateLogin(attempt LoginAttempt) (MfaDecision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(attempt.LoginID) == "" ||
		strings.TrimSpace(attempt.TenantID) == "" ||
		strings.TrimSpace(attempt.UserID) == "" ||
		strings.TrimSpace(attempt.Role) == "" {
		return MfaDecision{}, ErrInvalidLogin
	}
	rec, ok := m.tenants[attempt.TenantID]
	if !ok {
		return MfaDecision{}, ErrUnknownTenant
	}

	decision := MfaDecision{
		LoginID:       attempt.LoginID,
		TenantID:      attempt.TenantID,
		UserID:        attempt.UserID,
		PolicyVersion: rec.version,
	}
	factorCount := len(m.factors[attempt.UserID])

	if !rec.policy.Required {
		decision.State = MfaNotRequired
		decision.Reason = MfaReasonOptional
		m.rememberDecision(attempt, decision, factorCount)
		return decision, nil
	}
	if len(rec.policy.RequiredRoles) > 0 {
		role := strings.TrimSpace(attempt.Role)
		if !containsString(rec.policy.RequiredRoles, role) {
			decision.State = MfaNotRequired
			decision.Reason = MfaReasonRole
			m.rememberDecision(attempt, decision, factorCount)
			return decision, nil
		}
	}
	if factorCount > 0 {
		decision.State = MfaSatisfied
		decision.Reason = MfaReasonEnrolled
		m.rememberDecision(attempt, decision, factorCount)
		return decision, nil
	}

	if exemption, ok := rec.exemptions[attempt.UserID]; ok {
		if m.now.Before(exemption.ExpiresAt) {
			decision.State = MfaExempt
			decision.Reason = MfaReasonExempt
			decision.ExemptUntil = exemption.ExpiresAt
			m.rememberDecision(attempt, decision, factorCount)
			return decision, nil
		}
		delete(rec.exemptions, attempt.UserID)
	}

	key := userTenantKey{userID: attempt.UserID, tenantID: attempt.TenantID}
	grace, exists := m.grace[key]
	if !exists {
		grace = graceRecord{until: m.now.Add(rec.policy.GracePeriod)}
		m.grace[key] = grace
	}
	if !grace.consumed && m.now.Before(grace.until) {
		decision.State = MfaGrace
		decision.Reason = MfaReasonGrace
		decision.GraceUntil = grace.until
		m.rememberDecision(attempt, decision, factorCount)
		return decision, nil
	}

	decision.State = MfaEnroll
	decision.Reason = MfaReasonGraceExpired
	m.rememberDecision(attempt, decision, factorCount)
	return decision, nil
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func (m *MfaEnforcementPolicy) rememberDecision(attempt LoginAttempt, decision MfaDecision, factorCount int) {
	m.lastState[userTenantKey{userID: attempt.UserID, tenantID: attempt.TenantID}] = UserStatus{
		UserID:      attempt.UserID,
		TenantID:    attempt.TenantID,
		State:       decision.State,
		Factors:     factorCount,
		GraceUntil:  decision.GraceUntil,
		ExemptUntil: decision.ExemptUntil,
	}
}

// GrantExemption grants one temporary enforcement bypass.
func (m *MfaEnforcementPolicy) GrantExemption(userID, tenant, reason string, ttl time.Duration) (Exemption, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(userID) == "" || strings.TrimSpace(reason) == "" || ttl <= 0 {
		return Exemption{}, ErrInvalidExemption
	}
	rec, ok := m.tenants[tenant]
	if !ok {
		return Exemption{}, ErrUnknownTenant
	}

	active := 0
	for existingUser, exemption := range rec.exemptions {
		if !m.now.Before(exemption.ExpiresAt) {
			delete(rec.exemptions, existingUser)
			continue
		}
		active++
	}
	if _, refreshing := rec.exemptions[userID]; !refreshing && active >= m.cfg.MaxExemptionsPerTenant {
		return Exemption{}, ErrExemptionLimit
	}

	exemption := Exemption{
		UserID:    userID,
		TenantID:  tenant,
		Reason:    reason,
		GrantedAt: m.now,
		ExpiresAt: m.now.Add(ttl),
	}
	rec.exemptions[userID] = exemption
	return exemption, nil
}

// RevokeExemption removes one temporary enforcement bypass.
func (m *MfaEnforcementPolicy) RevokeExemption(userID, tenant string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(userID) == "" {
		return ErrInvalidExemption
	}
	rec, ok := m.tenants[tenant]
	if !ok {
		return ErrUnknownTenant
	}
	if _, ok := rec.exemptions[userID]; !ok {
		return ErrNoExemption
	}
	delete(rec.exemptions, userID)
	return nil
}

// Status reports the last evaluation state of one user.
func (m *MfaEnforcementPolicy) Status(userID, tenant string) (UserStatus, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	status, ok := m.lastState[userTenantKey{userID: userID, tenantID: tenant}]
	return status, ok
}

// Stats counts the users currently in each state of one tenant.
func (m *MfaEnforcementPolicy) Stats(tenant string) TenantStats {
	m.mu.Lock()
	defer m.mu.Unlock()

	var stats TenantStats
	for key, status := range m.lastState {
		if key.tenantID != tenant {
			continue
		}
		switch status.State {
		case MfaEnroll:
			stats.Enforced++
		case MfaGrace:
			stats.Graced++
		case MfaSatisfied:
			stats.Satisfied++
		case MfaExempt:
			stats.Exempt++
		}
	}
	return stats
}

type snapshotPayload struct {
	Format   int                 `json:"format"`
	Config   PolicyConfig        `json:"config"`
	Tenants  []snapshotTenant    `json:"tenants"`
	Factors  map[string][]string `json:"factors,omitempty"`
	Grace    []snapshotGrace     `json:"grace,omitempty"`
	Statuses []UserStatus        `json:"statuses,omitempty"`
}

type snapshotTenant struct {
	TenantID   string
	Policy     TenantPolicy
	Version    int
	History    []PolicyVersionInfo
	Exemptions []Exemption
}

type snapshotGrace struct {
	UserID   string
	TenantID string
	Until    time.Time
	Consumed bool
}

// Snapshot exports policies, factors, grace deadlines and exemptions.
func (m *MfaEnforcementPolicy) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	payload := snapshotPayload{
		Format:  snapshotFormatVersion,
		Config:  m.cfg,
		Factors: make(map[string][]string, len(m.factors)),
	}

	tenantNames := make([]string, 0, len(m.tenants))
	for tenant := range m.tenants {
		tenantNames = append(tenantNames, tenant)
	}
	sort.Strings(tenantNames)
	for _, tenant := range tenantNames {
		rec := m.tenants[tenant]
		exemptionUsers := make([]string, 0, len(rec.exemptions))
		for userID := range rec.exemptions {
			exemptionUsers = append(exemptionUsers, userID)
		}
		sort.Strings(exemptionUsers)
		exemptions := make([]Exemption, 0, len(exemptionUsers))
		for _, userID := range exemptionUsers {
			exemptions = append(exemptions, rec.exemptions[userID])
		}
		payload.Tenants = append(payload.Tenants, snapshotTenant{
			TenantID:   tenant,
			Policy:     cloneTenantPolicy(rec.policy),
			Version:    rec.version,
			History:    append([]PolicyVersionInfo(nil), rec.history...),
			Exemptions: exemptions,
		})
	}

	for userID, factorSet := range m.factors {
		factors := make([]string, 0, len(factorSet))
		for factor := range factorSet {
			factors = append(factors, factor)
		}
		sort.Strings(factors)
		payload.Factors[userID] = factors
	}

	graceKeys := make([]userTenantKey, 0, len(m.grace))
	for key := range m.grace {
		graceKeys = append(graceKeys, key)
	}
	sort.Slice(graceKeys, func(i, j int) bool {
		if graceKeys[i].userID != graceKeys[j].userID {
			return graceKeys[i].userID < graceKeys[j].userID
		}
		return graceKeys[i].tenantID < graceKeys[j].tenantID
	})
	for _, key := range graceKeys {
		record := m.grace[key]
		payload.Grace = append(payload.Grace, snapshotGrace{
			UserID:   key.userID,
			TenantID: key.tenantID,
			Until:    record.until,
			Consumed: record.consumed,
		})
	}

	statusKeys := make([]userTenantKey, 0, len(m.lastState))
	for key := range m.lastState {
		statusKeys = append(statusKeys, key)
	}
	sort.Slice(statusKeys, func(i, j int) bool {
		if statusKeys[i].tenantID != statusKeys[j].tenantID {
			return statusKeys[i].tenantID < statusKeys[j].tenantID
		}
		return statusKeys[i].userID < statusKeys[j].userID
	})
	for _, key := range statusKeys {
		payload.Statuses = append(payload.Statuses, m.lastState[key])
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(data) > m.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

func cloneTenantPolicy(policy TenantPolicy) TenantPolicy {
	policy.RequiredRoles = append([]string(nil), policy.RequiredRoles...)
	return policy
}

// Restore replaces the policy state from a snapshot payload.
func (m *MfaEnforcementPolicy) Restore(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(data) > m.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Format != snapshotFormatVersion {
		return ErrBadSnapshot
	}
	if payload.Config.MaxExemptionsPerTenant <= 0 ||
		payload.Config.MaxPolicyVersions <= 0 ||
		payload.Config.DefaultGracePeriod <= 0 ||
		payload.Config.SnapshotLimit <= 0 {
		return ErrBadSnapshot
	}
	cfg := normalizePolicyConfig(payload.Config)

	tenants := make(map[string]*tenantRecord, len(payload.Tenants))
	for _, source := range payload.Tenants {
		if strings.TrimSpace(source.TenantID) == "" || source.Version <= 0 {
			return ErrBadSnapshot
		}
		if _, exists := tenants[source.TenantID]; exists {
			return ErrBadSnapshot
		}
		policy, err := m.validateSnapshotPolicy(source.Policy, cfg)
		if err != nil {
			return ErrBadSnapshot
		}
		if len(source.History) == 0 || len(source.History) > cfg.MaxPolicyVersions {
			return ErrBadSnapshot
		}
		previousVersion := 0
		for _, version := range source.History {
			if version.Version <= previousVersion || version.Version > source.Version || version.GracePeriod <= 0 {
				return ErrBadSnapshot
			}
			previousVersion = version.Version
		}
		latest := source.History[len(source.History)-1]
		if latest.Version != source.Version ||
			latest.Required != policy.Required ||
			latest.GracePeriod != policy.GracePeriod {
			return ErrBadSnapshot
		}

		exemptions := make(map[string]Exemption, len(source.Exemptions))
		activeExemptions := 0
		for _, exemption := range source.Exemptions {
			if strings.TrimSpace(exemption.UserID) == "" ||
				strings.TrimSpace(exemption.Reason) == "" ||
				exemption.TenantID != source.TenantID ||
				!exemption.ExpiresAt.After(exemption.GrantedAt) {
				return ErrBadSnapshot
			}
			if _, exists := exemptions[exemption.UserID]; exists {
				return ErrBadSnapshot
			}
			exemptions[exemption.UserID] = exemption
			if m.now.Before(exemption.ExpiresAt) {
				activeExemptions++
			}
		}
		if activeExemptions > cfg.MaxExemptionsPerTenant {
			return ErrBadSnapshot
		}
		tenants[source.TenantID] = &tenantRecord{
			policy:     policy,
			version:    source.Version,
			history:    append([]PolicyVersionInfo(nil), source.History...),
			exemptions: exemptions,
		}
	}

	factors := make(map[string]map[string]bool, len(payload.Factors))
	for userID, sourceFactors := range payload.Factors {
		if strings.TrimSpace(userID) == "" {
			return ErrBadSnapshot
		}
		factorSet := make(map[string]bool, len(sourceFactors))
		for _, factor := range sourceFactors {
			if strings.TrimSpace(factor) == "" || factorSet[factor] {
				return ErrBadSnapshot
			}
			factorSet[factor] = true
		}
		if len(factorSet) > 0 {
			factors[userID] = factorSet
		}
	}

	grace := make(map[userTenantKey]graceRecord, len(payload.Grace))
	for _, source := range payload.Grace {
		if strings.TrimSpace(source.UserID) == "" || strings.TrimSpace(source.TenantID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := tenants[source.TenantID]; !exists {
			return ErrBadSnapshot
		}
		key := userTenantKey{userID: source.UserID, tenantID: source.TenantID}
		if _, exists := grace[key]; exists {
			return ErrBadSnapshot
		}
		grace[key] = graceRecord{until: source.Until, consumed: source.Consumed}
	}

	lastState := make(map[userTenantKey]UserStatus, len(payload.Statuses))
	for _, status := range payload.Statuses {
		if strings.TrimSpace(status.UserID) == "" || strings.TrimSpace(status.TenantID) == "" || status.Factors < 0 {
			return ErrBadSnapshot
		}
		if _, exists := tenants[status.TenantID]; !exists || !validState(status.State) {
			return ErrBadSnapshot
		}
		key := userTenantKey{userID: status.UserID, tenantID: status.TenantID}
		if _, exists := lastState[key]; exists {
			return ErrBadSnapshot
		}
		lastState[key] = status
	}

	m.cfg = cfg
	m.tenants = tenants
	m.factors = factors
	m.grace = grace
	m.lastState = lastState
	return nil
}

func (m *MfaEnforcementPolicy) validateSnapshotPolicy(spec TenantPolicy, cfg PolicyConfig) (TenantPolicy, error) {
	if spec.GracePeriod <= 0 {
		return TenantPolicy{}, ErrInvalidPolicy
	}
	policy, err := m.normalizeTenantPolicy(spec)
	if err != nil || policy.GracePeriod != spec.GracePeriod {
		return TenantPolicy{}, ErrInvalidPolicy
	}
	return policy, nil
}

func validState(state string) bool {
	switch state {
	case MfaNotRequired, MfaExempt, MfaGrace, MfaEnroll, MfaSatisfied:
		return true
	default:
		return false
	}
}
