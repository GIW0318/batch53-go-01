package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// SipTransactionGuard keeps the SIP transactions of every listening address.
type SipTransactionGuard struct {
	limits Limits
}

// NewSipTransactionGuard builds an empty guard with the given limits.
func NewSipTransactionGuard(limits Limits) *SipTransactionGuard {
	return &SipTransactionGuard{limits: limits}
}

// SetNow injects the clock used for transaction creation.
func (g *SipTransactionGuard) SetNow(now time.Time) {
}

// Begin admits one request and reuses an existing transaction for a retransmission.
func (g *SipTransactionGuard) Begin(listener string, spec RequestSpec) (BeginOutcome, error) {
	return BeginOutcome{}, errNotImplemented
}

// Respond applies one provisional or final response.
func (g *SipTransactionGuard) Respond(listener string, spec ResponseSpec) (ResponseOutcome, error) {
	return ResponseOutcome{}, errNotImplemented
}

// Ack applies the acknowledgement of a non-success final response.
func (g *SipTransactionGuard) Ack(listener string, key TransactionKey, toTag string) error {
	return errNotImplemented
}

// Cancel terminates one transaction before its final response.
func (g *SipTransactionGuard) Cancel(listener string, key TransactionKey, reason string) (CancelOutcome, error) {
	return CancelOutcome{}, errNotImplemented
}

// Lookup returns one transaction view by key.
func (g *SipTransactionGuard) Lookup(listener string, key TransactionKey) (TransactionInfo, bool) {
	return TransactionInfo{}, false
}

// PendingResponses reports the provisional responses held by one transaction.
func (g *SipTransactionGuard) PendingResponses(listener string, key TransactionKey) (int, error) {
	return 0, errNotImplemented
}

// List returns the transactions of one listening address in creation order.
func (g *SipTransactionGuard) List(listener string) []TransactionInfo {
	return nil
}

// Reap removes completed and terminated transactions of one listening address.
func (g *SipTransactionGuard) Reap(listener string) int {
	return 0
}

// Stats reports the aggregate guard state.
func (g *SipTransactionGuard) Stats() GuardStats {
	return GuardStats{}
}

// Snapshot serialises the transaction records.
func (g *SipTransactionGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the transaction records from a snapshot payload.
func (g *SipTransactionGuard) Restore(data []byte) error {
	return errNotImplemented
}
