package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-sys-virt2-03"
)

var clockBase = time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)

func testPolicy() impl.ClockPolicy {
	return impl.ClockPolicy{
		MaxDrift:      500 * time.Millisecond,
		MaxSingleStep: 100 * time.Millisecond,
		MaxQueue:      256,
		MaxGuests:     4,
	}
}

func TestObserveRegistersGuest(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe(" ", impl.GuestClock{}); !errors.Is(err, impl.ErrInvalidGuest) {
		t.Fatalf("blank guest error = %v, want ErrInvalidGuest", err)
	}
	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	st, err := g.State("g1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if !st.Wall.Equal(clockBase) || st.Monotonic != 0 {
		t.Fatalf("clock = %v/%v, want base reading", st.Wall, st.Monotonic)
	}
	if st.Paused || st.Drift != 0 || st.Pending != 0 || st.Generation != 1 {
		t.Fatalf("state = %+v, want fresh unpaused generation 1", st)
	}
	guests := g.Guests()
	if len(guests) != 1 || guests[0] != "g1" {
		t.Fatalf("guests = %v, want [g1]", guests)
	}
}

func TestObserveTracksDriftWithinLimit(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("first Observe failed: %v", err)
	}
	reading := impl.GuestClock{Wall: clockBase.Add(2*time.Second + 120*time.Millisecond), Monotonic: 2 * time.Second}
	if err := g.Observe("g1", reading); err != nil {
		t.Fatalf("second Observe failed: %v", err)
	}
	st, err := g.State("g1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if st.Drift != 120*time.Millisecond {
		t.Fatalf("drift = %v, want 120ms", st.Drift)
	}
	if !st.Wall.Equal(reading.Wall) || st.Monotonic != reading.Monotonic {
		t.Fatalf("clock = %v/%v, want latest reading", st.Wall, st.Monotonic)
	}
}

func TestObserveRejectsDriftBeyondLimit(t *testing.T) {
	policy := testPolicy()
	policy.MaxDrift = 200 * time.Millisecond
	g := impl.NewGuestClockSyncGuard(policy)

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("first Observe failed: %v", err)
	}
	reading := impl.GuestClock{Wall: clockBase.Add(time.Second + 300*time.Millisecond), Monotonic: time.Second}
	if err := g.Observe("g1", reading); !errors.Is(err, impl.ErrDriftExceeded) {
		t.Fatalf("drift error = %v, want ErrDriftExceeded", err)
	}
	st, err := g.State("g1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if !st.Wall.Equal(clockBase) || st.Monotonic != 0 || st.Drift != 0 {
		t.Fatalf("state changed by rejected observation: %+v", st)
	}
}

func TestObserveWhilePausedRejected(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Suspend("g1", clockBase.Add(time.Second)); err != nil {
		t.Fatalf("Suspend failed: %v", err)
	}
	reading := impl.GuestClock{Wall: clockBase.Add(2 * time.Second), Monotonic: 2 * time.Second}
	if err := g.Observe("g1", reading); !errors.Is(err, impl.ErrGuestPaused) {
		t.Fatalf("paused observe error = %v, want ErrGuestPaused", err)
	}
	if err := g.Adjust("g1", 10*time.Millisecond); !errors.Is(err, impl.ErrGuestPaused) {
		t.Fatalf("paused adjust error = %v, want ErrGuestPaused", err)
	}
}

func TestSuspendRequiresGuest(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Suspend(" ", clockBase); !errors.Is(err, impl.ErrInvalidGuest) {
		t.Fatalf("blank guest error = %v, want ErrInvalidGuest", err)
	}
	if err := g.Suspend("ghost", clockBase); !errors.Is(err, impl.ErrGuestNotFound) {
		t.Fatalf("unknown guest error = %v, want ErrGuestNotFound", err)
	}
}

func TestSuspendTwiceRejected(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Suspend("g1", clockBase.Add(time.Second)); err != nil {
		t.Fatalf("first Suspend failed: %v", err)
	}
	if err := g.Suspend("g1", clockBase.Add(2*time.Second)); !errors.Is(err, impl.ErrAlreadySuspended) {
		t.Fatalf("second Suspend error = %v, want ErrAlreadySuspended", err)
	}
}

func TestResumeRequiresSuspension(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Resume("ghost", clockBase); !errors.Is(err, impl.ErrGuestNotFound) {
		t.Fatalf("unknown guest error = %v, want ErrGuestNotFound", err)
	}
	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Resume("g1", clockBase.Add(time.Second)); !errors.Is(err, impl.ErrNotSuspended) {
		t.Fatalf("resume unpaused error = %v, want ErrNotSuspended", err)
	}
}

func TestResumeClearsPausedFlag(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Suspend("g1", clockBase.Add(time.Second)); err != nil {
		t.Fatalf("Suspend failed: %v", err)
	}
	if err := g.Resume("g1", clockBase.Add(6*time.Second)); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	st, err := g.State("g1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if st.Paused {
		t.Fatalf("guest still paused after Resume: %+v", st)
	}
}

func TestResumeRejectsBackwardsTime(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Suspend("g1", clockBase.Add(5*time.Second)); err != nil {
		t.Fatalf("Suspend failed: %v", err)
	}
	if err := g.Resume("g1", clockBase.Add(2*time.Second)); !errors.Is(err, impl.ErrTimeWentBackwards) {
		t.Fatalf("backwards resume error = %v, want ErrTimeWentBackwards", err)
	}
	st, err := g.State("g1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if !st.Paused {
		t.Fatalf("guest unpaused by rejected Resume: %+v", st)
	}
}

func TestAdjustAppliesSmallOffset(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Adjust("g1", 80*time.Millisecond); err != nil {
		t.Fatalf("Adjust failed: %v", err)
	}
	st, err := g.State("g1")
	if err != nil {
		t.Fatalf("State failed: %v", err)
	}
	if !st.Wall.Equal(clockBase.Add(80 * time.Millisecond)) {
		t.Fatalf("wall = %v, want %v", st.Wall, clockBase.Add(80*time.Millisecond))
	}
	if st.Pending != 0 {
		t.Fatalf("pending = %d, want 0", st.Pending)
	}
	if err := g.Adjust("ghost", time.Millisecond); !errors.Is(err, impl.ErrGuestNotFound) {
		t.Fatalf("unknown adjust error = %v, want ErrGuestNotFound", err)
	}
}

func TestGuestLimitEnforced(t *testing.T) {
	policy := testPolicy()
	policy.MaxGuests = 2
	g := impl.NewGuestClockSyncGuard(policy)

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe g1 failed: %v", err)
	}
	if err := g.Observe("g2", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe g2 failed: %v", err)
	}
	if err := g.Observe("g3", impl.GuestClock{Wall: clockBase}); !errors.Is(err, impl.ErrGuestLimit) {
		t.Fatalf("third guest error = %v, want ErrGuestLimit", err)
	}
	guests := g.Guests()
	if len(guests) != 2 || guests[0] != "g1" || guests[1] != "g2" {
		t.Fatalf("guests = %v, want [g1 g2]", guests)
	}
}

func TestSetPolicyRejectsInvalidValues(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())
	base := testPolicy()

	zeroDrift := base
	zeroDrift.MaxDrift = 0
	if err := g.SetPolicy(zeroDrift); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("zero drift error = %v, want ErrInvalidPolicy", err)
	}
	negativeStep := base
	negativeStep.MaxSingleStep = -time.Millisecond
	if err := g.SetPolicy(negativeStep); !errors.Is(err, impl.ErrInvalidPolicy) {
		t.Fatalf("negative step error = %v, want ErrInvalidPolicy", err)
	}

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	reading := impl.GuestClock{Wall: clockBase.Add(time.Second + 300*time.Millisecond), Monotonic: time.Second}
	if err := g.Observe("g1", reading); err != nil {
		t.Fatalf("old policy not retained after rejected SetPolicy: %v", err)
	}
}

func TestSetPolicyAppliesDriftLimit(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	strict := impl.ClockPolicy{
		MaxDrift:      200 * time.Millisecond,
		MaxSingleStep: 100 * time.Millisecond,
		MaxQueue:      4,
		MaxGuests:     4,
	}
	if err := g.SetPolicy(strict); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}
	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	reading := impl.GuestClock{Wall: clockBase.Add(time.Second + 300*time.Millisecond), Monotonic: time.Second}
	if err := g.Observe("g1", reading); !errors.Is(err, impl.ErrDriftExceeded) {
		t.Fatalf("drift error = %v, want ErrDriftExceeded under the new policy", err)
	}
}

func TestSnapshotRestoreKeepsClockState(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Suspend("g1", clockBase.Add(time.Second)); err != nil {
		t.Fatalf("Suspend failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := impl.NewGuestClockSyncGuard(testPolicy())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	st, err := restored.State("g1")
	if err != nil {
		t.Fatalf("State after restore failed: %v", err)
	}
	if !st.Paused || !st.Wall.Equal(clockBase) || st.Monotonic != 0 {
		t.Fatalf("restored state = %+v, want suspended base clock", st)
	}
	guests := restored.Guests()
	if len(guests) != 1 || guests[0] != "g1" {
		t.Fatalf("restored guests = %v, want [g1]", guests)
	}
	if err := restored.Resume("g1", clockBase.Add(4*time.Second)); err != nil {
		t.Fatalf("Resume after restore failed: %v", err)
	}
}

func TestRestoreRejectsBadPayload(t *testing.T) {
	g := impl.NewGuestClockSyncGuard(testPolicy())

	if err := g.Observe("g1", impl.GuestClock{Wall: clockBase}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if err := g.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	guests := g.Guests()
	if len(guests) != 1 || guests[0] != "g1" {
		t.Fatalf("guests damaged by rejected restore: %v", guests)
	}
	if _, err := g.State("g1"); err != nil {
		t.Fatalf("State damaged by rejected restore: %v", err)
	}
}
