package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidKeyColor   = errors.New("invalid key color")
	ErrInvalidShot       = errors.New("invalid shot name")
	ErrUnknownShot       = errors.New("unknown shot")
	ErrTooFewSamples     = errors.New("too few background samples")
	ErrNoKeyColor        = errors.New("key color not set")
	ErrMatteTooLarge     = errors.New("matte resolution exceeds limit")
	ErrDimensionMismatch = errors.New("frame or matte dimension mismatch")
	ErrAllTransparent    = errors.New("frame is fully transparent after keying")
	ErrSceneCut          = errors.New("frame starts a new scene")
	ErrInvalidEdgeRadius = errors.New("invalid edge refine radius")
	ErrInvalidDespill    = errors.New("invalid despill iteration count")
	ErrInvalidLightWrap  = errors.New("invalid light wrap strength")
	ErrLockedShot        = errors.New("shot is locked")
	ErrAlreadyLocked     = errors.New("shot already locked")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Defaults applied when MatteConfig leaves a field unset.
const (
	DefaultMinSamples       = 8
	DefaultMaxPixels        = 4096
	DefaultMaxEdgeRadius    = 8
	DefaultMaxDespillRounds = 4
	DefaultMaxLightWrap     = 1.0
)

// MatteConfig carries the per planner limits.
type MatteConfig struct {
	MinSamples       int
	MaxPixels        int
	MaxEdgeRadius    int
	MaxDespillRounds int
	MaxLightWrap     float64
}

// RGB is one normalized color sample.
type RGB struct {
	R float64
	G float64
	B float64
}

// Frame is one decoded image plane.
type Frame struct {
	Width    int
	Height   int
	Pixels   []RGB
	SceneCut bool
}

// Matte is one alpha plane produced for a shot.
type Matte struct {
	Shot    string
	Width   int
	Height  int
	Alpha   []float64
	Version int
}

// SampleResult reports the estimated background key and its uniformity.
type SampleResult struct {
	KeyColor   RGB
	Uniformity float64
	Samples    int
}

// ShotInfo reports the current parameters of one shot.
type ShotInfo struct {
	Shot          string
	KeyColor      RGB
	MatteVersion  int
	Locked        bool
	Sampled       bool
	Uniformity    float64
	EdgeRadius    int
	DespillRounds int
}

// MatteExtractionPlanner plans keying and matte refinement per shot.
type MatteExtractionPlanner struct {
	cfg MatteConfig
}

// NewMatteExtractionPlanner creates a planner with the supplied limits.
func NewMatteExtractionPlanner(cfg MatteConfig) *MatteExtractionPlanner {
	return &MatteExtractionPlanner{cfg: cfg}
}

// SetKeyColor sets the key color of a shot, creating the shot when needed.
func (p *MatteExtractionPlanner) SetKeyColor(shot string, c RGB) error {
	return errNotImplemented
}

// SampleBackground estimates the key color from background samples.
func (p *MatteExtractionPlanner) SampleBackground(shot string, points []RGB) (SampleResult, error) {
	return SampleResult{}, errNotImplemented
}

// BuildMatte builds an alpha plane for one frame of a shot.
func (p *MatteExtractionPlanner) BuildMatte(shot string, f Frame) (Matte, error) {
	return Matte{}, errNotImplemented
}

// RefineEdge refines the alpha plane along its edges.
func (p *MatteExtractionPlanner) RefineEdge(shot string, m Matte, radius int) (Matte, error) {
	return Matte{}, errNotImplemented
}

// Despill removes key color spill from the edge band of one frame.
func (p *MatteExtractionPlanner) Despill(shot string, m Matte, f Frame, iterations int) (Frame, error) {
	return Frame{}, errNotImplemented
}

// LightWrap mixes background light into one edge color sample.
func (p *MatteExtractionPlanner) LightWrap(shot string, edge RGB, bg RGB, strength float64) (RGB, error) {
	return RGB{}, errNotImplemented
}

// Composite blends a foreground frame over a background frame with a matte.
func (p *MatteExtractionPlanner) Composite(shot string, fg Frame, bg Frame, m Matte) (Frame, error) {
	return Frame{}, errNotImplemented
}

// LockShot freezes the automatic keying parameters of a shot.
func (p *MatteExtractionPlanner) LockShot(shot string) error {
	return errNotImplemented
}

// Query reports the current parameters of one shot.
func (p *MatteExtractionPlanner) Query(shot string) (ShotInfo, error) {
	return ShotInfo{}, errNotImplemented
}

// Snapshot serializes every shot of the planner.
func (p *MatteExtractionPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner state from a snapshot payload.
func (p *MatteExtractionPlanner) Restore(data []byte) error {
	return errNotImplemented
}
