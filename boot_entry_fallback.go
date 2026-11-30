package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidEntry    = errors.New("invalid boot entry")
	ErrDuplicateEntry  = errors.New("boot entry already exists")
	ErrEntryLimit      = errors.New("boot entry limit reached")
	ErrUnknownEntry    = errors.New("unknown boot entry")
	ErrInvalidOrder    = errors.New("invalid boot order")
	ErrDepthExceeded   = errors.New("fallback depth exceeded")
	ErrStaleAttempt    = errors.New("boot attempt token is stale")
	ErrAttemptActive   = errors.New("another boot attempt is in progress")
	ErrMaintenanceMode = errors.New("system is in maintenance boot")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// FallbackOptions carries the hard limits of the fallback chain.
type FallbackOptions struct {
	MaxEntries       int
	MaxAttempts      int
	MaxFallbackDepth int
}

// BootEntry describes one bootable configuration.
type BootEntry struct {
	ID          string
	Label       string
	MaxAttempts int
	OneTime     bool
}

// BootAttempt is the token of one boot in progress.
type BootAttempt struct {
	Token      string
	EntryID    string
	Generation uint64
}

// BootOutcome reports what happened to one boot attempt.
type BootOutcome struct {
	EntryID     string
	Success     bool
	Attempts    int
	LastGood    string
	Maintenance bool
}

// BootEntryFallback walks an ordered boot chain, counting attempts and keeping
// the last known good configuration.
type BootEntryFallback struct {
	mu   sync.Mutex
	opts FallbackOptions
}

// NewBootEntryFallback builds an empty fallback chain with the given limits.
func NewBootEntryFallback(opts FallbackOptions) *BootEntryFallback {
	return &BootEntryFallback{opts: opts}
}

// AddEntry registers one boot entry at the end of the order.
func (b *BootEntryFallback) AddEntry(entry BootEntry) error {
	return errNotImplemented
}

// RemoveEntry drops one boot entry from the chain.
func (b *BootEntryFallback) RemoveEntry(id string) error {
	return errNotImplemented
}

// SetOrder replaces the fallback order with a permutation of every entry.
func (b *BootEntryFallback) SetOrder(ids []string) error {
	return errNotImplemented
}

// SetOneTime marks one entry as usable only once.
func (b *BootEntryFallback) SetOneTime(id string, oneTime bool) error {
	return errNotImplemented
}

// BeginBoot selects the next eligible entry and returns its attempt token.
func (b *BootEntryFallback) BeginBoot() (BootAttempt, error) {
	return BootAttempt{}, errNotImplemented
}

// ReportResult records the result of one boot attempt.
func (b *BootEntryFallback) ReportResult(token string, success bool) (BootOutcome, error) {
	return BootOutcome{}, errNotImplemented
}

// MarkGood marks an existing entry as the last known good configuration.
func (b *BootEntryFallback) MarkGood(id string) error {
	return errNotImplemented
}

// LastGood returns the last known good entry identifier.
func (b *BootEntryFallback) LastGood() (string, bool) {
	return "", false
}

// MaintenanceMode reports whether every entry has been exhausted.
func (b *BootEntryFallback) MaintenanceMode() bool {
	return false
}

// Entries lists the registered entries in their current order.
func (b *BootEntryFallback) Entries() []BootEntry {
	return nil
}

// Snapshot serialises the chain, its counters and the last known good entry.
func (b *BootEntryFallback) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the chain state from a snapshot payload.
func (b *BootEntryFallback) Restore(data []byte) error {
	return errNotImplemented
}
