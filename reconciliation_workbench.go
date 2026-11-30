package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	ErrInvalidPeriod     = errors.New("invalid period")
	ErrPeriodExists      = errors.New("period already open")
	ErrUnknownPeriod     = errors.New("unknown period")
	ErrPeriodClosed      = errors.New("period is closed")
	ErrBatchOutOfOrder   = errors.New("batch sequence out of order")
	ErrInvalidSide       = errors.New("invalid side")
	ErrUnknownCase       = errors.New("unknown case")
	ErrInvalidOwner      = errors.New("invalid owner")
	ErrReasonRequired    = errors.New("exemption reason required")
	ErrReasonTooLong     = errors.New("exemption reason too long")
	ErrInvalidTransition = errors.New("invalid case transition")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Side identifies one side of the reconciliation.
type Side int

const (
	SideLeft Side = iota
	SideRight
)

// PeriodStatus is the lifecycle state of an accounting period.
type PeriodStatus string

const (
	PeriodOpen   PeriodStatus = "open"
	PeriodClosed PeriodStatus = "closed"
)

// CaseStatus is the lifecycle state of a discrepancy case.
type CaseStatus string

const (
	CasePending  CaseStatus = "pending"
	CaseHandling CaseStatus = "handling"
	CaseExempt   CaseStatus = "exempt"
	CaseClosed   CaseStatus = "closed"
)

// Record is one line of a side ledger.
type Record struct {
	Key      string
	Amount   int64
	Currency string
}

// WorkbenchConfig bounds the workbench resources and defines tolerances.
type WorkbenchConfig struct {
	MaxCases           int
	MaxRecordsPerBatch int
	MaxExemptReasonLen int
	Tolerance          map[string]int64
}

// ImportResult reports what one imported batch contributed.
type ImportResult struct {
	Period     string
	Side       Side
	Batch      int
	Accepted   int
	Duplicates int
}

// MatchResult reports the outcome of one matching run.
type MatchResult struct {
	Period       string
	Union        int
	Matched      int
	Cases        int
	RetainedDiff int64
}

// Case is one discrepancy under investigation.
type Case struct {
	ID           string
	Period       string
	Key          string
	Currency     string
	LeftAmount   int64
	RightAmount  int64
	Diff         int64
	Status       CaseStatus
	Owner        string
	Note         string
	ExemptReason string
}

// Summary aggregates one period.
type Summary struct {
	Period      string
	Status      PeriodStatus
	LeftKeys    int
	RightKeys   int
	Matched     int
	OpenCases   int
	Exempt      int
	Closed      int
	PendingLate int
}

type ledgerEntry struct {
	Amount   int64
	Currency string
	Count    int
}

type matchOutcome struct {
	Matched      bool
	RetainedDiff int64
	CaseID       string
}

type pendingEntry struct {
	Side     Side
	Key      string
	Amount   int64
	Currency string
}

type periodState struct {
	Name      string
	Status    PeriodStatus
	Left      map[string]*ledgerEntry
	Right     map[string]*ledgerEntry
	LastBatch [2]int
	HasBatch  [2]bool
	CaseIDs   []string
	CaseByKey map[string]string
	LastRun   MatchResult
	Outcomes  map[string]matchOutcome
	Runs      int
}

const batchJoinWindow = time.Millisecond

type batchRequest struct {
	batch int
}

type batchCoordinator struct {
	mu         sync.Mutex
	cond       *sync.Cond
	queues     map[string][]*batchRequest
	processing map[string]bool
}

func newBatchCoordinator() *batchCoordinator {
	c := &batchCoordinator{
		queues:     make(map[string][]*batchRequest),
		processing: make(map[string]bool),
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *batchCoordinator) enter(key string, batch int) *batchRequest {
	req := &batchRequest{batch: batch}

	c.mu.Lock()
	c.queues[key] = append(c.queues[key], req)
	c.cond.Broadcast()
	c.mu.Unlock()

	time.Sleep(batchJoinWindow)

	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		if c.processing[key] {
			c.cond.Wait()
			continue
		}

		queue := c.queues[key]
		next := -1
		for i, queued := range queue {
			if next == -1 || queued.batch < queue[next].batch {
				next = i
			}
		}
		if next >= 0 && queue[next] == req {
			c.queues[key] = append(queue[:next], queue[next+1:]...)
			c.processing[key] = true
			return req
		}
		c.cond.Wait()
	}
}

func (c *batchCoordinator) leave(key string) {
	c.mu.Lock()
	c.processing[key] = false
	c.cond.Broadcast()
	c.mu.Unlock()
}

// ReconciliationWorkbench compares both sides of an accounting period.
type ReconciliationWorkbench struct {
	mu         sync.RWMutex
	cfg        WorkbenchConfig
	periods    map[string]*periodState
	cases      map[string]*Case
	nextCaseID int
	pending    map[string][]pendingEntry
	coord      *batchCoordinator
}

// NewReconciliationWorkbench builds an empty workbench.
func NewReconciliationWorkbench(cfg WorkbenchConfig) *ReconciliationWorkbench {
	return &ReconciliationWorkbench{
		cfg:        normalizeConfig(cfg),
		periods:    make(map[string]*periodState),
		cases:      make(map[string]*Case),
		nextCaseID: 1,
		pending:    make(map[string][]pendingEntry),
		coord:      newBatchCoordinator(),
	}
}

// OpenPeriod creates an open accounting period.
func (w *ReconciliationWorkbench) OpenPeriod(period string) error {
	name := strings.TrimSpace(period)
	if name == "" {
		return ErrInvalidPeriod
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.ensureLocked()
	if _, ok := w.periods[name]; ok {
		return ErrPeriodExists
	}
	w.periods[name] = newPeriodState(name)
	return nil
}

// Import appends one side batch to a period.
func (w *ReconciliationWorkbench) Import(period string, side Side, batch int, records []Record) (ImportResult, error) {
	if side != SideLeft && side != SideRight {
		return ImportResult{}, ErrInvalidSide
	}

	name := strings.TrimSpace(period)
	queueKey := strconv.Itoa(int(side)) + "\x00" + name
	coordinator := w.ensureCoordinator()
	coordinator.enter(queueKey, batch)
	defer coordinator.leave(queueKey)

	w.mu.Lock()
	defer w.mu.Unlock()
	w.ensureLocked()

	ps, ok := w.periods[name]
	if !ok {
		return ImportResult{}, ErrUnknownPeriod
	}
	if w.cfg.MaxRecordsPerBatch > 0 && len(records) > w.cfg.MaxRecordsPerBatch {
		return ImportResult{}, ErrLimitExceeded
	}
	if ps.Status == PeriodClosed {
		target := w.nextPeriodLocked(name)
		for _, record := range records {
			w.pending[target] = append(w.pending[target], pendingEntry{
				Side:     side,
				Key:      record.Key,
				Amount:   record.Amount,
				Currency: record.Currency,
			})
		}
		return ImportResult{}, ErrPeriodClosed
	}
	if batch <= 0 || (ps.HasBatch[side] && batch <= ps.LastBatch[side]) {
		return ImportResult{}, ErrBatchOutOfOrder
	}

	ledger := ps.Left
	if side == SideRight {
		ledger = ps.Right
	}
	result := ImportResult{Period: name, Side: side, Batch: batch}
	result.Accepted, result.Duplicates = mergeIntoLedger(ledger, records)
	ps.LastBatch[side] = batch
	ps.HasBatch[side] = true
	return result, nil
}

// Match runs the comparison for a period and opens cases for differences.
func (w *ReconciliationWorkbench) Match(period string) (MatchResult, error) {
	name := strings.TrimSpace(period)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.matchLocked(name)
}

// ListCases lists the cases of a period with the requested status.
func (w *ReconciliationWorkbench) ListCases(period string, status CaseStatus) []Case {
	name := strings.TrimSpace(period)
	w.mu.RLock()
	defer w.mu.RUnlock()

	ps, ok := w.periods[name]
	if !ok || (status != "" && !validCaseStatus(status)) {
		return nil
	}

	var cases []Case
	for _, id := range ps.CaseIDs {
		c, exists := w.cases[id]
		if !exists || (status != "" && c.Status != status) {
			continue
		}
		cases = append(cases, *c)
	}
	return cases
}

// GetCase returns one case by identifier.
func (w *ReconciliationWorkbench) GetCase(caseID string) (Case, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	c, ok := w.cases[caseID]
	if !ok {
		return Case{}, false
	}
	return *c, true
}

// Assign hands a pending case to an owner.
func (w *ReconciliationWorkbench) Assign(caseID, owner string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	c, ok := w.cases[caseID]
	if !ok {
		return ErrUnknownCase
	}
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return ErrInvalidOwner
	}
	switch c.Status {
	case CasePending:
		c.Status = CaseHandling
	case CaseHandling:
	default:
		return ErrInvalidTransition
	}
	c.Owner = owner
	return nil
}

// Annotate appends a note to a case.
func (w *ReconciliationWorkbench) Annotate(caseID, note string) error {
	note = strings.TrimSpace(note)
	w.mu.Lock()
	defer w.mu.Unlock()
	c, ok := w.cases[caseID]
	if !ok {
		return ErrUnknownCase
	}
	if note == "" {
		return nil
	}
	if c.Note == "" {
		c.Note = note
	} else {
		c.Note += "\n" + note
	}
	return nil
}

// Exempt closes a case as accepted with a written reason.
func (w *ReconciliationWorkbench) Exempt(caseID, reason string) error {
	reason = strings.TrimSpace(reason)
	w.mu.Lock()
	defer w.mu.Unlock()
	c, ok := w.cases[caseID]
	if !ok {
		return ErrUnknownCase
	}
	if reason == "" {
		return ErrReasonRequired
	}
	if w.cfg.MaxExemptReasonLen > 0 && utf8.RuneCountInString(reason) > w.cfg.MaxExemptReasonLen {
		return ErrReasonTooLong
	}
	if c.Status != CasePending && c.Status != CaseHandling {
		return ErrInvalidTransition
	}
	c.Status = CaseExempt
	c.ExemptReason = reason
	return nil
}

// CloseCase closes a case that is already being handled.
func (w *ReconciliationWorkbench) CloseCase(caseID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	c, ok := w.cases[caseID]
	if !ok {
		return ErrUnknownCase
	}
	if c.Status != CaseHandling {
		return ErrInvalidTransition
	}
	c.Status = CaseClosed
	return nil
}

// Rerun repeats matching for a period without reopening settled keys.
func (w *ReconciliationWorkbench) Rerun(period string) (MatchResult, error) {
	name := strings.TrimSpace(period)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.matchLocked(name)
}

// ClosePeriod freezes a period against further imports.
func (w *ReconciliationWorkbench) ClosePeriod(period string) error {
	name := strings.TrimSpace(period)
	w.mu.Lock()
	defer w.mu.Unlock()
	ps, ok := w.periods[name]
	if !ok {
		return ErrUnknownPeriod
	}
	ps.Status = PeriodClosed
	return nil
}

// Summary aggregates the period counters.
func (w *ReconciliationWorkbench) Summary(period string) (Summary, error) {
	name := strings.TrimSpace(period)
	w.mu.RLock()
	defer w.mu.RUnlock()
	ps, ok := w.periods[name]
	if !ok {
		return Summary{}, ErrUnknownPeriod
	}

	summary := Summary{
		Period:      name,
		Status:      ps.Status,
		LeftKeys:    len(ps.Left),
		RightKeys:   len(ps.Right),
		Matched:     ps.LastRun.Matched,
		PendingLate: len(w.pending[name]),
	}
	for _, id := range ps.CaseIDs {
		c, exists := w.cases[id]
		if !exists {
			continue
		}
		switch c.Status {
		case CasePending, CaseHandling:
			summary.OpenCases++
		case CaseExempt:
			summary.Exempt++
		case CaseClosed:
			summary.Closed++
		}
	}
	return summary, nil
}

// Pending reports the staged late arrivals waiting for a period.
func (w *ReconciliationWorkbench) Pending(period string) int {
	name := strings.TrimSpace(period)
	w.mu.RLock()
	defer w.mu.RUnlock()
	return len(w.pending[name])
}

// Snapshot serialises periods, runs, cases and tolerances.
func (w *ReconciliationWorkbench) Snapshot() ([]byte, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	nextCaseID := w.nextCaseID
	if nextCaseID <= 0 {
		nextCaseID = 1
	}
	data := snapshotData{
		Version:    snapshotVersion,
		Config:     snapshotConfigFrom(w.cfg),
		NextCaseID: nextCaseID,
		Pending:    make(map[string][]snapshotPending, len(w.pending)),
	}

	periodNames := make([]string, 0, len(w.periods))
	for name := range w.periods {
		periodNames = append(periodNames, name)
	}
	sort.Strings(periodNames)
	for _, name := range periodNames {
		data.Periods = append(data.Periods, snapshotPeriodFrom(w.periods[name]))
	}

	caseIDs := make([]string, 0, len(w.cases))
	for id := range w.cases {
		caseIDs = append(caseIDs, id)
	}
	sort.Strings(caseIDs)
	for _, id := range caseIDs {
		data.Cases = append(data.Cases, snapshotCaseFrom(*w.cases[id]))
	}

	for name, entries := range w.pending {
		for _, entry := range entries {
			data.Pending[name] = append(data.Pending[name], snapshotPendingFrom(entry))
		}
	}

	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	return encoded, nil
}

// Restore replaces the workbench state from a snapshot payload.
func (w *ReconciliationWorkbench) Restore(data []byte) error {
	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version", ErrBadSnapshot)
	}

	restored := NewReconciliationWorkbench(normalizeConfig(snapshot.Config.toConfig()))
	restored.nextCaseID = snapshot.NextCaseID
	if restored.nextCaseID <= 0 {
		return fmt.Errorf("%w: invalid case sequence", ErrBadSnapshot)
	}

	for _, period := range snapshot.Periods {
		name := strings.TrimSpace(period.Name)
		if name == "" || name != period.Name {
			return fmt.Errorf("%w: invalid period name", ErrBadSnapshot)
		}
		if _, exists := restored.periods[name]; exists {
			return fmt.Errorf("%w: duplicate period", ErrBadSnapshot)
		}
		if !validPeriodStatus(period.Status) {
			return fmt.Errorf("%w: invalid period status", ErrBadSnapshot)
		}
		ps := newPeriodState(name)
		ps.Status = period.Status
		ps.LastBatch = [2]int{period.LeftBatch, period.RightBatch}
		ps.HasBatch = [2]bool{period.LeftBatchSet, period.RightBatchSet}
		ps.CaseIDs = append([]string(nil), period.CaseIDs...)
		ps.LastRun = period.Run.Result
		ps.Runs = period.Run.Runs
		if ps.Runs < 0 {
			return fmt.Errorf("%w: invalid run count", ErrBadSnapshot)
		}
		if err := restoreLedger(ps.Left, period.Left); err != nil {
			return err
		}
		if err := restoreLedger(ps.Right, period.Right); err != nil {
			return err
		}
		for _, outcome := range period.Run.Outcomes {
			if _, exists := ps.Outcomes[outcome.Key]; exists {
				return fmt.Errorf("%w: duplicate run outcome", ErrBadSnapshot)
			}
			ps.Outcomes[outcome.Key] = matchOutcome{
				Matched:      outcome.Matched,
				RetainedDiff: outcome.RetainedDiff,
				CaseID:       outcome.CaseID,
			}
		}
		restored.periods[name] = ps
	}

	for _, saved := range snapshot.Cases {
		if saved.ID == "" {
			return fmt.Errorf("%w: empty case id", ErrBadSnapshot)
		}
		if _, exists := restored.cases[saved.ID]; exists {
			return fmt.Errorf("%w: duplicate case id", ErrBadSnapshot)
		}
		if !validCaseStatus(saved.Status) {
			return fmt.Errorf("%w: invalid case status", ErrBadSnapshot)
		}
		if _, exists := restored.periods[saved.Period]; !exists {
			return fmt.Errorf("%w: case refers to unknown period", ErrBadSnapshot)
		}
		c := &Case{
			ID:           saved.ID,
			Period:       saved.Period,
			Key:          saved.Key,
			Currency:     saved.Currency,
			LeftAmount:   saved.LeftAmount,
			RightAmount:  saved.RightAmount,
			Diff:         saved.Diff,
			Status:       saved.Status,
			Owner:        saved.Owner,
			Note:         saved.Note,
			ExemptReason: saved.ExemptReason,
		}
		restored.cases[c.ID] = c
	}

	seenCases := make(map[string]bool, len(restored.cases))
	for _, period := range snapshot.Periods {
		ps := restored.periods[period.Name]
		seenInPeriod := make(map[string]bool, len(period.CaseIDs))
		for _, id := range period.CaseIDs {
			if seenInPeriod[id] {
				return fmt.Errorf("%w: duplicate case in period", ErrBadSnapshot)
			}
			seenInPeriod[id] = true
			c, exists := restored.cases[id]
			if !exists || c.Period != period.Name {
				return fmt.Errorf("%w: invalid case reference", ErrBadSnapshot)
			}
			seenCases[id] = true
			ps.CaseByKey[c.Key] = id
		}
		for _, outcome := range period.Run.Outcomes {
			if outcome.CaseID == "" {
				continue
			}
			c, exists := restored.cases[outcome.CaseID]
			if !exists || c.Period != period.Name {
				return fmt.Errorf("%w: invalid run case reference", ErrBadSnapshot)
			}
		}
	}
	if len(seenCases) != len(restored.cases) {
		return fmt.Errorf("%w: unreferenced case", ErrBadSnapshot)
	}

	for _, saved := range snapshot.Cases {
		if sequence, ok := parseCaseID(saved.ID); ok && sequence >= restored.nextCaseID {
			return fmt.Errorf("%w: case sequence does not advance", ErrBadSnapshot)
		}
	}

	for name, entries := range snapshot.Pending {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name {
			return fmt.Errorf("%w: invalid pending period", ErrBadSnapshot)
		}
		for _, entry := range entries {
			if entry.Side != SideLeft && entry.Side != SideRight {
				return fmt.Errorf("%w: invalid pending side", ErrBadSnapshot)
			}
			restored.pending[name] = append(restored.pending[name], pendingEntry{
				Side:     entry.Side,
				Key:      entry.Key,
				Amount:   entry.Amount,
				Currency: entry.Currency,
			})
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg = restored.cfg
	w.periods = restored.periods
	w.cases = restored.cases
	w.nextCaseID = restored.nextCaseID
	w.pending = restored.pending
	if w.coord == nil {
		w.coord = newBatchCoordinator()
	}
	return nil
}

func (w *ReconciliationWorkbench) ensureCoordinator() *batchCoordinator {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ensureLocked()
	return w.coord
}

func (w *ReconciliationWorkbench) ensureLocked() {
	if w.periods == nil {
		w.periods = make(map[string]*periodState)
	}
	if w.cases == nil {
		w.cases = make(map[string]*Case)
	}
	if w.pending == nil {
		w.pending = make(map[string][]pendingEntry)
	}
	if w.nextCaseID <= 0 {
		w.nextCaseID = 1
	}
	if w.coord == nil {
		w.coord = newBatchCoordinator()
	}
}

func (w *ReconciliationWorkbench) matchLocked(name string) (MatchResult, error) {
	w.ensureLocked()
	ps, ok := w.periods[name]
	if !ok {
		return MatchResult{}, ErrUnknownPeriod
	}
	leftLedger := ps.Left
	rightLedger := ps.Right
	pendingEntries := w.pending[name]
	if len(pendingEntries) > 0 {
		leftLedger = cloneLedger(ps.Left)
		rightLedger = cloneLedger(ps.Right)
		for _, entry := range pendingEntries {
			ledger := leftLedger
			if entry.Side == SideRight {
				ledger = rightLedger
			}
			mergeIntoLedger(ledger, []Record{{Key: entry.Key, Amount: entry.Amount, Currency: entry.Currency}})
		}
	}

	keys := make([]string, 0, len(leftLedger)+len(rightLedger))
	seen := make(map[string]bool, len(leftLedger)+len(rightLedger))
	for key := range leftLedger {
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	for key := range rightLedger {
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)

	type plannedCase struct {
		key         string
		currency    string
		leftAmount  int64
		rightAmount int64
		diff        int64
	}
	type plannedUpdate struct {
		caseID      string
		currency    string
		leftAmount  int64
		rightAmount int64
		diff        int64
	}

	result := MatchResult{Period: name, Union: len(keys)}
	outcomes := make(map[string]matchOutcome, len(keys))
	newCases := make([]plannedCase, 0)
	caseUpdates := make([]plannedUpdate, 0)
	for _, key := range keys {
		left := leftLedger[key]
		right := rightLedger[key]
		leftAmount, rightAmount, currency := comparisonAmounts(left, right)
		diff := leftAmount - rightAmount
		absolute := absInt64(diff)

		if absolute <= w.toleranceFor(left, right) {
			result.Matched++
			result.RetainedDiff += absolute
			outcomes[key] = matchOutcome{Matched: true, RetainedDiff: absolute}
			continue
		}

		result.Cases++
		caseID := ps.CaseByKey[key]
		if caseID == "" {
			newCases = append(newCases, plannedCase{
				key:         key,
				currency:    currency,
				leftAmount:  leftAmount,
				rightAmount: rightAmount,
				diff:        diff,
			})
		} else if existing, exists := w.cases[caseID]; exists && (existing.Status == CasePending || existing.Status == CaseHandling) {
			caseUpdates = append(caseUpdates, plannedUpdate{
				caseID:      caseID,
				currency:    currency,
				leftAmount:  leftAmount,
				rightAmount: rightAmount,
				diff:        diff,
			})
		}
		outcomes[key] = matchOutcome{CaseID: caseID}
	}

	if w.cfg.MaxCases > 0 && len(ps.CaseIDs)+len(newCases) > w.cfg.MaxCases {
		return MatchResult{}, ErrLimitExceeded
	}
	if len(pendingEntries) > 0 {
		ps.Left = leftLedger
		ps.Right = rightLedger
		delete(w.pending, name)
	}

	for _, update := range caseUpdates {
		existing := w.cases[update.caseID]
		existing.Currency = update.currency
		existing.LeftAmount = update.leftAmount
		existing.RightAmount = update.rightAmount
		existing.Diff = update.diff
	}

	for _, planned := range newCases {
		caseID := w.newCaseIDLocked()
		w.cases[caseID] = &Case{
			ID:          caseID,
			Period:      name,
			Key:         planned.key,
			Currency:    planned.currency,
			LeftAmount:  planned.leftAmount,
			RightAmount: planned.rightAmount,
			Diff:        planned.diff,
			Status:      CasePending,
		}
		ps.CaseIDs = append(ps.CaseIDs, caseID)
		ps.CaseByKey[planned.key] = caseID
		outcome := outcomes[planned.key]
		outcome.CaseID = caseID
		outcomes[planned.key] = outcome
	}

	ps.Outcomes = outcomes
	ps.Runs++
	ps.LastRun = result
	return result, nil
}

func (w *ReconciliationWorkbench) toleranceFor(left, right *ledgerEntry) int64 {
	currency := ""
	if left != nil {
		currency = left.Currency
	}
	if right != nil {
		if currency == "" {
			currency = right.Currency
		} else if right.Currency != "" && right.Currency != currency {
			return 0
		}
	}
	tolerance := w.cfg.Tolerance[currency]
	if tolerance < 0 {
		return 0
	}
	return tolerance
}

func (w *ReconciliationWorkbench) newCaseIDLocked() string {
	for {
		id := fmt.Sprintf("case-%06d", w.nextCaseID)
		w.nextCaseID++
		if _, exists := w.cases[id]; !exists {
			return id
		}
	}
}

func (w *ReconciliationWorkbench) nextPeriodLocked(period string) string {
	if next := nextBusinessPeriod(period); next != "" {
		return next
	}
	best := ""
	for name := range w.periods {
		if name > period && (best == "" || name < best) {
			best = name
		}
	}
	if best != "" {
		return best
	}
	return period + "-next"
}

func newPeriodState(name string) *periodState {
	return &periodState{
		Name:      name,
		Status:    PeriodOpen,
		Left:      make(map[string]*ledgerEntry),
		Right:     make(map[string]*ledgerEntry),
		CaseByKey: make(map[string]string),
		Outcomes:  make(map[string]matchOutcome),
	}
}

func cloneLedger(source map[string]*ledgerEntry) map[string]*ledgerEntry {
	cloned := make(map[string]*ledgerEntry, len(source))
	for key, entry := range source {
		copied := *entry
		cloned[key] = &copied
	}
	return cloned
}

func mergeIntoLedger(ledger map[string]*ledgerEntry, records []Record) (accepted int, duplicates int) {
	for _, record := range records {
		entry, exists := ledger[record.Key]
		if exists {
			duplicates++
			entry.Amount += record.Amount
			entry.Count++
			if entry.Currency == "" && record.Currency != "" {
				entry.Currency = record.Currency
			}
			continue
		}
		accepted++
		ledger[record.Key] = &ledgerEntry{
			Amount:   record.Amount,
			Currency: record.Currency,
			Count:    1,
		}
	}
	return accepted, duplicates
}

func comparisonAmounts(left, right *ledgerEntry) (int64, int64, string) {
	var leftAmount, rightAmount int64
	currency := ""
	if left != nil {
		leftAmount = left.Amount
		currency = left.Currency
	}
	if right != nil {
		rightAmount = right.Amount
		if currency == "" {
			currency = right.Currency
		}
	}
	return leftAmount, rightAmount, currency
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

func validPeriodStatus(status PeriodStatus) bool {
	return status == PeriodOpen || status == PeriodClosed
}

func validCaseStatus(status CaseStatus) bool {
	switch status {
	case CasePending, CaseHandling, CaseExempt, CaseClosed:
		return true
	default:
		return false
	}
}

func normalizeConfig(cfg WorkbenchConfig) WorkbenchConfig {
	if cfg.MaxCases < 0 {
		cfg.MaxCases = 0
	}
	if cfg.MaxRecordsPerBatch < 0 {
		cfg.MaxRecordsPerBatch = 0
	}
	if cfg.MaxExemptReasonLen < 0 {
		cfg.MaxExemptReasonLen = 0
	}
	tolerance := make(map[string]int64, len(cfg.Tolerance))
	for currency, value := range cfg.Tolerance {
		if value >= 0 {
			tolerance[currency] = value
		} else {
			tolerance[currency] = 0
		}
	}
	cfg.Tolerance = tolerance
	return cfg
}

func nextBusinessPeriod(period string) string {
	if len(period) == 6 {
		year, yearErr := strconv.Atoi(period[:4])
		month, monthErr := strconv.Atoi(period[4:])
		if yearErr == nil && monthErr == nil && month >= 1 && month <= 12 {
			year, month = addMonth(year, month)
			return fmt.Sprintf("%04d%02d", year, month)
		}
	}
	if len(period) >= 7 {
		separator := period[4]
		if separator == '-' || separator == '/' || separator == '.' {
			year, yearErr := strconv.Atoi(period[:4])
			month, monthErr := strconv.Atoi(period[5:])
			if yearErr == nil && monthErr == nil && month >= 1 && month <= 12 {
				year, month = addMonth(year, month)
				return fmt.Sprintf("%04d%c%02d", year, separator, month)
			}
		}
	}
	return ""
}

func addMonth(year, month int) (int, int) {
	month++
	if month == 13 {
		return year + 1, 1
	}
	return year, month
}

func parseCaseID(id string) (int, bool) {
	const prefix = "case-"
	if !strings.HasPrefix(id, prefix) {
		return 0, false
	}
	sequence, err := strconv.Atoi(strings.TrimPrefix(id, prefix))
	if err != nil || sequence <= 0 {
		return 0, false
	}
	return sequence, true
}

const snapshotVersion = 1

type snapshotData struct {
	Version    int                          `json:"version"`
	Config     snapshotConfig               `json:"config"`
	NextCaseID int                          `json:"next_case_id"`
	Periods    []snapshotPeriod             `json:"periods"`
	Cases      []snapshotCase               `json:"cases"`
	Pending    map[string][]snapshotPending `json:"pending"`
}

type snapshotConfig struct {
	MaxCases           int              `json:"max_cases"`
	MaxRecordsPerBatch int              `json:"max_records_per_batch"`
	MaxExemptReasonLen int              `json:"max_exempt_reason_len"`
	Tolerance          map[string]int64 `json:"tolerance"`
}

type snapshotPeriod struct {
	Name          string           `json:"name"`
	Status        PeriodStatus     `json:"status"`
	Left          []snapshotLedger `json:"left"`
	Right         []snapshotLedger `json:"right"`
	LeftBatch     int              `json:"left_batch"`
	LeftBatchSet  bool             `json:"left_batch_set"`
	RightBatch    int              `json:"right_batch"`
	RightBatchSet bool             `json:"right_batch_set"`
	CaseIDs       []string         `json:"case_ids"`
	Run           snapshotRun      `json:"run"`
}

type snapshotLedger struct {
	Key      string `json:"key"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Count    int    `json:"count"`
}

type snapshotRun struct {
	Runs     int               `json:"runs"`
	Result   MatchResult       `json:"result"`
	Outcomes []snapshotOutcome `json:"outcomes"`
}

type snapshotOutcome struct {
	Key          string `json:"key"`
	Matched      bool   `json:"matched"`
	RetainedDiff int64  `json:"retained_diff"`
	CaseID       string `json:"case_id,omitempty"`
}

type snapshotCase struct {
	ID           string     `json:"id"`
	Period       string     `json:"period"`
	Key          string     `json:"key"`
	Currency     string     `json:"currency"`
	LeftAmount   int64      `json:"left_amount"`
	RightAmount  int64      `json:"right_amount"`
	Diff         int64      `json:"diff"`
	Status       CaseStatus `json:"status"`
	Owner        string     `json:"owner"`
	Note         string     `json:"note"`
	ExemptReason string     `json:"exempt_reason"`
}

type snapshotPending struct {
	Side     Side   `json:"side"`
	Key      string `json:"key"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

func snapshotConfigFrom(cfg WorkbenchConfig) snapshotConfig {
	return snapshotConfig{
		MaxCases:           cfg.MaxCases,
		MaxRecordsPerBatch: cfg.MaxRecordsPerBatch,
		MaxExemptReasonLen: cfg.MaxExemptReasonLen,
		Tolerance:          copyTolerance(cfg.Tolerance),
	}
}

func (cfg snapshotConfig) toConfig() WorkbenchConfig {
	return WorkbenchConfig{
		MaxCases:           cfg.MaxCases,
		MaxRecordsPerBatch: cfg.MaxRecordsPerBatch,
		MaxExemptReasonLen: cfg.MaxExemptReasonLen,
		Tolerance:          copyTolerance(cfg.Tolerance),
	}
}

func copyTolerance(source map[string]int64) map[string]int64 {
	copied := make(map[string]int64, len(source))
	for currency, value := range source {
		copied[currency] = value
	}
	return copied
}

func snapshotPeriodFrom(ps *periodState) snapshotPeriod {
	period := snapshotPeriod{
		Name:          ps.Name,
		Status:        ps.Status,
		LeftBatch:     ps.LastBatch[SideLeft],
		LeftBatchSet:  ps.HasBatch[SideLeft],
		RightBatch:    ps.LastBatch[SideRight],
		RightBatchSet: ps.HasBatch[SideRight],
		CaseIDs:       append([]string(nil), ps.CaseIDs...),
		Run: snapshotRun{
			Runs:   ps.Runs,
			Result: ps.LastRun,
		},
	}
	period.Left = snapshotLedgerFrom(ps.Left)
	period.Right = snapshotLedgerFrom(ps.Right)
	keys := make([]string, 0, len(ps.Outcomes))
	for key := range ps.Outcomes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		outcome := ps.Outcomes[key]
		period.Run.Outcomes = append(period.Run.Outcomes, snapshotOutcome{
			Key:          key,
			Matched:      outcome.Matched,
			RetainedDiff: outcome.RetainedDiff,
			CaseID:       outcome.CaseID,
		})
	}
	return period
}

func snapshotLedgerFrom(ledger map[string]*ledgerEntry) []snapshotLedger {
	keys := make([]string, 0, len(ledger))
	for key := range ledger {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	entries := make([]snapshotLedger, 0, len(keys))
	for _, key := range keys {
		entry := ledger[key]
		entries = append(entries, snapshotLedger{
			Key:      key,
			Amount:   entry.Amount,
			Currency: entry.Currency,
			Count:    entry.Count,
		})
	}
	return entries
}

func snapshotCaseFrom(c Case) snapshotCase {
	return snapshotCase{
		ID:           c.ID,
		Period:       c.Period,
		Key:          c.Key,
		Currency:     c.Currency,
		LeftAmount:   c.LeftAmount,
		RightAmount:  c.RightAmount,
		Diff:         c.Diff,
		Status:       c.Status,
		Owner:        c.Owner,
		Note:         c.Note,
		ExemptReason: c.ExemptReason,
	}
}

func snapshotPendingFrom(entry pendingEntry) snapshotPending {
	return snapshotPending{
		Side:     entry.Side,
		Key:      entry.Key,
		Amount:   entry.Amount,
		Currency: entry.Currency,
	}
}

func restoreLedger(target map[string]*ledgerEntry, entries []snapshotLedger) error {
	for _, saved := range entries {
		if saved.Key == "" {
			return fmt.Errorf("%w: empty ledger key", ErrBadSnapshot)
		}
		if _, exists := target[saved.Key]; exists {
			return fmt.Errorf("%w: duplicate ledger key", ErrBadSnapshot)
		}
		target[saved.Key] = &ledgerEntry{
			Amount:   saved.Amount,
			Currency: saved.Currency,
			Count:    saved.Count,
		}
	}
	return nil
}
