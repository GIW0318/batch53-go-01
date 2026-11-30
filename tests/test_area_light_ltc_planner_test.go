package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch53-go-game-render-02"
)

func unitScale() impl.Vec3 {
	return impl.Vec3{X: 1, Y: 1, Z: 1}
}

func rectSpec(id string, radius, energy float64) impl.LightSpec {
	return impl.LightSpec{
		ID:       id,
		Shape:    impl.ShapeRect,
		Position: impl.Vec3{X: 0, Y: 0, Z: 2},
		Scale:    unitScale(),
		Energy:   energy,
		Radius:   radius,
	}
}

func registerLight(t *testing.T, p *impl.AreaLightLtcPlanner, spec impl.LightSpec) {
	t.Helper()
	if _, err := p.RegisterLight(spec); err != nil {
		t.Fatalf("RegisterLight(%s) failed: %v", spec.ID, err)
	}
}

func bakedRectPlanner(t *testing.T) *impl.AreaLightLtcPlanner {
	t.Helper()
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})
	registerLight(t, p, rectSpec("L-1", 5, 2))
	if _, err := p.BakeLtc(impl.ShapeRect, 0); err != nil {
		t.Fatalf("BakeLtc failed: %v", err)
	}
	if err := p.AssignToObject("obj-1", "L-1"); err != nil {
		t.Fatalf("AssignToObject failed: %v", err)
	}
	return p
}

func TestNewPlannerAppliesDefaultLimits(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})

	lim := p.Limits()
	if lim.MaxLights != impl.DefaultMaxLights || lim.MaxPerObject != impl.DefaultMaxPerObject {
		t.Fatalf("limits = %+v, want %d lights and %d per object", lim, impl.DefaultMaxLights, impl.DefaultMaxPerObject)
	}
	if lim.MaxTableSize != impl.DefaultMaxTableSize || lim.MaxSpecularSamples != impl.DefaultMaxSpecularSamples {
		t.Fatalf("table limits = %+v, want %d entries and %d samples", lim, impl.DefaultMaxTableSize, impl.DefaultMaxSpecularSamples)
	}
	if lim.MaxEvaluations != impl.DefaultMaxEvaluations {
		t.Fatalf("max evaluations = %d, want %d", lim.MaxEvaluations, impl.DefaultMaxEvaluations)
	}

	b := p.Budget()
	if b.Lights != 0 || b.Tables != 0 || b.Evaluations != 0 || b.SpecularSamples != 0 {
		t.Fatalf("fresh budget = %+v, want all zero", b)
	}
}

func TestRegisterLightRejectsInvalidSpec(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})

	if _, err := p.RegisterLight(impl.LightSpec{ID: "", Shape: impl.ShapeRect, Scale: unitScale(), Energy: 1}); !errors.Is(err, impl.ErrInvalidLight) {
		t.Fatalf("empty id error = %v, want ErrInvalidLight", err)
	}
	if _, err := p.RegisterLight(impl.LightSpec{ID: "L-x", Shape: impl.LightShape(9), Scale: unitScale(), Energy: 1}); !errors.Is(err, impl.ErrInvalidLight) {
		t.Fatalf("unknown shape error = %v, want ErrInvalidLight", err)
	}
	if _, err := p.RegisterLight(impl.LightSpec{ID: "L-y", Shape: impl.ShapeDisk, Scale: unitScale(), Energy: 0}); !errors.Is(err, impl.ErrInvalidLight) {
		t.Fatalf("zero energy error = %v, want ErrInvalidLight", err)
	}
	if _, err := p.RegisterLight(impl.LightSpec{ID: "L-z", Shape: impl.ShapeSegment, Scale: impl.Vec3{X: 0, Y: 1, Z: 1}, Energy: 1}); !errors.Is(err, impl.ErrInvalidScale) {
		t.Fatalf("zero scale error = %v, want ErrInvalidScale", err)
	}
	if _, err := p.RegisterLight(impl.LightSpec{ID: "L-w", Shape: impl.ShapeDisk, Scale: impl.Vec3{X: 1, Y: -1, Z: 1}, Energy: 1}); !errors.Is(err, impl.ErrInvalidScale) {
		t.Fatalf("negative scale error = %v, want ErrInvalidScale", err)
	}
}

func TestRegisterLightRejectsDuplicateID(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})
	registerLight(t, p, rectSpec("L-1", 5, 1))

	if _, err := p.RegisterLight(rectSpec("L-1", 5, 1)); !errors.Is(err, impl.ErrDuplicateLight) {
		t.Fatalf("duplicate registration error = %v, want ErrDuplicateLight", err)
	}
}

func TestRegisterLightEnforcesLightCap(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{MaxLights: 2})
	registerLight(t, p, rectSpec("L-1", 5, 1))
	registerLight(t, p, rectSpec("L-2", 5, 1))

	if _, err := p.RegisterLight(rectSpec("L-3", 5, 1)); !errors.Is(err, impl.ErrLightCap) {
		t.Fatalf("third registration error = %v, want ErrLightCap", err)
	}
	if b := p.Budget(); b.Lights != 2 {
		t.Fatalf("registered lights = %d, want 2", b.Lights)
	}
}

func TestBucketForMapsRoughness(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})

	cases := []struct {
		roughness float64
		want      int
	}{
		{0, 0},
		{0.25, 1},
		{0.5, 2},
		{0.75, 3},
		{1, 3},
	}
	for _, c := range cases {
		got, err := p.BucketFor(c.roughness)
		if err != nil {
			t.Fatalf("BucketFor(%v) failed: %v", c.roughness, err)
		}
		if got != c.want {
			t.Fatalf("BucketFor(%v) = %d, want %d", c.roughness, got, c.want)
		}
	}

	for _, bad := range []float64{-0.01, 1.01, math.NaN()} {
		if _, err := p.BucketFor(bad); !errors.Is(err, impl.ErrInvalidRoughness) {
			t.Fatalf("BucketFor(%v) error = %v, want ErrInvalidRoughness", bad, err)
		}
	}
}

func TestBakeLtcRejectsInvalidArguments(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})

	if _, err := p.BakeLtc(impl.ShapeRect, -1); !errors.Is(err, impl.ErrInvalidRoughness) {
		t.Fatalf("bucket -1 error = %v, want ErrInvalidRoughness", err)
	}
	if _, err := p.BakeLtc(impl.ShapeRect, impl.RoughnessBuckets); !errors.Is(err, impl.ErrInvalidRoughness) {
		t.Fatalf("bucket %d error = %v, want ErrInvalidRoughness", impl.RoughnessBuckets, err)
	}
	if _, err := p.BakeLtc(impl.LightShape(9), 0); !errors.Is(err, impl.ErrInvalidLight) {
		t.Fatalf("unknown shape error = %v, want ErrInvalidLight", err)
	}
}

func TestBakeLtcCreatesReadyTable(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})

	tb, err := p.BakeLtc(impl.ShapeRect, 0)
	if err != nil {
		t.Fatalf("BakeLtc failed: %v", err)
	}
	if !tb.Ready || tb.Generation != 1 {
		t.Fatalf("table = %+v, want ready generation 1", tb)
	}
	if tb.Size <= 0 || tb.Size > p.Limits().MaxTableSize {
		t.Fatalf("table size = %d, want between 1 and %d", tb.Size, p.Limits().MaxTableSize)
	}

	again, err := p.BakeLtc(impl.ShapeRect, 0)
	if err != nil {
		t.Fatalf("second BakeLtc failed: %v", err)
	}
	if again.Generation != tb.Generation {
		t.Fatalf("second bake generation = %d, want %d", again.Generation, tb.Generation)
	}

	stored, ok := p.TableFor(impl.ShapeRect, 0)
	if !ok || !stored.Ready || stored.Generation != 1 {
		t.Fatalf("stored table = %+v ok=%v, want ready generation 1", stored, ok)
	}
	if b := p.Budget(); b.Tables != 1 {
		t.Fatalf("table count = %d, want 1", b.Tables)
	}
}

func TestAssignToObjectValidatesInputs(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})
	registerLight(t, p, rectSpec("L-1", 5, 1))

	if err := p.AssignToObject("", "L-1"); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("empty object error = %v, want ErrInvalidObject", err)
	}
	if err := p.AssignToObject("obj-1", "ghost"); !errors.Is(err, impl.ErrUnknownLight) {
		t.Fatalf("unknown light error = %v, want ErrUnknownLight", err)
	}
	if err := p.AssignToObject("obj-1", "L-1"); err != nil {
		t.Fatalf("valid assignment failed: %v", err)
	}

	ids, err := p.LightsFor("obj-1")
	if err != nil {
		t.Fatalf("LightsFor failed: %v", err)
	}
	if len(ids) != 1 || ids[0] != "L-1" {
		t.Fatalf("object lights = %v, want [L-1]", ids)
	}
	if _, err := p.LightsFor(""); !errors.Is(err, impl.ErrInvalidObject) {
		t.Fatalf("LightsFor empty object error = %v, want ErrInvalidObject", err)
	}
}

func TestAssignToObjectEnforcesPerObjectCap(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{MaxPerObject: 1})
	registerLight(t, p, rectSpec("L-1", 5, 1))
	registerLight(t, p, rectSpec("L-2", 5, 1))

	if err := p.AssignToObject("obj-1", "L-1"); err != nil {
		t.Fatalf("first assignment failed: %v", err)
	}
	if err := p.AssignToObject("obj-1", "L-2"); !errors.Is(err, impl.ErrObjectCap) {
		t.Fatalf("second assignment error = %v, want ErrObjectCap", err)
	}
}

func TestLightsForOrdersByReachThenEnergy(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})
	registerLight(t, p, rectSpec("L-a", 10, 1))
	registerLight(t, p, rectSpec("L-b", 5, 1))
	registerLight(t, p, rectSpec("L-c", 10, 2))
	registerLight(t, p, rectSpec("L-d", 10, 2))

	for _, id := range []string{"L-b", "L-d", "L-a", "L-c"} {
		if err := p.AssignToObject("obj-1", id); err != nil {
			t.Fatalf("AssignToObject(%s) failed: %v", id, err)
		}
	}

	ids, err := p.LightsFor("obj-1")
	if err != nil {
		t.Fatalf("LightsFor failed: %v", err)
	}
	want := []string{"L-c", "L-d", "L-a", "L-b"}
	if len(ids) != len(want) {
		t.Fatalf("object lights = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("object lights = %v, want %v", ids, want)
		}
	}
}

func TestEvaluateDiffuseRequiresAssignedLights(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})

	if _, err := p.EvaluateDiffuse("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1}); !errors.Is(err, impl.ErrNoLights) {
		t.Fatalf("diffuse without lights error = %v, want ErrNoLights", err)
	}

	registerLight(t, p, rectSpec("L-1", 5, 2))
	if err := p.AssignToObject("obj-1", "L-1"); err != nil {
		t.Fatalf("AssignToObject failed: %v", err)
	}
	sh, err := p.EvaluateDiffuse("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1})
	if err != nil {
		t.Fatalf("EvaluateDiffuse failed: %v", err)
	}
	if !(sh.Diffuse > 0) || math.IsNaN(sh.Diffuse) || math.IsInf(sh.Diffuse, 0) {
		t.Fatalf("diffuse = %v, want a positive finite value", sh.Diffuse)
	}
}

func TestSetShapeInvalidatesTables(t *testing.T) {
	p := bakedRectPlanner(t)

	point := impl.Vec3{}
	normal := impl.Vec3{X: 0, Y: 0, Z: 1}
	view := impl.Vec3{X: 0, Y: 0, Z: 1}
	if _, err := p.EvaluateSpecular("obj-1", point, normal, view, 0.1); err != nil {
		t.Fatalf("specular before shape change failed: %v", err)
	}

	updated := rectSpec("L-1", 5, 2)
	updated.Scale = impl.Vec3{X: 2, Y: 2, Z: 2}
	if err := p.SetShape("L-1", updated); err != nil {
		t.Fatalf("SetShape failed: %v", err)
	}

	tb, ok := p.TableFor(impl.ShapeRect, 0)
	if !ok {
		t.Fatalf("rect table missing after shape change")
	}
	if tb.Ready {
		t.Fatalf("table still ready after scale change")
	}
	if tb.Generation != 2 {
		t.Fatalf("table generation = %d, want 2", tb.Generation)
	}
	if _, err := p.EvaluateSpecular("obj-1", point, normal, view, 0.1); !errors.Is(err, impl.ErrMissingTable) {
		t.Fatalf("specular with stale table error = %v, want ErrMissingTable", err)
	}

	revived, err := p.BakeLtc(impl.ShapeRect, 0)
	if err != nil {
		t.Fatalf("rebake failed: %v", err)
	}
	if !revived.Ready || revived.Generation != 2 {
		t.Fatalf("revived table = %+v, want ready generation 2", revived)
	}
	if _, err := p.EvaluateSpecular("obj-1", point, normal, view, 0.1); err != nil {
		t.Fatalf("specular after rebake failed: %v", err)
	}

	if err := p.SetShape("ghost", updated); !errors.Is(err, impl.ErrUnknownLight) {
		t.Fatalf("SetShape unknown error = %v, want ErrUnknownLight", err)
	}
}

func TestEvaluateSpecularRespectsSampleCap(t *testing.T) {
	p := bakedRectPlanner(t)
	lim := p.Limits()

	sh, err := p.EvaluateSpecular("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1}, impl.Vec3{X: 0, Y: 0, Z: 1}, 0.05)
	if err != nil {
		t.Fatalf("EvaluateSpecular failed: %v", err)
	}
	if sh.Samples < 1 || sh.Samples > lim.MaxSpecularSamples {
		t.Fatalf("specular samples = %d, want between 1 and %d", sh.Samples, lim.MaxSpecularSamples)
	}
	if !(sh.Specular > 0) {
		t.Fatalf("specular energy = %v, want a compensated positive value", sh.Specular)
	}

	if _, err := p.EvaluateSpecular("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1}, impl.Vec3{X: 0, Y: 0, Z: 1}, 1.5); !errors.Is(err, impl.ErrInvalidRoughness) {
		t.Fatalf("invalid roughness error = %v, want ErrInvalidRoughness", err)
	}
	if _, err := p.EvaluateSpecular("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1}, impl.Vec3{X: 0, Y: 0, Z: 1}, 0.9); !errors.Is(err, impl.ErrMissingTable) {
		t.Fatalf("missing bucket table error = %v, want ErrMissingTable", err)
	}
}

func TestEvaluationBudgetIsPerFrame(t *testing.T) {
	p := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{MaxEvaluations: 2})
	registerLight(t, p, rectSpec("L-1", 5, 2))
	if err := p.AssignToObject("obj-1", "L-1"); err != nil {
		t.Fatalf("AssignToObject failed: %v", err)
	}

	p.BeginFrame()
	for i := 0; i < 2; i++ {
		if _, err := p.EvaluateDiffuse("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1}); err != nil {
			t.Fatalf("evaluation %d failed: %v", i, err)
		}
	}
	if _, err := p.EvaluateDiffuse("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1}); !errors.Is(err, impl.ErrEvaluationBudget) {
		t.Fatalf("third evaluation error = %v, want ErrEvaluationBudget", err)
	}
	if b := p.Budget(); b.Evaluations != 2 {
		t.Fatalf("evaluations = %d, want 2", b.Evaluations)
	}

	p.BeginFrame()
	if _, err := p.EvaluateDiffuse("obj-1", impl.Vec3{}, impl.Vec3{X: 0, Y: 0, Z: 1}); err != nil {
		t.Fatalf("evaluation after new frame failed: %v", err)
	}
}

func TestSnapshotRestorePreservesState(t *testing.T) {
	p := bakedRectPlanner(t)

	snap, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}

	restored := impl.NewAreaLightLtcPlanner(impl.PlannerLimits{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	spec, ok := restored.Query("L-1")
	if !ok {
		t.Fatalf("restored light missing")
	}
	if spec.Shape != impl.ShapeRect || spec.Energy != 2 || spec.Radius != 5 {
		t.Fatalf("restored light = %+v, want the registered rectangle", spec)
	}
	tb, ok := restored.TableFor(impl.ShapeRect, 0)
	if !ok || !tb.Ready || tb.Generation != 1 {
		t.Fatalf("restored table = %+v ok=%v, want ready generation 1", tb, ok)
	}
	ids, err := restored.LightsFor("obj-1")
	if err != nil || len(ids) != 1 || ids[0] != "L-1" {
		t.Fatalf("restored object lights = %v err=%v, want [L-1]", ids, err)
	}

	if err := restored.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Query("L-1"); !ok {
		t.Fatalf("light lost after failed restore")
	}
}
