package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-dev-03"
)

func testPacingConfig() impl.PacingConfig {
	return impl.PacingConfig{
		WindowTicks:    1000,
		TierThresholds: []int64{10, 20},
		Hysteresis:     2,
		CooldownTicks:  5,
		MaxAdjustments: 5,
		MaxEvents:      50,
	}
}

func mustDirector(t *testing.T, cfg impl.PacingConfig) *impl.EncounterPacingDirector {
	t.Helper()
	d, err := impl.NewEncounterPacingDirector(cfg)
	if err != nil {
		t.Fatalf("NewEncounterPacingDirector failed: %v", err)
	}
	return d
}

func mustBegin(t *testing.T, d *impl.EncounterPacingDirector, id string, members []string) {
	t.Helper()
	if err := d.BeginEncounter(id, members); err != nil {
		t.Fatalf("BeginEncounter(%s) failed: %v", id, err)
	}
}

func mustReport(t *testing.T, d *impl.EncounterPacingDirector, kind, player string, impact, at int64) {
	t.Helper()
	if err := d.ReportEvent(impl.PacingEvent{Kind: kind, PlayerID: player, Impact: impact, At: at}); err != nil {
		t.Fatalf("ReportEvent(%s,%s) failed: %v", kind, player, err)
	}
}

func TestConfigValidation(t *testing.T) {
	bad := testPacingConfig()
	bad.WindowTicks = 0
	if _, err := impl.NewEncounterPacingDirector(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero window error = %v, want ErrInvalidConfig", err)
	}
	bad = testPacingConfig()
	bad.TierThresholds = []int64{20, 10}
	if _, err := impl.NewEncounterPacingDirector(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("unsorted thresholds error = %v, want ErrInvalidConfig", err)
	}
	bad = testPacingConfig()
	bad.MaxAdjustments = 0
	if _, err := impl.NewEncounterPacingDirector(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero adjustment cap error = %v, want ErrInvalidConfig", err)
	}
	bad = testPacingConfig()
	bad.MaxEvents = 0
	if _, err := impl.NewEncounterPacingDirector(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero event cap error = %v, want ErrInvalidConfig", err)
	}
}

func TestBeginEncounterSetsTierAndParty(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a", "b"})
	if d.Tier() != 0 {
		t.Fatalf("initial tier = %d, want 0", d.Tier())
	}
	window := d.Window()
	if window.Members != 2 || window.Samples != 0 {
		t.Fatalf("initial window = %+v", window)
	}
	if err := d.BeginEncounter("enc-2", []string{"c"}); !errors.Is(err, impl.ErrAlreadyStarted) {
		t.Fatalf("second BeginEncounter error = %v, want ErrAlreadyStarted", err)
	}
}

func TestReportEventValidation(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a", "b"})

	if err := d.ReportEvent(impl.PacingEvent{Kind: " ", PlayerID: "a", Impact: 1}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank kind error = %v, want ErrInvalidEvent", err)
	}
	if err := d.ReportEvent(impl.PacingEvent{Kind: "death", PlayerID: "ghost", Impact: 1}); !errors.Is(err, impl.ErrUnknownMember) {
		t.Fatalf("unknown member error = %v, want ErrUnknownMember", err)
	}
	if err := d.ReportEvent(impl.PacingEvent{Kind: "death", PlayerID: "a", Impact: 1, At: -1}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("negative time error = %v, want ErrInvalidEvent", err)
	}
	mustReport(t, d, "death", "a", 1, 0)
	if d.Window().Samples != 1 {
		t.Fatalf("samples after valid report = %d, want 1", d.Window().Samples)
	}
}

func TestWindowAggregatesScoreAndCounts(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a", "b"})
	mustReport(t, d, "death", "a", 10, 0)
	mustReport(t, d, "down", "b", 6, 0)

	window := d.Window()
	if window.Samples != 2 || window.Score != 8 {
		t.Fatalf("window = %+v, want samples 2 score 8", window)
	}
	if window.Deaths != 1 || window.Downs != 1 {
		t.Fatalf("window counts = %+v", window)
	}
	if window.Members != 2 {
		t.Fatalf("members = %d, want 2", window.Members)
	}
}

func TestWindowPrunesEventsOutsideWindow(t *testing.T) {
	cfg := testPacingConfig()
	cfg.WindowTicks = 10
	d := mustDirector(t, cfg)
	mustBegin(t, d, "enc-1", []string{"a", "b"})
	mustReport(t, d, "death", "a", 10, 80)
	mustReport(t, d, "down", "b", 4, 95)
	if err := d.SetNow(100); err != nil {
		t.Fatalf("SetNow failed: %v", err)
	}

	window := d.Window()
	if window.Samples != 1 {
		t.Fatalf("samples = %d, want 1", window.Samples)
	}
	if window.Score != 2 {
		t.Fatalf("score = %d, want 2", window.Score)
	}
}

func TestTierRaisesWhenScoreCrossesThreshold(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a"})
	mustReport(t, d, "damage", "a", 12, 0)

	change, err := d.Adjust()
	if err != nil {
		t.Fatalf("Adjust failed: %v", err)
	}
	if !change.Changed || change.Tier != 1 || d.Tier() != 1 {
		t.Fatalf("tier change = %+v, tier = %d", change, d.Tier())
	}
	if change.Adjustments != 1 {
		t.Fatalf("adjustments = %d, want 1", change.Adjustments)
	}
}

func TestHysteresisBlocksThresholdNoise(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a"})
	mustReport(t, d, "damage", "a", 11, 0)

	change, err := d.Adjust()
	if err != nil {
		t.Fatalf("Adjust failed: %v", err)
	}
	if change.Changed || change.Tier != 0 || d.Tier() != 0 {
		t.Fatalf("noise changed tier: %+v", change)
	}
	if change.Suggested != 0 {
		t.Fatalf("suggested tier = %d, want 0", change.Suggested)
	}
}

func TestCooldownBlocksConsecutiveAdjustments(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a"})
	mustReport(t, d, "damage", "a", 12, 0)
	if _, err := d.Adjust(); err != nil {
		t.Fatalf("first Adjust failed: %v", err)
	}
	mustReport(t, d, "damage", "a", 20, 1)

	blocked, err := d.Adjust()
	if err != nil {
		t.Fatalf("cooldown Adjust failed: %v", err)
	}
	if blocked.Changed || d.Tier() != 1 {
		t.Fatalf("cooldown allowed change: %+v", blocked)
	}
	if blocked.Suggested != 2 || blocked.Reason == "" {
		t.Fatalf("cooldown outcome = %+v, want suggestion 2", blocked)
	}

	if err := d.SetNow(6); err != nil {
		t.Fatalf("SetNow failed: %v", err)
	}
	change, err := d.Adjust()
	if err != nil {
		t.Fatalf("second Adjust failed: %v", err)
	}
	if !change.Changed || change.Tier != 2 || d.Tier() != 2 {
		t.Fatalf("after cooldown change = %+v tier = %d", change, d.Tier())
	}
}

func TestTierLowersWhenPerformanceFalls(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a"})
	mustReport(t, d, "damage", "a", 25, 0)
	if _, err := d.Adjust(); err != nil {
		t.Fatalf("first Adjust failed: %v", err)
	}
	if err := d.SetNow(6); err != nil {
		t.Fatalf("SetNow failed: %v", err)
	}
	if _, err := d.Adjust(); err != nil {
		t.Fatalf("second Adjust failed: %v", err)
	}
	if d.Tier() != 2 {
		t.Fatalf("tier = %d, want 2", d.Tier())
	}

	mustReport(t, d, "heal", "a", -30, 12)
	change, err := d.Adjust()
	if err != nil {
		t.Fatalf("lower Adjust failed: %v", err)
	}
	if !change.Changed || change.Tier != 1 || d.Tier() != 1 {
		t.Fatalf("lower change = %+v tier = %d", change, d.Tier())
	}
}

func TestFreezeBlocksFurtherChanges(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a"})
	mustReport(t, d, "damage", "a", 50, 0)

	if err := d.Freeze(); err != nil {
		t.Fatalf("Freeze failed: %v", err)
	}
	if _, err := d.Adjust(); !errors.Is(err, impl.ErrFrozen) {
		t.Fatalf("frozen adjust error = %v, want ErrFrozen", err)
	}
	if err := d.ReportEvent(impl.PacingEvent{Kind: "death", PlayerID: "a", Impact: 5, At: 1}); !errors.Is(err, impl.ErrFrozen) {
		t.Fatalf("frozen report error = %v, want ErrFrozen", err)
	}
	if d.Tier() != 0 {
		t.Fatalf("frozen tier = %d, want 0", d.Tier())
	}
}

func TestResetClearsWindowAndTier(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a", "b"})
	mustReport(t, d, "damage", "a", 50, 0)
	if _, err := d.Adjust(); err != nil {
		t.Fatalf("Adjust failed: %v", err)
	}
	if err := d.Freeze(); err != nil {
		t.Fatalf("Freeze failed: %v", err)
	}

	if err := d.Reset("enc-2", []string{"c"}); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if d.Tier() != 0 {
		t.Fatalf("tier after reset = %d, want 0", d.Tier())
	}
	window := d.Window()
	if window.Samples != 0 || window.Members != 1 {
		t.Fatalf("window after reset = %+v", window)
	}
	mustReport(t, d, "damage", "c", 1, 0)
}

func TestExplainReturnsAggregateMetrics(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a", "b"})
	mustReport(t, d, "death", "a", 30, 0)
	mustReport(t, d, "down", "b", 10, 0)
	if _, err := d.Adjust(); err != nil {
		t.Fatalf("Adjust failed: %v", err)
	}

	explanation := d.Explain()
	if explanation.Score != 20 || explanation.Samples != 2 {
		t.Fatalf("explanation metrics = %+v", explanation)
	}
	if explanation.Tier != 1 || explanation.Adjustments != 1 {
		t.Fatalf("explanation tier = %+v", explanation)
	}
	if len(explanation.Reasons) == 0 {
		t.Fatalf("explanation has no reasons after a tier change")
	}
}

func TestPartyChangedTracksPartySize(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a", "b"})

	if err := d.PartyChanged([]string{"a", "b", "c"}); err != nil {
		t.Fatalf("PartyChanged failed: %v", err)
	}
	if d.Window().Members != 3 {
		t.Fatalf("members = %d, want 3", d.Window().Members)
	}
	if err := d.PartyChanged(nil); !errors.Is(err, impl.ErrNoMembers) {
		t.Fatalf("empty party error = %v, want ErrNoMembers", err)
	}
	if err := d.PartyChanged([]string{"a", "a"}); !errors.Is(err, impl.ErrDuplicateMember) {
		t.Fatalf("duplicate party error = %v, want ErrDuplicateMember", err)
	}
}

func TestConcurrentReportsAndTierReads(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	members := make([]string, 8)
	for i := range members {
		members[i] = fmt.Sprintf("p%d", i)
	}
	mustBegin(t, d, "enc-1", members)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := d.ReportEvent(impl.PacingEvent{Kind: "damage", PlayerID: fmt.Sprintf("p%d", i), Impact: 1, At: 0}); err != nil {
				t.Errorf("concurrent report failed: %v", err)
			}
			_ = d.Tier()
		}(i)
	}
	wg.Wait()

	window := d.Window()
	if window.Samples != 8 {
		t.Fatalf("samples = %d, want 8", window.Samples)
	}
	if window.Score != 1 {
		t.Fatalf("score = %d, want 1", window.Score)
	}
}

func TestSnapshotRestoreKeepsWindowAndTier(t *testing.T) {
	d := mustDirector(t, testPacingConfig())
	mustBegin(t, d, "enc-1", []string{"a", "b"})
	mustReport(t, d, "death", "a", 30, 0)
	if _, err := d.Adjust(); err != nil {
		t.Fatalf("Adjust failed: %v", err)
	}
	mustReport(t, d, "down", "b", 5, 1)

	payload, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := mustDirector(t, testPacingConfig())
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Tier() != 1 {
		t.Fatalf("restored tier = %d, want 1", restored.Tier())
	}
	window := restored.Window()
	if window.Samples != 2 || window.Score != 17 {
		t.Fatalf("restored window = %+v", window)
	}
	explanation := restored.Explain()
	if explanation.Adjustments != 1 {
		t.Fatalf("restored adjustments = %d, want 1", explanation.Adjustments)
	}

	if err := restored.Restore([]byte("broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad restore error = %v, want ErrBadSnapshot", err)
	}
	if restored.Tier() != 1 || restored.Window().Samples != 2 {
		t.Fatalf("state mutated by bad restore")
	}
}
