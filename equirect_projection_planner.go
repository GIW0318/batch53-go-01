package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sync"
)

var (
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

var fixedFaces = [...]FaceID{FacePosX, FaceNegX, FacePosY, FaceNegY, FacePosZ, FaceNegZ}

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
	mu sync.RWMutex

	cfg ProjectionConfig

	layout    ProjectionLayout
	hasLayout bool

	faces       map[FaceID]FaceInfo
	nextVersion int

	levels          map[FaceID]int
	currentLevel    int
	currentLevelSet bool
}

const snapshotFormat = "gsb/batch53-go-game-av-03/equirect-projection/v1"

type snapshotPayload struct {
	Format          string           `json:"format"`
	LayoutSet       bool             `json:"layout_set"`
	Layout          ProjectionLayout `json:"layout"`
	Faces           []FaceInfo       `json:"faces"`
	NextVersion     int              `json:"next_version"`
	Levels          map[FaceID]int   `json:"levels"`
	CurrentLevel    int              `json:"current_level"`
	CurrentLevelSet bool             `json:"current_level_set"`
}

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

// NewEquirectProjectionPlanner creates a planner with the supplied limits.
func NewEquirectProjectionPlanner(cfg ProjectionConfig) *EquirectProjectionPlanner {
	cfg = withProjectionDefaults(cfg)
	return &EquirectProjectionPlanner{
		cfg:    cfg,
		faces:  make(map[FaceID]FaceInfo),
		levels: make(map[FaceID]int),
	}
}

func withProjectionDefaults(cfg ProjectionConfig) ProjectionConfig {
	if cfg.MaxFaceSize == 0 {
		cfg.MaxFaceSize = DefaultMaxFaceSize
	}
	if cfg.MaxPadding == 0 {
		cfg.MaxPadding = DefaultMaxPadding
	}
	if cfg.MaxLevels == 0 {
		cfg.MaxLevels = DefaultMaxLevels
	}
	if cfg.FaceBudget == 0 {
		cfg.FaceBudget = DefaultFaceBudget
	}
	if cfg.MaxPoleRows == 0 {
		cfg.MaxPoleRows = DefaultMaxPoleRows
	}
	return cfg
}

func knownFace(id FaceID) bool {
	switch id {
	case FacePosX, FaceNegX, FacePosY, FaceNegY, FacePosZ, FaceNegZ:
		return true
	default:
		return false
	}
}

func (p *EquirectProjectionPlanner) validLayout(l ProjectionLayout) bool {
	return p.cfg.MaxFaceSize >= DefaultMinFaceSize &&
		l.FaceSize >= DefaultMinFaceSize &&
		l.FaceSize <= p.cfg.MaxFaceSize &&
		l.Padding >= 0 &&
		l.Padding <= p.cfg.MaxPadding &&
		l.Levels >= 1 &&
		l.Levels <= p.cfg.MaxLevels
}

func (p *EquirectProjectionPlanner) faceSamples(size int) (int, bool) {
	if size <= 0 || p.cfg.FaceBudget < 0 || size > p.cfg.FaceBudget/size {
		return 0, false
	}
	return size * size, true
}

// SetLayout installs the cube face layout.
func (p *EquirectProjectionPlanner) SetLayout(l ProjectionLayout) error {
	if !p.validLayout(l) {
		return ErrInvalidLayout
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.hasLayout || p.layout != l {
		p.layout = l
		p.hasLayout = true
		p.faces = make(map[FaceID]FaceInfo)
		p.levels = make(map[FaceID]int)
		p.currentLevel = 0
		p.currentLevelSet = false
	}
	return nil
}

// ProjectFace generates and registers one cube face.
func (p *EquirectProjectionPlanner) ProjectFace(id FaceID) (FaceInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.hasLayout {
		return FaceInfo{}, ErrNoLayout
	}
	if !knownFace(id) {
		return FaceInfo{}, ErrUnknownFace
	}
	if _, ok := p.faces[id]; ok {
		return FaceInfo{}, ErrDuplicateFace
	}

	samples, ok := p.faceSamples(p.layout.FaceSize)
	if !ok {
		return FaceInfo{}, ErrBudgetExceeded
	}

	p.nextVersion++
	info := FaceInfo{
		ID:      id,
		Size:    p.layout.FaceSize,
		Padding: p.layout.Padding,
		Version: p.nextVersion,
		Samples: samples,
	}
	p.faces[id] = info
	if p.currentLevelSet {
		if _, ok := p.levels[id]; !ok {
			p.levels[id] = p.currentLevel
		}
	}
	return info, nil
}

// SeamPadding returns the padding plan for every face edge.
func (p *EquirectProjectionPlanner) SeamPadding() ([]SeamEdge, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if !p.hasLayout {
		return nil, ErrNoLayout
	}

	edges := make([]SeamEdge, 0, len(fixedFaces)*FaceSides)
	for _, face := range fixedFaces {
		for side := 0; side < FaceSides; side++ {
			edges = append(edges, SeamEdge{
				Face:  face,
				Side:  side,
				Width: p.layout.Padding,
			})
		}
	}
	return edges, nil
}

// PoleFilter returns the resampling plan for the polar rows.
func (p *EquirectProjectionPlanner) PoleFilter(rows int) (PolePlan, error) {
	if rows < 1 || rows > p.cfg.MaxPoleRows {
		return PolePlan{}, ErrInvalidPoleRows
	}

	p.mu.RLock()
	baseSamples := rows
	if p.hasLayout {
		baseSamples = p.layout.FaceSize
	}
	p.mu.RUnlock()

	totalWeight := 0.0
	for row := 0; row < rows; row++ {
		latitude := (float64(row) + 0.5) * (math.Pi / 2) / float64(rows)
		totalWeight += math.Cos(latitude)
	}
	meanWeight := totalWeight / float64(rows)
	samplesPerRow := int(math.Round(float64(baseSamples) * meanWeight))
	if samplesPerRow < 1 {
		samplesPerRow = 1
	}

	return PolePlan{
		Rows:          rows,
		CapRows:       rows,
		SamplesPerRow: samplesPerRow,
	}, nil
}

// LodForViewport selects a face resolution level for a viewport.
func (p *EquirectProjectionPlanner) LodForViewport(vp Viewport) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.hasLayout {
		return 0, ErrNoLayout
	}
	if !validViewport(vp) {
		return 0, ErrInvalidViewport
	}

	level := lodForFieldOfView(vp.FovDeg, p.layout.Levels)
	p.levels[faceForViewport(vp)] = level
	p.currentLevel = level
	p.currentLevelSet = true
	return level, nil
}

func validViewport(vp Viewport) bool {
	return !math.IsNaN(vp.YawDeg) && !math.IsInf(vp.YawDeg, 0) &&
		!math.IsNaN(vp.PitchDeg) && !math.IsInf(vp.PitchDeg, 0) &&
		!math.IsNaN(vp.FovDeg) && !math.IsInf(vp.FovDeg, 0) &&
		vp.YawDeg >= -180 && vp.YawDeg <= 180 &&
		vp.PitchDeg >= -90 && vp.PitchDeg <= 90 &&
		vp.FovDeg > 0 && vp.FovDeg < 180
}

func lodForFieldOfView(fovDeg float64, levels int) int {
	if levels <= 1 {
		return 0
	}
	index := int(math.Floor((fovDeg / 180) * float64(levels)))
	if index < 0 {
		index = 0
	}
	if index >= levels {
		index = levels - 1
	}
	return levels - 1 - index
}

func faceForViewport(vp Viewport) FaceID {
	yaw := vp.YawDeg * math.Pi / 180
	pitch := vp.PitchDeg * math.Pi / 180

	x := math.Cos(pitch) * math.Sin(yaw)
	y := math.Sin(pitch)
	z := math.Cos(pitch) * math.Cos(yaw)

	ax, ay, az := math.Abs(x), math.Abs(y), math.Abs(z)
	if ay >= ax && ay >= az {
		if y >= 0 {
			return FacePosY
		}
		return FaceNegY
	}
	if ax >= az {
		if x >= 0 {
			return FacePosX
		}
		return FaceNegX
	}
	if z >= 0 {
		return FacePosZ
	}
	return FaceNegZ
}

// FaceMap returns a copy of the generated face table.
func (p *EquirectProjectionPlanner) FaceMap() (map[FaceID]FaceInfo, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	faces := make(map[FaceID]FaceInfo, len(p.faces))
	for id, info := range p.faces {
		faces[id] = info
	}
	return faces, nil
}

// Validate checks that the layout and all six faces are ready.
func (p *EquirectProjectionPlanner) Validate() error {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if !p.hasLayout {
		return ErrNoLayout
	}
	for _, id := range fixedFaces {
		if _, ok := p.faces[id]; !ok {
			return ErrMissingFace
		}
	}
	return nil
}

// Query reports one generated face.
func (p *EquirectProjectionPlanner) Query(id FaceID) (FaceInfo, error) {
	if !knownFace(id) {
		return FaceInfo{}, ErrUnknownFace
	}

	p.mu.RLock()
	defer p.mu.RUnlock()

	info, ok := p.faces[id]
	if !ok {
		return FaceInfo{}, ErrMissingFace
	}
	return info, nil
}

// Snapshot serializes the layout and generated faces.
func (p *EquirectProjectionPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	state := snapshotPayload{
		Format:          snapshotFormat,
		LayoutSet:       p.hasLayout,
		Layout:          p.layout,
		Faces:           make([]FaceInfo, 0, len(p.faces)),
		NextVersion:     p.nextVersion,
		Levels:          make(map[FaceID]int, len(p.levels)),
		CurrentLevel:    p.currentLevel,
		CurrentLevelSet: p.currentLevelSet,
	}
	for _, id := range fixedFaces {
		if info, ok := p.faces[id]; ok {
			state.Faces = append(state.Faces, info)
		}
	}
	for id, level := range p.levels {
		state.Levels[id] = level
	}
	p.mu.RUnlock()

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Payload:  payload,
		Checksum: hex.EncodeToString(digest[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the planner state from a snapshot payload.
func (p *EquirectProjectionPlanner) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}

	digest := sha256.Sum256(envelope.Payload)
	checksum, err := hex.DecodeString(envelope.Checksum)
	if err != nil || len(checksum) != len(digest) || !equalBytes(checksum, digest[:]) {
		return ErrBadSnapshot
	}

	var state snapshotPayload
	if err := decodeStrict(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	if err := p.validateSnapshot(state); err != nil {
		return ErrBadSnapshot
	}

	faces := make(map[FaceID]FaceInfo, len(state.Faces))
	for _, info := range state.Faces {
		faces[info.ID] = info
	}
	levels := make(map[FaceID]int, len(state.Levels))
	for id, level := range state.Levels {
		levels[id] = level
	}

	p.mu.Lock()
	p.layout = state.Layout
	p.hasLayout = state.LayoutSet
	p.faces = faces
	p.nextVersion = state.NextVersion
	p.levels = levels
	p.currentLevel = state.CurrentLevel
	p.currentLevelSet = state.CurrentLevelSet
	p.mu.Unlock()
	return nil
}

func decodeStrict(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	return nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func (p *EquirectProjectionPlanner) validateSnapshot(state snapshotPayload) error {
	if state.Format != snapshotFormat || state.NextVersion < 0 {
		return ErrBadSnapshot
	}
	if state.LayoutSet {
		if !p.validLayout(state.Layout) {
			return ErrBadSnapshot
		}
	} else {
		if state.Layout != (ProjectionLayout{}) || len(state.Faces) != 0 ||
			len(state.Levels) != 0 || state.CurrentLevelSet || state.NextVersion != 0 {
			return ErrBadSnapshot
		}
	}

	seenFaces := make(map[FaceID]struct{}, len(state.Faces))
	seenVersions := make(map[int]struct{}, len(state.Faces))
	maxVersion := 0
	for _, info := range state.Faces {
		if !knownFace(info.ID) || !state.LayoutSet {
			return ErrBadSnapshot
		}
		if _, ok := seenFaces[info.ID]; ok {
			return ErrBadSnapshot
		}
		seenFaces[info.ID] = struct{}{}

		if info.Version <= 0 {
			return ErrBadSnapshot
		}
		if _, ok := seenVersions[info.Version]; ok {
			return ErrBadSnapshot
		}
		seenVersions[info.Version] = struct{}{}
		if info.Version > maxVersion {
			maxVersion = info.Version
		}

		if info.Size != state.Layout.FaceSize || info.Padding != state.Layout.Padding {
			return ErrBadSnapshot
		}
		samples, ok := p.faceSamples(info.Size)
		if !ok || info.Samples != samples {
			return ErrBadSnapshot
		}
	}
	if state.NextVersion < maxVersion {
		return ErrBadSnapshot
	}

	if state.CurrentLevelSet {
		if !state.LayoutSet || state.CurrentLevel < 0 || state.CurrentLevel >= state.Layout.Levels {
			return ErrBadSnapshot
		}
	} else if state.CurrentLevel != 0 {
		return ErrBadSnapshot
	}
	for id, level := range state.Levels {
		if !knownFace(id) || !state.LayoutSet || level < 0 || level >= state.Layout.Levels {
			return ErrBadSnapshot
		}
	}
	return nil
}
