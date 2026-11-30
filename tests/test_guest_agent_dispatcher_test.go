package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-sys-virt-04"
)

var agentBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newAgentDispatcher(t *testing.T, cfg impl.AgentConfig) *impl.GuestAgentDispatcher {
	t.Helper()
	if cfg.MaxQueued == 0 {
		cfg.MaxQueued = 8
	}
	if cfg.MaxResults == 0 {
		cfg.MaxResults = 8
	}
	if cfg.MaxLate == 0 {
		cfg.MaxLate = 8
	}
	if cfg.CommandTimeout == 0 {
		cfg.CommandTimeout = time.Minute
	}
	dispatcher, err := impl.NewGuestAgentDispatcher(cfg)
	if err != nil {
		t.Fatalf("NewGuestAgentDispatcher failed: %v", err)
	}
	dispatcher.SetNow(agentBase)
	return dispatcher
}

func commandSpec(id string) impl.CommandSpec {
	return impl.CommandSpec{CommandID: id, Command: "collect", Payload: `{"scope":"all"}`}
}

func mustSubmitCommand(t *testing.T, dispatcher *impl.GuestAgentDispatcher, id string) impl.Ticket {
	t.Helper()
	result, err := dispatcher.Submit(commandSpec(id))
	if err != nil {
		t.Fatalf("Submit(%s) failed: %v", id, err)
	}
	if result.Duplicate {
		t.Fatalf("Submit(%s) unexpectedly returned duplicate", id)
	}
	return result.Ticket
}

func TestNewDispatcherValidatesConfig(t *testing.T) {
	cases := []impl.AgentConfig{
		{},
		{MaxQueued: 4, MaxResults: 0, MaxLate: 4, CommandTimeout: time.Minute},
		{MaxQueued: 4, MaxResults: 4, MaxLate: 0, CommandTimeout: time.Minute},
		{MaxQueued: 4, MaxResults: 4, MaxLate: 4, CommandTimeout: 0},
	}
	for i, cfg := range cases {
		if _, err := impl.NewGuestAgentDispatcher(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d: error = %v, want ErrInvalidConfig", i, err)
		}
	}
}

func TestSubmitQueuesTicket(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	result, err := dispatcher.Submit(commandSpec("cmd-1"))
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if result.Duplicate {
		t.Fatal("fresh submission marked duplicate")
	}
	ticket := result.Ticket
	if ticket.ID == "" || ticket.CommandID != "cmd-1" || ticket.Command != "collect" {
		t.Fatalf("ticket = %+v", ticket)
	}
	if ticket.State != impl.TicketQueued || ticket.Attempts != 0 {
		t.Fatalf("ticket state = %+v, want queued", ticket)
	}
	view := dispatcher.Inflight()
	if view.HasInflight || view.Queued != 1 {
		t.Fatalf("inflight view = %+v", view)
	}
	stats := dispatcher.Stats()
	if stats.Submitted != 1 || stats.Queued != 1 || stats.Dispatched != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestSubmitDuplicateReturnsOriginal(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	first := mustSubmitCommand(t, dispatcher, "cmd-1")
	result, err := dispatcher.Submit(commandSpec("cmd-1"))
	if err != nil {
		t.Fatalf("duplicate Submit failed: %v", err)
	}
	if !result.Duplicate || result.Ticket.ID != first.ID {
		t.Fatalf("duplicate result = %+v, want ticket %s", result, first.ID)
	}
	stats := dispatcher.Stats()
	if stats.Submitted != 1 || stats.Duplicates != 1 || stats.Queued != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestSubmitRejectsInvalidSpec(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{MaxQueued: 2})
	if _, err := dispatcher.Submit(impl.CommandSpec{CommandID: " ", Command: "collect"}); !errors.Is(err, impl.ErrInvalidCommandID) {
		t.Fatalf("blank id error = %v, want ErrInvalidCommandID", err)
	}
	if _, err := dispatcher.Submit(impl.CommandSpec{CommandID: "cmd-x", Command: ""}); !errors.Is(err, impl.ErrInvalidCommand) {
		t.Fatalf("blank command error = %v, want ErrInvalidCommand", err)
	}
	mustSubmitCommand(t, dispatcher, "cmd-1")
	mustSubmitCommand(t, dispatcher, "cmd-2")
	if _, err := dispatcher.Submit(commandSpec("cmd-3")); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("queue overflow error = %v, want ErrQueueFull", err)
	}
}

func TestDispatchSendsOneAtATime(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	first := mustSubmitCommand(t, dispatcher, "cmd-1")
	mustSubmitCommand(t, dispatcher, "cmd-2")
	dispatcher.SetNow(agentBase.Add(5 * time.Second))

	result, err := dispatcher.Dispatch()
	if err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	if !result.Dispatched || result.Ticket.ID != first.ID || result.Ticket.State != impl.TicketSent {
		t.Fatalf("dispatch result = %+v, want sent %s", result, first.ID)
	}
	if !result.Ticket.SentAt.Equal(agentBase.Add(5*time.Second)) || result.Ticket.Attempts != 1 {
		t.Fatalf("sent ticket = %+v", result.Ticket)
	}
	second, err := dispatcher.Dispatch()
	if !errors.Is(err, impl.ErrChannelBusy) {
		t.Fatalf("second dispatch error = %v, want ErrChannelBusy", err)
	}
	if second.Dispatched || second.Ticket.ID != first.ID {
		t.Fatalf("second dispatch = %+v, want busy on %s", second, first.ID)
	}
	view := dispatcher.Inflight()
	if !view.HasInflight || view.Inflight.ID != first.ID || view.Queued != 1 {
		t.Fatalf("inflight view = %+v", view)
	}
}

func TestAcknowledgeMovesSentToAcked(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	ticket := mustSubmitCommand(t, dispatcher, "cmd-1")
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	acked, err := dispatcher.Acknowledge(ticket.ID)
	if err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	if acked.State != impl.TicketAcked || acked.ID != ticket.ID {
		t.Fatalf("acked ticket = %+v", acked)
	}
	view := dispatcher.Inflight()
	if !view.HasInflight || view.Inflight.ID != ticket.ID {
		t.Fatalf("acked command lost channel occupancy: %+v", view)
	}
}

func TestAcknowledgeRejectsQueuedTicket(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	ticket := mustSubmitCommand(t, dispatcher, "cmd-1")
	if _, err := dispatcher.Acknowledge(ticket.ID); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("queued ack error = %v, want ErrInvalidState", err)
	}
	if _, err := dispatcher.Acknowledge("missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("missing ack error = %v, want ErrTicketNotFound", err)
	}
}

func TestCompleteStoresResult(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	ticket := mustSubmitCommand(t, dispatcher, "cmd-1")
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	if _, err := dispatcher.Acknowledge(ticket.ID); err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	if err := dispatcher.Complete(impl.AgentResult{TicketID: ticket.ID, Output: "done"}); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	final, err := dispatcher.Result(ticket.ID)
	if err != nil {
		t.Fatalf("Result failed: %v", err)
	}
	if final.State != impl.TicketCompleted || final.Result != "done" {
		t.Fatalf("completed ticket = %+v", final)
	}
	if dispatcher.Inflight().HasInflight {
		t.Fatal("completed command still occupies channel")
	}
	stats := dispatcher.Stats()
	if stats.Completed != 1 || stats.Inflight != 0 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestDuplicateResultRejected(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	ticket := mustSubmitCommand(t, dispatcher, "cmd-1")
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	if _, err := dispatcher.Acknowledge(ticket.ID); err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	if err := dispatcher.Complete(impl.AgentResult{TicketID: ticket.ID, Output: "first"}); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if err := dispatcher.Complete(impl.AgentResult{TicketID: ticket.ID, Output: "second"}); !errors.Is(err, impl.ErrResultDuplicate) {
		t.Fatalf("duplicate result error = %v, want ErrResultDuplicate", err)
	}
	final, err := dispatcher.Result(ticket.ID)
	if err != nil {
		t.Fatalf("Result failed: %v", err)
	}
	if final.Result != "first" || final.State != impl.TicketCompleted {
		t.Fatalf("ticket after duplicate = %+v", final)
	}
	if got := dispatcher.Stats().Completed; got != 1 {
		t.Fatalf("completed = %d, want 1", got)
	}
}

func TestCancelQueuedTicket(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	canceled := mustSubmitCommand(t, dispatcher, "cmd-1")
	kept := mustSubmitCommand(t, dispatcher, "cmd-2")
	if err := dispatcher.Cancel(canceled.ID); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	ticket, ok := dispatcher.Ticket(canceled.ID)
	if !ok || ticket.State != impl.TicketFailed {
		t.Fatalf("canceled ticket = %+v ok=%v, want failed", ticket, ok)
	}
	if _, ok := dispatcher.Ticket(kept.ID); !ok {
		t.Fatal("cancel removed an unrelated ticket")
	}
	stats := dispatcher.Stats()
	if stats.Failed != 1 || stats.Queued != 1 {
		t.Fatalf("stats = %+v, want failed 1 queued 1", stats)
	}
	if err := dispatcher.Cancel("missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("missing cancel error = %v, want ErrTicketNotFound", err)
	}
}

func TestReapTimeoutFreesChannel(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	first := mustSubmitCommand(t, dispatcher, "cmd-1")
	second := mustSubmitCommand(t, dispatcher, "cmd-2")
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}

	dispatcher.SetNow(agentBase.Add(time.Minute + time.Second))
	reaped, err := dispatcher.ReapTimeouts()
	if err != nil {
		t.Fatalf("ReapTimeouts failed: %v", err)
	}
	if len(reaped) != 1 || reaped[0].ID != first.ID || reaped[0].State != impl.TicketTimedOut {
		t.Fatalf("reaped = %+v, want timed out %s", reaped, first.ID)
	}
	if dispatcher.Inflight().HasInflight {
		t.Fatal("timed out command still occupies channel")
	}
	if got := dispatcher.Stats().TimedOut; got != 1 {
		t.Fatalf("timed out stats = %d, want 1", got)
	}
	next, err := dispatcher.Dispatch()
	if err != nil {
		t.Fatalf("Dispatch after reap failed: %v", err)
	}
	if !next.Dispatched || next.Ticket.ID != second.ID {
		t.Fatalf("dispatch after reap = %+v, want %s", next, second.ID)
	}
}

func TestResultQueryStates(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	ticket := mustSubmitCommand(t, dispatcher, "cmd-1")
	if _, err := dispatcher.Result(ticket.ID); !errors.Is(err, impl.ErrResultPending) {
		t.Fatalf("queued result error = %v, want ErrResultPending", err)
	}
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	if _, err := dispatcher.Result(ticket.ID); !errors.Is(err, impl.ErrResultPending) {
		t.Fatalf("sent result error = %v, want ErrResultPending", err)
	}
	if _, err := dispatcher.Acknowledge(ticket.ID); err != nil {
		t.Fatalf("Acknowledge failed: %v", err)
	}
	if _, err := dispatcher.Result(ticket.ID); !errors.Is(err, impl.ErrResultPending) {
		t.Fatalf("acked result error = %v, want ErrResultPending", err)
	}

	timeout := newAgentDispatcher(t, impl.AgentConfig{})
	timed := mustSubmitCommand(t, timeout, "cmd-2")
	if _, err := timeout.Dispatch(); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	timeout.SetNow(agentBase.Add(time.Minute + time.Second))
	if _, err := timeout.ReapTimeouts(); err != nil {
		t.Fatalf("ReapTimeouts failed: %v", err)
	}
	final, err := timeout.Result(timed.ID)
	if !errors.Is(err, impl.ErrTicketTerminal) {
		t.Fatalf("timed out result error = %v, want ErrTicketTerminal", err)
	}
	if final.State != impl.TicketTimedOut {
		t.Fatalf("timed out ticket = %+v", final)
	}
	if _, err := timeout.Result("missing"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("missing result error = %v, want ErrTicketNotFound", err)
	}
}

func TestReconnectReturnsUnconfirmedTicket(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	ticket := mustSubmitCommand(t, dispatcher, "cmd-1")
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	resend, err := dispatcher.Reconnect()
	if err != nil {
		t.Fatalf("Reconnect failed: %v", err)
	}
	if len(resend) != 1 || resend[0].ID != ticket.ID || resend[0].State != impl.TicketSent {
		t.Fatalf("resend = %+v, want sent ticket %s", resend, ticket.ID)
	}
	current, ok := dispatcher.Ticket(ticket.ID)
	if !ok || current.State != impl.TicketSent {
		t.Fatalf("ticket after reconnect = %+v ok=%v", current, ok)
	}
	if _, err := dispatcher.Acknowledge(ticket.ID); err != nil {
		t.Fatalf("Acknowledge after reconnect failed: %v", err)
	}
}

func TestConcurrentSubmitSameCommand(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})

	const workers = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	fresh := 0
	duplicates := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := dispatcher.Submit(commandSpec("cmd-shared"))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Errorf("Submit failed: %v", err)
				return
			}
			if result.Duplicate {
				duplicates++
				return
			}
			fresh++
		}()
	}
	wg.Wait()

	if fresh != 1 || duplicates != workers-1 {
		t.Fatalf("fresh=%d duplicates=%d, want 1 and %d", fresh, duplicates, workers-1)
	}
	stats := dispatcher.Stats()
	if stats.Submitted != 1 || stats.Duplicates != uint64(workers-1) || stats.Queued != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestSnapshotRestorePreservesTicketStates(t *testing.T) {
	dispatcher := newAgentDispatcher(t, impl.AgentConfig{})
	done := mustSubmitCommand(t, dispatcher, "cmd-done")
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch(done) failed: %v", err)
	}
	if _, err := dispatcher.Acknowledge(done.ID); err != nil {
		t.Fatalf("Acknowledge(done) failed: %v", err)
	}
	if err := dispatcher.Complete(impl.AgentResult{TicketID: done.ID, Output: "ok"}); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	inflight := mustSubmitCommand(t, dispatcher, "cmd-inflight")
	if _, err := dispatcher.Dispatch(); err != nil {
		t.Fatalf("Dispatch(inflight) failed: %v", err)
	}
	queued := mustSubmitCommand(t, dispatcher, "cmd-queued")

	data, err := dispatcher.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newAgentDispatcher(t, impl.AgentConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	finalDone, ok := restored.Ticket(done.ID)
	if !ok || finalDone.State != impl.TicketCompleted || finalDone.Result != "ok" {
		t.Fatalf("restored done ticket = %+v ok=%v", finalDone, ok)
	}
	currentInflight, ok := restored.Ticket(inflight.ID)
	if !ok || currentInflight.State != impl.TicketSent {
		t.Fatalf("restored inflight ticket = %+v ok=%v", currentInflight, ok)
	}
	if _, ok := restored.Ticket(queued.ID); !ok {
		t.Fatal("restored queued ticket missing")
	}
	view := restored.Inflight()
	if !view.HasInflight || view.Inflight.ID != inflight.ID || view.Queued != 1 || view.Buffered != 1 {
		t.Fatalf("restored inflight view = %+v", view)
	}
	stats := restored.Stats()
	if stats.Completed != 1 || stats.Queued != 1 {
		t.Fatalf("restored stats = %+v", stats)
	}
}
