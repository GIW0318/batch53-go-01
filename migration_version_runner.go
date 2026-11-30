package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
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
	mu  sync.Mutex
	cfg RunnerConfig

	// applied holds every applied version in ascending order. Because versions
	// are required to be contiguous, applied[i].Version == MinVersion + i while
	// the runner is not dirty.
	applied []appliedMigration

	dirty        bool
	dirtyVersion int
	dirtyReason  string

	lockOwner     string
	lockExpiresAt int64
}

type appliedMigration struct {
	Version  int
	Name     string
	Checksum string
}

type snapshotPayload struct {
	Applied       []appliedMigration `json:"applied"`
	Dirty         bool               `json:"dirty"`
	DirtyVersion  int                `json:"dirty_version"`
	DirtyReason   string             `json:"dirty_reason"`
	LockOwner     string             `json:"lock_owner"`
	LockExpiresAt int64              `json:"lock_expires_at"`
}

// NewMigrationVersionRunner builds an empty runner.
func NewMigrationVersionRunner(cfg RunnerConfig) *MigrationVersionRunner {
	if cfg.MaxBatch <= 0 {
		cfg.MaxBatch = DefaultMaxBatch
	}
	if cfg.MinVersion <= 0 {
		cfg.MinVersion = DefaultMinVersion
	}
	if cfg.MaxVersion <= 0 {
		cfg.MaxVersion = DefaultMaxVersion
	}
	if cfg.LeaseTicks <= 0 {
		cfg.LeaseTicks = DefaultLeaseTicks
	}
	return &MigrationVersionRunner{cfg: cfg}
}

// Plan orders and validates the pending migrations.
func (m *MigrationVersionRunner) Plan(pending []Migration) ([]Migration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.dirty {
		return nil, ErrDirtyState
	}

	batch, err := m.normalize(pending)
	if err != nil {
		return nil, err
	}

	last := m.lastVersionLocked()
	for _, entry := range batch {
		record, ok := m.findAppliedLocked(entry.Version)
		if ok {
			if record.Checksum != entry.Checksum {
				return nil, ErrChecksumMismatch
			}
			return nil, ErrAlreadyApplied
		}
		last++
		if entry.Version != last {
			return nil, ErrVersionGap
		}
	}

	return batch, nil
}

// Apply records a contiguous batch of migrations under the execution lock.
func (m *MigrationVersionRunner) Apply(owner string, batch []Migration, at int64) (ApplyResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.heldByLocked(owner, at) {
		return ApplyResult{}, ErrLockNotHeld
	}
	if m.dirty {
		return ApplyResult{}, ErrDirtyState
	}

	planned, err := m.normalize(batch)
	if err != nil {
		return ApplyResult{}, err
	}

	// Validate the whole batch against the recorded state before writing
	// anything: a rejected batch must leave no partial records behind.
	next := m.lastVersionLocked()
	added := make([]Migration, 0, len(planned))
	for _, entry := range planned {
		record, ok := m.findAppliedLocked(entry.Version)
		if ok {
			// Already applied entries form an idempotent prefix. A changed
			// checksum is a hard error and the original record is preserved.
			if record.Checksum != entry.Checksum {
				return ApplyResult{}, ErrChecksumMismatch
			}
			continue
		}
		next++
		if entry.Version != next {
			return ApplyResult{}, ErrVersionGap
		}
		added = append(added, entry)
	}

	for _, entry := range added {
		m.applied = append(m.applied, appliedMigration{
			Version:  entry.Version,
			Name:     entry.Name,
			Checksum: entry.Checksum,
		})
	}

	result := ApplyResult{LastVersion: m.lastVersionLocked()}
	for _, entry := range added {
		result.Applied = append(result.Applied, entry.Version)
	}
	return result, nil
}

// Status returns the observable runner state.
func (m *MigrationVersionRunner) Status() RunnerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()

	status := RunnerStatus{
		Applied:      m.appliedVersionsLocked(),
		Dirty:        m.dirty,
		DirtyVersion: m.dirtyVersion,
		LastVersion:  m.lastVersionLocked(),
		Lock: LockInfo{
			Owner:     m.lockOwner,
			ExpiresAt: m.lockExpiresAt,
			Held:      m.lockOwner != "",
		},
	}
	return status
}

// Lock acquires or extends the execution lease.
func (m *MigrationVersionRunner) Lock(owner string, at int64) (LockInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(owner) == "" {
		return LockInfo{}, ErrInvalidOwner
	}

	if m.lockOwner != "" && m.lockOwner != owner && at < m.lockExpiresAt {
		return LockInfo{}, ErrLockHeld
	}

	// A lease that expired may be taken over, but only when the previous
	// executor left a clean state. A dirty runner must be repaired or rolled
	// back before anyone else can hold the lock.
	if m.lockOwner != owner && m.dirty {
		return LockInfo{}, ErrDirtyState
	}

	m.lockOwner = owner
	m.lockExpiresAt = at + m.cfg.LeaseTicks
	return LockInfo{
		Owner:     m.lockOwner,
		ExpiresAt: m.lockExpiresAt,
		Held:      true,
	}, nil
}

// Unlock releases the execution lease.
func (m *MigrationVersionRunner) Unlock(owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.lockOwner == "" || m.lockOwner != owner {
		return ErrLockNotHeld
	}

	m.lockOwner = ""
	m.lockExpiresAt = 0
	return nil
}

// MarkFailed records a failed migration and blocks further execution.
func (m *MigrationVersionRunner) MarkFailed(owner string, version int, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.isHolderLocked(owner) {
		return ErrLockNotHeld
	}
	if m.dirty {
		return ErrDirtyState
	}
	if strings.TrimSpace(reason) == "" {
		return ErrInvalidReason
	}
	if version != m.lastVersionLocked()+1 {
		return ErrInvalidFailure
	}

	m.dirty = true
	m.dirtyVersion = version
	m.dirtyReason = reason
	return nil
}

// Repair records a manually verified version and clears the dirty state.
func (m *MigrationVersionRunner) Repair(owner string, version int, checksum string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.isHolderLocked(owner) {
		return ErrLockNotHeld
	}
	if !m.dirty || version != m.dirtyVersion {
		return ErrNotDirty
	}
	if strings.TrimSpace(checksum) == "" {
		return ErrInvalidMigration
	}

	m.applied = append(m.applied, appliedMigration{
		Version:  version,
		Checksum: checksum,
	})
	m.dirty = false
	m.dirtyVersion = 0
	m.dirtyReason = ""
	return nil
}

// Rollback removes every applied version above the target.
func (m *MigrationVersionRunner) Rollback(owner string, toVersion int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.isHolderLocked(owner) {
		return ErrLockNotHeld
	}

	last := m.lastVersionLocked()
	if toVersion != 0 && (toVersion < m.cfg.MinVersion || toVersion > last) {
		return ErrInvalidRollback
	}

	keep := toVersion
	if keep != 0 {
		keep -= m.cfg.MinVersion - 1
	}
	if keep < 0 || keep > len(m.applied) {
		return ErrInvalidRollback
	}

	truncated := make([]appliedMigration, keep)
	copy(truncated, m.applied[:keep])
	m.applied = truncated

	// An explicit rollback also dismisses the dirty marker so the runner can
	// be driven forward again afterwards.
	m.dirty = false
	m.dirtyVersion = 0
	m.dirtyReason = ""
	return nil
}

// Applied lists the applied versions in ascending order.
func (m *MigrationVersionRunner) Applied() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.appliedVersionsLocked()
}

// Snapshot serialises applied versions, checksums, dirty state and lock state.
func (m *MigrationVersionRunner) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	payload := snapshotPayload{
		Applied:       make([]appliedMigration, len(m.applied)),
		Dirty:         m.dirty,
		DirtyVersion:  m.dirtyVersion,
		DirtyReason:   m.dirtyReason,
		LockOwner:     m.lockOwner,
		LockExpiresAt: m.lockExpiresAt,
	}
	copy(payload.Applied, m.applied)

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces runner state from a snapshot payload.
func (m *MigrationVersionRunner) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}

	// Validate into local variables first; a bad payload must leave the
	// existing state fully usable.
	applied := make([]appliedMigration, len(payload.Applied))
	copy(applied, payload.Applied)
	for i, entry := range applied {
		expected := m.cfg.MinVersion + i
		if entry.Version != expected {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(entry.Checksum) == "" {
			return ErrBadSnapshot
		}
	}
	if payload.Dirty {
		if payload.DirtyVersion != m.cfg.MinVersion+len(applied) ||
			strings.TrimSpace(payload.DirtyReason) == "" {
			return ErrBadSnapshot
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.applied = applied
	m.dirty = payload.Dirty
	m.dirtyVersion = payload.DirtyVersion
	m.dirtyReason = payload.DirtyReason
	m.lockOwner = payload.LockOwner
	m.lockExpiresAt = payload.LockExpiresAt
	return nil
}

// normalize performs every batch-level validation that does not depend on the
// recorded applied set and returns the migrations sorted by version. The
// caller must hold m.mu.
func (m *MigrationVersionRunner) normalize(pending []Migration) ([]Migration, error) {
	if len(pending) == 0 {
		return nil, ErrNoPending
	}
	if len(pending) > m.cfg.MaxBatch {
		return nil, ErrBatchTooLarge
	}

	batch := make([]Migration, len(pending))
	copy(batch, pending)
	seen := make(map[int]struct{}, len(batch))
	for _, entry := range batch {
		if entry.Version < m.cfg.MinVersion || entry.Version > m.cfg.MaxVersion {
			return nil, ErrVersionRange
		}
		if strings.TrimSpace(entry.Name) == "" || strings.TrimSpace(entry.Checksum) == "" {
			return nil, ErrInvalidMigration
		}
		if _, dup := seen[entry.Version]; dup {
			return nil, ErrDuplicateVersion
		}
		seen[entry.Version] = struct{}{}
	}

	sort.SliceStable(batch, func(i, j int) bool {
		return batch[i].Version < batch[j].Version
	})
	return batch, nil
}

// heldByLocked reports whether owner currently holds a live lease. The caller
// must hold m.mu.
func (m *MigrationVersionRunner) heldByLocked(owner string, at int64) bool {
	if owner == "" || m.lockOwner == "" || m.lockOwner != owner {
		return false
	}
	return at < m.lockExpiresAt
}

// isHolderLocked reports whether owner is the recorded lock holder. It is used
// by holder-only operations that do not carry a clock timestamp and therefore
// cannot evaluate lease expiry. The caller must hold m.mu.
func (m *MigrationVersionRunner) isHolderLocked(owner string) bool {
	return owner != "" && m.lockOwner != "" && m.lockOwner == owner
}

// lastVersionLocked returns the highest applied version, or MinVersion-1 when
// nothing has been applied yet. The caller must hold m.mu.
func (m *MigrationVersionRunner) lastVersionLocked() int {
	if len(m.applied) == 0 {
		return m.cfg.MinVersion - 1
	}
	return m.applied[len(m.applied)-1].Version
}

// findAppliedLocked looks up an applied record by version. The caller must
// hold m.mu.
func (m *MigrationVersionRunner) findAppliedLocked(version int) (appliedMigration, bool) {
	index := version - m.cfg.MinVersion
	if index < 0 || index >= len(m.applied) {
		return appliedMigration{}, false
	}
	if m.applied[index].Version != version {
		return appliedMigration{}, false
	}
	return m.applied[index], true
}

// appliedVersionsLocked returns a defensive copy of the applied version
// numbers. The caller must hold m.mu.
func (m *MigrationVersionRunner) appliedVersionsLocked() []int {
	out := make([]int, len(m.applied))
	for i, entry := range m.applied {
		out[i] = entry.Version
	}
	return out
}
