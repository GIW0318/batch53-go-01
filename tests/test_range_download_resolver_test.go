package task

import (
	"bytes"
	"errors"
	"testing"

	impl "gsb/batch53-go-app-server2-03"
)

func bodyOf(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + i%26)
	}
	return b
}

func newResolver() *impl.RangeDownloadResolver {
	return impl.NewRangeDownloadResolver(impl.ResolverConfig{
		MaxRangesPerRequest: 8,
		MaxTotalBytes:       1000,
		MaxDownloads:        2,
	})
}

func publish(t *testing.T, r *impl.RangeDownloadResolver, id string, version uint64, length int64, checksum string) []byte {
	t.Helper()
	body := bodyOf(int(length))
	rep := impl.Representation{ID: id, Version: version, Length: length, Checksum: checksum}
	if err := r.Publish(rep, body); err != nil {
		t.Fatalf("Publish(%q, v%d): %v", id, version, err)
	}
	return body
}

func rangesEqual(got []impl.ByteRange, want []impl.ByteRange) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestPublishRegistersRepresentation(t *testing.T) {
	r := newResolver()
	publish(t, r, "rep-1", 1, 100, "etag-1")

	rep, ok := r.Representation("rep-1")
	if !ok {
		t.Fatalf("representation must exist")
	}
	if rep.Version != 1 || rep.Length != 100 || rep.Checksum != "etag-1" {
		t.Fatalf("representation = %+v, want version 1, length 100, etag-1", rep)
	}
	if got := r.Stats().Published; got != 1 {
		t.Fatalf("published = %d, want 1", got)
	}
}

func TestPublishValidatesInput(t *testing.T) {
	r := newResolver()

	if err := r.Publish(impl.Representation{ID: "", Version: 1, Length: 5, Checksum: "e"}, bodyOf(5)); !errors.Is(err, impl.ErrInvalidRepresentation) {
		t.Fatalf("empty id err = %v, want ErrInvalidRepresentation", err)
	}
	if err := r.Publish(impl.Representation{ID: "rep-1", Version: 1, Length: 5, Checksum: ""}, bodyOf(5)); !errors.Is(err, impl.ErrInvalidRepresentation) {
		t.Fatalf("empty checksum err = %v, want ErrInvalidRepresentation", err)
	}
	if err := r.Publish(impl.Representation{ID: "rep-1", Version: 1, Length: -1, Checksum: "e"}, nil); !errors.Is(err, impl.ErrInvalidLength) {
		t.Fatalf("negative length err = %v, want ErrInvalidLength", err)
	}
	if err := r.Publish(impl.Representation{ID: "rep-1", Version: 1, Length: 10, Checksum: "e"}, bodyOf(5)); !errors.Is(err, impl.ErrLengthMismatch) {
		t.Fatalf("body mismatch err = %v, want ErrLengthMismatch", err)
	}
	publish(t, r, "rep-1", 2, 5, "etag-2")
	if err := r.Publish(impl.Representation{ID: "rep-1", Version: 2, Length: 5, Checksum: "etag-2b"}, bodyOf(5)); !errors.Is(err, impl.ErrStaleVersion) {
		t.Fatalf("stale version err = %v, want ErrStaleVersion", err)
	}
	publish(t, r, "rep-1", 3, 6, "etag-3")
}

func TestParseSingleAndOpenEndedRanges(t *testing.T) {
	r := newResolver()

	got, err := r.ParseRanges("bytes=0-9", 100)
	if err != nil {
		t.Fatalf("ParseRanges 0-9: %v", err)
	}
	if !rangesEqual(got, []impl.ByteRange{{Start: 0, End: 9}}) {
		t.Fatalf("ranges = %v, want [{0 9}]", got)
	}

	got, err = r.ParseRanges("bytes=90-", 100)
	if err != nil {
		t.Fatalf("ParseRanges 90-: %v", err)
	}
	if !rangesEqual(got, []impl.ByteRange{{Start: 90, End: 99}}) {
		t.Fatalf("ranges = %v, want [{90 99}]", got)
	}
}

func TestParseSuffixRange(t *testing.T) {
	r := newResolver()

	got, err := r.ParseRanges("bytes=-10", 100)
	if err != nil {
		t.Fatalf("ParseRanges -10: %v", err)
	}
	if !rangesEqual(got, []impl.ByteRange{{Start: 90, End: 99}}) {
		t.Fatalf("ranges = %v, want [{90 99}]", got)
	}

	got, err = r.ParseRanges("bytes=-200", 100)
	if err != nil {
		t.Fatalf("ParseRanges -200: %v", err)
	}
	if !rangesEqual(got, []impl.ByteRange{{Start: 0, End: 99}}) {
		t.Fatalf("ranges = %v, want [{0 99}]", got)
	}
}

func TestParseMergesOverlapAndAdjacent(t *testing.T) {
	r := newResolver()

	got, err := r.ParseRanges("bytes=0-4,3-9,20-24", 100)
	if err != nil {
		t.Fatalf("ParseRanges overlapping: %v", err)
	}
	if !rangesEqual(got, []impl.ByteRange{{Start: 0, End: 9}, {Start: 20, End: 24}}) {
		t.Fatalf("ranges = %v, want [{0 9} {20 24}]", got)
	}

	got, err = r.ParseRanges("bytes=0-4,5-9", 100)
	if err != nil {
		t.Fatalf("ParseRanges adjacent: %v", err)
	}
	if !rangesEqual(got, []impl.ByteRange{{Start: 0, End: 9}}) {
		t.Fatalf("ranges = %v, want [{0 9}]", got)
	}
}

func TestParseRejectsOutOfBounds(t *testing.T) {
	r := newResolver()

	if _, err := r.ParseRanges("bytes=0-100", 100); !errors.Is(err, impl.ErrUnsatisfiable) {
		t.Fatalf("end beyond length err = %v, want ErrUnsatisfiable", err)
	}
	if _, err := r.ParseRanges("bytes=100-", 100); !errors.Is(err, impl.ErrUnsatisfiable) {
		t.Fatalf("start at length err = %v, want ErrUnsatisfiable", err)
	}
}

func TestParseRejectsBadSpec(t *testing.T) {
	r := newResolver()

	cases := []struct {
		spec string
		want error
	}{
		{"0-9", impl.ErrBadUnit},
		{"bytes=", impl.ErrBadSpec},
		{"bytes=abc", impl.ErrBadRange},
		{"bytes=9-3", impl.ErrBadRange},
		{"bytes=0-4,,5-6", impl.ErrBadSpec},
	}
	for _, tc := range cases {
		if _, err := r.ParseRanges(tc.spec, 100); !errors.Is(err, tc.want) {
			t.Fatalf("ParseRanges(%q) err = %v, want %v", tc.spec, err, tc.want)
		}
	}
}

func TestParseRangeCountLimit(t *testing.T) {
	r := impl.NewRangeDownloadResolver(impl.ResolverConfig{
		MaxRangesPerRequest: 2,
		MaxTotalBytes:       1000,
		MaxDownloads:        2,
	})
	if _, err := r.ParseRanges("bytes=0-1,2-3,4-5", 100); !errors.Is(err, impl.ErrTooManyRanges) {
		t.Fatalf("err = %v, want ErrTooManyRanges", err)
	}
}

func TestOpenLimitsAndUnknownRepresentation(t *testing.T) {
	r := newResolver()
	if _, err := r.Open("missing", impl.OpenOptions{}); !errors.Is(err, impl.ErrUnknownRepresentation) {
		t.Fatalf("unknown rep err = %v, want ErrUnknownRepresentation", err)
	}
	publish(t, r, "rep-1", 1, 100, "etag-1")

	first, err := r.Open("rep-1", impl.OpenOptions{})
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if first.ID != "dl-1" || first.Version != 1 || first.Length != 100 {
		t.Fatalf("download = %+v, want dl-1 at version 1 length 100", first)
	}
	if _, err := r.Open("rep-1", impl.OpenOptions{}); err != nil {
		t.Fatalf("second Open: %v", err)
	}
	if _, err := r.Open("rep-1", impl.OpenOptions{}); !errors.Is(err, impl.ErrDownloadLimit) {
		t.Fatalf("third Open err = %v, want ErrDownloadLimit", err)
	}
	if err := r.Close(first.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := r.Open("rep-1", impl.OpenOptions{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.ID != "dl-3" {
		t.Fatalf("id = %q, want dl-3", reopened.ID)
	}
}

func TestResolveAndReadExactBytes(t *testing.T) {
	r := newResolver()
	body := publish(t, r, "rep-1", 1, 100, "etag-1")
	dl, err := r.Open("rep-1", impl.OpenOptions{Checksum: "etag-1", Resume: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	plan, err := r.Resolve(dl.ID, "bytes=10-19")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Version != 1 || plan.Total != 10 || plan.Full {
		t.Fatalf("plan = %+v, want version 1, total 10, not full", plan)
	}
	if !rangesEqual(plan.Ranges, []impl.ByteRange{{Start: 10, End: 19}}) {
		t.Fatalf("plan ranges = %v, want [{10 19}]", plan.Ranges)
	}
	got, err := r.Read(dl.ID, impl.ByteRange{Start: 10, End: 19})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(got, body[10:20]) {
		t.Fatalf("bytes = %q, want %q", got, body[10:20])
	}
	stats := r.Stats()
	if stats.Resolved != 1 || stats.BytesServed != 10 {
		t.Fatalf("stats = %+v, want 1 resolve and 10 bytes", stats)
	}
}

func TestResolveBindsOpenedVersion(t *testing.T) {
	r := newResolver()
	firstBody := publish(t, r, "rep-1", 1, 20, "etag-1")
	dl, err := r.Open("rep-1", impl.OpenOptions{Checksum: "etag-1", Resume: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	publish(t, r, "rep-1", 2, 30, "etag-2")

	plan, err := r.Resolve(dl.ID, "bytes=-5")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Version != 1 {
		t.Fatalf("plan version = %d, want 1", plan.Version)
	}
	if !rangesEqual(plan.Ranges, []impl.ByteRange{{Start: 15, End: 19}}) {
		t.Fatalf("plan ranges = %v, want [{15 19}]", plan.Ranges)
	}
	got, err := r.Read(dl.ID, impl.ByteRange{Start: 15, End: 19})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(got, firstBody[15:20]) {
		t.Fatalf("bytes = %q, want bytes of version 1", got)
	}
	rep, _ := r.Representation("rep-1")
	if rep.Version != 2 || rep.Length != 30 {
		t.Fatalf("representation = %+v, want version 2 length 30", rep)
	}
}

func TestReadRequiresResolvedPlan(t *testing.T) {
	r := newResolver()
	publish(t, r, "rep-1", 1, 100, "etag-1")
	dl, err := r.Open("rep-1", impl.OpenOptions{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := r.Read(dl.ID, impl.ByteRange{Start: 0, End: 4}); !errors.Is(err, impl.ErrNotResolved) {
		t.Fatalf("read before resolve err = %v, want ErrNotResolved", err)
	}
	if _, err := r.Resolve(dl.ID, "bytes=10-19"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, err := r.Read(dl.ID, impl.ByteRange{Start: 0, End: 4}); !errors.Is(err, impl.ErrRangeNotPlanned) {
		t.Fatalf("unplanned range err = %v, want ErrRangeNotPlanned", err)
	}
	if _, err := r.Read(dl.ID, impl.ByteRange{Start: 5, End: 14}); !errors.Is(err, impl.ErrRangeNotPlanned) {
		t.Fatalf("partial overlap err = %v, want ErrRangeNotPlanned", err)
	}
}

func TestCloseRejectsSecondClose(t *testing.T) {
	r := newResolver()
	publish(t, r, "rep-1", 1, 50, "etag-1")
	dl, err := r.Open("rep-1", impl.OpenOptions{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := r.Resolve(dl.ID, "bytes=0-9"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if err := r.Close(dl.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := r.Close(dl.ID); !errors.Is(err, impl.ErrDownloadClosed) {
		t.Fatalf("second Close err = %v, want ErrDownloadClosed", err)
	}
	if _, err := r.Read(dl.ID, impl.ByteRange{Start: 0, End: 9}); !errors.Is(err, impl.ErrDownloadClosed) {
		t.Fatalf("read closed err = %v, want ErrDownloadClosed", err)
	}
	if err := r.Close("dl-404"); !errors.Is(err, impl.ErrUnknownDownload) {
		t.Fatalf("unknown close err = %v, want ErrUnknownDownload", err)
	}
	if got := r.Stats().Closed; got != 1 {
		t.Fatalf("closed = %d, want 1", got)
	}
}

func TestSnapshotRestoreKeepsOpenDownload(t *testing.T) {
	r := newResolver()
	body := publish(t, r, "rep-1", 1, 100, "etag-1")
	dl, err := r.Open("rep-1", impl.OpenOptions{Checksum: "etag-1", Resume: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := r.Resolve(dl.ID, "bytes=5-9"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	snapshot, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newResolver()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	got, err := restored.Read(dl.ID, impl.ByteRange{Start: 5, End: 9})
	if err != nil {
		t.Fatalf("Read after restore: %v", err)
	}
	if !bytes.Equal(got, body[5:10]) {
		t.Fatalf("bytes = %q, want %q", got, body[5:10])
	}
	rep, ok := restored.Representation("rep-1")
	if !ok || rep.Version != 1 || rep.Length != 100 {
		t.Fatalf("restored representation = %+v, want version 1 length 100", rep)
	}
	if err := restored.Close(dl.ID); err != nil {
		t.Fatalf("Close after restore: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newResolver()
	body := publish(t, r, "rep-1", 1, 40, "etag-1")
	dl, err := r.Open("rep-1", impl.OpenOptions{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := r.Resolve(dl.ID, "bytes=0-9"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	if err := r.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("err = %v, want ErrBadSnapshot", err)
	}
	got, err := r.Read(dl.ID, impl.ByteRange{Start: 0, End: 9})
	if err != nil {
		t.Fatalf("state must survive a bad restore: %v", err)
	}
	if !bytes.Equal(got, body[0:10]) {
		t.Fatalf("bytes = %q, want %q", got, body[0:10])
	}
}
