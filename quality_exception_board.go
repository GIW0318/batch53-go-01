package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRule          = errors.New("invalid rule")
	ErrRuleExists           = errors.New("rule already defined")
	ErrUnknownRule          = errors.New("unknown rule")
	ErrInvalidVersion       = errors.New("invalid rule version")
	ErrUnknownVersion       = errors.New("unknown rule version")
	ErrVersionNotEnabled    = errors.New("rule version is not enabled")
	ErrInvalidPartition     = errors.New("invalid dataset or partition")
	ErrBindingMissing       = errors.New("partition binding missing")
	ErrUnknownException     = errors.New("unknown exception")
	ErrInvalidOwner         = errors.New("invalid owner")
	ErrReasonRequired       = errors.New("exemption reason required")
	ErrReasonTooLong        = errors.New("exemption reason too long")
	ErrApprovalNotRequested = errors.New("exemption not requested")
	ErrApprovalBudget       = errors.New("approval budget exhausted")
	ErrInvalidTransition    = errors.New("invalid exception transition")
	ErrLimitExceeded        = errors.New("limit exceeded")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// RuleStatus is the lifecycle state of a quality rule version.
type RuleStatus string

const (
	RuleDraft    RuleStatus = "draft"
	RuleEnabled  RuleStatus = "enabled"
	RuleDisabled RuleStatus = "disabled"
)

// ExceptionStatus is the lifecycle state of one quality exception.
type ExceptionStatus string

const (
	ExceptionNew      ExceptionStatus = "new"
	ExceptionHeld     ExceptionStatus = "held"
	ExceptionExempted ExceptionStatus = "exempted"
	ExceptionReleased ExceptionStatus = "released"
	ExceptionExpired  ExceptionStatus = "expired"
)

// BoardConfig bounds the board resources and the approval budget.
type BoardConfig struct {
	MaxExceptions    int
	MaxHolds         int
	MaxRecordsPerRun int
	MaxApprovals     int
}

// Record is one dataset record inspected by a quality rule.
type Record struct {
	Key string
}

// RuleVersion is one version of a quality rule.
type RuleVersion struct {
	RuleID  string
	Version string
	Status  RuleStatus
}

// Exception is one quality finding on a dataset partition.
type Exception struct {
	ID           string
	Dataset      string
	Partition    string
	RecordKey    string
	RuleID       string
	RuleVersion  string
	Status       ExceptionStatus
	Hits         int
	Owner        string
	Applicant    string
	ExemptReason string
	ApprovedBy   string
	HeldUntil    time.Time
}

// CheckResult reports one execution of the bound rule version.
type CheckResult struct {
	Dataset     string
	Partition   string
	RuleID      string
	RuleVersion string
	Checked     int
	Created     int
	Hits        int
}

// QualityExceptionBoard binds rule versions to dataset partitions and tracks
// the dispositions of the findings they produce.
type QualityExceptionBoard struct {
	cfg BoardConfig
}

// NewQualityExceptionBoard builds an empty board.
func NewQualityExceptionBoard(cfg BoardConfig) *QualityExceptionBoard {
	return &QualityExceptionBoard{cfg: cfg}
}

// DefineRule registers a rule without any published version.
func (b *QualityExceptionBoard) DefineRule(ruleID string) error {
	return errNotImplemented
}

// PublishVersion enables a new rule version and disables the previous one.
func (b *QualityExceptionBoard) PublishVersion(ruleID, version string) error {
	return errNotImplemented
}

// DisableVersion stops a rule version from being executed.
func (b *QualityExceptionBoard) DisableVersion(ruleID, version string) error {
	return errNotImplemented
}

// Bind attaches a rule version to a dataset partition.
func (b *QualityExceptionBoard) Bind(dataset, partition, ruleID, version string) error {
	return errNotImplemented
}

// RunCheck executes the bound rule version over the supplied records.
func (b *QualityExceptionBoard) RunCheck(dataset, partition string, records []Record) (CheckResult, error) {
	return CheckResult{}, errNotImplemented
}

// Exceptions lists the exceptions of one partition.
func (b *QualityExceptionBoard) Exceptions(dataset, partition string) []Exception {
	return nil
}

// Exception returns one exception by identifier.
func (b *QualityExceptionBoard) Exception(exceptionID string) (Exception, bool) {
	return Exception{}, false
}

// Hold places an exception on hold until the given time.
func (b *QualityExceptionBoard) Hold(exceptionID, owner string, until time.Time) error {
	return errNotImplemented
}

// ReleaseHold returns a held exception to the new state.
func (b *QualityExceptionBoard) ReleaseHold(exceptionID string) error {
	return errNotImplemented
}

// RequestExemption records an exemption request for an exception.
func (b *QualityExceptionBoard) RequestExemption(exceptionID, applicant, reason string) error {
	return errNotImplemented
}

// ApproveExemption approves a pending exemption request.
func (b *QualityExceptionBoard) ApproveExemption(exceptionID, approver string) error {
	return errNotImplemented
}

// Release explicitly releases an exception after review.
func (b *QualityExceptionBoard) Release(exceptionID, requester, approver string) error {
	return errNotImplemented
}

// Assign changes the owner of an exception.
func (b *QualityExceptionBoard) Assign(exceptionID, owner string) error {
	return errNotImplemented
}

// Expire moves held exceptions whose hold time elapsed to expired.
func (b *QualityExceptionBoard) Expire(now time.Time) int {
	return 0
}

// BoardBlocked reports whether a partition still has blocking exceptions.
func (b *QualityExceptionBoard) BoardBlocked(dataset, partition string) (bool, int) {
	return false, 0
}

// ApprovalBudget reports the remaining exemption approval slots.
func (b *QualityExceptionBoard) ApprovalBudget() int {
	return 0
}

// RuleVersionStatus reports the lifecycle state of one rule version.
func (b *QualityExceptionBoard) RuleVersionStatus(ruleID, version string) (RuleStatus, bool) {
	return "", false
}

// Snapshot serialises rules, bindings and exception states.
func (b *QualityExceptionBoard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the board state from a snapshot payload.
func (b *QualityExceptionBoard) Restore(data []byte) error {
	return errNotImplemented
}
