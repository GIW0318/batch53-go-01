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

type jobStatus int

const (
	jobQueued jobStatus = iota + 1
	jobCompleted
	jobFailed
)

type pageState struct {
	spec  PageSpec
	kind  PageKind
	jobID JobID
}

type documentState struct {
	id     DocID
	pages  []pageState
	budget int
}

type jobState struct {
	id      JobID
	doc     DocID
	page    int
	status  jobStatus
	retries int
	result  TextBlock
}

// PdfPageRouter routes pages of opened documents to text extraction or image
// recognition and assembles the per-page results in page order.
type PdfPageRouter struct {
	mu      sync.Mutex
	cfg     RouterConfig
	docs    map[DocID]*documentState
	jobs    map[JobID]*jobState
	nextJob uint64
}

// NewPdfPageRouter builds an empty router with the given limits.
func NewPdfPageRouter(cfg RouterConfig) *PdfPageRouter {
	cfg = normalizeConfig(cfg)
	return &PdfPageRouter{
		cfg:     cfg,
		docs:    make(map[DocID]*documentState),
		jobs:    make(map[JobID]*jobState),
		nextJob: 1,
	}
}

func normalizeConfig(cfg RouterConfig) RouterConfig {
	if cfg.MaxImageBudget < 0 {
		cfg.MaxImageBudget = 0
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.MaxQueuePerDoc < 0 {
		cfg.MaxQueuePerDoc = 0
	}
	if cfg.MaxPagesPerDoc < 0 {
		cfg.MaxPagesPerDoc = 0
	}
	return cfg
}

// OpenDocument registers a document and returns its identifier.
func (r *PdfPageRouter) OpenDocument(doc Document) (DocID, error) {
	if strings.TrimSpace(string(doc.ID)) == "" || len(doc.Pages) == 0 {
		return "", ErrInvalidDocument
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureState()

	if _, exists := r.docs[doc.ID]; exists {
		return "", ErrDocExists
	}
	if len(doc.Pages) > r.cfg.MaxPagesPerDoc {
		return "", ErrTooManyPages
	}
	for i, spec := range doc.Pages {
		if spec.Index != i+1 {
			return "", ErrInvalidDocument
		}
	}

	pages := make([]pageState, len(doc.Pages))
	for i, spec := range doc.Pages {
		kind := PageKindImage
		if spec.HasTextLayer && spec.TextComplete {
			kind = PageKindText
		}
		pages[i] = pageState{spec: spec, kind: kind}
	}
	r.docs[doc.ID] = &documentState{
		id:     doc.ID,
		pages:  pages,
		budget: r.cfg.MaxImageBudget,
	}
	return doc.ID, nil
}

// ClassifyPage decides whether a page is served by text or by image recognition.
func (r *PdfPageRouter) ClassifyPage(doc DocID, page int) (PageKind, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	d, err := r.document(doc)
	if err != nil {
		return PageKindUnknown, err
	}
	if err := validatePage(d, page); err != nil {
		return PageKindUnknown, err
	}
	return d.pages[page-1].kind, nil
}

// ExtractText returns the text layer content of a text page.
func (r *PdfPageRouter) ExtractText(doc DocID, page int) (TextBlock, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	d, err := r.document(doc)
	if err != nil {
		return TextBlock{}, err
	}
	if err := validatePage(d, page); err != nil {
		return TextBlock{}, err
	}
	state := d.pages[page-1]
	if state.kind != PageKindText {
		return TextBlock{}, ErrPageNotText
	}
	return TextBlock{
		Doc:    doc,
		Page:   page,
		Text:   state.spec.Text,
		Source: SourceTextLayer,
	}, nil
}

// QueueImage enqueues an image page and returns its job identifier.
func (r *PdfPageRouter) QueueImage(doc DocID, page int) (JobID, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	d, err := r.document(doc)
	if err != nil {
		return "", err
	}
	if err := validatePage(d, page); err != nil {
		return "", err
	}
	state := &d.pages[page-1]
	if state.kind != PageKindImage {
		return "", ErrPageNotImage
	}
	if state.jobID != "" {
		return state.jobID, nil
	}
	if r.queuedJobCount(d) >= r.cfg.MaxQueuePerDoc {
		return "", ErrQueueFull
	}
	if enqueuedJobCount(d) >= d.budget {
		return "", ErrBudgetExhausted
	}

	jobID := r.newJobID()
	job := &jobState{
		id:     jobID,
		doc:    doc,
		page:   page,
		status: jobQueued,
	}
	r.jobs[jobID] = job
	state.jobID = jobID
	return jobID, nil
}

// CompleteImage stores the recognition result of an image job.
func (r *PdfPageRouter) CompleteImage(job JobID, result TextBlock) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	j, ok := r.jobs[job]
	if !ok {
		return ErrJobNotFound
	}
	if j.status == jobCompleted {
		return ErrJobDone
	}
	if strings.TrimSpace(result.Text) == "" {
		j.status = jobFailed
		j.result = TextBlock{}
		return ErrEmptyResult
	}

	j.status = jobCompleted
	j.result = TextBlock{
		Doc:    j.doc,
		Page:   j.page,
		Text:   result.Text,
		Source: SourceImageText,
	}
	return nil
}

// Assemble returns the document text in page order.
func (r *PdfPageRouter) Assemble(doc DocID) (DocumentText, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	d, err := r.document(doc)
	if err != nil {
		return DocumentText{}, err
	}

	budgetCanGrow := enqueuedJobCount(d) < d.budget
	pages := make([]PageText, len(d.pages))
	var missing []int
	for i := range d.pages {
		state := &d.pages[i]
		pages[i].Page = state.spec.Index

		if state.kind == PageKindText {
			pages[i].Text = state.spec.Text
			continue
		}

		if state.jobID == "" {
			if budgetCanGrow {
				return DocumentText{}, ErrPagesPending
			}
			pages[i].Missing = true
			missing = append(missing, state.spec.Index)
			continue
		}

		job, ok := r.jobs[state.jobID]
		if !ok {
			return DocumentText{}, ErrPagesPending
		}
		switch job.status {
		case jobQueued:
			return DocumentText{}, ErrPagesPending
		case jobCompleted:
			pages[i].Text = job.result.Text
		case jobFailed:
			pages[i].Missing = true
			missing = append(missing, state.spec.Index)
		default:
			return DocumentText{}, ErrPagesPending
		}
	}

	return DocumentText{
		Doc:      doc,
		Pages:    pages,
		Missing:  missing,
		Complete: len(missing) == 0,
	}, nil
}

// SetBudget changes the image page budget of a document.
func (r *PdfPageRouter) SetBudget(doc DocID, pages int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	d, err := r.document(doc)
	if err != nil {
		return err
	}
	if pages < 0 {
		return ErrInvalidBudget
	}
	if pages > r.cfg.MaxImageBudget {
		pages = r.cfg.MaxImageBudget
	}
	d.budget = pages
	return nil
}

// Retry puts a failed image job back into the queue.
func (r *PdfPageRouter) Retry(job JobID) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	j, ok := r.jobs[job]
	if !ok {
		return ErrJobNotFound
	}
	if j.status != jobFailed {
		return ErrJobNotFailed
	}
	if j.retries >= r.cfg.MaxRetries {
		return ErrRetryExhausted
	}

	d, ok := r.docs[j.doc]
	if !ok {
		return ErrDocNotFound
	}
	if r.queuedJobCount(d) >= r.cfg.MaxQueuePerDoc {
		return ErrQueueFull
	}

	j.status = jobQueued
	j.retries++
	j.result = TextBlock{}
	return nil
}

// Stats reports the routing counters of a document.
func (r *PdfPageRouter) Stats(doc DocID) (DocStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	d, err := r.document(doc)
	if err != nil {
		return DocStats{}, err
	}
	stats := DocStats{Doc: doc, Pages: len(d.pages), Budget: d.budget}
	for i := range d.pages {
		state := &d.pages[i]
		switch state.kind {
		case PageKindText:
			stats.TextPages++
		case PageKindImage:
			stats.ImagePages++
		}
		if state.jobID == "" {
			continue
		}
		if job, ok := r.jobs[state.jobID]; ok {
			stats.Retries += job.retries
			switch job.status {
			case jobQueued:
				stats.Queued++
			case jobCompleted:
				stats.Completed++
			case jobFailed:
				stats.Failed++
			}
		}
	}
	return stats, nil
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version int           `json:"version"`
	Config  RouterConfig  `json:"config"`
	NextJob uint64        `json:"next_job"`
	Docs    []snapshotDoc `json:"docs"`
	Jobs    []snapshotJob `json:"jobs"`
}

type snapshotDoc struct {
	ID     DocID          `json:"id"`
	Budget int            `json:"budget"`
	Pages  []snapshotPage `json:"pages"`
}

type snapshotPage struct {
	Index        int      `json:"index"`
	Text         string   `json:"text"`
	HasTextLayer bool     `json:"has_text_layer"`
	TextComplete bool     `json:"text_complete"`
	Kind         PageKind `json:"kind"`
	JobID        JobID    `json:"job_id,omitempty"`
}

type snapshotJob struct {
	ID      JobID     `json:"id"`
	Doc     DocID     `json:"doc"`
	Page    int       `json:"page"`
	Status  jobStatus `json:"status"`
	Retries int       `json:"retries"`
	Result  TextBlock `json:"result"`
}

// Snapshot serialises the router state.
func (r *PdfPageRouter) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureState()

	snapshot := snapshotEnvelope{
		Version: snapshotVersion,
		Config:  r.cfg,
		NextJob: r.nextJob,
	}

	docIDs := make([]string, 0, len(r.docs))
	for id := range r.docs {
		docIDs = append(docIDs, string(id))
	}
	sort.Strings(docIDs)
	for _, rawID := range docIDs {
		d := r.docs[DocID(rawID)]
		sd := snapshotDoc{ID: d.id, Budget: d.budget, Pages: make([]snapshotPage, len(d.pages))}
		for i := range d.pages {
			page := &d.pages[i]
			sd.Pages[i] = snapshotPage{
				Index:        page.spec.Index,
				Text:         page.spec.Text,
				HasTextLayer: page.spec.HasTextLayer,
				TextComplete: page.spec.TextComplete,
				Kind:         page.kind,
				JobID:        page.jobID,
			}
		}
		snapshot.Docs = append(snapshot.Docs, sd)
	}

	jobIDs := make([]string, 0, len(r.jobs))
	for id := range r.jobs {
		jobIDs = append(jobIDs, string(id))
	}
	sort.Strings(jobIDs)
	for _, rawID := range jobIDs {
		job := r.jobs[JobID(rawID)]
		snapshot.Jobs = append(snapshot.Jobs, snapshotJob{
			ID:      job.id,
			Doc:     job.doc,
			Page:    job.page,
			Status:  job.status,
			Retries: job.retries,
			Result:  job.result,
		})
	}

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

// Restore replaces the router state from a snapshot payload.
func (r *PdfPageRouter) Restore(data []byte) error {
	var snapshot snapshotEnvelope
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	docs, jobs, err := restoreState(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = normalizeConfig(snapshot.Config)
	r.docs = docs
	r.jobs = jobs
	r.nextJob = snapshot.NextJob
	if r.nextJob == 0 {
		r.nextJob = 1
	}
	return nil
}

func restoreState(snapshot snapshotEnvelope) (map[DocID]*documentState, map[JobID]*jobState, error) {
	if snapshot.Version != snapshotVersion {
		return nil, nil, ErrBadSnapshot
	}
	cfg := normalizeConfig(snapshot.Config)
	docs := make(map[DocID]*documentState, len(snapshot.Docs))
	for _, sd := range snapshot.Docs {
		if strings.TrimSpace(string(sd.ID)) == "" || len(sd.Pages) == 0 {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := docs[sd.ID]; exists {
			return nil, nil, ErrBadSnapshot
		}
		if len(sd.Pages) > cfg.MaxPagesPerDoc || sd.Budget < 0 || sd.Budget > cfg.MaxImageBudget {
			return nil, nil, ErrBadSnapshot
		}
		d := &documentState{id: sd.ID, pages: make([]pageState, len(sd.Pages)), budget: sd.Budget}
		for i, sp := range sd.Pages {
			if sp.Index != i+1 {
				return nil, nil, ErrBadSnapshot
			}
			kind := PageKindImage
			if sp.HasTextLayer && sp.TextComplete {
				kind = PageKindText
			}
			if sp.Kind != kind {
				return nil, nil, ErrBadSnapshot
			}
			if kind == PageKindText && sp.JobID != "" {
				return nil, nil, ErrBadSnapshot
			}
			d.pages[i] = pageState{
				spec: PageSpec{
					Index:        sp.Index,
					Text:         sp.Text,
					HasTextLayer: sp.HasTextLayer,
					TextComplete: sp.TextComplete,
				},
				kind:  kind,
				jobID: sp.JobID,
			}
		}
		docs[sd.ID] = d
	}

	jobs := make(map[JobID]*jobState, len(snapshot.Jobs))
	for _, sj := range snapshot.Jobs {
		if sj.ID == "" {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := jobs[sj.ID]; exists {
			return nil, nil, ErrBadSnapshot
		}
		d, ok := docs[sj.Doc]
		if !ok || sj.Page < 1 || sj.Page > len(d.pages) {
			return nil, nil, ErrBadSnapshot
		}
		page := &d.pages[sj.Page-1]
		if page.kind != PageKindImage || page.jobID != sj.ID {
			return nil, nil, ErrBadSnapshot
		}
		if sj.Status < jobQueued || sj.Status > jobFailed || sj.Retries < 0 || sj.Retries > cfg.MaxRetries {
			return nil, nil, ErrBadSnapshot
		}
		switch sj.Status {
		case jobQueued:
			if strings.TrimSpace(sj.Result.Text) != "" {
				return nil, nil, ErrBadSnapshot
			}
		case jobCompleted:
			if strings.TrimSpace(sj.Result.Text) == "" || sj.Result.Doc != sj.Doc || sj.Result.Page != sj.Page || sj.Result.Source != SourceImageText {
				return nil, nil, ErrBadSnapshot
			}
		case jobFailed:
			if strings.TrimSpace(sj.Result.Text) != "" {
				return nil, nil, ErrBadSnapshot
			}
		}
		jobs[sj.ID] = &jobState{
			id:      sj.ID,
			doc:     sj.Doc,
			page:    sj.Page,
			status:  sj.Status,
			retries: sj.Retries,
			result:  sj.Result,
		}
	}

	for _, d := range docs {
		for i := range d.pages {
			page := &d.pages[i]
			if page.jobID == "" {
				continue
			}
			job, ok := jobs[page.jobID]
			if !ok || job.doc != d.id || job.page != page.spec.Index {
				return nil, nil, ErrBadSnapshot
			}
		}
	}
	return docs, jobs, nil
}

func (r *PdfPageRouter) ensureState() {
	if r.docs == nil {
		r.docs = make(map[DocID]*documentState)
	}
	if r.jobs == nil {
		r.jobs = make(map[JobID]*jobState)
	}
	if r.nextJob == 0 {
		r.nextJob = 1
	}
	r.cfg = normalizeConfig(r.cfg)
}

func (r *PdfPageRouter) document(doc DocID) (*documentState, error) {
	if r.docs == nil {
		return nil, ErrDocNotFound
	}
	d, ok := r.docs[doc]
	if !ok {
		return nil, ErrDocNotFound
	}
	return d, nil
}

func validatePage(d *documentState, page int) error {
	if page < 1 || page > len(d.pages) {
		return ErrPageOutOfRange
	}
	return nil
}

func (r *PdfPageRouter) newJobID() JobID {
	for {
		jobID := JobID(fmt.Sprintf("job-%d", r.nextJob))
		r.nextJob++
		if _, exists := r.jobs[jobID]; !exists {
			return jobID
		}
	}
}

func (r *PdfPageRouter) queuedJobCount(d *documentState) int {
	count := 0
	for i := range d.pages {
		page := &d.pages[i]
		if page.jobID == "" {
			continue
		}
		if job, ok := r.jobs[page.jobID]; ok && job.status == jobQueued {
			count++
		}
	}
	return count
}

func enqueuedJobCount(d *documentState) int {
	count := 0
	for i := range d.pages {
		if d.pages[i].kind == PageKindImage && d.pages[i].jobID != "" {
			count++
		}
	}
	return count
}
