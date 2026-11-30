package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-dev-05"
)

func testMatchConfig() impl.MatchConfig {
	return impl.MatchConfig{
		MatchSeconds:     600,
		MaxRoster:        5,
		MaxSubs:          2,
		MaxTimeouts:      2,
		MaxEvents:        100,
		FoulsPerEjection: 2,
		AppealWindow:     60,
	}
}

func mustMatchBoard(t *testing.T, cfg impl.MatchConfig) *impl.MatchConductBoard {
	t.Helper()
	b, err := impl.NewMatchConductBoard(cfg)
	if err != nil {
		t.Fatalf("NewMatchConductBoard failed: %v", err)
	}
	return b
}

func mustStartMatch(t *testing.T, b *impl.MatchConductBoard, matchID string, home, away []string) {
	t.Helper()
	if err := b.StartMatch(matchID, home, away); err != nil {
		t.Fatalf("StartMatch failed: %v", err)
	}
}

func mustAdvanceClock(t *testing.T, b *impl.MatchConductBoard, seconds int64) {
	t.Helper()
	if err := b.AdvanceClock(seconds); err != nil {
		t.Fatalf("AdvanceClock(%d) failed: %v", seconds, err)
	}
}

func mustScore(t *testing.T, b *impl.MatchConductBoard, team string, points, at int) impl.Scoreboard {
	t.Helper()
	score, err := b.ReportScore(team, points, at)
	if err != nil {
		t.Fatalf("ReportScore(%s,%d) failed: %v", team, points, err)
	}
	return score
}

func TestConfigAndStartValidation(t *testing.T) {
	bad := testMatchConfig()
	bad.MatchSeconds = 0
	if _, err := impl.NewMatchConductBoard(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero clock error = %v, want ErrInvalidConfig", err)
	}
	bad = testMatchConfig()
	bad.MaxRoster = 0
	if _, err := impl.NewMatchConductBoard(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero roster error = %v, want ErrInvalidConfig", err)
	}
	bad = testMatchConfig()
	bad.MaxEvents = 0
	if _, err := impl.NewMatchConductBoard(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero event cap error = %v, want ErrInvalidConfig", err)
	}

	b := mustMatchBoard(t, testMatchConfig())
	if err := b.StartMatch("", []string{"h1"}, []string{"a1"}); !errors.Is(err, impl.ErrEmptyMatchID) {
		t.Fatalf("blank match id error = %v, want ErrEmptyMatchID", err)
	}
	if err := b.StartMatch("m1", nil, []string{"a1"}); !errors.Is(err, impl.ErrInvalidRoster) {
		t.Fatalf("empty home roster error = %v, want ErrInvalidRoster", err)
	}
	if err := b.StartMatch("m1", []string{"x"}, []string{"x"}); !errors.Is(err, impl.ErrDuplicatePlayer) {
		t.Fatalf("duplicate player error = %v, want ErrDuplicatePlayer", err)
	}

	small := testMatchConfig()
	small.MaxRoster = 2
	limited := mustMatchBoard(t, small)
	if err := limited.StartMatch("m1", []string{"h1", "h2", "h3"}, []string{"a1"}); !errors.Is(err, impl.ErrRosterLimit) {
		t.Fatalf("roster limit error = %v, want ErrRosterLimit", err)
	}

	ok := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, ok, "m1", []string{"h1", "h2"}, []string{"a1", "a2"})
	view := ok.Query()
	if view.State != impl.MatchLive || view.Score.Home != 0 || view.Score.Away != 0 {
		t.Fatalf("started view = %+v", view)
	}
	if view.Clock.Seconds != 0 || !view.Clock.Running {
		t.Fatalf("started clock = %+v", view.Clock)
	}
}

func TestClockAdvanceRejectsBackwardsAndOverrun(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})

	mustAdvanceClock(t, b, 10)
	if clock := b.Clock(); clock.Seconds != 10 || !clock.Running {
		t.Fatalf("clock = %+v, want 10 running", clock)
	}
	if err := b.AdvanceClock(-1); !errors.Is(err, impl.ErrClockBackwards) {
		t.Fatalf("backwards clock error = %v, want ErrClockBackwards", err)
	}
	if err := b.AdvanceClock(600); !errors.Is(err, impl.ErrClockOverrun) {
		t.Fatalf("overrun clock error = %v, want ErrClockOverrun", err)
	}
	if clock := b.Clock(); clock.Seconds != 10 {
		t.Fatalf("clock after rejected advances = %d, want 10", clock.Seconds)
	}
}

func TestScoreOnlyLiveWithValidTeamAndPoints(t *testing.T) {
	fresh := mustMatchBoard(t, testMatchConfig())
	if _, err := fresh.ReportScore("home", 2, 0); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("scheduled score error = %v, want ErrWrongState", err)
	}

	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})
	if _, err := b.ReportScore("mid", 2, 0); !errors.Is(err, impl.ErrUnknownTeam) {
		t.Fatalf("unknown team error = %v, want ErrUnknownTeam", err)
	}
	if _, err := b.ReportScore("home", 4, 0); !errors.Is(err, impl.ErrInvalidPoints) {
		t.Fatalf("bad points error = %v, want ErrInvalidPoints", err)
	}
	score := mustScore(t, b, "home", 2, 0)
	if score.Home != 2 || score.Away != 0 {
		t.Fatalf("score = %+v, want 2-0", score)
	}
}

func TestScoreRejectsEventTimeRegression(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})
	mustAdvanceClock(t, b, 10)
	mustScore(t, b, "home", 2, 10)

	if _, err := b.ReportScore("away", 1, 5); !errors.Is(err, impl.ErrClockBackwards) {
		t.Fatalf("regressed event time error = %v, want ErrClockBackwards", err)
	}
	if _, err := b.ReportScore("away", 1, 20); !errors.Is(err, impl.ErrClockBackwards) {
		t.Fatalf("future event time error = %v, want ErrClockBackwards", err)
	}
	if score := b.Score(); score.Home != 2 || score.Away != 0 {
		t.Fatalf("score after rejected reports = %+v", score)
	}
}

func TestFoulAccumulationEjectsPlayer(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1", "h2"}, []string{"a1"})

	first, err := b.ReportFoul(impl.FoulReport{PlayerID: "h1", Team: "home", Kind: "push", At: 0})
	if err != nil {
		t.Fatalf("first foul failed: %v", err)
	}
	if first.Fouls != 1 || first.Ejected {
		t.Fatalf("first foul state = %+v", first)
	}
	second, err := b.ReportFoul(impl.FoulReport{PlayerID: "h1", Team: "home", Kind: "push", At: 0})
	if err != nil {
		t.Fatalf("second foul failed: %v", err)
	}
	if second.Fouls != 2 || !second.Ejected || !second.SuspensionNext {
		t.Fatalf("second foul state = %+v", second)
	}
	if _, err := b.ReportFoul(impl.FoulReport{PlayerID: "h1", Team: "home", Kind: "push", At: 0}); !errors.Is(err, impl.ErrPlayerEjected) {
		t.Fatalf("foul after ejection error = %v, want ErrPlayerEjected", err)
	}
	if _, err := b.ReportFoul(impl.FoulReport{PlayerID: "ghost", Team: "home", Kind: "push", At: 0}); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("unknown foul player error = %v, want ErrUnknownPlayer", err)
	}
}

func TestCardValidationAndDirectRed(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1", "h2"}, []string{"a1", "a2"})

	yellow, err := b.Card(impl.CardReport{PlayerID: "h1", Team: "home", Card: "yellow", At: 0})
	if err != nil {
		t.Fatalf("yellow card failed: %v", err)
	}
	if yellow.Yellow != 1 || yellow.Ejected {
		t.Fatalf("yellow state = %+v", yellow)
	}
	red, err := b.Card(impl.CardReport{PlayerID: "a1", Team: "away", Card: "red", At: 0})
	if err != nil {
		t.Fatalf("red card failed: %v", err)
	}
	if !red.Red || !red.Ejected || !red.SuspensionNext {
		t.Fatalf("red state = %+v", red)
	}
	if _, err := b.Card(impl.CardReport{PlayerID: "a1", Team: "away", Card: "yellow", At: 0}); !errors.Is(err, impl.ErrPlayerEjected) {
		t.Fatalf("card after ejection error = %v, want ErrPlayerEjected", err)
	}
	if _, err := b.Card(impl.CardReport{PlayerID: "ghost", Team: "home", Card: "yellow", At: 0}); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("unknown card player error = %v, want ErrUnknownPlayer", err)
	}
	if _, err := b.Card(impl.CardReport{PlayerID: "h2", Team: "home", Card: "blue", At: 0}); !errors.Is(err, impl.ErrInvalidCard) {
		t.Fatalf("invalid card error = %v, want ErrInvalidCard", err)
	}
}

func TestSubstituteRequiresDeadBall(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1", "h2"}, []string{"a1"})

	if err := b.Substitute("home", "h1", "h3", 0); !errors.Is(err, impl.ErrBallInPlay) {
		t.Fatalf("in play substitution error = %v, want ErrBallInPlay", err)
	}
	if err := b.SetDeadBall(true); err != nil {
		t.Fatalf("SetDeadBall failed: %v", err)
	}
	if err := b.Substitute("home", "h1", "h3", 0); err != nil {
		t.Fatalf("dead ball substitution failed: %v", err)
	}
	view := b.Query()
	if len(view.HomeRoster) != 2 || view.HomeRoster[0] != "h3" || view.HomeRoster[1] != "h2" {
		t.Fatalf("home roster = %v, want [h3 h2]", view.HomeRoster)
	}
	if view.Subs["home"] != 1 {
		t.Fatalf("home subs = %d, want 1", view.Subs["home"])
	}
}

func TestSubstituteLimitsAndRosterChecks(t *testing.T) {
	cfg := testMatchConfig()
	cfg.MaxSubs = 1
	b := mustMatchBoard(t, cfg)
	mustStartMatch(t, b, "m1", []string{"h1", "h2"}, []string{"a1"})
	if err := b.SetDeadBall(true); err != nil {
		t.Fatalf("SetDeadBall failed: %v", err)
	}

	if err := b.Substitute("home", "ghost", "h3", 0); !errors.Is(err, impl.ErrNotInRoster) {
		t.Fatalf("unknown outgoing error = %v, want ErrNotInRoster", err)
	}
	if err := b.Substitute("home", "h1", "h2", 0); !errors.Is(err, impl.ErrDuplicatePlayer) {
		t.Fatalf("incoming on roster error = %v, want ErrDuplicatePlayer", err)
	}
	if err := b.Substitute("home", "h1", "h3", 0); err != nil {
		t.Fatalf("first substitution failed: %v", err)
	}
	if err := b.Substitute("home", "h2", "h4", 0); !errors.Is(err, impl.ErrSubLimit) {
		t.Fatalf("over substitution limit error = %v, want ErrSubLimit", err)
	}
}

func TestTimeoutLimit(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})

	if err := b.Timeout("home", 0); err != nil {
		t.Fatalf("first timeout failed: %v", err)
	}
	if err := b.Timeout("home", 0); err != nil {
		t.Fatalf("second timeout failed: %v", err)
	}
	if err := b.Timeout("home", 0); !errors.Is(err, impl.ErrTimeoutLimit) {
		t.Fatalf("third timeout error = %v, want ErrTimeoutLimit", err)
	}
	if err := b.Timeout("bench", 0); !errors.Is(err, impl.ErrUnknownTeam) {
		t.Fatalf("unknown timeout team error = %v, want ErrUnknownTeam", err)
	}
}

func TestIntermissionStopsClockAndScoring(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})
	mustAdvanceClock(t, b, 30)

	if err := b.SetIntermission(true); err != nil {
		t.Fatalf("SetIntermission(true) failed: %v", err)
	}
	view := b.Query()
	if view.State != impl.MatchIntermission || view.Clock.Running {
		t.Fatalf("intermission view = %+v", view)
	}
	if _, err := b.ReportScore("home", 2, 30); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("intermission score error = %v, want ErrWrongState", err)
	}
	if err := b.AdvanceClock(1); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("intermission clock error = %v, want ErrWrongState", err)
	}
	if err := b.SetIntermission(false); err != nil {
		t.Fatalf("SetIntermission(false) failed: %v", err)
	}
	mustAdvanceClock(t, b, 1)
	if clock := b.Clock(); clock.Seconds != 31 || !clock.Running {
		t.Fatalf("resumed clock = %+v", clock)
	}
}

func TestFinishAndFreezeResult(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})
	mustScore(t, b, "home", 3, 0)
	mustScore(t, b, "away", 1, 0)

	result, err := b.Finish()
	if err != nil {
		t.Fatalf("Finish failed: %v", err)
	}
	if result.State != impl.MatchCompleted || result.Winner != "home" || result.Home != 3 || result.Away != 1 {
		t.Fatalf("result = %+v", result)
	}
	if view := b.Query(); view.State != impl.MatchCompleted {
		t.Fatalf("state after finish = %s", view.State)
	}

	frozen, err := b.FreezeResult()
	if err != nil {
		t.Fatalf("FreezeResult failed: %v", err)
	}
	if !frozen.Frozen {
		t.Fatalf("frozen result = %+v", frozen)
	}
	again, err := b.FreezeResult()
	if err != nil {
		t.Fatalf("second FreezeResult failed: %v", err)
	}
	if !again.Frozen {
		t.Fatalf("second freeze result = %+v", again)
	}
}

func TestAbandonRecordsResult(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})
	mustScore(t, b, "home", 1, 0)

	if _, err := b.Abandon("home", " ", 0); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank abandon reason error = %v, want ErrReasonRequired", err)
	}
	result, err := b.Abandon("home", "injury", 0)
	if err != nil {
		t.Fatalf("Abandon failed: %v", err)
	}
	if result.State != impl.MatchAbandoned || result.AbandonedBy != "home" || result.Winner != "away" {
		t.Fatalf("abandon result = %+v", result)
	}
	if result.Home != 1 || result.Away != 0 {
		t.Fatalf("abandon score = %d-%d, want 1-0", result.Home, result.Away)
	}
	if _, err := b.Abandon("away", "late", 0); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("second abandon error = %v, want ErrWrongState", err)
	}
}

func TestEventReplayIsContiguous(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})
	mustScore(t, b, "home", 2, 0)
	mustScore(t, b, "away", 3, 0)
	if _, err := b.ReportFoul(impl.FoulReport{PlayerID: "h1", Team: "home", Kind: "push", At: 0}); err != nil {
		t.Fatalf("ReportFoul failed: %v", err)
	}

	events, err := b.Events(0)
	if err != nil {
		t.Fatalf("Events failed: %v", err)
	}
	if len(events) != 4 {
		t.Fatalf("events = %d, want 4", len(events))
	}
	var home, away int
	for i, event := range events {
		if event.Seq != int64(i+1) {
			t.Fatalf("event[%d] seq = %d, want %d", i, event.Seq, i+1)
		}
		if event.Kind == "score" {
			if event.Team == "home" {
				home += event.Points
			} else {
				away += event.Points
			}
		}
	}
	if home != 2 || away != 3 {
		t.Fatalf("replayed score = %d-%d, want 2-3", home, away)
	}

	tail, err := b.Events(events[len(events)-1].Seq - 1)
	if err != nil {
		t.Fatalf("tail Events failed: %v", err)
	}
	if len(tail) != 1 || tail[0].Seq != events[len(events)-1].Seq {
		t.Fatalf("tail events = %+v", tail)
	}
	if _, err := b.Events(-1); !errors.Is(err, impl.ErrInvalidSeq) {
		t.Fatalf("negative cursor error = %v, want ErrInvalidSeq", err)
	}
}

func TestConcurrentScoringIsAtomic(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1"}, []string{"a1"})
	mustAdvanceClock(t, b, 100)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			team := "home"
			points := 2
			if i%2 == 1 {
				team = "away"
				points = 1
			}
			if _, err := b.ReportScore(team, points, 50); err != nil {
				t.Errorf("concurrent score %d failed: %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	score := b.Score()
	if score.Home != 8 || score.Away != 4 {
		t.Fatalf("score = %+v, want 8-4", score)
	}
	if view := b.Query(); view.EventCount != 9 {
		t.Fatalf("event count = %d, want 9", view.EventCount)
	}
}

func TestSnapshotRestoreKeepsMatchState(t *testing.T) {
	b := mustMatchBoard(t, testMatchConfig())
	mustStartMatch(t, b, "m1", []string{"h1", "h2"}, []string{"a1"})
	mustAdvanceClock(t, b, 20)
	mustScore(t, b, "home", 2, 10)
	mustScore(t, b, "away", 1, 15)
	if _, err := b.ReportFoul(impl.FoulReport{PlayerID: "h1", Team: "home", Kind: "push", At: 16}); err != nil {
		t.Fatalf("ReportFoul failed: %v", err)
	}
	if err := b.SetDeadBall(true); err != nil {
		t.Fatalf("SetDeadBall failed: %v", err)
	}
	if err := b.Substitute("home", "h1", "h3", 17); err != nil {
		t.Fatalf("Substitute failed: %v", err)
	}
	if err := b.Timeout("away", 18); err != nil {
		t.Fatalf("Timeout failed: %v", err)
	}

	payload, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}
	mustAdvanceClock(t, b, 30)
	mustScore(t, b, "home", 3, 40)

	restored := mustMatchBoard(t, testMatchConfig())
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view := restored.Query()
	if view.State != impl.MatchLive || view.Clock.Seconds != 20 {
		t.Fatalf("restored view = %+v", view)
	}
	if view.Score.Home != 2 || view.Score.Away != 1 {
		t.Fatalf("restored score = %+v", view.Score)
	}
	if len(view.HomeRoster) != 2 || view.HomeRoster[0] != "h3" {
		t.Fatalf("restored home roster = %v", view.HomeRoster)
	}
	if view.Subs["home"] != 1 || view.Timeouts["away"] != 1 {
		t.Fatalf("restored counters = subs %d timeouts %d", view.Subs["home"], view.Timeouts["away"])
	}
	if view.EventCount != 6 {
		t.Fatalf("restored event count = %d, want 6", view.EventCount)
	}
	mustScore(t, restored, "away", 2, 20)

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	after := restored.Query()
	if after.Score.Home != 2 || after.Score.Away != 3 {
		t.Fatalf("state mutated by bad restore: %+v", after.Score)
	}
}
