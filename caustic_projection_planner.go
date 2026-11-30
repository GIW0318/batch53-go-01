package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

var (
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

type projectorState struct {
	spec Projector
}

// CausticProjectionPlanner keeps caustic projectors, atlas pages and receiver
// bindings.
type CausticProjectionPlanner struct {
	mu          sync.RWMutex
	limits      PlannerLimits
	mediums     map[string]Medium
	projectors  map[string]*projectorState
	receivers   map[string]ReceiverSpec
	bindings    map[string]map[string]struct{}
	pages       map[int]AtlasPage
	generations int
}

const snapshotFormat = "caustic-projection-planner"

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotState struct {
	Limits      PlannerLimits           `json:"limits"`
	Mediums     map[string]Medium       `json:"mediums"`
	Projectors  map[string]Projector    `json:"projectors"`
	Receivers   map[string]ReceiverSpec `json:"receivers"`
	Bindings    map[string][]string     `json:"bindings"`
	Pages       []AtlasPage             `json:"pages"`
	Generations int                     `json:"generations"`
}

// NewCausticProjectionPlanner creates a planner, filling every zero limit with
// its documented default.
func NewCausticProjectionPlanner(cfg PlannerLimits) *CausticProjectionPlanner {
	return &CausticProjectionPlanner{
		limits:      normalizeLimits(cfg),
		mediums:     make(map[string]Medium),
		projectors:  make(map[string]*projectorState),
		receivers:   make(map[string]ReceiverSpec),
		bindings:    make(map[string]map[string]struct{}),
		pages:       make(map[int]AtlasPage),
		generations: 0,
	}
}

// Limits returns the effective capacity and work limits.
func (p *CausticProjectionPlanner) Limits() PlannerLimits {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.limits
}

// SetMedium registers or replaces one medium.
func (p *CausticProjectionPlanner) SetMedium(mediumID string, m Medium) error {
	if err := validateMedium(mediumID, m); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	p.mediums[mediumID] = m
	for id, proj := range p.projectors {
		if proj.spec.MediumID != mediumID {
			continue
		}
		if page, ok := p.pages[proj.spec.Page]; ok && page.ProjectorID == id {
			page.Dirty = true
			p.pages[page.Index] = page
		}
	}
	return nil
}

// MediumFor returns one registered medium.
func (p *CausticProjectionPlanner) MediumFor(mediumID string) (Medium, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	m, ok := p.mediums[mediumID]
	return m, ok
}

// RegisterProjector adds one caustic projector.
func (p *CausticProjectionPlanner) RegisterProjector(spec ProjectorSpec) error {
	if err := validateProjectorSpec(spec); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.projectors[spec.ID]; ok {
		return ErrDuplicateProjector
	}
	if len(p.projectors) >= p.limits.MaxProjectors {
		return ErrProjectorCap
	}
	p.projectors[spec.ID] = &projectorState{spec: Projector{
		ID:         spec.ID,
		LightDir:   spec.LightDir,
		Phase:      spec.WaterPhase,
		Intensity:  spec.Intensity,
		MediumID:   spec.MediumID,
		Page:       -1,
		Generation: 0,
	}}
	p.bindings[spec.ID] = make(map[string]struct{})
	return nil
}

// RegisterReceiver adds one receiving surface.
func (p *CausticProjectionPlanner) RegisterReceiver(spec ReceiverSpec) error {
	if err := validateReceiverSpec(spec); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.receivers[spec.ID]; ok {
		return ErrDuplicateReceiver
	}
	p.receivers[spec.ID] = spec
	return nil
}

// BindReceiver binds a receiver to a projector.
func (p *CausticProjectionPlanner) BindReceiver(projectorID, receiverID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	proj, ok := p.projectors[projectorID]
	if !ok {
		return ErrUnknownProjector
	}
	if _, ok := p.receivers[receiverID]; !ok {
		return ErrUnknownReceiver
	}
	bound := p.bindings[projectorID]
	if bound == nil {
		bound = make(map[string]struct{})
		p.bindings[projectorID] = bound
	}
	if _, exists := bound[receiverID]; exists {
		return nil
	}
	if len(bound) >= p.limits.MaxReceivers {
		return ErrReceiverCap
	}
	bound[receiverID] = struct{}{}

	if page, ok := p.pages[proj.spec.Page]; ok && page.ProjectorID == projectorID {
		page.Receivers = len(bound)
		page.Dirty = true
		p.pages[page.Index] = page
	}
	return nil
}

// Bindings returns the bound receivers of one projector in ascending order.
func (p *CausticProjectionPlanner) Bindings(projectorID string) ([]string, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if _, ok := p.projectors[projectorID]; !ok {
		return nil, ErrUnknownProjector
	}
	bound := p.bindings[projectorID]
	ids := make([]string, 0, len(bound))
	for id := range bound {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// UnbindReceiver removes a receiver from every projector binding it.
func (p *CausticProjectionPlanner) UnbindReceiver(receiverID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.receivers[receiverID]; !ok {
		return ErrUnknownReceiver
	}
	delete(p.receivers, receiverID)
	for projectorID, bound := range p.bindings {
		if _, ok := bound[receiverID]; !ok {
			continue
		}
		delete(bound, receiverID)
		proj := p.projectors[projectorID]
		if proj == nil {
			continue
		}
		if page, ok := p.pages[proj.spec.Page]; ok && page.ProjectorID == projectorID {
			page.Receivers = len(bound)
			page.Dirty = true
			p.pages[page.Index] = page
		}
	}
	return nil
}

// BuildCaustic generates the atlas page of one projector.
func (p *CausticProjectionPlanner) BuildCaustic(projectorID string) (AtlasPage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	proj, ok := p.projectors[projectorID]
	if !ok {
		return AtlasPage{}, ErrUnknownProjector
	}
	if _, ok := p.mediums[proj.spec.MediumID]; !ok {
		return AtlasPage{}, ErrMissingMedium
	}
	bound := p.bindings[projectorID]
	if len(bound) == 0 {
		return AtlasPage{}, ErrNoReceiver
	}
	if p.generations >= p.limits.MaxGenerationsPerFrame {
		return AtlasPage{}, ErrGenerationBudget
	}

	if page, ok := p.pages[proj.spec.Page]; ok && page.ProjectorID == projectorID {
		page.Generation++
		page.Dirty = false
		page.Resolution = p.limits.PageResolution
		page.Receivers = len(bound)
		p.pages[page.Index] = page
		proj.spec.Page = page.Index
		proj.spec.Generation = page.Generation
		p.generations++
		return page, nil
	}

	index, ok := p.firstFreePage()
	if !ok {
		return AtlasPage{}, ErrAtlasFull
	}
	page := AtlasPage{
		Index:       index,
		ProjectorID: projectorID,
		Generation:  1,
		Dirty:       false,
		Resolution:  p.limits.PageResolution,
		Receivers:   len(bound),
	}
	p.pages[index] = page
	proj.spec.Page = index
	proj.spec.Generation = page.Generation
	p.generations++
	return page, nil
}

// AtlasPage returns the current page of one projector.
func (p *CausticProjectionPlanner) AtlasPage(projectorID string) (AtlasPage, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	proj, ok := p.projectors[projectorID]
	if !ok {
		return AtlasPage{}, false
	}
	page, ok := p.pages[proj.spec.Page]
	if !ok || page.ProjectorID != projectorID {
		return AtlasPage{}, false
	}
	return page, true
}

// SetIntensity replaces the caustic intensity of one projector.
func (p *CausticProjectionPlanner) SetIntensity(projectorID string, intensity float64) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	proj, ok := p.projectors[projectorID]
	if !ok {
		return ErrUnknownProjector
	}
	if !finite(intensity) || intensity < 0 || intensity > MaxIntensity {
		return ErrInvalidIntensity
	}
	proj.spec.Intensity = intensity
	if page, ok := p.pages[proj.spec.Page]; ok && page.ProjectorID == projectorID {
		page.Dirty = true
		p.pages[page.Index] = page
	}
	return nil
}

// Animate advances the water phase of one projector.
func (p *CausticProjectionPlanner) Animate(projectorID string, phase float64) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	proj, ok := p.projectors[projectorID]
	if !ok {
		return ErrUnknownProjector
	}
	if !finite(phase) || phase < 0 || phase > 1 {
		return ErrInvalidPhase
	}

	page, hasPage := p.pages[proj.spec.Page]
	hasPage = hasPage && page.ProjectorID == projectorID
	if phase == proj.spec.Phase {
		return nil
	}

	proj.spec.Phase = phase
	if hasPage {
		page.Dirty = true
		p.pages[page.Index] = page
	}
	return nil
}

// Sample reads the generated caustic value at one world space point.
func (p *CausticProjectionPlanner) Sample(projectorID string, point Vec3) (Caustic, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	proj, ok := p.projectors[projectorID]
	if !ok {
		return Caustic{}, ErrUnknownProjector
	}
	page, ok := p.pages[proj.spec.Page]
	if !ok || page.ProjectorID != projectorID {
		return Caustic{}, ErrMissingCaustic
	}
	if !finite(point.X) || !finite(point.Y) || !finite(point.Z) {
		return Caustic{}, ErrInvalidPoint
	}
	medium, ok := p.mediums[proj.spec.MediumID]
	if !ok {
		return Caustic{}, ErrMissingMedium
	}

	result := Caustic{Page: page.Index}
	if proj.spec.Intensity <= 0 || medium.Thickness <= 0 {
		return result, nil
	}

	attenuation := math.Exp(-medium.Absorb * medium.Thickness)
	if attenuation <= 0 || !finite(attenuation) {
		attenuation = math.SmallestNonzeroFloat64
	}
	wave := 0.75 + 0.25*math.Sin(2*math.Pi*proj.spec.Phase+
		point.X*0.37+point.Y*0.11+point.Z*0.29)
	if !finite(wave) {
		wave = 1
	}
	base := proj.spec.Intensity * attenuation * wave
	if base < 0 {
		base = 0
	}
	if base == 0 {
		base = math.SmallestNonzeroFloat64
	}
	result.Intensity = base
	result.RGB = [3]float64{
		base * (0.92 + 0.08*math.Cos(point.X*0.21+proj.spec.Phase*2*math.Pi)),
		base * (0.94 + 0.06*math.Cos(point.Z*0.19-proj.spec.Phase*2*math.Pi)),
		base,
	}
	for i := range result.RGB {
		if result.RGB[i] < 0 || !finite(result.RGB[i]) {
			result.RGB[i] = 0
		}
	}
	return result, nil
}

// BeginFrame resets the per-frame generation counter and reclaims pages whose
// projectors no longer have any receiving surface.
func (p *CausticProjectionPlanner) BeginFrame() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.generations = 0
	for index, page := range p.pages {
		if len(p.bindings[page.ProjectorID]) > 0 {
			continue
		}
		delete(p.pages, index)
		if proj := p.projectors[page.ProjectorID]; proj != nil && proj.spec.Page == index {
			proj.spec.Page = -1
			proj.spec.Generation = 0
		}
	}
}

// Budget returns the current usage summary.
func (p *CausticProjectionPlanner) Budget() BudgetReport {
	p.mu.RLock()
	defer p.mu.RUnlock()

	receivers := 0
	for _, bound := range p.bindings {
		receivers += len(bound)
	}
	return BudgetReport{
		Projectors:  len(p.projectors),
		PagesUsed:   len(p.pages),
		Receivers:   receivers,
		Generations: p.generations,
	}
}

// Query returns the live state of one projector.
func (p *CausticProjectionPlanner) Query(projectorID string) (Projector, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	proj, ok := p.projectors[projectorID]
	if !ok {
		return Projector{}, false
	}
	return proj.spec, true
}

// Snapshot serialises mediums, projectors, receivers, bindings and pages.
func (p *CausticProjectionPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	state := snapshotState{
		Limits:      p.limits,
		Mediums:     make(map[string]Medium, len(p.mediums)),
		Projectors:  make(map[string]Projector, len(p.projectors)),
		Receivers:   make(map[string]ReceiverSpec, len(p.receivers)),
		Bindings:    make(map[string][]string, len(p.bindings)),
		Pages:       make([]AtlasPage, 0, len(p.pages)),
		Generations: p.generations,
	}
	for id, m := range p.mediums {
		state.Mediums[id] = m
	}
	for id, proj := range p.projectors {
		state.Projectors[id] = proj.spec
	}
	for id, receiver := range p.receivers {
		state.Receivers[id] = receiver
	}
	for id, bound := range p.bindings {
		ids := make([]string, 0, len(bound))
		for receiverID := range bound {
			ids = append(ids, receiverID)
		}
		sort.Strings(ids)
		state.Bindings[id] = ids
	}
	for _, page := range p.pages {
		state.Pages = append(state.Pages, page)
	}
	sort.Slice(state.Pages, func(i, j int) bool { return state.Pages[i].Index < state.Pages[j].Index })

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  1,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the current state with a previously taken snapshot.
func (p *CausticProjectionPlanner) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil ||
		envelope.Format != snapshotFormat || envelope.Version != 1 || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if hex.EncodeToString(sum[:]) != envelope.Checksum {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	next, err := buildRestoredPlanner(state)
	if err != nil {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.limits = next.limits
	p.mediums = next.mediums
	p.projectors = next.projectors
	p.receivers = next.receivers
	p.bindings = next.bindings
	p.pages = next.pages
	p.generations = next.generations
	return nil
}

func normalizeLimits(cfg PlannerLimits) PlannerLimits {
	normalize := func(value, fallback, hardMax int) int {
		if value <= 0 {
			return fallback
		}
		if value > hardMax {
			return hardMax
		}
		return value
	}
	return PlannerLimits{
		MaxProjectors:          normalize(cfg.MaxProjectors, DefaultMaxProjectors, HardMaxProjectors),
		MaxPages:               normalize(cfg.MaxPages, DefaultMaxPages, HardMaxPages),
		PageResolution:         normalize(cfg.PageResolution, DefaultPageResolution, HardMaxPageResolution),
		MaxReceivers:           normalize(cfg.MaxReceivers, DefaultMaxReceivers, HardMaxReceivers),
		MaxGenerationsPerFrame: normalize(cfg.MaxGenerationsPerFrame, DefaultMaxGenerationsPerFrame, HardMaxGenerationsPerFrame),
	}
}

func validateMedium(mediumID string, m Medium) error {
	if mediumID == "" || !finite(m.Thickness) || m.Thickness < 0 ||
		!finite(m.IOR) || m.IOR < 1 || !finite(m.Absorb) || m.Absorb < 0 {
		return ErrInvalidMedium
	}
	return nil
}

func validateProjectorSpec(spec ProjectorSpec) error {
	if spec.ID == "" || zeroVec(spec.LightDir) || !finite(spec.LightDir.X) ||
		!finite(spec.LightDir.Y) || !finite(spec.LightDir.Z) ||
		!finite(spec.Intensity) || spec.Intensity < 0 || spec.Intensity > MaxIntensity ||
		!finite(spec.WaterPhase) || spec.WaterPhase < 0 || spec.WaterPhase > 1 {
		return ErrInvalidProjector
	}
	return nil
}

func validateReceiverSpec(spec ReceiverSpec) error {
	if spec.ID == "" || zeroVec(spec.Normal) || !finite(spec.Normal.X) ||
		!finite(spec.Normal.Y) || !finite(spec.Normal.Z) {
		return ErrInvalidReceiver
	}
	return nil
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func zeroVec(v Vec3) bool {
	return v.X == 0 && v.Y == 0 && v.Z == 0
}

func (p *CausticProjectionPlanner) firstFreePage() (int, bool) {
	for index := 0; index < p.limits.MaxPages; index++ {
		if _, used := p.pages[index]; !used {
			return index, true
		}
	}
	return 0, false
}

func buildRestoredPlanner(state snapshotState) (*CausticProjectionPlanner, error) {
	limits := normalizeLimits(state.Limits)
	if state.Limits != limits {
		return nil, ErrBadSnapshot
	}
	if state.Generations < 0 || state.Generations > limits.MaxGenerationsPerFrame {
		return nil, ErrBadSnapshot
	}
	if len(state.Projectors) > limits.MaxProjectors || len(state.Pages) > limits.MaxPages {
		return nil, ErrBadSnapshot
	}

	next := &CausticProjectionPlanner{
		limits:      limits,
		mediums:     make(map[string]Medium, len(state.Mediums)),
		projectors:  make(map[string]*projectorState, len(state.Projectors)),
		receivers:   make(map[string]ReceiverSpec, len(state.Receivers)),
		bindings:    make(map[string]map[string]struct{}, len(state.Projectors)),
		pages:       make(map[int]AtlasPage, len(state.Pages)),
		generations: state.Generations,
	}
	for id, m := range state.Mediums {
		if err := validateMedium(id, m); err != nil {
			return nil, err
		}
		next.mediums[id] = m
	}
	for id, receiver := range state.Receivers {
		if receiver.ID != id {
			return nil, ErrBadSnapshot
		}
		if err := validateReceiverSpec(receiver); err != nil {
			return nil, err
		}
		next.receivers[id] = receiver
	}
	for id, proj := range state.Projectors {
		if proj.ID != id {
			return nil, ErrBadSnapshot
		}
		if err := validateProjectorSpec(ProjectorSpec{
			ID:         proj.ID,
			LightDir:   proj.LightDir,
			WaterPhase: proj.Phase,
			Intensity:  proj.Intensity,
			MediumID:   proj.MediumID,
		}); err != nil {
			return nil, err
		}
		copyProj := proj
		next.projectors[id] = &projectorState{spec: copyProj}
		next.bindings[id] = make(map[string]struct{})
	}
	for projectorID, receiverIDs := range state.Bindings {
		if _, ok := next.projectors[projectorID]; !ok {
			return nil, ErrBadSnapshot
		}
		bound := next.bindings[projectorID]
		if len(receiverIDs) > limits.MaxReceivers {
			return nil, ErrBadSnapshot
		}
		for _, receiverID := range receiverIDs {
			if _, ok := next.receivers[receiverID]; !ok {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := bound[receiverID]; duplicate {
				return nil, ErrBadSnapshot
			}
			bound[receiverID] = struct{}{}
		}
	}
	for _, page := range state.Pages {
		if page.Index < 0 || page.Index >= limits.MaxPages || page.Generation == 0 ||
			page.Resolution != limits.PageResolution {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := next.pages[page.Index]; duplicate {
			return nil, ErrBadSnapshot
		}
		proj, ok := next.projectors[page.ProjectorID]
		if !ok || proj.spec.Page != page.Index || proj.spec.Generation != page.Generation {
			return nil, ErrBadSnapshot
		}
		if page.Receivers != len(next.bindings[page.ProjectorID]) {
			return nil, ErrBadSnapshot
		}
		next.pages[page.Index] = page
	}
	for id, proj := range next.projectors {
		if proj.spec.Page < 0 {
			if proj.spec.Generation != 0 {
				return nil, ErrBadSnapshot
			}
			continue
		}
		page, ok := next.pages[proj.spec.Page]
		if !ok || page.ProjectorID != id {
			return nil, ErrBadSnapshot
		}
	}
	return next, nil
}
