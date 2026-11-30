package task

import "errors"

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

// OperationTransformSequencer orders and merges edits of a single document.
type OperationTransformSequencer struct {
	cfg SequencerConfig
}

// NewOperationTransformSequencer builds an empty sequencer.
func NewOperationTransformSequencer(cfg SequencerConfig) *OperationTransformSequencer {
	return &OperationTransformSequencer{cfg: cfg}
}

// CreateDocument creates an empty document at revision zero.
func (s *OperationTransformSequencer) CreateDocument(docID string) error {
	return errNotImplemented
}

// Submit accepts an operation and assigns it the next revision.
func (s *OperationTransformSequencer) Submit(docID string, op Operation) (int, error) {
	return 0, errNotImplemented
}

// Pending lists the operations ordered but not yet applied.
func (s *OperationTransformSequencer) Pending(docID string) []Operation {
	return nil
}

// ApplyNext applies the oldest pending operation and reports its revision.
func (s *OperationTransformSequencer) ApplyNext(docID string) (int, bool, error) {
	return 0, false, errNotImplemented
}

// Transform rebases an operation over a set of concurrent operations.
func (s *OperationTransformSequencer) Transform(op Operation, concurrent []Operation) (Operation, error) {
	return Operation{}, errNotImplemented
}

// Confirm marks an applied revision as acknowledged by the clients.
func (s *OperationTransformSequencer) Confirm(docID string, revision int) error {
	return errNotImplemented
}

// ChangesSince returns the applied operations above the given revision.
func (s *OperationTransformSequencer) ChangesSince(docID string, revision int) ([]Operation, error) {
	return nil, errNotImplemented
}

// Compress folds the confirmed history into the retained window.
func (s *OperationTransformSequencer) Compress(docID string) (int, error) {
	return 0, errNotImplemented
}

// Text returns the current document text.
func (s *OperationTransformSequencer) Text(docID string) (string, bool) {
	return "", false
}

// Revision returns the latest applied revision of a document.
func (s *OperationTransformSequencer) Revision(docID string) (int, bool) {
	return 0, false
}

// Export serialises every document for recovery.
func (s *OperationTransformSequencer) Export() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the sequencer content with a previously exported payload.
func (s *OperationTransformSequencer) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports the occupancy of the sequencer.
func (s *OperationTransformSequencer) Stats() SequencerStats {
	return SequencerStats{}
}
