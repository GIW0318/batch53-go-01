package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other-03"
)

var routerBase = time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)

func routerConfig() impl.RouterConfig {
	return impl.RouterConfig{
		MaxRequests:        8,
		MaxItemsPerRequest: 4,
		MaxExtensions:      1,
		SLADays:            30,
		MaxSnapshotBytes:   1 << 20,
	}
}

func mustSubmit(t *testing.T, r *impl.SubjectRequestRouter, subject, typ string, at time.Time) impl.SubmitResult {
	t.Helper()
	res, err := r.Submit(impl.SubjectRequest{SubjectID: subject, Type: typ, ReceivedAt: at})
	if err != nil {
		t.Fatalf("Submit(%q,%q) failed: %v", subject, typ, err)
	}
	if res.RequestID == "" {
		t.Fatalf("Submit(%q,%q) returned empty request id", subject, typ)
	}
	return res
}

func mustVerify(t *testing.T, r *impl.SubjectRequestRouter, id string) {
	t.Helper()
	if err := r.VerifyIdentity(id, true, "passport"); err != nil {
		t.Fatalf("VerifyIdentity(%q) failed: %v", id, err)
	}
}

func mustAssign(t *testing.T, r *impl.SubjectRequestRouter, id string) string {
	t.Helper()
	queue, err := r.AssignQueue(id)
	if err != nil {
		t.Fatalf("AssignQueue(%q) failed: %v", id, err)
	}
	return queue
}

func mustView(t *testing.T, r *impl.SubjectRequestRouter, id string) impl.SubjectRequest {
	t.Helper()
	view, ok := r.Status(id)
	if !ok {
		t.Fatalf("Status(%q) missing", id)
	}
	return view
}

func TestSubmitRejectsUnknownTypeAndMissingSubject(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())

	if _, err := r.Submit(impl.SubjectRequest{SubjectID: " ", Type: impl.RequestAccess, ReceivedAt: routerBase}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank subject error = %v, want ErrInvalidRequest", err)
	}
	if _, err := r.Submit(impl.SubjectRequest{SubjectID: "alice", Type: "marketing", ReceivedAt: routerBase}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("unknown type error = %v, want ErrInvalidRequest", err)
	}
	if _, err := r.Submit(impl.SubjectRequest{SubjectID: "alice", Type: impl.RequestAccess}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero received time error = %v, want ErrInvalidRequest", err)
	}
}

func TestSubmitComputesDueDate(t *testing.T) {
	cfg := routerConfig()
	cfg.SLADays = 7
	r := impl.NewSubjectRequestRouter(cfg)
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)

	view := mustView(t, r, res.RequestID)
	if want := routerBase.Add(7 * 24 * time.Hour); !view.DueAt.Equal(want) {
		t.Fatalf("DueAt = %v, want %v", view.DueAt, want)
	}
	if view.Status != impl.StatusReceived || view.IdentityVerified || view.Queue != "" {
		t.Fatalf("fresh request = %+v", view)
	}

	defaults := impl.NewSubjectRequestRouter(impl.RouterConfig{MaxRequests: 8, MaxItemsPerRequest: 4, MaxExtensions: 1})
	other := mustSubmit(t, defaults, "bob", impl.RequestCorrection, routerBase)
	view = mustView(t, defaults, other.RequestID)
	if want := routerBase.Add(impl.DefaultSLADays * 24 * time.Hour); !view.DueAt.Equal(want) {
		t.Fatalf("default DueAt = %v, want %v", view.DueAt, want)
	}
}

func TestSubmitEnforcesRequestLimit(t *testing.T) {
	cfg := routerConfig()
	cfg.MaxRequests = 1
	r := impl.NewSubjectRequestRouter(cfg)
	mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)

	if _, err := r.Submit(impl.SubjectRequest{SubjectID: "bob", Type: impl.RequestAccess, ReceivedAt: routerBase}); !errors.Is(err, impl.ErrRequestLimit) {
		t.Fatalf("second request error = %v, want ErrRequestLimit", err)
	}
}

func TestDuplicateOpenRequestMerges(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	first := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	second := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase.Add(time.Hour))

	if !second.Merged || second.RequestID != first.RequestID {
		t.Fatalf("duplicate submission = %+v, want merged into %s", second, first.RequestID)
	}
	view := mustView(t, r, first.RequestID)
	if view.LinkedCount != 1 {
		t.Fatalf("linked count = %d, want 1", view.LinkedCount)
	}
	other := mustSubmit(t, r, "alice", impl.RequestErasure, routerBase)
	if other.Merged || other.RequestID == first.RequestID {
		t.Fatalf("different type submission = %+v, want a fresh request", other)
	}
}

func TestAssignQueueRequiresVerifiedIdentity(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)

	if _, err := r.AssignQueue(res.RequestID); !errors.Is(err, impl.ErrIdentityRequired) {
		t.Fatalf("unverified queue error = %v, want ErrIdentityRequired", err)
	}
	if _, err := r.AssignQueue("req-missing"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("missing request error = %v, want ErrRequestNotFound", err)
	}
}

func TestAssignQueueRoutesByType(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	cases := []struct {
		typ   string
		queue string
	}{
		{impl.RequestAccess, impl.QueueAccess},
		{impl.RequestCorrection, impl.QueueCorrection},
		{impl.RequestErasure, impl.QueueErasure},
		{impl.RequestPortability, impl.QueuePortability},
	}
	for _, tc := range cases {
		res := mustSubmit(t, r, "alice", tc.typ, routerBase)
		mustVerify(t, r, res.RequestID)
		if got := mustAssign(t, r, res.RequestID); got != tc.queue {
			t.Fatalf("type %s queue = %q, want %q", tc.typ, got, tc.queue)
		}
		view := mustView(t, r, res.RequestID)
		if view.Status != impl.StatusInProgress || view.Queue != tc.queue {
			t.Fatalf("assigned request = %+v", view)
		}
	}
}

func TestRequestExtensionOnceWithReason(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	original := mustView(t, r, res.RequestID).DueAt

	if err := r.RequestExtension(res.RequestID, original.Add(240*time.Hour), " "); !errors.Is(err, impl.ErrExtensionReason) {
		t.Fatalf("blank reason error = %v, want ErrExtensionReason", err)
	}
	if err := r.RequestExtension(res.RequestID, original.Add(240*time.Hour), "complex data set"); err != nil {
		t.Fatalf("RequestExtension failed: %v", err)
	}
	view := mustView(t, r, res.RequestID)
	if view.Extensions != 1 || !view.DueAt.Equal(original.Add(240*time.Hour)) {
		t.Fatalf("extended request = %+v", view)
	}
	if err := r.RequestExtension(res.RequestID, original.Add(480*time.Hour), "again"); !errors.Is(err, impl.ErrExtensionLimit) {
		t.Fatalf("second extension error = %v, want ErrExtensionLimit", err)
	}
}

func TestRequestExtensionRequiresLaterDue(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	original := mustView(t, r, res.RequestID).DueAt

	if err := r.RequestExtension(res.RequestID, original, "same instant"); !errors.Is(err, impl.ErrInvalidExtension) {
		t.Fatalf("same due error = %v, want ErrInvalidExtension", err)
	}
	if err := r.RequestExtension(res.RequestID, original.Add(-time.Hour), "earlier"); !errors.Is(err, impl.ErrInvalidExtension) {
		t.Fatalf("earlier due error = %v, want ErrInvalidExtension", err)
	}
	if err := r.RequestExtension("req-missing", original.Add(time.Hour), "x"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("missing request error = %v, want ErrRequestNotFound", err)
	}
}

func TestRecordFulfillmentRequiresQueueAndShape(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	mustVerify(t, r, res.RequestID)

	item := impl.FulfillmentItem{Name: "export", Delivered: true}
	if err := r.RecordFulfillment(res.RequestID, item); !errors.Is(err, impl.ErrRequestState) {
		t.Fatalf("unqueued fulfillment error = %v, want ErrRequestState", err)
	}
	mustAssign(t, r, res.RequestID)
	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: " ", Delivered: true}); !errors.Is(err, impl.ErrInvalidItem) {
		t.Fatalf("blank item error = %v, want ErrInvalidItem", err)
	}
	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: "export", Delivered: false}); !errors.Is(err, impl.ErrInvalidItem) {
		t.Fatalf("undelivered without reason error = %v, want ErrInvalidItem", err)
	}
	if err := r.RecordFulfillment(res.RequestID, item); err != nil {
		t.Fatalf("valid fulfillment failed: %v", err)
	}
}

func TestRecordFulfillmentEnforcesItemLimit(t *testing.T) {
	cfg := routerConfig()
	cfg.MaxItemsPerRequest = 1
	r := impl.NewSubjectRequestRouter(cfg)
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	mustVerify(t, r, res.RequestID)
	mustAssign(t, r, res.RequestID)

	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: "export", Delivered: true}); err != nil {
		t.Fatalf("first item failed: %v", err)
	}
	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: "copy", Delivered: true}); !errors.Is(err, impl.ErrItemLimit) {
		t.Fatalf("second item error = %v, want ErrItemLimit", err)
	}
}

func TestCloseWithUndeliveredIsPartial(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	mustVerify(t, r, res.RequestID)
	mustAssign(t, r, res.RequestID)
	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: "profile", Delivered: true}); err != nil {
		t.Fatalf("delivered item failed: %v", err)
	}
	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: "third-party note", Delivered: false, Reason: "contains another person's data"}); err != nil {
		t.Fatalf("undelivered item failed: %v", err)
	}
	if err := r.CloseRequest(res.RequestID, routerBase.Add(24*time.Hour)); err != nil {
		t.Fatalf("CloseRequest failed: %v", err)
	}
	view := mustView(t, r, res.RequestID)
	if view.Status != impl.StatusPartial {
		t.Fatalf("closed status = %q, want %q", view.Status, impl.StatusPartial)
	}
	if !view.ClosedAt.Equal(routerBase.Add(24 * time.Hour)) {
		t.Fatalf("ClosedAt = %v, want %v", view.ClosedAt, routerBase.Add(24*time.Hour))
	}
}

func TestCloseWithAllDeliveredCompletes(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	mustVerify(t, r, res.RequestID)
	mustAssign(t, r, res.RequestID)
	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: "profile", Delivered: true}); err != nil {
		t.Fatalf("item failed: %v", err)
	}
	if err := r.CloseRequest(res.RequestID, routerBase.Add(24*time.Hour)); err != nil {
		t.Fatalf("CloseRequest failed: %v", err)
	}
	if view := mustView(t, r, res.RequestID); view.Status != impl.StatusCompleted {
		t.Fatalf("closed status = %q, want %q", view.Status, impl.StatusCompleted)
	}
}

func TestCloseWithoutFulfillmentRejected(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	mustVerify(t, r, res.RequestID)
	mustAssign(t, r, res.RequestID)

	if err := r.CloseRequest(res.RequestID, routerBase.Add(24*time.Hour)); !errors.Is(err, impl.ErrNothingFulfilled) {
		t.Fatalf("empty close error = %v, want ErrNothingFulfilled", err)
	}
	view := mustView(t, r, res.RequestID)
	if view.Status != impl.StatusInProgress {
		t.Fatalf("status after rejected close = %q, want %q", view.Status, impl.StatusInProgress)
	}
}

func TestOverdueRequestsOnlyOpenPastDue(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	overdue := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	mustSubmit(t, r, "bob", impl.RequestCorrection, routerBase.Add(400*time.Hour))
	closed := mustSubmit(t, r, "carol", impl.RequestErasure, routerBase)
	mustVerify(t, r, closed.RequestID)
	mustAssign(t, r, closed.RequestID)
	if err := r.RecordFulfillment(closed.RequestID, impl.FulfillmentItem{Name: "erasure proof", Delivered: true}); err != nil {
		t.Fatalf("item failed: %v", err)
	}
	if err := r.CloseRequest(closed.RequestID, routerBase.Add(time.Hour)); err != nil {
		t.Fatalf("CloseRequest failed: %v", err)
	}

	list, err := r.OverdueRequests(routerBase.Add(800 * time.Hour))
	if err != nil {
		t.Fatalf("OverdueRequests failed: %v", err)
	}
	if len(list) != 1 || list[0] != overdue.RequestID {
		t.Fatalf("overdue = %v, want [%s]", list, overdue.RequestID)
	}
}

func TestSnapshotRestoreAndSizeLimit(t *testing.T) {
	r := impl.NewSubjectRequestRouter(routerConfig())
	res := mustSubmit(t, r, "alice", impl.RequestAccess, routerBase)
	mustVerify(t, r, res.RequestID)
	mustAssign(t, r, res.RequestID)
	if err := r.RecordFulfillment(res.RequestID, impl.FulfillmentItem{Name: "profile", Delivered: true}); err != nil {
		t.Fatalf("item failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewSubjectRequestRouter(routerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view := mustView(t, restored, res.RequestID)
	if !view.IdentityVerified || view.Queue != impl.QueueAccess || len(view.Items) != 1 {
		t.Fatalf("restored request = %+v", view)
	}
	if err := restored.CloseRequest(res.RequestID, routerBase.Add(24*time.Hour)); err != nil {
		t.Fatalf("close after restore failed: %v", err)
	}
	if got := mustView(t, restored, res.RequestID); got.Status != impl.StatusCompleted {
		t.Fatalf("status after restore close = %q, want %q", got.Status, impl.StatusCompleted)
	}

	cfg := routerConfig()
	cfg.MaxSnapshotBytes = 8
	small := impl.NewSubjectRequestRouter(cfg)
	mustSubmit(t, small, "alice", impl.RequestAccess, routerBase)
	if _, err := small.Snapshot(); !errors.Is(err, impl.ErrSnapshotTooLarge) {
		t.Fatalf("oversize snapshot error = %v, want ErrSnapshotTooLarge", err)
	}
	fresh := impl.NewSubjectRequestRouter(routerConfig())
	if err := fresh.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
}
