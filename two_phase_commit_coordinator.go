package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTxID            = errors.New("invalid transaction id")
	ErrInvalidParticipant     = errors.New("invalid participant")
	ErrTxExists               = errors.New("transaction already exists")
	ErrTxNotFound             = errors.New("transaction not found")
	ErrParticipantExists      = errors.New("participant already enlisted")
	ErrParticipantLimit       = errors.New("participant limit reached")
	ErrUnknownParticipant     = errors.New("participant not enlisted")
	ErrPendingLimit           = errors.New("pending transaction limit reached")
	ErrJournalLimit           = errors.New("journal entry limit reached")
	ErrVoteRecordLimit        = errors.New("participant vote record limit reached")
	ErrVotesPending           = errors.New("participant votes still pending")
	ErrNoParticipants         = errors.New("transaction has no participants")
	ErrInvalidState           = errors.New("transaction state does not allow the operation")
	ErrDecisionFinal          = errors.New("final decision already recorded")
	ErrBadCoordinatorSnapshot = errors.New("malformed coordinator log")
)

// Transaction lifecycle states.
const (
	StateInitializing = "initializing"
	StatePreparing    = "preparing"
	StatePrepared     = "prepared"
	StateCommitting   = "committing"
	StateRollingBack  = "rolling_back"
	StateCompleted    = "completed"
	StateUnknown      = "outcome_unknown"
)

// Decision is the final outcome of a global transaction.
type Decision string

// Final decisions. An empty decision means the transaction is still undecided.
const (
	DecisionPending Decision = ""
	DecisionCommit  Decision = "commit"
	DecisionAbort   Decision = "abort"
)

// CoordinatorConfig carries the hard limits and the prepare deadline.
type CoordinatorConfig struct {
	MaxParticipants int
	MaxVoteRecords  int
	MaxPending      int
	MaxJournal      int
	PrepareTimeout  time.Duration
}

// VoteRecord is the last accepted vote of one participant.
type VoteRecord struct {
	Participant string
	Approve     bool
	At          time.Time
}

// TransactionStatus is the externally visible state of one global transaction.
type TransactionStatus struct {
	ID           string
	State        string
	Participants []string
	Votes        map[string]VoteRecord
	VoteRecords  map[string]int
	Decision     Decision
	PreparedAt   time.Time
	Dispatched   int
	Acks         int
}

// CoordinatorStats reports the occupancy of the coordinator.
type CoordinatorStats struct {
	Transactions int
	Pending      int
	Completed    int
	Unknown      int
	Journal      int
	Votes        int
	Decisions    int
}

const snapshotVersion = 1

const (
	journalBegin    = "begin"
	journalEnlist   = "enlist"
	journalPrepare  = "prepare"
	journalVote     = "vote"
	journalDecision = "decision"
	journalAck      = "ack"
	journalFailure  = "participant_failure"
)

type transactionRecord struct {
	id            string
	state         string
	participants  []string
	enlisted      map[string]struct{}
	votes         map[string]VoteRecord
	voteRecords   map[string]int
	decision      Decision
	preparedAt    time.Time
	dispatched    int
	acks          int
	acknowledged  map[string]bool
	failureReason string
}

type journalEntry struct {
	Op          string    `json:"op"`
	TxID        string    `json:"tx_id"`
	Participant string    `json:"participant,omitempty"`
	Decision    Decision  `json:"decision,omitempty"`
	At          time.Time `json:"at"`
	Reason      string    `json:"reason,omitempty"`
}

type transactionSnapshot struct {
	ID            string                `json:"id"`
	State         string                `json:"state"`
	Participants  []string              `json:"participants"`
	Votes         map[string]VoteRecord `json:"votes"`
	VoteRecords   map[string]int        `json:"vote_records"`
	Decision      Decision              `json:"decision"`
	PreparedAt    time.Time             `json:"prepared_at"`
	Dispatched    int                   `json:"dispatched"`
	Acks          int                   `json:"acks"`
	Acknowledged  []string              `json:"acknowledged"`
	FailureReason string                `json:"failure_reason,omitempty"`
}

type coordinatorSnapshot struct {
	Version      int                   `json:"version"`
	Transactions []transactionSnapshot `json:"transactions"`
	Journal      []journalEntry        `json:"journal"`
}

// TwoPhaseCommitCoordinator drives one global transaction per identifier.
type TwoPhaseCommitCoordinator struct {
	mu           sync.RWMutex
	cfg          CoordinatorConfig
	now          time.Time
	transactions map[string]*transactionRecord
	journal      []journalEntry
}

// NewTwoPhaseCommitCoordinator builds an empty coordinator.
func NewTwoPhaseCommitCoordinator(cfg CoordinatorConfig) *TwoPhaseCommitCoordinator {
	return &TwoPhaseCommitCoordinator{
		cfg:          cfg,
		now:          time.Now(),
		transactions: make(map[string]*transactionRecord),
		journal:      make([]journalEntry, 0),
	}
}

// SetNow injects the clock used by prepare deadlines and vote timestamps.
func (c *TwoPhaseCommitCoordinator) SetNow(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

// Begin opens a fresh global transaction.
func (c *TwoPhaseCommitCoordinator) Begin(txID string) error {
	if strings.TrimSpace(txID) == "" {
		return ErrInvalidTxID
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.transactions[txID]; ok {
		return ErrTxExists
	}
	if c.pendingLocked() >= c.cfg.MaxPending {
		return ErrPendingLimit
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:   journalBegin,
		TxID: txID,
		At:   c.now,
	}); err != nil {
		return err
	}

	c.transactions[txID] = &transactionRecord{
		id:           txID,
		state:        StateInitializing,
		participants: make([]string, 0),
		enlisted:     make(map[string]struct{}),
		votes:        make(map[string]VoteRecord),
		voteRecords:  make(map[string]int),
		decision:     DecisionPending,
		acknowledged: make(map[string]bool),
	}
	return nil
}

// Enlist registers a participant on a transaction that is still initializing.
func (c *TwoPhaseCommitCoordinator) Enlist(txID, participant string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return ErrTxNotFound
	}
	if tx.state != StateInitializing {
		return ErrInvalidState
	}
	if strings.TrimSpace(participant) == "" {
		return ErrInvalidParticipant
	}
	if _, ok := tx.enlisted[participant]; ok {
		return ErrParticipantExists
	}
	if len(tx.participants) >= c.cfg.MaxParticipants {
		return ErrParticipantLimit
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:          journalEnlist,
		TxID:        txID,
		Participant: participant,
		At:          c.now,
	}); err != nil {
		return err
	}

	tx.participants = append(tx.participants, participant)
	tx.enlisted[participant] = struct{}{}
	return nil
}

// Prepare dispatches the prepare request and returns the participants in order.
func (c *TwoPhaseCommitCoordinator) Prepare(txID string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return nil, ErrTxNotFound
	}

	switch tx.state {
	case StateInitializing:
		if len(tx.participants) == 0 {
			return nil, ErrNoParticipants
		}
		if err := c.appendJournalLocked(journalEntry{
			Op:   journalPrepare,
			TxID: txID,
			At:   c.now,
		}); err != nil {
			return nil, err
		}
		tx.state = StatePreparing
		tx.preparedAt = c.now
		tx.dispatched = len(tx.participants)
		return copyParticipants(tx.participants), nil
	case StatePreparing, StatePrepared:
		return copyParticipants(tx.participants), nil
	default:
		return nil, ErrInvalidState
	}
}

// Vote records the latest vote of one participant.
func (c *TwoPhaseCommitCoordinator) Vote(txID, participant string, approve bool, at time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return ErrTxNotFound
	}
	if _, ok := tx.enlisted[participant]; !ok {
		return ErrUnknownParticipant
	}
	if tx.state != StatePreparing && tx.state != StatePrepared {
		return ErrInvalidState
	}
	if tx.voteRecords[participant] >= c.cfg.MaxVoteRecords {
		return ErrVoteRecordLimit
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:          journalVote,
		TxID:        txID,
		Participant: participant,
		At:          at,
	}); err != nil {
		return err
	}

	tx.voteRecords[participant]++
	tx.votes[participant] = VoteRecord{
		Participant: participant,
		Approve:     approve,
		At:          at,
	}
	if len(tx.votes) == len(tx.participants) {
		tx.state = StatePrepared
	}
	return nil
}

// Commit records the final decision; commit needs every participant to approve.
func (c *TwoPhaseCommitCoordinator) Commit(txID string) (Decision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return DecisionPending, ErrTxNotFound
	}
	if tx.decision != DecisionPending {
		return tx.decision, nil
	}
	if tx.state != StatePreparing && tx.state != StatePrepared {
		return DecisionPending, ErrInvalidState
	}
	if len(tx.votes) < len(tx.participants) {
		return DecisionPending, ErrVotesPending
	}

	decision := DecisionCommit
	for _, participant := range tx.participants {
		vote, ok := tx.votes[participant]
		if !ok || !vote.Approve {
			decision = DecisionAbort
			break
		}
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:       journalDecision,
		TxID:     txID,
		Decision: decision,
		At:       c.now,
	}); err != nil {
		return DecisionPending, err
	}

	tx.decision = decision
	if decision == DecisionCommit {
		tx.state = StateCommitting
	} else {
		tx.state = StateCompleted
	}
	return decision, nil
}

// Abort records an abort decision for a transaction that has none yet.
func (c *TwoPhaseCommitCoordinator) Abort(txID string) (Decision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return DecisionPending, ErrTxNotFound
	}
	if tx.decision != DecisionPending {
		if tx.decision == DecisionCommit {
			return tx.decision, ErrDecisionFinal
		}
		return tx.decision, nil
	}
	switch tx.state {
	case StateInitializing, StatePreparing, StatePrepared, StateRollingBack:
	default:
		return DecisionPending, ErrInvalidState
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:       journalDecision,
		TxID:     txID,
		Decision: DecisionAbort,
		At:       c.now,
	}); err != nil {
		return DecisionPending, err
	}

	tx.decision = DecisionAbort
	tx.state = StateCompleted
	return DecisionAbort, nil
}

// Acknowledge records that one participant applied the final decision.
func (c *TwoPhaseCommitCoordinator) Acknowledge(txID, participant string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return ErrTxNotFound
	}
	if _, ok := tx.enlisted[participant]; !ok {
		return ErrUnknownParticipant
	}
	if tx.acknowledged[participant] {
		return nil
	}
	if tx.state != StateCommitting || tx.decision != DecisionCommit {
		return ErrInvalidState
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:          journalAck,
		TxID:        txID,
		Participant: participant,
		At:          c.now,
	}); err != nil {
		return err
	}

	tx.acknowledged[participant] = true
	tx.acks++
	if tx.acks == len(tx.participants) {
		tx.state = StateCompleted
	}
	return nil
}

// Expire aborts an undecided transaction whose prepare deadline has passed.
func (c *TwoPhaseCommitCoordinator) Expire(txID string) (Decision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return DecisionPending, ErrTxNotFound
	}
	if tx.decision != DecisionPending {
		return tx.decision, nil
	}
	if tx.state != StatePreparing && tx.state != StatePrepared {
		return DecisionPending, nil
	}
	if c.now.Before(tx.preparedAt.Add(c.cfg.PrepareTimeout)) {
		return DecisionPending, nil
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:       journalDecision,
		TxID:     txID,
		Decision: DecisionAbort,
		At:       c.now,
	}); err != nil {
		return DecisionPending, err
	}

	tx.decision = DecisionAbort
	tx.state = StateCompleted
	return DecisionAbort, nil
}

// ParticipantFailed reports a participant failure during the commit phase.
func (c *TwoPhaseCommitCoordinator) ParticipantFailed(txID, participant, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return ErrTxNotFound
	}
	if _, ok := tx.enlisted[participant]; !ok {
		return ErrUnknownParticipant
	}
	if tx.state == StateUnknown && tx.decision == DecisionCommit {
		return nil
	}
	if tx.state != StateCommitting || tx.decision != DecisionCommit {
		return ErrInvalidState
	}
	if err := c.appendJournalLocked(journalEntry{
		Op:          journalFailure,
		TxID:        txID,
		Participant: participant,
		At:          c.now,
		Reason:      reason,
	}); err != nil {
		return err
	}

	tx.failureReason = reason
	tx.state = StateUnknown
	return nil
}

// Resolve returns the persisted final decision for a recovering participant.
func (c *TwoPhaseCommitCoordinator) Resolve(txID string) (Decision, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	tx, ok := c.transactions[txID]
	if !ok || tx.decision == DecisionPending {
		return DecisionPending, false
	}
	return tx.decision, true
}

// Status reports the state, votes and decision of one transaction.
func (c *TwoPhaseCommitCoordinator) Status(txID string) (TransactionStatus, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	tx, ok := c.transactions[txID]
	if !ok {
		return TransactionStatus{}, false
	}
	votes := make(map[string]VoteRecord, len(tx.votes))
	for participant, vote := range tx.votes {
		votes[participant] = vote
	}
	voteRecords := make(map[string]int, len(tx.voteRecords))
	for participant, records := range tx.voteRecords {
		voteRecords[participant] = records
	}
	return TransactionStatus{
		ID:           tx.id,
		State:        tx.state,
		Participants: copyParticipants(tx.participants),
		Votes:        votes,
		VoteRecords:  voteRecords,
		Decision:     tx.decision,
		PreparedAt:   tx.preparedAt,
		Dispatched:   tx.dispatched,
		Acks:         tx.acks,
	}, true
}

// Export serialises the transaction log for recovery.
func (c *TwoPhaseCommitCoordinator) Export() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	ids := make([]string, 0, len(c.transactions))
	for id := range c.transactions {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	snapshot := coordinatorSnapshot{
		Version:      snapshotVersion,
		Transactions: make([]transactionSnapshot, 0, len(ids)),
		Journal:      make([]journalEntry, len(c.journal)),
	}
	copy(snapshot.Journal, c.journal)

	for _, id := range ids {
		tx := c.transactions[id]
		votes := make(map[string]VoteRecord, len(tx.votes))
		for participant, vote := range tx.votes {
			votes[participant] = vote
		}
		voteRecords := make(map[string]int, len(tx.voteRecords))
		for participant, records := range tx.voteRecords {
			voteRecords[participant] = records
		}
		acknowledged := make([]string, 0, len(tx.acknowledged))
		for participant, acked := range tx.acknowledged {
			if acked {
				acknowledged = append(acknowledged, participant)
			}
		}
		sort.Strings(acknowledged)
		snapshot.Transactions = append(snapshot.Transactions, transactionSnapshot{
			ID:            tx.id,
			State:         tx.state,
			Participants:  copyParticipants(tx.participants),
			Votes:         votes,
			VoteRecords:   voteRecords,
			Decision:      tx.decision,
			PreparedAt:    tx.preparedAt,
			Dispatched:    tx.dispatched,
			Acks:          tx.acks,
			Acknowledged:  acknowledged,
			FailureReason: tx.failureReason,
		})
	}

	return json.Marshal(snapshot)
}

// Restore replaces the transaction log with a previously exported payload.
func (c *TwoPhaseCommitCoordinator) Restore(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snapshot coordinatorSnapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadCoordinatorSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadCoordinatorSnapshot
	}

	transactions, journal, err := validateSnapshot(snapshot, c.cfg)
	if err != nil {
		return err
	}

	c.mu.Lock()
	c.transactions = transactions
	c.journal = journal
	c.mu.Unlock()
	return nil
}

// Stats reports the occupancy of the coordinator.
func (c *TwoPhaseCommitCoordinator) Stats() CoordinatorStats {
	c.mu.RLock()
	defer c.mu.RUnlock()

	stats := CoordinatorStats{
		Transactions: len(c.transactions),
		Journal:      len(c.journal),
	}
	for _, tx := range c.transactions {
		if tx.decision == DecisionPending {
			stats.Pending++
		} else {
			stats.Decisions++
		}
		switch tx.state {
		case StateCompleted:
			stats.Completed++
		case StateUnknown:
			stats.Unknown++
		}
		for _, records := range tx.voteRecords {
			stats.Votes += records
		}
	}
	return stats
}

func (c *TwoPhaseCommitCoordinator) pendingLocked() int {
	pending := 0
	for _, tx := range c.transactions {
		if tx.decision == DecisionPending {
			pending++
		}
	}
	return pending
}

func (c *TwoPhaseCommitCoordinator) appendJournalLocked(entry journalEntry) error {
	if len(c.journal) >= c.cfg.MaxJournal {
		return ErrJournalLimit
	}
	c.journal = append(c.journal, entry)
	return nil
}

func copyParticipants(participants []string) []string {
	return append([]string(nil), participants...)
}

func validState(state string) bool {
	switch state {
	case StateInitializing, StatePreparing, StatePrepared, StateCommitting,
		StateRollingBack, StateCompleted, StateUnknown:
		return true
	default:
		return false
	}
}

func validDecision(decision Decision) bool {
	return decision == DecisionPending || decision == DecisionCommit || decision == DecisionAbort
}

func validateSnapshot(snapshot coordinatorSnapshot, cfg CoordinatorConfig) (map[string]*transactionRecord, []journalEntry, error) {
	if snapshot.Version != snapshotVersion || snapshot.Transactions == nil || snapshot.Journal == nil {
		return nil, nil, ErrBadCoordinatorSnapshot
	}
	if len(snapshot.Journal) > cfg.MaxJournal {
		return nil, nil, ErrBadCoordinatorSnapshot
	}

	transactions := make(map[string]*transactionRecord, len(snapshot.Transactions))
	pending := 0
	for _, entry := range snapshot.Transactions {
		if strings.TrimSpace(entry.ID) == "" || !validState(entry.State) || !validDecision(entry.Decision) {
			return nil, nil, ErrBadCoordinatorSnapshot
		}
		if _, exists := transactions[entry.ID]; exists {
			return nil, nil, ErrBadCoordinatorSnapshot
		}
		if entry.Participants == nil || entry.Votes == nil || entry.VoteRecords == nil ||
			entry.Acknowledged == nil || entry.Dispatched < 0 || entry.Acks < 0 {
			return nil, nil, ErrBadCoordinatorSnapshot
		}
		if len(entry.Participants) > cfg.MaxParticipants || entry.Acks > len(entry.Participants) {
			return nil, nil, ErrBadCoordinatorSnapshot
		}

		tx := &transactionRecord{
			id:            entry.ID,
			state:         entry.State,
			participants:  make([]string, 0, len(entry.Participants)),
			enlisted:      make(map[string]struct{}, len(entry.Participants)),
			votes:         make(map[string]VoteRecord, len(entry.Votes)),
			voteRecords:   make(map[string]int, len(entry.VoteRecords)),
			decision:      entry.Decision,
			preparedAt:    entry.PreparedAt,
			dispatched:    entry.Dispatched,
			acks:          entry.Acks,
			acknowledged:  make(map[string]bool, len(entry.Acknowledged)),
			failureReason: entry.FailureReason,
		}
		for _, participant := range entry.Participants {
			if strings.TrimSpace(participant) == "" {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			if _, exists := tx.enlisted[participant]; exists {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			tx.enlisted[participant] = struct{}{}
			tx.participants = append(tx.participants, participant)
		}
		for participant, vote := range entry.Votes {
			if _, ok := tx.enlisted[participant]; !ok || vote.Participant != participant {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			records, ok := entry.VoteRecords[participant]
			if !ok || records <= 0 || records > cfg.MaxVoteRecords {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			tx.votes[participant] = vote
		}
		for participant, records := range entry.VoteRecords {
			if _, ok := tx.enlisted[participant]; !ok || records <= 0 || records > cfg.MaxVoteRecords {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			if _, ok := tx.votes[participant]; !ok {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			tx.voteRecords[participant] = records
		}
		if entry.State == StateInitializing && entry.Dispatched != 0 {
			return nil, nil, ErrBadCoordinatorSnapshot
		}
		if entry.State == StateInitializing && len(tx.votes) != 0 {
			return nil, nil, ErrBadCoordinatorSnapshot
		}

		for _, participant := range entry.Acknowledged {
			if _, ok := tx.enlisted[participant]; !ok || tx.acknowledged[participant] {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			tx.acknowledged[participant] = true
		}
		if len(tx.acknowledged) != entry.Acks {
			return nil, nil, ErrBadCoordinatorSnapshot
		}

		switch entry.Decision {
		case DecisionPending:
			if entry.State != StateInitializing && entry.State != StatePreparing && entry.State != StatePrepared {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			pending++
		case DecisionCommit:
			if entry.State != StateCommitting && entry.State != StateUnknown && entry.State != StateCompleted {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			if len(tx.votes) != len(tx.participants) {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			for _, participant := range tx.participants {
				vote, ok := tx.votes[participant]
				if !ok || !vote.Approve {
					return nil, nil, ErrBadCoordinatorSnapshot
				}
			}
			if entry.State == StateCompleted && entry.Acks != len(tx.participants) {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
		case DecisionAbort:
			if entry.State != StateCompleted {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			if entry.Acks != 0 {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
		}

		transactions[entry.ID] = tx
	}

	if pending > cfg.MaxPending {
		return nil, nil, ErrBadCoordinatorSnapshot
	}

	journal := make([]journalEntry, 0, len(snapshot.Journal))
	decisionEvents := make(map[string]Decision)
	for _, entry := range snapshot.Journal {
		switch entry.Op {
		case journalBegin, journalEnlist, journalPrepare, journalVote, journalDecision, journalAck, journalFailure:
		default:
			return nil, nil, ErrBadCoordinatorSnapshot
		}
		if _, ok := transactions[entry.TxID]; !ok {
			return nil, nil, ErrBadCoordinatorSnapshot
		}
		if entry.Op == journalDecision {
			if !validDecision(entry.Decision) || entry.Decision == DecisionPending {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			if _, exists := decisionEvents[entry.TxID]; exists {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			decisionEvents[entry.TxID] = entry.Decision
		}
		journal = append(journal, entry)
	}
	for id, tx := range transactions {
		decision, hasEvent := decisionEvents[id]
		if tx.decision == DecisionPending {
			if hasEvent {
				return nil, nil, ErrBadCoordinatorSnapshot
			}
			continue
		}
		if !hasEvent || decision != tx.decision {
			return nil, nil, ErrBadCoordinatorSnapshot
		}
	}

	return transactions, journal, nil
}
