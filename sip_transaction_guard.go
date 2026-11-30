package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidListener         = errors.New("invalid listener")
	ErrInvalidTransactionKey   = errors.New("invalid transaction key")
	ErrTransactionCapacity     = errors.New("transaction capacity exhausted")
	ErrTransactionNotFound     = errors.New("transaction not found")
	ErrBranchMismatch          = errors.New("response branch missing or mismatched")
	ErrPendingResponseCapacity = errors.New("pending response capacity exhausted")
	ErrCancelTooLate           = errors.New("cancel after final response")
	ErrAckUnexpected           = errors.New("ack not expected in current state")
	ErrInvalidResponse         = errors.New("invalid response code")
	ErrInvalidCancel           = errors.New("cancel reason required")
	ErrBadSnapshot             = errors.New("malformed snapshot payload")
)

// Default limits applied when the corresponding field is left at zero.
const (
	DefaultMaxTransactions     = 64
	DefaultMaxPendingResponses = 8
)

// Transaction lifecycle phases.
const (
	TxCreated    = "created"
	TxTrying     = "trying"
	TxConfirmed  = "confirmed"
	TxCompleted  = "completed"
	TxTerminated = "terminated"
)

// Retransmission stages reported together with the lifecycle phase.
const (
	StageRetransmit = "retransmit"
	StageWaitAck    = "wait_ack"
	StageFinished   = "finished"
)

// Limits carries the hard capacity of one guard.
type Limits struct {
	MaxTransactions     int
	MaxPendingResponses int
}

// TransactionKey identifies one SIP transaction.
type TransactionKey struct {
	Branch  string
	Method  string
	CallID  string
	FromTag string
}

// RequestSpec describes one inbound or outbound request.
type RequestSpec struct {
	Key    TransactionKey
	Server bool
	ToTag  string
}

// TransactionInfo is a read-only view of one transaction.
type TransactionInfo struct {
	ID               string
	Key              TransactionKey
	Server           bool
	State            string
	Stage            string
	CreatedAt        time.Time
	LastResponseCode int
	LastResponseBody string
	Pending          int
	Forks            int
}

// BeginOutcome reports how a request was admitted.
type BeginOutcome struct {
	TransactionID string
	State         string
	Reused        bool
	ResentCode    int
	ResentBody    string
}

// ResponseSpec describes one response sent for an existing transaction.
type ResponseSpec struct {
	Key   TransactionKey
	Code  int
	Body  string
	ToTag string
	Final bool
}

// ResponseOutcome reports how one response was applied.
type ResponseOutcome struct {
	TransactionID string
	State         string
	Stage         string
	Final         bool
	Pending       int
	Cleared       int
}

// CancelOutcome reports the effect of one cancel request.
type CancelOutcome struct {
	TransactionID string
	State         string
	Reason        string
}

// GuardStats reports the aggregate state of the guard.
type GuardStats struct {
	Transactions int
	Created      int
	Trying       int
	Confirmed    int
	Completed    int
	Terminated   int
	Pending      int
	Listeners    int
}

type transactionRecord struct {
	id               string
	key              TransactionKey
	server           bool
	state            string
	stage            string
	createdAt        time.Time
	lastResponseCode int
	lastResponseBody string
	pending          int
	forks            int
	finalized        bool
	finalCode        int
	finalBody        string
	finalTag         string
	forkTags         map[string]struct{}
}

type listenerRecords struct {
	byKey  map[TransactionKey]*transactionRecord
	order  []*transactionRecord
	active int
}

// SipTransactionGuard keeps the SIP transactions of every listening address.
type SipTransactionGuard struct {
	mu        sync.RWMutex
	limits    Limits
	now       time.Time
	listeners map[string]*listenerRecords
	nextID    uint64
	usedIDs   map[string]struct{}
}

// NewSipTransactionGuard builds an empty guard with the given limits.
func NewSipTransactionGuard(limits Limits) *SipTransactionGuard {
	return &SipTransactionGuard{
		limits:    normalizeLimits(limits),
		now:       time.Now(),
		listeners: make(map[string]*listenerRecords),
		usedIDs:   make(map[string]struct{}),
	}
}

func normalizeLimits(limits Limits) Limits {
	if limits.MaxTransactions <= 0 {
		limits.MaxTransactions = DefaultMaxTransactions
	}
	if limits.MaxPendingResponses <= 0 {
		limits.MaxPendingResponses = DefaultMaxPendingResponses
	}
	return limits
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func isValidKey(key TransactionKey) bool {
	return !isBlank(key.Branch) &&
		!isBlank(key.Method) &&
		!isBlank(key.CallID) &&
		!isBlank(key.FromTag)
}

func validResponseCode(code int) bool {
	return code >= 100 && code <= 699
}

func validResponse(code int, final bool) bool {
	if !validResponseCode(code) {
		return false
	}
	if final {
		return code >= 200
	}
	return code <= 199
}

func isSuccessFinal(code int) bool {
	return code >= 200 && code <= 299
}

func terminalState(state string) bool {
	return state == TxCompleted || state == TxTerminated
}

func expectedStage(state string) string {
	switch state {
	case TxCreated, TxTrying:
		return StageRetransmit
	case TxConfirmed:
		return StageWaitAck
	case TxCompleted, TxTerminated:
		return StageFinished
	default:
		return ""
	}
}

func (t *transactionRecord) info() TransactionInfo {
	return TransactionInfo{
		ID:               t.id,
		Key:              t.key,
		Server:           t.server,
		State:            t.state,
		Stage:            t.stage,
		CreatedAt:        t.createdAt,
		LastResponseCode: t.lastResponseCode,
		LastResponseBody: t.lastResponseBody,
		Pending:          t.pending,
		Forks:            t.forks,
	}
}

func (t *transactionRecord) responseOutcome(final bool, cleared int) ResponseOutcome {
	return ResponseOutcome{
		TransactionID: t.id,
		State:         t.state,
		Stage:         t.stage,
		Final:         final,
		Pending:       t.pending,
		Cleared:       cleared,
	}
}

// SetNow injects the clock used for transaction creation.
func (g *SipTransactionGuard) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

// Begin admits one request and reuses an existing transaction for a retransmission.
func (g *SipTransactionGuard) Begin(listener string, spec RequestSpec) (BeginOutcome, error) {
	if isBlank(listener) {
		return BeginOutcome{}, ErrInvalidListener
	}
	if !isValidKey(spec.Key) {
		return BeginOutcome{}, ErrInvalidTransactionKey
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	records := g.listeners[listener]
	if records != nil {
		if existing := records.byKey[spec.Key]; existing != nil {
			return BeginOutcome{
				TransactionID: existing.id,
				State:         existing.state,
				Reused:        true,
				ResentCode:    existing.lastResponseCode,
				ResentBody:    existing.lastResponseBody,
			}, nil
		}
		if records.active >= g.limits.MaxTransactions {
			return BeginOutcome{}, ErrTransactionCapacity
		}
	} else {
		records = &listenerRecords{byKey: make(map[TransactionKey]*transactionRecord)}
		g.listeners[listener] = records
	}

	state := TxCreated
	if spec.Server {
		state = TxTrying
	}
	id := g.nextTransactionIDLocked()
	tx := &transactionRecord{
		id:        id,
		key:       spec.Key,
		server:    spec.Server,
		state:     state,
		stage:     StageRetransmit,
		createdAt: g.now,
		forkTags:  make(map[string]struct{}),
	}
	records.byKey[spec.Key] = tx
	records.order = append(records.order, tx)
	records.active++
	g.usedIDs[id] = struct{}{}

	return BeginOutcome{
		TransactionID: id,
		State:         state,
		Reused:        false,
	}, nil
}

func (g *SipTransactionGuard) nextTransactionIDLocked() string {
	for {
		g.nextID++
		id := fmt.Sprintf("tx-%d", g.nextID)
		if _, exists := g.usedIDs[id]; !exists {
			return id
		}
	}
}

// Respond applies one provisional or final response.
func (g *SipTransactionGuard) Respond(listener string, spec ResponseSpec) (ResponseOutcome, error) {
	if isBlank(listener) {
		return ResponseOutcome{}, ErrInvalidListener
	}
	if isBlank(spec.Key.Branch) {
		return ResponseOutcome{}, ErrBranchMismatch
	}
	if !isValidKey(spec.Key) {
		return ResponseOutcome{}, ErrInvalidTransactionKey
	}
	if !validResponse(spec.Code, spec.Final) {
		return ResponseOutcome{}, ErrInvalidResponse
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	records := g.listeners[listener]
	if records == nil {
		return ResponseOutcome{}, ErrTransactionNotFound
	}
	tx := records.byKey[spec.Key]
	if tx == nil {
		return ResponseOutcome{}, ErrTransactionNotFound
	}

	if spec.Final {
		return g.applyFinalResponseLocked(records, tx, spec), nil
	}
	return g.applyProvisionalResponseLocked(tx, spec)
}

func (g *SipTransactionGuard) applyProvisionalResponseLocked(tx *transactionRecord, spec ResponseSpec) (ResponseOutcome, error) {
	if tx.state != TxCreated && tx.state != TxTrying {
		return ResponseOutcome{}, ErrInvalidResponse
	}
	if tx.pending >= g.limits.MaxPendingResponses {
		return ResponseOutcome{}, ErrPendingResponseCapacity
	}

	tx.pending++
	tx.lastResponseCode = spec.Code
	tx.lastResponseBody = spec.Body
	return tx.responseOutcome(false, 0), nil
}

func (g *SipTransactionGuard) applyFinalResponseLocked(records *listenerRecords, tx *transactionRecord, spec ResponseSpec) ResponseOutcome {
	if tx.state == TxTerminated {
		return tx.responseOutcome(true, 0)
	}
	if tx.finalized {
		absorbFork(tx, spec)
		return tx.responseOutcome(true, 0)
	}

	cleared := tx.pending
	tx.pending = 0
	tx.lastResponseCode = spec.Code
	tx.lastResponseBody = spec.Body
	tx.finalized = true
	tx.finalCode = spec.Code
	tx.finalBody = spec.Body
	tx.finalTag = spec.ToTag
	if spec.ToTag != "" {
		tx.forkTags[spec.ToTag] = struct{}{}
	}

	if isSuccessFinal(spec.Code) {
		tx.state = TxCompleted
		tx.stage = StageFinished
	} else {
		tx.state = TxConfirmed
		tx.stage = StageWaitAck
	}
	records.active--
	return tx.responseOutcome(true, cleared)
}

func absorbFork(tx *transactionRecord, spec ResponseSpec) {
	if spec.ToTag != "" {
		if _, seen := tx.forkTags[spec.ToTag]; seen {
			return
		}
		tx.forkTags[spec.ToTag] = struct{}{}
		tx.forks++
		return
	}
	if spec.Code != tx.finalCode || spec.Body != tx.finalBody {
		tx.forks++
	}
}

// Ack applies the acknowledgement of a non-success final response.
func (g *SipTransactionGuard) Ack(listener string, key TransactionKey, toTag string) error {
	if isBlank(listener) {
		return ErrInvalidListener
	}
	if !isValidKey(key) {
		return ErrInvalidTransactionKey
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	records := g.listeners[listener]
	if records == nil || records.byKey[key] == nil {
		return ErrTransactionNotFound
	}
	tx := records.byKey[key]
	if tx.state != TxConfirmed || !tx.finalized || isSuccessFinal(tx.finalCode) {
		return ErrAckUnexpected
	}

	tx.state = TxCompleted
	tx.stage = StageFinished
	records.active--
	return nil
}

// Cancel terminates one transaction before its final response.
func (g *SipTransactionGuard) Cancel(listener string, key TransactionKey, reason string) (CancelOutcome, error) {
	if isBlank(listener) {
		return CancelOutcome{}, ErrInvalidListener
	}
	if !isValidKey(key) {
		return CancelOutcome{}, ErrInvalidTransactionKey
	}
	if isBlank(reason) {
		return CancelOutcome{}, ErrInvalidCancel
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	records := g.listeners[listener]
	if records == nil || records.byKey[key] == nil {
		return CancelOutcome{}, ErrTransactionNotFound
	}
	tx := records.byKey[key]

	switch tx.state {
	case TxTerminated:
		return CancelOutcome{TransactionID: tx.id, State: tx.state, Reason: reason}, nil
	case TxConfirmed, TxCompleted:
		return CancelOutcome{}, ErrCancelTooLate
	}

	tx.pending = 0
	tx.state = TxTerminated
	tx.stage = StageFinished
	records.active--
	return CancelOutcome{TransactionID: tx.id, State: tx.state, Reason: reason}, nil
}

// Lookup returns one transaction view by key.
func (g *SipTransactionGuard) Lookup(listener string, key TransactionKey) (TransactionInfo, bool) {
	if isBlank(listener) {
		return TransactionInfo{}, false
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	records := g.listeners[listener]
	if records == nil || records.byKey[key] == nil {
		return TransactionInfo{}, false
	}
	return records.byKey[key].info(), true
}

// PendingResponses reports the provisional responses held by one transaction.
func (g *SipTransactionGuard) PendingResponses(listener string, key TransactionKey) (int, error) {
	if isBlank(listener) {
		return 0, ErrInvalidListener
	}
	if !isValidKey(key) {
		return 0, ErrInvalidTransactionKey
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	records := g.listeners[listener]
	if records == nil || records.byKey[key] == nil {
		return 0, ErrTransactionNotFound
	}
	return records.byKey[key].pending, nil
}

// List returns the transactions of one listening address in creation order.
func (g *SipTransactionGuard) List(listener string) []TransactionInfo {
	if isBlank(listener) {
		return nil
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	records := g.listeners[listener]
	if records == nil || len(records.order) == 0 {
		return nil
	}
	out := make([]TransactionInfo, 0, len(records.order))
	for _, tx := range records.order {
		out = append(out, tx.info())
	}
	return out
}

// Reap removes completed and terminated transactions of one listening address.
func (g *SipTransactionGuard) Reap(listener string) int {
	if isBlank(listener) {
		return 0
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	records := g.listeners[listener]
	if records == nil {
		return 0
	}

	kept := records.order[:0]
	reaped := 0
	for _, tx := range records.order {
		if terminalState(tx.state) {
			delete(records.byKey, tx.key)
			delete(g.usedIDs, tx.id)
			reaped++
			continue
		}
		kept = append(kept, tx)
	}
	records.order = kept
	records.active = 0
	for _, tx := range records.order {
		if !terminalState(tx.state) {
			records.active++
		}
	}
	if len(records.order) == 0 {
		delete(g.listeners, listener)
	}
	return reaped
}

// Stats reports the aggregate guard state.
func (g *SipTransactionGuard) Stats() GuardStats {
	g.mu.RLock()
	defer g.mu.RUnlock()

	stats := GuardStats{Listeners: len(g.listeners)}
	for _, records := range g.listeners {
		for _, tx := range records.order {
			stats.Transactions++
			stats.Pending += tx.pending
			switch tx.state {
			case TxCreated:
				stats.Created++
			case TxTrying:
				stats.Trying++
			case TxConfirmed:
				stats.Confirmed++
			case TxCompleted:
				stats.Completed++
			case TxTerminated:
				stats.Terminated++
			}
		}
	}
	return stats
}

type snapshotPayload struct {
	Version   int                `json:"version"`
	NextID    uint64             `json:"next_id"`
	Listeners []snapshotListener `json:"listeners"`
}

type snapshotListener struct {
	Name         string                `json:"name"`
	Transactions []snapshotTransaction `json:"transactions"`
}

type snapshotTransaction struct {
	ID               string         `json:"id"`
	Key              TransactionKey `json:"key"`
	Server           bool           `json:"server"`
	State            string         `json:"state"`
	Stage            string         `json:"stage"`
	CreatedAt        time.Time      `json:"created_at"`
	LastResponseCode int            `json:"last_response_code"`
	LastResponseBody string         `json:"last_response_body"`
	Pending          int            `json:"pending"`
	Forks            int            `json:"forks"`
	Finalized        bool           `json:"finalized"`
	FinalCode        int            `json:"final_code"`
	FinalBody        string         `json:"final_body"`
	FinalTag         string         `json:"final_tag"`
	ForkTags         []string       `json:"fork_tags,omitempty"`
}

// Snapshot serialises the transaction records.
func (g *SipTransactionGuard) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	names := make([]string, 0, len(g.listeners))
	for name := range g.listeners {
		names = append(names, name)
	}
	sort.Strings(names)

	payload := snapshotPayload{
		Version:   1,
		NextID:    g.nextID,
		Listeners: make([]snapshotListener, 0, len(names)),
	}
	for _, name := range names {
		records := g.listeners[name]
		listener := snapshotListener{
			Name:         name,
			Transactions: make([]snapshotTransaction, 0, len(records.order)),
		}
		for _, tx := range records.order {
			forkTags := make([]string, 0, len(tx.forkTags))
			for tag := range tx.forkTags {
				forkTags = append(forkTags, tag)
			}
			sort.Strings(forkTags)
			listener.Transactions = append(listener.Transactions, snapshotTransaction{
				ID:               tx.id,
				Key:              tx.key,
				Server:           tx.server,
				State:            tx.state,
				Stage:            tx.stage,
				CreatedAt:        tx.createdAt,
				LastResponseCode: tx.lastResponseCode,
				LastResponseBody: tx.lastResponseBody,
				Pending:          tx.pending,
				Forks:            tx.forks,
				Finalized:        tx.finalized,
				FinalCode:        tx.finalCode,
				FinalBody:        tx.finalBody,
				FinalTag:         tx.finalTag,
				ForkTags:         forkTags,
			})
		}
		payload.Listeners = append(payload.Listeners, listener)
	}
	return json.Marshal(payload)
}

// Restore replaces the transaction records from a snapshot payload.
func (g *SipTransactionGuard) Restore(data []byte) error {
	var payload snapshotPayload
	if len(data) == 0 || json.Unmarshal(data, &payload) != nil || payload.Version != 1 {
		return ErrBadSnapshot
	}

	restored := make(map[string]*listenerRecords, len(payload.Listeners))
	seenListeners := make(map[string]struct{}, len(payload.Listeners))
	usedIDs := make(map[string]struct{})
	for _, listener := range payload.Listeners {
		if isBlank(listener.Name) {
			return ErrBadSnapshot
		}
		if _, duplicate := seenListeners[listener.Name]; duplicate {
			return ErrBadSnapshot
		}
		seenListeners[listener.Name] = struct{}{}
		records := &listenerRecords{byKey: make(map[TransactionKey]*transactionRecord, len(listener.Transactions))}
		for _, item := range listener.Transactions {
			if !isValidKey(item.Key) || isBlank(item.ID) || item.Pending < 0 || item.Forks < 0 {
				return ErrBadSnapshot
			}
			if _, duplicate := usedIDs[item.ID]; duplicate {
				return ErrBadSnapshot
			}
			if _, duplicate := records.byKey[item.Key]; duplicate {
				return ErrBadSnapshot
			}
			if expectedStage(item.State) == "" || item.Stage != expectedStage(item.State) {
				return ErrBadSnapshot
			}
			if item.Pending > g.limits.MaxPendingResponses {
				return ErrBadSnapshot
			}
			if item.Pending > 0 && item.State != TxCreated && item.State != TxTrying {
				return ErrBadSnapshot
			}
			if item.LastResponseCode != 0 && !validResponseCode(item.LastResponseCode) {
				return ErrBadSnapshot
			}

			finalizedState := item.State == TxConfirmed || item.State == TxCompleted
			if item.Finalized != finalizedState {
				return ErrBadSnapshot
			}
			if item.Finalized {
				if !validResponseCode(item.FinalCode) || item.FinalCode < 200 {
					return ErrBadSnapshot
				}
				if item.State == TxConfirmed && isSuccessFinal(item.FinalCode) {
					return ErrBadSnapshot
				}
				if item.LastResponseCode != item.FinalCode || item.LastResponseBody != item.FinalBody {
					return ErrBadSnapshot
				}
			} else if item.FinalCode != 0 {
				return ErrBadSnapshot
			}

			tx := &transactionRecord{
				id:               item.ID,
				key:              item.Key,
				server:           item.Server,
				state:            item.State,
				stage:            item.Stage,
				createdAt:        item.CreatedAt,
				lastResponseCode: item.LastResponseCode,
				lastResponseBody: item.LastResponseBody,
				pending:          item.Pending,
				forks:            item.Forks,
				finalized:        item.Finalized,
				finalCode:        item.FinalCode,
				finalBody:        item.FinalBody,
				finalTag:         item.FinalTag,
				forkTags:         make(map[string]struct{}, len(item.ForkTags)),
			}
			for _, tag := range item.ForkTags {
				if tag == "" {
					return ErrBadSnapshot
				}
				tx.forkTags[tag] = struct{}{}
			}
			if tx.finalized && tx.finalTag != "" {
				tx.forkTags[tx.finalTag] = struct{}{}
			}
			records.byKey[tx.key] = tx
			records.order = append(records.order, tx)
			if !terminalState(tx.state) {
				records.active++
			}
			usedIDs[tx.id] = struct{}{}
		}
		if records.active > g.limits.MaxTransactions {
			return ErrBadSnapshot
		}
		if len(records.order) > 0 {
			restored[listener.Name] = records
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.listeners = restored
	g.usedIDs = usedIDs
	g.nextID = payload.NextID
	return nil
}
