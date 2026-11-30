package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-net2-01"
)

var sipBase = time.Date(2026, 11, 24, 8, 30, 0, 0, time.UTC)

const sipListener = "10.20.0.7:5060"

func newSipGuard(limits impl.Limits) *impl.SipTransactionGuard {
	g := impl.NewSipTransactionGuard(limits)
	g.SetNow(sipBase)
	return g
}

func sipKey(branch, method string) impl.TransactionKey {
	return impl.TransactionKey{
		Branch:  branch,
		Method:  method,
		CallID:  "call-" + branch,
		FromTag: "from-" + branch,
	}
}

func mustBeginSip(t *testing.T, g *impl.SipTransactionGuard, key impl.TransactionKey, server bool) impl.BeginOutcome {
	t.Helper()
	out, err := g.Begin(sipListener, impl.RequestSpec{Key: key, Server: server})
	if err != nil {
		t.Fatalf("Begin(%s) failed: %v", key.Branch, err)
	}
	return out
}

func TestBeginValidatesListenerAndKey(t *testing.T) {
	g := newSipGuard(impl.Limits{})

	if _, err := g.Begin("  ", impl.RequestSpec{Key: sipKey("z9hG4bK-a1", "INVITE")}); !errors.Is(err, impl.ErrInvalidListener) {
		t.Fatalf("blank listener error = %v, want ErrInvalidListener", err)
	}
	if _, err := g.Begin(sipListener, impl.RequestSpec{Key: impl.TransactionKey{Method: "INVITE", CallID: "c1", FromTag: "f1"}}); !errors.Is(err, impl.ErrInvalidTransactionKey) {
		t.Fatalf("blank branch error = %v, want ErrInvalidTransactionKey", err)
	}
	if _, err := g.Begin(sipListener, impl.RequestSpec{Key: impl.TransactionKey{Branch: "z9hG4bK-a2", Method: " ", CallID: "c1", FromTag: "f1"}}); !errors.Is(err, impl.ErrInvalidTransactionKey) {
		t.Fatalf("blank method error = %v, want ErrInvalidTransactionKey", err)
	}
}

func TestBeginServerAndClientStates(t *testing.T) {
	g := newSipGuard(impl.Limits{})

	server := mustBeginSip(t, g, sipKey("z9hG4bK-s1", "INVITE"), true)
	if server.TransactionID == "" || server.State != impl.TxTrying || server.Reused {
		t.Fatalf("server begin outcome = %+v, want fresh trying transaction", server)
	}
	client := mustBeginSip(t, g, sipKey("z9hG4bK-s2", "OPTIONS"), false)
	if client.TransactionID == "" || client.State != impl.TxCreated || client.TransactionID == server.TransactionID {
		t.Fatalf("client begin outcome = %+v, want fresh created transaction", client)
	}

	info, ok := g.Lookup(sipListener, sipKey("z9hG4bK-s1", "INVITE"))
	if !ok {
		t.Fatal("server transaction missing after Begin")
	}
	if info.State != impl.TxTrying || info.Stage != impl.StageRetransmit || !info.CreatedAt.Equal(sipBase) || !info.Server {
		t.Fatalf("server transaction info = %+v", info)
	}
}

func TestCapacityRejectsNewKeepsActive(t *testing.T) {
	g := newSipGuard(impl.Limits{MaxTransactions: 2})

	first := mustBeginSip(t, g, sipKey("z9hG4bK-c1", "INVITE"), true)
	mustBeginSip(t, g, sipKey("z9hG4bK-c2", "INVITE"), true)

	if _, err := g.Begin(sipListener, impl.RequestSpec{Key: sipKey("z9hG4bK-c3", "INVITE"), Server: true}); !errors.Is(err, impl.ErrTransactionCapacity) {
		t.Fatalf("third begin error = %v, want ErrTransactionCapacity", err)
	}
	if _, ok := g.Lookup(sipListener, sipKey("z9hG4bK-c1", "INVITE")); !ok {
		t.Fatal("first in-flight transaction disappeared after capacity rejection")
	}
	if list := g.List(sipListener); len(list) != 2 {
		t.Fatalf("transaction list length = %d, want 2", len(list))
	}
	if first.State != impl.TxTrying {
		t.Fatalf("first transaction state = %q, want trying", first.State)
	}
}

func TestRespondEmptyBranchRejected(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-r1", "INVITE"), true)

	_, err := g.Respond(sipListener, impl.ResponseSpec{
		Key:   impl.TransactionKey{Branch: "", Method: "INVITE", CallID: "call-z9hG4bK-r1", FromTag: "from-z9hG4bK-r1"},
		Code:  180,
		Final: false,
	})
	if !errors.Is(err, impl.ErrBranchMismatch) {
		t.Fatalf("empty branch response error = %v, want ErrBranchMismatch", err)
	}
}

func TestRespondUnknownTransactionNotFound(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-u1", "INVITE"), true)

	_, err := g.Respond(sipListener, impl.ResponseSpec{
		Key:   sipKey("z9hG4bK-u2", "INVITE"),
		Code:  180,
		Final: false,
	})
	if !errors.Is(err, impl.ErrTransactionNotFound) {
		t.Fatalf("unknown transaction response error = %v, want ErrTransactionNotFound", err)
	}
}

func TestProvisionalResponsesCapAndState(t *testing.T) {
	g := newSipGuard(impl.Limits{MaxPendingResponses: 2})
	mustBeginSip(t, g, sipKey("z9hG4bK-p1", "INVITE"), true)

	first, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-p1", "INVITE"), Code: 100, Final: false})
	if err != nil {
		t.Fatalf("first provisional response failed: %v", err)
	}
	if first.Pending != 1 || first.Final || first.State != impl.TxTrying {
		t.Fatalf("first provisional outcome = %+v", first)
	}
	second, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-p1", "INVITE"), Code: 183, Final: false})
	if err != nil {
		t.Fatalf("second provisional response failed: %v", err)
	}
	if second.Pending != 2 {
		t.Fatalf("second provisional pending = %d, want 2", second.Pending)
	}
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-p1", "INVITE"), Code: 180, Final: false}); !errors.Is(err, impl.ErrPendingResponseCapacity) {
		t.Fatalf("third provisional error = %v, want ErrPendingResponseCapacity", err)
	}
	pending, err := g.PendingResponses(sipListener, sipKey("z9hG4bK-p1", "INVITE"))
	if err != nil {
		t.Fatalf("PendingResponses failed: %v", err)
	}
	if pending != 2 {
		t.Fatalf("pending responses = %d, want 2", pending)
	}
}

func TestFinalResponseWaitsForAck(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-f1", "INVITE"), true)
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-f1", "INVITE"), Code: 180, Final: false}); err != nil {
		t.Fatalf("provisional response failed: %v", err)
	}

	out, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-f1", "INVITE"), Code: 486, Body: "busy here", Final: true})
	if err != nil {
		t.Fatalf("final response failed: %v", err)
	}
	if !out.Final || out.State != impl.TxConfirmed || out.Stage != impl.StageWaitAck || out.Pending != 0 || out.Cleared != 1 {
		t.Fatalf("final response outcome = %+v", out)
	}
	pending, err := g.PendingResponses(sipListener, sipKey("z9hG4bK-f1", "INVITE"))
	if err != nil {
		t.Fatalf("PendingResponses failed: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending after final = %d, want 0", pending)
	}
}

func TestAckCompletesConfirmedTransaction(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-a1", "INVITE"), true)
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-a1", "INVITE"), Code: 486, Body: "busy", Final: true}); err != nil {
		t.Fatalf("final response failed: %v", err)
	}

	if err := g.Ack(sipListener, sipKey("z9hG4bK-a1", "INVITE"), "to-a1"); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	info, ok := g.Lookup(sipListener, sipKey("z9hG4bK-a1", "INVITE"))
	if !ok {
		t.Fatal("transaction missing after ack")
	}
	if info.State != impl.TxCompleted || info.Stage != impl.StageFinished {
		t.Fatalf("transaction after ack = %+v, want completed/finished", info)
	}
	if err := g.Ack(sipListener, sipKey("z9hG4bK-a1", "INVITE"), "to-a1"); !errors.Is(err, impl.ErrAckUnexpected) {
		t.Fatalf("second Ack error = %v, want ErrAckUnexpected", err)
	}
}

func TestAckUnexpectedForSuccessFinal(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-a2", "INVITE"), true)
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-a2", "INVITE"), Code: 200, Body: "ok", Final: true}); err != nil {
		t.Fatalf("success final failed: %v", err)
	}

	if err := g.Ack(sipListener, sipKey("z9hG4bK-a2", "INVITE"), "to-a2"); !errors.Is(err, impl.ErrAckUnexpected) {
		t.Fatalf("ack after 2xx error = %v, want ErrAckUnexpected", err)
	}
}

func TestCancelBeforeFinalTerminates(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-x1", "INVITE"), true)

	out, err := g.Cancel(sipListener, sipKey("z9hG4bK-x1", "INVITE"), "caller hung up")
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if out.TransactionID == "" || out.State != impl.TxTerminated || out.Reason != "caller hung up" {
		t.Fatalf("cancel outcome = %+v", out)
	}
	info, ok := g.Lookup(sipListener, sipKey("z9hG4bK-x1", "INVITE"))
	if !ok || info.State != impl.TxTerminated {
		t.Fatalf("transaction after cancel = %+v ok=%v", info, ok)
	}
}

func TestCancelAfterFinalTooLate(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-x2", "INVITE"), true)
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-x2", "INVITE"), Code: 486, Final: true}); err != nil {
		t.Fatalf("final response failed: %v", err)
	}

	if _, err := g.Cancel(sipListener, sipKey("z9hG4bK-x2", "INVITE"), "too late"); !errors.Is(err, impl.ErrCancelTooLate) {
		t.Fatalf("cancel after final error = %v, want ErrCancelTooLate", err)
	}
}

func TestReapRemovesFinishedRecords(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-rp1", "INVITE"), true)
	mustBeginSip(t, g, sipKey("z9hG4bK-rp2", "INVITE"), true)
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-rp1", "INVITE"), Code: 200, Final: true}); err != nil {
		t.Fatalf("success final failed: %v", err)
	}

	if reaped := g.Reap(sipListener); reaped != 1 {
		t.Fatalf("Reap count = %d, want 1", reaped)
	}
	if _, ok := g.Lookup(sipListener, sipKey("z9hG4bK-rp1", "INVITE")); ok {
		t.Fatal("completed transaction still visible after reap")
	}
	if _, ok := g.Lookup(sipListener, sipKey("z9hG4bK-rp2", "INVITE")); !ok {
		t.Fatal("active transaction removed by reap")
	}
	if reaped := g.Reap(sipListener); reaped != 0 {
		t.Fatalf("second Reap count = %d, want 0", reaped)
	}
}

func TestListOrdersByCreationAndLookup(t *testing.T) {
	g := newSipGuard(impl.Limits{})

	one := mustBeginSip(t, g, sipKey("z9hG4bK-l1", "INVITE"), true)
	two := mustBeginSip(t, g, sipKey("z9hG4bK-l2", "INVITE"), true)
	three := mustBeginSip(t, g, sipKey("z9hG4bK-l3", "OPTIONS"), false)

	list := g.List(sipListener)
	if len(list) != 3 {
		t.Fatalf("List length = %d, want 3", len(list))
	}
	want := []string{one.TransactionID, two.TransactionID, three.TransactionID}
	for i, id := range want {
		if list[i].ID != id {
			t.Fatalf("List[%d] = %s, want %s", i, list[i].ID, id)
		}
	}
	if _, ok := g.Lookup(sipListener, sipKey("z9hG4bK-missing", "INVITE")); ok {
		t.Fatal("unknown transaction reported present")
	}
}

func TestSnapshotRestoreKeepsStateAndPending(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-sn1", "INVITE"), true)
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-sn1", "INVITE"), Code: 180, Final: false}); err != nil {
		t.Fatalf("provisional response failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSipTransactionGuard(impl.Limits{MaxTransactions: 5, MaxPendingResponses: 4})
	restored.SetNow(sipBase.Add(time.Minute))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	info, ok := restored.Lookup(sipListener, sipKey("z9hG4bK-sn1", "INVITE"))
	if !ok {
		t.Fatal("restored transaction missing")
	}
	if info.State != impl.TxTrying || info.Stage != impl.StageRetransmit || info.Pending != 1 {
		t.Fatalf("restored transaction = %+v, want trying/retransmit/pending 1", info)
	}
	if _, err := restored.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-sn1", "INVITE"), Code: 486, Final: true}); err != nil {
		t.Fatalf("final response after restore failed: %v", err)
	}
}

func TestStatsCountsStatesAndListeners(t *testing.T) {
	g := newSipGuard(impl.Limits{})
	mustBeginSip(t, g, sipKey("z9hG4bK-st1", "INVITE"), true)
	mustBeginSip(t, g, sipKey("z9hG4bK-st2", "INVITE"), true)
	mustBeginSip(t, g, sipKey("z9hG4bK-st3", "OPTIONS"), false)
	if _, err := g.Respond(sipListener, impl.ResponseSpec{Key: sipKey("z9hG4bK-st1", "INVITE"), Code: 180, Final: false}); err != nil {
		t.Fatalf("provisional response failed: %v", err)
	}
	if _, err := g.Cancel(sipListener, sipKey("z9hG4bK-st2", "INVITE"), "dropped"); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}

	stats := g.Stats()
	if stats.Transactions != 3 || stats.Trying != 1 || stats.Created != 1 || stats.Terminated != 1 {
		t.Fatalf("stats states = %+v, want 3 total with trying/created/terminated 1 each", stats)
	}
	if stats.Pending != 1 || stats.Listeners != 1 || stats.Completed != 0 || stats.Confirmed != 0 {
		t.Fatalf("stats counters = %+v", stats)
	}
}
