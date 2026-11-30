package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidIndex     = errors.New("invalid index")
	ErrIndexExists      = errors.New("index already registered")
	ErrIndexLimit       = errors.New("index limit reached")
	ErrIndexNotFound    = errors.New("index not found")
	ErrInvalidEntry     = errors.New("invalid keyword entry")
	ErrEntryExists      = errors.New("keyword entry already exists")
	ErrEntryLimit       = errors.New("keyword entry limit reached")
	ErrKeywordEmpty     = errors.New("keyword has no entries")
	ErrInvalidTTL       = errors.New("invalid token ttl")
	ErrTokenNotFound    = errors.New("search token not found")
	ErrTokenRevoked     = errors.New("search token revoked")
	ErrTokenExpired     = errors.New("search token expired")
	ErrBudgetExhausted  = errors.New("query budget exhausted")
	ErrSnapshotTooLarge = errors.New("snapshot exceeds size limit")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// WardenConfig bounds the indexed data and the leakage budget. A zero value
// disables the corresponding limit; QueryBudget zero means unlimited.
type WardenConfig struct {
	MaxIndexes           int
	MaxEntriesPerKeyword int
	MaxTokenTTL          time.Duration
	QueryBudget          int
	MaxSnapshotBytes     int
}

// SearchToken is the capability returned to a searcher.
type SearchToken struct {
	ID         string
	Index      string
	IssuedAt   time.Time
	ExpiresAt  time.Time
	Generation int
	Revoked    bool
}

// LeakageReport summarises the query accounting of one index.
type LeakageReport struct {
	Index           string
	Queries         int
	Results         int
	RevokedTokens   int
	RemainingBudget int
}

// EncryptedIndexWarden owns indexes, keyword entries, search tokens and the
// per-index leakage budget.
type EncryptedIndexWarden struct {
	cfg WardenConfig
}

// NewEncryptedIndexWarden builds an empty warden with the given bounds.
func NewEncryptedIndexWarden(cfg WardenConfig) *EncryptedIndexWarden {
	return &EncryptedIndexWarden{cfg: cfg}
}

// CreateIndex registers one encrypted index.
func (w *EncryptedIndexWarden) CreateIndex(name string) error {
	return errNotImplemented
}

// PutEntry appends one document under a keyword of an index.
func (w *EncryptedIndexWarden) PutEntry(index, keyword, docID string) error {
	return errNotImplemented
}

// DeleteKeyword removes every entry of one keyword.
func (w *EncryptedIndexWarden) DeleteKeyword(index, keyword string) error {
	return errNotImplemented
}

// EntryCount reports how many documents one keyword holds.
func (w *EncryptedIndexWarden) EntryCount(index, keyword string) (int, error) {
	return 0, errNotImplemented
}

// IssueToken mints a search capability for one keyword.
func (w *EncryptedIndexWarden) IssueToken(index, keyword string, ttl time.Duration, at time.Time) (SearchToken, error) {
	return SearchToken{}, errNotImplemented
}

// Search executes one query with a previously issued token.
func (w *EncryptedIndexWarden) Search(tokenID string, at time.Time) ([]string, error) {
	return nil, errNotImplemented
}

// RevokeToken retires one search capability.
func (w *EncryptedIndexWarden) RevokeToken(tokenID string, at time.Time) error {
	return errNotImplemented
}

// RotateIndexKey advances the key generation of one index.
func (w *EncryptedIndexWarden) RotateIndexKey(index string) (int, error) {
	return 0, errNotImplemented
}

// Leakage reports the query accounting of one index.
func (w *EncryptedIndexWarden) Leakage(index string) (LeakageReport, error) {
	return LeakageReport{}, errNotImplemented
}

// Snapshot serialises indexes, entries, tokens, revocations and budgets.
func (w *EncryptedIndexWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the warden state from a snapshot payload.
func (w *EncryptedIndexWarden) Restore(data []byte) error {
	return errNotImplemented
}
