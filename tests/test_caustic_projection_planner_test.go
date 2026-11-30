package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch53-go-game-render-05"
)

func newPlanner(cfg impl.PlannerLimits) *impl.CausticProjectionPlanner {
	return impl.NewCausticProjectionPlanner(cfg)
}

func waterMedium() impl.Medium {
	return impl.Medium{Kind: "water", Thickness: 2.5, IOR: 1.33, Absorb: 0.1}
}

func projectorSpec(id string) impl.ProjectorSpec {
	return impl.ProjectorSpec{
		ID:         id,
		LightDir:   impl.Vec3{X: 0, Y: -1, Z: 0},
		WaterPhase: 0,
		Intensity:  1,
		MediumID:   "water",
	}
}

func receiverSpec(id string) impl.ReceiverSpec {
	return impl.ReceiverSpec{ID: id, Material: "stone", Normal: impl.Vec3{X: 0, Y: 1, Z: 0}}
}

func builtPlanner(t *testing.T) *impl.CausticProjectionPlanner {
	t.Helper()
	p := newPlanner(impl.PlannerLimits{})
	if err := p.SetMedium("water", waterMedium()); err != nil {
		t.Fatalf("SetMedium failed: %v", err)
	}
	if err := p.RegisterProjector(projectorSpec("sun-1")); err != nil {
		t.Fatalf("RegisterProjector failed: %v", err)
	}
	if err := p.RegisterReceiver(receiverSpec("floor")); err != nil {
		t.Fatalf("RegisterReceiver failed: %v", err)
	}
	if err := p.BindReceiver("sun-1", "floor"); err != nil {
		t.Fatalf("BindReceiver failed: %v", err)
	}
	if _, err := p.BuildCaustic("sun-1"); err != nil {
		t.Fatalf("BuildCaustic failed: %v", err)
	}
	return p
}

func TestNewPlannerAppliesDefaultLimits(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	lim := p.Limits()
	if lim.MaxProjectors != impl.DefaultMaxProjectors || lim.MaxPages != impl.DefaultMaxPages {
		t.Fatalf("limits = %+v, want %d projectors and %d pages", lim, impl.DefaultMaxProjectors, impl.DefaultMaxPages)
	}
	if lim.PageResolution != impl.DefaultPageResolution || lim.MaxReceivers != impl.DefaultMaxReceivers {
		t.Fatalf("limits = %+v, want resolution %d and %d receivers", lim, impl.DefaultPageResolution, impl.DefaultMaxReceivers)
	}
	if lim.MaxGenerationsPerFrame != impl.DefaultMaxGenerationsPerFrame {
		t.Fatalf("generation budget = %d, want %d", lim.MaxGenerationsPerFrame, impl.DefaultMaxGenerationsPerFrame)
	}

	b := p.Budget()
	if b.Projectors != 0 || b.PagesUsed != 0 || b.Receivers != 0 || b.Generations != 0 {
		t.Fatalf("fresh budget = %+v, want all zero", b)
	}
}

func TestSetMediumValidates(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	if err := p.SetMedium("", waterMedium()); !errors.Is(err, impl.ErrInvalidMedium) {
		t.Fatalf("empty medium id error = %v, want ErrInvalidMedium", err)
	}
	negative := waterMedium()
	negative.Thickness = -1
	if err := p.SetMedium("water", negative); !errors.Is(err, impl.ErrInvalidMedium) {
		t.Fatalf("negative thickness error = %v, want ErrInvalidMedium", err)
	}
	lowIOR := waterMedium()
	lowIOR.IOR = 0.9
	if err := p.SetMedium("water", lowIOR); !errors.Is(err, impl.ErrInvalidMedium) {
		t.Fatalf("low IOR error = %v, want ErrInvalidMedium", err)
	}

	if err := p.SetMedium("water", waterMedium()); err != nil {
		t.Fatalf("valid medium rejected: %v", err)
	}
	m, ok := p.MediumFor("water")
	if !ok || m.Thickness != 2.5 || m.IOR != 1.33 {
		t.Fatalf("stored medium = %+v ok=%v, want water with thickness 2.5", m, ok)
	}
}

func TestRegisterProjectorValidates(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	bad := []impl.ProjectorSpec{
		{ID: "", LightDir: impl.Vec3{X: 0, Y: -1, Z: 0}, Intensity: 1},
		{ID: "p1", LightDir: impl.Vec3{}, Intensity: 1},
		{ID: "p2", LightDir: impl.Vec3{X: 0, Y: -1, Z: 0}, Intensity: -1},
		{ID: "p3", LightDir: impl.Vec3{X: 0, Y: -1, Z: 0}, Intensity: impl.MaxIntensity + 1},
		{ID: "p4", LightDir: impl.Vec3{X: 0, Y: -1, Z: 0}, Intensity: 1, WaterPhase: 1.5},
	}
	for _, spec := range bad {
		if err := p.RegisterProjector(spec); !errors.Is(err, impl.ErrInvalidProjector) {
			t.Fatalf("RegisterProjector(%+v) error = %v, want ErrInvalidProjector", spec, err)
		}
	}
}

func TestRegisterProjectorRejectsDuplicateAndCap(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})
	if err := p.RegisterProjector(projectorSpec("sun-1")); err != nil {
		t.Fatalf("first registration failed: %v", err)
	}
	if err := p.RegisterProjector(projectorSpec("sun-1")); !errors.Is(err, impl.ErrDuplicateProjector) {
		t.Fatalf("duplicate projector error = %v, want ErrDuplicateProjector", err)
	}

	capped := newPlanner(impl.PlannerLimits{MaxProjectors: 1})
	if err := capped.RegisterProjector(projectorSpec("sun-1")); err != nil {
		t.Fatalf("first capped registration failed: %v", err)
	}
	if err := capped.RegisterProjector(projectorSpec("sun-2")); !errors.Is(err, impl.ErrProjectorCap) {
		t.Fatalf("second projector error = %v, want ErrProjectorCap", err)
	}
}

func TestRegisterReceiverValidates(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})

	if err := p.RegisterReceiver(impl.ReceiverSpec{ID: "", Normal: impl.Vec3{X: 0, Y: 1, Z: 0}}); !errors.Is(err, impl.ErrInvalidReceiver) {
		t.Fatalf("empty receiver id error = %v, want ErrInvalidReceiver", err)
	}
	if err := p.RegisterReceiver(impl.ReceiverSpec{ID: "floor", Normal: impl.Vec3{}}); !errors.Is(err, impl.ErrInvalidReceiver) {
		t.Fatalf("zero normal error = %v, want ErrInvalidReceiver", err)
	}
	if err := p.RegisterReceiver(receiverSpec("floor")); err != nil {
		t.Fatalf("valid receiver rejected: %v", err)
	}
	if err := p.RegisterReceiver(receiverSpec("floor")); !errors.Is(err, impl.ErrDuplicateReceiver) {
		t.Fatalf("duplicate receiver error = %v, want ErrDuplicateReceiver", err)
	}
}

func TestBindReceiverValidates(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})
	if err := p.RegisterProjector(projectorSpec("sun-1")); err != nil {
		t.Fatalf("RegisterProjector failed: %v", err)
	}
	if err := p.RegisterReceiver(receiverSpec("floor")); err != nil {
		t.Fatalf("RegisterReceiver failed: %v", err)
	}

	if err := p.BindReceiver("ghost", "floor"); !errors.Is(err, impl.ErrUnknownProjector) {
		t.Fatalf("unknown projector error = %v, want ErrUnknownProjector", err)
	}
	if err := p.BindReceiver("sun-1", "ghost"); !errors.Is(err, impl.ErrUnknownReceiver) {
		t.Fatalf("unknown receiver error = %v, want ErrUnknownReceiver", err)
	}
	if err := p.BindReceiver("sun-1", "floor"); err != nil {
		t.Fatalf("valid binding failed: %v", err)
	}

	ids, err := p.Bindings("sun-1")
	if err != nil {
		t.Fatalf("Bindings failed: %v", err)
	}
	if len(ids) != 1 || ids[0] != "floor" {
		t.Fatalf("bindings = %v, want [floor]", ids)
	}
	if _, err := p.Bindings("ghost"); !errors.Is(err, impl.ErrUnknownProjector) {
		t.Fatalf("Bindings unknown error = %v, want ErrUnknownProjector", err)
	}
}

func TestBindReceiverEnforcesCap(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{MaxReceivers: 1})
	if err := p.RegisterProjector(projectorSpec("sun-1")); err != nil {
		t.Fatalf("RegisterProjector failed: %v", err)
	}
	if err := p.RegisterReceiver(receiverSpec("floor")); err != nil {
		t.Fatalf("RegisterReceiver failed: %v", err)
	}
	if err := p.RegisterReceiver(receiverSpec("wall")); err != nil {
		t.Fatalf("RegisterReceiver failed: %v", err)
	}

	if err := p.BindReceiver("sun-1", "floor"); err != nil {
		t.Fatalf("first binding failed: %v", err)
	}
	if err := p.BindReceiver("sun-1", "wall"); !errors.Is(err, impl.ErrReceiverCap) {
		t.Fatalf("second binding error = %v, want ErrReceiverCap", err)
	}
}

func TestBuildCausticRequiresMedium(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})
	if err := p.RegisterProjector(projectorSpec("sun-1")); err != nil {
		t.Fatalf("RegisterProjector failed: %v", err)
	}
	if err := p.RegisterReceiver(receiverSpec("floor")); err != nil {
		t.Fatalf("RegisterReceiver failed: %v", err)
	}
	if err := p.BindReceiver("sun-1", "floor"); err != nil {
		t.Fatalf("BindReceiver failed: %v", err)
	}

	if _, err := p.BuildCaustic("sun-1"); !errors.Is(err, impl.ErrMissingMedium) {
		t.Fatalf("build without medium error = %v, want ErrMissingMedium", err)
	}
}

func TestBuildCausticRequiresReceiver(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{})
	if err := p.SetMedium("water", waterMedium()); err != nil {
		t.Fatalf("SetMedium failed: %v", err)
	}
	if err := p.RegisterProjector(projectorSpec("sun-1")); err != nil {
		t.Fatalf("RegisterProjector failed: %v", err)
	}

	if _, err := p.BuildCaustic("sun-1"); !errors.Is(err, impl.ErrNoReceiver) {
		t.Fatalf("build without receiver error = %v, want ErrNoReceiver", err)
	}
}

func TestBuildCausticAllocatesPage(t *testing.T) {
	p := builtPlanner(t)
	lim := p.Limits()

	page, ok := p.AtlasPage("sun-1")
	if !ok {
		t.Fatalf("atlas page missing")
	}
	if page.Index != 0 || page.Generation != 1 || page.Dirty {
		t.Fatalf("page = %+v, want index 0, generation 1, clean", page)
	}
	if page.Resolution != lim.PageResolution || page.Receivers != 1 {
		t.Fatalf("page = %+v, want resolution %d with 1 receiver", page, lim.PageResolution)
	}

	b := p.Budget()
	if b.PagesUsed != 1 || b.Generations != 1 || b.Projectors != 1 || b.Receivers != 1 {
		t.Fatalf("budget = %+v, want one page, one generation, one projector and one receiver", b)
	}
}

func TestBuildCausticEnforcesAtlasPages(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{MaxPages: 1})
	if err := p.SetMedium("water", waterMedium()); err != nil {
		t.Fatalf("SetMedium failed: %v", err)
	}
	for _, id := range []string{"sun-1", "sun-2"} {
		if err := p.RegisterProjector(projectorSpec(id)); err != nil {
			t.Fatalf("RegisterProjector(%s) failed: %v", id, err)
		}
		if err := p.RegisterReceiver(receiverSpec("floor-" + id)); err != nil {
			t.Fatalf("RegisterReceiver failed: %v", err)
		}
		if err := p.BindReceiver(id, "floor-"+id); err != nil {
			t.Fatalf("BindReceiver failed: %v", err)
		}
	}

	if _, err := p.BuildCaustic("sun-1"); err != nil {
		t.Fatalf("first build failed: %v", err)
	}
	if _, err := p.BuildCaustic("sun-2"); !errors.Is(err, impl.ErrAtlasFull) {
		t.Fatalf("second build error = %v, want ErrAtlasFull", err)
	}
	if page, ok := p.AtlasPage("sun-1"); !ok || page.Index != 0 {
		t.Fatalf("first page = %+v ok=%v, want index 0", page, ok)
	}
}

func TestBuildCausticRespectsGenerationBudget(t *testing.T) {
	p := newPlanner(impl.PlannerLimits{MaxGenerationsPerFrame: 1})
	if err := p.SetMedium("water", waterMedium()); err != nil {
		t.Fatalf("SetMedium failed: %v", err)
	}
	for _, id := range []string{"sun-1", "sun-2"} {
		if err := p.RegisterProjector(projectorSpec(id)); err != nil {
			t.Fatalf("RegisterProjector(%s) failed: %v", id, err)
		}
		if err := p.RegisterReceiver(receiverSpec("floor-" + id)); err != nil {
			t.Fatalf("RegisterReceiver failed: %v", err)
		}
		if err := p.BindReceiver(id, "floor-"+id); err != nil {
			t.Fatalf("BindReceiver failed: %v", err)
		}
	}

	if _, err := p.BuildCaustic("sun-1"); err != nil {
		t.Fatalf("first build failed: %v", err)
	}
	if _, err := p.BuildCaustic("sun-2"); !errors.Is(err, impl.ErrGenerationBudget) {
		t.Fatalf("second build error = %v, want ErrGenerationBudget", err)
	}

	p.BeginFrame()
	page, err := p.BuildCaustic("sun-2")
	if err != nil {
		t.Fatalf("build after new frame failed: %v", err)
	}
	if page.Index != 1 || page.Generation != 1 {
		t.Fatalf("second page = %+v, want index 1 generation 1", page)
	}
}

func TestSetIntensityValidates(t *testing.T) {
	p := builtPlanner(t)

	for _, value := range []float64{-0.1, impl.MaxIntensity + 0.1, math.NaN()} {
		if err := p.SetIntensity("sun-1", value); !errors.Is(err, impl.ErrInvalidIntensity) {
			t.Fatalf("SetIntensity(%v) error = %v, want ErrInvalidIntensity", value, err)
		}
	}
	if err := p.SetIntensity("sun-1", 1.5); err != nil {
		t.Fatalf("valid intensity rejected: %v", err)
	}
	proj, ok := p.Query("sun-1")
	if !ok || proj.Intensity != 1.5 {
		t.Fatalf("projector intensity = %v ok=%v, want 1.5", proj.Intensity, ok)
	}
	if err := p.SetIntensity("ghost", 1); !errors.Is(err, impl.ErrUnknownProjector) {
		t.Fatalf("unknown projector error = %v, want ErrUnknownProjector", err)
	}
}

func TestAnimateValidatesPhaseAndSamples(t *testing.T) {
	p := builtPlanner(t)

	for _, phase := range []float64{-0.1, 1.1, math.NaN()} {
		if err := p.Animate("sun-1", phase); !errors.Is(err, impl.ErrInvalidPhase) {
			t.Fatalf("Animate(%v) error = %v, want ErrInvalidPhase", phase, err)
		}
	}
	if err := p.Animate("sun-1", 0.75); err != nil {
		t.Fatalf("valid phase rejected: %v", err)
	}
	proj, ok := p.Query("sun-1")
	if !ok || proj.Phase != 0.75 || proj.Page != 0 {
		t.Fatalf("projector = %+v ok=%v, want phase 0.75 on page 0", proj, ok)
	}

	c, err := p.Sample("sun-1", impl.Vec3{X: 1, Y: 0, Z: 1})
	if err != nil {
		t.Fatalf("Sample failed: %v", err)
	}
	if !(c.Intensity > 0) || c.Page != 0 {
		t.Fatalf("caustic = %+v, want positive intensity on page 0", c)
	}
	for _, channel := range c.RGB {
		if channel < 0 {
			t.Fatalf("caustic channel = %v, want non-negative", channel)
		}
	}
}

func TestSnapshotRestorePreservesState(t *testing.T) {
	p := builtPlanner(t)
	if err := p.Animate("sun-1", 0.75); err != nil {
		t.Fatalf("Animate failed: %v", err)
	}

	snap, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}

	restored := newPlanner(impl.PlannerLimits{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	m, ok := restored.MediumFor("water")
	if !ok || m.Thickness != 2.5 {
		t.Fatalf("restored medium = %+v ok=%v, want water", m, ok)
	}
	proj, ok := restored.Query("sun-1")
	if !ok || proj.Phase != 0.75 || proj.Page != 0 || proj.Generation != 1 {
		t.Fatalf("restored projector = %+v ok=%v, want phase 0.75 page 0", proj, ok)
	}
	ids, err := restored.Bindings("sun-1")
	if err != nil || len(ids) != 1 || ids[0] != "floor" {
		t.Fatalf("restored bindings = %v err=%v, want [floor]", ids, err)
	}
	if page, ok := restored.AtlasPage("sun-1"); !ok || page.Index != 0 || page.ProjectorID != "sun-1" {
		t.Fatalf("restored page = %+v ok=%v, want page 0 of sun-1", page, ok)
	}
	if c, err := restored.Sample("sun-1", impl.Vec3{}); err != nil || !(c.Intensity > 0) {
		t.Fatalf("restored sample = %+v err=%v, want positive intensity", c, err)
	}

	if err := restored.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Query("sun-1"); !ok {
		t.Fatalf("projector lost after failed restore")
	}
}
