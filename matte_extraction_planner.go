package task

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
)

var (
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

// Soft-keying thresholds expressed as Euclidean distance in the RGB cube.
const (
	keyNearDistance = 0.05
	keyFarDistance  = 0.5
	snapshotFormat  = "matte-extraction-planner-v1"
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

// shotState is the mutable per-shot working state.
type shotState struct {
	keyColor      RGB
	hasKey        bool
	suggested     RGB
	sampled       bool
	uniformity    float64
	sampleCount   int
	points        []RGB
	matteVersion  int
	edgeRadius    int
	despillRounds int
	locked        bool
	lastMatte     *Matte
}

// MatteExtractionPlanner plans keying and matte refinement per shot.
type MatteExtractionPlanner struct {
	cfg   MatteConfig
	mu    sync.RWMutex
	shots map[string]*shotState
}

// NewMatteExtractionPlanner creates a planner with the supplied limits.
func NewMatteExtractionPlanner(cfg MatteConfig) *MatteExtractionPlanner {
	if cfg.MinSamples <= 0 {
		cfg.MinSamples = DefaultMinSamples
	}
	if cfg.MaxPixels <= 0 {
		cfg.MaxPixels = DefaultMaxPixels
	}
	if cfg.MaxEdgeRadius <= 0 {
		cfg.MaxEdgeRadius = DefaultMaxEdgeRadius
	}
	if cfg.MaxDespillRounds <= 0 {
		cfg.MaxDespillRounds = DefaultMaxDespillRounds
	}
	if cfg.MaxLightWrap <= 0 {
		cfg.MaxLightWrap = DefaultMaxLightWrap
	}
	return &MatteExtractionPlanner{cfg: cfg, shots: map[string]*shotState{}}
}

func validShotName(shot string) bool {
	return strings.TrimSpace(shot) != ""
}

func validColor(c RGB) bool {
	return c.R >= 0 && c.R <= 1 && c.G >= 0 && c.G <= 1 && c.B >= 0 && c.B <= 1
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

func colorDistance(a RGB, b RGB) float64 {
	dr := a.R - b.R
	dg := a.G - b.G
	db := a.B - b.B
	return math.Sqrt(dr*dr + dg*dg + db*db)
}

func colorMean(points []RGB) RGB {
	var mean RGB
	for _, p := range points {
		mean.R += p.R
		mean.G += p.G
		mean.B += p.B
	}
	n := float64(len(points))
	mean.R /= n
	mean.G /= n
	mean.B /= n
	return mean
}

// alphaForPixel maps color distance onto a soft alpha, preserving partial
// coverage for hair edges and motion blur instead of binarizing them.
func alphaForPixel(px RGB, key RGB) float64 {
	d := colorDistance(px, key)
	if d == 0 {
		return 0
	}
	return clamp01((d - keyNearDistance) / (keyFarDistance - keyNearDistance))
}

// SetKeyColor sets the key color of a shot, creating the shot when needed.
func (p *MatteExtractionPlanner) SetKeyColor(shot string, c RGB) error {
	if !validShotName(shot) {
		return ErrInvalidShot
	}
	if !validColor(c) {
		return ErrInvalidKeyColor
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.shots[shot]
	if s == nil {
		s = &shotState{}
		p.shots[shot] = s
	}
	if s.locked {
		return ErrLockedShot
	}
	s.keyColor = c
	s.hasKey = true
	return nil
}

// SampleBackground estimates the key color from background samples.
func (p *MatteExtractionPlanner) SampleBackground(shot string, points []RGB) (SampleResult, error) {
	if !validShotName(shot) {
		return SampleResult{}, ErrInvalidShot
	}
	if len(points) < p.cfg.MinSamples {
		return SampleResult{}, ErrTooFewSamples
	}
	uniform := true
	for _, pt := range points[1:] {
		if pt != points[0] {
			uniform = false
			break
		}
	}
	mean := points[0]
	if !uniform {
		mean = colorMean(points)
	}
	deviation := 0.0
	for _, pt := range points {
		deviation += math.Abs(pt.R-mean.R) + math.Abs(pt.G-mean.G) + math.Abs(pt.B-mean.B)
	}
	deviation /= float64(len(points) * 3)
	uniformity := clamp01(1 - deviation)

	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.shots[shot]
	if s == nil {
		return SampleResult{}, ErrUnknownShot
	}
	s.sampled = true
	s.suggested = mean
	s.uniformity = uniformity
	s.sampleCount = len(points)
	s.points = append([]RGB(nil), points...)
	if !s.locked {
		s.keyColor = mean
		s.hasKey = true
	}
	return SampleResult{KeyColor: mean, Uniformity: uniformity, Samples: len(points)}, nil
}

// BuildMatte builds an alpha plane for one frame of a shot.
func (p *MatteExtractionPlanner) BuildMatte(shot string, f Frame) (Matte, error) {
	if !validShotName(shot) {
		return Matte{}, ErrInvalidShot
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.shots[shot]
	if s == nil {
		return Matte{}, ErrUnknownShot
	}
	if s.locked {
		return Matte{}, ErrLockedShot
	}
	if !s.hasKey {
		return Matte{}, ErrNoKeyColor
	}
	if f.SceneCut {
		return Matte{}, ErrSceneCut
	}
	if f.Width <= 0 || f.Height <= 0 || len(f.Pixels) != f.Width*f.Height {
		return Matte{}, ErrDimensionMismatch
	}
	if f.Width*f.Height > p.cfg.MaxPixels {
		return Matte{}, ErrMatteTooLarge
	}

	alpha := make([]float64, len(f.Pixels))
	allBackground := true
	for i, px := range f.Pixels {
		a := alphaForPixel(px, s.keyColor)
		alpha[i] = a
		if a != 0 {
			allBackground = false
		}
	}
	if allBackground {
		return Matte{}, ErrAllTransparent
	}

	s.matteVersion++
	m := Matte{Shot: shot, Width: f.Width, Height: f.Height, Alpha: alpha, Version: s.matteVersion}
	stored := m
	stored.Alpha = append([]float64(nil), alpha...)
	s.lastMatte = &stored
	return m, nil
}

// RefineEdge refines the alpha plane along its edges.
func (p *MatteExtractionPlanner) RefineEdge(shot string, m Matte, radius int) (Matte, error) {
	if !validShotName(shot) {
		return Matte{}, ErrInvalidShot
	}
	if radius < 1 || radius > p.cfg.MaxEdgeRadius {
		return Matte{}, ErrInvalidEdgeRadius
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.shots[shot]
	if s == nil {
		return Matte{}, ErrUnknownShot
	}
	if s.locked {
		return Matte{}, ErrLockedShot
	}
	if m.Shot != shot || m.Width <= 0 || m.Height <= 0 || len(m.Alpha) != m.Width*m.Height {
		return Matte{}, ErrDimensionMismatch
	}

	refined := make([]float64, len(m.Alpha))
	for y := 0; y < m.Height; y++ {
		for x := 0; x < m.Width; x++ {
			sum := 0.0
			count := 0
			for dy := -radius; dy <= radius; dy++ {
				ny := y + dy
				if ny < 0 || ny >= m.Height {
					continue
				}
				for dx := -radius; dx <= radius; dx++ {
					nx := x + dx
					if nx < 0 || nx >= m.Width {
						continue
					}
					sum += m.Alpha[ny*m.Width+nx]
					count++
				}
			}
			refined[y*m.Width+x] = clamp01(sum / float64(count))
		}
	}

	s.matteVersion++
	s.edgeRadius = radius
	out := Matte{Shot: shot, Width: m.Width, Height: m.Height, Alpha: refined, Version: s.matteVersion}
	stored := out
	stored.Alpha = append([]float64(nil), refined...)
	s.lastMatte = &stored
	return out, nil
}

// Despill removes key color spill from the edge band of one frame.
func (p *MatteExtractionPlanner) Despill(shot string, m Matte, f Frame, iterations int) (Frame, error) {
	if !validShotName(shot) {
		return Frame{}, ErrInvalidShot
	}
	if iterations < 1 || iterations > p.cfg.MaxDespillRounds {
		return Frame{}, ErrInvalidDespill
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.shots[shot]
	if s == nil {
		return Frame{}, ErrUnknownShot
	}
	if !s.hasKey {
		return Frame{}, ErrNoKeyColor
	}
	if m.Shot != shot || m.Width != f.Width || m.Height != f.Height ||
		len(m.Alpha) != m.Width*m.Height || len(f.Pixels) != f.Width*f.Height {
		return Frame{}, ErrDimensionMismatch
	}

	out := Frame{Width: f.Width, Height: f.Height, Pixels: append([]RGB(nil), f.Pixels...)}
	dominant := 0
	if s.keyColor.G >= s.keyColor.R && s.keyColor.G >= s.keyColor.B {
		dominant = 1
	} else if s.keyColor.B >= s.keyColor.R && s.keyColor.B >= s.keyColor.G {
		dominant = 2
	}
	for round := 0; round < iterations; round++ {
		for i := range out.Pixels {
			alpha := clamp01(m.Alpha[i])
			// Only the partial-coverage edge band is despilled. Fully
			// confirmed foreground (alpha == 1) keeps its original luminance.
			edgeWeight := (1 - alpha) * alpha * 4
			if edgeWeight <= 0 {
				continue
			}
			px := out.Pixels[i]
			channels := [3]float64{px.R, px.G, px.B}
			other := 0.0
			for c, v := range channels {
				if c != dominant && v > other {
					other = v
				}
			}
			if channels[dominant] > other {
				channels[dominant] -= (channels[dominant] - other) * edgeWeight
			}
			px.R, px.G, px.B = channels[0], channels[1], channels[2]
			px.R = clamp01(px.R)
			px.G = clamp01(px.G)
			px.B = clamp01(px.B)
			out.Pixels[i] = px
		}
	}
	s.despillRounds = iterations
	return out, nil
}

// LightWrap mixes background light into one edge color sample.
func (p *MatteExtractionPlanner) LightWrap(shot string, edge RGB, bg RGB, strength float64) (RGB, error) {
	if !validShotName(shot) {
		return RGB{}, ErrInvalidShot
	}
	if strength < 0 || strength > p.cfg.MaxLightWrap {
		return RGB{}, ErrInvalidLightWrap
	}
	p.mu.RLock()
	s := p.shots[shot]
	p.mu.RUnlock()
	if s == nil {
		return RGB{}, ErrUnknownShot
	}
	return RGB{
		R: clamp01(edge.R + strength*(bg.R-edge.R)),
		G: clamp01(edge.G + strength*(bg.G-edge.G)),
		B: clamp01(edge.B + strength*(bg.B-edge.B)),
	}, nil
}

// Composite blends a foreground frame over a background frame with a matte.
func (p *MatteExtractionPlanner) Composite(shot string, fg Frame, bg Frame, m Matte) (Frame, error) {
	if !validShotName(shot) {
		return Frame{}, ErrInvalidShot
	}
	p.mu.RLock()
	s := p.shots[shot]
	p.mu.RUnlock()
	if s == nil {
		return Frame{}, ErrUnknownShot
	}
	if m.Shot != shot ||
		fg.Width != bg.Width || fg.Height != bg.Height ||
		fg.Width != m.Width || fg.Height != m.Height ||
		fg.Width <= 0 || fg.Height <= 0 ||
		len(fg.Pixels) != fg.Width*fg.Height ||
		len(bg.Pixels) != bg.Width*bg.Height ||
		len(m.Alpha) != m.Width*m.Height {
		return Frame{}, ErrDimensionMismatch
	}

	out := Frame{Width: fg.Width, Height: fg.Height, Pixels: make([]RGB, len(fg.Pixels))}
	for i := range out.Pixels {
		alpha := clamp01(m.Alpha[i])
		fgpx := fg.Pixels[i]
		bgpx := bg.Pixels[i]
		out.Pixels[i] = RGB{
			R: clamp01(fgpx.R*alpha + bgpx.R*(1-alpha)),
			G: clamp01(fgpx.G*alpha + bgpx.G*(1-alpha)),
			B: clamp01(fgpx.B*alpha + bgpx.B*(1-alpha)),
		}
	}
	return out, nil
}

// LockShot freezes the automatic keying parameters of a shot.
func (p *MatteExtractionPlanner) LockShot(shot string) error {
	if !validShotName(shot) {
		return ErrInvalidShot
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.shots[shot]
	if s == nil {
		return ErrUnknownShot
	}
	if s.locked {
		return ErrAlreadyLocked
	}
	s.locked = true
	return nil
}

// Query reports the current parameters of one shot.
func (p *MatteExtractionPlanner) Query(shot string) (ShotInfo, error) {
	if !validShotName(shot) {
		return ShotInfo{}, ErrInvalidShot
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	s := p.shots[shot]
	if s == nil {
		return ShotInfo{}, ErrUnknownShot
	}
	return ShotInfo{
		Shot:          shot,
		KeyColor:      s.keyColor,
		MatteVersion:  s.matteVersion,
		Locked:        s.locked,
		Sampled:       s.sampled,
		Uniformity:    s.uniformity,
		EdgeRadius:    s.edgeRadius,
		DespillRounds: s.despillRounds,
	}, nil
}

type matteSnapshot struct {
	Shot    string    `json:"shot"`
	Width   int       `json:"width"`
	Height  int       `json:"height"`
	Alpha   []float64 `json:"alpha"`
	Version int       `json:"version"`
}

type shotSnapshot struct {
	KeyColor      RGB            `json:"key_color"`
	HasKey        bool           `json:"has_key"`
	Suggested     RGB            `json:"suggested"`
	Sampled       bool           `json:"sampled"`
	Uniformity    float64        `json:"uniformity"`
	SampleCount   int            `json:"sample_count"`
	Points        []RGB          `json:"points"`
	MatteVersion  int            `json:"matte_version"`
	EdgeRadius    int            `json:"edge_radius"`
	DespillRounds int            `json:"despill_rounds"`
	Locked        bool           `json:"locked"`
	LastMatte     *matteSnapshot `json:"last_matte"`
}

type plannerSnapshot struct {
	Format string                  `json:"format"`
	Shots  map[string]shotSnapshot `json:"shots"`
}

// Snapshot serializes every shot of the planner.
func (p *MatteExtractionPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	snap := plannerSnapshot{Format: snapshotFormat, Shots: map[string]shotSnapshot{}}
	for name, s := range p.shots {
		entry := shotSnapshot{
			KeyColor:      s.keyColor,
			HasKey:        s.hasKey,
			Suggested:     s.suggested,
			Sampled:       s.sampled,
			Uniformity:    s.uniformity,
			SampleCount:   s.sampleCount,
			Points:        append([]RGB(nil), s.points...),
			MatteVersion:  s.matteVersion,
			EdgeRadius:    s.edgeRadius,
			DespillRounds: s.despillRounds,
			Locked:        s.locked,
		}
		if s.lastMatte != nil {
			entry.LastMatte = &matteSnapshot{
				Shot:    s.lastMatte.Shot,
				Width:   s.lastMatte.Width,
				Height:  s.lastMatte.Height,
				Alpha:   append([]float64(nil), s.lastMatte.Alpha...),
				Version: s.lastMatte.Version,
			}
		}
		snap.Shots[name] = entry
	}
	return json.Marshal(snap)
}

// Restore replaces the planner state from a snapshot payload.
func (p *MatteExtractionPlanner) Restore(data []byte) error {
	var snap plannerSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Format != snapshotFormat || snap.Shots == nil {
		return ErrBadSnapshot
	}

	restored := make(map[string]*shotState, len(snap.Shots))
	for name, entry := range snap.Shots {
		if !validShotName(name) {
			return ErrBadSnapshot
		}
		if entry.HasKey && !validColor(entry.KeyColor) {
			return ErrBadSnapshot
		}
		if entry.LastMatte != nil {
			m := entry.LastMatte
			if m.Shot != name || m.Width <= 0 || m.Height <= 0 || len(m.Alpha) != m.Width*m.Height || m.Version != entry.MatteVersion {
				return ErrBadSnapshot
			}
		}
		state := &shotState{
			keyColor:      entry.KeyColor,
			hasKey:        entry.HasKey,
			suggested:     entry.Suggested,
			sampled:       entry.Sampled,
			uniformity:    entry.Uniformity,
			sampleCount:   entry.SampleCount,
			points:        append([]RGB(nil), entry.Points...),
			matteVersion:  entry.MatteVersion,
			edgeRadius:    entry.EdgeRadius,
			despillRounds: entry.DespillRounds,
			locked:        entry.Locked,
		}
		if entry.LastMatte != nil {
			m := Matte{
				Shot:    entry.LastMatte.Shot,
				Width:   entry.LastMatte.Width,
				Height:  entry.LastMatte.Height,
				Alpha:   append([]float64(nil), entry.LastMatte.Alpha...),
				Version: entry.LastMatte.Version,
			}
			state.lastMatte = &m
		}
		restored[name] = state
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.shots = restored
	return nil
}
