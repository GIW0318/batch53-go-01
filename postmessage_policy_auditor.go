package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig   = errors.New("invalid audit config")
	ErrInvalidOrigin   = errors.New("invalid origin")
	ErrInvalidRelation = errors.New("invalid relation")
	ErrUnknownRelation = errors.New("relation not registered")
	ErrNotNormalized   = errors.New("relation not normalized")
	ErrNotChecked      = errors.New("relation not checked")
	ErrRelationLimit   = errors.New("relation limit exceeded")
	ErrOriginLimit     = errors.New("origin limit exceeded")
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

type relationRecord struct {
	raw        Relation
	normalized Relation
	version    int
	state      string

	senderChecked   bool
	receiverChecked bool
	senderResult    CheckResult
	receiverResult  CheckResult
	verdict         *RiskVerdict

	approvedTypes map[string]struct{}
	observedTypes map[string]struct{}

	senderOrigin    Origin
	targetOrigin    Origin
	ancestorOrigins []Origin
	receiverOrigins []Origin
	receiverMatched []bool
}

// PostMessagePolicyAuditor keeps the message relationship registry and the
// per relation check results.
type PostMessagePolicyAuditor struct {
	cfg AuditConfig

	mu        sync.RWMutex
	relations map[string]*relationRecord
	rejected  map[string]int
}

// NewPostMessagePolicyAuditor builds an empty auditor with the given limits.
func NewPostMessagePolicyAuditor(cfg AuditConfig) *PostMessagePolicyAuditor {
	return &PostMessagePolicyAuditor{
		cfg:       cfg,
		relations: make(map[string]*relationRecord),
		rejected:  make(map[string]int),
	}
}

func validConfig(cfg AuditConfig) bool {
	return cfg.MaxRelations >= 0 && cfg.MaxOrigins >= 0 && cfg.MaxMessageTypes >= 0
}

// RegisterRelation records one message relationship between two windows.
func (a *PostMessagePolicyAuditor) RegisterRelation(r Relation) error {
	if !validConfig(a.cfg) {
		return ErrInvalidConfig
	}

	r = cloneRelation(r)
	r.ID = strings.TrimSpace(r.ID)
	r.ParentSite = strings.TrimSpace(r.ParentSite)
	r.ChildSite = strings.TrimSpace(r.ChildSite)
	if r.ID == "" || r.ParentSite == "" || r.ChildSite == "" {
		return ErrInvalidRelation
	}
	if r.FrameDepth < 0 || len(r.AncestorOrigins) != r.FrameDepth {
		return ErrBadChain
	}
	if declaredOriginCount(r) > a.cfg.MaxOrigins {
		return fmt.Errorf("%w: %w", ErrInvalidRelation, ErrOriginLimit)
	}

	types, err := cleanInitialTypes(r.MessageTypes, a.cfg.MaxMessageTypes)
	if err != nil {
		return err
	}
	r.MessageTypes = types

	a.mu.Lock()
	defer a.mu.Unlock()

	old, exists := a.relations[r.ID]
	if !exists && len(a.relations) >= a.cfg.MaxRelations {
		a.markRejectedLocked(r)
		return ErrRelationLimit
	}

	version := 1
	if exists {
		version = old.version + 1
	}

	approved := make(map[string]struct{})
	observed := make(map[string]struct{}, len(types))
	for _, typ := range types {
		observed[typ] = struct{}{}
	}

	a.relations[r.ID] = &relationRecord{
		raw:           r,
		normalized:    cloneRelation(r),
		version:       version,
		state:         RelationRegistered,
		approvedTypes: approved,
		observedTypes: observed,
	}
	return nil
}

// NormalizeOrigin parses a raw origin into protocol, host and port.
func (a *PostMessagePolicyAuditor) NormalizeOrigin(raw string) (Origin, error) {
	return normalizeOrigin(raw)
}

// NormalizeRelation resolves the declared origins of one relation.
func (a *PostMessagePolicyAuditor) NormalizeRelation(id string) (Relation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.relations[id]
	if !ok {
		rec, ok = a.findRelationLocked(id)
	}
	if !ok {
		return Relation{}, ErrUnknownRelation
	}
	if rec.state != RelationRegistered {
		return cloneRelation(rec.normalized), nil
	}

	normalized, sender, target, ancestors, receivers, err := normalizeDeclaredRelation(rec.raw)
	if err != nil {
		return Relation{}, err
	}
	rec.normalized = normalized
	rec.senderOrigin = sender
	rec.targetOrigin = target
	rec.ancestorOrigins = ancestors
	rec.receiverOrigins = receivers
	rec.receiverMatched = make([]bool, len(ancestors))
	rec.state = RelationNormalized
	return cloneRelation(normalized), nil
}

// CheckSender judges whether the sending side pins an exact target origin.
func (a *PostMessagePolicyAuditor) CheckSender(id string, target Origin) (CheckResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.relations[id]
	if !ok {
		rec, ok = a.findRelationLocked(id)
	}
	if !ok {
		return CheckResult{}, ErrUnknownRelation
	}
	if rec.state == RelationRegistered {
		return CheckResult{}, ErrNotNormalized
	}

	res := CheckResult{Version: rec.version}
	switch {
	case isWildcardOrigin(target):
		res.Findings = appendFinding(res.Findings, FindingWildcardTarget)
	case isMissingOrigin(target):
		res.Findings = appendFinding(res.Findings, FindingMissingOrigin)
	default:
		got, ok := canonicalOrigin(target)
		if !ok {
			res.Findings = appendFinding(res.Findings, FindingOriginMismatch)
			break
		}
		switch {
		case got.Opaque != rec.targetOrigin.Opaque:
			res.Findings = appendFinding(res.Findings, FindingOpaqueOrigin)
		case !originsEqual(got, rec.targetOrigin):
			res.Findings = appendFinding(res.Findings, FindingOriginMismatch)
		default:
			res.Allowed = true
		}
	}

	rec.recordSenderResult(res)
	return cloneCheckResult(res), nil
}

// CheckReceiver judges whether the receiving side pins an exact source origin.
func (a *PostMessagePolicyAuditor) CheckReceiver(id string, source Origin) (CheckResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.relations[id]
	if !ok {
		rec, ok = a.findRelationLocked(id)
	}
	if !ok {
		return CheckResult{}, ErrUnknownRelation
	}
	if rec.state == RelationRegistered {
		return CheckResult{}, ErrNotNormalized
	}

	res := CheckResult{Version: rec.version}
	if isMissingOrigin(source) {
		res.Findings = appendFinding(res.Findings, FindingMissingOrigin)
		rec.finishReceiver(res)
		return cloneCheckResult(res), nil
	}

	if len(rec.ancestorOrigins) == 0 {
		expected := rec.receiverOrigins
		if len(expected) == 0 {
			expected = []Origin{rec.senderOrigin}
		}
		got, ok := canonicalOrigin(source)
		if !ok {
			res.Findings = appendFinding(res.Findings, FindingOriginMismatch)
			rec.finishReceiver(res)
			return cloneCheckResult(res), nil
		}
		if matched, opaqueMismatch := matchAnyOrigin(got, expected); matched {
			res.Allowed = true
		} else if opaqueMismatch {
			res.Findings = appendFinding(res.Findings, FindingOpaqueOrigin)
		} else {
			res.Findings = appendFinding(res.Findings, FindingOriginMismatch)
		}
		rec.finishReceiver(res)
		return cloneCheckResult(res), nil
	}

	if len(rec.receiverOrigins) > 0 {
		if len(rec.receiverOrigins) != len(rec.ancestorOrigins) {
			res.Findings = appendFinding(res.Findings, FindingChainMismatch)
			rec.finishReceiver(res)
			return cloneCheckResult(res), nil
		}
		opaque, mismatch := false, false
		for i := range rec.ancestorOrigins {
			if rec.ancestorOrigins[i].Opaque != rec.receiverOrigins[i].Opaque {
				opaque = true
				mismatch = true
				break
			}
			if !originsEqual(rec.ancestorOrigins[i], rec.receiverOrigins[i]) {
				mismatch = true
				break
			}
		}
		if mismatch {
			if opaque {
				res.Findings = appendFinding(res.Findings, FindingOpaqueOrigin)
			} else {
				res.Findings = appendFinding(res.Findings, FindingChainMismatch)
			}
			rec.finishReceiver(res)
			return cloneCheckResult(res), nil
		}
		got, ok := canonicalOrigin(source)
		if !ok {
			res.Findings = appendFinding(res.Findings, FindingChainMismatch)
			rec.finishReceiver(res)
			return cloneCheckResult(res), nil
		}
		if matched, opaqueMismatch := matchAnyOrigin(got, rec.ancestorOrigins); matched {
			for i := range rec.receiverMatched {
				rec.receiverMatched[i] = true
			}
			res.Allowed = true
			rec.finishReceiver(res)
		} else if opaqueMismatch {
			res.Findings = appendFinding(res.Findings, FindingOpaqueOrigin)
			rec.finishReceiver(res)
		} else {
			res.Findings = appendFinding(res.Findings, FindingChainMismatch)
			rec.finishReceiver(res)
		}
		return cloneCheckResult(res), nil
	}

	got, ok := canonicalOrigin(source)
	if !ok {
		res.Findings = appendFinding(res.Findings, FindingChainMismatch)
		rec.finishReceiver(res)
		return cloneCheckResult(res), nil
	}
	matchedIndex, opaqueMismatch := matchOneUnseenOrigin(got, rec.ancestorOrigins, rec.receiverMatched)
	if matchedIndex < 0 {
		if originAlreadyMatched(got, rec.ancestorOrigins, rec.receiverMatched) {
			res.Allowed = true
			return cloneCheckResult(res), nil
		}
		if opaqueMismatch {
			res.Findings = appendFinding(res.Findings, FindingOpaqueOrigin)
		} else {
			res.Findings = appendFinding(res.Findings, FindingChainMismatch)
		}
		rec.finishReceiver(res)
		return cloneCheckResult(res), nil
	}

	rec.receiverMatched[matchedIndex] = true
	res.Allowed = true
	allMatched := true
	for _, seen := range rec.receiverMatched {
		if !seen {
			allMatched = false
			break
		}
	}
	if allMatched {
		rec.finishReceiver(res)
	}
	return cloneCheckResult(res), nil
}

// AddMessageType adds one message type to the relationship allowlist.
func (a *PostMessagePolicyAuditor) AddMessageType(id, msgType string) error {
	if !validConfig(a.cfg) {
		return ErrInvalidConfig
	}
	msgType = strings.TrimSpace(msgType)
	if msgType == "" {
		return ErrInvalidType
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.relations[id]
	if !ok {
		rec, ok = a.findRelationLocked(id)
	}
	if !ok {
		return ErrUnknownRelation
	}
	if _, exists := rec.approvedTypes[msgType]; exists {
		return nil
	}
	if len(rec.approvedTypes) >= a.cfg.MaxMessageTypes {
		return ErrTypeLimit
	}
	_, alreadyObserved := rec.observedTypes[msgType]
	if !alreadyObserved && messageTypeCount(rec.approvedTypes, rec.observedTypes) >= a.cfg.MaxMessageTypes {
		return ErrTypeLimit
	}

	rec.approvedTypes[msgType] = struct{}{}
	return nil
}

// Verdict aggregates the checks into a risk level.
func (a *PostMessagePolicyAuditor) Verdict(id string) (RiskVerdict, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.relations[id]
	if !ok {
		rec, ok = a.findRelationLocked(id)
	}
	if !ok {
		return RiskVerdict{}, ErrUnknownRelation
	}
	if rec.state == RelationRegistered {
		return RiskVerdict{}, ErrNotNormalized
	}
	if rec.verdict != nil {
		return cloneRiskVerdict(*rec.verdict), nil
	}
	if !rec.senderChecked || !rec.receiverChecked {
		return RiskVerdict{}, ErrNotChecked
	}

	verdict := RiskVerdict{Level: RiskNone, Version: rec.version}
	for _, finding := range rec.senderResult.Findings {
		verdict.Findings = appendFinding(verdict.Findings, finding)
	}
	for _, finding := range rec.receiverResult.Findings {
		verdict.Findings = appendFinding(verdict.Findings, finding)
	}
	for msgType := range rec.observedTypes {
		if _, allowed := rec.approvedTypes[msgType]; !allowed {
			verdict.Findings = appendFinding(verdict.Findings, FindingUnknownType)
			break
		}
	}
	if len(verdict.Findings) > 0 {
		verdict.Level = RiskHigh
	}

	rec.verdict = &verdict
	rec.state = RelationJudged
	return cloneRiskVerdict(verdict), nil
}

// State reports the current state of one relation.
func (a *PostMessagePolicyAuditor) State(id string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()

	rec, ok := a.relations[id]
	if !ok {
		rec, ok = a.findRelationLocked(id)
	}
	if !ok {
		return ""
	}
	return rec.state
}

// Explain renders the relation decision as one line.
func (a *PostMessagePolicyAuditor) Explain(id string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()

	rec, ok := a.relations[id]
	if !ok {
		rec, ok = a.findRelationLocked(id)
	}
	if !ok {
		return fmt.Sprintf("relation %s: unknown", id)
	}

	risk := "pending"
	findings := "none"
	if rec.verdict != nil {
		risk = rec.verdict.Level
		if len(rec.verdict.Findings) > 0 {
			findings = strings.Join(rec.verdict.Findings, ",")
		}
	}
	return fmt.Sprintf("relation %s: state=%s version=%d risk=%s findings=%s", rec.raw.ID, rec.state, rec.version, risk, findings)
}

// Stats reports the per site counters.
func (a *PostMessagePolicyAuditor) Stats(site string) SiteStats {
	site = strings.TrimSpace(site)

	a.mu.RLock()
	defer a.mu.RUnlock()

	var stats SiteStats
	for _, rec := range a.relations {
		if !sameSite(rec.raw.ParentSite, site) && !sameSite(rec.raw.ChildSite, site) {
			continue
		}
		stats.Relations++
		checked := rec.senderChecked && rec.receiverChecked
		if checked {
			stats.Checked++
		}
		if rec.state == RelationJudged {
			stats.Judged++
		}
		if rec.verdict != nil && rec.verdict.Level == RiskHigh {
			stats.HighRisk++
		}
	}
	for rejectedSite, count := range a.rejected {
		if sameSite(rejectedSite, site) {
			stats.Unchecked += count
		}
	}
	return stats
}

type snapshotPayload struct {
	Format    int                `json:"format"`
	Relations []relationSnapshot `json:"relations"`
	Rejected  map[string]int     `json:"rejected,omitempty"`
}

type relationSnapshot struct {
	Relation        Relation     `json:"relation"`
	Version         int          `json:"version"`
	State           string       `json:"state"`
	SenderChecked   bool         `json:"sender_checked,omitempty"`
	ReceiverChecked bool         `json:"receiver_checked,omitempty"`
	SenderResult    CheckResult  `json:"sender_result"`
	ReceiverResult  CheckResult  `json:"receiver_result"`
	Verdict         *RiskVerdict `json:"verdict,omitempty"`
	ApprovedTypes   []string     `json:"approved_types,omitempty"`
	ObservedTypes   []string     `json:"observed_types,omitempty"`
	ReceiverMatched []bool       `json:"receiver_matched,omitempty"`
}

// Snapshot serialises relations, allowlists and verdicts.
func (a *PostMessagePolicyAuditor) Snapshot() ([]byte, error) {
	a.mu.RLock()
	payload := snapshotPayload{
		Format:    1,
		Relations: make([]relationSnapshot, 0, len(a.relations)),
		Rejected:  make(map[string]int, len(a.rejected)),
	}
	for site, count := range a.rejected {
		payload.Rejected[site] = count
	}
	for _, rec := range a.relations {
		payload.Relations = append(payload.Relations, relationSnapshot{
			Relation:        cloneRelation(rec.raw),
			Version:         rec.version,
			State:           rec.state,
			SenderChecked:   rec.senderChecked,
			ReceiverChecked: rec.receiverChecked,
			SenderResult:    cloneCheckResult(rec.senderResult),
			ReceiverResult:  cloneCheckResult(rec.receiverResult),
			Verdict:         cloneRiskVerdictPointer(rec.verdict),
			ApprovedTypes:   sortedTypeSet(rec.approvedTypes),
			ObservedTypes:   sortedTypeSet(rec.observedTypes),
			ReceiverMatched: append([]bool(nil), rec.receiverMatched...),
		})
	}
	a.mu.RUnlock()

	sort.Slice(payload.Relations, func(i, j int) bool {
		return payload.Relations[i].Relation.ID < payload.Relations[j].Relation.ID
	})
	return json.Marshal(payload)
}

// Restore replaces the auditor state from a snapshot payload.
func (a *PostMessagePolicyAuditor) Restore(data []byte) error {
	if !validConfig(a.cfg) {
		return ErrInvalidConfig
	}
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Format != 1 {
		return ErrBadSnapshot
	}
	if len(payload.Relations) > a.cfg.MaxRelations {
		return ErrBadSnapshot
	}

	relations := make(map[string]*relationRecord, len(payload.Relations))
	for _, snap := range payload.Relations {
		rec, err := a.restoreRecord(snap)
		if err != nil {
			return err
		}
		if _, exists := relations[rec.raw.ID]; exists {
			return ErrBadSnapshot
		}
		relations[rec.raw.ID] = rec
	}

	rejected := make(map[string]int, len(payload.Rejected))
	for site, count := range payload.Rejected {
		if count < 0 {
			return ErrBadSnapshot
		}
		rejected[site] = count
	}

	a.mu.Lock()
	a.relations = relations
	a.rejected = rejected
	a.mu.Unlock()
	return nil
}

// PurgeSite drops every relation that touches the given site.
func (a *PostMessagePolicyAuditor) PurgeSite(site string) int {
	site = strings.TrimSpace(site)

	a.mu.Lock()
	defer a.mu.Unlock()

	removed := 0
	for id, rec := range a.relations {
		if sameSite(rec.raw.ParentSite, site) || sameSite(rec.raw.ChildSite, site) {
			delete(a.relations, id)
			removed++
		}
	}
	for rejectedSite := range a.rejected {
		if sameSite(rejectedSite, site) {
			delete(a.rejected, rejectedSite)
		}
	}
	return removed
}

func (a *PostMessagePolicyAuditor) findRelationLocked(id string) (*relationRecord, bool) {
	if rec, ok := a.relations[id]; ok {
		return rec, true
	}
	trimmed := strings.TrimSpace(id)
	rec, ok := a.relations[trimmed]
	return rec, ok
}

func (a *PostMessagePolicyAuditor) markRejectedLocked(r Relation) {
	if a.rejected == nil {
		a.rejected = make(map[string]int)
	}
	a.rejected[r.ParentSite]++
	if !sameSite(r.ParentSite, r.ChildSite) {
		a.rejected[r.ChildSite]++
	}
}

func (rec *relationRecord) advanceCheckedState() {
	if rec.state == RelationJudged {
		return
	}
	if rec.senderChecked && rec.receiverChecked {
		rec.state = RelationChecked
		return
	}
	if rec.state != RelationRegistered {
		rec.state = RelationNormalized
	}
}

func (rec *relationRecord) finishReceiver(res CheckResult) {
	if rec.state == RelationJudged {
		return
	}
	if !rec.receiverChecked {
		rec.receiverChecked = true
		rec.receiverResult = res
	} else {
		mergeCheckResult(&rec.receiverResult, res)
	}
	rec.advanceCheckedState()
}

func (rec *relationRecord) recordSenderResult(res CheckResult) {
	if rec.state == RelationJudged {
		return
	}
	if !rec.senderChecked {
		rec.senderChecked = true
		rec.senderResult = res
	} else {
		mergeCheckResult(&rec.senderResult, res)
	}
	rec.advanceCheckedState()
}

func mergeCheckResult(existing *CheckResult, next CheckResult) {
	if !next.Allowed {
		existing.Allowed = false
	}
	for _, finding := range next.Findings {
		existing.Findings = appendFinding(existing.Findings, finding)
	}
}

func (a *PostMessagePolicyAuditor) restoreRecord(snap relationSnapshot) (*relationRecord, error) {
	r := cloneRelation(snap.Relation)
	r.ID = strings.TrimSpace(r.ID)
	r.ParentSite = strings.TrimSpace(r.ParentSite)
	r.ChildSite = strings.TrimSpace(r.ChildSite)
	if r.ID == "" || r.ParentSite == "" || r.ChildSite == "" {
		return nil, ErrBadSnapshot
	}
	if r.FrameDepth < 0 || len(r.AncestorOrigins) != r.FrameDepth {
		return nil, ErrBadSnapshot
	}
	if declaredOriginCount(r) > a.cfg.MaxOrigins {
		return nil, ErrBadSnapshot
	}
	if snap.Version < 1 {
		return nil, ErrBadSnapshot
	}
	switch snap.State {
	case RelationRegistered, RelationNormalized, RelationChecked, RelationJudged:
	default:
		return nil, ErrBadSnapshot
	}

	approved, err := typeSetFromSlice(snap.ApprovedTypes, a.cfg.MaxMessageTypes)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	observed, err := typeSetFromSlice(snap.ObservedTypes, a.cfg.MaxMessageTypes)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if messageTypeCount(approved, observed) > a.cfg.MaxMessageTypes {
		return nil, ErrBadSnapshot
	}

	rec := &relationRecord{
		raw:             r,
		normalized:      cloneRelation(r),
		version:         snap.Version,
		state:           snap.State,
		senderChecked:   snap.SenderChecked,
		receiverChecked: snap.ReceiverChecked,
		senderResult:    cloneCheckResult(snap.SenderResult),
		receiverResult:  cloneCheckResult(snap.ReceiverResult),
		verdict:         cloneRiskVerdictPointer(snap.Verdict),
		approvedTypes:   approved,
		observedTypes:   observed,
	}

	if rec.senderChecked && rec.senderResult.Version != rec.version {
		return nil, ErrBadSnapshot
	}
	if rec.receiverChecked && rec.receiverResult.Version != rec.version {
		return nil, ErrBadSnapshot
	}
	if rec.verdict != nil && rec.verdict.Version != rec.version {
		return nil, ErrBadSnapshot
	}

	if snap.State == RelationRegistered {
		if rec.senderChecked || rec.receiverChecked || rec.verdict != nil {
			return nil, ErrBadSnapshot
		}
		return rec, nil
	}

	normalized, sender, target, ancestors, receivers, err := normalizeDeclaredRelation(r)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	rec.normalized = normalized
	rec.senderOrigin = sender
	rec.targetOrigin = target
	rec.ancestorOrigins = ancestors
	rec.receiverOrigins = receivers
	rec.receiverMatched = append([]bool(nil), snap.ReceiverMatched...)
	if len(rec.receiverMatched) > len(ancestors) {
		return nil, ErrBadSnapshot
	}
	if len(rec.receiverMatched) == 0 && len(ancestors) > 0 {
		rec.receiverMatched = make([]bool, len(ancestors))
	}

	switch snap.State {
	case RelationNormalized:
		if rec.verdict != nil {
			return nil, ErrBadSnapshot
		}
		if rec.senderChecked && rec.receiverChecked {
			return nil, ErrBadSnapshot
		}
	case RelationChecked:
		if !rec.senderChecked || !rec.receiverChecked || rec.verdict != nil {
			return nil, ErrBadSnapshot
		}
	case RelationJudged:
		if !rec.senderChecked || !rec.receiverChecked || rec.verdict == nil {
			return nil, ErrBadSnapshot
		}
		if rec.verdict.Level != RiskNone && rec.verdict.Level != RiskHigh {
			return nil, ErrBadSnapshot
		}
	}
	return rec, nil
}

func declaredOriginCount(r Relation) int {
	return 2 + len(r.AncestorOrigins) + len(r.ReceiverSources)
}

func cleanInitialTypes(types []string, max int) ([]string, error) {
	seen := make(map[string]struct{}, len(types))
	result := make([]string, 0, len(types))
	for _, typ := range types {
		typ = strings.TrimSpace(typ)
		if typ == "" {
			return nil, ErrInvalidType
		}
		if _, exists := seen[typ]; exists {
			continue
		}
		if len(seen) >= max {
			return nil, ErrTypeLimit
		}
		seen[typ] = struct{}{}
		result = append(result, typ)
	}
	return result, nil
}

func typeSetFromSlice(types []string, max int) (map[string]struct{}, error) {
	result := make(map[string]struct{}, len(types))
	for _, typ := range types {
		typ = strings.TrimSpace(typ)
		if typ == "" {
			return nil, ErrInvalidType
		}
		if _, exists := result[typ]; exists {
			continue
		}
		if len(result) >= max {
			return nil, ErrTypeLimit
		}
		result[typ] = struct{}{}
	}
	return result, nil
}

func sortedTypeSet(types map[string]struct{}) []string {
	result := make([]string, 0, len(types))
	for typ := range types {
		result = append(result, typ)
	}
	sort.Strings(result)
	return result
}

func messageTypeCount(approved, observed map[string]struct{}) int {
	all := make(map[string]struct{}, len(approved)+len(observed))
	for typ := range approved {
		all[typ] = struct{}{}
	}
	for typ := range observed {
		all[typ] = struct{}{}
	}
	return len(all)
}

func normalizeDeclaredRelation(r Relation) (Relation, Origin, Origin, []Origin, []Origin, error) {
	sender, err := normalizeOrigin(r.SenderOrigin)
	if err != nil {
		return Relation{}, Origin{}, Origin{}, nil, nil, err
	}
	target, err := normalizeOrigin(r.TargetOrigin)
	if err != nil {
		return Relation{}, Origin{}, Origin{}, nil, nil, err
	}

	ancestors := make([]Origin, len(r.AncestorOrigins))
	for i, raw := range r.AncestorOrigins {
		ancestors[i], err = normalizeOrigin(raw)
		if err != nil {
			return Relation{}, Origin{}, Origin{}, nil, nil, err
		}
	}
	receivers := make([]Origin, len(r.ReceiverSources))
	for i, raw := range r.ReceiverSources {
		receivers[i], err = normalizeOrigin(raw)
		if err != nil {
			return Relation{}, Origin{}, Origin{}, nil, nil, err
		}
	}

	normalized := cloneRelation(r)
	normalized.SenderOrigin = canonicalOriginString(sender)
	normalized.TargetOrigin = canonicalOriginString(target)
	normalized.AncestorOrigins = canonicalOriginStrings(ancestors)
	normalized.ReceiverSources = canonicalOriginStrings(receivers)
	return normalized, sender, target, ancestors, receivers, nil
}

func normalizeOrigin(raw string) (Origin, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Origin{}, ErrInvalidOrigin
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return Origin{}, ErrInvalidOrigin
	}

	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(strings.TrimRight(parsed.Hostname(), "."))
	if scheme == "" || host == "" {
		return Origin{}, ErrInvalidOrigin
	}

	port := 0
	if rawPort := parsed.Port(); rawPort != "" {
		port, err = strconv.Atoi(rawPort)
		if err != nil || port < 1 || port > 65535 {
			return Origin{}, ErrInvalidOrigin
		}
	} else {
		var ok bool
		port, ok = defaultPort(scheme)
		if !ok {
			return Origin{}, ErrInvalidOrigin
		}
	}

	return Origin{Scheme: scheme, Host: host, Port: port}, nil
}

func canonicalOrigin(origin Origin) (Origin, bool) {
	if origin.Opaque {
		return Origin{Opaque: true}, true
	}
	scheme := strings.ToLower(strings.TrimSpace(origin.Scheme))
	host := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin.Host), "."))
	if scheme == "" || host == "" {
		return Origin{}, false
	}
	port := origin.Port
	if port == 0 {
		var ok bool
		port, ok = defaultPort(scheme)
		if !ok {
			return Origin{}, false
		}
	}
	if port < 1 || port > 65535 {
		return Origin{}, false
	}
	return Origin{Scheme: scheme, Host: host, Port: port}, true
}

func defaultPort(scheme string) (int, bool) {
	switch scheme {
	case "http", "ws":
		return 80, true
	case "https", "wss":
		return 443, true
	case "ftp":
		return 21, true
	default:
		return 0, false
	}
}

func canonicalOriginString(origin Origin) string {
	if origin.Opaque {
		return "null"
	}
	host := origin.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("%s://%s:%d", origin.Scheme, host, origin.Port)
}

func canonicalOriginStrings(origins []Origin) []string {
	if len(origins) == 0 {
		return nil
	}
	result := make([]string, len(origins))
	for i, origin := range origins {
		result[i] = canonicalOriginString(origin)
	}
	return result
}

func isWildcardOrigin(origin Origin) bool {
	return strings.TrimSpace(origin.Scheme) == "*"
}

func isMissingOrigin(origin Origin) bool {
	if origin.Opaque {
		return false
	}
	return strings.TrimSpace(origin.Scheme) == "" || strings.TrimSpace(origin.Host) == ""
}

func originsEqual(left, right Origin) bool {
	if left.Opaque || right.Opaque {
		return left.Opaque && right.Opaque
	}
	return left.Scheme == right.Scheme && left.Host == right.Host && left.Port == right.Port
}

func matchAnyOrigin(got Origin, expected []Origin) (bool, bool) {
	opaqueMismatch := false
	for _, candidate := range expected {
		if got.Opaque != candidate.Opaque {
			opaqueMismatch = true
			continue
		}
		if originsEqual(got, candidate) {
			return true, false
		}
	}
	return false, opaqueMismatch
}

func matchOneUnseenOrigin(got Origin, expected []Origin, matched []bool) (int, bool) {
	opaqueMismatch := false
	for i, candidate := range expected {
		if i < len(matched) && matched[i] {
			continue
		}
		if got.Opaque != candidate.Opaque {
			opaqueMismatch = true
			continue
		}
		if originsEqual(got, candidate) {
			return i, false
		}
	}
	return -1, opaqueMismatch
}

func originAlreadyMatched(got Origin, expected []Origin, matched []bool) bool {
	for i, candidate := range expected {
		if i < len(matched) && matched[i] && originsEqual(got, candidate) {
			return true
		}
	}
	return false
}

func appendFinding(findings []string, finding string) []string {
	for _, existing := range findings {
		if existing == finding {
			return findings
		}
	}
	return append(findings, finding)
}

func cloneRelation(r Relation) Relation {
	r.AncestorOrigins = append([]string(nil), r.AncestorOrigins...)
	r.ReceiverSources = append([]string(nil), r.ReceiverSources...)
	r.MessageTypes = append([]string(nil), r.MessageTypes...)
	return r
}

func cloneCheckResult(res CheckResult) CheckResult {
	res.Findings = append([]string(nil), res.Findings...)
	return res
}

func cloneRiskVerdict(verdict RiskVerdict) RiskVerdict {
	verdict.Findings = append([]string(nil), verdict.Findings...)
	return verdict
}

func cloneRiskVerdictPointer(verdict *RiskVerdict) *RiskVerdict {
	if verdict == nil {
		return nil
	}
	cloned := cloneRiskVerdict(*verdict)
	return &cloned
}

func sameSite(left, right string) bool {
	return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
}
