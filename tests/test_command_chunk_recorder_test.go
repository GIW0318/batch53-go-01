package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-render2-02"
)

func newRecorder(cfg impl.RecorderConfig) *impl.CommandChunkRecorder {
	if cfg.MaxChunks <= 0 {
		cfg.MaxChunks = impl.DefaultMaxChunks
	}
	if cfg.MaxChunksPerFrame <= 0 {
		cfg.MaxChunksPerFrame = impl.DefaultMaxChunksPerFrame
	}
	if cfg.MaxDrawsPerChunk <= 0 {
		cfg.MaxDrawsPerChunk = impl.DefaultMaxDrawsPerChunk
	}
	if cfg.MaxSlots <= 0 {
		cfg.MaxSlots = impl.DefaultMaxSlots
	}
	if cfg.MaxStateDepth <= 0 {
		cfg.MaxStateDepth = impl.DefaultMaxStateDepth
	}
	return impl.NewCommandChunkRecorder(cfg)
}

func mustBegin(t *testing.T, r *impl.CommandChunkRecorder, pass string, base impl.StateKey) impl.ChunkID {
	t.Helper()
	id, err := r.BeginChunk(pass, base)
	if err != nil {
		t.Fatalf("BeginChunk(%q) failed: %v", pass, err)
	}
	if id == "" {
		t.Fatalf("BeginChunk(%q) returned an empty identifier", pass)
	}
	return id
}

func mustSeal(t *testing.T, r *impl.CommandChunkRecorder, id impl.ChunkID) impl.ChunkInfo {
	t.Helper()
	info, err := r.EndChunk(id)
	if err != nil {
		t.Fatalf("EndChunk(%s) failed: %v", id, err)
	}
	return info
}

func TestConfigDefaults(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	want := impl.RecorderConfig{
		MaxChunks:         impl.DefaultMaxChunks,
		MaxChunksPerFrame: impl.DefaultMaxChunksPerFrame,
		MaxDrawsPerChunk:  impl.DefaultMaxDrawsPerChunk,
		MaxSlots:          impl.DefaultMaxSlots,
		MaxStateDepth:     impl.DefaultMaxStateDepth,
	}
	if got := r.Config(); got != want {
		t.Fatalf("default config = %+v, want %+v", got, want)
	}
}

func TestBeginFrameAndBeginChunk(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	frame := r.BeginFrame()
	if frame < 1 {
		t.Fatalf("first frame = %d, want a positive frame number", frame)
	}
	base := impl.StateKey{BlendMode: 1, DepthWrite: true, CullMode: 2}
	first := mustBegin(t, r, "opaque", base)
	second := mustBegin(t, r, "shadow", impl.StateKey{})
	if first == second {
		t.Fatalf("two chunks share identifier %s", first)
	}

	state, err := r.Query(first)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Pass != "opaque" || state.Phase != impl.PhaseRecording {
		t.Fatalf("chunk state = %+v", state)
	}
	if state.Base != base || state.State != base {
		t.Fatalf("chunk base/state = %+v/%+v, want %+v", state.Base, state.State, base)
	}
	if state.Draws != 0 || state.Frame != frame || state.Queue != "" {
		t.Fatalf("fresh chunk = %+v", state)
	}
	stats := r.Stats()
	if stats.Recording != 2 || stats.Frame != frame || stats.Draws != 0 {
		t.Fatalf("stats = %+v", stats)
	}

	next := r.BeginFrame()
	if next != frame+1 {
		t.Fatalf("second frame = %d, want %d", next, frame+1)
	}
	if stats := r.Stats(); stats.Frame != next {
		t.Fatalf("stats frame = %d, want %d", stats.Frame, next)
	}
}

func TestBeginChunkRejectsInvalidInput(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})

	if _, err := r.BeginChunk("  ", impl.StateKey{}); !errors.Is(err, impl.ErrInvalidPass) {
		t.Fatalf("blank pass error = %v, want ErrInvalidPass", err)
	}
	if _, err := r.BeginChunk("opaque", impl.StateKey{BlendMode: 9}); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("bad blend error = %v, want ErrInvalidState", err)
	}
	if _, err := r.BeginChunk("opaque", impl.StateKey{CullMode: 7}); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("bad cull error = %v, want ErrInvalidState", err)
	}
	if _, err := r.Query("chunk-missing"); !errors.Is(err, impl.ErrChunkNotFound) {
		t.Fatalf("missing chunk error = %v, want ErrChunkNotFound", err)
	}
	if stats := r.Stats(); stats.Recording != 0 {
		t.Fatalf("rejected chunks were recorded: %+v", stats)
	}
}

func TestChunkLimitsPerFrameAndTotal(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{MaxChunks: 3, MaxChunksPerFrame: 2})
	r.BeginFrame()

	mustBegin(t, r, "first", impl.StateKey{})
	mustBegin(t, r, "second", impl.StateKey{})
	if _, err := r.BeginChunk("third", impl.StateKey{}); !errors.Is(err, impl.ErrFrameLimit) {
		t.Fatalf("third chunk in frame error = %v, want ErrFrameLimit", err)
	}

	r.BeginFrame()
	mustBegin(t, r, "third", impl.StateKey{})
	if _, err := r.BeginChunk("fourth", impl.StateKey{}); !errors.Is(err, impl.ErrChunkLimit) {
		t.Fatalf("fourth chunk error = %v, want ErrChunkLimit", err)
	}
}

func TestSetStateInheritsDeclaredBaseOnly(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{MaxStateDepth: 2})

	first := mustBegin(t, r, "p0", impl.StateKey{})
	if err := r.SetState(first, impl.StateKey{BlendMode: 2, DepthWrite: true, CullMode: 1}); err != nil {
		t.Fatalf("SetState(first) failed: %v", err)
	}

	base := impl.StateKey{BlendMode: 3, DepthWrite: false, CullMode: 2}
	second := mustBegin(t, r, "p1", base)
	state, err := r.Query(second)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.State != base {
		t.Fatalf("new chunk state = %+v, want declared base %+v", state.State, base)
	}

	if err := r.SetState(second, impl.StateKey{BlendMode: 9}); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("bad blend error = %v, want ErrInvalidState", err)
	}
	if err := r.SetState(second, impl.StateKey{CullMode: 8}); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("bad cull error = %v, want ErrInvalidState", err)
	}
	if err := r.SetState(second, impl.StateKey{BlendMode: 1, DepthWrite: true, CullMode: 1}); err != nil {
		t.Fatalf("second state change failed: %v", err)
	}
	if err := r.SetState(second, impl.StateKey{BlendMode: 0, DepthWrite: false, CullMode: 0}); !errors.Is(err, impl.ErrStateDepth) {
		t.Fatalf("depth limit error = %v, want ErrStateDepth", err)
	}

	mustSeal(t, r, second)
	if err := r.SetState(second, impl.StateKey{}); !errors.Is(err, impl.ErrNotRecording) {
		t.Fatalf("sealed SetState error = %v, want ErrNotRecording", err)
	}
}

func TestBindResourceValidatesSlotsAndGenerations(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{MaxSlots: 2})
	if err := r.RegisterResource("  ", 1); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank resource error = %v, want ErrInvalidResource", err)
	}
	if err := r.RegisterResource("albedo", 0); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("zero generation error = %v, want ErrInvalidResource", err)
	}
	if err := r.RegisterResource("albedo", 1); err != nil {
		t.Fatalf("RegisterResource(albedo,1) failed: %v", err)
	}
	if err := r.RegisterResource("albedo", 1); !errors.Is(err, impl.ErrStaleResource) {
		t.Fatalf("repeated generation error = %v, want ErrStaleResource", err)
	}
	if err := r.RegisterResource("normal", 3); err != nil {
		t.Fatalf("RegisterResource(normal,3) failed: %v", err)
	}

	id := mustBegin(t, r, "opaque", impl.StateKey{})
	if err := r.BindResource(id, -1, impl.ResourceRef{Name: "albedo", Generation: 1}); !errors.Is(err, impl.ErrInvalidSlot) {
		t.Fatalf("negative slot error = %v, want ErrInvalidSlot", err)
	}
	if err := r.BindResource(id, 2, impl.ResourceRef{Name: "albedo", Generation: 1}); !errors.Is(err, impl.ErrInvalidSlot) {
		t.Fatalf("oversized slot error = %v, want ErrInvalidSlot", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "", Generation: 1}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank bind error = %v, want ErrInvalidResource", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "albedo", Generation: 0}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("zero bind generation error = %v, want ErrInvalidResource", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "albedo", Generation: 1, Kind: "albedo"}); err != nil {
		t.Fatalf("bind slot 0 failed: %v", err)
	}
	if err := r.BindResource(id, 1, impl.ResourceRef{Name: "normal", Generation: 3, Kind: "normal"}); err != nil {
		t.Fatalf("bind slot 1 failed: %v", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "albedo", Generation: 1, Kind: "texture"}); err != nil {
		t.Fatalf("rebind slot 0 failed: %v", err)
	}

	state, err := r.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(state.Resources) != 2 {
		t.Fatalf("resources = %+v, want two entries", state.Resources)
	}
	if state.Resources[0].Name != "albedo" || state.Resources[0].Kind != "texture" {
		t.Fatalf("slot 0 = %+v", state.Resources[0])
	}
	if state.Resources[1].Name != "normal" || state.Resources[1].Generation != 3 {
		t.Fatalf("slot 1 = %+v", state.Resources[1])
	}

	if err := r.RegisterResource("albedo", 2); err != nil {
		t.Fatalf("generation bump failed: %v", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "albedo", Generation: 1}); !errors.Is(err, impl.ErrStaleResource) {
		t.Fatalf("stale bind error = %v, want ErrStaleResource", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "albedo", Generation: 2}); err != nil {
		t.Fatalf("fresh bind failed: %v", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "missing", Generation: 1}); !errors.Is(err, impl.ErrStaleResource) {
		t.Fatalf("unknown resource error = %v, want ErrStaleResource", err)
	}
}

func TestRecordDrawValidatesAndCaps(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{MaxDrawsPerChunk: 2})
	id := mustBegin(t, r, "opaque", impl.StateKey{})

	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 0, Instances: 1}); !errors.Is(err, impl.ErrInvalidDraw) {
		t.Fatalf("zero vertices error = %v, want ErrInvalidDraw", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 0}); !errors.Is(err, impl.ErrInvalidDraw) {
		t.Fatalf("zero instances error = %v, want ErrInvalidDraw", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: -3, Instances: 1}); !errors.Is(err, impl.ErrInvalidDraw) {
		t.Fatalf("negative vertices error = %v, want ErrInvalidDraw", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("first draw failed: %v", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 6, Instances: 2}); err != nil {
		t.Fatalf("second draw failed: %v", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); !errors.Is(err, impl.ErrDrawLimit) {
		t.Fatalf("third draw error = %v, want ErrDrawLimit", err)
	}
	state, err := r.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Draws != 2 {
		t.Fatalf("draw count = %d, want 2", state.Draws)
	}
	if err := r.RecordDraw("chunk-missing", impl.DrawCall{Vertices: 3, Instances: 1}); !errors.Is(err, impl.ErrChunkNotFound) {
		t.Fatalf("missing chunk draw error = %v, want ErrChunkNotFound", err)
	}
}

func TestEndChunkSealsAndBlocksRecording(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	id := mustBegin(t, r, "opaque", impl.StateKey{BlendMode: 1})
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("first draw failed: %v", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 6, Instances: 1}); err != nil {
		t.Fatalf("second draw failed: %v", err)
	}

	info := mustSeal(t, r, id)
	if info.ID != id || info.Pass != "opaque" || info.Draws != 2 {
		t.Fatalf("chunk info = %+v", info)
	}
	state, err := r.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Phase != impl.PhaseSealed {
		t.Fatalf("phase = %q, want %q", state.Phase, impl.PhaseSealed)
	}
	if _, err := r.EndChunk(id); !errors.Is(err, impl.ErrNotRecording) {
		t.Fatalf("second seal error = %v, want ErrNotRecording", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); !errors.Is(err, impl.ErrNotRecording) {
		t.Fatalf("sealed draw error = %v, want ErrNotRecording", err)
	}
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "albedo", Generation: 1}); !errors.Is(err, impl.ErrNotRecording) {
		t.Fatalf("sealed bind error = %v, want ErrNotRecording", err)
	}
}

func TestEmptyChunkSealsAndRetires(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	id := mustBegin(t, r, "empty", impl.StateKey{})

	info := mustSeal(t, r, id)
	if info.Draws != 0 {
		t.Fatalf("empty chunk draws = %d, want 0", info.Draws)
	}
	state, err := r.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Phase != impl.PhaseSealed {
		t.Fatalf("empty chunk phase = %q, want sealed", state.Phase)
	}

	if err := r.Retire(id); err != nil {
		t.Fatalf("Retire failed: %v", err)
	}
	state, err = r.Query(id)
	if err != nil {
		t.Fatalf("Query after retire failed: %v", err)
	}
	if state.Phase != impl.PhaseRetired {
		t.Fatalf("retired phase = %q, want retired", state.Phase)
	}
	if stats := r.Stats(); stats.Retired != 1 || stats.Sealed != 0 {
		t.Fatalf("stats after retire = %+v", stats)
	}

	recording := mustBegin(t, r, "live", impl.StateKey{})
	if err := r.Retire(recording); !errors.Is(err, impl.ErrInvalidPhase) {
		t.Fatalf("retire recording error = %v, want ErrInvalidPhase", err)
	}
}

func TestSubmitRequiresSealedChunk(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	first := mustBegin(t, r, "opaque", impl.StateKey{})
	if err := r.RecordDraw(first, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("first draw failed: %v", err)
	}
	mustSeal(t, r, first)

	if err := r.Submit(first, "gfx"); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	state, err := r.Query(first)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Phase != impl.PhaseSubmitted || state.Queue != "gfx" {
		t.Fatalf("submitted state = %+v", state)
	}
	if err := r.Submit(first, "gfx"); !errors.Is(err, impl.ErrNotSealed) {
		t.Fatalf("repeat submit error = %v, want ErrNotSealed", err)
	}

	live := mustBegin(t, r, "live", impl.StateKey{})
	if err := r.Submit(live, "gfx"); !errors.Is(err, impl.ErrNotSealed) {
		t.Fatalf("recording submit error = %v, want ErrNotSealed", err)
	}

	second := mustBegin(t, r, "shadow", impl.StateKey{})
	if err := r.RecordDraw(second, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("second draw failed: %v", err)
	}
	mustSeal(t, r, second)
	if err := r.Submit(second, "  "); !errors.Is(err, impl.ErrInvalidQueue) {
		t.Fatalf("blank queue error = %v, want ErrInvalidQueue", err)
	}
	if state, err := r.Query(second); err != nil || state.Phase != impl.PhaseSealed {
		t.Fatalf("blank queue changed phase: %+v err=%v", state, err)
	}
	if err := r.Submit(second, "gfx"); err != nil {
		t.Fatalf("second Submit failed: %v", err)
	}

	stats := r.Stats()
	if stats.Submitted != 2 || stats.Draws != 2 {
		t.Fatalf("stats = %+v, want 2 submitted and 2 draws", stats)
	}
}

func TestSubmitRejectsStaleResourceGeneration(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	if err := r.RegisterResource("albedo", 1); err != nil {
		t.Fatalf("RegisterResource failed: %v", err)
	}
	id := mustBegin(t, r, "opaque", impl.StateKey{})
	if err := r.BindResource(id, 0, impl.ResourceRef{Name: "albedo", Generation: 1}); err != nil {
		t.Fatalf("BindResource failed: %v", err)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("RecordDraw failed: %v", err)
	}
	mustSeal(t, r, id)

	if err := r.RegisterResource("albedo", 2); err != nil {
		t.Fatalf("generation bump failed: %v", err)
	}
	if err := r.Submit(id, "gfx"); !errors.Is(err, impl.ErrStaleResource) {
		t.Fatalf("stale submit error = %v, want ErrStaleResource", err)
	}
	state, err := r.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Phase != impl.PhaseInvalid || state.Reason == "" {
		t.Fatalf("stale chunk state = %+v, want invalid with reason", state)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); err == nil {
		t.Fatalf("invalid chunk accepted a draw")
	}
	if stats := r.Stats(); stats.Invalid != 1 || stats.Submitted != 0 {
		t.Fatalf("stats = %+v, want one invalid chunk", stats)
	}
}

func TestReuseResetsRecordingPosition(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	id := mustBegin(t, r, "opaque", impl.StateKey{})
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("RecordDraw failed: %v", err)
	}
	mustSeal(t, r, id)
	if err := r.Submit(id, "gfx"); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if err := r.Retire(id); err != nil {
		t.Fatalf("Retire failed: %v", err)
	}

	if err := r.Reuse(id); err != nil {
		t.Fatalf("Reuse failed: %v", err)
	}
	state, err := r.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Phase != impl.PhaseRecording || state.Draws != 0 || state.Queue != "" {
		t.Fatalf("reused state = %+v", state)
	}
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 6, Instances: 1}); err != nil {
		t.Fatalf("draw after reuse failed: %v", err)
	}
	info := mustSeal(t, r, id)
	if info.Draws != 1 {
		t.Fatalf("reused chunk draws = %d, want 1", info.Draws)
	}

	if err := r.Reuse(id); !errors.Is(err, impl.ErrInvalidPhase) {
		t.Fatalf("reuse sealed error = %v, want ErrInvalidPhase", err)
	}
	live := mustBegin(t, r, "live", impl.StateKey{})
	if err := r.Reuse(live); !errors.Is(err, impl.ErrInvalidPhase) {
		t.Fatalf("reuse recording error = %v, want ErrInvalidPhase", err)
	}
}

func TestInvalidateRequiresReasonAndBlocksSubmit(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	id := mustBegin(t, r, "opaque", impl.StateKey{})
	if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("RecordDraw failed: %v", err)
	}
	mustSeal(t, r, id)

	if err := r.Invalidate(id, "  "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if state, err := r.Query(id); err != nil || state.Phase != impl.PhaseSealed {
		t.Fatalf("blank reason changed phase: %+v err=%v", state, err)
	}
	if err := r.Invalidate(id, "device lost"); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	state, err := r.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Phase != impl.PhaseInvalid || state.Reason != "device lost" {
		t.Fatalf("invalid state = %+v", state)
	}
	if err := r.Submit(id, "gfx"); err == nil {
		t.Fatalf("invalid chunk was submitted")
	}
	if err := r.Reuse(id); !errors.Is(err, impl.ErrInvalidPhase) {
		t.Fatalf("reuse invalid error = %v, want ErrInvalidPhase", err)
	}
	if err := r.Invalidate("chunk-missing", "x"); !errors.Is(err, impl.ErrChunkNotFound) {
		t.Fatalf("missing invalidate error = %v, want ErrChunkNotFound", err)
	}
}

func TestSnapshotRestorePhasesAndMalformedPayload(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	r.BeginFrame()

	submitted := mustBegin(t, r, "opaque", impl.StateKey{BlendMode: 1})
	if err := r.RecordDraw(submitted, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("RecordDraw failed: %v", err)
	}
	if err := r.RecordDraw(submitted, impl.DrawCall{Vertices: 6, Instances: 1}); err != nil {
		t.Fatalf("RecordDraw failed: %v", err)
	}
	mustSeal(t, r, submitted)
	if err := r.Submit(submitted, "gfx"); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	sealed := mustBegin(t, r, "shadow", impl.StateKey{BlendMode: 2})
	if err := r.RecordDraw(sealed, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
		t.Fatalf("RecordDraw failed: %v", err)
	}
	mustSeal(t, r, sealed)

	before := r.Stats()
	payload, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	if err := r.Invalidate(submitted, "test"); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if err := r.Retire(sealed); err != nil {
		t.Fatalf("Retire failed: %v", err)
	}

	if err := r.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	first, err := r.Query(submitted)
	if err != nil {
		t.Fatalf("Query submitted failed: %v", err)
	}
	if first.Phase != impl.PhaseSubmitted || first.Queue != "gfx" {
		t.Fatalf("restored submitted chunk = %+v", first)
	}
	second, err := r.Query(sealed)
	if err != nil {
		t.Fatalf("Query sealed failed: %v", err)
	}
	if second.Phase != impl.PhaseSealed || second.Queue != "" {
		t.Fatalf("restored sealed chunk = %+v", second)
	}
	if got := r.Stats(); got != before {
		t.Fatalf("restored stats = %+v, want %+v", got, before)
	}

	for _, bad := range [][]byte{nil, []byte("{"), []byte(`{"version":99}`)} {
		if err := r.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error = %v, want ErrBadSnapshot", bad, err)
		}
	}
	again, err := r.Query(submitted)
	if err != nil {
		t.Fatalf("Query after failed restore: %v", err)
	}
	if again.Phase != impl.PhaseSubmitted {
		t.Fatalf("failed restore damaged phase: %+v", again)
	}
}

func TestConcurrentRecording(t *testing.T) {
	r := newRecorder(impl.RecorderConfig{})
	r.BeginFrame()

	var wg sync.WaitGroup
	ids := make(chan impl.ChunkID, 8)
	failures := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id, err := r.BeginChunk("pass", impl.StateKey{BlendMode: n % 4})
			if err != nil {
				failures <- err
				return
			}
			ids <- id
			if err := r.SetState(id, impl.StateKey{BlendMode: (n + 1) % 4, DepthWrite: n%2 == 0, CullMode: n % 3}); err != nil {
				failures <- err
				return
			}
			if err := r.RecordDraw(id, impl.DrawCall{Vertices: 3, Instances: 1}); err != nil {
				failures <- err
				return
			}
			info, err := r.EndChunk(id)
			if err != nil {
				failures <- err
				return
			}
			if info.Draws != 1 {
				failures <- errors.New("sealed chunk reported wrong draw count")
				return
			}
			if _, err := r.Query(id); err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(ids)
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent recording failed: %v", err)
	}

	seen := make(map[impl.ChunkID]bool)
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate chunk identifier %s", id)
		}
		seen[id] = true
	}
	if len(seen) != 8 {
		t.Fatalf("recorded %d chunks, want 8", len(seen))
	}
	stats := r.Stats()
	if stats.Recording != 0 || stats.Sealed != 8 || stats.Submitted != 0 || stats.Draws != 8 {
		t.Fatalf("stats = %+v, want 8 sealed chunks and 8 draws", stats)
	}
}
