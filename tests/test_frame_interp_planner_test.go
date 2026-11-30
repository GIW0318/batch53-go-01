package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-av-01"
)

func submitOK(t *testing.T, p *impl.FrameInterpPlanner, segment string, f impl.SourceFrame) {
	t.Helper()
	if err := p.SubmitFrame(segment, f); err != nil {
		t.Fatalf("SubmitFrame(%s, pts=%d) failed: %v", segment, f.PTS, err)
	}
}

func stateOK(t *testing.T, p *impl.FrameInterpPlanner, segment string) impl.SegmentState {
	t.Helper()
	st, err := p.SegmentState(segment)
	if err != nil {
		t.Fatalf("SegmentState(%s) failed: %v", segment, err)
	}
	return st
}

func synthOK(t *testing.T, p *impl.FrameInterpPlanner, segment string) impl.SynthFrame {
	t.Helper()
	f, err := p.Synthesize(segment)
	if err != nil {
		t.Fatalf("Synthesize(%s) failed: %v", segment, err)
	}
	return f
}

func TestDefaultsFillZeroConfig(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 40000, Confidence: 0.9})

	st := stateOK(t, p, "seg")
	if st.TargetRate != impl.DefaultTargetRate {
		t.Fatalf("target rate = %d, want %d", st.TargetRate, impl.DefaultTargetRate)
	}
	budget, err := p.Budget("seg")
	if err != nil {
		t.Fatalf("Budget failed: %v", err)
	}
	if budget.MaxSynthPerGap != impl.DefaultMaxSynthPerGap {
		t.Fatalf("synth per gap = %d, want %d", budget.MaxSynthPerGap, impl.DefaultMaxSynthPerGap)
	}
	if budget.CacheLimit != impl.DefaultMaxCachedFrames {
		t.Fatalf("cache limit = %d, want %d", budget.CacheLimit, impl.DefaultMaxCachedFrames)
	}
}

func TestSetTargetRateValidatesRange(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	if err := p.SetTargetRate("seg", 30); err != nil {
		t.Fatalf("SetTargetRate(30) failed: %v", err)
	}
	for _, rate := range []int{0, -5, impl.MaxTargetRate + 1} {
		if err := p.SetTargetRate("seg", rate); !errors.Is(err, impl.ErrInvalidRate) {
			t.Fatalf("SetTargetRate(%d) error = %v, want ErrInvalidRate", rate, err)
		}
	}
	if st := stateOK(t, p, "seg"); st.TargetRate != 30 {
		t.Fatalf("target rate = %d, want 30", st.TargetRate)
	}
	if err := p.SetTargetRate("  ", 30); !errors.Is(err, impl.ErrInvalidSegment) {
		t.Fatalf("blank segment error = %v, want ErrInvalidSegment", err)
	}
	if _, err := p.SegmentState("missing"); !errors.Is(err, impl.ErrUnknownSegment) {
		t.Fatalf("unknown segment error = %v, want ErrUnknownSegment", err)
	}
}

func TestSubmitFrameValidatesOrderAndDuplicates(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	if err := p.SetTargetRate("seg", 30); err != nil {
		t.Fatalf("SetTargetRate failed: %v", err)
	}

	if err := p.SubmitFrame("seg", impl.SourceFrame{PTS: -1, DurationUs: 40000}); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("negative pts error = %v, want ErrInvalidFrame", err)
	}
	if err := p.SubmitFrame("seg", impl.SourceFrame{PTS: 0, DurationUs: 0}); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("zero duration error = %v, want ErrInvalidFrame", err)
	}
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 40000, Confidence: 0.9})
	if err := p.SubmitFrame("seg", impl.SourceFrame{PTS: 0, DurationUs: 40000}); !errors.Is(err, impl.ErrDuplicateFrame) {
		t.Fatalf("duplicate error = %v, want ErrDuplicateFrame", err)
	}
	if err := p.SubmitFrame("seg", impl.SourceFrame{PTS: 30000, DurationUs: 40000}); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("descending pts error = %v, want ErrInvalidFrame", err)
	}
	if st := stateOK(t, p, "seg"); st.CachedFrames != 1 {
		t.Fatalf("cached frames = %d, want 1", st.CachedFrames)
	}
}

func TestFirstOutputUsesSourceFrame(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 40000, Confidence: 0.9})

	sf := synthOK(t, p, "seg")
	if sf.Kind != impl.KindSource {
		t.Fatalf("first kind = %q, want %q", sf.Kind, impl.KindSource)
	}
	if sf.PTS != 0 {
		t.Fatalf("first pts = %d, want 0", sf.PTS)
	}
	if sf.SourceFramePTS != 0 {
		t.Fatalf("first source pts = %d, want 0", sf.SourceFramePTS)
	}
	st := stateOK(t, p, "seg")
	if st.Outputs != 1 || st.Blended != 0 {
		t.Fatalf("outputs/blended = %d/%d, want 1/0", st.Outputs, st.Blended)
	}
}

func TestSynthesizeBlendsBetweenSourceFrames(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 100000, DurationUs: 100000, Confidence: 0.9})
	if err := p.SetTargetRate("seg", 25); err != nil {
		t.Fatalf("SetTargetRate failed: %v", err)
	}
	synthOK(t, p, "seg")
	sf := synthOK(t, p, "seg")
	if sf.Kind != impl.KindBlend {
		t.Fatalf("second kind = %q, want %q", sf.Kind, impl.KindBlend)
	}
	if sf.FromPTS != 0 || sf.ToPTS != 100000 {
		t.Fatalf("bracket = %d..%d, want 0..100000", sf.FromPTS, sf.ToPTS)
	}
	if !(sf.Blend > 0 && sf.Blend < 1) {
		t.Fatalf("blend = %v, want between 0 and 1", sf.Blend)
	}
	if sf.PTS <= 0 || sf.PTS >= 100000 {
		t.Fatalf("synthesized pts = %d, want between source frames", sf.PTS)
	}
}

func TestOutputTimestampsStrictlyIncrease(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 100000, DurationUs: 100000, Confidence: 0.9})
	if err := p.SetTargetRate("seg", 40); err != nil {
		t.Fatalf("SetTargetRate failed: %v", err)
	}
	prev := int64(-1)
	for i := 0; i < 4; i++ {
		sf := synthOK(t, p, "seg")
		if sf.PTS <= prev {
			t.Fatalf("output %d pts = %d, previous %d", i, sf.PTS, prev)
		}
		prev = sf.PTS
	}
	if st := stateOK(t, p, "seg"); st.Outputs != 4 {
		t.Fatalf("outputs = %d, want 4", st.Outputs)
	}
}

func TestLowConfidenceFallsBackToNearest(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 100000, DurationUs: 100000, Confidence: 0.05})
	if err := p.SetTargetRate("seg", 25); err != nil {
		t.Fatalf("SetTargetRate failed: %v", err)
	}
	synthOK(t, p, "seg")
	sf := synthOK(t, p, "seg")
	if sf.Kind != impl.KindRepeat {
		t.Fatalf("kind = %q, want %q", sf.Kind, impl.KindRepeat)
	}
	if sf.SourceFramePTS != 0 {
		t.Fatalf("fallback source pts = %d, want 0", sf.SourceFramePTS)
	}
	if st := stateOK(t, p, "seg"); st.Fallbacks != 1 {
		t.Fatalf("fallbacks = %d, want 1", st.Fallbacks)
	}
}

func TestSynthBudgetPerSourceGap(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{MaxSynthPerGap: 2})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 100000, DurationUs: 100000, Confidence: 0.9})
	if err := p.SetTargetRate("seg", 50); err != nil {
		t.Fatalf("SetTargetRate failed: %v", err)
	}

	blends := 0
	budgetHit := false
	for i := 0; i < 6; i++ {
		sf, err := p.Synthesize("seg")
		if errors.Is(err, impl.ErrBudgetExceeded) {
			budgetHit = true
			break
		}
		if err != nil {
			t.Fatalf("Synthesize %d failed: %v", i, err)
		}
		if sf.Kind == impl.KindBlend {
			blends++
		}
	}
	if !budgetHit {
		t.Fatalf("budget error was not reported within six synthesis calls")
	}
	if blends < 1 || blends > 2 {
		t.Fatalf("blended outputs before budget error = %d, want 1..2", blends)
	}
}

func TestFrameCacheLimitEnforced(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{MaxCachedFrames: 3})
	for _, pts := range []int64{0, 10000, 20000} {
		submitOK(t, p, "seg", impl.SourceFrame{PTS: pts, DurationUs: 10000, Confidence: 0.9})
	}
	err := p.SubmitFrame("seg", impl.SourceFrame{PTS: 30000, DurationUs: 10000, Confidence: 0.9})
	if !errors.Is(err, impl.ErrFrameCacheFull) {
		t.Fatalf("fourth frame error = %v, want ErrFrameCacheFull", err)
	}
	if st := stateOK(t, p, "seg"); st.CachedFrames != 3 {
		t.Fatalf("cached frames = %d, want 3", st.CachedFrames)
	}
}

func TestSegmentsKeepIndependentPhases(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	if err := p.SetTargetRate("a", 25); err != nil {
		t.Fatalf("SetTargetRate(a) failed: %v", err)
	}
	if err := p.SetTargetRate("b", 60); err != nil {
		t.Fatalf("SetTargetRate(b) failed: %v", err)
	}
	submitOK(t, p, "a", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "b", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	synthOK(t, p, "a")
	synthOK(t, p, "b")

	a := synthOK(t, p, "a")
	b := synthOK(t, p, "b")
	if a.PTS <= b.PTS {
		t.Fatalf("segment a pts = %d, segment b pts = %d, want a > b", a.PTS, b.PTS)
	}
	if st := stateOK(t, p, "a"); st.Outputs != 2 || st.TargetRate != 25 {
		t.Fatalf("segment a state = %+v", st)
	}
}

func TestMotionFieldAndOcclusionMaskMerge(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{
		PTS: 0, DurationUs: 100000, Confidence: 0.9,
		Motion:    []impl.MotionVector{{X: 1, Y: 2}},
		Occlusion: []impl.OcclusionRect{{X: 0, Y: 0, W: 10, H: 10}},
	})
	submitOK(t, p, "seg", impl.SourceFrame{
		PTS: 100000, DurationUs: 100000, Confidence: 0.8,
		Motion:    []impl.MotionVector{{X: 3, Y: 4}},
		Occlusion: []impl.OcclusionRect{{X: 5, Y: 5, W: 10, H: 10}},
	})

	field, err := p.MotionField("seg", 40000)
	if err != nil {
		t.Fatalf("MotionField failed: %v", err)
	}
	if field.FromPTS != 0 || field.ToPTS != 100000 {
		t.Fatalf("motion bracket = %d..%d, want 0..100000", field.FromPTS, field.ToPTS)
	}
	if len(field.Vectors) < 1 {
		t.Fatalf("vectors = %v, want at least one", field.Vectors)
	}
	if field.Confidence <= 0 {
		t.Fatalf("confidence = %v, want positive", field.Confidence)
	}

	mask, err := p.OcclusionMask("seg", 40000)
	if err != nil {
		t.Fatalf("OcclusionMask failed: %v", err)
	}
	if mask.ToPTS != 100000 {
		t.Fatalf("mask bracket = %d..%d, want 0..100000", mask.FromPTS, mask.ToPTS)
	}
	if len(mask.Rects) < 1 || mask.Ratio <= 0 {
		t.Fatalf("mask = %+v, want non-empty rects and positive ratio", mask)
	}
}

func TestFallbackPicksNearestSource(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 100000, DurationUs: 100000, Confidence: 0.9})

	early, err := p.Fallback("seg", 40000)
	if err != nil {
		t.Fatalf("Fallback(40000) failed: %v", err)
	}
	if early.Kind != impl.KindRepeat || early.SourceFramePTS != 0 {
		t.Fatalf("early fallback = %+v, want repeat of source 0", early)
	}
	late, err := p.Fallback("seg", 60000)
	if err != nil {
		t.Fatalf("Fallback(60000) failed: %v", err)
	}
	if late.SourceFramePTS != 100000 {
		t.Fatalf("late fallback source = %d, want 100000", late.SourceFramePTS)
	}
	if st := stateOK(t, p, "seg"); st.Outputs != 0 {
		t.Fatalf("fallback advanced outputs to %d, want 0", st.Outputs)
	}
}

func TestSnapshotRestoresContinuation(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 100000, DurationUs: 100000, Confidence: 0.9})
	if err := p.SetTargetRate("seg", 25); err != nil {
		t.Fatalf("SetTargetRate failed: %v", err)
	}
	synthOK(t, p, "seg")

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	q := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	if err := q.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	want := synthOK(t, p, "seg")
	got := synthOK(t, q, "seg")
	if got.PTS != want.PTS || got.Kind != want.Kind {
		t.Fatalf("restored continuation = %+v, want %+v", got, want)
	}
	if got.FromPTS != want.FromPTS || got.ToPTS != want.ToPTS {
		t.Fatalf("restored bracket = %d..%d, want %d..%d", got.FromPTS, got.ToPTS, want.FromPTS, want.ToPTS)
	}
	if want.PTS <= 0 {
		t.Fatalf("continuation pts = %d, want positive", want.PTS)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 40000, Confidence: 0.9})
	if _, err := p.Snapshot(); err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	if err := p.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("restore bad payload error = %v, want ErrBadSnapshot", err)
	}
	sf := synthOK(t, p, "seg")
	if sf.Kind != impl.KindSource || sf.PTS != 0 {
		t.Fatalf("state after failed restore = %+v, want first source frame", sf)
	}
}

func TestConcurrentSynthesizeAdvancesPhaseOnce(t *testing.T) {
	p := impl.NewFrameInterpPlanner(impl.InterpConfig{})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 0, DurationUs: 100000, Confidence: 0.9})
	submitOK(t, p, "seg", impl.SourceFrame{PTS: 100000, DurationUs: 100000, Confidence: 0.9})
	if err := p.SetTargetRate("seg", 40); err != nil {
		t.Fatalf("SetTargetRate failed: %v", err)
	}

	type result struct {
		frame impl.SynthFrame
		err   error
	}
	results := make(chan result, 4)
	for i := 0; i < 4; i++ {
		go func() {
			f, err := p.Synthesize("seg")
			results <- result{frame: f, err: err}
		}()
	}

	seen := map[int64]bool{}
	for i := 0; i < 4; i++ {
		r := <-results
		if r.err != nil {
			t.Fatalf("concurrent Synthesize failed: %v", r.err)
		}
		if r.frame.PTS < 0 || r.frame.PTS >= 100000 {
			t.Fatalf("concurrent pts = %d, want within source window", r.frame.PTS)
		}
		if seen[r.frame.PTS] {
			t.Fatalf("duplicate output pts = %d", r.frame.PTS)
		}
		seen[r.frame.PTS] = true
	}
	if st := stateOK(t, p, "seg"); st.Outputs != 4 {
		t.Fatalf("outputs = %d, want 4", st.Outputs)
	}
}
