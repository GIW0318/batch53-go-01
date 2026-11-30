package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-av2-01"
)

const (
	vadRate     = 8000
	vadFrameLen = 100
)

func baseVadConfig() impl.VadConfig {
	cfg := impl.DefaultVadConfig()
	cfg.SampleRate = vadRate
	cfg.FrameSamples = vadFrameLen
	cfg.Channels = 1
	cfg.EnterDB = -30
	cfg.ExitDB = -40
	cfg.HangoverFrames = 3
	cfg.MinSpeechFrames = 2
	cfg.MaxSegmentFrames = 100
	cfg.MaxBufferedFrames = 200
	cfg.MaxSegments = 10
	return cfg
}

func newVad(t *testing.T, cfg impl.VadConfig) *impl.VoiceActivitySegmenter {
	t.Helper()
	s := impl.NewVoiceActivitySegmenter(impl.VadConfig{})
	if err := s.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	return s
}

func vadFrame(start int64, n int, amp float64) impl.AudioFrame {
	samples := make([]float64, n)
	for i := range samples {
		samples[i] = amp
	}
	return impl.AudioFrame{SampleRate: vadRate, Channels: 1, StartSample: start, Samples: samples}
}

func pushOK(t *testing.T, s *impl.VoiceActivitySegmenter, f impl.AudioFrame) {
	t.Helper()
	if err := s.Push(f); err != nil {
		t.Fatalf("Push(start=%d) failed: %v", f.StartSample, err)
	}
}

func pushLoud(t *testing.T, s *impl.VoiceActivitySegmenter, start int64) {
	t.Helper()
	pushOK(t, s, vadFrame(start, vadFrameLen, 0.5))
}

func pushQuiet(t *testing.T, s *impl.VoiceActivitySegmenter, start int64) {
	t.Helper()
	pushOK(t, s, vadFrame(start, vadFrameLen, 0.0001))
}

func pullOK(t *testing.T, s *impl.VoiceActivitySegmenter) []impl.Segment {
	t.Helper()
	segs, err := s.Pull()
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	return segs
}

func TestConfigureRejectsInvalidSettingsAndLocks(t *testing.T) {
	base := baseVadConfig()
	cases := []struct {
		reason string
		mutate func(*impl.VadConfig)
	}{
		{"low sample rate", func(c *impl.VadConfig) { c.SampleRate = 4000 }},
		{"short frame", func(c *impl.VadConfig) { c.FrameSamples = 20 }},
		{"no channels", func(c *impl.VadConfig) { c.Channels = 0 }},
		{"threshold order", func(c *impl.VadConfig) { c.ExitDB = c.EnterDB }},
		{"negative hangover", func(c *impl.VadConfig) { c.HangoverFrames = -1 }},
		{"zero min speech", func(c *impl.VadConfig) { c.MinSpeechFrames = 0 }},
		{"zero max segment", func(c *impl.VadConfig) { c.MaxSegmentFrames = 0 }},
		{"buffer below segment", func(c *impl.VadConfig) { c.MaxBufferedFrames = c.MaxSegmentFrames - 1 }},
		{"zero segment cap", func(c *impl.VadConfig) { c.MaxSegments = 0 }},
	}
	for _, tc := range cases {
		cfg := base
		tc.mutate(&cfg)
		s := impl.NewVoiceActivitySegmenter(impl.VadConfig{})
		if err := s.Configure(cfg); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("%s: Configure error = %v, want ErrInvalidConfig", tc.reason, err)
		}
	}

	s := newVad(t, base)
	pushLoud(t, s, 0)
	if err := s.Configure(base); !errors.Is(err, impl.ErrConfigLocked) {
		t.Fatalf("Configure after frames error = %v, want ErrConfigLocked", err)
	}
	if err := s.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if err := s.Configure(base); err != nil {
		t.Fatalf("Configure after Reset failed: %v", err)
	}
}

func TestPushBeforeConfigureRejected(t *testing.T) {
	s := impl.NewVoiceActivitySegmenter(impl.VadConfig{})

	if err := s.Push(vadFrame(0, vadFrameLen, 0.5)); !errors.Is(err, impl.ErrNotConfigured) {
		t.Fatalf("Push error = %v, want ErrNotConfigured", err)
	}
	if _, err := s.Pull(); !errors.Is(err, impl.ErrNotConfigured) {
		t.Fatalf("Pull error = %v, want ErrNotConfigured", err)
	}
	if err := s.Flush(); !errors.Is(err, impl.ErrNotConfigured) {
		t.Fatalf("Flush error = %v, want ErrNotConfigured", err)
	}
}

func TestFrameFormatMismatchRejected(t *testing.T) {
	s := newVad(t, baseVadConfig())

	bad := vadFrame(0, vadFrameLen, 0.5)
	bad.SampleRate = vadRate * 2
	if err := s.Push(bad); !errors.Is(err, impl.ErrFrameMismatch) {
		t.Fatalf("sample rate mismatch error = %v, want ErrFrameMismatch", err)
	}

	bad = vadFrame(0, vadFrameLen, 0.5)
	bad.Channels = 2
	if err := s.Push(bad); !errors.Is(err, impl.ErrFrameMismatch) {
		t.Fatalf("channel mismatch error = %v, want ErrFrameMismatch", err)
	}

	bad = vadFrame(0, vadFrameLen-1, 0.5)
	if err := s.Push(bad); !errors.Is(err, impl.ErrFrameMismatch) {
		t.Fatalf("length mismatch error = %v, want ErrFrameMismatch", err)
	}

	if got := s.Stats().Frames; got != 0 {
		t.Fatalf("frames after rejected pushes = %d, want 0", got)
	}
	pushLoud(t, s, 0)
	if got := s.Stats().Frames; got != 1 {
		t.Fatalf("frames after accepted push = %d, want 1", got)
	}
}

func TestOutOfOrderFrameRejected(t *testing.T) {
	s := newVad(t, baseVadConfig())

	if err := s.Push(vadFrame(10, vadFrameLen, 0.5)); !errors.Is(err, impl.ErrFrameGap) {
		t.Fatalf("first frame offset error = %v, want ErrFrameGap", err)
	}
	pushLoud(t, s, 0)

	if err := s.Push(vadFrame(2*vadFrameLen, vadFrameLen, 0.5)); !errors.Is(err, impl.ErrFrameGap) {
		t.Fatalf("skipped frame error = %v, want ErrFrameGap", err)
	}
	pushLoud(t, s, vadFrameLen)
	if got := s.Stats().Frames; got != 2 {
		t.Fatalf("frames after gap recovery = %d, want 2", got)
	}
}

func TestSpeechBurstProducesAlignedSegment(t *testing.T) {
	s := newVad(t, baseVadConfig())

	for i := 0; i < 5; i++ {
		pushLoud(t, s, int64(i*vadFrameLen))
	}
	start := int64(5 * vadFrameLen)
	for i := 0; i < 40; i++ {
		pushQuiet(t, s, start+int64(i*vadFrameLen))
	}

	stats := s.Stats()
	if stats.Frames != 45 || stats.SpeechFrames != 5 || stats.Segments != 1 || stats.Ready != 1 {
		t.Fatalf("stats = %+v, want frames=45 speech=5 segments=1 ready=1", stats)
	}

	segs := pullOK(t, s)
	if len(segs) != 1 {
		t.Fatalf("Pull returned %d segments, want 1", len(segs))
	}
	seg := segs[0]
	if seg.ID != 1 {
		t.Fatalf("segment id = %d, want 1", seg.ID)
	}
	if seg.StartSample != 0 || seg.EndSample != 5*vadFrameLen {
		t.Fatalf("segment span = [%d,%d), want [0,%d)", seg.StartSample, seg.EndSample, 5*vadFrameLen)
	}
	if seg.SpeechFrames != 5 {
		t.Fatalf("segment speech frames = %d, want 5", seg.SpeechFrames)
	}
	if seg.EndSample%vadFrameLen != 0 {
		t.Fatalf("segment end %d is not frame aligned", seg.EndSample)
	}
	if again := pullOK(t, s); len(again) != 0 {
		t.Fatalf("second Pull returned %d segments, want 0", len(again))
	}
}

func TestSegmentSpansMultiplePushes(t *testing.T) {
	s := newVad(t, baseVadConfig())

	for i := 0; i < 6; i++ {
		pushLoud(t, s, int64(i*vadFrameLen))
	}
	start := int64(6 * vadFrameLen)
	for i := 0; i < 10; i++ {
		pushQuiet(t, s, start+int64(i*vadFrameLen))
	}

	segs := pullOK(t, s)
	if len(segs) != 1 {
		t.Fatalf("Pull returned %d segments, want 1 across push boundaries", len(segs))
	}
	if segs[0].StartSample != 0 || segs[0].EndSample != 6*vadFrameLen {
		t.Fatalf("segment span = [%d,%d), want [0,%d)", segs[0].StartSample, segs[0].EndSample, 6*vadFrameLen)
	}
}

func TestLongSilenceSplitsSegments(t *testing.T) {
	s := newVad(t, baseVadConfig())

	for i := 0; i < 5; i++ {
		pushLoud(t, s, int64(i*vadFrameLen))
	}
	for i := 0; i < 30; i++ {
		pushQuiet(t, s, int64((5+i)*vadFrameLen))
	}
	for i := 0; i < 5; i++ {
		pushLoud(t, s, int64((35+i)*vadFrameLen))
	}
	for i := 0; i < 40; i++ {
		pushQuiet(t, s, int64((40+i)*vadFrameLen))
	}

	segs := pullOK(t, s)
	if len(segs) != 2 {
		t.Fatalf("Pull returned %d segments, want 2", len(segs))
	}
	if segs[0].StartSample != 0 || segs[0].EndSample != 5*vadFrameLen {
		t.Fatalf("first segment = [%d,%d), want [0,%d)", segs[0].StartSample, segs[0].EndSample, 5*vadFrameLen)
	}
	if segs[1].StartSample != 35*vadFrameLen || segs[1].EndSample != 40*vadFrameLen {
		t.Fatalf("second segment = [%d,%d), want [%d,%d)", segs[1].StartSample, segs[1].EndSample, 35*vadFrameLen, 40*vadFrameLen)
	}
	if segs[0].ID != 1 || segs[1].ID != 2 {
		t.Fatalf("segment ids = %d,%d, want 1,2", segs[0].ID, segs[1].ID)
	}
}

func TestContinuousSpeechSplitsAtMaxSegment(t *testing.T) {
	cfg := baseVadConfig()
	cfg.MaxSegmentFrames = 4
	cfg.MaxBufferedFrames = 20
	s := newVad(t, cfg)

	for i := 0; i < 8; i++ {
		pushLoud(t, s, int64(i*vadFrameLen))
	}

	segs := pullOK(t, s)
	if len(segs) != 2 {
		t.Fatalf("Pull returned %d segments, want 2", len(segs))
	}
	if segs[0].StartSample != 0 || segs[0].EndSample != 4*vadFrameLen {
		t.Fatalf("first segment = [%d,%d)", segs[0].StartSample, segs[0].EndSample)
	}
	if segs[1].StartSample != 4*vadFrameLen || segs[1].EndSample != 8*vadFrameLen {
		t.Fatalf("second segment = [%d,%d)", segs[1].StartSample, segs[1].EndSample)
	}
	if segs[0].EndSample != segs[1].StartSample {
		t.Fatalf("split leaves a gap or overlap: %d vs %d", segs[0].EndSample, segs[1].StartSample)
	}
}

func TestBufferFullRejectsPush(t *testing.T) {
	cfg := baseVadConfig()
	cfg.MaxSegmentFrames = 5
	cfg.MaxBufferedFrames = 5
	s := newVad(t, cfg)

	for i := 0; i < 5; i++ {
		pushLoud(t, s, int64(i*vadFrameLen))
	}
	err := s.Push(vadFrame(5*vadFrameLen, vadFrameLen, 0.5))
	if !errors.Is(err, impl.ErrBufferFull) {
		t.Fatalf("Push over buffer error = %v, want ErrBufferFull", err)
	}
	if got := s.Stats().Frames; got != 5 {
		t.Fatalf("frames after rejected push = %d, want 5", got)
	}

	segs := pullOK(t, s)
	if len(segs) != 1 || segs[0].EndSample != 5*vadFrameLen {
		t.Fatalf("segments after buffer full = %+v", segs)
	}
	pushLoud(t, s, 5*vadFrameLen)
	if got := s.Stats().Frames; got != 6 {
		t.Fatalf("frames after drain = %d, want 6", got)
	}
}

func TestSegmentLimitRejectsNewSegment(t *testing.T) {
	cfg := baseVadConfig()
	cfg.MaxSegments = 2
	s := newVad(t, cfg)

	burst := func(first int64) error {
		var lastErr error
		for i := 0; i < 2; i++ {
			if err := s.Push(vadFrame(first+int64(i*vadFrameLen), vadFrameLen, 0.5)); err != nil {
				lastErr = err
			}
		}
		for i := 0; i < 6; i++ {
			if err := s.Push(vadFrame(first+int64((2+i)*vadFrameLen), vadFrameLen, 0.0001)); err != nil {
				lastErr = err
			}
		}
		return lastErr
	}

	if err := burst(0); err != nil {
		t.Fatalf("first burst failed: %v", err)
	}
	if segs := pullOK(t, s); len(segs) != 1 {
		t.Fatalf("first burst segments = %d, want 1", len(segs))
	}
	if err := burst(8 * vadFrameLen); err != nil {
		t.Fatalf("second burst failed: %v", err)
	}
	if segs := pullOK(t, s); len(segs) != 1 {
		t.Fatalf("second burst segments = %d, want 1", len(segs))
	}

	err := burst(16 * vadFrameLen)
	if !errors.Is(err, impl.ErrSegmentLimit) {
		t.Fatalf("third burst error = %v, want ErrSegmentLimit", err)
	}
	if got := s.Stats().Segments; got != 2 {
		t.Fatalf("segments kept = %d, want 2", got)
	}
	if segs := pullOK(t, s); len(segs) != 0 {
		t.Fatalf("third burst emitted %d segments, want 0", len(segs))
	}
}

func TestFlushEmitsTailSegmentAndCloses(t *testing.T) {
	s := newVad(t, baseVadConfig())

	for i := 0; i < 3; i++ {
		pushLoud(t, s, int64(i*vadFrameLen))
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	segs := pullOK(t, s)
	if len(segs) != 1 || segs[0].StartSample != 0 || segs[0].EndSample != 3*vadFrameLen {
		t.Fatalf("tail segment = %+v, want [0,%d)", segs, 3*vadFrameLen)
	}
	if err := s.Push(vadFrame(3*vadFrameLen, vadFrameLen, 0.5)); !errors.Is(err, impl.ErrStreamClosed) {
		t.Fatalf("Push after Flush error = %v, want ErrStreamClosed", err)
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("second Flush error = %v, want nil", err)
	}
}

func TestResetClearsStateKeepsConfig(t *testing.T) {
	s := newVad(t, baseVadConfig())
	pushLoud(t, s, 0)
	pushQuiet(t, s, vadFrameLen)
	if err := s.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}

	stats := s.Stats()
	if stats.Frames != 0 || stats.SpeechFrames != 0 || stats.Segments != 0 || stats.Ready != 0 || stats.Buffered != 0 {
		t.Fatalf("stats after Reset = %+v, want all zero", stats)
	}
	if segs, err := s.Segments(); err != nil || len(segs) != 0 {
		t.Fatalf("Segments after Reset = %v, %v, want empty", segs, err)
	}
	pushLoud(t, s, 0)
	if got := s.Stats().Frames; got != 1 {
		t.Fatalf("frames after Reset push = %d, want 1", got)
	}
}

func TestPullReturnsOnlyCompletedSegments(t *testing.T) {
	s := newVad(t, baseVadConfig())

	pushLoud(t, s, 0)
	if segs := pullOK(t, s); len(segs) != 0 {
		t.Fatalf("Pull during open segment returned %d, want 0", len(segs))
	}
	if got := s.Stats().Ready; got != 0 {
		t.Fatalf("ready during open segment = %d, want 0", got)
	}
	pushLoud(t, s, vadFrameLen)
	for i := 2; i < 8; i++ {
		pushQuiet(t, s, int64(i*vadFrameLen))
	}
	segs := pullOK(t, s)
	if len(segs) != 1 || segs[0].EndSample != 2*vadFrameLen {
		t.Fatalf("completed segment = %+v, want end %d", segs, 2*vadFrameLen)
	}
	history, err := s.Segments()
	if err != nil {
		t.Fatalf("Segments failed: %v", err)
	}
	if len(history) != 1 || history[0].EndSample != 2*vadFrameLen {
		t.Fatalf("Segments history = %+v, want one segment ending at %d", history, 2*vadFrameLen)
	}
}

func TestSnapshotRestoreContinuesSegment(t *testing.T) {
	s := newVad(t, baseVadConfig())
	pushLoud(t, s, 0)
	pushLoud(t, s, vadFrameLen)

	payload, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewVoiceActivitySegmenter(impl.VadConfig{})
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	for i := 2; i < 5; i++ {
		pushLoud(t, restored, int64(i*vadFrameLen))
	}
	for i := 5; i < 11; i++ {
		pushQuiet(t, restored, int64(i*vadFrameLen))
	}

	segs := pullOK(t, restored)
	if len(segs) != 1 {
		t.Fatalf("restored Pull returned %d segments, want 1", len(segs))
	}
	if segs[0].StartSample != 0 || segs[0].EndSample != 5*vadFrameLen {
		t.Fatalf("restored segment = [%d,%d), want [0,%d)", segs[0].StartSample, segs[0].EndSample, 5*vadFrameLen)
	}
	if segs[0].SpeechFrames != 5 {
		t.Fatalf("restored speech frames = %d, want 5", segs[0].SpeechFrames)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	s := impl.NewVoiceActivitySegmenter(impl.VadConfig{})

	if err := s.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := s.Configure(baseVadConfig()); err != nil {
		t.Fatalf("Configure after failed Restore failed: %v", err)
	}
	if segs := pullOK(t, s); len(segs) != 0 {
		t.Fatalf("segments after failed Restore = %d, want 0", len(segs))
	}
}
