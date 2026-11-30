package task

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

var (
	ErrInvalidConfig    = errors.New("invalid fire configuration")
	ErrOutOfBounds      = errors.New("coordinate outside the fire grid")
	ErrInvalidCell      = errors.New("invalid cell specification")
	ErrBarrier          = errors.New("cell is protected by a barrier")
	ErrNotIgnitable     = errors.New("cell cannot be ignited")
	ErrNotBurning       = errors.New("cell is not burning")
	ErrExtinguishBudget = errors.New("extinguish budget exhausted for this advance")
	ErrInvalidWind      = errors.New("invalid wind setting")
	ErrInvalidRain      = errors.New("invalid rain setting")
	ErrInvalidTicks     = errors.New("advance ticks must be positive")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Cell phases used by the fire grid.
const (
	PhaseUnburned   = "unburned"
	PhaseIgniting   = "igniting"
	PhaseBurning    = "burning"
	PhaseSmoldering = "smoldering"
	PhaseCharred    = "charred"
)

const (
	snapshotMagic    = "HSW1"
	snapshotOverhead = len(snapshotMagic) + 4 + sha256.Size
)

// FireConfig carries the hard limits of one fire field.
type FireConfig struct {
	Width             int
	Height            int
	SpreadBudget      int
	MaxBurning        int
	BurnFuelPerTick   int
	ExtinguishPerTick int
}

// CellSpec is the caller supplied fuel and terrain description.
type CellSpec struct {
	Fuel     int
	Moisture int
	Slope    int
}

// CellView is the query projection of one grid cell.
type CellView struct {
	X        int
	Y        int
	Phase    string
	Fuel     int
	Moisture int
	Slope    int
	Barrier  bool
}

// FireStats aggregates the visible state of the whole grid.
type FireStats struct {
	Unburned     int
	Igniting     int
	Burning      int
	Smoldering   int
	Charred      int
	Barriers     int
	WindDeg      int
	WindStrength int
	Rain         int
}

// AdvanceReport describes what one advance call changed.
type AdvanceReport struct {
	NewIgnitions int
	Extinguished int
	Charred      int
	CapReached   bool
}

type fireCell struct {
	phase    string
	fuel     int
	moisture int
	slope    int
	barrier  bool
}

type spreadCandidate struct {
	index int
	score float64
}

// HazardSpreadWarden maintains one two dimensional fire field.
type HazardSpreadWarden struct {
	mu sync.Mutex

	cfg                 FireConfig
	cells               []fireCell
	windDeg             int
	windStrength        int
	rain                int
	extinguishRemaining int
	epoch               uint64
}

// NewHazardSpreadWarden validates the configuration and returns an empty field.
func NewHazardSpreadWarden(cfg FireConfig) (*HazardSpreadWarden, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	area, ok := gridArea(cfg.Width, cfg.Height)
	if !ok {
		return nil, ErrInvalidConfig
	}

	cells := make([]fireCell, area)
	for i := range cells {
		cells[i].phase = PhaseUnburned
	}
	return &HazardSpreadWarden{
		cfg:                 cfg,
		cells:               cells,
		extinguishRemaining: cfg.ExtinguishPerTick,
	}, nil
}

// SetCell writes fuel, moisture and slope for one coordinate.
func (w *HazardSpreadWarden) SetCell(x, y int, spec CellSpec) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, err := w.indexLocked(x, y)
	if err != nil {
		return err
	}
	if spec.Fuel < 0 || spec.Fuel > 100 || spec.Moisture < 0 || spec.Moisture > 100 {
		return ErrInvalidCell
	}
	w.cells[idx].fuel = spec.Fuel
	w.cells[idx].moisture = spec.Moisture
	w.cells[idx].slope = spec.Slope
	return nil
}

// Ignite starts the ignition phase on a combustible cell.
func (w *HazardSpreadWarden) Ignite(x, y int) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, err := w.indexLocked(x, y)
	if err != nil {
		return err
	}
	cell := &w.cells[idx]
	if cell.barrier {
		return ErrBarrier
	}
	if cell.phase != PhaseUnburned || cell.fuel <= 0 {
		return ErrNotIgnitable
	}
	if w.activeLocked() >= w.cfg.MaxBurning {
		return ErrNotIgnitable
	}

	cell.phase = PhaseIgniting
	return nil
}

// Extinguish stops one burning or igniting cell and consumes budget.
func (w *HazardSpreadWarden) Extinguish(x, y int) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, err := w.indexLocked(x, y)
	if err != nil {
		return err
	}
	if w.extinguishRemaining <= 0 {
		return ErrExtinguishBudget
	}
	cell := &w.cells[idx]
	if cell.phase != PhaseIgniting && cell.phase != PhaseBurning {
		return ErrNotBurning
	}

	cell.phase = PhaseCharred
	w.extinguishRemaining--
	return nil
}

// Advance moves the fire forward by the given number of ticks.
func (w *HazardSpreadWarden) Advance(ticks int64) (AdvanceReport, error) {
	var report AdvanceReport
	if ticks <= 0 {
		return report, ErrInvalidTicks
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	// Extinguishing is a between-cycle action. The next cycle starts with a
	// fresh request allowance, even when several ticks are advanced at once.
	w.extinguishRemaining = w.cfg.ExtinguishPerTick

	for i := int64(0); i < ticks; i++ {
		if !w.advanceOneLocked(&report) {
			break
		}
	}
	return report, nil
}

// SetWind updates the wind direction in degrees and its strength.
func (w *HazardSpreadWarden) SetWind(deg, strength int) error {
	if !validWind(deg, strength) {
		return ErrInvalidWind
	}

	w.mu.Lock()
	w.windDeg = deg
	w.windStrength = strength
	w.mu.Unlock()
	return nil
}

// SetRain updates the rain level.
func (w *HazardSpreadWarden) SetRain(level int) error {
	if level < 0 || level > 3 {
		return ErrInvalidRain
	}

	w.mu.Lock()
	w.rain = level
	w.mu.Unlock()
	return nil
}

// PlaceBarrier protects one cell from ignition and spread.
func (w *HazardSpreadWarden) PlaceBarrier(x, y int) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, err := w.indexLocked(x, y)
	if err != nil {
		return err
	}
	w.cells[idx].barrier = true
	return nil
}

// RemoveBarrier lifts the protection of one cell.
func (w *HazardSpreadWarden) RemoveBarrier(x, y int) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, err := w.indexLocked(x, y)
	if err != nil {
		return err
	}
	w.cells[idx].barrier = false
	return nil
}

// QueryCell returns the current projection of one cell.
func (w *HazardSpreadWarden) QueryCell(x, y int) (CellView, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, err := w.indexLocked(x, y)
	if err != nil {
		return CellView{}, err
	}
	cell := w.cells[idx]
	return CellView{
		X:        x,
		Y:        y,
		Phase:    cell.phase,
		Fuel:     cell.fuel,
		Moisture: cell.moisture,
		Slope:    cell.slope,
		Barrier:  cell.barrier,
	}, nil
}

// Stats aggregates phase counts, barriers, wind and rain.
func (w *HazardSpreadWarden) Stats() FireStats {
	w.mu.Lock()
	defer w.mu.Unlock()

	stats := FireStats{
		WindDeg:      w.windDeg,
		WindStrength: w.windStrength,
		Rain:         w.rain,
	}
	for i := range w.cells {
		cell := &w.cells[i]
		switch cell.phase {
		case PhaseIgniting:
			stats.Igniting++
		case PhaseBurning:
			stats.Burning++
		case PhaseSmoldering:
			stats.Smoldering++
		case PhaseCharred:
			stats.Charred++
		default:
			stats.Unburned++
		}
		if cell.barrier {
			stats.Barriers++
		}
	}
	return stats
}

type snapshotState struct {
	Config              FireConfig     `json:"config"`
	WindDeg             int            `json:"wind_deg"`
	WindStrength        int            `json:"wind_strength"`
	Rain                int            `json:"rain"`
	ExtinguishRemaining int            `json:"extinguish_remaining"`
	Epoch               uint64         `json:"epoch"`
	Cells               []snapshotCell `json:"cells"`
}

type snapshotCell struct {
	Phase    string `json:"phase"`
	Fuel     int    `json:"fuel"`
	Moisture int    `json:"moisture"`
	Slope    int    `json:"slope"`
	Barrier  bool   `json:"barrier"`
}

// Snapshot serialises the whole field.
func (w *HazardSpreadWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	state := snapshotState{
		Config:              w.cfg,
		WindDeg:             w.windDeg,
		WindStrength:        w.windStrength,
		Rain:                w.rain,
		ExtinguishRemaining: w.extinguishRemaining,
		Epoch:               w.epoch,
		Cells:               make([]snapshotCell, len(w.cells)),
	}
	for i, cell := range w.cells {
		state.Cells[i] = snapshotCell{
			Phase:    cell.phase,
			Fuel:     cell.fuel,
			Moisture: cell.moisture,
			Slope:    cell.slope,
			Barrier:  cell.barrier,
		}
	}
	w.mu.Unlock()

	payload, err := json.Marshal(&state)
	if err != nil {
		return nil, err
	}
	if uint64(len(payload)) > math.MaxUint32 {
		return nil, fmt.Errorf("snapshot payload is too large")
	}

	data := make([]byte, snapshotOverhead+len(payload))
	copy(data[:len(snapshotMagic)], snapshotMagic)
	binary.BigEndian.PutUint32(data[len(snapshotMagic):len(snapshotMagic)+4], uint32(len(payload)))
	copy(data[len(snapshotMagic)+4:], payload)
	sum := sha256.Sum256(payload)
	copy(data[len(data)-sha256.Size:], sum[:])
	return data, nil
}

// Restore replaces the field from a snapshot payload.
func (w *HazardSpreadWarden) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	cells := make([]fireCell, len(state.Cells))
	for i, cell := range state.Cells {
		cells[i] = fireCell{
			phase:    cell.Phase,
			fuel:     cell.Fuel,
			moisture: cell.Moisture,
			slope:    cell.Slope,
			barrier:  cell.Barrier,
		}
	}

	w.mu.Lock()
	w.cfg = state.Config
	w.cells = cells
	w.windDeg = state.WindDeg
	w.windStrength = state.WindStrength
	w.rain = state.Rain
	w.extinguishRemaining = state.ExtinguishRemaining
	w.epoch = state.Epoch
	w.mu.Unlock()
	return nil
}

func (w *HazardSpreadWarden) advanceOneLocked(report *AdvanceReport) bool {
	var igniting []int
	var burning []int
	var smoldering []int
	for i := range w.cells {
		switch w.cells[i].phase {
		case PhaseIgniting:
			igniting = append(igniting, i)
		case PhaseBurning:
			burning = append(burning, i)
		case PhaseSmoldering:
			smoldering = append(smoldering, i)
		}
	}
	if len(igniting) == 0 && len(burning) == 0 && len(smoldering) == 0 {
		return false
	}

	active := len(igniting) + len(burning)
	if active >= w.cfg.MaxBurning {
		report.CapReached = true
	}

	// Spread is resolved from the burning set captured at the start of this
	// cycle. Cells that enter burning below cannot spread until the next one.
	candidates := w.spreadCandidatesLocked(burning)
	budgetUsed := 0
	for _, candidate := range candidates {
		if active >= w.cfg.MaxBurning {
			report.CapReached = true
			break
		}
		if budgetUsed >= w.cfg.SpreadBudget {
			break
		}
		if !rainAllowsSpread(w.cellX(candidate.index), w.cellY(candidate.index), w.epoch, w.rain) {
			continue
		}

		w.cells[candidate.index].phase = PhaseIgniting
		active++
		budgetUsed++
		report.NewIgnitions++
		if active >= w.cfg.MaxBurning {
			report.CapReached = true
		}
	}
	w.epoch++

	for _, idx := range igniting {
		w.cells[idx].phase = PhaseBurning
	}
	for _, idx := range burning {
		cell := &w.cells[idx]
		cell.fuel -= w.burnAmountLocked()
		if cell.fuel <= 0 {
			cell.fuel = 0
			cell.phase = PhaseSmoldering
		}
	}
	for _, idx := range smoldering {
		w.cells[idx].phase = PhaseCharred
		report.Charred++
	}

	return true
}

func (w *HazardSpreadWarden) spreadCandidatesLocked(burning []int) []spreadCandidate {
	directions := [8][2]int{
		{1, 0},
		{1, 1},
		{0, 1},
		{-1, 1},
		{-1, 0},
		{-1, -1},
		{0, -1},
		{1, -1},
	}

	windX, windY := 0.0, 0.0
	if w.windStrength > 0 {
		radians := float64(w.windDeg) * math.Pi / 180
		windX = math.Cos(radians) * float64(w.windStrength)
		windY = math.Sin(radians) * float64(w.windStrength)
	}

	candidates := make([]spreadCandidate, 0)
	positions := make(map[int]int)
	for _, source := range burning {
		sx, sy := w.cellX(source), w.cellY(source)
		for _, direction := range directions {
			dx, dy := direction[0], direction[1]
			tx, ty := sx+dx, sy+dy
			if !w.inBoundsLocked(tx, ty) {
				continue
			}
			target := w.cells[w.flatIndexLocked(tx, ty)]
			if !spreadable(target) {
				continue
			}
			if dx != 0 && dy != 0 {
				if !w.inBoundsLocked(sx+dx, sy) || !w.inBoundsLocked(sx, sy+dy) {
					continue
				}
				sideX := w.cells[w.flatIndexLocked(sx+dx, sy)]
				sideY := w.cells[w.flatIndexLocked(sx, sy+dy)]
				if !spreadable(sideX) || !spreadable(sideY) {
					continue
				}
			}

			length := math.Hypot(float64(dx), float64(dy))
			score := (float64(dx)/length)*windX + (float64(dy)/length)*windY
			targetIndex := w.flatIndexLocked(tx, ty)
			if position, exists := positions[targetIndex]; exists {
				if score > candidates[position].score {
					candidates[position].score = score
				}
				continue
			}
			positions[targetIndex] = len(candidates)
			candidates = append(candidates, spreadCandidate{index: targetIndex, score: score})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if math.Abs(candidates[i].score-candidates[j].score) > 1e-12 {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].index < candidates[j].index
	})
	return candidates
}

func (w *HazardSpreadWarden) burnAmountLocked() int {
	amount := w.cfg.BurnFuelPerTick
	if amount >= 100 || w.rain == 0 {
		return min(amount, 100)
	}

	extra := (amount*w.rain + 3) / 4
	amount += extra
	// Fuel is capped at 100, so larger values are equivalent for transitions.
	if amount > 100 {
		return 100
	}
	return amount
}

func (w *HazardSpreadWarden) activeLocked() int {
	active := 0
	for i := range w.cells {
		if w.cells[i].phase == PhaseIgniting || w.cells[i].phase == PhaseBurning {
			active++
		}
	}
	return active
}

func (w *HazardSpreadWarden) indexLocked(x, y int) (int, error) {
	if !w.inBoundsLocked(x, y) {
		return 0, ErrOutOfBounds
	}
	return w.flatIndexLocked(x, y), nil
}

func (w *HazardSpreadWarden) inBoundsLocked(x, y int) bool {
	return x >= 0 && x < w.cfg.Width && y >= 0 && y < w.cfg.Height
}

func (w *HazardSpreadWarden) flatIndexLocked(x, y int) int {
	return y*w.cfg.Width + x
}

func (w *HazardSpreadWarden) cellX(index int) int {
	return index % w.cfg.Width
}

func (w *HazardSpreadWarden) cellY(index int) int {
	return index / w.cfg.Width
}

func spreadable(cell fireCell) bool {
	return cell.phase == PhaseUnburned && !cell.barrier && cell.fuel > 0 && cell.moisture < 100
}

func validateConfig(cfg FireConfig) error {
	switch {
	case cfg.Width <= 0:
		return ErrInvalidConfig
	case cfg.Height <= 0:
		return ErrInvalidConfig
	case cfg.SpreadBudget <= 0:
		return ErrInvalidConfig
	case cfg.MaxBurning <= 0:
		return ErrInvalidConfig
	case cfg.BurnFuelPerTick <= 0:
		return ErrInvalidConfig
	case cfg.ExtinguishPerTick <= 0:
		return ErrInvalidConfig
	}
	if _, ok := gridArea(cfg.Width, cfg.Height); !ok {
		return ErrInvalidConfig
	}
	return nil
}

func gridArea(width, height int) (int, bool) {
	if width <= 0 || height <= 0 {
		return 0, false
	}
	if width > math.MaxInt/height {
		return 0, false
	}
	return width * height, true
}

func validWind(deg, strength int) bool {
	return deg >= 0 && deg < 360 && strength >= 0 && strength <= 10
}

func validPhase(phase string) bool {
	switch phase {
	case PhaseUnburned, PhaseIgniting, PhaseBurning, PhaseSmoldering, PhaseCharred:
		return true
	default:
		return false
	}
}

func rainAllowsSpread(x, y int, epoch uint64, rain int) bool {
	if rain == 0 {
		return true
	}
	threshold := 100 - rain*25
	mixed := uint64(uint32(x))*0x9e3779b185ebca87 +
		uint64(uint32(y))*0xc2b2ae3d27d4eb4f +
		epoch*0x165667b19e3779f9
	mixed ^= mixed >> 30
	mixed *= 0xbf58476d1ce4e5b9
	mixed ^= mixed >> 27
	mixed *= 0x94d049bb133111eb
	mixed ^= mixed >> 31
	return int(mixed%100) < threshold
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	if len(data) < snapshotOverhead || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	payloadLength := binary.BigEndian.Uint32(data[len(snapshotMagic) : len(snapshotMagic)+4])
	if uint64(payloadLength)+uint64(snapshotOverhead) != uint64(len(data)) {
		return nil, ErrBadSnapshot
	}

	payloadStart := len(snapshotMagic) + 4
	payloadEnd := payloadStart + int(payloadLength)
	payload := data[payloadStart:payloadEnd]
	expected := sha256.Sum256(payload)
	if !equalBytes(expected[:], data[payloadEnd:]) {
		return nil, ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(payload, &state); err != nil {
		return nil, ErrBadSnapshot
	}
	if !validSnapshot(&state) {
		return nil, ErrBadSnapshot
	}
	return &state, nil
}

func validSnapshot(state *snapshotState) bool {
	if validateConfig(state.Config) != nil || !validWind(state.WindDeg, state.WindStrength) ||
		state.Rain < 0 || state.Rain > 3 ||
		state.ExtinguishRemaining < 0 || state.ExtinguishRemaining > state.Config.ExtinguishPerTick {
		return false
	}
	area, ok := gridArea(state.Config.Width, state.Config.Height)
	if !ok || len(state.Cells) != area {
		return false
	}
	for _, cell := range state.Cells {
		if !validPhase(cell.Phase) || cell.Fuel < 0 || cell.Fuel > 100 ||
			cell.Moisture < 0 || cell.Moisture > 100 {
			return false
		}
	}
	return true
}

func equalBytes(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	var difference byte
	for i := range left {
		difference |= left[i] ^ right[i]
	}
	return difference == 0
}
