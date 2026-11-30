package task

import (
	"errors"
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
	ticket   RequestTicket
	policy   ClientPolicySpec
	state    string
	plan     ReleasePlan
	hasPlan  bool
	result   ReleaseResult
	released bool
}

// ClaimReleasePlanner holds client policies, consents and accepted requests.
type ClaimReleasePlanner struct {
	cfg      PlannerConfig
	now      time.Time
	policies map[string]ClientPolicySpec
	consents map[string]ConsentRecord
	tickets  map[string]*ticketRecord
	pairwise map[string]string
	mu       sync.Mutex
}

// NewClaimReleasePlanner builds an empty planner.
func NewClaimReleasePlanner(cfg PlannerConfig) *ClaimReleasePlanner {
	return &ClaimReleasePlanner{cfg: normalizePlannerConfig(cfg)}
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
}

// RegisterClientPolicy registers or replaces one client policy.
func (p *ClaimReleasePlanner) RegisterClientPolicy(spec ClientPolicySpec) error {
	return errNotImplemented
}

// ClientPolicy reports the currently registered policy of one client.
func (p *ClaimReleasePlanner) ClientPolicy(clientID string) (ClientPolicySpec, bool) {
	return ClientPolicySpec{}, false
}

// AcceptRequest validates and pins one claim request.
func (p *ClaimReleasePlanner) AcceptRequest(req ClaimRequest) (RequestTicket, error) {
	return RequestTicket{}, errNotImplemented
}

// RecordConsent stores one user consent record.
func (p *ClaimReleasePlanner) RecordConsent(rec ConsentRecord) error {
	return errNotImplemented
}

// Plan builds and freezes the release plan of one request.
func (p *ClaimReleasePlanner) Plan(ticketID string) (ReleasePlan, error) {
	return ReleasePlan{}, errNotImplemented
}

// Explain reports the decision for a single claim of one request.
func (p *ClaimReleasePlanner) Explain(ticketID, claim string) (ClaimDecision, error) {
	return ClaimDecision{}, errNotImplemented
}

// Release performs the release of one planned request.
func (p *ClaimReleasePlanner) Release(ticketID string) (ReleaseResult, error) {
	return ReleaseResult{}, errNotImplemented
}

// RequestState reports the current state of one request.
func (p *ClaimReleasePlanner) RequestState(ticketID string) (string, bool) {
	return "", false
}

// PurgeClient removes every record belonging to one client.
func (p *ClaimReleasePlanner) PurgeClient(clientID string) int {
	return 0
}

// PairwiseSubject derives the per-client subject identifier.
func (p *ClaimReleasePlanner) PairwiseSubject(clientID, subject string) (string, error) {
	return "", errNotImplemented
}

// InternalSubject resolves an audited pairwise identifier back to the subject.
func (p *ClaimReleasePlanner) InternalSubject(pairwise string) (string, bool) {
	return "", false
}

// Snapshot exports policies, consents, requests and release results.
func (p *ClaimReleasePlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner state from a snapshot payload.
func (p *ClaimReleasePlanner) Restore(data []byte) error {
	return errNotImplemented
}
