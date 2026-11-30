package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrFileNotFound  = errors.New("log file not found")
	ErrUnknownHandle = errors.New("unknown file handle")
	ErrUnknownBatch  = errors.New("unknown batch")
	ErrTooManyFiles  = errors.New("too many open files")
	ErrLineTooLong   = errors.New("line exceeds batch byte limit")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// FileID is the identity of a collected file. It is composed of the device
// number, the inode number and a fingerprint of the file header.
type FileID struct {
	Device      uint64
	Inode       uint64
	Fingerprint string
}

// TailConfig bounds the resources used by the collector.
type TailConfig struct {
	MaxOpenFiles     int
	DedupWindow      int
	MaxBatchBytes    int
	FingerprintBytes int
}

// FileHandle is one registered file together with its checkpoint.
type FileHandle struct {
	ID              string
	Path            string
	Identity        FileID
	CommittedOffset int64
	ReadOffset      int64
	Size            int64
}

// Record is one complete line delivered to the caller. Length counts the
// delivered bytes including the line terminator.
type Record struct {
	Line   string
	Offset int64
	Length int
}

// Batch is one read result. Bytes counts the delivered line bytes including
// their line terminators.
type Batch struct {
	ID          string
	Handle      string
	Records     []Record
	StartOffset int64
	EndOffset   int64
	Bytes       int
}

// TailStats reports the collector wide counters.
type TailStats struct {
	OpenFiles      int
	Batches        int
	Records        int
	CommittedBytes int64
	Duplicates     int
	Resets         int
}

// LogTailCheckpoint keeps the file identities and the committed offsets.
type LogTailCheckpoint struct {
	cfg TailConfig
}

// NewLogTailCheckpoint builds an empty checkpoint ledger.
func NewLogTailCheckpoint(cfg TailConfig) *LogTailCheckpoint {
	return &LogTailCheckpoint{cfg: cfg}
}

// Discover registers a file and returns its handle.
func (c *LogTailCheckpoint) Discover(path string) (FileHandle, error) {
	return FileHandle{}, errNotImplemented
}

// ReadBatch reads complete lines from the current read position of a handle.
func (c *LogTailCheckpoint) ReadBatch(handle string) (Batch, error) {
	return Batch{}, errNotImplemented
}

// Commit advances the committed offset of the batch once.
func (c *LogTailCheckpoint) Commit(batchID string) error {
	return errNotImplemented
}

// Reopen re-stats a handle after rotation, truncation or restart.
func (c *LogTailCheckpoint) Reopen(handle string) (FileHandle, error) {
	return FileHandle{}, errNotImplemented
}

// Pending reports the bytes between the committed offset and the file end.
func (c *LogTailCheckpoint) Pending(handle string) (int64, error) {
	return 0, errNotImplemented
}

// Close releases a handle and its open file slot.
func (c *LogTailCheckpoint) Close(handle string) error {
	return errNotImplemented
}

// Stats returns the collector counters.
func (c *LogTailCheckpoint) Stats() TailStats {
	return TailStats{}
}

// Handles lists the registered handles ordered by identifier.
func (c *LogTailCheckpoint) Handles() []FileHandle {
	return nil
}

// Snapshot serialises the checkpoint ledger.
func (c *LogTailCheckpoint) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (c *LogTailCheckpoint) Restore(data []byte) error {
	return errNotImplemented
}
