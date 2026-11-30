package task

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other2-01"
)

var xrBase = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

func xrRegister(t *testing.T, f *impl.XrAnchorFusion, device, mapID string) {
	t.Helper()
	if err := f.RegisterDevice(device, mapID); err != nil {
		t.Fatalf("RegisterDevice(%q, %q) failed: %v", device, mapID, err)
	}
}

func xrReport(t *testing.T, f *impl.XrAnchorFusion, device string, obs impl.AnchorPose) impl.Anchor {
	t.Helper()
	anchor, err := f.ReportAnchor(device, obs)
	if err != nil {
		t.Fatalf("ReportAnchor(%q, %q) failed: %v", device, obs.AnchorID, err)
	}
	return anchor
}

func TestRegisterDeviceValidatesInput(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	if err := f.RegisterDevice(" ", "m0"); !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("blank device error = %v, want ErrInvalidDevice", err)
	}
	if err := f.RegisterDevice("d0", "  "); !errors.Is(err, impl.ErrInvalidDevice) {
		t.Fatalf("blank map error = %v, want ErrInvalidDevice", err)
	}
	if err := f.RegisterDevice(" d0 ", " m0 "); err != nil {
		t.Fatalf("trimmed register failed: %v", err)
	}
	if err := f.RegisterDevice("d0", "m0"); err != nil {
		t.Fatalf("idempotent register failed: %v", err)
	}
	if err := f.RegisterDevice("d0", "m1"); !errors.Is(err, impl.ErrDeviceBound) {
		t.Fatalf("rebind device error = %v, want ErrDeviceBound", err)
	}
	state, err := f.State("m0")
	if err != nil {
		t.Fatalf("State(m0) failed: %v", err)
	}
	if state.Devices != 1 {
		t.Fatalf("device count = %d, want 1", state.Devices)
	}
	if devices := f.Devices("m0"); len(devices) != 1 || devices[0] != "d0" {
		t.Fatalf("Devices(m0) = %v, want [d0]", devices)
	}
}

func TestRegisterDeviceEnforcesLimits(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{MaxMaps: 1, MaxDevicesPerMap: 2})
	xrRegister(t, f, "d0", "m0")
	xrRegister(t, f, "d1", "m0")
	if err := f.RegisterDevice("d2", "m0"); !errors.Is(err, impl.ErrDeviceLimit) {
		t.Fatalf("device limit error = %v, want ErrDeviceLimit", err)
	}
	if err := f.RegisterDevice("d3", "m1"); !errors.Is(err, impl.ErrMapLimit) {
		t.Fatalf("map limit error = %v, want ErrMapLimit", err)
	}
	if err := f.RegisterDevice("d1", "m0"); err != nil {
		t.Fatalf("repeat register after limit failed: %v", err)
	}
}

func TestReportAnchorRejectsUnregisteredDevice(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	xrRegister(t, f, "d0", "m0")
	_, err := f.ReportAnchor("d1", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 1},
		Confidence: 1,
		At:         xrBase,
	})
	if !errors.Is(err, impl.ErrUnknownDevice) {
		t.Fatalf("unregistered report error = %v, want ErrUnknownDevice", err)
	}
	state, err := f.State("m0")
	if err != nil {
		t.Fatalf("State(m0) failed: %v", err)
	}
	if state.Observations != 0 || state.Anchors != 0 {
		t.Fatalf("state after rejected report = %+v, want zero observations", state)
	}
}

func TestReportAnchorRejectsInvalidObservation(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	xrRegister(t, f, "d0", "m0")
	cases := []impl.AnchorPose{
		{AnchorID: "", Pose: impl.Pose{}, Confidence: 1, At: xrBase},
		{AnchorID: "anchor-a", Pose: impl.Pose{}, Confidence: 0, At: xrBase},
		{AnchorID: "anchor-a", Pose: impl.Pose{}, Confidence: 1.25, At: xrBase},
		{AnchorID: "anchor-a", Pose: impl.Pose{X: math.Inf(1)}, Confidence: 1, At: xrBase},
		{AnchorID: "anchor-a", Pose: impl.Pose{}, Confidence: 1},
	}
	for i, obs := range cases {
		if _, err := f.ReportAnchor("d0", obs); !errors.Is(err, impl.ErrInvalidObservation) {
			t.Fatalf("case %d error = %v, want ErrInvalidObservation", i, err)
		}
	}
	fused, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse(m0) failed: %v", err)
	}
	if len(fused) != 0 {
		t.Fatalf("fused anchors = %d, want 0", len(fused))
	}
}

func TestReportAnchorFusesWeightedPoseAndConfidence(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{MergeDistance: 1})
	xrRegister(t, f, "d0", "m0")
	xrRegister(t, f, "d1", "m0")
	first := xrReport(t, f, "d0", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 0},
		Confidence: 1,
		At:         xrBase,
	})
	second := xrReport(t, f, "d1", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 0.5},
		Confidence: 0.5,
		At:         xrBase.Add(time.Second),
	})
	if second.ID != first.ID {
		t.Fatalf("fused ids differ: %q vs %q", second.ID, first.ID)
	}
	if len(second.Members) != 2 {
		t.Fatalf("members = %v, want 2 entries", second.Members)
	}
	if second.Observations != 2 {
		t.Fatalf("observations = %d, want 2", second.Observations)
	}
	wantX := (0*1.0 + 0.5*0.5) / 1.5
	if math.Abs(second.Pose.X-wantX) > 1e-9 {
		t.Fatalf("fused x = %v, want %v", second.Pose.X, wantX)
	}
	wantConfidence := (1.0*1.0 + 0.5*0.5) / 1.5
	if math.Abs(second.Confidence-wantConfidence) > 1e-9 {
		t.Fatalf("fused confidence = %v, want %v", second.Confidence, wantConfidence)
	}
	fused, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse(m0) failed: %v", err)
	}
	if len(fused) != 1 {
		t.Fatalf("fused anchors = %d, want 1", len(fused))
	}
	if math.Abs(fused[0].Pose.X-wantX) > 1e-9 {
		t.Fatalf("Fuse x = %v, want %v", fused[0].Pose.X, wantX)
	}
}

func TestFuseSeparatesDistantObservations(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{MergeDistance: 1})
	xrRegister(t, f, "d0", "m0")
	xrRegister(t, f, "d1", "m0")
	near := xrReport(t, f, "d0", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 0},
		Confidence: 1,
		At:         xrBase,
	})
	far := xrReport(t, f, "d1", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 100},
		Confidence: 1,
		At:         xrBase.Add(time.Second),
	})
	if far.ID == near.ID {
		t.Fatalf("distant observation merged into %q, want separate anchors", near.ID)
	}
	fused, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse(m0) failed: %v", err)
	}
	if len(fused) != 2 {
		t.Fatalf("fused anchors = %d, want 2", len(fused))
	}
	for _, anchor := range fused {
		if len(anchor.Members) != 1 || anchor.Observations != 1 {
			t.Fatalf("anchor %q = %+v, want one member and one observation", anchor.ID, anchor)
		}
	}
}

func TestFuseUnknownMapRejected(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	if _, err := f.Fuse("ghost"); !errors.Is(err, impl.ErrUnknownMap) {
		t.Fatalf("unknown map error = %v, want ErrUnknownMap", err)
	}
	xrRegister(t, f, "d0", "m0")
	fused, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse(m0) failed: %v", err)
	}
	if len(fused) != 0 {
		t.Fatalf("fused anchors = %d, want 0", len(fused))
	}
}

func TestFuseReturnsSortedAnchors(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{MaxAnchorsPerMap: 8})
	xrRegister(t, f, "d0", "m0")
	for i := 0; i < 3; i++ {
		xrReport(t, f, "d0", impl.AnchorPose{
			AnchorID:   fmt.Sprintf("local-%d", i),
			Pose:       impl.Pose{X: float64(i) * 100},
			Confidence: 1,
			At:         xrBase,
		})
	}
	fused, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse(m0) failed: %v", err)
	}
	if len(fused) != 3 {
		t.Fatalf("fused anchors = %d, want 3", len(fused))
	}
	ids := make([]string, 0, len(fused))
	for _, anchor := range fused {
		ids = append(ids, anchor.ID)
	}
	if !sort.StringsAreSorted(ids) {
		t.Fatalf("fused ids = %v, want ascending order", ids)
	}
	again, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("second Fuse(m0) failed: %v", err)
	}
	if len(again) != len(fused) {
		t.Fatalf("second fuse length = %d, want %d", len(again), len(fused))
	}
	for i := range again {
		if again[i].ID != fused[i].ID {
			t.Fatalf("second fuse id[%d] = %q, want %q", i, again[i].ID, fused[i].ID)
		}
	}
}

func TestBindValidatesAnchorAndIsIdempotent(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	xrRegister(t, f, "d0", "m0")
	anchor := xrReport(t, f, "d0", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{},
		Confidence: 1,
		At:         xrBase,
	})
	if err := f.Bind("d0", anchor.ID); err != nil {
		t.Fatalf("Bind(d0, %q) failed: %v", anchor.ID, err)
	}
	if err := f.Bind("d0", anchor.ID); err != nil {
		t.Fatalf("idempotent Bind failed: %v", err)
	}
	state, err := f.State("m0")
	if err != nil {
		t.Fatalf("State(m0) failed: %v", err)
	}
	if state.Bindings != 1 {
		t.Fatalf("bindings = %d, want 1", state.Bindings)
	}
	if err := f.Bind("ghost", anchor.ID); !errors.Is(err, impl.ErrUnknownDevice) {
		t.Fatalf("unknown device bind error = %v, want ErrUnknownDevice", err)
	}
	if err := f.Bind("d0", "missing-anchor"); !errors.Is(err, impl.ErrUnknownAnchor) {
		t.Fatalf("unknown anchor bind error = %v, want ErrUnknownAnchor", err)
	}
	if err := f.Unbind("d0", anchor.ID); err != nil {
		t.Fatalf("Unbind failed: %v", err)
	}
	state, err = f.State("m0")
	if err != nil {
		t.Fatalf("State(m0) after unbind failed: %v", err)
	}
	if state.Bindings != 0 {
		t.Fatalf("bindings after unbind = %d, want 0", state.Bindings)
	}
	if err := f.Unbind("d0", anchor.ID); !errors.Is(err, impl.ErrBindingNotFound) {
		t.Fatalf("second unbind error = %v, want ErrBindingNotFound", err)
	}
}

func TestRelocalizeValidatesInput(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	xrRegister(t, f, "d0", "m0")
	binding, err := f.Relocalize("d0", impl.Pose{X: 1, Y: 2, Z: 3})
	if err != nil {
		t.Fatalf("Relocalize failed: %v", err)
	}
	if binding.DeviceID != "d0" {
		t.Fatalf("binding device = %q, want d0", binding.DeviceID)
	}
	if binding.Pose.X != 1 || binding.Pose.Y != 2 || binding.Pose.Z != 3 {
		t.Fatalf("binding pose = %+v, want the supplied pose", binding.Pose)
	}
	if len(binding.Offsets) != 0 {
		t.Fatalf("offsets = %v, want empty", binding.Offsets)
	}
	if _, err := f.Relocalize("ghost", impl.Pose{}); !errors.Is(err, impl.ErrUnknownDevice) {
		t.Fatalf("unknown device relocalize error = %v, want ErrUnknownDevice", err)
	}
	if _, err := f.Relocalize("d0", impl.Pose{X: math.NaN()}); !errors.Is(err, impl.ErrInvalidPose) {
		t.Fatalf("invalid pose error = %v, want ErrInvalidPose", err)
	}
}

func TestStateReportsCountsAndMembers(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{MergeDistance: 1})
	xrRegister(t, f, "d0", "m0")
	xrRegister(t, f, "d1", "m0")
	anchor := xrReport(t, f, "d0", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 0},
		Confidence: 1,
		At:         xrBase,
	})
	xrReport(t, f, "d1", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 0.25},
		Confidence: 1,
		At:         xrBase.Add(time.Second),
	})
	if err := f.Bind("d0", anchor.ID); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	state, err := f.State("m0")
	if err != nil {
		t.Fatalf("State(m0) failed: %v", err)
	}
	if state.Devices != 2 || state.Anchors != 1 || state.Bindings != 1 || state.Observations != 2 {
		t.Fatalf("state = %+v, want devices=2 anchors=1 bindings=1 observations=2", state)
	}
	if state.Members[anchor.ID] != 2 {
		t.Fatalf("members[%q] = %d, want 2", anchor.ID, state.Members[anchor.ID])
	}
	if _, err := f.State("ghost"); !errors.Is(err, impl.ErrUnknownMap) {
		t.Fatalf("unknown map state error = %v, want ErrUnknownMap", err)
	}
}

func TestFuseEnforcesAnchorLimit(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{MaxAnchorsPerMap: 2})
	xrRegister(t, f, "d0", "m0")
	xrReport(t, f, "d0", impl.AnchorPose{AnchorID: "a0", Pose: impl.Pose{X: 0}, Confidence: 1, At: xrBase})
	xrReport(t, f, "d0", impl.AnchorPose{AnchorID: "a1", Pose: impl.Pose{X: 100}, Confidence: 1, At: xrBase})
	if _, err := f.ReportAnchor("d0", impl.AnchorPose{
		AnchorID:   "a2",
		Pose:       impl.Pose{X: 200},
		Confidence: 1,
		At:         xrBase,
	}); !errors.Is(err, impl.ErrAnchorLimit) {
		t.Fatalf("anchor limit error = %v, want ErrAnchorLimit", err)
	}
	fused, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse(m0) failed: %v", err)
	}
	if len(fused) != 2 {
		t.Fatalf("fused anchors = %d, want 2", len(fused))
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	config := impl.FusionConfig{MergeDistance: 1}
	f := impl.NewXrAnchorFusion(config)
	xrRegister(t, f, "d0", "m0")
	xrRegister(t, f, "d1", "m0")
	anchor := xrReport(t, f, "d0", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 1},
		Confidence: 1,
		At:         xrBase,
	})
	xrReport(t, f, "d1", impl.AnchorPose{
		AnchorID:   "anchor-a",
		Pose:       impl.Pose{X: 1.5},
		Confidence: 0.5,
		At:         xrBase.Add(time.Second),
	})
	if err := f.Bind("d0", anchor.ID); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	before, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse before snapshot failed: %v", err)
	}
	beforeState, err := f.State("m0")
	if err != nil {
		t.Fatalf("State before snapshot failed: %v", err)
	}
	payload, err := f.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewXrAnchorFusion(config)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse after restore failed: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("restored anchors = %d, want %d", len(after), len(before))
	}
	for i := range before {
		if after[i].ID != before[i].ID {
			t.Fatalf("restored id[%d] = %q, want %q", i, after[i].ID, before[i].ID)
		}
		if math.Abs(after[i].Pose.X-before[i].Pose.X) > 1e-9 {
			t.Fatalf("restored pose[%d] = %v, want %v", i, after[i].Pose.X, before[i].Pose.X)
		}
		if len(after[i].Members) != len(before[i].Members) {
			t.Fatalf("restored members[%d] = %v, want %v", i, after[i].Members, before[i].Members)
		}
	}
	afterState, err := restored.State("m0")
	if err != nil {
		t.Fatalf("State after restore failed: %v", err)
	}
	if afterState.Devices != beforeState.Devices ||
		afterState.Anchors != beforeState.Anchors ||
		afterState.Bindings != beforeState.Bindings ||
		afterState.Observations != beforeState.Observations {
		t.Fatalf("restored state = %+v, want %+v", afterState, beforeState)
	}
	if afterState.Members[before[0].ID] != beforeState.Members[before[0].ID] {
		t.Fatalf("restored member count = %d, want %d", afterState.Members[before[0].ID], beforeState.Members[before[0].ID])
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	xrRegister(t, f, "d0", "m0")
	xrReport(t, f, "d0", impl.AnchorPose{AnchorID: "anchor-a", Pose: impl.Pose{X: 4}, Confidence: 1, At: xrBase})
	before, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse before restore failed: %v", err)
	}
	if err := f.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	after, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse after rejected restore failed: %v", err)
	}
	if len(after) != len(before) || len(after) != 1 {
		t.Fatalf("anchors after rejected restore = %d, want 1", len(after))
	}
	if after[0].ID != before[0].ID {
		t.Fatalf("anchor after rejected restore = %q, want %q", after[0].ID, before[0].ID)
	}
}

func TestConcurrentReportsKeepOneObservationPerDevice(t *testing.T) {
	f := impl.NewXrAnchorFusion(impl.FusionConfig{})
	xrRegister(t, f, "d0", "m0")
	var wg sync.WaitGroup
	var errs [8]error
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = f.ReportAnchor("d0", impl.AnchorPose{
				AnchorID:   "anchor-a",
				Pose:       impl.Pose{X: float64(i)},
				Confidence: 1,
				At:         xrBase.Add(time.Duration(i) * time.Second),
			})
		}(i)
	}
	wg.Wait()
	_ = errs
	state, err := f.State("m0")
	if err != nil {
		t.Fatalf("State(m0) failed: %v", err)
	}
	if state.Observations != 1 {
		t.Fatalf("observations = %d, want 1", state.Observations)
	}
	fused, err := f.Fuse("m0")
	if err != nil {
		t.Fatalf("Fuse(m0) failed: %v", err)
	}
	if len(fused) != 1 {
		t.Fatalf("fused anchors = %d, want 1", len(fused))
	}
	if math.Abs(fused[0].Pose.X-7) > 1e-9 {
		t.Fatalf("fused x = %v, want 7 from the newest observation", fused[0].Pose.X)
	}
}
