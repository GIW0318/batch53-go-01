package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-render2-03"
)

func newBuilder(cfg impl.BuilderConfig) *impl.StrokeMeshBuilder {
	if cfg.MaxPaths <= 0 {
		cfg.MaxPaths = impl.DefaultMaxPaths
	}
	if cfg.MaxSegmentsPerPath <= 0 {
		cfg.MaxSegmentsPerPath = impl.DefaultMaxSegmentsPerPath
	}
	if cfg.MaxVertices <= 0 {
		cfg.MaxVertices = impl.DefaultMaxVertices
	}
	if cfg.CacheLimit <= 0 {
		cfg.CacheLimit = impl.DefaultCacheLimit
	}
	if cfg.Tolerance <= 0 {
		cfg.Tolerance = impl.DefaultTolerance
	}
	return impl.NewStrokeMeshBuilder(cfg)
}

func setDefaultStyle(t *testing.T, b *impl.StrokeMeshBuilder) {
	t.Helper()
	style := impl.StrokeStyle{Width: 1, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4}
	if err := b.SetStyle(style); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}
}

func polyline(name string, closed bool, points ...impl.Vec2) impl.Path {
	segments := make([]impl.Segment, 0, len(points))
	for i := 0; i+1 < len(points); i++ {
		segments = append(segments, impl.Segment{Kind: impl.SegmentLine, P0: points[i], P1: points[i+1]})
	}
	return impl.Path{Name: name, Segments: segments, Closed: closed}
}

func mustAdd(t *testing.T, b *impl.StrokeMeshBuilder, path impl.Path) impl.PathID {
	t.Helper()
	id, err := b.AddPath(path)
	if err != nil {
		t.Fatalf("AddPath(%q) failed: %v", path.Name, err)
	}
	if id == "" {
		t.Fatalf("AddPath(%q) returned an empty identifier", path.Name)
	}
	return id
}

func triCount(mesh impl.Mesh) int {
	return len(mesh.Indices) / 3
}

func meshBounds(t *testing.T, mesh impl.Mesh) (float64, float64, float64, float64) {
	t.Helper()
	if len(mesh.Vertices) == 0 {
		t.Fatalf("mesh has no vertices")
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	minY, maxY := math.Inf(1), math.Inf(-1)
	for _, v := range mesh.Vertices {
		minX = math.Min(minX, v.X)
		maxX = math.Max(maxX, v.X)
		minY = math.Min(minY, v.Y)
		maxY = math.Max(maxY, v.Y)
	}
	return minX, maxX, minY, maxY
}

func assertValidIndices(t *testing.T, mesh impl.Mesh) {
	t.Helper()
	if len(mesh.Indices)%3 != 0 {
		t.Fatalf("index count %d is not a multiple of three", len(mesh.Indices))
	}
	for _, idx := range mesh.Indices {
		if idx < 0 || idx >= len(mesh.Vertices) {
			t.Fatalf("index %d outside vertex range %d", idx, len(mesh.Vertices))
		}
	}
}

func TestSetStyleValidates(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)

	if err := b.SetStyle(impl.StrokeStyle{Width: 2, Join: impl.JoinBevel, Cap: impl.CapRound, MiterLimit: 2, Dash: []float64{2, 1}}); err != nil {
		t.Fatalf("valid style rejected: %v", err)
	}
	invalid := []impl.StrokeStyle{
		{Width: 0},
		{Width: -1},
		{Width: 1, Join: impl.JoinStyle(9)},
		{Width: 1, Cap: impl.CapStyle(9)},
		{Width: 1, MiterLimit: 0.5},
		{Width: 1, Dash: []float64{2, 1, 1}},
		{Width: 1, Dash: []float64{2, 0}},
		{Width: 1, Dash: []float64{2, -1}},
		{Width: math.NaN()},
	}
	for i, style := range invalid {
		if err := b.SetStyle(style); !errors.Is(err, impl.ErrInvalidStyle) {
			t.Fatalf("invalid style %d error = %v, want ErrInvalidStyle", i, err)
		}
	}
	if err := b.SetStyle(impl.StrokeStyle{Width: 1, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4}); err != nil {
		t.Fatalf("final valid style rejected: %v", err)
	}
}

func TestAddPathValidatesAndEnforcesLimits(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	line := polyline("line", false, impl.Vec2{X: 0, Y: 0}, impl.Vec2{X: 1, Y: 0})

	if _, err := b.AddPath(impl.Path{Name: "  ", Segments: line.Segments}); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("blank name error = %v, want ErrInvalidPath", err)
	}
	if _, err := b.AddPath(impl.Path{Name: "empty"}); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("empty segments error = %v, want ErrInvalidPath", err)
	}
	badKind := impl.Path{Name: "kind", Segments: []impl.Segment{{Kind: impl.SegmentKind(9), P0: impl.Vec2{}, P1: impl.Vec2{X: 1}}}}
	if _, err := b.AddPath(badKind); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("bad segment kind error = %v, want ErrInvalidPath", err)
	}
	nanPath := impl.Path{Name: "nan", Segments: []impl.Segment{{Kind: impl.SegmentLine, P0: impl.Vec2{X: math.NaN()}, P1: impl.Vec2{X: 1}}}}
	if _, err := b.AddPath(nanPath); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("NaN point error = %v, want ErrInvalidPath", err)
	}
	mustAdd(t, b, line)
	if _, err := b.AddPath(line); !errors.Is(err, impl.ErrDuplicatePath) {
		t.Fatalf("duplicate name error = %v, want ErrDuplicatePath", err)
	}

	one := newBuilder(impl.BuilderConfig{MaxPaths: 1, MaxSegmentsPerPath: 2})
	mustAdd(t, one, polyline("only", false, impl.Vec2{}, impl.Vec2{X: 1}, impl.Vec2{X: 2}))
	if _, err := one.AddPath(polyline("second", false, impl.Vec2{}, impl.Vec2{X: 1})); !errors.Is(err, impl.ErrPathLimit) {
		t.Fatalf("path limit error = %v, want ErrPathLimit", err)
	}

	narrow := newBuilder(impl.BuilderConfig{MaxSegmentsPerPath: 2})
	if _, err := narrow.AddPath(polyline("wide", false, impl.Vec2{}, impl.Vec2{X: 1}, impl.Vec2{X: 2}, impl.Vec2{X: 3})); !errors.Is(err, impl.ErrSegmentLimit) {
		t.Fatalf("segment limit error = %v, want ErrSegmentLimit", err)
	}
}

func TestMeasureLineLengths(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	open := mustAdd(t, b, polyline("open", false, impl.Vec2{}, impl.Vec2{X: 3}, impl.Vec2{X: 3, Y: 4}))
	closed := mustAdd(t, b, polyline("closed", true, impl.Vec2{}, impl.Vec2{X: 3}, impl.Vec2{X: 3, Y: 4}))
	zero := mustAdd(t, b, polyline("zero", false, impl.Vec2{}, impl.Vec2{}, impl.Vec2{X: 1}))

	if got, err := b.Measure(open); err != nil || math.Abs(got-7) > 1e-9 {
		t.Fatalf("open length = %v err=%v, want 7", got, err)
	}
	if got, err := b.Measure(closed); err != nil || math.Abs(got-12) > 1e-9 {
		t.Fatalf("closed length = %v err=%v, want 12", got, err)
	}
	if got, err := b.Measure(zero); err != nil || math.Abs(got-1) > 1e-9 {
		t.Fatalf("zero segment length = %v err=%v, want 1", got, err)
	}
	if _, err := b.Measure("path-missing"); !errors.Is(err, impl.ErrPathNotFound) {
		t.Fatalf("missing measure error = %v, want ErrPathNotFound", err)
	}
}

func TestBuildStraightLineTopology(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("line", false, impl.Vec2{}, impl.Vec2{X: 10}))

	mesh, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(mesh.Vertices) != 4 {
		t.Fatalf("vertices = %d, want 4", len(mesh.Vertices))
	}
	if len(mesh.Indices) != 6 {
		t.Fatalf("indices = %d, want 6", len(mesh.Indices))
	}
	if triCount(mesh) != 2 {
		t.Fatalf("triangles = %d, want 2", triCount(mesh))
	}
	assertValidIndices(t, mesh)

	again, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}
	if !reflect.DeepEqual(mesh, again) {
		t.Fatalf("repeated build differs")
	}
}

func TestBuildAppliesTransform(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("line", false, impl.Vec2{}, impl.Vec2{X: 10}))

	mesh, err := b.Build(id, impl.Transform{Scale: 2, OffsetX: 5, OffsetY: 7})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	minX, maxX, minY, maxY := meshBounds(t, mesh)
	if math.Abs(minX-5) > 1e-9 || math.Abs(maxX-25) > 1e-9 {
		t.Fatalf("x range = %v..%v, want 5..25", minX, maxX)
	}
	if math.Abs(minY-6) > 1e-9 || math.Abs(maxY-8) > 1e-9 {
		t.Fatalf("y range = %v..%v, want 6..8", minY, maxY)
	}
}

func TestBuildClosedPathIsDeterministic(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("triangle", true, impl.Vec2{}, impl.Vec2{X: 4}, impl.Vec2{Y: 3}))

	mesh, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if triCount(mesh) == 0 {
		t.Fatalf("closed path produced no triangles")
	}
	if len(mesh.Vertices) < 6 {
		t.Fatalf("closed path vertices = %d, want at least 6", len(mesh.Vertices))
	}
	assertValidIndices(t, mesh)

	again, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("second Build failed: %v", err)
	}
	if !reflect.DeepEqual(mesh, again) {
		t.Fatalf("closed path build is not deterministic")
	}
}

func TestDashPatternAndOffset(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("line", false, impl.Vec2{}, impl.Vec2{X: 10}))

	if err := b.SetStyle(impl.StrokeStyle{Width: 1, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4, Dash: []float64{2, 2}}); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}
	dashed, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("dashed Build failed: %v", err)
	}
	if triCount(dashed) != 6 {
		t.Fatalf("dashed triangles = %d, want 6", triCount(dashed))
	}
	minX, maxX, _, _ := meshBounds(t, dashed)
	if math.Abs(minX) > 1e-9 || math.Abs(maxX-10) > 1e-9 {
		t.Fatalf("dashed x range = %v..%v, want 0..10", minX, maxX)
	}

	if err := b.SetStyle(impl.StrokeStyle{Width: 1, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4, Dash: []float64{2, 2}, DashOffset: 1}); err != nil {
		t.Fatalf("SetStyle with offset failed: %v", err)
	}
	shifted, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("shifted Build failed: %v", err)
	}
	if triCount(shifted) != 6 {
		t.Fatalf("shifted triangles = %d, want 6", triCount(shifted))
	}
	minX, _, _, _ = meshBounds(t, shifted)
	if math.Abs(minX-1) > 1e-9 {
		t.Fatalf("shifted min x = %v, want 1", minX)
	}

	if err := b.SetStyle(impl.StrokeStyle{Width: 1, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4}); err != nil {
		t.Fatalf("SetStyle without dash failed: %v", err)
	}
	solid, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("solid Build failed: %v", err)
	}
	if triCount(solid) != 2 {
		t.Fatalf("solid triangles = %d, want 2", triCount(solid))
	}
}

func TestToleranceControlsCurveFlattening(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	curve := impl.Path{Name: "curve", Segments: []impl.Segment{{
		Kind: impl.SegmentCubic,
		P0:   impl.Vec2{X: 0, Y: 0},
		P1:   impl.Vec2{X: 0, Y: 10},
		P2:   impl.Vec2{X: 10, Y: 10},
		P3:   impl.Vec2{X: 10, Y: 0},
	}}}
	id := mustAdd(t, b, curve)

	if err := b.SetTolerance(0.5); err != nil {
		t.Fatalf("SetTolerance(0.5) failed: %v", err)
	}
	coarse, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("coarse Build failed: %v", err)
	}
	if err := b.SetTolerance(0.02); err != nil {
		t.Fatalf("SetTolerance(0.02) failed: %v", err)
	}
	fine, err := b.Build(id, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("fine Build failed: %v", err)
	}
	if len(fine.Vertices) <= len(coarse.Vertices) {
		t.Fatalf("fine vertices = %d, coarse = %d, want finer to grow", len(fine.Vertices), len(coarse.Vertices))
	}
	for i, tol := range []float64{0, -1, math.NaN(), 100} {
		if err := b.SetTolerance(tol); !errors.Is(err, impl.ErrInvalidTolerance) {
			t.Fatalf("tolerance case %d error = %v, want ErrInvalidTolerance", i, err)
		}
	}
}

func TestBuildRejectsUnknownPathAndBadTransform(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("line", false, impl.Vec2{}, impl.Vec2{X: 1}))

	if _, err := b.Build("path-missing", impl.Transform{Scale: 1}); !errors.Is(err, impl.ErrPathNotFound) {
		t.Fatalf("missing path error = %v, want ErrPathNotFound", err)
	}
	for i, transform := range []impl.Transform{
		{Scale: 0},
		{Scale: -1},
		{Scale: math.NaN()},
		{Scale: 1, OffsetX: math.NaN()},
	} {
		if _, err := b.Build(id, transform); !errors.Is(err, impl.ErrInvalidTransform) {
			t.Fatalf("transform case %d error = %v, want ErrInvalidTransform", i, err)
		}
	}
	if _, err := b.BuildAll(impl.Transform{Scale: 0}); !errors.Is(err, impl.ErrInvalidTransform) {
		t.Fatalf("BuildAll bad transform error = %v, want ErrInvalidTransform", err)
	}

	empty := newBuilder(impl.BuilderConfig{})
	mesh, err := empty.BuildAll(impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("empty BuildAll failed: %v", err)
	}
	if len(mesh.Vertices) != 0 || len(mesh.Indices) != 0 {
		t.Fatalf("empty BuildAll mesh = %+v", mesh)
	}
}

func TestHitTestStrokeBand(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("line", false, impl.Vec2{}, impl.Vec2{X: 10}))
	if err := b.SetStyle(impl.StrokeStyle{Width: 2, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4}); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}

	inside := []impl.Vec2{{X: 5, Y: 0}, {X: 5, Y: 0.9}, {X: 5, Y: -0.9}, {X: 0, Y: 0.5}}
	for i, p := range inside {
		hit, err := b.HitTest(id, p)
		if err != nil {
			t.Fatalf("HitTest inside %d failed: %v", i, err)
		}
		if !hit {
			t.Fatalf("point %+v reported outside the stroke", p)
		}
	}
	outside := []impl.Vec2{{X: 5, Y: 1.1}, {X: 11.5, Y: 0}, {X: -1.5, Y: 0}}
	for i, p := range outside {
		hit, err := b.HitTest(id, p)
		if err != nil {
			t.Fatalf("HitTest outside %d failed: %v", i, err)
		}
		if hit {
			t.Fatalf("point %+v reported inside the stroke", p)
		}
	}

	triangle := mustAdd(t, b, polyline("triangle", true, impl.Vec2{}, impl.Vec2{X: 4}, impl.Vec2{Y: 3}))
	if err := b.SetStyle(impl.StrokeStyle{Width: 0.2, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4}); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}
	hit, err := b.HitTest(triangle, impl.Vec2{X: 1, Y: 1})
	if err != nil {
		t.Fatalf("HitTest triangle failed: %v", err)
	}
	if hit {
		t.Fatalf("interior point was reported on the stroke band")
	}
	if _, err := b.HitTest("path-missing", impl.Vec2{}); !errors.Is(err, impl.ErrPathNotFound) {
		t.Fatalf("missing hit test error = %v, want ErrPathNotFound", err)
	}
}

func TestCacheHitMissAndScaleKey(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("line", false, impl.Vec2{}, impl.Vec2{X: 4}))

	if _, err := b.Build(id, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("first Build failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Hits != 0 || stats.Misses != 1 || stats.Entries != 1 || stats.Limit != impl.DefaultCacheLimit {
		t.Fatalf("stats after first build = %+v", stats)
	}
	if _, err := b.Build(id, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("second Build failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Hits != 1 || stats.Misses != 1 || stats.Entries != 1 {
		t.Fatalf("stats after cache hit = %+v", stats)
	}
	if _, err := b.Build(id, impl.Transform{Scale: 2}); err != nil {
		t.Fatalf("scaled Build failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Hits != 1 || stats.Misses != 2 || stats.Entries != 2 {
		t.Fatalf("stats after scale change = %+v", stats)
	}
}

func TestCacheLimitEvictionInvalidateAndDisable(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	first := mustAdd(t, b, polyline("first", false, impl.Vec2{}, impl.Vec2{X: 4}))
	second := mustAdd(t, b, polyline("second", false, impl.Vec2{}, impl.Vec2{X: 4, Y: 4}))

	if err := b.SetCacheLimit(1); err != nil {
		t.Fatalf("SetCacheLimit(1) failed: %v", err)
	}
	if _, err := b.Build(first, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("Build(first) failed: %v", err)
	}
	if _, err := b.Build(second, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("Build(second) failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Evictions != 1 || stats.Entries != 1 {
		t.Fatalf("stats after eviction = %+v, want one eviction and one entry", stats)
	}
	if _, err := b.Build(first, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("evicted Build failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Misses != 3 || stats.Evictions != 2 {
		t.Fatalf("stats after evicted rebuild = %+v", stats)
	}
	if _, err := b.Build(first, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("cached Build failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Hits != 1 {
		t.Fatalf("stats after hit = %+v", stats)
	}

	if err := b.Invalidate(first); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Entries != 0 {
		t.Fatalf("entries after invalidate = %d, want 0", stats.Entries)
	}
	if _, err := b.Build(first, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("Build after invalidate failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Misses != 4 || stats.Entries != 1 {
		t.Fatalf("stats after invalidated rebuild = %+v", stats)
	}

	if err := b.SetCacheLimit(0); err != nil {
		t.Fatalf("SetCacheLimit(0) failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Entries != 0 || stats.Limit != 0 {
		t.Fatalf("stats after disabling cache = %+v", stats)
	}
	if _, err := b.Build(first, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("uncached Build failed: %v", err)
	}
	if _, err := b.Build(first, impl.Transform{Scale: 1}); err != nil {
		t.Fatalf("uncached repeat failed: %v", err)
	}
	if stats := b.CacheStats(); stats.Misses != 6 || stats.Hits != 1 || stats.Entries != 0 {
		t.Fatalf("stats with cache disabled = %+v", stats)
	}
	if err := b.SetCacheLimit(-1); !errors.Is(err, impl.ErrInvalidCacheLimit) {
		t.Fatalf("negative cache limit error = %v, want ErrInvalidCacheLimit", err)
	}
	if err := b.SetCacheLimit(impl.HardMaxCacheLimit + 1); !errors.Is(err, impl.ErrInvalidCacheLimit) {
		t.Fatalf("oversized cache limit error = %v, want ErrInvalidCacheLimit", err)
	}
}

func TestBuildAllConcatenatesPaths(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	first := mustAdd(t, b, polyline("first", false, impl.Vec2{}, impl.Vec2{X: 10}))
	second := mustAdd(t, b, polyline("second", false, impl.Vec2{Y: 5}, impl.Vec2{X: 10, Y: 5}))

	one, err := b.Build(first, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("Build(first) failed: %v", err)
	}
	two, err := b.Build(second, impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("Build(second) failed: %v", err)
	}
	all, err := b.BuildAll(impl.Transform{Scale: 1})
	if err != nil {
		t.Fatalf("BuildAll failed: %v", err)
	}
	if triCount(all) != triCount(one)+triCount(two) {
		t.Fatalf("combined triangles = %d, want %d", triCount(all), triCount(one)+triCount(two))
	}
	if len(all.Vertices) != len(one.Vertices)+len(two.Vertices) {
		t.Fatalf("combined vertices = %d, want %d", len(all.Vertices), len(one.Vertices)+len(two.Vertices))
	}
	_, _, minY, maxY := meshBounds(t, all)
	if math.Abs(minY+0.5) > 1e-9 || math.Abs(maxY-5.5) > 1e-9 {
		t.Fatalf("combined y range = %v..%v, want -0.5..5.5", minY, maxY)
	}
	assertValidIndices(t, all)
}

func TestSnapshotRestoreAndMalformedPayload(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	id := mustAdd(t, b, polyline("line", false, impl.Vec2{}, impl.Vec2{X: 8}))
	if err := b.SetStyle(impl.StrokeStyle{Width: 2, Join: impl.JoinBevel, Cap: impl.CapRound, MiterLimit: 3}); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}
	if err := b.SetTolerance(0.1); err != nil {
		t.Fatalf("SetTolerance failed: %v", err)
	}
	wantMeasure, err := b.Measure(id)
	if err != nil {
		t.Fatalf("Measure failed: %v", err)
	}
	want, err := b.Build(id, impl.Transform{Scale: 3})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	payload, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	if err := b.SetStyle(impl.StrokeStyle{Width: 9, Join: impl.JoinMiter, Cap: impl.CapButt, MiterLimit: 4}); err != nil {
		t.Fatalf("SetStyle failed: %v", err)
	}
	if err := b.SetTolerance(0.9); err != nil {
		t.Fatalf("SetTolerance failed: %v", err)
	}
	if err := b.SetCacheLimit(0); err != nil {
		t.Fatalf("SetCacheLimit failed: %v", err)
	}
	mustAdd(t, b, polyline("extra", false, impl.Vec2{}, impl.Vec2{X: 1}))

	if err := b.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, err := b.Build(id, impl.Transform{Scale: 3})
	if err != nil {
		t.Fatalf("Build after restore failed: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("mesh after restore differs")
	}
	if restored, err := b.Measure(id); err != nil || restored != wantMeasure {
		t.Fatalf("measure after restore = %v err=%v, want %v", restored, err, wantMeasure)
	}
	if stats := b.CacheStats(); stats.Limit != impl.DefaultCacheLimit {
		t.Fatalf("restored cache limit = %d, want %d", stats.Limit, impl.DefaultCacheLimit)
	}

	for _, bad := range [][]byte{nil, []byte("{"), []byte(`{"version":99}`)} {
		if err := b.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error = %v, want ErrBadSnapshot", bad, err)
		}
	}
	if _, err := b.Build(id, impl.Transform{Scale: 3}); err != nil {
		t.Fatalf("Build after failed restore failed: %v", err)
	}
}

func TestConcurrentBuildAndQuery(t *testing.T) {
	b := newBuilder(impl.BuilderConfig{})
	setDefaultStyle(t, b)
	ids := []impl.PathID{
		mustAdd(t, b, polyline("a", false, impl.Vec2{}, impl.Vec2{X: 4})),
		mustAdd(t, b, polyline("b", false, impl.Vec2{}, impl.Vec2{Y: 4})),
		mustAdd(t, b, polyline("c", false, impl.Vec2{}, impl.Vec2{X: -4})),
		mustAdd(t, b, polyline("d", true, impl.Vec2{}, impl.Vec2{X: 3}, impl.Vec2{Y: 3})),
	}

	var wg sync.WaitGroup
	failures := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := ids[n%len(ids)]
			transform := impl.Transform{Scale: 1 + float64(n%3)}
			mesh, err := b.Build(id, transform)
			if err != nil {
				failures <- err
				return
			}
			if len(mesh.Indices) == 0 || len(mesh.Indices)%3 != 0 {
				failures <- errors.New("concurrent build returned an empty or malformed mesh")
				return
			}
			for _, idx := range mesh.Indices {
				if idx < 0 || idx >= len(mesh.Vertices) {
					failures <- errors.New("concurrent build returned an out of range index")
					return
				}
			}
			if _, err := b.HitTest(id, impl.Vec2{X: 1, Y: 0}); err != nil {
				failures <- err
				return
			}
			if _, err := b.Measure(id); err != nil {
				failures <- err
				return
			}
			_ = b.CacheStats()
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent operation failed: %v", err)
	}
	if length, err := b.Measure(ids[0]); err != nil || length != 4 {
		t.Fatalf("final measure = %v err=%v, want 4", length, err)
	}
}
