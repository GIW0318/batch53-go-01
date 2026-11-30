package task

import (
	"errors"
	"strings"
	"testing"

	impl "gsb/batch53-go-safety-vuln-04"
)

func newDicomAuditor() *impl.DicomDatasetAuditor {
	return impl.NewDicomDatasetAuditor(impl.DicomConfig{
		MaxElements:      64,
		MaxSequenceDepth: 8,
		MaxElementLength: 1 << 20,
		MaxPixelBytes:    1 << 20,
		MaxSnapshotBytes: 1 << 20,
	})
}

func leMeta() impl.FileMeta {
	return impl.FileMeta{TransferSyntax: impl.SyntaxExplicitLE}
}

func nestedDataset() []impl.Element {
	return []impl.Element{
		{Tag: "0008,0020", VR: "DA", Length: 8, Value: []byte("20260101")},
		{Tag: "0008,1111", VR: "SQ", Length: -1, UndefinedLength: true, Delimiter: true, Items: []impl.Element{
			{Tag: "0010,0010", VR: "PN", Length: 4, Value: []byte("DOE^")},
			{Tag: "0008,1120", VR: "SQ", Length: -1, UndefinedLength: true, Delimiter: true, Items: []impl.Element{
				{Tag: "0008,0100", VR: "SH", Length: 4, Value: []byte("CODE")},
			}},
		}},
	}
}

func mustRegisterDataset(t *testing.T, a *impl.DicomDatasetAuditor, id string, elements []impl.Element) {
	t.Helper()
	if err := a.RegisterDataset(id, leMeta(), elements); err != nil {
		t.Fatalf("RegisterDataset(%s) failed: %v", id, err)
	}
}

func TestRegisterRejectsBlankDatasetID(t *testing.T) {
	a := newDicomAuditor()
	err := a.RegisterDataset("  ", leMeta(), []impl.Element{{Tag: "0008,0020", VR: "DA", Length: 8}})
	if !errors.Is(err, impl.ErrInvalidDataset) {
		t.Fatalf("blank dataset error = %v, want ErrInvalidDataset", err)
	}
	if _, err := a.ParseFileMeta("  "); !errors.Is(err, impl.ErrDatasetNotFound) {
		t.Fatalf("blank ParseFileMeta error = %v, want ErrDatasetNotFound", err)
	}
}

func TestTransferSyntaxValidation(t *testing.T) {
	a := newDicomAuditor()
	elements := []impl.Element{{Tag: "0008,0020", VR: "DA", Length: 8}}
	if err := a.RegisterDataset("ds-1", impl.FileMeta{}, elements); !errors.Is(err, impl.ErrMissingTransferSyntax) {
		t.Fatalf("missing syntax error = %v, want ErrMissingTransferSyntax", err)
	}
	if err := a.RegisterDataset("ds-1", impl.FileMeta{TransferSyntax: "jpeg2000"}, elements); !errors.Is(err, impl.ErrUnsupportedSyntax) {
		t.Fatalf("unsupported syntax error = %v, want ErrUnsupportedSyntax", err)
	}
	if err := a.RegisterDataset("ds-1", impl.FileMeta{TransferSyntax: impl.SyntaxImplicitLE}, elements); err != nil {
		t.Fatalf("implicit LE registration failed: %v", err)
	}
	meta, err := a.ParseFileMeta("ds-1")
	if err != nil {
		t.Fatalf("ParseFileMeta failed: %v", err)
	}
	if meta.TransferSyntax != impl.SyntaxImplicitLE {
		t.Fatalf("stored syntax = %q, want implicit_le", meta.TransferSyntax)
	}
}

func TestRegisterRejectsInvalidTag(t *testing.T) {
	a := newDicomAuditor()
	err := a.RegisterDataset("ds-1", leMeta(), []impl.Element{{Tag: "ZZZZ,0010", VR: "LO", Length: 2}})
	if !errors.Is(err, impl.ErrInvalidTag) {
		t.Fatalf("invalid tag error = %v, want ErrInvalidTag", err)
	}
	if err := a.RegisterDataset("ds-1", leMeta(), []impl.Element{{Tag: "00100010", VR: "PN", Length: 2}}); !errors.Is(err, impl.ErrInvalidTag) {
		t.Fatalf("tag without comma error = %v, want ErrInvalidTag", err)
	}
}

func TestElementLimitEnforced(t *testing.T) {
	a := impl.NewDicomDatasetAuditor(impl.DicomConfig{MaxElements: 2, MaxSequenceDepth: 4, MaxElementLength: 1 << 16, MaxPixelBytes: 1 << 16, MaxSnapshotBytes: 1 << 16})
	elements := []impl.Element{
		{Tag: "0008,0020", VR: "DA", Length: 8},
		{Tag: "0008,0030", VR: "TM", Length: 6},
		{Tag: "0008,0050", VR: "SH", Length: 4},
	}
	if err := a.RegisterDataset("ds-1", leMeta(), elements); !errors.Is(err, impl.ErrElementLimit) {
		t.Fatalf("element limit error = %v, want ErrElementLimit", err)
	}
	if _, err := a.ParseFileMeta("ds-1"); !errors.Is(err, impl.ErrDatasetNotFound) {
		t.Fatalf("rejected dataset visible, error = %v", err)
	}
}

func TestSequenceDepthLimitEnforced(t *testing.T) {
	a := impl.NewDicomDatasetAuditor(impl.DicomConfig{MaxElements: 16, MaxSequenceDepth: 2, MaxElementLength: 1 << 16, MaxPixelBytes: 1 << 16, MaxSnapshotBytes: 1 << 16})
	deep := []impl.Element{
		{Tag: "0008,1111", VR: "SQ", Length: -1, UndefinedLength: true, Delimiter: true, Items: []impl.Element{
			{Tag: "0008,1120", VR: "SQ", Length: -1, UndefinedLength: true, Delimiter: true, Items: []impl.Element{
				{Tag: "0008,0100", VR: "SH", Length: 4},
			}},
		}},
	}
	if err := a.RegisterDataset("ds-1", leMeta(), deep); !errors.Is(err, impl.ErrSequenceDepth) {
		t.Fatalf("depth error = %v, want ErrSequenceDepth", err)
	}
}

func TestUndefinedLengthRequiresDelimiter(t *testing.T) {
	a := newDicomAuditor()
	open := []impl.Element{
		{Tag: "0008,1111", VR: "SQ", Length: -1, UndefinedLength: true, Items: []impl.Element{
			{Tag: "0010,0010", VR: "PN", Length: 4},
		}},
	}
	if err := a.RegisterDataset("ds-1", leMeta(), open); !errors.Is(err, impl.ErrUndefinedLength) {
		t.Fatalf("missing delimiter error = %v, want ErrUndefinedLength", err)
	}
	bad := []impl.Element{{Tag: "0008,0020", VR: "DA", Length: -3}}
	if err := a.RegisterDataset("ds-1", leMeta(), bad); !errors.Is(err, impl.ErrMalformedLength) {
		t.Fatalf("malformed length error = %v, want ErrMalformedLength", err)
	}
	mustRegisterDataset(t, a, "ds-1", []impl.Element{
		{Tag: "0008,1111", VR: "SQ", Length: -1, UndefinedLength: true, Delimiter: true, Items: []impl.Element{
			{Tag: "0010,0010", VR: "PN", Length: 4},
		}},
	})
}

func TestWalkElementsDepthFirst(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", nestedDataset())
	refs, err := a.WalkElements("ds-1")
	if err != nil {
		t.Fatalf("WalkElements failed: %v", err)
	}
	wantTags := []string{"0008,0020", "0008,1111", "0010,0010", "0008,1120", "0008,0100"}
	wantDepths := []int{1, 1, 2, 2, 3}
	if len(refs) != len(wantTags) {
		t.Fatalf("walk count = %d, want %d", len(refs), len(wantTags))
	}
	for i := range wantTags {
		if refs[i].Tag != wantTags[i] || refs[i].Depth != wantDepths[i] {
			t.Fatalf("ref[%d] = %+v, want tag %s depth %d", i, refs[i], wantTags[i], wantDepths[i])
		}
	}
	if refs[2].Path != "0008,1111/0010,0010" {
		t.Fatalf("nested path = %q, want 0008,1111/0010,0010", refs[2].Path)
	}
}

func TestExpandSequenceReturnsChildren(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", nestedDataset())
	children, err := a.ExpandSequence("ds-1", "0008,1111")
	if err != nil {
		t.Fatalf("ExpandSequence failed: %v", err)
	}
	if len(children) != 2 {
		t.Fatalf("children = %d, want 2", len(children))
	}
	if children[0].Tag != "0010,0010" || children[0].Depth != 2 || children[0].Path != "0008,1111/0010,0010" {
		t.Fatalf("first child = %+v", children[0])
	}
	if children[1].Tag != "0008,1120" {
		t.Fatalf("second child = %+v", children[1])
	}
}

func TestExpandSequenceRejectsNonSequence(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", nestedDataset())
	if _, err := a.ExpandSequence("ds-1", "0008,0020"); !errors.Is(err, impl.ErrNotSequence) {
		t.Fatalf("non sequence error = %v, want ErrNotSequence", err)
	}
	if _, err := a.ExpandSequence("ds-1", "0008,1111/9999,9999"); !errors.Is(err, impl.ErrElementNotFound) {
		t.Fatalf("missing path error = %v, want ErrElementNotFound", err)
	}
}

func TestElementAtResolvesNestedPath(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", nestedDataset())
	ref, ok := a.ElementAt("ds-1", "0008,1111/0010,0010")
	if !ok {
		t.Fatal("nested element not found")
	}
	if ref.VR != "PN" || ref.Depth != 2 || ref.Length != 4 {
		t.Fatalf("nested ref = %+v, want PN depth 2 length 4", ref)
	}
	if _, ok := a.ElementAt("ds-1", "0008,1111/0010,0020"); ok {
		t.Fatal("missing nested element resolved")
	}
}

func TestPrivateTagsFlagVerdict(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", []impl.Element{
		{Tag: "0008,0020", VR: "DA", Length: 8, Value: []byte("20260101")},
		{Tag: "0011,0010", VR: "LO", Length: 6, Value: []byte("VENDOR")},
	})
	private := a.PrivateTags("ds-1")
	if len(private) != 1 || private[0].Tag != "0011,0010" || !private[0].Private {
		t.Fatalf("private tags = %+v, want one private 0011,0010", private)
	}
	verdict, err := a.AuditVerdict("ds-1")
	if err != nil {
		t.Fatalf("AuditVerdict failed: %v", err)
	}
	if verdict.Status != impl.StatusFlagged || verdict.PrivateTags != 1 || verdict.Elements != 2 {
		t.Fatalf("verdict = %+v, want flagged with 1 private of 2 elements", verdict)
	}
	if len(verdict.Findings) != 1 || !strings.Contains(verdict.Findings[0], "0011,0010") {
		t.Fatalf("findings = %v, want one finding naming 0011,0010", verdict.Findings)
	}
}

func TestVerdictCleanWithoutPrivateTags(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", []impl.Element{
		{Tag: "0008,0020", VR: "DA", Length: 8},
		{Tag: "0010,0010", VR: "PN", Length: 4},
	})
	verdict, err := a.AuditVerdict("ds-1")
	if err != nil {
		t.Fatalf("AuditVerdict failed: %v", err)
	}
	if verdict.Status != impl.StatusClean || verdict.PrivateTags != 0 || len(verdict.Findings) != 0 {
		t.Fatalf("verdict = %+v, want clean without findings", verdict)
	}
	if verdict.Elements != 2 {
		t.Fatalf("element count = %d, want 2", verdict.Elements)
	}
}

func TestPixelBudgetEnforced(t *testing.T) {
	a := impl.NewDicomDatasetAuditor(impl.DicomConfig{MaxElements: 8, MaxSequenceDepth: 4, MaxElementLength: 1 << 16, MaxPixelBytes: 512, MaxSnapshotBytes: 1 << 16})
	mustRegisterDataset(t, a, "ds-1", []impl.Element{
		{Tag: impl.PixelTag, VR: "OW", Length: 1024},
	})
	if _, err := a.LocatePixelData("ds-1"); !errors.Is(err, impl.ErrPixelBudget) {
		t.Fatalf("pixel budget error = %v, want ErrPixelBudget", err)
	}
}

func TestLocatePixelDataReportsLength(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", []impl.Element{
		{Tag: "0008,0020", VR: "DA", Length: 8},
		{Tag: impl.PixelTag, VR: "OW", Length: 4096},
	})
	info, err := a.LocatePixelData("ds-1")
	if err != nil {
		t.Fatalf("LocatePixelData failed: %v", err)
	}
	if info.Tag != impl.PixelTag || info.Length != 4096 || info.Encapsulated {
		t.Fatalf("pixel info = %+v, want raw 4096 bytes", info)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	a := newDicomAuditor()
	mustRegisterDataset(t, a, "ds-1", []impl.Element{
		{Tag: "0008,0020", VR: "DA", Length: 8, Value: []byte("20260101")},
		{Tag: "0011,0010", VR: "LO", Length: 6, Value: []byte("VENDOR")},
		{Tag: impl.PixelTag, VR: "OW", Length: 2048},
	})
	data, err := a.ExportSnapshot()
	if err != nil {
		t.Fatalf("ExportSnapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("empty snapshot payload")
	}
	restored := newDicomAuditor()
	if err := restored.RestoreSnapshot(data); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	meta, err := restored.ParseFileMeta("ds-1")
	if err != nil || meta.TransferSyntax != impl.SyntaxExplicitLE {
		t.Fatalf("restored meta = %+v err=%v", meta, err)
	}
	refs, err := restored.WalkElements("ds-1")
	if err != nil || len(refs) != 3 {
		t.Fatalf("restored walk = %d err=%v, want 3", len(refs), err)
	}
	verdict, err := restored.AuditVerdict("ds-1")
	if err != nil || verdict.Status != impl.StatusFlagged {
		t.Fatalf("restored verdict = %+v err=%v", verdict, err)
	}
	info, err := restored.LocatePixelData("ds-1")
	if err != nil || info.Length != 2048 {
		t.Fatalf("restored pixel = %+v err=%v", info, err)
	}
}
