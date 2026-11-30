package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDocument   = errors.New("invalid document id")
	ErrDocumentNotFound  = errors.New("document not found")
	ErrMalformedXref     = errors.New("malformed cross reference")
	ErrObjectLimit       = errors.New("object limit exceeded")
	ErrObjectNotFound    = errors.New("object not found")
	ErrBudgetExceeded    = errors.New("decompression budget exceeded")
	ErrUnsupportedFilter = errors.New("unsupported stream filter")
	ErrDepthExceeded     = errors.New("action chain depth exceeded")
	ErrActionCycle       = errors.New("action chain cycle detected")
	ErrSnapshotTooLarge  = errors.New("snapshot too large")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Cross reference styles accepted by RegisterDocument.
const (
	XrefClassic = "classic"
	XrefStream  = "stream"
)

// Object kinds reported by the parser.
const (
	KindCatalog      = "catalog"
	KindPage         = "page"
	KindAction       = "action"
	KindJavaScript   = "javascript"
	KindLaunch       = "launch"
	KindEmbeddedFile = "embedded_file"
	KindOther        = "other"
)

// Stream filters understood by DecodeStream.
const (
	FilterNone  = ""
	FilterFlate = "flate"
)

// Verdict status values.
const (
	StatusClean     = "clean"
	StatusRisky     = "risky"
	StatusUnaudited = "unaudited"
)

// AuditConfig carries the hard limits of one auditor.
type AuditConfig struct {
	MaxObjects       int
	DecompressBudget int
	MaxActionDepth   int
	MaxSnapshotBytes int
}

// PdfObject is one object entry supplied with a document revision.
type PdfObject struct {
	Number         int
	Kind           string
	Ref            int
	Filter         string
	Payload        []byte
	InObjectStream bool
}

// DocRevision is one increment of a document.
type DocRevision struct {
	Objects []PdfObject
}

// PdfDocument is the extracted description of a document handed to the auditor.
type PdfDocument struct {
	Revisions []DocRevision
	Encrypted bool
	XrefStyle string
}

// ObjectGeneration is one generation of an object number.
type ObjectGeneration struct {
	Number     int
	Generation int
	Kind       string
	Hash       string
	Active     bool
}

// ActionStep is one hop of an expanded action chain.
type ActionStep struct {
	From  int
	To    int
	Kind  string
	Depth int
}

// AuditVerdict summarises the active content of one document.
type AuditVerdict struct {
	Status   string
	Objects  int
	Active   int
	Findings []string
}

// PdfActiveContentAuditor keeps registered documents and their findings.
type PdfActiveContentAuditor struct {
	cfg AuditConfig
}

// NewPdfActiveContentAuditor builds an empty auditor with the given limits.
func NewPdfActiveContentAuditor(cfg AuditConfig) *PdfActiveContentAuditor {
	return &PdfActiveContentAuditor{cfg: cfg}
}

// RegisterDocument stores a document under the given identifier.
func (a *PdfActiveContentAuditor) RegisterDocument(docID string, doc PdfDocument) error {
	return errNotImplemented
}

// DocumentIDs lists the registered document identifiers in sorted order.
func (a *PdfActiveContentAuditor) DocumentIDs() []string {
	return nil
}

// ParseObjects resolves the object graph and reports every generation.
func (a *PdfActiveContentAuditor) ParseObjects(docID string) ([]ObjectGeneration, error) {
	return nil, errNotImplemented
}

// ResolveObject returns the active generation of one object number.
func (a *PdfActiveContentAuditor) ResolveObject(docID string, number int) (ObjectGeneration, bool) {
	return ObjectGeneration{}, false
}

// ObjectGenerations returns every known generation of one object number.
func (a *PdfActiveContentAuditor) ObjectGenerations(docID string, number int) ([]ObjectGeneration, error) {
	return nil, errNotImplemented
}

// DecodeStream returns the decoded bytes of a stream object.
func (a *PdfActiveContentAuditor) DecodeStream(docID string, number int, budget int) ([]byte, error) {
	return nil, errNotImplemented
}

// ExpandActionChain follows the reference chain starting at the given object.
func (a *PdfActiveContentAuditor) ExpandActionChain(docID string, start int, maxDepth int) ([]ActionStep, error) {
	return nil, errNotImplemented
}

// MarkActiveContent records one active content finding for an object.
func (a *PdfActiveContentAuditor) MarkActiveContent(docID string, number int, kind string) error {
	return errNotImplemented
}

// Verdict aggregates the findings of one document.
func (a *PdfActiveContentAuditor) Verdict(docID string) (AuditVerdict, error) {
	return AuditVerdict{}, errNotImplemented
}

// ExportSnapshot serialises the whole auditor state.
func (a *PdfActiveContentAuditor) ExportSnapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *PdfActiveContentAuditor) RestoreSnapshot(data []byte) error {
	return errNotImplemented
}
