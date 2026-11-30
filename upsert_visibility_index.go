package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTx       = errors.New("invalid transaction")
	ErrTxExists        = errors.New("transaction already active")
	ErrUnknownTx       = errors.New("unknown transaction")
	ErrTxNotPending    = errors.New("transaction is not pending")
	ErrInvalidKey      = errors.New("invalid row key")
	ErrRowLimit        = errors.New("transaction row limit reached")
	ErrSnapshotLimit   = errors.New("active snapshot limit reached")
	ErrInvalidSnapshot = errors.New("invalid snapshot sequence")
	ErrUnknownSnapshot = errors.New("unknown snapshot")
	ErrInvalidSegment  = errors.New("invalid segment boundary")
	ErrLimitExceeded   = errors.New("limit exceeded")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// IndexConfig bounds the index resources.
type IndexConfig struct {
	MaxRowsPerTx         int
	MaxDeletesPerSegment int
	MaxActiveSnapshots   int
	SegmentSize          int
}

// ReadSnapshot pins the visible commit sequence of one reader.
type ReadSnapshot struct {
	Seq int64
}

// ScanRow is one row as seen through a read snapshot.
type ScanRow struct {
	Key     string
	Value   string
	Deleted bool
	Seq     int64
}

// UpsertVisibilityIndex keeps per-row commit visibility and delete vectors.
type UpsertVisibilityIndex struct {
	cfg IndexConfig
}

// NewUpsertVisibilityIndex builds an empty index.
func NewUpsertVisibilityIndex(cfg IndexConfig) *UpsertVisibilityIndex {
	return &UpsertVisibilityIndex{cfg: cfg}
}

// Begin opens a transaction with the given identifier.
func (x *UpsertVisibilityIndex) Begin(txID string) error {
	return errNotImplemented
}

// Write stages a value for one row key inside a pending transaction.
func (x *UpsertVisibilityIndex) Write(txID, key, value string) error {
	return errNotImplemented
}

// Delete stages a tombstone for one row key inside a pending transaction.
func (x *UpsertVisibilityIndex) Delete(txID, key string) error {
	return errNotImplemented
}

// Commit makes a pending transaction visible and returns its commit sequence.
func (x *UpsertVisibilityIndex) Commit(txID string) (int64, error) {
	return 0, errNotImplemented
}

// Rollback discards a pending transaction without making anything visible.
func (x *UpsertVisibilityIndex) Rollback(txID string) error {
	return errNotImplemented
}

// OpenSnapshot pins a commit sequence for reading.
func (x *UpsertVisibilityIndex) OpenSnapshot(seq int64) (ReadSnapshot, error) {
	return ReadSnapshot{}, errNotImplemented
}

// CloseSnapshot releases a reader snapshot.
func (x *UpsertVisibilityIndex) CloseSnapshot(snap ReadSnapshot) error {
	return errNotImplemented
}

// Scan returns the visible rows of a snapshot ordered by key.
func (x *UpsertVisibilityIndex) Scan(snap ReadSnapshot) []ScanRow {
	return nil
}

// Get returns the visible value of one row key through a snapshot.
func (x *UpsertVisibilityIndex) Get(snap ReadSnapshot, key string) (string, bool) {
	return "", false
}

// Cleanup reclaims eligible segments below the reader watermark.
func (x *UpsertVisibilityIndex) Cleanup(upTo int64) (int, error) {
	return 0, errNotImplemented
}

// OldestReader reports the lowest sequence still pinned by a snapshot.
func (x *UpsertVisibilityIndex) OldestReader() int64 {
	return 0
}

// Commits reports how many commits the index has accepted.
func (x *UpsertVisibilityIndex) Commits() int {
	return 0
}

// Export serialises commit watermarks, delete vectors and reader watermarks.
func (x *UpsertVisibilityIndex) Export() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the index state from an export payload.
func (x *UpsertVisibilityIndex) Restore(data []byte) error {
	return errNotImplemented
}
