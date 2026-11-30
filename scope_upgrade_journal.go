package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const snapshotFormatVersion = 1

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

type grantKey struct {
	userID   string
	clientID string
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
	cfg          JournalConfig
	now          time.Time
	grants       map[grantKey]*grantRecord
	requests     map[string]*upgradeRecord
	requestOrder []string
	clients      map[string]bool
	mu           sync.Mutex
}

type snapshotDocument struct {
	Format   int               `json:"format"`
	Grants   []snapshotGrant   `json:"grants"`
	Requests []snapshotRequest `json:"requests"`
	Clients  map[string]bool   `json:"clients,omitempty"`
}

type snapshotGrant struct {
	UserID    string           `json:"user_id"`
	ClientID  string           `json:"client_id"`
	Scopes    []string         `json:"scopes"`
	Version   int              `json:"version"`
	UpdatedAt time.Time        `json:"updated_at"`
	History   []ConsentVersion `json:"history"`
}

type snapshotRequest struct {
	State  UpgradeState `json:"state"`
	Scopes []string     `json:"scopes"`
}

// NewScopeUpgradeJournal builds an empty journal.
func NewScopeUpgradeJournal(cfg JournalConfig) *ScopeUpgradeJournal {
	return &ScopeUpgradeJournal{
		cfg:      normalizeJournalConfig(cfg),
		grants:   make(map[grantKey]*grantRecord),
		requests: make(map[string]*upgradeRecord),
		clients:  make(map[string]bool),
	}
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
	j.mu.Lock()
	defer j.mu.Unlock()
	j.now = now
}

// SetClientActive enables or disables upgrades for one client.
func (j *ScopeUpgradeJournal) SetClientActive(clientID string, active bool) error {
	if isBlank(clientID) {
		return ErrInvalidClient
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.clients[clientID] = active
	return nil
}

// Authorize records the first authorization of one user for one client.
func (j *ScopeUpgradeJournal) Authorize(req GrantRequest) (GrantState, error) {
	if isBlank(req.UserID) || isBlank(req.ClientID) {
		return GrantState{}, ErrInvalidGrant
	}
	scopes, err := canonicalScopes(req.Scopes, ErrInvalidGrant, false)
	if err != nil {
		return GrantState{}, err
	}
	if len(scopes) > j.cfg.MaxScopesPerGrant {
		return GrantState{}, ErrScopeLimit
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	key := grantKey{userID: req.UserID, clientID: req.ClientID}
	if _, ok := j.grants[key]; ok {
		return GrantState{}, ErrAlreadyAuthorized
	}

	now := j.currentTimeLocked()
	state := GrantState{
		UserID:    req.UserID,
		ClientID:  req.ClientID,
		Scopes:    scopes,
		Version:   1,
		UpdatedAt: now,
	}
	j.grants[key] = &grantRecord{
		state: state,
		history: []ConsentVersion{{
			Version: 1,
			Kind:    ConsentKindAuthorize,
			Scopes:  cloneStrings(scopes),
			At:      now,
		}},
	}
	return cloneGrantState(state), nil
}

// RequestUpgrade accepts one incremental scope upgrade request.
func (j *ScopeUpgradeJournal) RequestUpgrade(req UpgradeRequest) (UpgradeState, error) {
	if isBlank(req.RequestID) || isBlank(req.UserID) || isBlank(req.ClientID) {
		return UpgradeState{}, ErrInvalidUpgrade
	}
	scopes, err := canonicalScopes(req.Scopes, ErrInvalidUpgrade, false)
	if err != nil {
		return UpgradeState{}, err
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	if existing, ok := j.requests[req.RequestID]; ok {
		if existing.state.UserID == req.UserID &&
			existing.state.ClientID == req.ClientID &&
			equalStringSlices(existing.scopes, scopes) {
			return cloneUpgradeState(existing.state), nil
		}
		return UpgradeState{}, ErrDuplicateRequest
	}

	key := grantKey{userID: req.UserID, clientID: req.ClientID}
	grant, ok := j.grants[key]
	if !ok {
		return UpgradeState{}, ErrNotAuthorized
	}
	if !j.clientActiveLocked(req.ClientID) {
		return UpgradeState{}, ErrClientInactive
	}

	added, already := scopeDifference(scopes, grant.state.Scopes)
	if len(added) == 0 {
		return UpgradeState{}, ErrNothingToUpgrade
	}
	union := unionScopes(grant.state.Scopes, added)
	if len(union) > j.cfg.MaxScopesPerGrant {
		return UpgradeState{}, ErrScopeLimit
	}
	if len(grant.history) >= j.cfg.MaxConsentVersions {
		return UpgradeState{}, ErrVersionLimit
	}
	if j.pendingCountLocked(req.UserID, req.ClientID) >= j.cfg.MaxPendingUpgrades {
		return UpgradeState{}, ErrPendingLimit
	}

	state := UpgradeState{
		RequestID: req.RequestID,
		UserID:    req.UserID,
		ClientID:  req.ClientID,
		Added:     cloneStrings(added),
		Already:   cloneStrings(already),
		State:     UpgradePending,
		Version:   grant.state.Version,
	}
	j.requests[req.RequestID] = &upgradeRecord{
		state:  state,
		scopes: cloneStrings(scopes),
	}
	j.requestOrder = append(j.requestOrder, req.RequestID)
	return cloneUpgradeState(state), nil
}

// Diff reports the new scopes of one upgrade request.
func (j *ScopeUpgradeJournal) Diff(requestID string) ([]string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	request, ok := j.requests[requestID]
	if !ok {
		return nil, ErrRequestNotFound
	}
	if request.state.State != UpgradePending {
		return cloneStrings(request.state.Added), nil
	}

	grant, ok := j.grants[grantKey{userID: request.state.UserID, clientID: request.state.ClientID}]
	if !ok {
		return cloneStrings(request.state.Added), nil
	}
	added, _ := scopeDifference(request.scopes, grant.state.Scopes)
	return cloneStrings(added), nil
}

// Confirm commits one pending upgrade request.
func (j *ScopeUpgradeJournal) Confirm(userID, clientID, requestID string) (UpgradeState, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	request, ok := j.requests[requestID]
	if !ok || request.state.UserID != userID || request.state.ClientID != clientID {
		return UpgradeState{}, ErrRequestNotFound
	}
	if request.state.State != UpgradePending {
		return UpgradeState{}, ErrNotPending
	}

	key := grantKey{userID: userID, clientID: clientID}
	grant, ok := j.grants[key]
	if !ok {
		return UpgradeState{}, ErrNotAuthorized
	}
	if !j.clientActiveLocked(clientID) {
		return UpgradeState{}, ErrClientInactive
	}

	added, already := scopeDifference(request.scopes, grant.state.Scopes)
	if len(added) == 0 {
		request.state.Added = make([]string, 0)
		request.state.Already = cloneStrings(already)
		request.state.State = UpgradeClosed
		request.state.Version = grant.state.Version
		request.state.Reason = ""
		return cloneUpgradeState(request.state), nil
	}

	union := unionScopes(grant.state.Scopes, added)
	if len(union) > j.cfg.MaxScopesPerGrant {
		return UpgradeState{}, ErrScopeLimit
	}
	if len(grant.history) >= j.cfg.MaxConsentVersions {
		return UpgradeState{}, ErrVersionLimit
	}

	now := j.currentTimeLocked()
	version := grant.state.Version + 1
	grant.state.Scopes = cloneStrings(union)
	grant.state.Version = version
	grant.state.UpdatedAt = now
	grant.history = append(grant.history, ConsentVersion{
		Version: version,
		Kind:    ConsentKindUpgrade,
		Scopes:  cloneStrings(union),
		At:      now,
	})

	request.state.Added = cloneStrings(added)
	request.state.Already = cloneStrings(already)
	request.state.State = UpgradeExtended
	request.state.Version = version
	request.state.Reason = ""
	return cloneUpgradeState(request.state), nil
}

// Reject closes one pending upgrade request without changing the grant.
func (j *ScopeUpgradeJournal) Reject(userID, clientID, requestID, reason string) (UpgradeState, error) {
	if isBlank(reason) {
		return UpgradeState{}, ErrReasonRequired
	}

	j.mu.Lock()
	defer j.mu.Unlock()

	request, ok := j.requests[requestID]
	if !ok || request.state.UserID != userID || request.state.ClientID != clientID {
		return UpgradeState{}, ErrRequestNotFound
	}
	if request.state.State != UpgradePending {
		return UpgradeState{}, ErrNotPending
	}

	grant, ok := j.grants[grantKey{userID: userID, clientID: clientID}]
	if !ok {
		return UpgradeState{}, ErrNotAuthorized
	}

	request.state.State = UpgradeRejected
	request.state.Reason = reason
	request.state.Version = grant.state.Version
	return cloneUpgradeState(request.state), nil
}

// Revoke removes scopes from the current grant.
func (j *ScopeUpgradeJournal) Revoke(userID, clientID string, scopes []string) (GrantState, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	grant, ok := j.grants[grantKey{userID: userID, clientID: clientID}]
	if !ok {
		return GrantState{}, ErrNotAuthorized
	}
	if len(scopes) == 0 {
		return GrantState{}, ErrScopeNotGranted
	}

	toRemove := make(map[string]struct{}, len(scopes))
	for _, scope := range scopes {
		if isBlank(scope) || !containsScope(grant.state.Scopes, scope) {
			return GrantState{}, ErrScopeNotGranted
		}
		toRemove[scope] = struct{}{}
	}

	remaining := make([]string, 0, len(grant.state.Scopes))
	for _, scope := range grant.state.Scopes {
		if _, remove := toRemove[scope]; !remove {
			remaining = append(remaining, scope)
		}
	}
	sort.Strings(remaining)

	now := j.currentTimeLocked()
	version := grant.state.Version + 1
	grant.state.Scopes = cloneStrings(remaining)
	grant.state.Version = version
	grant.state.UpdatedAt = now
	appendHistoryLocked(grant, ConsentVersion{
		Version: version,
		Kind:    ConsentKindRevoke,
		Scopes:  cloneStrings(remaining),
		At:      now,
	}, j.cfg.MaxConsentVersions)

	return cloneGrantState(grant.state), nil
}

// Scopes reports the current grant of one user and client.
func (j *ScopeUpgradeJournal) Scopes(userID, clientID string) (GrantState, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()

	grant, ok := j.grants[grantKey{userID: userID, clientID: clientID}]
	if !ok {
		return GrantState{}, false
	}
	return cloneGrantState(grant.state), true
}

// History lists the consent versions of one grant in ascending order.
func (j *ScopeUpgradeJournal) History(userID, clientID string) []ConsentVersion {
	j.mu.Lock()
	defer j.mu.Unlock()

	grant, ok := j.grants[grantKey{userID: userID, clientID: clientID}]
	if !ok {
		return nil
	}
	return cloneConsentVersions(grant.history)
}

// PendingUpgrades lists the pending upgrade requests of one grant.
func (j *ScopeUpgradeJournal) PendingUpgrades(userID, clientID string) []UpgradeState {
	j.mu.Lock()
	defer j.mu.Unlock()

	pending := make([]UpgradeState, 0)
	for _, requestID := range j.requestOrder {
		request, ok := j.requests[requestID]
		if !ok ||
			request.state.State != UpgradePending ||
			request.state.UserID != userID ||
			request.state.ClientID != clientID {
			continue
		}
		pending = append(pending, cloneUpgradeState(request.state))
	}
	return pending
}

// PurgeClient removes every grant and request of one client.
func (j *ScopeUpgradeJournal) PurgeClient(clientID string) int {
	j.mu.Lock()
	defer j.mu.Unlock()

	removed := 0
	for key := range j.grants {
		if key.clientID == clientID {
			delete(j.grants, key)
			removed++
		}
	}
	for requestID, request := range j.requests {
		if request.state.ClientID == clientID {
			delete(j.requests, requestID)
		}
	}

	order := j.requestOrder[:0]
	for _, requestID := range j.requestOrder {
		if _, ok := j.requests[requestID]; ok {
			order = append(order, requestID)
		}
	}
	j.requestOrder = order
	delete(j.clients, clientID)
	return removed
}

// Snapshot exports grants, consent versions and upgrade requests.
func (j *ScopeUpgradeJournal) Snapshot() ([]byte, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	keys := make([]grantKey, 0, len(j.grants))
	for key := range j.grants {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, k int) bool {
		if keys[i].userID != keys[k].userID {
			return keys[i].userID < keys[k].userID
		}
		return keys[i].clientID < keys[k].clientID
	})

	document := snapshotDocument{
		Format:   snapshotFormatVersion,
		Grants:   make([]snapshotGrant, 0, len(keys)),
		Requests: make([]snapshotRequest, 0, len(j.requests)),
		Clients:  make(map[string]bool, len(j.clients)),
	}
	for _, key := range keys {
		grant := j.grants[key]
		document.Grants = append(document.Grants, snapshotGrant{
			UserID:    grant.state.UserID,
			ClientID:  grant.state.ClientID,
			Scopes:    cloneStrings(grant.state.Scopes),
			Version:   grant.state.Version,
			UpdatedAt: grant.state.UpdatedAt,
			History:   cloneConsentVersions(grant.history),
		})
	}
	for _, requestID := range j.requestOrder {
		request, ok := j.requests[requestID]
		if !ok {
			continue
		}
		document.Requests = append(document.Requests, snapshotRequest{
			State:  cloneUpgradeState(request.state),
			Scopes: cloneStrings(request.scopes),
		})
	}
	for clientID, active := range j.clients {
		document.Clients[clientID] = active
	}

	data, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	if len(data) > j.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the journal state from a snapshot payload.
func (j *ScopeUpgradeJournal) Restore(data []byte) error {
	if len(data) > j.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var document snapshotDocument
	if err := decoder.Decode(&document); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if document.Format != snapshotFormatVersion {
		return ErrBadSnapshot
	}
	if document.Grants == nil || document.Requests == nil {
		return ErrBadSnapshot
	}

	grants := make(map[grantKey]*grantRecord, len(document.Grants))
	for _, item := range document.Grants {
		if isBlank(item.UserID) || isBlank(item.ClientID) || item.Version < 1 || len(item.History) == 0 {
			return ErrBadSnapshot
		}
		scopes, err := canonicalScopes(item.Scopes, ErrBadSnapshot, true)
		if err != nil || len(scopes) > j.cfg.MaxScopesPerGrant {
			return ErrBadSnapshot
		}
		if len(item.History) > j.cfg.MaxConsentVersions {
			return ErrBadSnapshot
		}

		history := make([]ConsentVersion, 0, len(item.History))
		previousVersion := 0
		for _, consent := range item.History {
			if consent.Version <= previousVersion || consent.Kind == "" {
				return ErrBadSnapshot
			}
			switch consent.Kind {
			case ConsentKindAuthorize, ConsentKindUpgrade, ConsentKindRevoke:
			default:
				return ErrBadSnapshot
			}
			consentScopes, err := canonicalScopes(consent.Scopes, ErrBadSnapshot, true)
			if err != nil || len(consentScopes) > j.cfg.MaxScopesPerGrant {
				return ErrBadSnapshot
			}
			previousVersion = consent.Version
			history = append(history, ConsentVersion{
				Version: consent.Version,
				Kind:    consent.Kind,
				Scopes:  consentScopes,
				At:      consent.At,
			})
		}
		if history[len(history)-1].Version != item.Version {
			return ErrBadSnapshot
		}
		if !equalStringSlices(scopes, history[len(history)-1].Scopes) {
			return ErrBadSnapshot
		}

		key := grantKey{userID: item.UserID, clientID: item.ClientID}
		if _, duplicate := grants[key]; duplicate {
			return ErrBadSnapshot
		}
		grants[key] = &grantRecord{
			state: GrantState{
				UserID:    item.UserID,
				ClientID:  item.ClientID,
				Scopes:    scopes,
				Version:   item.Version,
				UpdatedAt: item.UpdatedAt,
			},
			history: history,
		}
	}

	requests := make(map[string]*upgradeRecord, len(document.Requests))
	requestOrder := make([]string, 0, len(document.Requests))
	pendingCounts := make(map[grantKey]int)
	for _, item := range document.Requests {
		state := item.State
		if isBlank(state.RequestID) || isBlank(state.UserID) || isBlank(state.ClientID) ||
			state.Version < 1 || !validUpgradeState(state.State) {
			return ErrBadSnapshot
		}
		if _, duplicate := requests[state.RequestID]; duplicate {
			return ErrBadSnapshot
		}
		submitted, err := canonicalScopes(item.Scopes, ErrBadSnapshot, false)
		if err != nil || len(submitted) > j.cfg.MaxScopesPerGrant {
			return ErrBadSnapshot
		}
		added, err := canonicalScopes(state.Added, ErrBadSnapshot, true)
		if err != nil || len(added) > j.cfg.MaxScopesPerGrant {
			return ErrBadSnapshot
		}
		already, err := canonicalScopes(state.Already, ErrBadSnapshot, true)
		if err != nil || len(already) > j.cfg.MaxScopesPerGrant {
			return ErrBadSnapshot
		}
		key := grantKey{userID: state.UserID, clientID: state.ClientID}
		if _, ok := grants[key]; !ok {
			return ErrBadSnapshot
		}
		if state.State == UpgradePending {
			pendingCounts[key]++
			if pendingCounts[key] > j.cfg.MaxPendingUpgrades {
				return ErrBadSnapshot
			}
		}

		state.Added = added
		state.Already = already
		requests[state.RequestID] = &upgradeRecord{
			state:  cloneUpgradeState(state),
			scopes: submitted,
		}
		requestOrder = append(requestOrder, state.RequestID)
	}

	clients := make(map[string]bool, len(document.Clients))
	for clientID, active := range document.Clients {
		if isBlank(clientID) {
			return ErrBadSnapshot
		}
		clients[clientID] = active
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	j.grants = grants
	j.requests = requests
	j.requestOrder = requestOrder
	j.clients = clients
	return nil
}

func (j *ScopeUpgradeJournal) currentTimeLocked() time.Time {
	if j.now.IsZero() {
		return time.Now()
	}
	return j.now
}

func (j *ScopeUpgradeJournal) clientActiveLocked(clientID string) bool {
	active, configured := j.clients[clientID]
	return !configured || active
}

func (j *ScopeUpgradeJournal) pendingCountLocked(userID, clientID string) int {
	count := 0
	for _, request := range j.requests {
		if request.state.State == UpgradePending &&
			request.state.UserID == userID &&
			request.state.ClientID == clientID {
			count++
		}
	}
	return count
}

func validUpgradeState(state string) bool {
	switch state {
	case UpgradePending, UpgradeExtended, UpgradeRejected, UpgradeClosed:
		return true
	default:
		return false
	}
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func canonicalScopes(scopes []string, invalidError error, allowEmpty bool) ([]string, error) {
	if len(scopes) == 0 {
		if allowEmpty {
			return make([]string, 0), nil
		}
		return nil, invalidError
	}

	seen := make(map[string]struct{}, len(scopes))
	result := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if isBlank(scope) {
			return nil, invalidError
		}
		if _, duplicate := seen[scope]; duplicate {
			return nil, invalidError
		}
		seen[scope] = struct{}{}
		result = append(result, scope)
	}
	sort.Strings(result)
	return result, nil
}

func scopeDifference(submitted, granted []string) ([]string, []string) {
	added := make([]string, 0, len(submitted))
	already := make([]string, 0, len(submitted))
	for _, scope := range submitted {
		if containsScope(granted, scope) {
			already = append(already, scope)
		} else {
			added = append(added, scope)
		}
	}
	return added, already
}

func containsScope(scopes []string, target string) bool {
	index := sort.SearchStrings(scopes, target)
	return index < len(scopes) && scopes[index] == target
}

func unionScopes(current, added []string) []string {
	result := make([]string, 0, len(current)+len(added))
	result = append(result, current...)
	result = append(result, added...)
	sort.Strings(result)
	return result
}

func appendHistoryLocked(grant *grantRecord, consent ConsentVersion, limit int) {
	grant.history = append(grant.history, consent)
	if len(grant.history) > limit {
		grant.history = append([]ConsentVersion(nil), grant.history[len(grant.history)-limit:]...)
	}
}

func equalStringSlices(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func cloneGrantState(state GrantState) GrantState {
	state.Scopes = cloneStrings(state.Scopes)
	return state
}

func cloneUpgradeState(state UpgradeState) UpgradeState {
	state.Added = cloneStrings(state.Added)
	state.Already = cloneStrings(state.Already)
	return state
}

func cloneConsentVersions(history []ConsentVersion) []ConsentVersion {
	result := make([]ConsentVersion, len(history))
	for index, consent := range history {
		result[index] = consent
		result[index].Scopes = cloneStrings(consent.Scopes)
	}
	return result
}
