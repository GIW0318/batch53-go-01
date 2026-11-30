package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidRequest       = errors.New("invalid request")
	ErrRequestNotFound      = errors.New("request not found")
	ErrDuplicateRequest     = errors.New("conflicting duplicate request")
	ErrInvalidAuthority     = errors.New("authority is not allowed")
	ErrInvalidLegalBasis    = errors.New("legal basis is not allowed")
	ErrInvalidJurisdiction  = errors.New("jurisdiction is not allowed")
	ErrInvalidTimeRange     = errors.New("invalid request time range")
	ErrAuthorizationExpired = errors.New("authorization expired")
	ErrNotVerified          = errors.New("request not verified")
	ErrNotApproved          = errors.New("request not approved")
	ErrAlreadyApproved      = errors.New("request already approved")
	ErrAlreadyDelivered     = errors.New("request already delivered")
	ErrScopeTooLarge        = errors.New("request scope exceeds limit")
	ErrPackageTooLarge      = errors.New("delivery package exceeds limit")
	ErrOutOfScope           = errors.New("record outside approved scope")
	ErrAmbiguousSubject     = errors.New("identifier matches an ambiguous subject")
	ErrGagged               = errors.New("notification blocked by gag order")
	ErrInvalidApprover      = errors.New("invalid approver")
	ErrNoPackage            = errors.New("delivery package not prepared")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Request states.
const (
	RequestAccepted  = "accepted"
	RequestVerified  = "verified"
	RequestApproved  = "approved"
	RequestDelivered = "delivered"
	RequestRejected  = "rejected"
)

// Package states.
const (
	PackagePrepared  = "prepared"
	PackageDelivered = "delivered"
)

// Defaults applied when the gate configuration leaves a field unset.
const (
	DefaultMaxIdentifiers    = 100
	DefaultMaxTimeSpan       = 90 * 24 * time.Hour
	DefaultMaxPackageRecords = 1000
)

// RequestGateConfig carries the authority lists and request limits.
type RequestGateConfig struct {
	AllowedAuthorities   []string
	AllowedLegalBases    []string
	AllowedJurisdictions []string
	MaxIdentifiers       int
	MaxTimeSpan          time.Duration
	MaxPackageRecords    int
}

// RequestSpec is the submission payload of one legal request.
type RequestSpec struct {
	ID                     string
	Authority              string
	LegalBasis             string
	Jurisdiction           string
	StartAt                time.Time
	EndAt                  time.Time
	Identifiers            []string
	Fields                 []string
	AuthorizationExpiresAt time.Time
	Gagged                 bool
	GagUntil               time.Time
}

// Request is one legal data request.
type Request struct {
	ID                     string
	Authority              string
	LegalBasis             string
	Jurisdiction           string
	StartAt                time.Time
	EndAt                  time.Time
	Identifiers            []string
	Fields                 []string
	AuthorizationExpiresAt time.Time
	Gagged                 bool
	GagUntil               time.Time
	Status                 string
	Duplicate              bool
	Rejection              string
}

// Verification is the outcome of authorization verification.
type Verification struct {
	Verified bool
	Reason   string
}

// Scope is the parsed and limited extraction scope of a request.
type Scope struct {
	RequestID       string
	IdentifierCount int
	TimeSpan        time.Duration
	Fields          []string
}

// Record is one data record offered for delivery.
type Record struct {
	Identifier string
	SubjectID  string
	At         time.Time
	Fields     map[string]string
}

// Package is the minimized delivery payload of one request.
type Package struct {
	ID        string
	RequestID string
	Records   []Record
	CreatedAt time.Time
	Status    string
}

// Receipt is the delivery acknowledgement of one package.
type Receipt struct {
	PackageID   string
	RequestID   string
	DeliveredAt time.Time
	RecordCount int
}

// Notification is one requester notification record.
type Notification struct {
	RequestID string
	SentAt    time.Time
	Resent    bool
}

// RequestStats reports the per-request counters of the gate.
type RequestStats struct {
	RequestID     string
	Identifiers   int
	Packages      int
	Notifications int
	Delivered     bool
}

type auditEvent struct {
	RequestID string    `json:"request_id"`
	At        time.Time `json:"at"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail,omitempty"`
}

type notificationWithdrawal struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

type requestState struct {
	request               Request
	scope                 Scope
	hasScope              bool
	pkg                   Package
	hasPackage            bool
	packageCount          int
	receipt               Receipt
	hasReceipt            bool
	notifications         []Notification
	notificationAttempted bool
	withdrawals           []notificationWithdrawal
	audit                 []auditEvent
}

// LegalRequestGate is the legal request admission and minimization gate.
type LegalRequestGate struct {
	mu       sync.Mutex
	cfg      RequestGateConfig
	now      time.Time
	requests map[string]*requestState
}

// NewLegalRequestGate builds an empty gate with the given authority lists.
func NewLegalRequestGate(cfg RequestGateConfig) *LegalRequestGate {
	return &LegalRequestGate{
		cfg:      normalizeConfig(cfg),
		now:      time.Now(),
		requests: make(map[string]*requestState),
	}
}

// SetNow injects the clock used by verification and delivery.
func (g *LegalRequestGate) SetNow(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = now
}

// AcceptRequest records one legal request and deduplicates by request ID.
func (g *LegalRequestGate) AcceptRequest(spec RequestSpec) (Request, error) {
	spec.ID = strings.TrimSpace(spec.ID)
	spec.Authority = strings.TrimSpace(spec.Authority)
	spec.LegalBasis = strings.TrimSpace(spec.LegalBasis)
	spec.Jurisdiction = strings.TrimSpace(spec.Jurisdiction)

	if spec.ID == "" {
		return Request{}, ErrInvalidRequest
	}
	if spec.Authority == "" {
		return Request{}, ErrInvalidAuthority
	}
	if spec.LegalBasis == "" {
		return Request{}, ErrInvalidLegalBasis
	}
	if spec.Jurisdiction == "" {
		return Request{}, ErrInvalidJurisdiction
	}
	if !spec.StartAt.Before(spec.EndAt) {
		return Request{}, ErrInvalidTimeRange
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if len(spec.Identifiers) > g.cfg.MaxIdentifiers {
		return Request{}, ErrScopeTooLarge
	}

	if existing, ok := g.requests[spec.ID]; ok {
		if !sameRequestSpec(existing.request, spec) {
			g.addAuditLocked(existing, "accept_conflict", "")
			return Request{}, ErrDuplicateRequest
		}
		duplicate := cloneRequest(existing.request)
		duplicate.Duplicate = true
		g.addAuditLocked(existing, "accept_duplicate", "")
		return duplicate, nil
	}

	state := &requestState{
		request: Request{
			ID:                     spec.ID,
			Authority:              spec.Authority,
			LegalBasis:             spec.LegalBasis,
			Jurisdiction:           spec.Jurisdiction,
			StartAt:                spec.StartAt,
			EndAt:                  spec.EndAt,
			Identifiers:            cloneStrings(spec.Identifiers),
			Fields:                 cloneStrings(spec.Fields),
			AuthorizationExpiresAt: spec.AuthorizationExpiresAt,
			Gagged:                 spec.Gagged,
			GagUntil:               spec.GagUntil,
			Status:                 RequestAccepted,
		},
	}
	g.requests[spec.ID] = state
	g.addAuditLocked(state, "accepted", "")
	return cloneRequest(state.request), nil
}

// VerifyAuthorization checks the authority, legal basis, jurisdiction and
// authorization validity of a request.
func (g *LegalRequestGate) VerifyAuthorization(requestID string) (Verification, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return Verification{}, err
	}
	if !containsString(g.cfg.AllowedAuthorities, state.request.Authority) {
		g.addAuditLocked(state, "verify_rejected", "authority")
		return Verification{}, ErrInvalidAuthority
	}
	if !containsString(g.cfg.AllowedLegalBases, state.request.LegalBasis) {
		g.addAuditLocked(state, "verify_rejected", "legal_basis")
		return Verification{}, ErrInvalidLegalBasis
	}
	if !containsString(g.cfg.AllowedJurisdictions, state.request.Jurisdiction) {
		g.addAuditLocked(state, "verify_rejected", "jurisdiction")
		return Verification{}, ErrInvalidJurisdiction
	}
	if g.authorizationExpired(state.request) {
		g.addAuditLocked(state, "verify_rejected", "authorization_expired")
		return Verification{}, ErrAuthorizationExpired
	}

	if state.request.Status == RequestAccepted {
		state.request.Status = RequestVerified
	}
	g.addAuditLocked(state, "verified", "")
	return Verification{Verified: true}, nil
}

// Approve marks a verified request as approved by the given approver.
func (g *LegalRequestGate) Approve(requestID, approver string) (Request, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return Request{}, err
	}
	if state.request.Status == RequestApproved || state.request.Status == RequestDelivered {
		return Request{}, ErrAlreadyApproved
	}
	if state.request.Status != RequestVerified {
		return Request{}, ErrNotVerified
	}
	if strings.TrimSpace(approver) == "" {
		return Request{}, ErrInvalidApprover
	}
	if g.authorizationExpired(state.request) {
		g.addAuditLocked(state, "approval_rejected", "authorization_expired")
		return Request{}, ErrAuthorizationExpired
	}

	state.request.Status = RequestApproved
	g.addAuditLocked(state, "approved", strings.TrimSpace(approver))
	return cloneRequest(state.request), nil
}

// ResolveScope parses the request scope and enforces the identifier and time
// span limits.
func (g *LegalRequestGate) ResolveScope(requestID string) (Scope, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return Scope{}, err
	}
	scope, err := g.resolveScopeLocked(state)
	if err != nil {
		return Scope{}, err
	}
	return cloneScope(scope), nil
}

// SubmitDelivery builds a minimized package from the offered records.
func (g *LegalRequestGate) SubmitDelivery(requestID string, records []Record) (Package, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return Package{}, err
	}
	if state.request.Status == RequestDelivered || state.hasReceipt ||
		(state.hasPackage && state.pkg.Status == PackageDelivered) {
		return Package{}, ErrAlreadyDelivered
	}
	if state.request.Status != RequestApproved {
		return Package{}, ErrNotApproved
	}
	if g.authorizationExpired(state.request) {
		g.addAuditLocked(state, "package_rejected", "authorization_expired")
		return Package{}, ErrAuthorizationExpired
	}
	if state.hasPackage {
		return clonePackage(state.pkg), nil
	}

	scope, err := g.resolveScopeLocked(state)
	if err != nil {
		return Package{}, err
	}
	if len(records) > g.cfg.MaxPackageRecords {
		g.addAuditLocked(state, "package_rejected", "package_too_large")
		return Package{}, ErrPackageTooLarge
	}

	offeredIdentifiers := make(map[string]struct{}, len(state.request.Identifiers))
	for _, identifier := range state.request.Identifiers {
		offeredIdentifiers[identifier] = struct{}{}
	}
	subjects := make(map[string]string)
	minimized := make([]Record, 0, len(records))
	for _, record := range records {
		if _, ok := offeredIdentifiers[record.Identifier]; !ok {
			g.addAuditLocked(state, "package_rejected", "identifier_out_of_scope")
			return Package{}, ErrOutOfScope
		}
		if record.At.Before(state.request.StartAt) || record.At.After(state.request.EndAt) {
			g.addAuditLocked(state, "package_rejected", "time_out_of_scope")
			return Package{}, ErrOutOfScope
		}
		if previous, ok := subjects[record.Identifier]; ok && previous != record.SubjectID {
			g.addAuditLocked(state, "package_rejected", "ambiguous_subject")
			return Package{}, ErrAmbiguousSubject
		}
		subjects[record.Identifier] = record.SubjectID

		fields := make(map[string]string)
		for _, field := range scope.Fields {
			if value, ok := record.Fields[field]; ok {
				fields[field] = value
			}
		}
		minimized = append(minimized, Record{
			Identifier: record.Identifier,
			SubjectID:  record.SubjectID,
			At:         record.At,
			Fields:     fields,
		})
	}

	packageCount := state.packageCount + 1
	pkg := Package{
		ID:        fmt.Sprintf("pkg-%s-%d", state.request.ID, packageCount),
		RequestID: state.request.ID,
		Records:   minimized,
		CreatedAt: g.now,
		Status:    PackagePrepared,
	}
	state.pkg = clonePackage(pkg)
	state.hasPackage = true
	state.packageCount = packageCount
	g.addAuditLocked(state, "package_prepared", pkg.ID)
	return clonePackage(pkg), nil
}

// Deliver releases the prepared package once and returns a receipt.
func (g *LegalRequestGate) Deliver(requestID string) (Receipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return Receipt{}, err
	}
	if state.request.Status == RequestDelivered || state.hasReceipt ||
		(state.hasPackage && state.pkg.Status == PackageDelivered) {
		return Receipt{}, ErrAlreadyDelivered
	}
	if state.request.Status != RequestApproved {
		return Receipt{}, ErrNotApproved
	}
	if !state.hasPackage {
		return Receipt{}, ErrNoPackage
	}
	if g.authorizationExpired(state.request) {
		g.addAuditLocked(state, "delivery_rejected", "authorization_expired")
		return Receipt{}, ErrAuthorizationExpired
	}

	state.pkg.Status = PackageDelivered
	state.request.Status = RequestDelivered
	receipt := Receipt{
		PackageID:   state.pkg.ID,
		RequestID:   state.request.ID,
		DeliveredAt: g.now,
		RecordCount: len(state.pkg.Records),
	}
	state.receipt = receipt
	state.hasReceipt = true
	g.addAuditLocked(state, "delivered", receipt.PackageID)
	return receipt, nil
}

// PackageOf returns the prepared package of a request.
func (g *LegalRequestGate) PackageOf(requestID string) (Package, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, ok := g.requests[requestID]
	if !ok || !state.hasPackage {
		return Package{}, false
	}
	return clonePackage(state.pkg), true
}

// RequestNotification sends the requester notification unless a gag order is
// still active.
func (g *LegalRequestGate) RequestNotification(requestID string, at time.Time) (Notification, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return Notification{}, err
	}
	if state.request.Gagged && at.Before(state.request.GagUntil) {
		state.notificationAttempted = true
		state.audit = append(state.audit, auditEvent{
			RequestID: requestID,
			At:        at,
			Action:    "notification_blocked",
			Detail:    "gag_order",
		})
		return Notification{}, ErrGagged
	}

	notification := Notification{
		RequestID: requestID,
		SentAt:    at,
		Resent:    state.notificationAttempted,
	}
	state.notificationAttempted = true
	state.notifications = append(state.notifications, notification)
	state.audit = append(state.audit, auditEvent{
		RequestID: requestID,
		At:        at,
		Action:    "notification_sent",
	})
	return notification, nil
}

// WithdrawNotification withdraws a previously sent notification and keeps the
// withdrawal record.
func (g *LegalRequestGate) WithdrawNotification(requestID, reason string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return err
	}
	state.withdrawals = append(state.withdrawals, notificationWithdrawal{
		At:     g.now,
		Reason: reason,
	})
	state.audit = append(state.audit, auditEvent{
		RequestID: requestID,
		At:        g.now,
		Action:    "notification_withdrawn",
		Detail:    reason,
	})
	return nil
}

// RequestOf returns one request by identifier.
func (g *LegalRequestGate) RequestOf(requestID string) (Request, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, ok := g.requests[requestID]
	if !ok {
		return Request{}, false
	}
	return cloneRequest(state.request), true
}

// Stats reports the counters of one request.
func (g *LegalRequestGate) Stats(requestID string) (RequestStats, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state, err := g.stateLocked(requestID)
	if err != nil {
		return RequestStats{}, err
	}
	return RequestStats{
		RequestID:     requestID,
		Identifiers:   len(state.request.Identifiers),
		Packages:      state.packageCount,
		Notifications: len(state.notifications),
		Delivered:     state.request.Status == RequestDelivered,
	}, nil
}

// Requests reports the number of distinct requests.
func (g *LegalRequestGate) Requests() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests)
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type snapshotState struct {
	Now      time.Time         `json:"now"`
	Config   RequestGateConfig `json:"config"`
	Requests []snapshotRequest `json:"requests"`
}

type snapshotRequest struct {
	Request               Request                  `json:"request"`
	Scope                 *Scope                   `json:"scope,omitempty"`
	Package               *Package                 `json:"package,omitempty"`
	PackageCount          int                      `json:"package_count"`
	Receipt               *Receipt                 `json:"receipt,omitempty"`
	Notifications         []Notification           `json:"notifications,omitempty"`
	NotificationAttempted bool                     `json:"notification_attempted,omitempty"`
	Withdrawals           []notificationWithdrawal `json:"withdrawals,omitempty"`
	Audit                 []auditEvent             `json:"audit,omitempty"`
}

// Snapshot serialises the complete gate state.
func (g *LegalRequestGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ids := make([]string, 0, len(g.requests))
	for id := range g.requests {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	state := snapshotState{
		Now:      g.now,
		Config:   cloneConfig(g.cfg),
		Requests: make([]snapshotRequest, 0, len(ids)),
	}
	for _, id := range ids {
		source := g.requests[id]
		item := snapshotRequest{
			Request:               cloneRequest(source.request),
			PackageCount:          source.packageCount,
			Notifications:         cloneNotifications(source.notifications),
			NotificationAttempted: source.notificationAttempted,
			Withdrawals:           cloneWithdrawals(source.withdrawals),
			Audit:                 cloneAudit(source.audit),
		}
		if source.hasScope {
			scope := cloneScope(source.scope)
			item.Scope = &scope
		}
		if source.hasPackage {
			pkg := clonePackage(source.pkg)
			item.Package = &pkg
		}
		if source.hasReceipt {
			receipt := source.receipt
			item.Receipt = &receipt
		}
		state.Requests = append(state.Requests, item)
	}

	stateData, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: fmt.Sprintf("%x", sha256.Sum256(stateData)),
		State:    json.RawMessage(stateData),
	}
	return json.Marshal(envelope)
}

// Restore replaces the gate state from a snapshot payload.
func (g *LegalRequestGate) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := decodeStrictJSON(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.State) == 0 || envelope.Checksum == "" {
		return ErrBadSnapshot
	}
	if envelope.Checksum != fmt.Sprintf("%x", sha256.Sum256(envelope.State)) {
		return ErrBadSnapshot
	}

	var snapshot snapshotState
	if err := decodeStrictJSON(envelope.State, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	cfg := normalizeConfig(snapshot.Config)
	requests := make(map[string]*requestState, len(snapshot.Requests))
	for _, item := range snapshot.Requests {
		if err := validateSnapshotRequest(item, cfg); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := requests[item.Request.ID]; exists {
			return ErrBadSnapshot
		}
		restored := &requestState{
			request:               cloneRequest(item.Request),
			packageCount:          item.PackageCount,
			notifications:         cloneNotifications(item.Notifications),
			notificationAttempted: item.NotificationAttempted,
			withdrawals:           cloneWithdrawals(item.Withdrawals),
			audit:                 cloneAudit(item.Audit),
		}
		if item.Scope != nil {
			restored.scope = cloneScope(*item.Scope)
			restored.hasScope = true
		}
		if item.Package != nil {
			restored.pkg = clonePackage(*item.Package)
			restored.hasPackage = true
		}
		if item.Receipt != nil {
			restored.receipt = *item.Receipt
			restored.hasReceipt = true
		}
		requests[restored.request.ID] = restored
	}

	g.mu.Lock()
	g.cfg = cfg
	g.now = snapshot.Now
	g.requests = requests
	g.mu.Unlock()
	return nil
}

func (g *LegalRequestGate) stateLocked(requestID string) (*requestState, error) {
	state, ok := g.requests[requestID]
	if !ok {
		return nil, ErrRequestNotFound
	}
	return state, nil
}

func (g *LegalRequestGate) resolveScopeLocked(state *requestState) (Scope, error) {
	if len(state.request.Identifiers) > g.cfg.MaxIdentifiers {
		g.addAuditLocked(state, "scope_rejected", "identifier_limit")
		return Scope{}, ErrScopeTooLarge
	}
	span := state.request.EndAt.Sub(state.request.StartAt)
	if span > g.cfg.MaxTimeSpan {
		g.addAuditLocked(state, "scope_rejected", "time_span_limit")
		return Scope{}, ErrScopeTooLarge
	}

	scope := Scope{
		RequestID:       state.request.ID,
		IdentifierCount: len(state.request.Identifiers),
		TimeSpan:        span,
		Fields:          cloneStrings(state.request.Fields),
	}
	state.scope = cloneScope(scope)
	state.hasScope = true
	g.addAuditLocked(state, "scope_resolved", "")
	return scope, nil
}

func (g *LegalRequestGate) authorizationExpired(request Request) bool {
	return !g.now.Before(request.AuthorizationExpiresAt)
}

func (g *LegalRequestGate) addAuditLocked(state *requestState, action, detail string) {
	state.audit = append(state.audit, auditEvent{
		RequestID: state.request.ID,
		At:        g.now,
		Action:    action,
		Detail:    detail,
	})
}

func validateSnapshotRequest(item snapshotRequest, cfg RequestGateConfig) error {
	request := item.Request
	if strings.TrimSpace(request.ID) == "" ||
		strings.TrimSpace(request.Authority) == "" ||
		strings.TrimSpace(request.LegalBasis) == "" ||
		strings.TrimSpace(request.Jurisdiction) == "" ||
		!request.StartAt.Before(request.EndAt) ||
		!validRequestStatus(request.Status) ||
		len(request.Identifiers) > cfg.MaxIdentifiers ||
		item.PackageCount < 0 || item.PackageCount > 1 {
		return ErrBadSnapshot
	}
	if item.Scope != nil {
		if item.Scope.RequestID != request.ID || item.Scope.IdentifierCount != len(request.Identifiers) {
			return ErrBadSnapshot
		}
	}
	if item.Package == nil && item.PackageCount != 0 {
		return ErrBadSnapshot
	}
	if item.Package != nil {
		if item.PackageCount != 1 || item.Package.RequestID != request.ID ||
			item.Package.ID == "" || !validPackageStatus(item.Package.Status) ||
			len(item.Package.Records) > cfg.MaxPackageRecords {
			return ErrBadSnapshot
		}
	}
	if item.Receipt != nil {
		if item.Package == nil || item.Receipt.RequestID != request.ID ||
			item.Receipt.PackageID != item.Package.ID ||
			item.Receipt.RecordCount != len(item.Package.Records) {
			return ErrBadSnapshot
		}
	}
	if request.Status == RequestDelivered {
		if item.Package == nil || item.Package.Status != PackageDelivered || item.Receipt == nil {
			return ErrBadSnapshot
		}
	} else if item.Package != nil && item.Package.Status == PackageDelivered {
		return ErrBadSnapshot
	}
	for _, notification := range item.Notifications {
		if notification.RequestID != request.ID {
			return ErrBadSnapshot
		}
	}
	return nil
}

func validRequestStatus(status string) bool {
	switch status {
	case RequestAccepted, RequestVerified, RequestApproved, RequestDelivered, RequestRejected:
		return true
	default:
		return false
	}
}

func validPackageStatus(status string) bool {
	return status == PackagePrepared || status == PackageDelivered
}

func normalizeConfig(cfg RequestGateConfig) RequestGateConfig {
	cfg.AllowedAuthorities = cloneTrimmedStrings(cfg.AllowedAuthorities)
	cfg.AllowedLegalBases = cloneTrimmedStrings(cfg.AllowedLegalBases)
	cfg.AllowedJurisdictions = cloneTrimmedStrings(cfg.AllowedJurisdictions)
	if cfg.MaxIdentifiers <= 0 {
		cfg.MaxIdentifiers = DefaultMaxIdentifiers
	}
	if cfg.MaxTimeSpan <= 0 {
		cfg.MaxTimeSpan = DefaultMaxTimeSpan
	}
	if cfg.MaxPackageRecords <= 0 {
		cfg.MaxPackageRecords = DefaultMaxPackageRecords
	}
	return cfg
}

func cloneConfig(cfg RequestGateConfig) RequestGateConfig {
	cfg.AllowedAuthorities = cloneStrings(cfg.AllowedAuthorities)
	cfg.AllowedLegalBases = cloneStrings(cfg.AllowedLegalBases)
	cfg.AllowedJurisdictions = cloneStrings(cfg.AllowedJurisdictions)
	return cfg
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func sameRequestSpec(request Request, spec RequestSpec) bool {
	return request.ID == spec.ID &&
		request.Authority == spec.Authority &&
		request.LegalBasis == spec.LegalBasis &&
		request.Jurisdiction == spec.Jurisdiction &&
		request.StartAt.Equal(spec.StartAt) &&
		request.EndAt.Equal(spec.EndAt) &&
		sameStringSet(request.Identifiers, spec.Identifiers) &&
		sameStringSet(request.Fields, spec.Fields) &&
		request.AuthorizationExpiresAt.Equal(spec.AuthorizationExpiresAt) &&
		request.Gagged == spec.Gagged &&
		request.GagUntil.Equal(spec.GagUntil)
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	leftCopy := cloneStrings(left)
	rightCopy := cloneStrings(right)
	sort.Strings(leftCopy)
	sort.Strings(rightCopy)
	for i := range leftCopy {
		if leftCopy[i] != rightCopy[i] {
			return false
		}
	}
	return true
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func cloneTrimmedStrings(values []string) []string {
	if values == nil {
		return nil
	}
	cloned := make([]string, len(values))
	for i, value := range values {
		cloned[i] = strings.TrimSpace(value)
	}
	return cloned
}

func cloneRequest(request Request) Request {
	request.Identifiers = cloneStrings(request.Identifiers)
	request.Fields = cloneStrings(request.Fields)
	return request
}

func cloneScope(scope Scope) Scope {
	scope.Fields = cloneStrings(scope.Fields)
	return scope
}

func cloneRecord(record Record) Record {
	if record.Fields == nil {
		return Record{
			Identifier: record.Identifier,
			SubjectID:  record.SubjectID,
			At:         record.At,
		}
	}
	fields := make(map[string]string, len(record.Fields))
	for key, value := range record.Fields {
		fields[key] = value
	}
	record.Fields = fields
	return record
}

func clonePackage(pkg Package) Package {
	if pkg.Records == nil {
		return Package{
			ID:        pkg.ID,
			RequestID: pkg.RequestID,
			CreatedAt: pkg.CreatedAt,
			Status:    pkg.Status,
		}
	}
	records := make([]Record, len(pkg.Records))
	for i, record := range pkg.Records {
		records[i] = cloneRecord(record)
	}
	pkg.Records = records
	return pkg
}

func cloneNotifications(notifications []Notification) []Notification {
	if notifications == nil {
		return nil
	}
	return append([]Notification(nil), notifications...)
}

func cloneWithdrawals(withdrawals []notificationWithdrawal) []notificationWithdrawal {
	if withdrawals == nil {
		return nil
	}
	return append([]notificationWithdrawal(nil), withdrawals...)
}

func cloneAudit(events []auditEvent) []auditEvent {
	if events == nil {
		return nil
	}
	return append([]auditEvent(nil), events...)
}

func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}
