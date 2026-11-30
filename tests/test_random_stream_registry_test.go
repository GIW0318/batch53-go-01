package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-dev2-04"
)

func newRegistry() *impl.StreamRegistry {
	return impl.NewStreamRegistry(10)
}

func openStream(t *testing.T, r *impl.StreamRegistry, domain, owner string, seed uint64) impl.StreamID {
	t.Helper()
	id, err := r.OpenStream(domain, owner, seed)
	if err != nil {
		t.Fatalf("OpenStream(%s,%s) failed: %v", domain, owner, err)
	}
	return id
}

func streamState(t *testing.T, r *impl.StreamRegistry, id impl.StreamID) impl.StreamState {
	t.Helper()
	state, err := r.State(id)
	if err != nil {
		t.Fatalf("State(%s) failed: %v", id, err)
	}
	return state
}

func drawValues(t *testing.T, r *impl.StreamRegistry, id impl.StreamID, n int) []uint64 {
	t.Helper()
	values, err := r.Draw(id, n)
	if err != nil {
		t.Fatalf("Draw(%s,%d) failed: %v", id, n, err)
	}
	if len(values) != n {
		t.Fatalf("Draw(%s,%d) returned %d values", id, n, len(values))
	}
	return values
}

func TestOpenStreamRejectsBlankDomainOrOwner(t *testing.T) {
	r := newRegistry()
	if _, err := r.OpenStream("", "owner", 1); !errors.Is(err, impl.ErrInvalidDomain) {
		t.Fatalf("blank domain error = %v, want ErrInvalidDomain", err)
	}
	if _, err := r.OpenStream("battle", "  ", 1); !errors.Is(err, impl.ErrInvalidOwner) {
		t.Fatalf("blank owner error = %v, want ErrInvalidOwner", err)
	}
}

func TestOpenStreamAssignsDistinctIdentifiersAndLists(t *testing.T) {
	r := newRegistry()
	first := openStream(t, r, impl.DomainBattle, "stage-1", 42)
	second := openStream(t, r, impl.DomainBattle, "stage-1", 42)
	if first == second {
		t.Fatalf("two streams share identifier %s", first)
	}
	list, err := r.Streams(impl.DomainBattle)
	if err != nil {
		t.Fatalf("Streams failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("battle stream count = %d, want 2", len(list))
	}
	if !(string(list[0].ID) < string(list[1].ID)) {
		t.Fatalf("streams order = %v, want ascending", list)
	}
	for _, info := range list {
		if info.Domain != impl.DomainBattle || info.Counter != 0 || info.Draws != 0 {
			t.Fatalf("fresh stream info = %+v, want untouched battle stream", info)
		}
	}
}

func TestOpenStreamEnforcesStreamCap(t *testing.T) {
	r := impl.NewStreamRegistry(2)
	openStream(t, r, impl.DomainBattle, "a", 1)
	openStream(t, r, impl.DomainLoot, "b", 2)
	if _, err := r.OpenStream(impl.DomainSpawn, "c", 3); !errors.Is(err, impl.ErrStreamCap) {
		t.Fatalf("third stream error = %v, want ErrStreamCap", err)
	}
	list, err := r.Streams(impl.DomainSpawn)
	if err != nil {
		t.Fatalf("Streams failed: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("spawn streams = %d, want 0", len(list))
	}
}

func TestForkDoesNotAdvanceParent(t *testing.T) {
	r := newRegistry()
	parent := openStream(t, r, impl.DomainBattle, "stage-1", 7)
	child, err := r.Fork(parent, impl.DomainLoot)
	if err != nil {
		t.Fatalf("Fork failed: %v", err)
	}
	state := streamState(t, r, parent)
	if state.Counter != 0 || state.Draws != 0 {
		t.Fatalf("parent after fork = counter %d draws %d, want 0/0", state.Counter, state.Draws)
	}
	childState := streamState(t, r, child)
	if childState.Counter != 0 || childState.Domain != impl.DomainLoot {
		t.Fatalf("child state = %+v, want fresh loot stream", childState)
	}
	list, err := r.Streams(impl.DomainLoot)
	if err != nil {
		t.Fatalf("Streams failed: %v", err)
	}
	if len(list) != 1 || list[0].ID != child || list[0].Parent != parent {
		t.Fatalf("loot streams = %+v, want child %s of %s", list, child, parent)
	}
}

func TestForkRejectsUnknownParentOrBlankDomain(t *testing.T) {
	r := newRegistry()
	if _, err := r.Fork("missing", impl.DomainLoot); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown parent error = %v, want ErrStreamNotFound", err)
	}
	parent := openStream(t, r, impl.DomainBattle, "stage-1", 7)
	if _, err := r.Fork(parent, ""); !errors.Is(err, impl.ErrInvalidDomain) {
		t.Fatalf("blank child domain error = %v, want ErrInvalidDomain", err)
	}
}

func TestDrawAdvancesCounterAndDrawCount(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 11)
	drawValues(t, r, stream, 3)
	state := streamState(t, r, stream)
	if state.Counter != 3 || state.Draws != 1 {
		t.Fatalf("state after draw = counter %d draws %d, want 3/1", state.Counter, state.Draws)
	}
	drawValues(t, r, stream, 2)
	state = streamState(t, r, stream)
	if state.Counter != 5 || state.Draws != 2 {
		t.Fatalf("state after second draw = counter %d draws %d, want 5/2", state.Counter, state.Draws)
	}
}

func TestDrawRejectsNonPositiveCount(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 11)
	if _, err := r.Draw(stream, 0); !errors.Is(err, impl.ErrInvalidCount) {
		t.Fatalf("zero count error = %v, want ErrInvalidCount", err)
	}
	if _, err := r.Draw(stream, -1); !errors.Is(err, impl.ErrInvalidCount) {
		t.Fatalf("negative count error = %v, want ErrInvalidCount", err)
	}
	if state := streamState(t, r, stream); state.Counter != 0 || state.Draws != 0 {
		t.Fatalf("state after rejected draws = counter %d draws %d, want 0/0", state.Counter, state.Draws)
	}
}

func TestDrawRespectsDrawCap(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 11)
	if err := r.SetDrawCap(stream, 2); err != nil {
		t.Fatalf("SetDrawCap failed: %v", err)
	}
	drawValues(t, r, stream, 2)
	if _, err := r.Draw(stream, 1); !errors.Is(err, impl.ErrDrawCapReached) {
		t.Fatalf("over cap draw error = %v, want ErrDrawCapReached", err)
	}
	state := streamState(t, r, stream)
	if state.Counter != 2 || state.DrawCap != 2 {
		t.Fatalf("state after cap rejection = counter %d cap %d, want 2/2", state.Counter, state.DrawCap)
	}
}

func TestSetDrawCapRejectsInvalidCap(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 11)
	if err := r.SetDrawCap(stream, 0); !errors.Is(err, impl.ErrInvalidCap) {
		t.Fatalf("zero cap error = %v, want ErrInvalidCap", err)
	}
	if err := r.SetDrawCap(stream, -3); !errors.Is(err, impl.ErrInvalidCap) {
		t.Fatalf("negative cap error = %v, want ErrInvalidCap", err)
	}
	if err := r.SetDrawCap("missing", 5); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown stream cap error = %v, want ErrStreamNotFound", err)
	}
}

func TestDrawIntnStaysInRange(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainLoot, "boss-1", 5)
	value, err := r.DrawIntn(stream, 1)
	if err != nil {
		t.Fatalf("DrawIntn(1) failed: %v", err)
	}
	if value != 0 {
		t.Fatalf("DrawIntn(1) = %d, want 0", value)
	}
	value, err = r.DrawIntn(stream, 6)
	if err != nil {
		t.Fatalf("DrawIntn(6) failed: %v", err)
	}
	if value < 0 || value >= 6 {
		t.Fatalf("DrawIntn(6) = %d, want within [0,6)", value)
	}
	if _, err := r.DrawIntn(stream, 0); !errors.Is(err, impl.ErrInvalidCount) {
		t.Fatalf("DrawIntn(0) error = %v, want ErrInvalidCount", err)
	}
	if state := streamState(t, r, stream); state.Counter != 2 {
		t.Fatalf("counter after DrawIntn calls = %d, want 2", state.Counter)
	}
}

func TestRollbackReplaysIdenticalValues(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 99)
	checkpoint, err := r.Checkpoint("before-fight")
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	if checkpoint == "" {
		t.Fatalf("checkpoint identifier is empty")
	}
	first := drawValues(t, r, stream, 5)
	if err := r.Rollback(checkpoint); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	second := drawValues(t, r, stream, 5)
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("replayed value %d = %d, want %d", i, second[i], first[i])
		}
	}
	if state := streamState(t, r, stream); state.Counter != 5 {
		t.Fatalf("counter after replay = %d, want 5", state.Counter)
	}
}

func TestRollbackInvalidatesStreamsOpenedAfterCheckpoint(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 3)
	checkpoint, err := r.Checkpoint("pre")
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	late := openStream(t, r, impl.DomainBattle, "stage-2", 4)
	if err := r.Rollback(checkpoint); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if _, err := r.State(late); !errors.Is(err, impl.ErrStreamInvalid) {
		t.Fatalf("State of late stream error = %v, want ErrStreamInvalid", err)
	}
	if _, err := r.Draw(late, 1); !errors.Is(err, impl.ErrStreamInvalid) {
		t.Fatalf("Draw of late stream error = %v, want ErrStreamInvalid", err)
	}
	if state := streamState(t, r, stream); state.Counter != 0 {
		t.Fatalf("base stream counter after rollback = %d, want 0", state.Counter)
	}
}

func TestRollbackRejectsUnknownCheckpoint(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 3)
	drawValues(t, r, stream, 2)
	if err := r.Rollback(impl.CheckpointID("missing")); !errors.Is(err, impl.ErrCheckpointNotFound) {
		t.Fatalf("unknown checkpoint error = %v, want ErrCheckpointNotFound", err)
	}
	if state := streamState(t, r, stream); state.Counter != 2 {
		t.Fatalf("counter after failed rollback = %d, want 2", state.Counter)
	}
}

func TestSnapshotRestoreKeepsCountersAndCheckpoints(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 21)
	drawValues(t, r, stream, 2)
	checkpoint, err := r.Checkpoint("mid-boss")
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	replayed := drawValues(t, r, stream, 3)
	payload, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	other := impl.NewStreamRegistry(20)
	if err := other.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if state := streamState(t, other, stream); state.Counter != 5 || state.Draws != 2 {
		t.Fatalf("restored state = counter %d draws %d, want 5/2", state.Counter, state.Draws)
	}
	if err := other.Rollback(checkpoint); err != nil {
		t.Fatalf("Rollback after restore failed: %v", err)
	}
	again := drawValues(t, other, stream, 3)
	for i := range replayed {
		if replayed[i] != again[i] {
			t.Fatalf("value %d after restore = %d, want %d", i, again[i], replayed[i])
		}
	}
}

func TestRestoreRejectsCorruptPayloadAndKeepsStreams(t *testing.T) {
	r := newRegistry()
	stream := openStream(t, r, impl.DomainBattle, "stage-1", 21)
	drawValues(t, r, stream, 2)
	if err := r.Restore([]byte("not a stream snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	state := streamState(t, r, stream)
	if state.Counter != 2 || state.Draws != 1 {
		t.Fatalf("state after failed restore = counter %d draws %d, want 2/1", state.Counter, state.Draws)
	}
	drawValues(t, r, stream, 1)
	if state := streamState(t, r, stream); state.Counter != 3 {
		t.Fatalf("counter after continue = %d, want 3", state.Counter)
	}
}
