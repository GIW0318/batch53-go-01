package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other-05"
)

var maintenanceBase = time.Date(2026, 11, 7, 3, 0, 0, 0, time.UTC)

func directorConfig() impl.DirectorConfig {
	return impl.DirectorConfig{
		MaxWindows:        4,
		MaxAnnounceLevels: 3,
		DrainTimeout:      5 * time.Minute,
		MaxWhitelist:      3,
		MaxPhaseHistory:   8,
	}
}

func newDirector(cfg impl.DirectorConfig) *impl.MaintenanceWindowDirector {
	d := impl.NewMaintenanceWindowDirector(cfg)
	d.SetNow(maintenanceBase)
	return d
}

func scheduleWindow(t *testing.T, d *impl.MaintenanceWindowDirector, id string) impl.Window {
	t.Helper()
	w, err := d.Schedule(id, maintenanceBase.Add(time.Hour), maintenanceBase.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Schedule(%s) failed: %v", id, err)
	}
	return w
}

func TestScheduleRejectsInvalidWindow(t *testing.T) {
	d := newDirector(directorConfig())

	if _, err := d.Schedule(" ", maintenanceBase.Add(time.Hour), maintenanceBase.Add(2*time.Hour)); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("blank id error = %v, want ErrInvalidWindow", err)
	}
	if _, err := d.Schedule("w1", maintenanceBase.Add(2*time.Hour), maintenanceBase.Add(time.Hour)); !errors.Is(err, impl.ErrInvalidWindow) {
		t.Fatalf("reversed window error = %v, want ErrInvalidWindow", err)
	}
}

func TestScheduleRejectsDuplicateWindow(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	_, err := d.Schedule("w1", maintenanceBase.Add(3*time.Hour), maintenanceBase.Add(4*time.Hour))
	if !errors.Is(err, impl.ErrDuplicateWindow) {
		t.Fatalf("duplicate window error = %v, want ErrDuplicateWindow", err)
	}
}

func TestScheduleEnforcesWindowLimit(t *testing.T) {
	cfg := directorConfig()
	cfg.MaxWindows = 1
	d := newDirector(cfg)
	scheduleWindow(t, d, "w1")

	_, err := d.Schedule("w2", maintenanceBase.Add(3*time.Hour), maintenanceBase.Add(4*time.Hour))
	if !errors.Is(err, impl.ErrWindowLimit) {
		t.Fatalf("second window error = %v, want ErrWindowLimit", err)
	}
}

func TestAnnounceAdvancesToWarning(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	phase, err := d.Phase("w1")
	if err != nil {
		t.Fatalf("Phase failed: %v", err)
	}
	if phase != impl.PhaseWarning {
		t.Fatalf("phase after announce = %q, want warning", phase)
	}
	window, err := d.Query("w1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if window.AnnounceLevel != 1 {
		t.Fatalf("announce level = %d, want 1", window.AnnounceLevel)
	}
}

func TestAnnounceRejectsInvalidLevel(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if err := d.Announce("w1", 0); !errors.Is(err, impl.ErrInvalidAnnounceLevel) {
		t.Fatalf("zero level error = %v, want ErrInvalidAnnounceLevel", err)
	}
	if err := d.Announce("w1", 4); !errors.Is(err, impl.ErrInvalidAnnounceLevel) {
		t.Fatalf("over max level error = %v, want ErrInvalidAnnounceLevel", err)
	}
}

func TestAnnounceRejectsDescendingLevel(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if err := d.Announce("w1", 2); err != nil {
		t.Fatalf("Announce(2) failed: %v", err)
	}
	if err := d.Announce("w1", 1); !errors.Is(err, impl.ErrAnnounceOrder) {
		t.Fatalf("descending level error = %v, want ErrAnnounceOrder", err)
	}
}

func TestCloseAdmissionRequiresWarning(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if err := d.CloseAdmission("w1"); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("close from scheduled error = %v, want ErrPhaseOrder", err)
	}
	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if err := d.CloseAdmission("w1"); err != nil {
		t.Fatalf("CloseAdmission failed: %v", err)
	}
	phase, err := d.Phase("w1")
	if err != nil {
		t.Fatalf("Phase failed: %v", err)
	}
	if phase != impl.PhaseClosing {
		t.Fatalf("phase after close = %q, want closing", phase)
	}
}

func TestAdmissionClosesForNewAccountsDuringClosing(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")
	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if err := d.CloseAdmission("w1"); err != nil {
		t.Fatalf("CloseAdmission failed: %v", err)
	}

	if err := d.Admit("w1", "random", false); !errors.Is(err, impl.ErrAdmissionClosed) {
		t.Fatalf("offline new account error = %v, want ErrAdmissionClosed", err)
	}
	if err := d.Admit("w1", "online-player", true); err != nil {
		t.Fatalf("online session admission failed: %v", err)
	}
	if err := d.Allow("w1", "vip"); err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	if err := d.Admit("w1", "vip", false); err != nil {
		t.Fatalf("whitelisted admission failed: %v", err)
	}
}

func TestDrainWaitsThenKicksAtDeadline(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")
	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if err := d.CloseAdmission("w1"); err != nil {
		t.Fatalf("CloseAdmission failed: %v", err)
	}

	result, err := d.Drain("w1", 2)
	if err != nil {
		t.Fatalf("first Drain failed: %v", err)
	}
	if result.Done || result.Remaining != 2 || result.Kicked != 0 {
		t.Fatalf("first drain result = %+v, want waiting/2/0", result)
	}
	phase, err := d.Phase("w1")
	if err != nil {
		t.Fatalf("Phase failed: %v", err)
	}
	if phase != impl.PhaseDraining {
		t.Fatalf("phase during drain = %q, want draining", phase)
	}

	d.SetNow(maintenanceBase.Add(6 * time.Minute))
	result, err = d.Drain("w1", 2)
	if err != nil {
		t.Fatalf("second Drain failed: %v", err)
	}
	if !result.Done || result.Kicked != 2 || result.Remaining != 0 {
		t.Fatalf("second drain result = %+v, want done/2/0", result)
	}
	phase, err = d.Phase("w1")
	if err != nil {
		t.Fatalf("Phase failed: %v", err)
	}
	if phase != impl.PhaseClosed {
		t.Fatalf("phase after drain = %q, want closed", phase)
	}
}

func TestDrainRequiresClosing(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if _, err := d.Drain("w1", 0); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("drain from scheduled error = %v, want ErrPhaseOrder", err)
	}
}

func TestExtendShiftsEndAndDrainDeadline(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")
	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if err := d.CloseAdmission("w1"); err != nil {
		t.Fatalf("CloseAdmission failed: %v", err)
	}
	if _, err := d.Drain("w1", 1); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}

	before, err := d.Query("w1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if err := d.Extend("w1", 30*time.Minute); err != nil {
		t.Fatalf("Extend failed: %v", err)
	}
	after, err := d.Query("w1")
	if err != nil {
		t.Fatalf("Query after extend failed: %v", err)
	}
	if !after.EndAt.Equal(before.EndAt.Add(30 * time.Minute)) {
		t.Fatalf("end time = %v, want %v", after.EndAt, before.EndAt.Add(30*time.Minute))
	}
	if !after.DrainDeadline.Equal(before.DrainDeadline.Add(30 * time.Minute)) {
		t.Fatalf("drain deadline = %v, want %v", after.DrainDeadline, before.DrainDeadline.Add(30*time.Minute))
	}
	result, err := d.Drain("w1", 1)
	if err != nil {
		t.Fatalf("Drain after extend failed: %v", err)
	}
	if result.Done {
		t.Fatalf("drain finished before the extended deadline: %+v", result)
	}
}

func TestExtendRejectsNonPositive(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if err := d.Extend("w1", 0); !errors.Is(err, impl.ErrInvalidExtension) {
		t.Fatalf("zero extension error = %v, want ErrInvalidExtension", err)
	}
	if err := d.Extend("w1", -time.Minute); !errors.Is(err, impl.ErrInvalidExtension) {
		t.Fatalf("negative extension error = %v, want ErrInvalidExtension", err)
	}
}

func TestOpenOnlyFromClosed(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if err := d.Open("w1"); !errors.Is(err, impl.ErrPhaseOrder) {
		t.Fatalf("open from scheduled error = %v, want ErrPhaseOrder", err)
	}
	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if err := d.CloseAdmission("w1"); err != nil {
		t.Fatalf("CloseAdmission failed: %v", err)
	}
	if _, err := d.Drain("w1", 0); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	if err := d.Open("w1"); err != nil {
		t.Fatalf("Open from closed failed: %v", err)
	}
	phase, err := d.Phase("w1")
	if err != nil {
		t.Fatalf("Phase failed: %v", err)
	}
	if phase != impl.PhaseOpen {
		t.Fatalf("phase after open = %q, want open", phase)
	}
}

func TestRollbackStepsBackOnePhase(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")

	if err := d.Rollback("w1"); !errors.Is(err, impl.ErrRollbackForbidden) {
		t.Fatalf("rollback from scheduled error = %v, want ErrRollbackForbidden", err)
	}
	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if err := d.CloseAdmission("w1"); err != nil {
		t.Fatalf("CloseAdmission failed: %v", err)
	}
	if _, err := d.Drain("w1", 0); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	if err := d.Open("w1"); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := d.Rollback("w1"); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	phase, err := d.Phase("w1")
	if err != nil {
		t.Fatalf("Phase failed: %v", err)
	}
	if phase != impl.PhaseClosed {
		t.Fatalf("phase after rollback = %q, want closed", phase)
	}
	if err := d.Admit("w1", "random", false); !errors.Is(err, impl.ErrAdmissionClosed) {
		t.Fatalf("admission after rollback error = %v, want ErrAdmissionClosed", err)
	}
}

func TestSnapshotRestorePreservesWhitelistAndDrainDeadline(t *testing.T) {
	d := newDirector(directorConfig())
	scheduleWindow(t, d, "w1")
	if err := d.Announce("w1", 1); err != nil {
		t.Fatalf("Announce failed: %v", err)
	}
	if err := d.CloseAdmission("w1"); err != nil {
		t.Fatalf("CloseAdmission failed: %v", err)
	}
	if err := d.Allow("w1", "vip"); err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	if _, err := d.Drain("w1", 1); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	before, err := d.Query("w1")
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}

	data, err := d.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newDirector(directorConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	phase, err := restored.Phase("w1")
	if err != nil {
		t.Fatalf("Phase after restore failed: %v", err)
	}
	if phase != impl.PhaseDraining {
		t.Fatalf("restored phase = %q, want draining", phase)
	}
	after, err := restored.Query("w1")
	if err != nil {
		t.Fatalf("Query after restore failed: %v", err)
	}
	if !after.DrainDeadline.Equal(before.DrainDeadline) {
		t.Fatalf("restored drain deadline = %v, want %v", after.DrainDeadline, before.DrainDeadline)
	}
	if err := restored.Admit("w1", "vip", false); err != nil {
		t.Fatalf("restored whitelist admission failed: %v", err)
	}
}
