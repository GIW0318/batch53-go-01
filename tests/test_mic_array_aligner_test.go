package task

import (
	"errors"
	"math"
	"testing"
	"time"

	impl "gsb/batch53-go-game-av2-03"
)

const (
	micChannels = 4
	micBlock    = 64
	micRate     = 48000
)

func micLayout() impl.ArrayLayout {
	return impl.ArrayLayout{Channels: micChannels, SampleRate: micRate, BlockSamples: micBlock}
}

func micSequence(n int) []float64 {
	out := make([]float64, n)
	state := uint32(2463534242)
	for i := 0; i < n; i++ {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		out[i] = float64(state)/float64(uint64(1)<<32)*2 - 1
	}
	return out
}

func micBlockFor(src []float64, lags, polarity []int) [][]float64 {
	channels := make([][]float64, len(lags))
	for c := range lags {
		ch := make([]float64, len(src))
		for n := range ch {
			srcIdx := n - lags[c]
			if srcIdx >= 0 && srcIdx < len(src) {
				ch[n] = float64(polarity[c]) * src[srcIdx]
			}
		}
		channels[c] = ch
	}
	return channels
}

func micFrames(src []float64, lags, polarity []int, count int) []impl.Frame {
	frames := make([]impl.Frame, count)
	for i := range frames {
		frames[i] = impl.Frame{Index: int64(i), Channels: micBlockFor(src, lags, polarity)}
	}
	return frames
}

func newAligner(t *testing.T, layout impl.ArrayLayout) *impl.MicArrayAligner {
	t.Helper()
	a := impl.NewMicArrayAligner()
	if err := a.SetLayout(layout); err != nil {
		t.Fatalf("SetLayout failed: %v", err)
	}
	return a
}

func calibrateOK(t *testing.T, a *impl.MicArrayAligner, frames []impl.Frame) impl.Alignment {
	t.Helper()
	al, err := a.Calibrate(frames)
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	return al
}

func requireSample(t *testing.T, got, want float64, label string) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestSetLayoutValidatesRanges(t *testing.T) {
	a := impl.NewMicArrayAligner()

	bad := []impl.ArrayLayout{
		{Channels: 0, SampleRate: micRate, BlockSamples: micBlock},
		{Channels: impl.MaxChannels + 1, SampleRate: micRate, BlockSamples: micBlock},
		{Channels: micChannels, SampleRate: 4000, BlockSamples: micBlock},
		{Channels: micChannels, SampleRate: micRate, BlockSamples: 8},
		{Channels: micChannels, SampleRate: micRate, BlockSamples: micBlock, Positions: []float64{0, 1}},
	}
	for _, layout := range bad {
		if err := a.SetLayout(layout); !errors.Is(err, impl.ErrInvalidLayout) {
			t.Fatalf("SetLayout(%+v) error = %v, want ErrInvalidLayout", layout, err)
		}
	}

	good := micLayout()
	good.Positions = []float64{0, 0.1, 0.2, 0.3}
	if err := a.SetLayout(good); err != nil {
		t.Fatalf("SetLayout(valid) failed: %v", err)
	}
	got, ok := a.Layout()
	if !ok || got.Channels != good.Channels || got.BlockSamples != good.BlockSamples {
		t.Fatalf("Layout() = %+v, %v, want %+v", got, ok, good)
	}
}

func TestSetMaxDelayBounds(t *testing.T) {
	a := impl.NewMicArrayAligner()

	for _, n := range []int{0, -1, impl.MaxDelayCap + 1} {
		if err := a.SetMaxDelay(n); !errors.Is(err, impl.ErrInvalidMaxDelay) {
			t.Fatalf("SetMaxDelay(%d) error = %v, want ErrInvalidMaxDelay", n, err)
		}
	}
	if err := a.SetMaxDelay(8); err != nil {
		t.Fatalf("SetMaxDelay(8) failed: %v", err)
	}
	if got := a.Stats().MaxDelay; got != 8 {
		t.Fatalf("max delay = %d, want 8", got)
	}
}

func TestCalibrateRequiresLayoutAndFrames(t *testing.T) {
	fresh := impl.NewMicArrayAligner()
	if _, err := fresh.Calibrate(micFrames(micSequence(micBlock), []int{0, 1, 2, 3}, []int{1, 1, 1, 1}, 1)); !errors.Is(err, impl.ErrNoLayout) {
		t.Fatalf("Calibrate without layout error = %v, want ErrNoLayout", err)
	}

	a := newAligner(t, micLayout())
	if _, err := a.Calibrate(nil); !errors.Is(err, impl.ErrNoFrames) {
		t.Fatalf("Calibrate(nil) error = %v, want ErrNoFrames", err)
	}

	short := impl.Frame{Channels: [][]float64{make([]float64, micBlock), make([]float64, micBlock)}}
	if _, err := a.Calibrate([]impl.Frame{short}); !errors.Is(err, impl.ErrFrameShape) {
		t.Fatalf("Calibrate(short frame) error = %v, want ErrFrameShape", err)
	}

	narrow := impl.Frame{Channels: [][]float64{
		make([]float64, micBlock/2), make([]float64, micBlock/2), make([]float64, micBlock/2), make([]float64, micBlock/2),
	}}
	if _, err := a.Calibrate([]impl.Frame{narrow}); !errors.Is(err, impl.ErrFrameShape) {
		t.Fatalf("Calibrate(short block) error = %v, want ErrFrameShape", err)
	}
}

func TestCalibrateRejectsTooManyFrames(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	frames := micFrames(src, []int{0, 1, 2, 3}, []int{1, 1, 1, 1}, impl.MaxCalibrationFrames+1)

	if _, err := a.Calibrate(frames); !errors.Is(err, impl.ErrTooManyFrames) {
		t.Fatalf("Calibrate over frame limit error = %v, want ErrTooManyFrames", err)
	}
	if got := a.Stats().Calibrations; got != 0 {
		t.Fatalf("calibrations = %d, want 0", got)
	}
}

func TestCalibrateEstimatesDelays(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	lags := []int{0, 3, 2, 0}
	polarity := []int{1, 1, -1, 1}

	al := calibrateOK(t, a, micFrames(src, lags, polarity, 3))
	if al.Reference != 0 {
		t.Fatalf("reference = %d, want 0", al.Reference)
	}
	if len(al.Delays) != micChannels || len(al.Coherence) != micChannels {
		t.Fatalf("alignment vectors = %d/%d, want %d", len(al.Delays), len(al.Coherence), micChannels)
	}
	if al.Delays[1] != 3 || al.Delays[2] != 2 {
		t.Fatalf("delays = %v, want channel 1 at 3 and channel 2 at 2", al.Delays)
	}
	if al.Polarity[1] != 1 || al.Polarity[2] != -1 {
		t.Fatalf("polarity = %v, want +1 and -1", al.Polarity)
	}
	if al.Coherence[1] < 0.9 || !al.Trusted[1] {
		t.Fatalf("channel 1 coherence = %v trusted=%v, want high coherence", al.Coherence[1], al.Trusted[1])
	}
	if got, err := a.Delay(1); err != nil || got != 3 {
		t.Fatalf("Delay(1) = %d, %v, want 3", got, err)
	}
	if got := a.Stats().Calibrations; got != 1 {
		t.Fatalf("calibrations = %d, want 1", got)
	}
}

func TestCalibrateDetectsInvertedPolarity(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	lags := []int{0, 3, 2, 0}
	polarity := []int{1, 1, -1, 1}
	calibrateOK(t, a, micFrames(src, lags, polarity, 2))

	frame := impl.Frame{Index: 7, Channels: micBlockFor(src, lags, polarity)}
	out, err := a.Align(frame)
	if err != nil {
		t.Fatalf("Align failed: %v", err)
	}
	for _, n := range []int{0, 5, 17, 40} {
		requireSample(t, out.Channels[2][n], src[n], "inverted channel")
	}
}

func TestDelayAndCoherenceErrors(t *testing.T) {
	a := newAligner(t, micLayout())

	for _, ch := range []int{-1, micChannels, 99} {
		if _, err := a.Delay(ch); !errors.Is(err, impl.ErrInvalidChannel) {
			t.Fatalf("Delay(%d) error = %v, want ErrInvalidChannel", ch, err)
		}
		if _, err := a.Coherence(ch); !errors.Is(err, impl.ErrInvalidChannel) {
			t.Fatalf("Coherence(%d) error = %v, want ErrInvalidChannel", ch, err)
		}
	}
	if _, err := a.Delay(1); !errors.Is(err, impl.ErrNotCalibrated) {
		t.Fatalf("Delay before calibration error = %v, want ErrNotCalibrated", err)
	}
	if _, err := a.Coherence(1); !errors.Is(err, impl.ErrNotCalibrated) {
		t.Fatalf("Coherence before calibration error = %v, want ErrNotCalibrated", err)
	}
}

func TestAlignRequiresCalibration(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	frame := impl.Frame{Index: 0, Channels: micBlockFor(src, []int{0, 1, 2, 3}, []int{1, 1, 1, 1})}

	if _, err := a.Align(frame); !errors.Is(err, impl.ErrNotCalibrated) {
		t.Fatalf("Align before calibration error = %v, want ErrNotCalibrated", err)
	}
	calibrateOK(t, a, micFrames(src, []int{0, 1, 2, 3}, []int{1, 1, 1, 1}, 1))
	broken := impl.Frame{Index: 1, Channels: [][]float64{make([]float64, micBlock)}}
	if _, err := a.Align(broken); !errors.Is(err, impl.ErrFrameShape) {
		t.Fatalf("Align with broken frame error = %v, want ErrFrameShape", err)
	}
}

func TestAlignCorrectsDelayAndKeepsBlockSize(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	lags := []int{0, 3, 2, 0}
	polarity := []int{1, 1, -1, 1}
	calibrateOK(t, a, micFrames(src, lags, polarity, 2))

	frame := impl.Frame{Index: 11, Channels: micBlockFor(src, lags, polarity)}
	out, err := a.Align(frame)
	if err != nil {
		t.Fatalf("Align failed: %v", err)
	}
	if len(out.Channels) != micChannels {
		t.Fatalf("aligned channels = %d, want %d", len(out.Channels), micChannels)
	}
	for c := 0; c < micChannels; c++ {
		if len(out.Channels[c]) != micBlock {
			t.Fatalf("channel %d block = %d, want %d", c, len(out.Channels[c]), micBlock)
		}
	}
	for _, n := range []int{0, 10, 40, 60} {
		requireSample(t, out.Channels[1][n], src[n], "delayed channel 1")
	}
	for _, n := range []int{0, 10, 40, 61} {
		requireSample(t, out.Channels[2][n], src[n], "delayed channel 2")
	}
	requireSample(t, out.Channels[1][micBlock-1], 0, "channel 1 tail padding")
	if out.Index != frame.Index {
		t.Fatalf("aligned frame index = %d, want %d", out.Index, frame.Index)
	}
}

func TestSetReferenceValidatesChannel(t *testing.T) {
	a := newAligner(t, micLayout())
	calibrateOK(t, a, micFrames(micSequence(micBlock), []int{0, 1, 2, 3}, []int{1, 1, 1, 1}, 1))

	for _, ch := range []int{-1, micChannels} {
		if err := a.SetReference(ch); !errors.Is(err, impl.ErrInvalidChannel) {
			t.Fatalf("SetReference(%d) error = %v, want ErrInvalidChannel", ch, err)
		}
	}
	if err := a.SetReference(2); err != nil {
		t.Fatalf("SetReference(2) failed: %v", err)
	}
	if got := a.Reference(); got != 2 {
		t.Fatalf("Reference() = %d, want 2", got)
	}
}

func TestTrackDriftTracksSmallChange(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	calibrateOK(t, a, micFrames(src, []int{0, 3, 2, 0}, []int{1, 1, -1, 1}, 2))

	drifted := impl.Frame{Index: 20, Channels: micBlockFor(src, []int{0, 4, 2, 0}, []int{1, 1, -1, 1})}
	state, err := a.TrackDrift(drifted, time.Now())
	if err != nil {
		t.Fatalf("TrackDrift failed: %v", err)
	}
	if state.Channel != 1 || !state.Changed || state.Recalibrated {
		t.Fatalf("drift state = %+v, want channel 1 tracked without recalibration", state)
	}
	if state.Change != 1 || state.Delay != 4 {
		t.Fatalf("drift change/delay = %d/%d, want 1/4", state.Change, state.Delay)
	}
	if got, err := a.Delay(1); err != nil || got != 4 {
		t.Fatalf("Delay(1) after drift = %d, %v, want 4", got, err)
	}
	stats := a.Stats()
	if stats.TrackedBlocks != 1 || stats.Recalibrations != 0 {
		t.Fatalf("stats after tracked drift = %+v, want one tracked block and no recalibration", stats)
	}
}

func TestTrackDriftRecalibratesLargeJump(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	calibrateOK(t, a, micFrames(src, []int{0, 3, 2, 0}, []int{1, 1, -1, 1}, 2))

	drifted := impl.Frame{Index: 21, Channels: micBlockFor(src, []int{0, 7, 2, 0}, []int{1, 1, -1, 1})}
	state, err := a.TrackDrift(drifted, time.Now())
	if err != nil {
		t.Fatalf("TrackDrift failed: %v", err)
	}
	if state.Channel != 1 || !state.Changed || !state.Recalibrated {
		t.Fatalf("drift state = %+v, want recalibration on channel 1", state)
	}
	if got, err := a.Delay(1); err != nil || got != 7 {
		t.Fatalf("Delay(1) after recalibration = %d, %v, want 7", got, err)
	}
	stats := a.Stats()
	if stats.Recalibrations != 1 || state.Recalibrations != 1 {
		t.Fatalf("recalibrations = %d/%d, want 1", stats.Recalibrations, state.Recalibrations)
	}
	if stats.TrackedBlocks != 1 {
		t.Fatalf("tracked blocks = %d, want 1", stats.TrackedBlocks)
	}
}

func TestResetChannelKeepsOtherChannels(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	calibrateOK(t, a, micFrames(src, []int{0, 3, 2, 0}, []int{1, 1, -1, 1}, 2))

	for _, ch := range []int{-1, micChannels} {
		if err := a.Reset(ch); !errors.Is(err, impl.ErrInvalidChannel) {
			t.Fatalf("Reset(%d) error = %v, want ErrInvalidChannel", ch, err)
		}
	}
	if err := a.Reset(1); err != nil {
		t.Fatalf("Reset(1) failed: %v", err)
	}
	if _, err := a.Delay(1); !errors.Is(err, impl.ErrNotCalibrated) {
		t.Fatalf("Delay(1) after Reset error = %v, want ErrNotCalibrated", err)
	}
	if _, err := a.Coherence(1); !errors.Is(err, impl.ErrNotCalibrated) {
		t.Fatalf("Coherence(1) after Reset error = %v, want ErrNotCalibrated", err)
	}
	if got, err := a.Delay(2); err != nil || got != 2 {
		t.Fatalf("Delay(2) after Reset(1) = %d, %v, want 2", got, err)
	}
}

func TestSnapshotRestoreProducesIdenticalAlignment(t *testing.T) {
	a := newAligner(t, micLayout())
	src := micSequence(micBlock)
	lags := []int{0, 3, 2, 0}
	polarity := []int{1, 1, -1, 1}
	calibrateOK(t, a, micFrames(src, lags, polarity, 2))
	if err := a.SetMaxDelay(8); err != nil {
		t.Fatalf("SetMaxDelay failed: %v", err)
	}

	frame := impl.Frame{Index: 30, Channels: micBlockFor(src, lags, polarity)}
	before, err := a.Align(frame)
	if err != nil {
		t.Fatalf("Align before Snapshot failed: %v", err)
	}
	payload, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewMicArrayAligner()
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got, err := restored.Delay(1); err != nil || got != 3 {
		t.Fatalf("restored Delay(1) = %d, %v, want 3", got, err)
	}
	after, err := restored.Align(frame)
	if err != nil {
		t.Fatalf("Align after Restore failed: %v", err)
	}
	for c := 0; c < micChannels; c++ {
		if len(after.Channels[c]) != len(before.Channels[c]) {
			t.Fatalf("channel %d length changed across Restore", c)
		}
		for n := range before.Channels[c] {
			if math.Abs(after.Channels[c][n]-before.Channels[c][n]) > 1e-12 {
				t.Fatalf("channel %d sample %d = %v, want %v", c, n, after.Channels[c][n], before.Channels[c][n])
			}
		}
	}
	if got := restored.Stats().MaxDelay; got != 8 {
		t.Fatalf("restored max delay = %d, want 8", got)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	a := impl.NewMicArrayAligner()

	if err := a.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := a.Stats().Channels; got != 0 {
		t.Fatalf("channels after failed Restore = %d, want 0", got)
	}
	if _, err := a.Calibrate(micFrames(micSequence(micBlock), []int{0, 1, 2, 3}, []int{1, 1, 1, 1}, 1)); !errors.Is(err, impl.ErrNoLayout) {
		t.Fatalf("Calibrate after failed Restore error = %v, want ErrNoLayout", err)
	}
}
