package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidPeer            = errors.New("invalid peer name")
	ErrPeerExists             = errors.New("peer already registered")
	ErrUnknownPeer            = errors.New("peer not registered")
	ErrInvalidState           = errors.New("operation not allowed in current peer state")
	ErrHopLimitExceeded       = errors.New("hop count exceeds configured limit")
	ErrInFlightLimit          = errors.New("in-flight request limit reached")
	ErrPeerNotReady           = errors.New("peer is not open for requests")
	ErrCapabilityRejected     = errors.New("capability exchange rejected")
	ErrUnsupportedApplication = errors.New("application is not negotiated for this peer")
	ErrUnknownAnswer          = errors.New("answer does not match an in-flight request")
	ErrSnapshotTooLarge       = errors.New("snapshot exceeds configured size")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
)

// PeerState is the lifecycle phase of one Diameter peer.
type PeerState string

const (
	PeerClosed         PeerState = "closed"
	PeerCapabilityWait PeerState = "capability_wait"
	PeerOpen           PeerState = "open"
	PeerSuspicious     PeerState = "suspicious"
)

// Diameter success result code used by the capability exchange answer.
const CapabilitySuccess uint32 = 2001

// Limits applied when the corresponding configuration field is left at zero.
const (
	DefaultMaxHop              = 8
	DefaultMaxInFlight         = 16
	DefaultMaxDuplicateEntries = 64
	DefaultMaxSnapshotBytes    = 1 << 20
	DefaultWatchdogTimeout     = 30 * time.Second
)

// ArbiterConfig carries the hard limits of the arbiter.
type ArbiterConfig struct {
	MaxHop              int
	MaxInFlight         int
	MaxDuplicateEntries int
	MaxSnapshotBytes    int
	WatchdogTimeout     time.Duration
}

// PeerConfig describes a peer that is registered with the arbiter.
type PeerConfig struct {
	OriginHost   string
	OriginRealm  string
	Applications []string
}

// PeerInfo is a read-only view of one peer.
type PeerInfo struct {
	Name         string
	OriginHost   string
	OriginRealm  string
	State        PeerState
	Applications []string
	InFlight     int
}

// CapabilityRequest is the outbound capability exchange request.
type CapabilityRequest struct {
	HopCount     int
	Applications []string
}

// CapabilityAnswer is the inbound capability exchange answer.
type CapabilityAnswer struct {
	ResultCode   uint32
	Applications []string
}

// Request is one end-to-end Diameter request submitted on a peer.
type Request struct {
	EndToEndID  uint32
	CommandCode uint32
	Application string
	HopCount    int
	Payload     string
}

// Answer is the conclusion of one request.
type Answer struct {
	EndToEndID uint32
	ResultCode uint32
	Payload    string
}

// SubmitOutcome reports how a submitted request was handled.
type SubmitOutcome struct {
	Accepted  bool
	Duplicate bool
	Cached    Answer
	HasCached bool
	InFlight  int
}

// DeliveryOutcome reports how a delivered answer was handled.
type DeliveryOutcome struct {
	Delivered bool
	InFlight  int
}

// WatchdogOutcome reports the transition caused by one watchdog observation.
type WatchdogOutcome struct {
	Suspicious bool
	Closed     bool
}

// InFlightStat reports the current and maximum in-flight request counts.
type InFlightStat struct {
	Current int
	Limit   int
}

type inFlightRequest struct {
	request Request
}

type closedSessionAudit struct {
	Session     uint64   `json:"session"`
	Reason      string   `json:"reason"`
	EndToEndIDs []uint32 `json:"endToEndIds,omitempty"`
}

type droppedAnswerAudit struct {
	EndToEndID uint32 `json:"endToEndId"`
	Session    uint64 `json:"session"`
	Reason     string `json:"reason"`
}

type peer struct {
	name           string
	originHost     string
	originRealm    string
	configuredApps []string
	state          PeerState
	applications   []string
	session        uint64
	inFlight       map[uint32]inFlightRequest
	duplicates     []Answer
	closedSessions []closedSessionAudit
	droppedAnswers []droppedAnswerAudit
}

// DiameterPeerArbiter keeps the peer lifecycle, the in-flight requests and the
// duplicate request conclusions.
type DiameterPeerArbiter struct {
	mu    sync.Mutex
	cfg   ArbiterConfig
	peers map[string]*peer
}

// NewDiameterPeerArbiter builds an empty arbiter with the given limits.
func NewDiameterPeerArbiter(cfg ArbiterConfig) *DiameterPeerArbiter {
	return &DiameterPeerArbiter{
		cfg:   normalizeConfig(cfg),
		peers: make(map[string]*peer),
	}
}

func normalizeConfig(cfg ArbiterConfig) ArbiterConfig {
	if cfg.MaxHop <= 0 {
		cfg.MaxHop = DefaultMaxHop
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = DefaultMaxInFlight
	}
	if cfg.MaxDuplicateEntries <= 0 {
		cfg.MaxDuplicateEntries = DefaultMaxDuplicateEntries
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	if cfg.WatchdogTimeout <= 0 {
		cfg.WatchdogTimeout = DefaultWatchdogTimeout
	}
	return cfg
}

func copyStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, value := range in {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func validPeerState(state PeerState) bool {
	switch state {
	case PeerClosed, PeerCapabilityWait, PeerOpen, PeerSuspicious:
		return true
	default:
		return false
	}
}

func (p *peer) info() PeerInfo {
	return PeerInfo{
		Name:         p.name,
		OriginHost:   p.originHost,
		OriginRealm:  p.originRealm,
		State:        p.state,
		Applications: copyStrings(p.applications),
		InFlight:     len(p.inFlight),
	}
}

func (p *peer) hasDuplicate(e2e uint32) (Answer, bool) {
	for _, answer := range p.duplicates {
		if answer.EndToEndID == e2e {
			return answer, true
		}
	}
	return Answer{}, false
}

func (p *peer) rememberAnswer(answer Answer, limit int) {
	for i, existing := range p.duplicates {
		if existing.EndToEndID == answer.EndToEndID {
			p.duplicates = append(p.duplicates[:i], p.duplicates[i+1:]...)
			break
		}
	}
	if len(p.duplicates) >= limit {
		p.duplicates = append([]Answer(nil), p.duplicates[len(p.duplicates)-limit+1:]...)
	}
	p.duplicates = append(p.duplicates, answer)
}

func (p *peer) wasInClosedSession(e2e uint32) bool {
	for _, session := range p.closedSessions {
		for _, id := range session.EndToEndIDs {
			if id == e2e {
				return true
			}
		}
	}
	return false
}

// RegisterPeer adds a peer in the closed state.
func (a *DiameterPeerArbiter) RegisterPeer(name string, cfg PeerConfig) (PeerInfo, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return PeerInfo{}, ErrInvalidPeer
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, exists := a.peers[name]; exists {
		return PeerInfo{}, ErrPeerExists
	}
	p := &peer{
		name:           name,
		originHost:     cfg.OriginHost,
		originRealm:    cfg.OriginRealm,
		configuredApps: uniqueStrings(cfg.Applications),
		state:          PeerClosed,
		inFlight:       make(map[uint32]inFlightRequest),
	}
	a.peers[name] = p
	return p.info(), nil
}

// BeginCapabilityExchange moves a closed peer into the capability wait state.
func (a *DiameterPeerArbiter) BeginCapabilityExchange(name string, req CapabilityRequest) (PeerInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return PeerInfo{}, ErrUnknownPeer
	}
	if req.HopCount < 0 || req.HopCount > a.cfg.MaxHop {
		return PeerInfo{}, ErrHopLimitExceeded
	}
	if p.state != PeerClosed {
		return PeerInfo{}, ErrInvalidState
	}

	p.state = PeerCapabilityWait
	p.applications = nil
	return p.info(), nil
}

// AcceptCapabilities applies the capability exchange answer.
func (a *DiameterPeerArbiter) AcceptCapabilities(name string, ans CapabilityAnswer) (PeerInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return PeerInfo{}, ErrUnknownPeer
	}
	if p.state != PeerCapabilityWait {
		return PeerInfo{}, ErrInvalidState
	}
	if ans.ResultCode != CapabilitySuccess {
		p.state = PeerClosed
		p.applications = nil
		return PeerInfo{}, ErrCapabilityRejected
	}

	p.session++
	p.state = PeerOpen
	p.applications = uniqueStrings(ans.Applications)
	p.inFlight = make(map[uint32]inFlightRequest)
	p.duplicates = nil
	return p.info(), nil
}

// SubmitRequest submits one end-to-end request on an open peer.
func (a *DiameterPeerArbiter) SubmitRequest(name string, req Request) (SubmitOutcome, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return SubmitOutcome{}, ErrUnknownPeer
	}
	if p.state != PeerOpen {
		return SubmitOutcome{}, ErrPeerNotReady
	}
	if req.HopCount < 0 || req.HopCount > a.cfg.MaxHop {
		return SubmitOutcome{}, ErrHopLimitExceeded
	}
	if !containsString(p.applications, req.Application) {
		return SubmitOutcome{}, ErrUnsupportedApplication
	}

	if cached, ok := p.hasDuplicate(req.EndToEndID); ok {
		return SubmitOutcome{
			Accepted:  false,
			Duplicate: true,
			Cached:    cached,
			HasCached: true,
			InFlight:  len(p.inFlight),
		}, nil
	}
	if _, ok := p.inFlight[req.EndToEndID]; ok {
		return SubmitOutcome{
			Accepted:  false,
			Duplicate: true,
			InFlight:  len(p.inFlight),
		}, nil
	}
	if len(p.inFlight) >= a.cfg.MaxInFlight {
		return SubmitOutcome{}, ErrInFlightLimit
	}

	p.inFlight[req.EndToEndID] = inFlightRequest{request: req}
	return SubmitOutcome{Accepted: true, InFlight: len(p.inFlight)}, nil
}

// DeliverAnswer applies the conclusion of one in-flight request.
func (a *DiameterPeerArbiter) DeliverAnswer(name string, ans Answer) (DeliveryOutcome, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return DeliveryOutcome{}, ErrUnknownPeer
	}

	if _, ok := p.inFlight[ans.EndToEndID]; !ok {
		if _, cached := p.hasDuplicate(ans.EndToEndID); cached {
			return DeliveryOutcome{}, ErrUnknownAnswer
		}
		if p.wasInClosedSession(ans.EndToEndID) {
			p.droppedAnswers = append(p.droppedAnswers, droppedAnswerAudit{
				EndToEndID: ans.EndToEndID,
				Session:    p.session,
				Reason:     "request belongs to a closed session",
			})
			return DeliveryOutcome{Delivered: false, InFlight: len(p.inFlight)}, nil
		}
		return DeliveryOutcome{}, ErrUnknownAnswer
	}

	delete(p.inFlight, ans.EndToEndID)
	p.rememberAnswer(ans, a.cfg.MaxDuplicateEntries)
	return DeliveryOutcome{Delivered: true, InFlight: len(p.inFlight)}, nil
}

// ProcessWatchdog applies one watchdog observation of the given elapsed time.
func (a *DiameterPeerArbiter) ProcessWatchdog(name string, elapsed time.Duration) (WatchdogOutcome, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return WatchdogOutcome{}, ErrUnknownPeer
	}
	if elapsed < a.cfg.WatchdogTimeout {
		return WatchdogOutcome{}, nil
	}

	switch p.state {
	case PeerOpen:
		p.state = PeerSuspicious
		return WatchdogOutcome{Suspicious: true}, nil
	case PeerSuspicious:
		a.closePeerLocked(p, "watchdog timeout")
		return WatchdogOutcome{Closed: true}, nil
	default:
		return WatchdogOutcome{}, nil
	}
}

// ClosePeer closes the peer and invalidates its in-flight requests.
func (a *DiameterPeerArbiter) ClosePeer(name, reason string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return ErrUnknownPeer
	}
	if p.state == PeerClosed {
		return ErrInvalidState
	}
	a.closePeerLocked(p, reason)
	return nil
}

func (a *DiameterPeerArbiter) closePeerLocked(p *peer, reason string) {
	ids := make([]uint32, 0, len(p.inFlight))
	for id := range p.inFlight {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	p.closedSessions = append(p.closedSessions, closedSessionAudit{
		Session:     p.session,
		Reason:      reason,
		EndToEndIDs: ids,
	})
	p.inFlight = make(map[uint32]inFlightRequest)
	p.state = PeerClosed
	p.applications = nil
}

// PeerInfo returns a snapshot of one registered peer.
func (a *DiameterPeerArbiter) PeerInfo(name string) (PeerInfo, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return PeerInfo{}, false
	}
	return p.info(), true
}

// InFlight reports the in-flight request count of one peer.
func (a *DiameterPeerArbiter) InFlight(name string) (InFlightStat, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return InFlightStat{}, ErrUnknownPeer
	}
	return InFlightStat{Current: len(p.inFlight), Limit: a.cfg.MaxInFlight}, nil
}

// AnswerFor returns the cached conclusion of an end-to-end request.
func (a *DiameterPeerArbiter) AnswerFor(name string, e2e uint32) (Answer, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	p, ok := a.peers[name]
	if !ok {
		return Answer{}, false
	}
	return p.hasDuplicate(e2e)
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotPayload struct {
	Peers []snapshotPeer `json:"peers"`
}

type snapshotPeer struct {
	Name                   string               `json:"name"`
	OriginHost             string               `json:"originHost"`
	OriginRealm            string               `json:"originRealm"`
	State                  PeerState            `json:"state"`
	ConfiguredApplications []string             `json:"configuredApplications,omitempty"`
	Applications           []string             `json:"applications,omitempty"`
	Session                uint64               `json:"session"`
	InFlight               []Request            `json:"inFlight,omitempty"`
	Duplicates             []Answer             `json:"duplicates,omitempty"`
	ClosedSessions         []closedSessionAudit `json:"closedSessions,omitempty"`
	DroppedAnswers         []droppedAnswerAudit `json:"droppedAnswers,omitempty"`
}

// Snapshot serialises the peers, in-flight requests and duplicate conclusions.
func (a *DiameterPeerArbiter) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rawPayload, err := json.Marshal(a.snapshotLocked())
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawPayload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  rawPayload,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	if len(data) > a.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

func (a *DiameterPeerArbiter) snapshotLocked() snapshotPayload {
	names := make([]string, 0, len(a.peers))
	for name := range a.peers {
		names = append(names, name)
	}
	sort.Strings(names)

	peers := make([]snapshotPeer, 0, len(names))
	for _, name := range names {
		p := a.peers[name]
		ids := make([]uint32, 0, len(p.inFlight))
		for id := range p.inFlight {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		inFlight := make([]Request, 0, len(ids))
		for _, id := range ids {
			inFlight = append(inFlight, p.inFlight[id].request)
		}
		closedSessions := make([]closedSessionAudit, 0, len(p.closedSessions))
		for _, session := range p.closedSessions {
			closedSessions = append(closedSessions, closedSessionAudit{
				Session:     session.Session,
				Reason:      session.Reason,
				EndToEndIDs: append([]uint32(nil), session.EndToEndIDs...),
			})
		}
		peers = append(peers, snapshotPeer{
			Name:                   p.name,
			OriginHost:             p.originHost,
			OriginRealm:            p.originRealm,
			State:                  p.state,
			ConfiguredApplications: copyStrings(p.configuredApps),
			Applications:           copyStrings(p.applications),
			Session:                p.session,
			InFlight:               inFlight,
			Duplicates:             append([]Answer(nil), p.duplicates...),
			ClosedSessions:         closedSessions,
			DroppedAnswers:         append([]droppedAnswerAudit(nil), p.droppedAnswers...),
		})
	}
	return snapshotPayload{Peers: peers}
}

// Restore replaces the arbiter state from a snapshot payload.
func (a *DiameterPeerArbiter) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if len(data) > a.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}

	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := decodeStrict(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	peers, err := a.peersFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	a.peers = peers
	a.mu.Unlock()
	return nil
}

func decodeStrict(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func (a *DiameterPeerArbiter) peersFromSnapshot(payload snapshotPayload) (map[string]*peer, error) {
	peers := make(map[string]*peer, len(payload.Peers))
	for _, source := range payload.Peers {
		name := strings.TrimSpace(source.Name)
		if name == "" || name != source.Name {
			return nil, ErrBadSnapshot
		}
		if _, exists := peers[name]; exists {
			return nil, ErrBadSnapshot
		}
		if !validPeerState(source.State) {
			return nil, ErrBadSnapshot
		}
		if len(source.InFlight) > a.cfg.MaxInFlight {
			return nil, ErrBadSnapshot
		}
		if len(source.Duplicates) > a.cfg.MaxDuplicateEntries {
			return nil, ErrBadSnapshot
		}

		p := &peer{
			name:           name,
			originHost:     source.OriginHost,
			originRealm:    source.OriginRealm,
			configuredApps: uniqueStrings(source.ConfiguredApplications),
			state:          source.State,
			applications:   uniqueStrings(source.Applications),
			session:        source.Session,
			inFlight:       make(map[uint32]inFlightRequest, len(source.InFlight)),
		}

		for _, request := range source.InFlight {
			if _, exists := p.inFlight[request.EndToEndID]; exists {
				return nil, ErrBadSnapshot
			}
			if request.HopCount < 0 || request.HopCount > a.cfg.MaxHop {
				return nil, ErrBadSnapshot
			}
			if !containsString(p.applications, request.Application) {
				return nil, ErrBadSnapshot
			}
			p.inFlight[request.EndToEndID] = inFlightRequest{request: request}
		}
		if len(p.inFlight) > 0 && p.state != PeerOpen && p.state != PeerSuspicious {
			return nil, ErrBadSnapshot
		}

		for _, answer := range source.Duplicates {
			if _, exists := p.hasDuplicate(answer.EndToEndID); exists {
				return nil, ErrBadSnapshot
			}
			if _, exists := p.inFlight[answer.EndToEndID]; exists {
				return nil, ErrBadSnapshot
			}
			p.duplicates = append(p.duplicates, answer)
		}
		for _, session := range source.ClosedSessions {
			p.closedSessions = append(p.closedSessions, closedSessionAudit{
				Session:     session.Session,
				Reason:      session.Reason,
				EndToEndIDs: append([]uint32(nil), session.EndToEndIDs...),
			})
		}
		p.droppedAnswers = append(p.droppedAnswers, source.DroppedAnswers...)
		peers[name] = p
	}
	return peers, nil
}
