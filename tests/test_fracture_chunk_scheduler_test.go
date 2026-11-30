package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-render-04"
)

func newScheduler(cfg impl.SchedulerLimits) *impl.FractureChunkScheduler {
	return impl.NewFractureChunkScheduler(cfg)
}

func wallSpec() impl.ChunkSpec {
	return impl.ChunkSpec{
		ID:       "wall",
		HP:       10,
		Material: "brick",
		Layer:    2,
		Size:     10,
		Position: impl.Vec3{X: 1, Y: 2, Z: 3},
	}
}

func childSpec(id string) impl.ChunkSpec {
	return impl.ChunkSpec{
		ID:       id,
		ParentID: "wall",
		HP:       1,
		Material: "brick",
		Layer:    2,
		Size:     2.5,
	}
}

func registerChunk(t *testing.T, s *impl.FractureChunkScheduler, spec impl.ChunkSpec) {
	t.Helper()
	if err := s.RegisterChunk(spec); err != nil {
		t.Fatalf("RegisterChunk(%s) failed: %v", spec.ID, err)
	}
}

func wallWithChildren(t *testing.T, s *impl.FractureChunkScheduler, children ...string) {
	t.Helper()
	registerChunk(t, s, wallSpec())
	for _, id := range children {
		registerChunk(t, s, childSpec(id))
	}
}

func TestNewSchedulerAppliesDefaultLimits(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})

	lim := s.Limits()
	if lim.MaxDebris != impl.DefaultMaxDebris || lim.MaxPerFrame != impl.DefaultMaxPerFrame {
		t.Fatalf("limits = %+v, want %d debris and %d per frame", lim, impl.DefaultMaxDebris, impl.DefaultMaxPerFrame)
	}
	if lim.MaxBodies != impl.DefaultMaxBodies || lim.MaxLifetimeMs != impl.DefaultMaxLifetimeMs {
		t.Fatalf("limits = %+v, want %d bodies and %d ms lifetime", lim, impl.DefaultMaxBodies, impl.DefaultMaxLifetimeMs)
	}

	b := s.Budget()
	if b.Debris != 0 || b.Bodies != 0 || b.ChunksFractured != 0 || b.SpawnedTotal != 0 {
		t.Fatalf("fresh budget = %+v, want all zero", b)
	}
	if b.Remaining != impl.DefaultMaxDebris {
		t.Fatalf("remaining = %d, want %d", b.Remaining, impl.DefaultMaxDebris)
	}
}

func TestRegisterChunkRejectsInvalidSpec(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})

	bad := []impl.ChunkSpec{
		{ID: "", HP: 10, Size: 10},
		{ID: "a", HP: 0, Size: 10},
		{ID: "b", HP: -1, Size: 10},
		{ID: "c", HP: 10, Size: 0},
		{ID: "d", HP: 10, Size: -1},
	}
	for _, spec := range bad {
		if err := s.RegisterChunk(spec); !errors.Is(err, impl.ErrInvalidChunk) {
			t.Fatalf("RegisterChunk(%+v) error = %v, want ErrInvalidChunk", spec, err)
		}
	}
}

func TestRegisterChunkRejectsDuplicateAndUnknownParent(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())

	if err := s.RegisterChunk(wallSpec()); !errors.Is(err, impl.ErrDuplicateChunk) {
		t.Fatalf("duplicate chunk error = %v, want ErrDuplicateChunk", err)
	}

	orphan := childSpec("c1")
	orphan.ParentID = "ghost"
	if err := s.RegisterChunk(orphan); !errors.Is(err, impl.ErrUnknownChunk) {
		t.Fatalf("unknown parent error = %v, want ErrUnknownChunk", err)
	}
}

func TestApplyDamageRejectsNegativeAndUnknown(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())

	if _, err := s.ApplyDamage("ghost", 3); !errors.Is(err, impl.ErrUnknownChunk) {
		t.Fatalf("unknown chunk error = %v, want ErrUnknownChunk", err)
	}
	if _, err := s.ApplyDamage("wall", -1); !errors.Is(err, impl.ErrNegativeDamage) {
		t.Fatalf("negative damage error = %v, want ErrNegativeDamage", err)
	}

	res, err := s.ApplyDamage("wall", 0)
	if err != nil {
		t.Fatalf("zero damage failed: %v", err)
	}
	if res.State != impl.ChunkIntact || res.Spawned != 0 || res.Absorbed != 0 {
		t.Fatalf("zero damage result = %+v, want unchanged intact chunk", res)
	}
}

func TestApplyDamageBelowThresholdMarksDamaged(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())

	res, err := s.ApplyDamage("wall", 4)
	if err != nil {
		t.Fatalf("ApplyDamage failed: %v", err)
	}
	if res.State != impl.ChunkDamaged || res.Spawned != 0 || res.Absorbed != 0 {
		t.Fatalf("damage result = %+v, want damaged without debris", res)
	}

	state, err := s.QueryState("wall")
	if err != nil || state != impl.ChunkDamaged {
		t.Fatalf("state = %v err=%v, want damaged", state, err)
	}
	info, ok := s.ChunkInfo("wall")
	if !ok {
		t.Fatalf("chunk info missing")
	}
	if info.Damage != 4 || info.HP != 10 {
		t.Fatalf("chunk info = %+v, want damage 4 of 10", info)
	}
}

func TestApplyDamageCrossesThresholdFractures(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	wallWithChildren(t, s, "c1", "c2", "c3")

	first, err := s.ApplyDamage("wall", 6)
	if err != nil {
		t.Fatalf("first damage failed: %v", err)
	}
	if first.State != impl.ChunkDamaged || first.Spawned != 0 {
		t.Fatalf("first damage result = %+v, want damaged without debris", first)
	}

	second, err := s.ApplyDamage("wall", 5)
	if err != nil {
		t.Fatalf("second damage failed: %v", err)
	}
	if second.State != impl.ChunkFractured || second.Spawned != 3 {
		t.Fatalf("second damage result = %+v, want fractured with 3 pieces", second)
	}
	if got := len(s.DebrisFor("wall")); got != 3 {
		t.Fatalf("debris count = %d, want 3", got)
	}
}

func TestFractureOnIntactChunk(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	wallWithChildren(t, s, "c1", "c2")

	res, err := s.Fracture("wall")
	if err != nil {
		t.Fatalf("Fracture failed: %v", err)
	}
	if res.State != impl.ChunkFractured || res.Spawned != 2 {
		t.Fatalf("fracture result = %+v, want fractured with 2 pieces", res)
	}
	state, err := s.QueryState("wall")
	if err != nil || state != impl.ChunkFractured {
		t.Fatalf("state = %v err=%v, want fractured", state, err)
	}
}

func TestQueryStateAndChunkInfo(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())

	if _, err := s.QueryState("ghost"); !errors.Is(err, impl.ErrUnknownChunk) {
		t.Fatalf("unknown chunk state error = %v, want ErrUnknownChunk", err)
	}
	if _, ok := s.ChunkInfo("ghost"); ok {
		t.Fatalf("unknown chunk info reported as present")
	}

	info, ok := s.ChunkInfo("wall")
	if !ok {
		t.Fatalf("chunk info missing")
	}
	if info.State != impl.ChunkIntact || info.HP != 10 || info.Material != "brick" || info.Layer != 2 {
		t.Fatalf("chunk info = %+v, want intact brick chunk on layer 2", info)
	}
	if info.Size != 10 || info.ParentID != "" {
		t.Fatalf("chunk info = %+v, want size 10 with no parent", info)
	}
}

func TestSpawnDebrisClampsLifetime(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{MaxLifetimeMs: 1000})
	registerChunk(t, s, wallSpec())

	n, err := s.SpawnDebris("wall", 2, 5000, 100)
	if err != nil {
		t.Fatalf("SpawnDebris failed: %v", err)
	}
	if n != 2 {
		t.Fatalf("spawned = %d, want 2", n)
	}

	pieces := s.DebrisFor("wall")
	if len(pieces) != 2 {
		t.Fatalf("debris = %d, want 2", len(pieces))
	}
	for _, piece := range pieces {
		if piece.LifetimeMs != 1000 {
			t.Fatalf("debris lifetime = %d, want clamped to 1000", piece.LifetimeMs)
		}
		if piece.ExpiresAt != 1100 {
			t.Fatalf("debris expiry = %d, want 1100", piece.ExpiresAt)
		}
	}
}

func TestSpawnDebrisValidatesAndReportsBudget(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())

	if _, err := s.SpawnDebris("wall", 0, 500, 0); !errors.Is(err, impl.ErrInvalidCount) {
		t.Fatalf("zero count error = %v, want ErrInvalidCount", err)
	}
	if _, err := s.SpawnDebris("wall", -2, 500, 0); !errors.Is(err, impl.ErrInvalidCount) {
		t.Fatalf("negative count error = %v, want ErrInvalidCount", err)
	}
	if _, err := s.SpawnDebris("wall", 1, 0, 0); !errors.Is(err, impl.ErrInvalidLifetime) {
		t.Fatalf("zero lifetime error = %v, want ErrInvalidLifetime", err)
	}
	if _, err := s.SpawnDebris("ghost", 1, 500, 0); !errors.Is(err, impl.ErrUnknownChunk) {
		t.Fatalf("unknown chunk error = %v, want ErrUnknownChunk", err)
	}

	if _, err := s.SpawnDebris("wall", 2, 500, 1000); err != nil {
		t.Fatalf("valid spawn failed: %v", err)
	}
	if b := s.Budget(); b.Remaining != s.Limits().MaxDebris-2 {
		t.Fatalf("remaining debris = %d, want %d", b.Remaining, s.Limits().MaxDebris-2)
	}
}

func TestExpireDebrisRemovesExpiredOnly(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())
	if _, err := s.SpawnDebris("wall", 2, 500, 1000); err != nil {
		t.Fatalf("SpawnDebris failed: %v", err)
	}

	if n := s.ExpireDebris(1499); n != 0 {
		t.Fatalf("expired before due = %d, want 0", n)
	}
	if len(s.DebrisFor("wall")) != 2 {
		t.Fatalf("debris removed before expiry")
	}
	if n := s.ExpireDebris(1500); n != 2 {
		t.Fatalf("expired at due time = %d, want 2", n)
	}
	if got := len(s.DebrisFor("wall")); got != 0 {
		t.Fatalf("debris after expiry = %d, want 0", got)
	}
}

func TestMergePiecesCombinesSiblings(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())
	if _, err := s.SpawnDebris("wall", 4, 500, 0); err != nil {
		t.Fatalf("SpawnDebris failed: %v", err)
	}

	pieces := s.DebrisFor("wall")
	if len(pieces) != 4 {
		t.Fatalf("debris = %d, want 4", len(pieces))
	}
	first, second := pieces[0], pieces[1]

	merged, err := s.MergePieces([]string{first.ID, second.ID})
	if err != nil {
		t.Fatalf("MergePieces failed: %v", err)
	}
	if merged.ID == "" || merged.ChunkID != "wall" {
		t.Fatalf("merged piece = %+v, want a named piece of wall", merged)
	}
	if merged.Size < first.Size || merged.Size < second.Size {
		t.Fatalf("merged size = %v, want at least the largest input %v/%v", merged.Size, first.Size, second.Size)
	}
	if merged.Size > 10 {
		t.Fatalf("merged size = %v, want at most the parent size 10", merged.Size)
	}
	if got := len(s.DebrisFor("wall")); got != 3 {
		t.Fatalf("debris after merge = %d, want 3", got)
	}
}

func TestMergePiecesRejectsMismatch(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())
	other := wallSpec()
	other.ID = "wall-2"
	registerChunk(t, s, other)

	if _, err := s.SpawnDebris("wall", 1, 500, 0); err != nil {
		t.Fatalf("SpawnDebris failed: %v", err)
	}
	if _, err := s.SpawnDebris("wall-2", 1, 500, 0); err != nil {
		t.Fatalf("SpawnDebris failed: %v", err)
	}

	wallPieces := s.DebrisFor("wall")
	otherPieces := s.DebrisFor("wall-2")

	if _, err := s.MergePieces([]string{wallPieces[0].ID}); !errors.Is(err, impl.ErrInvalidCount) {
		t.Fatalf("single piece error = %v, want ErrInvalidCount", err)
	}
	if _, err := s.MergePieces([]string{wallPieces[0].ID, "ghost"}); !errors.Is(err, impl.ErrUnknownDebris) {
		t.Fatalf("unknown piece error = %v, want ErrUnknownDebris", err)
	}
	if _, err := s.MergePieces([]string{wallPieces[0].ID, otherPieces[0].ID}); !errors.Is(err, impl.ErrParentMismatch) {
		t.Fatalf("cross chunk merge error = %v, want ErrParentMismatch", err)
	}
}

func TestSnapshotRestorePreservesDamageAndDebris(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	registerChunk(t, s, wallSpec())
	if _, err := s.ApplyDamage("wall", 4); err != nil {
		t.Fatalf("ApplyDamage failed: %v", err)
	}
	if _, err := s.SpawnDebris("wall", 2, 500, 1000); err != nil {
		t.Fatalf("SpawnDebris failed: %v", err)
	}

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(snap) == 0 {
		t.Fatalf("Snapshot returned empty payload")
	}

	restored := newScheduler(impl.SchedulerLimits{})
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	state, err := restored.QueryState("wall")
	if err != nil || state != impl.ChunkDamaged {
		t.Fatalf("restored state = %v err=%v, want damaged", state, err)
	}
	info, ok := restored.ChunkInfo("wall")
	if !ok || info.Damage != 4 {
		t.Fatalf("restored info = %+v ok=%v, want damage 4", info, ok)
	}
	pieces := restored.DebrisFor("wall")
	if len(pieces) != 2 {
		t.Fatalf("restored debris = %d, want 2", len(pieces))
	}
	for _, piece := range pieces {
		if piece.ExpiresAt != 1500 || piece.LifetimeMs != 500 {
			t.Fatalf("restored debris = %+v, want expiring at 1500", piece)
		}
	}

	if err := restored.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore malformed error = %v, want ErrBadSnapshot", err)
	}
	info, ok = restored.ChunkInfo("wall")
	if !ok || info.Damage != 4 {
		t.Fatalf("damage changed after failed restore: %+v ok=%v", info, ok)
	}
}

func TestBudgetReportsUsage(t *testing.T) {
	s := newScheduler(impl.SchedulerLimits{})
	wallWithChildren(t, s, "c1", "c2")

	res, err := s.ApplyDamage("wall", 10)
	if err != nil {
		t.Fatalf("ApplyDamage failed: %v", err)
	}
	if res.Spawned != 2 {
		t.Fatalf("spawned = %d, want 2", res.Spawned)
	}

	b := s.Budget()
	if b.Debris != 2 || b.Bodies != 2 {
		t.Fatalf("budget debris/bodies = %d/%d, want 2/2", b.Debris, b.Bodies)
	}
	if b.ChunksFractured != 1 || b.SpawnedTotal != 2 {
		t.Fatalf("budget fracture counters = %d/%d, want 1/2", b.ChunksFractured, b.SpawnedTotal)
	}
	if b.Remaining != s.Limits().MaxDebris-2 {
		t.Fatalf("remaining = %d, want %d", b.Remaining, s.Limits().MaxDebris-2)
	}
}
