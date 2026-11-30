package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidLight     = errors.New("invalid light specification")
	ErrDuplicateLight   = errors.New("light already registered")
	ErrUnknownLight     = errors.New("unknown light")
	ErrInvalidScale     = errors.New("invalid light scale")
	ErrLightCap         = errors.New("light capacity exhausted")
	ErrInvalidRoughness = errors.New("invalid roughness")
	ErrMissingTable     = errors.New("ltc table not baked")
	ErrInvalidObject    = errors.New("invalid object id")
	ErrObjectCap        = errors.New("per-object light capacity exhausted")
	ErrNoLights         = errors.New("object has no assigned lights")
	ErrEvaluationBudget = errors.New("per-frame evaluation budget exhausted")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Vec3 is a position or direction in world space.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// LightShape is the geometric primitive of an area light.
type LightShape int

const (
	ShapeRect LightShape = iota + 1
	ShapeDisk
	ShapeSegment
)

// RoughnessBuckets is the number of roughness buckets per shape.
const RoughnessBuckets = 4

// LightSpec is the registered description of one area light.
type LightSpec struct {
	ID       string
	Shape    LightShape
	Position Vec3
	Scale    Vec3
	Energy   float64
	Radius   float64
}

// TableKey identifies a linear transform cosine table.
type TableKey struct {
	Shape  LightShape
	Bucket int
}

// LtcTable is the state of one linear transform cosine table.
type LtcTable struct {
	Key        TableKey
	Generation uint64
	Size       int
	Ready      bool
}

// Shade is the evaluated contribution of an object light list.
type Shade struct {
	Diffuse  float64
	Specular float64
	Samples  int
}

// PlannerLimits carries the capacity and per-frame work limits. A zero field
// falls back to the corresponding default.
type PlannerLimits struct {
	MaxLights          int
	MaxPerObject       int
	MaxTableSize       int
	MaxSpecularSamples int
	MaxEvaluations     int
}

const (
	DefaultMaxLights          = 64
	DefaultMaxPerObject       = 8
	DefaultMaxTableSize       = 32
	DefaultMaxSpecularSamples = 16
	DefaultMaxEvaluations     = 128

	HardMaxLights          = 256
	HardMaxPerObject       = 32
	HardMaxTableSize       = 64
	HardMaxSpecularSamples = 64
	HardMaxEvaluations     = 512
)

// BudgetReport is the read-only usage summary of the planner.
type BudgetReport struct {
	Lights          int
	Tables          int
	Evaluations     int
	SpecularSamples int
}

// AreaLightLtcPlanner keeps area lights, their LTC tables and the per-object
// light lists used by the shading pass.
type AreaLightLtcPlanner struct{}

// NewAreaLightLtcPlanner creates a planner, filling every zero limit with its
// documented default.
func NewAreaLightLtcPlanner(cfg PlannerLimits) *AreaLightLtcPlanner {
	return &AreaLightLtcPlanner{}
}

// Limits returns the effective capacity and work limits.
func (p *AreaLightLtcPlanner) Limits() PlannerLimits {
	return PlannerLimits{}
}

// RegisterLight adds one area light and returns its slot index.
func (p *AreaLightLtcPlanner) RegisterLight(spec LightSpec) (int, error) {
	return 0, errNotImplemented
}

// SetShape replaces the shape and scale of a registered light.
func (p *AreaLightLtcPlanner) SetShape(id string, spec LightSpec) error {
	return errNotImplemented
}

// BakeLtc bakes or revives the table of one shape and roughness bucket.
func (p *AreaLightLtcPlanner) BakeLtc(shape LightShape, bucket int) (LtcTable, error) {
	return LtcTable{}, errNotImplemented
}

// TableFor returns the current table state for a shape and bucket.
func (p *AreaLightLtcPlanner) TableFor(shape LightShape, bucket int) (LtcTable, bool) {
	return LtcTable{}, false
}

// AssignToObject adds a light to the object light list.
func (p *AreaLightLtcPlanner) AssignToObject(objectID, lightID string) error {
	return errNotImplemented
}

// LightsFor returns the ordered light list of an object.
func (p *AreaLightLtcPlanner) LightsFor(objectID string) ([]string, error) {
	return nil, errNotImplemented
}

// EvaluateDiffuse evaluates the diffuse contribution of the object light list.
func (p *AreaLightLtcPlanner) EvaluateDiffuse(objectID string, point, normal Vec3) (Shade, error) {
	return Shade{}, errNotImplemented
}

// EvaluateSpecular evaluates the specular contribution at one roughness.
func (p *AreaLightLtcPlanner) EvaluateSpecular(objectID string, point, normal, view Vec3, roughness float64) (Shade, error) {
	return Shade{}, errNotImplemented
}

// BucketFor maps a roughness value to its table bucket.
func (p *AreaLightLtcPlanner) BucketFor(roughness float64) (int, error) {
	return 0, errNotImplemented
}

// Invalidate retires the tables used by one light.
func (p *AreaLightLtcPlanner) Invalidate(lightID string) error {
	return errNotImplemented
}

// BeginFrame resets the per-frame work counters.
func (p *AreaLightLtcPlanner) BeginFrame() {
}

// Budget returns the current usage summary.
func (p *AreaLightLtcPlanner) Budget() BudgetReport {
	return BudgetReport{}
}

// Query returns the registered description of one light.
func (p *AreaLightLtcPlanner) Query(lightID string) (LightSpec, bool) {
	return LightSpec{}, false
}

// Snapshot serialises lights, tables, assignments and work counters.
func (p *AreaLightLtcPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the current state with a previously taken snapshot.
func (p *AreaLightLtcPlanner) Restore(data []byte) error {
	return errNotImplemented
}
