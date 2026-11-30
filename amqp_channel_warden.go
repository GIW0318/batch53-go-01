package task

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

var (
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

// methodFrameOverhead is the class-id plus method-id prefix of a method frame.
const methodFrameOverhead = 4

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

// queuedContent is one content header/body pair waiting for flow credit.
type queuedContent struct {
	header []byte
	body   []byte
}

// channelState tracks one multiplexed channel number.
type channelState struct {
	state  ChannelState
	credit int
	queue  []queuedContent
}

// connState tracks one connection and its channels.
type connState struct {
	closed   bool
	reason   string
	channels map[uint16]*channelState
	frames   []Frame
}

// AmqpChannelWarden keeps the connections, their channels and the frame order.
type AmqpChannelWarden struct {
	mu    sync.Mutex
	cfg   WardenConfig
	conns map[string]*connState
}

// NewAmqpChannelWarden builds an empty warden with the given limits.
func NewAmqpChannelWarden(cfg WardenConfig) *AmqpChannelWarden {
	if cfg.MaxChannels <= 0 {
		cfg.MaxChannels = DefaultMaxChannels
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = DefaultMaxFrameBytes
	}
	if cfg.MaxPendingFrames <= 0 {
		cfg.MaxPendingFrames = DefaultMaxPendingFrames
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = DefaultHeartbeatTimeout
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	return &AmqpChannelWarden{cfg: cfg, conns: make(map[string]*connState)}
}

// OpenConnection opens one multiplexed connection.
func (w *AmqpChannelWarden) OpenConnection(connID string) error {
	if strings.TrimSpace(connID) == "" {
		return ErrInvalidConnection
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if conn, ok := w.conns[connID]; ok && !conn.closed {
		return ErrConnectionExists
	}
	w.conns[connID] = &connState{channels: make(map[uint16]*channelState)}
	return nil
}

// CloseConnection closes the connection and every channel on it.
func (w *AmqpChannelWarden) CloseConnection(connID, reason string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, ok := w.conns[connID]
	if !ok || conn.closed {
		return ErrConnectionClosed
	}
	w.closeConnectionLocked(conn, reason)
	return nil
}

// closeConnectionLocked invalidates every channel of the connection.
func (w *AmqpChannelWarden) closeConnectionLocked(conn *connState, reason string) {
	conn.closed = true
	conn.reason = reason
	conn.channels = make(map[uint16]*channelState)
}

// openConnLocked returns the connection when it exists and is open.
func (w *AmqpChannelWarden) openConnLocked(connID string) (*connState, error) {
	conn, ok := w.conns[connID]
	if !ok || conn.closed {
		return nil, ErrConnectionClosed
	}
	return conn, nil
}

// openChannelLocked returns the channel when it exists and is open.
func openChannelLocked(conn *connState, channel uint16) (*channelState, error) {
	ch, ok := conn.channels[channel]
	if !ok || ch.state != ChannelOpen {
		return nil, ErrChannelClosed
	}
	return ch, nil
}

// OpenChannel opens one channel number on an open connection.
func (w *AmqpChannelWarden) OpenChannel(connID string, channel uint16) (ChannelInfo, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, err := w.openConnLocked(connID)
	if err != nil {
		return ChannelInfo{}, err
	}
	if ch, ok := conn.channels[channel]; ok && ch.state == ChannelOpen {
		return ChannelInfo{}, ErrChannelInUse
	}
	open := 0
	for _, ch := range conn.channels {
		if ch.state == ChannelOpen {
			open++
		}
	}
	if _, exists := conn.channels[channel]; !exists && open >= w.cfg.MaxChannels {
		return ChannelInfo{}, ErrChannelLimit
	}
	conn.channels[channel] = &channelState{state: ChannelOpen}
	return ChannelInfo{Connection: connID, Channel: channel, State: ChannelOpen}, nil
}

// CloseChannel closes one channel after its pending content is settled.
func (w *AmqpChannelWarden) CloseChannel(connID string, channel uint16) (CloseOutcome, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, err := w.openConnLocked(connID)
	if err != nil {
		return CloseOutcome{}, err
	}
	ch, err := openChannelLocked(conn, channel)
	if err != nil {
		return CloseOutcome{}, err
	}
	if queued := len(ch.queue); queued > 0 {
		return CloseOutcome{Channel: channel, Queued: queued}, ErrChannelBusy
	}
	ch.state = ChannelClosed
	ch.credit = 0
	return CloseOutcome{Channel: channel, Closed: true}, nil
}

// SendMethod emits one method frame on an open channel.
func (w *AmqpChannelWarden) SendMethod(connID string, channel uint16, method Method) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, err := w.openConnLocked(connID)
	if err != nil {
		return err
	}
	if _, err := openChannelLocked(conn, channel); err != nil {
		return err
	}
	if methodFrameOverhead+len(method.Payload) > w.cfg.MaxFrameBytes {
		return ErrFrameTooLarge
	}
	conn.frames = append(conn.frames, Frame{
		Connection: connID,
		Channel:    channel,
		Kind:       FrameMethod,
		Payload:    append([]byte(nil), method.Payload...),
	})
	return nil
}

// SendContent emits or queues one content header and its body.
func (w *AmqpChannelWarden) SendContent(connID string, channel uint16, content Content) (Sent, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, err := w.openConnLocked(connID)
	if err != nil {
		return Sent{}, err
	}
	ch, err := openChannelLocked(conn, channel)
	if err != nil {
		return Sent{}, err
	}
	if len(content.Header) == 0 || len(content.Body) == 0 {
		return Sent{}, ErrInvalidContent
	}
	if len(content.Header) > w.cfg.MaxFrameBytes || len(content.Body) > w.cfg.MaxFrameBytes {
		return Sent{}, ErrFrameTooLarge
	}
	cost := len(content.Body)
	if len(ch.queue) == 0 && ch.credit >= cost {
		w.emitContentLocked(conn, connID, channel, content.Header, content.Body)
		ch.credit -= cost
		return Sent{Bytes: cost, Credit: ch.credit}, nil
	}
	if len(ch.queue) >= w.cfg.MaxPendingFrames {
		return Sent{}, ErrPendingLimit
	}
	ch.queue = append(ch.queue, queuedContent{
		header: append([]byte(nil), content.Header...),
		body:   append([]byte(nil), content.Body...),
	})
	return Sent{Queued: true, Bytes: cost, Credit: ch.credit}, nil
}

// emitContentLocked appends one header/body pair as adjacent frames.
func (w *AmqpChannelWarden) emitContentLocked(conn *connState, connID string, channel uint16, header, body []byte) {
	conn.frames = append(conn.frames,
		Frame{Connection: connID, Channel: channel, Kind: FrameContentHeader, Payload: append([]byte(nil), header...)},
		Frame{Connection: connID, Channel: channel, Kind: FrameContentBody, Payload: append([]byte(nil), body...)},
	)
}

// SetFlow replaces the byte credit of one channel and releases queued content.
func (w *AmqpChannelWarden) SetFlow(connID string, channel uint16, credit int) (FlowState, error) {
	if credit < 0 {
		return FlowState{}, ErrInvalidFlow
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, err := w.openConnLocked(connID)
	if err != nil {
		return FlowState{}, err
	}
	ch, err := openChannelLocked(conn, channel)
	if err != nil {
		return FlowState{}, err
	}
	ch.credit = credit
	for len(ch.queue) > 0 && ch.credit >= len(ch.queue[0].body) {
		next := ch.queue[0]
		ch.queue = ch.queue[1:]
		w.emitContentLocked(conn, connID, channel, next.header, next.body)
		ch.credit -= len(next.body)
	}
	return FlowState{Credit: ch.credit, Queued: len(ch.queue)}, nil
}

// Heartbeat applies one heartbeat observation of the given elapsed time.
func (w *AmqpChannelWarden) Heartbeat(connID string, elapsed time.Duration) (HeartbeatOutcome, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, err := w.openConnLocked(connID)
	if err != nil {
		return HeartbeatOutcome{}, err
	}
	if elapsed < w.cfg.HeartbeatTimeout {
		return HeartbeatOutcome{}, nil
	}
	channels := 0
	for _, ch := range conn.channels {
		if ch.state == ChannelOpen {
			channels++
		}
	}
	w.closeConnectionLocked(conn, "heartbeat timeout")
	return HeartbeatOutcome{Closed: true, Channels: channels}, nil
}

// PendingFrames reports the queued content count of one channel.
func (w *AmqpChannelWarden) PendingFrames(connID string, channel uint16) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, ok := w.conns[connID]
	if !ok || conn.closed {
		return 0
	}
	ch, ok := conn.channels[channel]
	if !ok {
		return 0
	}
	return len(ch.queue)
}

// ChannelInfo returns a snapshot of one channel.
func (w *AmqpChannelWarden) ChannelInfo(connID string, channel uint16) (ChannelInfo, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, ok := w.conns[connID]
	if !ok || conn.closed {
		return ChannelInfo{}, false
	}
	ch, ok := conn.channels[channel]
	if !ok {
		return ChannelInfo{}, false
	}
	return ChannelInfo{
		Connection: connID,
		Channel:    channel,
		State:      ch.state,
		Credit:     ch.credit,
		Queued:     len(ch.queue),
	}, true
}

// DrainFrames returns the emitted frames of one connection in order.
func (w *AmqpChannelWarden) DrainFrames(connID string) []Frame {
	w.mu.Lock()
	defer w.mu.Unlock()
	conn, ok := w.conns[connID]
	if !ok || len(conn.frames) == 0 {
		return nil
	}
	frames := conn.frames
	conn.frames = nil
	return frames
}

// snapshotFile is the serialized form of the warden state.
type snapshotFile struct {
	Connections []snapshotConn `json:"connections"`
}

type snapshotConn struct {
	ID       string            `json:"id"`
	Channels []snapshotChannel `json:"channels"`
}

type snapshotChannel struct {
	Number uint16            `json:"number"`
	State  ChannelState      `json:"state"`
	Credit int               `json:"credit"`
	Queue  []snapshotContent `json:"queue,omitempty"`
}

type snapshotContent struct {
	Header []byte `json:"header"`
	Body   []byte `json:"body"`
}

// Snapshot serialises the connections, channels and pending content.
func (w *AmqpChannelWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	file := snapshotFile{}
	for id, conn := range w.conns {
		if conn.closed {
			continue
		}
		sc := snapshotConn{ID: id}
		for number, ch := range conn.channels {
			sch := snapshotChannel{Number: number, State: ch.state, Credit: ch.credit}
			for _, q := range ch.queue {
				sch.Queue = append(sch.Queue, snapshotContent{
					Header: append([]byte(nil), q.header...),
					Body:   append([]byte(nil), q.body...),
				})
			}
			sc.Channels = append(sc.Channels, sch)
		}
		file.Connections = append(file.Connections, sc)
	}
	data, err := json.Marshal(file)
	if err != nil {
		return nil, err
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the warden state from a snapshot payload.
func (w *AmqpChannelWarden) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(data) > w.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}
	var file snapshotFile
	if err := json.Unmarshal(data, &file); err != nil {
		return ErrBadSnapshot
	}
	conns := make(map[string]*connState, len(file.Connections))
	for _, sc := range file.Connections {
		if strings.TrimSpace(sc.ID) == "" {
			return ErrBadSnapshot
		}
		if _, dup := conns[sc.ID]; dup {
			return ErrBadSnapshot
		}
		conn := &connState{channels: make(map[uint16]*channelState, len(sc.Channels))}
		open := 0
		for _, sch := range sc.Channels {
			if sch.State != ChannelOpen && sch.State != ChannelClosed {
				return ErrBadSnapshot
			}
			if sch.Credit < 0 {
				return ErrBadSnapshot
			}
			if _, dup := conn.channels[sch.Number]; dup {
				return ErrBadSnapshot
			}
			if sch.State == ChannelOpen {
				open++
			}
			if len(sch.Queue) > w.cfg.MaxPendingFrames {
				return ErrBadSnapshot
			}
			ch := &channelState{state: sch.State, credit: sch.Credit}
			for _, q := range sch.Queue {
				if len(q.Header) == 0 || len(q.Body) == 0 {
					return ErrBadSnapshot
				}
				if len(q.Header) > w.cfg.MaxFrameBytes || len(q.Body) > w.cfg.MaxFrameBytes {
					return ErrBadSnapshot
				}
				ch.queue = append(ch.queue, queuedContent{
					header: append([]byte(nil), q.Header...),
					body:   append([]byte(nil), q.Body...),
				})
			}
			conn.channels[sch.Number] = ch
		}
		if open > w.cfg.MaxChannels {
			return ErrBadSnapshot
		}
		conns[sc.ID] = conn
	}
	w.conns = conns
	return nil
}
