package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth2-04"
)

var deviceBase = time.Date(2026, 6, 1, 9, 30, 0, 0, time.UTC)

func newQueue(cfg impl.QueueConfig) *impl.DeviceAdmissionQueue {
	q := impl.NewDeviceAdmissionQueue(cfg)
	q.SetNow(deviceBase)
	return q
}

func submission(id, tenant, user, device string) impl.DeviceSubmission {
	return impl.DeviceSubmission{
		RequestID:   id,
		TenantID:    tenant,
		UserID:      user,
		DeviceID:    device,
		ProofDigest: "sha256:" + id,
	}
}

func mustSubmitDevice(t *testing.T, q *impl.DeviceAdmissionQueue, sub impl.DeviceSubmission) impl.AdmissionTicket {
	t.Helper()
	ticket, err := q.Submit(sub)
	if err != nil {
		t.Fatalf("Submit(%s) failed: %v", sub.RequestID, err)
	}
	return ticket
}

func mustApproveDevice(t *testing.T, q *impl.DeviceAdmissionQueue, requestID, approver string) impl.AdmissionTicket {
	t.Helper()
	ticket, err := q.Approve(requestID, approver)
	if err != nil {
		t.Fatalf("Approve(%s) failed: %v", requestID, err)
	}
	return ticket
}

func TestSubmitValidation(t *testing.T) {
	q := newQueue(impl.QueueConfig{})

	blankRequest := submission(" ", "t1", "u1", "d1")
	if _, err := q.Submit(blankRequest); !errors.Is(err, impl.ErrInvalidSubmission) {
		t.Fatalf("blank request id error = %v, want ErrInvalidSubmission", err)
	}
	blankTenant := submission("r0", " ", "u1", "d1")
	if _, err := q.Submit(blankTenant); !errors.Is(err, impl.ErrInvalidSubmission) {
		t.Fatalf("blank tenant error = %v, want ErrInvalidSubmission", err)
	}
	blankUser := submission("r0", "t1", " ", "d1")
	if _, err := q.Submit(blankUser); !errors.Is(err, impl.ErrInvalidSubmission) {
		t.Fatalf("blank user error = %v, want ErrInvalidSubmission", err)
	}
	blankDevice := submission("r0", "t1", "u1", " ")
	if _, err := q.Submit(blankDevice); !errors.Is(err, impl.ErrInvalidSubmission) {
		t.Fatalf("blank device error = %v, want ErrInvalidSubmission", err)
	}
	blankProof := submission("r0", "t1", "u1", "d1")
	blankProof.ProofDigest = " "
	if _, err := q.Submit(blankProof); !errors.Is(err, impl.ErrInvalidSubmission) {
		t.Fatalf("blank proof error = %v, want ErrInvalidSubmission", err)
	}

	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))
	if _, err := q.Submit(submission("r1", "t1", "u1", "d1")); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("duplicate request id error = %v, want ErrDuplicateRequest", err)
	}
}

func TestSubmitCreatesPendingWithDeadline(t *testing.T) {
	q := newQueue(impl.QueueConfig{ApprovalTTL: 30 * time.Minute})
	first := mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))
	second := mustSubmitDevice(t, q, submission("r2", "t1", "u1", "d2"))

	if first.State != impl.DevicePending || !first.SubmittedAt.Equal(deviceBase) || !first.ExpiresAt.Equal(deviceBase.Add(30*time.Minute)) {
		t.Fatalf("first ticket = %+v, want pending with 30m deadline", first)
	}
	if second.State != impl.DevicePending {
		t.Fatalf("second ticket state = %q, want pending", second.State)
	}
	pending := q.Pending("u1")
	if len(pending) != 2 || pending[0].RequestID != "r1" || pending[1].RequestID != "r2" {
		t.Fatalf("Pending(u1) = %+v, want [r1 r2] in submission order", pending)
	}
}

func TestPendingLimitPerUser(t *testing.T) {
	q := newQueue(impl.QueueConfig{MaxPendingPerUser: 1})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))

	if _, err := q.Submit(submission("r2", "t1", "u1", "d2")); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("second pending device error = %v, want ErrPendingLimit", err)
	}
	pending := q.Pending("u1")
	if len(pending) != 1 || pending[0].RequestID != "r1" {
		t.Fatalf("Pending(u1) after limit rejection = %+v, want only r1", pending)
	}
}

func TestPendingLimitPerTenant(t *testing.T) {
	q := newQueue(impl.QueueConfig{MaxPendingPerTenant: 1})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))

	if _, err := q.Submit(submission("r2", "t1", "u2", "d2")); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("second tenant pending error = %v, want ErrPendingLimit", err)
	}
	mustSubmitDevice(t, q, submission("r3", "t2", "u2", "d2"))
}

func TestApproveMovesToApproved(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))

	if _, err := q.Approve("r1", " "); !errors.Is(err, impl.ErrApproverRequired) {
		t.Fatalf("blank approver error = %v, want ErrApproverRequired", err)
	}
	if _, err := q.Approve("r404", "admin"); !errors.Is(err, impl.ErrTicketNotFound) {
		t.Fatalf("unknown ticket error = %v, want ErrTicketNotFound", err)
	}
	ticket := mustApproveDevice(t, q, "r1", "admin")
	if ticket.State != impl.DeviceApproved || ticket.Approver != "admin" {
		t.Fatalf("approved ticket = %+v, want approved by admin", ticket)
	}
	if _, err := q.Approve("r1", "admin"); !errors.Is(err, impl.ErrAlreadyDecided) {
		t.Fatalf("second approve error = %v, want ErrAlreadyDecided", err)
	}
	counts := q.UserCounts("u1")
	if counts.Pending != 0 || counts.Approved != 1 || counts.Active != 0 {
		t.Fatalf("UserCounts(u1) = %+v, want one approved device", counts)
	}
}

func TestRejectRequiresReason(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))

	if _, err := q.Reject("r1", "admin", " "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reject reason error = %v, want ErrReasonRequired", err)
	}
	if pending := q.Pending("u1"); len(pending) != 1 {
		t.Fatalf("Pending(u1) after blank reason = %d, want 1", len(pending))
	}
	ticket, err := q.Reject("r1", "admin", "lost_device")
	if err != nil {
		t.Fatalf("Reject(r1) failed: %v", err)
	}
	if ticket.State != impl.DeviceRejected || ticket.Reason != "lost_device" {
		t.Fatalf("rejected ticket = %+v, want rejected with reason", ticket)
	}
	if counts := q.UserCounts("u1"); counts.Pending != 0 || counts.Approved != 0 || counts.Active != 0 {
		t.Fatalf("UserCounts(u1) after reject = %+v, want empty", counts)
	}
}

func TestActivateRequiresApproval(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	sub := submission("r1", "t1", "u1", "d1")
	mustSubmitDevice(t, q, sub)

	if _, err := q.Activate("r1", sub.ProofDigest); !errors.Is(err, impl.ErrNotApproved) {
		t.Fatalf("activate pending error = %v, want ErrNotApproved", err)
	}
	mustSubmitDevice(t, q, submission("r2", "t1", "u1", "d2"))
	if _, err := q.Reject("r2", "admin", "risk"); err != nil {
		t.Fatalf("Reject(r2) failed: %v", err)
	}
	if _, err := q.Activate("r2", "sha256:r2"); !errors.Is(err, impl.ErrNotApproved) {
		t.Fatalf("activate rejected error = %v, want ErrNotApproved", err)
	}
}

func TestActivateCreatesActiveDevice(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	sub := submission("r1", "t1", "u1", "d1")
	mustSubmitDevice(t, q, sub)
	mustApproveDevice(t, q, "r1", "admin")

	record, err := q.Activate("r1", sub.ProofDigest)
	if err != nil {
		t.Fatalf("Activate(r1) failed: %v", err)
	}
	if record.DeviceID != "d1" || record.UserID != "u1" || record.RequestID != "r1" || !record.ActivatedAt.Equal(deviceBase) {
		t.Fatalf("Activate(r1) = %+v, want active d1 at base", record)
	}
	if !q.SessionAllowed("u1", "d1") {
		t.Fatalf("SessionAllowed(u1,d1) = false, want true after activation")
	}
	if counts := q.UserCounts("u1"); counts.Active != 1 || counts.Approved != 0 {
		t.Fatalf("UserCounts(u1) = %+v, want one active device", counts)
	}
	if _, err := q.Activate("r1", sub.ProofDigest); !errors.Is(err, impl.ErrNotApproved) {
		t.Fatalf("second activate error = %v, want ErrNotApproved", err)
	}
}

func TestResubmitAfterRejectIsNewTicket(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	first := submission("r1", "t1", "u1", "d1")
	mustSubmitDevice(t, q, first)
	if _, err := q.Reject("r1", "admin", "risk"); err != nil {
		t.Fatalf("Reject(r1) failed: %v", err)
	}

	second := mustSubmitDevice(t, q, submission("r2", "t1", "u1", "d1"))
	if second.State != impl.DevicePending {
		t.Fatalf("resubmitted ticket state = %q, want pending", second.State)
	}
	old, ok := q.TicketOf("r1")
	if !ok || old.State != impl.DeviceRejected {
		t.Fatalf("old ticket = %+v, %v, want still rejected", old, ok)
	}
	mustApproveDevice(t, q, "r2", "admin")
	if _, err := q.Activate("r2", second.ProofDigest); err != nil {
		t.Fatalf("Activate(r2) failed: %v", err)
	}
	if !q.SessionAllowed("u1", "d1") {
		t.Fatalf("SessionAllowed(u1,d1) = false after resubmitted activation")
	}
}

func TestConcurrentDecisionSingleWinner(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				_, errs[idx] = q.Approve("r1", "admin-approve")
				return
			}
			_, errs[idx] = q.Reject("r1", "admin-reject", "risk")
		}(i)
	}
	wg.Wait()

	winners := 0
	for _, err := range errs {
		if err == nil {
			winners++
			continue
		}
		if !errors.Is(err, impl.ErrAlreadyDecided) {
			t.Fatalf("concurrent decision error = %v, want nil or ErrAlreadyDecided", err)
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent decision winners = %d, want exactly 1", winners)
	}
	ticket, ok := q.TicketOf("r1")
	if !ok {
		t.Fatalf("TicketOf(r1) not found")
	}
	if ticket.State != impl.DeviceApproved && ticket.State != impl.DeviceRejected {
		t.Fatalf("ticket state = %q, want one final decision", ticket.State)
	}
	counts := q.UserCounts("u1")
	if counts.Pending != 0 {
		t.Fatalf("UserCounts(u1).Pending = %d after decision, want 0", counts.Pending)
	}
}

func TestExpirePending(t *testing.T) {
	q := newQueue(impl.QueueConfig{ApprovalTTL: 10 * time.Minute})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))

	q.SetNow(deviceBase.Add(11 * time.Minute))
	if expired := q.ExpirePending(deviceBase.Add(11 * time.Minute)); expired != 1 {
		t.Fatalf("ExpirePending = %d, want 1", expired)
	}
	ticket, ok := q.TicketOf("r1")
	if !ok || ticket.State != impl.DeviceExpired {
		t.Fatalf("ticket after expiry = %+v, %v, want expired", ticket, ok)
	}
	if _, err := q.Activate("r1", "sha256:r1"); !errors.Is(err, impl.ErrNotApproved) {
		t.Fatalf("activate expired error = %v, want ErrNotApproved", err)
	}
	if expired := q.ExpirePending(deviceBase.Add(11 * time.Minute)); expired != 0 {
		t.Fatalf("second ExpirePending = %d, want 0", expired)
	}

	mustSubmitDevice(t, q, submission("r2", "t1", "u1", "d2"))
	q.SetNow(deviceBase.Add(22 * time.Minute))
	if _, err := q.Approve("r2", "admin"); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("approve expired ticket error = %v, want ErrTicketExpired", err)
	}
	if late, _ := q.TicketOf("r2"); late.State != impl.DeviceExpired {
		t.Fatalf("late ticket state = %q, want expired", late.State)
	}
}

func TestRevokeRemovesActiveDevice(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	sub := submission("r1", "t1", "u1", "d1")
	mustSubmitDevice(t, q, sub)
	mustApproveDevice(t, q, "r1", "admin")
	if _, err := q.Activate("r1", sub.ProofDigest); err != nil {
		t.Fatalf("Activate(r1) failed: %v", err)
	}

	if err := q.Revoke("u1", "d1"); err != nil {
		t.Fatalf("Revoke(u1,d1) failed: %v", err)
	}
	if q.SessionAllowed("u1", "d1") {
		t.Fatalf("SessionAllowed(u1,d1) = true after revoke")
	}
	if ticket, _ := q.TicketOf("r1"); ticket.State != impl.DeviceRevoked {
		t.Fatalf("ticket state after revoke = %q, want revoked", ticket.State)
	}
	if err := q.Revoke("u1", "d1"); !errors.Is(err, impl.ErrDeviceNotFound) {
		t.Fatalf("second revoke error = %v, want ErrDeviceNotFound", err)
	}

	again := mustSubmitDevice(t, q, submission("r2", "t1", "u1", "d1"))
	if again.State != impl.DevicePending {
		t.Fatalf("resubmission after revoke state = %q, want pending", again.State)
	}
	if pending := q.Pending("u1"); len(pending) != 1 || pending[0].RequestID != "r2" {
		t.Fatalf("Pending(u1) after revoke resubmission = %+v, want [r2]", pending)
	}
}

func TestActiveLimitPerUser(t *testing.T) {
	q := newQueue(impl.QueueConfig{MaxActivePerUser: 1})
	first := submission("r1", "t1", "u1", "d1")
	second := submission("r2", "t1", "u1", "d2")
	mustSubmitDevice(t, q, first)
	mustSubmitDevice(t, q, second)
	mustApproveDevice(t, q, "r1", "admin")
	mustApproveDevice(t, q, "r2", "admin")

	if _, err := q.Activate("r1", first.ProofDigest); err != nil {
		t.Fatalf("Activate(r1) failed: %v", err)
	}
	if _, err := q.Activate("r2", second.ProofDigest); !errors.Is(err, impl.ErrActiveLimit) {
		t.Fatalf("activate second device error = %v, want ErrActiveLimit", err)
	}
	if blocked, _ := q.TicketOf("r2"); blocked.State != impl.DeviceApproved {
		t.Fatalf("second ticket state = %q, want approved after active limit", blocked.State)
	}
	if q.SessionAllowed("u1", "d2") {
		t.Fatalf("SessionAllowed(u1,d2) = true, want false at active limit")
	}

	third := submission("r3", "t1", "u2", "d3")
	mustSubmitDevice(t, q, third)
	mustApproveDevice(t, q, "r3", "admin")
	if _, err := q.Activate("r3", third.ProofDigest); err != nil {
		t.Fatalf("Activate(r3) for another user failed: %v", err)
	}
}

func TestSnapshotRestoresDecisions(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))
	mustSubmitDevice(t, q, submission("r2", "t1", "u1", "d2"))
	mustApproveDevice(t, q, "r2", "admin")
	third := submission("r3", "t1", "u1", "d3")
	mustSubmitDevice(t, q, third)
	mustApproveDevice(t, q, "r3", "admin")
	if _, err := q.Activate("r3", third.ProofDigest); err != nil {
		t.Fatalf("Activate(r3) failed: %v", err)
	}

	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewDeviceAdmissionQueue(impl.QueueConfig{})
	restored.SetNow(deviceBase.Add(time.Hour))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if ticket, ok := restored.TicketOf("r1"); !ok || ticket.State != impl.DevicePending {
		t.Fatalf("restored r1 = %+v, %v, want pending", ticket, ok)
	}
	if ticket, ok := restored.TicketOf("r2"); !ok || ticket.State != impl.DeviceApproved {
		t.Fatalf("restored r2 = %+v, %v, want approved", ticket, ok)
	}
	active, ok := restored.TicketOf("r3")
	if !ok || active.State != impl.DeviceActive || !active.ActivatedAt.Equal(deviceBase) {
		t.Fatalf("restored r3 = %+v, %v, want active at base", active, ok)
	}
	if !restored.SessionAllowed("u1", "d3") {
		t.Fatalf("restored SessionAllowed(u1,d3) = false, want true")
	}
	if pending := restored.Pending("u1"); len(pending) != 1 || pending[0].RequestID != "r1" {
		t.Fatalf("restored Pending(u1) = %+v, want [r1]", pending)
	}
	counts := restored.UserCounts("u1")
	if counts.Pending != 1 || counts.Approved != 1 || counts.Active != 1 {
		t.Fatalf("restored UserCounts(u1) = %+v, want 1 pending, 1 approved, 1 active", counts)
	}

	if err := restored.Restore([]byte("no-such-payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	if !restored.SessionAllowed("u1", "d3") {
		t.Fatalf("SessionAllowed(u1,d3) = false after corrupt restore")
	}
}

func TestPurgeUserIsolatesOtherUsers(t *testing.T) {
	q := newQueue(impl.QueueConfig{})
	mustSubmitDevice(t, q, submission("r1", "t1", "u1", "d1"))
	second := submission("r2", "t1", "u1", "d2")
	mustSubmitDevice(t, q, second)
	mustApproveDevice(t, q, "r2", "admin")
	if _, err := q.Activate("r2", second.ProofDigest); err != nil {
		t.Fatalf("Activate(r2) failed: %v", err)
	}
	third := submission("r3", "t1", "u2", "d3")
	mustSubmitDevice(t, q, third)
	mustApproveDevice(t, q, "r3", "admin")
	if _, err := q.Activate("r3", third.ProofDigest); err != nil {
		t.Fatalf("Activate(r3) failed: %v", err)
	}

	if removed := q.PurgeUser("u1"); removed != 2 {
		t.Fatalf("PurgeUser(u1) = %d, want 2 tickets removed", removed)
	}
	if pending := q.Pending("u1"); len(pending) != 0 {
		t.Fatalf("Pending(u1) after purge = %+v, want empty", pending)
	}
	if q.SessionAllowed("u1", "d2") {
		t.Fatalf("SessionAllowed(u1,d2) = true after purge")
	}
	if !q.SessionAllowed("u2", "d3") {
		t.Fatalf("SessionAllowed(u2,d3) = false, want unaffected by purge")
	}
	if removed := q.PurgeUser("u1"); removed != 0 {
		t.Fatalf("PurgeUser(u1) second = %d, want 0", removed)
	}
}
