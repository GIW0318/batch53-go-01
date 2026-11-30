package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-av-02"
)

func setKeyOK(t *testing.T, p *impl.MatteExtractionPlanner, shot string, c impl.RGB) {
	t.Helper()
	if err := p.SetKeyColor(shot, c); err != nil {
		t.Fatalf("SetKeyColor(%s) failed: %v", shot, err)
	}
}

func matteOK(t *testing.T, p *impl.MatteExtractionPlanner, shot string, f impl.Frame) impl.Matte {
	t.Helper()
	m, err := p.BuildMatte(shot, f)
	if err != nil {
		t.Fatalf("BuildMatte(%s) failed: %v", shot, err)
	}
	return m
}

func TestSetKeyColorValidatesAndCreatesShot(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	for _, c := range []impl.RGB{{R: -0.1, G: 0.5, B: 0.5}, {R: 0.5, G: 1.2, B: 0.5}} {
		if err := p.SetKeyColor("shot", c); !errors.Is(err, impl.ErrInvalidKeyColor) {
			t.Fatalf("SetKeyColor(%+v) error = %v, want ErrInvalidKeyColor", c, err)
		}
	}
	if err := p.SetKeyColor("  ", impl.RGB{G: 1}); !errors.Is(err, impl.ErrInvalidShot) {
		t.Fatalf("blank shot error = %v, want ErrInvalidShot", err)
	}
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	info, err := p.Query("shot")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.KeyColor != (impl.RGB{G: 1}) {
		t.Fatalf("key color = %+v, want green", info.KeyColor)
	}
	if _, err := p.Query("missing"); !errors.Is(err, impl.ErrUnknownShot) {
		t.Fatalf("unknown shot error = %v, want ErrUnknownShot", err)
	}
}

func TestSampleBackgroundRequiresEnoughPoints(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	points := []impl.RGB{{R: 0.1, G: 0.8, B: 0.1}, {R: 0.1, G: 0.8, B: 0.1}, {R: 0.1, G: 0.8, B: 0.1}, {R: 0.1, G: 0.8, B: 0.1}}
	if _, err := p.SampleBackground("shot", points); !errors.Is(err, impl.ErrTooFewSamples) {
		t.Fatalf("four samples error = %v, want ErrTooFewSamples", err)
	}
}

func TestSampleBackgroundEstimatesUniformKey(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	points := make([]impl.RGB, 8)
	for i := range points {
		points[i] = impl.RGB{R: 0.1, G: 0.8, B: 0.1}
	}
	res, err := p.SampleBackground("shot", points)
	if err != nil {
		t.Fatalf("SampleBackground failed: %v", err)
	}
	if res.Samples != 8 {
		t.Fatalf("samples = %d, want 8", res.Samples)
	}
	if res.KeyColor != (impl.RGB{R: 0.1, G: 0.8, B: 0.1}) {
		t.Fatalf("key color = %+v, want uniform sample", res.KeyColor)
	}
	if res.Uniformity < 0.99 {
		t.Fatalf("uniformity = %v, want close to 1", res.Uniformity)
	}
	info, err := p.Query("shot")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if !info.Sampled {
		t.Fatalf("shot not marked as sampled")
	}
}

func TestBuildMatteRejectsDimensionMismatch(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	f := impl.Frame{Width: 4, Height: 4, Pixels: make([]impl.RGB, 3)}
	if _, err := p.BuildMatte("shot", f); !errors.Is(err, impl.ErrDimensionMismatch) {
		t.Fatalf("dimension mismatch error = %v, want ErrDimensionMismatch", err)
	}
}

func TestBuildMatteRejectsOversizedFrame(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	f := impl.Frame{Width: 80, Height: 80, Pixels: make([]impl.RGB, 80*80)}
	if _, err := p.BuildMatte("shot", f); !errors.Is(err, impl.ErrMatteTooLarge) {
		t.Fatalf("oversized frame error = %v, want ErrMatteTooLarge", err)
	}
}

func TestBuildMatteSeparatesForegroundAndBackground(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	red := impl.RGB{R: 1}
	green := impl.RGB{G: 1}
	f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{red, green, red, green}}
	m := matteOK(t, p, "shot", f)
	if m.Width != 2 || m.Height != 2 || len(m.Alpha) != 4 {
		t.Fatalf("matte shape = %dx%d len %d", m.Width, m.Height, len(m.Alpha))
	}
	if m.Version <= 0 {
		t.Fatalf("matte version = %d, want positive", m.Version)
	}
	want := []float64{1, 0, 1, 0}
	for i, w := range want {
		if m.Alpha[i] != w {
			t.Fatalf("alpha[%d] = %v, want %v", i, m.Alpha[i], w)
		}
	}
	info, err := p.Query("shot")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.MatteVersion != m.Version {
		t.Fatalf("query version = %d, want %d", info.MatteVersion, m.Version)
	}
}

func TestBuildMatteRejectsAllTransparent(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	green := impl.RGB{G: 1}
	f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{green, green, green, green}}
	if _, err := p.BuildMatte("shot", f); !errors.Is(err, impl.ErrAllTransparent) {
		t.Fatalf("all background error = %v, want ErrAllTransparent", err)
	}
}

func TestBuildMatteRejectsSceneCut(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	red := impl.RGB{R: 1}
	green := impl.RGB{G: 1}
	f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{red, green, red, green}, SceneCut: true}
	if _, err := p.BuildMatte("shot", f); !errors.Is(err, impl.ErrSceneCut) {
		t.Fatalf("scene cut error = %v, want ErrSceneCut", err)
	}
}

func TestRefineEdgeValidatesRadius(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{{R: 1}, {G: 1}, {R: 1}, {G: 1}}}
	m := matteOK(t, p, "shot", f)

	for _, radius := range []int{0, -2, impl.DefaultMaxEdgeRadius + 1} {
		if _, err := p.RefineEdge("shot", m, radius); !errors.Is(err, impl.ErrInvalidEdgeRadius) {
			t.Fatalf("radius %d error = %v, want ErrInvalidEdgeRadius", radius, err)
		}
	}
	refined, err := p.RefineEdge("shot", m, 2)
	if err != nil {
		t.Fatalf("RefineEdge(2) failed: %v", err)
	}
	if refined.Version <= m.Version {
		t.Fatalf("refined version = %d, want above %d", refined.Version, m.Version)
	}
}

func TestDespillValidatesRounds(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{{R: 1}, {G: 1}, {R: 1}, {G: 1}}}
	m := matteOK(t, p, "shot", f)

	for _, rounds := range []int{0, -1, impl.DefaultMaxDespillRounds + 1} {
		if _, err := p.Despill("shot", m, f, rounds); !errors.Is(err, impl.ErrInvalidDespill) {
			t.Fatalf("rounds %d error = %v, want ErrInvalidDespill", rounds, err)
		}
	}
	out, err := p.Despill("shot", m, f, 2)
	if err != nil {
		t.Fatalf("Despill(2) failed: %v", err)
	}
	if out.Width != f.Width || out.Height != f.Height || len(out.Pixels) != len(f.Pixels) {
		t.Fatalf("despill output shape = %dx%d len %d", out.Width, out.Height, len(out.Pixels))
	}
}

func TestCompositeBlendsByAlpha(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	fg := impl.Frame{Width: 2, Height: 1, Pixels: []impl.RGB{{R: 1}, {R: 1}}}
	bg := impl.Frame{Width: 2, Height: 1, Pixels: []impl.RGB{{B: 1}, {B: 1}}}
	m := impl.Matte{Shot: "shot", Width: 2, Height: 1, Alpha: []float64{0.5, 0.5}, Version: 1}

	out, err := p.Composite("shot", fg, bg, m)
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	if out.Width != 2 || out.Height != 1 {
		t.Fatalf("composite shape = %dx%d", out.Width, out.Height)
	}
	for i, px := range out.Pixels {
		if px.R != 0.5 || px.G != 0 || px.B != 0.5 {
			t.Fatalf("pixel[%d] = %+v, want half foreground over background", i, px)
		}
	}
}

func TestLockShotRejectsDoubleLock(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	if err := p.LockShot("shot"); err != nil {
		t.Fatalf("LockShot failed: %v", err)
	}
	if err := p.LockShot("shot"); !errors.Is(err, impl.ErrAlreadyLocked) {
		t.Fatalf("second lock error = %v, want ErrAlreadyLocked", err)
	}
	info, err := p.Query("shot")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if !info.Locked {
		t.Fatalf("shot not reported as locked")
	}
}

func TestSnapshotRestorePreservesShot(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	points := make([]impl.RGB, 8)
	for i := range points {
		points[i] = impl.RGB{R: 0.1, G: 0.8, B: 0.1}
	}
	if _, err := p.SampleBackground("shot", points); err != nil {
		t.Fatalf("SampleBackground failed: %v", err)
	}
	f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{{R: 1}, {G: 1}, {R: 1}, {G: 1}}}
	m := matteOK(t, p, "shot", f)
	if err := p.LockShot("shot"); err != nil {
		t.Fatalf("LockShot failed: %v", err)
	}
	before, err := p.Query("shot")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	q := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	if err := q.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := q.Query("shot")
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if after.KeyColor != before.KeyColor || after.MatteVersion != m.Version || !after.Locked || !after.Sampled {
		t.Fatalf("restored shot = %+v, want %+v", after, before)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})
	f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{{R: 1}, {G: 1}, {R: 1}, {G: 1}}}
	m := matteOK(t, p, "shot", f)
	if _, err := p.Snapshot(); err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	if err := p.Restore([]byte("corrupted")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("restore bad payload error = %v, want ErrBadSnapshot", err)
	}
	info, err := p.Query("shot")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.MatteVersion != m.Version {
		t.Fatalf("version after failed restore = %d, want %d", info.MatteVersion, m.Version)
	}
	next := matteOK(t, p, "shot", f)
	if next.Version <= m.Version {
		t.Fatalf("next version = %d, want above %d", next.Version, m.Version)
	}
}

func TestConcurrentBuildMatteVersionsUnique(t *testing.T) {
	p := impl.NewMatteExtractionPlanner(impl.MatteConfig{})
	setKeyOK(t, p, "shot", impl.RGB{G: 1})

	type result struct {
		version int
		err     error
	}
	results := make(chan result, 8)
	for i := 0; i < 8; i++ {
		go func() {
			f := impl.Frame{Width: 2, Height: 2, Pixels: []impl.RGB{{R: 1}, {G: 1}, {R: 1}, {G: 1}}}
			m, err := p.BuildMatte("shot", f)
			results <- result{version: m.Version, err: err}
		}()
	}

	seen := map[int]bool{}
	maxVersion := 0
	for i := 0; i < 8; i++ {
		r := <-results
		if r.err != nil {
			t.Fatalf("concurrent BuildMatte failed: %v", r.err)
		}
		if r.version <= 0 || seen[r.version] {
			t.Fatalf("version = %d, want positive and unique", r.version)
		}
		seen[r.version] = true
		if r.version > maxVersion {
			maxVersion = r.version
		}
	}
	info, err := p.Query("shot")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.MatteVersion != maxVersion {
		t.Fatalf("query version = %d, want %d", info.MatteVersion, maxVersion)
	}
}
