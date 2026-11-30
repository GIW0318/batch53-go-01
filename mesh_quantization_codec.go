package task

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidMesh       = errors.New("invalid mesh spec")
	ErrDuplicateMesh     = errors.New("duplicate mesh name")
	ErrMeshNotFound      = errors.New("mesh not found")
	ErrMeshLimit         = errors.New("mesh limit reached")
	ErrVertexLimit       = errors.New("vertex limit reached")
	ErrInvalidIndex      = errors.New("invalid triangle index")
	ErrInvalidBits       = errors.New("invalid quantisation width")
	ErrInvalidBound      = errors.New("invalid error bound")
	ErrBoundUnreachable  = errors.New("error bound cannot be met at the configured widths")
	ErrNotEncoded        = errors.New("mesh has not been encoded")
	ErrChunkOutOfRange   = errors.New("chunk index out of range")
	ErrVertexOutOfRange  = errors.New("vertex index out of range")
	ErrChunkCorrupt      = errors.New("chunk index block is corrupt")
	ErrInvalidCacheLimit = errors.New("invalid decode cache limit")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Defaults applied when the codec configuration leaves a field unset.
const (
	DefaultMaxMeshes    = 32
	DefaultMaxVertices  = 65536
	DefaultMaxChunkSize = 1024
	DefaultMaxCache     = 8
	DefaultMaxBits      = 16
	HardMaxMeshes       = 256
	HardMaxVertices     = 1048576
	HardMaxChunkSize    = 8192
	HardMaxCache        = 64
	HardMaxBits         = 24
)

// Default quantisation widths used before SetQuantization is called.
const (
	DefaultPositionBits = 16
	DefaultNormalBits   = 10
	DefaultTangentBits  = 10
	DefaultUVBits       = 12
	DefaultErrorBound   = 0.01
)

const (
	chunkModeLossless  = byte(0)
	chunkModeQuantized = byte(1)
	snapshotVersion    = 1
	snapshotMagic      = "GSBMQSNP1"
)

// MeshID identifies one registered mesh.
type MeshID string

// Vec2 is a two component vertex attribute.
type Vec2 struct {
	X, Y float64
}

// Vec3 is a three component vertex attribute.
type Vec3 struct {
	X, Y, Z float64
}

// Vertex is one unquantised mesh vertex.
type Vertex struct {
	Position Vec3
	Normal   Vec3
	Tangent  Vec3
	UV       Vec2
}

// MeshSpec is the caller supplied description of one mesh.
type MeshSpec struct {
	Name     string
	Vertices []Vertex
	Indices  []uint32
}

// QuantBits carries the per attribute quantisation widths.
type QuantBits struct {
	Position int
	Normal   int
	Tangent  int
	UV       int
}

// EncodedMesh is the header returned after a successful encode.
type EncodedMesh struct {
	Mesh     MeshID
	Chunks   int
	Vertices int
	Bytes    int
	Bound    float64
	Lossless bool
}

// Chunk is one decoded block of vertices and the triangles owned by the block.
type Chunk struct {
	Index    int
	Vertices []Vertex
	Indices  []uint32
}

// ChunkInfo is the block table entry of one chunk.
type ChunkInfo struct {
	Index     int
	Vertices  int
	Triangles int
	Bytes     int
	Corrupt   bool
	Cached    bool
}

// Violation reports one attribute that exceeds the declared error bound.
type Violation struct {
	Chunk int
	Field string
	Error float64
	Bound float64
}

// CodecConfig carries the hard limits of the codec.
type CodecConfig struct {
	MaxMeshes    int
	MaxVertices  int
	MaxChunkSize int
	MaxCache     int
	MaxBits      int
}

// CodecCacheStats reports the decoded chunk cache.
type CodecCacheStats struct {
	Hits      int
	Misses    int
	Evictions int
	Entries   int
	Limit     int
}

type encodedChunk struct {
	data      []byte
	checksum  [sha256.Size]byte
	vertices  int
	triangles int
	bytes     int
	corrupt   bool
}

type encodedMesh struct {
	header EncodedMesh
	chunks []encodedChunk
}

type meshState struct {
	mu         sync.Mutex
	id         MeshID
	spec       MeshSpec
	bits       QuantBits
	bound      float64
	generation uint64
	encoded    *encodedMesh
}

type cacheKey struct {
	mesh       MeshID
	generation uint64
	chunk      int
}

type cacheEntry struct {
	key   cacheKey
	chunk Chunk
}

// MeshQuantizer owns the meshes, the quantisation parameters and the decode cache.
type MeshQuantizer struct {
	mu     sync.RWMutex
	cfg    CodecConfig
	meshes map[MeshID]*meshState
	nextID uint64

	cacheMu    sync.Mutex
	cacheLimit int
	cache      map[cacheKey]*list.Element
	lru        *list.List
	cacheStats CodecCacheStats
}

// NewMeshQuantizer builds an empty codec with the given limits.
func NewMeshQuantizer(cfg CodecConfig) *MeshQuantizer {
	cfg = normalizeConfig(cfg)
	return &MeshQuantizer{
		cfg:        cfg,
		meshes:     make(map[MeshID]*meshState),
		nextID:     1,
		cacheLimit: cfg.MaxCache,
		cache:      make(map[cacheKey]*list.Element),
		lru:        list.New(),
	}
}

func normalizeConfig(cfg CodecConfig) CodecConfig {
	if cfg.MaxMeshes <= 0 {
		cfg.MaxMeshes = DefaultMaxMeshes
	} else if cfg.MaxMeshes > HardMaxMeshes {
		cfg.MaxMeshes = HardMaxMeshes
	}
	if cfg.MaxVertices <= 0 {
		cfg.MaxVertices = DefaultMaxVertices
	} else if cfg.MaxVertices > HardMaxVertices {
		cfg.MaxVertices = HardMaxVertices
	}
	if cfg.MaxChunkSize <= 0 {
		cfg.MaxChunkSize = DefaultMaxChunkSize
	} else if cfg.MaxChunkSize > HardMaxChunkSize {
		cfg.MaxChunkSize = HardMaxChunkSize
	}
	if cfg.MaxCache <= 0 {
		cfg.MaxCache = DefaultMaxCache
	} else if cfg.MaxCache > HardMaxCache {
		cfg.MaxCache = HardMaxCache
	}
	if cfg.MaxBits <= 0 {
		cfg.MaxBits = DefaultMaxBits
	} else if cfg.MaxBits > HardMaxBits {
		cfg.MaxBits = HardMaxBits
	}
	if cfg.MaxBits < 2 {
		cfg.MaxBits = 2
	}
	return cfg
}

// Config returns the effective hard limits of the codec.
func (q *MeshQuantizer) Config() CodecConfig {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.cfg
}

func (q *MeshQuantizer) defaultBits() QuantBits {
	clamp := func(v int) int {
		if v > q.cfg.MaxBits {
			return q.cfg.MaxBits
		}
		if v < 2 {
			return 2
		}
		return v
	}
	return QuantBits{
		Position: clamp(DefaultPositionBits),
		Normal:   clamp(DefaultNormalBits),
		Tangent:  clamp(DefaultTangentBits),
		UV:       clamp(DefaultUVBits),
	}
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func vertexFinite(v Vertex) bool {
	return finite(v.Position.X) && finite(v.Position.Y) && finite(v.Position.Z) &&
		finite(v.Normal.X) && finite(v.Normal.Y) && finite(v.Normal.Z) &&
		finite(v.Tangent.X) && finite(v.Tangent.Y) && finite(v.Tangent.Z) &&
		finite(v.UV.X) && finite(v.UV.Y)
}

func cloneVertices(in []Vertex) []Vertex {
	out := make([]Vertex, len(in))
	copy(out, in)
	return out
}

func cloneIndices(in []uint32) []uint32 {
	out := make([]uint32, len(in))
	copy(out, in)
	return out
}

func cloneChunk(in Chunk) Chunk {
	return Chunk{
		Index:    in.Index,
		Vertices: cloneVertices(in.Vertices),
		Indices:  cloneIndices(in.Indices),
	}
}

func validateMeshSpec(spec MeshSpec, maxVertices int) error {
	if strings.TrimSpace(spec.Name) == "" {
		return ErrInvalidMesh
	}
	if len(spec.Vertices) == 0 {
		return ErrInvalidMesh
	}
	if len(spec.Vertices) > maxVertices {
		return ErrVertexLimit
	}
	if len(spec.Indices)%3 != 0 {
		return ErrInvalidMesh
	}
	for _, v := range spec.Vertices {
		if !vertexFinite(v) {
			return ErrInvalidMesh
		}
	}
	vertexCount := uint64(len(spec.Vertices))
	for _, idx := range spec.Indices {
		if uint64(idx) >= vertexCount {
			return ErrInvalidIndex
		}
	}
	return nil
}

func (q *MeshQuantizer) hasMeshNameLocked(name string) bool {
	for _, m := range q.meshes {
		if m.spec.Name == name {
			return true
		}
	}
	return false
}

// RegisterMesh adds one mesh and returns its identifier.
func (q *MeshQuantizer) RegisterMesh(mesh MeshSpec) (MeshID, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if err := validateMeshSpec(mesh, q.cfg.MaxVertices); err != nil {
		return "", err
	}
	if q.hasMeshNameLocked(mesh.Name) {
		return "", ErrDuplicateMesh
	}
	if len(q.meshes) >= q.cfg.MaxMeshes {
		return "", ErrMeshLimit
	}

	id := MeshID(fmt.Sprintf("mesh-%d", q.nextID))
	q.nextID++
	state := &meshState{
		id:    id,
		spec:  MeshSpec{Name: mesh.Name, Vertices: cloneVertices(mesh.Vertices), Indices: cloneIndices(mesh.Indices)},
		bits:  q.defaultBits(),
		bound: DefaultErrorBound,
	}
	q.meshes[id] = state
	return id, nil
}

func validateBits(bits QuantBits, maxBits int) bool {
	check := func(v int) bool {
		return v == 0 || (v >= 2 && v <= maxBits)
	}
	return check(bits.Position) && check(bits.Normal) && check(bits.Tangent) && check(bits.UV)
}

func (q *MeshQuantizer) invalidateMeshLocked(m *meshState) {
	m.generation++
	m.encoded = nil
	q.cacheMu.Lock()
	q.removeCacheMeshLocked(m.id)
	q.cacheMu.Unlock()
}

// SetQuantization changes the per attribute quantisation widths.
func (q *MeshQuantizer) SetQuantization(mesh MeshID, bits QuantBits) error {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()

	if !validateBits(bits, q.cfg.MaxBits) {
		return ErrInvalidBits
	}
	next := m.bits
	if bits.Position != 0 {
		next.Position = bits.Position
	}
	if bits.Normal != 0 {
		next.Normal = bits.Normal
	}
	if bits.Tangent != 0 {
		next.Tangent = bits.Tangent
	}
	if bits.UV != 0 {
		next.UV = bits.UV
	}
	if next == m.bits {
		return nil
	}
	m.bits = next
	q.invalidateMeshLocked(m)
	return nil
}

// SetErrorBound changes the acceptable decoded attribute error.
func (q *MeshQuantizer) SetErrorBound(mesh MeshID, bound float64) error {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()

	if !finite(bound) || bound < 0 {
		return ErrInvalidBound
	}
	if bound == 0 {
		bound = 0
	}
	if bound == m.bound {
		return nil
	}
	m.bound = bound
	q.invalidateMeshLocked(m)
	return nil
}

func vertexValues(v Vertex) [11]float64 {
	return [11]float64{
		v.Position.X, v.Position.Y, v.Position.Z,
		v.Normal.X, v.Normal.Y, v.Normal.Z,
		v.Tangent.X, v.Tangent.Y, v.Tangent.Z,
		v.UV.X, v.UV.Y,
	}
}

func valuesVertex(vals [11]float64) Vertex {
	return Vertex{
		Position: Vec3{X: vals[0], Y: vals[1], Z: vals[2]},
		Normal:   Vec3{X: vals[3], Y: vals[4], Z: vals[5]},
		Tangent:  Vec3{X: vals[6], Y: vals[7], Z: vals[8]},
		UV:       Vec2{X: vals[9], Y: vals[10]},
	}
}

var componentNames = [11]string{
	"position.x", "position.y", "position.z",
	"normal.x", "normal.y", "normal.z",
	"tangent.x", "tangent.y", "tangent.z",
	"uv.x", "uv.y",
}

func bitsForComponents(bits QuantBits) [11]int {
	return [11]int{
		bits.Position, bits.Position, bits.Position,
		bits.Normal, bits.Normal, bits.Normal,
		bits.Tangent, bits.Tangent, bits.Tangent,
		bits.UV, bits.UV,
	}
}

func appendUint32(buf []byte, v uint32) []byte {
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], v)
	return append(buf, tmp[:]...)
}

func appendUint64(buf []byte, v uint64) []byte {
	var tmp [8]byte
	binary.LittleEndian.PutUint64(tmp[:], v)
	return append(buf, tmp[:]...)
}

type bitWriter struct {
	buf  []byte
	bits uint8
	cur  byte
}

func (w *bitWriter) write(v uint64, n int) {
	for n > 0 {
		free := 8 - int(w.bits)
		take := n
		if take > free {
			take = free
		}
		mask := uint64(1<<take) - 1
		w.cur |= byte(v&mask) << w.bits
		w.bits += uint8(take)
		v >>= take
		n -= take
		if w.bits == 8 {
			w.buf = append(w.buf, w.cur)
			w.cur = 0
			w.bits = 0
		}
	}
}

func (w *bitWriter) bytes() []byte {
	if w.bits != 0 {
		w.buf = append(w.buf, w.cur)
		w.cur = 0
		w.bits = 0
	}
	return w.buf
}

type bitReader struct {
	buf  []byte
	pos  int
	bits uint8
	cur  byte
}

func (r *bitReader) read(n int) (uint64, bool) {
	var out uint64
	var shift uint
	for n > 0 {
		if r.bits == 0 {
			if r.pos >= len(r.buf) {
				return 0, false
			}
			r.cur = r.buf[r.pos]
			r.pos++
			r.bits = 8
		}
		take := n
		if take > int(r.bits) {
			take = int(r.bits)
		}
		mask := byte(uint64(1<<take) - 1)
		out |= uint64(r.cur&mask) << shift
		r.cur >>= take
		r.bits -= uint8(take)
		shift += uint(take)
		n -= take
	}
	return out, true
}

func quantizedValue(min, max float64, bits int, code uint64) float64 {
	if min == max {
		return min
	}
	levels := uint64(1) << uint(bits)
	return min + (float64(code)/float64(levels-1))*(max-min)
}

func bestValueCode(min, max float64, bits int, value, bound float64) (uint64, bool) {
	if min == max {
		return 0, true
	}
	levels := uint64(1) << uint(bits)
	fraction := (value - min) / (max - min)
	nearest := int64(math.Round(fraction * float64(levels-1)))
	if nearest < 0 {
		nearest = 0
	}
	maxCode := int64(levels - 1)
	if nearest > maxCode {
		nearest = maxCode
	}
	best := nearest
	bestErr := math.Inf(1)
	for _, candidate := range []int64{nearest - 1, nearest, nearest + 1} {
		if candidate < 0 || candidate > maxCode {
			continue
		}
		decoded := quantizedValue(min, max, bits, uint64(candidate))
		err := math.Abs(decoded - value)
		if err < bestErr || (err == bestErr && candidate < best) {
			best = candidate
			bestErr = err
		}
	}
	if bestErr > bound {
		return 0, false
	}
	return uint64(best), true
}

func buildChunkData(chunkIndex, start, end int, spec MeshSpec, bits QuantBits, bound float64, lossless bool) ([]byte, []encodedChunk, error) {
	vertices := spec.Vertices[start:end]
	indices := make([]uint32, 0)
	for i := 0; i+2 < len(spec.Indices); i += 3 {
		a, b, c := spec.Indices[i], spec.Indices[i+1], spec.Indices[i+2]
		if int(a) >= start && int(a) < end && int(b) >= start && int(b) < end && int(c) >= start && int(c) < end {
			indices = append(indices, a, b, c)
		}
	}
	triangles := len(indices) / 3

	buf := make([]byte, 0, 1+4+4+len(vertices)*88+len(indices)*4)
	if lossless {
		buf = append(buf, chunkModeLossless)
	} else {
		buf = append(buf, chunkModeQuantized)
	}
	buf = appendUint32(buf, uint32(len(vertices)))
	buf = appendUint32(buf, uint32(triangles))

	if lossless {
		for _, v := range vertices {
			vals := vertexValues(v)
			for _, value := range vals {
				buf = appendUint64(buf, math.Float64bits(value))
			}
		}
		for _, idx := range indices {
			buf = appendUint32(buf, idx)
		}
	} else {
		widths := bitsForComponents(bits)
		mins := [11]float64{}
		maxs := [11]float64{}
		for i := range mins {
			mins[i] = math.Inf(1)
			maxs[i] = math.Inf(-1)
		}
		for _, v := range vertices {
			vals := vertexValues(v)
			for i, value := range vals {
				if value < mins[i] {
					mins[i] = value
				}
				if value > maxs[i] {
					maxs[i] = value
				}
			}
		}
		for i := range mins {
			if maxs[i] > mins[i] {
				levels := uint64(1) << uint(widths[i])
				step := (maxs[i] - mins[i]) / float64(levels-1)
				if step/2 > bound {
					return nil, nil, ErrBoundUnreachable
				}
			}
			buf = appendUint64(buf, math.Float64bits(mins[i]))
			buf = appendUint64(buf, math.Float64bits(maxs[i]))
		}

		var bw bitWriter
		for _, v := range vertices {
			vals := vertexValues(v)
			for i, value := range vals {
				var code uint64
				if maxs[i] != mins[i] {
					var ok bool
					code, ok = bestValueCode(mins[i], maxs[i], widths[i], value, bound)
					if !ok {
						return nil, nil, ErrBoundUnreachable
					}
				}
				bw.write(code, widths[i])
			}
		}
		buf = append(buf, bw.bytes()...)
		for _, idx := range indices {
			buf = appendUint32(buf, idx)
		}
	}

	sum := sha256.Sum256(buf)
	info := encodedChunk{
		data:      buf,
		checksum:  sum,
		vertices:  len(vertices),
		triangles: triangles,
		bytes:     len(buf),
	}
	return buf, []encodedChunk{info}, nil
}

func decodeChunkData(data []byte, start, end, expectedVertices, expectedTriangles int, bits QuantBits, lossless bool) (Chunk, error) {
	if len(data) < 9 {
		return Chunk{}, ErrChunkCorrupt
	}
	mode := data[0]
	if lossless && mode != chunkModeLossless {
		return Chunk{}, ErrChunkCorrupt
	}
	if !lossless && mode != chunkModeQuantized {
		return Chunk{}, ErrChunkCorrupt
	}
	vertexCount := int(binary.LittleEndian.Uint32(data[1:5]))
	triangleCount := int(binary.LittleEndian.Uint32(data[5:9]))
	if vertexCount != expectedVertices || triangleCount != expectedTriangles {
		return Chunk{}, ErrChunkCorrupt
	}
	indexCount := triangleCount * 3
	if indexCount < 0 || vertexCount < 0 {
		return Chunk{}, ErrChunkCorrupt
	}
	offset := 9
	vertices := make([]Vertex, vertexCount)

	if lossless {
		need := vertexCount * 11 * 8
		if need < 0 || offset+need+indexCount*4 != len(data) {
			return Chunk{}, ErrChunkCorrupt
		}
		for vi := 0; vi < vertexCount; vi++ {
			var vals [11]float64
			for ci := 0; ci < 11; ci++ {
				vals[ci] = math.Float64frombits(binary.LittleEndian.Uint64(data[offset : offset+8]))
				offset += 8
				if !finite(vals[ci]) {
					return Chunk{}, ErrChunkCorrupt
				}
			}
			vertices[vi] = valuesVertex(vals)
		}
	} else {
		if offset+11*16 > len(data) {
			return Chunk{}, ErrChunkCorrupt
		}
		widths := bitsForComponents(bits)
		mins := [11]float64{}
		maxs := [11]float64{}
		for i := 0; i < 11; i++ {
			mins[i] = math.Float64frombits(binary.LittleEndian.Uint64(data[offset : offset+8]))
			offset += 8
			maxs[i] = math.Float64frombits(binary.LittleEndian.Uint64(data[offset : offset+8]))
			offset += 8
			if !finite(mins[i]) || !finite(maxs[i]) || maxs[i] < mins[i] {
				return Chunk{}, ErrChunkCorrupt
			}
		}
		bitCount := 0
		for _, width := range widths {
			bitCount += vertexCount * width
		}
		bitBytes := (bitCount + 7) / 8
		if bitBytes < 0 || offset+bitBytes+indexCount*4 != len(data) {
			return Chunk{}, ErrChunkCorrupt
		}
		br := bitReader{buf: data[offset : offset+bitBytes]}
		offset += bitBytes
		for vi := 0; vi < vertexCount; vi++ {
			var vals [11]float64
			for ci := 0; ci < 11; ci++ {
				code, ok := br.read(widths[ci])
				if !ok {
					return Chunk{}, ErrChunkCorrupt
				}
				if maxs[ci] == mins[ci] {
					vals[ci] = mins[ci]
					continue
				}
				vals[ci] = quantizedValue(mins[ci], maxs[ci], widths[ci], code)
				if !finite(vals[ci]) {
					return Chunk{}, ErrChunkCorrupt
				}
			}
			vertices[vi] = valuesVertex(vals)
		}
	}

	indices := make([]uint32, indexCount)
	for i := 0; i < indexCount; i++ {
		idx := binary.LittleEndian.Uint32(data[offset : offset+4])
		offset += 4
		if int(idx) < start || int(idx) >= end {
			return Chunk{}, ErrChunkCorrupt
		}
		indices[i] = idx
	}
	if offset != len(data) {
		return Chunk{}, ErrChunkCorrupt
	}
	return Chunk{Vertices: vertices, Indices: indices}, nil
}

func checksumOK(c encodedChunk) bool {
	return sha256.Sum256(c.data) == c.checksum
}

// Encode quantises one mesh and builds its chunk table.
func (q *MeshQuantizer) Encode(mesh MeshID) (EncodedMesh, error) {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return EncodedMesh{}, ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()

	chunkSize := q.cfg.MaxChunkSize
	chunkCount := (len(m.spec.Vertices) + chunkSize - 1) / chunkSize
	chunks := make([]encodedChunk, chunkCount)
	totalBytes := 0
	lossless := m.bound == 0
	for c := 0; c < chunkCount; c++ {
		start := c * chunkSize
		end := start + chunkSize
		if end > len(m.spec.Vertices) {
			end = len(m.spec.Vertices)
		}
		_, built, err := buildChunkData(c, start, end, m.spec, m.bits, m.bound, lossless)
		if err != nil {
			return EncodedMesh{}, err
		}
		chunks[c] = built[0]
		totalBytes += built[0].bytes
	}
	header := EncodedMesh{
		Mesh:     mesh,
		Chunks:   chunkCount,
		Vertices: len(m.spec.Vertices),
		Bytes:    totalBytes,
		Bound:    m.bound,
		Lossless: lossless,
	}
	m.generation++
	m.encoded = &encodedMesh{header: header, chunks: chunks}
	q.cacheMu.Lock()
	q.removeCacheMeshLocked(m.id)
	q.cacheMu.Unlock()
	return header, nil
}

func (q *MeshQuantizer) removeCacheMeshLocked(mesh MeshID) {
	for key, elem := range q.cache {
		if key.mesh == mesh {
			q.lru.Remove(elem)
			delete(q.cache, key)
		}
	}
}

func (q *MeshQuantizer) removeCacheKeyLocked(key cacheKey) {
	if elem, ok := q.cache[key]; ok {
		q.lru.Remove(elem)
		delete(q.cache, key)
	}
}

func (q *MeshQuantizer) cacheGet(key cacheKey) (Chunk, bool) {
	q.cacheMu.Lock()
	defer q.cacheMu.Unlock()
	if q.cacheLimit <= 0 {
		q.cacheStats.Misses++
		return Chunk{}, false
	}
	elem, ok := q.cache[key]
	if !ok {
		q.cacheStats.Misses++
		return Chunk{}, false
	}
	q.lru.MoveToFront(elem)
	q.cacheStats.Hits++
	return cloneChunk(elem.Value.(cacheEntry).chunk), true
}

func (q *MeshQuantizer) cachePut(key cacheKey, chunk Chunk) {
	q.cacheMu.Lock()
	defer q.cacheMu.Unlock()
	if q.cacheLimit <= 0 {
		return
	}
	if elem, ok := q.cache[key]; ok {
		elem.Value = cacheEntry{key: key, chunk: cloneChunk(chunk)}
		q.lru.MoveToFront(elem)
		return
	}
	elem := q.lru.PushFront(cacheEntry{key: key, chunk: cloneChunk(chunk)})
	q.cache[key] = elem
	for q.lru.Len() > q.cacheLimit {
		last := q.lru.Back()
		if last == nil {
			break
		}
		entry := last.Value.(cacheEntry)
		q.lru.Remove(last)
		delete(q.cache, entry.key)
		q.cacheStats.Evictions++
	}
}

func (q *MeshQuantizer) markChunkCorrupt(m *meshState, chunk int) {
	if chunk >= 0 && chunk < len(m.encoded.chunks) {
		m.encoded.chunks[chunk].corrupt = true
	}
	q.cacheMu.Lock()
	key := cacheKey{mesh: m.id, generation: m.generation, chunk: chunk}
	q.removeCacheKeyLocked(key)
	q.cacheMu.Unlock()
}

func (q *MeshQuantizer) decodeChunkLocked(m *meshState, chunk int) (Chunk, error) {
	if m.encoded == nil {
		return Chunk{}, ErrNotEncoded
	}
	if chunk < 0 || chunk >= len(m.encoded.chunks) {
		return Chunk{}, ErrChunkOutOfRange
	}
	c := &m.encoded.chunks[chunk]
	if c.corrupt || !checksumOK(*c) {
		q.markChunkCorrupt(m, chunk)
		return Chunk{}, ErrChunkCorrupt
	}
	key := cacheKey{mesh: m.id, generation: m.generation, chunk: chunk}
	if cached, ok := q.cacheGet(key); ok {
		return cached, nil
	}
	start := chunk * q.cfg.MaxChunkSize
	end := start + q.cfg.MaxChunkSize
	if end > len(m.spec.Vertices) {
		end = len(m.spec.Vertices)
	}
	decoded, err := decodeChunkData(c.data, start, end, c.vertices, c.triangles, m.bits, m.bound == 0)
	if err != nil {
		q.markChunkCorrupt(m, chunk)
		return Chunk{}, ErrChunkCorrupt
	}
	decoded.Index = chunk
	q.cachePut(key, decoded)
	return cloneChunk(decoded), nil
}

// Decode returns one decoded chunk.
func (q *MeshQuantizer) Decode(mesh MeshID, chunk int) (Chunk, error) {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return Chunk{}, ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()
	if m.encoded == nil {
		return Chunk{}, ErrNotEncoded
	}
	return q.decodeChunkLocked(m, chunk)
}

// Seek decodes the chunk that owns the vertex and returns that vertex.
func (q *MeshQuantizer) Seek(mesh MeshID, vertex int) (Vertex, error) {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return Vertex{}, ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()
	if m.encoded == nil {
		return Vertex{}, ErrNotEncoded
	}
	if vertex < 0 || vertex >= len(m.spec.Vertices) {
		return Vertex{}, ErrVertexOutOfRange
	}
	chunkIndex := vertex / q.cfg.MaxChunkSize
	chunk, err := q.decodeChunkLocked(m, chunkIndex)
	if err != nil {
		return Vertex{}, err
	}
	local := vertex - chunkIndex*q.cfg.MaxChunkSize
	if local < 0 || local >= len(chunk.Vertices) {
		return Vertex{}, ErrChunkCorrupt
	}
	return chunk.Vertices[local], nil
}

// ChunkStats returns the block table of one encoded mesh.
func (q *MeshQuantizer) ChunkStats(mesh MeshID) ([]ChunkInfo, error) {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return nil, ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()
	if m.encoded == nil {
		return nil, ErrNotEncoded
	}
	result := make([]ChunkInfo, len(m.encoded.chunks))
	for i := range m.encoded.chunks {
		c := &m.encoded.chunks[i]
		if !c.corrupt && !checksumOK(*c) {
			q.markChunkCorrupt(m, i)
		}
		key := cacheKey{mesh: m.id, generation: m.generation, chunk: i}
		q.cacheMu.Lock()
		_, cached := q.cache[key]
		q.cacheMu.Unlock()
		result[i] = ChunkInfo{
			Index:     i,
			Vertices:  c.vertices,
			Triangles: c.triangles,
			Bytes:     c.bytes,
			Corrupt:   c.corrupt,
			Cached:    cached,
		}
	}
	return result, nil
}

// SetCacheLimit changes how many decoded chunks may stay cached.
func (q *MeshQuantizer) SetCacheLimit(n int) error {
	q.mu.RLock()
	defer q.mu.RUnlock()
	q.cacheMu.Lock()
	defer q.cacheMu.Unlock()
	if n < 0 || n > q.cfg.MaxCache || n > HardMaxCache {
		return ErrInvalidCacheLimit
	}
	q.cacheLimit = n
	q.cacheStats.Limit = n
	for q.lru.Len() > q.cacheLimit {
		last := q.lru.Back()
		if last == nil {
			break
		}
		entry := last.Value.(cacheEntry)
		q.lru.Remove(last)
		delete(q.cache, entry.key)
		q.cacheStats.Evictions++
	}
	return nil
}

// CacheStats reports the current decode cache counters.
func (q *MeshQuantizer) CacheStats() CodecCacheStats {
	q.cacheMu.Lock()
	defer q.cacheMu.Unlock()
	stats := q.cacheStats
	stats.Entries = q.lru.Len()
	stats.Limit = q.cacheLimit
	return stats
}

// Invalidate drops the encoded data and cached chunks of one mesh.
func (q *MeshQuantizer) Invalidate(mesh MeshID) error {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()
	q.invalidateMeshLocked(m)
	return nil
}

// Validate reports every decoded attribute that exceeds the declared bound.
func (q *MeshQuantizer) Validate(mesh MeshID) ([]Violation, error) {
	q.mu.RLock()
	m := q.meshes[mesh]
	if m == nil {
		q.mu.RUnlock()
		return nil, ErrMeshNotFound
	}
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		q.mu.RUnlock()
	}()
	if m.encoded == nil {
		return nil, ErrNotEncoded
	}
	violations := make([]Violation, 0)
	for chunkIndex := range m.encoded.chunks {
		chunk, err := q.decodeChunkLocked(m, chunkIndex)
		if err != nil {
			return nil, err
		}
		start := chunkIndex * q.cfg.MaxChunkSize
		for i, decoded := range chunk.Vertices {
			originalIndex := start + i
			if originalIndex < 0 || originalIndex >= len(m.spec.Vertices) {
				return nil, ErrChunkCorrupt
			}
			got := vertexValues(decoded)
			want := vertexValues(m.spec.Vertices[originalIndex])
			for ci := range got {
				errAmount := math.Abs(got[ci] - want[ci])
				if errAmount > m.bound {
					violations = append(violations, Violation{
						Chunk: chunkIndex,
						Field: componentNames[ci],
						Error: errAmount,
						Bound: m.bound,
					})
				}
			}
		}
	}
	return violations, nil
}

type snapshotCacheKey struct {
	Mesh       MeshID
	Generation uint64
	Chunk      int
}

type snapshotChunk struct {
	Data      []byte
	Checksum  []byte
	Vertices  int
	Triangles int
	Bytes     int
	Corrupt   bool
}

type snapshotEncoded struct {
	Header    EncodedMesh
	ChunkList []snapshotChunk
}

type snapshotMesh struct {
	ID         MeshID
	Spec       MeshSpec
	Bits       QuantBits
	Bound      float64
	Generation uint64
	Encoded    *snapshotEncoded
}

type snapshotPayload struct {
	Version    int
	Config     CodecConfig
	NextID     uint64
	Meshes     []snapshotMesh
	CacheLimit int
	CacheKeys  []snapshotCacheKey
	CacheStats CodecCacheStats
}

// Snapshot serialises the mesh table, quantisation parameters and chunk table.
func (q *MeshQuantizer) Snapshot() ([]byte, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()

	ids := make([]string, 0, len(q.meshes))
	idMap := make(map[string]MeshID, len(q.meshes))
	for id := range q.meshes {
		ids = append(ids, string(id))
		idMap[string(id)] = id
	}
	sort.Strings(ids)

	states := make([]*meshState, 0, len(ids))
	for _, id := range ids {
		m := q.meshes[idMap[id]]
		m.mu.Lock()
		states = append(states, m)
	}
	defer func() {
		for _, m := range states {
			m.mu.Unlock()
		}
	}()

	payload := snapshotPayload{
		Version: snapshotVersion,
		Config:  q.cfg,
		NextID:  q.nextID,
	}
	for _, m := range states {
		sm := snapshotMesh{
			ID:         m.id,
			Spec:       MeshSpec{Name: m.spec.Name, Vertices: cloneVertices(m.spec.Vertices), Indices: cloneIndices(m.spec.Indices)},
			Bits:       m.bits,
			Bound:      m.bound,
			Generation: m.generation,
		}
		if m.encoded != nil {
			se := &snapshotEncoded{Header: m.encoded.header}
			se.ChunkList = make([]snapshotChunk, len(m.encoded.chunks))
			for i, c := range m.encoded.chunks {
				check := make([]byte, len(c.checksum))
				copy(check, c.checksum[:])
				se.ChunkList[i] = snapshotChunk{
					Data:      append([]byte(nil), c.data...),
					Checksum:  check,
					Vertices:  c.vertices,
					Triangles: c.triangles,
					Bytes:     c.bytes,
					Corrupt:   c.corrupt,
				}
			}
			sm.Encoded = se
		}
		payload.Meshes = append(payload.Meshes, sm)
	}

	q.cacheMu.Lock()
	payload.CacheLimit = q.cacheLimit
	payload.CacheStats = q.cacheStats
	payload.CacheKeys = make([]snapshotCacheKey, 0, q.lru.Len())
	for elem := q.lru.Back(); elem != nil; elem = elem.Prev() {
		key := elem.Value.(cacheEntry).key
		payload.CacheKeys = append(payload.CacheKeys, snapshotCacheKey{Mesh: key.mesh, Generation: key.generation, Chunk: key.chunk})
	}
	q.cacheMu.Unlock()

	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(payload); err != nil {
		return nil, err
	}
	encoded := body.Bytes()
	sum := sha256.Sum256(encoded)
	out := make([]byte, 0, len(snapshotMagic)+sha256.Size+len(encoded))
	out = append(out, snapshotMagic...)
	out = append(out, sum[:]...)
	out = append(out, encoded...)
	return out, nil
}

func parseSnapshot(data []byte) (*snapshotPayload, error) {
	prefix := len(snapshotMagic) + sha256.Size
	if len(data) < prefix {
		return nil, ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	sum := data[len(snapshotMagic):prefix]
	body := data[prefix:]
	actual := sha256.Sum256(body)
	if !bytes.Equal(sum, actual[:]) {
		return nil, ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := gob.NewDecoder(bytes.NewReader(body)).Decode(&payload); err != nil {
		return nil, ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	return &payload, nil
}

func restoreEncodedState(sm snapshotMesh, cfg CodecConfig) (*encodedMesh, error) {
	if sm.Encoded == nil {
		return nil, nil
	}
	expectedChunks := (len(sm.Spec.Vertices) + cfg.MaxChunkSize - 1) / cfg.MaxChunkSize
	h := sm.Encoded.Header
	if h.Mesh != sm.ID || h.Chunks != expectedChunks || len(sm.Encoded.ChunkList) != expectedChunks ||
		h.Vertices != len(sm.Spec.Vertices) || h.Bound != sm.Bound || h.Lossless != (sm.Bound == 0) {
		return nil, ErrBadSnapshot
	}
	totalBytes := 0
	chunks := make([]encodedChunk, expectedChunks)
	for i, sc := range sm.Encoded.ChunkList {
		start := i * cfg.MaxChunkSize
		end := start + cfg.MaxChunkSize
		if end > len(sm.Spec.Vertices) {
			end = len(sm.Spec.Vertices)
		}
		if sc.Vertices != end-start || sc.Bytes != len(sc.Data) || sc.Triangles < 0 || len(sc.Checksum) != sha256.Size {
			return nil, ErrBadSnapshot
		}
		var check [sha256.Size]byte
		copy(check[:], sc.Checksum)
		c := encodedChunk{
			data:      append([]byte(nil), sc.Data...),
			checksum:  check,
			vertices:  sc.Vertices,
			triangles: sc.Triangles,
			bytes:     sc.Bytes,
			corrupt:   sc.Corrupt,
		}
		if !c.corrupt {
			if !checksumOK(c) {
				return nil, ErrBadSnapshot
			}
			decoded, err := decodeChunkData(c.data, start, end, c.vertices, c.triangles, sm.Bits, sm.Bound == 0)
			if err != nil {
				return nil, ErrBadSnapshot
			}
			expectedTriangles := 0
			for j := 0; j+2 < len(sm.Spec.Indices); j += 3 {
				a, b, d := sm.Spec.Indices[j], sm.Spec.Indices[j+1], sm.Spec.Indices[j+2]
				if int(a) >= start && int(a) < end && int(b) >= start && int(b) < end && int(d) >= start && int(d) < end {
					expectedTriangles++
				}
			}
			if len(decoded.Indices) != expectedTriangles*3 {
				return nil, ErrBadSnapshot
			}
		}
		totalBytes += sc.Bytes
		chunks[i] = c
	}
	if totalBytes != h.Bytes {
		return nil, ErrBadSnapshot
	}
	return &encodedMesh{header: h, chunks: chunks}, nil
}

// Restore replaces the codec state from a snapshot payload.
func (q *MeshQuantizer) Restore(data []byte) error {
	payload, err := parseSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	cfg := normalizeConfig(payload.Config)
	if cfg != payload.Config || payload.NextID == 0 || payload.CacheLimit < 0 || payload.CacheLimit > cfg.MaxCache || payload.CacheLimit > HardMaxCache {
		return ErrBadSnapshot
	}

	meshes := make(map[MeshID]*meshState, len(payload.Meshes))
	names := make(map[string]struct{}, len(payload.Meshes))
	for _, sm := range payload.Meshes {
		if sm.ID == "" || strings.TrimSpace(sm.Spec.Name) == "" {
			return ErrBadSnapshot
		}
		if err := validateMeshSpec(sm.Spec, cfg.MaxVertices); err != nil {
			return ErrBadSnapshot
		}
		if _, ok := meshes[sm.ID]; ok {
			return ErrBadSnapshot
		}
		if _, ok := names[sm.Spec.Name]; ok {
			return ErrBadSnapshot
		}
		if !validateBits(sm.Bits, cfg.MaxBits) || sm.Bits.Position == 0 || sm.Bits.Normal == 0 || sm.Bits.Tangent == 0 || sm.Bits.UV == 0 {
			return ErrBadSnapshot
		}
		if !finite(sm.Bound) || sm.Bound < 0 {
			return ErrBadSnapshot
		}
		encoded, err := restoreEncodedState(sm, cfg)
		if err != nil {
			return ErrBadSnapshot
		}
		meshes[sm.ID] = &meshState{
			id:         sm.ID,
			spec:       MeshSpec{Name: sm.Spec.Name, Vertices: cloneVertices(sm.Spec.Vertices), Indices: cloneIndices(sm.Spec.Indices)},
			bits:       sm.Bits,
			bound:      sm.Bound,
			generation: sm.Generation,
			encoded:    encoded,
		}
		names[sm.Spec.Name] = struct{}{}
	}
	if len(meshes) > cfg.MaxMeshes {
		return ErrBadSnapshot
	}

	type restoredCache struct {
		key   cacheKey
		chunk Chunk
	}
	restored := make([]restoredCache, 0, len(payload.CacheKeys))
	seen := make(map[cacheKey]struct{}, len(payload.CacheKeys))
	for _, sk := range payload.CacheKeys {
		m := meshes[sk.Mesh]
		if m == nil {
			return ErrBadSnapshot
		}
		key := cacheKey{mesh: sk.Mesh, generation: sk.Generation, chunk: sk.Chunk}
		if key.generation != m.generation || key.chunk < 0 || m.encoded == nil || key.chunk >= len(m.encoded.chunks) {
			return ErrBadSnapshot
		}
		if _, ok := seen[key]; ok {
			return ErrBadSnapshot
		}
		c := &m.encoded.chunks[key.chunk]
		if c.corrupt || !checksumOK(*c) {
			return ErrBadSnapshot
		}
		start := key.chunk * cfg.MaxChunkSize
		end := start + cfg.MaxChunkSize
		if end > len(m.spec.Vertices) {
			end = len(m.spec.Vertices)
		}
		decoded, err := decodeChunkData(c.data, start, end, c.vertices, c.triangles, m.bits, m.bound == 0)
		if err != nil {
			return ErrBadSnapshot
		}
		decoded.Index = key.chunk
		restored = append(restored, restoredCache{key: key, chunk: decoded})
		seen[key] = struct{}{}
	}
	if len(restored) > payload.CacheLimit {
		return ErrBadSnapshot
	}

	newCache := make(map[cacheKey]*list.Element, len(restored))
	newLRU := list.New()
	for _, item := range restored {
		elem := newLRU.PushFront(cacheEntry{key: item.key, chunk: cloneChunk(item.chunk)})
		newCache[item.key] = elem
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	q.cfg = cfg
	q.meshes = meshes
	q.nextID = payload.NextID

	q.cacheMu.Lock()
	q.cacheLimit = payload.CacheLimit
	q.cache = newCache
	q.lru = newLRU
	q.cacheStats = payload.CacheStats
	q.cacheStats.Entries = len(restored)
	q.cacheStats.Limit = payload.CacheLimit
	q.cacheMu.Unlock()
	return nil
}
