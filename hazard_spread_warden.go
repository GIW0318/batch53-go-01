package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// HazardSpreadWarden maintains one two dimensional fire field.
type HazardSpreadWarden struct {
	cfg FireConfig
}

// NewHazardSpreadWarden validates the configuration and returns an empty field.
func NewHazardSpreadWarden(cfg FireConfig) (*HazardSpreadWarden, error) {
	return nil, errNotImplemented
}

// SetCell writes fuel, moisture and slope for one coordinate.
func (w *HazardSpreadWarden) SetCell(x, y int, spec CellSpec) error {
	return errNotImplemented
}

// Ignite starts the ignition phase on a combustible cell.
func (w *HazardSpreadWarden) Ignite(x, y int) error {
	return errNotImplemented
}

// Extinguish stops one burning or igniting cell and consumes budget.
func (w *HazardSpreadWarden) Extinguish(x, y int) error {
	return errNotImplemented
}

// Advance moves the fire forward by the given number of ticks.
func (w *HazardSpreadWarden) Advance(ticks int64) (AdvanceReport, error) {
	return AdvanceReport{}, errNotImplemented
}

// SetWind updates the wind direction in degrees and its strength.
func (w *HazardSpreadWarden) SetWind(deg, strength int) error {
	return errNotImplemented
}

// SetRain updates the rain level.
func (w *HazardSpreadWarden) SetRain(level int) error {
	return errNotImplemented
}

// PlaceBarrier protects one cell from ignition and spread.
func (w *HazardSpreadWarden) PlaceBarrier(x, y int) error {
	return errNotImplemented
}

// RemoveBarrier lifts the protection of one cell.
func (w *HazardSpreadWarden) RemoveBarrier(x, y int) error {
	return errNotImplemented
}

// QueryCell returns the current projection of one cell.
func (w *HazardSpreadWarden) QueryCell(x, y int) (CellView, error) {
	return CellView{}, errNotImplemented
}

// Stats aggregates phase counts, barriers, wind and rain.
func (w *HazardSpreadWarden) Stats() FireStats {
	return FireStats{}
}

// Snapshot serialises the whole field.
func (w *HazardSpreadWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the field from a snapshot payload.
func (w *HazardSpreadWarden) Restore(data []byte) error {
	return errNotImplemented
}
