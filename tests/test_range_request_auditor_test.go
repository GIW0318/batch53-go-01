package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-vuln2-01"
)

func newRangeAuditor(cfg impl.AuditorConfig) *impl.RangeRequestAuditor {
	return impl.NewRangeRequestAuditor(cfg)
}

func rangeConfig() impl.AuditorConfig {
	return impl.AuditorConfig{
		MaxRangesPerRequest: 8,
		MaxResponseBytes:    4096,
		MaxCacheEntries:     16,
		MaxRepresentations:  8,
	}
}

func mustRepresentation(t *testing.T, a *impl.RangeRequestAuditor, resource, validator string, size int64) {
	t.Helper()
	if err := a.RegisterRepresentation(resource, validator, size); err != nil {
		t.Fatalf("RegisterRepresentation(%q) failed: %v", resource, err)
	}
}

func TestParseRangeClosedAndOpenForms(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	specs, err := a.ParseRange("bytes=0-99, 200-")
	if err != nil {
		t.Fatalf("ParseRange failed: %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("ParseRange returned %d specs, want 2", len(specs))
	}
	if specs[0].Start != 0 || specs[0].End != 99 || specs[0].Suffix != 0 {
		t.Fatalf("first spec = %+v, want start=0 end=99 suffix=0", specs[0])
	}
	if specs[1].Start != 200 || specs[1].End != -1 || specs[1].Suffix != 0 {
		t.Fatalf("second spec = %+v, want start=200 end=-1 suffix=0", specs[1])
	}
}

func TestParseRangeSuffixForm(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	specs, err := a.ParseRange("bytes=-500")
	if err != nil {
		t.Fatalf("ParseRange failed: %v", err)
	}
	if len(specs) != 1 {
		t.Fatalf("ParseRange returned %d specs, want 1", len(specs))
	}
	if specs[0].Suffix != 500 || specs[0].End != -1 {
		t.Fatalf("suffix spec = %+v, want suffix=500 end=-1", specs[0])
	}
}

func TestParseRangeRejectsMalformedHeaders(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	for _, header := range []string{"", "items=0-1", "bytes=0-abc", "bytes="} {
		if _, err := a.ParseRange(header); !errors.Is(err, impl.ErrInvalidRange) {
			t.Fatalf("ParseRange(%q) error = %v, want ErrInvalidRange", header, err)
		}
	}
}

func TestNormalizeResolvesSuffixAndOpenEnd(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	suffix, err := a.Normalize([]impl.RangeSpec{{Start: 0, End: -1, Suffix: 500}}, 1000)
	if err != nil {
		t.Fatalf("Normalize suffix failed: %v", err)
	}
	if len(suffix) != 1 || suffix[0].Start != 500 || suffix[0].End != 999 {
		t.Fatalf("suffix normalize = %+v, want [{500 999}]", suffix)
	}

	open, err := a.Normalize([]impl.RangeSpec{{Start: 200, End: -1}}, 1000)
	if err != nil {
		t.Fatalf("Normalize open failed: %v", err)
	}
	if len(open) != 1 || open[0].Start != 200 || open[0].End != 999 {
		t.Fatalf("open normalize = %+v, want [{200 999}]", open)
	}
}

func TestNormalizeClampsPastRepresentationEnd(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	got, err := a.Normalize([]impl.RangeSpec{{Start: 900, End: 5000}}, 1000)
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	if len(got) != 1 || got[0].Start != 900 || got[0].End != 999 {
		t.Fatalf("normalize = %+v, want [{900 999}]", got)
	}
}

func TestNormalizeMergesOverlappingRanges(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	got, err := a.Normalize([]impl.RangeSpec{
		{Start: 0, End: 9},
		{Start: 5, End: 14},
		{Start: 20, End: 29},
	}, 1000)
	if err != nil {
		t.Fatalf("Normalize failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("normalize returned %d ranges, want 2: %+v", len(got), got)
	}
	if got[0].Start != 0 || got[0].End != 14 {
		t.Fatalf("first range = %+v, want {0 14}", got[0])
	}
	if got[1].Start != 20 || got[1].End != 29 {
		t.Fatalf("second range = %+v, want {20 29}", got[1])
	}
}

func TestNormalizeRejectsUnsatisfiableRange(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	if _, err := a.Normalize([]impl.RangeSpec{{Start: 1000, End: -1}}, 1000); !errors.Is(err, impl.ErrUnsatisfiableRange) {
		t.Fatalf("Normalize error = %v, want ErrUnsatisfiableRange", err)
	}
}

func TestEvaluateChargesNormalizedUnion(t *testing.T) {
	a := newRangeAuditor(rangeConfig())
	mustRepresentation(t, a, "media", "W/\"v1\"", 1000)

	d, err := a.Evaluate("media", "W/\"v1\"", "bytes=0-99,50-149")
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if d.Status != impl.RangeAccepted {
		t.Fatalf("status = %q, want %q (reason %q)", d.Status, impl.RangeAccepted, d.Reason)
	}
	if len(d.Ranges) != 1 || d.Ranges[0].Start != 0 || d.Ranges[0].End != 149 {
		t.Fatalf("ranges = %+v, want [{0 149}]", d.Ranges)
	}
	if d.TotalBytes != 150 {
		t.Fatalf("TotalBytes = %d, want 150", d.TotalBytes)
	}
	if d.Version != 1 {
		t.Fatalf("Version = %d, want 1", d.Version)
	}
}

func TestEvaluateRejectsTooManyRanges(t *testing.T) {
	a := newRangeAuditor(rangeConfig())
	mustRepresentation(t, a, "media", "v1", 1000)
	if err := a.SetPolicy("media", impl.RangePolicy{MaxRanges: 2}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}

	d, err := a.Evaluate("media", "v1", "bytes=0-9,20-29,40-49")
	if !errors.Is(err, impl.ErrRangeLimit) {
		t.Fatalf("Evaluate error = %v, want ErrRangeLimit", err)
	}
	if d.Status != impl.RangeRejected {
		t.Fatalf("status = %q, want %q", d.Status, impl.RangeRejected)
	}
}

func TestEvaluateRejectsByteBudgetOverflow(t *testing.T) {
	cfg := rangeConfig()
	cfg.MaxResponseBytes = 100
	a := newRangeAuditor(cfg)
	mustRepresentation(t, a, "media", "v1", 1000)

	d, err := a.Evaluate("media", "v1", "bytes=0-199")
	if !errors.Is(err, impl.ErrByteBudget) {
		t.Fatalf("Evaluate error = %v, want ErrByteBudget", err)
	}
	if d.Status != impl.RangeRejected {
		t.Fatalf("status = %q, want %q", d.Status, impl.RangeRejected)
	}
}

func TestEvaluateRejectsUnknownResource(t *testing.T) {
	a := newRangeAuditor(rangeConfig())

	if _, err := a.Evaluate("ghost", "v1", "bytes=0-9"); !errors.Is(err, impl.ErrUnknownResource) {
		t.Fatalf("Evaluate error = %v, want ErrUnknownResource", err)
	}
}

func TestSettleChargesOnlyOnce(t *testing.T) {
	a := newRangeAuditor(rangeConfig())
	mustRepresentation(t, a, "media", "v1", 1000)
	d, err := a.Evaluate("media", "v1", "bytes=0-99")
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}

	first, err := a.Settle(d)
	if err != nil {
		t.Fatalf("first Settle failed: %v", err)
	}
	if first.ChargedBytes != 100 || first.Cached {
		t.Fatalf("first settlement = %+v, want charged=100 cached=false", first)
	}

	second, err := a.Settle(d)
	if err != nil {
		t.Fatalf("second Settle failed: %v", err)
	}
	if second.ChargedBytes != 0 || !second.Cached {
		t.Fatalf("second settlement = %+v, want charged=0 cached=true", second)
	}
	stats := a.Stats("media")
	if stats.ChargedBytes != 100 || stats.Settled != 1 {
		t.Fatalf("stats = %+v, want charged=100 settled=1", stats)
	}
}

func TestStatsAndExplainReflectDecisions(t *testing.T) {
	a := newRangeAuditor(rangeConfig())
	mustRepresentation(t, a, "media", "v1", 1000)
	if err := a.SetPolicy("media", impl.RangePolicy{MaxRanges: 1}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	if _, err := a.Evaluate("media", "v1", "bytes=0-9"); err != nil {
		t.Fatalf("first Evaluate failed: %v", err)
	}
	if _, err := a.Evaluate("media", "v1", "bytes=100-109"); err != nil {
		t.Fatalf("second Evaluate failed: %v", err)
	}
	if _, err := a.Evaluate("media", "v1", "bytes=0-9,20-29"); !errors.Is(err, impl.ErrRangeLimit) {
		t.Fatalf("third Evaluate error = %v, want ErrRangeLimit", err)
	}

	stats := a.Stats("media")
	if stats.Requests != 3 || stats.Accepted != 2 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want requests=3 accepted=2 rejected=1", stats)
	}
	line := a.Explain("media")
	for _, want := range []string{"media", "requests=3", "accepted=2", "rejected=1", "charged=0", "settled=0"} {
		if !strings.Contains(line, want) {
			t.Fatalf("Explain(%q) = %q, missing %q", "media", line, want)
		}
	}
}

func TestSnapshotRestoreKeepsSettlementsAndRepresentations(t *testing.T) {
	a := newRangeAuditor(rangeConfig())
	mustRepresentation(t, a, "media", "v1", 1000)
	d, err := a.Evaluate("media", "v1", "bytes=0-99")
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if _, err := a.Settle(d); err != nil {
		t.Fatalf("Settle failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newRangeAuditor(rangeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats := restored.Stats("media")
	if stats.ChargedBytes != 100 || stats.Settled != 1 {
		t.Fatalf("restored stats = %+v, want charged=100 settled=1", stats)
	}
	if _, err := restored.Evaluate("media", "v1", "bytes=200-299"); err != nil {
		t.Fatalf("restored Evaluate failed: %v", err)
	}
	again, err := restored.Settle(d)
	if err != nil {
		t.Fatalf("restored Settle failed: %v", err)
	}
	if !again.Cached || again.ChargedBytes != 0 {
		t.Fatalf("restored settlement = %+v, want cached=true charged=0", again)
	}
}

func TestConcurrentEvaluateAndSettleChargeOncePerRequest(t *testing.T) {
	a := newRangeAuditor(rangeConfig())
	mustRepresentation(t, a, "media", "v1", 1000)

	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := a.Evaluate("media", "v1", "bytes=0-99,50-149")
			if err != nil {
				t.Errorf("concurrent Evaluate failed: %v", err)
				return
			}
			if d.Version != 1 {
				t.Errorf("concurrent version = %d, want 1", d.Version)
			}
			s, err := a.Settle(d)
			if err != nil {
				t.Errorf("concurrent Settle failed: %v", err)
				return
			}
			if s.ChargedBytes != 150 {
				t.Errorf("concurrent charge = %d, want 150", s.ChargedBytes)
			}
		}()
	}
	wg.Wait()

	stats := a.Stats("media")
	if stats.Requests != workers || stats.Accepted != workers || stats.Settled != workers {
		t.Fatalf("stats = %+v, want requests=%d accepted=%d settled=%d", stats, workers, workers, workers)
	}
	if stats.ChargedBytes != int64(workers*150) {
		t.Fatalf("charged = %d, want %d", stats.ChargedBytes, workers*150)
	}
}
