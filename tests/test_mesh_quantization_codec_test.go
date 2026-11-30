package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-render2-05"
)

func newQuantizer(cfg impl.CodecConfig) *impl.MeshQuantizer {
	if cfg.MaxMeshes <= 0 {
		cfg.MaxMeshes = impl.DefaultMaxMeshes
	}
	if cfg.MaxVertices <= 0 {
		cfg.MaxVertices = impl.DefaultMaxVertices
	}
	if cfg.MaxChunkSize <= 0 {
		cfg.MaxChunkSize = impl.DefaultMaxChunkSize
	}
	if cfg.MaxCache <= 0 {
		cfg.MaxCache = impl.DefaultMaxCache
	}
	if cfg.MaxBits <= 0 {
		cfg.MaxBits = impl.DefaultMaxBits
	}
	return impl.NewMeshQuantizer(cfg)
}

func meshWithPositions(name string, xs []float64) impl.MeshSpec {
	vertices := make([]impl.Vertex, len(xs))
	for i, x := range xs {
		vertices[i] = impl.Vertex{
			Position: impl.Vec3{X: x, Y: float64(i%2) * 0.25, Z: 0.5},
			Normal:   impl.Vec3{Y: 1},
			Tangent:  impl.Vec3{X: 1},
			UV:       impl.Vec2{X: float64(i) * 0.1, Y: 0.5},
		}
	}
	indices := make([]uint32, 0, len(xs))
	for i := 0; i+2 < len(xs); i += 3 {
		indices = append(indices, uint32(i), uint32(i+1), uint32(i+2))
	}
	return impl.MeshSpec{Name: name, Vertices: vertices, Indices: indices}
}

func makeMesh(name string, n int) impl.MeshSpec {
	xs := make([]float64, n)
	for i := range xs {
		xs[i] = float64(i) * 0.5
	}
	return meshWithPositions(name, xs)
}

func mustRegister(t *testing.T, q *impl.MeshQuantizer, spec impl.MeshSpec) impl.MeshID {
	t.Helper()
	id, err := q.RegisterMesh(spec)
	if err != nil {
		t.Fatalf("RegisterMesh(%q) failed: %v", spec.Name, err)
	}
	if id == "" {
		t.Fatalf("RegisterMesh(%q) returned an empty identifier", spec.Name)
	}
	bits := impl.QuantBits{
		Position: impl.DefaultPositionBits,
		Normal:   impl.DefaultNormalBits,
		Tangent:  impl.DefaultTangentBits,
		UV:       impl.DefaultUVBits,
	}
	if err := q.SetQuantization(id, bits); err != nil {
		t.Fatalf("SetQuantization(%q) failed: %v", spec.Name, err)
	}
	if err := q.SetErrorBound(id, impl.DefaultErrorBound); err != nil {
		t.Fatalf("SetErrorBound(%q) failed: %v", spec.Name, err)
	}
	return id
}

func componentError(got, want float64) float64 {
	return math.Abs(got - want)
}

func assertVertexWithin(t *testing.T, got, want impl.Vertex, bound float64, label string) {
	t.Helper()
	limit := bound + 1e-9
	pairs := []struct {
		name string
		a, b float64
	}{
		{"position.x", got.Position.X, want.Position.X},
		{"position.y", got.Position.Y, want.Position.Y},
		{"position.z", got.Position.Z, want.Position.Z},
		{"normal.x", got.Normal.X, want.Normal.X},
		{"normal.y", got.Normal.Y, want.Normal.Y},
		{"normal.z", got.Normal.Z, want.Normal.Z},
		{"tangent.x", got.Tangent.X, want.Tangent.X},
		{"tangent.y", got.Tangent.Y, want.Tangent.Y},
		{"tangent.z", got.Tangent.Z, want.Tangent.Z},
		{"uv.x", got.UV.X, want.UV.X},
		{"uv.y", got.UV.Y, want.UV.Y},
	}
	for _, pair := range pairs {
		if componentError(pair.a, pair.b) > limit {
			t.Fatalf("%s %s error = %v, bound %v", label, pair.name, componentError(pair.a, pair.b), bound)
		}
	}
}

func TestConfigDefaultsAndRegisterMesh(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{})
	want := impl.CodecConfig{
		MaxMeshes:    impl.DefaultMaxMeshes,
		MaxVertices:  impl.DefaultMaxVertices,
		MaxChunkSize: impl.DefaultMaxChunkSize,
		MaxCache:     impl.DefaultMaxCache,
		MaxBits:      impl.DefaultMaxBits,
	}
	if got := q.Config(); got != want {
		t.Fatalf("default config = %+v, want %+v", got, want)
	}

	id := mustRegister(t, q, makeMesh("mesh", 6))
	if _, err := q.RegisterMesh(makeMesh("mesh", 3)); !errors.Is(err, impl.ErrDuplicateMesh) {
		t.Fatalf("duplicate mesh error = %v, want ErrDuplicateMesh", err)
	}

	if _, err := q.Encode("mesh-missing"); !errors.Is(err, impl.ErrMeshNotFound) {
		t.Fatalf("missing encode error = %v, want ErrMeshNotFound", err)
	}
	if _, err := q.Decode(id, 0); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("decode before encode error = %v, want ErrNotEncoded", err)
	}
	if err := q.SetQuantization("mesh-missing", impl.QuantBits{Position: 8}); !errors.Is(err, impl.ErrMeshNotFound) {
		t.Fatalf("missing bits error = %v, want ErrMeshNotFound", err)
	}
	if err := q.SetErrorBound("mesh-missing", 0.1); !errors.Is(err, impl.ErrMeshNotFound) {
		t.Fatalf("missing bound error = %v, want ErrMeshNotFound", err)
	}
}

func TestRegisterMeshValidation(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{})
	valid := makeMesh("valid", 3)

	blank := valid
	blank.Name = "  "
	if _, err := q.RegisterMesh(blank); !errors.Is(err, impl.ErrInvalidMesh) {
		t.Fatalf("blank name error = %v, want ErrInvalidMesh", err)
	}
	empty := impl.MeshSpec{Name: "empty"}
	if _, err := q.RegisterMesh(empty); !errors.Is(err, impl.ErrInvalidMesh) {
		t.Fatalf("empty mesh error = %v, want ErrInvalidMesh", err)
	}
	partial := valid
	partial.Indices = []uint32{0, 1}
	if _, err := q.RegisterMesh(partial); !errors.Is(err, impl.ErrInvalidMesh) {
		t.Fatalf("partial triangle error = %v, want ErrInvalidMesh", err)
	}
	overflow := valid
	overflow.Indices = []uint32{0, 1, 9}
	if _, err := q.RegisterMesh(overflow); !errors.Is(err, impl.ErrInvalidIndex) {
		t.Fatalf("overflow index error = %v, want ErrInvalidIndex", err)
	}
	nan := valid
	nan.Name = "nan"
	nan.Vertices[0].Position.X = math.NaN()
	if _, err := q.RegisterMesh(nan); !errors.Is(err, impl.ErrInvalidMesh) {
		t.Fatalf("NaN vertex error = %v, want ErrInvalidMesh", err)
	}

	narrow := newQuantizer(impl.CodecConfig{MaxVertices: 2})
	if _, err := narrow.RegisterMesh(makeMesh("wide", 3)); !errors.Is(err, impl.ErrVertexLimit) {
		t.Fatalf("vertex limit error = %v, want ErrVertexLimit", err)
	}

	limited := newQuantizer(impl.CodecConfig{MaxMeshes: 1})
	mustRegister(t, limited, makeMesh("one", 3))
	if _, err := limited.RegisterMesh(makeMesh("two", 3)); !errors.Is(err, impl.ErrMeshLimit) {
		t.Fatalf("mesh limit error = %v, want ErrMeshLimit", err)
	}
}

func TestEncodeHeaderAndDeterminism(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	id := mustRegister(t, q, makeMesh("mesh", 7))

	encoded, err := q.Encode(id)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if encoded.Mesh != id || encoded.Chunks != 3 || encoded.Vertices != 7 {
		t.Fatalf("encoded header = %+v, want 3 chunks of 7 vertices", encoded)
	}
	if encoded.Bound != impl.DefaultErrorBound || encoded.Lossless {
		t.Fatalf("encoded bound/lossless = %v/%v", encoded.Bound, encoded.Lossless)
	}
	if encoded.Bytes <= 0 {
		t.Fatalf("encoded bytes = %d, want positive", encoded.Bytes)
	}

	again, err := q.Encode(id)
	if err != nil {
		t.Fatalf("second Encode failed: %v", err)
	}
	if !reflect.DeepEqual(encoded, again) {
		t.Fatalf("repeated encode differs: %+v vs %+v", encoded, again)
	}
}

func TestSetQuantizationPartialUpdate(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{})
	id := mustRegister(t, q, makeMesh("mesh", 7))

	full, err := q.Encode(id)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if err := q.SetQuantization(id, impl.QuantBits{Position: 8}); err != nil {
		t.Fatalf("SetQuantization failed: %v", err)
	}
	if _, err := q.Seek(id, 0); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("seek after width change error = %v, want ErrNotEncoded", err)
	}
	reduced, err := q.Encode(id)
	if err != nil {
		t.Fatalf("Encode after width change failed: %v", err)
	}
	if reduced.Bytes >= full.Bytes {
		t.Fatalf("reduced bytes = %d, full = %d, want smaller", reduced.Bytes, full.Bytes)
	}

	for i, bits := range []impl.QuantBits{
		{Position: 1},
		{Normal: impl.DefaultMaxBits + 1},
		{UV: -2},
	} {
		if err := q.SetQuantization(id, bits); !errors.Is(err, impl.ErrInvalidBits) {
			t.Fatalf("bits case %d error = %v, want ErrInvalidBits", i, err)
		}
	}
	if err := q.SetQuantization(id, impl.QuantBits{Tangent: 6, UV: 8}); err != nil {
		t.Fatalf("valid partial update rejected: %v", err)
	}
}

func TestSetErrorBoundInvalidatesEncoding(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{})
	id := mustRegister(t, q, makeMesh("mesh", 7))
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	for i, bound := range []float64{-0.001, math.NaN(), math.Inf(1)} {
		if err := q.SetErrorBound(id, bound); !errors.Is(err, impl.ErrInvalidBound) {
			t.Fatalf("bound case %d error = %v, want ErrInvalidBound", i, err)
		}
	}
	if err := q.SetErrorBound(id, 0.005); err != nil {
		t.Fatalf("SetErrorBound failed: %v", err)
	}
	if _, err := q.Seek(id, 0); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("seek after bound change error = %v, want ErrNotEncoded", err)
	}
	encoded, err := q.Encode(id)
	if err != nil {
		t.Fatalf("Encode after bound change failed: %v", err)
	}
	if encoded.Bound != 0.005 {
		t.Fatalf("encoded bound = %v, want 0.005", encoded.Bound)
	}
	for i := 0; i < 7; i++ {
		got, err := q.Seek(id, i)
		if err != nil {
			t.Fatalf("Seek(%d) failed: %v", i, err)
		}
		assertVertexWithin(t, got, makeMesh("mesh", 7).Vertices[i], 0.005, "seek")
	}
}

func TestEncodeRejectsUnreachableBound(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{})
	wide := meshWithPositions("wide", []float64{0, 20, 40, 60, 80, 100})
	id := mustRegister(t, q, wide)

	if err := q.SetErrorBound(id, 1e-9); err != nil {
		t.Fatalf("SetErrorBound failed: %v", err)
	}
	if _, err := q.Encode(id); !errors.Is(err, impl.ErrBoundUnreachable) {
		t.Fatalf("tight bound encode error = %v, want ErrBoundUnreachable", err)
	}
	if err := q.SetErrorBound(id, 0.05); err != nil {
		t.Fatalf("SetErrorBound failed: %v", err)
	}
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("reachable bound encode failed: %v", err)
	}
}

func TestSeekStaysWithinBound(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	spec := makeMesh("mesh", 7)
	id := mustRegister(t, q, spec)
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	for i := 0; i < len(spec.Vertices); i++ {
		got, err := q.Seek(id, i)
		if err != nil {
			t.Fatalf("Seek(%d) failed: %v", i, err)
		}
		assertVertexWithin(t, got, spec.Vertices[i], impl.DefaultErrorBound, "seek")
	}
}

func TestDecodeChunkBoundariesAndIndices(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	id := mustRegister(t, q, makeMesh("mesh", 7))
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	first, err := q.Decode(id, 0)
	if err != nil {
		t.Fatalf("Decode(0) failed: %v", err)
	}
	if first.Index != 0 || len(first.Vertices) != 3 {
		t.Fatalf("chunk 0 = %+v", first)
	}
	if len(first.Indices) != 3 || first.Indices[0] != 0 || first.Indices[1] != 1 || first.Indices[2] != 2 {
		t.Fatalf("chunk 0 indices = %v, want [0 1 2]", first.Indices)
	}

	second, err := q.Decode(id, 1)
	if err != nil {
		t.Fatalf("Decode(1) failed: %v", err)
	}
	if second.Index != 1 || len(second.Vertices) != 3 {
		t.Fatalf("chunk 1 = %+v", second)
	}
	if len(second.Indices) != 3 || second.Indices[0] != 3 || second.Indices[2] != 5 {
		t.Fatalf("chunk 1 indices = %v, want [3 4 5]", second.Indices)
	}

	last, err := q.Decode(id, 2)
	if err != nil {
		t.Fatalf("Decode(2) failed: %v", err)
	}
	if last.Index != 2 || len(last.Vertices) != 1 || len(last.Indices) != 0 {
		t.Fatalf("chunk 2 = %+v", last)
	}

	repeat, err := q.Decode(id, 0)
	if err != nil {
		t.Fatalf("repeat Decode(0) failed: %v", err)
	}
	if !reflect.DeepEqual(first, repeat) {
		t.Fatalf("cached chunk differs from first decode")
	}
	for _, chunk := range []int{-1, 3} {
		if _, err := q.Decode(id, chunk); !errors.Is(err, impl.ErrChunkOutOfRange) {
			t.Fatalf("chunk %d error = %v, want ErrChunkOutOfRange", chunk, err)
		}
	}
}

func TestDecodeRequiresEncodingAndInvalidate(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{})
	id := mustRegister(t, q, makeMesh("mesh", 6))

	if _, err := q.Decode(id, 0); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("fresh decode error = %v, want ErrNotEncoded", err)
	}
	if _, err := q.Seek(id, 0); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("fresh seek error = %v, want ErrNotEncoded", err)
	}
	if _, err := q.ChunkStats(id); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("fresh stats error = %v, want ErrNotEncoded", err)
	}
	if _, err := q.Validate(id); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("fresh validate error = %v, want ErrNotEncoded", err)
	}

	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if _, err := q.Decode(id, 0); err != nil {
		t.Fatalf("decode after encode failed: %v", err)
	}
	if err := q.Invalidate(id); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	for _, call := range []struct {
		name string
		err  error
	}{
		{"decode", func() error { _, err := q.Decode(id, 0); return err }()},
		{"seek", func() error { _, err := q.Seek(id, 0); return err }()},
		{"stats", func() error { _, err := q.ChunkStats(id); return err }()},
		{"validate", func() error { _, err := q.Validate(id); return err }()},
	} {
		if !errors.Is(call.err, impl.ErrNotEncoded) {
			t.Fatalf("%s after invalidate error = %v, want ErrNotEncoded", call.name, call.err)
		}
	}
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("re-encode failed: %v", err)
	}
	if _, err := q.Seek(id, 3); err != nil {
		t.Fatalf("seek after re-encode failed: %v", err)
	}
	if err := q.Invalidate("mesh-missing"); !errors.Is(err, impl.ErrMeshNotFound) {
		t.Fatalf("missing invalidate error = %v, want ErrMeshNotFound", err)
	}
}

func TestSeekRejectsOutOfRangeVertex(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{})
	id := mustRegister(t, q, makeMesh("mesh", 6))
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if _, err := q.Seek(id, -1); !errors.Is(err, impl.ErrVertexOutOfRange) {
		t.Fatalf("negative vertex error = %v, want ErrVertexOutOfRange", err)
	}
	if _, err := q.Seek(id, 6); !errors.Is(err, impl.ErrVertexOutOfRange) {
		t.Fatalf("past end vertex error = %v, want ErrVertexOutOfRange", err)
	}
	if _, err := q.Seek("mesh-missing", 0); !errors.Is(err, impl.ErrMeshNotFound) {
		t.Fatalf("missing mesh seek error = %v, want ErrMeshNotFound", err)
	}
}

func TestChunkStatsTable(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	id := mustRegister(t, q, makeMesh("mesh", 7))
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	stats, err := q.ChunkStats(id)
	if err != nil {
		t.Fatalf("ChunkStats failed: %v", err)
	}
	if len(stats) != 3 {
		t.Fatalf("chunk count = %d, want 3", len(stats))
	}
	wantVertices := []int{3, 3, 1}
	wantTriangles := []int{1, 1, 0}
	totalTriangles := 0
	for i, info := range stats {
		if info.Index != i || info.Vertices != wantVertices[i] || info.Triangles != wantTriangles[i] {
			t.Fatalf("chunk %d info = %+v", i, info)
		}
		if info.Bytes <= 0 || info.Corrupt || info.Cached {
			t.Fatalf("chunk %d flags = %+v", i, info)
		}
		totalTriangles += info.Triangles
	}
	if totalTriangles != 2 {
		t.Fatalf("total triangles = %d, want 2", totalTriangles)
	}

	if _, err := q.Decode(id, 1); err != nil {
		t.Fatalf("Decode(1) failed: %v", err)
	}
	stats, err = q.ChunkStats(id)
	if err != nil {
		t.Fatalf("ChunkStats after decode failed: %v", err)
	}
	if !stats[1].Cached || stats[0].Cached || stats[2].Cached {
		t.Fatalf("cached flags = %v/%v/%v, want only chunk 1", stats[0].Cached, stats[1].Cached, stats[2].Cached)
	}
}

func TestDecodeCacheStatsAndLimit(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	id := mustRegister(t, q, makeMesh("mesh", 6))
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	if _, err := q.Seek(id, 0); err != nil {
		t.Fatalf("Seek(0) failed: %v", err)
	}
	if stats := q.CacheStats(); stats.Misses != 1 || stats.Hits != 0 || stats.Entries != 1 || stats.Limit != impl.DefaultMaxCache {
		t.Fatalf("stats after first seek = %+v", stats)
	}
	if _, err := q.Seek(id, 1); err != nil {
		t.Fatalf("Seek(1) failed: %v", err)
	}
	if stats := q.CacheStats(); stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("stats after same chunk seek = %+v", stats)
	}
	if _, err := q.Seek(id, 4); err != nil {
		t.Fatalf("Seek(4) failed: %v", err)
	}
	if stats := q.CacheStats(); stats.Misses != 2 || stats.Entries != 2 {
		t.Fatalf("stats after second chunk = %+v", stats)
	}

	if err := q.SetCacheLimit(1); err != nil {
		t.Fatalf("SetCacheLimit(1) failed: %v", err)
	}
	if stats := q.CacheStats(); stats.Entries != 1 || stats.Evictions != 1 {
		t.Fatalf("stats after limit drop = %+v", stats)
	}
	if _, err := q.Seek(id, 0); err != nil {
		t.Fatalf("Seek(0) after eviction failed: %v", err)
	}
	if stats := q.CacheStats(); stats.Misses != 3 || stats.Entries > 1 || stats.Evictions < 2 {
		t.Fatalf("stats after evicted seek = %+v", stats)
	}
	if err := q.SetCacheLimit(0); err != nil {
		t.Fatalf("SetCacheLimit(0) failed: %v", err)
	}
	if stats := q.CacheStats(); stats.Entries != 0 || stats.Limit != 0 {
		t.Fatalf("stats with cache disabled = %+v", stats)
	}
	if _, err := q.Seek(id, 2); err != nil {
		t.Fatalf("uncached Seek failed: %v", err)
	}
	if stats := q.CacheStats(); stats.Misses != 4 || stats.Entries != 0 {
		t.Fatalf("stats after uncached seek = %+v", stats)
	}
	if err := q.SetCacheLimit(-1); !errors.Is(err, impl.ErrInvalidCacheLimit) {
		t.Fatalf("negative cache limit error = %v, want ErrInvalidCacheLimit", err)
	}
	if err := q.SetCacheLimit(impl.HardMaxCache + 1); !errors.Is(err, impl.ErrInvalidCacheLimit) {
		t.Fatalf("oversized cache limit error = %v, want ErrInvalidCacheLimit", err)
	}
}

func TestValidateReportsNoViolations(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	id := mustRegister(t, q, makeMesh("mesh", 7))
	if _, err := q.Validate(id); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("validate before encode error = %v, want ErrNotEncoded", err)
	}
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	violations, err := q.Validate(id)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("violations = %+v, want none", violations)
	}

	if err := q.SetQuantization(id, impl.QuantBits{Position: 12}); err != nil {
		t.Fatalf("SetQuantization failed: %v", err)
	}
	if _, err := q.Validate(id); !errors.Is(err, impl.ErrNotEncoded) {
		t.Fatalf("validate after width change error = %v, want ErrNotEncoded", err)
	}
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("re-encode failed: %v", err)
	}
	if violations, err := q.Validate(id); err != nil || len(violations) != 0 {
		t.Fatalf("second validate = %+v err=%v", violations, err)
	}
}

func TestSnapshotRestoreAndMalformedPayload(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	id := mustRegister(t, q, makeMesh("mesh", 7))
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	wantVertex, err := q.Seek(id, 2)
	if err != nil {
		t.Fatalf("Seek failed: %v", err)
	}
	wantStats, err := q.ChunkStats(id)
	if err != nil {
		t.Fatalf("ChunkStats failed: %v", err)
	}
	payload, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	if err := q.SetQuantization(id, impl.QuantBits{Position: 6}); err != nil {
		t.Fatalf("SetQuantization failed: %v", err)
	}
	if err := q.SetErrorBound(id, 0.2); err != nil {
		t.Fatalf("SetErrorBound failed: %v", err)
	}
	if err := q.Invalidate(id); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	mustRegister(t, q, makeMesh("extra", 3))
	if err := q.SetCacheLimit(0); err != nil {
		t.Fatalf("SetCacheLimit failed: %v", err)
	}

	if err := q.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	gotVertex, err := q.Seek(id, 2)
	if err != nil {
		t.Fatalf("Seek after restore failed: %v", err)
	}
	if !reflect.DeepEqual(wantVertex, gotVertex) {
		t.Fatalf("vertex after restore = %+v, want %+v", gotVertex, wantVertex)
	}
	gotStats, err := q.ChunkStats(id)
	if err != nil {
		t.Fatalf("ChunkStats after restore failed: %v", err)
	}
	if len(gotStats) != len(wantStats) {
		t.Fatalf("restored chunk count = %d, want %d", len(gotStats), len(wantStats))
	}
	for i := range wantStats {
		a, b := gotStats[i], wantStats[i]
		if a.Index != b.Index || a.Vertices != b.Vertices || a.Triangles != b.Triangles || a.Bytes != b.Bytes || a.Corrupt != b.Corrupt {
			t.Fatalf("restored chunk %d = %+v, want %+v", i, a, b)
		}
	}
	if stats := q.CacheStats(); stats.Limit != impl.DefaultMaxCache {
		t.Fatalf("restored cache limit = %d, want %d", stats.Limit, impl.DefaultMaxCache)
	}

	for _, bad := range [][]byte{nil, []byte("{"), []byte(`{"version":99}`)} {
		if err := q.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error = %v, want ErrBadSnapshot", bad, err)
		}
	}
	again, err := q.Seek(id, 2)
	if err != nil {
		t.Fatalf("Seek after failed restore failed: %v", err)
	}
	if !reflect.DeepEqual(wantVertex, again) {
		t.Fatalf("failed restore damaged the encoded mesh")
	}
}

func TestConcurrentSeekAndDecode(t *testing.T) {
	q := newQuantizer(impl.CodecConfig{MaxChunkSize: 3})
	spec := makeMesh("mesh", 7)
	id := mustRegister(t, q, spec)
	if _, err := q.Encode(id); err != nil {
		t.Fatalf("Encode failed: %v", err)
	}

	var wg sync.WaitGroup
	failures := make(chan error, 64)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			vertex := n % len(spec.Vertices)
			got, err := q.Seek(id, vertex)
			if err != nil {
				failures <- err
				return
			}
			if componentError(got.Position.X, spec.Vertices[vertex].Position.X) > impl.DefaultErrorBound+1e-9 {
				failures <- errors.New("concurrent seek exceeded the error bound")
				return
			}
			chunk, err := q.Decode(id, n%3)
			if err != nil {
				failures <- err
				return
			}
			if len(chunk.Vertices) == 0 {
				failures <- errors.New("concurrent decode returned an empty chunk")
				return
			}
			stats, err := q.ChunkStats(id)
			if err != nil {
				failures <- err
				return
			}
			if len(stats) != 3 {
				failures <- errors.New("concurrent stats returned the wrong chunk count")
				return
			}
			violations, err := q.Validate(id)
			if err != nil {
				failures <- err
				return
			}
			if len(violations) != 0 {
				failures <- errors.New("concurrent validate reported violations")
			}
			_ = q.CacheStats()
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent operation failed: %v", err)
	}
	if _, err := q.Seek(id, 6); err != nil {
		t.Fatalf("final seek failed: %v", err)
	}
}
