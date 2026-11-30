package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSun     = errors.New("invalid sun parameters")
	ErrInvalidPlanet  = errors.New("invalid planet parameters")
	ErrSunNotSet      = errors.New("sun parameters not set")
	ErrPlanetNotSet   = errors.New("planet parameters not set")
	ErrUnknownTable   = errors.New("unknown table kind")
	ErrTableNotReady  = errors.New("table not baked")
	ErrUvOutOfRange   = errors.New("sampling coordinates out of range")
	ErrInvalidAngles  = errors.New("invalid sampling angles")
	ErrInvalidBudget  = errors.New("invalid step budget")
	ErrNoBakeInFlight = errors.New("no bake in flight")
	ErrLimitExceeded  = errors.New("limit exceeds hard cap")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// TableKind identifies one of the three atmosphere lookup tables.
type TableKind int

const (
	TableTransmittance TableKind = iota + 1
	TableSingleScatter
	TableMultiScatter
)

// BakeStage reports the stage a bake job is working on.
type BakeStage int

const (
	StageIdle BakeStage = iota
	StageTransmittance
	StageSingleScatter
	StageMultiScatter
	StageDone
)

// Sun carries the current directional light parameters in degrees.
type Sun struct {
	ElevationDeg float64
	AzimuthDeg   float64
}

// Planet carries the atmospheric medium parameters.
type Planet struct {
	Turbidity float64
	AltitudeM float64
}

// BakeKey is the cache key of one parameterised atmosphere bake.
type BakeKey struct {
	ElevationDeg float64
	AzimuthDeg   float64
	Turbidity    float64
	AltitudeM    float64
}

// RGB is one linear colour sample.
type RGB struct {
	R float64
	G float64
	B float64
}

// BakerConfig carries both the table layout and the per-frame work budget.
// A zero field falls back to the corresponding default.
type BakerConfig struct {
	TableSize     int
	ScatterLevels int
	StepsPerFrame int
	MaxInFlight   int
}

const (
	DefaultTableSize     = 64
	DefaultScatterLevels = 3
	DefaultStepsPerFrame = 2
	DefaultMaxInFlight   = 4

	HardMaxTableSize     = 256
	HardMaxScatterLevels = 8
	HardMaxStepsPerFrame = 8
	HardMaxInFlight      = 16
)

// BakeRequest describes the bake job a RequestBake call produced.
type BakeRequest struct {
	Key        BakeKey
	Stage      BakeStage
	Reused     bool
	Generation uint64
}

// BakeProgress is the outcome of one StepBake call.
type BakeProgress struct {
	Key       BakeKey
	Stage     BakeStage
	Completed bool
	Advanced  int
	Remaining int
}

// BakerStats is a read-only activity summary.
type BakerStats struct {
	Requested int
	Completed int
	Steps     int
	Reused    int
	InFlight  int
	Tables    int
}

// AtmosphereLutBaker bakes and serves the three atmosphere lookup tables.
type AtmosphereLutBaker struct{}

// NewAtmosphereLutBaker creates a baker, filling every zero config field with
// its documented default.
func NewAtmosphereLutBaker(cfg BakerConfig) *AtmosphereLutBaker {
	return &AtmosphereLutBaker{}
}

// SetSun replaces the sun parameters used by the next bake.
func (b *AtmosphereLutBaker) SetSun(s Sun) error {
	return errNotImplemented
}

// SetPlanet replaces the planet parameters used by the next bake.
func (b *AtmosphereLutBaker) SetPlanet(p Planet) error {
	return errNotImplemented
}

// RequestBake asks for a bake of the current parameter key.
func (b *AtmosphereLutBaker) RequestBake() (BakeRequest, error) {
	return BakeRequest{}, errNotImplemented
}

// StepBake advances the in-flight bake by at most the per-frame step budget.
func (b *AtmosphereLutBaker) StepBake(steps int) (BakeProgress, error) {
	return BakeProgress{}, errNotImplemented
}

// Transmittance samples the transmittance table.
func (b *AtmosphereLutBaker) Transmittance(altitudeM, zenithDeg float64) (RGB, error) {
	return RGB{}, errNotImplemented
}

// SampleSky samples the sky radiance for an azimuth and elevation pair.
func (b *AtmosphereLutBaker) SampleSky(azimuthDeg, elevationDeg float64) (RGB, error) {
	return RGB{}, errNotImplemented
}

// Invalidate retires one table and moves it to a new generation.
func (b *AtmosphereLutBaker) Invalidate(kind TableKind) error {
	return errNotImplemented
}

// Version returns the current generation of one table.
func (b *AtmosphereLutBaker) Version(kind TableKind) (uint64, error) {
	return 0, errNotImplemented
}

// Limits returns the effective table and work limits.
func (b *AtmosphereLutBaker) Limits() BakerConfig {
	return BakerConfig{}
}

// Stats returns the activity summary.
func (b *AtmosphereLutBaker) Stats() BakerStats {
	return BakerStats{}
}

// Snapshot serialises parameters, generations and the pending bake stage.
func (b *AtmosphereLutBaker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the current state with a previously taken snapshot.
func (b *AtmosphereLutBaker) Restore(data []byte) error {
	return errNotImplemented
}

// SetLimits applies a new table layout and work budget. A zero field keeps the
// current value.
func (b *AtmosphereLutBaker) SetLimits(cfg BakerConfig) error {
	return errNotImplemented
}
