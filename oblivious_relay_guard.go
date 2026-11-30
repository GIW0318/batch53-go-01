package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidConfig    = errors.New("invalid key configuration")
	ErrUnknownGateway   = errors.New("unknown gateway")
	ErrUnknownKey       = errors.New("unknown key configuration")
	ErrIntegrity        = errors.New("encapsulation integrity check failed")
	ErrStale            = errors.New("encapsulation outside its validity window")
	ErrReplayed         = errors.New("encapsulation already accepted")
	ErrTargetMismatch   = errors.New("inner target does not match configured target")
	ErrCapacity         = errors.New("target in-flight capacity exhausted")
	ErrInvalidRequest   = errors.New("invalid request")
	ErrUnknownRequest   = errors.New("relay request not found")
	ErrAlreadyForwarded = errors.New("request already forwarded")
	ErrNotForwarded     = errors.New("request not in forwarded state")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Default limits applied when the corresponding field is left at zero.
const (
	DefaultMaxInFlightPerTarget = 32
	DefaultMaxGenerations       = 4
	DefaultMaxPayloadBytes      = 1 << 20
)

// Relay request lifecycle phases.
const (
	RelayUnsealed  = "unsealed"
	RelayForwarded = "forwarded"
	RelayResponded = "responded"
)

const (
	relaySnapshotMagic   = "gsb-oblivious-relay-guard"
	relaySnapshotVersion = 1
)

// Limits carries the hard capacity of one relay guard.
type Limits struct {
	MaxInFlightPerTarget int
	MaxGenerations       int
	MaxPayloadBytes      int
}

// KeyConfig is one decapsulation configuration of a target gateway.
type KeyConfig struct {
	Gateway    string
	KeyID      string
	Generation int
	Tag        string
	Target     string
	NotBefore  time.Time
	NotAfter   time.Time
}

// Encapsulation is one opaque request received from a client.
type Encapsulation struct {
	Gateway     string
	KeyID       string
	Nonce       string
	InnerTarget string
	Payload     []byte
	Tag         string
	CreatedAt   time.Time
}

// UnsealOutcome reports one accepted encapsulation.
type UnsealOutcome struct {
	RequestID  string
	Target     string
	Generation int
	KeyID      string
}

// ForwardOutcome reports one forwarded request.
type ForwardOutcome struct {
	RequestID string
	Target    string
	InFlight  int
}

// ResponseEnvelope is the re-encapsulated response returned to the client.
type ResponseEnvelope struct {
	RequestID  string
	Target     string
	Generation int
	Payload    []byte
}

// RequestInfo is a read-only view of one relay request.
type RequestInfo struct {
	ID         string
	Gateway    string
	KeyID      string
	Nonce      string
	Target     string
	Generation int
	State      string
	CreatedAt  time.Time
}

// RelayStats reports the aggregate relay counters.
type RelayStats struct {
	Accepted      int
	Forwarded     int
	Responded     int
	Replayed      int
	ActiveTargets int
	InFlight      int
	Generations   int
}

type replayMark struct {
	Gateway string
	KeyID   string
	Nonce   string
}

type relayRequest struct {
	RequestInfo
}

type gatewayKeys struct {
	byKeyID map[string]KeyConfig
	current KeyConfig
	numKeys int
}

// ObliviousRelayGuard keeps the key configurations and replay marks of a relay.
type ObliviousRelayGuard struct {
	mu sync.RWMutex

	limits Limits
	now    time.Time
	nowSet bool

	gateways       map[string]*gatewayKeys
	replay         map[replayMark]struct{}
	requests       map[string]*relayRequest
	targetInFlight map[string]int
	nextRequestID  uint64

	accepted  int
	forwarded int
	responded int
	replayed  int
}

// NewObliviousRelayGuard builds an empty relay guard with the given limits.
func NewObliviousRelayGuard(limits Limits) *ObliviousRelayGuard {
	return &ObliviousRelayGuard{
		limits:         normalizeLimits(limits),
		gateways:       make(map[string]*gatewayKeys),
		replay:         make(map[replayMark]struct{}),
		requests:       make(map[string]*relayRequest),
		targetInFlight: make(map[string]int),
	}
}

func normalizeLimits(l Limits) Limits {
	if l.MaxInFlightPerTarget <= 0 {
		l.MaxInFlightPerTarget = DefaultMaxInFlightPerTarget
	}
	if l.MaxGenerations <= 0 {
		l.MaxGenerations = DefaultMaxGenerations
	}
	if l.MaxPayloadBytes <= 0 {
		l.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	return l
}

// SetNow injects the clock used for freshness checks.
func (g *ObliviousRelayGuard) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.nowSet = true
	g.mu.Unlock()
}

func (g *ObliviousRelayGuard) nowLocked() time.Time {
	if g.nowSet {
		return g.now
	}
	return time.Now()
}

// LoadConfig replaces every key configuration of the relay.
func (g *ObliviousRelayGuard) LoadConfig(configs []KeyConfig) (int, error) {
	next, err := buildGatewayKeys(configs, g.limits.MaxGenerations)
	if err != nil {
		return 0, err
	}

	g.mu.Lock()
	g.gateways = next
	g.mu.Unlock()
	return len(configs), nil
}

func buildGatewayKeys(configs []KeyConfig, maxGenerations int) (map[string]*gatewayKeys, error) {
	next := make(map[string]*gatewayKeys)
	for _, cfg := range configs {
		if err := validateKeyConfig(cfg); err != nil {
			return nil, err
		}

		gw := next[cfg.Gateway]
		if gw == nil {
			gw = &gatewayKeys{byKeyID: make(map[string]KeyConfig)}
			next[cfg.Gateway] = gw
		}
		if gw.numKeys >= maxGenerations {
			return nil, ErrCapacity
		}
		if _, exists := gw.byKeyID[cfg.KeyID]; exists {
			return nil, ErrInvalidConfig
		}
		for _, existing := range gw.byKeyID {
			if existing.Generation == cfg.Generation {
				return nil, ErrInvalidConfig
			}
		}

		gw.byKeyID[cfg.KeyID] = cfg
		gw.numKeys++
		if gw.numKeys == 1 || cfg.Generation > gw.current.Generation {
			gw.current = cfg
		}
	}
	return next, nil
}

func validateKeyConfig(cfg KeyConfig) error {
	if isBlank(cfg.Gateway) || isBlank(cfg.KeyID) || isBlank(cfg.Target) || isBlank(cfg.Tag) {
		return ErrInvalidConfig
	}
	if cfg.Generation < 1 || cfg.NotBefore.After(cfg.NotAfter) {
		return ErrInvalidConfig
	}
	return nil
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

// Rotate adds a newer key generation for one gateway.
func (g *ObliviousRelayGuard) Rotate(gateway string, cfg KeyConfig) error {
	if isBlank(gateway) || cfg.Gateway != gateway {
		return ErrInvalidConfig
	}
	if err := validateKeyConfig(cfg); err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	gw := g.gateways[gateway]
	if gw == nil {
		return ErrUnknownGateway
	}
	if cfg.Generation <= gw.current.Generation {
		return ErrInvalidConfig
	}
	if gw.numKeys >= g.limits.MaxGenerations {
		return ErrCapacity
	}
	if _, exists := gw.byKeyID[cfg.KeyID]; exists {
		return ErrInvalidConfig
	}
	for _, existing := range gw.byKeyID {
		if existing.Generation == cfg.Generation {
			return ErrInvalidConfig
		}
	}

	gw.byKeyID[cfg.KeyID] = cfg
	gw.numKeys++
	gw.current = cfg
	return nil
}

// CurrentConfig returns the newest configuration of one gateway.
func (g *ObliviousRelayGuard) CurrentConfig(gateway string) (KeyConfig, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	gw := g.gateways[gateway]
	if gw == nil {
		return KeyConfig{}, false
	}
	return gw.current, true
}

func (g *ObliviousRelayGuard) configLocked(gateway, keyID string) (KeyConfig, error) {
	gw := g.gateways[gateway]
	if gw == nil {
		return KeyConfig{}, ErrUnknownGateway
	}
	cfg, ok := gw.byKeyID[keyID]
	if !ok {
		return KeyConfig{}, ErrUnknownKey
	}
	return cfg, nil
}

// Unseal validates one encapsulation and records its replay mark.
func (g *ObliviousRelayGuard) Unseal(enc Encapsulation) (UnsealOutcome, error) {
	if isBlank(enc.Gateway) || isBlank(enc.KeyID) || isBlank(enc.Nonce) || isBlank(enc.Tag) {
		return UnsealOutcome{}, ErrInvalidRequest
	}
	if len(enc.Payload) == 0 || len(enc.Payload) > g.limits.MaxPayloadBytes {
		return UnsealOutcome{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	cfg, err := g.configLocked(enc.Gateway, enc.KeyID)
	if err != nil {
		return UnsealOutcome{}, err
	}
	if enc.Tag != cfg.Tag {
		return UnsealOutcome{}, ErrIntegrity
	}

	now := g.nowLocked()
	if enc.CreatedAt.Before(cfg.NotBefore) || enc.CreatedAt.After(cfg.NotAfter) ||
		now.Before(cfg.NotBefore) || now.After(cfg.NotAfter) {
		return UnsealOutcome{}, ErrStale
	}
	if enc.InnerTarget != "" && enc.InnerTarget != cfg.Target {
		return UnsealOutcome{}, ErrTargetMismatch
	}

	mark := replayMark{Gateway: enc.Gateway, KeyID: enc.KeyID, Nonce: enc.Nonce}
	if _, exists := g.replay[mark]; exists {
		g.replayed++
		return UnsealOutcome{}, ErrReplayed
	}
	if g.targetInFlight[cfg.Target] >= g.limits.MaxInFlightPerTarget {
		return UnsealOutcome{}, ErrCapacity
	}

	g.nextRequestID++
	requestID := fmt.Sprintf("req-%d", g.nextRequestID)
	info := RequestInfo{
		ID:         requestID,
		Gateway:    cfg.Gateway,
		KeyID:      cfg.KeyID,
		Nonce:      enc.Nonce,
		Target:     cfg.Target,
		Generation: cfg.Generation,
		State:      RelayUnsealed,
		CreatedAt:  enc.CreatedAt,
	}
	g.replay[mark] = struct{}{}
	g.requests[requestID] = &relayRequest{RequestInfo: info}
	g.targetInFlight[cfg.Target]++
	g.accepted++

	return UnsealOutcome{
		RequestID:  requestID,
		Target:     cfg.Target,
		Generation: cfg.Generation,
		KeyID:      cfg.KeyID,
	}, nil
}

// Forward moves one accepted request to the configured target.
func (g *ObliviousRelayGuard) Forward(requestID string) (ForwardOutcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	req := g.requests[requestID]
	if req == nil {
		return ForwardOutcome{}, ErrUnknownRequest
	}
	switch req.State {
	case RelayUnsealed:
		req.State = RelayForwarded
		g.forwarded++
		return ForwardOutcome{
			RequestID: requestID,
			Target:    req.Target,
			InFlight:  g.targetInFlight[req.Target],
		}, nil
	case RelayForwarded, RelayResponded:
		return ForwardOutcome{}, ErrAlreadyForwarded
	default:
		return ForwardOutcome{}, ErrUnknownRequest
	}
}

// WrapResponse re-encapsulates the target response and releases the request.
func (g *ObliviousRelayGuard) WrapResponse(requestID string, payload []byte) (ResponseEnvelope, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	req := g.requests[requestID]
	if req == nil {
		return ResponseEnvelope{}, ErrUnknownRequest
	}
	if req.State != RelayForwarded {
		return ResponseEnvelope{}, ErrNotForwarded
	}
	if len(payload) == 0 || len(payload) > g.limits.MaxPayloadBytes {
		return ResponseEnvelope{}, ErrInvalidRequest
	}

	req.State = RelayResponded
	g.responded++
	if g.targetInFlight[req.Target] > 0 {
		g.targetInFlight[req.Target]--
		if g.targetInFlight[req.Target] == 0 {
			delete(g.targetInFlight, req.Target)
		}
	}

	responsePayload := append([]byte(nil), payload...)
	return ResponseEnvelope{
		RequestID:  requestID,
		Target:     req.Target,
		Generation: req.Generation,
		Payload:    responsePayload,
	}, nil
}

// InFlight reports the in-flight requests of one target.
func (g *ObliviousRelayGuard) InFlight(target string) int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.targetInFlight[target]
}

// Request returns one relay request by identifier.
func (g *ObliviousRelayGuard) Request(requestID string) (RequestInfo, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	req := g.requests[requestID]
	if req == nil {
		return RequestInfo{}, false
	}
	return req.RequestInfo, true
}

// Stats reports the aggregate relay counters.
func (g *ObliviousRelayGuard) Stats() RelayStats {
	g.mu.RLock()
	defer g.mu.RUnlock()

	stats := RelayStats{
		Accepted:      g.accepted,
		Forwarded:     g.forwarded,
		Responded:     g.responded,
		Replayed:      g.replayed,
		ActiveTargets: len(g.targetInFlight),
	}
	for _, count := range g.targetInFlight {
		stats.InFlight += count
	}
	for _, gw := range g.gateways {
		stats.Generations += gw.numKeys
	}
	return stats
}

type relaySnapshot struct {
	Configs        []KeyConfig    `json:"configs"`
	ReplayMarks    []replayMark   `json:"replay_marks"`
	Requests       []RequestInfo  `json:"requests"`
	TargetInFlight map[string]int `json:"target_in_flight"`
	Accepted       int            `json:"accepted"`
	Forwarded      int            `json:"forwarded"`
	Responded      int            `json:"responded"`
	Replayed       int            `json:"replayed"`
	NextRequestID  uint64         `json:"next_request_id"`
}

type relaySnapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

// Snapshot serialises configurations, replay marks and in-flight requests.
func (g *ObliviousRelayGuard) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	configs := make([]KeyConfig, 0)
	for _, gw := range g.gateways {
		for _, cfg := range gw.byKeyID {
			configs = append(configs, cfg)
		}
	}
	sort.Slice(configs, func(i, j int) bool {
		if configs[i].Gateway != configs[j].Gateway {
			return configs[i].Gateway < configs[j].Gateway
		}
		if configs[i].Generation != configs[j].Generation {
			return configs[i].Generation < configs[j].Generation
		}
		return configs[i].KeyID < configs[j].KeyID
	})

	marks := make([]replayMark, 0, len(g.replay))
	for mark := range g.replay {
		marks = append(marks, mark)
	}
	sort.Slice(marks, func(i, j int) bool {
		if marks[i].Gateway != marks[j].Gateway {
			return marks[i].Gateway < marks[j].Gateway
		}
		if marks[i].KeyID != marks[j].KeyID {
			return marks[i].KeyID < marks[j].KeyID
		}
		return marks[i].Nonce < marks[j].Nonce
	})

	requests := make([]RequestInfo, 0, len(g.requests))
	for _, req := range g.requests {
		requests = append(requests, req.RequestInfo)
	}
	sort.Slice(requests, func(i, j int) bool { return requests[i].ID < requests[j].ID })

	targetInFlight := make(map[string]int, len(g.targetInFlight))
	for target, count := range g.targetInFlight {
		targetInFlight[target] = count
	}
	state := relaySnapshot{
		Configs:        configs,
		ReplayMarks:    marks,
		Requests:       requests,
		TargetInFlight: targetInFlight,
		Accepted:       g.accepted,
		Forwarded:      g.forwarded,
		Responded:      g.responded,
		Replayed:       g.replayed,
		NextRequestID:  g.nextRequestID,
	}

	stateData, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(stateData)
	envelope := relaySnapshotEnvelope{
		Magic:    relaySnapshotMagic,
		Version:  relaySnapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    stateData,
	}
	return json.Marshal(envelope)
}

// Restore replaces the relay state from a snapshot payload.
func (g *ObliviousRelayGuard) Restore(data []byte) error {
	var envelope relaySnapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != relaySnapshotMagic || envelope.Version != relaySnapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state relaySnapshot
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}

	nextGateways, err := buildGatewayKeys(state.Configs, g.limits.MaxGenerations)
	if err != nil {
		return ErrBadSnapshot
	}

	nextReplay := make(map[replayMark]struct{}, len(state.ReplayMarks))
	for _, mark := range state.ReplayMarks {
		if isBlank(mark.Gateway) || isBlank(mark.KeyID) || isBlank(mark.Nonce) {
			return ErrBadSnapshot
		}
		if _, exists := nextReplay[mark]; exists {
			return ErrBadSnapshot
		}
		nextReplay[mark] = struct{}{}
	}

	nextRequests := make(map[string]*relayRequest, len(state.Requests))
	expectedInFlight := make(map[string]int)
	var forwardedCount, respondedCount int
	var maxRequestID uint64
	for _, info := range state.Requests {
		if isBlank(info.ID) || isBlank(info.Gateway) || isBlank(info.KeyID) ||
			isBlank(info.Nonce) || isBlank(info.Target) || info.Generation < 1 {
			return ErrBadSnapshot
		}
		if _, exists := nextRequests[info.ID]; exists {
			return ErrBadSnapshot
		}
		switch info.State {
		case RelayUnsealed:
			expectedInFlight[info.Target]++
		case RelayForwarded:
			expectedInFlight[info.Target]++
			forwardedCount++
		case RelayResponded:
			forwardedCount++
			respondedCount++
		default:
			return ErrBadSnapshot
		}
		nextRequests[info.ID] = &relayRequest{RequestInfo: info}
		if suffix, ok := requestIDNumber(info.ID); ok && suffix > maxRequestID {
			maxRequestID = suffix
		}
	}

	if state.Accepted != len(nextRequests) || state.Forwarded != forwardedCount || state.Responded != respondedCount {
		return ErrBadSnapshot
	}
	if len(state.TargetInFlight) != len(expectedInFlight) {
		return ErrBadSnapshot
	}
	for target, count := range expectedInFlight {
		if count <= 0 || state.TargetInFlight[target] != count || count > g.limits.MaxInFlightPerTarget {
			return ErrBadSnapshot
		}
	}
	for target, count := range state.TargetInFlight {
		if count <= 0 || expectedInFlight[target] != count {
			return ErrBadSnapshot
		}
	}
	if state.Replayed < 0 {
		return ErrBadSnapshot
	}

	nextID := state.NextRequestID
	if nextID <= maxRequestID {
		nextID = maxRequestID
	}
	for {
		nextID++
		if _, exists := nextRequests[fmt.Sprintf("req-%d", nextID)]; !exists {
			break
		}
	}

	g.mu.Lock()
	g.gateways = nextGateways
	g.replay = nextReplay
	g.requests = nextRequests
	g.targetInFlight = expectedInFlight
	g.accepted = state.Accepted
	g.forwarded = state.Forwarded
	g.responded = state.Responded
	g.replayed = state.Replayed
	g.nextRequestID = nextID - 1
	g.mu.Unlock()
	return nil
}

func requestIDNumber(id string) (uint64, bool) {
	if !strings.HasPrefix(id, "req-") {
		return 0, false
	}
	var value uint64
	if _, err := fmt.Sscanf(id, "req-%d", &value); err != nil {
		return 0, false
	}
	if fmt.Sprintf("req-%d", value) != id {
		return 0, false
	}
	return value, true
}
