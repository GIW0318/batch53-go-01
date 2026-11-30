package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidArgument   = errors.New("invalid argument")
	ErrInvalidWindow     = errors.New("invalid transfer window")
	ErrWindowClosed      = errors.New("transfer window closed")
	ErrOfferNotFound     = errors.New("offer not found")
	ErrNotWithdrawable   = errors.New("offer cannot be withdrawn")
	ErrNotApproved       = errors.New("offer is not approved")
	ErrDuplicatePlayer   = errors.New("player already holds an active registration")
	ErrRosterFull        = errors.New("club roster limit reached")
	ErrSalaryCapExceeded = errors.New("club salary cap exceeded")
	ErrContractNotFound  = errors.New("contract not found")
	ErrInvalidState      = errors.New("invalid state transition")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// OfferID identifies a transfer offer submitted inside a window.
type OfferID string

// ContractID identifies a registered player contract.
type ContractID string

// Offer states.
const (
	OfferSubmitted  = "submitted"
	OfferApproved   = "approved"
	OfferWithdrawn  = "withdrawn"
	OfferRegistered = "registered"
)

// Contract states.
const (
	ContractRegistered = "registered"
	ContractLoaned     = "loaned"
	ContractExpired    = "expired"
	ContractTerminated = "terminated"
)

// Terms carries the economic terms of an offer. FreeAgent marks a signing that
// does not consume a transfer roster seat.
type Terms struct {
	Salary    int64
	Years     int
	FreeAgent bool
}

// Contract is one registered player contract.
type Contract struct {
	ID        ContractID
	Club      string
	Player    string
	Salary    int64
	Season    string
	Status    string
	LoanID    string
	LoanTo    string
	LoanUntil time.Time
}

// CapState reports the roster and salary occupancy of one club.
type CapState struct {
	Club            string
	Roster          int
	RosterLimit     int
	RemainingSlots  int
	Salary          int64
	SalaryLimit     int64
	RemainingSalary int64
}

// TransferWindow describes the active registration window.
type TransferWindow struct {
	Season string
	Start  time.Time
	End    time.Time
	Open   bool
}

// TransferLedger stores offers, contracts and club occupancy.
type TransferLedger struct {
	rosterLimit int
	salaryLimit int64
}

// NewTransferLedger builds an empty ledger with the given per-club limits.
func NewTransferLedger(rosterLimit int, salaryLimit int64) *TransferLedger {
	return &TransferLedger{rosterLimit: rosterLimit, salaryLimit: salaryLimit}
}

// OpenWindow opens the registration window for a season. A rejected call must
// not replace the window that is already open.
func (l *TransferLedger) OpenWindow(season string, start, end time.Time) error {
	return errNotImplemented
}

// Window reports the configured window. Open is false before the first
// successful OpenWindow call.
func (l *TransferLedger) Window() (TransferWindow, error) {
	return TransferWindow{}, errNotImplemented
}

// Submit records a new offer for a club. It is refused outside the window.
func (l *TransferLedger) Submit(club, player string, terms Terms, now time.Time) (OfferID, error) {
	return "", errNotImplemented
}

// Withdraw removes an offer that has not reached registration yet.
func (l *TransferLedger) Withdraw(offerID string, now time.Time) error {
	return errNotImplemented
}

// Approve marks a submitted offer as reviewed by the given approver.
func (l *TransferLedger) Approve(offerID string, approver string, now time.Time) error {
	return errNotImplemented
}

// Register turns an approved offer into an active contract.
func (l *TransferLedger) Register(offerID string, now time.Time) error {
	return errNotImplemented
}

// Loan sends a registered contract to another club until the given time.
func (l *TransferLedger) Loan(offerID string, toClub string, until time.Time) error {
	return errNotImplemented
}

// Recall ends an active loan early.
func (l *TransferLedger) Recall(loanID string, now time.Time) error {
	return errNotImplemented
}

// Release terminates a contract and frees its roster and salary occupancy.
func (l *TransferLedger) Release(contractID string, now time.Time) error {
	return errNotImplemented
}

// Roster lists the live contracts of a club ordered by player identifier.
func (l *TransferLedger) Roster(club string) ([]Contract, error) {
	return nil, errNotImplemented
}

// Cap reports the roster and salary occupancy of a club.
func (l *TransferLedger) Cap(club string) (CapState, error) {
	return CapState{}, errNotImplemented
}

// Snapshot serialises the window, offers, contracts, loans and limits.
func (l *TransferLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (l *TransferLedger) Restore(data []byte) error {
	return errNotImplemented
}
