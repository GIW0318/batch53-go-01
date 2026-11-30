package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig        = errors.New("invalid coordinator configuration")
	ErrInvalidExportID      = errors.New("invalid export id")
	ErrNoShards             = errors.New("export request carries no shards")
	ErrDuplicateShard       = errors.New("duplicate shard in export request")
	ErrDuplicateShardID     = errors.New("shard already registered")
	ErrInvalidShard         = errors.New("invalid shard declaration")
	ErrUnknownShard         = errors.New("shard is not part of the export")
	ErrShardNotFound        = errors.New("registered shard not found")
	ErrExportLimit          = errors.New("concurrent export limit reached")
	ErrExportExists         = errors.New("export id already used")
	ErrUnknownExport        = errors.New("export session not found")
	ErrShardLimit           = errors.New("shard count limit reached")
	ErrByteLimit            = errors.New("export byte budget exhausted")
	ErrShardVersionMismatch = errors.New("shard snapshot does not match the session version")
	ErrNotPinned            = errors.New("shard is not pinned")
	ErrShardExhausted       = errors.New("shard payload already read")
	ErrIncomplete           = errors.New("not all shards are pinned")
	ErrAlreadyCommitted     = errors.New("export already committed")
	ErrAlreadyAborted       = errors.New("export already aborted")
	ErrSessionClosed        = errors.New("export session is closed")
	ErrVersionRegression    = errors.New("logical version must increase")
	ErrNoVersion            = errors.New("no logical version has been selected")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

const (
	// DefaultMaxConcurrentExports is the default number of open export
	// sessions.
	DefaultMaxConcurrentExports = 4

	// DefaultMaxShardsPerExport is the default number of shards one export
	// may pin.
	DefaultMaxShardsPerExport = 16

	// DefaultMaxBytesPerExport is the default byte budget of one export.
	DefaultMaxBytesPerExport int64 = 1 << 20

	// DefaultPageSize is the default number of bytes returned by one read.
	DefaultPageSize = 32
)

// CoordinatorConfig carries the capacity limits of the coordinator.
type CoordinatorConfig struct {
	MaxConcurrentExports int
	MaxShardsPerExport   int
	MaxBytesPerExport    int64
	PageSize             int
}

// CoordinatorLimits is the effective limit set of a coordinator.
type CoordinatorLimits struct {
	MaxConcurrentExports int
	MaxShardsPerExport   int
	MaxBytesPerExport    int64
	PageSize             int
}

// SessionState is the lifecycle state of an export session.
type SessionState string

const (
	// StateOpen accepts pins, reads and a final commit or abort.
	StateOpen SessionState = "open"
	// StateCommitted is terminal.
	StateCommitted SessionState = "committed"
	// StateAborted is terminal.
	StateAborted SessionState = "aborted"
)

// ShardInfo is the registered snapshot of one shard.
type ShardInfo struct {
	ID      string
	Version int64
	Size    int64
}

// ExportSession is the current view of one export.
type ExportSession struct {
	ExportID  string
	Version   int64
	State     SessionState
	Shards    []string
	Pinned    []string
	Reads     int
	Bytes     int64
	StartedAt time.Time
}

// ReadChunk is one page of a pinned shard snapshot.
type ReadChunk struct {
	ExportID string
	Shard    string
	Offset   int64
	Data     []byte
	Done     bool
}

// Manifest is written before an export is marked complete.
type Manifest struct {
	ExportID  string
	Version   int64
	Shards    []string
	Bytes     int64
	CreatedAt time.Time
}

// ExportSnapshotCoordinator pins every shard of an export to one logical
// version and produces a single consistent manifest.
type ExportSnapshotCoordinator struct {
	mu  sync.Mutex
	cfg CoordinatorConfig
	now time.Time
}

// NewExportSnapshotCoordinator builds an empty coordinator with the given
// limits.
func NewExportSnapshotCoordinator(cfg CoordinatorConfig) *ExportSnapshotCoordinator {
	return &ExportSnapshotCoordinator{cfg: cfg}
}

// Limits returns the effective capacity limits.
func (c *ExportSnapshotCoordinator) Limits() CoordinatorLimits {
	return CoordinatorLimits{}
}

// SetNow injects the clock used for session timestamps.
func (c *ExportSnapshotCoordinator) SetNow(now time.Time) {
}

// AdvanceVersion moves the current logical version forward.
func (c *ExportSnapshotCoordinator) AdvanceVersion(version int64) error {
	return errNotImplemented
}

// CurrentVersion reports the logical version new exports start from.
func (c *ExportSnapshotCoordinator) CurrentVersion() int64 {
	return 0
}

// RegisterShard registers one shard snapshot at a logical version.
func (c *ExportSnapshotCoordinator) RegisterShard(id string, version int64, payload []byte) error {
	return errNotImplemented
}

// ExpireShard marks a registered shard snapshot as no longer readable. An
// open export that still needs the snapshot fails as a whole.
func (c *ExportSnapshotCoordinator) ExpireShard(shardID string) error {
	return errNotImplemented
}

// Begin opens an export session over the requested shards.
func (c *ExportSnapshotCoordinator) Begin(exportID string, shards []string) (ExportSession, error) {
	return ExportSession{}, errNotImplemented
}

// PinShard pins one shard of an export to the session version.
func (c *ExportSnapshotCoordinator) PinShard(exportID, shardID string) error {
	return errNotImplemented
}

// ReadShard returns the next page of a pinned shard snapshot.
func (c *ExportSnapshotCoordinator) ReadShard(exportID, shardID string) (ReadChunk, error) {
	return ReadChunk{}, errNotImplemented
}

// Commit writes the manifest and closes a fully pinned session.
func (c *ExportSnapshotCoordinator) Commit(exportID string) (Manifest, error) {
	return Manifest{}, errNotImplemented
}

// Abort closes a session without writing a manifest.
func (c *ExportSnapshotCoordinator) Abort(exportID string) error {
	return errNotImplemented
}

// Status returns the current view of one export session.
func (c *ExportSnapshotCoordinator) Status(exportID string) (ExportSession, error) {
	return ExportSession{}, errNotImplemented
}

// ManifestOf returns the manifest of a committed export.
func (c *ExportSnapshotCoordinator) ManifestOf(exportID string) (Manifest, bool) {
	return Manifest{}, false
}

// Snapshot serialises shards, sessions, manifests and the logical version.
func (c *ExportSnapshotCoordinator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the coordinator from a snapshot payload.
func (c *ExportSnapshotCoordinator) Restore(data []byte) error {
	return errNotImplemented
}
