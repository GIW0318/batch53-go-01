package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidKey          = errors.New("invalid key specification")
	ErrDuplicateKey        = errors.New("duplicate key")
	ErrKeyLimit            = errors.New("key limit reached")
	ErrKeyNotFound         = errors.New("key not found")
	ErrKeyRevoked          = errors.New("key revoked")
	ErrKeyExpired          = errors.New("key expired")
	ErrKeyNotYetValid      = errors.New("key not yet valid")
	ErrInvalidRequest      = errors.New("invalid sign request")
	ErrDuplicateRequest    = errors.New("request id reused with different content")
	ErrRequestNotFound     = errors.New("request not found")
	ErrNotPending          = errors.New("request is not pending")
	ErrConfirmWindowClosed = errors.New("confirmation window closed")
	ErrTargetMismatch      = errors.New("target not registered for key")
	ErrSignLimit           = errors.New("signature limit reached")
	ErrPendingLimit        = errors.New("pending request limit reached")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge    = errors.New("snapshot exceeds size limit")
)

// Key states reported by Keys.
const (
	KeyStateActive      = "active"
	KeyStateNotYetValid = "not_yet_valid"
	KeyStateExpired     = "expired"
	KeyStateRevoked     = "revoked"
)

// Decision states reported for a sign request.
const (
	SignSigned  = "signed"
	SignPending = "pending"
	SignDenied  = "denied"
	SignExpired = "expired"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxKeys          = 8
	DefaultMaxSignsPerKey   = 100
	DefaultMaxPending       = 16
	DefaultConfirmWindow    = 2 * time.Minute
	DefaultKeySnapshotLimit = 64 * 1024
)

const snapshotVersion = 1

// CustodianConfig carries the limits of the agent key store.
type CustodianConfig struct {
	MaxKeys        int
	MaxSignsPerKey int
	MaxPending     int
	ConfirmWindow  time.Duration
	SnapshotLimit  int
}

// KeySpec declares one key available for signing.
type KeySpec struct {
	ID                   string
	Targets              []string
	NotBefore            time.Time
	NotAfter             time.Time
	RequiresConfirmation bool
}

// KeyInfo is the public summary of one key.
type KeyInfo struct {
	ID                   string
	Targets              []string
	RequiresConfirmation bool
	State                string
	Signs                int
}

// SignRequest asks the custodian for one signature.
type SignRequest struct {
	RequestID string
	KeyID     string
	Target    string
	Chain     []string
	Payload   string
}

// SignDecision is the outcome of a sign request.
type SignDecision struct {
	RequestID string
	KeyID     string
	State     string
	Signature string
	Reason    string
}

// PendingRequest is one request waiting for confirmation.
type PendingRequest struct {
	RequestID   string
	KeyID       string
	Target      string
	SubmittedAt time.Time
	Deadline    time.Time
}

type keyRecord struct {
	spec    KeySpec
	revoked bool
	signs   int
}

type requestRecord struct {
	req         SignRequest
	decision    SignDecision
	submittedAt time.Time
	deadline    time.Time
}

// AgentKeyCustodian holds the signing keys and their pending requests.
type AgentKeyCustodian struct {
	mu sync.Mutex

	cfg CustodianConfig
	now time.Time

	keys     map[string]*keyRecord
	keyOrder []string

	requests     map[string]*requestRecord
	requestOrder []string
	pending      map[string]*requestRecord
}

// NewAgentKeyCustodian builds an empty custodian.
func NewAgentKeyCustodian(cfg CustodianConfig) *AgentKeyCustodian {
	return &AgentKeyCustodian{
		cfg:      normalizeCustodianConfig(cfg),
		now:      time.Now(),
		keys:     make(map[string]*keyRecord),
		requests: make(map[string]*requestRecord),
		pending:  make(map[string]*requestRecord),
	}
}

func normalizeCustodianConfig(cfg CustodianConfig) CustodianConfig {
	if cfg.MaxKeys <= 0 {
		cfg.MaxKeys = DefaultMaxKeys
	}
	if cfg.MaxSignsPerKey <= 0 {
		cfg.MaxSignsPerKey = DefaultMaxSignsPerKey
	}
	if cfg.MaxPending <= 0 {
		cfg.MaxPending = DefaultMaxPending
	}
	if cfg.ConfirmWindow <= 0 {
		cfg.ConfirmWindow = DefaultConfirmWindow
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultKeySnapshotLimit
	}
	return cfg
}

// Config reports the effective limits.
func (c *AgentKeyCustodian) Config() CustodianConfig {
	return c.cfg
}

// SetNow injects the clock used by key validity and confirmation windows.
func (c *AgentKeyCustodian) SetNow(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

// LoadKey registers one signing key.
func (c *AgentKeyCustodian) LoadKey(spec KeySpec) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := validateKeySpec(spec); err != nil {
		return err
	}
	if _, ok := c.keys[spec.ID]; ok {
		return ErrDuplicateKey
	}
	if len(c.keys) >= c.cfg.MaxKeys {
		return ErrKeyLimit
	}

	c.keys[spec.ID] = &keyRecord{spec: cloneKeySpec(spec)}
	c.keyOrder = append(c.keyOrder, spec.ID)
	return nil
}

// RevokeKey permanently disables a key.
func (c *AgentKeyCustodian) RevokeKey(keyID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	key, ok := c.keys[keyID]
	if !ok {
		return ErrKeyNotFound
	}
	if key.revoked {
		return ErrKeyRevoked
	}
	key.revoked = true

	for _, requestID := range c.requestOrder {
		rec, ok := c.requests[requestID]
		if !ok || rec.decision.State != SignPending || rec.req.KeyID != keyID {
			continue
		}
		rec.decision = deniedDecision(rec.req, ErrKeyRevoked.Error())
		delete(c.pending, requestID)
	}
	return nil
}

// Keys lists every loaded key with its current state.
func (c *AgentKeyCustodian) Keys() []KeyInfo {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]KeyInfo, 0, len(c.keyOrder))
	for _, id := range c.keyOrder {
		key, ok := c.keys[id]
		if !ok {
			continue
		}
		out = append(out, KeyInfo{
			ID:                   key.spec.ID,
			Targets:              cloneStrings(key.spec.Targets),
			RequiresConfirmation: key.spec.RequiresConfirmation,
			State:                c.keyState(key),
			Signs:                key.signs,
		})
	}
	return out
}

// Submit evaluates one sign request.
func (c *AgentKeyCustodian) Submit(req SignRequest) (SignDecision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := validateRequest(req); err != nil {
		return rejectedDecision(req, err), err
	}

	if prior, ok := c.requests[req.RequestID]; ok {
		if sameRequest(prior.req, req) {
			return prior.decision, nil
		}
		return rejectedDecision(req, ErrDuplicateRequest), ErrDuplicateRequest
	}

	key, ok := c.keys[req.KeyID]
	if !ok {
		return rejectedDecision(req, ErrKeyNotFound), ErrKeyNotFound
	}
	if err := c.keyAdmissionError(key); err != nil {
		return rejectedDecision(req, err), err
	}
	if !keyHasTarget(key, req.Target) {
		return rejectedDecision(req, ErrTargetMismatch), ErrTargetMismatch
	}
	for _, hop := range req.Chain {
		if !keyHasTarget(key, hop) {
			return rejectedDecision(req, ErrTargetMismatch), ErrTargetMismatch
		}
	}
	if key.signs >= c.cfg.MaxSignsPerKey {
		return rejectedDecision(req, ErrSignLimit), ErrSignLimit
	}

	if !key.spec.RequiresConfirmation {
		decision := SignDecision{
			RequestID: req.RequestID,
			KeyID:     req.KeyID,
			State:     SignSigned,
			Signature: signatureFor(req),
		}
		key.signs++
		c.remember(req, decision, c.now, time.Time{})
		return decision, nil
	}

	if len(c.pending) >= c.cfg.MaxPending {
		return rejectedDecision(req, ErrPendingLimit), ErrPendingLimit
	}
	submittedAt := c.now
	deadline := submittedAt.Add(c.cfg.ConfirmWindow)
	decision := SignDecision{
		RequestID: req.RequestID,
		KeyID:     req.KeyID,
		State:     SignPending,
	}
	rec := c.remember(req, decision, submittedAt, deadline)
	c.pending[req.RequestID] = rec
	return decision, nil
}

// Confirm approves one pending request.
func (c *AgentKeyCustodian) Confirm(requestID string) (SignDecision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	rec, ok := c.requests[requestID]
	if !ok {
		return SignDecision{RequestID: requestID, State: SignDenied, Reason: ErrRequestNotFound.Error()}, ErrRequestNotFound
	}
	if rec.decision.State != SignPending {
		var err error = ErrNotPending
		if key, ok := c.keys[rec.req.KeyID]; ok && key.revoked {
			err = errors.Join(ErrNotPending, ErrKeyRevoked)
		}
		return rec.decision, err
	}

	if !c.now.Before(rec.deadline) {
		rec.decision = SignDecision{
			RequestID: rec.req.RequestID,
			KeyID:     rec.req.KeyID,
			State:     SignExpired,
			Reason:    ErrConfirmWindowClosed.Error(),
		}
		delete(c.pending, requestID)
		return rec.decision, ErrConfirmWindowClosed
	}

	key, ok := c.keys[rec.req.KeyID]
	if !ok {
		rec.decision = deniedDecision(rec.req, ErrKeyNotFound.Error())
		delete(c.pending, requestID)
		return rec.decision, ErrKeyNotFound
	}
	if err := c.keyAdmissionError(key); err != nil {
		rec.decision = deniedDecision(rec.req, err.Error())
		delete(c.pending, requestID)
		return rec.decision, err
	}
	if key.signs >= c.cfg.MaxSignsPerKey {
		rec.decision = deniedDecision(rec.req, ErrSignLimit.Error())
		delete(c.pending, requestID)
		return rec.decision, ErrSignLimit
	}

	key.signs++
	rec.decision = SignDecision{
		RequestID: rec.req.RequestID,
		KeyID:     rec.req.KeyID,
		State:     SignSigned,
		Signature: signatureFor(rec.req),
	}
	delete(c.pending, requestID)
	return rec.decision, nil
}

// Deny rejects one pending request.
func (c *AgentKeyCustodian) Deny(requestID, reason string) (SignDecision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	rec, ok := c.requests[requestID]
	if !ok {
		return SignDecision{RequestID: requestID, State: SignDenied, Reason: ErrRequestNotFound.Error()}, ErrRequestNotFound
	}
	if rec.decision.State != SignPending {
		return rec.decision, ErrNotPending
	}
	rec.decision = deniedDecision(rec.req, reason)
	delete(c.pending, requestID)
	return rec.decision, nil
}

// SignCount reports how many signatures a key has produced.
func (c *AgentKeyCustodian) SignCount(keyID string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	key, ok := c.keys[keyID]
	if !ok {
		return 0, ErrKeyNotFound
	}
	return key.signs, nil
}

// Pending lists the requests waiting for confirmation.
func (c *AgentKeyCustodian) Pending() []PendingRequest {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]PendingRequest, 0, len(c.pending))
	for _, requestID := range c.requestOrder {
		rec, ok := c.pending[requestID]
		if !ok {
			continue
		}
		out = append(out, PendingRequest{
			RequestID:   rec.req.RequestID,
			KeyID:       rec.req.KeyID,
			Target:      rec.req.Target,
			SubmittedAt: rec.submittedAt,
			Deadline:    rec.deadline,
		})
	}
	return out
}

// Snapshot exports keys, counters, decisions and pending requests.
func (c *AgentKeyCustodian) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	state := snapshotState{
		Keys:     make([]snapshotKey, 0, len(c.keyOrder)),
		Requests: make([]snapshotRequest, 0, len(c.requestOrder)),
	}
	for _, id := range c.keyOrder {
		key, ok := c.keys[id]
		if !ok {
			continue
		}
		state.Keys = append(state.Keys, snapshotKey{
			Spec:    cloneKeySpec(key.spec),
			Revoked: key.revoked,
			Signs:   key.signs,
		})
	}
	for _, id := range c.requestOrder {
		rec, ok := c.requests[id]
		if !ok {
			continue
		}
		state.Requests = append(state.Requests, snapshotRequest{
			Request:     cloneRequest(rec.req),
			Decision:    rec.decision,
			SubmittedAt: rec.submittedAt,
			Deadline:    rec.deadline,
		})
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    payload,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > c.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the custodian state from a snapshot payload.
func (c *AgentKeyCustodian) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(data) > c.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || envelope.Checksum == "" || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}
	if len(state.Keys) > c.cfg.MaxKeys {
		return ErrBadSnapshot
	}

	newKeys := make(map[string]*keyRecord, len(state.Keys))
	newKeyOrder := make([]string, 0, len(state.Keys))
	signedByKey := make(map[string]int, len(state.Keys))
	for _, snap := range state.Keys {
		spec := cloneKeySpec(snap.Spec)
		if err := validateKeySpec(spec); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := newKeys[spec.ID]; exists {
			return ErrBadSnapshot
		}
		if snap.Signs < 0 || snap.Signs > c.cfg.MaxSignsPerKey {
			return ErrBadSnapshot
		}
		newKeys[spec.ID] = &keyRecord{spec: spec, revoked: snap.Revoked, signs: snap.Signs}
		newKeyOrder = append(newKeyOrder, spec.ID)
	}

	newRequests := make(map[string]*requestRecord, len(state.Requests))
	newRequestOrder := make([]string, 0, len(state.Requests))
	newPending := make(map[string]*requestRecord)
	for _, snap := range state.Requests {
		req := cloneRequest(snap.Request)
		if err := validateRequest(req); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := newRequests[req.RequestID]; exists {
			return ErrBadSnapshot
		}
		if _, ok := newKeys[req.KeyID]; !ok {
			return ErrBadSnapshot
		}
		if snap.Decision.RequestID != req.RequestID || snap.Decision.KeyID != req.KeyID {
			return ErrBadSnapshot
		}
		if !validDecisionState(snap.Decision) {
			return ErrBadSnapshot
		}
		if snap.Decision.State == SignSigned {
			if snap.Decision.Signature == "" {
				return ErrBadSnapshot
			}
			signedByKey[req.KeyID]++
		}
		if snap.Decision.State == SignPending {
			if snap.Decision.Signature != "" || snap.Deadline.Before(snap.SubmittedAt) {
				return ErrBadSnapshot
			}
			if len(newPending) >= c.cfg.MaxPending {
				return ErrBadSnapshot
			}
		}
		rec := &requestRecord{
			req:         req,
			decision:    snap.Decision,
			submittedAt: snap.SubmittedAt,
			deadline:    snap.Deadline,
		}
		newRequests[req.RequestID] = rec
		newRequestOrder = append(newRequestOrder, req.RequestID)
		if snap.Decision.State == SignPending {
			newPending[req.RequestID] = rec
		}
	}
	for keyID, key := range newKeys {
		if signedByKey[keyID] != key.signs {
			return ErrBadSnapshot
		}
	}

	c.keys = newKeys
	c.keyOrder = newKeyOrder
	c.requests = newRequests
	c.requestOrder = newRequestOrder
	c.pending = newPending
	return nil
}

func (c *AgentKeyCustodian) keyState(key *keyRecord) string {
	if key.revoked {
		return KeyStateRevoked
	}
	if c.now.Before(key.spec.NotBefore) {
		return KeyStateNotYetValid
	}
	if !c.now.Before(key.spec.NotAfter) {
		return KeyStateExpired
	}
	return KeyStateActive
}

func (c *AgentKeyCustodian) keyAdmissionError(key *keyRecord) error {
	if key.revoked {
		return ErrKeyRevoked
	}
	if c.now.Before(key.spec.NotBefore) {
		return ErrKeyNotYetValid
	}
	if !c.now.Before(key.spec.NotAfter) {
		return ErrKeyExpired
	}
	return nil
}

func (c *AgentKeyCustodian) remember(req SignRequest, decision SignDecision, submittedAt, deadline time.Time) *requestRecord {
	rec := &requestRecord{
		req:         cloneRequest(req),
		decision:    decision,
		submittedAt: submittedAt,
		deadline:    deadline,
	}
	c.requests[req.RequestID] = rec
	c.requestOrder = append(c.requestOrder, req.RequestID)
	return rec
}

func validateKeySpec(spec KeySpec) error {
	if strings.TrimSpace(spec.ID) == "" || len(spec.Targets) == 0 {
		return ErrInvalidKey
	}
	seen := make(map[string]struct{}, len(spec.Targets))
	for _, target := range spec.Targets {
		if strings.TrimSpace(target) == "" {
			return ErrInvalidKey
		}
		if _, ok := seen[target]; ok {
			return ErrInvalidKey
		}
		seen[target] = struct{}{}
	}
	if spec.NotAfter.Before(spec.NotBefore) {
		return ErrInvalidKey
	}
	return nil
}

func validateRequest(req SignRequest) error {
	if strings.TrimSpace(req.RequestID) == "" ||
		strings.TrimSpace(req.KeyID) == "" ||
		strings.TrimSpace(req.Target) == "" ||
		strings.TrimSpace(req.Payload) == "" {
		return ErrInvalidRequest
	}
	return nil
}

func sameRequest(a, b SignRequest) bool {
	if a.RequestID != b.RequestID || a.KeyID != b.KeyID || a.Target != b.Target || a.Payload != b.Payload {
		return false
	}
	if len(a.Chain) != len(b.Chain) {
		return false
	}
	for i := range a.Chain {
		if a.Chain[i] != b.Chain[i] {
			return false
		}
	}
	return true
}

func keyHasTarget(key *keyRecord, target string) bool {
	for _, registered := range key.spec.Targets {
		if registered == target {
			return true
		}
	}
	return false
}

func rejectedDecision(req SignRequest, err error) SignDecision {
	return SignDecision{
		RequestID: req.RequestID,
		KeyID:     req.KeyID,
		State:     SignDenied,
		Reason:    err.Error(),
	}
}

func deniedDecision(req SignRequest, reason string) SignDecision {
	return SignDecision{
		RequestID: req.RequestID,
		KeyID:     req.KeyID,
		State:     SignDenied,
		Reason:    reason,
	}
}

func validDecisionState(decision SignDecision) bool {
	switch decision.State {
	case SignSigned, SignPending, SignDenied, SignExpired:
		return true
	default:
		return false
	}
}

func signatureFor(req SignRequest) string {
	h := sha256.New()
	writeSignaturePart(h, "agent-key-custodian-v1")
	writeSignaturePart(h, req.KeyID)
	writeSignaturePart(h, req.RequestID)
	writeSignaturePart(h, req.Target)
	writeSignaturePart(h, req.Payload)
	writeSignaturePart(h, strconv.Itoa(len(req.Chain)))
	for _, hop := range req.Chain {
		writeSignaturePart(h, hop)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func writeSignaturePart(h hash.Hash, value string) {
	_, _ = h.Write([]byte(strconv.Itoa(len(value))))
	_, _ = h.Write([]byte(":"))
	_, _ = h.Write([]byte(value))
	_, _ = h.Write([]byte("|"))
}

func cloneKeySpec(spec KeySpec) KeySpec {
	spec.Targets = cloneStrings(spec.Targets)
	return spec
}

func cloneRequest(req SignRequest) SignRequest {
	req.Chain = cloneStrings(req.Chain)
	return req
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

type snapshotEnvelope struct {
	Version  int    `json:"version"`
	Checksum string `json:"checksum"`
	State    []byte `json:"state"`
}

type snapshotState struct {
	Keys     []snapshotKey     `json:"keys"`
	Requests []snapshotRequest `json:"requests"`
}

type snapshotKey struct {
	Spec    KeySpec `json:"spec"`
	Revoked bool    `json:"revoked"`
	Signs   int     `json:"signs"`
}

type snapshotRequest struct {
	Request     SignRequest  `json:"request"`
	Decision    SignDecision `json:"decision"`
	SubmittedAt time.Time    `json:"submitted_at"`
	Deadline    time.Time    `json:"deadline"`
}
