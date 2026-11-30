package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDocumentID  = errors.New("invalid document id")
	ErrDocumentExists     = errors.New("document already exists")
	ErrDocumentNotFound   = errors.New("document not found")
	ErrDocumentMismatch   = errors.New("operation belongs to another document")
	ErrInvalidOperation   = errors.New("invalid operation")
	ErrOperationTooLong   = errors.New("operation payload too long")
	ErrInvalidBase        = errors.New("base revision out of range")
	ErrPendingLimit       = errors.New("pending operation limit reached")
	ErrInvalidRevision    = errors.New("invalid revision")
	ErrRevisionNotFound   = errors.New("revision not found")
	ErrCompacted          = errors.New("revision already compacted")
	ErrMalformedSnapshot  = errors.New("malformed document snapshot")
	ErrRevisionRegression = errors.New("restore would move revision backwards")
)

// Operation lifecycle states.
const (
	OpStateSubmitted = "submitted"
	OpStateSequenced = "sequenced"
	OpStateApplied   = "applied"
	OpStateConfirmed = "confirmed"
	OpStateRejected  = "rejected"
)

// SequencerConfig carries the hard limits of the sequencer.
type SequencerConfig struct {
	MaxPendingOps    int
	MaxOpLength      int
	MaxHistory       int
	MaxSnapshotBytes int
}

// Operation is one text edit expressed against a base revision.
type Operation struct {
	ID       string
	DocID    string
	BaseRev  int
	Pos      int
	Delete   int
	Insert   string
	State    string
	Revision int
}

// SequencerStats reports the occupancy of the sequencer.
type SequencerStats struct {
	Documents int
	Applied   int
	Pending   int
	Confirmed int
	Rejected  int
}

type document struct {
	id        string
	text      []rune
	revision  int
	assigned  int
	pending   []Operation
	history   []Operation
	confirmed map[int]bool
	knownOps  map[string]int
}

func (d *document) compactedBase() int {
	return d.revision - len(d.history)
}

// OperationTransformSequencer orders and merges edits of a single document.
type OperationTransformSequencer struct {
	cfg      SequencerConfig
	mu       sync.Mutex
	docs     map[string]*document
	rejected int
}

// NewOperationTransformSequencer builds an empty sequencer.
func NewOperationTransformSequencer(cfg SequencerConfig) *OperationTransformSequencer {
	return &OperationTransformSequencer{cfg: cfg, docs: make(map[string]*document)}
}

// CreateDocument creates an empty document at revision zero.
func (s *OperationTransformSequencer) CreateDocument(docID string) error {
	if strings.TrimSpace(docID) == "" {
		return ErrInvalidDocumentID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.docs[docID]; ok {
		return ErrDocumentExists
	}
	s.docs[docID] = &document{
		id:        docID,
		confirmed: make(map[int]bool),
		knownOps:  make(map[string]int),
	}
	return nil
}

// Submit accepts an operation and assigns it the next revision.
func (s *OperationTransformSequencer) Submit(docID string, op Operation) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok {
		return 0, ErrDocumentNotFound
	}
	if op.DocID != "" && op.DocID != docID {
		return 0, ErrDocumentMismatch
	}
	if op.ID == "" || op.Pos < 0 || op.Delete < 0 || (op.Delete == 0 && op.Insert == "") {
		s.rejected++
		return 0, ErrInvalidOperation
	}
	if s.cfg.MaxOpLength > 0 && len([]rune(op.Insert)) > s.cfg.MaxOpLength {
		s.rejected++
		return 0, ErrOperationTooLong
	}
	if op.BaseRev < 0 || op.BaseRev > d.revision {
		s.rejected++
		return 0, ErrInvalidBase
	}
	if op.BaseRev < d.compactedBase() {
		s.rejected++
		return 0, ErrCompacted
	}
	if revision, seen := d.knownOps[op.ID]; seen {
		return revision, nil
	}
	if s.cfg.MaxPendingOps > 0 && len(d.pending) >= s.cfg.MaxPendingOps {
		s.rejected++
		return 0, ErrPendingLimit
	}
	d.assigned++
	op.DocID = docID
	op.Revision = d.assigned
	op.State = OpStateSequenced
	d.pending = append(d.pending, op)
	d.knownOps[op.ID] = op.Revision
	return op.Revision, nil
}

// Pending lists the operations ordered but not yet applied.
func (s *OperationTransformSequencer) Pending(docID string) []Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok || len(d.pending) == 0 {
		return nil
	}
	out := make([]Operation, len(d.pending))
	copy(out, d.pending)
	return out
}

// ApplyNext applies the oldest pending operation and reports its revision.
func (s *OperationTransformSequencer) ApplyNext(docID string) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok {
		return 0, false, ErrDocumentNotFound
	}
	if len(d.pending) == 0 {
		return 0, false, nil
	}
	op := d.pending[0]
	d.pending = d.pending[1:]
	if op.BaseRev < d.revision {
		concurrent := make([]Operation, 0, d.revision-op.BaseRev)
		for _, applied := range d.history {
			if applied.Revision > op.BaseRev {
				concurrent = append(concurrent, applied)
			}
		}
		transformed, err := s.Transform(op, concurrent)
		if err != nil {
			return 0, false, err
		}
		op = transformed
	}
	d.text = applyEdit(d.text, op)
	d.revision = op.Revision
	op.State = OpStateApplied
	d.history = append(d.history, op)
	if s.cfg.MaxHistory > 0 && len(d.history) > s.cfg.MaxHistory {
		d.history = append([]Operation(nil), d.history[len(d.history)-s.cfg.MaxHistory:]...)
	}
	return op.Revision, true, nil
}

func applyEdit(text []rune, op Operation) []rune {
	pos := op.Pos
	if pos < 0 {
		pos = 0
	}
	if pos > len(text) {
		pos = len(text)
	}
	end := pos + op.Delete
	if end > len(text) {
		end = len(text)
	}
	insert := []rune(op.Insert)
	out := make([]rune, 0, len(text)-(end-pos)+len(insert))
	out = append(out, text[:pos]...)
	out = append(out, insert...)
	out = append(out, text[end:]...)
	return out
}

// Transform rebases an operation over a set of concurrent operations.
func (s *OperationTransformSequencer) Transform(op Operation, concurrent []Operation) (Operation, error) {
	if op.Pos < 0 || op.Delete < 0 {
		return Operation{}, ErrInvalidOperation
	}
	out := op
	for _, c := range concurrent {
		out = transformOne(out, c)
	}
	return out, nil
}

// transformOne rebases op over a single concurrent operation c that was
// applied before it. Positions and delete ranges are expressed in runes.
func transformOne(op, c Operation) Operation {
	insertLen := len([]rune(c.Insert))
	delEnd := c.Pos + c.Delete
	shift := insertLen - c.Delete

	pos := op.Pos
	switch {
	case pos < c.Pos:
	case pos >= delEnd:
		pos += shift
	default:
		pos = c.Pos + insertLen
	}

	end := op.Pos + op.Delete
	switch {
	case end <= c.Pos:
	case end > delEnd:
		end += shift
	default:
		end = c.Pos + insertLen
	}

	op.Pos = pos
	op.Delete = end - pos
	if op.Delete < 0 {
		op.Delete = 0
	}
	return op
}

// Confirm marks an applied revision as acknowledged by the clients.
func (s *OperationTransformSequencer) Confirm(docID string, revision int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok {
		return ErrDocumentNotFound
	}
	if revision < 1 || revision > d.revision {
		return ErrRevisionNotFound
	}
	d.confirmed[revision] = true
	return nil
}

// ChangesSince returns the applied operations above the given revision.
func (s *OperationTransformSequencer) ChangesSince(docID string, revision int) ([]Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok {
		return nil, ErrDocumentNotFound
	}
	var out []Operation
	for _, op := range d.history {
		if op.Revision <= revision {
			continue
		}
		op.State = OpStateApplied
		if d.confirmed[op.Revision] {
			op.State = OpStateConfirmed
		}
		out = append(out, op)
	}
	return out, nil
}

// Compress folds the confirmed history into the retained window.
func (s *OperationTransformSequencer) Compress(docID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok {
		return 0, ErrDocumentNotFound
	}
	removed := 0
	for len(d.history) > 0 && d.confirmed[d.history[0].Revision] {
		d.history = d.history[1:]
		removed++
	}
	if removed > 0 {
		d.history = append([]Operation(nil), d.history...)
	}
	return removed, nil
}

// Text returns the current document text.
func (s *OperationTransformSequencer) Text(docID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok {
		return "", false
	}
	return string(d.text), true
}

// Revision returns the latest applied revision of a document.
func (s *OperationTransformSequencer) Revision(docID string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.docs[docID]
	if !ok {
		return 0, false
	}
	return d.revision, true
}

type snapshotDocument struct {
	ID        string      `json:"id"`
	Text      string      `json:"text"`
	Revision  int         `json:"revision"`
	Assigned  int         `json:"assigned"`
	Pending   []Operation `json:"pending"`
	History   []Operation `json:"history"`
	Confirmed []int       `json:"confirmed"`
}

type snapshot struct {
	Documents []snapshotDocument `json:"documents"`
	Rejected  int                `json:"rejected"`
}

// Export serialises every document for recovery.
func (s *OperationTransformSequencer) Export() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.docs))
	for id := range s.docs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	snap := snapshot{Rejected: s.rejected}
	for _, id := range ids {
		d := s.docs[id]
		sd := snapshotDocument{
			ID:        d.id,
			Text:      string(d.text),
			Revision:  d.revision,
			Assigned:  d.assigned,
			Pending:   append([]Operation(nil), d.pending...),
			History:   append([]Operation(nil), d.history...),
			Confirmed: make([]int, 0, len(d.confirmed)),
		}
		for revision := range d.confirmed {
			sd.Confirmed = append(sd.Confirmed, revision)
		}
		sort.Ints(sd.Confirmed)
		snap.Documents = append(snap.Documents, sd)
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	if s.cfg.MaxSnapshotBytes > 0 && len(data) > s.cfg.MaxSnapshotBytes {
		return nil, fmt.Errorf("snapshot of %d bytes exceeds limit of %d bytes", len(data), s.cfg.MaxSnapshotBytes)
	}
	return data, nil
}

// Restore replaces the sequencer content with a previously exported payload.
func (s *OperationTransformSequencer) Restore(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrMalformedSnapshot
	}
	docs := make(map[string]*document, len(snap.Documents))
	for _, sd := range snap.Documents {
		if strings.TrimSpace(sd.ID) == "" || sd.Revision < 0 || sd.Assigned < sd.Revision {
			return ErrMalformedSnapshot
		}
		if _, dup := docs[sd.ID]; dup {
			return ErrMalformedSnapshot
		}
		d := &document{
			id:        sd.ID,
			text:      []rune(sd.Text),
			revision:  sd.Revision,
			assigned:  sd.Assigned,
			pending:   append([]Operation(nil), sd.Pending...),
			history:   append([]Operation(nil), sd.History...),
			confirmed: make(map[int]bool),
			knownOps:  make(map[string]int),
		}
		last := sd.Revision
		for _, op := range d.pending {
			if op.Revision <= last {
				return ErrMalformedSnapshot
			}
			last = op.Revision
			d.knownOps[op.ID] = op.Revision
		}
		for _, op := range d.history {
			d.knownOps[op.ID] = op.Revision
		}
		for _, revision := range sd.Confirmed {
			d.confirmed[revision] = true
		}
		docs[sd.ID] = d
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, next := range docs {
		if current, ok := s.docs[id]; ok && next.revision < current.revision {
			return ErrRevisionRegression
		}
	}
	s.docs = docs
	s.rejected = snap.Rejected
	return nil
}

// Stats reports the occupancy of the sequencer.
func (s *OperationTransformSequencer) Stats() SequencerStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := SequencerStats{Documents: len(s.docs), Rejected: s.rejected}
	for _, d := range s.docs {
		stats.Applied += d.revision
		stats.Pending += len(d.pending)
		stats.Confirmed += len(d.confirmed)
	}
	return stats
}
