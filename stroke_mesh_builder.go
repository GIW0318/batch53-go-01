package task

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidStyle      = errors.New("invalid stroke style")
	ErrInvalidPath       = errors.New("invalid path")
	ErrDuplicatePath     = errors.New("duplicate path name")
	ErrPathNotFound      = errors.New("path not found")
	ErrPathLimit         = errors.New("path limit reached")
	ErrSegmentLimit      = errors.New("segment limit reached")
	ErrMeshLimit         = errors.New("mesh vertex limit reached")
	ErrInvalidTolerance  = errors.New("invalid flattening tolerance")
	ErrInvalidTransform  = errors.New("invalid transform")
	ErrInvalidCacheLimit = errors.New("invalid cache limit")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// SegmentKind identifies the geometry of one path segment.
type SegmentKind int

const (
	SegmentLine SegmentKind = iota
	SegmentQuad
	SegmentCubic
)

// JoinStyle selects the geometry used where two segments meet.
type JoinStyle int

const (
	JoinMiter JoinStyle = iota
	JoinBevel
	JoinRound
)

// CapStyle selects the geometry used at the two ends of an open path.
type CapStyle int

const (
	CapButt CapStyle = iota
	CapRound
	CapSquare
)

// Defaults applied when the builder configuration leaves a field unset.
const (
	DefaultMaxPaths           = 128
	DefaultMaxSegmentsPerPath = 1024
	DefaultMaxVertices        = 65536
	DefaultCacheLimit         = 32
	DefaultTolerance          = 0.25
	HardMaxPaths              = 1024
	HardMaxSegmentsPerPath    = 4096
	HardMaxVertices           = 262144
	HardMaxCacheLimit         = 4096
	MaxTolerance              = 16.0
)

const (
	snapshotVersion = 1
	geomEpsilon     = 1e-12
	maxFlattenDepth = 30
	maxSnapshotSize = 64 << 20
)

// Vec2 is a point or offset in path space.
type Vec2 struct {
	X float64
	Y float64
}

// Segment is one line, quadratic or cubic piece of a path.
type Segment struct {
	Kind   SegmentKind
	P0, P1 Vec2
	P2, P3 Vec2
}

// Path is a named sequence of segments.
type Path struct {
	Name     string
	Segments []Segment
	Closed   bool
}

// PathID identifies one registered path.
type PathID string

// StrokeStyle is the global stroking configuration.
type StrokeStyle struct {
	Width      float64
	Join       JoinStyle
	Cap        CapStyle
	MiterLimit float64
	Dash       []float64
	DashOffset float64
}

// Transform maps path space onto mesh space.
type Transform struct {
	Scale            float64
	OffsetX, OffsetY float64
}

// Mesh is the triangle output of one path or of all paths.
type Mesh struct {
	Vertices []Vec2
	Indices  []int
}

// CacheStats reports the stroke geometry cache.
type CacheStats struct {
	Hits      int
	Misses    int
	Evictions int
	Entries   int
	Limit     int
}

// BuilderConfig carries the hard limits of the builder.
type BuilderConfig struct {
	MaxPaths           int
	MaxSegmentsPerPath int
	MaxVertices        int
	CacheLimit         int
	Tolerance          float64
}

type pathState struct {
	id      PathID
	path    Path
	version uint64
	mu      sync.Mutex
}

type cacheKey struct {
	path   PathID
	digest [sha256.Size]byte
}

type cacheEntry struct {
	mesh  Mesh
	seq   uint64
	scale float64
}

// StrokeMeshBuilder owns the paths, the style and the geometry cache.
type StrokeMeshBuilder struct {
	mu sync.Mutex

	cfg       BuilderConfig
	style     StrokeStyle
	tolerance float64

	paths      map[PathID]*pathState
	order      []PathID
	versionSeq uint64

	cache     map[cacheKey]*cacheEntry
	cacheSeq  uint64
	hits      int
	misses    int
	evictions int
}

// NewStrokeMeshBuilder builds an empty builder with the given limits.
func NewStrokeMeshBuilder(cfg BuilderConfig) *StrokeMeshBuilder {
	cfg = normalizeConfig(cfg)
	return &StrokeMeshBuilder{
		cfg:       cfg,
		style:     defaultStyle(),
		tolerance: cfg.Tolerance,
		paths:     make(map[PathID]*pathState),
		cache:     make(map[cacheKey]*cacheEntry),
	}
}

func defaultStyle() StrokeStyle {
	return StrokeStyle{Width: 1, Join: JoinMiter, Cap: CapButt, MiterLimit: 4}
}

func normalizeConfig(cfg BuilderConfig) BuilderConfig {
	switch {
	case cfg.MaxPaths <= 0:
		cfg.MaxPaths = DefaultMaxPaths
	case cfg.MaxPaths > HardMaxPaths:
		cfg.MaxPaths = HardMaxPaths
	}
	switch {
	case cfg.MaxSegmentsPerPath <= 0:
		cfg.MaxSegmentsPerPath = DefaultMaxSegmentsPerPath
	case cfg.MaxSegmentsPerPath > HardMaxSegmentsPerPath:
		cfg.MaxSegmentsPerPath = HardMaxSegmentsPerPath
	}
	switch {
	case cfg.MaxVertices <= 0:
		cfg.MaxVertices = DefaultMaxVertices
	case cfg.MaxVertices > HardMaxVertices:
		cfg.MaxVertices = HardMaxVertices
	}
	switch {
	case cfg.CacheLimit <= 0:
		cfg.CacheLimit = DefaultCacheLimit
	case cfg.CacheLimit > HardMaxCacheLimit:
		cfg.CacheLimit = HardMaxCacheLimit
	}
	if !validTolerance(cfg.Tolerance) {
		cfg.Tolerance = DefaultTolerance
	}
	return cfg
}

func validTolerance(tol float64) bool {
	return tol > 0 && tol <= MaxTolerance && isFinite(tol)
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func validPoint(p Vec2) bool {
	return isFinite(p.X) && isFinite(p.Y)
}

func validateStyle(style StrokeStyle) error {
	if !isFinite(style.Width) || style.Width <= 0 {
		return ErrInvalidStyle
	}
	if style.Join < JoinMiter || style.Join > JoinRound {
		return ErrInvalidStyle
	}
	if style.Cap < CapButt || style.Cap > CapSquare {
		return ErrInvalidStyle
	}
	if !isFinite(style.MiterLimit) || style.MiterLimit < 1 {
		return ErrInvalidStyle
	}
	if !isFinite(style.DashOffset) {
		return ErrInvalidStyle
	}
	if len(style.Dash) != 0 {
		if len(style.Dash)%2 != 0 {
			return ErrInvalidStyle
		}
		for _, d := range style.Dash {
			if !isFinite(d) || d <= 0 {
				return ErrInvalidStyle
			}
		}
	}
	return nil
}

func validatePath(path Path, maxSegments int) error {
	if strings.TrimSpace(path.Name) == "" || len(path.Segments) == 0 {
		return ErrInvalidPath
	}
	if len(path.Segments) > maxSegments {
		return ErrSegmentLimit
	}
	for _, seg := range path.Segments {
		if seg.Kind < SegmentLine || seg.Kind > SegmentCubic {
			return ErrInvalidPath
		}
		if !validPoint(seg.P0) || !validPoint(seg.P1) || !validPoint(seg.P2) || !validPoint(seg.P3) {
			return ErrInvalidPath
		}
	}
	return nil
}

func validateTransform(transform Transform) error {
	if !isFinite(transform.Scale) || transform.Scale <= 0 ||
		!isFinite(transform.OffsetX) || !isFinite(transform.OffsetY) {
		return ErrInvalidTransform
	}
	return nil
}

func cloneStyle(style StrokeStyle) StrokeStyle {
	out := style
	if style.Dash != nil {
		out.Dash = append([]float64(nil), style.Dash...)
	}
	return out
}

func clonePath(path Path) Path {
	out := path
	out.Segments = append([]Segment(nil), path.Segments...)
	return out
}

func cloneMesh(mesh Mesh) Mesh {
	return Mesh{
		Vertices: append([]Vec2(nil), mesh.Vertices...),
		Indices:  append([]int(nil), mesh.Indices...),
	}
}

// SetStyle validates and replaces the stroking style.
func (b *StrokeMeshBuilder) SetStyle(style StrokeStyle) error {
	if err := validateStyle(style); err != nil {
		return err
	}
	copied := cloneStyle(style)
	b.mu.Lock()
	b.style = copied
	b.clearCacheLocked(false)
	b.mu.Unlock()
	return nil
}

// AddPath registers one path and returns its identifier.
func (b *StrokeMeshBuilder) AddPath(path Path) (PathID, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := validatePath(path, b.cfg.MaxSegmentsPerPath); err != nil {
		return "", err
	}
	id := PathID(path.Name)
	if _, exists := b.paths[id]; exists {
		return "", ErrDuplicatePath
	}
	if len(b.paths) >= b.cfg.MaxPaths {
		return "", ErrPathLimit
	}

	copied := clonePath(path)
	b.versionSeq++
	state := &pathState{id: id, path: copied, version: b.versionSeq}
	b.paths[id] = state
	b.order = append(b.order, id)
	return id, nil
}

// Build tessellates one path into a triangle mesh.
func (b *StrokeMeshBuilder) Build(path PathID, transform Transform) (Mesh, error) {
	if err := validateTransform(transform); err != nil {
		return Mesh{}, err
	}

	b.mu.Lock()
	state, ok := b.paths[path]
	style := cloneStyle(b.style)
	tol := b.tolerance
	cfg := b.cfg
	b.mu.Unlock()
	if !ok {
		return Mesh{}, ErrPathNotFound
	}
	if !isFinite(style.Width*transform.Scale) || style.Width*transform.Scale <= 0 {
		return Mesh{}, ErrInvalidTransform
	}

	state.mu.Lock()
	defer state.mu.Unlock()

	digest := geometryDigest(state, style, tol, transform.Scale)
	key := cacheKey{path: path, digest: digest}

	b.mu.Lock()
	entry, hit := b.cache[key]
	if hit && b.cfg.CacheLimit > 0 {
		b.hits++
		b.cacheSeq++
		entry.seq = b.cacheSeq
		mesh := cloneMesh(entry.mesh)
		b.mu.Unlock()
		return translateMesh(mesh, transform.OffsetX, transform.OffsetY), nil
	}
	b.misses++
	b.mu.Unlock()

	mesh, err := buildPathMesh(&state.path, style, tol, transform.Scale, cfg)
	if err != nil {
		return Mesh{}, err
	}

	b.mu.Lock()
	if b.cfg.CacheLimit > 0 && b.paths[path] == state &&
		stylesEqual(b.style, style) && b.tolerance == tol {
		b.insertCacheLocked(key, mesh, transform.Scale)
	}
	b.mu.Unlock()

	return translateMesh(cloneMesh(mesh), transform.OffsetX, transform.OffsetY), nil
}

func stylesEqual(a, b StrokeStyle) bool {
	if a.Width != b.Width || a.Join != b.Join || a.Cap != b.Cap ||
		a.MiterLimit != b.MiterLimit || a.DashOffset != b.DashOffset ||
		len(a.Dash) != len(b.Dash) {
		return false
	}
	for i := range a.Dash {
		if a.Dash[i] != b.Dash[i] {
			return false
		}
	}
	return true
}

func translateMesh(mesh Mesh, x, y float64) Mesh {
	for i := range mesh.Vertices {
		mesh.Vertices[i].X += x
		mesh.Vertices[i].Y += y
	}
	return mesh
}

func (b *StrokeMeshBuilder) insertCacheLocked(key cacheKey, mesh Mesh, scale float64) {
	if b.cfg.CacheLimit <= 0 {
		return
	}
	if _, exists := b.cache[key]; !exists {
		for len(b.cache) >= b.cfg.CacheLimit {
			b.evictOldestLocked()
		}
		b.cacheSeq++
		b.cache[key] = &cacheEntry{mesh: cloneMesh(mesh), seq: b.cacheSeq, scale: scale}
	}
}

func (b *StrokeMeshBuilder) evictOldestLocked() {
	var oldest cacheKey
	found := false
	var oldestSeq uint64
	for key, entry := range b.cache {
		if !found || entry.seq < oldestSeq {
			oldest = key
			oldestSeq = entry.seq
			found = true
		}
	}
	if found {
		delete(b.cache, oldest)
		b.evictions++
	}
}

func (b *StrokeMeshBuilder) clearCacheLocked(countEvictions bool) {
	if countEvictions {
		b.evictions += len(b.cache)
	}
	clear(b.cache)
}

// BuildAll tessellates every registered path into one mesh.
func (b *StrokeMeshBuilder) BuildAll(transform Transform) (Mesh, error) {
	if err := validateTransform(transform); err != nil {
		return Mesh{}, err
	}
	b.mu.Lock()
	order := append([]PathID(nil), b.order...)
	maxVertices := b.cfg.MaxVertices
	b.mu.Unlock()

	all := Mesh{}
	for _, id := range order {
		mesh, err := b.Build(id, transform)
		if err != nil {
			return Mesh{}, err
		}
		if len(all.Vertices)+len(mesh.Vertices) > maxVertices {
			return Mesh{}, ErrMeshLimit
		}
		offset := len(all.Vertices)
		all.Vertices = append(all.Vertices, mesh.Vertices...)
		for _, idx := range mesh.Indices {
			all.Indices = append(all.Indices, idx+offset)
		}
	}
	return all, nil
}

// Measure returns the centre line length of one path in path space.
func (b *StrokeMeshBuilder) Measure(path PathID) (float64, error) {
	b.mu.Lock()
	state, ok := b.paths[path]
	b.mu.Unlock()
	if !ok {
		return 0, ErrPathNotFound
	}

	total := 0.0
	segs := state.path.Segments
	for _, seg := range segs {
		total += segmentArcLength(seg)
	}
	if state.path.Closed && len(segs) != 0 {
		total += distance(segs[len(segs)-1].endPoint(), segs[0].P0)
	}
	return total, nil
}

// SetTolerance replaces the arc length flattening tolerance.
func (b *StrokeMeshBuilder) SetTolerance(tol float64) error {
	if !validTolerance(tol) {
		return ErrInvalidTolerance
	}
	b.mu.Lock()
	b.tolerance = tol
	b.clearCacheLocked(false)
	b.mu.Unlock()
	return nil
}

// CacheStats reports the current cache counters.
func (b *StrokeMeshBuilder) CacheStats() CacheStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return CacheStats{
		Hits:      b.hits,
		Misses:    b.misses,
		Evictions: b.evictions,
		Entries:   len(b.cache),
		Limit:     b.cfg.CacheLimit,
	}
}

// Invalidate drops the cached geometry of one path.
func (b *StrokeMeshBuilder) Invalidate(path PathID) error {
	for {
		b.mu.Lock()
		state := b.paths[path]
		b.mu.Unlock()
		if state == nil {
			return ErrPathNotFound
		}

		state.mu.Lock()
		b.mu.Lock()
		if b.paths[path] != state {
			b.mu.Unlock()
			state.mu.Unlock()
			continue
		}
		for key := range b.cache {
			if key.path == path {
				delete(b.cache, key)
			}
		}
		b.mu.Unlock()
		state.mu.Unlock()
		return nil
	}
}

// SetCacheLimit changes how many built paths may stay cached.
func (b *StrokeMeshBuilder) SetCacheLimit(n int) error {
	if n < 0 || n > HardMaxCacheLimit {
		return ErrInvalidCacheLimit
	}
	b.mu.Lock()
	b.cfg.CacheLimit = n
	for len(b.cache) > n {
		b.evictOldestLocked()
	}
	b.mu.Unlock()
	return nil
}

// HitTest reports whether a point in path space falls inside the stroke band.
func (b *StrokeMeshBuilder) HitTest(path PathID, p Vec2) (bool, error) {
	b.mu.Lock()
	state, ok := b.paths[path]
	style := cloneStyle(b.style)
	tol := b.tolerance
	maxVertices := b.cfg.MaxVertices
	b.mu.Unlock()
	if !ok {
		return false, ErrPathNotFound
	}
	if !validPoint(p) {
		return false, nil
	}

	half := style.Width / 2
	if half <= 0 {
		return false, nil
	}
	hitTol := tol
	if scaled := half / 8; scaled < hitTol {
		hitTol = scaled
	}
	if hitTol < 1e-5 {
		hitTol = 1e-5
	}
	center, err := buildCenterline(&state.path, hitTol, maxVertices)
	if err != nil {
		return false, err
	}
	spans, err := dashSpans(center.total, style, center.closed, maxVertices)
	if err != nil {
		return false, err
	}

	for i := 0; i < center.edgeCount(); i++ {
		a := center.pts[i]
		b := center.pts[(i+1)%len(center.pts)]
		dist, t := pointSegmentDistance(p, a, b)
		if dist > half+1e-9 {
			continue
		}
		if len(spans) == 0 {
			return true, nil
		}
		pos := center.cum[i] + t*(center.cum[i+1]-center.cum[i])
		if inSpans(spans, pos) {
			return true, nil
		}
	}

	if len(center.pts) == 1 && style.Width > 0 {
		dist := distance(p, center.pts[0])
		if dist <= half+1e-9 {
			if len(spans) == 0 || inSpans(spans, 0) {
				return true, nil
			}
		}
	}
	return false, nil
}

// Snapshot serialises the style, paths, tolerance and cache keys.
func (b *StrokeMeshBuilder) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	payload := snapshotPayload{
		Version:     snapshotVersion,
		Config:      b.cfg,
		Style:       cloneStyle(b.style),
		Tolerance:   b.tolerance,
		NextVersion: b.versionSeq,
		CacheLimit:  b.cfg.CacheLimit,
		CacheSeq:    b.cacheSeq,
		Stats: CacheStats{
			Hits:      b.hits,
			Misses:    b.misses,
			Evictions: b.evictions,
		},
	}
	for _, id := range b.order {
		state := b.paths[id]
		if state == nil {
			continue
		}
		payload.Paths = append(payload.Paths, snapshotPath{
			ID:      state.id,
			Path:    clonePath(state.path),
			Version: state.version,
		})
	}

	type orderedEntry struct {
		key   cacheKey
		entry *cacheEntry
	}
	entries := make([]orderedEntry, 0, len(b.cache))
	for key, entry := range b.cache {
		entries = append(entries, orderedEntry{key: key, entry: entry})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].key.path != entries[j].key.path {
			return entries[i].key.path < entries[j].key.path
		}
		return hex.EncodeToString(entries[i].key.digest[:]) < hex.EncodeToString(entries[j].key.digest[:])
	})
	for _, item := range entries {
		if !isFinite(item.entry.scale) || item.entry.scale <= 0 {
			continue
		}
		payload.Cache = append(payload.Cache, snapshotCache{
			Path:  item.key.path,
			Key:   hex.EncodeToString(item.key.digest[:]),
			Scale: item.entry.scale,
			Mesh:  cloneMesh(item.entry.mesh),
			Seq:   item.entry.seq,
		})
	}

	checksum, err := snapshotChecksum(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	payload.Checksum = checksum
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the builder state from a snapshot payload.
func (b *StrokeMeshBuilder) Restore(data []byte) error {
	if len(data) == 0 || len(data) > maxSnapshotSize {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	checksum := payload.Checksum
	payload.Checksum = ""
	wantChecksum, err := snapshotChecksum(payload)
	if err != nil || checksum == "" || checksum != wantChecksum {
		return ErrBadSnapshot
	}
	cfg, err := validateSnapshotConfig(payload.Config)
	if err != nil {
		return ErrBadSnapshot
	}
	if payload.CacheLimit != cfg.CacheLimit {
		return ErrBadSnapshot
	}
	style := cloneStyle(payload.Style)
	if err := validateStyle(style); err != nil {
		return ErrBadSnapshot
	}
	if !validTolerance(payload.Tolerance) {
		return ErrBadSnapshot
	}
	if len(payload.Paths) > cfg.MaxPaths {
		return ErrBadSnapshot
	}

	paths := make(map[PathID]*pathState, len(payload.Paths))
	order := make([]PathID, 0, len(payload.Paths))
	seen := make(map[PathID]struct{}, len(payload.Paths))
	var maxVersion uint64
	for _, snap := range payload.Paths {
		if snap.ID == "" || PathID(snap.Path.Name) != snap.ID || snap.Version == 0 {
			return ErrBadSnapshot
		}
		if _, exists := seen[snap.ID]; exists {
			return ErrBadSnapshot
		}
		if err := validatePath(snap.Path, cfg.MaxSegmentsPerPath); err != nil {
			return ErrBadSnapshot
		}
		state := &pathState{id: snap.ID, path: clonePath(snap.Path), version: snap.Version}
		seen[snap.ID] = struct{}{}
		paths[snap.ID] = state
		order = append(order, snap.ID)
		if snap.Version > maxVersion {
			maxVersion = snap.Version
		}
	}
	if payload.NextVersion < maxVersion {
		return ErrBadSnapshot
	}
	if payload.Stats.Hits < 0 || payload.Stats.Misses < 0 || payload.Stats.Evictions < 0 {
		return ErrBadSnapshot
	}

	cache := make(map[cacheKey]*cacheEntry, len(payload.Cache))
	if len(payload.Cache) > cfg.CacheLimit || len(payload.Cache) > HardMaxCacheLimit {
		return ErrBadSnapshot
	}
	var maxSeq uint64
	for _, snap := range payload.Cache {
		state := paths[snap.Path]
		if state == nil || !isFinite(snap.Scale) || snap.Scale <= 0 || snap.Seq == 0 {
			return ErrBadSnapshot
		}
		if err := validateMesh(snap.Mesh, cfg.MaxVertices); err != nil {
			return ErrBadSnapshot
		}
		rawKey, err := hex.DecodeString(snap.Key)
		if err != nil || len(rawKey) != sha256.Size {
			return ErrBadSnapshot
		}
		var digest [sha256.Size]byte
		copy(digest[:], rawKey)
		if digest != geometryDigest(state, style, payload.Tolerance, snap.Scale) {
			return ErrBadSnapshot
		}
		key := cacheKey{path: snap.Path, digest: digest}
		if _, exists := cache[key]; exists {
			return ErrBadSnapshot
		}
		cache[key] = &cacheEntry{mesh: cloneMesh(snap.Mesh), seq: snap.Seq, scale: snap.Scale}
		if snap.Seq > maxSeq {
			maxSeq = snap.Seq
		}
	}
	if payload.CacheSeq < maxSeq {
		return ErrBadSnapshot
	}

	b.mu.Lock()
	b.cfg = cfg
	b.style = style
	b.tolerance = payload.Tolerance
	b.paths = paths
	b.order = order
	b.versionSeq = payload.NextVersion
	b.cache = cache
	b.cacheSeq = payload.CacheSeq
	b.hits = payload.Stats.Hits
	b.misses = payload.Stats.Misses
	b.evictions = payload.Stats.Evictions
	b.mu.Unlock()
	return nil
}

func (seg Segment) endPoint() Vec2 {
	switch seg.Kind {
	case SegmentLine:
		return seg.P1
	case SegmentQuad:
		return seg.P2
	case SegmentCubic:
		return seg.P3
	default:
		return seg.P3
	}
}

type snapshotPayload struct {
	Version     int             `json:"version"`
	Config      BuilderConfig   `json:"config"`
	Style       StrokeStyle     `json:"style"`
	Tolerance   float64         `json:"tolerance"`
	NextVersion uint64          `json:"next_version"`
	Paths       []snapshotPath  `json:"paths"`
	CacheLimit  int             `json:"cache_limit"`
	CacheSeq    uint64          `json:"cache_seq"`
	Cache       []snapshotCache `json:"cache"`
	Stats       CacheStats      `json:"stats"`
	Checksum    string          `json:"checksum"`
}

type snapshotPath struct {
	ID      PathID `json:"id"`
	Path    Path   `json:"path"`
	Version uint64 `json:"version"`
}

type snapshotCache struct {
	Path  PathID  `json:"path"`
	Key   string  `json:"key"`
	Scale float64 `json:"scale"`
	Mesh  Mesh    `json:"mesh"`
	Seq   uint64  `json:"seq"`
}

func snapshotChecksum(payload snapshotPayload) (string, error) {
	payload.Checksum = ""
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func validateSnapshotConfig(cfg BuilderConfig) (BuilderConfig, error) {
	if cfg.MaxPaths <= 0 || cfg.MaxPaths > HardMaxPaths ||
		cfg.MaxSegmentsPerPath <= 0 || cfg.MaxSegmentsPerPath > HardMaxSegmentsPerPath ||
		cfg.MaxVertices <= 0 || cfg.MaxVertices > HardMaxVertices ||
		cfg.CacheLimit < 0 || cfg.CacheLimit > HardMaxCacheLimit ||
		!validTolerance(cfg.Tolerance) {
		return BuilderConfig{}, ErrBadSnapshot
	}
	return cfg, nil
}

func validateMesh(mesh Mesh, maxVertices int) error {
	if len(mesh.Vertices) > maxVertices || len(mesh.Indices)%3 != 0 {
		return ErrBadSnapshot
	}
	for _, v := range mesh.Vertices {
		if !validPoint(v) {
			return ErrBadSnapshot
		}
	}
	for _, idx := range mesh.Indices {
		if idx < 0 || idx >= len(mesh.Vertices) {
			return ErrBadSnapshot
		}
	}
	return nil
}

func geometryDigest(state *pathState, style StrokeStyle, tolerance, scale float64) [sha256.Size]byte {
	h := sha256.New()
	var buf [8]byte
	writeUint := func(v uint64) {
		binary.LittleEndian.PutUint64(buf[:], v)
		_, _ = h.Write(buf[:])
	}
	writeFloat := func(v float64) {
		writeUint(math.Float64bits(v))
	}
	writeString := func(s string) {
		writeUint(uint64(len(s)))
		_, _ = h.Write([]byte(s))
	}

	writeUint(state.version)
	writeString(state.path.Name)
	if state.path.Closed {
		writeUint(1)
	} else {
		writeUint(0)
	}
	writeUint(uint64(len(state.path.Segments)))
	for _, seg := range state.path.Segments {
		writeUint(uint64(seg.Kind))
		writeFloat(seg.P0.X)
		writeFloat(seg.P0.Y)
		writeFloat(seg.P1.X)
		writeFloat(seg.P1.Y)
		writeFloat(seg.P2.X)
		writeFloat(seg.P2.Y)
		writeFloat(seg.P3.X)
		writeFloat(seg.P3.Y)
	}
	writeFloat(style.Width)
	writeUint(uint64(style.Join))
	writeUint(uint64(style.Cap))
	writeFloat(style.MiterLimit)
	writeUint(uint64(len(style.Dash)))
	for _, d := range style.Dash {
		writeFloat(d)
	}
	writeFloat(style.DashOffset)
	writeFloat(tolerance)
	writeFloat(scale)

	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

// buildPathMesh turns one path into a triangle mesh in scaled path space.
func buildPathMesh(path *Path, style StrokeStyle, tolerance, scale float64, cfg BuilderConfig) (Mesh, error) {
	width := style.Width * scale
	if !isFinite(width) || width <= 0 {
		return Mesh{}, ErrInvalidTransform
	}
	pathTol := tolerance / scale
	if !isFinite(pathTol) || pathTol <= 0 {
		pathTol = geomEpsilon
	}

	center, err := buildCenterline(path, pathTol, cfg.MaxVertices)
	if err != nil {
		return Mesh{}, err
	}
	if len(center.pts) == 0 || center.total <= geomEpsilon {
		return Mesh{}, nil
	}

	for i := range center.pts {
		center.pts[i].X *= scale
		center.pts[i].Y *= scale
	}
	for i := range center.cum {
		center.cum[i] *= scale
	}
	center.total *= scale
	scaledTol := tolerance
	half := width / 2

	scaledStyle := style
	if len(style.Dash) != 0 {
		scaledStyle.Dash = make([]float64, len(style.Dash))
		for i, d := range style.Dash {
			scaledStyle.Dash[i] = d * scale
		}
		scaledStyle.DashOffset = style.DashOffset * scale
	}
	spans, err := dashSpans(center.total, scaledStyle, center.closed, cfg.MaxVertices)
	if err != nil {
		return Mesh{}, err
	}

	mb := &meshBuilder{maxVertices: cfg.MaxVertices}
	if len(spans) == 1 && spans[0].start <= geomEpsilon && spans[0].end >= center.total-geomEpsilon {
		if err := strokePolyline(mb, center.pts, center.closed, style, half, scaledTol); err != nil {
			return Mesh{}, err
		}
		if !center.closed {
			if err := addCaps(mb, center.pts, style.Cap, half, scaledTol); err != nil {
				return Mesh{}, err
			}
		}
		return Mesh{Vertices: mb.vertices, Indices: mb.indices}, nil
	}

	for _, span := range spans {
		run := sampleCenterline(center, span.start, span.end)
		if len(run) < 2 {
			continue
		}
		if err := strokePolyline(mb, run, false, style, half, scaledTol); err != nil {
			return Mesh{}, err
		}
		if err := addCaps(mb, run, style.Cap, half, scaledTol); err != nil {
			return Mesh{}, err
		}
	}
	return Mesh{Vertices: mb.vertices, Indices: mb.indices}, nil
}

type centerline struct {
	pts    []Vec2
	cum    []float64
	closed bool
	total  float64
}

func (c centerline) edgeCount() int {
	if len(c.pts) < 2 {
		return 0
	}
	if c.closed {
		return len(c.pts)
	}
	return len(c.pts) - 1
}

func buildCenterline(path *Path, tolerance float64, maxPoints int) (centerline, error) {
	if len(path.Segments) == 0 {
		return centerline{}, nil
	}
	points := make([]Vec2, 0, len(path.Segments)+1)
	used := 0
	appendPoint := func(p Vec2) error {
		if len(points) != 0 && distance(points[len(points)-1], p) <= geomEpsilon {
			return nil
		}
		points = append(points, p)
		used++
		if used > maxPoints {
			return ErrMeshLimit
		}
		return nil
	}

	for _, seg := range path.Segments {
		if degenerateSegment(seg) {
			continue
		}
		flat, err := flattenSegment(seg, tolerance, maxPoints-used)
		if err != nil {
			return centerline{}, err
		}
		for _, p := range flat {
			if err := appendPoint(p); err != nil {
				return centerline{}, err
			}
		}
	}
	if len(points) == 0 {
		return centerline{}, nil
	}

	closed := path.Closed
	if closed && len(points) > 1 && distance(points[0], points[len(points)-1]) <= geomEpsilon {
		points = points[:len(points)-1]
	}
	c := centerline{pts: points, closed: closed}
	c.cum = make([]float64, c.edgeCount()+1)
	for i := 0; i < c.edgeCount(); i++ {
		c.cum[i+1] = c.cum[i] + distance(c.pts[i], c.pts[(i+1)%len(c.pts)])
	}
	c.total = c.cum[len(c.cum)-1]
	return c, nil
}

func degenerateSegment(seg Segment) bool {
	switch seg.Kind {
	case SegmentLine:
		return distance(seg.P0, seg.P1) <= geomEpsilon
	case SegmentQuad:
		return distance(seg.P0, seg.P1) <= geomEpsilon &&
			distance(seg.P0, seg.P2) <= geomEpsilon
	case SegmentCubic:
		return distance(seg.P0, seg.P1) <= geomEpsilon &&
			distance(seg.P0, seg.P2) <= geomEpsilon &&
			distance(seg.P0, seg.P3) <= geomEpsilon
	default:
		return false
	}
}

func flattenSegment(seg Segment, tolerance float64, remaining int) ([]Vec2, error) {
	switch seg.Kind {
	case SegmentLine:
		if distance(seg.P0, seg.P1) <= geomEpsilon {
			return []Vec2{seg.P0}, nil
		}
		return []Vec2{seg.P0, seg.P1}, nil
	case SegmentQuad:
		out := []Vec2{seg.P0}
		if err := flattenQuad(seg.P0, seg.P1, seg.P2, tolerance, 0, &out, remaining); err != nil {
			return nil, err
		}
		return out, nil
	case SegmentCubic:
		out := []Vec2{seg.P0}
		if err := flattenCubic(seg.P0, seg.P1, seg.P2, seg.P3, tolerance, 0, &out, remaining); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, ErrInvalidPath
	}
}

func flattenQuad(p0, p1, p2 Vec2, tolerance float64, depth int, out *[]Vec2, remaining int) error {
	d1, t1 := pointLineProjection(p1, p0, p2)
	flat := d1 <= tolerance && t1 >= -1e-12 && t1 <= 1+1e-12
	if depth >= maxFlattenDepth || flat {
		return appendFlattened(out, p2, remaining)
	}
	p01 := midpoint(p0, p1)
	p12 := midpoint(p1, p2)
	mid := midpoint(p01, p12)
	if err := flattenQuad(p0, p01, mid, tolerance, depth+1, out, remaining); err != nil {
		return err
	}
	return flattenQuad(mid, p12, p2, tolerance, depth+1, out, remaining)
}

func flattenCubic(p0, p1, p2, p3 Vec2, tolerance float64, depth int, out *[]Vec2, remaining int) error {
	d1, t1 := pointLineProjection(p1, p0, p3)
	d2, t2 := pointLineProjection(p2, p0, p3)
	flat := math.Max(d1, d2) <= tolerance &&
		t1 >= -1e-12 && t1 <= 1+1e-12 && t2 >= -1e-12 && t2 <= 1+1e-12
	if depth >= maxFlattenDepth || flat {
		return appendFlattened(out, p3, remaining)
	}
	p01 := midpoint(p0, p1)
	p12 := midpoint(p1, p2)
	p23 := midpoint(p2, p3)
	p012 := midpoint(p01, p12)
	p123 := midpoint(p12, p23)
	mid := midpoint(p012, p123)
	if err := flattenCubic(p0, p01, p012, mid, tolerance, depth+1, out, remaining); err != nil {
		return err
	}
	return flattenCubic(mid, p123, p23, p3, tolerance, depth+1, out, remaining)
}

func appendFlattened(out *[]Vec2, p Vec2, remaining int) error {
	if remaining < 0 || len(*out) >= remaining {
		return ErrMeshLimit
	}
	*out = append(*out, p)
	return nil
}

func midpoint(a, b Vec2) Vec2 {
	return Vec2{X: (a.X + b.X) / 2, Y: (a.Y + b.Y) / 2}
}

func segmentArcLength(seg Segment) float64 {
	switch seg.Kind {
	case SegmentLine:
		return distance(seg.P0, seg.P1)
	case SegmentQuad:
		return adaptiveLength(func(t float64) Vec2 {
			u := 1 - t
			return Vec2{
				X: 2*u*(seg.P1.X-seg.P0.X) + 2*t*(seg.P2.X-seg.P1.X),
				Y: 2*u*(seg.P1.Y-seg.P0.Y) + 2*t*(seg.P2.Y-seg.P1.Y),
			}
		})
	case SegmentCubic:
		return adaptiveLength(func(t float64) Vec2 {
			u := 1 - t
			return Vec2{
				X: 3*u*u*(seg.P1.X-seg.P0.X) + 6*u*t*(seg.P2.X-seg.P1.X) + 3*t*t*(seg.P3.X-seg.P2.X),
				Y: 3*u*u*(seg.P1.Y-seg.P0.Y) + 6*u*t*(seg.P2.Y-seg.P1.Y) + 3*t*t*(seg.P3.Y-seg.P2.Y),
			}
		})
	default:
		return 0
	}
}

func adaptiveLength(speed func(float64) Vec2) float64 {
	const eps = 1e-10
	var rec func(a, b, fa, fm, fb, whole float64, depth int) float64
	rec = func(a, b, fa, fm, fb, whole float64, depth int) float64 {
		mid := (a + b) / 2
		leftMid := (a + mid) / 2
		rightMid := (mid + b) / 2
		fl := vectorLength(speed(leftMid))
		fr := vectorLength(speed(rightMid))
		left := (mid - a) * (fa + 4*fl + fm) / 6
		right := (b - mid) * (fm + 4*fr + fb) / 6
		if depth <= 0 || math.Abs(left+right-whole) <= 15*eps {
			return left + right + (left+right-whole)/15
		}
		return rec(a, mid, fa, fl, fm, left, depth-1) + rec(mid, b, fm, fr, fb, right, depth-1)
	}
	fa := vectorLength(speed(0))
	fm := vectorLength(speed(0.5))
	fb := vectorLength(speed(1))
	whole := (fa + 4*fm + fb) / 6
	return rec(0, 1, fa, fm, fb, whole, 18)
}

type dashSpan struct {
	start float64
	end   float64
}

func dashSpans(length float64, style StrokeStyle, closed bool, maxSpans int) ([]dashSpan, error) {
	if length <= geomEpsilon {
		return nil, nil
	}
	if len(style.Dash) == 0 {
		return []dashSpan{{start: 0, end: length}}, nil
	}
	period := 0.0
	for _, d := range style.Dash {
		period += d
	}
	if !isFinite(period) || period <= 0 {
		return nil, ErrInvalidStyle
	}
	if len(style.Dash) > maxSpans {
		return nil, ErrMeshLimit
	}

	offset := style.DashOffset
	if closed {
		// A closed contour consumes the whole perimeter before returning to the
		// first segment. Carrying that phase remainder into the first segment
		// avoids starting a second, fresh dash at the seam.
		offset += length
	}
	offset = positiveMod(offset, period)

	cycleCount := math.Ceil(length / period)
	if !isFinite(cycleCount) || cycleCount > float64(maxSpans+4) {
		return nil, ErrMeshLimit
	}
	maxCycles := int(cycleCount) + 4
	spans := make([]dashSpan, 0, maxCycles)
	kStart := -1
	if closed {
		kStart = 0
	}
	for k := kStart; k <= maxCycles; k++ {
		patternPos := 0.0
		for i := 0; i < len(style.Dash); i += 2 {
			a := patternPos
			b := patternPos + style.Dash[i]
			start := offset + a + float64(k)*period
			end := offset + b + float64(k)*period
			patternPos += style.Dash[i] + style.Dash[i+1]
			if end <= geomEpsilon || start >= length-geomEpsilon {
				continue
			}
			if start < 0 {
				start = 0
			}
			if end > length {
				end = length
			}
			if end > start+geomEpsilon {
				spans = append(spans, dashSpan{start: start, end: end})
				if len(spans) > maxSpans {
					return nil, ErrMeshLimit
				}
			}
		}
	}
	if closed && len(spans) == 0 {
		// The contour is shorter than the leading gap. Its closure still has to
		// carry a visible dash, so wrap the first solid run onto the start.
		start := positiveMod(offset, length)
		end := start + style.Dash[0]
		if end <= length {
			spans = append(spans, dashSpan{start: start, end: end})
		} else {
			spans = append(spans, dashSpan{start: start, end: length})
			wrapped := end - length
			if wrapped > length {
				wrapped = length
			}
			if wrapped > geomEpsilon {
				spans = append(spans, dashSpan{start: 0, end: wrapped})
			}
		}
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start == spans[j].start {
			return spans[i].end < spans[j].end
		}
		return spans[i].start < spans[j].start
	})
	merged := spans[:0]
	for _, span := range spans {
		if len(merged) != 0 && span.start <= merged[len(merged)-1].end+geomEpsilon {
			if span.end > merged[len(merged)-1].end {
				merged[len(merged)-1].end = span.end
			}
			continue
		}
		merged = append(merged, span)
	}
	return merged, nil
}

func positiveMod(v, period float64) float64 {
	r := math.Mod(v, period)
	if r < 0 {
		r += period
	}
	return r
}

func sampleCenterline(center centerline, start, end float64) []Vec2 {
	if end <= start+geomEpsilon {
		return nil
	}
	if start < 0 {
		start = 0
	}
	if end > center.total {
		end = center.total
	}
	out := make([]Vec2, 0, len(center.pts))
	out = append(out, pointAt(center, start))
	for i := 1; i < len(center.cum)-1; i++ {
		if center.cum[i] > start+geomEpsilon && center.cum[i] < end-geomEpsilon {
			out = append(out, center.pts[i%len(center.pts)])
		}
	}
	out = append(out, pointAt(center, end))
	return dedupePoints(out)
}

func pointAt(center centerline, s float64) Vec2 {
	if center.total <= geomEpsilon {
		return center.pts[0]
	}
	if s <= 0 {
		return center.pts[0]
	}
	if s >= center.total {
		if center.closed {
			return center.pts[0]
		}
		return center.pts[len(center.pts)-1]
	}
	edges := center.edgeCount()
	idx := sort.Search(edges, func(i int) bool { return center.cum[i+1] > s })
	if idx >= edges {
		idx = edges - 1
	}
	a := center.pts[idx]
	b := center.pts[(idx+1)%len(center.pts)]
	segLen := center.cum[idx+1] - center.cum[idx]
	if segLen <= geomEpsilon {
		return a
	}
	t := (s - center.cum[idx]) / segLen
	return Vec2{X: a.X + (b.X-a.X)*t, Y: a.Y + (b.Y-a.Y)*t}
}

func dedupePoints(points []Vec2) []Vec2 {
	if len(points) < 2 {
		return points
	}
	out := points[:1]
	for _, p := range points[1:] {
		if distance(out[len(out)-1], p) > geomEpsilon {
			out = append(out, p)
		}
	}
	return out
}

func inSpans(spans []dashSpan, pos float64) bool {
	i := sort.Search(len(spans), func(i int) bool { return spans[i].end >= pos-geomEpsilon })
	if i >= len(spans) {
		return false
	}
	return pos >= spans[i].start-geomEpsilon && pos <= spans[i].end+geomEpsilon
}

type meshBuilder struct {
	vertices    []Vec2
	indices     []int
	maxVertices int
}

func (mb *meshBuilder) addVertex(v Vec2) (int, error) {
	if len(mb.vertices) >= mb.maxVertices {
		return 0, ErrMeshLimit
	}
	idx := len(mb.vertices)
	mb.vertices = append(mb.vertices, v)
	return idx, nil
}

func (mb *meshBuilder) addTriangle(a, b, c int) {
	mb.indices = append(mb.indices, a, b, c)
}

func (mb *meshBuilder) addQuad(a, b, c, d Vec2) error {
	ia, err := mb.addVertex(a)
	if err != nil {
		return err
	}
	ib, err := mb.addVertex(b)
	if err != nil {
		return err
	}
	ic, err := mb.addVertex(c)
	if err != nil {
		return err
	}
	id, err := mb.addVertex(d)
	if err != nil {
		return err
	}
	mb.addTriangle(ia, ib, ic)
	mb.addTriangle(ia, ic, id)
	return nil
}

func strokePolyline(mb *meshBuilder, points []Vec2, closed bool, style StrokeStyle, half, tolerance float64) error {
	points = dedupePoints(points)
	if len(points) < 2 {
		return nil
	}
	if closed && len(points) > 2 && distance(points[0], points[len(points)-1]) <= geomEpsilon {
		points = points[:len(points)-1]
	}
	if len(points) < 2 {
		return nil
	}

	edges := len(points) - 1
	if closed {
		edges = len(points)
	}
	for i := 0; i < edges; i++ {
		a := points[i]
		b := points[(i+1)%len(points)]
		if distance(a, b) <= geomEpsilon {
			continue
		}
		if err := addSegmentQuad(mb, a, b, half); err != nil {
			return err
		}
	}

	joinStart, joinEnd := 1, len(points)-2
	if closed {
		joinStart, joinEnd = 0, len(points)-1
	}
	for i := joinStart; i <= joinEnd; i++ {
		prev := points[(i-1+len(points))%len(points)]
		cur := points[i]
		next := points[(i+1)%len(points)]
		d0 := normalize(sub(cur, prev))
		d1 := normalize(sub(next, cur))
		if vectorLength(d0) <= geomEpsilon || vectorLength(d1) <= geomEpsilon {
			continue
		}
		if err := addJoin(mb, cur, d0, d1, half, style, tolerance); err != nil {
			return err
		}
	}
	return nil
}

func addSegmentQuad(mb *meshBuilder, a, b Vec2, half float64) error {
	d := normalize(sub(b, a))
	n := Vec2{X: -d.Y * half, Y: d.X * half}
	l0 := Vec2{X: a.X + n.X, Y: a.Y + n.Y}
	l1 := Vec2{X: b.X + n.X, Y: b.Y + n.Y}
	r1 := Vec2{X: b.X - n.X, Y: b.Y - n.Y}
	r0 := Vec2{X: a.X - n.X, Y: a.Y - n.Y}
	return mb.addQuad(l0, l1, r1, r0)
}

func addJoin(mb *meshBuilder, p, d0, d1 Vec2, half float64, style StrokeStyle, tolerance float64) error {
	cross := cross(d0, d1)
	dot := clamp(d0.X*d1.X+d0.Y*d1.Y, -1, 1)
	if math.Abs(cross) <= 1e-10 {
		if dot >= 0 {
			return nil
		}
		return addRoundFan(mb, p, math.Atan2(d0.Y, d0.X)-math.Pi/2, math.Pi, half, tolerance)
	}

	n0 := Vec2{X: -d0.Y * half, Y: d0.X * half}
	n1 := Vec2{X: -d1.Y * half, Y: d1.X * half}
	left0 := Vec2{X: p.X + n0.X, Y: p.Y + n0.Y}
	left1 := Vec2{X: p.X + n1.X, Y: p.Y + n1.Y}
	right0 := Vec2{X: p.X - n0.X, Y: p.Y - n0.Y}
	right1 := Vec2{X: p.X - n1.X, Y: p.Y - n1.Y}

	outer0, outer1 := left0, left1
	inner0, inner1 := right0, right1
	if cross < 0 {
		outer0, outer1 = right0, right1
		inner0, inner1 = left0, left1
	}

	switch style.Join {
	case JoinMiter:
		m, ok := lineIntersection(outer0, d0, outer1, d1)
		ratio := math.Inf(1)
		if ok {
			ratio = distance(m, p) / half
		}
		if !ok || !isFinite(ratio) || ratio > style.MiterLimit+1e-9 {
			return addBevelJoin(mb, p, left0, left1, right0, right1)
		}
		ia, err := mb.addVertex(outer0)
		if err != nil {
			return err
		}
		ib, err := mb.addVertex(outer1)
		if err != nil {
			return err
		}
		im, err := mb.addVertex(m)
		if err != nil {
			return err
		}
		mb.addTriangle(ia, ib, im)
		return addJoinInner(mb, p, inner0, inner1)
	case JoinBevel:
		return addBevelJoin(mb, p, left0, left1, right0, right1)
	case JoinRound:
		if err := addJoinInner(mb, p, inner0, inner1); err != nil {
			return err
		}
		startAngle := math.Atan2(outer0.Y-p.Y, outer0.X-p.X)
		delta := math.Acos(dot)
		if cross < 0 {
			delta = -delta
		}
		return addRoundFan(mb, p, startAngle, delta, half, tolerance)
	default:
		return ErrInvalidStyle
	}
}

func addJoinInner(mb *meshBuilder, p, a, b Vec2) error {
	center, err := mb.addVertex(p)
	if err != nil {
		return err
	}
	ia, err := mb.addVertex(a)
	if err != nil {
		return err
	}
	ib, err := mb.addVertex(b)
	if err != nil {
		return err
	}
	mb.addTriangle(center, ia, ib)
	return nil
}

func addBevelJoin(mb *meshBuilder, p, left0, left1, right0, right1 Vec2) error {
	center, err := mb.addVertex(p)
	if err != nil {
		return err
	}
	il0, err := mb.addVertex(left0)
	if err != nil {
		return err
	}
	il1, err := mb.addVertex(left1)
	if err != nil {
		return err
	}
	ir0, err := mb.addVertex(right0)
	if err != nil {
		return err
	}
	ir1, err := mb.addVertex(right1)
	if err != nil {
		return err
	}
	mb.addTriangle(center, il0, il1)
	mb.addTriangle(center, ir0, ir1)
	return nil
}

func addRoundFan(mb *meshBuilder, center Vec2, startAngle, delta, radius, tolerance float64) error {
	steps := roundSteps(radius, tolerance, math.Abs(delta))
	if steps < 1 {
		return nil
	}
	ic, err := mb.addVertex(center)
	if err != nil {
		return err
	}
	prev := Vec2{
		X: center.X + radius*math.Cos(startAngle),
		Y: center.Y + radius*math.Sin(startAngle),
	}
	iprev, err := mb.addVertex(prev)
	if err != nil {
		return err
	}
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		angle := startAngle + delta*t
		next := Vec2{
			X: center.X + radius*math.Cos(angle),
			Y: center.Y + radius*math.Sin(angle),
		}
		inext, err := mb.addVertex(next)
		if err != nil {
			return err
		}
		mb.addTriangle(ic, iprev, inext)
		iprev = inext
	}
	return nil
}

func roundSteps(radius, tolerance, angle float64) int {
	if radius <= geomEpsilon || angle <= geomEpsilon {
		return 0
	}
	stepAngle := math.Pi / 2
	if tolerance > 0 && tolerance < radius {
		stepAngle = 2 * math.Acos(clamp(1-tolerance/radius, -1, 1))
	}
	if !isFinite(stepAngle) || stepAngle <= 1e-6 {
		stepAngle = 1e-3
	}
	steps := int(math.Ceil(angle / stepAngle))
	if steps < 2 {
		steps = 2
	}
	if steps > 4096 {
		steps = 4096
	}
	return steps
}

func addCaps(mb *meshBuilder, points []Vec2, capStyle CapStyle, half, tolerance float64) error {
	points = dedupePoints(points)
	if len(points) < 2 {
		return nil
	}
	startDir := normalize(sub(points[1], points[0]))
	endDir := normalize(sub(points[len(points)-1], points[len(points)-2]))
	switch capStyle {
	case CapButt:
		return nil
	case CapSquare:
		if err := addSquareCap(mb, points[0], startDir, half, true); err != nil {
			return err
		}
		return addSquareCap(mb, points[len(points)-1], endDir, half, false)
	case CapRound:
		if err := addRoundCap(mb, points[0], startDir, half, tolerance, true); err != nil {
			return err
		}
		return addRoundCap(mb, points[len(points)-1], endDir, half, tolerance, false)
	default:
		return ErrInvalidStyle
	}
}

func addSquareCap(mb *meshBuilder, p, d Vec2, half float64, start bool) error {
	n := Vec2{X: -d.Y * half, Y: d.X * half}
	ext := p
	if start {
		ext = Vec2{X: p.X - d.X*half, Y: p.Y - d.Y*half}
	} else {
		ext = Vec2{X: p.X + d.X*half, Y: p.Y + d.Y*half}
	}
	return mb.addQuad(
		Vec2{X: p.X + n.X, Y: p.Y + n.Y},
		Vec2{X: ext.X + n.X, Y: ext.Y + n.Y},
		Vec2{X: ext.X - n.X, Y: ext.Y - n.Y},
		Vec2{X: p.X - n.X, Y: p.Y - n.Y},
	)
}

func addRoundCap(mb *meshBuilder, p, d Vec2, half, tolerance float64, start bool) error {
	n := Vec2{X: -d.Y * half, Y: d.X * half}
	startAngle := math.Atan2(n.Y, n.X)
	delta := math.Pi
	if !start {
		delta = -math.Pi
	}
	return addRoundFan(mb, p, startAngle, delta, half, tolerance)
}

func lineIntersection(p, r, q, s Vec2) (Vec2, bool) {
	den := cross(r, s)
	if math.Abs(den) <= 1e-12 {
		return Vec2{}, false
	}
	qp := sub(q, p)
	t := cross(qp, s) / den
	return Vec2{X: p.X + r.X*t, Y: p.Y + r.Y*t}, true
}

func pointSegmentDistance(p, a, b Vec2) (float64, float64) {
	ab := sub(b, a)
	length2 := dot(ab, ab)
	if length2 <= geomEpsilon*geomEpsilon {
		return distance(p, a), 0
	}
	t := clamp(dot(sub(p, a), ab)/length2, 0, 1)
	closest := Vec2{X: a.X + ab.X*t, Y: a.Y + ab.Y*t}
	return distance(p, closest), t
}

func pointLineProjection(p, a, b Vec2) (float64, float64) {
	ab := sub(b, a)
	length2 := dot(ab, ab)
	if length2 <= geomEpsilon*geomEpsilon {
		return distance(p, a), 0
	}
	t := dot(sub(p, a), ab) / length2
	proj := Vec2{X: a.X + ab.X*t, Y: a.Y + ab.Y*t}
	return distance(p, proj), t
}

func distance(a, b Vec2) float64 {
	return math.Hypot(a.X-b.X, a.Y-b.Y)
}

func vectorLength(v Vec2) float64 {
	return math.Hypot(v.X, v.Y)
}

func normalize(v Vec2) Vec2 {
	l := vectorLength(v)
	if l <= geomEpsilon {
		return Vec2{}
	}
	return Vec2{X: v.X / l, Y: v.Y / l}
}

func sub(a, b Vec2) Vec2 {
	return Vec2{X: a.X - b.X, Y: a.Y - b.Y}
}

func dot(a, b Vec2) float64 {
	return a.X*b.X + a.Y*b.Y
}

func cross(a, b Vec2) float64 {
	return a.X*b.Y - a.Y*b.X
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
