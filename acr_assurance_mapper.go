package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidIssuer    = errors.New("invalid issuer specification")
	ErrDuplicateIssuer  = errors.New("duplicate issuer")
	ErrIssuerLimit      = errors.New("issuer limit reached")
	ErrInvalidMapping   = errors.New("invalid assurance mapping")
	ErrMappingLimit     = errors.New("mapping limit reached")
	ErrUnknownIssuer    = errors.New("unknown issuer")
	ErrInvalidRequest   = errors.New("invalid authentication request")
	ErrUnknownACR       = errors.New("unknown authentication context")
	ErrDuplicateRequest = errors.New("duplicate request id")
	ErrRequestLimit     = errors.New("issuer request limit reached")
	ErrTicketNotFound   = errors.New("request ticket not found")
	ErrNoAuthMethod     = errors.New("no authentication method")
	ErrUnknownMethod    = errors.New("unknown authentication method")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge = errors.New("snapshot exceeds size limit")
)

// AssuranceLevel is the local ordering of identity assurance.
type AssuranceLevel int

// Local assurance levels.
const (
	LevelLow    AssuranceLevel = 1
	LevelMedium AssuranceLevel = 2
	LevelHigh   AssuranceLevel = 3
)

// Authentication methods understood by MethodStrength.
const (
	MethodPassword = "password"
	MethodOTP      = "otp"
	MethodWebAuthn = "webauthn"
)

// Decision states reported by Evaluate.
const (
	AssuranceSatisfied = "satisfied"
	AssuranceReauth    = "reauthenticate"
	AssuranceDenied    = "denied"
)

// Decision reasons reported by Evaluate.
const (
	ReasonLevelInsufficient   = "level_insufficient"
	ReasonMethodsInsufficient = "methods_insufficient"
	ReasonAuthAge             = "auth_age"
	ReasonSubjectMismatch     = "subject_mismatch"
	ReasonIssuerMismatch      = "issuer_mismatch"
	ReasonUnknownACR          = "unknown_acr"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxIssuers           = 8
	DefaultMaxMappingsPerIssuer = 32
	DefaultMaxRequestsPerIssuer = 32
	DefaultMapperSnapshotLimit  = 128 * 1024
)

// MapperConfig carries the limits of the assurance mapper.
type MapperConfig struct {
	MaxIssuers           int
	MaxMappingsPerIssuer int
	MaxRequestsPerIssuer int
	ClockSkew            time.Duration
	SnapshotLimit        int
}

// IssuerSpec declares the authentication context mapping of one issuer.
type IssuerSpec struct {
	Issuer       string
	DefaultLevel AssuranceLevel
	Mappings     map[string]AssuranceLevel
}

// IssuerInfo is the current mapping table of one issuer.
type IssuerInfo struct {
	Issuer       string
	Version      int
	DefaultLevel AssuranceLevel
	Mappings     map[string]AssuranceLevel
}

// AuthRequest asks for one assurance level at one issuer.
type AuthRequest struct {
	RequestID    string
	Issuer       string
	Subject      string
	RequestedACR string
	MaxAuthAge   time.Duration
}

// RequestTicket is an accepted request pinned to one mapping version.
type RequestTicket struct {
	RequestID      string
	Issuer         string
	Subject        string
	RequestedACR   string
	RequestedLevel AssuranceLevel
	MappingVersion int
	AcceptedAt     time.Time
}

// Assertion is the identity assertion presented for one request.
type Assertion struct {
	Issuer   string
	Subject  string
	ACR      string
	AuthTime time.Time
	Methods  []string
}

// AssuranceDecision is the outcome of one evaluation.
type AssuranceDecision struct {
	RequestID      string
	Subject        string
	RequestedLevel AssuranceLevel
	Level          AssuranceLevel
	Version        int
	State          string
	Reason         string
	Satisfied      bool
	Denied         bool
	Reauth         bool
}

// IssuerStats counts the traffic of one issuer.
type IssuerStats struct {
	Requests  int
	Evaluated int
	Satisfied int
	Denied    int
	Reauth    int
}

type issuerRecord struct {
	info IssuerInfo
}

type ticketRecord struct {
	ticket      RequestTicket
	issuer      IssuerInfo
	maxAuthAge  time.Duration
	decision    AssuranceDecision
	hasDecision bool
}

const snapshotFormat = 1

type snapshotTicket struct {
	Ticket      RequestTicket
	Issuer      IssuerInfo
	MaxAuthAge  time.Duration
	Decision    AssuranceDecision
	HasDecision bool
}

type mapperSnapshot struct {
	Format  int
	Issuers map[string]IssuerInfo
	Tickets map[string]snapshotTicket
	Stats   map[string]IssuerStats
}

type restoredState struct {
	issuers map[string]*issuerRecord
	tickets map[string]*ticketRecord
	stats   map[string]*IssuerStats
}

// AcrAssuranceMapper holds issuer mappings, requests and decisions.
type AcrAssuranceMapper struct {
	cfg     MapperConfig
	now     time.Time
	issuers map[string]*issuerRecord
	tickets map[string]*ticketRecord
	stats   map[string]*IssuerStats
	mu      sync.Mutex
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func isValidLevel(level AssuranceLevel) bool {
	return level >= LevelLow && level <= LevelHigh
}

func isValidDefaultLevel(level AssuranceLevel) bool {
	return level == 0 || isValidLevel(level)
}

func cloneMappings(source map[string]AssuranceLevel) map[string]AssuranceLevel {
	clone := make(map[string]AssuranceLevel, len(source))
	for acr, level := range source {
		clone[acr] = level
	}
	return clone
}

func cloneIssuerInfo(info IssuerInfo) IssuerInfo {
	info.Mappings = cloneMappings(info.Mappings)
	return info
}

func validateIssuerSpec(spec IssuerSpec, maxMappings int) error {
	if isBlank(spec.Issuer) || len(spec.Mappings) == 0 || !isValidDefaultLevel(spec.DefaultLevel) {
		return ErrInvalidIssuer
	}
	for acr, level := range spec.Mappings {
		if isBlank(acr) || !isValidLevel(level) {
			return ErrInvalidIssuer
		}
	}
	if len(spec.Mappings) > maxMappings {
		return ErrMappingLimit
	}
	return nil
}

func methodStrength(methods []string) (int, error) {
	if len(methods) == 0 {
		return 0, ErrNoAuthMethod
	}

	strongest := 0
	for _, method := range methods {
		var level int
		switch method {
		case MethodPassword:
			level = int(LevelLow)
		case MethodOTP:
			level = int(LevelMedium)
		case MethodWebAuthn:
			level = int(LevelHigh)
		default:
			return 0, ErrUnknownMethod
		}
		if level > strongest {
			strongest = level
		}
	}
	return strongest, nil
}

func (m *AcrAssuranceMapper) withinMaxAge(authTime, now time.Time, maxAge time.Duration) (bool, error) {
	if maxAge < 0 {
		return false, ErrInvalidRequest
	}
	elapsed := now.Sub(authTime)
	if m.cfg.ClockSkew >= 0 {
		if elapsed <= maxAge {
			return true, nil
		}
		return elapsed-maxAge <= m.cfg.ClockSkew, nil
	}
	return elapsed <= maxAge+m.cfg.ClockSkew, nil
}

func (m *AcrAssuranceMapper) settleDecision(record *ticketRecord, decision AssuranceDecision) AssuranceDecision {
	record.decision = decision
	record.hasDecision = true

	stats := m.stats[record.ticket.Issuer]
	if stats == nil {
		stats = &IssuerStats{}
		m.stats[record.ticket.Issuer] = stats
	}
	stats.Evaluated++
	switch decision.State {
	case AssuranceSatisfied:
		stats.Satisfied++
	case AssuranceDenied:
		stats.Denied++
	case AssuranceReauth:
		stats.Reauth++
	}
	return decision
}

// NewAcrAssuranceMapper builds an empty mapper.
func NewAcrAssuranceMapper(cfg MapperConfig) *AcrAssuranceMapper {
	return &AcrAssuranceMapper{
		cfg:     normalizeMapperConfig(cfg),
		now:     time.Now().UTC(),
		issuers: make(map[string]*issuerRecord),
		tickets: make(map[string]*ticketRecord),
		stats:   make(map[string]*IssuerStats),
	}
}

func normalizeMapperConfig(cfg MapperConfig) MapperConfig {
	if cfg.MaxIssuers <= 0 {
		cfg.MaxIssuers = DefaultMaxIssuers
	}
	if cfg.MaxMappingsPerIssuer <= 0 {
		cfg.MaxMappingsPerIssuer = DefaultMaxMappingsPerIssuer
	}
	if cfg.MaxRequestsPerIssuer <= 0 {
		cfg.MaxRequestsPerIssuer = DefaultMaxRequestsPerIssuer
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultMapperSnapshotLimit
	}
	return cfg
}

// SetNow injects the clock used for request acceptance and auth age checks.
func (m *AcrAssuranceMapper) SetNow(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// RegisterIssuer registers one issuer with its initial mapping table.
func (m *AcrAssuranceMapper) RegisterIssuer(spec IssuerSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateIssuerSpec(spec, m.cfg.MaxMappingsPerIssuer); err != nil {
		return err
	}
	if _, ok := m.issuers[spec.Issuer]; ok {
		return ErrDuplicateIssuer
	}
	if len(m.issuers) >= m.cfg.MaxIssuers {
		return ErrIssuerLimit
	}

	info := IssuerInfo{
		Issuer:       spec.Issuer,
		Version:      1,
		DefaultLevel: spec.DefaultLevel,
		Mappings:     cloneMappings(spec.Mappings),
	}
	m.issuers[spec.Issuer] = &issuerRecord{info: info}
	m.stats[spec.Issuer] = &IssuerStats{}
	return nil
}

// PutMapping inserts or replaces one authentication context mapping.
func (m *AcrAssuranceMapper) PutMapping(issuer, acr string, level AssuranceLevel) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	record, ok := m.issuers[issuer]
	if !ok {
		return ErrUnknownIssuer
	}
	if isBlank(acr) || !isValidLevel(level) {
		return ErrInvalidMapping
	}
	if _, exists := record.info.Mappings[acr]; !exists && len(record.info.Mappings) >= m.cfg.MaxMappingsPerIssuer {
		return ErrMappingLimit
	}

	mappings := cloneMappings(record.info.Mappings)
	mappings[acr] = level
	record.info.Mappings = mappings
	record.info.Version++
	return nil
}

// SetDefaultLevel sets the fallback level of one issuer.
func (m *AcrAssuranceMapper) SetDefaultLevel(issuer string, level AssuranceLevel) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	record, ok := m.issuers[issuer]
	if !ok {
		return ErrUnknownIssuer
	}
	if !isValidLevel(level) {
		return ErrInvalidMapping
	}
	record.info.DefaultLevel = level
	record.info.Version++
	return nil
}

// Mappings reports the current mapping table of one issuer.
func (m *AcrAssuranceMapper) Mappings(issuer string) (IssuerInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	record, ok := m.issuers[issuer]
	if !ok {
		return IssuerInfo{}, false
	}
	return cloneIssuerInfo(record.info), true
}

// AcceptRequest validates and pins one authentication request.
func (m *AcrAssuranceMapper) AcceptRequest(req AuthRequest) (RequestTicket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if isBlank(req.RequestID) || isBlank(req.Issuer) || isBlank(req.Subject) || req.MaxAuthAge < 0 {
		return RequestTicket{}, ErrInvalidRequest
	}
	record, ok := m.issuers[req.Issuer]
	if !ok {
		return RequestTicket{}, ErrUnknownIssuer
	}
	requestedLevel, ok := record.info.Mappings[req.RequestedACR]
	if !ok {
		return RequestTicket{}, ErrUnknownACR
	}
	if _, exists := m.tickets[req.RequestID]; exists {
		return RequestTicket{}, ErrDuplicateRequest
	}
	if m.stats[req.Issuer].Requests >= m.cfg.MaxRequestsPerIssuer {
		return RequestTicket{}, ErrRequestLimit
	}

	ticket := RequestTicket{
		RequestID:      req.RequestID,
		Issuer:         req.Issuer,
		Subject:        req.Subject,
		RequestedACR:   req.RequestedACR,
		RequestedLevel: requestedLevel,
		MappingVersion: record.info.Version,
		AcceptedAt:     m.now,
	}
	m.tickets[req.RequestID] = &ticketRecord{
		ticket:     ticket,
		issuer:     cloneIssuerInfo(record.info),
		maxAuthAge: req.MaxAuthAge,
	}
	m.stats[req.Issuer].Requests++
	return ticket, nil
}

// MethodStrength reports the highest level a single method can support.
func (m *AcrAssuranceMapper) MethodStrength(methods []string) (int, error) {
	return methodStrength(methods)
}

// WithinMaxAge checks an authentication time against the configured skew.
func (m *AcrAssuranceMapper) WithinMaxAge(authTime, now time.Time, maxAge time.Duration) (bool, error) {
	return m.withinMaxAge(authTime, now, maxAge)
}

// Evaluate decides whether one assertion satisfies its request.
func (m *AcrAssuranceMapper) Evaluate(ticketID string, assertion Assertion) (AssuranceDecision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	record, ok := m.tickets[ticketID]
	if !ok {
		return AssuranceDecision{}, ErrTicketNotFound
	}
	if record.hasDecision {
		return record.decision, nil
	}

	decision := AssuranceDecision{
		RequestID:      record.ticket.RequestID,
		Subject:        record.ticket.Subject,
		RequestedLevel: record.ticket.RequestedLevel,
		Version:        record.ticket.MappingVersion,
	}
	deny := func(reason string) AssuranceDecision {
		decision.State = AssuranceDenied
		decision.Reason = reason
		decision.Denied = true
		decision.Satisfied = false
		decision.Reauth = false
		return m.settleDecision(record, decision)
	}

	if assertion.Issuer != record.ticket.Issuer {
		decision.Level = 0
		return deny(ReasonIssuerMismatch), nil
	}
	if assertion.Subject != record.ticket.Subject {
		decision.Level = 0
		return deny(ReasonSubjectMismatch), nil
	}

	level, ok := record.issuer.Mappings[assertion.ACR]
	if !ok {
		if !isValidLevel(record.issuer.DefaultLevel) {
			return deny(ReasonUnknownACR), nil
		}
		level = record.issuer.DefaultLevel
	}
	decision.Level = level

	if level < record.ticket.RequestedLevel {
		return deny(ReasonLevelInsufficient), nil
	}
	strength, err := methodStrength(assertion.Methods)
	if err != nil || strength < int(level) {
		return deny(ReasonMethodsInsufficient), nil
	}
	if record.maxAuthAge > 0 {
		fresh, err := m.withinMaxAge(assertion.AuthTime, m.now, record.maxAuthAge)
		if err != nil {
			return AssuranceDecision{}, err
		}
		if !fresh {
			decision.State = AssuranceReauth
			decision.Reason = ReasonAuthAge
			decision.Reauth = true
			decision.Satisfied = false
			decision.Denied = false
			return m.settleDecision(record, decision), nil
		}
	}

	decision.State = AssuranceSatisfied
	decision.Reason = ""
	decision.Satisfied = true
	decision.Denied = false
	decision.Reauth = false
	return m.settleDecision(record, decision), nil
}

// Explain describes the decision of one evaluated request.
func (m *AcrAssuranceMapper) Explain(ticketID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	record, ok := m.tickets[ticketID]
	if !ok {
		return "", ErrTicketNotFound
	}
	if !record.hasDecision {
		return fmt.Sprintf("request %s has not been evaluated", ticketID), nil
	}
	reason := record.decision.Reason
	if reason == "" {
		reason = "none"
	}
	return fmt.Sprintf("request %s issuer %s subject %s state %s reason %s level %d requested_level %d mapping_version %d",
		record.decision.RequestID,
		record.ticket.Issuer,
		record.decision.Subject,
		record.decision.State,
		reason,
		record.decision.Level,
		record.decision.RequestedLevel,
		record.decision.Version,
	), nil
}

// Stats reports the counters of one issuer.
func (m *AcrAssuranceMapper) Stats(issuer string) (IssuerStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.issuers[issuer]; !ok {
		return IssuerStats{}, ErrUnknownIssuer
	}
	return *m.stats[issuer], nil
}

// Snapshot exports issuers, mappings, requests, decisions and counters.
func (m *AcrAssuranceMapper) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snapshot := mapperSnapshot{
		Format:  snapshotFormat,
		Issuers: make(map[string]IssuerInfo, len(m.issuers)),
		Tickets: make(map[string]snapshotTicket, len(m.tickets)),
		Stats:   make(map[string]IssuerStats, len(m.stats)),
	}
	for issuer, record := range m.issuers {
		snapshot.Issuers[issuer] = cloneIssuerInfo(record.info)
	}
	for ticketID, record := range m.tickets {
		snapshot.Tickets[ticketID] = snapshotTicket{
			Ticket:      record.ticket,
			Issuer:      cloneIssuerInfo(record.issuer),
			MaxAuthAge:  record.maxAuthAge,
			Decision:    record.decision,
			HasDecision: record.hasDecision,
		}
	}
	for issuer, stats := range m.stats {
		snapshot.Stats[issuer] = *stats
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > m.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the mapper state from a snapshot payload.
func (m *AcrAssuranceMapper) Restore(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(data) > m.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}
	var snapshot *mapperSnapshot
	if len(data) == 0 || json.Unmarshal(data, &snapshot) != nil || snapshot == nil {
		return ErrBadSnapshot
	}
	if snapshot.Format != snapshotFormat {
		return ErrBadSnapshot
	}

	restored, err := m.validateSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}
	m.issuers = restored.issuers
	m.tickets = restored.tickets
	m.stats = restored.stats
	return nil
}

func (m *AcrAssuranceMapper) validateSnapshot(snapshot *mapperSnapshot) (restoredState, error) {
	if len(snapshot.Issuers) > m.cfg.MaxIssuers {
		return restoredState{}, ErrBadSnapshot
	}

	issuers := make(map[string]*issuerRecord, len(snapshot.Issuers))
	for issuer, info := range snapshot.Issuers {
		if err := validateIssuerInfo(issuer, info, m.cfg.MaxMappingsPerIssuer); err != nil {
			return restoredState{}, err
		}
		issuers[issuer] = &issuerRecord{info: cloneIssuerInfo(info)}
	}

	tickets := make(map[string]*ticketRecord, len(snapshot.Tickets))
	expectedStats := make(map[string]IssuerStats, len(issuers))
	for issuer := range issuers {
		expectedStats[issuer] = IssuerStats{}
	}

	for ticketID, stored := range snapshot.Tickets {
		ticket := stored.Ticket
		issuer, ok := issuers[ticket.Issuer]
		if !ok || isBlank(ticketID) || ticketID != ticket.RequestID ||
			isBlank(ticket.Issuer) || isBlank(ticket.Subject) || isBlank(ticket.RequestedACR) ||
			ticket.MappingVersion < 1 || stored.MaxAuthAge < 0 {
			return restoredState{}, ErrBadSnapshot
		}
		if err := validateIssuerInfo(stored.Issuer.Issuer, stored.Issuer, m.cfg.MaxMappingsPerIssuer); err != nil {
			return restoredState{}, err
		}
		if stored.Issuer.Issuer != ticket.Issuer || stored.Issuer.Version != ticket.MappingVersion ||
			issuer.info.Version < ticket.MappingVersion {
			return restoredState{}, ErrBadSnapshot
		}
		if stored.Issuer.Version == issuer.info.Version && !sameIssuerInfo(stored.Issuer, issuer.info) {
			return restoredState{}, ErrBadSnapshot
		}
		requestedLevel, ok := stored.Issuer.Mappings[ticket.RequestedACR]
		if !ok || requestedLevel != ticket.RequestedLevel || !isValidLevel(ticket.RequestedLevel) {
			return restoredState{}, ErrBadSnapshot
		}
		if err := validateStoredDecision(stored, ticket); err != nil {
			return restoredState{}, err
		}

		stats := expectedStats[ticket.Issuer]
		stats.Requests++
		if stats.Requests > m.cfg.MaxRequestsPerIssuer {
			return restoredState{}, ErrBadSnapshot
		}
		if stored.HasDecision {
			stats.Evaluated++
			switch stored.Decision.State {
			case AssuranceSatisfied:
				stats.Satisfied++
			case AssuranceDenied:
				stats.Denied++
			case AssuranceReauth:
				stats.Reauth++
			}
		}
		expectedStats[ticket.Issuer] = stats

		tickets[ticketID] = &ticketRecord{
			ticket:      ticket,
			issuer:      cloneIssuerInfo(stored.Issuer),
			maxAuthAge:  stored.MaxAuthAge,
			decision:    stored.Decision,
			hasDecision: stored.HasDecision,
		}
	}

	if len(snapshot.Stats) != len(issuers) {
		return restoredState{}, ErrBadSnapshot
	}
	stats := make(map[string]*IssuerStats, len(issuers))
	for issuer := range issuers {
		stored, ok := snapshot.Stats[issuer]
		if !ok || stored != expectedStats[issuer] {
			return restoredState{}, ErrBadSnapshot
		}
		stats[issuer] = &IssuerStats{
			Requests:  stored.Requests,
			Evaluated: stored.Evaluated,
			Satisfied: stored.Satisfied,
			Denied:    stored.Denied,
			Reauth:    stored.Reauth,
		}
	}

	return restoredState{issuers: issuers, tickets: tickets, stats: stats}, nil
}

func validateIssuerInfo(issuer string, info IssuerInfo, maxMappings int) error {
	if isBlank(issuer) || issuer != info.Issuer || info.Version < 1 || len(info.Mappings) == 0 ||
		!isValidDefaultLevel(info.DefaultLevel) || len(info.Mappings) > maxMappings {
		return ErrBadSnapshot
	}
	for acr, level := range info.Mappings {
		if isBlank(acr) || !isValidLevel(level) {
			return ErrBadSnapshot
		}
	}
	return nil
}

func sameIssuerInfo(left, right IssuerInfo) bool {
	if left.Issuer != right.Issuer || left.Version != right.Version || left.DefaultLevel != right.DefaultLevel ||
		len(left.Mappings) != len(right.Mappings) {
		return false
	}
	for acr, level := range left.Mappings {
		if right.Mappings[acr] != level {
			return false
		}
	}
	return true
}

func validateStoredDecision(stored snapshotTicket, ticket RequestTicket) error {
	decision := stored.Decision
	if !stored.HasDecision {
		if decision != (AssuranceDecision{}) {
			return ErrBadSnapshot
		}
		return nil
	}
	if decision.RequestID != ticket.RequestID || decision.Subject != ticket.Subject ||
		decision.RequestedLevel != ticket.RequestedLevel || decision.Version != ticket.MappingVersion {
		return ErrBadSnapshot
	}

	switch decision.State {
	case AssuranceSatisfied:
		if !decision.Satisfied || decision.Denied || decision.Reauth || decision.Reason != "" ||
			!isValidLevel(decision.Level) || decision.Level < ticket.RequestedLevel {
			return ErrBadSnapshot
		}
	case AssuranceDenied:
		if decision.Satisfied || !decision.Denied || decision.Reauth {
			return ErrBadSnapshot
		}
		switch decision.Reason {
		case ReasonLevelInsufficient, ReasonMethodsInsufficient, ReasonSubjectMismatch, ReasonIssuerMismatch, ReasonUnknownACR:
		default:
			return ErrBadSnapshot
		}
		if decision.Level != 0 && !isValidLevel(decision.Level) {
			return ErrBadSnapshot
		}
	case AssuranceReauth:
		if decision.Satisfied || decision.Denied || !decision.Reauth || decision.Reason != ReasonAuthAge ||
			!isValidLevel(decision.Level) || decision.Level < ticket.RequestedLevel {
			return ErrBadSnapshot
		}
	default:
		return ErrBadSnapshot
	}
	return nil
}
