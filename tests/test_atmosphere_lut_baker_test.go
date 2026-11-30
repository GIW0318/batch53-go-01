package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch53-go-game-render-01"
)

func newBaker() *impl.AtmosphereLutBaker {
	return impl.NewAtmosphereLutBaker(impl.BakerConfig{})
}

func primedBaker(t *testing.T, cfg impl.BakerConfig) *impl.AtmosphereLutBaker {
	t.Helper()
	b := impl.NewAtmosphereLutBaker(cfg)
	if err := b.SetSun(impl.Sun{ElevationDeg: 35, AzimuthDeg: 120}); err != nil {
		t.Fatalf("SetSun failed: %v", err)
	}
	if err := b.SetPlanet(impl.Planet{Turbidity: 3.5, AltitudeM: 800}); err != nil {
		t.Fatalf("SetPlanet failed: %v", err)
	}
	if _, err := b.RequestBake(); err != nil {
		t.Fatalf("RequestBake failed: %v", err)
	}
	return b
}

func bakedBaker(t *testing.T) *impl.AtmosphereLutBaker {
	t.Helper()
	b := primedBaker(t, impl.BakerConfig{})
	for i := 0; i < 64; i++ {
		p, err := b.StepBake(impl.HardMaxStepsPerFrame)
		if err != nil {
			t.Fatalf("StepBake failed: %v", err)
		}
		if p.Completed {
			return b
		}
	}
	t.Fatalf("bake did not complete within 64 steps")
	return nil
}

func TestNewBakerAppliesDefaultLimits(t *testing.T) {
	b := newBaker()

	lim := b.Limits()
	if lim.TableSize != impl.DefaultTableSize || lim.ScatterLevels != impl.DefaultScatterLevels {
		t.Fatalf("limits = %+v, want table size %d and %d scatter levels", lim, impl.DefaultTableSize, impl.DefaultScatterLevels)
	}
	if lim.StepsPerFrame != impl.DefaultStepsPerFrame || lim.MaxInFlight != impl.DefaultMaxInFlight {
		t.Fatalf("work limits = %+v, want %d steps per frame and %d in flight", lim, impl.DefaultStepsPerFrame, impl.DefaultMaxInFlight)
	}

	st := b.Stats()
	if st.Requested != 0 || st.Completed != 0 || st.Steps != 0 || st.InFlight != 0 || st.Tables != 0 {
		t.Fatalf("fresh stats = %+v, want all zero", st)
	}

	err := b.SetLimits(impl.BakerConfig{TableSize: impl.HardMaxTableSize + 1})
	if !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("SetLimits above hard cap error = %v, want ErrLimitExceeded", err)
	}
	if after := b.Limits(); after.TableSize != impl.DefaultTableSize {
		t.Fatalf("table size changed after rejected limits: %d, want %d", after.TableSize, impl.DefaultTableSize)
	}
	if err := b.SetLimits(impl.BakerConfig{TableSize: 32, ScatterLevels: 2, StepsPerFrame: 1, MaxInFlight: 2}); err != nil {
		t.Fatalf("valid SetLimits failed: %v", err)
	}
	updated := b.Limits()
	if updated.TableSize != 32 || updated.ScatterLevels != 2 || updated.StepsPerFrame != 1 || updated.MaxInFlight != 2 {
		t.Fatalf("limits after SetLimits = %+v, want the requested values", updated)
	}
}

func TestSetSunRejectsOutOfRange(t *testing.T) {
	b := newBaker()

	bad := []impl.Sun{
		{ElevationDeg: 91, AzimuthDeg: 0},
		{ElevationDeg: -91, AzimuthDeg: 0},
		{ElevationDeg: 10, AzimuthDeg: 360},
		{ElevationDeg: 10, AzimuthDeg: -1},
		{ElevationDeg: math.NaN(), AzimuthDeg: 10},
	}
	for _, s := range bad {
		if err := b.SetSun(s); !errors.Is(err, impl.ErrInvalidSun) {
			t.Fatalf("SetSun(%+v) error = %v, want ErrInvalidSun", s, err)
		}
	}

	if err := b.SetSun(impl.Sun{ElevationDeg: 45, AzimuthDeg: 200}); err != nil {
		t.Fatalf("valid sun rejected: %v", err)
	}
}

func TestSetPlanetRejectsInvalidValues(t *testing.T) {
	b := newBaker()

	bad := []impl.Planet{
		{Turbidity: -0.1, AltitudeM: 0},
		{Turbidity: 2, AltitudeM: -1},
		{Turbidity: 21, AltitudeM: 0},
		{Turbidity: 2, AltitudeM: 10001},
		{Turbidity: math.Inf(1), AltitudeM: 0},
	}
	for _, p := range bad {
		if err := b.SetPlanet(p); !errors.Is(err, impl.ErrInvalidPlanet) {
			t.Fatalf("SetPlanet(%+v) error = %v, want ErrInvalidPlanet", p, err)
		}
	}

	if err := b.SetPlanet(impl.Planet{Turbidity: 2.5, AltitudeM: 1200}); err != nil {
		t.Fatalf("valid planet rejected: %v", err)
	}
}

func TestRequestBakeRequiresParameters(t *testing.T) {
	noSun := newBaker()
	if err := noSun.SetPlanet(impl.Planet{Turbidity: 2, AltitudeM: 100}); err != nil {
		t.Fatalf("SetPlanet failed: %v", err)
	}
	if _, err := noSun.RequestBake(); !errors.Is(err, impl.ErrSunNotSet) {
		t.Fatalf("RequestBake without sun error = %v, want ErrSunNotSet", err)
	}

	noPlanet := newBaker()
	if err := noPlanet.SetSun(impl.Sun{ElevationDeg: 40, AzimuthDeg: 90}); err != nil {
		t.Fatalf("SetSun failed: %v", err)
	}
	if _, err := noPlanet.RequestBake(); !errors.Is(err, impl.ErrPlanetNotSet) {
		t.Fatalf("RequestBake without planet error = %v, want ErrPlanetNotSet", err)
	}
}

func TestRequestBakeBuildsKeyFromParameters(t *testing.T) {
	b := newBaker()
	if err := b.SetSun(impl.Sun{ElevationDeg: 35, AzimuthDeg: 120}); err != nil {
		t.Fatalf("SetSun failed: %v", err)
	}
	if err := b.SetPlanet(impl.Planet{Turbidity: 3.5, AltitudeM: 800}); err != nil {
		t.Fatalf("SetPlanet failed: %v", err)
	}

	req, err := b.RequestBake()
	if err != nil {
		t.Fatalf("RequestBake failed: %v", err)
	}
	want := impl.BakeKey{ElevationDeg: 35, AzimuthDeg: 120, Turbidity: 3.5, AltitudeM: 800}
	if req.Key != want {
		t.Fatalf("request key = %+v, want %+v", req.Key, want)
	}
	if req.Stage != impl.StageTransmittance {
		t.Fatalf("first stage = %v, want StageTransmittance", req.Stage)
	}
	if req.Reused {
		t.Fatalf("first request reported as reused")
	}

	st := b.Stats()
	if st.Requested != 1 || st.InFlight != 1 || st.Completed != 0 {
		t.Fatalf("stats after request = %+v, want requested 1 and in flight 1", st)
	}
}

func TestStepBakeRejectsNonPositiveBudget(t *testing.T) {
	b := primedBaker(t, impl.BakerConfig{})

	if _, err := b.StepBake(0); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("StepBake(0) error = %v, want ErrInvalidBudget", err)
	}
	if _, err := b.StepBake(-3); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("StepBake(-3) error = %v, want ErrInvalidBudget", err)
	}
}

func TestStepBakeRequiresInFlightBake(t *testing.T) {
	b := newBaker()

	if _, err := b.StepBake(1); !errors.Is(err, impl.ErrNoBakeInFlight) {
		t.Fatalf("StepBake without request error = %v, want ErrNoBakeInFlight", err)
	}
}

func TestStepBakeAdvancesStagesInOrder(t *testing.T) {
	b := primedBaker(t, impl.BakerConfig{ScatterLevels: 1, StepsPerFrame: 1})

	p, err := b.StepBake(1)
	if err != nil {
		t.Fatalf("first StepBake failed: %v", err)
	}
	if p.Advanced != 1 || p.Stage != impl.StageSingleScatter || p.Completed {
		t.Fatalf("after one step = %+v, want single scatter in progress", p)
	}
	if p.Remaining != 2 {
		t.Fatalf("remaining after one step = %d, want 2", p.Remaining)
	}

	p, err = b.StepBake(1)
	if err != nil {
		t.Fatalf("second StepBake failed: %v", err)
	}
	if p.Stage != impl.StageMultiScatter || p.Completed || p.Remaining != 1 {
		t.Fatalf("after two steps = %+v, want multi scatter with one step left", p)
	}

	p, err = b.StepBake(1)
	if err != nil {
		t.Fatalf("third StepBake failed: %v", err)
	}
	if !p.Completed || p.Stage != impl.StageDone || p.Remaining != 0 {
		t.Fatalf("after three steps = %+v, want completed", p)
	}

	if _, err := b.StepBake(1); !errors.Is(err, impl.ErrNoBakeInFlight) {
		t.Fatalf("StepBake after completion error = %v, want ErrNoBakeInFlight", err)
	}
}

func TestStepBakeCapsToFrameBudget(t *testing.T) {
	b := primedBaker(t, impl.BakerConfig{ScatterLevels: 3, StepsPerFrame: 1})

	p, err := b.StepBake(9)
	if err != nil {
		t.Fatalf("StepBake failed: %v", err)
	}
	if p.Advanced != 1 {
		t.Fatalf("advanced = %d, want frame budget of 1", p.Advanced)
	}
	if p.Stage != impl.StageSingleScatter {
		t.Fatalf("stage = %v, want StageSingleScatter after one step", p.Stage)
	}
}

func TestTransmittanceRequiresBakedTable(t *testing.T) {
	b := newBaker()

	if _, err := b.Transmittance(1000, 45); !errors.Is(err, impl.ErrTableNotReady) {
		t.Fatalf("Transmittance before bake error = %v, want ErrTableNotReady", err)
	}
}

func TestTransmittanceValuesAndRange(t *testing.T) {
	b := bakedBaker(t)

	s, err := b.Transmittance(1000, 45)
	if err != nil {
		t.Fatalf("Transmittance failed: %v", err)
	}
	if s.R < 0 || s.G < 0 || s.B < 0 {
		t.Fatalf("transmittance sample = %+v, want non-negative channels", s)
	}
	if s.R+s.G+s.B <= 0 {
		t.Fatalf("transmittance sample = %+v, want positive energy", s)
	}

	if _, err := b.Transmittance(-1, 45); !errors.Is(err, impl.ErrUvOutOfRange) {
		t.Fatalf("negative altitude error = %v, want ErrUvOutOfRange", err)
	}
	if _, err := b.Transmittance(1000, 91); !errors.Is(err, impl.ErrUvOutOfRange) {
		t.Fatalf("zenith above 90 error = %v, want ErrUvOutOfRange", err)
	}
}

func TestSampleSkyRejectsInvalidAngles(t *testing.T) {
	b := bakedBaker(t)

	if _, err := b.SampleSky(361, 20); !errors.Is(err, impl.ErrInvalidAngles) {
		t.Fatalf("azimuth 361 error = %v, want ErrInvalidAngles", err)
	}
	if _, err := b.SampleSky(20, 91); !errors.Is(err, impl.ErrInvalidAngles) {
		t.Fatalf("elevation 91 error = %v, want ErrInvalidAngles", err)
	}

	s, err := b.SampleSky(120, 45)
	if err != nil {
		t.Fatalf("SampleSky failed: %v", err)
	}
	if s.R < 0 || s.G < 0 || s.B < 0 {
		t.Fatalf("sky sample = %+v, want non-negative channels", s)
	}
	if s.R+s.G+s.B <= 0 {
		t.Fatalf("sky sample = %+v, want positive energy", s)
	}
}

func TestInvalidateBumpsVersionAndClearsTable(t *testing.T) {
	b := bakedBaker(t)

	v1, err := b.Version(impl.TableSingleScatter)
	if err != nil {
		t.Fatalf("Version failed: %v", err)
	}
	if v1 == 0 {
		t.Fatalf("baked single scatter version = 0, want a positive generation")
	}

	if err := b.Invalidate(impl.TableSingleScatter); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	v2, err := b.Version(impl.TableSingleScatter)
	if err != nil {
		t.Fatalf("Version after invalidate failed: %v", err)
	}
	if v2 != v1+1 {
		t.Fatalf("version after invalidate = %d, want %d", v2, v1+1)
	}
	if _, err := b.Transmittance(1000, 45); err != nil {
		t.Fatalf("transmittance table should stay usable, got %v", err)
	}

	if err := b.Invalidate(impl.TableKind(42)); !errors.Is(err, impl.ErrUnknownTable) {
		t.Fatalf("Invalidate unknown kind error = %v, want ErrUnknownTable", err)
	}
	if _, err := b.Version(impl.TableKind(42)); !errors.Is(err, impl.ErrUnknownTable) {
		t.Fatalf("Version unknown kind error = %v, want ErrUnknownTable", err)
	}
}

func TestSnapshotRestorePreservesTables(t *testing.T) {
	b := bakedBaker(t)
	versions := map[impl.TableKind]uint64{}
	for _, kind := range []impl.TableKind{impl.TableTransmittance, impl.TableSingleScatter, impl.TableMultiScatter} {
		v, err := b.Version(kind)
		if err != nil {
			t.Fatalf("Version(%v) failed: %v", kind, err)
		}
		versions[kind] = v
	}

	snap, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}

	restored := newBaker()
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	for kind, want := range versions {
		got, err := restored.Version(kind)
		if err != nil {
			t.Fatalf("restored Version(%v) failed: %v", kind, err)
		}
		if got != want {
			t.Fatalf("restored version for %v = %d, want %d", kind, got, want)
		}
	}

	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	got, err := restored.Version(impl.TableTransmittance)
	if err != nil {
		t.Fatalf("Version after failed restore failed: %v", err)
	}
	if got != versions[impl.TableTransmittance] {
		t.Fatalf("version changed after failed restore: %d, want %d", got, versions[impl.TableTransmittance])
	}
}

func TestStatsCountsBakeWork(t *testing.T) {
	b := primedBaker(t, impl.BakerConfig{})

	st := b.Stats()
	if st.Requested != 1 || st.InFlight != 1 || st.Completed != 0 || st.Tables != 0 {
		t.Fatalf("stats after request = %+v, want one in-flight request", st)
	}

	for i := 0; i < 64; i++ {
		p, err := b.StepBake(impl.DefaultStepsPerFrame)
		if err != nil {
			t.Fatalf("StepBake failed: %v", err)
		}
		if p.Completed {
			break
		}
	}

	st = b.Stats()
	if st.Completed != 1 || st.InFlight != 0 {
		t.Fatalf("stats after completion = %+v, want completed 1 and in flight 0", st)
	}
	if st.Steps < 3 {
		t.Fatalf("steps = %d, want at least one step per stage", st.Steps)
	}
	if st.Tables != 3 {
		t.Fatalf("tables = %d, want all three tables ready", st.Tables)
	}
}
