package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// GtpuTunnelLedger keeps the tunnel endpoints, restart counters and echo queue.
type GtpuTunnelLedger struct {
	cfg LedgerConfig
}

// NewGtpuTunnelLedger builds an empty ledger with the given limits.
func NewGtpuTunnelLedger(cfg LedgerConfig) *GtpuTunnelLedger {
	return &GtpuTunnelLedger{cfg: cfg}
}

// CreateTunnel registers one TEID endpoint for a peer.
func (l *GtpuTunnelLedger) CreateTunnel(peer string, req TunnelRequest) (Tunnel, error) {
	return Tunnel{}, errNotImplemented
}

// Lookup returns the current live tunnel of a peer and TEID.
func (l *GtpuTunnelLedger) Lookup(peer string, teid uint32) (Tunnel, bool) {
	return Tunnel{}, false
}

// UpdateRestartCounter applies a newer restart counter of a peer.
func (l *GtpuTunnelLedger) UpdateRestartCounter(peer string, counter uint32) (RestartOutcome, error) {
	return RestartOutcome{}, errNotImplemented
}

// HandleEchoRequest queues one echo probe for a tunnel.
func (l *GtpuTunnelLedger) HandleEchoRequest(peer string, teid uint32, seq uint32) (EchoOutcome, error) {
	return EchoOutcome{}, errNotImplemented
}

// HandleEchoResponse applies one echo response.
func (l *GtpuTunnelLedger) HandleEchoResponse(peer string, teid uint32, seq uint32) (EchoOutcome, error) {
	return EchoOutcome{}, errNotImplemented
}

// EchoTimeout records a missing echo response.
func (l *GtpuTunnelLedger) EchoTimeout(peer string, teid uint32, seq uint32) (EchoOutcome, error) {
	return EchoOutcome{}, errNotImplemented
}

// MarkStale marks one live tunnel as stale.
func (l *GtpuTunnelLedger) MarkStale(peer string, teid uint32) error {
	return errNotImplemented
}

// Reclaim removes one suspicious or stale tunnel.
func (l *GtpuTunnelLedger) Reclaim(peer string, teid uint32) (Tunnel, error) {
	return Tunnel{}, errNotImplemented
}

// SweepStale removes every stale tunnel of a peer and reports the count.
func (l *GtpuTunnelLedger) SweepStale(peer string) int {
	return 0
}

// Tunnels lists every tunnel of a peer in creation order.
func (l *GtpuTunnelLedger) Tunnels(peer string) []Tunnel {
	return nil
}

// Snapshot serialises the peers, tunnels and echo queue.
func (l *GtpuTunnelLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger state from a snapshot payload.
func (l *GtpuTunnelLedger) Restore(data []byte) error {
	return errNotImplemented
}
