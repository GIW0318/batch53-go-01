package task

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

var (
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

// interval is a half-open [start, end) byte range of staged data.
type interval struct {
	start int64
	end   int64
}

// blobTask is the mutable internal state of one deduplicated download.
type blobTask struct {
	digest   string
	size     int64
	state    BlobTaskState
	written  int64
	verified int64
	waiters  map[string]struct{}
	version  uint64
	spans    []interval
}

func (t *blobTask) view() BlobTask {
	return BlobTask{
		Digest:   t.digest,
		Size:     t.size,
		State:    t.state,
		Written:  t.written,
		Verified: t.verified,
		Waiters:  len(t.waiters),
		Version:  t.version,
	}
}

// BlobFetchScheduler deduplicates blob downloads by digest, accepts chunks by
// offset and verifies the finished blob.
type BlobFetchScheduler struct {
	mu           sync.Mutex
	opts         SchedulerOptions
	tasks        map[string]*blobTask
	diskFree     int64
	queued       int
	active       int
	verified     int
	cancelled    int
	bytesWritten int64
	stagedBytes  int64
	mismatches   int
}

// NewBlobFetchScheduler builds an empty scheduler with the given limits.
func NewBlobFetchScheduler(opts SchedulerOptions) *BlobFetchScheduler {
	return &BlobFetchScheduler{
		opts:     opts,
		tasks:    make(map[string]*blobTask),
		diskFree: opts.DiskFree,
	}
}

func validDigest(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	for _, c := range digest {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

// overlap returns how many bytes of [start, end) are already covered.
func overlap(spans []interval, start, end int64) int64 {
	var total int64
	for _, sp := range spans {
		if sp.end <= start {
			continue
		}
		if sp.start >= end {
			break
		}
		lo := sp.start
		if start > lo {
			lo = start
		}
		hi := sp.end
		if end < hi {
			hi = end
		}
		total += hi - lo
	}
	return total
}

// insertSpan merges [start, end) into the sorted disjoint span list.
func insertSpan(spans []interval, start, end int64) []interval {
	out := make([]interval, 0, len(spans)+1)
	i := 0
	for i < len(spans) && spans[i].end < start {
		out = append(out, spans[i])
		i++
	}
	for i < len(spans) && spans[i].start <= end {
		if spans[i].start < start {
			start = spans[i].start
		}
		if spans[i].end > end {
			end = spans[i].end
		}
		i++
	}
	out = append(out, interval{start: start, end: end})
	return append(out, spans[i:]...)
}

// Enqueue registers one blob for the owner, sharing an existing task.
func (s *BlobFetchScheduler) Enqueue(digest string, size int64, owner string) (BlobTask, error) {
	if !validDigest(digest) {
		return BlobTask{}, ErrInvalidDigest
	}
	if strings.TrimSpace(owner) == "" {
		return BlobTask{}, ErrInvalidOwner
	}
	if size <= 0 {
		return BlobTask{}, ErrInvalidSize
	}
	if s.opts.MaxBlobSize > 0 && size > s.opts.MaxBlobSize {
		return BlobTask{}, ErrBlobTooLarge
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if t, ok := s.tasks[digest]; ok {
		if t.state == TaskCancelled {
			t.state = TaskQueued
			s.queued++
		}
		t.waiters[owner] = struct{}{}
		t.version++
		return t.view(), nil
	}

	t := &blobTask{
		digest:  digest,
		size:    size,
		state:   TaskQueued,
		waiters: map[string]struct{}{owner: {}},
		version: 1,
	}
	s.tasks[digest] = t
	s.queued++
	return t.view(), nil
}

// Start moves a queued blob task into the active state.
func (s *BlobFetchScheduler) Start(digest string) (BlobTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, ok := s.tasks[digest]
	if !ok {
		return BlobTask{}, ErrTaskNotFound
	}
	switch t.state {
	case TaskActive, TaskVerified:
		return t.view(), nil
	case TaskCancelled:
		return BlobTask{}, ErrTaskCancelled
	}
	if s.opts.MaxActive > 0 && s.active >= s.opts.MaxActive {
		return BlobTask{}, ErrTooManyActive
	}
	if s.diskFree < t.size-t.written {
		return BlobTask{}, ErrDiskQuota
	}
	t.state = TaskActive
	t.version++
	s.queued--
	s.active++
	return t.view(), nil
}

// WriteChunk stores one blob fragment at the given offset.
func (s *BlobFetchScheduler) WriteChunk(digest string, offset int64, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, ok := s.tasks[digest]
	if !ok {
		return ErrTaskNotFound
	}
	if t.state != TaskActive {
		return ErrTaskNotActive
	}
	if offset < 0 || offset+int64(len(data)) > t.size {
		return ErrOffsetOutOfRange
	}
	if len(data) == 0 {
		return nil
	}
	end := offset + int64(len(data))
	added := int64(len(data)) - overlap(t.spans, offset, end)
	if added == 0 {
		return nil
	}
	if s.opts.StagingLimit > 0 && s.stagedBytes+added > s.opts.StagingLimit {
		return ErrStagingLimit
	}
	t.spans = insertSpan(t.spans, offset, end)
	t.written += added
	s.stagedBytes += added
	s.bytesWritten += added
	return nil
}

// Verify checks the full blob against the expected digest.
func (s *BlobFetchScheduler) Verify(digest string, sum string) (BlobTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, ok := s.tasks[digest]
	if !ok {
		return BlobTask{}, ErrTaskNotFound
	}
	if t.state != TaskActive {
		return BlobTask{}, ErrTaskNotActive
	}
	if t.written < t.size {
		return BlobTask{}, ErrIncomplete
	}
	t.version++
	if sum != t.digest {
		s.stagedBytes -= t.written
		t.written = 0
		t.verified = 0
		t.spans = nil
		t.state = TaskQueued
		s.active--
		s.queued++
		s.mismatches++
		return t.view(), ErrDigestMismatch
	}
	t.verified = t.size
	t.state = TaskVerified
	s.stagedBytes -= t.written
	s.active--
	s.verified++
	return t.view(), nil
}

// Cancel removes one waiter and stops the task when nobody is waiting.
func (s *BlobFetchScheduler) Cancel(digest, owner string) (BlobTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	t, ok := s.tasks[digest]
	if !ok {
		return BlobTask{}, ErrTaskNotFound
	}
	if _, ok := t.waiters[owner]; !ok {
		return BlobTask{}, ErrNotWaiter
	}
	delete(t.waiters, owner)
	t.version++
	if len(t.waiters) > 0 {
		return t.view(), nil
	}
	switch t.state {
	case TaskQueued:
		s.queued--
	case TaskActive:
		s.active--
	default:
		return t.view(), nil
	}
	s.stagedBytes -= t.written
	t.written = 0
	t.spans = nil
	t.state = TaskCancelled
	s.cancelled++
	return t.view(), nil
}

// Task returns the current task of one digest.
func (s *BlobFetchScheduler) Task(digest string) (BlobTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[digest]
	if !ok {
		return BlobTask{}, false
	}
	return t.view(), true
}

// SetDiskFree updates the free space available for new downloads.
func (s *BlobFetchScheduler) SetDiskFree(bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.diskFree = bytes
}

// Stats reports the current counters.
func (s *BlobFetchScheduler) Stats() SchedulerStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SchedulerStats{
		Queued:       s.queued,
		Active:       s.active,
		Verified:     s.verified,
		Cancelled:    s.cancelled,
		BytesWritten: s.bytesWritten,
		StagedBytes:  s.stagedBytes,
		Mismatches:   s.mismatches,
	}
}

type snapshotSpan [2]int64

type snapshotTask struct {
	Digest   string         `json:"digest"`
	Size     int64          `json:"size"`
	State    BlobTaskState  `json:"state"`
	Written  int64          `json:"written"`
	Verified int64          `json:"verified"`
	Waiters  []string       `json:"waiters"`
	Version  uint64         `json:"version"`
	Spans    []snapshotSpan `json:"spans"`
}

type snapshot struct {
	Options  SchedulerOptions `json:"options"`
	DiskFree int64            `json:"disk_free"`
	Stats    SchedulerStats   `json:"stats"`
	Tasks    []snapshotTask   `json:"tasks"`
}

// Snapshot serialises the tasks together with the scheduler limits.
func (s *BlobFetchScheduler) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap := snapshot{
		Options:  s.opts,
		DiskFree: s.diskFree,
		Stats: SchedulerStats{
			Queued:       s.queued,
			Active:       s.active,
			Verified:     s.verified,
			Cancelled:    s.cancelled,
			BytesWritten: s.bytesWritten,
			StagedBytes:  s.stagedBytes,
			Mismatches:   s.mismatches,
		},
		Tasks: make([]snapshotTask, 0, len(s.tasks)),
	}
	for _, t := range s.tasks {
		st := snapshotTask{
			Digest:   t.digest,
			Size:     t.size,
			State:    t.state,
			Written:  t.written,
			Verified: t.verified,
			Version:  t.version,
			Waiters:  make([]string, 0, len(t.waiters)),
			Spans:    make([]snapshotSpan, 0, len(t.spans)),
		}
		for owner := range t.waiters {
			st.Waiters = append(st.Waiters, owner)
		}
		for _, sp := range t.spans {
			st.Spans = append(st.Spans, snapshotSpan{sp.start, sp.end})
		}
		snap.Tasks = append(snap.Tasks, st)
	}
	return json.Marshal(snap)
}

// Restore replaces the scheduler state from a snapshot payload.
func (s *BlobFetchScheduler) Restore(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}

	tasks := make(map[string]*blobTask, len(snap.Tasks))
	var queued, active int
	var stagedBytes int64
	for _, st := range snap.Tasks {
		if !validDigest(st.Digest) || st.Size <= 0 || st.Version == 0 {
			return ErrBadSnapshot
		}
		switch st.State {
		case TaskQueued, TaskActive, TaskVerified, TaskCancelled:
		default:
			return ErrBadSnapshot
		}
		if _, dup := tasks[st.Digest]; dup {
			return ErrBadSnapshot
		}
		if st.Written < 0 || st.Written > st.Size || st.Verified < 0 || st.Verified > st.Size {
			return ErrBadSnapshot
		}
		t := &blobTask{
			digest:   st.Digest,
			size:     st.Size,
			state:    st.State,
			written:  st.Written,
			verified: st.Verified,
			waiters:  make(map[string]struct{}, len(st.Waiters)),
			version:  st.Version,
		}
		for _, owner := range st.Waiters {
			if strings.TrimSpace(owner) == "" {
				return ErrBadSnapshot
			}
			t.waiters[owner] = struct{}{}
		}
		var covered int64
		prevEnd := int64(-1)
		for _, sp := range st.Spans {
			if sp[0] < 0 || sp[1] <= sp[0] || sp[1] > st.Size || sp[0] < prevEnd {
				return ErrBadSnapshot
			}
			prevEnd = sp[1]
			covered += sp[1] - sp[0]
			t.spans = append(t.spans, interval{start: sp[0], end: sp[1]})
		}
		if (st.State == TaskQueued || st.State == TaskActive) && covered != st.Written {
			return ErrBadSnapshot
		}
		switch st.State {
		case TaskQueued:
			queued++
			stagedBytes += st.Written
		case TaskActive:
			active++
			stagedBytes += st.Written
		}
		tasks[st.Digest] = t
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts = snap.Options
	s.tasks = tasks
	s.diskFree = snap.DiskFree
	s.queued = queued
	s.active = active
	s.stagedBytes = stagedBytes
	s.verified = snap.Stats.Verified
	s.cancelled = snap.Stats.Cancelled
	s.bytesWritten = snap.Stats.BytesWritten
	s.mismatches = snap.Stats.Mismatches
	return nil
}
