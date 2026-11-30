package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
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

type segmentInterpState struct {
	name               string
	targetRate         int
	frames             []SourceFrame
	outputs            int
	blended            int
	fallbacks          int
	externalFallbacks  int
	firstSourceEmitted bool
	hasOutput          bool
	lastOutputPTS      int64
	exhausted          bool

	phaseBasePTS int64
	phaseIndex   int64

	hasGap   bool
	gapFrom  int64
	gapTo    int64
	gapCount int
}

// FrameInterpPlanner plans interpolated frames between decoded source frames.
type FrameInterpPlanner struct {
	mu       sync.Mutex
	cfg      InterpConfig
	segments map[string]*segmentInterpState
}

// NewFrameInterpPlanner creates a planner with the supplied limits.
func NewFrameInterpPlanner(cfg InterpConfig) *FrameInterpPlanner {
	return &FrameInterpPlanner{
		cfg:      normalizeConfig(cfg),
		segments: make(map[string]*segmentInterpState),
	}
}

func normalizeConfig(cfg InterpConfig) InterpConfig {
	if cfg.TargetRate < 1 || cfg.TargetRate > MaxTargetRate {
		cfg.TargetRate = DefaultTargetRate
	}
	if cfg.MaxSynthPerGap <= 0 {
		cfg.MaxSynthPerGap = DefaultMaxSynthPerGap
	}
	if cfg.MaxVectorRange <= 0 || math.IsNaN(cfg.MaxVectorRange) || math.IsInf(cfg.MaxVectorRange, 0) {
		cfg.MaxVectorRange = DefaultMaxVectorRange
	}
	if cfg.MaxFallbackRatio <= 0 || math.IsNaN(cfg.MaxFallbackRatio) || math.IsInf(cfg.MaxFallbackRatio, 0) {
		cfg.MaxFallbackRatio = DefaultMaxFallbackRatio
	}
	if cfg.MaxCachedFrames <= 0 {
		cfg.MaxCachedFrames = DefaultMaxCachedFrames
	}
	if cfg.MaxSourceGapUs <= 0 {
		cfg.MaxSourceGapUs = DefaultMaxSourceGapUs
	}
	if cfg.MinConfidence <= 0 || math.IsNaN(cfg.MinConfidence) || math.IsInf(cfg.MinConfidence, 0) {
		cfg.MinConfidence = DefaultMinConfidence
	}
	if cfg.MinConfidence > 1 {
		cfg.MinConfidence = 1
	}
	return cfg
}

func validSegmentName(segment string) bool {
	return strings.TrimSpace(segment) != ""
}

func validRate(rate int) bool {
	return rate >= 1 && rate <= MaxTargetRate
}

func (p *FrameInterpPlanner) segmentLocked(segment string, create bool) (*segmentInterpState, error) {
	if p.segments == nil {
		p.segments = make(map[string]*segmentInterpState)
		p.cfg = normalizeConfig(p.cfg)
	}
	if !validSegmentName(segment) {
		return nil, ErrInvalidSegment
	}
	st, ok := p.segments[segment]
	if ok {
		return st, nil
	}
	if !create {
		return nil, ErrUnknownSegment
	}
	st = &segmentInterpState{
		name:       segment,
		targetRate: p.cfg.TargetRate,
	}
	p.segments[segment] = st
	return st, nil
}

// SetTargetRate sets the output frame rate of a segment.
func (p *FrameInterpPlanner) SetTargetRate(segment string, targetFPS int) error {
	if !validSegmentName(segment) {
		return ErrInvalidSegment
	}
	if !validRate(targetFPS) {
		return ErrInvalidRate
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, true)
	if err != nil {
		return err
	}
	st.targetRate = targetFPS
	if st.hasOutput {
		st.phaseBasePTS = st.lastOutputPTS
		st.phaseIndex = 1
	}
	return nil
}

// SubmitFrame appends one decoded source frame to a segment.
func (p *FrameInterpPlanner) SubmitFrame(segment string, f SourceFrame) error {
	if !validSegmentName(segment) {
		return ErrInvalidSegment
	}
	if f.PTS < 0 || f.DurationUs <= 0 || !finiteFrame(f) {
		return ErrInvalidFrame
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, true)
	if err != nil {
		return err
	}
	if n := len(st.frames); n > 0 {
		last := st.frames[n-1]
		if f.PTS == last.PTS {
			return ErrDuplicateFrame
		}
		if f.PTS < last.PTS || f.PTS < addSaturating(last.PTS, last.DurationUs) {
			return ErrInvalidFrame
		}
		if f.PTS-last.PTS > p.cfg.MaxSourceGapUs {
			return ErrSourceGap
		}
	}
	if len(st.frames) >= p.cfg.MaxCachedFrames {
		return ErrFrameCacheFull
	}

	st.frames = append(st.frames, cloneSourceFrame(f))
	st.exhausted = false
	return nil
}

func finiteFrame(f SourceFrame) bool {
	if math.IsNaN(f.Confidence) || math.IsInf(f.Confidence, 0) {
		return false
	}
	for _, v := range f.Motion {
		if math.IsNaN(v.X) || math.IsInf(v.X, 0) || math.IsNaN(v.Y) || math.IsInf(v.Y, 0) {
			return false
		}
	}
	return true
}

func cloneSourceFrame(f SourceFrame) SourceFrame {
	out := f
	if f.Motion != nil {
		out.Motion = append([]MotionVector(nil), f.Motion...)
	}
	if f.Occlusion != nil {
		out.Occlusion = append([]OcclusionRect(nil), f.Occlusion...)
	}
	return out
}

func cloneFrames(frames []SourceFrame) []SourceFrame {
	out := make([]SourceFrame, len(frames))
	for i, f := range frames {
		out[i] = cloneSourceFrame(f)
	}
	return out
}

// MotionField merges the motion vectors bracketing outPTS.
func (p *FrameInterpPlanner) MotionField(segment string, outPTS int64) (MotionField, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, false)
	if err != nil {
		return MotionField{}, err
	}
	from, to, blend, err := bracketFrames(st.frames, outPTS)
	if err != nil {
		return MotionField{}, err
	}
	return MotionField{
		FromPTS:    from.PTS,
		ToPTS:      to.PTS,
		Vectors:    mergeMotion(from.Motion, to.Motion, blend),
		Confidence: math.Min(from.Confidence, to.Confidence),
	}, nil
}

// OcclusionMask merges the occlusion rectangles bracketing outPTS.
func (p *FrameInterpPlanner) OcclusionMask(segment string, outPTS int64) (OcclusionMask, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, false)
	if err != nil {
		return OcclusionMask{}, err
	}
	from, to, _, err := bracketFrames(st.frames, outPTS)
	if err != nil {
		return OcclusionMask{}, err
	}
	rects := mergeOcclusion(from.Occlusion, to.Occlusion)
	return OcclusionMask{
		FromPTS: from.PTS,
		ToPTS:   to.PTS,
		Rects:   rects,
		Ratio:   occlusionRatio(rects),
	}, nil
}

func bracketFrames(frames []SourceFrame, outPTS int64) (SourceFrame, SourceFrame, float64, error) {
	if len(frames) == 0 {
		return SourceFrame{}, SourceFrame{}, 0, ErrNoSourceFrames
	}
	last := frames[len(frames)-1]
	if outPTS < frames[0].PTS || outPTS >= addSaturating(last.PTS, last.DurationUs) {
		return SourceFrame{}, SourceFrame{}, 0, ErrOutOfRange
	}
	if outPTS > last.PTS {
		return last, last, 0, nil
	}
	if len(frames) == 1 {
		return frames[0], frames[0], 0, nil
	}
	if outPTS == last.PTS {
		from := frames[len(frames)-2]
		to := frames[len(frames)-1]
		return from, to, 1, nil
	}
	i := sort.Search(len(frames), func(i int) bool {
		return frames[i].PTS > outPTS
	}) - 1
	if i < 0 {
		return SourceFrame{}, SourceFrame{}, 0, ErrOutOfRange
	}
	if i >= len(frames)-1 {
		i = len(frames) - 2
	}
	from := frames[i]
	to := frames[i+1]
	blend := float64(outPTS-from.PTS) / float64(to.PTS-from.PTS)
	blend = clamp01(blend)
	return from, to, blend, nil
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func mergeMotion(a, b []MotionVector, blend float64) []MotionVector {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	if n == 0 {
		return nil
	}
	out := make([]MotionVector, 0, n)
	for i := 0; i < n; i++ {
		switch {
		case i < len(a) && i < len(b):
			out = append(out, MotionVector{
				X: a[i].X*(1-blend) + b[i].X*blend,
				Y: a[i].Y*(1-blend) + b[i].Y*blend,
			})
		case i < len(a):
			out = append(out, a[i])
		default:
			out = append(out, b[i])
		}
	}
	return out
}

func mergeOcclusion(a, b []OcclusionRect) []OcclusionRect {
	seen := make(map[OcclusionRect]struct{}, len(a)+len(b))
	out := make([]OcclusionRect, 0, len(a)+len(b))
	for _, rect := range a {
		if _, ok := seen[rect]; ok {
			continue
		}
		seen[rect] = struct{}{}
		out = append(out, rect)
	}
	for _, rect := range b {
		if _, ok := seen[rect]; ok {
			continue
		}
		seen[rect] = struct{}{}
		out = append(out, rect)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func occlusionRatio(rects []OcclusionRect) float64 {
	if len(rects) == 0 {
		return 0
	}
	minX, minY := rects[0].X, rects[0].Y
	maxX, maxY := rects[0].X+rects[0].W, rects[0].Y+rects[0].H
	var area float64
	for _, r := range rects {
		if r.W <= 0 || r.H <= 0 {
			continue
		}
		area += float64(r.W) * float64(r.H)
		if r.X < minX {
			minX = r.X
		}
		if r.Y < minY {
			minY = r.Y
		}
		if r.X+r.W > maxX {
			maxX = r.X + r.W
		}
		if r.Y+r.H > maxY {
			maxY = r.Y + r.H
		}
	}
	boxArea := float64(maxX-minX) * float64(maxY-minY)
	if area <= 0 || boxArea <= 0 {
		return 0
	}
	ratio := area / boxArea
	if ratio > 1 {
		ratio = 1
	}
	return ratio
}

func (s *segmentInterpState) phaseUs() int64 {
	return mulDivFloor(s.phaseIndex, 1_000_000, int64(s.targetRate))
}

func (s *segmentInterpState) nextOutputPTS() int64 {
	return addSaturating(s.phaseBasePTS, mulDivFloor(s.phaseIndex, 1_000_000, int64(s.targetRate)))
}

func (s *segmentInterpState) advanceToAfter(pts int64) {
	if !s.hasOutput || pts > s.lastOutputPTS {
		return
	}
	if pts < s.phaseBasePTS {
		s.phaseBasePTS = pts
	}
	delta := s.lastOutputPTS - s.phaseBasePTS
	if delta < 0 {
		s.phaseBasePTS = s.lastOutputPTS
		delta = 0
	}
	needed := mulDivFloor(delta, int64(s.targetRate), 1_000_000) + 1
	if needed > s.phaseIndex {
		s.phaseIndex = needed
	}
	for s.nextOutputPTS() <= s.lastOutputPTS {
		if s.phaseIndex == math.MaxInt64 {
			return
		}
		s.phaseIndex++
	}
}

func mulDivFloor(a, b, c int64) int64 {
	if a <= 0 || b <= 0 || c <= 0 {
		return 0
	}
	q := a / c
	r := a % c
	if q > math.MaxInt64/b {
		return math.MaxInt64
	}
	high := q * b
	if r > math.MaxInt64/b {
		return math.MaxInt64
	}
	low := (r * b) / c
	return addSaturating(high, low)
}

func addSaturating(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func (s *segmentInterpState) fallbackRatioExceeded(limit float64) bool {
	total := s.outputs + s.externalFallbacks
	if total == 0 {
		return false
	}
	return float64(s.fallbacks)/float64(total) > limit
}

func (s *segmentInterpState) fallbackLimit(limit float64) int {
	total := s.outputs + s.externalFallbacks
	if total == 0 {
		return 0
	}
	v := math.Floor(limit * float64(total))
	if v < 0 {
		return 0
	}
	if v > float64(math.MaxInt) {
		return math.MaxInt
	}
	return int(v)
}

func (s *segmentInterpState) commitOutput(pts int64) {
	s.outputs++
	s.hasOutput = true
	s.lastOutputPTS = pts
	s.exhausted = false
}

func (s *segmentInterpState) commitFallback(pts int64, external bool) {
	if external {
		s.externalFallbacks++
	} else {
		s.outputs++
	}
	s.fallbacks++
	s.hasOutput = true
	s.lastOutputPTS = pts
	s.exhausted = false
}

func unsafeInterval(from, to SourceFrame, maxVectorRange, minConfidence float64) bool {
	if to.SceneCut || from.Repeat || to.Repeat {
		return true
	}
	if from.Confidence < minConfidence || to.Confidence < minConfidence {
		return true
	}
	return hasLongMotion(from.Motion, maxVectorRange) || hasLongMotion(to.Motion, maxVectorRange)
}

func hasLongMotion(vectors []MotionVector, maxRange float64) bool {
	for _, v := range vectors {
		if math.Hypot(v.X, v.Y) > maxRange {
			return true
		}
	}
	return false
}

func nearestFrame(frames []SourceFrame, pts int64) SourceFrame {
	i := sort.Search(len(frames), func(i int) bool {
		return frames[i].PTS >= pts
	})
	if i == 0 {
		return frames[0]
	}
	if i == len(frames) {
		return frames[len(frames)-1]
	}
	before := frames[i-1]
	after := frames[i]
	if pts-before.PTS <= after.PTS-pts {
		return before
	}
	return after
}

// Synthesize produces the next output frame of a segment and advances its phase.
func (p *FrameInterpPlanner) Synthesize(segment string) (SynthFrame, error) {
	if !validSegmentName(segment) {
		return SynthFrame{}, ErrInvalidSegment
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, false)
	if err != nil {
		return SynthFrame{}, err
	}
	if len(st.frames) == 0 {
		return SynthFrame{}, ErrNoSourceFrames
	}

	if !st.firstSourceEmitted {
		first := st.frames[0]
		if st.hasOutput && first.PTS <= st.lastOutputPTS {
			return SynthFrame{}, ErrTimestampRegress
		}
		out := SynthFrame{
			PTS:            first.PTS,
			Kind:           KindSource,
			FromPTS:        first.PTS,
			ToPTS:          first.PTS,
			SourceFramePTS: first.PTS,
		}
		st.commitOutput(out.PTS)
		st.firstSourceEmitted = true
		st.phaseBasePTS = first.PTS
		st.phaseIndex = 1
		st.hasGap = false
		st.gapCount = 0
		return out, nil
	}

	if st.fallbackRatioExceeded(p.cfg.MaxFallbackRatio) {
		return SynthFrame{}, ErrFallbackRatio
	}

	st.advanceToAfter(st.nextOutputPTS())
	pts := st.nextOutputPTS()
	if st.hasOutput && pts <= st.lastOutputPTS {
		return SynthFrame{}, ErrTimestampRegress
	}
	lastIdx := len(st.frames) - 1
	last := st.frames[lastIdx]

	if pts > last.PTS {
		horizon := addSaturating(last.PTS, last.DurationUs)
		if pts >= horizon {
			st.exhausted = true
			return SynthFrame{}, ErrOutOfRange
		}
		out := SynthFrame{
			PTS:            pts,
			Kind:           KindRepeat,
			FromPTS:        last.PTS,
			ToPTS:          last.PTS,
			SourceFramePTS: last.PTS,
		}
		st.commitFallback(out.PTS, false)
		st.phaseIndex++
		st.hasGap = false
		st.gapCount = 0
		return out, nil
	}

	i := sort.Search(len(st.frames), func(i int) bool {
		return st.frames[i].PTS > pts
	}) - 1
	if i < 0 {
		return SynthFrame{}, ErrTimestampRegress
	}
	if i >= lastIdx {
		if lastIdx == 0 {
			return SynthFrame{}, ErrTimestampRegress
		}
		i = lastIdx - 1
	}
	from := st.frames[i]
	to := st.frames[i+1]
	blend := clamp01(float64(pts-from.PTS) / float64(to.PTS-from.PTS))
	strictlyBetween := pts > from.PTS && pts < to.PTS

	if strictlyBetween {
		if !st.hasGap || st.gapFrom != from.PTS || st.gapTo != to.PTS {
			st.hasGap = true
			st.gapFrom = from.PTS
			st.gapTo = to.PTS
			st.gapCount = 0
		}
		if st.gapCount >= p.cfg.MaxSynthPerGap {
			return SynthFrame{}, ErrBudgetExceeded
		}
	}

	if unsafeInterval(from, to, p.cfg.MaxVectorRange, p.cfg.MinConfidence) {
		source := from
		if blend > 0.5 || (blend == 0.5 && pts == to.PTS) {
			source = to
		}
		out := SynthFrame{
			PTS:            pts,
			Kind:           KindRepeat,
			FromPTS:        from.PTS,
			ToPTS:          to.PTS,
			SourceFramePTS: source.PTS,
		}
		if strictlyBetween {
			st.gapCount++
		} else {
			st.hasGap = false
			st.gapCount = 0
		}
		st.commitFallback(out.PTS, false)
		st.phaseIndex++
		return out, nil
	}

	if !strictlyBetween {
		out := outputAtSource(from, to, pts)
		st.commitOutput(out.PTS)
		st.phaseIndex++
		st.hasGap = false
		st.gapCount = 0
		return out, nil
	}

	out := SynthFrame{
		PTS:     pts,
		Kind:    KindBlend,
		FromPTS: from.PTS,
		ToPTS:   to.PTS,
		Blend:   blend,
	}
	st.gapCount++
	st.commitOutput(out.PTS)
	st.blended++
	st.phaseIndex++
	return out, nil
}

func outputAtSource(from, to SourceFrame, pts int64) SynthFrame {
	source := from
	if pts == to.PTS {
		source = to
	}
	return SynthFrame{
		PTS:            pts,
		Kind:           KindSource,
		FromPTS:        from.PTS,
		ToPTS:          to.PTS,
		SourceFramePTS: source.PTS,
	}
}

// Fallback reports the nearest source frame for outPTS without advancing the phase.
func (p *FrameInterpPlanner) Fallback(segment string, outPTS int64) (SynthFrame, error) {
	if !validSegmentName(segment) {
		return SynthFrame{}, ErrInvalidSegment
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, false)
	if err != nil {
		return SynthFrame{}, err
	}
	if outPTS < 0 {
		return SynthFrame{}, ErrOutOfRange
	}
	if len(st.frames) == 0 {
		return SynthFrame{}, ErrNoSourceFrames
	}
	if st.hasOutput && outPTS <= st.lastOutputPTS {
		return SynthFrame{}, ErrTimestampRegress
	}
	source := nearestFrame(st.frames, outPTS)
	out := SynthFrame{
		PTS:            outPTS,
		Kind:           KindRepeat,
		FromPTS:        source.PTS,
		ToPTS:          source.PTS,
		SourceFramePTS: source.PTS,
	}
	st.commitFallback(out.PTS, true)
	return out, nil
}

// SegmentState reports the progress counters of a segment.
func (p *FrameInterpPlanner) SegmentState(segment string) (SegmentState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, false)
	if err != nil {
		return SegmentState{}, err
	}
	return SegmentState{
		Segment:      st.name,
		TargetRate:   st.targetRate,
		SourceFrames: len(st.frames),
		CachedFrames: len(st.frames),
		Outputs:      st.outputs,
		Blended:      st.blended,
		Fallbacks:    st.fallbacks,
		PhaseUs:      st.phaseUs(),
		Exhausted:    st.exhausted,
	}, nil
}

// Budget reports the limits and current consumption of a segment.
func (p *FrameInterpPlanner) Budget(segment string) (InterpBudget, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	st, err := p.segmentLocked(segment, false)
	if err != nil {
		return InterpBudget{}, err
	}
	return InterpBudget{
		SynthPerGap:    st.gapCount,
		MaxSynthPerGap: p.cfg.MaxSynthPerGap,
		Fallbacks:      st.fallbacks,
		FallbackLimit:  st.fallbackLimit(p.cfg.MaxFallbackRatio),
		CachedFrames:   len(st.frames),
		CacheLimit:     p.cfg.MaxCachedFrames,
	}, nil
}

const snapshotMagic = "frame-interp-planner"
const snapshotVersion = 1

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotPayload struct {
	Config   InterpConfig             `json:"config"`
	Segments []segmentSnapshotPayload `json:"segments"`
}

type segmentSnapshotPayload struct {
	Name               string        `json:"name"`
	TargetRate         int           `json:"target_rate"`
	Frames             []SourceFrame `json:"frames"`
	Outputs            int           `json:"outputs"`
	Blended            int           `json:"blended"`
	Fallbacks          int           `json:"fallbacks"`
	ExternalFallbacks  int           `json:"external_fallbacks"`
	FirstSourceEmitted bool          `json:"first_source_emitted"`
	HasOutput          bool          `json:"has_output"`
	LastOutputPTS      int64         `json:"last_output_pts"`
	Exhausted          bool          `json:"exhausted"`
	PhaseBasePTS       int64         `json:"phase_base_pts"`
	PhaseIndex         int64         `json:"phase_index"`
	HasGap             bool          `json:"has_gap"`
	GapFrom            int64         `json:"gap_from"`
	GapTo              int64         `json:"gap_to"`
	GapCount           int           `json:"gap_count"`
}

// Snapshot serializes every segment of the planner.
func (p *FrameInterpPlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	payload := snapshotPayload{
		Config:   normalizeConfig(p.cfg),
		Segments: make([]segmentSnapshotPayload, 0, len(p.segments)),
	}
	names := make([]string, 0, len(p.segments))
	for name := range p.segments {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		st := p.segments[name]
		payload.Segments = append(payload.Segments, segmentSnapshotPayload{
			Name:               st.name,
			TargetRate:         st.targetRate,
			Frames:             cloneFrames(st.frames),
			Outputs:            st.outputs,
			Blended:            st.blended,
			Fallbacks:          st.fallbacks,
			ExternalFallbacks:  st.externalFallbacks,
			FirstSourceEmitted: st.firstSourceEmitted,
			HasOutput:          st.hasOutput,
			LastOutputPTS:      st.lastOutputPTS,
			Exhausted:          st.exhausted,
			PhaseBasePTS:       st.phaseBasePTS,
			PhaseIndex:         st.phaseIndex,
			HasGap:             st.hasGap,
			GapFrom:            st.gapFrom,
			GapTo:              st.gapTo,
			GapCount:           st.gapCount,
		})
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payloadBytes)
	out, err := json.Marshal(snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payloadBytes,
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Restore replaces the planner state from a snapshot payload.
func (p *FrameInterpPlanner) Restore(data []byte) error {
	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return ErrBadSnapshot
	}
	if env.Magic != snapshotMagic || env.Version != snapshotVersion || len(env.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(env.Payload)
	if env.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	cfg, segments, err := validateSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	p.cfg = cfg
	p.segments = segments
	p.mu.Unlock()
	return nil
}

func validateSnapshot(payload snapshotPayload) (InterpConfig, map[string]*segmentInterpState, error) {
	cfg := payload.Config
	if !validRate(cfg.TargetRate) ||
		cfg.MaxSynthPerGap <= 0 ||
		cfg.MaxVectorRange <= 0 || math.IsNaN(cfg.MaxVectorRange) || math.IsInf(cfg.MaxVectorRange, 0) ||
		cfg.MaxFallbackRatio <= 0 || math.IsNaN(cfg.MaxFallbackRatio) || math.IsInf(cfg.MaxFallbackRatio, 0) ||
		cfg.MaxCachedFrames <= 0 ||
		cfg.MaxSourceGapUs <= 0 ||
		cfg.MinConfidence <= 0 || cfg.MinConfidence > 1 || math.IsNaN(cfg.MinConfidence) || math.IsInf(cfg.MinConfidence, 0) {
		return InterpConfig{}, nil, ErrBadSnapshot
	}

	segments := make(map[string]*segmentInterpState, len(payload.Segments))
	for _, saved := range payload.Segments {
		if !validSegmentName(saved.Name) || !validRate(saved.TargetRate) {
			return InterpConfig{}, nil, ErrBadSnapshot
		}
		if _, exists := segments[saved.Name]; exists {
			return InterpConfig{}, nil, ErrBadSnapshot
		}
		if len(saved.Frames) > cfg.MaxCachedFrames ||
			saved.Outputs < 0 ||
			saved.Blended < 0 || saved.Blended > saved.Outputs ||
			saved.Fallbacks < 0 ||
			saved.ExternalFallbacks < 0 || saved.ExternalFallbacks > saved.Fallbacks ||
			saved.Fallbacks-saved.ExternalFallbacks > saved.Outputs ||
			saved.PhaseBasePTS < 0 ||
			saved.PhaseIndex < 0 ||
			saved.GapCount < 0 ||
			(!saved.HasGap && saved.GapCount != 0) {
			return InterpConfig{}, nil, ErrBadSnapshot
		}
		if saved.HasOutput {
			if saved.LastOutputPTS < 0 {
				return InterpConfig{}, nil, ErrBadSnapshot
			}
		} else if saved.Outputs != 0 || saved.ExternalFallbacks != 0 || saved.LastOutputPTS != 0 {
			return InterpConfig{}, nil, ErrBadSnapshot
		}
		if saved.Outputs > 0 && !saved.FirstSourceEmitted {
			return InterpConfig{}, nil, ErrBadSnapshot
		}
		if saved.FirstSourceEmitted && len(saved.Frames) == 0 {
			return InterpConfig{}, nil, ErrBadSnapshot
		}
		if saved.HasOutput && len(saved.Frames) == 0 {
			return InterpConfig{}, nil, ErrBadSnapshot
		}
		if saved.GapCount > cfg.MaxSynthPerGap {
			return InterpConfig{}, nil, ErrBadSnapshot
		}

		frames := cloneFrames(saved.Frames)
		var prev *SourceFrame
		for _, f := range frames {
			if f.PTS < 0 || f.DurationUs <= 0 || !finiteFrame(f) {
				return InterpConfig{}, nil, ErrBadSnapshot
			}
			if prev != nil {
				if f.PTS <= prev.PTS || f.PTS < addSaturating(prev.PTS, prev.DurationUs) {
					return InterpConfig{}, nil, ErrBadSnapshot
				}
				if f.PTS-prev.PTS > cfg.MaxSourceGapUs {
					return InterpConfig{}, nil, ErrBadSnapshot
				}
			}
			prev = &f
		}
		segments[saved.Name] = &segmentInterpState{
			name:               saved.Name,
			targetRate:         saved.TargetRate,
			frames:             frames,
			outputs:            saved.Outputs,
			blended:            saved.Blended,
			fallbacks:          saved.Fallbacks,
			externalFallbacks:  saved.ExternalFallbacks,
			firstSourceEmitted: saved.FirstSourceEmitted,
			hasOutput:          saved.HasOutput,
			lastOutputPTS:      saved.LastOutputPTS,
			exhausted:          saved.Exhausted,
			phaseBasePTS:       saved.PhaseBasePTS,
			phaseIndex:         saved.PhaseIndex,
			hasGap:             saved.HasGap,
			gapFrom:            saved.GapFrom,
			gapTo:              saved.GapTo,
			gapCount:           saved.GapCount,
		}
	}
	return cfg, segments, nil
}
