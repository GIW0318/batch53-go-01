package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig   = errors.New("invalid audit config")
	ErrInvalidOrigin   = errors.New("invalid origin")
	ErrInvalidRelation = errors.New("invalid relation")
	ErrUnknownRelation = errors.New("relation not registered")
	ErrNotNormalized   = errors.New("relation not normalized")
	ErrNotChecked      = errors.New("relation not checked")
	ErrRelationLimit   = errors.New("relation limit exceeded")
	ErrTypeLimit       = errors.New("message type limit exceeded")
	ErrInvalidType     = errors.New("invalid message type")
	ErrBadChain        = errors.New("ancestor chain mismatch")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Relation states, advanced by RegisterRelation, NormalizeRelation, the two
// check calls and Verdict.
const (
	RelationRegistered = "registered"
	RelationNormalized = "normalized"
	RelationChecked    = "checked"
	RelationJudged     = "judged"
)

// Risk levels reported by Verdict.
const (
	RiskNone = "none"
	RiskHigh = "high"
)

// Finding codes reported by the sender and receiver checks.
const (
	FindingWildcardTarget = "wildcard_target"
	FindingMissingOrigin  = "missing_origin"
	FindingOriginMismatch = "origin_mismatch"
	FindingOpaqueOrigin   = "opaque_origin"
	FindingChainMismatch  = "chain_mismatch"
	FindingUnknownType    = "unknown_type"
)

// AuditConfig carries the hard limits of one auditor.
type AuditConfig struct {
	MaxRelations    int
	MaxOrigins      int
	MaxMessageTypes int
}

// Origin is a normalized web origin. Opaque marks sources such as a sandboxed
// frame that carry no scheme, host or port.
type Origin struct {
	Scheme string
	Host   string
	Port   int
	Opaque bool
}

// Relation is one message relationship between a parent page, a child frame or
// opened window, with the origins declared for both sides.
type Relation struct {
	ID              string
	ParentSite      string
	ChildSite       string
	FrameDepth      int
	AncestorOrigins []string
	SenderOrigin    string
	TargetOrigin    string
	ReceiverSources []string
	MessageTypes    []string
}

// CheckResult is the outcome of one side of the relationship check.
type CheckResult struct {
	Allowed  bool
	Version  int
	Findings []string
}

// RiskVerdict is the aggregated risk of one relationship.
type RiskVerdict struct {
	Level    string
	Version  int
	Findings []string
}

// SiteStats reports the per site relationship counters.
type SiteStats struct {
	Relations int
	Checked   int
	Judged    int
	HighRisk  int
	Unchecked int
}

// PostMessagePolicyAuditor keeps the message relationship registry and the
// per relation check results.
type PostMessagePolicyAuditor struct {
	cfg AuditConfig
}

// NewPostMessagePolicyAuditor builds an empty auditor with the given limits.
func NewPostMessagePolicyAuditor(cfg AuditConfig) *PostMessagePolicyAuditor {
	return &PostMessagePolicyAuditor{cfg: cfg}
}

// RegisterRelation records one message relationship between two windows.
func (a *PostMessagePolicyAuditor) RegisterRelation(r Relation) error {
	return errNotImplemented
}

// NormalizeOrigin parses a raw origin into protocol, host and port.
func (a *PostMessagePolicyAuditor) NormalizeOrigin(raw string) (Origin, error) {
	return Origin{}, errNotImplemented
}

// NormalizeRelation resolves the declared origins of one relation.
func (a *PostMessagePolicyAuditor) NormalizeRelation(id string) (Relation, error) {
	return Relation{}, errNotImplemented
}

// CheckSender judges whether the sending side pins an exact target origin.
func (a *PostMessagePolicyAuditor) CheckSender(id string, target Origin) (CheckResult, error) {
	return CheckResult{}, errNotImplemented
}

// CheckReceiver judges whether the receiving side pins an exact source origin.
func (a *PostMessagePolicyAuditor) CheckReceiver(id string, source Origin) (CheckResult, error) {
	return CheckResult{}, errNotImplemented
}

// AddMessageType adds one message type to the relationship allowlist.
func (a *PostMessagePolicyAuditor) AddMessageType(id, msgType string) error {
	return errNotImplemented
}

// Verdict aggregates the checks into a risk level.
func (a *PostMessagePolicyAuditor) Verdict(id string) (RiskVerdict, error) {
	return RiskVerdict{}, errNotImplemented
}

// State reports the current state of one relation.
func (a *PostMessagePolicyAuditor) State(id string) string {
	return ""
}

// Explain renders the relation decision as one line.
func (a *PostMessagePolicyAuditor) Explain(id string) string {
	return ""
}

// Stats reports the per site counters.
func (a *PostMessagePolicyAuditor) Stats(site string) SiteStats {
	return SiteStats{}
}

// Snapshot serialises relations, allowlists and verdicts.
func (a *PostMessagePolicyAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the auditor state from a snapshot payload.
func (a *PostMessagePolicyAuditor) Restore(data []byte) error {
	return errNotImplemented
}

// PurgeSite drops every relation that touches the given site.
func (a *PostMessagePolicyAuditor) PurgeSite(site string) int {
	return 0
}
