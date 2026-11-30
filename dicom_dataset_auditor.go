package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDataset        = errors.New("invalid dataset id")
	ErrDatasetNotFound       = errors.New("dataset not found")
	ErrMissingTransferSyntax = errors.New("missing transfer syntax")
	ErrUnsupportedSyntax     = errors.New("unsupported transfer syntax")
	ErrInvalidTag            = errors.New("invalid element tag")
	ErrElementLimit          = errors.New("element limit exceeded")
	ErrSequenceDepth         = errors.New("sequence depth exceeded")
	ErrUndefinedLength       = errors.New("undefined length without delimiter")
	ErrMalformedLength       = errors.New("malformed element length")
	ErrElementNotFound       = errors.New("element not found")
	ErrNotSequence           = errors.New("element is not a sequence")
	ErrPixelBudget           = errors.New("pixel budget exceeded")
	ErrSnapshotTooLarge      = errors.New("snapshot too large")
	ErrBadSnapshot           = errors.New("malformed snapshot payload")
)

// Transfer syntaxes understood by the parser.
const (
	SyntaxExplicitLE = "explicit_le"
	SyntaxImplicitLE = "implicit_le"
	SyntaxExplicitBE = "explicit_be"
)

// Audit status values.
const (
	StatusClean   = "clean"
	StatusFlagged = "flagged"
)

// PixelTag is the tag of the pixel data element.
const PixelTag = "7FE0,0010"

// DicomConfig carries the hard limits of one auditor.
type DicomConfig struct {
	MaxElements      int
	MaxSequenceDepth int
	MaxElementLength int
	MaxPixelBytes    int
	MaxSnapshotBytes int
}

// FileMeta is the file meta information of one dataset.
type FileMeta struct {
	TransferSyntax string
	Encapsulated   bool
}

// Element is one data element, possibly a sequence with nested items.
type Element struct {
	Tag             string
	VR              string
	Length          int
	UndefinedLength bool
	Delimiter       bool
	Value           []byte
	Items           []Element
}

// ElementRef is one flattened element reference.
type ElementRef struct {
	Tag     string
	VR      string
	Path    string
	Depth   int
	Length  int
	Private bool
}

// PixelInfo reports where the pixel data element sits.
type PixelInfo struct {
	Tag          string
	Length       int
	Encapsulated bool
}

// DicomVerdict summarises the audit of one dataset.
type DicomVerdict struct {
	Dataset     string
	Status      string
	Elements    int
	PrivateTags int
	Findings    []string
}

// DicomDatasetAuditor keeps registered datasets and their audit results.
type DicomDatasetAuditor struct {
	cfg DicomConfig
}

// NewDicomDatasetAuditor builds an empty auditor with the given limits.
func NewDicomDatasetAuditor(cfg DicomConfig) *DicomDatasetAuditor {
	return &DicomDatasetAuditor{cfg: cfg}
}

// RegisterDataset stores one dataset together with its file meta information.
func (a *DicomDatasetAuditor) RegisterDataset(datasetID string, meta FileMeta, elements []Element) error {
	return errNotImplemented
}

// ParseFileMeta reports the stored file meta information.
func (a *DicomDatasetAuditor) ParseFileMeta(datasetID string) (FileMeta, error) {
	return FileMeta{}, errNotImplemented
}

// WalkElements lists every element in depth first document order.
func (a *DicomDatasetAuditor) WalkElements(datasetID string) ([]ElementRef, error) {
	return nil, errNotImplemented
}

// ExpandSequence lists the direct children of the sequence at the given path.
func (a *DicomDatasetAuditor) ExpandSequence(datasetID string, path string) ([]ElementRef, error) {
	return nil, errNotImplemented
}

// ElementAt resolves one element by its slash separated path.
func (a *DicomDatasetAuditor) ElementAt(datasetID string, path string) (ElementRef, bool) {
	return ElementRef{}, false
}

// PrivateTags lists the private elements of one dataset.
func (a *DicomDatasetAuditor) PrivateTags(datasetID string) []ElementRef {
	return nil
}

// LocatePixelData reports the pixel data element of one dataset.
func (a *DicomDatasetAuditor) LocatePixelData(datasetID string) (PixelInfo, error) {
	return PixelInfo{}, errNotImplemented
}

// AuditVerdict aggregates the audit of one dataset.
func (a *DicomDatasetAuditor) AuditVerdict(datasetID string) (DicomVerdict, error) {
	return DicomVerdict{}, errNotImplemented
}

// ExportSnapshot serialises the whole auditor state.
func (a *DicomDatasetAuditor) ExportSnapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *DicomDatasetAuditor) RestoreSnapshot(data []byte) error {
	return errNotImplemented
}
