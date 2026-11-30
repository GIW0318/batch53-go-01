package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"sync"
)

var (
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

type tableState struct {
	ready   bool
	version uint64
	key     BakeKey
}

type bakeJob struct {
	key        BakeKey
	stage      BakeStage
	level      int
	done       int
	generation uint64
}

// AtmosphereLutBaker bakes and serves the three atmosphere lookup tables.
type AtmosphereLutBaker struct {
	mu sync.Mutex

	cfg       BakerConfig
	sun       Sun
	planet    Planet
	sunSet    bool
	planetSet bool

	tables [3]tableState
	jobs   []bakeJob
	stats  BakerStats

	nextGeneration uint64
}

// NewAtmosphereLutBaker creates a baker, filling every zero config field with
// its documented default.
func NewAtmosphereLutBaker(cfg BakerConfig) *AtmosphereLutBaker {
	return &AtmosphereLutBaker{cfg: normalizeNewConfig(cfg)}
}

// SetSun replaces the sun parameters used by the next bake.
func (b *AtmosphereLutBaker) SetSun(s Sun) error {
	if !validSun(s) {
		return ErrInvalidSun
	}
	b.mu.Lock()
	b.sun = s
	b.sunSet = true
	b.mu.Unlock()
	return nil
}

// SetPlanet replaces the planet parameters used by the next bake.
func (b *AtmosphereLutBaker) SetPlanet(p Planet) error {
	if !validPlanet(p) {
		return ErrInvalidPlanet
	}
	b.mu.Lock()
	b.planet = p
	b.planetSet = true
	b.mu.Unlock()
	return nil
}

// RequestBake asks for a bake of the current parameter key.
func (b *AtmosphereLutBaker) RequestBake() (BakeRequest, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.sunSet {
		return BakeRequest{}, ErrSunNotSet
	}
	if !b.planetSet {
		return BakeRequest{}, ErrPlanetNotSet
	}
	key := b.currentKeyLocked()

	for i := range b.jobs {
		if b.jobs[i].key == key {
			b.stats.Requested++
			b.stats.Reused++
			return BakeRequest{
				Key:        key,
				Stage:      b.jobs[i].stage,
				Reused:     true,
				Generation: b.jobs[i].generation,
			}, nil
		}
	}

	if len(b.jobs) >= b.cfg.MaxInFlight {
		return BakeRequest{}, ErrLimitExceeded
	}

	b.nextGeneration++
	job := bakeJob{
		key:        key,
		stage:      StageTransmittance,
		generation: b.nextGeneration,
	}
	b.jobs = append(b.jobs, job)

	// A newly requested generation is not observable until each stage has
	// completed. Versions are preserved so a rebuild has a new generation.
	for i := range b.tables {
		b.tables[i].ready = false
	}
	b.stats.Requested++

	return BakeRequest{
		Key:        key,
		Stage:      job.stage,
		Generation: job.generation,
	}, nil
}

// StepBake advances the in-flight bake by at most the per-frame step budget.
func (b *AtmosphereLutBaker) StepBake(steps int) (BakeProgress, error) {
	if steps <= 0 {
		return BakeProgress{}, ErrInvalidBudget
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.jobs) == 0 {
		return BakeProgress{}, ErrNoBakeInFlight
	}

	job := &b.jobs[0]
	limit := steps
	if limit > b.cfg.StepsPerFrame {
		limit = b.cfg.StepsPerFrame
	}
	if limit <= 0 {
		return BakeProgress{}, ErrInvalidBudget
	}

	advanced := 0
	for advanced < limit && job.stage != StageDone {
		switch job.stage {
		case StageTransmittance:
			b.completeTableLocked(TableTransmittance, job.key)
			job.stage = StageSingleScatter
		case StageSingleScatter:
			b.completeTableLocked(TableSingleScatter, job.key)
			job.stage = StageMultiScatter
			job.level = 0
		case StageMultiScatter:
			job.level++
			if job.level >= b.cfg.ScatterLevels {
				b.completeTableLocked(TableMultiScatter, job.key)
				job.stage = StageDone
			}
		default:
			return BakeProgress{}, ErrBadSnapshot
		}
		job.done++
		advanced++
	}

	b.stats.Steps += advanced
	completed := job.stage == StageDone
	if completed {
		b.stats.Completed++
	}
	progress := BakeProgress{
		Key:       job.key,
		Stage:     job.stage,
		Completed: completed,
		Advanced:  advanced,
		Remaining: b.remainingStepsLocked(*job),
	}
	if completed {
		b.jobs = b.jobs[1:]
	}
	return progress, nil
}

// Transmittance samples the transmittance table.
func (b *AtmosphereLutBaker) Transmittance(altitudeM, zenithDeg float64) (RGB, error) {
	if !finite(altitudeM) || !finite(zenithDeg) ||
		altitudeM < 0 || altitudeM > 10000 || zenithDeg < 0 || zenithDeg > 90 {
		return RGB{}, ErrUvOutOfRange
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	table := &b.tables[0]
	if !table.ready || !b.tableMatchesCurrentLocked(table) {
		return RGB{}, ErrTableNotReady
	}
	return transmittanceValue(table.key, altitudeM, zenithDeg), nil
}

// SampleSky samples the sky radiance for an azimuth and elevation pair.
func (b *AtmosphereLutBaker) SampleSky(azimuthDeg, elevationDeg float64) (RGB, error) {
	if !finite(azimuthDeg) || !finite(elevationDeg) ||
		azimuthDeg < 0 || azimuthDeg >= 360 || elevationDeg < -90 || elevationDeg > 90 {
		return RGB{}, ErrInvalidAngles
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	// Below the horizon there is no direct component. Returning the ambient
	// term directly also guarantees that a table built for a previous sun
	// direction cannot leak into the result.
	if b.sunSet && b.sun.ElevationDeg < 0 {
		return b.ambientSkyLocked(azimuthDeg, elevationDeg), nil
	}

	if !b.sunSet || !b.planetSet {
		return RGB{}, ErrTableNotReady
	}
	single := &b.tables[1]
	multi := &b.tables[2]
	if !single.ready || !multi.ready ||
		!b.tableMatchesCurrentLocked(single) || !b.tableMatchesCurrentLocked(multi) {
		return RGB{}, ErrTableNotReady
	}
	return b.skyValueLocked(azimuthDeg, elevationDeg), nil
}

// Invalidate retires one table and moves it to a new generation.
func (b *AtmosphereLutBaker) Invalidate(kind TableKind) error {
	idx, ok := tableIndex(kind)
	if !ok {
		return ErrUnknownTable
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.tables[idx].ready = false
	b.tables[idx].version++
	if kind == TableSingleScatter {
		b.tables[2].ready = false
		b.tables[2].version++
	}
	return nil
}

// Version returns the current generation of one table.
func (b *AtmosphereLutBaker) Version(kind TableKind) (uint64, error) {
	idx, ok := tableIndex(kind)
	if !ok {
		return 0, ErrUnknownTable
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tables[idx].version, nil
}

// Limits returns the effective table and work limits.
func (b *AtmosphereLutBaker) Limits() BakerConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Stats returns the activity summary.
func (b *AtmosphereLutBaker) Stats() BakerStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.stats
	st.InFlight = len(b.jobs)
	st.Tables = b.usableTableCountLocked()
	return st
}

// Snapshot serialises parameters, generations and the pending bake stage.
func (b *AtmosphereLutBaker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snapshotLocked(), nil
}

// Restore replaces the current state with a previously taken snapshot.
func (b *AtmosphereLutBaker) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.cfg = restored.cfg
	b.sun = restored.sun
	b.planet = restored.planet
	b.sunSet = restored.sunSet
	b.planetSet = restored.planetSet
	b.tables = restored.tables
	b.jobs = restored.jobs
	b.stats = restored.stats
	b.stats.InFlight = len(restored.jobs)
	b.stats.Tables = restored.usableTableCountLocked()
	b.nextGeneration = restored.nextGeneration
	return nil
}

// SetLimits applies a new table layout and work budget. A zero field keeps the
// current value.
func (b *AtmosphereLutBaker) SetLimits(cfg BakerConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	next := b.cfg
	if cfg.TableSize != 0 {
		if cfg.TableSize < 0 || cfg.TableSize > HardMaxTableSize {
			return ErrLimitExceeded
		}
		next.TableSize = cfg.TableSize
	}
	if cfg.ScatterLevels != 0 {
		if cfg.ScatterLevels < 0 || cfg.ScatterLevels > HardMaxScatterLevels {
			return ErrLimitExceeded
		}
		next.ScatterLevels = cfg.ScatterLevels
	}
	if cfg.StepsPerFrame != 0 {
		if cfg.StepsPerFrame < 0 || cfg.StepsPerFrame > HardMaxStepsPerFrame {
			return ErrLimitExceeded
		}
		next.StepsPerFrame = cfg.StepsPerFrame
	}
	if cfg.MaxInFlight != 0 {
		if cfg.MaxInFlight < 0 || cfg.MaxInFlight > HardMaxInFlight {
			return ErrLimitExceeded
		}
		next.MaxInFlight = cfg.MaxInFlight
	}

	if next.TableSize != b.cfg.TableSize || next.ScatterLevels != b.cfg.ScatterLevels {
		for i := range b.tables {
			b.tables[i].ready = false
		}
	}
	b.cfg = next
	return nil
}

func normalizeNewConfig(cfg BakerConfig) BakerConfig {
	if cfg.TableSize <= 0 {
		cfg.TableSize = DefaultTableSize
	} else if cfg.TableSize > HardMaxTableSize {
		cfg.TableSize = HardMaxTableSize
	}
	if cfg.ScatterLevels <= 0 {
		cfg.ScatterLevels = DefaultScatterLevels
	} else if cfg.ScatterLevels > HardMaxScatterLevels {
		cfg.ScatterLevels = HardMaxScatterLevels
	}
	if cfg.StepsPerFrame <= 0 {
		cfg.StepsPerFrame = DefaultStepsPerFrame
	} else if cfg.StepsPerFrame > HardMaxStepsPerFrame {
		cfg.StepsPerFrame = HardMaxStepsPerFrame
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = DefaultMaxInFlight
	} else if cfg.MaxInFlight > HardMaxInFlight {
		cfg.MaxInFlight = HardMaxInFlight
	}
	return cfg
}

func validSun(s Sun) bool {
	return finite(s.ElevationDeg) && finite(s.AzimuthDeg) &&
		s.ElevationDeg >= -90 && s.ElevationDeg <= 90 &&
		s.AzimuthDeg >= 0 && s.AzimuthDeg < 360
}

func validPlanet(p Planet) bool {
	return finite(p.Turbidity) && finite(p.AltitudeM) &&
		p.Turbidity >= 0 && p.Turbidity <= 20 &&
		p.AltitudeM >= 0 && p.AltitudeM <= 10000
}

func validKey(k BakeKey) bool {
	return validSun(Sun{ElevationDeg: k.ElevationDeg, AzimuthDeg: k.AzimuthDeg}) &&
		validPlanet(Planet{Turbidity: k.Turbidity, AltitudeM: k.AltitudeM})
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func tableIndex(kind TableKind) (int, bool) {
	switch kind {
	case TableTransmittance:
		return 0, true
	case TableSingleScatter:
		return 1, true
	case TableMultiScatter:
		return 2, true
	default:
		return 0, false
	}
}

func (b *AtmosphereLutBaker) currentKeyLocked() BakeKey {
	return BakeKey{
		ElevationDeg: b.sun.ElevationDeg,
		AzimuthDeg:   b.sun.AzimuthDeg,
		Turbidity:    b.planet.Turbidity,
		AltitudeM:    b.planet.AltitudeM,
	}
}

func (b *AtmosphereLutBaker) completeTableLocked(kind TableKind, key BakeKey) {
	idx, _ := tableIndex(kind)
	b.tables[idx].ready = true
	b.tables[idx].version++
	b.tables[idx].key = key
}

func (b *AtmosphereLutBaker) tableMatchesCurrentLocked(t *tableState) bool {
	if !b.sunSet || !b.planetSet {
		return false
	}
	return t.key == b.currentKeyLocked()
}

func (b *AtmosphereLutBaker) usableTableCountLocked() int {
	n := 0
	for i := range b.tables {
		if !b.tables[i].ready {
			continue
		}
		if b.sunSet && b.planetSet && b.tables[i].key != b.currentKeyLocked() {
			continue
		}
		n++
	}
	return n
}

func (b *AtmosphereLutBaker) totalStepsLocked() int {
	return 2 + b.cfg.ScatterLevels
}

func (b *AtmosphereLutBaker) remainingStepsLocked(job bakeJob) int {
	remaining := b.totalStepsLocked() - job.done
	if remaining < 0 {
		return 0
	}
	return remaining
}

func transmittanceValue(key BakeKey, altitudeM, zenithDeg float64) RGB {
	zenith := zenithDeg * math.Pi / 180
	turbidity := 1 + key.Turbidity*0.18
	density := 0.12 + 0.88*math.Exp(-altitudeM/6500)
	airmass := 1 + 8*math.Pow(1-math.Cos(zenith), 1.35)
	path := density * airmass
	sun := 0.9 + 0.1*math.Cos((key.ElevationDeg-10)*math.Pi/180)

	r := math.Exp(-path * (0.016 + 0.008*turbidity) * sun)
	g := math.Exp(-path * (0.026 + 0.012*turbidity) * sun)
	bl := math.Exp(-path * (0.038 + 0.018*turbidity) * sun)
	return RGB{
		R: math.Max(r, 1e-7),
		G: math.Max(g, 1e-7),
		B: math.Max(bl, 1e-7),
	}
}

func (b *AtmosphereLutBaker) ambientSkyLocked(azimuthDeg, elevationDeg float64) RGB {
	altitude := 0.0
	if b.planetSet {
		altitude = clamp01(b.planet.AltitudeM / 10000)
	}
	// Keep the ambient field free of any horizontal discontinuity. The small
	// altitude term is intentionally independent of the last baked sun key.
	horizonGlow := 0.5 + 0.5*math.Exp(-math.Abs(elevationDeg)/32)
	base := 0.035 + 0.02*horizonGlow - 0.01*altitude
	az := azimuthDeg * math.Pi / 180
	view := 0.5 + 0.5*math.Sin(elevationDeg*math.Pi/180)
	return RGB{
		R: math.Max(base*(0.95+0.05*math.Cos(az)), 1e-7),
		G: math.Max(base*(0.92+0.04*math.Cos(az+0.4)), 1e-7),
		B: math.Max(base*(1.02+0.03*view), 1e-7),
	}
}

func (b *AtmosphereLutBaker) skyValueLocked(azimuthDeg, elevationDeg float64) RGB {
	ambient := b.ambientSkyLocked(azimuthDeg, elevationDeg)
	if b.sun.ElevationDeg < 0 {
		return ambient
	}

	sunElevation := b.sun.ElevationDeg * math.Pi / 180
	viewElevation := elevationDeg * math.Pi / 180
	deltaAz := wrapDegrees(azimuthDeg-b.sun.AzimuthDeg) * math.Pi / 180
	cosAngle := math.Sin(sunElevation)*math.Sin(viewElevation) +
		math.Cos(sunElevation)*math.Cos(viewElevation)*math.Cos(deltaAz)
	scatter := math.Pow(math.Max(cosAngle, 0), 3)
	horizon := math.Exp(-math.Abs(elevationDeg) / 18)
	sunUp := math.Max(math.Sin(sunElevation), 0)
	turbidity := 1 + b.planet.Turbidity*0.12
	direct := (0.09*sunUp + 0.20*sunUp*sunUp) * (0.20 + 0.80*scatter) * horizon * turbidity

	return RGB{
		R: math.Max(ambient.R+direct*1.03, 1e-7),
		G: math.Max(ambient.G+direct*0.94, 1e-7),
		B: math.Max(ambient.B+direct*0.82, 1e-7),
	}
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

func wrapDegrees(v float64) float64 {
	v = math.Mod(v, 360)
	if v > 180 {
		v -= 360
	} else if v < -180 {
		v += 360
	}
	return v
}

const (
	snapshotMagic      = "ALUT"
	snapshotVersion    = uint16(1)
	snapshotHeaderSize = 14
)

func (b *AtmosphereLutBaker) snapshotLocked() []byte {
	var payload bytes.Buffer

	writeInt32(&payload, b.cfg.TableSize)
	writeInt32(&payload, b.cfg.ScatterLevels)
	writeInt32(&payload, b.cfg.StepsPerFrame)
	writeInt32(&payload, b.cfg.MaxInFlight)
	writeBool(&payload, b.sunSet)
	writeBool(&payload, b.planetSet)
	writeFloat64(&payload, b.sun.ElevationDeg)
	writeFloat64(&payload, b.sun.AzimuthDeg)
	writeFloat64(&payload, b.planet.Turbidity)
	writeFloat64(&payload, b.planet.AltitudeM)
	writeUint64(&payload, b.nextGeneration)

	for i := range b.tables {
		writeBool(&payload, b.tables[i].ready)
		writeUint64(&payload, b.tables[i].version)
		writeKey(&payload, b.tables[i].key)
	}

	writeUint64(&payload, uint64(b.stats.Requested))
	writeUint64(&payload, uint64(b.stats.Completed))
	writeUint64(&payload, uint64(b.stats.Steps))
	writeUint64(&payload, uint64(b.stats.Reused))

	writeUint32(&payload, uint32(len(b.jobs)))
	for i := range b.jobs {
		job := b.jobs[i]
		writeKey(&payload, job.key)
		writeInt32(&payload, int(job.stage))
		writeInt32(&payload, job.level)
		writeInt32(&payload, job.done)
		writeUint64(&payload, job.generation)
	}

	data := payload.Bytes()
	out := make([]byte, snapshotHeaderSize+len(data))
	copy(out[:4], snapshotMagic)
	binary.BigEndian.PutUint16(out[4:6], snapshotVersion)
	binary.BigEndian.PutUint32(out[6:10], uint32(len(data)))
	binary.BigEndian.PutUint32(out[10:14], crc32.ChecksumIEEE(data))
	copy(out[snapshotHeaderSize:], data)
	return out
}

type snapshotReader struct {
	data []byte
	off  int
	bad  bool
}

func decodeSnapshot(data []byte) (*AtmosphereLutBaker, error) {
	if len(data) < snapshotHeaderSize || string(data[:4]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	if binary.BigEndian.Uint16(data[4:6]) != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	length := int(binary.BigEndian.Uint32(data[6:10]))
	if length < 0 || length != len(data)-snapshotHeaderSize {
		return nil, ErrBadSnapshot
	}
	payload := data[snapshotHeaderSize:]
	if crc32.ChecksumIEEE(payload) != binary.BigEndian.Uint32(data[10:14]) {
		return nil, ErrBadSnapshot
	}

	r := &snapshotReader{data: payload}
	cfg := BakerConfig{
		TableSize:     int(r.int32()),
		ScatterLevels: int(r.int32()),
		StepsPerFrame: int(r.int32()),
		MaxInFlight:   int(r.int32()),
	}
	if r.bad || !validSnapshotConfig(cfg) {
		return nil, ErrBadSnapshot
	}

	b := &AtmosphereLutBaker{cfg: cfg}
	b.sunSet = r.bool()
	b.planetSet = r.bool()
	b.sun.ElevationDeg = r.float64()
	b.sun.AzimuthDeg = r.float64()
	b.planet.Turbidity = r.float64()
	b.planet.AltitudeM = r.float64()
	b.nextGeneration = r.uint64()
	if r.bad || (b.sunSet && !validSun(b.sun)) || (b.planetSet && !validPlanet(b.planet)) {
		return nil, ErrBadSnapshot
	}

	for i := range b.tables {
		b.tables[i].ready = r.bool()
		b.tables[i].version = r.uint64()
		b.tables[i].key = r.key()
		if r.bad || !validKey(b.tables[i].key) {
			return nil, ErrBadSnapshot
		}
	}

	requested := r.uint64()
	completed := r.uint64()
	steps := r.uint64()
	reused := r.uint64()
	if r.bad || requested > maxInt() || completed > maxInt() || steps > maxInt() || reused > maxInt() {
		return nil, ErrBadSnapshot
	}
	b.stats = BakerStats{
		Requested: int(requested),
		Completed: int(completed),
		Steps:     int(steps),
		Reused:    int(reused),
	}

	count := r.uint32()
	if r.bad || count > HardMaxInFlight {
		return nil, ErrBadSnapshot
	}
	b.jobs = make([]bakeJob, 0, int(count))
	seen := make(map[BakeKey]struct{}, int(count))
	total := 2 + cfg.ScatterLevels
	for i := 0; i < int(count); i++ {
		job := bakeJob{
			key:        r.key(),
			stage:      BakeStage(r.int32()),
			level:      r.int32(),
			done:       r.int32(),
			generation: r.uint64(),
		}
		if r.bad || !validKey(job.key) || job.stage < StageTransmittance || job.stage > StageMultiScatter ||
			job.level < 0 || job.level > cfg.ScatterLevels || job.done < 0 || job.done >= total ||
			job.generation == 0 || job.generation > b.nextGeneration {
			return nil, ErrBadSnapshot
		}
		if _, exists := seen[job.key]; exists {
			return nil, ErrBadSnapshot
		}
		seen[job.key] = struct{}{}
		b.jobs = append(b.jobs, job)
	}
	if r.bad || r.off != len(r.data) {
		return nil, ErrBadSnapshot
	}
	b.stats.InFlight = len(b.jobs)
	b.stats.Tables = b.usableTableCountLocked()
	return b, nil
}

func validSnapshotConfig(cfg BakerConfig) bool {
	return cfg.TableSize > 0 && cfg.TableSize <= HardMaxTableSize &&
		cfg.ScatterLevels > 0 && cfg.ScatterLevels <= HardMaxScatterLevels &&
		cfg.StepsPerFrame > 0 && cfg.StepsPerFrame <= HardMaxStepsPerFrame &&
		cfg.MaxInFlight > 0 && cfg.MaxInFlight <= HardMaxInFlight
}

func maxInt() uint64 {
	return uint64(^uint(0) >> 1)
}

func writeBool(buf *bytes.Buffer, v bool) {
	if v {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}
}

func writeInt32(buf *bytes.Buffer, v int) {
	var tmp [4]byte
	binary.BigEndian.PutUint32(tmp[:], uint32(int32(v)))
	buf.Write(tmp[:])
}

func writeUint32(buf *bytes.Buffer, v uint32) {
	var tmp [4]byte
	binary.BigEndian.PutUint32(tmp[:], v)
	buf.Write(tmp[:])
}

func writeUint64(buf *bytes.Buffer, v uint64) {
	var tmp [8]byte
	binary.BigEndian.PutUint64(tmp[:], v)
	buf.Write(tmp[:])
}

func writeFloat64(buf *bytes.Buffer, v float64) {
	var tmp [8]byte
	binary.BigEndian.PutUint64(tmp[:], math.Float64bits(v))
	buf.Write(tmp[:])
}

func writeKey(buf *bytes.Buffer, key BakeKey) {
	writeFloat64(buf, key.ElevationDeg)
	writeFloat64(buf, key.AzimuthDeg)
	writeFloat64(buf, key.Turbidity)
	writeFloat64(buf, key.AltitudeM)
}

func (r *snapshotReader) take(n int) []byte {
	if r.bad || n < 0 || r.off+n > len(r.data) {
		r.bad = true
		return nil
	}
	v := r.data[r.off : r.off+n]
	r.off += n
	return v
}

func (r *snapshotReader) bool() bool {
	v := r.take(1)
	if v == nil || (v[0] != 0 && v[0] != 1) {
		r.bad = true
		return false
	}
	return v[0] == 1
}

func (r *snapshotReader) int32() int {
	v := r.take(4)
	if v == nil {
		return 0
	}
	return int(int32(binary.BigEndian.Uint32(v)))
}

func (r *snapshotReader) uint32() uint32 {
	v := r.take(4)
	if v == nil {
		return 0
	}
	return binary.BigEndian.Uint32(v)
}

func (r *snapshotReader) uint64() uint64 {
	v := r.take(8)
	if v == nil {
		return 0
	}
	return binary.BigEndian.Uint64(v)
}

func (r *snapshotReader) float64() float64 {
	v := r.take(8)
	if v == nil {
		return 0
	}
	return math.Float64frombits(binary.BigEndian.Uint64(v))
}

func (r *snapshotReader) key() BakeKey {
	return BakeKey{
		ElevationDeg: r.float64(),
		AzimuthDeg:   r.float64(),
		Turbidity:    r.float64(),
		AltitudeM:    r.float64(),
	}
}
