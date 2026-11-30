package task

import (
	"errors"
	"math"
	"testing"

	impl "gsb/batch53-go-game-av2-05"
)

const spectralRate = 8000

func clickClip(id string, n int, impulses ...int) impl.Clip {
	samples := make([]float64, n)
	for _, idx := range impulses {
		samples[idx] = 1
	}
	return impl.Clip{ID: impl.ClipID(id), SampleRate: spectralRate, Samples: samples}
}

func humClip(id string, n int, hz, amp float64) impl.Clip {
	samples := make([]float64, n)
	for i := range samples {
		samples[i] = amp * math.Sin(2*math.Pi*hz*float64(i)/float64(spectralRate))
	}
	return impl.Clip{ID: impl.ClipID(id), SampleRate: spectralRate, Samples: samples}
}

func loadClipOK(t *testing.T, s *impl.SpectralRepair, clip impl.Clip) {
	t.Helper()
	if err := s.LoadClip(clip); err != nil {
		t.Fatalf("LoadClip(%s) failed: %v", clip.ID, err)
	}
}

func addRegionOK(t *testing.T, s *impl.SpectralRepair, region impl.Region) impl.RegionID {
	t.Helper()
	id, err := s.AddRegion(region)
	if err != nil {
		t.Fatalf("AddRegion(%+v) failed: %v", region, err)
	}
	return id
}

func analyzeOK(t *testing.T, s *impl.SpectralRepair, id impl.RegionID) impl.RepairPlan {
	t.Helper()
	plan, err := s.Analyze(id)
	if err != nil {
		t.Fatalf("Analyze(%d) failed: %v", id, err)
	}
	return plan
}

func maxAbs(samples []float64) float64 {
	best := 0.0
	for _, v := range samples {
		if math.Abs(v) > best {
			best = math.Abs(v)
		}
	}
	return best
}

func requireSameSamples(t *testing.T, got, want []float64, label string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s length = %d, want %d", label, len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s sample %d = %v, want %v", label, i, got[i], want[i])
		}
	}
}

func TestLoadClipValidatesFields(t *testing.T) {
	s := impl.NewSpectralRepair()

	if err := s.LoadClip(impl.Clip{ID: "", SampleRate: spectralRate, Samples: []float64{0}}); !errors.Is(err, impl.ErrInvalidClip) {
		t.Fatalf("blank id error = %v, want ErrInvalidClip", err)
	}
	if err := s.LoadClip(impl.Clip{ID: "a", SampleRate: 4000, Samples: []float64{0}}); !errors.Is(err, impl.ErrInvalidClip) {
		t.Fatalf("low sample rate error = %v, want ErrInvalidClip", err)
	}
	if err := s.LoadClip(impl.Clip{ID: "a", SampleRate: spectralRate}); !errors.Is(err, impl.ErrInvalidClip) {
		t.Fatalf("empty samples error = %v, want ErrInvalidClip", err)
	}
	tooLong := make([]float64, impl.MaxClipSeconds*spectralRate+1)
	if err := s.LoadClip(impl.Clip{ID: "a", SampleRate: spectralRate, Samples: tooLong}); !errors.Is(err, impl.ErrInvalidClip) {
		t.Fatalf("too long clip error = %v, want ErrInvalidClip", err)
	}

	loadClipOK(t, s, clickClip("clip-a", 1000))
	stats := s.Stats()
	if stats.Regions != 0 || stats.Commits != 0 || stats.UndoDepth != 0 {
		t.Fatalf("fresh stats = %+v, want empty", stats)
	}
}

func TestLoadClipResetsRegionsAndCommits(t *testing.T) {
	s := impl.NewSpectralRepair()
	first := clickClip("clip-a", 1000, 100)
	loadClipOK(t, s, first)
	region := impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000}
	id := addRegionOK(t, s, region)
	plan := analyzeOK(t, s, id)
	if _, err := s.Commit(plan); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if got := s.Stats().Commits; got != 1 {
		t.Fatalf("commits before reload = %d, want 1", got)
	}

	second := clickClip("clip-b", 500, 20)
	loadClipOK(t, s, second)
	if got := s.Regions(); len(got) != 0 {
		t.Fatalf("regions after reload = %+v, want none", got)
	}
	stats := s.Stats()
	if stats.Commits != 0 || stats.UndoDepth != 0 || stats.Regions != 0 {
		t.Fatalf("stats after reload = %+v, want cleared", stats)
	}
	requireSameSamples(t, s.Current().Samples, second.Samples, "reloaded audio")
}

func TestAddRegionValidatesBounds(t *testing.T) {
	s := impl.NewSpectralRepair()
	valid := impl.Region{StartSample: 0, EndSample: 100, LowHz: 0, HighHz: 1000}
	if _, err := s.AddRegion(valid); !errors.Is(err, impl.ErrNoClip) {
		t.Fatalf("AddRegion without clip error = %v, want ErrNoClip", err)
	}

	loadClipOK(t, s, clickClip("clip-a", 1000))
	bad := []impl.Region{
		{StartSample: -1, EndSample: 100, LowHz: 0, HighHz: 1000},
		{StartSample: 100, EndSample: 100, LowHz: 0, HighHz: 1000},
		{StartSample: 0, EndSample: 1001, LowHz: 0, HighHz: 1000},
		{StartSample: 0, EndSample: 100, LowHz: -1, HighHz: 1000},
		{StartSample: 0, EndSample: 100, LowHz: 500, HighHz: 500},
		{StartSample: 0, EndSample: 100, LowHz: 0, HighHz: 5000},
	}
	for _, region := range bad {
		if _, err := s.AddRegion(region); !errors.Is(err, impl.ErrInvalidRegion) {
			t.Fatalf("AddRegion(%+v) error = %v, want ErrInvalidRegion", region, err)
		}
	}
	if got := s.Stats().Regions; got != 0 {
		t.Fatalf("regions after rejected adds = %d, want 0", got)
	}
	addRegionOK(t, s, valid)
}

func TestAddRegionLimitEnforced(t *testing.T) {
	s := impl.NewSpectralRepair()
	loadClipOK(t, s, clickClip("clip-a", 1000))
	for i := 0; i < impl.MaxRegions; i++ {
		start := int64(i * 10)
		addRegionOK(t, s, impl.Region{StartSample: start, EndSample: start + 5, LowHz: 0, HighHz: 1000})
	}
	if _, err := s.AddRegion(impl.Region{StartSample: 900, EndSample: 950, LowHz: 0, HighHz: 1000}); !errors.Is(err, impl.ErrRegionLimit) {
		t.Fatalf("AddRegion over limit error = %v, want ErrRegionLimit", err)
	}
	if got := s.Stats().Regions; got != impl.MaxRegions {
		t.Fatalf("regions = %d, want %d", got, impl.MaxRegions)
	}
}

func TestRemoveRegionUnknownAndOrder(t *testing.T) {
	s := impl.NewSpectralRepair()
	loadClipOK(t, s, clickClip("clip-a", 1000))
	first := addRegionOK(t, s, impl.Region{StartSample: 0, EndSample: 100, LowHz: 0, HighHz: 1000})
	second := addRegionOK(t, s, impl.Region{StartSample: 100, EndSample: 200, LowHz: 0, HighHz: 1000})
	third := addRegionOK(t, s, impl.Region{StartSample: 200, EndSample: 300, LowHz: 0, HighHz: 1000})
	if first != 1 || second != 2 || third != 3 {
		t.Fatalf("region ids = %d,%d,%d, want 1,2,3", first, second, third)
	}

	if err := s.RemoveRegion(second); err != nil {
		t.Fatalf("RemoveRegion failed: %v", err)
	}
	if err := s.RemoveRegion(second); !errors.Is(err, impl.ErrUnknownRegion) {
		t.Fatalf("second RemoveRegion error = %v, want ErrUnknownRegion", err)
	}
	if err := s.RemoveRegion(99); !errors.Is(err, impl.ErrUnknownRegion) {
		t.Fatalf("RemoveRegion(99) error = %v, want ErrUnknownRegion", err)
	}
	regions := s.Regions()
	if len(regions) != 2 || regions[0].StartSample != 0 || regions[1].StartSample != 200 {
		t.Fatalf("regions after removal = %+v, want starts 0 and 200", regions)
	}
	next := addRegionOK(t, s, impl.Region{StartSample: 700, EndSample: 800, LowHz: 0, HighHz: 1000})
	if next != 4 {
		t.Fatalf("region id after removal = %d, want 4 (ids are not reused)", next)
	}
}

func TestAnalyzeClickKind(t *testing.T) {
	s := impl.NewSpectralRepair()
	loadClipOK(t, s, clickClip("clip-a", 1000, 100))
	id := addRegionOK(t, s, impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000})

	plan := analyzeOK(t, s, id)
	if len(plan.Kinds) != 1 || plan.Kinds[0] != impl.KindClick {
		t.Fatalf("kinds = %v, want [click]", plan.Kinds)
	}
	if plan.Clip != "clip-a" {
		t.Fatalf("plan clip = %q, want clip-a", plan.Clip)
	}
	if len(plan.Regions) != 1 || plan.Regions[0].StartSample != 90 || plan.Regions[0].EndSample != 110 {
		t.Fatalf("plan regions = %+v, want the marked region", plan.Regions)
	}
}

func TestAnalyzeHumKind(t *testing.T) {
	s := impl.NewSpectralRepair()
	if err := s.SetNoiseProfile(impl.NoiseProfile{FloorDB: -60, Hums: []float64{50}}); err != nil {
		t.Fatalf("SetNoiseProfile failed: %v", err)
	}
	loadClipOK(t, s, humClip("clip-hum", 800, 50, 0.8))
	humRegion := addRegionOK(t, s, impl.Region{StartSample: 0, EndSample: 800, LowHz: 40, HighHz: 60})
	plan := analyzeOK(t, s, humRegion)
	if len(plan.Kinds) != 1 || plan.Kinds[0] != impl.KindHum {
		t.Fatalf("hum kinds = %v, want [hum]", plan.Kinds)
	}

	both := humClip("clip-both", 800, 50, 0.8)
	both.Samples[400] = 1
	loadClipOK(t, s, both)
	bothRegion := addRegionOK(t, s, impl.Region{StartSample: 390, EndSample: 410, LowHz: 40, HighHz: 60})
	plan = analyzeOK(t, s, bothRegion)
	if len(plan.Kinds) != 2 || plan.Kinds[0] != impl.KindClick || plan.Kinds[1] != impl.KindHum {
		t.Fatalf("combined kinds = %v, want [click hum] in that order", plan.Kinds)
	}
}

func TestAnalyzeRequiresClipAndRegion(t *testing.T) {
	s := impl.NewSpectralRepair()
	if _, err := s.Analyze(1); !errors.Is(err, impl.ErrNoClip) {
		t.Fatalf("Analyze without clip error = %v, want ErrNoClip", err)
	}
	loadClipOK(t, s, clickClip("clip-a", 1000, 100))
	if _, err := s.Analyze(99); !errors.Is(err, impl.ErrUnknownRegion) {
		t.Fatalf("Analyze unknown region error = %v, want ErrUnknownRegion", err)
	}
	id := addRegionOK(t, s, impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000})
	if err := s.RemoveRegion(id); err != nil {
		t.Fatalf("RemoveRegion failed: %v", err)
	}
	if _, err := s.Analyze(id); !errors.Is(err, impl.ErrUnknownRegion) {
		t.Fatalf("Analyze removed region error = %v, want ErrUnknownRegion", err)
	}
}

func TestPreviewDoesNotChangeCommittedAudio(t *testing.T) {
	s := impl.NewSpectralRepair()
	clip := clickClip("clip-a", 1000, 100)
	loadClipOK(t, s, clip)
	id := addRegionOK(t, s, impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000})
	plan := analyzeOK(t, s, id)

	before := s.Current()
	previewed, err := s.Preview(plan)
	if err != nil {
		t.Fatalf("Preview failed: %v", err)
	}
	if len(previewed.Samples) != len(clip.Samples) {
		t.Fatalf("preview length = %d, want %d", len(previewed.Samples), len(clip.Samples))
	}
	if got := maxAbs(previewed.Samples[90:110]); got >= 1 {
		t.Fatalf("preview region peak = %v, want the click reduced", got)
	}
	requireSameSamples(t, s.Current().Samples, before.Samples, "committed audio")
	stats := s.Stats()
	if stats.Previews != 1 || stats.Commits != 0 {
		t.Fatalf("stats after preview = %+v, want one preview and no commit", stats)
	}
}

func TestPreviewRejectsEmptyOrForeignPlan(t *testing.T) {
	s := impl.NewSpectralRepair()
	loadClipOK(t, s, clickClip("clip-a", 4000, 100))
	region := impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000}

	if _, err := s.Preview(impl.RepairPlan{Clip: "clip-a", Kinds: []string{impl.KindClick}}); !errors.Is(err, impl.ErrEmptyPlan) {
		t.Fatalf("empty plan error = %v, want ErrEmptyPlan", err)
	}
	foreign := impl.RepairPlan{Clip: "clip-b", Regions: []impl.Region{region}, Kinds: []string{impl.KindClick}}
	if _, err := s.Preview(foreign); !errors.Is(err, impl.ErrForeignClip) {
		t.Fatalf("foreign plan error = %v, want ErrForeignClip", err)
	}
	outOfRange := impl.RepairPlan{Clip: "clip-a", Regions: []impl.Region{{StartSample: 0, EndSample: 5000, LowHz: 0, HighHz: 1000}}, Kinds: []string{impl.KindClick}}
	if _, err := s.Preview(outOfRange); !errors.Is(err, impl.ErrInvalidRegion) {
		t.Fatalf("out of range plan error = %v, want ErrInvalidRegion", err)
	}
	tooLong := impl.RepairPlan{Clip: "clip-a", Regions: []impl.Region{{StartSample: 0, EndSample: 30000, LowHz: 0, HighHz: 1000}}, Kinds: []string{impl.KindClick}}
	if _, err := s.Preview(tooLong); !errors.Is(err, impl.ErrPreviewTooLong) {
		t.Fatalf("long preview error = %v, want ErrPreviewTooLong", err)
	}
}

func TestCommitAppliesRepairAndUndoRestores(t *testing.T) {
	s := impl.NewSpectralRepair()
	clip := clickClip("clip-a", 1000, 100)
	loadClipOK(t, s, clip)
	id := addRegionOK(t, s, impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000})
	plan := analyzeOK(t, s, id)

	commit, err := s.Commit(plan)
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if commit != 1 {
		t.Fatalf("commit id = %d, want 1", commit)
	}
	current := s.Current()
	if got := maxAbs(current.Samples[90:110]); got >= 1 {
		t.Fatalf("committed region peak = %v, want the click reduced", got)
	}
	for _, idx := range []int{0, 50, 500, 999} {
		if current.Samples[idx] != clip.Samples[idx] {
			t.Fatalf("sample %d outside the region = %v, want %v", idx, current.Samples[idx], clip.Samples[idx])
		}
	}
	stats := s.Stats()
	if stats.Commits != 1 || stats.UndoDepth != 1 || stats.Undos != 0 {
		t.Fatalf("stats after commit = %+v, want commits=1 depth=1", stats)
	}

	if err := s.Undo(commit); err != nil {
		t.Fatalf("Undo failed: %v", err)
	}
	requireSameSamples(t, s.Current().Samples, clip.Samples, "audio after undo")
	stats = s.Stats()
	if stats.Undos != 1 || stats.UndoDepth != 0 {
		t.Fatalf("stats after undo = %+v, want undos=1 depth=0", stats)
	}
}

func TestUndoRejectsNonLatestAndUnknown(t *testing.T) {
	s := impl.NewSpectralRepair()
	loadClipOK(t, s, clickClip("clip-a", 1000, 100, 310))
	firstRegion := addRegionOK(t, s, impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000})
	secondRegion := addRegionOK(t, s, impl.Region{StartSample: 300, EndSample: 320, LowHz: 0, HighHz: 1000})
	firstPlan := analyzeOK(t, s, firstRegion)
	secondPlan := analyzeOK(t, s, secondRegion)

	first, err := s.Commit(firstPlan)
	if err != nil {
		t.Fatalf("first Commit failed: %v", err)
	}
	second, err := s.Commit(secondPlan)
	if err != nil {
		t.Fatalf("second Commit failed: %v", err)
	}
	if first == second {
		t.Fatalf("commit ids collide: %d", first)
	}
	if err := s.Undo(first); !errors.Is(err, impl.ErrNotLatestCommit) {
		t.Fatalf("Undo(first) error = %v, want ErrNotLatestCommit", err)
	}
	if err := s.Undo(impl.CommitID(99)); !errors.Is(err, impl.ErrUnknownCommit) {
		t.Fatalf("Undo(99) error = %v, want ErrUnknownCommit", err)
	}
	if err := s.Undo(second); err != nil {
		t.Fatalf("Undo(second) failed: %v", err)
	}
	if err := s.Undo(second); !errors.Is(err, impl.ErrUnknownCommit) {
		t.Fatalf("second Undo(second) error = %v, want ErrUnknownCommit", err)
	}
	if err := s.Undo(first); err != nil {
		t.Fatalf("Undo(first) after reverting the latest failed: %v", err)
	}
	if got := s.Stats().UndoDepth; got != 0 {
		t.Fatalf("undo depth = %d, want 0", got)
	}
}

func TestSetStrengthAndNoiseProfileValidate(t *testing.T) {
	s := impl.NewSpectralRepair()
	for _, strength := range []float64{0, -1, impl.MaxStrength + 1} {
		if err := s.SetStrength(strength); !errors.Is(err, impl.ErrInvalidStrength) {
			t.Fatalf("SetStrength(%v) error = %v, want ErrInvalidStrength", strength, err)
		}
	}
	if err := s.SetStrength(1.5); err != nil {
		t.Fatalf("SetStrength(1.5) failed: %v", err)
	}

	tooManyHums := make([]float64, impl.MaxNoiseHums+1)
	for i := range tooManyHums {
		tooManyHums[i] = float64(50 * (i + 1))
	}
	badProfiles := []impl.NoiseProfile{
		{FloorDB: 10},
		{FloorDB: impl.MinNoiseFloorDB - 1},
		{FloorDB: -60, Hums: []float64{-5}},
		{FloorDB: -60, Hums: tooManyHums},
	}
	for _, profile := range badProfiles {
		if err := s.SetNoiseProfile(profile); !errors.Is(err, impl.ErrInvalidNoise) {
			t.Fatalf("SetNoiseProfile(%+v) error = %v, want ErrInvalidNoise", profile, err)
		}
	}
	if err := s.SetNoiseProfile(impl.NoiseProfile{FloorDB: -55, Hums: []float64{50, 60}}); err != nil {
		t.Fatalf("SetNoiseProfile(valid) failed: %v", err)
	}
}

func TestSnapshotRestoreKeepsCommitsAndUndo(t *testing.T) {
	s := impl.NewSpectralRepair()
	clip := clickClip("clip-a", 1000, 100)
	loadClipOK(t, s, clip)
	id := addRegionOK(t, s, impl.Region{StartSample: 90, EndSample: 110, LowHz: 0, HighHz: 1000})
	plan := analyzeOK(t, s, id)
	commit, err := s.Commit(plan)
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if _, err := s.Preview(plan); err != nil {
		t.Fatalf("Preview failed: %v", err)
	}
	committed := s.Current()

	payload, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSpectralRepair()
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	requireSameSamples(t, restored.Current().Samples, committed.Samples, "restored committed audio")
	st := restored.Stats()
	if st.Commits != 1 || st.UndoDepth != 1 || st.Regions != 1 {
		t.Fatalf("restored stats = %+v, want commits=1 depth=1 regions=1", st)
	}
	if err := restored.Undo(commit); err != nil {
		t.Fatalf("Undo after Restore failed: %v", err)
	}
	requireSameSamples(t, restored.Current().Samples, clip.Samples, "audio after restored undo")
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	s := impl.NewSpectralRepair()

	if err := s.Restore([]byte("nope")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	stats := s.Stats()
	if stats.Regions != 0 || stats.Commits != 0 {
		t.Fatalf("stats after failed Restore = %+v, want empty", stats)
	}
	loadClipOK(t, s, clickClip("clip-a", 100, 10))
	if got := len(s.Current().Samples); got != 100 {
		t.Fatalf("audio length after failed Restore and reload = %d, want 100", got)
	}
}
