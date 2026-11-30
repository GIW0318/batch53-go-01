package task

import (
	"errors"
	"math"
	"testing"
	"time"

	impl "gsb/batch53-go-game-av2-04"
)

var lensBase = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func lensProfile(lens string, zoom float64) impl.LensProfile {
	return impl.LensProfile{
		Lens:    lens,
		Zoom:    zoom,
		FocalX:  64,
		FocalY:  64,
		CenterX: 32,
		CenterY: 32,
		Width:   64,
		Height:  64,
	}
}

func addProfileOK(t *testing.T, d *impl.DistortionMapper, profile impl.LensProfile) impl.ProfileID {
	t.Helper()
	before := d.MapStats().Profiles
	if err := d.AddProfile(profile); err != nil {
		t.Fatalf("AddProfile(%s@%v) failed: %v", profile.Lens, profile.Zoom, err)
	}
	return impl.ProfileID(before + 1)
}

func selectOK(t *testing.T, d *impl.DistortionMapper, lens string, zoom float64) impl.ProfileID {
	t.Helper()
	id, err := d.SelectProfile(lens, zoom)
	if err != nil {
		t.Fatalf("SelectProfile(%s,%v) failed: %v", lens, zoom, err)
	}
	return id
}

func buildMapOK(t *testing.T, d *impl.DistortionMapper, profile impl.ProfileID) impl.WarpMap {
	t.Helper()
	m, err := d.BuildMap(profile)
	if err != nil {
		t.Fatalf("BuildMap(%d) failed: %v", profile, err)
	}
	return m
}

func TestAddProfileValidatesFields(t *testing.T) {
	d := impl.NewDistortionMapper()

	cases := []struct {
		reason string
		mutate func(*impl.LensProfile)
	}{
		{"empty lens", func(p *impl.LensProfile) { p.Lens = "  " }},
		{"zero zoom", func(p *impl.LensProfile) { p.Zoom = 0 }},
		{"zero focal", func(p *impl.LensProfile) { p.FocalX = 0 }},
		{"coefficient range", func(p *impl.LensProfile) { p.K1 = 1.5 }},
		{"tiny frame", func(p *impl.LensProfile) { p.Width = 0 }},
	}
	for _, tc := range cases {
		profile := lensProfile("35mm", 1)
		tc.mutate(&profile)
		if err := d.AddProfile(profile); !errors.Is(err, impl.ErrInvalidProfile) {
			t.Fatalf("%s: AddProfile error = %v, want ErrInvalidProfile", tc.reason, err)
		}
	}

	if err := d.AddProfile(lensProfile("35mm", 1)); err != nil {
		t.Fatalf("AddProfile(valid) failed: %v", err)
	}
	if got := d.MapStats().Profiles; got != 1 {
		t.Fatalf("profiles = %d, want 1", got)
	}
}

func TestAddProfileRejectsDuplicateAndLimit(t *testing.T) {
	d := impl.NewDistortionMapper()
	if err := d.AddProfile(lensProfile("85mm", 1)); err != nil {
		t.Fatalf("first AddProfile failed: %v", err)
	}
	if err := d.AddProfile(lensProfile("85mm", 1)); !errors.Is(err, impl.ErrDuplicateProfile) {
		t.Fatalf("duplicate AddProfile error = %v, want ErrDuplicateProfile", err)
	}
	for i := 2; i <= impl.MaxProfiles; i++ {
		profile := lensProfile("85mm", float64(i))
		if err := d.AddProfile(profile); err != nil {
			t.Fatalf("AddProfile #%d failed: %v", i, err)
		}
	}
	if err := d.AddProfile(lensProfile("85mm", 99)); !errors.Is(err, impl.ErrProfileLimit) {
		t.Fatalf("AddProfile over limit error = %v, want ErrProfileLimit", err)
	}
	if got := d.MapStats().Profiles; got != impl.MaxProfiles {
		t.Fatalf("profiles = %d, want %d", got, impl.MaxProfiles)
	}
}

func TestSelectProfileExactMatch(t *testing.T) {
	d := impl.NewDistortionMapper()
	first := addProfileOK(t, d, lensProfile("35mm", 1))
	second := addProfileOK(t, d, lensProfile("35mm", 2))
	third := addProfileOK(t, d, lensProfile("35mm", 4))

	if got := selectOK(t, d, "35mm", 2); got != second {
		t.Fatalf("SelectProfile(2) = %d, want %d", got, second)
	}
	if id, ok := d.ActiveProfile(); !ok || id != second {
		t.Fatalf("ActiveProfile = %d,%v, want %d,true", id, ok, second)
	}
	if got := selectOK(t, d, "35mm", 5); got != third {
		t.Fatalf("SelectProfile(5) = %d, want highest step %d", got, third)
	}
	if got := selectOK(t, d, "35mm", 1); got != first {
		t.Fatalf("SelectProfile(1) = %d, want %d", got, first)
	}
	if _, err := d.SelectProfile("", 2); !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("blank lens error = %v, want ErrInvalidProfile", err)
	}
	if _, err := d.SelectProfile("35mm", 0); !errors.Is(err, impl.ErrInvalidZoom) {
		t.Fatalf("zero zoom error = %v, want ErrInvalidZoom", err)
	}
	if _, err := d.SelectProfile("50mm", 2); !errors.Is(err, impl.ErrNoProfile) {
		t.Fatalf("unknown lens error = %v, want ErrNoProfile", err)
	}
}

func TestSelectProfileBelowLowestRejected(t *testing.T) {
	d := impl.NewDistortionMapper()
	addProfileOK(t, d, lensProfile("35mm", 2))

	if _, err := d.SelectProfile("35mm", 1); !errors.Is(err, impl.ErrNoProfile) {
		t.Fatalf("SelectProfile below lowest error = %v, want ErrNoProfile", err)
	}
	if id, ok := d.ActiveProfile(); ok {
		t.Fatalf("ActiveProfile = %d after failed selection, want none", id)
	}
}

func TestSelectProfileRejectsExpired(t *testing.T) {
	d := impl.NewDistortionMapper()
	d.SetNow(lensBase.Add(time.Hour))

	expired := lensProfile("35mm", 1)
	expired.ExpiresAt = lensBase
	addProfileOK(t, d, expired)
	if _, err := d.SelectProfile("35mm", 1); !errors.Is(err, impl.ErrProfileExpired) {
		t.Fatalf("expired profile error = %v, want ErrProfileExpired", err)
	}

	fresh := lensProfile("35mm", 2)
	addProfileOK(t, d, fresh)
	if got, err := d.SelectProfile("35mm", 2); err != nil || got != 2 {
		t.Fatalf("fresh profile selection = %d, %v, want 2", got, err)
	}
}

func TestSetOutputAndCropModeValidate(t *testing.T) {
	d := impl.NewDistortionMapper()
	if err := d.SetOutput(impl.Size{Width: 0, Height: 64}); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("zero width error = %v, want ErrInvalidSize", err)
	}
	if err := d.SetOutput(impl.Size{Width: 64, Height: impl.MinOutputSize - 1}); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("short height error = %v, want ErrInvalidSize", err)
	}
	if err := d.SetOutput(impl.Size{Width: impl.MaxOutputSize + 1, Height: 64}); !errors.Is(err, impl.ErrInvalidSize) {
		t.Fatalf("huge width error = %v, want ErrInvalidSize", err)
	}
	if err := d.SetOutput(impl.Size{Width: 64, Height: 64}); err != nil {
		t.Fatalf("SetOutput(64x64) failed: %v", err)
	}
	if err := d.SetCropMode(impl.CropMode(9)); !errors.Is(err, impl.ErrInvalidCropMode) {
		t.Fatalf("bad crop mode error = %v, want ErrInvalidCropMode", err)
	}
	if err := d.SetCropMode(impl.CropScale); err != nil {
		t.Fatalf("SetCropMode(CropScale) failed: %v", err)
	}

	id := addProfileOK(t, d, lensProfile("35mm", 1))
	buildMapOK(t, d, id)
	if got := d.MapStats().Maps; got != 1 {
		t.Fatalf("maps = %d, want 1", got)
	}
	if err := d.SetOutput(impl.Size{Width: 32, Height: 32}); err != nil {
		t.Fatalf("SetOutput(32x32) failed: %v", err)
	}
	if got := d.MapStats().Maps; got != 0 {
		t.Fatalf("maps after output change = %d, want 0", got)
	}
}

func TestBuildMapDimensionsAndCache(t *testing.T) {
	d := impl.NewDistortionMapper()
	if _, err := d.BuildMap(1); !errors.Is(err, impl.ErrUnknownProfile) {
		t.Fatalf("BuildMap without profiles error = %v, want ErrUnknownProfile", err)
	}
	id := addProfileOK(t, d, lensProfile("35mm", 1))
	if err := d.SetOutput(impl.Size{Width: 64, Height: 64}); err != nil {
		t.Fatalf("SetOutput failed: %v", err)
	}

	first := buildMapOK(t, d, id)
	if first.Width != 64 || first.Height != 64 {
		t.Fatalf("map size = %dx%d, want 64x64", first.Width, first.Height)
	}
	if len(first.SourceX) != 4096 || len(first.SourceY) != 4096 || len(first.Valid) != 4096 {
		t.Fatalf("map vectors = %d/%d/%d, want 4096 each", len(first.SourceX), len(first.SourceY), len(first.Valid))
	}
	buildMapOK(t, d, id)
	stats := d.MapStats()
	if stats.Builds != 1 || stats.CacheHits != 1 || stats.Maps != 1 {
		t.Fatalf("stats after cached build = %+v, want builds=1 hits=1 maps=1", stats)
	}
	if _, err := d.BuildMap(impl.ProfileID(99)); !errors.Is(err, impl.ErrUnknownProfile) {
		t.Fatalf("BuildMap unknown error = %v, want ErrUnknownProfile", err)
	}
}

func TestCacheLimitEvictsOldest(t *testing.T) {
	d := impl.NewDistortionMapper()
	for _, n := range []int{0, -3, impl.MaxCacheLimit + 1} {
		if err := d.SetCacheLimit(n); !errors.Is(err, impl.ErrInvalidCacheLimit) {
			t.Fatalf("SetCacheLimit(%d) error = %v, want ErrInvalidCacheLimit", n, err)
		}
	}
	if err := d.SetCacheLimit(2); err != nil {
		t.Fatalf("SetCacheLimit(2) failed: %v", err)
	}
	if err := d.SetOutput(impl.Size{Width: 64, Height: 64}); err != nil {
		t.Fatalf("SetOutput failed: %v", err)
	}
	for i := 1; i <= 3; i++ {
		id := addProfileOK(t, d, lensProfile("prime", float64(i)))
		buildMapOK(t, d, id)
	}
	stats := d.MapStats()
	if stats.Maps != 2 || stats.Evictions != 1 || stats.Builds != 3 {
		t.Fatalf("stats = %+v, want maps=2 evictions=1 builds=3", stats)
	}
}

func TestApplyIdentityProfileCopiesPixels(t *testing.T) {
	d := impl.NewDistortionMapper()
	profile := impl.LensProfile{
		Lens: "50mm", Zoom: 1,
		FocalX: 64, FocalY: 64, CenterX: 32, CenterY: 32,
		Width: 64, Height: 64,
	}
	addProfileOK(t, d, profile)
	selectOK(t, d, "50mm", 1)
	if err := d.SetOutput(impl.Size{Width: 64, Height: 64}); err != nil {
		t.Fatalf("SetOutput failed: %v", err)
	}

	pixels := make([]float64, 64*64)
	for i := range pixels {
		pixels[i] = float64(i)
	}
	out, err := d.Apply(impl.Frame{Width: 64, Height: 64, Pixels: pixels})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if out.Width != 64 || out.Height != 64 || len(out.Pixels) != 4096 {
		t.Fatalf("output frame = %dx%d len %d, want 64x64 len 4096", out.Width, out.Height, len(out.Pixels))
	}
	for _, p := range [][2]int{{0, 0}, {5, 7}, {32, 32}, {63, 63}} {
		x, y := p[0], p[1]
		want := float64(y*64 + x)
		if math.Abs(out.Pixels[y*64+x]-want) > 1e-9 {
			t.Fatalf("pixel (%d,%d) = %v, want %v under an undistorted profile", x, y, out.Pixels[y*64+x], want)
		}
	}
}

func TestApplyRequiresSelectionAndOutput(t *testing.T) {
	d := impl.NewDistortionMapper()
	frame := impl.Frame{Width: 64, Height: 64, Pixels: make([]float64, 4096)}
	if _, err := d.Apply(frame); !errors.Is(err, impl.ErrNoProfileSelected) {
		t.Fatalf("Apply before selection error = %v, want ErrNoProfileSelected", err)
	}

	addProfileOK(t, d, lensProfile("35mm", 1))
	selectOK(t, d, "35mm", 1)
	if _, err := d.Apply(frame); !errors.Is(err, impl.ErrNoOutput) {
		t.Fatalf("Apply without output error = %v, want ErrNoOutput", err)
	}
	if err := d.SetOutput(impl.Size{Width: 64, Height: 64}); err != nil {
		t.Fatalf("SetOutput failed: %v", err)
	}
	if _, err := d.Apply(impl.Frame{Width: 32, Height: 32, Pixels: make([]float64, 1024)}); !errors.Is(err, impl.ErrFrameShape) {
		t.Fatalf("Apply wrong size error = %v, want ErrFrameShape", err)
	}
	if _, err := d.Apply(impl.Frame{Width: 64, Height: 64, Pixels: make([]float64, 10)}); !errors.Is(err, impl.ErrFrameShape) {
		t.Fatalf("Apply short pixels error = %v, want ErrFrameShape", err)
	}
}

func TestApplyFillBlanksOutOfSource(t *testing.T) {
	d := impl.NewDistortionMapper()
	profile := impl.LensProfile{
		Lens: "fisheye", Zoom: 1,
		FocalX: 32, FocalY: 32, CenterX: 32, CenterY: 32,
		K1: 0.9, K2: 0,
		Width: 64, Height: 64,
	}
	id := addProfileOK(t, d, profile)
	selectOK(t, d, "fisheye", 1)
	if err := d.SetOutput(impl.Size{Width: 256, Height: 256}); err != nil {
		t.Fatalf("SetOutput failed: %v", err)
	}
	if err := d.SetCropMode(impl.CropFill); err != nil {
		t.Fatalf("SetCropMode(CropFill) failed: %v", err)
	}

	m := buildMapOK(t, d, id)
	invalid := 0
	for _, ok := range m.Valid {
		if !ok {
			invalid++
		}
	}
	if invalid == 0 {
		t.Fatalf("map has no out of source pixels when the output is larger than the calibrated frame")
	}

	pixels := make([]float64, 64*64)
	for i := range pixels {
		pixels[i] = 1
	}
	out, err := d.Apply(impl.Frame{Width: 64, Height: 64, Pixels: pixels})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if out.Width != 256 || out.Height != 256 || len(out.Pixels) != 256*256 {
		t.Fatalf("filled output = %dx%d len %d, want 256x256", out.Width, out.Height, len(out.Pixels))
	}
	zeros := 0
	for _, v := range out.Pixels {
		if v == 0 {
			zeros++
			continue
		}
		if math.Abs(v-1) > 1e-9 {
			t.Fatalf("filled output pixel = %v, want 0 or 1", v)
		}
	}
	if zeros == 0 {
		t.Fatalf("CropFill output has no black pixels although the map is clipped")
	}
}

func TestUndistortProjectRoundTrip(t *testing.T) {
	d := impl.NewDistortionMapper()
	profile := impl.LensProfile{
		Lens: "35mm", Zoom: 1,
		FocalX: 40, FocalY: 40, CenterX: 32, CenterY: 32,
		K1: -0.15, K2: 0.02,
		Width: 64, Height: 64,
	}
	addProfileOK(t, d, profile)
	if _, err := d.UndistortPoint(impl.Point{X: 10, Y: 10}); !errors.Is(err, impl.ErrNoProfileSelected) {
		t.Fatalf("UndistortPoint before selection error = %v, want ErrNoProfileSelected", err)
	}
	selectOK(t, d, "35mm", 1)

	for _, p := range []impl.Point{{X: 8, Y: 8}, {X: 32, Y: 32}, {X: 50, Y: 20}, {X: 63, Y: 40}} {
		source, err := d.UndistortPoint(p)
		if err != nil {
			t.Fatalf("UndistortPoint(%v) failed: %v", p, err)
		}
		back, err := d.ProjectPoint(source)
		if err != nil {
			t.Fatalf("ProjectPoint(%v) failed: %v", source, err)
		}
		if math.Abs(back.X-p.X) > 1e-4 || math.Abs(back.Y-p.Y) > 1e-4 {
			t.Fatalf("round trip %v -> %v -> %v, want the original point", p, source, back)
		}
	}
}

func TestInvalidateDropsCachedMaps(t *testing.T) {
	d := impl.NewDistortionMapper()
	id := addProfileOK(t, d, lensProfile("35mm", 1))
	if err := d.SetOutput(impl.Size{Width: 64, Height: 64}); err != nil {
		t.Fatalf("SetOutput failed: %v", err)
	}
	buildMapOK(t, d, id)
	if got := d.MapStats().Maps; got != 1 {
		t.Fatalf("maps = %d, want 1", got)
	}
	if err := d.Invalidate(id); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if got := d.MapStats().Maps; got != 0 {
		t.Fatalf("maps after Invalidate = %d, want 0", got)
	}
	buildMapOK(t, d, id)
	if got := d.MapStats().Builds; got != 2 {
		t.Fatalf("builds after Invalidate = %d, want 2", got)
	}
	if err := d.Invalidate(impl.ProfileID(99)); !errors.Is(err, impl.ErrUnknownProfile) {
		t.Fatalf("Invalidate unknown error = %v, want ErrUnknownProfile", err)
	}
}

func TestSnapshotRestoreKeepsSelectionAndCache(t *testing.T) {
	d := impl.NewDistortionMapper()
	addProfileOK(t, d, lensProfile("35mm", 1))
	second := addProfileOK(t, d, lensProfile("35mm", 2))
	selectOK(t, d, "35mm", 2)
	if err := d.SetOutput(impl.Size{Width: 32, Height: 32}); err != nil {
		t.Fatalf("SetOutput failed: %v", err)
	}
	if err := d.SetCropMode(impl.CropScale); err != nil {
		t.Fatalf("SetCropMode failed: %v", err)
	}
	buildMapOK(t, d, second)

	payload, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewDistortionMapper()
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if id, ok := restored.ActiveProfile(); !ok || id != second {
		t.Fatalf("restored ActiveProfile = %d,%v, want %d,true", id, ok, second)
	}
	buildMapOK(t, restored, second)
	stats := restored.MapStats()
	if stats.CacheHits != 1 || stats.Builds != 1 || stats.Profiles != 2 {
		t.Fatalf("restored stats = %+v, want cache hit on the restored key", stats)
	}
	if _, err := restored.BuildMap(second); err != nil {
		t.Fatalf("second BuildMap after Restore failed: %v", err)
	}
	if got := restored.MapStats().CacheHits; got != 2 {
		t.Fatalf("cache hits after restore = %d, want 2", got)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	d := impl.NewDistortionMapper()

	if err := d.Restore([]byte("bogus")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	if got := d.MapStats().Profiles; got != 0 {
		t.Fatalf("profiles after failed Restore = %d, want 0", got)
	}
}
