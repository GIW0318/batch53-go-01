package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidFilterSet  = errors.New("invalid hrtf filter set")
	ErrNoFilterSet       = errors.New("hrtf filter set not loaded")
	ErrFilterSetMismatch = errors.New("hrtf filter set does not match loaded set")
	ErrInvalidSource     = errors.New("invalid audio source")
	ErrDuplicateSource   = errors.New("duplicate audio source")
	ErrUnknownSource     = errors.New("unknown audio source")
	ErrSourceLimit       = errors.New("audio source limit reached")
	ErrInvalidListener   = errors.New("invalid listener pose")
	ErrInvalidDelta      = errors.New("invalid head tracking delta")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Defaults applied when HRTFConfig leaves a field unset.
const (
	DefaultMaxConvolutions    = 16
	DefaultMaxTaps            = 128
	DefaultMaxInterpolations  = 32
	DefaultCrossfadeFrames    = 8
	DefaultMaxSources         = 64
	DefaultMaxAngularVelocity = 720.0
	MinSampleRate             = 8000
	MaxSampleRate             = 192000
)

// HRTFConfig carries the per renderer limits.
type HRTFConfig struct {
	MaxConvolutions    int
	MaxTaps            int
	MaxInterpolations  int
	CrossfadeFrames    int
	MaxSources         int
	MaxAngularVelocity float64
}

// FilterSet describes one loaded head related filter bank.
type FilterSet struct {
	Name       string
	SampleRate int
	Azimuths   []float64
	Taps       int
}

// Source is one positional audio source.
type Source struct {
	ID        string
	Azimuth   float64
	Elevation float64
	Distance  float64
	Priority  int
	Gain      float64
}

// Listener is the current head pose in degrees.
type Listener struct {
	Yaw   float64
	Pitch float64
	Roll  float64
}

// RenderedSource is one source placed in the current render frame.
type RenderedSource struct {
	ID        string
	Azimuth   float64
	Elevation float64
	Gain      float64
	Priority  int
	Distance  float64
	Virtual   bool
}

// RenderFrame is the outcome of one render pass.
type RenderFrame struct {
	Frame       int
	FilterSet   string
	Sources     []RenderedSource
	Active      int
	Virtualized int
	Crossfade   float64
}

// RenderBudget reports the limits and current consumption of one render pass.
type RenderBudget struct {
	Convolutions      int
	MaxConvolutions   int
	Taps              int
	MaxTaps           int
	Interpolations    int
	MaxInterpolations int
	CrossfadeFrames   int
}

// SourceState reports one source together with its current placement.
type SourceState struct {
	Source          Source
	RelativeAzimuth float64
	Virtual         bool
}

// BinauralHrtfRenderer renders positional sources through a head related filter bank.
type BinauralHrtfRenderer struct {
	cfg HRTFConfig
}

// NewBinauralHrtfRenderer creates a renderer with the supplied limits.
func NewBinauralHrtfRenderer(cfg HRTFConfig) *BinauralHrtfRenderer {
	return &BinauralHrtfRenderer{cfg: cfg}
}

// LoadFilterSet loads a filter bank, crossfading from the previous one.
func (r *BinauralHrtfRenderer) LoadFilterSet(fs FilterSet) error {
	return errNotImplemented
}

// AddSource registers one positional audio source.
func (r *BinauralHrtfRenderer) AddSource(s Source) error {
	return errNotImplemented
}

// MoveSource updates the position of one source.
func (r *BinauralHrtfRenderer) MoveSource(id string, az, el, dist float64) error {
	return errNotImplemented
}

// SetListener replaces the listener pose.
func (r *BinauralHrtfRenderer) SetListener(l Listener) error {
	return errNotImplemented
}

// TrackHead applies one head tracking sample and returns the resulting pose.
func (r *BinauralHrtfRenderer) TrackHead(yaw, pitch, dtMs float64) (Listener, error) {
	return Listener{}, errNotImplemented
}

// SetTrackingLost marks the head tracker as degraded.
func (r *BinauralHrtfRenderer) SetTrackingLost(lost bool) error {
	return errNotImplemented
}

// Render produces one binaural render frame.
func (r *BinauralHrtfRenderer) Render() (RenderFrame, error) {
	return RenderFrame{}, errNotImplemented
}

// Crossfade reports the progress of the active filter set crossfade.
func (r *BinauralHrtfRenderer) Crossfade() (float64, error) {
	return 0, errNotImplemented
}

// Budget reports the per frame limits and current consumption.
func (r *BinauralHrtfRenderer) Budget() (RenderBudget, error) {
	return RenderBudget{}, errNotImplemented
}

// Query reports one source together with its current placement.
func (r *BinauralHrtfRenderer) Query(id string) (SourceState, error) {
	return SourceState{}, errNotImplemented
}

// Snapshot serializes the renderer state.
func (r *BinauralHrtfRenderer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the renderer state from a snapshot payload.
func (r *BinauralHrtfRenderer) Restore(data []byte) error {
	return errNotImplemented
}
