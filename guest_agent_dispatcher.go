package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const snapshotVersion = 1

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

type dispatcherCounters struct {
	Submitted  uint64 `json:"submitted"`
	Dispatched uint64 `json:"dispatched"`
	Completed  uint64 `json:"completed"`
	Failed     uint64 `json:"failed"`
	TimedOut   uint64 `json:"timed_out"`
	Duplicates uint64 `json:"duplicates"`
}

type lateResult struct {
	TicketID   string    `json:"ticket_id"`
	Output     string    `json:"output,omitempty"`
	Error      string    `json:"error,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
}

type dispatcherSnapshot struct {
	Version  int                `json:"version"`
	Now      time.Time          `json:"now"`
	Tickets  []Ticket           `json:"tickets"`
	Queue    []string           `json:"queue"`
	Inflight string             `json:"inflight,omitempty"`
	Results  []Ticket           `json:"results"`
	Late     []lateResult       `json:"late"`
	Counters dispatcherCounters `json:"counters"`
}

// GuestAgentDispatcher dispatches commands over one guest agent channel.
type GuestAgentDispatcher struct {
	mu sync.Mutex

	cfg AgentConfig
	now time.Time

	tickets   map[string]*Ticket
	byCommand map[string]string
	queue     []string
	inflight  string
	results   []Ticket
	late      []lateResult
	counters  dispatcherCounters
}

// NewGuestAgentDispatcher validates the channel bounds and starts empty.
func NewGuestAgentDispatcher(cfg AgentConfig) (*GuestAgentDispatcher, error) {
	if cfg.MaxQueued <= 0 || cfg.MaxResults <= 0 || cfg.MaxLate <= 0 || cfg.CommandTimeout <= 0 {
		return nil, ErrInvalidConfig
	}
	return &GuestAgentDispatcher{
		cfg:       cfg,
		now:       time.Now(),
		tickets:   make(map[string]*Ticket),
		byCommand: make(map[string]string),
	}, nil
}

// SetNow injects the clock used for send and timeout accounting.
func (d *GuestAgentDispatcher) SetNow(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = now
}

// Submit queues one command, or returns the original ticket on duplicate id.
func (d *GuestAgentDispatcher) Submit(spec CommandSpec) (SubmitResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if strings.TrimSpace(spec.CommandID) == "" {
		return SubmitResult{}, ErrInvalidCommandID
	}
	if strings.TrimSpace(spec.Command) == "" {
		return SubmitResult{}, ErrInvalidCommand
	}

	if id, ok := d.byCommand[spec.CommandID]; ok {
		d.counters.Duplicates++
		if ticket, exists := d.tickets[id]; exists {
			return SubmitResult{Ticket: *ticket, Duplicate: true}, nil
		}
	}
	if len(d.queue) >= d.cfg.MaxQueued {
		return SubmitResult{}, ErrQueueFull
	}

	ticket := &Ticket{
		ID:        spec.CommandID,
		CommandID: spec.CommandID,
		Command:   spec.Command,
		State:     TicketQueued,
	}
	d.tickets[ticket.ID] = ticket
	d.byCommand[ticket.CommandID] = ticket.ID
	d.queue = append(d.queue, ticket.ID)
	d.counters.Submitted++
	return SubmitResult{Ticket: *ticket}, nil
}

// Dispatch sends the oldest queued command when the channel is free.
func (d *GuestAgentDispatcher) Dispatch() (DispatchResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if ticket := d.inflightLocked(); ticket != nil {
		return DispatchResult{Ticket: *ticket}, ErrChannelBusy
	}

	for len(d.queue) > 0 {
		id := d.queue[0]
		d.queue = d.queue[1:]
		ticket, ok := d.tickets[id]
		if !ok || ticket.State != TicketQueued {
			continue
		}
		ticket.State = TicketSent
		ticket.SentAt = d.now
		ticket.Attempts++
		d.inflight = id
		d.counters.Dispatched++
		return DispatchResult{Ticket: *ticket, Dispatched: true}, nil
	}
	d.queue = nil
	return DispatchResult{}, ErrQueueEmpty
}

// Cancel aborts a command that has not been acknowledged yet.
func (d *GuestAgentDispatcher) Cancel(ticketID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	ticket, ok := d.tickets[ticketID]
	if !ok {
		return ErrTicketNotFound
	}

	switch ticket.State {
	case TicketQueued:
		d.removeQueuedLocked(ticketID)
	case TicketSent:
		if d.inflight == ticketID {
			d.inflight = ""
		}
	default:
		return ErrInvalidState
	}

	ticket.State = TicketFailed
	ticket.Reason = "canceled"
	d.counters.Failed++
	return nil
}

// Acknowledge records that the guest agent accepted one sent command.
func (d *GuestAgentDispatcher) Acknowledge(ticketID string) (Ticket, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	ticket, ok := d.tickets[ticketID]
	if !ok {
		return Ticket{}, ErrTicketNotFound
	}
	if ticket.State != TicketSent {
		return *ticket, ErrInvalidState
	}
	ticket.State = TicketAcked
	return *ticket, nil
}

// Complete stores the single agent result of one command.
func (d *GuestAgentDispatcher) Complete(result AgentResult) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	ticket, ok := d.tickets[result.TicketID]
	if !ok {
		return ErrTicketNotFound
	}

	switch ticket.State {
	case TicketCompleted:
		return ErrResultDuplicate
	case TicketFailed, TicketTimedOut:
		if len(d.late) >= d.cfg.MaxLate {
			return ErrLateLimit
		}
		d.late = append(d.late, lateResult{
			TicketID:   result.TicketID,
			Output:     result.Output,
			Error:      result.Error,
			ReceivedAt: d.now,
		})
		return nil
	case TicketAcked:
		if len(d.results) >= d.cfg.MaxResults {
			return ErrResultBufferFull
		}
	default:
		return ErrInvalidState
	}

	ticket.Result = result.Output
	if result.Error != "" {
		ticket.State = TicketFailed
		ticket.Reason = result.Error
		d.counters.Failed++
	} else {
		ticket.State = TicketCompleted
		d.counters.Completed++
	}
	if d.inflight == ticket.ID {
		d.inflight = ""
	}
	d.results = append(d.results, *ticket)
	return nil
}

// Result returns the terminal outcome of one command ticket.
func (d *GuestAgentDispatcher) Result(ticketID string) (Ticket, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	ticket, ok := d.tickets[ticketID]
	if !ok {
		return Ticket{}, ErrTicketNotFound
	}

	switch ticket.State {
	case TicketQueued, TicketSent, TicketAcked:
		return *ticket, ErrResultPending
	case TicketCompleted:
		return *ticket, nil
	case TicketFailed, TicketTimedOut:
		return *ticket, ErrTicketTerminal
	default:
		return *ticket, ErrInvalidState
	}
}

// Reconnect rebuilds the channel and returns the commands to resend.
func (d *GuestAgentDispatcher) Reconnect() ([]Ticket, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var resend []*Ticket
	for _, ticket := range d.tickets {
		if ticket.State == TicketSent {
			resend = append(resend, ticket)
		}
	}
	sort.Slice(resend, func(i, j int) bool {
		if resend[i].SentAt.Equal(resend[j].SentAt) {
			return resend[i].ID < resend[j].ID
		}
		return resend[i].SentAt.Before(resend[j].SentAt)
	})

	out := make([]Ticket, 0, len(resend))
	for _, ticket := range resend {
		out = append(out, *ticket)
	}
	if len(out) == 0 {
		return nil, nil
	}
	if len(resend) > 0 {
		d.inflight = resend[0].ID
	}
	return out, nil
}

// ReapTimeouts terminates sent or acknowledged commands past the timeout.
func (d *GuestAgentDispatcher) ReapTimeouts() ([]Ticket, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	cutoff := d.now
	var expired []*Ticket
	for _, ticket := range d.tickets {
		if ticket.State != TicketSent && ticket.State != TicketAcked {
			continue
		}
		if !cutoff.Before(ticket.SentAt.Add(d.cfg.CommandTimeout)) {
			expired = append(expired, ticket)
		}
	}
	sort.Slice(expired, func(i, j int) bool {
		if expired[i].SentAt.Equal(expired[j].SentAt) {
			return expired[i].ID < expired[j].ID
		}
		return expired[i].SentAt.Before(expired[j].SentAt)
	})

	out := make([]Ticket, 0, len(expired))
	for _, ticket := range expired {
		ticket.State = TicketTimedOut
		ticket.Reason = "timeout"
		if d.inflight == ticket.ID {
			d.inflight = ""
		}
		d.counters.TimedOut++
		out = append(out, *ticket)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// Inflight reports the channel and queue occupancy.
func (d *GuestAgentDispatcher) Inflight() InflightView {
	d.mu.Lock()
	defer d.mu.Unlock()

	view := InflightView{
		Queued:   d.queuedCountLocked(),
		Buffered: len(d.results),
		Late:     len(d.late),
	}
	if ticket := d.inflightLocked(); ticket != nil {
		view.Inflight = *ticket
		view.HasInflight = true
	}
	return view
}

// Ticket returns one ticket by identifier.
func (d *GuestAgentDispatcher) Ticket(id string) (Ticket, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	ticket, ok := d.tickets[id]
	if !ok {
		return Ticket{}, false
	}
	return *ticket, true
}

// DrainResults returns and clears the buffered terminal results.
func (d *GuestAgentDispatcher) DrainResults() []Ticket {
	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.results) == 0 {
		return nil
	}
	out := append([]Ticket(nil), d.results...)
	d.results = nil
	return out
}

// Stats reports submission, completion and timeout counters.
func (d *GuestAgentDispatcher) Stats() DispatcherStats {
	d.mu.Lock()
	defer d.mu.Unlock()

	stats := DispatcherStats{
		Submitted:  d.counters.Submitted,
		Dispatched: d.counters.Dispatched,
		Completed:  d.counters.Completed,
		Failed:     d.counters.Failed,
		TimedOut:   d.counters.TimedOut,
		Duplicates: d.counters.Duplicates,
		Late:       len(d.late),
		Queued:     d.queuedCountLocked(),
	}
	if d.inflightLocked() != nil {
		stats.Inflight = 1
	}
	return stats
}

// Snapshot serialises tickets, inflight state and result buffers.
func (d *GuestAgentDispatcher) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	tickets := make([]Ticket, 0, len(d.tickets))
	for _, ticket := range d.tickets {
		tickets = append(tickets, *ticket)
	}
	sort.Slice(tickets, func(i, j int) bool {
		return tickets[i].ID < tickets[j].ID
	})

	payload := dispatcherSnapshot{
		Version:  snapshotVersion,
		Now:      d.now,
		Tickets:  tickets,
		Queue:    append([]string(nil), d.queue...),
		Inflight: d.inflight,
		Results:  append([]Ticket(nil), d.results...),
		Late:     append([]lateResult(nil), d.late...),
		Counters: d.counters,
	}
	return json.Marshal(payload)
}

// Restore replaces the dispatcher state from a snapshot payload.
func (d *GuestAgentDispatcher) Restore(data []byte) error {
	var payload dispatcherSnapshot
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	restored, err := d.buildRestoredState(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = restored.now
	d.tickets = restored.tickets
	d.byCommand = restored.byCommand
	d.queue = restored.queue
	d.inflight = restored.inflight
	d.results = restored.results
	d.late = restored.late
	d.counters = restored.counters
	return nil
}

func (d *GuestAgentDispatcher) inflightLocked() *Ticket {
	if d.inflight == "" {
		return nil
	}
	ticket, ok := d.tickets[d.inflight]
	if !ok || (ticket.State != TicketSent && ticket.State != TicketAcked) {
		d.inflight = ""
		return nil
	}
	return ticket
}

func (d *GuestAgentDispatcher) queuedCountLocked() int {
	count := 0
	for _, id := range d.queue {
		if ticket, ok := d.tickets[id]; ok && ticket.State == TicketQueued {
			count++
		}
	}
	return count
}

func (d *GuestAgentDispatcher) removeQueuedLocked(ticketID string) {
	for i, id := range d.queue {
		if id == ticketID {
			copy(d.queue[i:], d.queue[i+1:])
			d.queue[len(d.queue)-1] = ""
			d.queue = d.queue[:len(d.queue)-1]
			return
		}
	}
}

func (d *GuestAgentDispatcher) buildRestoredState(payload dispatcherSnapshot) (*GuestAgentDispatcher, error) {
	if payload.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	if len(payload.Queue) > d.cfg.MaxQueued ||
		len(payload.Results) > d.cfg.MaxResults ||
		len(payload.Late) > d.cfg.MaxLate {
		return nil, ErrBadSnapshot
	}

	restored := &GuestAgentDispatcher{
		cfg:       d.cfg,
		now:       payload.Now,
		tickets:   make(map[string]*Ticket, len(payload.Tickets)),
		byCommand: make(map[string]string, len(payload.Tickets)),
		queue:     append([]string(nil), payload.Queue...),
		results:   append([]Ticket(nil), payload.Results...),
		late:      append([]lateResult(nil), payload.Late...),
		counters:  payload.Counters,
	}

	for i := range payload.Tickets {
		ticket := payload.Tickets[i]
		if ticket.ID == "" || ticket.CommandID == "" || !validTicketState(ticket.State) {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.tickets[ticket.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.byCommand[ticket.CommandID]; exists {
			return nil, ErrBadSnapshot
		}
		copied := ticket
		restored.tickets[ticket.ID] = &copied
		restored.byCommand[ticket.CommandID] = ticket.ID
	}

	seenQueue := make(map[string]struct{}, len(restored.queue))
	for _, id := range restored.queue {
		ticket, ok := restored.tickets[id]
		if !ok || ticket.State != TicketQueued {
			return nil, ErrBadSnapshot
		}
		if _, exists := seenQueue[id]; exists {
			return nil, ErrBadSnapshot
		}
		seenQueue[id] = struct{}{}
	}
	for id, ticket := range restored.tickets {
		if ticket.State == TicketQueued {
			if _, ok := seenQueue[id]; !ok {
				return nil, ErrBadSnapshot
			}
		}
	}

	activeID := ""
	for id, ticket := range restored.tickets {
		if ticket.State != TicketSent && ticket.State != TicketAcked {
			continue
		}
		if activeID != "" {
			return nil, ErrBadSnapshot
		}
		activeID = id
	}
	if payload.Inflight != "" {
		ticket, ok := restored.tickets[payload.Inflight]
		if !ok || (ticket.State != TicketSent && ticket.State != TicketAcked) {
			return nil, ErrBadSnapshot
		}
		if activeID != "" && activeID != payload.Inflight {
			return nil, ErrBadSnapshot
		}
		activeID = payload.Inflight
	}
	restored.inflight = activeID

	seenResults := make(map[string]struct{}, len(restored.results))
	for _, result := range restored.results {
		if result.State != TicketCompleted && result.State != TicketFailed {
			return nil, ErrBadSnapshot
		}
		ticket, ok := restored.tickets[result.ID]
		if !ok || ticket.State != result.State {
			return nil, ErrBadSnapshot
		}
		if _, exists := seenResults[result.ID]; exists {
			return nil, ErrBadSnapshot
		}
		seenResults[result.ID] = struct{}{}
	}
	for _, late := range restored.late {
		ticket, ok := restored.tickets[late.TicketID]
		if !ok || (ticket.State != TicketFailed && ticket.State != TicketTimedOut) {
			return nil, ErrBadSnapshot
		}
	}
	return restored, nil
}

func validTicketState(state string) bool {
	switch state {
	case TicketQueued, TicketSent, TicketAcked, TicketCompleted, TicketFailed, TicketTimedOut:
		return true
	default:
		return false
	}
}
