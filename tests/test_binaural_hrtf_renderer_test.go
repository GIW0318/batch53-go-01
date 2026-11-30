package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-av-05"
)

func baseHRTFConfig() impl.HRTFConfig {
	return impl.HRTFConfig{
		MaxConvolutions:    2,
		MaxTaps:            32,
		MaxInterpolations:  8,
		CrossfadeFrames:    4,
		MaxSources:         4,
		MaxAngularVelocity: 360,
	}
}

func filterA() impl.FilterSet {
	return impl.FilterSet{Name: "studio-a", SampleRate: 48000, Azimuths: []float64{-90, 0, 90}, Taps: 16}
}

func filterB() impl.FilterSet {
	return impl.FilterSet{Name: "studio-b", SampleRate: 48000, Azimuths: []float64{-90, 0, 90}, Taps: 16}
}

func loadOK(t *testing.T, r *impl.BinauralHrtfRenderer, fs impl.FilterSet) {
	t.Helper()
	if err := r.LoadFilterSet(fs); err != nil {
		t.Fatalf("LoadFilterSet(%s) failed: %v", fs.Name, err)
	}
}

func addOK(t *testing.T, r *impl.BinauralHrtfRenderer, s impl.Source) {
	t.Helper()
	if err := r.AddSource(s); err != nil {
		t.Fatalf("AddSource(%s) failed: %v", s.ID, err)
	}
}

func TestLoadFilterSetValidation(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	bad := []impl.FilterSet{
		{Name: "  ", SampleRate: 48000, Azimuths: []float64{0}, Taps: 16},
		{Name: "low-rate", SampleRate: 4000, Azimuths: []float64{0}, Taps: 16},
		{Name: "high-rate", SampleRate: 200000, Azimuths: []float64{0}, Taps: 16},
		{Name: "no-taps", SampleRate: 48000, Azimuths: []float64{0}, Taps: 0},
		{Name: "long-taps", SampleRate: 48000, Azimuths: []float64{0}, Taps: 33},
		{Name: "no-azimuth", SampleRate: 48000, Azimuths: nil, Taps: 16},
		{Name: "bad-azimuth", SampleRate: 48000, Azimuths: []float64{181}, Taps: 16},
	}
	for _, fs := range bad {
		if err := r.LoadFilterSet(fs); !errors.Is(err, impl.ErrInvalidFilterSet) {
			t.Fatalf("LoadFilterSet(%s) error = %v, want ErrInvalidFilterSet", fs.Name, err)
		}
	}
	loadOK(t, r, filterA())
}

func TestAddSourceValidation(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	bad := []impl.Source{
		{ID: "  ", Azimuth: 0, Elevation: 0, Distance: 1, Gain: 1},
		{ID: "s1", Azimuth: 181, Elevation: 0, Distance: 1, Gain: 1},
		{ID: "s2", Azimuth: 0, Elevation: 91, Distance: 1, Gain: 1},
		{ID: "s3", Azimuth: 0, Elevation: 0, Distance: 0, Gain: 1},
		{ID: "s4", Azimuth: 0, Elevation: 0, Distance: 1, Gain: 1.5},
	}
	for _, s := range bad {
		if err := r.AddSource(s); !errors.Is(err, impl.ErrInvalidSource) {
			t.Fatalf("AddSource(%+v) error = %v, want ErrInvalidSource", s, err)
		}
	}
}

func TestAddSourceDuplicateAndLimit(t *testing.T) {
	cfg := baseHRTFConfig()
	cfg.MaxSources = 2
	r := impl.NewBinauralHrtfRenderer(cfg)
	loadOK(t, r, filterA())
	addOK(t, r, impl.Source{ID: "s1", Azimuth: 0, Elevation: 0, Distance: 1, Gain: 1})
	addOK(t, r, impl.Source{ID: "s2", Azimuth: 10, Elevation: 0, Distance: 1, Gain: 1})
	if err := r.AddSource(impl.Source{ID: "s1", Azimuth: 20, Elevation: 0, Distance: 1, Gain: 1}); !errors.Is(err, impl.ErrDuplicateSource) {
		t.Fatalf("duplicate source error = %v, want ErrDuplicateSource", err)
	}
	if err := r.AddSource(impl.Source{ID: "s3", Azimuth: 30, Elevation: 0, Distance: 1, Gain: 1}); !errors.Is(err, impl.ErrSourceLimit) {
		t.Fatalf("source limit error = %v, want ErrSourceLimit", err)
	}
}

func TestMoveSourceValidation(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	addOK(t, r, impl.Source{ID: "s1", Azimuth: 0, Elevation: 0, Distance: 1, Gain: 1})
	if err := r.MoveSource("missing", 10, 0, 1); !errors.Is(err, impl.ErrUnknownSource) {
		t.Fatalf("unknown source error = %v, want ErrUnknownSource", err)
	}
	if err := r.MoveSource("s1", 200, 0, 1); !errors.Is(err, impl.ErrInvalidSource) {
		t.Fatalf("invalid azimuth error = %v, want ErrInvalidSource", err)
	}
	if err := r.MoveSource("s1", 45, 10, 2); err != nil {
		t.Fatalf("MoveSource failed: %v", err)
	}
	st, err := r.Query("s1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if st.Source.Azimuth != 45 || st.Source.Elevation != 10 || st.Source.Distance != 2 {
		t.Fatalf("moved source = %+v", st.Source)
	}
}

func TestSetListenerValidation(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	for _, l := range []impl.Listener{
		{Yaw: 181},
		{Yaw: 0, Pitch: 91},
		{Yaw: 0, Pitch: 0, Roll: 181},
	} {
		if err := r.SetListener(l); !errors.Is(err, impl.ErrInvalidListener) {
			t.Fatalf("SetListener(%+v) error = %v, want ErrInvalidListener", l, err)
		}
	}
	if err := r.SetListener(impl.Listener{Yaw: 30, Pitch: 10}); err != nil {
		t.Fatalf("SetListener valid failed: %v", err)
	}
}

func TestTrackHeadClampsAngularVelocity(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	if err := r.SetListener(impl.Listener{}); err != nil {
		t.Fatalf("SetListener failed: %v", err)
	}

	first, err := r.TrackHead(180, 0, 10)
	if err != nil {
		t.Fatalf("TrackHead failed: %v", err)
	}
	if first.Yaw <= 0 || first.Yaw > 3.6000001 {
		t.Fatalf("first yaw = %v, want clamped to at most 3.6 degrees", first.Yaw)
	}
	second, err := r.TrackHead(180, 0, 10)
	if err != nil {
		t.Fatalf("second TrackHead failed: %v", err)
	}
	if second.Yaw <= first.Yaw || second.Yaw > 7.2000001 {
		t.Fatalf("second yaw = %v, want above %v and at most 7.2", second.Yaw, first.Yaw)
	}
}

func TestTrackHeadRequiresPositiveDelta(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	if _, err := r.TrackHead(10, 0, 0); !errors.Is(err, impl.ErrInvalidDelta) {
		t.Fatalf("zero delta error = %v, want ErrInvalidDelta", err)
	}
	if _, err := r.TrackHead(10, 0, -1); !errors.Is(err, impl.ErrInvalidDelta) {
		t.Fatalf("negative delta error = %v, want ErrInvalidDelta", err)
	}
}

func TestRenderRequiresFilterSet(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	if _, err := r.Render(); !errors.Is(err, impl.ErrNoFilterSet) {
		t.Fatalf("render without filter set error = %v, want ErrNoFilterSet", err)
	}
	if _, err := r.Crossfade(); !errors.Is(err, impl.ErrNoFilterSet) {
		t.Fatalf("crossfade without filter set error = %v, want ErrNoFilterSet", err)
	}
}

func TestRenderVirtualizesBeyondBudget(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	addOK(t, r, impl.Source{ID: "s1", Azimuth: 0, Elevation: 0, Distance: 10, Priority: 1, Gain: 1})
	addOK(t, r, impl.Source{ID: "s2", Azimuth: 10, Elevation: 0, Distance: 5, Priority: 5, Gain: 1})
	addOK(t, r, impl.Source{ID: "s3", Azimuth: 20, Elevation: 0, Distance: 2, Priority: 5, Gain: 1})
	addOK(t, r, impl.Source{ID: "s4", Azimuth: 30, Elevation: 0, Distance: 1, Priority: 9, Gain: 1})

	frame, err := r.Render()
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if frame.Active != 2 || frame.Virtualized != 2 {
		t.Fatalf("active/virtualized = %d/%d, want 2/2", frame.Active, frame.Virtualized)
	}
	if len(frame.Sources) != 4 {
		t.Fatalf("sources = %d, want 4", len(frame.Sources))
	}
	if frame.Sources[0].ID != "s4" || frame.Sources[1].ID != "s3" {
		t.Fatalf("active order = %s,%s, want s4,s3", frame.Sources[0].ID, frame.Sources[1].ID)
	}
	for i := 0; i < 2; i++ {
		if frame.Sources[i].Virtual {
			t.Fatalf("source %s marked virtual despite budget", frame.Sources[i].ID)
		}
	}
	for i := 2; i < 4; i++ {
		if !frame.Sources[i].Virtual {
			t.Fatalf("source %s not virtualized", frame.Sources[i].ID)
		}
	}
}

func TestRenderUsesRelativeAzimuth(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	addOK(t, r, impl.Source{ID: "front", Azimuth: 30, Elevation: 0, Distance: 1, Gain: 1})
	addOK(t, r, impl.Source{ID: "side", Azimuth: 90, Elevation: 0, Distance: 1, Gain: 1})
	if err := r.SetListener(impl.Listener{Yaw: 30}); err != nil {
		t.Fatalf("SetListener failed: %v", err)
	}

	frame, err := r.Render()
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	got := map[string]float64{}
	for _, s := range frame.Sources {
		got[s.ID] = s.Azimuth
	}
	if got["front"] != 0 {
		t.Fatalf("front relative azimuth = %v, want 0", got["front"])
	}
	if got["side"] != 60 {
		t.Fatalf("side relative azimuth = %v, want 60", got["side"])
	}
}

func TestBudgetReportsLimits(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	addOK(t, r, impl.Source{ID: "s1", Azimuth: 0, Elevation: 0, Distance: 1, Gain: 1})
	addOK(t, r, impl.Source{ID: "s2", Azimuth: 10, Elevation: 0, Distance: 1, Gain: 1})
	if _, err := r.Render(); err != nil {
		t.Fatalf("Render failed: %v", err)
	}

	b, err := r.Budget()
	if err != nil {
		t.Fatalf("Budget failed: %v", err)
	}
	if b.MaxConvolutions != 2 || b.Convolutions != 2 {
		t.Fatalf("convolutions = %d/%d, want 2/2", b.Convolutions, b.MaxConvolutions)
	}
	if b.MaxTaps != 32 || b.Taps != 16 {
		t.Fatalf("taps = %d/%d, want 16/32", b.Taps, b.MaxTaps)
	}
	if b.MaxInterpolations != 8 || b.CrossfadeFrames != 4 {
		t.Fatalf("budget = %+v", b)
	}
}

func TestSnapshotRestorePreservesSources(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	addOK(t, r, impl.Source{ID: "s1", Azimuth: 20, Elevation: 5, Distance: 3, Gain: 1})
	addOK(t, r, impl.Source{ID: "s2", Azimuth: -40, Elevation: 0, Distance: 6, Gain: 0.5})
	if err := r.SetListener(impl.Listener{Yaw: 30, Pitch: 5}); err != nil {
		t.Fatalf("SetListener failed: %v", err)
	}
	first, err := r.Render()
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	q := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	if err := q.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	st, err := q.Query("s1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if st.Source.Azimuth != 20 || st.Source.Distance != 3 {
		t.Fatalf("restored source = %+v", st.Source)
	}
	second, err := q.Render()
	if err != nil {
		t.Fatalf("Render after restore failed: %v", err)
	}
	if second.FilterSet != "studio-a" {
		t.Fatalf("restored filter set = %s, want studio-a", second.FilterSet)
	}
	if second.Frame <= first.Frame {
		t.Fatalf("frame after restore = %d, want above %d", second.Frame, first.Frame)
	}
	got := 0.0
	for _, s := range second.Sources {
		if s.ID == "s1" {
			got = s.Azimuth
		}
	}
	if got != -10 {
		t.Fatalf("restored relative azimuth = %v, want -10", got)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	addOK(t, r, impl.Source{ID: "s1", Azimuth: 20, Elevation: 0, Distance: 3, Gain: 1})
	if _, err := r.Snapshot(); err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := r.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	frame, err := r.Render()
	if err != nil {
		t.Fatalf("Render after failed restore failed: %v", err)
	}
	if frame.FilterSet != "studio-a" || len(frame.Sources) != 1 {
		t.Fatalf("state after failed restore = %+v", frame)
	}
}

func TestConcurrentMoveAndRender(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	for i := 0; i < 4; i++ {
		addOK(t, r, impl.Source{
			ID:        "s" + string(rune('0'+i)),
			Azimuth:   0,
			Elevation: 0,
			Distance:  1,
			Gain:      1,
		})
	}

	errs := make(chan error, 8)
	for i := 0; i < 4; i++ {
		id := "s" + string(rune('0'+i))
		target := float64(45 + i)
		go func() {
			var err error
			for n := 0; n < 50; n++ {
				if err = r.MoveSource(id, target, 0, 1); err != nil {
					break
				}
			}
			errs <- err
		}()
	}
	for i := 0; i < 4; i++ {
		go func() {
			var err error
			for n := 0; n < 50; n++ {
				if _, err = r.Render(); err != nil {
					break
				}
			}
			errs <- err
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent operation failed: %v", err)
		}
	}
	for i := 0; i < 4; i++ {
		id := "s" + string(rune('0'+i))
		st, err := r.Query(id)
		if err != nil {
			t.Fatalf("Query(%s) failed: %v", id, err)
		}
		if st.Source.Azimuth != float64(45+i) {
			t.Fatalf("source %s azimuth = %v, want %v", id, st.Source.Azimuth, 45+i)
		}
	}
}

func TestCrossfadeProgressAdvances(t *testing.T) {
	r := impl.NewBinauralHrtfRenderer(baseHRTFConfig())
	loadOK(t, r, filterA())
	start, err := r.Crossfade()
	if err != nil {
		t.Fatalf("Crossfade failed: %v", err)
	}
	if start != 0 {
		t.Fatalf("initial crossfade = %v, want 0", start)
	}
	loadOK(t, r, filterB())
	for i := 0; i < 4; i++ {
		if _, err := r.Render(); err != nil {
			t.Fatalf("Render %d failed: %v", i, err)
		}
	}
	done, err := r.Crossfade()
	if err != nil {
		t.Fatalf("Crossfade after renders failed: %v", err)
	}
	if done != 1 {
		t.Fatalf("crossfade after four frames = %v, want 1", done)
	}
}
