package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-dev2-03"
)

var techBase = time.Date(2026, 9, 1, 9, 0, 0, 0, time.UTC)

func newTree() *impl.GuildTechTree {
	tree := impl.NewGuildTechTree(4, 500, 50, time.Hour)
	tree.SetNow(techBase)
	return tree
}

func addNode(t *testing.T, tree *impl.GuildTechTree, node impl.TechNode) {
	t.Helper()
	if err := tree.Register(node); err != nil {
		t.Fatalf("Register(%s) failed: %v", node.ID, err)
	}
}

func contribute(t *testing.T, tree *impl.GuildTechTree, player, node string, points int) {
	t.Helper()
	if err := tree.Contribute(player, node, points); err != nil {
		t.Fatalf("Contribute(%s,%s,%d) failed: %v", player, node, points, err)
	}
}

func techState(t *testing.T, tree *impl.GuildTechTree) impl.TechState {
	t.Helper()
	state, err := tree.State()
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	return state
}

func TestRegisterRejectsInvalidNodeDefinition(t *testing.T) {
	tree := newTree()
	if err := tree.Register(impl.TechNode{ID: ""}); !errors.Is(err, impl.ErrInvalidNode) {
		t.Fatalf("blank id error = %v, want ErrInvalidNode", err)
	}
	if err := tree.Register(impl.TechNode{ID: "a"}); !errors.Is(err, impl.ErrInvalidNode) {
		t.Fatalf("missing costs error = %v, want ErrInvalidNode", err)
	}
	if err := tree.Register(impl.TechNode{ID: "a", Costs: []int{10, -1}}); !errors.Is(err, impl.ErrInvalidNode) {
		t.Fatalf("negative cost error = %v, want ErrInvalidNode", err)
	}
	if err := tree.Register(impl.TechNode{ID: "a", Costs: []int{10}, GuildLevel: -1}); !errors.Is(err, impl.ErrInvalidNode) {
		t.Fatalf("negative guild level error = %v, want ErrInvalidNode", err)
	}
}

func TestRegisterRejectsDuplicateAndUnknownPrerequisite(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	if err := tree.Register(impl.TechNode{ID: "base", Costs: []int{10}}); !errors.Is(err, impl.ErrDuplicateNode) {
		t.Fatalf("duplicate node error = %v, want ErrDuplicateNode", err)
	}
	if err := tree.Register(impl.TechNode{ID: "adv", Requires: "ghost", Costs: []int{5}}); !errors.Is(err, impl.ErrUnknownNode) {
		t.Fatalf("unknown prerequisite error = %v, want ErrUnknownNode", err)
	}
	addNode(t, tree, impl.TechNode{ID: "adv", Requires: "base", RequiresLevel: 1, Costs: []int{5}})
	if state := techState(t, tree); len(state.Levels) != 2 {
		t.Fatalf("registered levels = %v, want two nodes", state.Levels)
	}
}

func TestRegisterEnforcesNodeCap(t *testing.T) {
	tree := impl.NewGuildTechTree(2, 100, 50, time.Hour)
	tree.SetNow(techBase)
	addNode(t, tree, impl.TechNode{ID: "n1", Costs: []int{5}})
	addNode(t, tree, impl.TechNode{ID: "n2", Costs: []int{5}})
	if err := tree.Register(impl.TechNode{ID: "n3", Costs: []int{5}}); !errors.Is(err, impl.ErrNodeCap) {
		t.Fatalf("third node error = %v, want ErrNodeCap", err)
	}
	state := techState(t, tree)
	if len(state.Levels) != 2 {
		t.Fatalf("levels after cap rejection = %v, want n1 and n2", state.Levels)
	}
	if _, ok := state.Levels["n3"]; ok {
		t.Fatalf("rejected node n3 appeared in state")
	}
}

func TestContributeRejectsInvalidInput(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	if err := tree.Contribute("", "base", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank player error = %v, want ErrInvalidArgument", err)
	}
	if err := tree.Contribute("p1", "", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank node error = %v, want ErrInvalidArgument", err)
	}
	if err := tree.Contribute("p1", "ghost", 10); !errors.Is(err, impl.ErrUnknownNode) {
		t.Fatalf("unknown node error = %v, want ErrUnknownNode", err)
	}
	if err := tree.Contribute("p1", "base", 0); !errors.Is(err, impl.ErrInvalidPoints) {
		t.Fatalf("zero points error = %v, want ErrInvalidPoints", err)
	}
	if err := tree.Contribute("p1", "base", -5); !errors.Is(err, impl.ErrInvalidPoints) {
		t.Fatalf("negative points error = %v, want ErrInvalidPoints", err)
	}
	if state := techState(t, tree); state.Points != 0 {
		t.Fatalf("points after rejected contributions = %d, want 0", state.Points)
	}
}

func TestContributeAccumulatesPerPlayerAndPool(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	contribute(t, tree, "p1", "base", 30)
	contribute(t, tree, "p2", "base", 20)
	state := techState(t, tree)
	if state.Points != 50 {
		t.Fatalf("shared pool = %d, want 50", state.Points)
	}
	first, err := tree.PlayerPoints("p1")
	if err != nil {
		t.Fatalf("PlayerPoints(p1) failed: %v", err)
	}
	second, err := tree.PlayerPoints("p2")
	if err != nil {
		t.Fatalf("PlayerPoints(p2) failed: %v", err)
	}
	if first != 30 || second != 20 {
		t.Fatalf("player points = %d/%d, want 30/20", first, second)
	}
	if _, err := tree.PlayerPoints("ghost"); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("unknown player error = %v, want ErrUnknownPlayer", err)
	}
}

func TestContributeEnforcesPointCap(t *testing.T) {
	tree := impl.NewGuildTechTree(4, 50, 50, time.Hour)
	tree.SetNow(techBase)
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	contribute(t, tree, "p1", "base", 40)
	if err := tree.Contribute("p1", "base", 20); !errors.Is(err, impl.ErrPointCap) {
		t.Fatalf("over cap error = %v, want ErrPointCap", err)
	}
	state := techState(t, tree)
	if state.Points != 40 {
		t.Fatalf("pool after over-cap rejection = %d, want 40", state.Points)
	}
	points, err := tree.PlayerPoints("p1")
	if err != nil {
		t.Fatalf("PlayerPoints failed: %v", err)
	}
	if points != 40 {
		t.Fatalf("player points after over-cap rejection = %d, want 40", points)
	}
}

func TestUnlockAndUpgradeConsumeCostTable(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10, 25}})
	contribute(t, tree, "p1", "base", 35)
	if err := tree.Unlock("base"); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	state := techState(t, tree)
	if state.Levels["base"] != 1 || state.Points != 25 {
		t.Fatalf("state after unlock = level %d points %d, want level 1 points 25", state.Levels["base"], state.Points)
	}
	if err := tree.Unlock("base"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second Unlock error = %v, want ErrInvalidState", err)
	}
	if err := tree.Upgrade("base"); err != nil {
		t.Fatalf("Upgrade failed: %v", err)
	}
	state = techState(t, tree)
	if state.Levels["base"] != 2 || state.Points != 0 {
		t.Fatalf("state after upgrade = level %d points %d, want level 2 points 0", state.Levels["base"], state.Points)
	}
	if err := tree.Upgrade("base"); !errors.Is(err, impl.ErrMaxLevel) {
		t.Fatalf("upgrade at max error = %v, want ErrMaxLevel", err)
	}
}

func TestUnlockRejectsInsufficientPoints(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	if err := tree.Unlock("base"); !errors.Is(err, impl.ErrInsufficientPoints) {
		t.Fatalf("unlock without points error = %v, want ErrInsufficientPoints", err)
	}
	state := techState(t, tree)
	if state.Levels["base"] != 0 || state.Points != 0 {
		t.Fatalf("state after failed unlock = level %d points %d, want 0/0", state.Levels["base"], state.Points)
	}
}

func TestUnlockEnforcesGuildLevelGate(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "gate", Costs: []int{10}, GuildLevel: 3})
	if err := tree.SetGuildLevel(1); err != nil {
		t.Fatalf("SetGuildLevel(1) failed: %v", err)
	}
	contribute(t, tree, "p1", "gate", 20)
	if err := tree.Unlock("gate"); !errors.Is(err, impl.ErrGuildLevelTooLow) {
		t.Fatalf("low guild level error = %v, want ErrGuildLevelTooLow", err)
	}
	if err := tree.SetGuildLevel(0); !errors.Is(err, impl.ErrInvalidGuildLevel) {
		t.Fatalf("zero guild level error = %v, want ErrInvalidGuildLevel", err)
	}
	if err := tree.SetGuildLevel(3); err != nil {
		t.Fatalf("SetGuildLevel(3) failed: %v", err)
	}
	if err := tree.Unlock("gate"); err != nil {
		t.Fatalf("Unlock after level raise failed: %v", err)
	}
}

func TestLeaveDeductsUnspentContribution(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{40}})
	contribute(t, tree, "p1", "base", 100)
	if err := tree.Unlock("base"); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	if err := tree.Leave("p1"); err != nil {
		t.Fatalf("Leave failed: %v", err)
	}
	state := techState(t, tree)
	if state.Points != 0 {
		t.Fatalf("pool after leave = %d, want 0", state.Points)
	}
	if state.Levels["base"] != 1 {
		t.Fatalf("level after leave = %d, want 1", state.Levels["base"])
	}
	if _, err := tree.PlayerPoints("p1"); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("PlayerPoints after leave error = %v, want ErrUnknownPlayer", err)
	}
	if err := tree.Leave("p1"); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("second Leave error = %v, want ErrUnknownPlayer", err)
	}
}

func TestStateReturnsIndependentCopy(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	contribute(t, tree, "p1", "base", 30)
	if err := tree.Unlock("base"); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	state := techState(t, tree)
	if state.Points != 20 || state.Levels["base"] != 1 || state.RespecCount != 0 {
		t.Fatalf("state = %+v, want points 20 level 1 respec 0", state)
	}
	state.Levels["base"] = 9
	state.Points = 999
	again := techState(t, tree)
	if again.Levels["base"] != 1 || again.Points != 20 {
		t.Fatalf("state mutated through returned copy: %+v", again)
	}
}

func TestSnapshotRestoreKeepsNodesAndContributions(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10, 20}})
	addNode(t, tree, impl.TechNode{ID: "adv", Requires: "base", RequiresLevel: 1, Costs: []int{15}, GuildLevel: 2})
	if err := tree.SetGuildLevel(2); err != nil {
		t.Fatalf("SetGuildLevel failed: %v", err)
	}
	contribute(t, tree, "p1", "base", 100)
	contribute(t, tree, "p2", "base", 50)
	if err := tree.Unlock("base"); err != nil {
		t.Fatalf("Unlock failed: %v", err)
	}
	if err := tree.Upgrade("base"); err != nil {
		t.Fatalf("Upgrade failed: %v", err)
	}
	payload, err := tree.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	other := impl.NewGuildTechTree(1, 50, 0, time.Minute)
	other.SetNow(techBase)
	if err := other.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state := techState(t, other)
	if state.Points != 120 || state.GuildLevel != 2 || state.Levels["base"] != 2 || state.Levels["adv"] != 0 {
		t.Fatalf("restored state = %+v, want points 120 guild 2 base 2 adv 0", state)
	}
	first, err := other.PlayerPoints("p1")
	if err != nil {
		t.Fatalf("PlayerPoints(p1) after restore failed: %v", err)
	}
	second, err := other.PlayerPoints("p2")
	if err != nil {
		t.Fatalf("PlayerPoints(p2) after restore failed: %v", err)
	}
	if first != 100 || second != 50 {
		t.Fatalf("restored player points = %d/%d, want 100/50", first, second)
	}
}

func TestRestoreRejectsCorruptPayloadAndKeepsTree(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	contribute(t, tree, "p1", "base", 30)
	if err := tree.Restore([]byte("broken tech snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	state := techState(t, tree)
	if state.Points != 30 || state.Levels["base"] != 0 || len(state.Levels) != 1 {
		t.Fatalf("state after failed restore = %+v, want untouched tree", state)
	}
}

func TestConcurrentContributeLosesNoPoints(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10}})
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := tree.Contribute("p1", "base", 10); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Contribute failed: %v", err)
	}
	state := techState(t, tree)
	if state.Points != 80 {
		t.Fatalf("pool after concurrent contributions = %d, want 80", state.Points)
	}
	points, err := tree.PlayerPoints("p1")
	if err != nil {
		t.Fatalf("PlayerPoints failed: %v", err)
	}
	if points != 80 {
		t.Fatalf("player points after concurrent contributions = %d, want 80", points)
	}
}

func TestUpgradeRequiresUnlockedNode(t *testing.T) {
	tree := newTree()
	addNode(t, tree, impl.TechNode{ID: "base", Costs: []int{10, 20}})
	contribute(t, tree, "p1", "base", 30)
	if err := tree.Upgrade("base"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("upgrade locked node error = %v, want ErrInvalidState", err)
	}
	state := techState(t, tree)
	if state.Levels["base"] != 0 || state.Points != 30 {
		t.Fatalf("state after rejected upgrade = level %d points %d, want 0/30", state.Levels["base"], state.Points)
	}
	if err := tree.Upgrade("ghost"); !errors.Is(err, impl.ErrUnknownNode) {
		t.Fatalf("upgrade unknown node error = %v, want ErrUnknownNode", err)
	}
	if err := tree.Unlock("ghost"); !errors.Is(err, impl.ErrUnknownNode) {
		t.Fatalf("unlock unknown node error = %v, want ErrUnknownNode", err)
	}
}
