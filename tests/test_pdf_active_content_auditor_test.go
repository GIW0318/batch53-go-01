package task

import (
	"bytes"
	"compress/zlib"
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-vuln-01"
)

func newPdfAuditor() *impl.PdfActiveContentAuditor {
	return impl.NewPdfActiveContentAuditor(impl.AuditConfig{
		MaxObjects:       64,
		DecompressBudget: 1 << 20,
		MaxActionDepth:   16,
		MaxSnapshotBytes: 1 << 20,
	})
}

func pdfDoc(objects ...impl.PdfObject) impl.PdfDocument {
	return impl.PdfDocument{
		XrefStyle: impl.XrefClassic,
		Revisions: []impl.DocRevision{{Objects: objects}},
	}
}

func deflate(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		t.Fatalf("zlib write failed: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("zlib close failed: %v", err)
	}
	return buf.Bytes()
}

func mustRegisterPdf(t *testing.T, a *impl.PdfActiveContentAuditor, id string, doc impl.PdfDocument) {
	t.Helper()
	if err := a.RegisterDocument(id, doc); err != nil {
		t.Fatalf("RegisterDocument(%s) failed: %v", id, err)
	}
}

func TestRegisterRejectsBlankDocumentID(t *testing.T) {
	a := newPdfAuditor()
	err := a.RegisterDocument("   ", pdfDoc(impl.PdfObject{Number: 1, Kind: impl.KindPage}))
	if !errors.Is(err, impl.ErrInvalidDocument) {
		t.Fatalf("blank document error = %v, want ErrInvalidDocument", err)
	}
	if ids := a.DocumentIDs(); len(ids) != 0 {
		t.Fatalf("DocumentIDs after rejection = %v, want empty", ids)
	}
}

func TestRegisterRejectsUnknownXrefStyle(t *testing.T) {
	a := newPdfAuditor()
	doc := pdfDoc(impl.PdfObject{Number: 1, Kind: impl.KindPage})
	doc.XrefStyle = "hybrid"
	if err := a.RegisterDocument("doc-1", doc); !errors.Is(err, impl.ErrMalformedXref) {
		t.Fatalf("hybrid xref error = %v, want ErrMalformedXref", err)
	}
	doc.XrefStyle = impl.XrefStream
	if err := a.RegisterDocument("doc-1", doc); err != nil {
		t.Fatalf("stream xref registration failed: %v", err)
	}
}

func TestObjectLimitEnforced(t *testing.T) {
	a := impl.NewPdfActiveContentAuditor(impl.AuditConfig{MaxObjects: 3, DecompressBudget: 1 << 10, MaxActionDepth: 4, MaxSnapshotBytes: 1 << 10})
	doc := pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog},
		impl.PdfObject{Number: 2, Kind: impl.KindPage},
		impl.PdfObject{Number: 3, Kind: impl.KindAction},
		impl.PdfObject{Number: 4, Kind: impl.KindJavaScript},
	)
	if err := a.RegisterDocument("doc-1", doc); !errors.Is(err, impl.ErrObjectLimit) {
		t.Fatalf("over limit error = %v, want ErrObjectLimit", err)
	}
	if ids := a.DocumentIDs(); len(ids) != 0 {
		t.Fatalf("rejected document still registered: %v", ids)
	}
}

func TestParseListsAllObjects(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog, Ref: 2},
		impl.PdfObject{Number: 2, Kind: impl.KindPage, Ref: 3},
		impl.PdfObject{Number: 3, Kind: impl.KindJavaScript, Payload: []byte("app.alert(1)")},
	))
	gens, err := a.ParseObjects("doc-1")
	if err != nil {
		t.Fatalf("ParseObjects failed: %v", err)
	}
	if len(gens) != 3 {
		t.Fatalf("generations = %d, want 3", len(gens))
	}
	for i, want := range []int{1, 2, 3} {
		if gens[i].Number != want {
			t.Fatalf("generation[%d].Number = %d, want %d", i, gens[i].Number, want)
		}
		if gens[i].Generation != 1 || !gens[i].Active {
			t.Fatalf("generation[%d] = %+v, want generation 1 active", i, gens[i])
		}
		if gens[i].Hash == "" {
			t.Fatalf("generation[%d] has empty content digest", i)
		}
	}
}

func TestResolvePrefersLatestRevision(t *testing.T) {
	a := newPdfAuditor()
	doc := impl.PdfDocument{
		XrefStyle: impl.XrefClassic,
		Revisions: []impl.DocRevision{
			{Objects: []impl.PdfObject{{Number: 7, Kind: impl.KindPage, Payload: []byte("old")}}},
			{Objects: []impl.PdfObject{
				{Number: 7, Kind: impl.KindJavaScript, Payload: []byte("new")},
				{Number: 8, Kind: impl.KindLaunch},
			}},
		},
	}
	mustRegisterPdf(t, a, "doc-1", doc)
	got, ok := a.ResolveObject("doc-1", 7)
	if !ok {
		t.Fatal("ResolveObject(7) missing")
	}
	if got.Kind != impl.KindJavaScript || got.Generation != 2 || !got.Active {
		t.Fatalf("resolved object = %+v, want latest javascript generation 2", got)
	}
	second, ok := a.ResolveObject("doc-1", 8)
	if !ok || second.Generation != 2 {
		t.Fatalf("resolved object 8 = %+v ok=%v, want generation 2", second, ok)
	}
	if _, ok := a.ResolveObject("doc-1", 99); ok {
		t.Fatal("unknown object number resolved")
	}
}

func TestObjectStreamObjectsIncluded(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog},
		impl.PdfObject{Number: 12, Kind: impl.KindJavaScript, InObjectStream: true, Payload: []byte("this.exportDataObject({})")},
	))
	gens, err := a.ParseObjects("doc-1")
	if err != nil {
		t.Fatalf("ParseObjects failed: %v", err)
	}
	found := false
	for _, g := range gens {
		if g.Number == 12 {
			found = true
			if g.Kind != impl.KindJavaScript {
				t.Fatalf("object stream object kind = %q, want javascript", g.Kind)
			}
		}
	}
	if !found {
		t.Fatal("object stored in object stream missing from parse result")
	}
	if err := a.MarkActiveContent("doc-1", 12, impl.KindJavaScript); err != nil {
		t.Fatalf("MarkActiveContent failed: %v", err)
	}
	verdict, err := a.Verdict("doc-1")
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if verdict.Active != 1 {
		t.Fatalf("active count = %d, want 1", verdict.Active)
	}
}

func TestDecodeStreamInflatesFlate(t *testing.T) {
	a := newPdfAuditor()
	plain := []byte("%PDF script payload with embedded launch")
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 5, Kind: impl.KindJavaScript, Filter: impl.FilterFlate, Payload: deflate(t, plain)},
	))
	got, err := a.DecodeStream("doc-1", 5, 4096)
	if err != nil {
		t.Fatalf("DecodeStream failed: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decoded payload = %q, want %q", got, plain)
	}
}

func TestDecodeStreamBudgetEnforced(t *testing.T) {
	a := newPdfAuditor()
	plain := bytes.Repeat([]byte("A"), 4096)
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 5, Kind: impl.KindJavaScript, Filter: impl.FilterFlate, Payload: deflate(t, plain)},
	))
	if _, err := a.DecodeStream("doc-1", 5, 64); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("tight budget error = %v, want ErrBudgetExceeded", err)
	}
	got, err := a.DecodeStream("doc-1", 5, 8192)
	if err != nil {
		t.Fatalf("generous budget decode failed: %v", err)
	}
	if len(got) != len(plain) {
		t.Fatalf("decoded length = %d, want %d", len(got), len(plain))
	}
}

func TestDecodeStreamUnsupportedFilter(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 5, Kind: impl.KindJavaScript, Filter: "lzw", Payload: []byte("opaque")},
	))
	if _, err := a.DecodeStream("doc-1", 5, 1024); !errors.Is(err, impl.ErrUnsupportedFilter) {
		t.Fatalf("unsupported filter error = %v, want ErrUnsupportedFilter", err)
	}
}

func TestActionChainFollowsRefs(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog, Ref: 2},
		impl.PdfObject{Number: 2, Kind: impl.KindAction, Ref: 3},
		impl.PdfObject{Number: 3, Kind: impl.KindJavaScript, Ref: 4},
		impl.PdfObject{Number: 4, Kind: impl.KindEmbeddedFile},
	))
	steps, err := a.ExpandActionChain("doc-1", 1, 8)
	if err != nil {
		t.Fatalf("ExpandActionChain failed: %v", err)
	}
	if len(steps) != 3 {
		t.Fatalf("steps = %d, want 3 (%+v)", len(steps), steps)
	}
	wantKinds := []string{impl.KindAction, impl.KindJavaScript, impl.KindEmbeddedFile}
	wantTos := []int{2, 3, 4}
	for i := range steps {
		if steps[i].Kind != wantKinds[i] || steps[i].To != wantTos[i] {
			t.Fatalf("step[%d] = %+v, want kind %s to %d", i, steps[i], wantKinds[i], wantTos[i])
		}
		if steps[i].Depth != i+1 {
			t.Fatalf("step[%d].Depth = %d, want %d", i, steps[i].Depth, i+1)
		}
	}
}

func TestActionChainDepthExceeded(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog, Ref: 2},
		impl.PdfObject{Number: 2, Kind: impl.KindAction, Ref: 3},
		impl.PdfObject{Number: 3, Kind: impl.KindJavaScript, Ref: 4},
		impl.PdfObject{Number: 4, Kind: impl.KindEmbeddedFile},
	))
	steps, err := a.ExpandActionChain("doc-1", 1, 2)
	if !errors.Is(err, impl.ErrDepthExceeded) {
		t.Fatalf("depth error = %v, want ErrDepthExceeded", err)
	}
	if len(steps) != 2 {
		t.Fatalf("partial steps = %d, want 2", len(steps))
	}
}

func TestMarkActiveContentDedupesAndVerdict(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog},
		impl.PdfObject{Number: 2, Kind: impl.KindJavaScript},
	))
	for i := 0; i < 2; i++ {
		if err := a.MarkActiveContent("doc-1", 2, impl.KindJavaScript); err != nil {
			t.Fatalf("MarkActiveContent attempt %d failed: %v", i+1, err)
		}
	}
	verdict, err := a.Verdict("doc-1")
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if verdict.Active != 1 || len(verdict.Findings) != 1 {
		t.Fatalf("after duplicate mark active=%d findings=%v, want 1/1", verdict.Active, verdict.Findings)
	}
	if verdict.Status != impl.StatusRisky {
		t.Fatalf("status = %q, want %q", verdict.Status, impl.StatusRisky)
	}
	if err := a.MarkActiveContent("doc-1", 1, impl.KindLaunch); err != nil {
		t.Fatalf("MarkActiveContent(1) failed: %v", err)
	}
	verdict, err = a.Verdict("doc-1")
	if err != nil {
		t.Fatalf("Verdict after second mark failed: %v", err)
	}
	if verdict.Active != 2 || verdict.Objects != 2 {
		t.Fatalf("verdict = %+v, want active 2 objects 2", verdict)
	}
	if err := a.MarkActiveContent("doc-1", 42, impl.KindJavaScript); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("unknown object mark error = %v, want ErrObjectNotFound", err)
	}
}

func TestVerdictCleanWithoutFindings(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog},
		impl.PdfObject{Number: 2, Kind: impl.KindPage},
	))
	verdict, err := a.Verdict("doc-1")
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if verdict.Status != impl.StatusClean || verdict.Active != 0 || len(verdict.Findings) != 0 {
		t.Fatalf("verdict = %+v, want clean with no findings", verdict)
	}
	if verdict.Objects != 2 {
		t.Fatalf("object count = %d, want 2", verdict.Objects)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	a := newPdfAuditor()
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog, Ref: 2},
		impl.PdfObject{Number: 2, Kind: impl.KindJavaScript},
	))
	if err := a.MarkActiveContent("doc-1", 2, impl.KindJavaScript); err != nil {
		t.Fatalf("MarkActiveContent failed: %v", err)
	}
	data, err := a.ExportSnapshot()
	if err != nil {
		t.Fatalf("ExportSnapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("ExportSnapshot returned empty payload")
	}
	restored := newPdfAuditor()
	if err := restored.RestoreSnapshot(data); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	if ids := restored.DocumentIDs(); len(ids) != 1 || ids[0] != "doc-1" {
		t.Fatalf("restored documents = %v, want [doc-1]", ids)
	}
	obj, ok := restored.ResolveObject("doc-1", 2)
	if !ok || obj.Kind != impl.KindJavaScript {
		t.Fatalf("restored object = %+v ok=%v", obj, ok)
	}
	verdict, err := restored.Verdict("doc-1")
	if err != nil {
		t.Fatalf("Verdict after restore failed: %v", err)
	}
	if verdict.Active != 1 || verdict.Status != impl.StatusRisky {
		t.Fatalf("restored verdict = %+v, want one risky finding", verdict)
	}
}

func TestSnapshotSizeLimit(t *testing.T) {
	a := impl.NewPdfActiveContentAuditor(impl.AuditConfig{MaxObjects: 16, DecompressBudget: 1 << 10, MaxActionDepth: 4, MaxSnapshotBytes: 8})
	mustRegisterPdf(t, a, "doc-1", pdfDoc(
		impl.PdfObject{Number: 1, Kind: impl.KindCatalog, Payload: []byte("a reasonably long payload")},
	))
	if _, err := a.ExportSnapshot(); !errors.Is(err, impl.ErrSnapshotTooLarge) {
		t.Fatalf("snapshot error = %v, want ErrSnapshotTooLarge", err)
	}
}
