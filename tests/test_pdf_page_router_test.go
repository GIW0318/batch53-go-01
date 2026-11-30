package task

import (
	"errors"
	"strconv"
	"sync"
	"testing"

	impl "gsb/batch53-go-data-crawl2-01"
)

func newRouter(t *testing.T) *impl.PdfPageRouter {
	t.Helper()
	return impl.NewPdfPageRouter(impl.RouterConfig{
		MaxPagesPerDoc: 10,
		MaxImageBudget: 4,
		MaxRetries:     2,
		MaxQueuePerDoc: 4,
	})
}

func textDocument(id string, pages int) impl.Document {
	specs := make([]impl.PageSpec, 0, pages)
	for i := 1; i <= pages; i++ {
		specs = append(specs, impl.PageSpec{
			Index:        i,
			Text:         "page-" + strconv.Itoa(i),
			HasTextLayer: true,
			TextComplete: true,
		})
	}
	return impl.Document{ID: impl.DocID(id), Pages: specs}
}

func imageDocument(id string, pages int) impl.Document {
	specs := make([]impl.PageSpec, 0, pages)
	for i := 1; i <= pages; i++ {
		specs = append(specs, impl.PageSpec{Index: i})
	}
	return impl.Document{ID: impl.DocID(id), Pages: specs}
}

func openDocument(t *testing.T, r *impl.PdfPageRouter, doc impl.Document) impl.DocID {
	t.Helper()
	id, err := r.OpenDocument(doc)
	if err != nil {
		t.Fatalf("OpenDocument(%s) failed: %v", doc.ID, err)
	}
	return id
}

func TestOpenDocumentValidatesSpec(t *testing.T) {
	r := newRouter(t)

	if _, err := r.OpenDocument(impl.Document{Pages: []impl.PageSpec{{Index: 1}}}); !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("blank id error = %v, want ErrInvalidDocument", err)
	}
	if _, err := r.OpenDocument(impl.Document{ID: "empty"}); !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("empty pages error = %v, want ErrInvalidDocument", err)
	}
	gap := impl.Document{ID: "gap", Pages: []impl.PageSpec{
		{Index: 1, Text: "a", HasTextLayer: true, TextComplete: true},
		{Index: 3, Text: "c", HasTextLayer: true, TextComplete: true},
	}}
	if _, err := r.OpenDocument(gap); !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("page gap error = %v, want ErrInvalidDocument", err)
	}
	duplicated := impl.Document{ID: "dup", Pages: []impl.PageSpec{
		{Index: 1, Text: "a", HasTextLayer: true, TextComplete: true},
		{Index: 1, Text: "b", HasTextLayer: true, TextComplete: true},
	}}
	if _, err := r.OpenDocument(duplicated); !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("duplicate page error = %v, want ErrInvalidDocument", err)
	}
	if _, err := r.OpenDocument(textDocument("big", 11)); !errors.Is(err, impl.ErrTooManyPages) {
		t.Fatalf("oversized document error = %v, want ErrTooManyPages", err)
	}
}

func TestOpenDocumentRejectsDuplicateID(t *testing.T) {
	r := newRouter(t)
	id := openDocument(t, r, textDocument("contract", 2))
	if id != impl.DocID("contract") {
		t.Fatalf("document id = %q, want contract", id)
	}

	_, err := r.OpenDocument(textDocument("contract", 1))
	if !errors.Is(err, impl.ErrDocExists) {
		t.Fatalf("duplicate open error = %v, want ErrDocExists", err)
	}
	if _, err := r.Stats(id); err != nil {
		t.Fatalf("first document lost after duplicate open: %v", err)
	}
}

func TestClassifyPageKinds(t *testing.T) {
	r := newRouter(t)
	textID := openDocument(t, r, textDocument("text-doc", 3))
	imageID := openDocument(t, r, imageDocument("image-doc", 2))

	if kind, err := r.ClassifyPage(textID, 2); err != nil || kind != impl.PageKindText {
		t.Fatalf("text page classification = %v, %v; want PageKindText, nil", kind, err)
	}
	if kind, err := r.ClassifyPage(imageID, 1); err != nil || kind != impl.PageKindImage {
		t.Fatalf("image page classification = %v, %v; want PageKindImage, nil", kind, err)
	}
	if _, err := r.ClassifyPage(textID, 9); !errors.Is(err, impl.ErrPageOutOfRange) {
		t.Fatalf("out of range error = %v, want ErrPageOutOfRange", err)
	}
	if _, err := r.ClassifyPage(impl.DocID("missing"), 1); !errors.Is(err, impl.ErrDocNotFound) {
		t.Fatalf("missing document error = %v, want ErrDocNotFound", err)
	}
}

func TestExtractTextFromTextPage(t *testing.T) {
	r := newRouter(t)
	textID := openDocument(t, r, textDocument("text-doc", 3))
	imageID := openDocument(t, r, imageDocument("image-doc", 1))

	block, err := r.ExtractText(textID, 2)
	if err != nil {
		t.Fatalf("ExtractText failed: %v", err)
	}
	if block.Text != "page-2" || block.Page != 2 || block.Doc != textID || block.Source != impl.SourceTextLayer {
		t.Fatalf("text block = %+v, want page 2 text from the text layer", block)
	}

	if _, err := r.ExtractText(imageID, 1); !errors.Is(err, impl.ErrPageNotText) {
		t.Fatalf("image page text extraction error = %v, want ErrPageNotText", err)
	}
}

func TestQueueImageIsIdempotentPerPage(t *testing.T) {
	r := newRouter(t)
	textID := openDocument(t, r, textDocument("text-doc", 2))
	imageID := openDocument(t, r, imageDocument("image-doc", 2))

	first, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("first QueueImage failed: %v", err)
	}
	second, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("second QueueImage failed: %v", err)
	}
	if first != second {
		t.Fatalf("job id changed on repeated queue: %q vs %q", first, second)
	}
	stats, err := r.Stats(imageID)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Queued != 1 {
		t.Fatalf("queued jobs = %d, want 1", stats.Queued)
	}

	if _, err := r.QueueImage(textID, 1); !errors.Is(err, impl.ErrPageNotImage) {
		t.Fatalf("text page queue error = %v, want ErrPageNotImage", err)
	}
}

func TestCompleteImageStoresPageText(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 1))

	job, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("QueueImage failed: %v", err)
	}
	if err := r.CompleteImage(job, impl.TextBlock{Text: "scanned-1"}); err != nil {
		t.Fatalf("CompleteImage failed: %v", err)
	}
	if err := r.CompleteImage(job, impl.TextBlock{Text: "scanned-again"}); !errors.Is(err, impl.ErrJobDone) {
		t.Fatalf("second completion error = %v, want ErrJobDone", err)
	}
	if err := r.CompleteImage(impl.JobID("missing-job"), impl.TextBlock{Text: "x"}); !errors.Is(err, impl.ErrJobNotFound) {
		t.Fatalf("unknown job error = %v, want ErrJobNotFound", err)
	}

	assembled, err := r.Assemble(imageID)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}
	if len(assembled.Pages) != 1 || assembled.Pages[0].Text != "scanned-1" {
		t.Fatalf("assembled pages = %+v, want one page with scanned-1", assembled.Pages)
	}
	if !assembled.Complete || len(assembled.Missing) != 0 {
		t.Fatalf("assembled completeness = %v, missing %v; want complete", assembled.Complete, assembled.Missing)
	}
}

func TestAssemblePreservesPageOrder(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 3))

	jobs := make([]impl.JobID, 4)
	for page := 1; page <= 3; page++ {
		job, err := r.QueueImage(imageID, page)
		if err != nil {
			t.Fatalf("QueueImage(page %d) failed: %v", page, err)
		}
		jobs[page] = job
	}
	texts := []string{"s1", "s2", "s3"}
	for _, page := range []int{3, 1, 2} {
		if err := r.CompleteImage(jobs[page], impl.TextBlock{Text: texts[page-1]}); err != nil {
			t.Fatalf("CompleteImage(page %d) failed: %v", page, err)
		}
	}

	assembled, err := r.Assemble(imageID)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}
	if len(assembled.Pages) != 3 {
		t.Fatalf("assembled page count = %d, want 3", len(assembled.Pages))
	}
	for i, want := range texts {
		if assembled.Pages[i].Page != i+1 || assembled.Pages[i].Text != want {
			t.Fatalf("page %d = %+v, want page %d text %q", i, assembled.Pages[i], i+1, want)
		}
	}
}

func TestAssembleRejectsPendingPages(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 2))

	job, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("QueueImage failed: %v", err)
	}
	if err := r.CompleteImage(job, impl.TextBlock{Text: "first"}); err != nil {
		t.Fatalf("CompleteImage failed: %v", err)
	}
	if _, err := r.Assemble(imageID); !errors.Is(err, impl.ErrPagesPending) {
		t.Fatalf("assembly with pending page error = %v, want ErrPagesPending", err)
	}
}

func TestSetBudgetValidatesAndClamps(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 3))

	if err := r.SetBudget(imageID, -1); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("negative budget error = %v, want ErrInvalidBudget", err)
	}
	if err := r.SetBudget(imageID, 2); err != nil {
		t.Fatalf("SetBudget(2) failed: %v", err)
	}
	for page := 1; page <= 2; page++ {
		if _, err := r.QueueImage(imageID, page); err != nil {
			t.Fatalf("QueueImage(page %d) failed: %v", page, err)
		}
	}
	if _, err := r.QueueImage(imageID, 3); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("exhausted budget error = %v, want ErrBudgetExhausted", err)
	}
	if err := r.SetBudget(imageID, 99); err != nil {
		t.Fatalf("SetBudget(99) failed: %v", err)
	}
	stats, err := r.Stats(imageID)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Budget != 4 {
		t.Fatalf("budget after clamp = %d, want 4", stats.Budget)
	}
	if _, err := r.QueueImage(imageID, 3); err != nil {
		t.Fatalf("QueueImage after raising budget failed: %v", err)
	}
}

func TestBudgetLoweringKeepsQueuedJobs(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 4))

	jobs := make([]impl.JobID, 4)
	for page := 1; page <= 3; page++ {
		job, err := r.QueueImage(imageID, page)
		if err != nil {
			t.Fatalf("QueueImage(page %d) failed: %v", page, err)
		}
		jobs[page] = job
	}
	if err := r.SetBudget(imageID, 2); err != nil {
		t.Fatalf("SetBudget(2) failed: %v", err)
	}
	for page := 1; page <= 3; page++ {
		if err := r.CompleteImage(jobs[page], impl.TextBlock{Text: "kept"}); err != nil {
			t.Fatalf("queued job %d was dropped: %v", page, err)
		}
	}
	if _, err := r.QueueImage(imageID, 4); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("queue above lowered budget error = %v, want ErrBudgetExhausted", err)
	}
}

func TestEmptyImageResultMarksFailure(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 1))

	job, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("QueueImage failed: %v", err)
	}
	if err := r.CompleteImage(job, impl.TextBlock{}); !errors.Is(err, impl.ErrEmptyResult) {
		t.Fatalf("empty result error = %v, want ErrEmptyResult", err)
	}
	stats, err := r.Stats(imageID)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Failed != 1 || stats.Queued != 0 {
		t.Fatalf("stats after empty result = %+v, want one failed job and empty queue", stats)
	}

	if err := r.Retry(job); err != nil {
		t.Fatalf("Retry failed: %v", err)
	}
	stats, err = r.Stats(imageID)
	if err != nil {
		t.Fatalf("Stats after retry failed: %v", err)
	}
	if stats.Queued != 1 || stats.Failed != 0 || stats.Retries != 1 {
		t.Fatalf("stats after retry = %+v, want queued 1, failed 0, retries 1", stats)
	}
	if err := r.CompleteImage(job, impl.TextBlock{Text: "recovered"}); err != nil {
		t.Fatalf("CompleteImage after retry failed: %v", err)
	}
	assembled, err := r.Assemble(imageID)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}
	if len(assembled.Pages) != 1 || assembled.Pages[0].Text != "recovered" {
		t.Fatalf("assembled after retry = %+v, want recovered", assembled.Pages)
	}
}

func TestRetryRejectsNonFailedJobs(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 1))

	job, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("QueueImage failed: %v", err)
	}
	if err := r.Retry(job); !errors.Is(err, impl.ErrJobNotFailed) {
		t.Fatalf("retry of queued job error = %v, want ErrJobNotFailed", err)
	}
	if err := r.Retry(impl.JobID("missing-job")); !errors.Is(err, impl.ErrJobNotFound) {
		t.Fatalf("retry of unknown job error = %v, want ErrJobNotFound", err)
	}
}

func TestStatsCountsPages(t *testing.T) {
	r := newRouter(t)
	textID := openDocument(t, r, textDocument("text-doc", 3))
	imageID := openDocument(t, r, imageDocument("image-doc", 2))

	textStats, err := r.Stats(textID)
	if err != nil {
		t.Fatalf("Stats(text document) failed: %v", err)
	}
	wantText := impl.DocStats{Doc: textID, Pages: 3, TextPages: 3, ImagePages: 0, Queued: 0, Completed: 0, Failed: 0, Retries: 0, Budget: 4}
	if textStats != wantText {
		t.Fatalf("text document stats = %+v, want %+v", textStats, wantText)
	}

	jobOne, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("QueueImage(page 1) failed: %v", err)
	}
	if err := r.CompleteImage(jobOne, impl.TextBlock{Text: "one"}); err != nil {
		t.Fatalf("CompleteImage(page 1) failed: %v", err)
	}
	if _, err := r.QueueImage(imageID, 2); err != nil {
		t.Fatalf("QueueImage(page 2) failed: %v", err)
	}
	imageStats, err := r.Stats(imageID)
	if err != nil {
		t.Fatalf("Stats(image document) failed: %v", err)
	}
	wantImage := impl.DocStats{Doc: imageID, Pages: 2, TextPages: 0, ImagePages: 2, Queued: 1, Completed: 1, Failed: 0, Retries: 0, Budget: 4}
	if imageStats != wantImage {
		t.Fatalf("image document stats = %+v, want %+v", imageStats, wantImage)
	}
}

func TestSnapshotRestoreKeepsUnfinishedQueue(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 2))

	jobOne, err := r.QueueImage(imageID, 1)
	if err != nil {
		t.Fatalf("QueueImage(page 1) failed: %v", err)
	}
	jobTwo, err := r.QueueImage(imageID, 2)
	if err != nil {
		t.Fatalf("QueueImage(page 2) failed: %v", err)
	}
	if err := r.CompleteImage(jobOne, impl.TextBlock{Text: "first"}); err != nil {
		t.Fatalf("CompleteImage(page 1) failed: %v", err)
	}
	payload, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := newRouter(t)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats, err := restored.Stats(imageID)
	if err != nil {
		t.Fatalf("Stats after restore failed: %v", err)
	}
	if stats.Queued != 1 || stats.Completed != 1 || stats.Pages != 2 {
		t.Fatalf("stats after restore = %+v, want queued 1, completed 1, pages 2", stats)
	}
	if _, err := restored.Assemble(imageID); !errors.Is(err, impl.ErrPagesPending) {
		t.Fatalf("assembly after restore error = %v, want ErrPagesPending", err)
	}
	if err := restored.CompleteImage(jobTwo, impl.TextBlock{Text: "second"}); err != nil {
		t.Fatalf("restored job was not resumable: %v", err)
	}
	assembled, err := restored.Assemble(imageID)
	if err != nil {
		t.Fatalf("Assemble after restore failed: %v", err)
	}
	if len(assembled.Pages) != 2 || assembled.Pages[1].Text != "second" {
		t.Fatalf("assembled after restore = %+v, want second page text", assembled.Pages)
	}

	other := newRouter(t)
	keepID := openDocument(t, other, textDocument("keep", 1))
	if err := other.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
	if _, err := other.Stats(keepID); err != nil {
		t.Fatalf("state was damaged by failed restore: %v", err)
	}
}

func TestConcurrentQueueImageReturnsOneJob(t *testing.T) {
	r := newRouter(t)
	imageID := openDocument(t, r, imageDocument("scan", 1))

	const workers = 10
	var wg sync.WaitGroup
	jobs := make([]impl.JobID, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			jobs[idx], errs[idx] = r.QueueImage(imageID, 1)
		}(i)
	}
	wg.Wait()

	unique := make(map[impl.JobID]bool, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent QueueImage failed: %v", errs[i])
		}
		unique[jobs[i]] = true
	}
	if len(unique) != 1 {
		t.Fatalf("unique job ids = %d, want 1", len(unique))
	}
	stats, err := r.Stats(imageID)
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Queued != 1 {
		t.Fatalf("queued after concurrent enqueue = %d, want 1", stats.Queued)
	}
}
