package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-app-server-02"
)

var coordinatorBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func coordinatorConfig() impl.CoordinatorConfig {
	return impl.CoordinatorConfig{
		MaxParticipants: 4,
		MaxVoteRecords:  3,
		MaxPending:      8,
		MaxJournal:      64,
		PrepareTimeout:  time.Minute,
	}
}

func newCoordinator(cfg impl.CoordinatorConfig) *impl.TwoPhaseCommitCoordinator {
	c := impl.NewTwoPhaseCommitCoordinator(cfg)
	c.SetNow(coordinatorBase)
	return c
}

func mustBegin(t *testing.T, c *impl.TwoPhaseCommitCoordinator, txID string) {
	t.Helper()
	if err := c.Begin(txID); err != nil {
		t.Fatalf("Begin(%q) failed: %v", txID, err)
	}
}

func mustEnlist(t *testing.T, c *impl.TwoPhaseCommitCoordinator, txID, participant string) {
	t.Helper()
	if err := c.Enlist(txID, participant); err != nil {
		t.Fatalf("Enlist(%q,%q) failed: %v", txID, participant, err)
	}
}

func mustPrepare(t *testing.T, c *impl.TwoPhaseCommitCoordinator, txID string) []string {
	t.Helper()
	list, err := c.Prepare(txID)
	if err != nil {
		t.Fatalf("Prepare(%q) failed: %v", txID, err)
	}
	return list
}

func mustVote(t *testing.T, c *impl.TwoPhaseCommitCoordinator, txID, participant string, approve bool, at time.Time) {
	t.Helper()
	if err := c.Vote(txID, participant, approve, at); err != nil {
		t.Fatalf("Vote(%q,%q,%v) failed: %v", txID, participant, approve, err)
	}
}

func mustStatus(t *testing.T, c *impl.TwoPhaseCommitCoordinator, txID string) impl.TransactionStatus {
	t.Helper()
	st, ok := c.Status(txID)
	if !ok {
		t.Fatalf("Status(%q) missing", txID)
	}
	return st
}

func TestBeginCreatesInitializingTransaction(t *testing.T) {
	c := newCoordinator(coordinatorConfig())

	if err := c.Begin("tx-1"); err != nil {
		t.Fatalf("Begin failed: %v", err)
	}
	st := mustStatus(t, c, "tx-1")
	if st.ID != "tx-1" || st.State != impl.StateInitializing {
		t.Fatalf("status = %+v, want tx-1 initializing", st)
	}
	if len(st.Participants) != 0 {
		t.Fatalf("participants = %v, want none", st.Participants)
	}
	if st.Decision != impl.DecisionPending {
		t.Fatalf("decision = %q, want pending", st.Decision)
	}
	stats := c.Stats()
	if stats.Transactions != 1 || stats.Pending != 1 || stats.Decisions != 0 {
		t.Fatalf("stats = %+v, want 1 transaction, 1 pending, 0 decisions", stats)
	}
}

func TestBeginRejectsDuplicateBlankAndLimits(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	if err := c.Begin("   "); !errors.Is(err, impl.ErrInvalidTxID) {
		t.Fatalf("blank Begin error = %v, want ErrInvalidTxID", err)
	}
	mustBegin(t, c, "tx-1")
	if err := c.Begin("tx-1"); !errors.Is(err, impl.ErrTxExists) {
		t.Fatalf("duplicate Begin error = %v, want ErrTxExists", err)
	}

	pendingCfg := coordinatorConfig()
	pendingCfg.MaxPending = 2
	pending := newCoordinator(pendingCfg)
	mustBegin(t, pending, "t1")
	mustBegin(t, pending, "t2")
	if err := pending.Begin("t3"); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("third Begin error = %v, want ErrPendingLimit", err)
	}

	journalCfg := coordinatorConfig()
	journalCfg.MaxJournal = 2
	journal := newCoordinator(journalCfg)
	mustBegin(t, journal, "j1")
	mustBegin(t, journal, "j2")
	if err := journal.Begin("j3"); !errors.Is(err, impl.ErrJournalLimit) {
		t.Fatalf("journal-capped Begin error = %v, want ErrJournalLimit", err)
	}
}

func TestEnlistValidatesAndOrdersParticipants(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	if err := c.Enlist("missing", "svc-a"); !errors.Is(err, impl.ErrTxNotFound) {
		t.Fatalf("Enlist on missing tx error = %v, want ErrTxNotFound", err)
	}
	mustBegin(t, c, "tx-1")
	if err := c.Enlist("tx-1", "  "); !errors.Is(err, impl.ErrInvalidParticipant) {
		t.Fatalf("blank participant error = %v, want ErrInvalidParticipant", err)
	}
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	if err := c.Enlist("tx-1", "svc-a"); !errors.Is(err, impl.ErrParticipantExists) {
		t.Fatalf("duplicate participant error = %v, want ErrParticipantExists", err)
	}
	st := mustStatus(t, c, "tx-1")
	if len(st.Participants) != 2 || st.Participants[0] != "svc-a" || st.Participants[1] != "svc-b" {
		t.Fatalf("participants = %v, want [svc-a svc-b]", st.Participants)
	}

	limitCfg := coordinatorConfig()
	limitCfg.MaxParticipants = 2
	limit := newCoordinator(limitCfg)
	mustBegin(t, limit, "tx-2")
	mustEnlist(t, limit, "tx-2", "svc-a")
	mustEnlist(t, limit, "tx-2", "svc-b")
	if err := limit.Enlist("tx-2", "svc-c"); !errors.Is(err, impl.ErrParticipantLimit) {
		t.Fatalf("third participant error = %v, want ErrParticipantLimit", err)
	}
}

func TestEnlistRequiresInitializingState(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustPrepare(t, c, "tx-1")

	if err := c.Enlist("tx-1", "svc-b"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("Enlist while preparing error = %v, want ErrInvalidState", err)
	}
}

func TestPrepareRequiresParticipants(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")

	if _, err := c.Prepare("tx-1"); !errors.Is(err, impl.ErrNoParticipants) {
		t.Fatalf("Prepare without participants error = %v, want ErrNoParticipants", err)
	}
	st := mustStatus(t, c, "tx-1")
	if st.State != impl.StateInitializing {
		t.Fatalf("state = %q, want initializing", st.State)
	}
}

func TestPrepareIsIdempotent(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")

	first := mustPrepare(t, c, "tx-1")
	if len(first) != 2 || first[0] != "svc-a" || first[1] != "svc-b" {
		t.Fatalf("prepare list = %v, want [svc-a svc-b]", first)
	}
	st := mustStatus(t, c, "tx-1")
	if st.State != impl.StatePreparing || st.Dispatched != 2 {
		t.Fatalf("status = %+v, want preparing with 2 dispatches", st)
	}

	second := mustPrepare(t, c, "tx-1")
	if len(second) != 2 || second[0] != "svc-a" || second[1] != "svc-b" {
		t.Fatalf("second prepare list = %v, want [svc-a svc-b]", second)
	}
	again := mustStatus(t, c, "tx-1")
	if again.Dispatched != 2 {
		t.Fatalf("dispatch count after repeat = %d, want 2", again.Dispatched)
	}
}

func TestVoteKeepsLatestVote(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustPrepare(t, c, "tx-1")

	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)
	mustVote(t, c, "tx-1", "svc-a", false, coordinatorBase.Add(time.Second))

	st := mustStatus(t, c, "tx-1")
	vote, ok := st.Votes["svc-a"]
	if !ok || vote.Approve {
		t.Fatalf("effective vote = %+v,%v want a rejection", vote, ok)
	}
	if st.VoteRecords["svc-a"] != 2 {
		t.Fatalf("vote records = %d, want 2", st.VoteRecords["svc-a"])
	}
	if st.State != impl.StatePrepared {
		t.Fatalf("state after all votes = %q, want prepared", st.State)
	}
}

func TestVoteCapsRecordsAndRejectsUnknown(t *testing.T) {
	cfg := coordinatorConfig()
	cfg.MaxVoteRecords = 2
	c := newCoordinator(cfg)
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	mustPrepare(t, c, "tx-1")

	if err := c.Vote("tx-1", "svc-ghost", true, coordinatorBase); !errors.Is(err, impl.ErrUnknownParticipant) {
		t.Fatalf("unknown voter error = %v, want ErrUnknownParticipant", err)
	}
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)
	mustVote(t, c, "tx-1", "svc-a", false, coordinatorBase.Add(time.Second))
	if err := c.Vote("tx-1", "svc-a", true, coordinatorBase.Add(2*time.Second)); !errors.Is(err, impl.ErrVoteRecordLimit) {
		t.Fatalf("third vote error = %v, want ErrVoteRecordLimit", err)
	}
	st := mustStatus(t, c, "tx-1")
	if st.VoteRecords["svc-a"] != 2 {
		t.Fatalf("vote records = %d, want 2", st.VoteRecords["svc-a"])
	}
	if st.Votes["svc-a"].Approve {
		t.Fatalf("rejected vote changed the effective vote: %+v", st.Votes["svc-a"])
	}
}

func TestCommitRejectsIncompleteVotes(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	mustPrepare(t, c, "tx-1")
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)

	decision, err := c.Commit("tx-1")
	if !errors.Is(err, impl.ErrVotesPending) {
		t.Fatalf("Commit with pending votes error = %v, want ErrVotesPending", err)
	}
	if decision != impl.DecisionPending {
		t.Fatalf("decision = %q, want pending", decision)
	}
	st := mustStatus(t, c, "tx-1")
	if st.Decision != impl.DecisionPending || st.State != impl.StatePreparing {
		t.Fatalf("status = %+v, want undecided preparing", st)
	}
	if c.Stats().Decisions != 0 {
		t.Fatalf("recorded decisions = %d, want 0", c.Stats().Decisions)
	}
}

func TestCommitAllYesRecordsCommit(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	mustPrepare(t, c, "tx-1")
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)
	mustVote(t, c, "tx-1", "svc-b", true, coordinatorBase)

	decision, err := c.Commit("tx-1")
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if decision != impl.DecisionCommit {
		t.Fatalf("decision = %q, want commit", decision)
	}
	st := mustStatus(t, c, "tx-1")
	if st.Decision != impl.DecisionCommit || st.State != impl.StateCommitting {
		t.Fatalf("status = %+v, want commit in progress", st)
	}
	if c.Stats().Decisions != 1 {
		t.Fatalf("recorded decisions = %d, want 1", c.Stats().Decisions)
	}
}

func TestCommitAnyNoRecordsAbort(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	mustPrepare(t, c, "tx-1")
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)
	mustVote(t, c, "tx-1", "svc-b", false, coordinatorBase)

	decision, err := c.Commit("tx-1")
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if decision != impl.DecisionAbort {
		t.Fatalf("decision = %q, want abort", decision)
	}
	st := mustStatus(t, c, "tx-1")
	if st.Decision != impl.DecisionAbort || st.State != impl.StateCompleted {
		t.Fatalf("status = %+v, want completed abort", st)
	}
	if c.Stats().Decisions != 1 {
		t.Fatalf("recorded decisions = %d, want 1", c.Stats().Decisions)
	}
}

func TestCommitIsIdempotent(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustPrepare(t, c, "tx-1")
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)
	if _, err := c.Commit("tx-1"); err != nil {
		t.Fatalf("first Commit failed: %v", err)
	}

	decision, err := c.Commit("tx-1")
	if err != nil {
		t.Fatalf("second Commit failed: %v", err)
	}
	if decision != impl.DecisionCommit {
		t.Fatalf("second decision = %q, want commit", decision)
	}
	st := mustStatus(t, c, "tx-1")
	if st.Decision != impl.DecisionCommit || st.State != impl.StateCommitting {
		t.Fatalf("status after repeat = %+v, want commit in progress", st)
	}
	if c.Stats().Decisions != 1 {
		t.Fatalf("recorded decisions = %d, want 1", c.Stats().Decisions)
	}
}

func TestAcknowledgeCompletesCommit(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	mustPrepare(t, c, "tx-1")
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)
	mustVote(t, c, "tx-1", "svc-b", true, coordinatorBase)
	if _, err := c.Commit("tx-1"); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	if err := c.Acknowledge("tx-1", "svc-a"); err != nil {
		t.Fatalf("first Acknowledge failed: %v", err)
	}
	if st := mustStatus(t, c, "tx-1"); st.State != impl.StateCommitting {
		t.Fatalf("state after one ack = %q, want committing", st.State)
	}
	if err := c.Acknowledge("tx-1", "svc-b"); err != nil {
		t.Fatalf("second Acknowledge failed: %v", err)
	}
	if st := mustStatus(t, c, "tx-1"); st.State != impl.StateCompleted {
		t.Fatalf("state after all acks = %q, want completed", st.State)
	}
	if err := c.Acknowledge("tx-1", "svc-b"); err != nil {
		t.Fatalf("repeat Acknowledge failed: %v", err)
	}
	if err := c.Acknowledge("tx-1", "svc-ghost"); !errors.Is(err, impl.ErrUnknownParticipant) {
		t.Fatalf("unknown ack error = %v, want ErrUnknownParticipant", err)
	}
}

func TestExpireRollsBackPendingTransaction(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	mustPrepare(t, c, "tx-1")
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)

	c.SetNow(coordinatorBase.Add(30 * time.Second))
	decision, err := c.Expire("tx-1")
	if err != nil {
		t.Fatalf("early Expire failed: %v", err)
	}
	if decision != impl.DecisionPending {
		t.Fatalf("early decision = %q, want pending", decision)
	}

	c.SetNow(coordinatorBase.Add(2 * time.Minute))
	decision, err = c.Expire("tx-1")
	if err != nil {
		t.Fatalf("late Expire failed: %v", err)
	}
	if decision != impl.DecisionAbort {
		t.Fatalf("late decision = %q, want abort", decision)
	}
	st := mustStatus(t, c, "tx-1")
	if st.Decision != impl.DecisionAbort || st.State != impl.StateCompleted {
		t.Fatalf("status after expiry = %+v, want completed abort", st)
	}
	if _, err := c.Expire("tx-1"); err != nil {
		t.Fatalf("repeat Expire failed: %v", err)
	}
	if c.Stats().Decisions != 1 {
		t.Fatalf("recorded decisions = %d, want 1", c.Stats().Decisions)
	}
}

func TestExportRestoreKeepsDecisionAndVotes(t *testing.T) {
	c := newCoordinator(coordinatorConfig())
	mustBegin(t, c, "tx-1")
	mustEnlist(t, c, "tx-1", "svc-a")
	mustEnlist(t, c, "tx-1", "svc-b")
	mustPrepare(t, c, "tx-1")
	mustVote(t, c, "tx-1", "svc-a", true, coordinatorBase)
	mustVote(t, c, "tx-1", "svc-b", true, coordinatorBase)
	if _, err := c.Commit("tx-1"); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	data, err := c.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	restored := newCoordinator(coordinatorConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	st := mustStatus(t, restored, "tx-1")
	if st.Decision != impl.DecisionCommit || st.State != impl.StateCommitting {
		t.Fatalf("restored status = %+v, want commit in progress", st)
	}
	if len(st.Participants) != 2 {
		t.Fatalf("restored participants = %v, want 2", st.Participants)
	}
	if !st.Votes["svc-a"].Approve || !st.Votes["svc-b"].Approve {
		t.Fatalf("restored votes = %+v, want both approvals", st.Votes)
	}
	if st.VoteRecords["svc-a"] != 1 {
		t.Fatalf("restored vote records = %d, want 1", st.VoteRecords["svc-a"])
	}

	if err := restored.Restore([]byte("not-a-transaction-log")); !errors.Is(err, impl.ErrBadCoordinatorSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadCoordinatorSnapshot", err)
	}
	after := mustStatus(t, restored, "tx-1")
	if after.Decision != impl.DecisionCommit {
		t.Fatalf("decision after failed Restore = %q, want commit", after.Decision)
	}
}
