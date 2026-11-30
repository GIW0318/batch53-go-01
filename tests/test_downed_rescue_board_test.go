package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-dev-01"
)

func testRescueConfig() impl.RescueConfig {
	return impl.RescueConfig{
		BleedoutTicks:      10,
		PickupTicks:        5,
		MaxRescuers:        2,
		MaxDowns:           3,
		RequiredProgress:   10,
		HelperBonusPerTick: 1,
	}
}

func mustBoard(t *testing.T, cfg impl.RescueConfig) *impl.DownedRescueBoard {
	t.Helper()
	b, err := impl.NewDownedRescueBoard(cfg)
	if err != nil {
		t.Fatalf("NewDownedRescueBoard failed: %v", err)
	}
	return b
}

func mustRegister(t *testing.T, b *impl.DownedRescueBoard, id string, hp int, skill int64) {
	t.Helper()
	if err := b.RegisterPlayer(id, hp, skill); err != nil {
		t.Fatalf("RegisterPlayer(%s) failed: %v", id, err)
	}
}

func mustKnock(t *testing.T, b *impl.DownedRescueBoard, id string, at int64) impl.DownedInfo {
	t.Helper()
	info, err := b.KnockDown(id, at)
	if err != nil {
		t.Fatalf("KnockDown(%s) failed: %v", id, err)
	}
	return info
}

func TestConfigAndPlayerRegistrationValidation(t *testing.T) {
	bad := testRescueConfig()
	bad.BleedoutTicks = 0
	if _, err := impl.NewDownedRescueBoard(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero bleedout error = %v, want ErrInvalidConfig", err)
	}

	bad = testRescueConfig()
	bad.RequiredProgress = 0
	if _, err := impl.NewDownedRescueBoard(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero progress error = %v, want ErrInvalidConfig", err)
	}

	b := mustBoard(t, testRescueConfig())
	if err := b.RegisterPlayer("  ", 100, 1); !errors.Is(err, impl.ErrEmptyID) {
		t.Fatalf("blank id error = %v, want ErrEmptyID", err)
	}
	if err := b.RegisterPlayer("a", 0, 1); !errors.Is(err, impl.ErrInvalidMaxHP) {
		t.Fatalf("zero hp error = %v, want ErrInvalidMaxHP", err)
	}
	if err := b.RegisterPlayer("a", 100, 0); !errors.Is(err, impl.ErrInvalidSkill) {
		t.Fatalf("zero skill error = %v, want ErrInvalidSkill", err)
	}
	mustRegister(t, b, "a", 100, 1)
	if err := b.RegisterPlayer("a", 100, 1); !errors.Is(err, impl.ErrDuplicatePlayer) {
		t.Fatalf("duplicate error = %v, want ErrDuplicatePlayer", err)
	}
}

func TestKnockDownMovesActivePlayerToDowned(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "a", 100, 1)

	info := mustKnock(t, b, "a", 100)
	if info.State != impl.StateDowned || info.Downs != 1 {
		t.Fatalf("knockdown info = %+v, want downed downs=1", info)
	}
	if info.BleedoutLeft != 10 || info.InRescue {
		t.Fatalf("knockdown timers = %+v, want bleedout 10 and no rescue", info)
	}
	if _, err := b.KnockDown("a", 101); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second knockdown error = %v, want ErrInvalidState", err)
	}
}

func TestKnockDownRejectsEliminatedAndUnknown(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "a", 100, 1)
	mustKnock(t, b, "a", 100)
	if _, err := b.Eliminate("a", 105); err != nil {
		t.Fatalf("Eliminate failed: %v", err)
	}
	if _, err := b.KnockDown("a", 106); !errors.Is(err, impl.ErrEliminated) {
		t.Fatalf("eliminated knockdown error = %v, want ErrEliminated", err)
	}
	if _, err := b.KnockDown("ghost", 106); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("unknown knockdown error = %v, want ErrUnknownPlayer", err)
	}
}

func TestKnockDownEnforcesMatchDownLimit(t *testing.T) {
	cfg := testRescueConfig()
	cfg.MaxDowns = 1
	b := mustBoard(t, cfg)
	mustRegister(t, b, "a", 100, 1)
	mustRegister(t, b, "r", 100, 1)

	mustKnock(t, b, "a", 100)
	if _, err := b.BeginRescue("a", "r", 100); err != nil {
		t.Fatalf("BeginRescue failed: %v", err)
	}
	if _, err := b.AdvanceRescue("a", "r", 10); err != nil {
		t.Fatalf("AdvanceRescue failed: %v", err)
	}
	revived, err := b.Revive("a")
	if err != nil {
		t.Fatalf("Revive failed: %v", err)
	}
	if revived.Downs != 1 {
		t.Fatalf("revive downs = %d, want 1", revived.Downs)
	}
	if _, err := b.KnockDown("a", 200); !errors.Is(err, impl.ErrDownLimit) {
		t.Fatalf("over limit knockdown error = %v, want ErrDownLimit", err)
	}
}

func TestBeginRescueAssignsPrimaryAndHelpers(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 2)
	mustRegister(t, b, "r2", 100, 1)
	mustKnock(t, b, "target", 100)

	first, err := b.BeginRescue("target", "r1", 100)
	if err != nil {
		t.Fatalf("primary BeginRescue failed: %v", err)
	}
	if first.PrimaryID != "r1" || len(first.Helpers) != 0 || first.Required != 10 {
		t.Fatalf("primary session = %+v", first)
	}

	second, err := b.BeginRescue("target", "r2", 101)
	if err != nil {
		t.Fatalf("helper BeginRescue failed: %v", err)
	}
	if second.PrimaryID != "r1" || len(second.Helpers) != 1 || second.Helpers[0] != "r2" {
		t.Fatalf("helper session = %+v", second)
	}

	again, err := b.BeginRescue("target", "r2", 102)
	if err != nil {
		t.Fatalf("duplicate helper BeginRescue failed: %v", err)
	}
	if len(again.Helpers) != 1 {
		t.Fatalf("duplicate helper count = %d, want 1", len(again.Helpers))
	}

	primaryAgain, err := b.BeginRescue("target", "r1", 103)
	if err != nil {
		t.Fatalf("duplicate primary BeginRescue failed: %v", err)
	}
	if primaryAgain.PrimaryID != "r1" || len(primaryAgain.Helpers) != 1 {
		t.Fatalf("duplicate primary session = %+v", primaryAgain)
	}
}

func TestBeginRescueRejectsWhenFull(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 1)
	mustRegister(t, b, "r2", 100, 1)
	mustRegister(t, b, "r3", 100, 1)
	mustKnock(t, b, "target", 100)

	if _, err := b.BeginRescue("target", "r1", 100); err != nil {
		t.Fatalf("primary BeginRescue failed: %v", err)
	}
	if _, err := b.BeginRescue("target", "r2", 101); err != nil {
		t.Fatalf("helper BeginRescue failed: %v", err)
	}
	if _, err := b.BeginRescue("target", "r3", 102); !errors.Is(err, impl.ErrRescueFull) {
		t.Fatalf("third rescuer error = %v, want ErrRescueFull", err)
	}
}

func TestBeginRescueRejectsNonDownedTarget(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 1)

	if _, err := b.BeginRescue("target", "r1", 100); !errors.Is(err, impl.ErrNotDowned) {
		t.Fatalf("active target rescue error = %v, want ErrNotDowned", err)
	}
	if _, err := b.BeginRescue("ghost", "r1", 100); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("unknown target rescue error = %v, want ErrUnknownPlayer", err)
	}
}

func TestAdvanceRescueOnlyPrimaryContributes(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 2)
	mustRegister(t, b, "r2", 100, 1)
	mustKnock(t, b, "target", 100)
	if _, err := b.BeginRescue("target", "r1", 100); err != nil {
		t.Fatalf("primary BeginRescue failed: %v", err)
	}
	if _, err := b.BeginRescue("target", "r2", 101); err != nil {
		t.Fatalf("helper BeginRescue failed: %v", err)
	}

	if _, err := b.AdvanceRescue("target", "r2", 1); !errors.Is(err, impl.ErrNotPrimary) {
		t.Fatalf("helper advance error = %v, want ErrNotPrimary", err)
	}
	progress, err := b.AdvanceRescue("target", "r1", 1)
	if err != nil {
		t.Fatalf("primary advance failed: %v", err)
	}
	if progress.Progress != 3 || progress.Completed {
		t.Fatalf("progress = %+v, want 3 not completed", progress)
	}
}

func TestAdvanceRescueCapsAtRequiredProgress(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 2)
	mustKnock(t, b, "target", 100)
	if _, err := b.BeginRescue("target", "r1", 100); err != nil {
		t.Fatalf("BeginRescue failed: %v", err)
	}

	progress, err := b.AdvanceRescue("target", "r1", 100)
	if err != nil {
		t.Fatalf("large advance failed: %v", err)
	}
	if progress.Progress != 10 || !progress.Completed {
		t.Fatalf("capped progress = %+v, want 10 completed", progress)
	}
	again, err := b.AdvanceRescue("target", "r1", 5)
	if err != nil {
		t.Fatalf("second advance failed: %v", err)
	}
	if again.Progress != 10 {
		t.Fatalf("progress after cap = %d, want 10", again.Progress)
	}
	if _, err := b.AdvanceRescue("target", "r1", 0); !errors.Is(err, impl.ErrInvalidTicks) {
		t.Fatalf("zero ticks error = %v, want ErrInvalidTicks", err)
	}
}

func TestReviveRequiresCompletedProgress(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 2)
	mustKnock(t, b, "target", 100)
	if _, err := b.BeginRescue("target", "r1", 100); err != nil {
		t.Fatalf("BeginRescue failed: %v", err)
	}
	if _, err := b.AdvanceRescue("target", "r1", 1); err != nil {
		t.Fatalf("AdvanceRescue failed: %v", err)
	}

	if _, err := b.Revive("target"); !errors.Is(err, impl.ErrRescueIncomplete) {
		t.Fatalf("incomplete revive error = %v, want ErrRescueIncomplete", err)
	}
	info, err := b.Query("target")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.State != impl.StateDowned || info.Progress != 2 {
		t.Fatalf("target after failed revive = %+v", info)
	}
}

func TestReviveCompletesAndClearsSession(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 2)
	mustKnock(t, b, "target", 100)
	if _, err := b.BeginRescue("target", "r1", 100); err != nil {
		t.Fatalf("BeginRescue failed: %v", err)
	}
	if _, err := b.AdvanceRescue("target", "r1", 10); err != nil {
		t.Fatalf("AdvanceRescue failed: %v", err)
	}

	result, err := b.Revive("target")
	if err != nil {
		t.Fatalf("Revive failed: %v", err)
	}
	if result.TargetID != "target" || result.PrimaryID != "r1" || result.Downs != 1 {
		t.Fatalf("revive result = %+v", result)
	}
	info, err := b.Query("target")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.State != impl.StateActive || info.InRescue || info.HP != 100 {
		t.Fatalf("target after revive = %+v", info)
	}
	if _, err := b.AdvanceRescue("target", "r1", 1); !errors.Is(err, impl.ErrNoRescue) {
		t.Fatalf("advance after revive error = %v, want ErrNoRescue", err)
	}
}

func TestTickBleedoutEliminatesExpiredPlayers(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "a", 100, 1)
	mustRegister(t, b, "b", 100, 1)
	mustKnock(t, b, "a", 100)
	mustKnock(t, b, "b", 105)

	none, err := b.TickBleedout(109)
	if err != nil {
		t.Fatalf("TickBleedout(109) failed: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("early bleedout eliminated %v, want none", none)
	}
	expired, err := b.TickBleedout(110)
	if err != nil {
		t.Fatalf("TickBleedout(110) failed: %v", err)
	}
	if len(expired) != 1 || expired[0] != "a" {
		t.Fatalf("expired = %v, want [a]", expired)
	}
	a, err := b.Query("a")
	if err != nil {
		t.Fatalf("Query(a) failed: %v", err)
	}
	bInfo, err := b.Query("b")
	if err != nil {
		t.Fatalf("Query(b) failed: %v", err)
	}
	if a.State != impl.StateEliminated || bInfo.State != impl.StateDowned {
		t.Fatalf("states a=%s b=%s", a.State, bInfo.State)
	}
}

func TestEliminateOpensPickupAndClaimsOnce(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "a", 100, 1)
	mustRegister(t, b, "b", 100, 1)
	mustKnock(t, b, "a", 100)

	info, err := b.Eliminate("a", 105)
	if err != nil {
		t.Fatalf("Eliminate failed: %v", err)
	}
	if info.State != impl.StateEliminated {
		t.Fatalf("state after eliminate = %s", info.State)
	}
	claim, err := b.ClaimPickup("a", 106)
	if err != nil {
		t.Fatalf("ClaimPickup failed: %v", err)
	}
	if !claim.Claimed || claim.TargetID != "a" {
		t.Fatalf("pickup result = %+v", claim)
	}
	if _, err := b.ClaimPickup("a", 107); !errors.Is(err, impl.ErrPickupClaimed) {
		t.Fatalf("second pickup error = %v, want ErrPickupClaimed", err)
	}
	if _, err := b.ClaimPickup("b", 107); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("active pickup error = %v, want ErrInvalidState", err)
	}
}

func TestSnapshotRestoreKeepsRescueState(t *testing.T) {
	b := mustBoard(t, testRescueConfig())
	mustRegister(t, b, "target", 100, 1)
	mustRegister(t, b, "r1", 100, 2)
	mustKnock(t, b, "target", 100)
	if _, err := b.BeginRescue("target", "r1", 100); err != nil {
		t.Fatalf("BeginRescue failed: %v", err)
	}
	if _, err := b.AdvanceRescue("target", "r1", 1); err != nil {
		t.Fatalf("AdvanceRescue failed: %v", err)
	}

	payload, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := mustBoard(t, testRescueConfig())
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	info, err := restored.Query("target")
	if err != nil {
		t.Fatalf("restored Query failed: %v", err)
	}
	if info.State != impl.StateDowned || !info.InRescue || info.PrimaryID != "r1" || info.Progress != 2 {
		t.Fatalf("restored target = %+v", info)
	}
	progress, err := restored.AdvanceRescue("target", "r1", 1)
	if err != nil {
		t.Fatalf("restored AdvanceRescue failed: %v", err)
	}
	if progress.Progress != 4 {
		t.Fatalf("restored progress = %d, want 4", progress.Progress)
	}

	if err := restored.Restore([]byte("not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	after, err := restored.Query("target")
	if err != nil {
		t.Fatalf("Query after bad restore failed: %v", err)
	}
	if after.State != impl.StateDowned || after.Progress != 4 {
		t.Fatalf("state mutated by bad restore: %+v", after)
	}
}

func TestConcurrentBeginRescueKeepsSinglePrimary(t *testing.T) {
	cfg := testRescueConfig()
	cfg.MaxRescuers = 8
	b := mustBoard(t, cfg)
	mustRegister(t, b, "target", 100, 1)
	for i := 0; i < 8; i++ {
		mustRegister(t, b, fmt.Sprintf("r%d", i), 100, 1)
	}
	mustKnock(t, b, "target", 100)

	var wg sync.WaitGroup
	var mu sync.Mutex
	primaries := map[string]bool{}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			session, err := b.BeginRescue("target", fmt.Sprintf("r%d", i), 100)
			if err != nil {
				t.Errorf("BeginRescue(r%d) failed: %v", i, err)
				return
			}
			mu.Lock()
			primaries[session.PrimaryID] = true
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	if len(primaries) != 1 {
		t.Fatalf("primary rescuers = %v, want exactly one", primaries)
	}
	info, err := b.Query("target")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if info.Helpers != 7 {
		t.Fatalf("helper count = %d, want 7", info.Helpers)
	}
}
