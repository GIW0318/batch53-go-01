package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	// ErrInvalidDocument reports a document description that cannot be opened.
	ErrInvalidDocument = errors.New("invalid document spec")
	// ErrDocExists reports a document identifier that is already open.
	ErrDocExists = errors.New("document already opened")
	// ErrDocNotFound reports an unknown document identifier.
	ErrDocNotFound = errors.New("document not found")
	// ErrPageOutOfRange reports a page number outside the document.
	ErrPageOutOfRange = errors.New("page number out of range")
	// ErrPageNotText reports a page that cannot be served from a text layer.
	ErrPageNotText = errors.New("page has no usable text layer")
	// ErrPageNotImage reports a page that does not belong to the image queue.
	ErrPageNotImage = errors.New("page does not need image recognition")
	// ErrJobNotFound reports an unknown image job.
	ErrJobNotFound = errors.New("image job not found")
	// ErrJobDone reports an image job that already delivered a result.
	ErrJobDone = errors.New("image job already completed")
	// ErrJobNotFailed reports a retry on a job that is not in failed state.
	ErrJobNotFailed = errors.New("image job is not in failed state")
	// ErrEmptyResult reports an image result without text.
	ErrEmptyResult = errors.New("image result has no text")
	// ErrBudgetExhausted reports that the per-document image page budget is used up.
	ErrBudgetExhausted = errors.New("image page budget exhausted")
	// ErrInvalidBudget reports a negative image page budget.
	ErrInvalidBudget = errors.New("invalid image page budget")
	// ErrPagesPending reports assembly before every page produced a result.
	ErrPagesPending = errors.New("document still has unfinished pages")
	// ErrTooManyPages reports a document above the configured page limit.
	ErrTooManyPages = errors.New("document exceeds page limit")
	// ErrQueueFull reports a full per-document image queue.
	ErrQueueFull = errors.New("image queue is full")
	// ErrRetryExhausted reports that a job used all allowed retries.
	ErrRetryExhausted = errors.New("image job retry limit reached")
	// ErrBadSnapshot reports a snapshot payload that cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// DocID identifies one opened document.
type DocID string

// JobID identifies one image recognition job.
type JobID string

// PageKind is the routing decision for a single page.
type PageKind int

const (
	// PageKindUnknown is the zero value and is never returned for a valid page.
	PageKindUnknown PageKind = iota
	// PageKindText means the page can be served by its text layer.
	PageKindText
	// PageKindImage means the page has to go through image recognition.
	PageKindImage
)

// TextSource records where an extracted block came from.
type TextSource int

const (
	// SourceNone is the zero value.
	SourceNone TextSource = iota
	// SourceTextLayer marks text taken from the page text layer.
	SourceTextLayer
	// SourceImageText marks text produced by image recognition.
	SourceImageText
	// SourcePlaceholder marks a page that is kept without content.
	SourcePlaceholder
)

// PageSpec describes one page supplied when a document is opened.
type PageSpec struct {
	Index        int
	Text         string
	HasTextLayer bool
	TextComplete bool
}

// Document is the caller supplied description of a PDF document.
type Document struct {
	ID    DocID
	Pages []PageSpec
}

// TextBlock is the text extracted from one page.
type TextBlock struct {
	Doc    DocID
	Page   int
	Text   string
	Source TextSource
}

// PageText is one page inside an assembled document.
type PageText struct {
	Page    int
	Text    string
	Missing bool
}

// DocumentText is the assembled result of a whole document.
type DocumentText struct {
	Doc      DocID
	Pages    []PageText
	Missing  []int
	Complete bool
}

// DocStats reports the routing counters of one document.
type DocStats struct {
	Doc        DocID
	Pages      int
	TextPages  int
	ImagePages int
	Queued     int
	Completed  int
	Failed     int
	Retries    int
	Budget     int
}

// RouterConfig carries the hard limits of the router.
type RouterConfig struct {
	MaxPagesPerDoc int
	MaxImageBudget int
	MaxRetries     int
	MaxQueuePerDoc int
}

// PdfPageRouter routes pages of opened documents to text extraction or image
// recognition and assembles the per-page results in page order.
type PdfPageRouter struct {
	cfg RouterConfig
}

// NewPdfPageRouter builds an empty router with the given limits.
func NewPdfPageRouter(cfg RouterConfig) *PdfPageRouter {
	return &PdfPageRouter{cfg: cfg}
}

// OpenDocument registers a document and returns its identifier.
func (r *PdfPageRouter) OpenDocument(doc Document) (DocID, error) {
	return "", errNotImplemented
}

// ClassifyPage decides whether a page is served by text or by image recognition.
func (r *PdfPageRouter) ClassifyPage(doc DocID, page int) (PageKind, error) {
	return PageKindUnknown, errNotImplemented
}

// ExtractText returns the text layer content of a text page.
func (r *PdfPageRouter) ExtractText(doc DocID, page int) (TextBlock, error) {
	return TextBlock{}, errNotImplemented
}

// QueueImage enqueues an image page and returns its job identifier.
func (r *PdfPageRouter) QueueImage(doc DocID, page int) (JobID, error) {
	return "", errNotImplemented
}

// CompleteImage stores the recognition result of an image job.
func (r *PdfPageRouter) CompleteImage(job JobID, result TextBlock) error {
	return errNotImplemented
}

// Assemble returns the document text in page order.
func (r *PdfPageRouter) Assemble(doc DocID) (DocumentText, error) {
	return DocumentText{}, errNotImplemented
}

// SetBudget changes the image page budget of a document.
func (r *PdfPageRouter) SetBudget(doc DocID, pages int) error {
	return errNotImplemented
}

// Retry puts a failed image job back into the queue.
func (r *PdfPageRouter) Retry(job JobID) error {
	return errNotImplemented
}

// Stats reports the routing counters of a document.
func (r *PdfPageRouter) Stats(doc DocID) (DocStats, error) {
	return DocStats{}, errNotImplemented
}

// Snapshot serialises the router state.
func (r *PdfPageRouter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the router state from a snapshot payload.
func (r *PdfPageRouter) Restore(data []byte) error {
	return errNotImplemented
}
