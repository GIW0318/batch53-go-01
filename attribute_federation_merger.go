package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSubject    = errors.New("invalid subject")
	ErrInvalidSource     = errors.New("invalid source declaration")
	ErrDuplicateSource   = errors.New("duplicate source")
	ErrSourceNotFound    = errors.New("source not found")
	ErrSourceLimit       = errors.New("source limit reached")
	ErrSourceUnavailable = errors.New("source already unavailable")
	ErrInvalidRequest    = errors.New("invalid aggregate request")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds size limit")
)

// Source states reported by Sources.
const (
	SourceStateActive  = "active"
	SourceStateRetired = "retired"
)

// Per source outcomes recorded for every aggregation.
const (
	OutcomeOK       = "ok"
	OutcomeTimeout  = "timeout"
	OutcomeRejected = "rejected"
	OutcomeError    = "error"
	OutcomeRetired  = "retired"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultSourceLimit   = 8
	DefaultCacheLimit    = 32
	DefaultSourceTimeout = 200 * time.Millisecond
	DefaultSnapshotLimit = 64 * 1024
)

// MergerConfig carries the federation wide limits.
type MergerConfig struct {
	SourceLimit   int
	CacheLimit    int
	SourceTimeout time.Duration
	SnapshotLimit int
}

// SourceSpec is the declaration of one identity attribute provider.
type SourceSpec struct {
	ID       string
	Audience string
	Priority int
	MaxAge   time.Duration
	Timeout  time.Duration
	Fetch    func(subject string, required []string) (Envelope, error)
	Verify   func(Envelope) error
}

// Envelope is one provider response for a subject.
type Envelope struct {
	SourceID   string
	Subject    string
	Audience   string
	IssuedAt   time.Time
	ExpiresAt  time.Time
	Attributes map[string]string
}

// AggregateRequest asks for a merged view of the listed attributes.
type AggregateRequest struct {
	Subject  string
	Required []string
}

// SourceOutcome is the result of contacting one source for one subject.
type SourceOutcome struct {
	SourceID   string
	Priority   int
	Status     string
	Err        string
	Attributes map[string]string
}

// AggregateResult is the cached outcome of one aggregation.
type AggregateResult struct {
	Subject    string
	Attributes map[string]string
	Origins    map[string]string
	Missing    []string
	Complete   bool
	Sources    []SourceOutcome
	At         time.Time
}

// MergedValue is one attribute in the merged view.
type MergedValue struct {
	Value    string
	SourceID string
	Priority int
	Conflict bool
}

// MergedView is the attribute level projection of one subject.
type MergedView struct {
	Subject  string
	Values   map[string]MergedValue
	Missing  []string
	Complete bool
	At       time.Time
}

// SourceStatus describes one registered source.
type SourceStatus struct {
	ID         string
	Audience   string
	Priority   int
	State      string
	LastStatus string
}

// AttributeFederationMerger aggregates identity attributes from many sources.
type AttributeFederationMerger struct {
	cfg MergerConfig
}

// NewAttributeFederationMerger builds an empty merger.
func NewAttributeFederationMerger(cfg MergerConfig) *AttributeFederationMerger {
	return &AttributeFederationMerger{cfg: normalizeMergerConfig(cfg)}
}

func normalizeMergerConfig(cfg MergerConfig) MergerConfig {
	if cfg.SourceLimit <= 0 {
		cfg.SourceLimit = DefaultSourceLimit
	}
	if cfg.CacheLimit <= 0 {
		cfg.CacheLimit = DefaultCacheLimit
	}
	if cfg.SourceTimeout <= 0 {
		cfg.SourceTimeout = DefaultSourceTimeout
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultSnapshotLimit
	}
	return cfg
}

// Config reports the effective limits.
func (m *AttributeFederationMerger) Config() MergerConfig {
	return m.cfg
}

// SetNow injects the clock used by validation and caching.
func (m *AttributeFederationMerger) SetNow(now time.Time) {
}

// RegisterSource adds one provider declaration.
func (m *AttributeFederationMerger) RegisterSource(spec SourceSpec) error {
	return errNotImplemented
}

// RetireSource takes one provider offline.
func (m *AttributeFederationMerger) RetireSource(id string) error {
	return errNotImplemented
}

// Sources lists the registered providers ordered by priority and identifier.
func (m *AttributeFederationMerger) Sources() []SourceStatus {
	return nil
}

// Aggregate fetches and merges the attributes of one subject.
func (m *AttributeFederationMerger) Aggregate(req AggregateRequest) (AggregateResult, error) {
	return AggregateResult{}, errNotImplemented
}

// LastResult returns the cached aggregation of one subject.
func (m *AttributeFederationMerger) LastResult(subject string) (AggregateResult, bool) {
	return AggregateResult{}, false
}

// SourceLast returns the latest outcome of one source for one subject.
func (m *AttributeFederationMerger) SourceLast(sourceID, subject string) (SourceOutcome, bool) {
	return SourceOutcome{}, false
}

// Merged returns the attribute level view of one cached subject.
func (m *AttributeFederationMerger) Merged(subject string) (MergedView, bool) {
	return MergedView{}, false
}

// PurgeSubject drops the cached records of one subject.
func (m *AttributeFederationMerger) PurgeSubject(subject string) error {
	return errNotImplemented
}

// Snapshot exports the source declarations and every cached record.
func (m *AttributeFederationMerger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the merger state from a snapshot payload.
func (m *AttributeFederationMerger) Restore(data []byte) error {
	return errNotImplemented
}
