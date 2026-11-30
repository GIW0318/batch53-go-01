package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// DiameterPeerArbiter keeps the peer lifecycle, the in-flight requests and the
// duplicate request conclusions.
type DiameterPeerArbiter struct {
	cfg ArbiterConfig
}

// NewDiameterPeerArbiter builds an empty arbiter with the given limits.
func NewDiameterPeerArbiter(cfg ArbiterConfig) *DiameterPeerArbiter {
	return &DiameterPeerArbiter{cfg: cfg}
}

// RegisterPeer adds a peer in the closed state.
func (a *DiameterPeerArbiter) RegisterPeer(name string, cfg PeerConfig) (PeerInfo, error) {
	return PeerInfo{}, errNotImplemented
}

// BeginCapabilityExchange moves a closed peer into the capability wait state.
func (a *DiameterPeerArbiter) BeginCapabilityExchange(name string, req CapabilityRequest) (PeerInfo, error) {
	return PeerInfo{}, errNotImplemented
}

// AcceptCapabilities applies the capability exchange answer.
func (a *DiameterPeerArbiter) AcceptCapabilities(name string, ans CapabilityAnswer) (PeerInfo, error) {
	return PeerInfo{}, errNotImplemented
}

// SubmitRequest submits one end-to-end request on an open peer.
func (a *DiameterPeerArbiter) SubmitRequest(name string, req Request) (SubmitOutcome, error) {
	return SubmitOutcome{}, errNotImplemented
}

// DeliverAnswer applies the conclusion of one in-flight request.
func (a *DiameterPeerArbiter) DeliverAnswer(name string, ans Answer) (DeliveryOutcome, error) {
	return DeliveryOutcome{}, errNotImplemented
}

// ProcessWatchdog applies one watchdog observation of the given elapsed time.
func (a *DiameterPeerArbiter) ProcessWatchdog(name string, elapsed time.Duration) (WatchdogOutcome, error) {
	return WatchdogOutcome{}, errNotImplemented
}

// ClosePeer closes the peer and invalidates its in-flight requests.
func (a *DiameterPeerArbiter) ClosePeer(name, reason string) error {
	return errNotImplemented
}

// PeerInfo returns a snapshot of one registered peer.
func (a *DiameterPeerArbiter) PeerInfo(name string) (PeerInfo, bool) {
	return PeerInfo{}, false
}

// InFlight reports the in-flight request count of one peer.
func (a *DiameterPeerArbiter) InFlight(name string) (InFlightStat, error) {
	return InFlightStat{}, errNotImplemented
}

// AnswerFor returns the cached conclusion of an end-to-end request.
func (a *DiameterPeerArbiter) AnswerFor(name string, e2e uint32) (Answer, bool) {
	return Answer{}, false
}

// Snapshot serialises the peers, in-flight requests and duplicate conclusions.
func (a *DiameterPeerArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the arbiter state from a snapshot payload.
func (a *DiameterPeerArbiter) Restore(data []byte) error {
	return errNotImplemented
}
