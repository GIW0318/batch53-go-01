package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"sync"
)

var (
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

	snapshotFormatVersion = 1
	maxFiniteShade        = 1e300
)

// BudgetReport is the read-only usage summary of the planner.
type BudgetReport struct {
	Lights          int
	Tables          int
	Evaluations     int
	SpecularSamples int
}

type lightRecord struct {
	Spec          LightSpec
	DeclaredShape LightShape
	Slot          int
}

type plannerState struct {
	lights           map[string]lightRecord
	tables           map[TableKey]LtcTable
	shapeGenerations map[LightShape]uint64
	assignments      map[string]map[string]struct{}
	nextSlot         int
	evaluations      int
	specularSamples  int
}

// AreaLightLtcPlanner keeps area lights, their LTC tables and the per-object
// light lists used by the shading pass.
type AreaLightLtcPlanner struct {
	mu     sync.Mutex
	limits PlannerLimits
	state  *plannerState
}

func newPlannerState() *plannerState {
	return &plannerState{
		lights:           make(map[string]lightRecord),
		tables:           make(map[TableKey]LtcTable),
		shapeGenerations: make(map[LightShape]uint64),
		assignments:      make(map[string]map[string]struct{}),
	}
}

// NewAreaLightLtcPlanner creates a planner, filling every zero limit with its
// documented default.
func NewAreaLightLtcPlanner(cfg PlannerLimits) *AreaLightLtcPlanner {
	return &AreaLightLtcPlanner{
		limits: normalizeLimits(cfg),
		state:  newPlannerState(),
	}
}

// Limits returns the effective capacity and work limits.
func (p *AreaLightLtcPlanner) Limits() PlannerLimits {
	return normalizeLimits(p.limits)
}

func normalizeLimits(cfg PlannerLimits) PlannerLimits {
	return PlannerLimits{
		MaxLights:          normalizeLimit(cfg.MaxLights, DefaultMaxLights, HardMaxLights),
		MaxPerObject:       normalizeLimit(cfg.MaxPerObject, DefaultMaxPerObject, HardMaxPerObject),
		MaxTableSize:       normalizeLimit(cfg.MaxTableSize, DefaultMaxTableSize, HardMaxTableSize),
		MaxSpecularSamples: normalizeLimit(cfg.MaxSpecularSamples, DefaultMaxSpecularSamples, HardMaxSpecularSamples),
		MaxEvaluations:     normalizeLimit(cfg.MaxEvaluations, DefaultMaxEvaluations, HardMaxEvaluations),
	}
}

func normalizeLimit(value, def, hard int) int {
	if value <= 0 {
		value = def
	}
	if value > hard {
		value = hard
	}
	return value
}

func (p *AreaLightLtcPlanner) ensureStateLocked() *plannerState {
	if p.state == nil {
		p.state = newPlannerState()
	}
	return p.state
}

func validShape(shape LightShape) bool {
	switch shape {
	case ShapeRect, ShapeDisk, ShapeSegment:
		return true
	default:
		return false
	}
}

func validScale(scale Vec3) bool {
	return finitePositive(scale.X) && finitePositive(scale.Y) && finitePositive(scale.Z)
}

func finitePositive(value float64) bool {
	return value > 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func normalizeSpec(spec LightSpec) LightSpec {
	if spec.Scale.X == spec.Scale.Y && spec.Scale.Y == spec.Scale.Z {
		return spec
	}

	// An anisotropic area light cannot be represented faithfully by the
	// per-shape LTC table. Degrade it to the disk whose support range covers
	// the largest scaled axis.
	largest := math.Max(spec.Scale.X, math.Max(spec.Scale.Y, spec.Scale.Z))
	spec.Shape = ShapeDisk
	spec.Scale = Vec3{X: largest, Y: largest, Z: largest}
	return spec
}

func sameShapeAndScale(a, b LightSpec) bool {
	return a.Shape == b.Shape && a.Scale == b.Scale
}

// RegisterLight adds one area light and returns its slot index.
func (p *AreaLightLtcPlanner) RegisterLight(spec LightSpec) (int, error) {
	if spec.ID == "" || !validShape(spec.Shape) || !finitePositive(spec.Energy) {
		return 0, ErrInvalidLight
	}
	if !validScale(spec.Scale) {
		return 0, ErrInvalidScale
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	if _, exists := state.lights[spec.ID]; exists {
		return 0, ErrDuplicateLight
	}
	limits := normalizeLimits(p.limits)
	if len(state.lights) >= limits.MaxLights {
		return 0, ErrLightCap
	}

	slot := state.nextSlot
	state.nextSlot++
	state.lights[spec.ID] = lightRecord{
		Spec:          normalizeSpec(spec),
		DeclaredShape: spec.Shape,
		Slot:          slot,
	}
	return slot, nil
}

// SetShape replaces the shape and scale of a registered light.
func (p *AreaLightLtcPlanner) SetShape(id string, spec LightSpec) error {
	if !validShape(spec.Shape) {
		return ErrInvalidLight
	}
	if !validScale(spec.Scale) {
		return ErrInvalidScale
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	record, ok := state.lights[id]
	if !ok {
		return ErrUnknownLight
	}

	replacement := normalizeSpec(LightSpec{Shape: spec.Shape, Scale: spec.Scale})
	if sameShapeAndScale(record.Spec, replacement) {
		return nil
	}

	oldShape := record.Spec.Shape
	oldDeclaredShape := record.DeclaredShape
	record.Spec.Shape = replacement.Shape
	record.Spec.Scale = replacement.Scale
	record.DeclaredShape = spec.Shape
	state.lights[id] = record

	limits := normalizeLimits(p.limits)
	seenShapes := make(map[LightShape]struct{}, 4)
	for _, shape := range []LightShape{oldDeclaredShape, oldShape, spec.Shape, replacement.Shape} {
		if _, seen := seenShapes[shape]; seen {
			continue
		}
		seenShapes[shape] = struct{}{}
		state.invalidateShapeLocked(shape, limits.MaxTableSize)
	}
	return nil
}

// BakeLtc bakes or revives the table of one shape and roughness bucket.
func (p *AreaLightLtcPlanner) BakeLtc(shape LightShape, bucket int) (LtcTable, error) {
	if !validShape(shape) {
		return LtcTable{}, ErrInvalidLight
	}
	if bucket < 0 || bucket >= RoughnessBuckets {
		return LtcTable{}, ErrInvalidRoughness
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	limits := normalizeLimits(p.limits)
	generation := state.generationForShapeLocked(shape)
	key := TableKey{Shape: shape, Bucket: bucket}
	table := state.tables[key]
	table.Key = key
	table.Generation = generation
	table.Size = limits.MaxTableSize
	table.Ready = true
	state.tables[key] = table
	return table, nil
}

// TableFor returns the current table state for a shape and bucket.
func (p *AreaLightLtcPlanner) TableFor(shape LightShape, bucket int) (LtcTable, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	if !validShape(shape) || bucket < 0 || bucket >= RoughnessBuckets {
		return LtcTable{}, false
	}

	if generation := state.shapeGenerations[shape]; generation != 0 {
		key := TableKey{Shape: shape, Bucket: bucket}
		if table, ok := state.tables[key]; ok && table.Generation < generation {
			table.Generation = generation
			table.Ready = false
			state.tables[key] = table
		}
	}

	table, ok := state.tables[TableKey{Shape: shape, Bucket: bucket}]
	return table, ok
}

// AssignToObject adds a light to the object light list.
func (p *AreaLightLtcPlanner) AssignToObject(objectID, lightID string) error {
	if objectID == "" {
		return ErrInvalidObject
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	if _, ok := state.lights[lightID]; !ok {
		return ErrUnknownLight
	}

	lights, exists := state.assignments[objectID]
	if exists {
		if _, duplicate := lights[lightID]; duplicate {
			return nil
		}
	}
	if !exists {
		lights = make(map[string]struct{})
		state.assignments[objectID] = lights
	}

	limits := normalizeLimits(p.limits)
	if len(lights) >= limits.MaxPerObject {
		return ErrObjectCap
	}
	lights[lightID] = struct{}{}
	return nil
}

// LightsFor returns the ordered light list of an object.
func (p *AreaLightLtcPlanner) LightsFor(objectID string) ([]string, error) {
	if objectID == "" {
		return nil, ErrInvalidObject
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	ids, exists := state.sortedLightIDsLocked(objectID)
	if !exists {
		return []string{}, nil
	}
	return ids, nil
}

// EvaluateDiffuse evaluates the diffuse contribution of the object light list.
func (p *AreaLightLtcPlanner) EvaluateDiffuse(objectID string, point, normal Vec3) (Shade, error) {
	if objectID == "" {
		return Shade{}, ErrInvalidObject
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	ids, exists := state.sortedLightIDsLocked(objectID)
	if !exists || len(ids) == 0 {
		return Shade{}, ErrNoLights
	}

	limits := normalizeLimits(p.limits)
	if state.evaluations >= limits.MaxEvaluations {
		return Shade{}, ErrEvaluationBudget
	}

	shade := state.diffuseLocked(ids, point, normal)
	state.evaluations++
	return shade, nil
}

// EvaluateSpecular evaluates the specular contribution at one roughness.
func (p *AreaLightLtcPlanner) EvaluateSpecular(objectID string, point, normal, view Vec3, roughness float64) (Shade, error) {
	if objectID == "" {
		return Shade{}, ErrInvalidObject
	}
	bucket, err := roughnessBucket(roughness)
	if err != nil {
		return Shade{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	ids, exists := state.sortedLightIDsLocked(objectID)
	if !exists || len(ids) == 0 {
		return Shade{}, ErrNoLights
	}

	frontFacing := observerInFront(normal, view)
	if frontFacing {
		for _, id := range ids {
			record := state.lights[id]
			table, ok := state.tables[TableKey{Shape: record.Spec.Shape, Bucket: bucket}]
			if !ok || !table.Ready || table.Generation != state.shapeGenerations[record.Spec.Shape] {
				return Shade{}, ErrMissingTable
			}
		}
	}

	limits := normalizeLimits(p.limits)
	if state.evaluations >= limits.MaxEvaluations {
		return Shade{}, ErrEvaluationBudget
	}

	shade := state.diffuseLocked(ids, point, normal)
	if frontFacing {
		state.addSpecularLocked(&shade, ids, point, normal, view, roughness, bucket, limits.MaxSpecularSamples)
	}
	state.evaluations++
	if frontFacing {
		state.specularSamples += shade.Samples
	}
	return shade, nil
}

// BucketFor maps a roughness value to its table bucket.
func (p *AreaLightLtcPlanner) BucketFor(roughness float64) (int, error) {
	return roughnessBucket(roughness)
}

func roughnessBucket(roughness float64) (int, error) {
	if !finite(roughness) || roughness < 0 || roughness > 1 {
		return 0, ErrInvalidRoughness
	}
	bucket := int(roughness * RoughnessBuckets)
	if bucket >= RoughnessBuckets {
		bucket = RoughnessBuckets - 1
	}
	if bucket < 0 {
		bucket = 0
	}
	return bucket, nil
}

// Invalidate retires the tables used by one light.
func (p *AreaLightLtcPlanner) Invalidate(lightID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	record, ok := state.lights[lightID]
	if !ok {
		return ErrUnknownLight
	}

	limits := normalizeLimits(p.limits)
	state.invalidateShapeLocked(record.Spec.Shape, limits.MaxTableSize)
	return nil
}

// BeginFrame resets the per-frame work counters.
func (p *AreaLightLtcPlanner) BeginFrame() {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	state.evaluations = 0
	state.specularSamples = 0
}

// Budget returns the current usage summary.
func (p *AreaLightLtcPlanner) Budget() BudgetReport {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	tables := 0
	for _, table := range state.tables {
		if table.Ready {
			tables++
		}
	}
	return BudgetReport{
		Lights:          len(state.lights),
		Tables:          tables,
		Evaluations:     state.evaluations,
		SpecularSamples: state.specularSamples,
	}
}

// Query returns the registered description of one light.
func (p *AreaLightLtcPlanner) Query(lightID string) (LightSpec, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	record, ok := state.lights[lightID]
	if !ok {
		return LightSpec{}, false
	}
	return record.Spec, true
}

func (s *plannerState) generationForShapeLocked(shape LightShape) uint64 {
	generation := s.shapeGenerations[shape]
	if generation == 0 {
		generation = 1
		s.shapeGenerations[shape] = generation
	}
	return generation
}

func (s *plannerState) invalidateShapeLocked(shape LightShape, tableSize int) {
	if !validShape(shape) {
		return
	}
	generation := s.shapeGenerations[shape] + 1
	if generation == 0 {
		generation = 1
	}
	s.shapeGenerations[shape] = generation
	for bucket := 0; bucket < RoughnessBuckets; bucket++ {
		key := TableKey{Shape: shape, Bucket: bucket}
		s.tables[key] = LtcTable{
			Key:        key,
			Generation: generation,
			Size:       tableSize,
			Ready:      false,
		}
	}
}

func (s *plannerState) sortedLightIDsLocked(objectID string) ([]string, bool) {
	assigned, exists := s.assignments[objectID]
	if !exists {
		return nil, false
	}
	ids := make([]string, 0, len(assigned))
	for id := range assigned {
		if _, ok := s.lights[id]; ok {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		left := s.lights[ids[i]].Spec
		right := s.lights[ids[j]].Spec
		leftReach := supportRange(left)
		rightReach := supportRange(right)
		if leftReach != rightReach {
			return leftReach > rightReach
		}
		if left.Energy != right.Energy {
			return left.Energy > right.Energy
		}
		return ids[i] < ids[j]
	})
	return ids, true
}

func supportRange(spec LightSpec) float64 {
	largestScale := math.Max(spec.Scale.X, math.Max(spec.Scale.Y, spec.Scale.Z))
	radius := math.Abs(spec.Radius)
	reach := radius * largestScale
	if reach == 0 && largestScale > 0 {
		reach = largestScale
	}
	if math.IsNaN(reach) {
		return 0
	}
	if math.IsInf(reach, 0) {
		return math.MaxFloat64
	}
	if reach < 0 {
		return 0
	}
	return reach
}

func observerInFront(normal, view Vec3) bool {
	n, okNormal := normalizeVec(normal)
	v, okView := normalizeVec(view)
	return okNormal && okView && dot(n, v) > 0
}

func (s *plannerState) diffuseLocked(ids []string, point, normal Vec3) Shade {
	var shade Shade
	n, ok := normalizeVec(normal)
	if !ok || !finiteVec(point) {
		return shade
	}

	for _, id := range ids {
		contribution := diffuseContribution(s.lights[id].Spec, point, n)
		shade.Diffuse = addFinite(shade.Diffuse, contribution)
	}
	return shade
}

func diffuseContribution(spec LightSpec, point, normal Vec3) float64 {
	delta := subtract(spec.Position, point)
	if !finiteVec(delta) {
		return 0
	}
	distanceSquared := dot(delta, delta)
	if !finite(distanceSquared) || distanceSquared < 0 {
		return 0
	}

	reach := supportRange(spec)
	if reach <= 0 {
		return 0
	}
	reachSquared := mulFinite(reach, reach)
	if distanceSquared > reachSquared {
		return 0
	}

	cosine := float64(1)
	if distanceSquared > 1e-18 {
		l, ok := normalizeVec(delta)
		if !ok {
			return 0
		}
		cosine = dot(normal, l)
		if cosine <= 0 {
			return 0
		}
	}

	falloff := spec.Energy / (1 + distanceSquared)
	solidAngle := float64(1)
	if reachSquared > 0 {
		scaledDistance := distanceSquared / reachSquared
		if finite(scaledDistance) {
			solidAngle = 1 / (1 + scaledDistance)
		}
	}
	contribution := falloff * solidAngle * cosine
	if math.IsNaN(contribution) || contribution <= 0 {
		return 0
	}
	if math.IsInf(contribution, 0) || contribution > maxFiniteShade {
		return maxFiniteShade
	}
	return contribution
}

func (s *plannerState) addSpecularLocked(shade *Shade, ids []string, point, normal, view Vec3, roughness float64, bucket, maxSamples int) {
	if maxSamples < 1 {
		maxSamples = 1
	}
	desired := desiredSpecularSamples(bucket, maxSamples)
	total := desired * len(ids)
	if total > maxSamples {
		total = maxSamples
	}
	if total < 1 {
		total = 1
	}

	baseSamples := total / len(ids)
	extraSamples := total % len(ids)
	normalView, okView := normalizeVec(view)
	normalSurface, okNormal := normalizeVec(normal)
	if !okView || !okNormal {
		return
	}

	sampledLightCount := 0
	for i, id := range ids {
		samples := baseSamples
		if i < extraSamples {
			samples++
		}
		if samples <= 0 {
			continue
		}
		sampledLightCount += samples

		record := s.lights[id].Spec
		delta := subtract(record.Position, point)
		if !finiteVec(delta) {
			continue
		}
		distanceSquared := dot(delta, delta)
		if !finite(distanceSquared) || distanceSquared < 0 {
			continue
		}
		reach := supportRange(record)
		if reach <= 0 || distanceSquared > mulFinite(reach, reach) {
			continue
		}

		lightDirection := normalSurface
		if distanceSquared > 1e-18 {
			l, ok := normalizeVec(delta)
			if !ok {
				continue
			}
			lightDirection = l
		}
		cosine := dot(normalSurface, lightDirection)
		if cosine <= 0 {
			continue
		}
		halfVector, ok := normalizeVec(add(lightDirection, normalView))
		if !ok {
			halfVector = normalSurface
		}
		halfCosine := math.Max(dot(normalSurface, halfVector), 0)
		if halfCosine <= 0 {
			continue
		}

		gloss := 1 - roughness
		gloss *= gloss
		base := record.Energy * (0.02 + gloss) * halfCosine / (1 + distanceSquared)
		compensation := float64(desired) / float64(samples)
		if compensation < 1 {
			compensation = 1
		}
		contribution := base * compensation / float64(samples)
		shade.Specular = addFinite(shade.Specular, contribution)
	}
	shade.Samples = sampledLightCount
}

func desiredSpecularSamples(bucket, maxSamples int) int {
	target := []int{2, 4, 8, 16}[bucket]
	if target > maxSamples {
		target = maxSamples
	}
	if target < 1 {
		target = 1
	}
	return target
}

func addFinite(left, right float64) float64 {
	if math.IsNaN(right) || right <= 0 {
		return left
	}
	left += right
	if math.IsNaN(left) || left < 0 {
		return 0
	}
	if math.IsInf(left, 0) || left > maxFiniteShade {
		return maxFiniteShade
	}
	return left
}

func mulFinite(left, right float64) float64 {
	value := left * right
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return math.MaxFloat64
	}
	return value
}

func subtract(a, b Vec3) Vec3 {
	return Vec3{X: a.X - b.X, Y: a.Y - b.Y, Z: a.Z - b.Z}
}

func add(a, b Vec3) Vec3 {
	return Vec3{X: a.X + b.X, Y: a.Y + b.Y, Z: a.Z + b.Z}
}

func dot(a, b Vec3) float64 {
	return a.X*b.X + a.Y*b.Y + a.Z*b.Z
}

func normalizeVec(value Vec3) (Vec3, bool) {
	lengthSquared := dot(value, value)
	if !finite(lengthSquared) || lengthSquared <= 0 {
		return Vec3{}, false
	}
	length := math.Sqrt(lengthSquared)
	if !finite(length) || length <= 0 {
		return Vec3{}, false
	}
	return Vec3{X: value.X / length, Y: value.Y / length, Z: value.Z / length}, true
}

func finiteVec(value Vec3) bool {
	return finite(value.X) && finite(value.Y) && finite(value.Z)
}

type snapshotEnvelope struct {
	Format   int             `json:"format"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotLight struct {
	Spec          LightSpec  `json:"spec"`
	DeclaredShape LightShape `json:"declared_shape"`
	Slot          int        `json:"slot"`
}

type snapshotState struct {
	Lights           []snapshotLight     `json:"lights"`
	Tables           []LtcTable          `json:"tables"`
	ShapeGenerations map[string]uint64   `json:"shape_generations"`
	Assignments      map[string][]string `json:"assignments"`
	NextSlot         int                 `json:"next_slot"`
	Evaluations      int                 `json:"evaluations"`
	SpecularSamples  int                 `json:"specular_samples"`
}

// Snapshot serialises lights, tables, assignments and work counters.
func (p *AreaLightLtcPlanner) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	state := p.ensureStateLocked()
	snapshot := snapshotState{
		ShapeGenerations: make(map[string]uint64, len(state.shapeGenerations)),
		Assignments:      make(map[string][]string, len(state.assignments)),
		NextSlot:         state.nextSlot,
		Evaluations:      state.evaluations,
		SpecularSamples:  state.specularSamples,
	}

	lightIDs := make([]string, 0, len(state.lights))
	for id := range state.lights {
		lightIDs = append(lightIDs, id)
	}
	sort.Slice(lightIDs, func(i, j int) bool {
		left := state.lights[lightIDs[i]]
		right := state.lights[lightIDs[j]]
		if left.Slot != right.Slot {
			return left.Slot < right.Slot
		}
		return lightIDs[i] < lightIDs[j]
	})
	for _, id := range lightIDs {
		record := state.lights[id]
		snapshot.Lights = append(snapshot.Lights, snapshotLight{
			Spec:          record.Spec,
			DeclaredShape: record.DeclaredShape,
			Slot:          record.Slot,
		})
	}

	for shape, generation := range state.shapeGenerations {
		snapshot.ShapeGenerations[strconv.Itoa(int(shape))] = generation
	}

	tableKeys := make([]TableKey, 0, len(state.tables))
	for key := range state.tables {
		tableKeys = append(tableKeys, key)
	}
	sort.Slice(tableKeys, func(i, j int) bool {
		if tableKeys[i].Shape != tableKeys[j].Shape {
			return tableKeys[i].Shape < tableKeys[j].Shape
		}
		return tableKeys[i].Bucket < tableKeys[j].Bucket
	})
	for _, key := range tableKeys {
		snapshot.Tables = append(snapshot.Tables, state.tables[key])
	}

	for objectID, assigned := range state.assignments {
		ids := make([]string, 0, len(assigned))
		for id := range assigned {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		snapshot.Assignments[objectID] = ids
	}

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	checksum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Format:   snapshotFormatVersion,
		Checksum: hex.EncodeToString(checksum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the current state with a previously taken snapshot.
func (p *AreaLightLtcPlanner) Restore(data []byte) error {
	state, err := decodeSnapshot(data, normalizeLimits(p.limits))
	if err != nil {
		return ErrBadSnapshot
	}

	p.mu.Lock()
	p.state = state
	p.mu.Unlock()
	return nil
}

func decodeSnapshot(data []byte, limits PlannerLimits) (*plannerState, error) {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if envelope.Format != snapshotFormatVersion || envelope.Payload == nil || envelope.Checksum == "" {
		return nil, ErrBadSnapshot
	}
	checksum := sha256.Sum256(envelope.Payload)
	if !equalChecksum(envelope.Checksum, checksum[:]) {
		return nil, ErrBadSnapshot
	}

	var snapshot snapshotState
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return nil, err
	}

	state := newPlannerState()
	state.nextSlot = snapshot.NextSlot
	state.evaluations = snapshot.Evaluations
	state.specularSamples = snapshot.SpecularSamples
	if state.nextSlot < 0 || state.evaluations < 0 || state.specularSamples < 0 {
		return nil, ErrBadSnapshot
	}
	if state.evaluations > limits.MaxEvaluations {
		return nil, ErrBadSnapshot
	}

	slots := make(map[int]struct{}, len(snapshot.Lights))
	if len(snapshot.Lights) > limits.MaxLights {
		return nil, ErrBadSnapshot
	}
	for _, item := range snapshot.Lights {
		record := item.Spec
		if record.ID == "" || !validShape(record.Shape) || !finitePositive(record.Energy) || !validScale(record.Scale) {
			return nil, ErrBadSnapshot
		}
		if !validShape(item.DeclaredShape) {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.lights[record.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if item.Slot < 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := slots[item.Slot]; exists {
			return nil, ErrBadSnapshot
		}
		slots[item.Slot] = struct{}{}
		record = normalizeSpec(record)
		state.lights[record.ID] = lightRecord{
			Spec:          record,
			DeclaredShape: item.DeclaredShape,
			Slot:          item.Slot,
		}
		if item.Slot >= state.nextSlot {
			state.nextSlot = item.Slot + 1
		}
	}

	for shapeKey, generation := range snapshot.ShapeGenerations {
		shapeValue, err := strconv.Atoi(shapeKey)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		shape := LightShape(shapeValue)
		if !validShape(shape) || generation == 0 {
			return nil, ErrBadSnapshot
		}
		state.shapeGenerations[shape] = generation
	}

	for _, table := range snapshot.Tables {
		if !validShape(table.Key.Shape) || table.Key.Bucket < 0 || table.Key.Bucket >= RoughnessBuckets {
			return nil, ErrBadSnapshot
		}
		if table.Generation == 0 || table.Size <= 0 || table.Size > limits.MaxTableSize {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.tables[table.Key]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.shapeGenerations[table.Key.Shape]; !exists {
			return nil, ErrBadSnapshot
		}
		if table.Generation != state.shapeGenerations[table.Key.Shape] {
			return nil, ErrBadSnapshot
		}
		state.tables[table.Key] = table
	}

	for objectID, ids := range snapshot.Assignments {
		if objectID == "" || len(ids) > limits.MaxPerObject {
			return nil, ErrBadSnapshot
		}
		assigned := make(map[string]struct{}, len(ids))
		for _, id := range ids {
			if _, exists := state.lights[id]; !exists {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := assigned[id]; duplicate {
				return nil, ErrBadSnapshot
			}
			assigned[id] = struct{}{}
		}
		state.assignments[objectID] = assigned
	}

	return state, nil
}

func equalChecksum(expected string, actual []byte) bool {
	decoded, err := hex.DecodeString(expected)
	if err != nil || len(decoded) != len(actual) {
		return false
	}
	var difference byte
	for i := range decoded {
		difference |= decoded[i] ^ actual[i]
	}
	return difference == 0
}
