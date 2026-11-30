package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// MotionBlurPlanner plans the motion blur sampling of each frame.
type MotionBlurPlanner struct{}

// NewMotionBlurPlanner creates a planner, filling every zero limit with its
// documented default.
func NewMotionBlurPlanner(cfg PlannerLimits) *MotionBlurPlanner {
	return &MotionBlurPlanner{}
}

// Limits returns the effective capacity and work limits.
func (p *MotionBlurPlanner) Limits() PlannerLimits {
	return PlannerLimits{}
}

// SetViewport sets the render resolution used to lay out the tiles.
func (p *MotionBlurPlanner) SetViewport(width, height int) error {
	return errNotImplemented
}

// TileCount returns the number of tiles of the current viewport.
func (p *MotionBlurPlanner) TileCount() int {
	return 0
}

// SetShutter sets the shutter angle in degrees.
func (p *MotionBlurPlanner) SetShutter(angleDeg float64) error {
	return errNotImplemented
}

// ShutterAngle returns the effective shutter angle.
func (p *MotionBlurPlanner) ShutterAngle() float64 {
	return 0
}

// SetCamera selects the camera of the current frame.
func (p *MotionBlurPlanner) SetCamera(cam Camera) error {
	return errNotImplemented
}

// CutCamera marks an explicit camera cut for the current camera.
func (p *MotionBlurPlanner) CutCamera(cameraID int) error {
	return errNotImplemented
}

// SubmitVelocity records one screen space velocity for a frame.
func (p *MotionBlurPlanner) SubmitVelocity(v Velocity) error {
	return errNotImplemented
}

// TileMax runs the per-tile maximum radius pass for a frame.
func (p *MotionBlurPlanner) TileMax(frame uint64) ([]Tile, error) {
	return nil, errNotImplemented
}

// Reconstruct rebuilds the blur of a frame that has been prepared.
func (p *MotionBlurPlanner) Reconstruct(frame uint64) (FrameResult, error) {
	return FrameResult{}, errNotImplemented
}

// Quality maps a blur radius to its sampling count.
func (p *MotionBlurPlanner) Quality(radius float64) (int, error) {
	return 0, errNotImplemented
}

// ExcludeLayer removes a render layer from motion blur.
func (p *MotionBlurPlanner) ExcludeLayer(layer string) error {
	return errNotImplemented
}

// ExcludedLayers returns the excluded layers in ascending order.
func (p *MotionBlurPlanner) ExcludedLayers() []string {
	return nil
}

// Query returns the latest accepted velocity of an object.
func (p *MotionBlurPlanner) Query(objectID string) (Velocity, bool) {
	return Velocity{}, false
}

// FrameBudget returns the current usage summary.
func (p *MotionBlurPlanner) FrameBudget() FrameBudgetReport {
	return FrameBudgetReport{}
}

// Snapshot serialises shutter, camera, viewport, tiles and excluded layers.
func (p *MotionBlurPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the current state with a previously taken snapshot.
func (p *MotionBlurPlanner) Restore(data []byte) error {
	return errNotImplemented
}
