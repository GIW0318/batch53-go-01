package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// ReconciliationWorkbench compares both sides of an accounting period.
type ReconciliationWorkbench struct {
	cfg WorkbenchConfig
}

// NewReconciliationWorkbench builds an empty workbench.
func NewReconciliationWorkbench(cfg WorkbenchConfig) *ReconciliationWorkbench {
	return &ReconciliationWorkbench{cfg: cfg}
}

// OpenPeriod creates an open accounting period.
func (w *ReconciliationWorkbench) OpenPeriod(period string) error {
	return errNotImplemented
}

// Import appends one side batch to a period.
func (w *ReconciliationWorkbench) Import(period string, side Side, batch int, records []Record) (ImportResult, error) {
	return ImportResult{}, errNotImplemented
}

// Match runs the comparison for a period and opens cases for differences.
func (w *ReconciliationWorkbench) Match(period string) (MatchResult, error) {
	return MatchResult{}, errNotImplemented
}

// ListCases lists the cases of a period with the requested status.
func (w *ReconciliationWorkbench) ListCases(period string, status CaseStatus) []Case {
	return nil
}

// GetCase returns one case by identifier.
func (w *ReconciliationWorkbench) GetCase(caseID string) (Case, bool) {
	return Case{}, false
}

// Assign hands a pending case to an owner.
func (w *ReconciliationWorkbench) Assign(caseID, owner string) error {
	return errNotImplemented
}

// Annotate appends a note to a case.
func (w *ReconciliationWorkbench) Annotate(caseID, note string) error {
	return errNotImplemented
}

// Exempt closes a case as accepted with a written reason.
func (w *ReconciliationWorkbench) Exempt(caseID, reason string) error {
	return errNotImplemented
}

// CloseCase closes a case that is already being handled.
func (w *ReconciliationWorkbench) CloseCase(caseID string) error {
	return errNotImplemented
}

// Rerun repeats matching for a period without reopening settled keys.
func (w *ReconciliationWorkbench) Rerun(period string) (MatchResult, error) {
	return MatchResult{}, errNotImplemented
}

// ClosePeriod freezes a period against further imports.
func (w *ReconciliationWorkbench) ClosePeriod(period string) error {
	return errNotImplemented
}

// Summary aggregates the period counters.
func (w *ReconciliationWorkbench) Summary(period string) (Summary, error) {
	return Summary{}, errNotImplemented
}

// Pending reports the staged late arrivals waiting for a period.
func (w *ReconciliationWorkbench) Pending(period string) int {
	return 0
}

// Snapshot serialises periods, runs, cases and tolerances.
func (w *ReconciliationWorkbench) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the workbench state from a snapshot payload.
func (w *ReconciliationWorkbench) Restore(data []byte) error {
	return errNotImplemented
}
