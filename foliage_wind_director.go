package task

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidPatch     = errors.New("invalid patch spec")
	ErrDuplicatePatch   = errors.New("duplicate patch name")
	ErrPatchNotFound    = errors.New("patch not found")
	ErrPatchLimit       = errors.New("patch limit reached")
	ErrInstanceLimit    = errors.New("instance limit reached")
	ErrInvalidWind      = errors.New("invalid wind field")
	ErrInvalidStiffness = errors.New("invalid stiffness")
	ErrInvalidBudget    = errors.New("invalid instance budget")
	ErrInvalidLod       = errors.New("invalid lod level")
	ErrInvalidCrossfade = errors.New("invalid crossfade request")
	ErrInvalidTime      = errors.New("time precedes patch registration")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Defaults applied when the director configuration leaves a field unset.
const (
	DefaultMaxPatches           = 256
	DefaultMaxInstancesPerPatch = 4096
	DefaultMaxCrossfade         = 5 * time.Second
	DefaultWindBlend            = 2 * time.Second

	defaultStiffness = 1.0
	defaultSeed      = 1
	snapshotVersion  = 1
)

// MaxLodLevel is the coarsest supported vegetation level of detail.
const MaxLodLevel = 3

// MaxStiffness is the largest accepted bending stiffness factor.
const MaxStiffness = 8.0

// PatchID identifies one vegetation patch inside the director.
type PatchID string

// Vec2 is a two dimensional offset in patch local space.
type Vec2 struct {
	X float64
	Y float64
}

// InstanceSpec describes one plant instance of a patch.
type InstanceSpec struct {
	Distance float64
	Height   float64
}

// PatchSpec is the caller supplied description of a vegetation patch.
type PatchSpec struct {
	Name      string
	Instances []InstanceSpec
}

// WindField is the global wind state shared by every patch.
type WindField struct {
	AngleDeg   float64
	Strength   float64
	GustAmp    float64
	GustPeriod time.Duration
}

// DirectorConfig carries the hard limits of the director.
type DirectorConfig struct {
	MaxPatches           int
	MaxInstancesPerPatch int
	MaxCrossfade         time.Duration
	WindBlend            time.Duration
}

// InstanceBend reports the bending result of one active instance.
type InstanceBend struct {
	Index int
	Phase float64
	Tip   Vec2
}

// BendState is the per patch bending result at one instant.
type BendState struct {
	Patch     PatchID
	At        time.Time
	Direction Vec2
	Strength  float64
	Level     int
	LevelFrom int
	LevelTo   int
	Fade      float64
	Active    []InstanceBend
}

// PatchState reports the stored configuration of one patch.
type PatchState struct {
	ID        PatchID
	Name      string
	Wind      WindField
	Target    WindField
	Stiffness float64
	Seed      uint64
	Level     int
	LevelFrom int
	LevelTo   int
	Fade      float64
	Budget    int
	Instances int
	Active    int
}

type registeredInstance struct {
	spec  InstanceSpec
	index int
}

type patchData struct {
	id            PatchID
	name          string
	instances     []registeredInstance
	instanceTotal int
	specByIndex   map[int]InstanceSpec
	stiffness     float64
	seed          uint64
	level         int
	levelFrom     int
	levelTo       int
	fadeStart     time.Time
	fadeDuration  time.Duration
	budget        int
	registeredAt  time.Time
}

// FoliageWindDirector owns the patches, the shared wind and the LOD state.
type FoliageWindDirector struct {
	mu sync.Mutex

	cfg      DirectorConfig
	now      time.Time
	nextID   uint64
	patches  map[PatchID]*patchData
	windFrom WindField
	windTo   WindField
	windAt   time.Time
	windDur  time.Duration
	windSet  bool
}

// NewFoliageWindDirector builds an empty director with the given limits.
func NewFoliageWindDirector(cfg DirectorConfig) *FoliageWindDirector {
	if cfg.MaxPatches <= 0 {
		cfg.MaxPatches = DefaultMaxPatches
	}
	if cfg.MaxInstancesPerPatch <= 0 {
		cfg.MaxInstancesPerPatch = DefaultMaxInstancesPerPatch
	}
	if cfg.MaxCrossfade <= 0 {
		cfg.MaxCrossfade = DefaultMaxCrossfade
	}
	if cfg.WindBlend <= 0 {
		cfg.WindBlend = DefaultWindBlend
	}
	return &FoliageWindDirector{
		cfg:     cfg,
		nextID:  1,
		patches: make(map[PatchID]*patchData),
		windDur: cfg.WindBlend,
	}
}

// SetNow injects the clock used by wind blending and LOD transitions.
func (d *FoliageWindDirector) SetNow(now time.Time) {
	d.mu.Lock()
	d.now = now
	d.mu.Unlock()
}

// RegisterPatch adds one vegetation patch and returns its identifier.
func (d *FoliageWindDirector) RegisterPatch(patch PatchSpec) (PatchID, error) {
	name := strings.TrimSpace(patch.Name)
	if name == "" || len(patch.Instances) == 0 {
		return "", ErrInvalidPatch
	}
	if len(patch.Instances) > d.cfg.MaxInstancesPerPatch {
		return "", ErrInstanceLimit
	}
	for _, inst := range patch.Instances {
		if !validInstance(inst) {
			return "", ErrInvalidPatch
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.nameExists(name) {
		return "", ErrDuplicatePatch
	}
	if len(d.patches) >= d.cfg.MaxPatches {
		return "", ErrPatchLimit
	}

	id := PatchID("patch-" + strconv.FormatUint(d.nextID, 10))
	d.nextID++
	instances := make([]registeredInstance, len(patch.Instances))
	specByIndex := make(map[int]InstanceSpec, len(patch.Instances))
	for i, inst := range patch.Instances {
		instances[i] = registeredInstance{spec: inst, index: i}
		specByIndex[i] = inst
	}
	d.patches[id] = &patchData{
		id:            id,
		name:          name,
		instances:     instances,
		instanceTotal: len(instances),
		specByIndex:   specByIndex,
		stiffness:     defaultStiffness,
		seed:          defaultSeed,
		level:         0,
		levelFrom:     0,
		levelTo:       0,
		budget:        len(instances),
		registeredAt:  d.now,
	}
	return id, nil
}

// SetWind starts a continuous transition towards the supplied wind field.
func (d *FoliageWindDirector) SetWind(field WindField) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !validWind(field) {
		return ErrInvalidWind
	}
	current := d.windFrom
	if d.windSet {
		current = effectiveWind(d.windFrom, d.windTo, d.windAt, d.windDur, d.now)
	}
	d.windFrom = current
	d.windTo = field
	d.windAt = d.now
	d.windDur = d.cfg.WindBlend
	d.windSet = true
	return nil
}

// SetStiffness overrides the bending stiffness of one patch.
func (d *FoliageWindDirector) SetStiffness(patch PatchID, stiffness float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return ErrPatchNotFound
	}
	if math.IsNaN(stiffness) || math.IsInf(stiffness, 0) || stiffness < 0 || stiffness > MaxStiffness {
		return ErrInvalidStiffness
	}
	p.stiffness = stiffness
	return nil
}

// SetPhase replaces the instance phase seed of one patch.
func (d *FoliageWindDirector) SetPhase(patch PatchID, seed uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return ErrPatchNotFound
	}
	p.seed = seed
	return nil
}

// Bend evaluates the patch at the supplied instant.
func (d *FoliageWindDirector) Bend(patch PatchID, at time.Time) (BendState, error) {
	runtime.Gosched()
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return BendState{}, ErrPatchNotFound
	}
	if at.Before(p.registeredAt) {
		return BendState{}, ErrInvalidTime
	}

	field := d.windAtTime(at)
	direction := windDirection(field.AngleDeg)
	level, from, to, fade := p.lodAt(at)

	fromTips := p.levelTips(from, field, at)
	toTips := p.levelTips(to, field, at)
	indices := unionIndices(fromTips, toTips, fade)
	active := make([]InstanceBend, 0, len(indices))
	for _, index := range indices {
		phase := phaseFor(p.seed, index, p.instanceSpec(index))
		var tip Vec2
		if fade <= 0 {
			tip = fromTips[index]
		} else if fade >= 1 {
			tip = toTips[index]
		} else {
			fromTip, hasFrom := fromTips[index]
			toTip, hasTo := toTips[index]
			if hasFrom {
				tip.X += fromTip.X * (1 - fade)
				tip.Y += fromTip.Y * (1 - fade)
			}
			if hasTo {
				tip.X += toTip.X * fade
				tip.Y += toTip.Y * fade
			}
		}
		active = append(active, InstanceBend{Index: index, Phase: phase, Tip: tip})
	}

	return BendState{
		Patch:     p.id,
		At:        at,
		Direction: direction,
		Strength:  field.Strength,
		Level:     level,
		LevelFrom: from,
		LevelTo:   to,
		Fade:      fade,
		Active:    active,
	}, nil
}

// SetLod switches the patch to the requested level immediately.
func (d *FoliageWindDirector) SetLod(patch PatchID, level int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return ErrPatchNotFound
	}
	if level < 0 || level > MaxLodLevel {
		return ErrInvalidLod
	}
	p.level = level
	p.levelFrom = level
	p.levelTo = level
	p.fadeStart = time.Time{}
	p.fadeDuration = 0
	return nil
}

// Crossfade starts a transition between two vegetation levels.
func (d *FoliageWindDirector) Crossfade(patch PatchID, from, to int, duration time.Duration) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return ErrPatchNotFound
	}
	current, _, _, _ := p.lodAt(d.now)
	if from < 0 || from > MaxLodLevel || to < 0 || to > MaxLodLevel ||
		from != current || from == to || duration <= 0 || duration > d.cfg.MaxCrossfade {
		return ErrInvalidCrossfade
	}
	p.level = from
	p.levelFrom = from
	p.levelTo = to
	p.fadeStart = d.now
	p.fadeDuration = duration
	return nil
}

// SetBudget caps the number of instances that take part in bending.
func (d *FoliageWindDirector) SetBudget(patch PatchID, instances int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return ErrPatchNotFound
	}
	if instances < 1 || instances > p.instanceTotal || instances > d.cfg.MaxInstancesPerPatch {
		return ErrInvalidBudget
	}
	p.budget = instances
	return nil
}

// Query returns the stored configuration of one patch.
func (d *FoliageWindDirector) Query(patch PatchID) (PatchState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return PatchState{}, ErrPatchNotFound
	}
	level, from, to, fade := p.lodAt(d.now)
	field := d.windAtTime(d.now)
	fromTips := p.levelTips(from, field, d.now)
	toTips := p.levelTips(to, field, d.now)
	return PatchState{
		ID:        p.id,
		Name:      p.name,
		Wind:      field,
		Target:    d.windTo,
		Stiffness: p.stiffness,
		Seed:      p.seed,
		Level:     level,
		LevelFrom: from,
		LevelTo:   to,
		Fade:      fade,
		Budget:    p.budget,
		Instances: p.instanceTotal,
		Active:    len(unionIndices(fromTips, toTips, fade)),
	}, nil
}

// Reset restores the patch parameters captured at registration time.
func (d *FoliageWindDirector) Reset(patch PatchID) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.patches[patch]
	if !ok {
		return ErrPatchNotFound
	}
	p.stiffness = defaultStiffness
	p.seed = defaultSeed
	p.level = 0
	p.levelFrom = 0
	p.levelTo = 0
	p.fadeStart = time.Time{}
	p.fadeDuration = 0
	p.budget = p.instanceTotal
	return nil
}

// Snapshot serialises the wind, patch parameters and transition progress.
func (d *FoliageWindDirector) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	payload := snapshotPayload{
		Version: snapshotVersion,
		Now:     d.now,
		NextID:  d.nextID,
		Wind: snapshotWind{
			From:     d.windFrom,
			Target:   d.windTo,
			Start:    d.windAt,
			Duration: d.windDur,
			Set:      d.windSet,
		},
		Patches: make([]snapshotPatch, 0, len(d.patches)),
	}

	ids := make([]string, 0, len(d.patches))
	for id := range d.patches {
		ids = append(ids, string(id))
	}
	sort.Strings(ids)
	for _, rawID := range ids {
		p := d.patches[PatchID(rawID)]
		level, from, to, fade := p.lodAt(d.now)
		sp := snapshotPatch{
			ID:            string(p.id),
			Name:          p.name,
			RegisteredAt:  p.registeredAt,
			Stiffness:     p.stiffness,
			Seed:          p.seed,
			Level:         level,
			LevelFrom:     from,
			LevelTo:       to,
			Fade:          fade,
			Budget:        p.budget,
			InstanceCount: p.instanceTotal,
		}
		if p.fadeDuration > 0 && d.now.Sub(p.fadeStart) < p.fadeDuration {
			sp.CrossfadeStart = p.fadeStart
			sp.CrossfadeDuration = p.fadeDuration
		}

		pool := p.budgetPool()
		sp.Instances = make([]snapshotInstance, len(pool))
		for i, inst := range pool {
			sp.Instances[i] = snapshotInstance{
				Index:    inst.index,
				Distance: inst.spec.Distance,
				Height:   inst.spec.Height,
			}
		}
		payload.Patches = append(payload.Patches, sp)
	}

	checksum, err := snapshotChecksum(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	payload.Checksum = checksum
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the director state from a snapshot payload.
func (d *FoliageWindDirector) Restore(data []byte) error {
	var payload snapshotPayload
	if len(data) == 0 || json.Unmarshal(data, &payload) != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	checksum, err := snapshotChecksum(payload)
	if err != nil || checksum != payload.Checksum {
		return ErrBadSnapshot
	}
	state, err := d.stateFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	d.mu.Lock()
	d.now = state.now
	d.nextID = state.nextID
	d.patches = state.patches
	d.windFrom = state.windFrom
	d.windTo = state.windTo
	d.windAt = state.windAt
	d.windDur = state.windDur
	d.windSet = state.windSet
	d.mu.Unlock()
	return nil
}

type snapshotPayload struct {
	Version  int             `json:"version"`
	Checksum uint64          `json:"checksum"`
	Now      time.Time       `json:"now"`
	NextID   uint64          `json:"next_id"`
	Wind     snapshotWind    `json:"wind"`
	Patches  []snapshotPatch `json:"patches"`
}

type snapshotWind struct {
	From     WindField     `json:"from"`
	Target   WindField     `json:"target"`
	Start    time.Time     `json:"start"`
	Duration time.Duration `json:"duration"`
	Set      bool          `json:"set"`
}

type snapshotPatch struct {
	ID                string             `json:"id"`
	Name              string             `json:"name"`
	RegisteredAt      time.Time          `json:"registered_at"`
	Instances         []snapshotInstance `json:"instances"`
	Stiffness         float64            `json:"stiffness"`
	Seed              uint64             `json:"seed"`
	Level             int                `json:"level"`
	LevelFrom         int                `json:"level_from"`
	LevelTo           int                `json:"level_to"`
	Fade              float64            `json:"fade"`
	CrossfadeStart    time.Time          `json:"crossfade_start"`
	CrossfadeDuration time.Duration      `json:"crossfade_duration"`
	Budget            int                `json:"budget"`
	InstanceCount     int                `json:"instance_count"`
}

type snapshotInstance struct {
	Index    int     `json:"index"`
	Distance float64 `json:"distance"`
	Height   float64 `json:"height"`
}

type directorState struct {
	now      time.Time
	nextID   uint64
	patches  map[PatchID]*patchData
	windFrom WindField
	windTo   WindField
	windAt   time.Time
	windDur  time.Duration
	windSet  bool
}

func (d *FoliageWindDirector) stateFromSnapshot(payload snapshotPayload) (directorState, error) {
	var state directorState
	if !validWind(payload.Wind.From) || !validWind(payload.Wind.Target) || payload.Wind.Duration <= 0 {
		return state, ErrBadSnapshot
	}
	if len(payload.Patches) > d.cfg.MaxPatches {
		return state, ErrBadSnapshot
	}

	state = directorState{
		now:      payload.Now,
		nextID:   payload.NextID,
		patches:  make(map[PatchID]*patchData, len(payload.Patches)),
		windFrom: payload.Wind.From,
		windTo:   payload.Wind.Target,
		windAt:   payload.Wind.Start,
		windDur:  payload.Wind.Duration,
		windSet:  payload.Wind.Set,
	}
	names := make(map[string]struct{}, len(payload.Patches))
	maxSuffix := uint64(0)
	for _, sp := range payload.Patches {
		name := strings.TrimSpace(sp.Name)
		id := PatchID(sp.ID)
		if name == "" || sp.Name != name || id == "" || sp.Instances == nil || len(sp.Instances) == 0 ||
			sp.InstanceCount < len(sp.Instances) || sp.InstanceCount > d.cfg.MaxInstancesPerPatch {
			return directorState{}, ErrBadSnapshot
		}
		if _, exists := state.patches[id]; exists {
			return directorState{}, ErrBadSnapshot
		}
		if _, exists := names[name]; exists {
			return directorState{}, ErrBadSnapshot
		}
		names[name] = struct{}{}

		if math.IsNaN(sp.Stiffness) || math.IsInf(sp.Stiffness, 0) ||
			sp.Stiffness < 0 || sp.Stiffness > MaxStiffness {
			return directorState{}, ErrBadSnapshot
		}
		if sp.Budget < 1 || sp.Budget > sp.InstanceCount || sp.Budget > d.cfg.MaxInstancesPerPatch {
			return directorState{}, ErrBadSnapshot
		}
		if sp.Level < 0 || sp.Level > MaxLodLevel || sp.LevelFrom < 0 || sp.LevelFrom > MaxLodLevel ||
			sp.LevelTo < 0 || sp.LevelTo > MaxLodLevel {
			return directorState{}, ErrBadSnapshot
		}
		if math.IsNaN(sp.Fade) || math.IsInf(sp.Fade, 0) || sp.Fade < 0 || sp.Fade > 1 {
			return directorState{}, ErrBadSnapshot
		}

		p := &patchData{
			id:            id,
			name:          name,
			stiffness:     sp.Stiffness,
			seed:          sp.Seed,
			level:         sp.Level,
			levelFrom:     sp.LevelFrom,
			levelTo:       sp.LevelTo,
			fadeStart:     sp.CrossfadeStart,
			fadeDuration:  sp.CrossfadeDuration,
			budget:        sp.Budget,
			registeredAt:  sp.RegisteredAt,
			instances:     make([]registeredInstance, len(sp.Instances)),
			instanceTotal: sp.InstanceCount,
			specByIndex:   make(map[int]InstanceSpec, len(sp.Instances)),
		}

		seenIndices := make(map[int]struct{}, len(sp.Instances))
		for i, inst := range sp.Instances {
			spec := InstanceSpec{Distance: inst.Distance, Height: inst.Height}
			if inst.Index < 0 || inst.Index >= sp.InstanceCount || !validInstance(spec) {
				return directorState{}, ErrBadSnapshot
			}
			if _, exists := seenIndices[inst.Index]; exists {
				return directorState{}, ErrBadSnapshot
			}
			seenIndices[inst.Index] = struct{}{}
			p.instances[i] = registeredInstance{spec: spec, index: inst.Index}
			p.specByIndex[inst.Index] = spec
		}

		if sp.CrossfadeDuration < 0 || sp.CrossfadeDuration > d.cfg.MaxCrossfade {
			return directorState{}, ErrBadSnapshot
		}
		if sp.CrossfadeDuration == 0 {
			if sp.Level != sp.LevelFrom || sp.Level != sp.LevelTo || sp.Fade != 0 {
				return directorState{}, ErrBadSnapshot
			}
		} else {
			elapsed := payload.Now.Sub(sp.CrossfadeStart)
			expectedFade := 0.0
			if elapsed > 0 {
				expectedFade = float64(elapsed) / float64(sp.CrossfadeDuration)
			}
			if sp.LevelFrom == sp.LevelTo || sp.Level != sp.LevelFrom || expectedFade >= 1 ||
				math.Abs(sp.Fade-expectedFade) > 1e-9 {
				return directorState{}, ErrBadSnapshot
			}
		}

		state.patches[id] = p
		if suffix, ok := patchIDSuffix(id); ok && suffix > maxSuffix {
			maxSuffix = suffix
		}
	}

	if state.nextID == 0 || state.nextID <= maxSuffix {
		state.nextID = maxSuffix + 1
	}
	return state, nil
}

func (d *FoliageWindDirector) nameExists(name string) bool {
	for _, p := range d.patches {
		if p.name == name {
			return true
		}
	}
	return false
}

func (p *patchData) lodAt(at time.Time) (level, from, to int, fade float64) {
	if p.fadeDuration <= 0 {
		return p.level, p.level, p.level, 0
	}
	elapsed := at.Sub(p.fadeStart)
	if elapsed <= 0 {
		return p.levelFrom, p.levelFrom, p.levelTo, 0
	}
	if elapsed >= p.fadeDuration {
		return p.levelTo, p.levelTo, p.levelTo, 0
	}
	return p.levelFrom, p.levelFrom, p.levelTo, float64(elapsed) / float64(p.fadeDuration)
}

func (p *patchData) budgetPool() []registeredInstance {
	pool := append([]registeredInstance(nil), p.instances...)
	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].spec.Distance == pool[j].spec.Distance {
			return pool[i].index < pool[j].index
		}
		return pool[i].spec.Distance < pool[j].spec.Distance
	})
	if p.budget >= len(pool) {
		return pool
	}
	return pool[:p.budget]
}

func (p *patchData) levelIndices(level int) []int {
	pool := p.budgetPool()
	if len(pool) == 0 {
		return nil
	}
	if level <= 0 {
		out := make([]int, len(pool))
		for i, inst := range pool {
			out[i] = inst.index
		}
		sort.Ints(out)
		return out
	}

	stride := 1 << uint(level)
	keep := make([]bool, len(pool))
	for i := 0; i < len(pool); i += stride {
		keep[i] = true
	}
	keep[0] = true
	keep[len(pool)-1] = true
	out := make([]int, 0, len(pool))
	for i, inst := range pool {
		if keep[i] {
			out = append(out, inst.index)
		}
	}
	sort.Ints(out)
	return out
}

func (p *patchData) levelTips(level int, field WindField, at time.Time) map[int]Vec2 {
	indices := p.levelIndices(level)
	tips := make(map[int]Vec2, len(indices))
	direction := windDirection(field.AngleDeg)
	for _, index := range indices {
		spec := p.instanceSpec(index)
		phase := phaseFor(p.seed, index, spec)
		magnitude := field.Strength * p.stiffness * spec.Height
		magnitude *= instanceSway(field, at, phase)
		tips[index] = Vec2{X: direction.X * magnitude, Y: direction.Y * magnitude}
	}
	return tips
}

func (p *patchData) instanceSpec(index int) InstanceSpec {
	if spec, ok := p.specByIndex[index]; ok {
		return spec
	}
	return InstanceSpec{}
}

func unionIndices(from, to map[int]Vec2, fade float64) []int {
	if fade <= 0 {
		return sortedKeys(from)
	}
	if fade >= 1 {
		return sortedKeys(to)
	}
	seen := make(map[int]struct{}, len(from)+len(to))
	for index := range from {
		seen[index] = struct{}{}
	}
	for index := range to {
		seen[index] = struct{}{}
	}
	out := make([]int, 0, len(seen))
	for index := range seen {
		out = append(out, index)
	}
	sort.Ints(out)
	return out
}

func sortedKeys(m map[int]Vec2) []int {
	out := make([]int, 0, len(m))
	for index := range m {
		out = append(out, index)
	}
	sort.Ints(out)
	return out
}

func validInstance(inst InstanceSpec) bool {
	return !math.IsNaN(inst.Distance) && !math.IsInf(inst.Distance, 0) && inst.Distance >= 0 &&
		!math.IsNaN(inst.Height) && !math.IsInf(inst.Height, 0) && inst.Height >= 0
}

func validWind(field WindField) bool {
	if math.IsNaN(field.AngleDeg) || math.IsInf(field.AngleDeg, 0) ||
		math.IsNaN(field.Strength) || math.IsInf(field.Strength, 0) ||
		math.IsNaN(field.GustAmp) || math.IsInf(field.GustAmp, 0) {
		return false
	}
	return field.Strength >= 0 && field.Strength <= 1 &&
		field.GustAmp >= 0 && field.GustAmp <= 1 &&
		field.GustPeriod >= 0
}

func effectiveWind(from, to WindField, start time.Time, duration time.Duration, at time.Time) WindField {
	if duration <= 0 || !at.After(start) {
		return from
	}
	elapsed := at.Sub(start)
	if elapsed >= duration {
		return to
	}
	from.AngleDeg = normalizeAngle(from.AngleDeg)
	to.AngleDeg = normalizeAngle(to.AngleDeg)
	t := float64(elapsed) / float64(duration)
	delta := math.Mod(to.AngleDeg-from.AngleDeg+540, 360) - 180
	return WindField{
		AngleDeg:   normalizeAngle(from.AngleDeg + delta*t),
		Strength:   lerp(from.Strength, to.Strength, t),
		GustAmp:    lerp(from.GustAmp, to.GustAmp, t),
		GustPeriod: lerpDuration(from.GustPeriod, to.GustPeriod, t),
	}
}

func windDirection(angleDeg float64) Vec2 {
	radians := normalizeAngle(angleDeg) * math.Pi / 180
	return Vec2{X: math.Cos(radians), Y: math.Sin(radians)}
}

func normalizeAngle(angle float64) float64 {
	angle = math.Mod(angle, 360)
	if angle < 0 {
		angle += 360
	}
	return angle
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func instanceSway(field WindField, at time.Time, phase float64) float64 {
	period := field.GustPeriod
	if period <= 0 {
		period = time.Second
	}
	const naturalSwing = 0.2
	const gustSwing = 0.75
	amplitude := naturalSwing + gustSwing*field.GustAmp
	periodSeconds := float64(period) / float64(time.Second)
	seconds := float64(at.Unix()) + float64(at.Nanosecond())/float64(time.Second)
	phaseOffset := math.Mod(seconds, periodSeconds) / periodSeconds
	if phaseOffset < 0 {
		phaseOffset += 1
	}
	return 1 + amplitude*math.Sin(2*math.Pi*(phaseOffset+phase))
}

func phaseFor(seed uint64, index int, spec InstanceSpec) float64 {
	h := splitMix64(seed)
	h ^= splitMix64(uint64(index) + 0x9e3779b97f4a7c15)
	h ^= splitMix64(math.Float64bits(spec.Distance))
	h ^= splitMix64(math.Float64bits(spec.Height))
	h = splitMix64(h)
	return float64(h>>11) / float64(uint64(1)<<53)
}

func splitMix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func (d *FoliageWindDirector) windAtTime(at time.Time) WindField {
	if !d.windSet {
		return d.windFrom
	}
	return effectiveWind(d.windFrom, d.windTo, d.windAt, d.windDur, at)
}

func lerpDuration(a, b time.Duration, t float64) time.Duration {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	value := lerp(float64(a), float64(b), t)
	if value <= 0 {
		return 0
	}
	if value >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(math.Round(value))
}

func snapshotChecksum(payload snapshotPayload) (uint64, error) {
	payload.Checksum = 0
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	hash := fnv.New64a()
	if _, err := hash.Write(data); err != nil {
		return 0, err
	}
	return hash.Sum64(), nil
}

func patchIDSuffix(id PatchID) (uint64, bool) {
	const prefix = "patch-"
	raw := string(id)
	if !strings.HasPrefix(raw, prefix) {
		return 0, false
	}
	suffix, err := strconv.ParseUint(strings.TrimPrefix(raw, prefix), 10, 64)
	if err != nil {
		return 0, false
	}
	return suffix, true
}
