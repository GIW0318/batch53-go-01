package task

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-net2-04"
)

func newDeflateGuard(limits impl.Limits) *impl.WebsocketDeflateGuard {
	return impl.NewWebsocketDeflateGuard(limits)
}

func negotiatedDeflate(t *testing.T, limits impl.Limits) *impl.WebsocketDeflateGuard {
	t.Helper()
	g := newDeflateGuard(limits)
	if _, err := g.Negotiate("permessage-deflate"); err != nil {
		t.Fatalf("Negotiate failed: %v", err)
	}
	return g
}

func incompressible(n int) []byte {
	out := make([]byte, n)
	x := uint32(2463534242)
	for i := range out {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		out[i] = byte(x)
	}
	return out
}

func TestNegotiateRejectsBlankOffer(t *testing.T) {
	g := newDeflateGuard(impl.Limits{})

	if _, err := g.Negotiate(""); !errors.Is(err, impl.ErrInvalidOffer) {
		t.Fatalf("empty offer error = %v, want ErrInvalidOffer", err)
	}
	if _, err := g.Negotiate("   "); !errors.Is(err, impl.ErrInvalidOffer) {
		t.Fatalf("blank offer error = %v, want ErrInvalidOffer", err)
	}
}

func TestNegotiateRejectsUnknownExtension(t *testing.T) {
	g := newDeflateGuard(impl.Limits{})

	if _, err := g.Negotiate("x-webkit-deflate-frame; max_window_bits=15"); !errors.Is(err, impl.ErrUnsupportedExtension) {
		t.Fatalf("unknown extension error = %v, want ErrUnsupportedExtension", err)
	}
}

func TestNegotiateRejectsWindowBitsOutOfRange(t *testing.T) {
	g := newDeflateGuard(impl.Limits{})

	if _, err := g.Negotiate("permessage-deflate; server_max_window_bits=7"); !errors.Is(err, impl.ErrWindowBitsRange) {
		t.Fatalf("low window bits error = %v, want ErrWindowBitsRange", err)
	}
	if _, err := g.Negotiate("permessage-deflate; server_max_window_bits=16"); !errors.Is(err, impl.ErrWindowBitsRange) {
		t.Fatalf("high window bits error = %v, want ErrWindowBitsRange", err)
	}
	if _, ok := g.Params(); ok {
		t.Fatal("parameters fixed after rejected offers")
	}
}

func TestNegotiateRejectsDuplicateParameter(t *testing.T) {
	g := newDeflateGuard(impl.Limits{})

	offer := "permessage-deflate; server_no_context_takeover; server_no_context_takeover"
	if _, err := g.Negotiate(offer); !errors.Is(err, impl.ErrDuplicateParameter) {
		t.Fatalf("duplicate parameter error = %v, want ErrDuplicateParameter", err)
	}
}

func TestNegotiateAcceptsDeflateExtension(t *testing.T) {
	g := newDeflateGuard(impl.Limits{})

	resp, err := g.Negotiate("permessage-deflate; client_max_window_bits=12")
	if err != nil {
		t.Fatalf("Negotiate failed: %v", err)
	}
	if !strings.Contains(resp.Header, "permessage-deflate") {
		t.Fatalf("response header = %q, want permessage-deflate", resp.Header)
	}
	params, ok := g.Params()
	if !ok {
		t.Fatal("Params not reported after negotiation")
	}
	if params.ServerMaxWindowBits == 0 || params.ClientMaxWindowBits == 0 {
		t.Fatalf("negotiated params = %+v, want window bits set", params)
	}
	if stats := g.Stats(); !stats.Negotiated {
		t.Fatalf("stats negotiated = %v, want true", stats.Negotiated)
	}
}

func TestCompressBeforeNegotiateRejected(t *testing.T) {
	g := newDeflateGuard(impl.Limits{})

	if _, err := g.Compress([]byte("hello")); !errors.Is(err, impl.ErrNotNegotiated) {
		t.Fatalf("compress before negotiation error = %v, want ErrNotNegotiated", err)
	}
	if _, err := g.Decompress([]byte{0x00, 0x01}); !errors.Is(err, impl.ErrNotNegotiated) {
		t.Fatalf("decompress before negotiation error = %v, want ErrNotNegotiated", err)
	}
}

func TestCompressRoundTripSmallMessage(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})
	message := bytes.Repeat([]byte("hello"), 16)

	compressed, err := g.Compress(message)
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}
	if len(compressed) == 0 || len(compressed) >= len(message) {
		t.Fatalf("compressed length = %d, want between 1 and %d", len(compressed), len(message))
	}
	restored, err := g.Decompress(compressed)
	if err != nil {
		t.Fatalf("Decompress failed: %v", err)
	}
	if !bytes.Equal(restored, message) {
		t.Fatalf("round trip = %q, want %q", restored, message)
	}
}

func TestCompressEmptyMessageRejected(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})

	if _, err := g.Compress(nil); !errors.Is(err, impl.ErrEmptyMessage) {
		t.Fatalf("nil message error = %v, want ErrEmptyMessage", err)
	}
	if _, err := g.Compress([]byte{}); !errors.Is(err, impl.ErrEmptyMessage) {
		t.Fatalf("empty message error = %v, want ErrEmptyMessage", err)
	}
}

func TestSetLimitsValidatesAndCompressedCap(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})

	if err := g.SetLimits(impl.Limits{MaxCompressedBytes: -1}); !errors.Is(err, impl.ErrInvalidLimits) {
		t.Fatalf("negative limit error = %v, want ErrInvalidLimits", err)
	}
	if err := g.SetLimits(impl.Limits{MaxCompressedBytes: 32, MaxDecompressedBytes: 4096, MaxRatio: 100}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := g.Compress(incompressible(4096)); !errors.Is(err, impl.ErrCompressedTooLarge) {
		t.Fatalf("compressed cap error = %v, want ErrCompressedTooLarge", err)
	}
}

func TestDecompressedSizeLimitRejectsBomb(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})
	big := make([]byte, 64*1024)
	compressed, err := g.Compress(big)
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}
	if err := g.SetLimits(impl.Limits{MaxCompressedBytes: 1 << 20, MaxDecompressedBytes: 256, MaxRatio: 10000}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := g.Decompress(compressed); !errors.Is(err, impl.ErrCompressionBomb) {
		t.Fatalf("bomb error = %v, want ErrCompressionBomb", err)
	}
}

func TestRatioLimitRejectsAmplification(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})
	compressed, err := g.Compress(bytes.Repeat([]byte("a"), 2048))
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}
	if err := g.SetLimits(impl.Limits{MaxCompressedBytes: 1 << 20, MaxDecompressedBytes: 1 << 20, MaxRatio: 2}); err != nil {
		t.Fatalf("SetLimits failed: %v", err)
	}
	if _, err := g.Decompress(compressed); !errors.Is(err, impl.ErrCompressionBomb) {
		t.Fatalf("ratio error = %v, want ErrCompressionBomb", err)
	}
}

func TestDecompressRejectsGarbagePayload(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})

	if _, err := g.Decompress([]byte("not-a-deflate-stream")); !errors.Is(err, impl.ErrInvalidPayload) {
		t.Fatalf("garbage payload error = %v, want ErrInvalidPayload", err)
	}
	if _, err := g.Decompress(nil); !errors.Is(err, impl.ErrInvalidPayload) {
		t.Fatalf("nil payload error = %v, want ErrInvalidPayload", err)
	}
}

func TestStatsCountsBytesAndOperations(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})
	first := []byte("alpha")
	second := []byte("beta")
	c1, err := g.Compress(first)
	if err != nil {
		t.Fatalf("first Compress failed: %v", err)
	}
	c2, err := g.Compress(second)
	if err != nil {
		t.Fatalf("second Compress failed: %v", err)
	}
	if _, err := g.Decompress(c1); err != nil {
		t.Fatalf("Decompress failed: %v", err)
	}

	stats := g.Stats()
	if stats.Compressions != 2 || stats.Decompressions != 1 {
		t.Fatalf("operation counts = %+v, want 2 compressions and 1 decompression", stats)
	}
	if stats.CompressedBytes != len(c1)+len(c2) {
		t.Fatalf("compressed bytes = %d, want %d", stats.CompressedBytes, len(c1)+len(c2))
	}
	if stats.DecompressedBytes != len(first) {
		t.Fatalf("decompressed bytes = %d, want %d", stats.DecompressedBytes, len(first))
	}
}

func TestSnapshotRestoreKeepsNegotiationAndStats(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})
	message := bytes.Repeat([]byte("snapshot-payload-"), 8)
	compressed, err := g.Compress(message)
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newDeflateGuard(impl.Limits{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, ok := restored.Params(); !ok {
		t.Fatal("restored guard lost the negotiated parameters")
	}
	if stats := restored.Stats(); !stats.Negotiated || stats.Compressions != 1 {
		t.Fatalf("restored stats = %+v, want negotiated with one compression", stats)
	}
	out, err := restored.Decompress(compressed)
	if err != nil {
		t.Fatalf("Decompress after restore failed: %v", err)
	}
	if !bytes.Equal(out, message) {
		t.Fatalf("restored decompression = %q, want %q", out, message)
	}
	if _, err := restored.Compress([]byte("later")); err != nil {
		t.Fatalf("Compress after restore failed: %v", err)
	}
}

func TestConcurrentCompressSerialized(t *testing.T) {
	g := negotiatedDeflate(t, impl.Limits{})

	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []error
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := g.Compress([]byte(fmt.Sprintf("message-%02d", i))); err != nil {
				mu.Lock()
				failures = append(failures, err)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if len(failures) != 0 {
		t.Fatalf("concurrent compress failures: %v", failures)
	}
	if stats := g.Stats(); stats.Compressions != workers {
		t.Fatalf("compressions = %d, want %d", stats.Compressions, workers)
	}
}
