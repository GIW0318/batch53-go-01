package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidProjector   = errors.New("invalid projector specification")
	ErrDuplicateProjector = errors.New("projector already registered")
	ErrUnknownProjector   = errors.New("unknown projector")
	ErrProjectorCap       = errors.New("projector capacity exhausted")
	ErrInvalidMedium      = errors.New("invalid medium")
	ErrMissingMedium      = errors.New("medium not configured")
	ErrInvalidReceiver    = errors.New("invalid receiver specification")
	ErrDuplicateReceiver  = errors.New("receiver already registered")
	ErrUnknownReceiver    = errors.New("unknown receiver")
	ErrReceiverCap        = errors.New("receiver binding capacity exhausted")
	ErrNoReceiver         = errors.New("projector has no bound receiver")
	ErrAtlasFull          = errors.New("atlas pages exhausted")
	ErrInvalidPhase       = errors.New("invalid water phase")
	ErrInvalidIntensity   = errors.New("invalid caustic intensity")
	ErrGenerationBudget   = errors.New("per-frame generation budget exhausted")
	ErrMissingCaustic     = errors.New("caustic page not generated")
	ErrInvalidPoint       = errors.New("invalid sample point")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// MaxIntensity is the highest accepted caustic intensity.
const MaxIntensity = 4.0

// Vec3 is a world space position or direction.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// Medium describes the refractive medium between light and receiver.
type Medium struct {
	Kind      string
	Thickness float64
	IOR       float64
	Absorb    float64
}

// ProjectorSpec is the registered description of one caustic projector.
type ProjectorSpec struct {
	ID         string
	LightDir   Vec3
	WaterPhase float64
	Intensity  float64
	MediumID   string
}

// Projector is the live state of one caustic projector.
type Projector struct {
	ID         string
	LightDir   Vec3
	Phase      float64
	Intensity  float64
	MediumID   string
	Page       int
	Generation uint64
}

// ReceiverSpec is the registered description of one receiving surface.
type ReceiverSpec struct {
	ID       string
	Material string
	Normal   Vec3
}

// AtlasPage is one page of the caustic atlas.
type AtlasPage struct {
	Index       int
	ProjectorID string
	Generation  uint64
	Dirty       bool
	Resolution  int
	Receivers   int
}

// Caustic is one sampled caustic value.
type Caustic struct {
	RGB       [3]float64
	Intensity float64
	Page      int
}

// PlannerLimits carries the capacity and per-frame work limits. A zero field
// falls back to the corresponding default.
type PlannerLimits struct {
	MaxProjectors          int
	MaxPages               int
	PageResolution         int
	MaxReceivers           int
	MaxGenerationsPerFrame int
}

const (
	DefaultMaxProjectors          = 32
	DefaultMaxPages               = 8
	DefaultPageResolution         = 512
	DefaultMaxReceivers           = 4
	DefaultMaxGenerationsPerFrame = 8

	HardMaxProjectors          = 128
	HardMaxPages               = 32
	HardMaxPageResolution      = 2048
	HardMaxReceivers           = 16
	HardMaxGenerationsPerFrame = 64
)

// BudgetReport is the read-only usage summary of the planner.
type BudgetReport struct {
	Projectors  int
	PagesUsed   int
	Receivers   int
	Generations int
}

// CausticProjectionPlanner keeps caustic projectors, atlas pages and receiver
// bindings.
type CausticProjectionPlanner struct{}

// NewCausticProjectionPlanner creates a planner, filling every zero limit with
// its documented default.
func NewCausticProjectionPlanner(cfg PlannerLimits) *CausticProjectionPlanner {
	return &CausticProjectionPlanner{}
}

// Limits returns the effective capacity and work limits.
func (p *CausticProjectionPlanner) Limits() PlannerLimits {
	return PlannerLimits{}
}

// SetMedium registers or replaces one medium.
func (p *CausticProjectionPlanner) SetMedium(mediumID string, m Medium) error {
	return errNotImplemented
}

// MediumFor returns one registered medium.
func (p *CausticProjectionPlanner) MediumFor(mediumID string) (Medium, bool) {
	return Medium{}, false
}

// RegisterProjector adds one caustic projector.
func (p *CausticProjectionPlanner) RegisterProjector(spec ProjectorSpec) error {
	return errNotImplemented
}

// RegisterReceiver adds one receiving surface.
func (p *CausticProjectionPlanner) RegisterReceiver(spec ReceiverSpec) error {
	return errNotImplemented
}

// BindReceiver binds a receiver to a projector.
func (p *CausticProjectionPlanner) BindReceiver(projectorID, receiverID string) error {
	return errNotImplemented
}

// Bindings returns the bound receivers of one projector in ascending order.
func (p *CausticProjectionPlanner) Bindings(projectorID string) ([]string, error) {
	return nil, errNotImplemented
}

// UnbindReceiver removes a receiver from every projector binding it.
func (p *CausticProjectionPlanner) UnbindReceiver(receiverID string) error {
	return errNotImplemented
}

// BuildCaustic generates the atlas page of one projector.
func (p *CausticProjectionPlanner) BuildCaustic(projectorID string) (AtlasPage, error) {
	return AtlasPage{}, errNotImplemented
}

// AtlasPage returns the current page of one projector.
func (p *CausticProjectionPlanner) AtlasPage(projectorID string) (AtlasPage, bool) {
	return AtlasPage{}, false
}

// SetIntensity replaces the caustic intensity of one projector.
func (p *CausticProjectionPlanner) SetIntensity(projectorID string, intensity float64) error {
	return errNotImplemented
}

// Animate advances the water phase of one projector.
func (p *CausticProjectionPlanner) Animate(projectorID string, phase float64) error {
	return errNotImplemented
}

// Sample reads the generated caustic value at one world space point.
func (p *CausticProjectionPlanner) Sample(projectorID string, point Vec3) (Caustic, error) {
	return Caustic{}, errNotImplemented
}

// BeginFrame resets the per-frame generation counter.
func (p *CausticProjectionPlanner) BeginFrame() {
}

// Budget returns the current usage summary.
func (p *CausticProjectionPlanner) Budget() BudgetReport {
	return BudgetReport{}
}

// Query returns the live state of one projector.
func (p *CausticProjectionPlanner) Query(projectorID string) (Projector, bool) {
	return Projector{}, false
}

// Snapshot serialises mediums, projectors, receivers, bindings and pages.
func (p *CausticProjectionPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the current state with a previously taken snapshot.
func (p *CausticProjectionPlanner) Restore(data []byte) error {
	return errNotImplemented
}
