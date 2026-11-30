package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-infra-sre-05"
)

func newVerifier() *impl.RestoreDrillVerifier {
	return impl.NewRestoreDrillVerifier(impl.DrillConfig{
		MaxActiveDrills:   4,
		MaxChecksPerSet:   6,
		MaxEvidence:       20,
		TempSpaceCapacity: 50,
	})
}

func validSpec(temp int) impl.BackupSetSpec {
	return impl.BackupSetSpec{
		Points: []impl.RecoveryPoint{
			{ID: "rp-1", Targets: []string{"orders", "users"}},
			{ID: "rp-2", Targets: []string{"orders"}},
		},
		RequiredTargets: []string{"orders", "users"},
		Checks:          []string{"row_counts", "indexes", "checksum"},
		TempSpace:       temp,
	}
}

func registerSet(t *testing.T, v *impl.RestoreDrillVerifier, id string, temp int) {
	t.Helper()
	if err := v.RegisterBackupSet(id, validSpec(temp)); err != nil {
		t.Fatalf("RegisterBackupSet(%s) failed: %v", id, err)
	}
}

func planDrill(t *testing.T, v *impl.RestoreDrillVerifier, set, cycle, point string) impl.Drill {
	t.Helper()
	d, err := v.PlanDrill(set, cycle, point)
	if err != nil {
		t.Fatalf("PlanDrill(%s/%s) failed: %v", set, cycle, err)
	}
	return d
}

func startDrill(t *testing.T, v *impl.RestoreDrillVerifier, id string) impl.Drill {
	t.Helper()
	d, err := v.StartDrill(id)
	if err != nil {
		t.Fatalf("StartDrill(%s) failed: %v", id, err)
	}
	return d
}

func verifyingDrill(t *testing.T, v *impl.RestoreDrillVerifier) impl.Drill {
	t.Helper()
	registerSet(t, v, "set-a", 6)
	d := planDrill(t, v, "set-a", "c1", "rp-1")
	startDrill(t, v, d.ID)
	if err := v.ReportRestore(d.ID, true); err != nil {
		t.Fatalf("ReportRestore failed: %v", err)
	}
	return d
}

func passedDrill(t *testing.T, v *impl.RestoreDrillVerifier) impl.Drill {
	t.Helper()
	d := verifyingDrill(t, v)
	for _, check := range []string{"row_counts", "indexes", "checksum"} {
		if _, err := v.Verify(d.ID, check, true); err != nil {
			t.Fatalf("Verify(%s) failed: %v", check, err)
		}
	}
	return d
}

func TestRegisterBackupSetBindsPointsAndChecks(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)

	if stats := v.Stats(); stats.BackupSets != 1 {
		t.Fatalf("BackupSets = %d, want 1", stats.BackupSets)
	}
	if history := v.History("set-a"); len(history) != 0 {
		t.Fatalf("history = %+v, want empty", history)
	}
}

func TestRegisterBackupSetValidatesInput(t *testing.T) {
	v := newVerifier()

	if err := v.RegisterBackupSet("  ", validSpec(6)); !errors.Is(err, impl.ErrInvalidBackupSet) {
		t.Fatalf("blank id error = %v, want ErrInvalidBackupSet", err)
	}
	if err := v.RegisterBackupSet("set-a", impl.BackupSetSpec{RequiredTargets: []string{"orders"}, Checks: []string{"c"}, TempSpace: 1}); !errors.Is(err, impl.ErrInvalidBackupSet) {
		t.Fatalf("no points error = %v, want ErrInvalidBackupSet", err)
	}

	dupPoints := validSpec(6)
	dupPoints.Points = append(dupPoints.Points, impl.RecoveryPoint{ID: "rp-1", Targets: []string{"orders", "users"}})
	if err := v.RegisterBackupSet("set-a", dupPoints); !errors.Is(err, impl.ErrInvalidBackupSet) {
		t.Fatalf("duplicate point error = %v, want ErrInvalidBackupSet", err)
	}

	noTargets := validSpec(6)
	noTargets.RequiredTargets = nil
	if err := v.RegisterBackupSet("set-a", noTargets); !errors.Is(err, impl.ErrInvalidBackupSet) {
		t.Fatalf("no targets error = %v, want ErrInvalidBackupSet", err)
	}

	dupChecks := validSpec(6)
	dupChecks.Checks = []string{"row_counts", "row_counts"}
	if err := v.RegisterBackupSet("set-a", dupChecks); !errors.Is(err, impl.ErrInvalidBackupSet) {
		t.Fatalf("duplicate check error = %v, want ErrInvalidBackupSet", err)
	}

	registerSet(t, v, "set-a", 6)
	if err := v.RegisterBackupSet("set-a", validSpec(6)); !errors.Is(err, impl.ErrBackupSetExists) {
		t.Fatalf("duplicate set error = %v, want ErrBackupSetExists", err)
	}
}

func TestRegisterBackupSetEnforcesCheckLimit(t *testing.T) {
	v := impl.NewRestoreDrillVerifier(impl.DrillConfig{MaxActiveDrills: 2, MaxChecksPerSet: 2, MaxEvidence: 5, TempSpaceCapacity: 20})
	spec := validSpec(4)
	spec.Checks = []string{"row_counts", "indexes", "checksum"}

	if err := v.RegisterBackupSet("set-a", spec); !errors.Is(err, impl.ErrCheckLimit) {
		t.Fatalf("check limit error = %v, want ErrCheckLimit", err)
	}
	if stats := v.Stats(); stats.BackupSets != 0 {
		t.Fatalf("BackupSets = %d, want 0 after rejection", stats.BackupSets)
	}
}

func TestPlanDrillRequiresPointCoveringTargets(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)

	if _, err := v.PlanDrill("set-a", "c1", "rp-2"); !errors.Is(err, impl.ErrTargetMissing) {
		t.Fatalf("missing target error = %v, want ErrTargetMissing", err)
	}
	if history := v.History("set-a"); len(history) != 0 {
		t.Fatalf("rejected plan created a drill: %+v", history)
	}
}

func TestPlanDrillRejectsUnknownSetAndPoint(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)

	if _, err := v.PlanDrill("set-missing", "c1", "rp-1"); !errors.Is(err, impl.ErrBackupSetNotFound) {
		t.Fatalf("unknown set error = %v, want ErrBackupSetNotFound", err)
	}
	if _, err := v.PlanDrill("set-a", "c1", "rp-missing"); !errors.Is(err, impl.ErrRecoveryPointNotFound) {
		t.Fatalf("unknown point error = %v, want ErrRecoveryPointNotFound", err)
	}
	if _, err := v.PlanDrill("set-a", "  ", "rp-1"); !errors.Is(err, impl.ErrInvalidCycle) {
		t.Fatalf("blank cycle error = %v, want ErrInvalidCycle", err)
	}
}

func TestPlanDrillRejectsSecondActiveDrill(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)
	planDrill(t, v, "set-a", "c1", "rp-1")

	if _, err := v.PlanDrill("set-a", "c2", "rp-1"); !errors.Is(err, impl.ErrDrillInProgress) {
		t.Fatalf("second plan error = %v, want ErrDrillInProgress", err)
	}
	if history := v.History("set-a"); len(history) != 1 {
		t.Fatalf("history = %d drills, want 1", len(history))
	}
}

func TestStartDrillAllocatesTempSpace(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)
	planned := planDrill(t, v, "set-a", "c1", "rp-1")

	started := startDrill(t, v, planned.ID)
	if started.State != impl.DrillRestoring {
		t.Fatalf("State = %q, want restoring", started.State)
	}
	if started.TempSpace != 6 {
		t.Fatalf("TempSpace = %d, want 6", started.TempSpace)
	}
	usage := v.TempUsage()
	if usage.Used != 6 || usage.Capacity != 50 {
		t.Fatalf("temp usage = %+v, want used=6 capacity=50", usage)
	}
	if len(usage.Drills) != 1 || usage.Drills[0] != planned.ID {
		t.Fatalf("mounted drills = %v, want [%s]", usage.Drills, planned.ID)
	}
	if stats := v.Stats(); stats.Active != 1 {
		t.Fatalf("Active = %d, want 1", stats.Active)
	}
}

func TestStartDrillRepeatsActiveDrill(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)
	planned := planDrill(t, v, "set-a", "c1", "rp-1")

	if _, err := v.StartDrill("drill-missing"); !errors.Is(err, impl.ErrDrillNotFound) {
		t.Fatalf("unknown drill error = %v, want ErrDrillNotFound", err)
	}
	first := startDrill(t, v, planned.ID)
	second := startDrill(t, v, planned.ID)
	if second.ID != first.ID || second.State != impl.DrillRestoring {
		t.Fatalf("repeated start = %+v, want same restoring drill %s", second, first.ID)
	}
	if usage := v.TempUsage(); usage.Used != 6 {
		t.Fatalf("temp used after repeated start = %d, want 6", usage.Used)
	}
}

func TestStartDrillEnforcesTempCapacity(t *testing.T) {
	v := impl.NewRestoreDrillVerifier(impl.DrillConfig{MaxActiveDrills: 4, MaxChecksPerSet: 6, MaxEvidence: 20, TempSpaceCapacity: 10})
	registerSet(t, v, "set-a", 6)
	registerSet(t, v, "set-b", 6)
	first := planDrill(t, v, "set-a", "c1", "rp-1")
	second := planDrill(t, v, "set-b", "c1", "rp-1")

	startDrill(t, v, first.ID)
	if _, err := v.StartDrill(second.ID); !errors.Is(err, impl.ErrTempSpaceExhausted) {
		t.Fatalf("second start error = %v, want ErrTempSpaceExhausted", err)
	}
	if stats := v.Stats(); stats.TempUsed != 6 {
		t.Fatalf("TempUsed = %d, want 6", stats.TempUsed)
	}
	d, ok := v.DrillState(second.ID)
	if !ok || d.State != impl.DrillPlanned {
		t.Fatalf("second drill = %+v ok=%v, want planned", d, ok)
	}
}

func TestReportRestoreMovesToVerifying(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)
	planned := planDrill(t, v, "set-a", "c1", "rp-1")

	if err := v.ReportRestore(planned.ID, true); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("report planned error = %v, want ErrInvalidState", err)
	}
	if err := v.ReportRestore("drill-missing", true); !errors.Is(err, impl.ErrDrillNotFound) {
		t.Fatalf("unknown drill error = %v, want ErrDrillNotFound", err)
	}
	startDrill(t, v, planned.ID)
	if err := v.ReportRestore(planned.ID, true); err != nil {
		t.Fatalf("ReportRestore failed: %v", err)
	}
	d, ok := v.DrillState(planned.ID)
	if !ok || d.State != impl.DrillVerifying {
		t.Fatalf("drill = %+v ok=%v, want verifying", d, ok)
	}
	if err := v.ReportRestore(planned.ID, true); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second report error = %v, want ErrInvalidState", err)
	}
}

func TestVerifyRequiresKnownCheckAndState(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)
	planned := planDrill(t, v, "set-a", "c1", "rp-1")

	if _, err := v.Verify(planned.ID, "row_counts", true); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("verify planned error = %v, want ErrInvalidState", err)
	}
	startDrill(t, v, planned.ID)
	if err := v.ReportRestore(planned.ID, true); err != nil {
		t.Fatalf("ReportRestore failed: %v", err)
	}
	if _, err := v.Verify(planned.ID, "bogus", true); !errors.Is(err, impl.ErrUnknownCheck) {
		t.Fatalf("unknown check error = %v, want ErrUnknownCheck", err)
	}
	if _, err := v.Verify(planned.ID, "row_counts", true); err != nil {
		t.Fatalf("first Verify failed: %v", err)
	}
	if _, err := v.Verify(planned.ID, "row_counts", false); !errors.Is(err, impl.ErrCheckRecorded) {
		t.Fatalf("duplicate check error = %v, want ErrCheckRecorded", err)
	}
	d, ok := v.DrillState(planned.ID)
	if !ok || len(d.Verified) != 1 || d.Verified[0] != "row_counts" {
		t.Fatalf("verified = %+v ok=%v, want [row_counts]", d.Verified, ok)
	}
}

func TestVerifyAllChecksPassMarksDrillPassed(t *testing.T) {
	v := newVerifier()
	d := verifyingDrill(t, v)

	first, err := v.Verify(d.ID, "row_counts", true)
	if err != nil {
		t.Fatalf("Verify(row_counts) failed: %v", err)
	}
	if first.State != impl.DrillVerifying {
		t.Fatalf("state after first check = %q, want verifying", first.State)
	}
	second, err := v.Verify(d.ID, "indexes", true)
	if err != nil {
		t.Fatalf("Verify(indexes) failed: %v", err)
	}
	if second.State != impl.DrillVerifying {
		t.Fatalf("state after second check = %q, want verifying", second.State)
	}
	final, err := v.Verify(d.ID, "checksum", true)
	if err != nil {
		t.Fatalf("Verify(checksum) failed: %v", err)
	}
	if final.State != impl.DrillPassed {
		t.Fatalf("state after all checks = %q, want passed", final.State)
	}
	if len(final.Verified) != 3 {
		t.Fatalf("verified = %v, want 3 checks", final.Verified)
	}
	evidence := v.Evidence(d.ID)
	if len(evidence) != 3 {
		t.Fatalf("evidence = %+v, want 3 records", evidence)
	}
	for _, e := range evidence {
		if !e.Passed || e.Check == "" {
			t.Fatalf("evidence record = %+v, want passed check record", e)
		}
	}
	if stats := v.Stats(); stats.Active != 0 || stats.Archived != 0 {
		t.Fatalf("stats = %+v, want no active and none archived", stats)
	}
}

func TestArchiveReleasesTempSpace(t *testing.T) {
	v := newVerifier()
	d := passedDrill(t, v)

	archived, err := v.Archive(d.ID)
	if err != nil {
		t.Fatalf("Archive failed: %v", err)
	}
	if archived.State != impl.DrillArchived {
		t.Fatalf("State = %q, want archived", archived.State)
	}
	if usage := v.TempUsage(); usage.Used != 0 || len(usage.Drills) != 0 {
		t.Fatalf("temp usage after archive = %+v, want released", usage)
	}
	if _, err := v.Archive(d.ID); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second archive error = %v, want ErrInvalidState", err)
	}
	if stats := v.Stats(); stats.Archived != 1 {
		t.Fatalf("Archived = %d, want 1", stats.Archived)
	}
}

func TestAppendNoteRequiresTextAndAppearsInEvidence(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)
	d := planDrill(t, v, "set-a", "c1", "rp-1")

	if err := v.AppendNote(d.ID, "  "); !errors.Is(err, impl.ErrNoteRequired) {
		t.Fatalf("blank note error = %v, want ErrNoteRequired", err)
	}
	if err := v.AppendNote(d.ID, "runbook link added"); err != nil {
		t.Fatalf("AppendNote failed: %v", err)
	}
	evidence := v.Evidence(d.ID)
	if len(evidence) != 1 || evidence[0].Text != "runbook link added" {
		t.Fatalf("evidence = %+v, want one appended note", evidence)
	}
	if err := v.AppendNote("drill-missing", "late note"); !errors.Is(err, impl.ErrDrillNotFound) {
		t.Fatalf("unknown drill error = %v, want ErrDrillNotFound", err)
	}
}

func TestSnapshotRestoreKeepsArchivedAndFailsRestoring(t *testing.T) {
	v := newVerifier()
	registerSet(t, v, "set-a", 6)

	first := planDrill(t, v, "set-a", "c1", "rp-1")
	startDrill(t, v, first.ID)
	if err := v.ReportRestore(first.ID, true); err != nil {
		t.Fatalf("ReportRestore(first) failed: %v", err)
	}
	for _, check := range []string{"row_counts", "indexes", "checksum"} {
		if _, err := v.Verify(first.ID, check, true); err != nil {
			t.Fatalf("Verify(%s) failed: %v", check, err)
		}
	}
	if _, err := v.Archive(first.ID); err != nil {
		t.Fatalf("Archive(first) failed: %v", err)
	}

	second := planDrill(t, v, "set-a", "c2", "rp-1")
	startDrill(t, v, second.ID)

	data, err := v.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newVerifier()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	archived, ok := restored.DrillState(first.ID)
	if !ok || archived.State != impl.DrillArchived {
		t.Fatalf("restored first drill = %+v ok=%v, want archived", archived, ok)
	}
	failed, ok := restored.DrillState(second.ID)
	if !ok || failed.State != impl.DrillFailed {
		t.Fatalf("restored restoring drill = %+v ok=%v, want failed", failed, ok)
	}
	if history := restored.History("set-a"); len(history) != 2 {
		t.Fatalf("restored history = %d drills, want 2", len(history))
	}
	if evidence := restored.Evidence(first.ID); len(evidence) != 3 {
		t.Fatalf("restored evidence = %d records, want 3", len(evidence))
	}
}
