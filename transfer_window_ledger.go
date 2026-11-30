package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

type offerRecord struct {
	ID           OfferID
	Season       string
	Club         string
	Player       string
	Terms        Terms
	State        string
	Approver     string
	SubmittedAt  time.Time
	ApprovedAt   time.Time
	RegisteredAt time.Time
	ContractID   ContractID
}

type loanRecord struct {
	ID           string
	ContractID   ContractID
	FromClub     string
	ToClub       string
	Start        time.Time
	Until        time.Time
	Salary       int64
	Active       bool
	TargetSalary int64
	OriginSalary int64
	RecalledAt   time.Time
}

type contractMeta struct {
	FreeAgent bool
	ExpiresAt time.Time
}

// TransferLedger stores offers, contracts and club occupancy.
type TransferLedger struct {
	mu sync.RWMutex

	rosterLimit int
	salaryLimit int64

	window    TransferWindow
	offers    map[OfferID]offerRecord
	contracts map[ContractID]Contract
	meta      map[ContractID]contractMeta
	loans     map[string]loanRecord
	nextID    uint64
	clubMu    *keyedMutex
	playerMu  *keyedMutex
}

type keyedMutexEntry struct {
	mu   sync.Mutex
	refs int
}

type keyedMutex struct {
	mu      sync.Mutex
	entries map[string]*keyedMutexEntry
}

func newKeyedMutex() *keyedMutex {
	return &keyedMutex{entries: make(map[string]*keyedMutexEntry)}
}

func (k *keyedMutex) lock(key string) *keyedMutexEntry {
	k.mu.Lock()
	entry := k.entries[key]
	if entry == nil {
		entry = &keyedMutexEntry{}
		k.entries[key] = entry
	}
	entry.refs++
	k.mu.Unlock()

	entry.mu.Lock()
	return entry
}

func (k *keyedMutex) unlock(key string, entry *keyedMutexEntry) {
	entry.mu.Unlock()

	k.mu.Lock()
	entry.refs--
	if entry.refs == 0 {
		delete(k.entries, key)
	}
	k.mu.Unlock()
}

// NewTransferLedger builds an empty ledger with the given per-club limits.
func NewTransferLedger(rosterLimit int, salaryLimit int64) *TransferLedger {
	return &TransferLedger{
		rosterLimit: rosterLimit,
		salaryLimit: salaryLimit,
		offers:      make(map[OfferID]offerRecord),
		contracts:   make(map[ContractID]Contract),
		meta:        make(map[ContractID]contractMeta),
		loans:       make(map[string]loanRecord),
		clubMu:      newKeyedMutex(),
		playerMu:    newKeyedMutex(),
	}
}

// OpenWindow opens the registration window for a season. A rejected call must
// not replace the window that is already open.
func (l *TransferLedger) OpenWindow(season string, start, end time.Time) error {
	if strings.TrimSpace(season) == "" {
		return ErrInvalidArgument
	}
	if !start.Before(end) {
		return ErrInvalidWindow
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.window = TransferWindow{
		Season: season,
		Start:  start,
		End:    end,
		Open:   true,
	}
	return nil
}

// Window reports the configured window. Open is false before the first
// successful OpenWindow call.
func (l *TransferLedger) Window() (TransferWindow, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.window, nil
}

// Submit records a new offer for a club. It is refused outside the window.
func (l *TransferLedger) Submit(club, player string, terms Terms, now time.Time) (OfferID, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.windowOpenAtLocked(now) && !terms.FreeAgent {
		return "", ErrWindowClosed
	}
	if strings.TrimSpace(club) == "" || strings.TrimSpace(player) == "" ||
		terms.Salary < 0 || terms.Years < 0 {
		return "", ErrInvalidArgument
	}

	id := l.nextOfferIDLocked()
	l.offers[id] = offerRecord{
		ID:          id,
		Season:      l.window.Season,
		Club:        club,
		Player:      player,
		Terms:       terms,
		State:       OfferSubmitted,
		SubmittedAt: now,
	}
	return id, nil
}

// Withdraw removes an offer that has not reached registration yet.
func (l *TransferLedger) Withdraw(offerID string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	id := OfferID(offerID)
	offer, ok := l.offers[id]
	if !ok {
		return ErrOfferNotFound
	}
	if offer.State != OfferSubmitted {
		return ErrNotWithdrawable
	}
	offer.State = OfferWithdrawn
	l.offers[id] = offer
	return nil
}

// Approve marks a submitted offer as reviewed by the given approver.
func (l *TransferLedger) Approve(offerID string, approver string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	id := OfferID(offerID)
	offer, ok := l.offers[id]
	if !ok {
		return ErrOfferNotFound
	}
	if strings.TrimSpace(approver) == "" {
		return ErrInvalidArgument
	}
	if offer.State != OfferSubmitted {
		return ErrInvalidState
	}
	offer.State = OfferApproved
	offer.Approver = approver
	offer.ApprovedAt = now
	l.offers[id] = offer
	return nil
}

// Register turns an approved offer into an active contract.
func (l *TransferLedger) Register(offerID string, now time.Time) error {
	id := OfferID(offerID)

	l.mu.RLock()
	offer, ok := l.offers[id]
	l.mu.RUnlock()
	if !ok {
		return ErrOfferNotFound
	}

	playerEntry := l.playerMu.lock(offer.Player)
	defer l.playerMu.unlock(offer.Player, playerEntry)
	clubEntry := l.clubMu.lock(offer.Club)
	defer l.clubMu.unlock(offer.Club, clubEntry)

	l.mu.Lock()
	defer l.mu.Unlock()

	offer, ok = l.offers[id]
	if !ok {
		return ErrOfferNotFound
	}
	switch offer.State {
	case OfferRegistered:
		return ErrInvalidState
	case OfferWithdrawn, OfferSubmitted:
		return ErrNotApproved
	case OfferApproved:
	default:
		return ErrInvalidState
	}

	for _, contract := range l.contracts {
		if contract.Player == offer.Player &&
			sameSeason(contract.Season, offer.Season) &&
			l.contractLiveAtLocked(contract, now) {
			return ErrDuplicatePlayer
		}
	}

	roster, salary := l.occupancyLocked(offer.Club, now)
	if !offer.Terms.FreeAgent && roster >= l.rosterLimit {
		return ErrRosterFull
	}
	if !salaryFits(l.salaryLimit, salary, offer.Terms.Salary) {
		return ErrSalaryCapExceeded
	}

	contract := Contract{
		ID:     ContractID(id),
		Club:   offer.Club,
		Player: offer.Player,
		Salary: offer.Terms.Salary,
		Season: offer.Season,
		Status: ContractRegistered,
	}
	meta := contractMeta{FreeAgent: offer.Terms.FreeAgent}
	if offer.Terms.Years > 0 {
		meta.ExpiresAt = now.AddDate(offer.Terms.Years, 0, 0)
	}

	l.contracts[contract.ID] = contract
	l.meta[contract.ID] = meta
	offer.State = OfferRegistered
	offer.RegisteredAt = now
	offer.ContractID = contract.ID
	l.offers[id] = offer
	return nil
}

// Loan sends a registered contract to another club until the given time.
func (l *TransferLedger) Loan(offerID string, toClub string, until time.Time) error {
	id := OfferID(offerID)

	l.mu.RLock()
	offer, offerOK := l.offers[id]
	l.mu.RUnlock()
	if !offerOK {
		return ErrOfferNotFound
	}
	if strings.TrimSpace(toClub) == "" {
		return ErrInvalidArgument
	}

	playerEntry := l.playerMu.lock(offer.Player)
	defer l.playerMu.unlock(offer.Player, playerEntry)
	clubEntry := l.clubMu.lock(offer.Club)
	defer l.clubMu.unlock(offer.Club, clubEntry)

	l.mu.Lock()
	defer l.mu.Unlock()

	offer, offerOK = l.offers[id]
	if !offerOK {
		return ErrOfferNotFound
	}
	contract, contractOK := l.contracts[ContractID(id)]
	if !contractOK || offer.State != OfferRegistered {
		return ErrInvalidState
	}
	if contract.Status != ContractRegistered || !l.contractLiveAtLocked(contract, time.Now()) {
		return ErrInvalidState
	}

	start := time.Now()
	if toClub != contract.Club {
		_, targetSalary := l.occupancyLocked(toClub, start)
		if !salaryFits(l.salaryLimit, targetSalary, contract.Salary) {
			return ErrSalaryCapExceeded
		}
	}

	loanID := l.nextLoanIDLocked()
	loan := loanRecord{
		ID:         loanID,
		ContractID: contract.ID,
		FromClub:   contract.Club,
		ToClub:     toClub,
		Start:      start,
		Until:      until,
		Salary:     contract.Salary,
		Active:     true,
	}
	l.loans[loanID] = loan
	contract.Status = ContractLoaned
	contract.LoanID = loanID
	contract.LoanTo = toClub
	contract.LoanUntil = until
	l.contracts[contract.ID] = contract
	return nil
}

// Recall ends an active loan early.
func (l *TransferLedger) Recall(loanID string, now time.Time) error {
	l.mu.RLock()
	loan, ok := l.loans[loanID]
	if !ok {
		l.mu.RUnlock()
		return ErrContractNotFound
	}
	contract, contractOK := l.contracts[loan.ContractID]
	l.mu.RUnlock()
	if !contractOK {
		return ErrContractNotFound
	}

	playerEntry := l.playerMu.lock(contract.Player)
	defer l.playerMu.unlock(contract.Player, playerEntry)
	clubEntry := l.clubMu.lock(contract.Club)
	defer l.clubMu.unlock(contract.Club, clubEntry)

	l.mu.Lock()
	defer l.mu.Unlock()

	loan, ok = l.loans[loanID]
	if !ok {
		return ErrContractNotFound
	}
	contract, contractOK = l.contracts[loan.ContractID]
	if !contractOK {
		return ErrContractNotFound
	}
	if !loan.Active || contract.Status != ContractLoaned || contract.LoanID != loanID ||
		!l.contractLiveAtLocked(contract, now) {
		return ErrInvalidState
	}

	targetSalary := proratedLoanSalary(loan, now)
	originSalary := loan.Salary - targetSalary
	if loan.ToClub != contract.Club {
		_, originOccupancy := l.occupancyLocked(contract.Club, now)
		if !salaryFits(l.salaryLimit, originOccupancy, originSalary) {
			return ErrSalaryCapExceeded
		}
	}
	loan.Active = false
	loan.TargetSalary = targetSalary
	loan.OriginSalary = originSalary
	loan.RecalledAt = now
	l.loans[loanID] = loan

	contract.Status = ContractRegistered
	contract.LoanID = ""
	contract.LoanTo = ""
	contract.LoanUntil = time.Time{}
	l.contracts[contract.ID] = contract
	return nil
}

// Release terminates a contract and frees its roster and salary occupancy.
func (l *TransferLedger) Release(contractID string, now time.Time) error {
	id := ContractID(contractID)

	l.mu.RLock()
	contract, ok := l.contracts[id]
	l.mu.RUnlock()
	if !ok {
		return ErrContractNotFound
	}

	playerEntry := l.playerMu.lock(contract.Player)
	defer l.playerMu.unlock(contract.Player, playerEntry)
	clubEntry := l.clubMu.lock(contract.Club)
	defer l.clubMu.unlock(contract.Club, clubEntry)

	l.mu.Lock()
	defer l.mu.Unlock()

	contract, ok = l.contracts[id]
	if !ok {
		return ErrContractNotFound
	}
	if (contract.Status != ContractRegistered && contract.Status != ContractLoaned) ||
		!l.contractLiveAtLocked(contract, now) {
		return ErrInvalidState
	}

	if contract.LoanID != "" {
		if loan, exists := l.loans[contract.LoanID]; exists && loan.Active {
			loan.Active = false
			loan.RecalledAt = now
			loan.TargetSalary = 0
			loan.OriginSalary = 0
			l.loans[loan.ID] = loan
		}
	}
	contract.Status = ContractTerminated
	contract.LoanID = ""
	contract.LoanTo = ""
	contract.LoanUntil = time.Time{}
	l.contracts[id] = contract
	return nil
}

// Roster lists the live contracts of a club ordered by player identifier.
func (l *TransferLedger) Roster(club string) ([]Contract, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	now := time.Now()
	contracts := make([]Contract, 0)
	for _, contract := range l.contracts {
		if contract.Club == club && l.contractLiveAtLocked(contract, now) {
			contracts = append(contracts, contract)
		}
	}
	sort.Slice(contracts, func(i, j int) bool {
		if contracts[i].Player == contracts[j].Player {
			return contracts[i].ID < contracts[j].ID
		}
		return contracts[i].Player < contracts[j].Player
	})
	return contracts, nil
}

// Cap reports the roster and salary occupancy of a club.
func (l *TransferLedger) Cap(club string) (CapState, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	now := time.Now()
	state := CapState{
		Club:        club,
		RosterLimit: l.rosterLimit,
		SalaryLimit: l.salaryLimit,
	}
	state.Roster, state.Salary = l.occupancyLocked(club, now)
	state.RemainingSlots = l.rosterLimit - state.Roster
	state.RemainingSalary = l.salaryLimit - state.Salary
	return state, nil
}

// Snapshot serialises the window, offers, contracts, loans and limits.
func (l *TransferLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	state := l.snapshotStateLocked()
	rawState, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  snapshotVersion,
		Checksum: snapshotChecksum(rawState),
		State:    rawState,
	}
	return json.Marshal(envelope)
}

// Restore replaces the ledger from a snapshot payload.
func (l *TransferLedger) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.rosterLimit = restored.rosterLimit
	l.salaryLimit = restored.salaryLimit
	l.window = restored.window
	l.offers = restored.offers
	l.contracts = restored.contracts
	l.meta = restored.meta
	l.loans = restored.loans
	l.nextID = restored.nextID
	return nil
}

func (l *TransferLedger) windowOpenAtLocked(at time.Time) bool {
	if !l.window.Open {
		return false
	}
	return !at.Before(l.window.Start) && !at.After(l.window.End)
}

func (l *TransferLedger) nextOfferIDLocked() OfferID {
	for {
		l.nextID++
		id := OfferID(fmt.Sprintf("offer-%d", l.nextID))
		if _, exists := l.offers[id]; !exists {
			return id
		}
	}
}

func (l *TransferLedger) nextLoanIDLocked() string {
	for {
		l.nextID++
		id := fmt.Sprintf("loan-%d", l.nextID)
		if _, exists := l.loans[id]; !exists {
			return id
		}
	}
}

func (l *TransferLedger) contractLiveAtLocked(contract Contract, at time.Time) bool {
	if contract.Status != ContractRegistered && contract.Status != ContractLoaned {
		return false
	}
	expiresAt := l.meta[contract.ID].ExpiresAt
	return expiresAt.IsZero() || at.Before(expiresAt)
}

func (l *TransferLedger) occupancyLocked(club string, at time.Time) (int, int64) {
	roster := 0
	var salary int64

	activeLoans := make(map[ContractID]loanRecord)
	settledLoans := make(map[ContractID]loanRecord)
	for _, loan := range l.loans {
		if loan.Active {
			activeLoans[loan.ContractID] = loan
			continue
		}
		if loan.RecalledAt.IsZero() {
			continue
		}
		current, exists := settledLoans[loan.ContractID]
		if !exists || loan.RecalledAt.After(current.RecalledAt) {
			settledLoans[loan.ContractID] = loan
		}
	}

	for _, contract := range l.contracts {
		if !l.contractLiveAtLocked(contract, at) {
			continue
		}
		if contract.Club == club && !l.meta[contract.ID].FreeAgent {
			roster++
		}

		if loan, exists := activeLoans[contract.ID]; exists {
			if loan.ToClub == club {
				salary += contract.Salary
			}
			continue
		}

		if loan, exists := settledLoans[contract.ID]; exists {
			if loan.ToClub == club {
				salary += loan.TargetSalary
			}
			if contract.Club == club {
				salary += contract.Salary - loan.TargetSalary
			}
			continue
		}

		if contract.Club == club {
			salary += contract.Salary
		}
	}
	return roster, salary
}

func proratedLoanSalary(loan loanRecord, now time.Time) int64 {
	if loan.Salary <= 0 || now.Before(loan.Start) {
		return 0
	}
	total := loan.Until.Sub(loan.Start)
	if total <= 0 {
		return 0
	}
	elapsed := now.Sub(loan.Start)
	if elapsed >= total {
		return loan.Salary
	}

	totalDays := int64(math.Ceil(total.Hours() / 24))
	elapsedDays := int64(elapsed.Hours() / 24)
	if totalDays <= 0 || elapsedDays <= 0 {
		return 0
	}
	if elapsedDays >= totalDays {
		return loan.Salary
	}
	target := (loan.Salary/totalDays)*elapsedDays +
		((loan.Salary%totalDays)*elapsedDays)/totalDays
	if target > loan.Salary {
		return loan.Salary
	}
	return target
}

func salaryFits(limit, current, addition int64) bool {
	if current < 0 || addition < 0 || current > limit {
		return false
	}
	return addition <= limit-current
}

const (
	snapshotFormat  = "gsb.transfer-window-ledger"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type ledgerSnapshot struct {
	RosterLimit int                `json:"roster_limit"`
	SalaryLimit int64              `json:"salary_limit"`
	Window      TransferWindow     `json:"window"`
	Offers      []offerSnapshot    `json:"offers"`
	Contracts   []contractSnapshot `json:"contracts"`
	Loans       []loanSnapshot     `json:"loans"`
	NextID      uint64             `json:"next_id"`
}

type offerSnapshot struct {
	ID           OfferID   `json:"id"`
	Season       string    `json:"season,omitempty"`
	Club         string    `json:"club"`
	Player       string    `json:"player"`
	Terms        Terms     `json:"terms"`
	State        string    `json:"state"`
	Approver     string    `json:"approver,omitempty"`
	SubmittedAt  time.Time `json:"submitted_at"`
	ApprovedAt   time.Time `json:"approved_at,omitempty"`
	RegisteredAt time.Time `json:"registered_at,omitempty"`
	ContractID   string    `json:"contract_id,omitempty"`
}

type contractSnapshot struct {
	ID        ContractID `json:"id"`
	Club      string     `json:"club"`
	Player    string     `json:"player"`
	Salary    int64      `json:"salary"`
	Season    string     `json:"season"`
	Status    string     `json:"status"`
	LoanID    string     `json:"loan_id,omitempty"`
	LoanTo    string     `json:"loan_to,omitempty"`
	LoanUntil time.Time  `json:"loan_until,omitempty"`
	FreeAgent bool       `json:"free_agent,omitempty"`
	ExpiresAt time.Time  `json:"expires_at,omitempty"`
}

type loanSnapshot struct {
	ID           string     `json:"id"`
	ContractID   ContractID `json:"contract_id"`
	FromClub     string     `json:"from_club"`
	ToClub       string     `json:"to_club"`
	Start        time.Time  `json:"start"`
	Until        time.Time  `json:"until"`
	Salary       int64      `json:"salary"`
	Active       bool       `json:"active"`
	TargetSalary int64      `json:"target_salary,omitempty"`
	OriginSalary int64      `json:"origin_salary,omitempty"`
	RecalledAt   time.Time  `json:"recalled_at,omitempty"`
}

func (l *TransferLedger) snapshotStateLocked() ledgerSnapshot {
	state := ledgerSnapshot{
		RosterLimit: l.rosterLimit,
		SalaryLimit: l.salaryLimit,
		Window:      l.window,
		NextID:      l.nextID,
	}

	offerIDs := make([]string, 0, len(l.offers))
	for id := range l.offers {
		offerIDs = append(offerIDs, string(id))
	}
	sort.Strings(offerIDs)
	for _, rawID := range offerIDs {
		offer := l.offers[OfferID(rawID)]
		state.Offers = append(state.Offers, offerSnapshot{
			ID:           offer.ID,
			Season:       offer.Season,
			Club:         offer.Club,
			Player:       offer.Player,
			Terms:        offer.Terms,
			State:        offer.State,
			Approver:     offer.Approver,
			SubmittedAt:  offer.SubmittedAt,
			ApprovedAt:   offer.ApprovedAt,
			RegisteredAt: offer.RegisteredAt,
			ContractID:   string(offer.ContractID),
		})
	}

	contractIDs := make([]string, 0, len(l.contracts))
	for id := range l.contracts {
		contractIDs = append(contractIDs, string(id))
	}
	sort.Strings(contractIDs)
	for _, rawID := range contractIDs {
		contract := l.contracts[ContractID(rawID)]
		meta := l.meta[contract.ID]
		state.Contracts = append(state.Contracts, contractSnapshot{
			ID:        contract.ID,
			Club:      contract.Club,
			Player:    contract.Player,
			Salary:    contract.Salary,
			Season:    contract.Season,
			Status:    contract.Status,
			LoanID:    contract.LoanID,
			LoanTo:    contract.LoanTo,
			LoanUntil: contract.LoanUntil,
			FreeAgent: meta.FreeAgent,
			ExpiresAt: meta.ExpiresAt,
		})
	}

	loanIDs := make([]string, 0, len(l.loans))
	for id := range l.loans {
		loanIDs = append(loanIDs, id)
	}
	sort.Strings(loanIDs)
	for _, id := range loanIDs {
		loan := l.loans[id]
		state.Loans = append(state.Loans, loanSnapshot{
			ID:           loan.ID,
			ContractID:   loan.ContractID,
			FromClub:     loan.FromClub,
			ToClub:       loan.ToClub,
			Start:        loan.Start,
			Until:        loan.Until,
			Salary:       loan.Salary,
			Active:       loan.Active,
			TargetSalary: loan.TargetSalary,
			OriginSalary: loan.OriginSalary,
			RecalledAt:   loan.RecalledAt,
		})
	}
	return state
}

func decodeSnapshot(data []byte) (*TransferLedger, error) {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if envelope.Format != snapshotFormat ||
		envelope.Version != snapshotVersion ||
		len(envelope.State) == 0 ||
		bytes.Equal(bytes.TrimSpace(envelope.State), []byte("null")) ||
		envelope.Checksum != snapshotChecksum(envelope.State) {
		return nil, ErrBadSnapshot
	}

	var state ledgerSnapshot
	decoder := json.NewDecoder(bytes.NewReader(envelope.State))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, ErrBadSnapshot
	}
	return ledgerFromSnapshot(state)
}

func snapshotChecksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ledgerFromSnapshot(state ledgerSnapshot) (*TransferLedger, error) {
	if state.RosterLimit < 0 || state.SalaryLimit < 0 {
		return nil, ErrBadSnapshot
	}
	if state.Window.Open {
		if strings.TrimSpace(state.Window.Season) == "" ||
			!state.Window.Start.Before(state.Window.End) {
			return nil, ErrBadSnapshot
		}
	}

	l := NewTransferLedger(state.RosterLimit, state.SalaryLimit)
	l.window = state.Window
	l.nextID = state.NextID

	for _, snapshot := range state.Offers {
		if snapshot.ID == "" ||
			strings.TrimSpace(snapshot.Club) == "" ||
			strings.TrimSpace(snapshot.Player) == "" ||
			snapshot.Terms.Salary < 0 ||
			snapshot.Terms.Years < 0 ||
			!validOfferState(snapshot.State) {
			return nil, ErrBadSnapshot
		}
		if _, exists := l.offers[snapshot.ID]; exists {
			return nil, ErrBadSnapshot
		}
		l.offers[snapshot.ID] = offerRecord{
			ID:           snapshot.ID,
			Season:       snapshot.Season,
			Club:         snapshot.Club,
			Player:       snapshot.Player,
			Terms:        snapshot.Terms,
			State:        snapshot.State,
			Approver:     snapshot.Approver,
			SubmittedAt:  snapshot.SubmittedAt,
			ApprovedAt:   snapshot.ApprovedAt,
			RegisteredAt: snapshot.RegisteredAt,
			ContractID:   ContractID(snapshot.ContractID),
		}
	}

	for _, snapshot := range state.Contracts {
		if snapshot.ID == "" ||
			strings.TrimSpace(snapshot.Club) == "" ||
			strings.TrimSpace(snapshot.Player) == "" ||
			snapshot.Salary < 0 ||
			!validContractState(snapshot.Status) {
			return nil, ErrBadSnapshot
		}
		if _, exists := l.contracts[snapshot.ID]; exists {
			return nil, ErrBadSnapshot
		}
		l.contracts[snapshot.ID] = Contract{
			ID:        snapshot.ID,
			Club:      snapshot.Club,
			Player:    snapshot.Player,
			Salary:    snapshot.Salary,
			Season:    snapshot.Season,
			Status:    snapshot.Status,
			LoanID:    snapshot.LoanID,
			LoanTo:    snapshot.LoanTo,
			LoanUntil: snapshot.LoanUntil,
		}
		l.meta[snapshot.ID] = contractMeta{
			FreeAgent: snapshot.FreeAgent,
			ExpiresAt: snapshot.ExpiresAt,
		}
	}

	for _, snapshot := range state.Loans {
		if snapshot.ID == "" ||
			snapshot.ContractID == "" ||
			strings.TrimSpace(snapshot.FromClub) == "" ||
			strings.TrimSpace(snapshot.ToClub) == "" ||
			snapshot.Salary < 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := l.loans[snapshot.ID]; exists {
			return nil, ErrBadSnapshot
		}
		contract, exists := l.contracts[snapshot.ContractID]
		if !exists && snapshot.Active {
			return nil, ErrBadSnapshot
		}
		if snapshot.Active &&
			(contract.Status != ContractLoaned || contract.LoanID != snapshot.ID) {
			return nil, ErrBadSnapshot
		}
		l.loans[snapshot.ID] = loanRecord{
			ID:           snapshot.ID,
			ContractID:   snapshot.ContractID,
			FromClub:     snapshot.FromClub,
			ToClub:       snapshot.ToClub,
			Start:        snapshot.Start,
			Until:        snapshot.Until,
			Salary:       snapshot.Salary,
			Active:       snapshot.Active,
			TargetSalary: snapshot.TargetSalary,
			OriginSalary: snapshot.OriginSalary,
			RecalledAt:   snapshot.RecalledAt,
		}
	}

	for _, offer := range l.offers {
		if offer.State != OfferRegistered {
			continue
		}
		if offer.ContractID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := l.contracts[offer.ContractID]; !exists {
			return nil, ErrBadSnapshot
		}
	}
	for _, contract := range l.contracts {
		if contract.Status != ContractLoaned {
			continue
		}
		loan, exists := l.loans[contract.LoanID]
		if !exists || !loan.Active || loan.ContractID != contract.ID {
			return nil, ErrBadSnapshot
		}
	}

	now := time.Now()
	liveContracts := make([]Contract, 0)
	for _, contract := range l.contracts {
		if !l.contractLiveAtLocked(contract, now) {
			continue
		}
		for _, existing := range liveContracts {
			if existing.Player == contract.Player &&
				sameSeason(existing.Season, contract.Season) {
				return nil, ErrBadSnapshot
			}
		}
		liveContracts = append(liveContracts, contract)
	}

	clubs := make(map[string]struct{})
	for _, contract := range l.contracts {
		clubs[contract.Club] = struct{}{}
	}
	for _, loan := range l.loans {
		clubs[loan.FromClub] = struct{}{}
		clubs[loan.ToClub] = struct{}{}
	}
	for club := range clubs {
		roster, salary := l.occupancyLocked(club, now)
		if roster > l.rosterLimit || salary > l.salaryLimit {
			return nil, ErrBadSnapshot
		}
	}
	return l, nil
}

func sameSeason(a, b string) bool {
	return a == b || a == "" || b == ""
}

func validOfferState(state string) bool {
	switch state {
	case OfferSubmitted, OfferApproved, OfferWithdrawn, OfferRegistered:
		return true
	default:
		return false
	}
}

func validContractState(state string) bool {
	switch state {
	case ContractRegistered, ContractLoaned, ContractExpired, ContractTerminated:
		return true
	default:
		return false
	}
}
