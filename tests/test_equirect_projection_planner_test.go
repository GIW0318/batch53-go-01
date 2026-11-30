package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-av-03"
)

func newProjectionPlanner() *impl.EquirectProjectionPlanner {
	return impl.NewEquirectProjectionPlanner(impl.ProjectionConfig{
		MaxFaceSize: 64,
		MaxPadding:  8,
		MaxLevels:   4,
		FaceBudget:  1024,
		MaxPoleRows: 32,
	})
}

func layoutOK(t *testing.T, p *impl.EquirectProjectionPlanner, l impl.ProjectionLayout) {
	t.Helper()
	if err := p.SetLayout(l); err != nil {
		t.Fatalf("SetLayout(%+v) failed: %v", l, err)
	}
}

func faceOK(t *testing.T, p *impl.EquirectProjectionPlanner, id impl.FaceID) impl.FaceInfo {
	t.Helper()
	info, err := p.ProjectFace(id)
	if err != nil {
		t.Fatalf("ProjectFace(%s) failed: %v", id, err)
	}
	return info
}

func TestSetLayoutRejectsInvalidValues(t *testing.T) {
	p := newProjectionPlanner()
	cases := []impl.ProjectionLayout{
		{FaceSize: 4, Padding: 0, Levels: 1},
		{FaceSize: 65, Padding: 0, Levels: 1},
		{FaceSize: 8, Padding: -1, Levels: 1},
		{FaceSize: 8, Padding: 9, Levels: 1},
		{FaceSize: 8, Padding: 0, Levels: 0},
		{FaceSize: 8, Padding: 0, Levels: 5},
	}
	for _, l := range cases {
		if err := p.SetLayout(l); !errors.Is(err, impl.ErrInvalidLayout) {
			t.Fatalf("SetLayout(%+v) error = %v, want ErrInvalidLayout", l, err)
		}
	}
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 2, Levels: 3})
}

func TestProjectFaceRequiresLayout(t *testing.T) {
	p := newProjectionPlanner()
	if _, err := p.ProjectFace(impl.FacePosX); !errors.Is(err, impl.ErrNoLayout) {
		t.Fatalf("ProjectFace without layout error = %v, want ErrNoLayout", err)
	}
	if _, err := p.SeamPadding(); !errors.Is(err, impl.ErrNoLayout) {
		t.Fatalf("SeamPadding without layout error = %v, want ErrNoLayout", err)
	}
	if err := p.Validate(); !errors.Is(err, impl.ErrNoLayout) {
		t.Fatalf("Validate without layout error = %v, want ErrNoLayout", err)
	}
}

func TestProjectFaceRejectsUnknownFace(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	if _, err := p.ProjectFace(impl.FaceID("up")); !errors.Is(err, impl.ErrUnknownFace) {
		t.Fatalf("unknown face error = %v, want ErrUnknownFace", err)
	}
	if _, err := p.Query(impl.FaceID("up")); !errors.Is(err, impl.ErrUnknownFace) {
		t.Fatalf("unknown query error = %v, want ErrUnknownFace", err)
	}
}

func TestProjectFaceRejectsDuplicateFace(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	first := faceOK(t, p, impl.FacePosX)
	if _, err := p.ProjectFace(impl.FacePosX); !errors.Is(err, impl.ErrDuplicateFace) {
		t.Fatalf("duplicate face error = %v, want ErrDuplicateFace", err)
	}
	info, err := p.Query(impl.FacePosX)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.Version != first.Version || info.Samples != 64 {
		t.Fatalf("face changed after duplicate = %+v, want %+v", info, first)
	}
}

func TestProjectFaceBudgetEnforced(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 40, Padding: 1, Levels: 2})
	if _, err := p.ProjectFace(impl.FacePosX); !errors.Is(err, impl.ErrBudgetExceeded) {
		t.Fatalf("oversized face error = %v, want ErrBudgetExceeded", err)
	}
	faces, err := p.FaceMap()
	if err != nil {
		t.Fatalf("FaceMap failed: %v", err)
	}
	if len(faces) != 0 {
		t.Fatalf("face table = %d entries, want empty", len(faces))
	}
}

func TestProjectFaceVersionsIncrease(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	first := faceOK(t, p, impl.FacePosX)
	second := faceOK(t, p, impl.FaceNegX)
	third := faceOK(t, p, impl.FacePosY)
	if !(first.Version < second.Version && second.Version < third.Version) {
		t.Fatalf("versions = %d,%d,%d, want increasing", first.Version, second.Version, third.Version)
	}
	info, err := p.Query(impl.FaceNegX)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.Version != second.Version || info.Size != 8 || info.Samples != 64 {
		t.Fatalf("queried face = %+v, want %+v", info, second)
	}
}

func TestFaceMapReturnsCopy(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	faceOK(t, p, impl.FacePosX)
	faceOK(t, p, impl.FaceNegX)

	first, err := p.FaceMap()
	if err != nil {
		t.Fatalf("FaceMap failed: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("face map = %d entries, want 2", len(first))
	}
	delete(first, impl.FacePosX)
	first[impl.FacePosZ] = impl.FaceInfo{ID: impl.FacePosZ, Size: 999}

	second, err := p.FaceMap()
	if err != nil {
		t.Fatalf("second FaceMap failed: %v", err)
	}
	if len(second) != 2 {
		t.Fatalf("second face map = %d entries, want 2", len(second))
	}
	if _, ok := second[impl.FacePosX]; !ok {
		t.Fatalf("face px disappeared from planner")
	}
	if _, ok := second[impl.FacePosZ]; ok {
		t.Fatalf("face pz leaked into planner")
	}
}

func TestValidateDetectsMissingFaces(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	for _, id := range impl.AllFaces[:5] {
		faceOK(t, p, id)
	}
	if err := p.Validate(); !errors.Is(err, impl.ErrMissingFace) {
		t.Fatalf("validate with five faces error = %v, want ErrMissingFace", err)
	}
	faceOK(t, p, impl.AllFaces[5])
	if err := p.Validate(); err != nil {
		t.Fatalf("validate with six faces failed: %v", err)
	}
}

func TestSeamPaddingCoversEveryEdge(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 3, Levels: 2})
	edges, err := p.SeamPadding()
	if err != nil {
		t.Fatalf("SeamPadding failed: %v", err)
	}
	if len(edges) != 24 {
		t.Fatalf("seam edges = %d, want 24", len(edges))
	}
	perFace := map[impl.FaceID]int{}
	for _, e := range edges {
		if e.Width != 3 {
			t.Fatalf("edge %s/%d width = %d, want 3", e.Face, e.Side, e.Width)
		}
		perFace[e.Face]++
	}
	for _, id := range impl.AllFaces {
		if perFace[id] != impl.FaceSides {
			t.Fatalf("face %s has %d edges, want %d", id, perFace[id], impl.FaceSides)
		}
	}
}

func TestPoleFilterValidatesRows(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	if _, err := p.PoleFilter(0); !errors.Is(err, impl.ErrInvalidPoleRows) {
		t.Fatalf("zero rows error = %v, want ErrInvalidPoleRows", err)
	}
	if _, err := p.PoleFilter(33); !errors.Is(err, impl.ErrInvalidPoleRows) {
		t.Fatalf("too many rows error = %v, want ErrInvalidPoleRows", err)
	}
	plan, err := p.PoleFilter(8)
	if err != nil {
		t.Fatalf("PoleFilter(8) failed: %v", err)
	}
	if plan.Rows != 8 {
		t.Fatalf("plan rows = %d, want 8", plan.Rows)
	}
	if plan.CapRows <= 0 || plan.SamplesPerRow <= 0 {
		t.Fatalf("plan = %+v, want positive cap and samples", plan)
	}
}

func TestLodScalesWithFieldOfView(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 4})
	narrow, err := p.LodForViewport(impl.Viewport{YawDeg: 0, PitchDeg: 0, FovDeg: 20})
	if err != nil {
		t.Fatalf("LodForViewport(20) failed: %v", err)
	}
	wide, err := p.LodForViewport(impl.Viewport{YawDeg: 0, PitchDeg: 0, FovDeg: 120})
	if err != nil {
		t.Fatalf("LodForViewport(120) failed: %v", err)
	}
	if narrow <= wide {
		t.Fatalf("lod narrow = %d, wide = %d, want narrow > wide", narrow, wide)
	}
	if narrow < 0 || narrow >= 4 || wide < 0 || wide >= 4 {
		t.Fatalf("lod values = %d/%d, want within 0..3", narrow, wide)
	}
}

func TestLodRejectsInvalidViewport(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	views := []impl.Viewport{
		{YawDeg: 0, PitchDeg: 0, FovDeg: 0},
		{YawDeg: 0, PitchDeg: 0, FovDeg: 180},
		{YawDeg: 0, PitchDeg: 0, FovDeg: -1},
		{YawDeg: 200, PitchDeg: 0, FovDeg: 60},
		{YawDeg: 0, PitchDeg: 100, FovDeg: 60},
	}
	for _, vp := range views {
		if _, err := p.LodForViewport(vp); !errors.Is(err, impl.ErrInvalidViewport) {
			t.Fatalf("LodForViewport(%+v) error = %v, want ErrInvalidViewport", vp, err)
		}
	}
}

func TestSnapshotRestorePreservesFaces(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 2, Levels: 3})
	faceOK(t, p, impl.FacePosX)
	faceOK(t, p, impl.FacePosY)
	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	q := newProjectionPlanner()
	if err := q.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	info, err := q.Query(impl.FacePosX)
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if info.Size != 8 || info.Samples != 64 || info.Version != 1 {
		t.Fatalf("restored face = %+v", info)
	}
	faces, err := q.FaceMap()
	if err != nil {
		t.Fatalf("FaceMap failed: %v", err)
	}
	if len(faces) != 2 {
		t.Fatalf("restored faces = %d, want 2", len(faces))
	}
	next := faceOK(t, q, impl.FacePosZ)
	if next.Version <= info.Version {
		t.Fatalf("next version = %d, want above %d", next.Version, info.Version)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})
	faceOK(t, p, impl.FacePosX)
	if _, err := p.Snapshot(); err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := p.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	faces, err := p.FaceMap()
	if err != nil {
		t.Fatalf("FaceMap failed: %v", err)
	}
	if len(faces) != 1 {
		t.Fatalf("faces after failed restore = %d, want 1", len(faces))
	}
	info, err := p.Query(impl.FacePosX)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.Version != 1 {
		t.Fatalf("face version after failed restore = %d, want 1", info.Version)
	}
}

func TestConcurrentProjectFaces(t *testing.T) {
	p := newProjectionPlanner()
	layoutOK(t, p, impl.ProjectionLayout{FaceSize: 8, Padding: 1, Levels: 2})

	type result struct {
		info impl.FaceInfo
		err  error
	}
	results := make(chan result, len(impl.AllFaces))
	for _, id := range impl.AllFaces {
		face := id
		go func() {
			info, err := p.ProjectFace(face)
			results <- result{info: info, err: err}
		}()
	}

	seen := map[int]bool{}
	for range impl.AllFaces {
		r := <-results
		if r.err != nil {
			t.Fatalf("concurrent ProjectFace failed: %v", r.err)
		}
		if r.info.Version <= 0 || seen[r.info.Version] {
			t.Fatalf("version = %d, want positive and unique", r.info.Version)
		}
		seen[r.info.Version] = true
	}
	if len(seen) != 6 {
		t.Fatalf("versions = %d, want 6", len(seen))
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate after concurrent projection failed: %v", err)
	}
}
