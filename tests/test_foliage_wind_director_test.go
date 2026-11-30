package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-render2-01"
)

var windBase = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func newDirector(cfg impl.DirectorConfig) *impl.FoliageWindDirector {
	if cfg.MaxPatches <= 0 {
		cfg.MaxPatches = impl.DefaultMaxPatches
	}
	if cfg.MaxInstancesPerPatch <= 0 {
		cfg.MaxInstancesPerPatch = impl.DefaultMaxInstancesPerPatch
	}
	if cfg.MaxCrossfade <= 0 {
		cfg.MaxCrossfade = impl.DefaultMaxCrossfade
	}
	if cfg.WindBlend <= 0 {
		cfg.WindBlend = impl.DefaultWindBlend
	}
	d := impl.NewFoliageWindDirector(cfg)
	d.SetNow(windBase)
	return d
}

func mustPatch(t *testing.T, d *impl.FoliageWindDirector, name string, distances ...float64) impl.PatchID {
	t.Helper()
	instances := make([]impl.InstanceSpec, len(distances))
	for i, dist := range distances {
		instances[i] = impl.InstanceSpec{Distance: dist, Height: 1 + float64(i)*0.25}
	}
	id, err := d.RegisterPatch(impl.PatchSpec{Name: name, Instances: instances})
	if err != nil {
		t.Fatalf("RegisterPatch(%q) failed: %v", name, err)
	}
	if id == "" {
		t.Fatalf("RegisterPatch(%q) returned an empty identifier", name)
	}
	return id
}

func tipLength(b impl.InstanceBend) float64 {
	return math.Hypot(b.Tip.X, b.Tip.Y)
}

func TestRegisterPatchBindsDefaults(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "meadow", 4, 3, 2, 1)

	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.ID != id || state.Name != "meadow" {
		t.Fatalf("patch identity = %+v", state)
	}
	if state.Instances != 4 {
		t.Fatalf("instances = %d, want 4", state.Instances)
	}
	if state.Budget != 4 {
		t.Fatalf("budget = %d, want 4", state.Budget)
	}
	if state.Stiffness != 1 {
		t.Fatalf("stiffness = %v, want 1", state.Stiffness)
	}
	if state.Seed != 1 {
		t.Fatalf("seed = %d, want 1", state.Seed)
	}
	if state.Level != 0 || state.LevelFrom != 0 || state.LevelTo != 0 || state.Fade != 0 {
		t.Fatalf("lod state = %+v", state)
	}
}

func TestRegisterPatchRejectsInvalidAndDuplicate(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})

	if _, err := d.RegisterPatch(impl.PatchSpec{Name: "  ", Instances: []impl.InstanceSpec{{Distance: 1, Height: 1}}}); !errors.Is(err, impl.ErrInvalidPatch) {
		t.Fatalf("blank name error = %v, want ErrInvalidPatch", err)
	}
	if _, err := d.RegisterPatch(impl.PatchSpec{Name: "empty"}); !errors.Is(err, impl.ErrInvalidPatch) {
		t.Fatalf("empty instances error = %v, want ErrInvalidPatch", err)
	}
	if _, err := d.RegisterPatch(impl.PatchSpec{Name: "negative", Instances: []impl.InstanceSpec{{Distance: -1, Height: 1}}}); !errors.Is(err, impl.ErrInvalidPatch) {
		t.Fatalf("negative distance error = %v, want ErrInvalidPatch", err)
	}

	mustPatch(t, d, "grove", 2, 4)
	if _, err := d.RegisterPatch(impl.PatchSpec{Name: "grove", Instances: []impl.InstanceSpec{{Distance: 1, Height: 1}}}); !errors.Is(err, impl.ErrDuplicatePatch) {
		t.Fatalf("duplicate error = %v, want ErrDuplicatePatch", err)
	}
	if _, err := d.Bend("patch-missing", windBase); !errors.Is(err, impl.ErrPatchNotFound) {
		t.Fatalf("missing patch error = %v, want ErrPatchNotFound", err)
	}
	if err := d.SetStiffness("patch-missing", 1); !errors.Is(err, impl.ErrPatchNotFound) {
		t.Fatalf("missing stiffness error = %v, want ErrPatchNotFound", err)
	}
}

func TestRegisterPatchEnforcesLimits(t *testing.T) {
	d := newDirector(impl.DirectorConfig{MaxPatches: 2, MaxInstancesPerPatch: 3})

	mustPatch(t, d, "north", 1, 2)
	mustPatch(t, d, "south", 3, 4)
	if _, err := d.RegisterPatch(impl.PatchSpec{Name: "east", Instances: []impl.InstanceSpec{{Distance: 1, Height: 1}}}); !errors.Is(err, impl.ErrPatchLimit) {
		t.Fatalf("third patch error = %v, want ErrPatchLimit", err)
	}
	if _, err := d.RegisterPatch(impl.PatchSpec{Name: "dense", Instances: []impl.InstanceSpec{
		{Distance: 1, Height: 1}, {Distance: 2, Height: 1}, {Distance: 3, Height: 1}, {Distance: 4, Height: 1},
	}}); !errors.Is(err, impl.ErrInstanceLimit) {
		t.Fatalf("dense patch error = %v, want ErrInstanceLimit", err)
	}
}

func TestSetWindTransitionsContinuously(t *testing.T) {
	d := newDirector(impl.DirectorConfig{WindBlend: 2 * time.Second})
	id := mustPatch(t, d, "ridge", 5, 4, 3)

	d.SetNow(windBase)
	if err := d.SetWind(impl.WindField{AngleDeg: 0, Strength: 0.4}); err != nil {
		t.Fatalf("initial SetWind failed: %v", err)
	}
	d.SetNow(windBase.Add(2 * time.Second))
	if err := d.SetWind(impl.WindField{AngleDeg: 90, Strength: 1}); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}

	startAt := windBase.Add(2 * time.Second)
	start, err := d.Bend(id, startAt)
	if err != nil {
		t.Fatalf("Bend at start failed: %v", err)
	}
	if math.Abs(start.Direction.X-1) > 1e-6 || math.Abs(start.Direction.Y) > 1e-6 {
		t.Fatalf("start direction = %+v, want (1,0)", start.Direction)
	}
	if start.Strength < 0.39 || start.Strength > 0.41 {
		t.Fatalf("start strength = %v, want 0.4", start.Strength)
	}

	mid, err := d.Bend(id, startAt.Add(time.Second))
	if err != nil {
		t.Fatalf("Bend midway failed: %v", err)
	}
	if mid.Direction.X <= 0.5 || mid.Direction.X >= 0.9 || mid.Direction.Y <= 0.5 || mid.Direction.Y >= 0.9 {
		t.Fatalf("midway direction = %+v, want both components between 0.5 and 0.9", mid.Direction)
	}
	if math.Abs(mid.Strength-0.7) > 0.05 {
		t.Fatalf("midway strength = %v, want about 0.7", mid.Strength)
	}
	if math.Abs(math.Hypot(mid.Direction.X, mid.Direction.Y)-1) > 1e-6 {
		t.Fatalf("midway direction is not unit length: %+v", mid.Direction)
	}

	end, err := d.Bend(id, startAt.Add(2*time.Second))
	if err != nil {
		t.Fatalf("Bend at end failed: %v", err)
	}
	if math.Abs(end.Direction.X) > 1e-6 || math.Abs(end.Direction.Y-1) > 1e-6 {
		t.Fatalf("end direction = %+v, want (0,1)", end.Direction)
	}
	if math.Abs(end.Strength-1) > 1e-6 {
		t.Fatalf("end strength = %v, want 1", end.Strength)
	}
}

func TestSetWindRejectsInvalidField(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})

	cases := []impl.WindField{
		{AngleDeg: 0, Strength: 1.5},
		{AngleDeg: 0, Strength: -0.1},
		{AngleDeg: math.NaN(), Strength: 0.5},
		{AngleDeg: 0, Strength: 0.5, GustAmp: 1.5},
		{AngleDeg: 0, Strength: 0.5, GustPeriod: -time.Second},
	}
	for i, field := range cases {
		if err := d.SetWind(field); !errors.Is(err, impl.ErrInvalidWind) {
			t.Fatalf("case %d error = %v, want ErrInvalidWind", i, err)
		}
	}
	if err := d.SetWind(impl.WindField{AngleDeg: 45, Strength: 0.5, GustAmp: 0.2, GustPeriod: time.Second}); err != nil {
		t.Fatalf("valid wind rejected: %v", err)
	}
}

func TestStiffnessScalesBending(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "shrubs", 1, 2, 3)
	if err := d.SetWind(impl.WindField{AngleDeg: 0, Strength: 1}); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	at := windBase.Add(300 * time.Millisecond)

	if err := d.SetStiffness(id, 0); err != nil {
		t.Fatalf("SetStiffness(0) failed: %v", err)
	}
	still, err := d.Bend(id, at)
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	for _, b := range still.Active {
		if tipLength(b) != 0 {
			t.Fatalf("stiffness 0 produced tip %+v", b.Tip)
		}
	}

	if err := d.SetStiffness(id, 1); err != nil {
		t.Fatalf("SetStiffness(1) failed: %v", err)
	}
	soft, err := d.Bend(id, at)
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	var softSum float64
	for _, b := range soft.Active {
		softSum += tipLength(b)
	}
	if softSum <= 0 {
		t.Fatalf("stiffness 1 produced no bending")
	}

	if err := d.SetStiffness(id, 2); err != nil {
		t.Fatalf("SetStiffness(2) failed: %v", err)
	}
	stiff, err := d.Bend(id, at)
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	var stiffSum float64
	for _, b := range stiff.Active {
		stiffSum += tipLength(b)
	}
	if stiffSum <= softSum {
		t.Fatalf("stiffness 2 bend %v not larger than stiffness 1 bend %v", stiffSum, softSum)
	}

	if err := d.SetStiffness(id, -1); !errors.Is(err, impl.ErrInvalidStiffness) {
		t.Fatalf("negative stiffness error = %v, want ErrInvalidStiffness", err)
	}
	if err := d.SetStiffness(id, math.NaN()); !errors.Is(err, impl.ErrInvalidStiffness) {
		t.Fatalf("NaN stiffness error = %v, want ErrInvalidStiffness", err)
	}
}

func TestPhaseSeedIsDeterministicPerPatch(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	one := mustPatch(t, d, "left", 1, 2, 3)
	two := mustPatch(t, d, "right", 1, 2, 3)
	at := windBase.Add(900 * time.Millisecond)

	if err := d.SetPhase(one, 42); err != nil {
		t.Fatalf("SetPhase(one) failed: %v", err)
	}
	if err := d.SetPhase(two, 42); err != nil {
		t.Fatalf("SetPhase(two) failed: %v", err)
	}
	first, err := d.Bend(one, at)
	if err != nil {
		t.Fatalf("Bend(one) failed: %v", err)
	}
	second, err := d.Bend(two, at)
	if err != nil {
		t.Fatalf("Bend(two) failed: %v", err)
	}
	if len(first.Active) != len(second.Active) {
		t.Fatalf("active counts differ: %d vs %d", len(first.Active), len(second.Active))
	}
	for i := range first.Active {
		if first.Active[i].Index != second.Active[i].Index {
			t.Fatalf("active ordering differs at %d", i)
		}
		if first.Active[i].Phase != second.Active[i].Phase {
			t.Fatalf("same seed produced phases %v and %v", first.Active[i].Phase, second.Active[i].Phase)
		}
		if first.Active[i].Phase < 0 || first.Active[i].Phase >= 1 {
			t.Fatalf("phase %v outside [0,1)", first.Active[i].Phase)
		}
	}

	if err := d.SetPhase(two, 43); err != nil {
		t.Fatalf("SetPhase(two) failed: %v", err)
	}
	third, err := d.Bend(two, at)
	if err != nil {
		t.Fatalf("Bend(two) failed: %v", err)
	}
	differed := false
	for i := range first.Active {
		if first.Active[i].Phase != third.Active[i].Phase {
			differed = true
		}
	}
	if !differed {
		t.Fatalf("different seeds produced identical phases")
	}
}

func TestBudgetKeepsNearestInstances(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "fence", 9, 1, 4, 2)

	if err := d.SetBudget(id, 2); err != nil {
		t.Fatalf("SetBudget failed: %v", err)
	}
	bend, err := d.Bend(id, windBase)
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	if len(bend.Active) != 2 {
		t.Fatalf("active count = %d, want 2", len(bend.Active))
	}
	if bend.Active[0].Index != 1 || bend.Active[1].Index != 3 {
		t.Fatalf("active indices = %d,%d, want 1,3", bend.Active[0].Index, bend.Active[1].Index)
	}

	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Active != 2 || state.Budget != 2 {
		t.Fatalf("query active/budget = %d/%d, want 2/2", state.Active, state.Budget)
	}

	tie := mustPatch(t, d, "ties", 5, 2, 2, 7)
	if err := d.SetBudget(tie, 1); err != nil {
		t.Fatalf("SetBudget failed: %v", err)
	}
	tied, err := d.Bend(tie, windBase)
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	if len(tied.Active) != 1 || tied.Active[0].Index != 1 {
		t.Fatalf("tie active = %+v, want index 1", tied.Active)
	}
}

func TestBudgetRejectsOutOfRange(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "orchard", 1, 2, 3, 4)

	if err := d.SetBudget(id, 0); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("budget 0 error = %v, want ErrInvalidBudget", err)
	}
	if err := d.SetBudget(id, 5); !errors.Is(err, impl.ErrInvalidBudget) {
		t.Fatalf("budget 5 error = %v, want ErrInvalidBudget", err)
	}
	if err := d.SetBudget(id, 3); err != nil {
		t.Fatalf("valid budget rejected: %v", err)
	}
}

func TestSetLodSparsifiesInstances(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "forest", 1, 2, 3, 4, 5, 6, 7, 8)

	full, err := d.Bend(id, windBase)
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	if len(full.Active) != 8 {
		t.Fatalf("level 0 active = %d, want 8", len(full.Active))
	}

	if err := d.SetLod(id, 3); err != nil {
		t.Fatalf("SetLod(3) failed: %v", err)
	}
	coarse, err := d.Bend(id, windBase)
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	if len(coarse.Active) == 0 || len(coarse.Active) >= 8 {
		t.Fatalf("level 3 active = %d, want between 1 and 7", len(coarse.Active))
	}
	for i := 1; i < len(coarse.Active); i++ {
		if coarse.Active[i-1].Index >= coarse.Active[i].Index {
			t.Fatalf("active indices not ascending: %+v", coarse.Active)
		}
	}

	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Level != 3 {
		t.Fatalf("level = %d, want 3", state.Level)
	}
	if err := d.SetLod(id, -1); !errors.Is(err, impl.ErrInvalidLod) {
		t.Fatalf("level -1 error = %v, want ErrInvalidLod", err)
	}
	if err := d.SetLod(id, 4); !errors.Is(err, impl.ErrInvalidLod) {
		t.Fatalf("level 4 error = %v, want ErrInvalidLod", err)
	}
}

func TestCrossfadeReportsProgressAndCompletes(t *testing.T) {
	d := newDirector(impl.DirectorConfig{MaxCrossfade: 5 * time.Second})
	id := mustPatch(t, d, "slope", 1, 2, 3, 4)

	d.SetNow(windBase)
	if err := d.Crossfade(id, 0, 2, 4*time.Second); err != nil {
		t.Fatalf("Crossfade failed: %v", err)
	}
	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Level != 0 || state.Fade != 0 {
		t.Fatalf("initial crossfade state = %+v", state)
	}

	d.SetNow(windBase.Add(2 * time.Second))
	mid, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if mid.Fade <= 0.4 || mid.Fade >= 0.6 {
		t.Fatalf("mid fade = %v, want about 0.5", mid.Fade)
	}
	if mid.Level != 0 {
		t.Fatalf("mid level = %d, want 0", mid.Level)
	}

	d.SetNow(windBase.Add(4 * time.Second))
	done, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if done.Level != 2 || done.Fade != 0 {
		t.Fatalf("completed crossfade state = %+v", done)
	}

	if err := d.Crossfade(id, 3, 1, time.Second); !errors.Is(err, impl.ErrInvalidCrossfade) {
		t.Fatalf("wrong source error = %v, want ErrInvalidCrossfade", err)
	}
	if err := d.Crossfade(id, 2, 2, time.Second); !errors.Is(err, impl.ErrInvalidCrossfade) {
		t.Fatalf("same level error = %v, want ErrInvalidCrossfade", err)
	}
	if err := d.Crossfade(id, 2, 9, time.Second); !errors.Is(err, impl.ErrInvalidCrossfade) {
		t.Fatalf("bad target error = %v, want ErrInvalidCrossfade", err)
	}
	if err := d.Crossfade(id, 2, 0, 0); !errors.Is(err, impl.ErrInvalidCrossfade) {
		t.Fatalf("zero duration error = %v, want ErrInvalidCrossfade", err)
	}
	if err := d.Crossfade(id, 2, 0, impl.DefaultMaxCrossfade+time.Second); !errors.Is(err, impl.ErrInvalidCrossfade) {
		t.Fatalf("long duration error = %v, want ErrInvalidCrossfade", err)
	}
}

func TestResetRestoresRegisteredParameters(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "patio", 1, 2, 3, 4)

	if err := d.SetStiffness(id, 3); err != nil {
		t.Fatalf("SetStiffness failed: %v", err)
	}
	if err := d.SetPhase(id, 9); err != nil {
		t.Fatalf("SetPhase failed: %v", err)
	}
	if err := d.SetLod(id, 2); err != nil {
		t.Fatalf("SetLod failed: %v", err)
	}
	if err := d.SetBudget(id, 1); err != nil {
		t.Fatalf("SetBudget failed: %v", err)
	}

	if err := d.Reset(id); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Stiffness != 1 || state.Seed != 1 {
		t.Fatalf("reset stiffness/seed = %v/%d, want 1/1", state.Stiffness, state.Seed)
	}
	if state.Level != 0 || state.LevelFrom != 0 || state.LevelTo != 0 || state.Fade != 0 {
		t.Fatalf("reset lod = %+v", state)
	}
	if state.Budget != 4 || state.Active != 4 {
		t.Fatalf("reset budget/active = %d/%d, want 4/4", state.Budget, state.Active)
	}
	if err := d.Reset("patch-missing"); !errors.Is(err, impl.ErrPatchNotFound) {
		t.Fatalf("missing reset error = %v, want ErrPatchNotFound", err)
	}
}

func TestSnapshotRestoresBendResult(t *testing.T) {
	d := newDirector(impl.DirectorConfig{WindBlend: time.Second})
	id := mustPatch(t, d, "valley", 1, 2, 3, 4, 5)

	d.SetNow(windBase)
	if err := d.SetWind(impl.WindField{AngleDeg: 45, Strength: 0.7, GustAmp: 0.2, GustPeriod: time.Second}); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	if err := d.SetStiffness(id, 2.5); err != nil {
		t.Fatalf("SetStiffness failed: %v", err)
	}
	if err := d.SetPhase(id, 77); err != nil {
		t.Fatalf("SetPhase failed: %v", err)
	}
	if err := d.SetLod(id, 1); err != nil {
		t.Fatalf("SetLod failed: %v", err)
	}
	if err := d.SetBudget(id, 3); err != nil {
		t.Fatalf("SetBudget failed: %v", err)
	}

	d.SetNow(windBase.Add(3 * time.Second))
	want, err := d.Bend(id, windBase.Add(3*time.Second))
	if err != nil {
		t.Fatalf("Bend failed: %v", err)
	}
	payload, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	if err := d.SetWind(impl.WindField{AngleDeg: 200, Strength: 0.1}); err != nil {
		t.Fatalf("SetWind failed: %v", err)
	}
	if err := d.SetStiffness(id, 0.2); err != nil {
		t.Fatalf("SetStiffness failed: %v", err)
	}
	if err := d.SetBudget(id, 1); err != nil {
		t.Fatalf("SetBudget failed: %v", err)
	}
	if err := d.SetLod(id, 3); err != nil {
		t.Fatalf("SetLod failed: %v", err)
	}

	if err := d.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	d.SetNow(windBase.Add(3 * time.Second))
	got, err := d.Bend(id, windBase.Add(3*time.Second))
	if err != nil {
		t.Fatalf("Bend after restore failed: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("bend after restore = %+v, want %+v", got, want)
	}

	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Stiffness != 2.5 || state.Budget != 3 || state.Level != 1 || state.Seed != 77 {
		t.Fatalf("restored state = %+v", state)
	}
}

func TestRestoreRejectsMalformedPayloadAtomically(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "garden", 1, 2)
	if err := d.SetStiffness(id, 1.5); err != nil {
		t.Fatalf("SetStiffness failed: %v", err)
	}

	for _, payload := range [][]byte{nil, []byte("{"), []byte(`{"version":99}`), []byte("not-json")} {
		if err := d.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error = %v, want ErrBadSnapshot", payload, err)
		}
	}
	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("Query after failed restore: %v", err)
	}
	if state.Stiffness != 1.5 || state.Instances != 2 {
		t.Fatalf("state damaged by failed restore: %+v", state)
	}
}

func TestConcurrentMutationAndBending(t *testing.T) {
	d := newDirector(impl.DirectorConfig{})
	id := mustPatch(t, d, "crowd", 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16)

	var wg sync.WaitGroup
	failures := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				if err := d.SetStiffness(id, float64(n%4)); err != nil {
					failures <- err
					return
				}
				if err := d.SetBudget(id, 1+n%5); err != nil {
					failures <- err
				}
				if _, err := d.Query(id); err != nil {
					failures <- err
				}
				return
			}
			bend, err := d.Bend(id, windBase.Add(time.Duration(n)*100*time.Millisecond))
			if err != nil {
				failures <- err
				return
			}
			for j := 1; j < len(bend.Active); j++ {
				if bend.Active[j-1].Index >= bend.Active[j].Index {
					failures <- errors.New("bend active indices not ascending")
					return
				}
			}
			if len(bend.Active) > 5 {
				failures <- errors.New("bend ignored budget")
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent operation failed: %v", err)
	}

	state, err := d.Query(id)
	if err != nil {
		t.Fatalf("final Query failed: %v", err)
	}
	bend, err := d.Bend(id, windBase.Add(time.Second))
	if err != nil {
		t.Fatalf("final Bend failed: %v", err)
	}
	if len(bend.Active) != state.Budget {
		t.Fatalf("final active = %d, want budget %d", len(bend.Active), state.Budget)
	}
}
