package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other-02"
)

var clockBase = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)

func clockConfig() impl.ClockConfig {
	return impl.ClockConfig{
		MaxJurisdictions: 4,
		MaxSubjects:      8,
		MaxNotices:       8,
		MaxSnapshotBytes: 1 << 20,
	}
}

func mustEvent(t *testing.T, c *impl.BreachNoticeClock, id string, at time.Time) {
	t.Helper()
	if err := c.RegisterEvent(impl.BreachEvent{ID: id, AwarenessAt: at, Severity: "high"}); err != nil {
		t.Fatalf("RegisterEvent(%q) failed: %v", id, err)
	}
}

func mustRule(t *testing.T, c *impl.BreachNoticeClock, id string, hours int, holidays ...string) {
	t.Helper()
	if err := c.RegisterJurisdiction(impl.JurisdictionRule{ID: id, LimitHours: hours, Holidays: holidays}); err != nil {
		t.Fatalf("RegisterJurisdiction(%q) failed: %v", id, err)
	}
}

func mustSubject(t *testing.T, c *impl.BreachNoticeClock, eventID, subjectID string, jurisdictions ...string) int {
	t.Helper()
	n, err := c.RegisterSubject(eventID, subjectID, jurisdictions)
	if err != nil {
		t.Fatalf("RegisterSubject(%q,%q) failed: %v", eventID, subjectID, err)
	}
	return n
}

func TestRegisterEventValidatesAndRejectsDuplicate(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())

	if err := c.RegisterEvent(impl.BreachEvent{ID: " ", AwarenessAt: clockBase}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("blank event id error = %v, want ErrInvalidEvent", err)
	}
	if err := c.RegisterEvent(impl.BreachEvent{ID: "evt-1"}); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("zero awareness error = %v, want ErrInvalidEvent", err)
	}
	mustEvent(t, c, "evt-1", clockBase)
	if err := c.RegisterEvent(impl.BreachEvent{ID: "evt-1", AwarenessAt: clockBase}); !errors.Is(err, impl.ErrEventExists) {
		t.Fatalf("duplicate event error = %v, want ErrEventExists", err)
	}
}

func TestRegisterJurisdictionValidatesAndRejectsDuplicate(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())

	if err := c.RegisterJurisdiction(impl.JurisdictionRule{ID: " ", LimitHours: 24}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("blank rule id error = %v, want ErrInvalidRule", err)
	}
	if err := c.RegisterJurisdiction(impl.JurisdictionRule{ID: "eu", LimitHours: 0}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("zero hours error = %v, want ErrInvalidRule", err)
	}
	if err := c.RegisterJurisdiction(impl.JurisdictionRule{ID: "eu", LimitHours: -1}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("negative hours error = %v, want ErrInvalidRule", err)
	}
	if err := c.RegisterJurisdiction(impl.JurisdictionRule{ID: "eu", LimitHours: 24, Holidays: []string{"03/05/2026"}}); !errors.Is(err, impl.ErrInvalidRule) {
		t.Fatalf("bad holiday error = %v, want ErrInvalidRule", err)
	}
	mustRule(t, c, "eu", 24)
	if err := c.RegisterJurisdiction(impl.JurisdictionRule{ID: "eu", LimitHours: 48}); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate rule error = %v, want ErrRuleExists", err)
	}
}

func TestJurisdictionLimit(t *testing.T) {
	cfg := clockConfig()
	cfg.MaxJurisdictions = 1
	c := impl.NewBreachNoticeClock(cfg)

	mustRule(t, c, "eu", 24)
	if err := c.RegisterJurisdiction(impl.JurisdictionRule{ID: "us", LimitHours: 48}); !errors.Is(err, impl.ErrJurisdictionLimit) {
		t.Fatalf("second jurisdiction error = %v, want ErrJurisdictionLimit", err)
	}
}

func TestDeadlineAddsLimitHours(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 72)

	got, err := c.Deadline("evt-1", "eu")
	if err != nil {
		t.Fatalf("Deadline failed: %v", err)
	}
	if want := clockBase.Add(72 * time.Hour); !got.Equal(want) {
		t.Fatalf("Deadline = %v, want %v", got, want)
	}
}

func TestDeadlineConsultsJurisdictionHolidays(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "holiday", 72, "2026-03-05")
	mustRule(t, c, "plain", 72)

	got, err := c.Deadline("evt-1", "holiday")
	if err != nil {
		t.Fatalf("Deadline(holiday) failed: %v", err)
	}
	if want := clockBase.Add(96 * time.Hour); !got.Equal(want) {
		t.Fatalf("holiday Deadline = %v, want %v", got, want)
	}
	plain, err := c.Deadline("evt-1", "plain")
	if err != nil {
		t.Fatalf("Deadline(plain) failed: %v", err)
	}
	if want := clockBase.Add(72 * time.Hour); !plain.Equal(want) {
		t.Fatalf("plain Deadline = %v, want %v", plain, want)
	}
}

func TestDeadlineRejectsUnknownEventOrJurisdiction(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)

	if _, err := c.Deadline("evt-missing", "eu"); !errors.Is(err, impl.ErrEventNotFound) {
		t.Fatalf("unknown event error = %v, want ErrEventNotFound", err)
	}
	if _, err := c.Deadline("evt-1", "ap"); !errors.Is(err, impl.ErrUnknownJurisdiction) {
		t.Fatalf("unknown jurisdiction error = %v, want ErrUnknownJurisdiction", err)
	}
}

func TestRegisterSubjectCountsDistinct(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)

	if got := mustSubject(t, c, "evt-1", "person-1", "eu"); got != 1 {
		t.Fatalf("first subject count = %d, want 1", got)
	}
	if got := mustSubject(t, c, "evt-1", "person-1", "eu"); got != 1 {
		t.Fatalf("repeated subject count = %d, want 1", got)
	}
	if got := mustSubject(t, c, "evt-1", "person-2", "eu"); got != 2 {
		t.Fatalf("second subject count = %d, want 2", got)
	}
	if n, err := c.AffectedCount("evt-1"); err != nil || n != 2 {
		t.Fatalf("AffectedCount = %d err=%v, want 2", n, err)
	}
}

func TestAffectedSubjectLimit(t *testing.T) {
	cfg := clockConfig()
	cfg.MaxSubjects = 1
	c := impl.NewBreachNoticeClock(cfg)
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)
	mustSubject(t, c, "evt-1", "person-1", "eu")

	if _, err := c.RegisterSubject("evt-1", "person-2", []string{"eu"}); !errors.Is(err, impl.ErrSubjectLimit) {
		t.Fatalf("second subject error = %v, want ErrSubjectLimit", err)
	}
}

func TestRegisterSubjectValidatesInput(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)

	if _, err := c.RegisterSubject("evt-1", " ", []string{"eu"}); !errors.Is(err, impl.ErrInvalidSubject) {
		t.Fatalf("blank subject error = %v, want ErrInvalidSubject", err)
	}
	if _, err := c.RegisterSubject("evt-1", "person-1", nil); !errors.Is(err, impl.ErrInvalidSubject) {
		t.Fatalf("empty jurisdictions error = %v, want ErrInvalidSubject", err)
	}
	if _, err := c.RegisterSubject("evt-1", "person-1", []string{"ap"}); !errors.Is(err, impl.ErrUnknownJurisdiction) {
		t.Fatalf("unknown jurisdiction error = %v, want ErrUnknownJurisdiction", err)
	}
}

func TestRequestExemptionValidates(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)
	mustSubject(t, c, "evt-1", "person-1", "eu")

	if err := c.RequestExemption("evt-1", "eu", " ", clockBase.Add(72*time.Hour)); !errors.Is(err, impl.ErrExemptionBasis) {
		t.Fatalf("blank basis error = %v, want ErrExemptionBasis", err)
	}
	if err := c.RequestExemption("evt-1", "eu", "law enforcement", clockBase.Add(-time.Hour)); !errors.Is(err, impl.ErrInvalidExemption) {
		t.Fatalf("early expiry error = %v, want ErrInvalidExemption", err)
	}
	if err := c.RequestExemption("evt-1", "ap", "law enforcement", clockBase.Add(72*time.Hour)); !errors.Is(err, impl.ErrUnknownJurisdiction) {
		t.Fatalf("unknown jurisdiction error = %v, want ErrUnknownJurisdiction", err)
	}
	if err := c.RequestExemption("evt-1", "eu", "law enforcement", clockBase.Add(72*time.Hour)); err != nil {
		t.Fatalf("valid exemption failed: %v", err)
	}
	if err := c.RequestExemption("evt-1", "eu", "second basis", clockBase.Add(96*time.Hour)); !errors.Is(err, impl.ErrExemptionExists) {
		t.Fatalf("second exemption error = %v, want ErrExemptionExists", err)
	}
}

func TestActiveExemptionSuppressesOverdue(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)
	mustSubject(t, c, "evt-1", "person-1", "eu")
	if err := c.RequestExemption("evt-1", "eu", "law enforcement", clockBase.Add(72*time.Hour)); err != nil {
		t.Fatalf("RequestExemption failed: %v", err)
	}

	at := clockBase.Add(30 * time.Hour)
	status, ok := c.Status("evt-1", "eu", at)
	if !ok {
		t.Fatal("Status missing for exempt jurisdiction")
	}
	if status.State != impl.StateExempt || status.Notified {
		t.Fatalf("status under exemption = %+v, want exempt and unnotified", status)
	}
	list, err := c.Overdue(at)
	if err != nil {
		t.Fatalf("Overdue failed: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("overdue under exemption = %+v, want none", list)
	}
}

func TestRecordNoticeOnTimeAndLate(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)
	mustRule(t, c, "us", 48)
	mustSubject(t, c, "evt-1", "person-eu", "eu")
	mustSubject(t, c, "evt-1", "person-us", "us")

	if err := c.RecordNotice("evt-1", "eu", clockBase.Add(23*time.Hour)); err != nil {
		t.Fatalf("on-time notice failed: %v", err)
	}
	onTime, ok := c.Status("evt-1", "eu", clockBase.Add(23*time.Hour))
	if !ok || onTime.State != impl.StateOnTime || !onTime.Notified {
		t.Fatalf("on-time status = %+v ok=%v", onTime, ok)
	}
	if err := c.RecordNotice("evt-1", "us", clockBase.Add(49*time.Hour)); err != nil {
		t.Fatalf("late notice failed: %v", err)
	}
	late, ok := c.Status("evt-1", "us", clockBase.Add(49*time.Hour))
	if !ok || late.State != impl.StateLate {
		t.Fatalf("late status = %+v ok=%v", late, ok)
	}
	if err := c.RecordNotice("evt-1", "eu", clockBase.Add(50*time.Hour)); !errors.Is(err, impl.ErrNoticeExists) {
		t.Fatalf("duplicate notice error = %v, want ErrNoticeExists", err)
	}
}

func TestOverdueListsSortedUnnotified(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)
	mustRule(t, c, "us", 48)
	mustRule(t, c, "ap", 72)
	mustSubject(t, c, "evt-1", "person-eu", "eu")
	mustSubject(t, c, "evt-1", "person-us", "us")
	mustSubject(t, c, "evt-1", "person-ap", "ap")
	if err := c.RecordNotice("evt-1", "us", clockBase.Add(40*time.Hour)); err != nil {
		t.Fatalf("RecordNotice failed: %v", err)
	}

	list, err := c.Overdue(clockBase.Add(200 * time.Hour))
	if err != nil {
		t.Fatalf("Overdue failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("overdue entries = %d, want 2", len(list))
	}
	if list[0].Jurisdiction != "eu" || list[1].Jurisdiction != "ap" {
		t.Fatalf("overdue order = %s,%s, want eu,ap", list[0].Jurisdiction, list[1].Jurisdiction)
	}
	for _, item := range list {
		if item.State != impl.StateOverdue || item.Notified {
			t.Fatalf("overdue item = %+v", item)
		}
	}
}

func TestEscalateKeepsDeadlineAndLateStatus(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 24)
	mustSubject(t, c, "evt-1", "person-1", "eu")
	before, err := c.Deadline("evt-1", "eu")
	if err != nil {
		t.Fatalf("Deadline failed: %v", err)
	}

	if err := c.Escalate("evt-1", clockBase.Add(26*time.Hour)); err != nil {
		t.Fatalf("Escalate failed: %v", err)
	}
	after, err := c.Deadline("evt-1", "eu")
	if err != nil {
		t.Fatalf("Deadline after escalation failed: %v", err)
	}
	if !after.Equal(before) {
		t.Fatalf("deadline moved by escalation: %v, want %v", after, before)
	}
	if err := c.RecordNotice("evt-1", "eu", clockBase.Add(27*time.Hour)); err != nil {
		t.Fatalf("late notice after escalation failed: %v", err)
	}
	status, ok := c.Status("evt-1", "eu", clockBase.Add(27*time.Hour))
	if !ok || status.State != impl.StateLate {
		t.Fatalf("status after escalation = %+v ok=%v, want late", status, ok)
	}
}

func TestSnapshotRestoreKeepsClocksAndNotices(t *testing.T) {
	c := impl.NewBreachNoticeClock(clockConfig())
	mustEvent(t, c, "evt-1", clockBase)
	mustRule(t, c, "eu", 48)
	mustSubject(t, c, "evt-1", "person-1", "eu")
	if err := c.RequestExemption("evt-1", "eu", "court order", clockBase.Add(72*time.Hour)); err != nil {
		t.Fatalf("RequestExemption failed: %v", err)
	}
	if err := c.RecordNotice("evt-1", "eu", clockBase.Add(10*time.Hour)); err != nil {
		t.Fatalf("RecordNotice failed: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewBreachNoticeClock(clockConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if n, err := restored.AffectedCount("evt-1"); err != nil || n != 1 {
		t.Fatalf("restored AffectedCount = %d err=%v, want 1", n, err)
	}
	deadline, err := restored.Deadline("evt-1", "eu")
	if err != nil {
		t.Fatalf("restored Deadline failed: %v", err)
	}
	if want := clockBase.Add(48 * time.Hour); !deadline.Equal(want) {
		t.Fatalf("restored Deadline = %v, want %v", deadline, want)
	}
	status, ok := restored.Status("evt-1", "eu", clockBase.Add(10*time.Hour))
	if !ok || !status.Notified || status.State != impl.StateOnTime {
		t.Fatalf("restored status = %+v ok=%v", status, ok)
	}

	cfg := clockConfig()
	cfg.MaxSnapshotBytes = 16
	small := impl.NewBreachNoticeClock(cfg)
	mustEvent(t, small, "evt-1", clockBase)
	mustRule(t, small, "eu", 24)
	if _, err := small.Snapshot(); !errors.Is(err, impl.ErrSnapshotTooLarge) {
		t.Fatalf("oversize snapshot error = %v, want ErrSnapshotTooLarge", err)
	}
	fresh := impl.NewBreachNoticeClock(clockConfig())
	if err := fresh.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
}
