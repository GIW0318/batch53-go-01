package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

var (
	ErrInvalidShutter  = errors.New("invalid shutter angle")
	ErrInvalidViewport = errors.New("invalid viewport size")
	ErrTileCap         = errors.New("tile capacity exhausted")
	ErrInvalidCamera   = errors.New("invalid camera")
	ErrInvalidObject   = errors.New("invalid object id")
	ErrUnknownLayer    = errors.New("unknown render layer")
	ErrInvalidVelocity = errors.New("invalid velocity value")
	ErrLayerExcluded   = errors.New("layer excluded from motion blur")
	ErrInvalidRadius   = errors.New("invalid blur radius")
	ErrFrameIncomplete = errors.New("frame not prepared")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Layer names known to the planner.
const (
	LayerSky         = "sky"
	LayerUI          = "ui"
	LayerParticles   = "particles"
	LayerTransparent = "transparent"
	LayerOpaque      = "opaque"
)

// Vec2 is a screen space vector.
type Vec2 struct {
	X float64
	Y float64
}

// Vec3 is a world space position.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Camera is the camera identity of the current frame.
type Camera struct {
	ID       int
	Position Vec3
	Rotation Vec3
}

// VelocityKind distinguishes camera motion from object motion.
type VelocityKind int

const (
	VelocityCameraRotation VelocityKind = iota + 1
	VelocityCameraTranslation
	VelocityObject
)

// Velocity is one screen space velocity submission.
type Velocity struct {
	ObjectID string
	Kind     VelocityKind
	Layer    string
	Screen   Vec2
	Frame    uint64
}

// Tile is one motion blur tile after the maximum radius pass.
type Tile struct {
	X         int
	Y         int
	MaxRadius float64
	Tier      int
	Samples   int
}

// FrameResult is the outcome of one reconstruction.
type FrameResult struct {
	Frame        uint64
	ClearFrame   bool
	Tiles        []Tile
	TotalSamples int
}

// PlannerLimits carries the capacity and per-frame work limits. A zero field
// falls back to the corresponding default.
type PlannerLimits struct {
	MaxRadius          float64
	TileWidth          int
	TileHeight         int
	MaxSamplesPerTile  int
	MaxSamplesPerFrame int
	MaxTiles           int
}

const (
	DefaultMaxRadius          = 32.0
	DefaultTileWidth          = 16
	DefaultTileHeight         = 16
	DefaultMaxSamplesPerTile  = 8
	DefaultMaxSamplesPerFrame = 64
	DefaultMaxTiles           = 4096

	HardMaxRadius = 128.0
	HardMaxTiles  = 8192

	DefaultShutterAngle = 180.0
)

// FrameBudgetReport is the read-only usage summary of the current frame.
type FrameBudgetReport struct {
	Submissions   int
	PreparedFrame uint64
	Tiles         int
	TotalSamples  int
}

type preparedFrame struct {
	frame        uint64
	clearFrame   bool
	tiles        []Tile
	totalSamples int
	submissions  int
}

// MotionBlurPlanner plans the motion blur sampling of each frame.
type MotionBlurPlanner struct {
	mu sync.RWMutex

	limits PlannerLimits
	width  int
	height int
	cols   int
	rows   int
	tiles  int

	shutter   float64
	camera    Camera
	cameraSet bool

	excluded map[string]struct{}

	velocityFrame    uint64
	hasVelocityFrame bool
	submissions      int
	velocities       map[string]Velocity
	transparent      map[string]Velocity
	latest           map[string]Velocity

	cutPending  bool
	cutFrame    uint64
	cutFrameSet bool

	prepared *preparedFrame
}

// NewMotionBlurPlanner creates a planner, filling every zero limit with its
// documented default.
func NewMotionBlurPlanner(cfg PlannerLimits) *MotionBlurPlanner {
	return &MotionBlurPlanner{
		limits:      normalizeLimits(cfg),
		shutter:     DefaultShutterAngle,
		excluded:    make(map[string]struct{}),
		velocities:  make(map[string]Velocity),
		transparent: make(map[string]Velocity),
		latest:      make(map[string]Velocity),
	}
}

// Limits returns the effective capacity and work limits.
func (p *MotionBlurPlanner) Limits() PlannerLimits {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.limits
}

// SetViewport sets the render resolution used to lay out the tiles.
func (p *MotionBlurPlanner) SetViewport(width, height int) error {
	if width <= 0 || height <= 0 {
		return ErrInvalidViewport
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	cols, rows, count, ok := tileLayout(width, height, p.limits)
	if !ok {
		return ErrTileCap
	}
	if width != p.width || height != p.height {
		p.prepared = nil
	}
	p.width = width
	p.height = height
	p.cols = cols
	p.rows = rows
	p.tiles = count
	return nil
}

// TileCount returns the number of tiles of the current viewport.
func (p *MotionBlurPlanner) TileCount() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.tiles
}

// SetShutter sets the shutter angle in degrees.
func (p *MotionBlurPlanner) SetShutter(angleDeg float64) error {
	if math.IsNaN(angleDeg) || math.IsInf(angleDeg, 0) || angleDeg <= 0 || angleDeg > 360 {
		return ErrInvalidShutter
	}

	p.mu.Lock()
	p.shutter = angleDeg
	p.mu.Unlock()
	return nil
}

// ShutterAngle returns the effective shutter angle.
func (p *MotionBlurPlanner) ShutterAngle() float64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.shutter
}

// SetCamera selects the camera of the current frame.
func (p *MotionBlurPlanner) SetCamera(cam Camera) error {
	if cam.ID < 0 {
		return ErrInvalidCamera
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cameraSet && cam.ID != p.camera.ID {
		p.markCutLocked()
	}
	p.camera = cam
	p.cameraSet = true
	return nil
}

// CutCamera marks an explicit camera cut for the current camera.
func (p *MotionBlurPlanner) CutCamera(cameraID int) error {
	if cameraID < 0 {
		return ErrInvalidCamera
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if cameraID != p.camera.ID {
		return ErrInvalidCamera
	}
	p.markCutLocked()
	return nil
}

// SubmitVelocity records one screen space velocity for a frame.
func (p *MotionBlurPlanner) SubmitVelocity(v Velocity) error {
	if v.ObjectID == "" {
		return ErrInvalidObject
	}
	if !knownLayer(v.Layer) {
		return ErrUnknownLayer
	}
	if !finite(v.Screen.X) || !finite(v.Screen.Y) {
		return ErrInvalidVelocity
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, excluded := p.excluded[v.Layer]; excluded {
		return ErrLayerExcluded
	}
	if p.hasVelocityFrame && p.velocityFrame != v.Frame {
		p.clearVelocityHistoryLocked()
	}
	if !p.hasVelocityFrame {
		p.velocityFrame = v.Frame
		p.hasVelocityFrame = true
	}

	// An object has one effective velocity per frame. A later valid submission
	// replaces the previous one instead of extending the blur vector.
	delete(p.velocities, v.ObjectID)
	delete(p.transparent, v.ObjectID)
	if v.Layer == LayerTransparent {
		p.transparent[v.ObjectID] = v
	} else {
		p.velocities[v.ObjectID] = v
	}
	p.latest[v.ObjectID] = v
	p.submissions++
	return nil
}

// TileMax runs the per-tile maximum radius pass for a frame.
func (p *MotionBlurPlanner) TileMax(frame uint64) ([]Tile, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	clearFrame := false
	if p.cutPending || (p.cutFrameSet && p.cutFrame == frame) {
		// A cut frame is always a clear frame. Any pre-cut or same-frame
		// submissions are consumed here so they cannot leak into the new shot.
		p.clearVelocityHistoryLocked()
		p.cutPending = false
		p.cutFrame = frame
		p.cutFrameSet = true
		clearFrame = true
	}

	tiles := make([]Tile, p.tiles)
	radius := 0.0
	if !clearFrame {
		for _, v := range p.velocities {
			r := math.Hypot(v.Screen.X, v.Screen.Y)
			if r > radius {
				radius = r
			}
		}
		if math.IsInf(radius, 0) || radius > p.limits.MaxRadius {
			radius = p.limits.MaxRadius
		}
	}

	tier, samples := qualityTier(radius, p.limits.MaxRadius, p.limits.MaxSamplesPerTile)
	for i := range tiles {
		if p.cols > 0 {
			tiles[i].X = i % p.cols
			tiles[i].Y = i / p.cols
		}
		tiles[i].MaxRadius = radius
		tiles[i].Tier = tier
		tiles[i].Samples = samples
	}

	p.prepared = &preparedFrame{
		frame:        frame,
		clearFrame:   clearFrame,
		tiles:        cloneTiles(tiles),
		totalSamples: cappedSampleTotal(tiles, p.limits.MaxSamplesPerFrame),
		submissions:  p.submissions,
	}
	return cloneTiles(tiles), nil
}

// Reconstruct rebuilds the blur of a frame that has been prepared.
func (p *MotionBlurPlanner) Reconstruct(frame uint64) (FrameResult, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.prepared == nil || p.prepared.frame != frame {
		return FrameResult{}, ErrFrameIncomplete
	}

	tiles, total := applySampleBudget(p.prepared.tiles, p.limits.MaxSamplesPerFrame)
	return FrameResult{
		Frame:        frame,
		ClearFrame:   p.prepared.clearFrame,
		Tiles:        tiles,
		TotalSamples: total,
	}, nil
}

// Quality maps a blur radius to its sampling count.
func (p *MotionBlurPlanner) Quality(radius float64) (int, error) {
	if !finite(radius) || radius < 0 {
		return 0, ErrInvalidRadius
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	_, samples := qualityTier(radius, p.limits.MaxRadius, p.limits.MaxSamplesPerTile)
	return samples, nil
}

// ExcludeLayer removes a render layer from motion blur.
func (p *MotionBlurPlanner) ExcludeLayer(layer string) error {
	if !knownLayer(layer) {
		return ErrUnknownLayer
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.excluded[layer]; ok {
		return nil
	}

	p.excluded[layer] = struct{}{}
	removed := false
	for id, v := range p.velocities {
		if v.Layer == layer {
			delete(p.velocities, id)
			removed = true
		}
	}
	for id, v := range p.transparent {
		if v.Layer == layer {
			delete(p.transparent, id)
			removed = true
		}
	}
	for id, v := range p.latest {
		if v.Layer == layer {
			delete(p.latest, id)
			removed = true
		}
	}
	if removed {
		p.prepared = nil
	}
	return nil
}

// ExcludedLayers returns the excluded layers in ascending order.
func (p *MotionBlurPlanner) ExcludedLayers() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	layers := make([]string, 0, len(p.excluded))
	for layer := range p.excluded {
		layers = append(layers, layer)
	}
	sort.Strings(layers)
	return layers
}

// Query returns the latest accepted velocity of an object.
func (p *MotionBlurPlanner) Query(objectID string) (Velocity, bool) {
	if objectID == "" {
		return Velocity{}, false
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	v, ok := p.latest[objectID]
	return v, ok
}

// FrameBudget returns the current usage summary.
func (p *MotionBlurPlanner) FrameBudget() FrameBudgetReport {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.prepared != nil {
		return FrameBudgetReport{
			Submissions:   p.prepared.submissions,
			PreparedFrame: p.prepared.frame,
			Tiles:         len(p.prepared.tiles),
			TotalSamples:  p.prepared.totalSamples,
		}
	}
	return FrameBudgetReport{Submissions: p.submissions}
}

const (
	snapshotMagic   = "gsb-motion-blur-planner"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotPayload struct {
	Limits         PlannerLimits     `json:"limits"`
	ViewportWidth  int               `json:"viewport_width"`
	ViewportHeight int               `json:"viewport_height"`
	TileCount      int               `json:"tile_count"`
	Shutter        float64           `json:"shutter"`
	Camera         Camera            `json:"camera"`
	CameraSet      bool              `json:"camera_set"`
	Excluded       []string          `json:"excluded"`
	Submissions    int               `json:"submissions"`
	CutPending     bool              `json:"cut_pending"`
	CutFrame       uint64            `json:"cut_frame"`
	CutFrameSet    bool              `json:"cut_frame_set"`
	Prepared       *snapshotPrepared `json:"prepared,omitempty"`
}

type snapshotPrepared struct {
	Frame        uint64 `json:"frame"`
	ClearFrame   bool   `json:"clear_frame"`
	Tiles        []Tile `json:"tiles"`
	TotalSamples int    `json:"total_samples"`
	Submissions  int    `json:"submissions"`
}

// Snapshot serialises shutter, camera, viewport, tiles and excluded layers.
func (p *MotionBlurPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	excluded := make([]string, 0, len(p.excluded))
	for layer := range p.excluded {
		excluded = append(excluded, layer)
	}
	sort.Strings(excluded)

	payload := snapshotPayload{
		Limits:         p.limits,
		ViewportWidth:  p.width,
		ViewportHeight: p.height,
		TileCount:      p.tiles,
		Shutter:        p.shutter,
		Camera:         p.camera,
		CameraSet:      p.cameraSet,
		Excluded:       excluded,
		Submissions:    p.submissions,
		CutPending:     p.cutPending,
		CutFrame:       p.cutFrame,
		CutFrameSet:    p.cutFrameSet,
	}
	if p.prepared != nil {
		payload.Prepared = &snapshotPrepared{
			Frame:        p.prepared.frame,
			ClearFrame:   p.prepared.clearFrame,
			Tiles:        cloneTiles(p.prepared.tiles),
			TotalSamples: p.prepared.totalSamples,
			Submissions:  p.prepared.submissions,
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  json.RawMessage(raw),
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the current state with a previously taken snapshot.
func (p *MotionBlurPlanner) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	prepared, err := validateSnapshotPayload(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	excluded := make(map[string]struct{}, len(payload.Excluded))
	for _, layer := range payload.Excluded {
		excluded[layer] = struct{}{}
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.limits = payload.Limits
	p.width = payload.ViewportWidth
	p.height = payload.ViewportHeight
	p.cols, p.rows, p.tiles, _ = tileLayout(p.width, p.height, p.limits)
	p.shutter = payload.Shutter
	p.camera = payload.Camera
	p.cameraSet = payload.CameraSet
	p.excluded = excluded

	// Velocity history is deliberately not restored. In particular, a cut
	// marker can never resurrect vectors from the previous camera.
	p.velocityFrame = 0
	p.hasVelocityFrame = false
	p.submissions = payload.Submissions
	p.velocities = make(map[string]Velocity)
	p.transparent = make(map[string]Velocity)
	p.latest = make(map[string]Velocity)

	p.cutPending = payload.CutPending
	p.cutFrame = payload.CutFrame
	p.cutFrameSet = payload.CutFrameSet
	p.prepared = prepared
	return nil
}

func normalizeLimits(cfg PlannerLimits) PlannerLimits {
	if !finite(cfg.MaxRadius) || cfg.MaxRadius <= 0 {
		cfg.MaxRadius = DefaultMaxRadius
	} else if cfg.MaxRadius > HardMaxRadius {
		cfg.MaxRadius = HardMaxRadius
	}
	if cfg.TileWidth <= 0 {
		cfg.TileWidth = DefaultTileWidth
	}
	if cfg.TileHeight <= 0 {
		cfg.TileHeight = DefaultTileHeight
	}
	if cfg.MaxSamplesPerTile <= 0 {
		cfg.MaxSamplesPerTile = DefaultMaxSamplesPerTile
	}
	if cfg.MaxSamplesPerFrame <= 0 {
		cfg.MaxSamplesPerFrame = DefaultMaxSamplesPerFrame
	}
	if cfg.MaxTiles <= 0 {
		cfg.MaxTiles = DefaultMaxTiles
	} else if cfg.MaxTiles > HardMaxTiles {
		cfg.MaxTiles = HardMaxTiles
	}
	return cfg
}

func knownLayer(layer string) bool {
	switch layer {
	case LayerSky, LayerUI, LayerParticles, LayerTransparent, LayerOpaque:
		return true
	default:
		return false
	}
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func tileLayout(width, height int, limits PlannerLimits) (int, int, int, bool) {
	if width == 0 && height == 0 {
		return 0, 0, 0, true
	}
	if width <= 0 || height <= 0 || limits.TileWidth <= 0 || limits.TileHeight <= 0 || limits.MaxTiles <= 0 {
		return 0, 0, 0, false
	}

	cols := 1 + (width-1)/limits.TileWidth
	rows := 1 + (height-1)/limits.TileHeight
	if cols > limits.MaxTiles || rows > limits.MaxTiles || cols > limits.MaxTiles/rows {
		return 0, 0, 0, false
	}
	return cols, rows, cols * rows, true
}

func qualityTier(radius, maxRadius float64, maxSamples int) (int, int) {
	if maxSamples < 1 {
		maxSamples = 1
	}
	if radius <= 0 {
		return 0, 1
	}
	if maxSamples == 1 || radius >= maxRadius {
		return maxSamples - 1, maxSamples
	}

	samples := 1 + int((radius/maxRadius)*float64(maxSamples-1))
	if samples < 1 {
		samples = 1
	}
	if samples > maxSamples {
		samples = maxSamples
	}
	return samples - 1, samples
}

func cappedSampleTotal(tiles []Tile, budget int) int {
	if budget <= 0 {
		return 0
	}
	remaining := budget
	total := 0
	for _, tile := range tiles {
		samples := tile.Samples
		if samples < 1 {
			samples = 1
		}
		if samples >= remaining {
			total += remaining
			break
		}
		total += samples
		remaining -= samples
	}
	return total
}

func applySampleBudget(tiles []Tile, budget int) ([]Tile, int) {
	out := cloneTiles(tiles)
	if budget <= 0 {
		for i := range out {
			out[i].Samples = 0
		}
		return out, 0
	}

	// Reserve one clear sample per tile first. If the frame budget cannot even
	// cover the tile count, the prefix in scan order receives the samples and
	// the rest are truncated.
	if budget <= len(out) {
		for i := range out {
			if i < budget {
				out[i].Samples = 1
			} else {
				out[i].Samples = 0
			}
		}
		return out, budget
	}

	remaining := budget - len(out)
	total := len(out)
	for i := range out {
		desired := out[i].Samples
		if desired < 1 {
			desired = 1
		}
		out[i].Samples = 1
		extra := desired - 1
		if extra <= 0 || remaining <= 0 {
			continue
		}
		if extra > remaining {
			extra = remaining
		}
		out[i].Samples += extra
		total += extra
		remaining -= extra
	}
	return out, total
}

func cloneTiles(tiles []Tile) []Tile {
	if tiles == nil {
		return nil
	}
	out := make([]Tile, len(tiles))
	copy(out, tiles)
	return out
}

func (p *MotionBlurPlanner) clearVelocityHistoryLocked() {
	p.velocityFrame = 0
	p.hasVelocityFrame = false
	p.submissions = 0
	p.velocities = make(map[string]Velocity)
	p.transparent = make(map[string]Velocity)
	p.latest = make(map[string]Velocity)
}

func (p *MotionBlurPlanner) markCutLocked() {
	p.clearVelocityHistoryLocked()
	p.cutPending = true
	p.cutFrame = 0
	p.cutFrameSet = false
	p.prepared = nil
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return snapshotPayload{}, err
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return snapshotPayload{}, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return snapshotPayload{}, ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return snapshotPayload{}, err
	}
	return payload, nil
}

func validateSnapshotPayload(payload snapshotPayload) (*preparedFrame, error) {
	if !finite(payload.Shutter) || payload.Shutter <= 0 || payload.Shutter > 360 {
		return nil, ErrBadSnapshot
	}
	if payload.Camera.ID < 0 || payload.Submissions < 0 {
		return nil, ErrBadSnapshot
	}
	if payload.ViewportWidth < 0 || payload.ViewportHeight < 0 {
		return nil, ErrBadSnapshot
	}
	if (payload.ViewportWidth == 0) != (payload.ViewportHeight == 0) {
		return nil, ErrBadSnapshot
	}

	limits := payload.Limits
	if !finite(limits.MaxRadius) || limits.MaxRadius <= 0 || limits.MaxRadius > HardMaxRadius ||
		limits.TileWidth <= 0 || limits.TileHeight <= 0 ||
		limits.MaxSamplesPerTile <= 0 || limits.MaxSamplesPerFrame <= 0 ||
		limits.MaxTiles <= 0 || limits.MaxTiles > HardMaxTiles {
		return nil, ErrBadSnapshot
	}
	cols, _, count, ok := tileLayout(payload.ViewportWidth, payload.ViewportHeight, limits)
	if !ok || count != payload.TileCount {
		return nil, ErrBadSnapshot
	}

	seenExcluded := make(map[string]struct{}, len(payload.Excluded))
	for _, layer := range payload.Excluded {
		if !knownLayer(layer) {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := seenExcluded[layer]; duplicate {
			return nil, ErrBadSnapshot
		}
		seenExcluded[layer] = struct{}{}
	}

	if payload.Prepared == nil {
		return nil, nil
	}
	if payload.Prepared.Submissions < 0 || len(payload.Prepared.Tiles) != count {
		return nil, ErrBadSnapshot
	}
	for i, tile := range payload.Prepared.Tiles {
		if cols > 0 && (tile.X != i%cols || tile.Y != i/cols) {
			return nil, ErrBadSnapshot
		}
		if !finite(tile.MaxRadius) || tile.MaxRadius < 0 || tile.MaxRadius > limits.MaxRadius ||
			tile.Tier < 0 || tile.Samples < 1 {
			return nil, ErrBadSnapshot
		}
	}
	if cappedSampleTotal(payload.Prepared.Tiles, limits.MaxSamplesPerFrame) != payload.Prepared.TotalSamples {
		return nil, ErrBadSnapshot
	}
	tiles := cloneTiles(payload.Prepared.Tiles)
	return &preparedFrame{
		frame:        payload.Prepared.Frame,
		clearFrame:   payload.Prepared.ClearFrame,
		tiles:        tiles,
		totalSamples: payload.Prepared.TotalSamples,
		submissions:  payload.Prepared.Submissions,
	}, nil
}
