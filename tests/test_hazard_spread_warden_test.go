package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-dev-02"
)

func testFireConfig() impl.FireConfig {
	return impl.FireConfig{
		Width:             3,
		Height:            3,
		SpreadBudget:      4,
		MaxBurning:        10,
		BurnFuelPerTick:   10,
		ExtinguishPerTick: 4,
	}
}

func mustWarden(t *testing.T, cfg impl.FireConfig) *impl.HazardSpreadWarden {
	t.Helper()
	w, err := impl.NewHazardSpreadWarden(cfg)
	if err != nil {
		t.Fatalf("NewHazardSpreadWarden failed: %v", err)
	}
	return w
}

func mustSetCell(t *testing.T, w *impl.HazardSpreadWarden, x, y, fuel, moisture, slope int) {
	t.Helper()
	if err := w.SetCell(x, y, impl.CellSpec{Fuel: fuel, Moisture: moisture, Slope: slope}); err != nil {
		t.Fatalf("SetCell(%d,%d) failed: %v", x, y, err)
	}
}

func mustIgnite(t *testing.T, w *impl.HazardSpreadWarden, x, y int) {
	t.Helper()
	if err := w.Ignite(x, y); err != nil {
		t.Fatalf("Ignite(%d,%d) failed: %v", x, y, err)
	}
}

func mustQueryCell(t *testing.T, w *impl.HazardSpreadWarden, x, y int) impl.CellView {
	t.Helper()
	cell, err := w.QueryCell(x, y)
	if err != nil {
		t.Fatalf("QueryCell(%d,%d) failed: %v", x, y, err)
	}
	return cell
}

func TestConfigAndCellValidation(t *testing.T) {
	bad := testFireConfig()
	bad.Width = 0
	if _, err := impl.NewHazardSpreadWarden(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero width error = %v, want ErrInvalidConfig", err)
	}
	bad = testFireConfig()
	bad.SpreadBudget = 0
	if _, err := impl.NewHazardSpreadWarden(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero budget error = %v, want ErrInvalidConfig", err)
	}
	bad = testFireConfig()
	bad.BurnFuelPerTick = 0
	if _, err := impl.NewHazardSpreadWarden(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero burn rate error = %v, want ErrInvalidConfig", err)
	}

	w := mustWarden(t, testFireConfig())
	if err := w.SetCell(-1, 0, impl.CellSpec{Fuel: 10}); !errors.Is(err, impl.ErrOutOfBounds) {
		t.Fatalf("negative coordinate error = %v, want ErrOutOfBounds", err)
	}
	if err := w.SetCell(0, 0, impl.CellSpec{Fuel: 101}); !errors.Is(err, impl.ErrInvalidCell) {
		t.Fatalf("fuel overflow error = %v, want ErrInvalidCell", err)
	}
	if err := w.SetCell(0, 0, impl.CellSpec{Fuel: 10, Moisture: -1}); !errors.Is(err, impl.ErrInvalidCell) {
		t.Fatalf("negative moisture error = %v, want ErrInvalidCell", err)
	}
	mustSetCell(t, w, 0, 0, 50, 20, 5)
	cell := mustQueryCell(t, w, 0, 0)
	if cell.Phase != impl.PhaseUnburned || cell.Fuel != 50 || cell.Moisture != 20 {
		t.Fatalf("fresh cell = %+v", cell)
	}
}

func TestIgniteRejectsBarrierEmptyAndCharred(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	mustSetCell(t, w, 0, 0, 0, 10, 0)
	if err := w.Ignite(0, 0); !errors.Is(err, impl.ErrNotIgnitable) {
		t.Fatalf("empty cell ignite error = %v, want ErrNotIgnitable", err)
	}

	mustSetCell(t, w, 1, 1, 50, 0, 0)
	if err := w.PlaceBarrier(1, 1); err != nil {
		t.Fatalf("PlaceBarrier failed: %v", err)
	}
	if err := w.Ignite(1, 1); !errors.Is(err, impl.ErrBarrier) {
		t.Fatalf("barrier ignite error = %v, want ErrBarrier", err)
	}

	if err := w.Ignite(9, 9); !errors.Is(err, impl.ErrOutOfBounds) {
		t.Fatalf("out of bounds ignite error = %v, want ErrOutOfBounds", err)
	}

	mustSetCell(t, w, 2, 0, 50, 0, 0)
	mustIgnite(t, w, 2, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := w.Extinguish(2, 0); err != nil {
		t.Fatalf("Extinguish failed: %v", err)
	}
	if err := w.Ignite(2, 0); !errors.Is(err, impl.ErrNotIgnitable) {
		t.Fatalf("charred cell ignite error = %v, want ErrNotIgnitable", err)
	}
}

func TestIgniteStartsIgnitingPhase(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	mustSetCell(t, w, 0, 0, 50, 0, 0)
	mustIgnite(t, w, 0, 0)

	cell := mustQueryCell(t, w, 0, 0)
	if cell.Phase != impl.PhaseIgniting {
		t.Fatalf("phase = %s, want %s", cell.Phase, impl.PhaseIgniting)
	}
	if cell.Fuel != 50 {
		t.Fatalf("fuel = %d, want 50", cell.Fuel)
	}
}

func TestAdvanceMovesIgnitingToBurning(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	mustSetCell(t, w, 0, 0, 50, 0, 0)
	mustIgnite(t, w, 0, 0)

	report, err := w.Advance(1)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if report.Charred != 0 {
		t.Fatalf("charred = %d, want 0", report.Charred)
	}
	cell := mustQueryCell(t, w, 0, 0)
	if cell.Phase != impl.PhaseBurning || cell.Fuel != 50 {
		t.Fatalf("cell after ignition advance = %+v", cell)
	}
}

func TestBurningConsumesFuelIntoSmoldering(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	mustSetCell(t, w, 0, 0, 10, 0, 0)
	mustIgnite(t, w, 0, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("first Advance failed: %v", err)
	}
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("second Advance failed: %v", err)
	}

	cell := mustQueryCell(t, w, 0, 0)
	if cell.Phase != impl.PhaseSmoldering || cell.Fuel != 0 {
		t.Fatalf("cell after burn out = %+v, want smoldering fuel 0", cell)
	}
}

func TestSmolderingBecomesCharred(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	mustSetCell(t, w, 0, 0, 10, 0, 0)
	mustIgnite(t, w, 0, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("first Advance failed: %v", err)
	}
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("second Advance failed: %v", err)
	}
	report, err := w.Advance(1)
	if err != nil {
		t.Fatalf("third Advance failed: %v", err)
	}
	if report.Charred != 1 {
		t.Fatalf("charred count = %d, want 1", report.Charred)
	}
	cell := mustQueryCell(t, w, 0, 0)
	if cell.Phase != impl.PhaseCharred {
		t.Fatalf("phase = %s, want %s", cell.Phase, impl.PhaseCharred)
	}
}

func TestSpreadFollowsWindWithinBudget(t *testing.T) {
	cfg := testFireConfig()
	cfg.Width = 3
	cfg.Height = 1
	cfg.SpreadBudget = 1
	cfg.MaxBurning = 2
	w := mustWarden(t, cfg)
	for x := 0; x < 3; x++ {
		mustSetCell(t, w, x, 0, 100, 0, 0)
	}
	if err := w.SetWind(0, 5); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	mustIgnite(t, w, 1, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("ignition advance failed: %v", err)
	}
	report, err := w.Advance(1)
	if err != nil {
		t.Fatalf("spread advance failed: %v", err)
	}
	if report.NewIgnitions != 1 {
		t.Fatalf("new ignitions = %d, want 1", report.NewIgnitions)
	}
	east := mustQueryCell(t, w, 2, 0)
	west := mustQueryCell(t, w, 0, 0)
	if east.Phase != impl.PhaseIgniting {
		t.Fatalf("downwind phase = %s, want igniting", east.Phase)
	}
	if west.Phase != impl.PhaseUnburned {
		t.Fatalf("upwind phase = %s, want unburned", west.Phase)
	}
}

func TestSpreadRespectsFuelAndMoisture(t *testing.T) {
	cfg := testFireConfig()
	cfg.Width = 3
	cfg.Height = 1
	w := mustWarden(t, cfg)
	mustSetCell(t, w, 1, 0, 100, 0, 0)
	mustSetCell(t, w, 0, 0, 100, 100, 0)
	mustSetCell(t, w, 2, 0, 0, 0, 0)
	if err := w.SetWind(180, 5); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	mustIgnite(t, w, 1, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("ignition advance failed: %v", err)
	}
	report, err := w.Advance(1)
	if err != nil {
		t.Fatalf("spread advance failed: %v", err)
	}
	if report.NewIgnitions != 0 {
		t.Fatalf("new ignitions = %d, want 0", report.NewIgnitions)
	}
	if mustQueryCell(t, w, 0, 0).Phase != impl.PhaseUnburned {
		t.Fatalf("wet cell ignited")
	}
	if mustQueryCell(t, w, 2, 0).Phase != impl.PhaseUnburned {
		t.Fatalf("empty cell ignited")
	}
}

func TestBarrierBlocksSpread(t *testing.T) {
	cfg := testFireConfig()
	cfg.Width = 3
	cfg.Height = 1
	w := mustWarden(t, cfg)
	mustSetCell(t, w, 1, 0, 100, 0, 0)
	mustSetCell(t, w, 2, 0, 100, 0, 0)
	if err := w.PlaceBarrier(2, 0); err != nil {
		t.Fatalf("PlaceBarrier failed: %v", err)
	}
	if err := w.SetWind(0, 5); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	mustIgnite(t, w, 1, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("ignition advance failed: %v", err)
	}
	report, err := w.Advance(1)
	if err != nil {
		t.Fatalf("spread advance failed: %v", err)
	}
	if report.NewIgnitions != 0 {
		t.Fatalf("new ignitions through barrier = %d, want 0", report.NewIgnitions)
	}
	if mustQueryCell(t, w, 2, 0).Phase != impl.PhaseUnburned {
		t.Fatalf("barrier cell changed phase")
	}
	if stats := w.Stats(); stats.Barriers != 1 {
		t.Fatalf("barrier count = %d, want 1", stats.Barriers)
	}
}

func TestExtinguishConsumesCellAndRejectsUnburned(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	mustSetCell(t, w, 0, 0, 100, 0, 0)
	mustIgnite(t, w, 0, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := w.Extinguish(0, 0); err != nil {
		t.Fatalf("Extinguish burning cell failed: %v", err)
	}
	if mustQueryCell(t, w, 0, 0).Phase != impl.PhaseCharred {
		t.Fatalf("extinguished cell not charred")
	}
	if err := w.Extinguish(0, 0); !errors.Is(err, impl.ErrNotBurning) {
		t.Fatalf("second extinguish error = %v, want ErrNotBurning", err)
	}
	if err := w.Extinguish(1, 1); !errors.Is(err, impl.ErrNotBurning) {
		t.Fatalf("unburned extinguish error = %v, want ErrNotBurning", err)
	}
}

func TestExtinguishBudgetResetsOnAdvance(t *testing.T) {
	cfg := testFireConfig()
	cfg.Width = 3
	cfg.Height = 1
	cfg.ExtinguishPerTick = 1
	w := mustWarden(t, cfg)
	mustSetCell(t, w, 0, 0, 100, 0, 0)
	mustSetCell(t, w, 1, 0, 100, 0, 0)
	mustIgnite(t, w, 0, 0)
	mustIgnite(t, w, 1, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := w.Extinguish(0, 0); err != nil {
		t.Fatalf("first extinguish failed: %v", err)
	}
	if err := w.Extinguish(1, 0); !errors.Is(err, impl.ErrExtinguishBudget) {
		t.Fatalf("second extinguish error = %v, want ErrExtinguishBudget", err)
	}
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("reset advance failed: %v", err)
	}
	if err := w.Extinguish(1, 0); err != nil {
		t.Fatalf("extinguish after reset failed: %v", err)
	}
}

func TestWindValidationAndStats(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	if err := w.SetWind(-1, 5); !errors.Is(err, impl.ErrInvalidWind) {
		t.Fatalf("negative wind error = %v, want ErrInvalidWind", err)
	}
	if err := w.SetWind(0, 11); !errors.Is(err, impl.ErrInvalidWind) {
		t.Fatalf("wind strength error = %v, want ErrInvalidWind", err)
	}
	if err := w.SetWind(90, 3); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	stats := w.Stats()
	if stats.WindDeg != 90 || stats.WindStrength != 3 {
		t.Fatalf("wind stats = %+v", stats)
	}
}

func TestRainValidationAndStats(t *testing.T) {
	w := mustWarden(t, testFireConfig())
	if err := w.SetRain(-1); !errors.Is(err, impl.ErrInvalidRain) {
		t.Fatalf("negative rain error = %v, want ErrInvalidRain", err)
	}
	if err := w.SetRain(4); !errors.Is(err, impl.ErrInvalidRain) {
		t.Fatalf("rain level error = %v, want ErrInvalidRain", err)
	}
	if err := w.SetRain(2); err != nil {
		t.Fatalf("SetRain failed: %v", err)
	}
	if stats := w.Stats(); stats.Rain != 2 {
		t.Fatalf("rain = %d, want 2", stats.Rain)
	}
}

func TestConcurrentAdvanceAndQuery(t *testing.T) {
	cfg := testFireConfig()
	cfg.Width = 8
	cfg.Height = 8
	cfg.SpreadBudget = 8
	cfg.MaxBurning = 64
	cfg.ExtinguishPerTick = 8
	w := mustWarden(t, cfg)
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			mustSetCell(t, w, x, y, 50, 0, 0)
		}
	}
	mustIgnite(t, w, 0, 0)
	mustIgnite(t, w, 7, 7)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			for n := 0; n < 20; n++ {
				if _, err := w.QueryCell(i%8, n%8); err != nil {
					t.Errorf("concurrent QueryCell failed: %v", err)
					return
				}
				_ = w.Stats()
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for n := 0; n < 5; n++ {
			if _, err := w.Advance(1); err != nil {
				t.Errorf("concurrent Advance failed: %v", err)
				return
			}
		}
	}()
	close(start)
	wg.Wait()

	stats := w.Stats()
	total := stats.Unburned + stats.Igniting + stats.Burning + stats.Smoldering + stats.Charred
	if total != 64 {
		t.Fatalf("phase total = %d, want 64", total)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	cfg := testFireConfig()
	cfg.Width = 3
	cfg.Height = 3
	w := mustWarden(t, cfg)
	mustSetCell(t, w, 0, 0, 80, 0, 0)
	mustIgnite(t, w, 0, 0)
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if err := w.SetWind(45, 4); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	if err := w.SetRain(1); err != nil {
		t.Fatalf("SetRain failed: %v", err)
	}
	if err := w.PlaceBarrier(2, 2); err != nil {
		t.Fatalf("PlaceBarrier failed: %v", err)
	}

	payload, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}
	if _, err := w.Advance(1); err != nil {
		t.Fatalf("post snapshot advance failed: %v", err)
	}

	restored := mustWarden(t, cfg)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	cell := mustQueryCell(t, restored, 0, 0)
	if cell.Phase != impl.PhaseBurning || cell.Fuel != 80 {
		t.Fatalf("restored cell = %+v", cell)
	}
	if !mustQueryCell(t, restored, 2, 2).Barrier {
		t.Fatalf("restored barrier missing")
	}
	stats := restored.Stats()
	if stats.WindDeg != 45 || stats.WindStrength != 4 || stats.Rain != 1 {
		t.Fatalf("restored weather = %+v", stats)
	}

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	after := mustQueryCell(t, restored, 0, 0)
	if after.Phase != impl.PhaseBurning || after.Fuel != 80 {
		t.Fatalf("state mutated by bad restore: %+v", after)
	}
}
