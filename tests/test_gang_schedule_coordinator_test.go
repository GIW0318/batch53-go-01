package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-infra-cloud-02"
)

var gangBase = time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)

func gangConfig() impl.GangConfig {
	return impl.GangConfig{
		Capacity:           10,
		ReservationTimeout: 5 * time.Minute,
		WaitBucket:         time.Hour,
		MaxGroupsPerQueue:  8,
		MaxMembersPerGroup: 5,
		MaxReservations:    8,
	}
}

func newGang(cfg impl.GangConfig) *impl.GangScheduleCoordinator {
	c := impl.NewGangScheduleCoordinator(cfg)
	c.SetNow(gangBase)
	return c
}

func gangSpec(name, queue string, members []string, min, weight int) impl.GroupSpec {
	return impl.GroupSpec{Name: name, Queue: queue, Members: members, MinMembers: min, Weight: weight}
}

func mustSubmit(t *testing.T, c *impl.GangScheduleCoordinator, spec impl.GroupSpec) impl.GroupStatus {
	t.Helper()
	st, err := c.SubmitGroup(spec)
	if err != nil {
		t.Fatalf("SubmitGroup(%s) failed: %v", spec.Name, err)
	}
	return st
}

func TestSubmitGroupValidatesIdentity(t *testing.T) {
	c := newGang(gangConfig())

	if _, err := c.SubmitGroup(gangSpec("  ", "q1", []string{"m1"}, 1, 1)); !errors.Is(err, impl.ErrInvalidGroup) {
		t.Fatalf("blank name error = %v, want ErrInvalidGroup", err)
	}
	if _, err := c.SubmitGroup(gangSpec("g1", " ", []string{"m1"}, 1, 1)); !errors.Is(err, impl.ErrInvalidQueue) {
		t.Fatalf("blank queue error = %v, want ErrInvalidQueue", err)
	}
	if _, err := c.SubmitGroup(gangSpec("g1", "q1", nil, 1, 1)); !errors.Is(err, impl.ErrInvalidMembers) {
		t.Fatalf("empty members error = %v, want ErrInvalidMembers", err)
	}
	if _, ok := c.Group("g1"); ok {
		t.Fatal("rejected submission created a group")
	}
}

func TestSubmitGroupRejectsDuplicateName(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("g1", "q1", []string{"m1"}, 1, 1))

	if _, err := c.SubmitGroup(gangSpec("g1", "q1", []string{"m1"}, 1, 1)); !errors.Is(err, impl.ErrGroupExists) {
		t.Fatalf("duplicate submit error = %v, want ErrGroupExists", err)
	}
	if stats := c.Stats(); stats.Groups != 1 {
		t.Fatalf("group count = %d, want 1", stats.Groups)
	}
}

func TestSubmitGroupRejectsInvalidWeight(t *testing.T) {
	c := newGang(gangConfig())

	if _, err := c.SubmitGroup(gangSpec("g1", "q1", []string{"m1"}, 1, 0)); !errors.Is(err, impl.ErrInvalidWeight) {
		t.Fatalf("zero weight error = %v, want ErrInvalidWeight", err)
	}
	if _, err := c.SubmitGroup(gangSpec("g2", "q1", []string{"m1"}, 1, 11)); !errors.Is(err, impl.ErrInvalidWeight) {
		t.Fatalf("weight above range error = %v, want ErrInvalidWeight", err)
	}
	if _, ok := c.Group("g1"); ok {
		t.Fatal("invalid weight created a group")
	}
}

func TestSubmitGroupRejectsMemberCountOverLimit(t *testing.T) {
	cfg := gangConfig()
	cfg.MaxMembersPerGroup = 3
	c := newGang(cfg)

	if _, err := c.SubmitGroup(gangSpec("g1", "q1", []string{"m1", "m2", "m3", "m4"}, 1, 1)); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("oversized group error = %v, want ErrMemberLimit", err)
	}
	if _, ok := c.Group("g1"); ok {
		t.Fatal("oversized group entered the queue")
	}
}

func TestSubmitGroupRejectsQueueOverLimit(t *testing.T) {
	cfg := gangConfig()
	cfg.MaxGroupsPerQueue = 2
	c := newGang(cfg)

	mustSubmit(t, c, gangSpec("a", "q1", []string{"m1"}, 1, 1))
	mustSubmit(t, c, gangSpec("b", "q1", []string{"m1"}, 1, 1))
	if _, err := c.SubmitGroup(gangSpec("c", "q1", []string{"m1"}, 1, 1)); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("third group in queue error = %v, want ErrQueueFull", err)
	}
	mustSubmit(t, c, gangSpec("d", "q2", []string{"m1"}, 1, 1))
	if _, ok := c.Group("c"); ok {
		t.Fatal("rejected group still visible")
	}
}

func TestQueuePositionFollowsSubmissionOrder(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("a", "q1", []string{"m1"}, 1, 1))
	c.SetNow(gangBase.Add(time.Minute))
	mustSubmit(t, c, gangSpec("b", "q1", []string{"m1"}, 1, 1))
	c.SetNow(gangBase.Add(2 * time.Minute))
	mustSubmit(t, c, gangSpec("c", "q1", []string{"m1"}, 1, 1))

	for i, name := range []string{"a", "b", "c"} {
		pos, err := c.QueuePosition(name)
		if err != nil {
			t.Fatalf("QueuePosition(%s) failed: %v", name, err)
		}
		if pos != i+1 {
			t.Fatalf("QueuePosition(%s) = %d, want %d", name, pos, i+1)
		}
	}
}

func TestQueueOrderPrefersLongerWaitingTierOverWeight(t *testing.T) {
	cfg := gangConfig()
	cfg.WaitBucket = 5 * time.Minute
	c := newGang(cfg)

	mustSubmit(t, c, gangSpec("old-low", "q1", []string{"m1"}, 1, 1))
	c.SetNow(gangBase.Add(6 * time.Minute))
	mustSubmit(t, c, gangSpec("new-high", "q1", []string{"m1"}, 1, 10))

	posOld, err := c.QueuePosition("old-low")
	if err != nil {
		t.Fatalf("QueuePosition(old-low) failed: %v", err)
	}
	posNew, err := c.QueuePosition("new-high")
	if err != nil {
		t.Fatalf("QueuePosition(new-high) failed: %v", err)
	}
	if posOld != 1 || posNew != 2 {
		t.Fatalf("positions old=%d new=%d, want old=1 new=2", posOld, posNew)
	}
}

func TestQueueOrderUsesWeightWithinWaitTier(t *testing.T) {
	c := newGang(gangConfig())

	mustSubmit(t, c, gangSpec("low", "q1", []string{"m1"}, 1, 1))
	c.SetNow(gangBase.Add(time.Minute))
	mustSubmit(t, c, gangSpec("high", "q1", []string{"m1"}, 1, 10))
	c.SetNow(gangBase.Add(2 * time.Minute))

	posHigh, err := c.QueuePosition("high")
	if err != nil {
		t.Fatalf("QueuePosition(high) failed: %v", err)
	}
	posLow, err := c.QueuePosition("low")
	if err != nil {
		t.Fatalf("QueuePosition(low) failed: %v", err)
	}
	if posHigh != 1 || posLow != 2 {
		t.Fatalf("positions high=%d low=%d, want high=1 low=2", posHigh, posLow)
	}
}

func TestTryReserveCoversMinMembersAndChargesCapacity(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("g1", "q1", []string{"m1", "m2", "m3", "m4"}, 3, 1))

	res, err := c.TryReserve("g1")
	if err != nil {
		t.Fatalf("TryReserve failed: %v", err)
	}
	if res.ID == "" || res.Group != "g1" || res.Units != 3 || len(res.Members) != 3 {
		t.Fatalf("reservation = %+v, want id, units=3 and three members", res)
	}
	for i, want := range []string{"m1", "m2", "m3"} {
		if res.Members[i] != want {
			t.Fatalf("reservation member[%d] = %q, want %q", i, res.Members[i], want)
		}
	}
	if !res.ExpiresAt.Equal(gangBase.Add(5 * time.Minute)) {
		t.Fatalf("reservation expiry = %v, want %v", res.ExpiresAt, gangBase.Add(5*time.Minute))
	}
	st, ok := c.Group("g1")
	if !ok || st.State != impl.GroupReserved || st.ReservationID != res.ID {
		t.Fatalf("group after reserve = %+v ok=%v", st, ok)
	}
	stats := c.Stats()
	if stats.UsedCapacity != 3 || stats.Reserved != 1 {
		t.Fatalf("stats after reserve = %+v, want used=3 reserved=1", stats)
	}
}

func TestTryReserveIsIdempotentUnderConcurrency(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("g1", "q1", []string{"m1", "m2"}, 2, 1))

	const workers = 6
	var wg sync.WaitGroup
	var mu sync.Mutex
	ids := make(map[string]int)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := c.TryReserve("g1")
			if err != nil {
				errs <- err
				return
			}
			mu.Lock()
			ids[res.ID]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent TryReserve failed: %v", err)
	}
	if len(ids) != 1 {
		t.Fatalf("distinct reservation ids = %d, want 1 (%v)", len(ids), ids)
	}
	if stats := c.Stats(); stats.UsedCapacity != 2 {
		t.Fatalf("used capacity = %d, want 2", stats.UsedCapacity)
	}
}

func TestConfirmStartRequiresReservation(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("g1", "q1", []string{"m1", "m2"}, 2, 1))

	if err := c.ConfirmStart("g1"); !errors.Is(err, impl.ErrNoReservation) {
		t.Fatalf("confirm without reservation error = %v, want ErrNoReservation", err)
	}
	if _, err := c.TryReserve("g1"); err != nil {
		t.Fatalf("TryReserve failed: %v", err)
	}
	if err := c.ConfirmStart("g1"); err != nil {
		t.Fatalf("ConfirmStart failed: %v", err)
	}
	st, _ := c.Group("g1")
	if st.State != impl.GroupStarting {
		t.Fatalf("state after confirm = %q, want %q", st.State, impl.GroupStarting)
	}
	if stats := c.Stats(); stats.Starting != 1 {
		t.Fatalf("starting count = %d, want 1", stats.Starting)
	}
}

func TestReportReadyMembersCompletesStartup(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("g1", "q1", []string{"m1", "m2", "m3"}, 2, 1))
	if _, err := c.TryReserve("g1"); err != nil {
		t.Fatalf("TryReserve failed: %v", err)
	}
	if err := c.ConfirmStart("g1"); err != nil {
		t.Fatalf("ConfirmStart failed: %v", err)
	}

	if err := c.ReportMember("g1", "m1", true); err != nil {
		t.Fatalf("ReportMember(m1) failed: %v", err)
	}
	if st, _ := c.Group("g1"); st.State != impl.GroupStarting {
		t.Fatalf("state after first ready = %q, want starting", st.State)
	}
	if err := c.ReportMember("g1", "m2", true); err != nil {
		t.Fatalf("ReportMember(m2) failed: %v", err)
	}
	if st, _ := c.Group("g1"); st.State != impl.GroupRunning {
		t.Fatalf("state after second ready = %q, want running", st.State)
	}
	stats := c.Stats()
	if stats.Running != 1 || stats.UsedCapacity != 2 {
		t.Fatalf("stats after running = %+v, want running=1 used=2", stats)
	}
}

func TestReportMemberFailureCancelsGroup(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("g1", "q1", []string{"m1", "m2"}, 2, 1))
	if _, err := c.TryReserve("g1"); err != nil {
		t.Fatalf("TryReserve failed: %v", err)
	}
	if err := c.ConfirmStart("g1"); err != nil {
		t.Fatalf("ConfirmStart failed: %v", err)
	}

	if err := c.ReportMember("g1", "m1", false); err != nil {
		t.Fatalf("ReportMember failure failed: %v", err)
	}
	st, _ := c.Group("g1")
	if st.State != impl.GroupCancelled {
		t.Fatalf("state after member failure = %q, want cancelled", st.State)
	}
	if _, ok := c.ReservationOf("g1"); ok {
		t.Fatal("reservation survived member failure")
	}
	if stats := c.Stats(); stats.UsedCapacity != 0 {
		t.Fatalf("used capacity after failure = %d, want 0", stats.UsedCapacity)
	}
}

func TestCancelGroupReleasesReservation(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("g1", "q1", []string{"m1", "m2"}, 2, 1))
	if _, err := c.TryReserve("g1"); err != nil {
		t.Fatalf("TryReserve failed: %v", err)
	}

	if err := c.CancelGroup("g1"); err != nil {
		t.Fatalf("CancelGroup failed: %v", err)
	}
	if st, _ := c.Group("g1"); st.State != impl.GroupCancelled {
		t.Fatalf("state after cancel = %q, want cancelled", st.State)
	}
	if stats := c.Stats(); stats.UsedCapacity != 0 {
		t.Fatalf("used capacity after cancel = %d, want 0", stats.UsedCapacity)
	}
	if _, err := c.TryReserve("g1"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("reserve after cancel error = %v, want ErrInvalidState", err)
	}
}

func TestSnapshotRestoreKeepsQueueAndReservation(t *testing.T) {
	c := newGang(gangConfig())
	mustSubmit(t, c, gangSpec("a", "q1", []string{"m1", "m2"}, 2, 1))
	mustSubmit(t, c, gangSpec("b", "q1", []string{"m1"}, 1, 1))
	res, err := c.TryReserve("a")
	if err != nil {
		t.Fatalf("TryReserve failed: %v", err)
	}

	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newGang(gangConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	st, ok := restored.Group("a")
	if !ok || st.State != impl.GroupReserved || st.ReservationID != res.ID {
		t.Fatalf("restored group a = %+v ok=%v, want reserved with %s", st, ok, res.ID)
	}
	got, ok := restored.ReservationOf("a")
	if !ok || got.Units != 2 || len(got.Members) != 2 {
		t.Fatalf("restored reservation = %+v ok=%v", got, ok)
	}
	pos, err := restored.QueuePosition("b")
	if err != nil {
		t.Fatalf("restored QueuePosition(b) failed: %v", err)
	}
	if pos != 1 {
		t.Fatalf("restored position of b = %d, want 1", pos)
	}
	if stats := restored.Stats(); stats.UsedCapacity != 2 {
		t.Fatalf("restored used capacity = %d, want 2", stats.UsedCapacity)
	}
}
