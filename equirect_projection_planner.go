package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidLayout   = errors.New("invalid projection layout")
	ErrNoLayout        = errors.New("projection layout not set")
	ErrUnknownFace     = errors.New("unknown cube face")
	ErrDuplicateFace   = errors.New("cube face already projected")
	ErrMissingFace     = errors.New("cube face missing")
	ErrBudgetExceeded  = errors.New("face resample budget exceeded")
	ErrInvalidViewport = errors.New("invalid viewport")
	ErrInvalidPoleRows = errors.New("invalid pole row count")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// FaceID identifies one cube face by its fixed orientation.
type FaceID string

// The six fixed cube faces.
const (
	FacePosX FaceID = "px"
	FaceNegX FaceID = "nx"
	FacePosY FaceID = "py"
	FaceNegY FaceID = "ny"
	FacePosZ FaceID = "pz"
	FaceNegZ FaceID = "nz"
)

// FaceSides is the number of edges of one cube face.
const FaceSides = 4

// AllFaces lists the six faces in stable order.
var AllFaces = []FaceID{FacePosX, FaceNegX, FacePosY, FaceNegY, FacePosZ, FaceNegZ}

// Defaults applied when ProjectionConfig leaves a field unset.
const (
	DefaultMaxFaceSize = 1024
	DefaultMaxPadding  = 32
	DefaultMaxLevels   = 6
	DefaultFaceBudget  = 1 << 20
	DefaultMaxPoleRows = 64
	DefaultMinFaceSize = 8
)

// ProjectionConfig carries the per planner limits.
type ProjectionConfig struct {
	MaxFaceSize int
	MaxPadding  int
	MaxLevels   int
	FaceBudget  int
	MaxPoleRows int
}

// ProjectionLayout describes the cube face grid and viewport levels.
type ProjectionLayout struct {
	FaceSize int
	Padding  int
	Levels   int
}

// Viewport is one viewing direction and field of view.
type Viewport struct {
	YawDeg   float64
	PitchDeg float64
	FovDeg   float64
}

// FaceInfo reports one generated cube face.
type FaceInfo struct {
	ID      FaceID
	Size    int
	Padding int
	Version int
	Samples int
}

// SeamEdge describes the padding needed on one face edge.
type SeamEdge struct {
	Face  FaceID
	Side  int
	Width int
}

// PolePlan describes how the polar rows are resampled.
type PolePlan struct {
	Rows          int
	CapRows       int
	SamplesPerRow int
}

// EquirectProjectionPlanner plans cube faces and viewport levels for a panorama.
type EquirectProjectionPlanner struct {
	cfg ProjectionConfig
}

// NewEquirectProjectionPlanner creates a planner with the supplied limits.
func NewEquirectProjectionPlanner(cfg ProjectionConfig) *EquirectProjectionPlanner {
	return &EquirectProjectionPlanner{cfg: cfg}
}

// SetLayout installs the cube face layout.
func (p *EquirectProjectionPlanner) SetLayout(l ProjectionLayout) error {
	return errNotImplemented
}

// ProjectFace generates and registers one cube face.
func (p *EquirectProjectionPlanner) ProjectFace(id FaceID) (FaceInfo, error) {
	return FaceInfo{}, errNotImplemented
}

// SeamPadding returns the padding plan for every face edge.
func (p *EquirectProjectionPlanner) SeamPadding() ([]SeamEdge, error) {
	return nil, errNotImplemented
}

// PoleFilter returns the resampling plan for the polar rows.
func (p *EquirectProjectionPlanner) PoleFilter(rows int) (PolePlan, error) {
	return PolePlan{}, errNotImplemented
}

// LodForViewport selects a face resolution level for a viewport.
func (p *EquirectProjectionPlanner) LodForViewport(vp Viewport) (int, error) {
	return 0, errNotImplemented
}

// FaceMap returns a copy of the generated face table.
func (p *EquirectProjectionPlanner) FaceMap() (map[FaceID]FaceInfo, error) {
	return nil, errNotImplemented
}

// Validate checks that the layout and all six faces are ready.
func (p *EquirectProjectionPlanner) Validate() error {
	return errNotImplemented
}

// Query reports one generated face.
func (p *EquirectProjectionPlanner) Query(id FaceID) (FaceInfo, error) {
	return FaceInfo{}, errNotImplemented
}

// Snapshot serializes the layout and generated faces.
func (p *EquirectProjectionPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner state from a snapshot payload.
func (p *EquirectProjectionPlanner) Restore(data []byte) error {
	return errNotImplemented
}
