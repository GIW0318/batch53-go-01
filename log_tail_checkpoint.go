package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"syscall"
)

var (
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

type dedupKey struct {
	Device      uint64
	Inode       uint64
	Fingerprint string
	Offset      int64
}

type inodeKey struct {
	Device uint64
	Inode  uint64
}

type identityAnchor struct {
	Identity FileID
	Coverage int64
}

func keyFor(id FileID, offset int64) dedupKey {
	return dedupKey{
		Device:      id.Device,
		Inode:       id.Inode,
		Fingerprint: id.Fingerprint,
		Offset:      offset,
	}
}

type dedupWindow struct {
	capacity int
	entries  []dedupKey
	set      map[dedupKey]struct{}
}

func newDedupWindow(capacity int) dedupWindow {
	if capacity < 0 {
		capacity = 0
	}
	return dedupWindow{
		capacity: capacity,
		set:      make(map[dedupKey]struct{}, capacity),
	}
}

func (d *dedupWindow) contains(key dedupKey) bool {
	_, ok := d.set[key]
	return ok
}

func (d *dedupWindow) add(key dedupKey) {
	if d.capacity == 0 {
		return
	}
	if _, ok := d.set[key]; ok {
		return
	}
	if len(d.entries) >= d.capacity {
		oldest := d.entries[0]
		delete(d.set, oldest)
		copy(d.entries, d.entries[1:])
		d.entries = d.entries[:len(d.entries)-1]
	}
	d.entries = append(d.entries, key)
	d.set[key] = struct{}{}
}

func (d dedupWindow) clone() dedupWindow {
	clone := newDedupWindow(d.capacity)
	clone.entries = append(clone.entries, d.entries...)
	for _, key := range d.entries {
		clone.set[key] = struct{}{}
	}
	return clone
}

type batchState struct {
	Batch
	identity   FileID
	generation uint64
	committed  bool
}

type tailHandle struct {
	FileHandle
	file                *os.File
	fingerprintCoverage int64
	generation          uint64
	useDedup            bool
	bypassDedup         bool
	batches             []*batchState
	commitCursor        int
}

// LogTailCheckpoint keeps the file identities and the committed offsets.
type LogTailCheckpoint struct {
	mu sync.Mutex

	cfg TailConfig

	handles map[string]*tailHandle
	paths   map[string]string
	batches map[string]*batchState
	anchors map[inodeKey]identityAnchor
	nextID  uint64

	dedup dedupWindow
	stats TailStats
}

// NewLogTailCheckpoint builds an empty checkpoint ledger.
func NewLogTailCheckpoint(cfg TailConfig) *LogTailCheckpoint {
	return &LogTailCheckpoint{
		cfg:     cfg,
		handles: make(map[string]*tailHandle),
		paths:   make(map[string]string),
		batches: make(map[string]*batchState),
		anchors: make(map[inodeKey]identityAnchor),
		nextID:  1,
		dedup:   newDedupWindow(cfg.DedupWindow),
	}
}

func unixIdentity(info os.FileInfo) (device uint64, inode uint64, links uint64, err error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, 0, fmt.Errorf("unsupported file stat type %T", info.Sys())
	}
	return uint64(st.Dev), uint64(st.Ino), uint64(st.Nlink), nil
}

func fileFingerprint(f *os.File, limit int) (string, error) {
	if limit < 0 {
		limit = 0
	}
	h := sha256.New()
	buf := make([]byte, 32*1024)
	var offset int64
	remaining := int64(limit)
	for remaining > 0 {
		n := int64(len(buf))
		if remaining < n {
			n = remaining
		}
		read, err := f.ReadAt(buf[:int(n)], offset)
		if read > 0 {
			_, _ = h.Write(buf[:read])
			offset += int64(read)
			remaining -= int64(read)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", err
		}
		if read == 0 {
			break
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func inspectFile(path string, fingerprintBytes int) (*os.File, FileID, int64, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, FileID{}, 0, 0, ErrFileNotFound
		}
		return nil, FileID{}, 0, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, FileID{}, 0, 0, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, FileID{}, 0, 0, ErrFileNotFound
	}
	device, inode, _, err := unixIdentity(info)
	if err != nil {
		_ = f.Close()
		return nil, FileID{}, 0, 0, err
	}
	fingerprint, err := fileFingerprint(f, fingerprintBytes)
	if err != nil {
		_ = f.Close()
		return nil, FileID{}, 0, 0, err
	}
	coverage := int64(fingerprintBytes)
	if coverage < 0 {
		coverage = 0
	}
	if info.Size() < coverage {
		coverage = info.Size()
	}
	return f, FileID{Device: device, Inode: inode, Fingerprint: fingerprint}, info.Size(), coverage, nil
}

func statSizeAndLinks(f *os.File) (int64, uint64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	_, _, links, err := unixIdentity(info)
	if err != nil {
		return 0, 0, err
	}
	return info.Size(), links, nil
}

func hasCompleteLine(f *os.File, start, size int64) (bool, error) {
	if start >= size {
		return false, nil
	}
	buf := make([]byte, 32*1024)
	offset := start
	for offset < size {
		n := int64(len(buf))
		if size-offset < n {
			n = size - offset
		}
		read, err := f.ReadAt(buf[:int(n)], offset)
		if read > 0 {
			if bytes.IndexByte(buf[:read], '\n') >= 0 {
				return true, nil
			}
			offset += int64(read)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return false, nil
			}
			return false, err
		}
		if read == 0 {
			return false, nil
		}
	}
	return false, nil
}

func (c *LogTailCheckpoint) nextHandleIDLocked() string {
	id := fmt.Sprintf("h-%d", c.nextID)
	c.nextID++
	return id
}

func (c *LogTailCheckpoint) nextBatchIDLocked() string {
	id := fmt.Sprintf("b-%d", c.nextID)
	c.nextID++
	return id
}

func (h *tailHandle) clearReadQueueLocked() {
	h.batches = nil
	h.commitCursor = 0
}

func (c *LogTailCheckpoint) resetSameIdentityLocked(h *tailHandle, size int64, clearCommitted bool) {
	if clearCommitted {
		h.CommittedOffset = 0
	}
	h.ReadOffset = h.CommittedOffset
	h.Size = size
	h.generation++
	h.bypassDedup = true
	h.clearReadQueueLocked()
	c.stats.Resets++
}

func fingerprintPrefixMatches(f *os.File, coverage int64, expected string) (bool, error) {
	if coverage < 0 || int64(int(coverage)) != coverage {
		return false, nil
	}
	prefix, err := fileFingerprint(f, int(coverage))
	if err != nil {
		return false, err
	}
	return prefix == expected, nil
}

func inodeKeyFor(id FileID) inodeKey {
	return inodeKey{Device: id.Device, Inode: id.Inode}
}

func canonicalIdentity(anchors map[inodeKey]identityAnchor, f *os.File, id FileID, size, coverage int64) (FileID, int64, error) {
	key := inodeKeyFor(id)
	anchor, ok := anchors[key]
	if !ok {
		anchors[key] = identityAnchor{Identity: id, Coverage: coverage}
		return id, coverage, nil
	}
	if id == anchor.Identity {
		if coverage > anchor.Coverage {
			anchor.Coverage = coverage
			anchors[key] = anchor
		}
		return anchor.Identity, anchor.Coverage, nil
	}
	if anchor.Coverage == 0 {
		anchors[key] = identityAnchor{Identity: id, Coverage: coverage}
		return id, coverage, nil
	}
	if size >= anchor.Coverage {
		matches, err := fingerprintPrefixMatches(f, anchor.Coverage, anchor.Identity.Fingerprint)
		if err != nil {
			return FileID{}, 0, err
		}
		if matches {
			return anchor.Identity, anchor.Coverage, nil
		}
	}
	anchors[key] = identityAnchor{Identity: id, Coverage: coverage}
	return id, coverage, nil
}

func (c *LogTailCheckpoint) canonicalIdentityLocked(f *os.File, id FileID, size, coverage int64) (FileID, int64, error) {
	return canonicalIdentity(c.anchors, f, id, size, coverage)
}

func (c *LogTailCheckpoint) adoptFileLocked(h *tailHandle, f *os.File, id FileID, size, coverage int64) {
	old := h.file
	h.file = f
	h.Identity = id
	h.fingerprintCoverage = coverage
	h.CommittedOffset = 0
	h.ReadOffset = 0
	h.Size = size
	h.generation++
	h.bypassDedup = false
	h.clearReadQueueLocked()
	if old != nil {
		_ = old.Close()
	}
	c.stats.Resets++
}

// syncHandleLocked notices rotation, inode reuse and truncation. The current
// descriptor is retained when the path disappeared, which allows an unlinked
// file to be drained through the still-valid handle.
func (c *LogTailCheckpoint) syncHandleLocked(h *tailHandle) error {
	if h.file == nil {
		return ErrFileNotFound
	}
	oldSize, oldLinks, err := statSizeAndLinks(h.file)
	if err != nil {
		return err
	}

	f, id, size, coverage, err := inspectFile(h.Path, c.cfg.FingerprintBytes)
	if err != nil {
		if errors.Is(err, ErrFileNotFound) {
			h.Size = oldSize
			if oldSize < h.CommittedOffset || oldSize < h.ReadOffset {
				c.resetSameIdentityLocked(h, oldSize, true)
			}
			return nil
		}
		return err
	}

	if oldLinks == 0 {
		// If a deleted file still has complete lines buffered in the old
		// descriptor, drain it before switching to a newly-created path.
		remaining, lineErr := hasCompleteLine(h.file, h.ReadOffset, oldSize)
		if lineErr == nil && remaining {
			_ = f.Close()
			h.Size = oldSize
			return nil
		}
		// The old inode is unlinked. A path entry with the same inode number
		// may therefore be inode reuse, not an append to the old file.
		c.anchors[inodeKeyFor(id)] = identityAnchor{Identity: id, Coverage: coverage}
	} else {
		id, coverage, err = c.canonicalIdentityLocked(f, id, size, coverage)
		if err != nil {
			_ = f.Close()
			return err
		}
	}

	if id != h.Identity {
		c.adoptFileLocked(h, f, id, size, coverage)
		return nil
	}

	_ = f.Close()
	h.Size = size
	if size < h.CommittedOffset || size < h.ReadOffset {
		c.resetSameIdentityLocked(h, size, true)
	}
	return nil
}

// Discover registers a file and returns its handle.
func (c *LogTailCheckpoint) Discover(path string) (FileHandle, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if existingID, ok := c.paths[path]; ok {
		h := c.handles[existingID]
		if h == nil {
			delete(c.paths, path)
		} else {
			oldSize, oldLinks, statErr := statSizeAndLinks(h.file)
			if statErr != nil {
				return FileHandle{}, statErr
			}
			f, id, size, coverage, err := inspectFile(path, c.cfg.FingerprintBytes)
			if err != nil {
				if errors.Is(err, ErrFileNotFound) {
					return h.FileHandle, nil
				}
				return FileHandle{}, err
			}
			if oldLinks == 0 {
				remaining, lineErr := hasCompleteLine(h.file, h.ReadOffset, oldSize)
				if lineErr == nil && remaining {
					_ = f.Close()
					h.Size = oldSize
					return h.FileHandle, nil
				}
				c.anchors[inodeKeyFor(id)] = identityAnchor{Identity: id, Coverage: coverage}
			} else {
				id, coverage, err = c.canonicalIdentityLocked(f, id, size, coverage)
				if err != nil {
					_ = f.Close()
					return FileHandle{}, err
				}
			}
			if id == h.Identity {
				_ = f.Close()
				h.Size = size
				if size < h.CommittedOffset || size < h.ReadOffset {
					c.resetSameIdentityLocked(h, size, true)
				}
				return h.FileHandle, nil
			}
			c.adoptFileLocked(h, f, id, size, coverage)
			return h.FileHandle, nil
		}
	}

	if c.cfg.MaxOpenFiles <= 0 || len(c.handles) >= c.cfg.MaxOpenFiles {
		return FileHandle{}, ErrTooManyFiles
	}

	f, id, size, coverage, err := inspectFile(path, c.cfg.FingerprintBytes)
	if err != nil {
		return FileHandle{}, err
	}
	id, coverage, err = c.canonicalIdentityLocked(f, id, size, coverage)
	if err != nil {
		_ = f.Close()
		return FileHandle{}, err
	}

	h := &tailHandle{
		FileHandle: FileHandle{
			ID:              c.nextHandleIDLocked(),
			Path:            path,
			Identity:        id,
			CommittedOffset: 0,
			ReadOffset:      0,
			Size:            size,
		},
		file:                f,
		fingerprintCoverage: coverage,
		generation:          1,
		useDedup:            true,
		bypassDedup:         false,
	}
	c.handles[h.ID] = h
	c.paths[path] = h.ID
	return h.FileHandle, nil
}

func (c *LogTailCheckpoint) ReadBatch(handle string) (Batch, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	h := c.handles[handle]
	if h == nil {
		return Batch{}, ErrUnknownHandle
	}
	if err := c.syncHandleLocked(h); err != nil {
		return Batch{}, err
	}
	if h.file == nil {
		return Batch{}, ErrFileNotFound
	}

	size := h.Size
	if current, err := h.file.Stat(); err == nil {
		size = current.Size()
		h.Size = size
	}
	if h.ReadOffset > size {
		h.ReadOffset = h.CommittedOffset
		if h.ReadOffset > size {
			h.ReadOffset = 0
			h.CommittedOffset = 0
			h.generation++
			h.bypassDedup = true
			h.clearReadQueueLocked()
			c.stats.Resets++
		}
	}

	start := h.ReadOffset
	lineStart := start
	scanPos := start
	batchEnd := start
	batchBytes := 0
	records := make([]Record, 0)
	duplicateCount := 0
	workingDedup := c.dedup.clone()
	consumed := false
	lineTooLong := false
	batchFull := false

	limit := c.cfg.MaxBatchBytes
	buf := make([]byte, 32*1024)

	for scanPos < size && !lineTooLong && !batchFull {
		chunkSize := int64(len(buf))
		if size-scanPos < chunkSize {
			chunkSize = size - scanPos
		}
		n, readErr := h.file.ReadAt(buf[:int(chunkSize)], scanPos)
		if n > 0 {
			chunkBase := scanPos
			chunk := buf[:n]
			off := 0
			for off < len(chunk) {
				idx := bytes.IndexByte(chunk[off:], '\n')
				if idx < 0 {
					scanPos = chunkBase + int64(len(chunk))
					if scanPos-lineStart > int64(limit) {
						lineTooLong = true
					}
					off = len(chunk)
					break
				}

				lineEnd := chunkBase + int64(off+idx) + 1
				lineLength := lineEnd - lineStart
				if lineLength > int64(limit) {
					lineTooLong = true
					break
				}
				if int64(batchBytes)+lineLength > int64(limit) {
					batchFull = true
					break
				}

				key := keyFor(h.Identity, lineStart)
				if h.useDedup && !h.bypassDedup && workingDedup.contains(key) {
					duplicateCount++
				} else {
					line := make([]byte, int(lineLength))
					if _, err := h.file.ReadAt(line, lineStart); err != nil && !errors.Is(err, io.EOF) {
						return Batch{}, err
					}
					records = append(records, Record{
						Line:   string(line[:len(line)-1]),
						Offset: lineStart,
						Length: int(lineLength),
					})
					batchBytes += int(lineLength)
					workingDedup.add(key)
				}

				consumed = true
				lineStart = lineEnd
				batchEnd = lineEnd
				off += idx + 1
			}
			if !lineTooLong && !batchFull {
				scanPos = chunkBase + int64(len(chunk))
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return Batch{}, readErr
		}
		if n == 0 {
			break
		}
	}

	if lineTooLong && !consumed {
		return Batch{}, ErrLineTooLong
	}

	c.dedup = workingDedup
	h.ReadOffset = batchEnd
	h.Size = size
	c.stats.Duplicates += duplicateCount
	c.stats.Records += len(records)
	c.stats.Batches++

	id := c.nextBatchIDLocked()
	batch := &batchState{
		Batch: Batch{
			ID:          id,
			Handle:      h.ID,
			Records:     records,
			StartOffset: start,
			EndOffset:   batchEnd,
			Bytes:       batchBytes,
		},
		identity:   h.Identity,
		generation: h.generation,
	}
	c.batches[id] = batch
	if batch.EndOffset > batch.StartOffset {
		h.batches = append(h.batches, batch)
	}
	result := batch.Batch
	batch.Records = nil
	return result, nil
}

// Commit advances the committed offset of the batch once. Batches may commit
// out of order; the committed offset moves only across the contiguous prefix
// of successfully committed batches.
func (c *LogTailCheckpoint) Commit(batchID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	b := c.batches[batchID]
	if b == nil {
		return ErrUnknownBatch
	}
	if b.committed {
		return nil
	}

	h := c.handles[b.Handle]
	if h == nil {
		return ErrUnknownHandle
	}
	if h.generation != b.generation || h.Identity != b.identity {
		// A rotation or reopen invalidated the old read generation. It must
		// never move the new file's offset.
		return nil
	}

	b.committed = true
	for h.commitCursor < len(h.batches) {
		next := h.batches[h.commitCursor]
		if !next.committed {
			break
		}
		if next.EndOffset > h.CommittedOffset {
			c.stats.CommittedBytes += next.EndOffset - h.CommittedOffset
			h.CommittedOffset = next.EndOffset
		}
		h.commitCursor++
	}
	return nil
}

// Reopen re-stats a handle after rotation, truncation or restart.
func (c *LogTailCheckpoint) Reopen(handle string) (FileHandle, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	h := c.handles[handle]
	if h == nil {
		return FileHandle{}, ErrUnknownHandle
	}
	oldSize, oldLinks, statErr := statSizeAndLinks(h.file)
	if statErr != nil {
		return FileHandle{}, statErr
	}

	f, id, size, coverage, err := inspectFile(h.Path, c.cfg.FingerprintBytes)
	if err != nil {
		if errors.Is(err, ErrFileNotFound) && h.file != nil {
			current, _, statErr := statSizeAndLinks(h.file)
			if statErr == nil {
				h.Size = current
				if current < h.CommittedOffset {
					c.resetSameIdentityLocked(h, current, true)
				} else {
					h.ReadOffset = h.CommittedOffset
					h.generation++
					h.bypassDedup = true
					h.clearReadQueueLocked()
				}
				return h.FileHandle, nil
			}
		}
		return FileHandle{}, err
	}
	if oldLinks == 0 {
		remaining, lineErr := hasCompleteLine(h.file, h.ReadOffset, oldSize)
		if lineErr == nil && remaining {
			_ = f.Close()
			h.Size = oldSize
			return h.FileHandle, nil
		}
		c.anchors[inodeKeyFor(id)] = identityAnchor{Identity: id, Coverage: coverage}
	} else {
		id, coverage, err = c.canonicalIdentityLocked(f, id, size, coverage)
		if err != nil {
			_ = f.Close()
			return FileHandle{}, err
		}
	}

	if id != h.Identity {
		c.adoptFileLocked(h, f, id, size, coverage)
	} else {
		_ = f.Close()
		h.Size = size
		if size < h.CommittedOffset {
			c.resetSameIdentityLocked(h, size, true)
		} else {
			h.ReadOffset = h.CommittedOffset
			h.generation++
			h.bypassDedup = true
			h.clearReadQueueLocked()
		}
	}
	return h.FileHandle, nil
}

// Pending reports the bytes between the committed offset and the file end.
func (c *LogTailCheckpoint) Pending(handle string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	h := c.handles[handle]
	if h == nil {
		return 0, ErrUnknownHandle
	}
	if err := c.syncHandleLocked(h); err != nil {
		return 0, err
	}
	if h.file == nil {
		return 0, ErrFileNotFound
	}
	if info, err := h.file.Stat(); err == nil {
		h.Size = info.Size()
	}
	pending := h.Size - h.CommittedOffset
	if pending < 0 {
		pending = 0
	}
	return pending, nil
}

// Close releases a handle and its open file slot.
func (c *LogTailCheckpoint) Close(handle string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	h := c.handles[handle]
	if h == nil {
		return ErrUnknownHandle
	}
	if h.file != nil {
		_ = h.file.Close()
		h.file = nil
	}
	delete(c.handles, handle)
	if current, ok := c.paths[h.Path]; ok && current == handle {
		delete(c.paths, h.Path)
	}
	return nil
}

// Stats returns the collector counters.
func (c *LogTailCheckpoint) Stats() TailStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.OpenFiles = len(c.handles)
	return stats
}

// Handles lists the registered handles ordered by identifier.
func (c *LogTailCheckpoint) Handles() []FileHandle {
	c.mu.Lock()
	defer c.mu.Unlock()

	handles := make([]FileHandle, 0, len(c.handles))
	for _, h := range c.handles {
		handles = append(handles, h.FileHandle)
	}
	sort.Slice(handles, func(i, j int) bool {
		return handles[i].ID < handles[j].ID
	})
	return handles
}

const snapshotMagic = "LTCKPT1\n"

type snapshotHandle struct {
	ID                  string `json:"id"`
	Path                string `json:"path"`
	Identity            FileID `json:"identity"`
	CommittedOffset     int64  `json:"committed_offset"`
	FingerprintCoverage int64  `json:"fingerprint_coverage"`
}

type snapshotDedup struct {
	Identity FileID `json:"identity"`
	Offset   int64  `json:"offset"`
}

type snapshotAnchor struct {
	Identity FileID `json:"identity"`
	Coverage int64  `json:"coverage"`
}

type snapshotBatch struct {
	ID          string `json:"id"`
	Handle      string `json:"handle"`
	StartOffset int64  `json:"start_offset"`
	EndOffset   int64  `json:"end_offset"`
	Bytes       int    `json:"bytes"`
}

type snapshotPayload struct {
	Version int              `json:"version"`
	NextID  uint64           `json:"next_id"`
	Handles []snapshotHandle `json:"handles"`
	Dedup   []snapshotDedup  `json:"dedup"`
	Anchors []snapshotAnchor `json:"anchors"`
	Batches []snapshotBatch  `json:"batches"`
	Stats   TailStats        `json:"stats"`
}

func validStats(stats TailStats) bool {
	return stats.OpenFiles >= 0 &&
		stats.Batches >= 0 &&
		stats.Records >= 0 &&
		stats.CommittedBytes >= 0 &&
		stats.Duplicates >= 0 &&
		stats.Resets >= 0
}

// Snapshot serialises the checkpoint ledger.
func (c *LogTailCheckpoint) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	ids := make([]string, 0, len(c.handles))
	for id := range c.handles {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	payload := snapshotPayload{
		Version: 1,
		NextID:  c.nextID,
		Handles: make([]snapshotHandle, 0, len(ids)),
		Dedup:   make([]snapshotDedup, 0, len(c.dedup.entries)),
		Anchors: make([]snapshotAnchor, 0, len(c.anchors)),
		Batches: make([]snapshotBatch, 0, len(c.batches)),
		Stats:   c.stats,
	}
	payload.Stats.OpenFiles = len(c.handles)
	for _, id := range ids {
		h := c.handles[id]
		payload.Handles = append(payload.Handles, snapshotHandle{
			ID:                  h.ID,
			Path:                h.Path,
			Identity:            h.Identity,
			CommittedOffset:     h.CommittedOffset,
			FingerprintCoverage: h.fingerprintCoverage,
		})
	}
	for _, key := range c.dedup.entries {
		payload.Dedup = append(payload.Dedup, snapshotDedup{
			Identity: FileID{
				Device:      key.Device,
				Inode:       key.Inode,
				Fingerprint: key.Fingerprint,
			},
			Offset: key.Offset,
		})
	}
	anchorKeys := make([]inodeKey, 0, len(c.anchors))
	for key := range c.anchors {
		anchorKeys = append(anchorKeys, key)
	}
	sort.Slice(anchorKeys, func(i, j int) bool {
		if anchorKeys[i].Device == anchorKeys[j].Device {
			return anchorKeys[i].Inode < anchorKeys[j].Inode
		}
		return anchorKeys[i].Device < anchorKeys[j].Device
	})
	for _, key := range anchorKeys {
		anchor := c.anchors[key]
		payload.Anchors = append(payload.Anchors, snapshotAnchor{
			Identity: anchor.Identity,
			Coverage: anchor.Coverage,
		})
	}
	batchIDs := make([]string, 0, len(c.batches))
	for id := range c.batches {
		batchIDs = append(batchIDs, id)
	}
	sort.Strings(batchIDs)
	for _, id := range batchIDs {
		batch := c.batches[id]
		if !batch.committed {
			continue
		}
		payload.Batches = append(payload.Batches, snapshotBatch{
			ID:          batch.ID,
			Handle:      batch.Handle,
			StartOffset: batch.StartOffset,
			EndOffset:   batch.EndOffset,
			Bytes:       batch.Bytes,
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	out := make([]byte, 0, len(snapshotMagic)+len(sum)+len(data))
	out = append(out, snapshotMagic...)
	out = append(out, sum[:]...)
	out = append(out, data...)
	return out, nil
}

// Restore replaces the ledger from a snapshot payload.
func (c *LogTailCheckpoint) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	header := len(snapshotMagic) + sha256.Size
	if len(data) < header || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(data[header:])
	if !bytes.Equal(sum[:], data[len(snapshotMagic):header]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data[header:], &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != 1 || !validStats(payload.Stats) {
		return ErrBadSnapshot
	}
	if c.cfg.MaxOpenFiles >= 0 && len(payload.Handles) > c.cfg.MaxOpenFiles {
		return ErrBadSnapshot
	}

	seenIDs := make(map[string]struct{}, len(payload.Handles))
	seenPaths := make(map[string]struct{}, len(payload.Handles))
	for _, sh := range payload.Handles {
		if sh.ID == "" || sh.Path == "" || sh.Identity.Fingerprint == "" || sh.CommittedOffset < 0 || sh.FingerprintCoverage < 0 {
			return ErrBadSnapshot
		}
		if _, ok := seenIDs[sh.ID]; ok {
			return ErrBadSnapshot
		}
		if _, ok := seenPaths[sh.Path]; ok {
			return ErrBadSnapshot
		}
		seenIDs[sh.ID] = struct{}{}
		seenPaths[sh.Path] = struct{}{}
	}

	dedupEntries := make([]dedupKey, 0, len(payload.Dedup))
	for _, entry := range payload.Dedup {
		if entry.Identity.Fingerprint == "" || entry.Offset < 0 {
			return ErrBadSnapshot
		}
		dedupEntries = append(dedupEntries, keyFor(entry.Identity, entry.Offset))
	}
	capacity := c.cfg.DedupWindow
	if capacity < 0 {
		capacity = 0
	}
	if len(dedupEntries) > capacity {
		dedupEntries = dedupEntries[len(dedupEntries)-capacity:]
	}

	restoredAnchors := make(map[inodeKey]identityAnchor, len(payload.Anchors)+len(payload.Handles))
	for _, anchor := range payload.Anchors {
		if anchor.Identity.Fingerprint == "" || anchor.Coverage < 0 {
			return ErrBadSnapshot
		}
		restoredAnchors[inodeKeyFor(anchor.Identity)] = identityAnchor{
			Identity: anchor.Identity,
			Coverage: anchor.Coverage,
		}
	}

	restoredBatches := make(map[string]*batchState, len(payload.Batches))
	for _, batch := range payload.Batches {
		if batch.ID == "" || batch.StartOffset < 0 || batch.EndOffset < batch.StartOffset || batch.Bytes < 0 {
			return ErrBadSnapshot
		}
		if _, ok := restoredBatches[batch.ID]; ok {
			return ErrBadSnapshot
		}
		restoredBatches[batch.ID] = &batchState{
			Batch: Batch{
				ID:          batch.ID,
				Handle:      batch.Handle,
				StartOffset: batch.StartOffset,
				EndOffset:   batch.EndOffset,
				Bytes:       batch.Bytes,
			},
			committed: true,
		}
	}
	for _, sh := range payload.Handles {
		restoredAnchors[inodeKeyFor(sh.Identity)] = identityAnchor{
			Identity: sh.Identity,
			Coverage: sh.FingerprintCoverage,
		}
	}

	restoredHandles := make(map[string]*tailHandle, len(payload.Handles))
	restoredPaths := make(map[string]string, len(payload.Handles))
	opened := make([]*os.File, 0, len(payload.Handles))
	resets := 0
	cleanup := func() {
		for _, f := range opened {
			_ = f.Close()
		}
	}

	for _, sh := range payload.Handles {
		f, id, size, coverage, err := inspectFile(sh.Path, c.cfg.FingerprintBytes)
		if err != nil {
			cleanup()
			return err
		}
		opened = append(opened, f)

		identity, fingerprintCoverage, canonicalErr := canonicalIdentity(restoredAnchors, f, id, size, coverage)
		if canonicalErr != nil {
			cleanup()
			return canonicalErr
		}
		committed := sh.CommittedOffset
		if identity != sh.Identity {
			committed = 0
			resets++
		}
		if size < committed {
			committed = 0
			resets++
		}
		h := &tailHandle{
			FileHandle: FileHandle{
				ID:              sh.ID,
				Path:            sh.Path,
				Identity:        identity,
				CommittedOffset: committed,
				ReadOffset:      committed,
				Size:            size,
			},
			file:                f,
			fingerprintCoverage: fingerprintCoverage,
			generation:          1,
			useDedup:            true,
			bypassDedup:         true,
		}
		restoredHandles[h.ID] = h
		restoredPaths[h.Path] = h.ID
	}

	dedup := newDedupWindow(capacity)
	for _, key := range dedupEntries {
		dedup.add(key)
	}

	nextID := payload.NextID
	for id := range restoredHandles {
		var n uint64
		if _, err := fmt.Sscanf(id, "h-%d", &n); err == nil && n >= nextID {
			nextID = n + 1
		}
	}

	oldHandles := c.handles
	c.handles = restoredHandles
	c.paths = restoredPaths
	c.batches = restoredBatches
	c.anchors = restoredAnchors
	c.nextID = nextID
	if c.nextID == 0 {
		c.nextID = 1
	}
	c.dedup = dedup
	c.stats = payload.Stats
	c.stats.OpenFiles = len(restoredHandles)
	c.stats.Resets += resets

	for _, h := range oldHandles {
		if h.file != nil {
			_ = h.file.Close()
		}
	}
	return nil
}
