package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDigest    = errors.New("invalid blob digest")
	ErrInvalidOwner     = errors.New("invalid owner")
	ErrInvalidSize      = errors.New("invalid blob size")
	ErrBlobTooLarge     = errors.New("blob exceeds the size limit")
	ErrTaskNotFound     = errors.New("blob task not found")
	ErrTaskNotActive    = errors.New("blob task is not active")
	ErrTaskCancelled    = errors.New("blob task is cancelled")
	ErrTooManyActive    = errors.New("too many active blob tasks")
	ErrOffsetOutOfRange = errors.New("chunk offset out of range")
	ErrStagingLimit     = errors.New("staging byte limit reached")
	ErrDigestMismatch   = errors.New("blob digest mismatch")
	ErrIncomplete       = errors.New("blob has not been fully written")
	ErrNotWaiter        = errors.New("owner is not waiting on the blob task")
	ErrDiskQuota        = errors.New("disk quota exhausted")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// BlobTaskState is the download position of one blob task.
type BlobTaskState string

const (
	TaskQueued    BlobTaskState = "queued"
	TaskActive    BlobTaskState = "active"
	TaskVerified  BlobTaskState = "verified"
	TaskCancelled BlobTaskState = "cancelled"
)

// SchedulerOptions carries the hard limits of the fetch scheduler.
type SchedulerOptions struct {
	MaxActive    int
	MaxBlobSize  int64
	StagingLimit int64
	DiskFree     int64
}

// BlobTask is the observable description of one blob download.
type BlobTask struct {
	Digest   string
	Size     int64
	State    BlobTaskState
	Written  int64
	Verified int64
	Waiters  int
	Version  uint64
}

// SchedulerStats reports the counters and the staged byte usage.
type SchedulerStats struct {
	Queued       int
	Active       int
	Verified     int
	Cancelled    int
	BytesWritten int64
	StagedBytes  int64
	Mismatches   int
}

// BlobFetchScheduler deduplicates blob downloads by digest, accepts chunks by
// offset and verifies the finished blob.
type BlobFetchScheduler struct {
	mu   sync.Mutex
	opts SchedulerOptions
}

// NewBlobFetchScheduler builds an empty scheduler with the given limits.
func NewBlobFetchScheduler(opts SchedulerOptions) *BlobFetchScheduler {
	return &BlobFetchScheduler{opts: opts}
}

// Enqueue registers one blob for the owner, sharing an existing task.
func (s *BlobFetchScheduler) Enqueue(digest string, size int64, owner string) (BlobTask, error) {
	return BlobTask{}, errNotImplemented
}

// Start moves a queued blob task into the active state.
func (s *BlobFetchScheduler) Start(digest string) (BlobTask, error) {
	return BlobTask{}, errNotImplemented
}

// WriteChunk stores one blob fragment at the given offset.
func (s *BlobFetchScheduler) WriteChunk(digest string, offset int64, data []byte) error {
	return errNotImplemented
}

// Verify checks the full blob against the expected digest.
func (s *BlobFetchScheduler) Verify(digest string, sum string) (BlobTask, error) {
	return BlobTask{}, errNotImplemented
}

// Cancel removes one waiter and stops the task when nobody is waiting.
func (s *BlobFetchScheduler) Cancel(digest, owner string) (BlobTask, error) {
	return BlobTask{}, errNotImplemented
}

// Task returns the current task of one digest.
func (s *BlobFetchScheduler) Task(digest string) (BlobTask, bool) {
	return BlobTask{}, false
}

// SetDiskFree updates the free space available for new downloads.
func (s *BlobFetchScheduler) SetDiskFree(bytes int64) {
}

// Stats reports the current counters.
func (s *BlobFetchScheduler) Stats() SchedulerStats {
	return SchedulerStats{}
}

// Snapshot serialises the tasks together with the scheduler limits.
func (s *BlobFetchScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the scheduler state from a snapshot payload.
func (s *BlobFetchScheduler) Restore(data []byte) error {
	return errNotImplemented
}
