package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrNoPending        = errors.New("no pending migrations")
	ErrInvalidMigration = errors.New("invalid migration entry")
	ErrVersionRange     = errors.New("migration version outside configured range")
	ErrDuplicateVersion = errors.New("duplicate migration version")
	ErrVersionGap       = errors.New("migration versions are not contiguous")
	ErrAlreadyApplied   = errors.New("migration version already applied")
	ErrBatchTooLarge    = errors.New("migration batch size limit exceeded")
	ErrChecksumMismatch = errors.New("applied checksum does not match")
	ErrDirtyState       = errors.New("migration runner is in a dirty state")
	ErrInvalidOwner     = errors.New("invalid lock owner")
	ErrLockHeld         = errors.New("migration lock is held by another owner")
	ErrLockNotHeld      = errors.New("migration lock is not held by the caller")
	ErrInvalidFailure   = errors.New("failed version is not the next pending version")
	ErrInvalidReason    = errors.New("invalid failure reason")
	ErrNotDirty         = errors.New("runner is not dirty at that version")
	ErrInvalidRollback  = errors.New("invalid rollback target")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Defaults applied when RunnerConfig leaves a field unset.
const (
	DefaultMaxBatch   = 32
	DefaultMinVersion = 1
	DefaultMaxVersion = 1 << 20
	DefaultLeaseTicks = int64(30)
)

// RunnerConfig carries the hard limits of the runner.
type RunnerConfig struct {
	MaxBatch   int
	MinVersion int
	MaxVersion int
	LeaseTicks int64
}

// Migration is one versioned schema change.
type Migration struct {
	Version  int
	Name     string
	Checksum string
}

// LockInfo describes the current execution lock.
type LockInfo struct {
	Owner     string
	ExpiresAt int64
	Held      bool
}

// RunnerStatus reports the observable runner state.
type RunnerStatus struct {
	Applied      []int
	Dirty        bool
	DirtyVersion int
	LastVersion  int
	Lock         LockInfo
}

// ApplyResult reports the versions applied by one call.
type ApplyResult struct {
	Applied     []int
	LastVersion int
}

// MigrationVersionRunner applies migrations in ascending order under a single
// execution lock and records their checksums.
type MigrationVersionRunner struct {
	cfg RunnerConfig
}

// NewMigrationVersionRunner builds an empty runner.
func NewMigrationVersionRunner(cfg RunnerConfig) *MigrationVersionRunner {
	return &MigrationVersionRunner{cfg: cfg}
}

// Plan orders and validates the pending migrations.
func (m *MigrationVersionRunner) Plan(pending []Migration) ([]Migration, error) {
	return nil, errNotImplemented
}

// Apply records a contiguous batch of migrations under the execution lock.
func (m *MigrationVersionRunner) Apply(owner string, batch []Migration, at int64) (ApplyResult, error) {
	return ApplyResult{}, errNotImplemented
}

// Status returns the observable runner state.
func (m *MigrationVersionRunner) Status() RunnerStatus {
	return RunnerStatus{}
}

// Lock acquires or extends the execution lease.
func (m *MigrationVersionRunner) Lock(owner string, at int64) (LockInfo, error) {
	return LockInfo{}, errNotImplemented
}

// Unlock releases the execution lease.
func (m *MigrationVersionRunner) Unlock(owner string) error {
	return errNotImplemented
}

// MarkFailed records a failed migration and blocks further execution.
func (m *MigrationVersionRunner) MarkFailed(owner string, version int, reason string) error {
	return errNotImplemented
}

// Repair records a manually verified version and clears the dirty state.
func (m *MigrationVersionRunner) Repair(owner string, version int, checksum string) error {
	return errNotImplemented
}

// Rollback removes every applied version above the target.
func (m *MigrationVersionRunner) Rollback(owner string, toVersion int) error {
	return errNotImplemented
}

// Applied lists the applied versions in ascending order.
func (m *MigrationVersionRunner) Applied() []int {
	return nil
}

// Snapshot serialises applied versions, checksums, dirty state and lock state.
func (m *MigrationVersionRunner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces runner state from a snapshot payload.
func (m *MigrationVersionRunner) Restore(data []byte) error {
	return errNotImplemented
}
