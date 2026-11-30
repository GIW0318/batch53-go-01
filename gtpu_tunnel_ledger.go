package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

var (
	ErrInvalidPeer      = errors.New("invalid peer address")
	ErrInvalidTEID      = errors.New("invalid TEID")
	ErrTEIDInUse        = errors.New("TEID already in use for peer")
	ErrStaleCounter     = errors.New("restart counter is not newer than current")
	ErrTunnelNotFound   = errors.New("tunnel not found")
	ErrTunnelActive     = errors.New("tunnel is still active")
	ErrPerPeerLimit     = errors.New("per-peer tunnel limit reached")
	ErrTunnelLimit      = errors.New("tunnel limit reached")
	ErrEchoQueueFull    = errors.New("echo wait queue is full")
	ErrEchoDuplicate    = errors.New("echo sequence already pending")
	ErrEchoNotFound     = errors.New("echo sequence is not pending")
	ErrSnapshotTooLarge = errors.New("snapshot exceeds configured size")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// TunnelState is the lifecycle phase of one GTP-U tunnel.
type TunnelState string

const (
	TunnelActive     TunnelState = "active"
	TunnelSuspicious TunnelState = "suspicious"
	TunnelStale      TunnelState = "stale"
)

// Limits applied when the corresponding configuration field is left at zero.
const (
	DefaultMaxTunnels       = 32
	DefaultMaxPerPeer       = 8
	DefaultMaxEchoQueue     = 16
	DefaultMaxSnapshotBytes = 1 << 20
)

// LedgerConfig carries the hard limits of the tunnel ledger.
type LedgerConfig struct {
	MaxTunnels       int
	MaxPerPeer       int
	MaxEchoQueue     int
	MaxSnapshotBytes int
}

// TunnelRequest asks for one tunnel endpoint.
type TunnelRequest struct {
	TEID           uint32
	RestartCounter uint32
}

// Tunnel is one TEID endpoint of a peer.
type Tunnel struct {
	Peer           string
	TEID           uint32
	RestartCounter uint32
	State          TunnelState
	EchoSeq        uint32
	HasPending     bool
	CreatedSeq     uint64
}

// RestartOutcome reports the result of a restart counter update.
type RestartOutcome struct {
	Previous uint32
	Current  uint32
	Stale    int
}

// EchoOutcome reports the result of one echo operation.
type EchoOutcome struct {
	Queued  bool
	Matched bool
	Marked  bool
	Pending int
}

type peerState struct {
	Counter uint32
	Tunnels []Tunnel
}

type ledgerStats struct {
	Created       uint64 `json:"created"`
	Restarts      uint64 `json:"restarts"`
	Reclaimed     uint64 `json:"reclaimed"`
	EchoRequests  uint64 `json:"echo_requests"`
	EchoMatched   uint64 `json:"echo_matched"`
	EchoMissed    uint64 `json:"echo_missed"`
	EchoTimeouts  uint64 `json:"echo_timeouts"`
	LateResponses uint64 `json:"late_responses"`
}

// GtpuTunnelLedger keeps the tunnel endpoints, restart counters and echo queue.
type GtpuTunnelLedger struct {
	mu      sync.RWMutex
	cfg     LedgerConfig
	peers   map[string]*peerState
	total   int
	echoes  int
	nextSeq uint64
	stats   ledgerStats
}

// NewGtpuTunnelLedger builds an empty ledger with the given limits.
func NewGtpuTunnelLedger(cfg LedgerConfig) *GtpuTunnelLedger {
	if cfg.MaxTunnels <= 0 {
		cfg.MaxTunnels = DefaultMaxTunnels
	}
	if cfg.MaxPerPeer <= 0 {
		cfg.MaxPerPeer = DefaultMaxPerPeer
	}
	if cfg.MaxEchoQueue <= 0 {
		cfg.MaxEchoQueue = DefaultMaxEchoQueue
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	return &GtpuTunnelLedger{
		cfg:     cfg,
		peers:   make(map[string]*peerState),
		nextSeq: 1,
	}
}

func validPeer(peer string) bool {
	return strings.TrimSpace(peer) != ""
}

func (l *GtpuTunnelLedger) findLiveLocked(peer string, teid uint32) (*peerState, *Tunnel) {
	p, ok := l.peers[peer]
	if !ok {
		return nil, nil
	}
	var found *Tunnel
	for i := range p.Tunnels {
		t := &p.Tunnels[i]
		if t.TEID != teid || t.RestartCounter != p.Counter || t.State == TunnelStale {
			continue
		}
		if found == nil || t.CreatedSeq > found.CreatedSeq {
			found = t
		}
	}
	return p, found
}

func clearPending(t *Tunnel) bool {
	if !t.HasPending {
		return false
	}
	t.HasPending = false
	t.EchoSeq = 0
	return true
}

// CreateTunnel registers one TEID endpoint for a peer.
func (l *GtpuTunnelLedger) CreateTunnel(peer string, req TunnelRequest) (Tunnel, error) {
	if !validPeer(peer) {
		return Tunnel{}, ErrInvalidPeer
	}
	if req.TEID == 0 {
		return Tunnel{}, ErrInvalidTEID
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.peers[peer]
	if ok {
		if req.RestartCounter != p.Counter {
			return Tunnel{}, ErrStaleCounter
		}
		for i := range p.Tunnels {
			t := &p.Tunnels[i]
			if t.TEID == req.TEID && t.RestartCounter == p.Counter {
				return Tunnel{}, ErrTEIDInUse
			}
		}
		if len(p.Tunnels) >= l.cfg.MaxPerPeer {
			return Tunnel{}, ErrPerPeerLimit
		}
	}
	if l.total >= l.cfg.MaxTunnels {
		return Tunnel{}, ErrTunnelLimit
	}

	if !ok {
		p = &peerState{Counter: req.RestartCounter}
		l.peers[peer] = p
	}

	tunnel := Tunnel{
		Peer:           peer,
		TEID:           req.TEID,
		RestartCounter: req.RestartCounter,
		State:          TunnelActive,
		CreatedSeq:     l.nextSeq,
	}
	l.nextSeq++
	p.Tunnels = append(p.Tunnels, tunnel)
	l.total++
	l.stats.Created++
	return tunnel, nil
}

// Lookup returns the current live tunnel of a peer and TEID.
func (l *GtpuTunnelLedger) Lookup(peer string, teid uint32) (Tunnel, bool) {
	if !validPeer(peer) || teid == 0 {
		return Tunnel{}, false
	}

	l.mu.RLock()
	defer l.mu.RUnlock()

	_, t := l.findLiveLocked(peer, teid)
	if t == nil {
		return Tunnel{}, false
	}
	return *t, true
}

// UpdateRestartCounter applies a newer restart counter of a peer.
func (l *GtpuTunnelLedger) UpdateRestartCounter(peer string, counter uint32) (RestartOutcome, error) {
	if !validPeer(peer) {
		return RestartOutcome{}, ErrInvalidPeer
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.peers[peer]
	if !ok {
		l.peers[peer] = &peerState{Counter: counter}
		return RestartOutcome{Previous: 0, Current: counter}, nil
	}
	if counter <= p.Counter {
		return RestartOutcome{}, ErrStaleCounter
	}

	previous := p.Counter
	stale := 0
	for i := range p.Tunnels {
		t := &p.Tunnels[i]
		if clearPending(t) {
			l.echoes--
		}
		if t.State != TunnelStale {
			t.State = TunnelStale
			stale++
		}
	}
	p.Counter = counter
	l.stats.Restarts++
	return RestartOutcome{Previous: previous, Current: counter, Stale: stale}, nil
}

// HandleEchoRequest queues one echo probe for a tunnel.
func (l *GtpuTunnelLedger) HandleEchoRequest(peer string, teid uint32, seq uint32) (EchoOutcome, error) {
	if !validPeer(peer) {
		return EchoOutcome{}, ErrInvalidPeer
	}
	if teid == 0 {
		return EchoOutcome{}, ErrInvalidTEID
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	_, t := l.findLiveLocked(peer, teid)
	if t == nil {
		return EchoOutcome{}, ErrTunnelNotFound
	}
	if t.HasPending {
		return EchoOutcome{Pending: l.echoes}, ErrEchoDuplicate
	}
	if l.echoes >= l.cfg.MaxEchoQueue {
		return EchoOutcome{Pending: l.echoes}, ErrEchoQueueFull
	}

	t.HasPending = true
	t.EchoSeq = seq
	l.echoes++
	l.stats.EchoRequests++
	return EchoOutcome{Queued: true, Pending: l.echoes}, nil
}

// HandleEchoResponse applies one echo response.
func (l *GtpuTunnelLedger) HandleEchoResponse(peer string, teid uint32, seq uint32) (EchoOutcome, error) {
	if !validPeer(peer) {
		return EchoOutcome{}, ErrInvalidPeer
	}
	if teid == 0 {
		return EchoOutcome{}, ErrInvalidTEID
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.peers[peer]
	if !ok {
		l.stats.LateResponses++
		return EchoOutcome{Pending: l.echoes}, nil
	}

	var target *Tunnel
	for i := range p.Tunnels {
		t := &p.Tunnels[i]
		if t.TEID != teid || t.RestartCounter != p.Counter || t.State == TunnelStale {
			continue
		}
		if target == nil || t.CreatedSeq > target.CreatedSeq {
			target = t
		}
	}
	if target == nil {
		l.stats.LateResponses++
		return EchoOutcome{Pending: l.echoes}, nil
	}
	if target.HasPending && target.EchoSeq == seq {
		target.HasPending = false
		target.EchoSeq = 0
		l.echoes--
		l.stats.EchoMatched++
		return EchoOutcome{Matched: true, Pending: l.echoes}, nil
	}
	if target.HasPending {
		l.stats.EchoMissed++
	} else {
		l.stats.LateResponses++
	}
	return EchoOutcome{Pending: l.echoes}, nil
}

// EchoTimeout records a missing echo response.
func (l *GtpuTunnelLedger) EchoTimeout(peer string, teid uint32, seq uint32) (EchoOutcome, error) {
	if !validPeer(peer) {
		return EchoOutcome{}, ErrInvalidPeer
	}
	if teid == 0 {
		return EchoOutcome{}, ErrInvalidTEID
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	_, t := l.findLiveLocked(peer, teid)
	if t == nil {
		return EchoOutcome{}, ErrTunnelNotFound
	}
	if !t.HasPending || t.EchoSeq != seq {
		return EchoOutcome{Pending: l.echoes}, ErrEchoNotFound
	}

	t.HasPending = false
	t.EchoSeq = 0
	l.echoes--
	t.State = TunnelSuspicious
	l.stats.EchoTimeouts++
	return EchoOutcome{Marked: true, Pending: l.echoes}, nil
}

// MarkStale marks one live tunnel as stale.
func (l *GtpuTunnelLedger) MarkStale(peer string, teid uint32) error {
	if !validPeer(peer) {
		return ErrInvalidPeer
	}
	if teid == 0 {
		return ErrInvalidTEID
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	_, t := l.findLiveLocked(peer, teid)
	if t == nil {
		return ErrTunnelNotFound
	}
	if clearPending(t) {
		l.echoes--
	}
	t.State = TunnelStale
	return nil
}

// Reclaim removes one suspicious or stale tunnel.
func (l *GtpuTunnelLedger) Reclaim(peer string, teid uint32) (Tunnel, error) {
	if !validPeer(peer) {
		return Tunnel{}, ErrInvalidPeer
	}
	if teid == 0 {
		return Tunnel{}, ErrInvalidTEID
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.peers[peer]
	if !ok {
		return Tunnel{}, ErrTunnelNotFound
	}

	reclaimable := -1
	active := -1
	for i := range p.Tunnels {
		t := &p.Tunnels[i]
		if t.TEID != teid {
			continue
		}
		switch t.State {
		case TunnelSuspicious, TunnelStale:
			if reclaimable == -1 || t.CreatedSeq > p.Tunnels[reclaimable].CreatedSeq {
				reclaimable = i
			}
		case TunnelActive:
			if active == -1 || t.CreatedSeq > p.Tunnels[active].CreatedSeq {
				active = i
			}
		}
	}
	if reclaimable == -1 {
		if active != -1 {
			return Tunnel{}, ErrTunnelActive
		}
		return Tunnel{}, ErrTunnelNotFound
	}

	removed := p.Tunnels[reclaimable]
	if clearPending(&removed) {
		l.echoes--
	}
	copy(p.Tunnels[reclaimable:], p.Tunnels[reclaimable+1:])
	p.Tunnels = p.Tunnels[:len(p.Tunnels)-1]
	l.total--
	l.stats.Reclaimed++
	return removed, nil
}

// SweepStale removes every stale tunnel of a peer and reports the count.
func (l *GtpuTunnelLedger) SweepStale(peer string) int {
	if !validPeer(peer) {
		return 0
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	p, ok := l.peers[peer]
	if !ok {
		return 0
	}

	kept := make([]Tunnel, 0, len(p.Tunnels))
	removed := 0
	for i := range p.Tunnels {
		t := p.Tunnels[i]
		if t.State != TunnelStale {
			kept = append(kept, t)
			continue
		}
		if clearPending(&t) {
			l.echoes--
		}
		removed++
		l.total--
		l.stats.Reclaimed++
	}
	p.Tunnels = kept
	return removed
}

// Tunnels lists every tunnel of a peer in creation order.
func (l *GtpuTunnelLedger) Tunnels(peer string) []Tunnel {
	if !validPeer(peer) {
		return []Tunnel{}
	}

	l.mu.RLock()
	defer l.mu.RUnlock()

	p, ok := l.peers[peer]
	if !ok {
		return []Tunnel{}
	}
	out := make([]Tunnel, len(p.Tunnels))
	copy(out, p.Tunnels)
	return out
}

const snapshotVersion = 1

type snapshotPeer struct {
	Counter uint32   `json:"counter"`
	Tunnels []Tunnel `json:"tunnels"`
}

type snapshotPayload struct {
	Version  int                     `json:"version"`
	NextSeq  uint64                  `json:"next_seq"`
	Peers    map[string]snapshotPeer `json:"peers"`
	Stats    ledgerStats             `json:"stats"`
	Checksum string                  `json:"checksum,omitempty"`
}

type tunnelKey struct {
	Counter uint32
	TEID    uint32
}

// Snapshot serialises the peers, tunnels and echo queue.
func (l *GtpuTunnelLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	payload := snapshotPayload{
		Version: snapshotVersion,
		NextSeq: l.nextSeq,
		Peers:   make(map[string]snapshotPeer, len(l.peers)),
		Stats:   l.stats,
	}
	for peer, p := range l.peers {
		tunnels := make([]Tunnel, len(p.Tunnels))
		copy(tunnels, p.Tunnels)
		payload.Peers[peer] = snapshotPeer{Counter: p.Counter, Tunnels: tunnels}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	payload.Checksum = hex.EncodeToString(sum[:])
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(data) > l.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the ledger state from a snapshot payload.
func (l *GtpuTunnelLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if len(data) > l.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Checksum == "" {
		return ErrBadSnapshot
	}
	storedChecksum := payload.Checksum
	payload.Checksum = ""
	raw, err := json.Marshal(payload)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(raw)
	if storedChecksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	newPeers := make(map[string]*peerState, len(payload.Peers))
	total := 0
	echoes := 0
	maxCreated := uint64(0)
	for peer, sp := range payload.Peers {
		if !validPeer(peer) {
			return ErrBadSnapshot
		}
		if len(sp.Tunnels) > l.cfg.MaxPerPeer {
			return ErrPerPeerLimit
		}
		seen := make(map[tunnelKey]struct{}, len(sp.Tunnels))
		tunnels := make([]Tunnel, len(sp.Tunnels))
		for i, t := range sp.Tunnels {
			if t.Peer != peer || t.TEID == 0 {
				return ErrBadSnapshot
			}
			switch t.State {
			case TunnelActive, TunnelSuspicious, TunnelStale:
			default:
				return ErrBadSnapshot
			}
			if t.RestartCounter > sp.Counter {
				return ErrBadSnapshot
			}
			if t.RestartCounter != sp.Counter && t.State != TunnelStale {
				return ErrBadSnapshot
			}
			key := tunnelKey{Counter: t.RestartCounter, TEID: t.TEID}
			if _, ok := seen[key]; ok {
				return ErrBadSnapshot
			}
			seen[key] = struct{}{}
			if t.HasPending {
				if t.State == TunnelStale {
					return ErrBadSnapshot
				}
				echoes++
				if echoes > l.cfg.MaxEchoQueue {
					return ErrEchoQueueFull
				}
			}
			if t.CreatedSeq > maxCreated {
				maxCreated = t.CreatedSeq
			}
			tunnels[i] = t
		}
		total += len(tunnels)
		if total > l.cfg.MaxTunnels {
			return ErrTunnelLimit
		}
		newPeers[peer] = &peerState{Counter: sp.Counter, Tunnels: tunnels}
	}

	nextSeq := payload.NextSeq
	if nextSeq <= maxCreated {
		nextSeq = maxCreated + 1
	}
	if nextSeq == 0 {
		nextSeq = 1
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.peers = newPeers
	l.total = total
	l.echoes = echoes
	l.nextSeq = nextSeq
	l.stats = payload.Stats
	return nil
}
