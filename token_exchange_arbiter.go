package task

import (
	"bytes"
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
	errNotImplemented = errors.New("not implemented")

	ErrInvalidType      = errors.New("invalid token type policy")
	ErrDuplicateType    = errors.New("duplicate token type")
	ErrTypeLimit        = errors.New("token type limit reached")
	ErrUnknownType      = errors.New("unregistered token type")
	ErrRoleMismatch     = errors.New("token type not allowed in this role")
	ErrInvalidRequest   = errors.New("invalid exchange request")
	ErrTokenExpired     = errors.New("token expired")
	ErrTokenInactive    = errors.New("token not yet valid")
	ErrTokenRevoked     = errors.New("token revoked")
	ErrAudienceWidening = errors.New("requested audience widens the exchange")
	ErrScopeEscalation  = errors.New("requested scope exceeds the exchange")
	ErrScopeLimit       = errors.New("derived scope count exceeds limit")
	ErrSubjectMismatch  = errors.New("actor and subject principals conflict")
	ErrDepthLimit       = errors.New("derivation depth limit reached")
	ErrChainLimit       = errors.New("derivation chain node limit reached")
	ErrSubjectLimit     = errors.New("subject derivation limit reached")
	ErrNotFound         = errors.New("derived token not found")
	ErrAlreadyRevoked   = errors.New("derived token already revoked")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge = errors.New("snapshot exceeds size limit")
)

// DerivedType marks a presented token that was issued by this arbiter.
const DerivedType = "derived"

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxTypes              = 8
	DefaultMaxDepth              = 3
	DefaultMaxChainNodes         = 8
	DefaultMaxPerSubject         = 16
	DefaultMaxScopes             = 12
	DefaultDerivedLifetime       = 15 * time.Minute
	DefaultExchangeSnapshotLimit = 64 * 1024
)

const exchangeSnapshotVersion = 1

// ExchangeConfig carries the derivation limits.
type ExchangeConfig struct {
	MaxTypes        int
	MaxDepth        int
	MaxChainNodes   int
	MaxPerSubject   int
	MaxScopes       int
	DerivedLifetime time.Duration
	SnapshotLimit   int
}

// TypePolicy says whether a token type may appear as subject or actor.
type TypePolicy struct {
	AllowsSubject bool
	AllowsActor   bool
}

// PresentedToken is a token submitted for exchange.
type PresentedToken struct {
	ID        string
	Type      string
	Subject   string
	Audiences []string
	Scopes    []string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// ExchangeRequest asks for a narrower derived token.
type ExchangeRequest struct {
	SubjectToken PresentedToken
	ActorToken   PresentedToken
	Audience     string
	Scopes       []string
}

// DerivedToken is one token issued by the arbiter.
type DerivedToken struct {
	ID           string
	Type         string
	Subject      string
	ActorSubject string
	Audience     string
	Scopes       []string
	IssuedAt     time.Time
	ExpiresAt    time.Time
	ParentID     string
	RootID       string
	Depth        int
	Revoked      bool
}

// TokenExchangeArbiter issues and tracks derived tokens.
type TokenExchangeArbiter struct {
	mu            sync.Mutex
	cfg           ExchangeConfig
	now           time.Time
	types         map[string]TypePolicy
	tokens        map[string]DerivedToken
	children      map[string]map[string]struct{}
	subjectCounts map[string]int
	nextID        uint64
}

// NewTokenExchangeArbiter builds an empty arbiter.
func NewTokenExchangeArbiter(cfg ExchangeConfig) *TokenExchangeArbiter {
	return &TokenExchangeArbiter{
		cfg:           normalizeExchangeConfig(cfg),
		now:           time.Now(),
		types:         make(map[string]TypePolicy),
		tokens:        make(map[string]DerivedToken),
		children:      make(map[string]map[string]struct{}),
		subjectCounts: make(map[string]int),
	}
}

func normalizeExchangeConfig(cfg ExchangeConfig) ExchangeConfig {
	if cfg.MaxTypes <= 0 {
		cfg.MaxTypes = DefaultMaxTypes
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = DefaultMaxDepth
	}
	if cfg.MaxChainNodes <= 0 {
		cfg.MaxChainNodes = DefaultMaxChainNodes
	}
	if cfg.MaxPerSubject <= 0 {
		cfg.MaxPerSubject = DefaultMaxPerSubject
	}
	if cfg.MaxScopes <= 0 {
		cfg.MaxScopes = DefaultMaxScopes
	}
	if cfg.DerivedLifetime <= 0 {
		cfg.DerivedLifetime = DefaultDerivedLifetime
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultExchangeSnapshotLimit
	}
	return cfg
}

// Config reports the effective limits.
func (a *TokenExchangeArbiter) Config() ExchangeConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// SetNow injects the clock used by validity and derivation.
func (a *TokenExchangeArbiter) SetNow(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = now
}

// RegisterType declares one exchangeable token type.
func (a *TokenExchangeArbiter) RegisterType(name string, policy TypePolicy) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if strings.TrimSpace(name) == "" || (!policy.AllowsSubject && !policy.AllowsActor) {
		return ErrInvalidType
	}
	if _, exists := a.types[name]; exists {
		return ErrDuplicateType
	}
	if len(a.types) >= a.cfg.MaxTypes {
		return ErrTypeLimit
	}
	a.types[name] = policy
	return nil
}

// Types lists the registered token types in ascending order.
func (a *TokenExchangeArbiter) Types() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	names := make([]string, 0, len(a.types))
	for name := range a.types {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Submit exchanges a subject token and an actor token for a derived token.
func (a *TokenExchangeArbiter) Submit(req ExchangeRequest) (DerivedToken, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	subject := req.SubjectToken
	actor := req.ActorToken
	if err := validatePresentedToken(subject); err != nil {
		return DerivedToken{}, err
	}
	if err := validatePresentedToken(actor); err != nil {
		return DerivedToken{}, err
	}
	if strings.TrimSpace(req.Audience) == "" {
		return DerivedToken{}, ErrInvalidRequest
	}
	for _, scope := range req.Scopes {
		if strings.TrimSpace(scope) == "" {
			return DerivedToken{}, ErrInvalidRequest
		}
	}
	if subject.ID == actor.ID {
		return DerivedToken{}, ErrInvalidRequest
	}

	parent, subjectIsDerived, err := a.resolveSubject(subject)
	if err != nil {
		return DerivedToken{}, err
	}
	if actor.Type == DerivedType {
		return DerivedToken{}, ErrRoleMismatch
	}
	if err := a.checkTypeRole(actor.Type, false); err != nil {
		return DerivedToken{}, err
	}
	if _, collides := a.tokens[actor.ID]; collides {
		return DerivedToken{}, ErrRoleMismatch
	}

	if err := checkTokenTime(subject, a.now); err != nil {
		return DerivedToken{}, err
	}
	if err := checkTokenTime(actor, a.now); err != nil {
		return DerivedToken{}, err
	}
	if subject.Subject == actor.Subject {
		return DerivedToken{}, ErrSubjectMismatch
	}

	subjectAudiences := audienceSet(subject.Audiences)
	actorAudiences := audienceSet(actor.Audiences)
	if _, ok := subjectAudiences[req.Audience]; !ok {
		return DerivedToken{}, ErrAudienceWidening
	}
	if _, ok := actorAudiences[req.Audience]; !ok {
		return DerivedToken{}, ErrAudienceWidening
	}

	scopes, err := deriveScopes(req.Scopes, subject.Scopes, actor.Scopes, a.cfg.MaxScopes)
	if err != nil {
		return DerivedToken{}, err
	}

	depth := 1
	parentID := ""
	rootID := ""
	if subjectIsDerived {
		depth = parent.Depth + 1
		parentID = parent.ID
		rootID = parent.RootID
	}
	if depth > a.cfg.MaxDepth {
		return DerivedToken{}, ErrDepthLimit
	}
	if depth+1 > a.cfg.MaxChainNodes {
		return DerivedToken{}, ErrChainLimit
	}
	if a.subjectCounts[subject.Subject] >= a.cfg.MaxPerSubject {
		return DerivedToken{}, ErrSubjectLimit
	}

	expiresAt := subject.ExpiresAt
	if actor.ExpiresAt.Before(expiresAt) {
		expiresAt = actor.ExpiresAt
	}
	if limit := a.now.Add(a.cfg.DerivedLifetime); limit.Before(expiresAt) {
		expiresAt = limit
	}

	id := a.generateID(subject.ID, actor.ID)
	if !subjectIsDerived {
		rootID = id
	}
	token := DerivedToken{
		ID:           id,
		Type:         DerivedType,
		Subject:      subject.Subject,
		ActorSubject: actor.Subject,
		Audience:     req.Audience,
		Scopes:       append([]string(nil), scopes...),
		IssuedAt:     a.now,
		ExpiresAt:    expiresAt,
		ParentID:     parentID,
		RootID:       rootID,
		Depth:        depth,
	}
	a.tokens[id] = token
	a.subjectCounts[token.Subject]++
	if parentID != "" {
		if a.children[parentID] == nil {
			a.children[parentID] = make(map[string]struct{})
		}
		a.children[parentID][id] = struct{}{}
	}
	return cloneDerived(token), nil
}

func validatePresentedToken(tok PresentedToken) error {
	if strings.TrimSpace(tok.ID) == "" ||
		strings.TrimSpace(tok.Type) == "" ||
		strings.TrimSpace(tok.Subject) == "" {
		return ErrInvalidRequest
	}
	if len(tok.Audiences) == 0 || len(tok.Scopes) == 0 {
		return ErrInvalidRequest
	}
	for _, audience := range tok.Audiences {
		if strings.TrimSpace(audience) == "" {
			return ErrInvalidRequest
		}
	}
	for _, scope := range tok.Scopes {
		if strings.TrimSpace(scope) == "" {
			return ErrInvalidRequest
		}
	}
	if tok.IssuedAt.IsZero() || tok.ExpiresAt.IsZero() {
		return ErrInvalidRequest
	}
	return nil
}

func checkTokenTime(tok PresentedToken, now time.Time) error {
	if tok.IssuedAt.After(now) {
		return ErrTokenInactive
	}
	if !tok.ExpiresAt.After(now) {
		return ErrTokenExpired
	}
	return nil
}

func (a *TokenExchangeArbiter) checkTypeRole(name string, subjectRole bool) error {
	policy, ok := a.types[name]
	if !ok {
		return ErrUnknownType
	}
	if subjectRole && !policy.AllowsSubject {
		return ErrRoleMismatch
	}
	if !subjectRole && !policy.AllowsActor {
		return ErrRoleMismatch
	}
	return nil
}

func (a *TokenExchangeArbiter) resolveSubject(tok PresentedToken) (DerivedToken, bool, error) {
	stored, collision := a.tokens[tok.ID]
	if tok.Type != DerivedType {
		if err := a.checkTypeRole(tok.Type, true); err != nil {
			return DerivedToken{}, false, err
		}
		if collision {
			return DerivedToken{}, false, ErrInvalidRequest
		}
		return DerivedToken{}, false, nil
	}

	if !collision {
		return DerivedToken{}, false, ErrNotFound
	}
	if stored.Type != DerivedType ||
		tok.Subject != stored.Subject ||
		!tok.IssuedAt.Equal(stored.IssuedAt) ||
		!tok.ExpiresAt.Equal(stored.ExpiresAt) ||
		!sameStringSet(tok.Audiences, []string{stored.Audience}) ||
		!sameStringSet(tok.Scopes, stored.Scopes) {
		return DerivedToken{}, false, ErrInvalidRequest
	}
	if stored.Revoked {
		return DerivedToken{}, false, ErrTokenRevoked
	}
	return cloneDerived(stored), true, nil
}

func sameStringSet(left, right []string) bool {
	leftSet := make(map[string]struct{}, len(left))
	for _, value := range left {
		leftSet[value] = struct{}{}
	}
	rightSet := make(map[string]struct{}, len(right))
	for _, value := range right {
		rightSet[value] = struct{}{}
	}
	if len(leftSet) != len(rightSet) {
		return false
	}
	for value := range leftSet {
		if _, ok := rightSet[value]; !ok {
			return false
		}
	}
	return true
}

func audienceSet(audiences []string) map[string]struct{} {
	set := make(map[string]struct{}, len(audiences))
	for _, audience := range audiences {
		set[audience] = struct{}{}
	}
	return set
}

func deriveScopes(requested, subjectScopes, actorScopes []string, limit int) ([]string, error) {
	subjectSet := make(map[string]struct{}, len(subjectScopes))
	for _, scope := range subjectScopes {
		subjectSet[scope] = struct{}{}
	}
	actorSet := make(map[string]struct{}, len(actorScopes))
	for _, scope := range actorScopes {
		actorSet[scope] = struct{}{}
	}

	result := make([]string, 0)
	if len(requested) == 0 {
		for scope := range subjectSet {
			if _, ok := actorSet[scope]; ok {
				result = append(result, scope)
			}
		}
	} else {
		seen := make(map[string]struct{}, len(requested))
		for _, scope := range requested {
			if _, ok := subjectSet[scope]; !ok {
				return nil, ErrScopeEscalation
			}
			if _, ok := actorSet[scope]; !ok {
				return nil, ErrScopeEscalation
			}
			if _, duplicate := seen[scope]; duplicate {
				continue
			}
			seen[scope] = struct{}{}
			result = append(result, scope)
		}
	}
	sort.Strings(result)
	if len(result) > limit {
		return nil, ErrScopeLimit
	}
	return result, nil
}

func (a *TokenExchangeArbiter) generateID(reserved ...string) string {
	for {
		a.nextID++
		id := fmt.Sprintf("derived-%d", a.nextID)
		if _, exists := a.tokens[id]; exists {
			continue
		}
		collides := false
		for _, value := range reserved {
			if id == value {
				collides = true
				break
			}
		}
		if !collides {
			return id
		}
	}
}

// Derived returns one issued token by identifier.
func (a *TokenExchangeArbiter) Derived(id string) (DerivedToken, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	token, ok := a.tokens[id]
	if !ok {
		return DerivedToken{}, false
	}
	return cloneDerived(token), true
}

// Descendants lists every token below the given ancestor.
func (a *TokenExchangeArbiter) Descendants(id string) []DerivedToken {
	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.tokens[id]; !ok {
		return nil
	}
	seen := make(map[string]struct{})
	stack := []string{id}
	result := make([]DerivedToken, 0)
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for child := range a.children[current] {
			if _, visited := seen[child]; visited {
				continue
			}
			seen[child] = struct{}{}
			token, ok := a.tokens[child]
			if !ok {
				continue
			}
			result = append(result, cloneDerived(token))
			stack = append(stack, child)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Depth != result[j].Depth {
			return result[i].Depth < result[j].Depth
		}
		return result[i].ID < result[j].ID
	})
	return result
}

// Revoke cascades revocation through the ancestor subtree and reports the count.
func (a *TokenExchangeArbiter) Revoke(id string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	root, ok := a.tokens[id]
	if !ok {
		return 0, ErrNotFound
	}
	if root.Revoked {
		return 0, ErrAlreadyRevoked
	}

	revoked := 0
	seen := make(map[string]struct{})
	stack := []string{id}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, visited := seen[current]; visited {
			continue
		}
		seen[current] = struct{}{}

		token, ok := a.tokens[current]
		if !ok {
			continue
		}
		if !token.Revoked {
			token.Revoked = true
			a.tokens[current] = token
			revoked++
		}
		for child := range a.children[current] {
			stack = append(stack, child)
		}
	}
	return revoked, nil
}

// PurgeExpired removes at most limit expired derived tokens.
func (a *TokenExchangeArbiter) PurgeExpired(limit int) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if limit <= 0 {
		return 0, ErrInvalidRequest
	}

	type expiredToken struct {
		id      string
		expires time.Time
		depth   int
	}
	expired := make([]expiredToken, 0)
	for id, token := range a.tokens {
		if !token.ExpiresAt.After(a.now) {
			expired = append(expired, expiredToken{id: id, expires: token.ExpiresAt, depth: token.Depth})
		}
	}
	sort.Slice(expired, func(i, j int) bool {
		if !expired[i].expires.Equal(expired[j].expires) {
			return expired[i].expires.Before(expired[j].expires)
		}
		if expired[i].depth != expired[j].depth {
			return expired[i].depth > expired[j].depth
		}
		return expired[i].id < expired[j].id
	})
	if len(expired) > limit {
		expired = expired[:limit]
	}

	for _, entry := range expired {
		token, ok := a.tokens[entry.id]
		if !ok {
			continue
		}
		delete(a.tokens, entry.id)
		if token.ParentID != "" {
			if siblings := a.children[token.ParentID]; siblings != nil {
				delete(siblings, token.ID)
				if len(siblings) == 0 {
					delete(a.children, token.ParentID)
				}
			}
		}
		delete(a.children, token.ID)
		if count := a.subjectCounts[token.Subject]; count <= 1 {
			delete(a.subjectCounts, token.Subject)
		} else {
			a.subjectCounts[token.Subject] = count - 1
		}
	}
	return len(expired), nil
}

// CountBySubject reports how many derived tokens belong to one subject.
func (a *TokenExchangeArbiter) CountBySubject(subject string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.subjectCounts[subject]
}

type exchangeSnapshot struct {
	Version       int                  `json:"version"`
	NextID        uint64               `json:"next_id"`
	Types         []exchangeTypeRecord `json:"types"`
	Tokens        []DerivedToken       `json:"tokens"`
	SubjectCounts map[string]int       `json:"subject_counts"`
}

type exchangeTypeRecord struct {
	Name          string `json:"name"`
	AllowsSubject bool   `json:"allows_subject"`
	AllowsActor   bool   `json:"allows_actor"`
}

// Snapshot exports types, derived tokens and counters.
func (a *TokenExchangeArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	snapshot := exchangeSnapshot{
		Version:       exchangeSnapshotVersion,
		NextID:        a.nextID,
		Types:         make([]exchangeTypeRecord, 0, len(a.types)),
		Tokens:        make([]DerivedToken, 0, len(a.tokens)),
		SubjectCounts: make(map[string]int, len(a.subjectCounts)),
	}
	for name, policy := range a.types {
		snapshot.Types = append(snapshot.Types, exchangeTypeRecord{
			Name:          name,
			AllowsSubject: policy.AllowsSubject,
			AllowsActor:   policy.AllowsActor,
		})
	}
	sort.Slice(snapshot.Types, func(i, j int) bool {
		return snapshot.Types[i].Name < snapshot.Types[j].Name
	})
	for _, token := range a.tokens {
		snapshot.Tokens = append(snapshot.Tokens, cloneDerived(token))
	}
	sort.Slice(snapshot.Tokens, func(i, j int) bool {
		return snapshot.Tokens[i].ID < snapshot.Tokens[j].ID
	})
	for subject, count := range a.subjectCounts {
		snapshot.SubjectCounts[subject] = count
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	if len(data) > a.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the arbiter state from a snapshot payload.
func (a *TokenExchangeArbiter) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(data) > a.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}

	var snapshot exchangeSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != exchangeSnapshotVersion {
		return ErrBadSnapshot
	}
	if len(snapshot.Types) > a.cfg.MaxTypes {
		return ErrBadSnapshot
	}

	types := make(map[string]TypePolicy, len(snapshot.Types))
	for _, record := range snapshot.Types {
		if strings.TrimSpace(record.Name) == "" ||
			(!record.AllowsSubject && !record.AllowsActor) {
			return ErrBadSnapshot
		}
		if _, exists := types[record.Name]; exists {
			return ErrBadSnapshot
		}
		types[record.Name] = TypePolicy{
			AllowsSubject: record.AllowsSubject,
			AllowsActor:   record.AllowsActor,
		}
	}

	tokens := make(map[string]DerivedToken, len(snapshot.Tokens))
	subjectCounts := make(map[string]int)
	for _, token := range snapshot.Tokens {
		if err := validateSnapshotToken(token, a.cfg); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := tokens[token.ID]; exists {
			return ErrBadSnapshot
		}
		token.Scopes = append([]string(nil), token.Scopes...)
		tokens[token.ID] = token
		subjectCounts[token.Subject]++
	}
	for _, count := range subjectCounts {
		if count > a.cfg.MaxPerSubject {
			return ErrBadSnapshot
		}
	}
	if snapshot.SubjectCounts == nil || len(snapshot.SubjectCounts) != len(subjectCounts) {
		return ErrBadSnapshot
	}
	for subject, count := range snapshot.SubjectCounts {
		if count != subjectCounts[subject] {
			return ErrBadSnapshot
		}
	}

	children := make(map[string]map[string]struct{})
	for id, token := range tokens {
		if token.Depth == 1 {
			if token.ParentID != "" || token.RootID != token.ID {
				return ErrBadSnapshot
			}
			continue
		}
		parent, ok := tokens[token.ParentID]
		if !ok {
			return ErrBadSnapshot
		}
		if token.Depth != parent.Depth+1 ||
			token.Subject != parent.Subject ||
			token.RootID != parent.RootID ||
			token.Audience != parent.Audience ||
			!isStringSubset(token.Scopes, parent.Scopes) ||
			token.ExpiresAt.After(parent.ExpiresAt) ||
			(parent.Revoked && !token.Revoked) {
			return ErrBadSnapshot
		}
		if children[token.ParentID] == nil {
			children[token.ParentID] = make(map[string]struct{})
		}
		children[token.ParentID][id] = struct{}{}
	}
	for _, token := range tokens {
		root, ok := tokens[token.RootID]
		if !ok || root.Depth != 1 {
			return ErrBadSnapshot
		}
	}

	a.types = types
	a.tokens = tokens
	a.children = children
	a.subjectCounts = subjectCounts
	a.nextID = snapshot.NextID
	return nil
}

func validateSnapshotToken(token DerivedToken, cfg ExchangeConfig) error {
	if strings.TrimSpace(token.ID) == "" ||
		token.Type != DerivedType ||
		strings.TrimSpace(token.Subject) == "" ||
		strings.TrimSpace(token.ActorSubject) == "" ||
		token.ActorSubject == token.Subject ||
		strings.TrimSpace(token.Audience) == "" ||
		token.IssuedAt.IsZero() ||
		token.ExpiresAt.IsZero() ||
		!token.ExpiresAt.After(token.IssuedAt) ||
		token.Depth < 1 ||
		token.Depth > cfg.MaxDepth ||
		token.Depth+1 > cfg.MaxChainNodes ||
		len(token.Scopes) > cfg.MaxScopes {
		return ErrBadSnapshot
	}
	for i, scope := range token.Scopes {
		if strings.TrimSpace(scope) == "" {
			return ErrBadSnapshot
		}
		if i > 0 && token.Scopes[i-1] >= scope {
			return ErrBadSnapshot
		}
	}
	return nil
}

func isStringSubset(subset, superset []string) bool {
	values := make(map[string]struct{}, len(superset))
	for _, value := range superset {
		values[value] = struct{}{}
	}
	for _, value := range subset {
		if _, ok := values[value]; !ok {
			return false
		}
	}
	return true
}

func cloneDerived(token DerivedToken) DerivedToken {
	token.Scopes = append([]string(nil), token.Scopes...)
	return token
}
