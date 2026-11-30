package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConnection = errors.New("invalid connection id")
	ErrConnectionExists  = errors.New("connection already open")
	ErrConnectionClosed  = errors.New("connection is closed")
	ErrChannelLimit      = errors.New("channel limit reached")
	ErrChannelInUse      = errors.New("channel number already in use")
	ErrChannelClosed     = errors.New("channel is not open")
	ErrChannelBusy       = errors.New("channel still has pending content")
	ErrFrameTooLarge     = errors.New("frame exceeds maximum size")
	ErrInvalidContent    = errors.New("content header and body are required")
	ErrPendingLimit      = errors.New("pending frame limit reached")
	ErrInvalidFlow       = errors.New("invalid flow credit")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds configured size")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// FrameKind identifies the AMQP frame class.
type FrameKind string

const (
	FrameMethod        FrameKind = "method"
	FrameContentHeader FrameKind = "content_header"
	FrameContentBody   FrameKind = "content_body"
)

// ChannelState is the lifecycle phase of one multiplexed channel.
type ChannelState string

const (
	ChannelOpen   ChannelState = "open"
	ChannelClosed ChannelState = "closed"
)

// Limits applied when the corresponding configuration field is left at zero.
const (
	DefaultMaxChannels      = 16
	DefaultMaxFrameBytes    = 131072
	DefaultMaxPendingFrames = 64
	DefaultHeartbeatTimeout = 30 * time.Second
	DefaultMaxSnapshotBytes = 1 << 20
)

// WardenConfig carries the hard limits of one connection warden.
type WardenConfig struct {
	MaxChannels      int
	MaxFrameBytes    int
	MaxPendingFrames int
	HeartbeatTimeout time.Duration
	MaxSnapshotBytes int
}

// Method is one AMQP method frame.
type Method struct {
	ClassID  uint16
	MethodID uint16
	Payload  []byte
}

// Content is one content header followed by its content body.
type Content struct {
	Header []byte
	Body   []byte
}

// Frame is one emitted AMQP frame.
type Frame struct {
	Connection string
	Channel    uint16
	Kind       FrameKind
	Payload    []byte
}

// ChannelInfo is a read-only view of one channel.
type ChannelInfo struct {
	Connection string
	Channel    uint16
	State      ChannelState
	Credit     int
	Queued     int
}

// Sent reports how one content send was handled.
type Sent struct {
	Queued bool
	Bytes  int
	Credit int
}

// CloseOutcome reports the result of a channel close.
type CloseOutcome struct {
	Channel uint16
	Closed  bool
	Queued  int
}

// FlowState reports the credit and queue of one channel.
type FlowState struct {
	Credit int
	Queued int
}

// HeartbeatOutcome reports the result of one heartbeat observation.
type HeartbeatOutcome struct {
	Closed   bool
	Channels int
}

// AmqpChannelWarden keeps the connections, their channels and the frame order.
type AmqpChannelWarden struct {
	cfg WardenConfig
}

// NewAmqpChannelWarden builds an empty warden with the given limits.
func NewAmqpChannelWarden(cfg WardenConfig) *AmqpChannelWarden {
	return &AmqpChannelWarden{cfg: cfg}
}

// OpenConnection opens one multiplexed connection.
func (w *AmqpChannelWarden) OpenConnection(connID string) error {
	return errNotImplemented
}

// CloseConnection closes the connection and every channel on it.
func (w *AmqpChannelWarden) CloseConnection(connID, reason string) error {
	return errNotImplemented
}

// OpenChannel opens one channel number on an open connection.
func (w *AmqpChannelWarden) OpenChannel(connID string, channel uint16) (ChannelInfo, error) {
	return ChannelInfo{}, errNotImplemented
}

// CloseChannel closes one channel after its pending content is settled.
func (w *AmqpChannelWarden) CloseChannel(connID string, channel uint16) (CloseOutcome, error) {
	return CloseOutcome{}, errNotImplemented
}

// SendMethod emits one method frame on an open channel.
func (w *AmqpChannelWarden) SendMethod(connID string, channel uint16, method Method) error {
	return errNotImplemented
}

// SendContent emits or queues one content header and its body.
func (w *AmqpChannelWarden) SendContent(connID string, channel uint16, content Content) (Sent, error) {
	return Sent{}, errNotImplemented
}

// SetFlow replaces the byte credit of one channel and releases queued content.
func (w *AmqpChannelWarden) SetFlow(connID string, channel uint16, credit int) (FlowState, error) {
	return FlowState{}, errNotImplemented
}

// Heartbeat applies one heartbeat observation of the given elapsed time.
func (w *AmqpChannelWarden) Heartbeat(connID string, elapsed time.Duration) (HeartbeatOutcome, error) {
	return HeartbeatOutcome{}, errNotImplemented
}

// PendingFrames reports the queued content count of one channel.
func (w *AmqpChannelWarden) PendingFrames(connID string, channel uint16) int {
	return 0
}

// ChannelInfo returns a snapshot of one channel.
func (w *AmqpChannelWarden) ChannelInfo(connID string, channel uint16) (ChannelInfo, bool) {
	return ChannelInfo{}, false
}

// DrainFrames returns the emitted frames of one connection in order.
func (w *AmqpChannelWarden) DrainFrames(connID string) []Frame {
	return nil
}

// Snapshot serialises the connections, channels and pending content.
func (w *AmqpChannelWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the warden state from a snapshot payload.
func (w *AmqpChannelWarden) Restore(data []byte) error {
	return errNotImplemented
}
