package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRate      = errors.New("invalid target frame rate")
	ErrInvalidSegment   = errors.New("invalid segment name")
	ErrUnknownSegment   = errors.New("unknown segment")
	ErrInvalidFrame     = errors.New("invalid source frame")
	ErrDuplicateFrame   = errors.New("duplicate source frame")
	ErrNoSourceFrames   = errors.New("no source frames")
	ErrSourceGap        = errors.New("source frame gap exceeds limit")
	ErrBudgetExceeded   = errors.New("synthesis budget exceeded")
	ErrFrameCacheFull   = errors.New("segment frame cache full")
	ErrFallbackRatio    = errors.New("fallback ratio exceeded")
	ErrTimestampRegress = errors.New("output timestamp regressed")
	ErrOutOfRange       = errors.New("output time outside source window")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Output frame kinds reported by Synthesize and Fallback.
const (
	KindSource = "source"
	KindBlend  = "blend"
	KindRepeat = "repeat"
)

// Defaults applied when InterpConfig leaves a field unset.
const (
	DefaultTargetRate       = 60
	MaxTargetRate           = 240
	DefaultMaxSynthPerGap   = 3
	DefaultMaxVectorRange   = 64.0
	DefaultMaxFallbackRatio = 0.4
	DefaultMaxCachedFrames  = 64
	DefaultMaxSourceGapUs   = 500000
	DefaultMinConfidence    = 0.5
)

// InterpConfig carries the per planner limits.
type InterpConfig struct {
	TargetRate       int
	MaxSynthPerGap   int
	MaxVectorRange   float64
	MaxFallbackRatio float64
	MaxCachedFrames  int
	MaxSourceGapUs   int64
	MinConfidence    float64
}

// MotionVector is one bidirectional motion estimate carried by a source frame.
type MotionVector struct {
	X float64
	Y float64
}

// OcclusionRect is a rectangular occlusion region in pixels.
type OcclusionRect struct {
	X int
	Y int
	W int
	H int
}

// SourceFrame is one decoded frame together with the metadata the planner needs.
type SourceFrame struct {
	PTS        int64
	DurationUs int64
	SceneCut   bool
	Repeat     bool
	Confidence float64
	Motion     []MotionVector
	Occlusion  []OcclusionRect
}

// MotionField is the merged motion estimate for one output time.
type MotionField struct {
	FromPTS    int64
	ToPTS      int64
	Vectors    []MotionVector
	Confidence float64
}

// OcclusionMask is the merged occlusion description for one output time.
type OcclusionMask struct {
	FromPTS int64
	ToPTS   int64
	Rects   []OcclusionRect
	Ratio   float64
}

// SynthFrame is one planned output frame.
type SynthFrame struct {
	PTS            int64
	Kind           string
	FromPTS        int64
	ToPTS          int64
	Blend          float64
	SourceFramePTS int64
}

// SegmentState reports the progress of one segment.
type SegmentState struct {
	Segment      string
	TargetRate   int
	SourceFrames int
	CachedFrames int
	Outputs      int
	Blended      int
	Fallbacks    int
	PhaseUs      int64
	Exhausted    bool
}

// InterpBudget reports the hard limits of one segment together with current use.
type InterpBudget struct {
	SynthPerGap    int
	MaxSynthPerGap int
	Fallbacks      int
	FallbackLimit  int
	CachedFrames   int
	CacheLimit     int
}

// FrameInterpPlanner plans interpolated frames between decoded source frames.
type FrameInterpPlanner struct {
	cfg InterpConfig
}

// NewFrameInterpPlanner creates a planner with the supplied limits.
func NewFrameInterpPlanner(cfg InterpConfig) *FrameInterpPlanner {
	return &FrameInterpPlanner{cfg: cfg}
}

// SetTargetRate sets the output frame rate of a segment.
func (p *FrameInterpPlanner) SetTargetRate(segment string, targetFPS int) error {
	return errNotImplemented
}

// SubmitFrame appends one decoded source frame to a segment.
func (p *FrameInterpPlanner) SubmitFrame(segment string, f SourceFrame) error {
	return errNotImplemented
}

// MotionField merges the motion vectors bracketing outPTS.
func (p *FrameInterpPlanner) MotionField(segment string, outPTS int64) (MotionField, error) {
	return MotionField{}, errNotImplemented
}

// OcclusionMask merges the occlusion rectangles bracketing outPTS.
func (p *FrameInterpPlanner) OcclusionMask(segment string, outPTS int64) (OcclusionMask, error) {
	return OcclusionMask{}, errNotImplemented
}

// Synthesize produces the next output frame of a segment and advances its phase.
func (p *FrameInterpPlanner) Synthesize(segment string) (SynthFrame, error) {
	return SynthFrame{}, errNotImplemented
}

// Fallback reports the nearest source frame for outPTS without advancing the phase.
func (p *FrameInterpPlanner) Fallback(segment string, outPTS int64) (SynthFrame, error) {
	return SynthFrame{}, errNotImplemented
}

// SegmentState reports the progress counters of a segment.
func (p *FrameInterpPlanner) SegmentState(segment string) (SegmentState, error) {
	return SegmentState{}, errNotImplemented
}

// Budget reports the limits and current consumption of a segment.
func (p *FrameInterpPlanner) Budget(segment string) (InterpBudget, error) {
	return InterpBudget{}, errNotImplemented
}

// Snapshot serializes every segment of the planner.
func (p *FrameInterpPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner state from a snapshot payload.
func (p *FrameInterpPlanner) Restore(data []byte) error {
	return errNotImplemented
}
