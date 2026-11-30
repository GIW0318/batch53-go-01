package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig    = errors.New("invalid dispatcher configuration")
	ErrInvalidCommandID = errors.New("invalid command id")
	ErrInvalidCommand   = errors.New("invalid command body")
	ErrQueueFull        = errors.New("pending command queue full")
	ErrChannelBusy      = errors.New("agent channel already has an inflight command")
	ErrQueueEmpty       = errors.New("no queued command to dispatch")
	ErrTicketNotFound   = errors.New("command ticket not found")
	ErrInvalidState     = errors.New("invalid ticket state")
	ErrResultPending    = errors.New("command result not ready")
	ErrResultDuplicate  = errors.New("command result already recorded")
	ErrTicketTerminal   = errors.New("command ticket already terminated")
	ErrResultBufferFull = errors.New("command result buffer full")
	ErrLateLimit        = errors.New("late result record limit reached")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Ticket lifecycle states.
const (
	TicketQueued    = "queued"
	TicketSent      = "sent"
	TicketAcked     = "acknowledged"
	TicketCompleted = "completed"
	TicketFailed    = "failed"
	TicketTimedOut  = "timed_out"
)

// AgentConfig bounds the command channel of one guest agent.
type AgentConfig struct {
	MaxQueued      int
	MaxResults     int
	MaxLate        int
	CommandTimeout time.Duration
}

// CommandSpec is a command submitted to the guest agent.
type CommandSpec struct {
	CommandID string
	Command   string
	Payload   string
}

// Ticket is one command sent to the guest agent.
type Ticket struct {
	ID        string
	CommandID string
	Command   string
	State     string
	Result    string
	Reason    string
	Attempts  int
	SentAt    time.Time
}

// SubmitResult reports a fresh or deduplicated submission.
type SubmitResult struct {
	Ticket    Ticket
	Duplicate bool
}

// AgentResult is one result submitted by the guest agent.
type AgentResult struct {
	TicketID string
	Output   string
	Error    string
}

// DispatchResult reports whether a queued command was sent.
type DispatchResult struct {
	Ticket     Ticket
	Dispatched bool
}

// InflightView reports the channel and queue occupancy.
type InflightView struct {
	Inflight    Ticket
	HasInflight bool
	Queued      int
	Buffered    int
	Late        int
}

// DispatcherStats reports submission, completion and timeout counters.
type DispatcherStats struct {
	Submitted  uint64
	Dispatched uint64
	Completed  uint64
	Failed     uint64
	TimedOut   uint64
	Duplicates uint64
	Late       int
	Inflight   int
	Queued     int
}

// GuestAgentDispatcher dispatches commands over one guest agent channel.
type GuestAgentDispatcher struct {
	cfg AgentConfig
}

// NewGuestAgentDispatcher validates the channel bounds and starts empty.
func NewGuestAgentDispatcher(cfg AgentConfig) (*GuestAgentDispatcher, error) {
	return &GuestAgentDispatcher{cfg: cfg}, nil
}

// SetNow injects the clock used for send and timeout accounting.
func (d *GuestAgentDispatcher) SetNow(now time.Time) {
}

// Submit queues one command, or returns the original ticket on duplicate id.
func (d *GuestAgentDispatcher) Submit(spec CommandSpec) (SubmitResult, error) {
	return SubmitResult{}, errNotImplemented
}

// Dispatch sends the oldest queued command when the channel is free.
func (d *GuestAgentDispatcher) Dispatch() (DispatchResult, error) {
	return DispatchResult{}, errNotImplemented
}

// Cancel aborts a command that has not been acknowledged yet.
func (d *GuestAgentDispatcher) Cancel(ticketID string) error {
	return errNotImplemented
}

// Acknowledge records that the guest agent accepted one sent command.
func (d *GuestAgentDispatcher) Acknowledge(ticketID string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// Complete stores the single agent result of one command.
func (d *GuestAgentDispatcher) Complete(result AgentResult) error {
	return errNotImplemented
}

// Result returns the terminal outcome of one command ticket.
func (d *GuestAgentDispatcher) Result(ticketID string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// Reconnect rebuilds the channel and returns the commands to resend.
func (d *GuestAgentDispatcher) Reconnect() ([]Ticket, error) {
	return nil, errNotImplemented
}

// ReapTimeouts terminates sent or acknowledged commands past the timeout.
func (d *GuestAgentDispatcher) ReapTimeouts() ([]Ticket, error) {
	return nil, errNotImplemented
}

// Inflight reports the channel and queue occupancy.
func (d *GuestAgentDispatcher) Inflight() InflightView {
	return InflightView{}
}

// Ticket returns one ticket by identifier.
func (d *GuestAgentDispatcher) Ticket(id string) (Ticket, bool) {
	return Ticket{}, false
}

// DrainResults returns and clears the buffered terminal results.
func (d *GuestAgentDispatcher) DrainResults() []Ticket {
	return nil
}

// Stats reports submission, completion and timeout counters.
func (d *GuestAgentDispatcher) Stats() DispatcherStats {
	return DispatcherStats{}
}

// Snapshot serialises tickets, inflight state and result buffers.
func (d *GuestAgentDispatcher) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the dispatcher state from a snapshot payload.
func (d *GuestAgentDispatcher) Restore(data []byte) error {
	return errNotImplemented
}
