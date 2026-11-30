package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-dev-04"
)

func testWantedConfig() impl.WantedConfig {
	return impl.WantedConfig{
		MaxLevel:          5,
		LevelStep:         10,
		SeverityUnit:      5,
		WitnessBonus:      2,
		DecayPerTick:      1,
		MinDwellTicks:     10,
		MaxEvidence:       10,
		MaxJurisdictions:  5,
		MaxBounty:         1000,
		BountyPerSeverity: 10,
	}
}

func mustTracker(t *testing.T, cfg impl.WantedConfig) *impl.WantedLevelTracker {
	t.Helper()
	tr, err := impl.NewWantedLevelTracker(cfg)
	if err != nil {
		t.Fatalf("NewWantedLevelTracker failed: %v", err)
	}
	return tr
}

func mustPlayer(t *testing.T, tr *impl.WantedLevelTracker, id string) {
	t.Helper()
	if err := tr.RegisterPlayer(id); err != nil {
		t.Fatalf("RegisterPlayer(%s) failed: %v", id, err)
	}
}

func mustWitness(t *testing.T, tr *impl.WantedLevelTracker, id, jurisdiction string, x, y, sight int) {
	t.Helper()
	err := tr.RegisterWitness(impl.Witness{ID: id, Jurisdiction: jurisdiction, X: x, Y: y, Sight: sight})
	if err != nil {
		t.Fatalf("RegisterWitness(%s) failed: %v", id, err)
	}
}

func mustReportCrime(t *testing.T, tr *impl.WantedLevelTracker, report impl.CrimeReport) impl.WantedState {
	t.Helper()
	state, err := tr.ReportCrime(report)
	if err != nil {
		t.Fatalf("ReportCrime(%s) failed: %v", report.CrimeID, err)
	}
	return state
}

func TestConfigValidation(t *testing.T) {
	bad := testWantedConfig()
	bad.MaxLevel = 0
	if _, err := impl.NewWantedLevelTracker(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero max level error = %v, want ErrInvalidConfig", err)
	}
	bad = testWantedConfig()
	bad.LevelStep = 0
	if _, err := impl.NewWantedLevelTracker(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero level step error = %v, want ErrInvalidConfig", err)
	}
	bad = testWantedConfig()
	bad.MaxEvidence = 0
	if _, err := impl.NewWantedLevelTracker(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero evidence cap error = %v, want ErrInvalidConfig", err)
	}
	bad = testWantedConfig()
	bad.DecayPerTick = 0
	if _, err := impl.NewWantedLevelTracker(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero decay error = %v, want ErrInvalidConfig", err)
	}
}

func TestRegistrationValidation(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	if err := tr.RegisterPlayer("  "); !errors.Is(err, impl.ErrEmptyID) {
		t.Fatalf("blank player error = %v, want ErrEmptyID", err)
	}
	mustPlayer(t, tr, "p")
	if err := tr.RegisterPlayer("p"); !errors.Is(err, impl.ErrDuplicatePlayer) {
		t.Fatalf("duplicate player error = %v, want ErrDuplicatePlayer", err)
	}
	if err := tr.RegisterWitness(impl.Witness{ID: " ", Jurisdiction: "j1", Sight: 3}); !errors.Is(err, impl.ErrEmptyID) {
		t.Fatalf("blank witness error = %v, want ErrEmptyID", err)
	}
	if err := tr.RegisterWitness(impl.Witness{ID: "w1", Jurisdiction: "j1", Sight: 0}); !errors.Is(err, impl.ErrInvalidWitness) {
		t.Fatalf("zero sight error = %v, want ErrInvalidWitness", err)
	}
	mustWitness(t, tr, "w1", "j1", 0, 0, 3)
	if err := tr.RegisterWitness(impl.Witness{ID: "w1", Jurisdiction: "j1", Sight: 3}); !errors.Is(err, impl.ErrDuplicateWitness) {
		t.Fatalf("duplicate witness error = %v, want ErrDuplicateWitness", err)
	}
}

func TestReportRejectsUnknownAndBadInput(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)

	base := impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w1"}
	if _, err := tr.ReportCrime(base); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("unknown player error = %v, want ErrUnknownPlayer", err)
	}

	mustPlayer(t, tr, "p")
	base.WitnessID = "ghost"
	if _, err := tr.ReportCrime(base); !errors.Is(err, impl.ErrUnknownWitness) {
		t.Fatalf("unknown witness error = %v, want ErrUnknownWitness", err)
	}

	base.WitnessID = "w1"
	base.Severity = 0
	if _, err := tr.ReportCrime(base); !errors.Is(err, impl.ErrInvalidCrime) {
		t.Fatalf("zero severity error = %v, want ErrInvalidCrime", err)
	}
	base.Severity = 2
	base.CrimeID = " "
	if _, err := tr.ReportCrime(base); !errors.Is(err, impl.ErrInvalidCrime) {
		t.Fatalf("blank crime id error = %v, want ErrInvalidCrime", err)
	}
	base.CrimeID = "c1"
	base.Kind = " "
	if _, err := tr.ReportCrime(base); !errors.Is(err, impl.ErrInvalidCrime) {
		t.Fatalf("blank kind error = %v, want ErrInvalidCrime", err)
	}
}

func TestWitnessSightOcclusionAndJurisdiction(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 3)
	mustWitness(t, tr, "w2", "j2", 0, 0, 3)

	far := impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 10, Y: 10, WitnessID: "w1"}
	if _, err := tr.ReportCrime(far); !errors.Is(err, impl.ErrWitnessTooFar) {
		t.Fatalf("far witness error = %v, want ErrWitnessTooFar", err)
	}

	blocked := far
	blocked.X, blocked.Y = 1, 1
	blocked.Occluded = true
	if _, err := tr.ReportCrime(blocked); !errors.Is(err, impl.ErrWitnessBlocked) {
		t.Fatalf("occluded witness error = %v, want ErrWitnessBlocked", err)
	}

	foreign := far
	foreign.X, foreign.Y = 1, 1
	foreign.WitnessID = "w2"
	if _, err := tr.ReportCrime(foreign); !errors.Is(err, impl.ErrWitnessOutOfJurisdiction) {
		t.Fatalf("foreign witness error = %v, want ErrWitnessOutOfJurisdiction", err)
	}
}

func TestReportSameCrimeMergesWitnesses(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustWitness(t, tr, "w2", "j1", 1, 0, 5)

	first := mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w1"})
	second := mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w2"})

	if first.Evidence != 1 || second.Evidence != 1 {
		t.Fatalf("evidence count first=%d second=%d, want 1", first.Evidence, second.Evidence)
	}
	if second.Witnesses != 2 {
		t.Fatalf("witness count = %d, want 2", second.Witnesses)
	}
	if second.Wanted != 12 {
		t.Fatalf("wanted = %d, want 12", second.Wanted)
	}
}

func TestDuplicateWitnessReportIsIdempotent(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)

	report := impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w1"}
	first := mustReportCrime(t, tr, report)
	second := mustReportCrime(t, tr, report)
	if second.Evidence != 1 || second.Witnesses != 1 || second.Wanted != first.Wanted {
		t.Fatalf("duplicate report changed state: first=%+v second=%+v", first, second)
	}
}

func TestWantedTiersAndSuspectedStatus(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)

	low := mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 1, X: 1, Y: 1, WitnessID: "w1"})
	if low.Status != impl.StatusSuspected || low.Level != 0 {
		t.Fatalf("low crime state = %+v, want suspected level 0", low)
	}

	mid := mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c2", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 1, X: 1, Y: 1, WitnessID: "w1"})
	if mid.Status != impl.StatusWanted || mid.Level != 1 {
		t.Fatalf("second crime state = %+v, want wanted level 1", mid)
	}

	high := mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c3", PlayerID: "p", Jurisdiction: "j1", Kind: "robbery", Severity: 2, X: 1, Y: 1, WitnessID: "w1"})
	if high.Level != 2 {
		t.Fatalf("third crime level = %d, want 2", high.Level)
	}
}

func TestDecayRespectsMinimumDwell(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, At: 0, WitnessID: "w1"})

	early, err := tr.Decay(5)
	if err != nil {
		t.Fatalf("early Decay failed: %v", err)
	}
	if len(early) != 0 {
		t.Fatalf("early decay changed %v, want none", early)
	}
	if level, err := tr.WantedLevel("p", "j1"); err != nil || level != 1 {
		t.Fatalf("early level = %d err=%v, want 1", level, err)
	}

	later, err := tr.Decay(15)
	if err != nil {
		t.Fatalf("later Decay failed: %v", err)
	}
	if len(later) != 1 || later[0].Before != 10 || later[0].After != 5 {
		t.Fatalf("later decay = %+v, want before 10 after 5", later)
	}
	if later[0].Level != 0 {
		t.Fatalf("decayed level = %d, want 0", later[0].Level)
	}
}

func TestDecayRecomputesLevel(t *testing.T) {
	cfg := testWantedConfig()
	cfg.MinDwellTicks = 0
	tr := mustTracker(t, cfg)
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, At: 0, WitnessID: "w1"})
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c2", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, At: 0, WitnessID: "w1"})

	results, err := tr.Decay(10)
	if err != nil {
		t.Fatalf("Decay failed: %v", err)
	}
	if len(results) != 1 || results[0].After != 10 || results[0].Level != 1 {
		t.Fatalf("decay results = %+v, want after 10 level 1", results)
	}
}

func TestArrestClearsRecordAndPaysWitnesses(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w1"})

	result, err := tr.Arrest("p", "j1")
	if err != nil {
		t.Fatalf("Arrest failed: %v", err)
	}
	if !result.Cleared || result.TotalBounty != 20 {
		t.Fatalf("arrest result = %+v", result)
	}
	if len(result.Payouts) != 1 || result.Payouts[0].WitnessID != "w1" || result.Payouts[0].Amount != 20 {
		t.Fatalf("payouts = %+v", result.Payouts)
	}
	if level, err := tr.WantedLevel("p", "j1"); err != nil || level != 0 {
		t.Fatalf("level after arrest = %d err=%v, want 0", level, err)
	}
	if bounty := tr.Bounty("p"); bounty != 0 {
		t.Fatalf("bounty after arrest = %d, want 0", bounty)
	}
	state, err := tr.Query("p")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.TotalWanted != 0 || state.MaxLevel != 0 {
		t.Fatalf("player after arrest = %+v", state)
	}
}

func TestArrestRejectsDeadUnknownAndClean(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "dead")
	mustPlayer(t, tr, "clean")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "dead", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w1"})
	if err := tr.MarkDead("dead"); err != nil {
		t.Fatalf("MarkDead failed: %v", err)
	}

	if _, err := tr.Arrest("dead", "j1"); !errors.Is(err, impl.ErrTargetDead) {
		t.Fatalf("dead arrest error = %v, want ErrTargetDead", err)
	}
	if _, err := tr.Arrest("ghost", "j1"); !errors.Is(err, impl.ErrUnknownPlayer) {
		t.Fatalf("unknown arrest error = %v, want ErrUnknownPlayer", err)
	}
	if _, err := tr.Arrest("clean", "j1"); !errors.Is(err, impl.ErrAlreadyClean) {
		t.Fatalf("clean arrest error = %v, want ErrAlreadyClean", err)
	}
}

func TestSurrenderClearsWantedRecord(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "robbery", Severity: 3, X: 1, Y: 1, WitnessID: "w1"})

	result, err := tr.Surrender("p", "j1")
	if err != nil {
		t.Fatalf("Surrender failed: %v", err)
	}
	if !result.Cleared || result.TotalBounty != 30 {
		t.Fatalf("surrender result = %+v", result)
	}
	if _, err := tr.Surrender("p", "j1"); !errors.Is(err, impl.ErrAlreadyClean) {
		t.Fatalf("second surrender error = %v, want ErrAlreadyClean", err)
	}
}

func TestMergeIncidentCombinesEvidence(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustWitness(t, tr, "w2", "j1", 1, 0, 5)
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w1"})
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c2", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 1, X: 1, Y: 1, WitnessID: "w2"})

	merged, err := tr.MergeIncident("p", "j1", "c2", "c1")
	if err != nil {
		t.Fatalf("MergeIncident failed: %v", err)
	}
	if merged.Strength != 15 || len(merged.Witnesses) != 2 {
		t.Fatalf("merged incident = %+v", merged)
	}
	state, err := tr.Query("p")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Evidence != 1 || state.TotalWanted != 15 {
		t.Fatalf("state after merge = %+v", state)
	}
	if _, err := tr.MergeIncident("p", "j1", "c1", "c1"); !errors.Is(err, impl.ErrInvalidMerge) {
		t.Fatalf("self merge error = %v, want ErrInvalidMerge", err)
	}
	if _, err := tr.MergeIncident("p", "j1", "missing", "c1"); !errors.Is(err, impl.ErrIncidentNotFound) {
		t.Fatalf("missing merge error = %v, want ErrIncidentNotFound", err)
	}
}

func TestConcurrentReportsMergeSameCrime(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	for i := 0; i < 8; i++ {
		mustWitness(t, tr, fmt.Sprintf("w%d", i), "j1", 0, 0, 10)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := tr.ReportCrime(impl.CrimeReport{
				CrimeID:      "c1",
				PlayerID:     "p",
				Jurisdiction: "j1",
				Kind:         "theft",
				Severity:     2,
				X:            0,
				Y:            0,
				WitnessID:    fmt.Sprintf("w%d", i),
			})
			if err != nil {
				t.Errorf("concurrent report %d failed: %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	state, err := tr.Query("p")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.Evidence != 1 {
		t.Fatalf("evidence = %d, want 1", state.Evidence)
	}
	if len(state.Jurisdictions) != 1 || state.Jurisdictions[0].Witnesses != 8 {
		t.Fatalf("jurisdiction state = %+v", state.Jurisdictions)
	}
}

func TestSnapshotRestoreKeepsWantedState(t *testing.T) {
	tr := mustTracker(t, testWantedConfig())
	mustPlayer(t, tr, "p")
	mustWitness(t, tr, "w1", "j1", 0, 0, 5)
	mustReportCrime(t, tr, impl.CrimeReport{CrimeID: "c1", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, At: 0, WitnessID: "w1"})

	payload, err := tr.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}
	if _, err := tr.Decay(15); err != nil {
		t.Fatalf("post snapshot decay failed: %v", err)
	}

	restored := mustTracker(t, testWantedConfig())
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if level, err := restored.WantedLevel("p", "j1"); err != nil || level != 1 {
		t.Fatalf("restored level = %d err=%v, want 1", level, err)
	}
	state, err := restored.Query("p")
	if err != nil {
		t.Fatalf("restored Query failed: %v", err)
	}
	if state.TotalWanted != 10 || state.TotalBounty != 20 {
		t.Fatalf("restored state = %+v", state)
	}
	if _, err := restored.ReportCrime(impl.CrimeReport{CrimeID: "c2", PlayerID: "p", Jurisdiction: "j1", Kind: "theft", Severity: 2, X: 1, Y: 1, WitnessID: "w1"}); err != nil {
		t.Fatalf("restored witness/report failed: %v", err)
	}

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	if level, err := restored.WantedLevel("p", "j1"); err != nil || level != 2 {
		t.Fatalf("state mutated by bad restore: level=%d err=%v", level, err)
	}
}
