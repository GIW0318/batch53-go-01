package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrTooManyRules     = errors.New("too many policy rules")
	ErrRuleIDRequired   = errors.New("rule id required")
	ErrRuleExists       = errors.New("rule id already used")
	ErrInvalidAction    = errors.New("invalid rule action")
	ErrInvalidPriority  = errors.New("invalid rule priority")
	ErrInvalidPath      = errors.New("invalid path")
	ErrInvalidOwner     = errors.New("invalid owner")
	ErrNotMeasured      = errors.New("file is excluded from measurement")
	ErrInvalidDigest    = errors.New("invalid measurement digest")
	ErrEntryTooLarge    = errors.New("measurement entry too large")
	ErrLogFull          = errors.New("measurement log full")
	ErrLogSequence      = errors.New("measurement log sequence out of order")
	ErrLogChainBroken   = errors.New("measurement log digest chain broken")
	ErrKeyRequired      = errors.New("key id required")
	ErrKeyExists        = errors.New("key already registered")
	ErrKeyNotFound      = errors.New("key not found")
	ErrKeyRevoked       = errors.New("key revoked")
	ErrNoKey            = errors.New("no evaluation key configured")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge = errors.New("snapshot payload too large")
)

// Action is the decision a policy rule applies to a file.
type Action string

const (
	ActionMeasure     Action = "measure"
	ActionDontMeasure Action = "dont_measure"
)

// Verdict is the appraisal outcome of one file.
const (
	VerdictPass = "pass"
	VerdictFail = "fail"
	VerdictSkip = "skip"
)

// MatchReason values describe how a match was produced.
const (
	MatchReasonRule    = "rule"
	MatchReasonDefault = "default"
)

const (
	MaxRulePriority         = 100
	DefaultMaxRules         = 16
	DefaultMaxLogEntries    = 256
	DefaultMaxEntryBytes    = 512
	DefaultMaxSnapshotBytes = 64 * 1024
)

// ImaConfig bounds rules, log entries, entry size and snapshots.
type ImaConfig struct {
	MaxRules         int
	MaxLogEntries    int
	MaxEntryBytes    int
	MaxSnapshotBytes int
}

// Rule is one integrity measurement policy rule.
type Rule struct {
	ID         string
	Priority   int
	Action     Action
	PathPrefix string
	Owner      int
}

// MatchResult reports which rule matched and why.
type MatchResult struct {
	RuleID   string
	Action   Action
	Priority int
	Reason   string
}

// LogEntry is one append-only measurement record.
type LogEntry struct {
	Seq        uint64
	Path       string
	Digest     string
	Owner      int
	KeyID      string
	PrevDigest string
}

// Appraisal is the evaluation outcome for a measured file.
type Appraisal struct {
	Path    string
	RuleID  string
	Verdict string
	LogSeq  uint64
	KeyID   string
}

// ImaPolicyWarden owns policy rules, the measurement log and appraisal keys.
type ImaPolicyWarden struct {
	cfg ImaConfig
}

// NewImaPolicyWarden builds an empty warden.
func NewImaPolicyWarden(cfg ImaConfig) *ImaPolicyWarden {
	return &ImaPolicyWarden{cfg: cfg}
}

// LoadRules validates and atomically replaces the policy rule set.
func (w *ImaPolicyWarden) LoadRules(rules []Rule) error {
	return errNotImplemented
}

// MatchRule returns the highest priority rule matching path and owner.
func (w *ImaPolicyWarden) MatchRule(p string, owner int) (MatchResult, error) {
	return MatchResult{}, errNotImplemented
}

// RegisterKey adds a trusted appraisal key to the keyring.
func (w *ImaPolicyWarden) RegisterKey(keyID string) error {
	return errNotImplemented
}

// RotateKey makes a registered key the current appraisal key.
func (w *ImaPolicyWarden) RotateKey(keyID string) error {
	return errNotImplemented
}

// RevokeKey withdraws a key from future appraisals.
func (w *ImaPolicyWarden) RevokeKey(keyID string) error {
	return errNotImplemented
}

// RecordMeasurement appends one measurement when the rule says measure.
func (w *ImaPolicyWarden) RecordMeasurement(p, digest string, owner int) (LogEntry, error) {
	return LogEntry{}, errNotImplemented
}

// AppendLog appends an externally produced entry after chain validation.
func (w *ImaPolicyWarden) AppendLog(entry LogEntry) (LogEntry, error) {
	return LogEntry{}, errNotImplemented
}

// Evaluate appraises one file against the policy and the measurement log.
func (w *ImaPolicyWarden) Evaluate(p string, owner int, digest string) (Appraisal, error) {
	return Appraisal{}, errNotImplemented
}

// VerifyLog checks sequence continuity and the digest chain.
func (w *ImaPolicyWarden) VerifyLog() error {
	return errNotImplemented
}

// LogEntries returns a copy of the measurement log.
func (w *ImaPolicyWarden) LogEntries() []LogEntry {
	return nil
}

// Snapshot serialises rules, log and keys.
func (w *ImaPolicyWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces rules, log and keys from a snapshot.
func (w *ImaPolicyWarden) Restore(data []byte) error {
	return errNotImplemented
}
