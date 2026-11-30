package task

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	impl "gsb/batch53-go-data-crawl2-05"
)

func newResolver(t *testing.T) *impl.EncodingResolver {
	t.Helper()
	return impl.NewEncodingResolver(impl.ResolverConfig{
		MaxProfiles:    3,
		MaxSampleBytes: 64,
		MinConfidence:  0.5,
	})
}

func mustProfile(t *testing.T, r *impl.EncodingResolver, site string, encoding impl.Encoding) {
	t.Helper()
	if err := r.SetProfile(site, impl.EncodingProfile{Site: site, Encoding: encoding}); err != nil {
		t.Fatalf("SetProfile(%s, %s) failed: %v", site, encoding, err)
	}
}

func TestSetProfileValidatesSite(t *testing.T) {
	r := newResolver(t)

	if err := r.SetProfile("   ", impl.EncodingProfile{Encoding: impl.EncodingUTF8}); !errors.Is(err, impl.ErrInvalidSite) {
		t.Fatalf("blank site error = %v, want ErrInvalidSite", err)
	}
	if err := r.SetProfile("shop", impl.EncodingProfile{Encoding: impl.Encoding("koi8-r")}); !errors.Is(err, impl.ErrInvalidEncoding) {
		t.Fatalf("unsupported encoding error = %v, want ErrInvalidEncoding", err)
	}
	if err := r.SetProfile("shop", impl.EncodingProfile{Encoding: impl.EncodingUnknown}); !errors.Is(err, impl.ErrInvalidEncoding) {
		t.Fatalf("empty encoding error = %v, want ErrInvalidEncoding", err)
	}
}

func TestSetProfileLimits(t *testing.T) {
	r := newResolver(t)
	oversized := bytes.Repeat([]byte{'a'}, 65)
	if err := r.SetProfile("shop", impl.EncodingProfile{Encoding: impl.EncodingUTF8, Sample: oversized}); !errors.Is(err, impl.ErrSampleTooLarge) {
		t.Fatalf("oversized sample error = %v, want ErrSampleTooLarge", err)
	}

	capped := impl.NewEncodingResolver(impl.ResolverConfig{MaxProfiles: 2, MaxSampleBytes: 64, MinConfidence: 0.5})
	mustProfile(t, capped, "s1", impl.EncodingUTF8)
	mustProfile(t, capped, "s2", impl.EncodingGB18030)
	if err := capped.SetProfile("s3", impl.EncodingProfile{Encoding: impl.EncodingUTF8}); !errors.Is(err, impl.ErrProfileLimit) {
		t.Fatalf("profile overflow error = %v, want ErrProfileLimit", err)
	}
}

func TestDetectByteOrderMark(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingLatin1)

	encoding, confidence, err := r.Detect("shop", "", []byte{0xEF, 0xBB, 0xBF, 'h', 'i'})
	if err != nil {
		t.Fatalf("Detect(utf-8 bom) failed: %v", err)
	}
	if encoding != impl.EncodingUTF8 {
		t.Fatalf("encoding = %q, want utf-8", encoding)
	}
	if float64(confidence) < 0.9 {
		t.Fatalf("confidence = %f, want at least 0.9 for a byte order mark", float64(confidence))
	}

	wide, _, err := r.Detect("shop", "", []byte{0xFF, 0xFE, 'a', 0x00})
	if err != nil {
		t.Fatalf("Detect(utf-16le bom) failed: %v", err)
	}
	if wide != impl.EncodingUTF16LE {
		t.Fatalf("encoding = %q, want utf-16le", wide)
	}
}

func TestDetectHeaderCharset(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingLatin1)

	encoding, confidence, err := r.Detect("shop", "text/html; charset=GBK", []byte("hello"))
	if err != nil {
		t.Fatalf("Detect(header) failed: %v", err)
	}
	if encoding != impl.EncodingGB18030 {
		t.Fatalf("encoding = %q, want gb18030 for a GBK declaration", encoding)
	}
	if float64(confidence) <= 0 {
		t.Fatalf("confidence = %f, want a positive value", float64(confidence))
	}
}

func TestDetectMetaCharset(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)
	body := []byte(`<html><head><meta charset="shift_jis"></head><body>x</body></html>`)

	encoding, _, err := r.Detect("shop", "", body)
	if err != nil {
		t.Fatalf("Detect(meta) failed: %v", err)
	}
	if encoding != impl.EncodingShiftJIS {
		t.Fatalf("encoding = %q, want shift_jis", encoding)
	}
}

func TestDetectVotesUTF8(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingLatin1)

	encoding, confidence, err := r.Detect("shop", "", []byte("你好，世界"))
	if err != nil {
		t.Fatalf("Detect(vote) failed: %v", err)
	}
	if encoding != impl.EncodingUTF8 {
		t.Fatalf("encoding = %q, want utf-8 from the byte pattern", encoding)
	}
	if float64(confidence) <= 0 {
		t.Fatalf("confidence = %f, want a positive value", float64(confidence))
	}
}

func TestDetectEmptyBodyAndUnknownLabel(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)

	if _, _, err := r.Detect("shop", "", nil); !errors.Is(err, impl.ErrEmptyBody) {
		t.Fatalf("empty body error = %v, want ErrEmptyBody", err)
	}
	encoding, _, err := r.Detect("shop", "text/html; charset=x-unknown", []byte("你好世界"))
	if err != nil {
		t.Fatalf("Detect(unknown label) failed: %v", err)
	}
	if encoding != impl.EncodingUTF8 {
		t.Fatalf("encoding = %q, want utf-8 from the byte pattern", encoding)
	}
	stats, err := r.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Conflicts != 1 {
		t.Fatalf("conflict count = %d, want 1 for the unsupported label", stats.Conflicts)
	}
}

func TestVerifyValidSample(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)

	report, err := r.Verify("shop", []byte("你好，世界"))
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !report.Valid || report.InvalidBytes != 0 {
		t.Fatalf("report = %+v, want a valid sample", report)
	}
	if report.Site != "shop" || report.Encoding != impl.EncodingUTF8 {
		t.Fatalf("report identity = %+v, want shop decoded as utf-8", report)
	}
}

func TestVerifyCountsInvalidSequences(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)

	report, err := r.Verify("shop", []byte{0x80, 0x81, 0xFF})
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if report.Valid {
		t.Fatalf("report = %+v, want an invalid sample", report)
	}
	if report.InvalidBytes <= 0 {
		t.Fatalf("invalid bytes = %d, want a positive count", report.InvalidBytes)
	}
	if report.Encoding != impl.EncodingUTF8 {
		t.Fatalf("report encoding = %q, want the site profile encoding", report.Encoding)
	}
}

func TestSetMinConfidenceValidates(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)

	if err := r.SetMinConfidence(0); !errors.Is(err, impl.ErrInvalidConfidence) {
		t.Fatalf("zero threshold error = %v, want ErrInvalidConfidence", err)
	}
	if err := r.SetMinConfidence(1.5); !errors.Is(err, impl.ErrInvalidConfidence) {
		t.Fatalf("above one threshold error = %v, want ErrInvalidConfidence", err)
	}
	if err := r.SetMinConfidence(0.9); err != nil {
		t.Fatalf("SetMinConfidence(0.9) failed: %v", err)
	}
	encoding, confidence, err := r.Detect("shop", "", []byte{0xEF, 0xBB, 0xBF, 'x'})
	if err != nil {
		t.Fatalf("Detect failed: %v", err)
	}
	if encoding != impl.EncodingUTF8 || float64(confidence) < 0.9 {
		t.Fatalf("detection = %q, %f; want utf-8 above the threshold", encoding, float64(confidence))
	}
}

func TestOverrideValidates(t *testing.T) {
	r := newResolver(t)

	if err := r.Override("missing", impl.EncodingUTF8, "manual"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site override error = %v, want ErrSiteNotFound", err)
	}
	mustProfile(t, r, "shop", impl.EncodingUTF8)
	if err := r.Override("shop", impl.Encoding("koi8-r"), "manual"); !errors.Is(err, impl.ErrInvalidEncoding) {
		t.Fatalf("unsupported override error = %v, want ErrInvalidEncoding", err)
	}
	if err := r.Override("shop", impl.EncodingLatin1, "   "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if err := r.Override("shop", impl.EncodingLatin1, "vendor header lie"); err != nil {
		t.Fatalf("Override failed: %v", err)
	}
	if stats := r.CacheStats(); stats.Overrides != 1 {
		t.Fatalf("override count = %d, want 1", stats.Overrides)
	}
}

func TestDecoderCarriesPartialUTF8(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)

	decoder, err := r.NewDecoder("shop")
	if err != nil {
		t.Fatalf("NewDecoder failed: %v", err)
	}
	if decoder == nil {
		t.Fatalf("NewDecoder returned a nil decoder")
	}
	head, err := decoder.Write([]byte{0xE4, 0xB8})
	if err != nil {
		t.Fatalf("Write(head) failed: %v", err)
	}
	if head != "" {
		t.Fatalf("head chunk = %q, want the incomplete character to be carried", head)
	}
	tail, err := decoder.Write([]byte{0xAD})
	if err != nil {
		t.Fatalf("Write(tail) failed: %v", err)
	}
	if tail != "中" {
		t.Fatalf("tail chunk = %q, want the completed character", tail)
	}
	rest, err := decoder.Write([]byte("文"))
	if err != nil {
		t.Fatalf("Write(rest) failed: %v", err)
	}
	total := head + tail + rest
	if total != "中文" {
		t.Fatalf("decoded text = %q, want 中文", total)
	}
	if strings.ContainsRune(total, '\uFFFD') {
		t.Fatalf("decoded text contains a replacement character: %q", total)
	}
	if _, err := r.NewDecoder("missing"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site decoder error = %v, want ErrSiteNotFound", err)
	}
}

func TestDecoderFlushEmitsReplacement(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)

	decoder, err := r.NewDecoder("shop")
	if err != nil {
		t.Fatalf("NewDecoder failed: %v", err)
	}
	if _, err := decoder.Write([]byte{0xE4, 0xB8}); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	flushed, err := decoder.Flush()
	if err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if flushed != "\uFFFD" {
		t.Fatalf("flushed text = %q, want one replacement character", flushed)
	}
	stats, err := r.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.InvalidBytes != 1 {
		t.Fatalf("invalid byte count = %d, want 1 for the dangling character", stats.InvalidBytes)
	}
}

func TestInvalidateRemovesSite(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "s1", impl.EncodingUTF8)
	mustProfile(t, r, "s2", impl.EncodingGB18030)
	if stats := r.CacheStats(); stats.Profiles != 2 {
		t.Fatalf("profile count = %d, want 2", stats.Profiles)
	}

	if err := r.Invalidate("s1"); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if stats := r.CacheStats(); stats.Profiles != 1 {
		t.Fatalf("profile count after invalidation = %d, want 1", stats.Profiles)
	}
	if _, err := r.Stats("s1"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("stats of invalidated site error = %v, want ErrSiteNotFound", err)
	}
	if _, err := r.Stats("s2"); err != nil {
		t.Fatalf("neighbour site was dropped: %v", err)
	}
	if err := r.Invalidate("missing"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site invalidation error = %v, want ErrSiteNotFound", err)
	}
}

func TestSnapshotRestoreKeepsDetection(t *testing.T) {
	r := newResolver(t)
	mustProfile(t, r, "shop", impl.EncodingUTF8)

	decoded, err := r.Decode("shop", []byte("你好"))
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	if decoded != "你好" {
		t.Fatalf("decoded text = %q, want 你好", decoded)
	}
	report, err := r.Verify("shop", []byte("你好"))
	if err != nil || !report.Valid {
		t.Fatalf("Verify failed: %+v, %v", report, err)
	}
	before, err := r.Stats("shop")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if before.Decoded != 1 {
		t.Fatalf("decoded count = %d, want 1", before.Decoded)
	}
	payload, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := newResolver(t)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Stats("shop")
	if err != nil {
		t.Fatalf("Stats after restore failed: %v", err)
	}
	if after != before {
		t.Fatalf("stats after restore = %+v, want %+v", after, before)
	}
	encoding, _, err := restored.Detect("shop", "", []byte("你好"))
	if err != nil {
		t.Fatalf("Detect after restore failed: %v", err)
	}
	if encoding != impl.EncodingUTF8 {
		t.Fatalf("encoding after restore = %q, want utf-8", encoding)
	}
	again, err := restored.Decode("shop", []byte("你好"))
	if err != nil || again != "你好" {
		t.Fatalf("decode after restore = %q, %v; want 你好", again, err)
	}

	other := newResolver(t)
	mustProfile(t, other, "keep", impl.EncodingUTF8)
	if err := other.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
	if _, err := other.Stats("keep"); err != nil {
		t.Fatalf("state was damaged by failed restore: %v", err)
	}
}
