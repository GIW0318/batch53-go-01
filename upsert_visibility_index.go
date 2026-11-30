package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

var (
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

	id         uint64
	instance   uint64
	generation uint64
	view       map[string]ScanRow
}

// ScanRow is one row as seen through a read snapshot.
type ScanRow struct {
	Key     string
	Value   string
	Deleted bool
	Seq     int64
}

type txStatus uint8

const (
	txPending txStatus = iota
	txCommitted
	txRolledBack
)

type stagedOp struct {
	key     string
	value   string
	deleted bool
}

type txState struct {
	status      txStatus
	seq         int64
	ops         map[string]stagedOp
	rowCount    int
	deleteCount int
}

type rowVersion struct {
	seq     int64
	value   string
	deleted bool
}

type segmentOp struct {
	key     string
	seq     int64
	deleted bool
}

type segment struct {
	id     uint64
	minSeq int64
	maxSeq int64
	ops    []segmentOp
}

type snapshotState struct {
	seq  int64
	view map[string]ScanRow
}

// UpsertVisibilityIndex keeps per-row commit visibility and delete vectors.
type UpsertVisibilityIndex struct {
	mu         sync.RWMutex
	cfg        IndexConfig
	nextSeq    int64
	commits    int
	rows       map[string][]rowVersion
	segments   []segment
	nextSegID  uint64
	txs        map[string]*txState
	active     map[uint64]*snapshotState
	nextSnapID uint64
	generation uint64
	instance   uint64
}

var indexInstanceCounter atomic.Uint64

// NewUpsertVisibilityIndex builds an empty index.
func NewUpsertVisibilityIndex(cfg IndexConfig) *UpsertVisibilityIndex {
	return &UpsertVisibilityIndex{
		cfg:        cfg,
		rows:       make(map[string][]rowVersion),
		txs:        make(map[string]*txState),
		active:     make(map[uint64]*snapshotState),
		generation: 1,
		instance:   indexInstanceCounter.Add(1),
	}
}

// Begin opens a transaction with the given identifier.
func (x *UpsertVisibilityIndex) Begin(txID string) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	if strings.TrimSpace(txID) == "" {
		return ErrInvalidTx
	}
	if tx := x.txs[txID]; tx != nil && tx.status == txPending {
		return ErrTxExists
	}
	x.txs[txID] = &txState{
		status: txPending,
		ops:    make(map[string]stagedOp),
	}
	return nil
}

// Write stages a value for one row key inside a pending transaction.
func (x *UpsertVisibilityIndex) Write(txID, key, value string) error {
	return x.stage(txID, stagedOp{key: key, value: value})
}

// Delete stages a tombstone for one row key inside a pending transaction.
func (x *UpsertVisibilityIndex) Delete(txID, key string) error {
	return x.stage(txID, stagedOp{key: key, deleted: true})
}

func (x *UpsertVisibilityIndex) stage(txID string, op stagedOp) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	tx := x.txs[txID]
	if tx == nil {
		return ErrUnknownTx
	}
	if tx.status != txPending {
		return ErrTxNotPending
	}
	if strings.TrimSpace(op.key) == "" {
		return ErrInvalidKey
	}

	old, exists := tx.ops[op.key]
	if !exists && x.cfg.MaxRowsPerTx > 0 && tx.rowCount >= x.cfg.MaxRowsPerTx {
		return ErrRowLimit
	}
	addingDelete := op.deleted && (!exists || !old.deleted)
	if addingDelete && x.cfg.MaxDeletesPerSegment > 0 && tx.deleteCount >= x.cfg.MaxDeletesPerSegment {
		return ErrLimitExceeded
	}

	if !exists {
		tx.rowCount++
	}
	switch {
	case op.deleted && (!exists || !old.deleted):
		tx.deleteCount++
	case !op.deleted && exists && old.deleted:
		tx.deleteCount--
	}
	tx.ops[op.key] = op
	return nil
}

// Commit makes a pending transaction visible and returns its commit sequence.
func (x *UpsertVisibilityIndex) Commit(txID string) (int64, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	tx := x.txs[txID]
	if tx == nil {
		return 0, ErrUnknownTx
	}
	switch tx.status {
	case txCommitted:
		return tx.seq, nil
	case txRolledBack:
		return 0, ErrTxNotPending
	}

	if x.nextSeq == int64(^uint64(0)>>1) {
		return 0, ErrLimitExceeded
	}
	if x.cfg.MaxDeletesPerSegment > 0 && tx.deleteCount > x.cfg.MaxDeletesPerSegment {
		return 0, ErrLimitExceeded
	}

	seq := x.nextSeq + 1
	ops := make([]stagedOp, 0, len(tx.ops))
	for _, op := range tx.ops {
		ops = append(ops, op)
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].key < ops[j].key })

	chunks := x.buildSegments(seq, ops)
	for i := range chunks {
		x.nextSegID++
		chunks[i].id = x.nextSegID
	}

	for _, op := range ops {
		version := rowVersion{seq: seq, value: op.value, deleted: op.deleted}
		if op.deleted {
			version.value = ""
		}
		x.rows[op.key] = append(x.rows[op.key], version)
	}
	x.segments = append(x.segments, chunks...)
	x.nextSeq = seq
	x.commits++
	tx.status = txCommitted
	tx.seq = seq
	tx.ops = nil
	tx.rowCount = 0
	tx.deleteCount = 0
	return seq, nil
}

func (x *UpsertVisibilityIndex) buildSegments(seq int64, ops []stagedOp) []segment {
	out := make([]segment, 0, 1)
	cur := make([]segmentOp, 0)
	deletes := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, segment{minSeq: seq, maxSeq: seq, ops: cur})
		cur = nil
		deletes = 0
	}

	for _, op := range ops {
		if x.cfg.SegmentSize > 0 && len(cur) >= x.cfg.SegmentSize {
			flush()
		}
		if op.deleted && x.cfg.MaxDeletesPerSegment > 0 && deletes >= x.cfg.MaxDeletesPerSegment {
			flush()
		}
		cur = append(cur, segmentOp{key: op.key, seq: seq, deleted: op.deleted})
		if op.deleted {
			deletes++
		}
	}
	flush()
	return out
}

// Rollback discards a pending transaction without making anything visible.
func (x *UpsertVisibilityIndex) Rollback(txID string) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	tx := x.txs[txID]
	if tx == nil {
		return ErrUnknownTx
	}
	switch tx.status {
	case txRolledBack:
		return nil
	case txCommitted:
		return ErrTxNotPending
	}
	tx.status = txRolledBack
	tx.ops = nil
	tx.rowCount = 0
	tx.deleteCount = 0
	return nil
}

// OpenSnapshot pins a commit sequence for reading.
func (x *UpsertVisibilityIndex) OpenSnapshot(seq int64) (ReadSnapshot, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	if seq < 0 || seq > x.nextSeq {
		return ReadSnapshot{}, ErrInvalidSnapshot
	}
	if x.cfg.MaxActiveSnapshots > 0 && len(x.active) >= x.cfg.MaxActiveSnapshots {
		return ReadSnapshot{}, ErrSnapshotLimit
	}

	view := buildView(x.rows, seq)
	x.nextSnapID++
	state := &snapshotState{seq: seq, view: view}
	x.active[x.nextSnapID] = state
	return ReadSnapshot{
		Seq:        seq,
		id:         x.nextSnapID,
		instance:   x.instance,
		generation: x.generation,
		view:       view,
	}, nil
}

// CloseSnapshot releases a reader snapshot.
func (x *UpsertVisibilityIndex) CloseSnapshot(snap ReadSnapshot) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	if snap.id != 0 && snap.instance == x.instance && snap.generation == x.generation {
		if state := x.active[snap.id]; state != nil && state.seq == snap.Seq {
			delete(x.active, snap.id)
			return nil
		}
		return ErrUnknownSnapshot
	}
	// Literal snapshots and snapshots restored into another index are matched
	// by sequence. Handles issued by this generation always take the exact path
	// above, so a repeated close cannot release a different reader at the same
	// sequence.
	for id, state := range x.active {
		if state.seq == snap.Seq {
			delete(x.active, id)
			return nil
		}
	}
	return ErrUnknownSnapshot
}

// Scan returns the visible rows of a snapshot ordered by key.
func (x *UpsertVisibilityIndex) Scan(snap ReadSnapshot) []ScanRow {
	view := x.viewFor(snap)
	if len(view) == 0 {
		return []ScanRow{}
	}
	rows := make([]ScanRow, 0, len(view))
	for _, row := range view {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}

// Get returns the visible value of one row key through a snapshot.
func (x *UpsertVisibilityIndex) Get(snap ReadSnapshot, key string) (string, bool) {
	view := x.viewFor(snap)
	row, ok := view[key]
	if !ok || row.Deleted {
		return "", false
	}
	return row.Value, true
}

func (x *UpsertVisibilityIndex) viewFor(snap ReadSnapshot) map[string]ScanRow {
	if snap.view != nil {
		return snap.view
	}

	x.mu.RLock()
	defer x.mu.RUnlock()
	if state := x.active[snap.id]; snap.id != 0 && snap.instance == x.instance && snap.generation == x.generation && state != nil && state.seq == snap.Seq {
		return state.view
	}
	if snap.Seq < 0 || snap.Seq > x.nextSeq {
		return nil
	}
	return buildView(x.rows, snap.Seq)
}

func buildView(rows map[string][]rowVersion, seq int64) map[string]ScanRow {
	view := make(map[string]ScanRow)
	for key, versions := range rows {
		lo, hi := 0, len(versions)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if versions[mid].seq <= seq {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo == 0 {
			continue
		}
		version := versions[lo-1]
		view[key] = ScanRow{
			Key:     key,
			Value:   version.value,
			Deleted: version.deleted,
			Seq:     version.seq,
		}
	}
	return view
}

// Cleanup reclaims eligible segments below the reader watermark.
func (x *UpsertVisibilityIndex) Cleanup(upTo int64) (int, error) {
	x.mu.Lock()
	defer x.mu.Unlock()

	if upTo < 0 {
		return 0, ErrInvalidSegment
	}
	if upTo > x.nextSeq {
		upTo = x.nextSeq
	}

	limit := upTo
	if oldest, ok := x.oldestReader(); ok && oldest < limit {
		limit = oldest
	}

	kept := x.segments[:0]
	removed := 0
	for _, seg := range x.segments {
		if seg.maxSeq > limit || x.referencedByReader(seg) {
			kept = append(kept, seg)
			continue
		}
		removed++
	}
	x.segments = kept
	return removed, nil
}

func (x *UpsertVisibilityIndex) oldestReader() (int64, bool) {
	var oldest int64
	found := false
	for _, state := range x.active {
		if !found || state.seq < oldest {
			oldest = state.seq
			found = true
		}
	}
	return oldest, found
}

func (x *UpsertVisibilityIndex) referencedByReader(seg segment) bool {
	for _, op := range seg.ops {
		for _, state := range x.active {
			if row, ok := state.view[op.key]; ok && row.Seq == op.seq {
				return true
			}
		}
	}
	return false
}

// OldestReader reports the lowest sequence still pinned by a snapshot.
func (x *UpsertVisibilityIndex) OldestReader() int64 {
	x.mu.RLock()
	defer x.mu.RUnlock()
	oldest, ok := x.oldestReader()
	if !ok {
		return 0
	}
	return oldest
}

// Commits reports how many commits the index has accepted.
func (x *UpsertVisibilityIndex) Commits() int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.commits
}

type persistedVersion struct {
	Seq     int64  `json:"seq"`
	Value   string `json:"value,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

type persistedRow struct {
	Key      string             `json:"key"`
	Versions []persistedVersion `json:"versions"`
}

type persistedSegmentOp struct {
	Key     string `json:"key"`
	Seq     int64  `json:"seq"`
	Deleted bool   `json:"deleted,omitempty"`
}

type persistedSegment struct {
	ID     uint64               `json:"id"`
	MinSeq int64                `json:"min_seq"`
	MaxSeq int64                `json:"max_seq"`
	Ops    []persistedSegmentOp `json:"ops"`
}

type persistedTx struct {
	ID  string `json:"id"`
	Seq int64  `json:"seq"`
}

type exportPayload struct {
	Version         int                `json:"version"`
	CommitWatermark int64              `json:"commit_watermark"`
	Commits         int                `json:"commits"`
	ReaderWatermark int64              `json:"reader_watermark"`
	Readers         []int64            `json:"readers,omitempty"`
	DeleteVector    map[string][]int64 `json:"delete_vector,omitempty"`
	Rows            []persistedRow     `json:"rows"`
	Segments        []persistedSegment `json:"segments"`
	CompletedTxs    []persistedTx      `json:"completed_transactions,omitempty"`
}

const exportVersion = 1

// Export serialises commit watermarks, delete vectors and reader watermarks.
func (x *UpsertVisibilityIndex) Export() ([]byte, error) {
	x.mu.RLock()
	defer x.mu.RUnlock()

	payload := exportPayload{
		Version:         exportVersion,
		CommitWatermark: x.nextSeq,
		Commits:         x.commits,
		ReaderWatermark: 0,
		Rows:            make([]persistedRow, 0, len(x.rows)),
		Segments:        make([]persistedSegment, 0, len(x.segments)),
		DeleteVector:    make(map[string][]int64),
	}

	keys := make([]string, 0, len(x.rows))
	for key := range x.rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		versions := x.rows[key]
		row := persistedRow{Key: key, Versions: make([]persistedVersion, 0, len(versions))}
		for _, version := range versions {
			row.Versions = append(row.Versions, persistedVersion{
				Seq:     version.seq,
				Value:   version.value,
				Deleted: version.deleted,
			})
			if version.deleted {
				payload.DeleteVector[key] = append(payload.DeleteVector[key], version.seq)
			}
		}
		payload.Rows = append(payload.Rows, row)
	}

	for _, seg := range x.segments {
		persisted := persistedSegment{
			ID:     seg.id,
			MinSeq: seg.minSeq,
			MaxSeq: seg.maxSeq,
			Ops:    make([]persistedSegmentOp, 0, len(seg.ops)),
		}
		for _, op := range seg.ops {
			persisted.Ops = append(persisted.Ops, persistedSegmentOp{
				Key:     op.key,
				Seq:     op.seq,
				Deleted: op.deleted,
			})
		}
		payload.Segments = append(payload.Segments, persisted)
	}

	for id, tx := range x.txs {
		if tx.status == txCommitted {
			payload.CompletedTxs = append(payload.CompletedTxs, persistedTx{ID: id, Seq: tx.seq})
		}
	}
	sort.Slice(payload.CompletedTxs, func(i, j int) bool { return payload.CompletedTxs[i].ID < payload.CompletedTxs[j].ID })

	oldest, ok := x.oldestReader()
	if ok {
		payload.ReaderWatermark = oldest
		payload.Readers = make([]int64, 0, len(x.active))
		for _, state := range x.active {
			payload.Readers = append(payload.Readers, state.seq)
		}
		sort.Slice(payload.Readers, func(i, j int) bool { return payload.Readers[i] < payload.Readers[j] })
	}

	if len(payload.DeleteVector) == 0 {
		payload.DeleteVector = nil
	}
	return json.Marshal(payload)
}

// Restore replaces the index state from an export payload.
func (x *UpsertVisibilityIndex) Restore(data []byte) error {
	x.mu.Lock()
	defer x.mu.Unlock()

	var payload exportPayload
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureEOF(dec); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != exportVersion || payload.CommitWatermark < 0 || payload.Commits < 0 ||
		int64(payload.Commits) > payload.CommitWatermark || payload.Rows == nil || payload.Segments == nil {
		return ErrBadSnapshot
	}
	if payload.ReaderWatermark < 0 || payload.ReaderWatermark > payload.CommitWatermark {
		return ErrBadSnapshot
	}

	for _, seq := range payload.Readers {
		if seq < 0 || seq > payload.CommitWatermark {
			return ErrBadSnapshot
		}
	}
	if len(payload.Readers) == 0 {
		if payload.ReaderWatermark != 0 {
			return ErrBadSnapshot
		}
	} else {
		oldest := payload.Readers[0]
		for _, seq := range payload.Readers[1:] {
			if seq < oldest {
				oldest = seq
			}
		}
		if payload.ReaderWatermark != oldest ||
			(x.cfg.MaxActiveSnapshots > 0 && len(payload.Readers) > x.cfg.MaxActiveSnapshots) {
			return ErrBadSnapshot
		}
	}

	newRows := make(map[string][]rowVersion, len(payload.Rows))
	expectedDeletes := make(map[string][]int64)
	for _, persisted := range payload.Rows {
		if strings.TrimSpace(persisted.Key) == "" {
			return ErrBadSnapshot
		}
		if _, exists := newRows[persisted.Key]; exists || len(persisted.Versions) == 0 {
			return ErrBadSnapshot
		}
		versions := make([]rowVersion, 0, len(persisted.Versions))
		var previous int64
		for _, version := range persisted.Versions {
			if version.Seq <= 0 || version.Seq > payload.CommitWatermark || version.Seq == previous {
				return ErrBadSnapshot
			}
			previous = version.Seq
			value := version.Value
			if version.Deleted {
				value = ""
				expectedDeletes[persisted.Key] = append(expectedDeletes[persisted.Key], version.Seq)
			}
			versions = append(versions, rowVersion{seq: version.Seq, value: value, deleted: version.Deleted})
		}
		sort.Slice(versions, func(i, j int) bool { return versions[i].seq < versions[j].seq })
		newRows[persisted.Key] = versions
	}
	if !equalDeleteVector(expectedDeletes, payload.DeleteVector) {
		return ErrBadSnapshot
	}

	newSegments := make([]segment, 0, len(payload.Segments))
	seenSegments := make(map[uint64]bool)
	var maxSegID uint64
	for _, persisted := range payload.Segments {
		if persisted.ID == 0 || seenSegments[persisted.ID] || persisted.MinSeq < 1 ||
			persisted.MaxSeq < persisted.MinSeq || persisted.MaxSeq > payload.CommitWatermark || len(persisted.Ops) == 0 {
			return ErrBadSnapshot
		}
		seenSegments[persisted.ID] = true
		if persisted.ID > maxSegID {
			maxSegID = persisted.ID
		}
		if x.cfg.SegmentSize > 0 && len(persisted.Ops) > x.cfg.SegmentSize {
			return ErrBadSnapshot
		}
		seg := segment{
			id:     persisted.ID,
			minSeq: persisted.MinSeq,
			maxSeq: persisted.MaxSeq,
			ops:    make([]segmentOp, 0, len(persisted.Ops)),
		}
		deletes := 0
		for _, op := range persisted.Ops {
			if strings.TrimSpace(op.Key) == "" || op.Seq < persisted.MinSeq || op.Seq > persisted.MaxSeq {
				return ErrBadSnapshot
			}
			version, ok := findVersion(newRows[op.Key], op.Seq)
			if !ok || version.deleted != op.Deleted {
				return ErrBadSnapshot
			}
			if op.Deleted {
				deletes++
			}
			seg.ops = append(seg.ops, segmentOp{key: op.Key, seq: op.Seq, deleted: op.Deleted})
		}
		if x.cfg.MaxDeletesPerSegment > 0 && deletes > x.cfg.MaxDeletesPerSegment {
			return ErrBadSnapshot
		}
		newSegments = append(newSegments, seg)
	}

	newTxs := make(map[string]*txState)
	for _, persisted := range payload.CompletedTxs {
		if strings.TrimSpace(persisted.ID) == "" || persisted.Seq < 1 || persisted.Seq > payload.CommitWatermark {
			return ErrBadSnapshot
		}
		if _, exists := newTxs[persisted.ID]; exists {
			return ErrBadSnapshot
		}
		newTxs[persisted.ID] = &txState{status: txCommitted, seq: persisted.Seq}
	}

	newActive := make(map[uint64]*snapshotState, len(payload.Readers))
	for i, seq := range payload.Readers {
		newActive[uint64(i+1)] = &snapshotState{seq: seq, view: buildView(newRows, seq)}
	}

	nextSeq := payload.CommitWatermark
	if x.nextSeq > nextSeq {
		nextSeq = x.nextSeq
	}
	x.nextSeq = nextSeq
	x.commits = payload.Commits
	x.rows = newRows
	x.segments = newSegments
	x.nextSegID = maxSegID
	x.txs = newTxs
	x.active = newActive
	x.nextSnapID = uint64(len(newActive))
	x.generation++
	return nil
}

func ensureEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return ErrBadSnapshot
}

func findVersion(versions []rowVersion, seq int64) (rowVersion, bool) {
	lo, hi := 0, len(versions)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if versions[mid].seq < seq {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == len(versions) || versions[lo].seq != seq {
		return rowVersion{}, false
	}
	return versions[lo], true
}

func equalDeleteVector(want, got map[string][]int64) bool {
	if len(want) != len(got) {
		return false
	}
	for key, wanted := range want {
		actual, ok := got[key]
		if !ok || len(wanted) != len(actual) {
			return false
		}
		for i := range wanted {
			if wanted[i] != actual[i] {
				return false
			}
		}
	}
	return true
}
