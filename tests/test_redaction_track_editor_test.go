package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-game-av2-02"
)

var redactionBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func redactionAt(ms int) time.Time {
	return redactionBase.Add(time.Duration(ms) * time.Millisecond)
}

func closeTo(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-6
}

func requireRect(t *testing.T, got, want impl.Rect, label string) {
	t.Helper()
	if !closeTo(got.X, want.X) || !closeTo(got.Y, want.Y) || !closeTo(got.W, want.W) || !closeTo(got.H, want.H) {
		t.Fatalf("%s rect = (%v,%v,%v,%v), want (%v,%v,%v,%v)", label, got.X, got.Y, got.W, got.H, want.X, want.Y, want.W, want.H)
	}
}

func createTrackOK(t *testing.T, ed *impl.RedactionTrack, clip impl.ClipID, rect impl.Rect, start, end time.Time) impl.TrackID {
	t.Helper()
	id, err := ed.CreateTrack(clip, rect, start, end)
	if err != nil {
		t.Fatalf("CreateTrack(%s) failed: %v", clip, err)
	}
	return id
}

func addKeyframeOK(t *testing.T, ed *impl.RedactionTrack, track impl.TrackID, at time.Time, rect impl.Rect) {
	t.Helper()
	if err := ed.AddKeyframe(track, at, rect); err != nil {
		t.Fatalf("AddKeyframe(%s, %v) failed: %v", track, at, err)
	}
}

func frameAtOK(t *testing.T, ed *impl.RedactionTrack, track impl.TrackID, at time.Time) impl.Region {
	t.Helper()
	region, visible, err := ed.FrameAt(track, at)
	if err != nil {
		t.Fatalf("FrameAt(%s, %v) failed: %v", track, at, err)
	}
	if !visible {
		t.Fatalf("FrameAt(%s, %v) not visible", track, at)
	}
	return region
}

func TestCreateTrackValidatesInput(t *testing.T) {
	ed := impl.NewRedactionTrack()
	full := impl.Rect{X: 0, Y: 0, W: 20, H: 20}

	if _, err := ed.CreateTrack("", full, redactionAt(0), redactionAt(1000)); !errors.Is(err, impl.ErrInvalidClip) {
		t.Fatalf("blank clip error = %v, want ErrInvalidClip", err)
	}
	if _, err := ed.CreateTrack("clip-a", impl.Rect{X: 0, Y: 0, W: 0, H: 20}, redactionAt(0), redactionAt(1000)); !errors.Is(err, impl.ErrInvalidRect) {
		t.Fatalf("zero width error = %v, want ErrInvalidRect", err)
	}
	if _, err := ed.CreateTrack("clip-a", full, redactionAt(1000), redactionAt(1000)); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("empty window error = %v, want ErrInvalidWindow", err)
	}

	first := createTrackOK(t, ed, "clip-a", full, redactionAt(0), redactionAt(2000))
	second := createTrackOK(t, ed, "clip-a", full, redactionAt(0), redactionAt(2000))
	if first != "track-1" || second != "track-2" {
		t.Fatalf("track ids = %q,%q, want track-1,track-2", first, second)
	}
	if _, _, err := ed.FrameAt("track-9", redactionAt(0)); !errors.Is(err, impl.ErrUnknownTrack) {
		t.Fatalf("FrameAt unknown error = %v, want ErrUnknownTrack", err)
	}
}

func TestTrackLimitEnforced(t *testing.T) {
	ed := impl.NewRedactionTrack()
	rect := impl.Rect{X: 0, Y: 0, W: 10, H: 10}
	for i := 0; i < impl.MaxTracks; i++ {
		if _, err := ed.CreateTrack("clip-a", rect, redactionAt(0), redactionAt(1000)); err != nil {
			t.Fatalf("CreateTrack #%d failed: %v", i, err)
		}
	}
	if _, err := ed.CreateTrack("clip-a", rect, redactionAt(0), redactionAt(1000)); !errors.Is(err, impl.ErrTrackLimit) {
		t.Fatalf("CreateTrack over limit error = %v, want ErrTrackLimit", err)
	}
	if got := ed.Stats().Tracks; got != impl.MaxTracks {
		t.Fatalf("tracks = %d, want %d", got, impl.MaxTracks)
	}
}

func TestFrameAtInterpolatesBetweenKeyframes(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(2000))
	addKeyframeOK(t, ed, track, redactionAt(1000), impl.Rect{X: 100, Y: 20, W: 10, H: 10})

	requireRect(t, frameAtOK(t, ed, track, redactionAt(0)).Rect, impl.Rect{X: 0, Y: 0, W: 10, H: 10}, "start")
	requireRect(t, frameAtOK(t, ed, track, redactionAt(1000)).Rect, impl.Rect{X: 100, Y: 20, W: 10, H: 10}, "keyframe")
	requireRect(t, frameAtOK(t, ed, track, redactionAt(500)).Rect, impl.Rect{X: 50, Y: 10, W: 10, H: 10}, "midpoint")
}

func TestFrameAtOutsideRangeNotVisible(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(1000))

	for _, moment := range []time.Time{redactionAt(-1), redactionAt(1001)} {
		region, visible, err := ed.FrameAt(track, moment)
		if err != nil {
			t.Fatalf("FrameAt(%v) failed: %v", moment, err)
		}
		if visible {
			t.Fatalf("FrameAt(%v) visible, want hidden outside the window", moment)
		}
		if region.Visible {
			t.Fatalf("FrameAt(%v) region visible, want false", moment)
		}
	}
	if _, visible, err := ed.FrameAt(track, redactionAt(0)); err != nil || !visible {
		t.Fatalf("FrameAt(start) = visible %v, err %v, want visible", visible, err)
	}
}

func TestAddKeyframeRequiresIncreasingTime(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(1000))

	if err := ed.AddKeyframe(track, redactionAt(0), impl.Rect{X: 1, Y: 1, W: 5, H: 5}); !errors.Is(err, impl.ErrKeyframeOrder) {
		t.Fatalf("equal time error = %v, want ErrKeyframeOrder", err)
	}
	if err := ed.AddKeyframe(track, redactionAt(2000), impl.Rect{X: 1, Y: 1, W: 5, H: 5}); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("past window error = %v, want ErrOutOfRange", err)
	}
	if err := ed.AddKeyframe(track, redactionAt(500), impl.Rect{X: 1, Y: 1, W: -5, H: 5}); !errors.Is(err, impl.ErrInvalidRect) {
		t.Fatalf("bad rect error = %v, want ErrInvalidRect", err)
	}
	addKeyframeOK(t, ed, track, redactionAt(500), impl.Rect{X: 5, Y: 5, W: 5, H: 5})
	if got := ed.Stats().Keyframes; got != 2 {
		t.Fatalf("keyframes = %d, want 2", got)
	}
}

func TestKeyframeLimitEnforced(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(100000))
	for i := 1; i < impl.MaxKeyframes; i++ {
		addKeyframeOK(t, ed, track, redactionAt(i), impl.Rect{X: 1, Y: 1, W: 10, H: 10})
	}
	if err := ed.AddKeyframe(track, redactionAt(impl.MaxKeyframes), impl.Rect{X: 1, Y: 1, W: 10, H: 10}); !errors.Is(err, impl.ErrKeyframeLimit) {
		t.Fatalf("AddKeyframe over limit error = %v, want ErrKeyframeLimit", err)
	}
}

func TestMoveKeyframeChangesGeometry(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(2000))
	addKeyframeOK(t, ed, track, redactionAt(1000), impl.Rect{X: 100, Y: 100, W: 10, H: 10})

	if err := ed.MoveKeyframe(track, 0, impl.Rect{X: 30, Y: 40, W: 20, H: 20}); err != nil {
		t.Fatalf("MoveKeyframe failed: %v", err)
	}
	requireRect(t, frameAtOK(t, ed, track, redactionAt(0)).Rect, impl.Rect{X: 30, Y: 40, W: 20, H: 20}, "moved")
	for _, idx := range []int{-1, 9} {
		if err := ed.MoveKeyframe(track, idx, impl.Rect{X: 1, Y: 1, W: 5, H: 5}); !errors.Is(err, impl.ErrBadIndex) {
			t.Fatalf("MoveKeyframe(%d) error = %v, want ErrBadIndex", idx, err)
		}
	}
	if err := ed.MoveKeyframe(track, 0, impl.Rect{X: 1, Y: 1, W: 5, H: 0}); !errors.Is(err, impl.ErrInvalidRect) {
		t.Fatalf("MoveKeyframe bad rect error = %v, want ErrInvalidRect", err)
	}
}

func TestRemoveKeyframeRejectedForLastOne(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(2000))

	if err := ed.RemoveKeyframe(track, 0); !errors.Is(err, impl.ErrLastKeyframe) {
		t.Fatalf("remove only keyframe error = %v, want ErrLastKeyframe", err)
	}
	addKeyframeOK(t, ed, track, redactionAt(1000), impl.Rect{X: 100, Y: 100, W: 10, H: 10})
	if err := ed.RemoveKeyframe(track, 0); err != nil {
		t.Fatalf("RemoveKeyframe(0) failed: %v", err)
	}
	frames, err := ed.Keyframes(track)
	if err != nil {
		t.Fatalf("Keyframes failed: %v", err)
	}
	if len(frames) != 1 || !frames[0].At.Equal(redactionAt(1000)) {
		t.Fatalf("keyframes after removal = %+v, want one at %v", frames, redactionAt(1000))
	}
	if err := ed.RemoveKeyframe(track, 1); !errors.Is(err, impl.ErrBadIndex) {
		t.Fatalf("RemoveKeyframe(1) error = %v, want ErrBadIndex", err)
	}
}

func TestSetBlurValidatesRange(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(1000))

	for _, radius := range []float64{0, -2, impl.MaxBlurRadius + 1} {
		if err := ed.SetBlur(track, radius); !errors.Is(err, impl.ErrInvalidBlur) {
			t.Fatalf("SetBlur(%v) error = %v, want ErrInvalidBlur", radius, err)
		}
	}
	if err := ed.SetBlur(track, 12); err != nil {
		t.Fatalf("SetBlur(12) failed: %v", err)
	}
	if got := frameAtOK(t, ed, track, redactionAt(0)).BlurRadius; !closeTo(got, 12) {
		t.Fatalf("blur radius = %v, want 12", got)
	}
	if err := ed.SetBlur("track-9", 4); !errors.Is(err, impl.ErrUnknownTrack) {
		t.Fatalf("SetBlur unknown error = %v, want ErrUnknownTrack", err)
	}
}

func TestRenderRejectsForeignClipAndOutOfRange(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 10, Y: 10, W: 20, H: 20}, redactionAt(0), redactionAt(1000))

	if _, err := ed.Render(track, impl.Frame{Clip: "clip-b", At: redactionAt(0)}); !errors.Is(err, impl.ErrForeignClip) {
		t.Fatalf("foreign clip error = %v, want ErrForeignClip", err)
	}
	if _, err := ed.Render(track, impl.Frame{Clip: "clip-a", At: redactionAt(1500)}); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("out of range error = %v, want ErrOutOfRange", err)
	}
	out, err := ed.Render(track, impl.Frame{Clip: "clip-a", At: redactionAt(500), Width: 1920, Height: 1080})
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if !out.Blurred || !out.Region.Visible {
		t.Fatalf("rendered frame = %+v, want blurred visible region", out)
	}
	requireRect(t, out.Region.Rect, impl.Rect{X: 10, Y: 10, W: 20, H: 20}, "rendered")
	if got := ed.Stats().Renders; got != 1 {
		t.Fatalf("renders = %d, want 1", got)
	}
}

func TestRenderClipUnionsOverlappingTracks(t *testing.T) {
	ed := impl.NewRedactionTrack()
	first := createTrackOK(t, ed, "clip-a", impl.Rect{X: 10, Y: 10, W: 20, H: 20}, redactionAt(0), redactionAt(1000))
	second := createTrackOK(t, ed, "clip-a", impl.Rect{X: 20, Y: 20, W: 20, H: 20}, redactionAt(0), redactionAt(1000))
	if err := ed.SetBlur(first, 4); err != nil {
		t.Fatalf("SetBlur(first) failed: %v", err)
	}
	if err := ed.SetBlur(second, 16); err != nil {
		t.Fatalf("SetBlur(second) failed: %v", err)
	}

	out, err := ed.RenderClip("clip-a", impl.Frame{Clip: "clip-a", At: redactionAt(0)})
	if err != nil {
		t.Fatalf("RenderClip failed: %v", err)
	}
	if !out.Blurred {
		t.Fatalf("RenderClip frame not blurred")
	}
	requireRect(t, out.Region.Rect, impl.Rect{X: 10, Y: 10, W: 30, H: 30}, "union")
	if !closeTo(out.Region.BlurRadius, 16) {
		t.Fatalf("union blur radius = %v, want 16 (max, not sum)", out.Region.BlurRadius)
	}
	if _, err := ed.RenderClip("", impl.Frame{}); !errors.Is(err, impl.ErrInvalidClip) {
		t.Fatalf("blank clip error = %v, want ErrInvalidClip", err)
	}
	empty, err := ed.RenderClip("clip-z", impl.Frame{Clip: "clip-z", At: redactionAt(0)})
	if err != nil || empty.Blurred {
		t.Fatalf("clip without tracks = %+v, %v, want unblurred", empty, err)
	}
}

func TestReviewClearedByKeyframeEdit(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(2000))

	if got := ed.Stats(); got.Reviewed != 0 || got.PendingReview != 1 {
		t.Fatalf("fresh stats = %+v, want pending review 1", got)
	}
	if err := ed.Review(track, "alice"); err != nil {
		t.Fatalf("Review failed: %v", err)
	}
	if got := ed.Stats(); got.Reviewed != 1 || got.PendingReview != 0 {
		t.Fatalf("stats after review = %+v, want reviewed 1", got)
	}
	if err := ed.Review(track, "   "); !errors.Is(err, impl.ErrReviewerRequired) {
		t.Fatalf("blank reviewer error = %v, want ErrReviewerRequired", err)
	}
	if err := ed.MoveKeyframe(track, 0, impl.Rect{X: 1, Y: 1, W: 10, H: 10}); err != nil {
		t.Fatalf("MoveKeyframe failed: %v", err)
	}
	if got := ed.Stats(); got.Reviewed != 0 || got.PendingReview != 1 {
		t.Fatalf("stats after edit = %+v, want review cleared", got)
	}
	if err := ed.Review("track-9", "alice"); !errors.Is(err, impl.ErrUnknownTrack) {
		t.Fatalf("Review unknown error = %v, want ErrUnknownTrack", err)
	}
}

func TestOcclusionValidationAndCap(t *testing.T) {
	ed := impl.NewRedactionTrack()
	track := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(100000))

	if err := ed.MarkOcclusion("track-9", redactionAt(0), redactionAt(10)); !errors.Is(err, impl.ErrUnknownTrack) {
		t.Fatalf("unknown track error = %v, want ErrUnknownTrack", err)
	}
	if err := ed.MarkOcclusion(track, redactionAt(10), redactionAt(10)); !errors.Is(err, impl.ErrInvalidOcclusion) {
		t.Fatalf("empty occlusion error = %v, want ErrInvalidOcclusion", err)
	}
	if err := ed.MarkOcclusion(track, redactionAt(-5), redactionAt(10)); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("early occlusion error = %v, want ErrOutOfRange", err)
	}
	if err := ed.MarkOcclusion(track, redactionAt(0), redactionAt(100001)); !errors.Is(err, impl.ErrOutOfRange) {
		t.Fatalf("late occlusion error = %v, want ErrOutOfRange", err)
	}
	for i := 0; i < impl.MaxOcclusions; i++ {
		if err := ed.MarkOcclusion(track, redactionAt(i*10), redactionAt(i*10+5)); err != nil {
			t.Fatalf("MarkOcclusion #%d failed: %v", i, err)
		}
	}
	if got := ed.Stats().Occlusions; got != impl.MaxOcclusions {
		t.Fatalf("occlusions = %d, want %d", got, impl.MaxOcclusions)
	}
	if err := ed.MarkOcclusion(track, redactionAt(900), redactionAt(950)); !errors.Is(err, impl.ErrOcclusionLimit) {
		t.Fatalf("occlusion over limit error = %v, want ErrOcclusionLimit", err)
	}
}

func TestSnapshotRestoreKeepsTrackState(t *testing.T) {
	ed := impl.NewRedactionTrack()
	first := createTrackOK(t, ed, "clip-a", impl.Rect{X: 0, Y: 0, W: 10, H: 10}, redactionAt(0), redactionAt(2000))
	addKeyframeOK(t, ed, first, redactionAt(1000), impl.Rect{X: 100, Y: 40, W: 10, H: 10})
	second := createTrackOK(t, ed, "clip-b", impl.Rect{X: 5, Y: 5, W: 50, H: 50}, redactionAt(0), redactionAt(2000))
	if err := ed.SetBlur(second, 20); err != nil {
		t.Fatalf("SetBlur failed: %v", err)
	}
	if err := ed.Review(first, "bob"); err != nil {
		t.Fatalf("Review failed: %v", err)
	}
	if err := ed.MarkOcclusion(second, redactionAt(100), redactionAt(200)); err != nil {
		t.Fatalf("MarkOcclusion failed: %v", err)
	}

	payload, err := ed.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewRedactionTrack()
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	requireRect(t, frameAtOK(t, restored, first, redactionAt(500)).Rect, impl.Rect{X: 50, Y: 20, W: 10, H: 10}, "restored midpoint")
	if got := frameAtOK(t, restored, second, redactionAt(500)).BlurRadius; !closeTo(got, 20) {
		t.Fatalf("restored blur = %v, want 20", got)
	}
	stats := restored.Stats()
	if stats.Tracks != 2 || stats.Keyframes != 3 || stats.Occlusions != 1 || stats.Reviewed != 1 || stats.PendingReview != 1 {
		t.Fatalf("restored stats = %+v, want tracks=2 keyframes=3 occlusions=1 reviewed=1 pending=1", stats)
	}
	if err := restored.MoveKeyframe(first, 0, impl.Rect{X: 1, Y: 1, W: 10, H: 10}); err != nil {
		t.Fatalf("MoveKeyframe after Restore failed: %v", err)
	}
	if got := restored.Stats().Reviewed; got != 0 {
		t.Fatalf("reviewed after edit = %d, want 0", got)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	ed := impl.NewRedactionTrack()

	if err := ed.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := ed.Stats().Tracks; got != 0 {
		t.Fatalf("tracks after failed Restore = %d, want 0", got)
	}
}
