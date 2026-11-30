package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPolicy     = errors.New("invalid client claim policy")
	ErrStalePolicy       = errors.New("policy version not newer than current")
	ErrClientLimit       = errors.New("client registration limit reached")
	ErrUnknownClient     = errors.New("unknown client")
	ErrUnknownScope      = errors.New("unknown scope")
	ErrUnknownClaim      = errors.New("unknown claim")
	ErrInvalidRequest    = errors.New("invalid claim request")
	ErrDuplicateRequest  = errors.New("duplicate request id")
	ErrClaimLimit        = errors.New("claim limit reached")
	ErrInvalidConsent    = errors.New("invalid consent record")
	ErrDuplicateConsent  = errors.New("duplicate consent id")
	ErrClaimNotRequested = errors.New("claim not requested")
	ErrReleaseDenied     = errors.New("release denied")
	ErrRequestNotFound   = errors.New("request not found")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds size limit")
)

// Claim targets split a release between the identity token and userinfo.
const (
	ClaimTargetIDToken  = "id_token"
	ClaimTargetUserInfo = "userinfo"
)

// Basis records which part of the request carried a claim.
const (
	ClaimBasisScope   = "scope"
	ClaimBasisRequest = "request"
	ClaimBasisBoth    = "scope+request"
)

// Request states reported by RequestState.
const (
	RequestAccepted = "accepted"
	RequestPlanned  = "planned"
	RequestReleased = "released"
	RequestDenied   = "denied"
)

// Plan reasons reported by ReleasePlan.
const (
	ReasonEssentialConsent = "essential_consent_missing"
	ReasonOptionalOmitted  = "optional_omitted"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxClients           = 16
	DefaultMaxClaimsPerClient   = 32
	DefaultMaxClaimsPerRequest  = 12
	DefaultConsentTTL           = 24 * time.Hour
	DefaultPlannerSnapshotLimit = 256 * 1024
)

// PlannerConfig carries the limits of the release ledger.
type PlannerConfig struct {
	MaxClients          int
	MaxClaimsPerClient  int
	MaxClaimsPerRequest int
	ConsentTTL          time.Duration
	SnapshotLimit       int
}

// ClaimSpec declares one claim a client may receive.
type ClaimSpec struct {
	Name         string
	Target       string
	Essential    bool
	NeedsConsent bool
}

// ClientPolicySpec is the registered release policy of one client.
type ClientPolicySpec struct {
	ClientID string
	Version  int
	Policies []ClaimSpec
	Scopes   map[string][]string
}

// ClaimRequest asks for a claim release for one subject.
type ClaimRequest struct {
	RequestID string
	ClientID  string
	Subject   string
	Scopes    []string
	Claims    []string
}

// RequestTicket is the accepted request pinned to one policy version.
type RequestTicket struct {
	RequestID     string
	ClientID      string
	Subject       string
	PolicyVersion int
	AcceptedAt    time.Time
	State         string
}

// ConsentRecord is one user consent for a set of claims.
type ConsentRecord struct {
	ConsentID string
	ClientID  string
	Subject   string
	Claims    []string
	GrantedAt time.Time
	ExpiresAt time.Time
}

// ClaimDecision explains the outcome for one claim.
type ClaimDecision struct {
	Name      string
	Target    string
	Essential bool
	Basis     string
	Granted   bool
	Reason    string
}

// ReleasePlan is the split of granted claims between the two endpoints.
type ReleasePlan struct {
	RequestID     string
	ClientID      string
	Subject       string
	Pairwise      string
	PolicyVersion int
	IDToken       []ClaimDecision
	UserInfo      []ClaimDecision
	Omitted       []string
	Denied        bool
	Reason        string
}

// ReleaseResult reports one completed release.
type ReleaseResult struct {
	RequestID string
	Released  int
	Replayed  bool
	At        time.Time
}

type ticketRecord struct {
	ticket    RequestTicket
	policy    ClientPolicySpec
	request   ClaimRequest
	state     string
	plan      ReleasePlan
	decisions map[string]ClaimDecision
	hasPlan   bool
	result    ReleaseResult
	released  bool
}

type pairKey struct {
	clientID string
	subject  string
}

// ClaimReleasePlanner holds client policies, consents and accepted requests.
type ClaimReleasePlanner struct {
	cfg      PlannerConfig
	now      time.Time
	policies map[string]ClientPolicySpec
	consents map[string]ConsentRecord
	tickets  map[string]*ticketRecord
	pairwise map[pairKey]string
	reverse  map[string]pairKey
	mu       sync.Mutex
}

// NewClaimReleasePlanner builds an empty planner.
func NewClaimReleasePlanner(cfg PlannerConfig) *ClaimReleasePlanner {
	return &ClaimReleasePlanner{
		cfg:      normalizePlannerConfig(cfg),
		now:      time.Now(),
		policies: make(map[string]ClientPolicySpec),
		consents: make(map[string]ConsentRecord),
		tickets:  make(map[string]*ticketRecord),
		pairwise: make(map[pairKey]string),
		reverse:  make(map[string]pairKey),
	}
}

func normalizePlannerConfig(cfg PlannerConfig) PlannerConfig {
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = DefaultMaxClients
	}
	if cfg.MaxClaimsPerClient <= 0 {
		cfg.MaxClaimsPerClient = DefaultMaxClaimsPerClient
	}
	if cfg.MaxClaimsPerRequest <= 0 {
		cfg.MaxClaimsPerRequest = DefaultMaxClaimsPerRequest
	}
	if cfg.ConsentTTL <= 0 {
		cfg.ConsentTTL = DefaultConsentTTL
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultPlannerSnapshotLimit
	}
	return cfg
}

// SetNow injects the clock used for acceptance, consent expiry and release.
func (p *ClaimReleasePlanner) SetNow(now time.Time) {
	p.mu.Lock()
	p.now = now
	p.mu.Unlock()
}

// RegisterClientPolicy registers or replaces one client policy.
func (p *ClaimReleasePlanner) RegisterClientPolicy(spec ClientPolicySpec) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	normalized, err := validateClientPolicy(spec, p.cfg)
	if err != nil {
		return err
	}

	if current, ok := p.policies[normalized.ClientID]; ok {
		if normalized.Version <= current.Version {
			return ErrStalePolicy
		}
	} else if len(p.policies) >= p.cfg.MaxClients {
		return ErrClientLimit
	}

	p.policies[normalized.ClientID] = normalized
	return nil
}

// ClientPolicy reports the currently registered policy of one client.
func (p *ClaimReleasePlanner) ClientPolicy(clientID string) (ClientPolicySpec, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	spec, ok := p.policies[clientID]
	if !ok {
		return ClientPolicySpec{}, false
	}
	return clonePolicy(spec), true
}

// AcceptRequest validates and pins one claim request.
func (p *ClaimReleasePlanner) AcceptRequest(req ClaimRequest) (RequestTicket, error) {
	if strings.TrimSpace(req.RequestID) == "" || strings.TrimSpace(req.Subject) == "" {
		return RequestTicket{}, ErrInvalidRequest
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.tickets[req.RequestID]; exists {
		return RequestTicket{}, ErrDuplicateRequest
	}

	policy, ok := p.policies[req.ClientID]
	if !ok {
		return RequestTicket{}, ErrUnknownClient
	}
	if len(req.Scopes) == 0 && len(req.Claims) == 0 {
		return RequestTicket{}, ErrInvalidRequest
	}

	scopeClaims, err := claimsFromScopes(policy, req.Scopes)
	if err != nil {
		return RequestTicket{}, err
	}
	directClaims, err := claimsFromRequest(policy, req.Claims)
	if err != nil {
		return RequestTicket{}, err
	}

	requested := make(map[string]struct{}, len(scopeClaims)+len(directClaims))
	for name := range scopeClaims {
		requested[name] = struct{}{}
	}
	for name := range directClaims {
		requested[name] = struct{}{}
	}
	if len(requested) > p.cfg.MaxClaimsPerRequest {
		return RequestTicket{}, ErrClaimLimit
	}

	ticket := RequestTicket{
		RequestID:     req.RequestID,
		ClientID:      req.ClientID,
		Subject:       req.Subject,
		PolicyVersion: policy.Version,
		AcceptedAt:    p.now,
		State:         RequestAccepted,
	}
	p.tickets[req.RequestID] = &ticketRecord{
		ticket:  ticket,
		policy:  clonePolicy(policy),
		request: cloneRequest(req),
		state:   RequestAccepted,
	}
	return ticket, nil
}

// RecordConsent stores one user consent record.
func (p *ClaimReleasePlanner) RecordConsent(rec ConsentRecord) error {
	if strings.TrimSpace(rec.ConsentID) == "" || strings.TrimSpace(rec.Subject) == "" || len(rec.Claims) == 0 {
		return ErrInvalidConsent
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.consents[rec.ConsentID]; exists {
		return ErrDuplicateConsent
	}
	policy, ok := p.policies[rec.ClientID]
	if !ok {
		return ErrUnknownClient
	}

	claims, err := consentClaims(policy, rec.Claims)
	if err != nil {
		return err
	}

	normalized := rec
	normalized.Claims = claims
	if normalized.ExpiresAt.IsZero() {
		normalized.ExpiresAt = normalized.GrantedAt.Add(p.cfg.ConsentTTL)
	}
	if !normalized.ExpiresAt.After(normalized.GrantedAt) {
		return ErrInvalidConsent
	}

	p.consents[normalized.ConsentID] = cloneConsent(normalized)
	return nil
}

// Plan builds and freezes the release plan of one request.
func (p *ClaimReleasePlanner) Plan(ticketID string) (ReleasePlan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	record, ok := p.tickets[ticketID]
	if !ok {
		return ReleasePlan{}, ErrRequestNotFound
	}
	if err := p.ensurePlanLocked(record); err != nil {
		return ReleasePlan{}, err
	}
	return clonePlan(record.plan), nil
}

// Explain reports the decision for a single claim of one request.
func (p *ClaimReleasePlanner) Explain(ticketID, claim string) (ClaimDecision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	record, ok := p.tickets[ticketID]
	if !ok {
		return ClaimDecision{}, ErrRequestNotFound
	}
	if !requestIncludesClaim(record, claim) {
		return ClaimDecision{}, ErrClaimNotRequested
	}
	if err := p.ensurePlanLocked(record); err != nil {
		return ClaimDecision{}, err
	}
	decision, ok := record.decisions[claim]
	if !ok {
		return ClaimDecision{}, ErrClaimNotRequested
	}
	return decision, nil
}

// Release performs the release of one planned request.
func (p *ClaimReleasePlanner) Release(ticketID string) (ReleaseResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	record, ok := p.tickets[ticketID]
	if !ok {
		return ReleaseResult{}, ErrRequestNotFound
	}
	if record.released {
		result := record.result
		result.Replayed = true
		return result, nil
	}
	if err := p.ensurePlanLocked(record); err != nil {
		return ReleaseResult{}, err
	}
	if record.plan.Denied {
		record.state = RequestDenied
		record.ticket.State = RequestDenied
		return ReleaseResult{}, ErrReleaseDenied
	}

	result := ReleaseResult{
		RequestID: ticketID,
		Released:  len(record.plan.IDToken) + len(record.plan.UserInfo),
		At:        p.now,
	}
	record.result = result
	record.released = true
	record.state = RequestReleased
	record.ticket.State = RequestReleased
	return result, nil
}

// RequestState reports the current state of one request.
func (p *ClaimReleasePlanner) RequestState(ticketID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	record, ok := p.tickets[ticketID]
	if !ok {
		return "", false
	}
	return record.state, true
}

// PurgeClient removes every record belonging to one client.
func (p *ClaimReleasePlanner) PurgeClient(clientID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	removed := 0
	for id, record := range p.tickets {
		if record.ticket.ClientID == clientID {
			delete(p.tickets, id)
			removed++
		}
	}
	delete(p.policies, clientID)
	for id, consent := range p.consents {
		if consent.ClientID == clientID {
			delete(p.consents, id)
		}
	}
	for key, pairwise := range p.pairwise {
		if key.clientID == clientID {
			delete(p.pairwise, key)
			delete(p.reverse, pairwise)
		}
	}
	return removed
}

// PairwiseSubject derives the per-client subject identifier.
func (p *ClaimReleasePlanner) PairwiseSubject(clientID, subject string) (string, error) {
	if strings.TrimSpace(clientID) == "" || strings.TrimSpace(subject) == "" {
		return "", ErrInvalidRequest
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.policies[clientID]; !ok {
		return "", ErrUnknownClient
	}
	return p.pairwiseSubjectLocked(clientID, subject)
}

// InternalSubject resolves an audited pairwise identifier back to the subject.
func (p *ClaimReleasePlanner) InternalSubject(pairwise string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key, ok := p.reverse[pairwise]
	if !ok {
		return "", false
	}
	return key.subject, true
}

// Snapshot exports policies, consents, requests and release results.
func (p *ClaimReleasePlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	snapshot := plannerSnapshot{
		Version:  snapshotFormatVersion,
		Config:   p.cfg,
		Policies: make(map[string]ClientPolicySpec, len(p.policies)),
		Consents: make(map[string]ConsentRecord, len(p.consents)),
		Tickets:  make(map[string]ticketSnapshot, len(p.tickets)),
		Pairwise: make([]pairwiseSnapshot, 0, len(p.pairwise)),
	}
	for id, policy := range p.policies {
		snapshot.Policies[id] = clonePolicy(policy)
	}
	for id, consent := range p.consents {
		snapshot.Consents[id] = cloneConsent(consent)
	}
	for id, record := range p.tickets {
		snapshot.Tickets[id] = snapshotTicketLocked(record)
	}
	for key, pairwise := range p.pairwise {
		snapshot.Pairwise = append(snapshot.Pairwise, pairwiseSnapshot{
			Pairwise: pairwise,
			ClientID: key.clientID,
			Subject:  key.subject,
		})
	}
	sort.Slice(snapshot.Pairwise, func(i, j int) bool {
		if snapshot.Pairwise[i].ClientID != snapshot.Pairwise[j].ClientID {
			return snapshot.Pairwise[i].ClientID < snapshot.Pairwise[j].ClientID
		}
		return snapshot.Pairwise[i].Subject < snapshot.Pairwise[j].Subject
	})

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	if len(data) > p.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the planner state from a snapshot payload.
func (p *ClaimReleasePlanner) Restore(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(data) > p.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}

	var snapshot plannerSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Version != snapshotFormatVersion {
		return ErrBadSnapshot
	}
	cfg := normalizePlannerConfig(snapshot.Config)
	if len(data) > cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}
	if len(snapshot.Policies) > cfg.MaxClients {
		return ErrBadSnapshot
	}

	policies := make(map[string]ClientPolicySpec, len(snapshot.Policies))
	for id, spec := range snapshot.Policies {
		normalized, err := validateClientPolicy(spec, cfg)
		if err != nil || normalized.ClientID != id {
			return ErrBadSnapshot
		}
		policies[id] = normalized
	}

	consents := make(map[string]ConsentRecord, len(snapshot.Consents))
	for id, consent := range snapshot.Consents {
		if err := validateRestoredConsent(id, consent); err != nil {
			return ErrBadSnapshot
		}
		if _, ok := policies[consent.ClientID]; !ok {
			return ErrBadSnapshot
		}
		consents[id] = cloneConsent(consent)
	}

	tickets := make(map[string]*ticketRecord, len(snapshot.Tickets))
	for id, saved := range snapshot.Tickets {
		record, err := restoreTicket(id, saved, cfg)
		if err != nil {
			return ErrBadSnapshot
		}
		if _, ok := policies[record.ticket.ClientID]; !ok {
			return ErrBadSnapshot
		}
		tickets[id] = record
	}

	pairwise := make(map[pairKey]string, len(snapshot.Pairwise))
	reverse := make(map[string]pairKey, len(snapshot.Pairwise))
	for _, entry := range snapshot.Pairwise {
		if strings.TrimSpace(entry.Pairwise) == "" || strings.TrimSpace(entry.ClientID) == "" || strings.TrimSpace(entry.Subject) == "" {
			return ErrBadSnapshot
		}
		if _, ok := policies[entry.ClientID]; !ok {
			return ErrBadSnapshot
		}
		key := pairKey{clientID: entry.ClientID, subject: entry.Subject}
		if _, exists := pairwise[key]; exists {
			return ErrBadSnapshot
		}
		if _, exists := reverse[entry.Pairwise]; exists {
			return ErrBadSnapshot
		}
		pairwise[key] = entry.Pairwise
		reverse[entry.Pairwise] = key
	}

	p.cfg = cfg
	p.policies = policies
	p.consents = consents
	p.tickets = tickets
	p.pairwise = pairwise
	p.reverse = reverse
	return nil
}

const snapshotFormatVersion = 1

type plannerSnapshot struct {
	Version  int                         `json:"version"`
	Config   PlannerConfig               `json:"config"`
	Policies map[string]ClientPolicySpec `json:"policies"`
	Consents map[string]ConsentRecord    `json:"consents"`
	Tickets  map[string]ticketSnapshot   `json:"tickets"`
	Pairwise []pairwiseSnapshot          `json:"pairwise,omitempty"`
}

type ticketSnapshot struct {
	Ticket    RequestTicket            `json:"ticket"`
	Policy    ClientPolicySpec         `json:"policy"`
	Request   ClaimRequest             `json:"request"`
	State     string                   `json:"state"`
	Plan      ReleasePlan              `json:"plan"`
	Decisions map[string]ClaimDecision `json:"decisions,omitempty"`
	HasPlan   bool                     `json:"has_plan"`
	Result    ReleaseResult            `json:"result"`
	Released  bool                     `json:"released"`
}

type pairwiseSnapshot struct {
	Pairwise string `json:"pairwise"`
	ClientID string `json:"client_id"`
	Subject  string `json:"subject"`
}

func validateClientPolicy(spec ClientPolicySpec, cfg PlannerConfig) (ClientPolicySpec, error) {
	if strings.TrimSpace(spec.ClientID) == "" || spec.Version <= 0 || len(spec.Policies) == 0 {
		return ClientPolicySpec{}, ErrInvalidPolicy
	}

	normalized := ClientPolicySpec{
		ClientID: spec.ClientID,
		Version:  spec.Version,
		Policies: make([]ClaimSpec, 0, len(spec.Policies)),
		Scopes:   make(map[string][]string, len(spec.Scopes)),
	}

	index := make(map[string]int, len(spec.Policies))
	for _, claim := range spec.Policies {
		if strings.TrimSpace(claim.Name) == "" {
			return ClientPolicySpec{}, ErrInvalidPolicy
		}
		if claim.Target != ClaimTargetIDToken && claim.Target != ClaimTargetUserInfo {
			return ClientPolicySpec{}, ErrInvalidPolicy
		}
		if existing, ok := index[claim.Name]; ok {
			if normalized.Policies[existing].Target != claim.Target {
				return ClientPolicySpec{}, ErrInvalidPolicy
			}
			normalized.Policies[existing].Essential = normalized.Policies[existing].Essential || claim.Essential
			normalized.Policies[existing].NeedsConsent = normalized.Policies[existing].NeedsConsent || claim.NeedsConsent
			continue
		}
		index[claim.Name] = len(normalized.Policies)
		normalized.Policies = append(normalized.Policies, claim)
	}
	if len(normalized.Policies) > cfg.MaxClaimsPerClient {
		return ClientPolicySpec{}, errors.Join(ErrClaimLimit, ErrInvalidPolicy)
	}

	for scope, claims := range spec.Scopes {
		if strings.TrimSpace(scope) == "" {
			return ClientPolicySpec{}, ErrInvalidPolicy
		}
		seen := make(map[string]struct{}, len(claims))
		copied := make([]string, 0, len(claims))
		for _, claim := range claims {
			if strings.TrimSpace(claim) == "" {
				return ClientPolicySpec{}, ErrInvalidPolicy
			}
			if _, ok := index[claim]; !ok {
				return ClientPolicySpec{}, ErrInvalidPolicy
			}
			if _, ok := seen[claim]; ok {
				continue
			}
			seen[claim] = struct{}{}
			copied = append(copied, claim)
		}
		normalized.Scopes[scope] = copied
	}
	return normalized, nil
}

func claimsFromScopes(policy ClientPolicySpec, scopes []string) (map[string]struct{}, error) {
	claims := make(map[string]struct{})
	for _, scope := range scopes {
		if strings.TrimSpace(scope) == "" {
			return nil, ErrUnknownScope
		}
		registered, ok := policy.Scopes[scope]
		if !ok {
			return nil, ErrUnknownScope
		}
		for _, claim := range registered {
			claims[claim] = struct{}{}
		}
	}
	return claims, nil
}

func claimsFromRequest(policy ClientPolicySpec, requested []string) (map[string]struct{}, error) {
	known := make(map[string]struct{}, len(policy.Policies))
	for _, claim := range policy.Policies {
		known[claim.Name] = struct{}{}
	}
	claims := make(map[string]struct{}, len(requested))
	for _, claim := range requested {
		if strings.TrimSpace(claim) == "" {
			return nil, ErrUnknownClaim
		}
		if _, ok := known[claim]; !ok {
			return nil, ErrUnknownClaim
		}
		claims[claim] = struct{}{}
	}
	return claims, nil
}

func consentClaims(policy ClientPolicySpec, requested []string) ([]string, error) {
	known := make(map[string]struct{}, len(policy.Policies))
	for _, claim := range policy.Policies {
		known[claim.Name] = struct{}{}
	}
	seen := make(map[string]struct{}, len(requested))
	claims := make([]string, 0, len(requested))
	for _, claim := range requested {
		if strings.TrimSpace(claim) == "" {
			return nil, ErrUnknownClaim
		}
		if _, ok := known[claim]; !ok {
			return nil, ErrUnknownClaim
		}
		if _, ok := seen[claim]; ok {
			continue
		}
		seen[claim] = struct{}{}
		claims = append(claims, claim)
	}
	return claims, nil
}

func requestIncludesClaim(record *ticketRecord, claim string) bool {
	if strings.TrimSpace(claim) == "" {
		return false
	}
	scopeClaims, err := claimsFromScopes(record.policy, record.request.Scopes)
	if err == nil {
		if _, ok := scopeClaims[claim]; ok {
			return true
		}
	}
	directClaims, err := claimsFromRequest(record.policy, record.request.Claims)
	if err == nil {
		if _, ok := directClaims[claim]; ok {
			return true
		}
	}
	return false
}

func (p *ClaimReleasePlanner) ensurePlanLocked(record *ticketRecord) error {
	if record.hasPlan {
		return nil
	}

	pairwise, err := p.pairwiseSubjectLocked(record.ticket.ClientID, record.ticket.Subject)
	if err != nil {
		return err
	}
	scopeClaims, err := claimsFromScopes(record.policy, record.request.Scopes)
	if err != nil {
		return err
	}
	directClaims, err := claimsFromRequest(record.policy, record.request.Claims)
	if err != nil {
		return err
	}
	consents := p.validConsentsLocked(record.ticket.ClientID, record.ticket.Subject, p.now)

	plan := ReleasePlan{
		RequestID:     record.ticket.RequestID,
		ClientID:      record.ticket.ClientID,
		Subject:       record.ticket.Subject,
		Pairwise:      pairwise,
		PolicyVersion: record.policy.Version,
		IDToken:       make([]ClaimDecision, 0),
		UserInfo:      make([]ClaimDecision, 0),
		Omitted:       make([]string, 0),
	}
	decisions := make(map[string]ClaimDecision)
	order := make([]string, 0, len(record.policy.Policies))
	denied := false

	for _, spec := range record.policy.Policies {
		_, inScope := scopeClaims[spec.Name]
		_, inRequest := directClaims[spec.Name]
		if !inScope && !inRequest {
			continue
		}

		basis := ClaimBasisRequest
		if inScope && inRequest {
			basis = ClaimBasisBoth
		} else if inScope {
			basis = ClaimBasisScope
		}

		decision := ClaimDecision{
			Name:      spec.Name,
			Target:    spec.Target,
			Essential: spec.Essential,
			Basis:     basis,
			Granted:   true,
		}
		if spec.NeedsConsent {
			if _, ok := consents[spec.Name]; !ok {
				decision.Granted = false
				if spec.Essential {
					decision.Reason = ReasonEssentialConsent
					denied = true
				} else {
					decision.Reason = ReasonOptionalOmitted
					plan.Omitted = append(plan.Omitted, spec.Name)
				}
			}
		}
		decisions[spec.Name] = decision
		order = append(order, spec.Name)
	}

	if denied {
		plan.Denied = true
		plan.Reason = ReasonEssentialConsent
		plan.IDToken = make([]ClaimDecision, 0)
		plan.UserInfo = make([]ClaimDecision, 0)
		for name, decision := range decisions {
			if decision.Granted {
				decision.Granted = false
				decision.Reason = ReasonEssentialConsent
				decisions[name] = decision
			}
		}
	} else {
		for _, name := range order {
			decision := decisions[name]
			if !decision.Granted {
				continue
			}
			switch decision.Target {
			case ClaimTargetIDToken:
				plan.IDToken = append(plan.IDToken, decision)
			case ClaimTargetUserInfo:
				plan.UserInfo = append(plan.UserInfo, decision)
			}
		}
		if len(plan.Omitted) > 0 {
			plan.Reason = ReasonOptionalOmitted
		}
	}

	record.decisions = decisions
	record.plan = plan
	record.hasPlan = true
	if denied {
		record.state = RequestDenied
		record.ticket.State = RequestDenied
	} else {
		record.state = RequestPlanned
		record.ticket.State = RequestPlanned
	}
	return nil
}

func (p *ClaimReleasePlanner) validConsentsLocked(clientID, subject string, now time.Time) map[string]struct{} {
	valid := make(map[string]struct{})
	for _, consent := range p.consents {
		if consent.ClientID != clientID || consent.Subject != subject {
			continue
		}
		if now.Before(consent.GrantedAt) || !now.Before(consent.ExpiresAt) {
			continue
		}
		for _, claim := range consent.Claims {
			valid[claim] = struct{}{}
		}
	}
	return valid
}

func (p *ClaimReleasePlanner) pairwiseSubjectLocked(clientID, subject string) (string, error) {
	key := pairKey{clientID: clientID, subject: subject}
	if pairwise, ok := p.pairwise[key]; ok {
		return pairwise, nil
	}
	for {
		random := make([]byte, 16)
		if _, err := rand.Read(random); err != nil {
			return "", err
		}
		pairwise := hex.EncodeToString(random)
		if _, exists := p.reverse[pairwise]; exists {
			continue
		}
		p.pairwise[key] = pairwise
		p.reverse[pairwise] = key
		return pairwise, nil
	}
}

func clonePolicy(spec ClientPolicySpec) ClientPolicySpec {
	cloned := ClientPolicySpec{
		ClientID: spec.ClientID,
		Version:  spec.Version,
		Policies: append([]ClaimSpec(nil), spec.Policies...),
		Scopes:   make(map[string][]string, len(spec.Scopes)),
	}
	for scope, claims := range spec.Scopes {
		cloned.Scopes[scope] = append([]string(nil), claims...)
	}
	return cloned
}

func cloneRequest(req ClaimRequest) ClaimRequest {
	req.Scopes = append([]string(nil), req.Scopes...)
	req.Claims = append([]string(nil), req.Claims...)
	return req
}

func cloneConsent(rec ConsentRecord) ConsentRecord {
	rec.Claims = append([]string(nil), rec.Claims...)
	return rec
}

func clonePlan(plan ReleasePlan) ReleasePlan {
	plan.IDToken = append([]ClaimDecision(nil), plan.IDToken...)
	plan.UserInfo = append([]ClaimDecision(nil), plan.UserInfo...)
	plan.Omitted = append([]string(nil), plan.Omitted...)
	return plan
}

func cloneDecisions(decisions map[string]ClaimDecision) map[string]ClaimDecision {
	cloned := make(map[string]ClaimDecision, len(decisions))
	for name, decision := range decisions {
		cloned[name] = decision
	}
	return cloned
}

func snapshotTicketLocked(record *ticketRecord) ticketSnapshot {
	return ticketSnapshot{
		Ticket:    record.ticket,
		Policy:    clonePolicy(record.policy),
		Request:   cloneRequest(record.request),
		State:     record.state,
		Plan:      clonePlan(record.plan),
		Decisions: cloneDecisions(record.decisions),
		HasPlan:   record.hasPlan,
		Result:    record.result,
		Released:  record.released,
	}
}

func validateRestoredConsent(id string, consent ConsentRecord) error {
	if id == "" || consent.ConsentID != id {
		return ErrBadSnapshot
	}
	if strings.TrimSpace(consent.ConsentID) == "" || strings.TrimSpace(consent.ClientID) == "" || strings.TrimSpace(consent.Subject) == "" || len(consent.Claims) == 0 {
		return ErrBadSnapshot
	}
	if !consent.ExpiresAt.After(consent.GrantedAt) {
		return ErrBadSnapshot
	}
	for _, claim := range consent.Claims {
		if strings.TrimSpace(claim) == "" {
			return ErrBadSnapshot
		}
	}
	return nil
}

func restoreTicket(id string, saved ticketSnapshot, cfg PlannerConfig) (*ticketRecord, error) {
	if id == "" || saved.Ticket.RequestID != id {
		return nil, ErrBadSnapshot
	}
	if strings.TrimSpace(saved.Ticket.RequestID) == "" || strings.TrimSpace(saved.Ticket.ClientID) == "" || strings.TrimSpace(saved.Ticket.Subject) == "" || saved.Ticket.PolicyVersion <= 0 {
		return nil, ErrBadSnapshot
	}
	policy, err := validateClientPolicy(saved.Policy, cfg)
	if err != nil || policy.ClientID != saved.Ticket.ClientID || policy.Version != saved.Ticket.PolicyVersion {
		return nil, ErrBadSnapshot
	}
	if saved.Request.RequestID != saved.Ticket.RequestID || saved.Request.ClientID != saved.Ticket.ClientID || saved.Request.Subject != saved.Ticket.Subject {
		return nil, ErrBadSnapshot
	}
	if len(saved.Request.Scopes) == 0 && len(saved.Request.Claims) == 0 {
		return nil, ErrBadSnapshot
	}
	scopeClaims, err := claimsFromScopes(policy, saved.Request.Scopes)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	directClaims, err := claimsFromRequest(policy, saved.Request.Claims)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	requested := make(map[string]struct{}, len(scopeClaims)+len(directClaims))
	for name := range scopeClaims {
		requested[name] = struct{}{}
	}
	for name := range directClaims {
		requested[name] = struct{}{}
	}
	if len(requested) > cfg.MaxClaimsPerRequest {
		return nil, ErrBadSnapshot
	}

	switch saved.State {
	case RequestAccepted:
		if saved.HasPlan || saved.Released {
			return nil, ErrBadSnapshot
		}
	case RequestPlanned:
		if !saved.HasPlan || saved.Plan.Denied || saved.Released {
			return nil, ErrBadSnapshot
		}
	case RequestDenied:
		if !saved.HasPlan || !saved.Plan.Denied || saved.Released {
			return nil, ErrBadSnapshot
		}
	case RequestReleased:
		if !saved.HasPlan || saved.Plan.Denied || !saved.Released {
			return nil, ErrBadSnapshot
		}
	default:
		return nil, ErrBadSnapshot
	}

	if saved.HasPlan {
		if saved.Plan.RequestID != saved.Ticket.RequestID || saved.Plan.ClientID != saved.Ticket.ClientID || saved.Plan.Subject != saved.Ticket.Subject || saved.Plan.PolicyVersion != saved.Ticket.PolicyVersion {
			return nil, ErrBadSnapshot
		}
	}
	if saved.Released {
		if saved.Result.RequestID != saved.Ticket.RequestID || saved.Result.Released != len(saved.Plan.IDToken)+len(saved.Plan.UserInfo) {
			return nil, ErrBadSnapshot
		}
	}

	return &ticketRecord{
		ticket:    saved.Ticket,
		policy:    policy,
		request:   cloneRequest(saved.Request),
		state:     saved.State,
		plan:      clonePlan(saved.Plan),
		decisions: cloneDecisions(saved.Decisions),
		hasPlan:   saved.HasPlan,
		result:    saved.Result,
		released:  saved.Released,
	}, nil
}
