package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch53-go-game-render-03"
)

func newPlanner(cfg impl.PlannerLimits) *impl.MotionBlurPlanner {
	return impl.NewMotionBlurPlanner(cfg)
}

func preparedPlanner(t *testing.T, cfg impl.PlannerLimits) *impl.MotionBlurPlanner {
	t.Helper()
	p := newPlanner(cfg)
	if err := p.SetViewport(640, 360); err != nil {
		t.Fatalf("SetViewport failed: %v", err)
	}
	if err := p.SetShutter(impl.DefaultShutterAngle); err != nil {
		t.Fatalf("SetShutter failed: %v", err)
	}
	if err := p.SetCamera(impl.Camera{ID: 0}); err != nil {
		t.Fatalf("SetCamera failed: %v", err)
	}
	return p
}

func screenVelocity(objectID string, x, y float64) impl.Velocity {
	return impl.Velocity{
		ObjectID: objectID,
		Kind:     impl.VelocityObject,
		Layer:    impl.LayerOpaque,
		Screen:   impl.Vec2{X: x, Y: y},
		Frame:    1,
	}
}

func TestNewPlannerAppliesDefaults(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	lim := p.Limits()
	if lim.MaxRadius != impl.DefaultMaxRadius || lim.TileWidth != impl.DefaultTileWidth || lim.TileHeight != impl.DefaultTileHeight {
		t.Fatalf("limits = %+v, want radius %v and %dx%d tiles", lim, impl.DefaultMaxRadius, impl.DefaultTileWidth, impl.DefaultTileHeight)
	}
	if lim.MaxSamplesPerTile != impl.DefaultMaxSamplesPerTile || lim.MaxSamplesPerFrame != impl.DefaultMaxSamplesPerFrame {
		t.Fatalf("sample limits = %+v, want %d per tile and %d per frame", lim, impl.DefaultMaxSamplesPerTile, impl.DefaultMaxSamplesPerFrame)
	}
	if p.ShutterAngle() != impl.DefaultShutterAngle {
		t.Fatalf("shutter angle = %v, want %v", p.ShutterAngle(), impl.DefaultShutterAngle)
	}
	if p.TileCount() != 0 {
		t.Fatalf("tile count before viewport = %d, want 0", p.TileCount())
	}
	if got := p.ExcludedLayers(); len(got) != 0 {
		t.Fatalf("excluded layers = %v, want none", got)
	}
	if b := p.FrameBudget(); b.Submissions != 0 || b.PreparedFrame != 0 || b.Tiles != 0 || b.TotalSamples != 0 {
		t.Fatalf("fresh budget = %+v, want all zero", b)
	}
}

func TestSetShutterRejectsOutOfRange(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	for _, angle := range []float64{0, -5, 361, math.NaN()} {
		if err := p.SetShutter(angle); !errors.Is(err, impl.ErrInvalidShutter) {
			t.Fatalf("SetShutter(%v) error = %v, want ErrInvalidShutter", angle, err)
		}
	}
	if err := p.SetShutter(360); err != nil {
		t.Fatalf("SetShutter(360) failed: %v", err)
	}
	if p.ShutterAngle() != 360 {
		t.Fatalf("shutter angle = %v, want 360", p.ShutterAngle())
	}
}

func TestSetViewportValidatesSize(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	if err := p.SetViewport(0, 360); !errors.Is(err, impl.ErrInvalidViewport) {
		t.Fatalf("zero width error = %v, want ErrInvalidViewport", err)
	}
	if err := p.SetViewport(640, -1); !errors.Is(err, impl.ErrInvalidViewport) {
		t.Fatalf("negative height error = %v, want ErrInvalidViewport", err)
	}
	if err := p.SetViewport(640, 360); err != nil {
		t.Fatalf("valid viewport rejected: %v", err)
	}
	if p.TileCount() != 920 {
		t.Fatalf("tile count = %d, want 920", p.TileCount())
	}
	if err := p.SetViewport(1920, 1080); !errors.Is(err, impl.ErrTileCap) {
		t.Fatalf("oversized viewport error = %v, want ErrTileCap", err)
	}
	if p.TileCount() != 920 {
		t.Fatalf("tile count after rejected viewport = %d, want 920", p.TileCount())
	}
}

func TestCameraValidation(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	if err := p.SetCamera(impl.Camera{ID: -1}); !errors.Is(err, impl.ErrInvalidCamera) {
		t.Fatalf("negative camera id error = %v, want ErrInvalidCamera", err)
	}
	if err := p.SetCamera(impl.Camera{ID: 0}); err != nil {
		t.Fatalf("valid camera rejected: %v", err)
	}
	if err := p.CutCamera(3); !errors.Is(err, impl.ErrInvalidCamera) {
		t.Fatalf("cut of unknown camera error = %v, want ErrInvalidCamera", err)
	}
	if err := p.CutCamera(0); err != nil {
		t.Fatalf("cut of current camera failed: %v", err)
	}
}

func TestSubmitVelocityValidatesObjectAndLayer(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})

	if err := p.SubmitVelocity(screenVelocity("", 1, 0)); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("empty object error = %v, want ErrInvalidObject", err)
	}
	v := screenVelocity("crate-1", 1, 0)
	v.Layer = "lava"
	if err := p.SubmitVelocity(v); !errors.Is(err, impl.ErrUnknownLayer) {
		t.Fatalf("unknown layer error = %v, want ErrUnknownLayer", err)
	}

	if err := p.SubmitVelocity(screenVelocity("crate-1", 4, 0)); err != nil {
		t.Fatalf("valid velocity rejected: %v", err)
	}
	got, ok := p.Query("crate-1")
	if !ok {
		t.Fatalf("submitted velocity missing")
	}
	if got.Screen.X != 4 || got.Layer != impl.LayerOpaque {
		t.Fatalf("stored velocity = %+v, want screen x 4 on the opaque layer", got)
	}
}

func TestSubmitVelocityRejectsNonFinite(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})

	bad := []impl.Vec2{
		{X: math.Inf(1), Y: 0},
		{X: 0, Y: math.Inf(-1)},
		{X: math.NaN(), Y: 0},
	}
	for _, screen := range bad {
		v := screenVelocity("crate-1", screen.X, screen.Y)
		if err := p.SubmitVelocity(v); !errors.Is(err, impl.ErrInvalidVelocity) {
			t.Fatalf("SubmitVelocity(%+v) error = %v, want ErrInvalidVelocity", screen, err)
		}
	}
}

func TestExcludeLayerBlocksSubmission(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})

	if err := p.ExcludeLayer(impl.LayerSky); err != nil {
		t.Fatalf("ExcludeLayer(sky) failed: %v", err)
	}
	got := p.ExcludedLayers()
	if len(got) != 1 || got[0] != impl.LayerSky {
		t.Fatalf("excluded layers = %v, want [sky]", got)
	}

	v := screenVelocity("cloud-1", 1, 0)
	v.Layer = impl.LayerSky
	if err := p.SubmitVelocity(v); !errors.Is(err, impl.ErrLayerExcluded) {
		t.Fatalf("sky submission error = %v, want ErrLayerExcluded", err)
	}

	if err := p.ExcludeLayer("lava"); !errors.Is(err, impl.ErrUnknownLayer) {
		t.Fatalf("unknown exclude error = %v, want ErrUnknownLayer", err)
	}
	if len(p.ExcludedLayers()) != 1 {
		t.Fatalf("excluded layers changed after rejected exclude")
	}
}

func TestQualityTiersAndCap(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})
	lim := p.Limits()

	if got, err := p.Quality(0); err != nil || got != 1 {
		t.Fatalf("Quality(0) = %d, %v, want 1 sample", got, err)
	}
	if got, err := p.Quality(lim.MaxRadius); err != nil || got != lim.MaxSamplesPerTile {
		t.Fatalf("Quality(max radius) = %d, %v, want %d samples", got, err, lim.MaxSamplesPerTile)
	}
	if got, err := p.Quality(1); err != nil || got < 1 || got > lim.MaxSamplesPerTile {
		t.Fatalf("Quality(1) = %d, %v, want between 1 and %d", got, err, lim.MaxSamplesPerTile)
	}
	if _, err := p.Quality(-1); !errors.Is(err, impl.ErrInvalidRadius) {
		t.Fatalf("negative radius error = %v, want ErrInvalidRadius", err)
	}
	if _, err := p.Quality(math.NaN()); !errors.Is(err, impl.ErrInvalidRadius) {
		t.Fatalf("NaN radius error = %v, want ErrInvalidRadius", err)
	}
}

func TestTileMaxReturnsEveryTile(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})

	tiles, err := p.TileMax(1)
	if err != nil {
		t.Fatalf("TileMax failed: %v", err)
	}
	if len(tiles) != p.TileCount() {
		t.Fatalf("tiles = %d, want %d", len(tiles), p.TileCount())
	}
	for _, tile := range tiles {
		if tile.MaxRadius != 0 {
			t.Fatalf("tile %d/%d radius = %v, want 0", tile.X, tile.Y, tile.MaxRadius)
		}
		if tile.Tier != 0 || tile.Samples != 1 {
			t.Fatalf("tile %d/%d tier=%d samples=%d, want tier 0 with 1 sample", tile.X, tile.Y, tile.Tier, tile.Samples)
		}
	}
}

func TestTileMaxClampsRadius(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})
	if err := p.SubmitVelocity(screenVelocity("crate-1", 1000, 0)); err != nil {
		t.Fatalf("SubmitVelocity failed: %v", err)
	}

	tiles, err := p.TileMax(1)
	if err != nil {
		t.Fatalf("TileMax failed: %v", err)
	}
	maxRadius := 0.0
	for _, tile := range tiles {
		if tile.MaxRadius > p.Limits().MaxRadius {
			t.Fatalf("tile radius = %v, want at most %v", tile.MaxRadius, p.Limits().MaxRadius)
		}
		if tile.MaxRadius > maxRadius {
			maxRadius = tile.MaxRadius
		}
	}
	if maxRadius != p.Limits().MaxRadius {
		t.Fatalf("largest tile radius = %v, want clamped to %v", maxRadius, p.Limits().MaxRadius)
	}
}

func TestReconstructRequiresPreparedFrame(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})

	if _, err := p.Reconstruct(1); !errors.Is(err, impl.ErrFrameIncomplete) {
		t.Fatalf("Reconstruct before TileMax error = %v, want ErrFrameIncomplete", err)
	}
	if _, err := p.TileMax(1); err != nil {
		t.Fatalf("TileMax failed: %v", err)
	}
	res, err := p.Reconstruct(1)
	if err != nil {
		t.Fatalf("Reconstruct failed: %v", err)
	}
	if res.ClearFrame {
		t.Fatalf("normal frame reported as a clear frame")
	}
	if len(res.Tiles) != p.TileCount() {
		t.Fatalf("reconstructed tiles = %d, want %d", len(res.Tiles), p.TileCount())
	}
}

func TestReconstructTruncatesToFrameBudget(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{MaxSamplesPerFrame: 4})
	for i := 0; i < 10; i++ {
		id := string(rune('a' + i))
		if err := p.SubmitVelocity(screenVelocity("obj-"+id, float64(i*32+8), 8)); err != nil {
			t.Fatalf("SubmitVelocity failed: %v", err)
		}
	}
	if _, err := p.TileMax(1); err != nil {
		t.Fatalf("TileMax failed: %v", err)
	}

	res, err := p.Reconstruct(1)
	if err != nil {
		t.Fatalf("Reconstruct failed for an over-budget frame: %v", err)
	}
	if res.TotalSamples != p.Limits().MaxSamplesPerFrame {
		t.Fatalf("total samples = %d, want truncated to %d", res.TotalSamples, p.Limits().MaxSamplesPerFrame)
	}
	if res.ClearFrame {
		t.Fatalf("over-budget frame dropped instead of truncated")
	}
}

func TestFrameBudgetReportsSubmissions(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})
	if err := p.SubmitVelocity(screenVelocity("obj-a", 4, 0)); err != nil {
		t.Fatalf("SubmitVelocity failed: %v", err)
	}
	if err := p.SubmitVelocity(screenVelocity("obj-b", 40, 0)); err != nil {
		t.Fatalf("SubmitVelocity failed: %v", err)
	}

	b := p.FrameBudget()
	if b.Submissions != 2 || b.PreparedFrame != 0 || b.Tiles != 0 || b.TotalSamples != 0 {
		t.Fatalf("budget after submissions = %+v, want 2 submissions and no prepared frame", b)
	}

	if _, err := p.TileMax(1); err != nil {
		t.Fatalf("TileMax failed: %v", err)
	}
	b = p.FrameBudget()
	if b.PreparedFrame != 1 || b.Tiles != p.TileCount() || b.TotalSamples <= 0 {
		t.Fatalf("budget after prepare = %+v, want frame 1 with %d tiles and positive samples", b, p.TileCount())
	}
}

func TestSnapshotRestorePreservesSettings(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})
	if err := p.SetShutter(90); err != nil {
		t.Fatalf("SetShutter failed: %v", err)
	}
	if err := p.ExcludeLayer(impl.LayerSky); err != nil {
		t.Fatalf("ExcludeLayer failed: %v", err)
	}

	snap, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}

	restored := newPlanner(impl.PlannerLimits{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.ShutterAngle() != 90 {
		t.Fatalf("restored shutter = %v, want 90", restored.ShutterAngle())
	}
	if got := restored.ExcludedLayers(); len(got) != 1 || got[0] != impl.LayerSky {
		t.Fatalf("restored excluded layers = %v, want [sky]", got)
	}
	if restored.TileCount() != p.TileCount() {
		t.Fatalf("restored tile count = %d, want %d", restored.TileCount(), p.TileCount())
	}

	if err := restored.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	if restored.ShutterAngle() != 90 {
		t.Fatalf("shutter changed after failed restore: %v", restored.ShutterAngle())
	}
}

func TestReconstructRejectsStaleFrame(t *testing.T) {
	p := preparedPlanner(t, impl.PlannerLimits{})
	if _, err := p.TileMax(1); err != nil {
		t.Fatalf("TileMax failed: %v", err)
	}

	if _, err := p.Reconstruct(2); !errors.Is(err, impl.ErrFrameIncomplete) {
		t.Fatalf("Reconstruct of unprepared frame error = %v, want ErrFrameIncomplete", err)
	}
	if _, err := p.Reconstruct(1); err != nil {
		t.Fatalf("Reconstruct of prepared frame failed: %v", err)
	}
}
