package task

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"

	impl "gsb/batch53-go-app-server-03"
)

func sequencerConfig() impl.SequencerConfig {
	return impl.SequencerConfig{
		MaxPendingOps:    32,
		MaxOpLength:      32,
		MaxHistory:       100,
		MaxSnapshotBytes: 1 << 20,
	}
}

func mustDocument(t *testing.T, s *impl.OperationTransformSequencer, docID string) {
	t.Helper()
	if err := s.CreateDocument(docID); err != nil {
		t.Fatalf("CreateDocument(%q) failed: %v", docID, err)
	}
}

func mustSubmit(t *testing.T, s *impl.OperationTransformSequencer, docID string, op impl.Operation) int {
	t.Helper()
	revision, err := s.Submit(docID, op)
	if err != nil {
		t.Fatalf("Submit(%q,%q) failed: %v", docID, op.ID, err)
	}
	return revision
}

func mustApply(t *testing.T, s *impl.OperationTransformSequencer, docID string) int {
	t.Helper()
	revision, ok, err := s.ApplyNext(docID)
	if err != nil {
		t.Fatalf("ApplyNext(%q) failed: %v", docID, err)
	}
	if !ok {
		t.Fatalf("ApplyNext(%q) reported nothing pending", docID)
	}
	return revision
}

func TestCreateDocumentAndLookups(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())

	if err := s.CreateDocument("doc-1"); err != nil {
		t.Fatalf("CreateDocument failed: %v", err)
	}
	if err := s.CreateDocument("doc-1"); !errors.Is(err, impl.ErrDocumentExists) {
		t.Fatalf("duplicate CreateDocument error = %v, want ErrDocumentExists", err)
	}
	if err := s.CreateDocument("  "); !errors.Is(err, impl.ErrInvalidDocumentID) {
		t.Fatalf("blank CreateDocument error = %v, want ErrInvalidDocumentID", err)
	}
	if text, ok := s.Text("doc-1"); !ok || text != "" {
		t.Fatalf("Text(doc-1) = %q,%v want empty,true", text, ok)
	}
	if revision, ok := s.Revision("doc-1"); !ok || revision != 0 {
		t.Fatalf("Revision(doc-1) = %d,%v want 0,true", revision, ok)
	}
	if _, ok := s.Text("missing"); ok {
		t.Fatal("Text(missing) reported a document")
	}
	if _, ok := s.Revision("missing"); ok {
		t.Fatal("Revision(missing) reported a document")
	}
}

func TestSubmitAssignsMonotonicRevisions(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")

	for i, id := range []string{"op-1", "op-2", "op-3"} {
		revision := mustSubmit(t, s, "doc-1", impl.Operation{ID: id, BaseRev: 0, Pos: 0, Insert: "x"})
		if revision != i+1 {
			t.Fatalf("%s assigned revision %d, want %d", id, revision, i+1)
		}
	}
	pending := s.Pending("doc-1")
	if len(pending) != 3 {
		t.Fatalf("pending operations = %d, want 3", len(pending))
	}
	for i, op := range pending {
		if op.Revision != i+1 {
			t.Fatalf("pending[%d].Revision = %d, want %d", i, op.Revision, i+1)
		}
		if op.State != impl.OpStateSequenced {
			t.Fatalf("pending[%d].State = %q, want sequenced", i, op.State)
		}
	}
	if revision, ok := s.Revision("doc-1"); !ok || revision != 0 {
		t.Fatalf("document revision before apply = %d,%v want 0,true", revision, ok)
	}
}

func TestSubmitRejectsInvalidOperation(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")

	cases := []impl.Operation{
		{ID: "", BaseRev: 0, Pos: 0, Insert: "x"},
		{ID: "op-1", BaseRev: 0, Pos: -1, Insert: "x"},
		{ID: "op-2", BaseRev: 0, Pos: 0, Delete: -1, Insert: "x"},
		{ID: "op-3", BaseRev: 0, Pos: 0, Insert: ""},
	}
	for _, op := range cases {
		if _, err := s.Submit("doc-1", op); !errors.Is(err, impl.ErrInvalidOperation) {
			t.Fatalf("Submit(%+v) error = %v, want ErrInvalidOperation", op, err)
		}
	}
	if pending := s.Pending("doc-1"); len(pending) != 0 {
		t.Fatalf("pending operations = %d, want 0", len(pending))
	}
}

func TestSubmitRejectsBaseOutOfRange(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")

	if _, err := s.Submit("doc-1", impl.Operation{ID: "op-1", BaseRev: 1, Pos: 0, Insert: "x"}); !errors.Is(err, impl.ErrInvalidBase) {
		t.Fatalf("future base error = %v, want ErrInvalidBase", err)
	}
	if _, err := s.Submit("doc-1", impl.Operation{ID: "op-2", BaseRev: -1, Pos: 0, Insert: "x"}); !errors.Is(err, impl.ErrInvalidBase) {
		t.Fatalf("negative base error = %v, want ErrInvalidBase", err)
	}
}

func TestOperationLengthLimit(t *testing.T) {
	cfg := sequencerConfig()
	cfg.MaxOpLength = 4
	s := impl.NewOperationTransformSequencer(cfg)
	mustDocument(t, s, "doc-1")

	if _, err := s.Submit("doc-1", impl.Operation{ID: "op-1", Pos: 0, Insert: "12345"}); !errors.Is(err, impl.ErrOperationTooLong) {
		t.Fatalf("overlong insert error = %v, want ErrOperationTooLong", err)
	}
	if pending := s.Pending("doc-1"); len(pending) != 0 {
		t.Fatalf("pending operations = %d, want 0", len(pending))
	}
	if _, err := s.Submit("doc-1", impl.Operation{ID: "op-2", Pos: 0, Insert: "1234"}); err != nil {
		t.Fatalf("boundary-length insert failed: %v", err)
	}
}

func TestPendingCountLimit(t *testing.T) {
	cfg := sequencerConfig()
	cfg.MaxPendingOps = 2
	s := impl.NewOperationTransformSequencer(cfg)
	mustDocument(t, s, "doc-1")

	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-1", Pos: 0, Insert: "a"})
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-2", Pos: 0, Insert: "b"})
	if _, err := s.Submit("doc-1", impl.Operation{ID: "op-3", Pos: 0, Insert: "c"}); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("third Submit error = %v, want ErrPendingLimit", err)
	}
	if pending := s.Pending("doc-1"); len(pending) != 2 {
		t.Fatalf("pending operations = %d, want 2", len(pending))
	}
}

func TestDocumentMismatchRejected(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-a")
	mustDocument(t, s, "doc-b")

	if _, err := s.Submit("doc-a", impl.Operation{ID: "op-1", DocID: "doc-b", Pos: 0, Insert: "x"}); !errors.Is(err, impl.ErrDocumentMismatch) {
		t.Fatalf("cross-document Submit error = %v, want ErrDocumentMismatch", err)
	}
	if _, err := s.Submit("doc-a", impl.Operation{ID: "op-2", DocID: "doc-a", Pos: 0, Insert: "x"}); err != nil {
		t.Fatalf("matching document Submit failed: %v", err)
	}
	if _, err := s.Submit("doc-x", impl.Operation{ID: "op-3", Pos: 0, Insert: "x"}); !errors.Is(err, impl.ErrDocumentNotFound) {
		t.Fatalf("unknown document Submit error = %v, want ErrDocumentNotFound", err)
	}
}

func TestApplyNextAppliesInRevisionOrder(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-1", Pos: 0, Insert: "a"})
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-2", Pos: 0, Insert: "b"})

	if revision := mustApply(t, s, "doc-1"); revision != 1 {
		t.Fatalf("first applied revision = %d, want 1", revision)
	}
	if revision := mustApply(t, s, "doc-1"); revision != 2 {
		t.Fatalf("second applied revision = %d, want 2", revision)
	}
	revision, ok, err := s.ApplyNext("doc-1")
	if err != nil {
		t.Fatalf("empty ApplyNext failed: %v", err)
	}
	if ok || revision != 0 {
		t.Fatalf("empty ApplyNext = %d,%v want 0,false", revision, ok)
	}

	changes, err := s.ChangesSince("doc-1", 0)
	if err != nil {
		t.Fatalf("ChangesSince failed: %v", err)
	}
	if len(changes) != 2 || changes[0].Revision != 1 || changes[1].Revision != 2 {
		t.Fatalf("changes = %+v, want revisions 1 and 2", changes)
	}
	for i, op := range changes {
		if op.State != impl.OpStateApplied {
			t.Fatalf("changes[%d].State = %q, want applied", i, op.State)
		}
	}
}

func TestApplyNextNothingPending(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")

	revision, ok, err := s.ApplyNext("doc-1")
	if err != nil {
		t.Fatalf("ApplyNext on empty document failed: %v", err)
	}
	if ok || revision != 0 {
		t.Fatalf("ApplyNext on empty document = %d,%v want 0,false", revision, ok)
	}
	if _, _, err := s.ApplyNext("missing"); !errors.Is(err, impl.ErrDocumentNotFound) {
		t.Fatalf("ApplyNext on missing document error = %v, want ErrDocumentNotFound", err)
	}
}

func TestApplyInsertsAndDeletesText(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")

	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-1", BaseRev: 0, Pos: 0, Insert: "hello"})
	if revision := mustApply(t, s, "doc-1"); revision != 1 {
		t.Fatalf("insert applied revision = %d, want 1", revision)
	}
	if text, ok := s.Text("doc-1"); !ok || text != "hello" {
		t.Fatalf("text after insert = %q,%v want hello,true", text, ok)
	}

	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-2", BaseRev: 1, Pos: 2, Delete: 2, Insert: "LP"})
	if revision := mustApply(t, s, "doc-1"); revision != 2 {
		t.Fatalf("replace applied revision = %d, want 2", revision)
	}
	if text, ok := s.Text("doc-1"); !ok || text != "heLPo" {
		t.Fatalf("text after replace = %q,%v want heLPo,true", text, ok)
	}
	if revision, ok := s.Revision("doc-1"); !ok || revision != 2 {
		t.Fatalf("Revision(doc-1) = %d,%v want 2,true", revision, ok)
	}
}

func TestChangesSinceReturnsTail(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")

	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-1", BaseRev: 0, Pos: 0, Insert: "a"})
	mustApply(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-2", BaseRev: 1, Pos: 1, Insert: "b"})
	mustApply(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-3", BaseRev: 2, Pos: 2, Insert: "c"})
	mustApply(t, s, "doc-1")

	tail, err := s.ChangesSince("doc-1", 1)
	if err != nil {
		t.Fatalf("ChangesSince(1) failed: %v", err)
	}
	if len(tail) != 2 || tail[0].Revision != 2 || tail[1].Revision != 3 {
		t.Fatalf("tail = %+v, want revisions 2 and 3", tail)
	}
	empty, err := s.ChangesSince("doc-1", 3)
	if err != nil {
		t.Fatalf("ChangesSince(3) failed: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("tail after latest = %d operations, want 0", len(empty))
	}
	if _, err := s.ChangesSince("missing", 0); !errors.Is(err, impl.ErrDocumentNotFound) {
		t.Fatalf("ChangesSince on missing document error = %v, want ErrDocumentNotFound", err)
	}
}

func TestConfirmMarksAppliedOperation(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-1", BaseRev: 0, Pos: 0, Insert: "abc"})
	mustApply(t, s, "doc-1")

	if err := s.Confirm("doc-1", 1); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	changes, err := s.ChangesSince("doc-1", 0)
	if err != nil {
		t.Fatalf("ChangesSince failed: %v", err)
	}
	if len(changes) != 1 || changes[0].State != impl.OpStateConfirmed {
		t.Fatalf("changes = %+v, want one confirmed operation", changes)
	}
	if err := s.Confirm("doc-1", 1); err != nil {
		t.Fatalf("repeat Confirm failed: %v", err)
	}
	if err := s.Confirm("doc-1", 9); !errors.Is(err, impl.ErrRevisionNotFound) {
		t.Fatalf("unknown revision Confirm error = %v, want ErrRevisionNotFound", err)
	}
}

func TestSnapshotRestoreKeepsTextAndPending(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-1", BaseRev: 0, Pos: 0, Insert: "abc"})
	mustApply(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-2", BaseRev: 1, Pos: 3, Insert: "d"})

	data, err := s.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}
	restored := impl.NewOperationTransformSequencer(sequencerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if text, ok := restored.Text("doc-1"); !ok || text != "abc" {
		t.Fatalf("restored text = %q,%v want abc,true", text, ok)
	}
	if revision, ok := restored.Revision("doc-1"); !ok || revision != 1 {
		t.Fatalf("restored revision = %d,%v want 1,true", revision, ok)
	}
	pending := restored.Pending("doc-1")
	if len(pending) != 1 || pending[0].ID != "op-2" {
		t.Fatalf("restored pending = %+v, want op-2", pending)
	}
	if revision := mustApply(t, restored, "doc-1"); revision != 2 {
		t.Fatalf("apply after restore revision = %d, want 2", revision)
	}
	if text, ok := restored.Text("doc-1"); !ok || text != "abcd" {
		t.Fatalf("text after restored apply = %q,%v want abcd,true", text, ok)
	}
}

func TestRestoreRejectsMalformedPayloadAndRegression(t *testing.T) {
	s := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-1", BaseRev: 0, Pos: 0, Insert: "a"})
	mustApply(t, s, "doc-1")
	mustSubmit(t, s, "doc-1", impl.Operation{ID: "op-2", BaseRev: 1, Pos: 1, Insert: "b"})
	mustApply(t, s, "doc-1")
	data, err := s.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}

	other := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, other, "doc-1")
	if err := other.Restore([]byte("not-a-document-snapshot")); !errors.Is(err, impl.ErrMalformedSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrMalformedSnapshot", err)
	}
	if _, ok := other.Revision("doc-1"); !ok {
		t.Fatal("document lost after failed Restore")
	}

	higher := impl.NewOperationTransformSequencer(sequencerConfig())
	mustDocument(t, higher, "doc-1")
	mustSubmit(t, higher, "doc-1", impl.Operation{ID: "h1", BaseRev: 0, Pos: 0, Insert: "x"})
	mustApply(t, higher, "doc-1")
	mustSubmit(t, higher, "doc-1", impl.Operation{ID: "h2", BaseRev: 1, Pos: 1, Insert: "y"})
	mustApply(t, higher, "doc-1")
	mustSubmit(t, higher, "doc-1", impl.Operation{ID: "h3", BaseRev: 2, Pos: 2, Insert: "z"})
	mustApply(t, higher, "doc-1")

	if err := higher.Restore(data); !errors.Is(err, impl.ErrRevisionRegression) {
		t.Fatalf("regressing Restore error = %v, want ErrRevisionRegression", err)
	}
	if revision, ok := higher.Revision("doc-1"); !ok || revision != 3 {
		t.Fatalf("revision after failed Restore = %d,%v want 3,true", revision, ok)
	}
}

func TestConcurrentSubmitAssignsUniqueRevisions(t *testing.T) {
	cfg := sequencerConfig()
	cfg.MaxPendingOps = 64
	s := impl.NewOperationTransformSequencer(cfg)
	mustDocument(t, s, "doc-1")

	const workers = 16
	revisions := make([]int, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			revisions[i], errs[i] = s.Submit("doc-1", impl.Operation{
				ID:      fmt.Sprintf("op-%02d", i),
				BaseRev: 0,
				Pos:     0,
				Insert:  "x",
			})
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Submit(%d) failed: %v", i, err)
		}
	}
	sorted := append([]int(nil), revisions...)
	sort.Ints(sorted)
	for i, revision := range sorted {
		if revision != i+1 {
			t.Fatalf("sorted revisions = %v, want 1..%d", sorted, workers)
		}
	}
	if pending := s.Pending("doc-1"); len(pending) != workers {
		t.Fatalf("pending operations = %d, want %d", len(pending), workers)
	}
}
