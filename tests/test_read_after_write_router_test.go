package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-app-server2-01"
)

func newRouter(sessionCap, replicaCap, waitCap int) *impl.ReadAfterWriteRouter {
	return impl.NewReadAfterWriteRouter(impl.RouterConfig{
		SessionCapacity: sessionCap,
		ReplicaCapacity: replicaCap,
		WaitCapacity:    waitCap,
	})
}

func write(t *testing.T, r *impl.ReadAfterWriteRouter, session string, lsn uint64) {
	t.Helper()
	if err := r.RecordWrite(session, lsn); err != nil {
		t.Fatalf("RecordWrite(%q, %d): %v", session, lsn, err)
	}
}

func TestRecordWriteStoresSessionWatermark(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 12)
	write(t, r, "s-1", 12)

	info, err := r.SessionState("s-1")
	if err != nil {
		t.Fatalf("SessionState: %v", err)
	}
	if !info.HasWatermark {
		t.Fatalf("session must carry a watermark after a write")
	}
	if info.Watermark != 12 {
		t.Fatalf("watermark = %d, want 12", info.Watermark)
	}
	if info.PendingWait != 0 {
		t.Fatalf("pending wait = %d, want 0", info.PendingWait)
	}
	if got := r.Stats().Writes; got != 2 {
		t.Fatalf("writes = %d, want 2", got)
	}
}

func TestRecordWriteRejectsRegressedWatermark(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 9)

	err := r.RecordWrite("s-1", 7)
	if !errors.Is(err, impl.ErrStaleWatermark) {
		t.Fatalf("err = %v, want ErrStaleWatermark", err)
	}
	info, stateErr := r.SessionState("s-1")
	if stateErr != nil {
		t.Fatalf("SessionState: %v", stateErr)
	}
	if info.Watermark != 9 {
		t.Fatalf("watermark = %d, want 9 after rejected regression", info.Watermark)
	}
}

func TestRecordWriteValidatesArguments(t *testing.T) {
	r := newRouter(8, 4, 8)

	if err := r.RecordWrite("", 5); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("empty session err = %v, want ErrInvalidSession", err)
	}
	if err := r.RecordWrite("s-1", 0); !errors.Is(err, impl.ErrInvalidLSN) {
		t.Fatalf("zero lsn err = %v, want ErrInvalidLSN", err)
	}
	if _, err := r.SessionState("s-1"); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("rejected write must not create a session, err = %v", err)
	}
}

func TestSessionCapacityIsEnforced(t *testing.T) {
	r := newRouter(2, 4, 8)
	write(t, r, "s-1", 1)
	write(t, r, "s-2", 2)

	if err := r.RecordWrite("s-3", 3); !errors.Is(err, impl.ErrSessionCapacity) {
		t.Fatalf("err = %v, want ErrSessionCapacity", err)
	}
	if _, err := r.SessionState("s-3"); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("over-capacity session must not exist, err = %v", err)
	}
	if got := r.Stats().Writes; got != 2 {
		t.Fatalf("writes = %d, want 2", got)
	}
}

func TestReportReplicaValidatesAndCaps(t *testing.T) {
	r := newRouter(8, 2, 8)

	if err := r.ReportReplica("", 5, true); !errors.Is(err, impl.ErrInvalidReplica) {
		t.Fatalf("empty replica err = %v, want ErrInvalidReplica", err)
	}
	if err := r.ReportReplica("r-1", 5, true); err != nil {
		t.Fatalf("ReportReplica r-1: %v", err)
	}
	if err := r.ReportReplica("r-2", 5, true); err != nil {
		t.Fatalf("ReportReplica r-2: %v", err)
	}
	if err := r.ReportReplica("r-3", 5, true); !errors.Is(err, impl.ErrReplicaCapacity) {
		t.Fatalf("err = %v, want ErrReplicaCapacity", err)
	}
	if got := len(r.Replicas()); got != 2 {
		t.Fatalf("replicas = %d, want 2", got)
	}
}

func TestRouteReadSelectsHighestQualifiedReplica(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 11)
	if err := r.ReportReplica("r-a", 10, true); err != nil {
		t.Fatalf("report r-a: %v", err)
	}
	if err := r.ReportReplica("r-b", 14, true); err != nil {
		t.Fatalf("report r-b: %v", err)
	}
	if err := r.ReportReplica("r-c", 12, true); err != nil {
		t.Fatalf("report r-c: %v", err)
	}

	decision, err := r.RouteRead("s-1")
	if err != nil {
		t.Fatalf("RouteRead: %v", err)
	}
	if decision.Route != impl.RouteReplica {
		t.Fatalf("route = %q, want replica", decision.Route)
	}
	if decision.Replica != "r-b" {
		t.Fatalf("replica = %q, want r-b", decision.Replica)
	}
	if decision.Reason != impl.ReasonReplicaReady {
		t.Fatalf("reason = %q, want replica_ready", decision.Reason)
	}
	if decision.Watermark != 11 {
		t.Fatalf("watermark = %d, want 11", decision.Watermark)
	}
	if got := r.Stats().ReplicaReads; got != 1 {
		t.Fatalf("replica reads = %d, want 1", got)
	}
}

func TestRouteReadUsesPrimaryWithoutReplica(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 3)

	decision, err := r.RouteRead("s-1")
	if err != nil {
		t.Fatalf("RouteRead: %v", err)
	}
	if decision.Route != impl.RoutePrimary {
		t.Fatalf("route = %q, want primary", decision.Route)
	}
	if decision.Reason != impl.ReasonNoReplica {
		t.Fatalf("reason = %q, want no_replica", decision.Reason)
	}
	if decision.Replica != "" {
		t.Fatalf("replica = %q, want empty", decision.Replica)
	}
	stats := r.Stats()
	if stats.PrimaryReads != 1 || stats.Reads != 1 {
		t.Fatalf("primary reads = %d, reads = %d, want 1/1", stats.PrimaryReads, stats.Reads)
	}
}

func TestRouteReadQueuesWhenReplicaLags(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 6)
	if err := r.ReportReplica("r-a", 4, true); err != nil {
		t.Fatalf("report r-a: %v", err)
	}

	decision, err := r.RouteRead("s-1")
	if err != nil {
		t.Fatalf("RouteRead: %v", err)
	}
	if decision.Route != impl.RouteWait {
		t.Fatalf("route = %q, want wait", decision.Route)
	}
	if decision.Replica != "r-a" {
		t.Fatalf("replica = %q, want r-a", decision.Replica)
	}
	if decision.Reason != impl.ReasonReplicaLagging {
		t.Fatalf("reason = %q, want replica_lagging", decision.Reason)
	}
	info, err := r.SessionState("s-1")
	if err != nil {
		t.Fatalf("SessionState: %v", err)
	}
	if info.PendingWait != 1 {
		t.Fatalf("pending wait = %d, want 1", info.PendingWait)
	}
	if got := r.Stats().Waits; got != 1 {
		t.Fatalf("waits = %d, want 1", got)
	}
}

func TestReplicaCatchUpReleasesWaitingReads(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 6)
	if err := r.ReportReplica("r-a", 4, true); err != nil {
		t.Fatalf("report r-a: %v", err)
	}
	if _, err := r.RouteRead("s-1"); err != nil {
		t.Fatalf("first RouteRead: %v", err)
	}
	if err := r.ReportReplica("r-a", 6, true); err != nil {
		t.Fatalf("catch-up report: %v", err)
	}

	info, err := r.SessionState("s-1")
	if err != nil {
		t.Fatalf("SessionState: %v", err)
	}
	if info.PendingWait != 0 {
		t.Fatalf("pending wait = %d, want 0 after catch-up", info.PendingWait)
	}
	if got := r.Stats().WaitsReleased; got != 1 {
		t.Fatalf("released waits = %d, want 1", got)
	}
	decision, err := r.RouteRead("s-1")
	if err != nil {
		t.Fatalf("second RouteRead: %v", err)
	}
	if decision.Route != impl.RouteReplica || decision.Replica != "r-a" {
		t.Fatalf("decision = %+v, want replica r-a", decision)
	}
}

func TestWaitQueueLimitFallsBackToPrimary(t *testing.T) {
	r := newRouter(8, 4, 1)
	write(t, r, "s-1", 5)
	write(t, r, "s-2", 5)
	if err := r.ReportReplica("r-a", 1, true); err != nil {
		t.Fatalf("report r-a: %v", err)
	}

	first, err := r.RouteRead("s-1")
	if err != nil {
		t.Fatalf("first RouteRead: %v", err)
	}
	if first.Route != impl.RouteWait {
		t.Fatalf("first route = %q, want wait", first.Route)
	}
	second, err := r.RouteRead("s-2")
	if err != nil {
		t.Fatalf("second RouteRead: %v", err)
	}
	if second.Route != impl.RoutePrimary {
		t.Fatalf("second route = %q, want primary", second.Route)
	}
	if second.Reason != impl.ReasonWaitQueueFull {
		t.Fatalf("second reason = %q, want wait_queue_full", second.Reason)
	}
	if got := r.Stats().WaitsRejected; got != 1 {
		t.Fatalf("rejected waits = %d, want 1", got)
	}
	info, err := r.SessionState("s-2")
	if err != nil {
		t.Fatalf("SessionState s-2: %v", err)
	}
	if info.PendingWait != 0 {
		t.Fatalf("pending wait = %d, want 0", info.PendingWait)
	}
}

func TestFailoverValidatesPrimaryAndCounts(t *testing.T) {
	r := newRouter(8, 4, 8)

	if err := r.Failover(""); !errors.Is(err, impl.ErrInvalidPrimary) {
		t.Fatalf("empty primary err = %v, want ErrInvalidPrimary", err)
	}
	if err := r.Failover("primary-b"); err != nil {
		t.Fatalf("Failover: %v", err)
	}
	if got := r.Stats().Failovers; got != 1 {
		t.Fatalf("failovers = %d, want 1", got)
	}
}

func TestStatsTrackReplicaReads(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 4)
	write(t, r, "s-2", 5)
	if err := r.ReportReplica("r-a", 5, true); err != nil {
		t.Fatalf("report r-a: %v", err)
	}
	if _, err := r.RouteRead("s-1"); err != nil {
		t.Fatalf("RouteRead s-1: %v", err)
	}
	if _, err := r.RouteRead("s-2"); err != nil {
		t.Fatalf("RouteRead s-2: %v", err)
	}

	stats := r.Stats()
	if stats.Writes != 2 || stats.Reads != 2 || stats.ReplicaReads != 2 || stats.PrimaryReads != 0 {
		t.Fatalf("stats = %+v, want 2 writes, 2 replica reads", stats)
	}
	if stats.Failovers != 0 || stats.Waits != 0 {
		t.Fatalf("stats = %+v, want zero failovers and waits", stats)
	}
}

func TestSessionStateReportsUnknownSession(t *testing.T) {
	r := newRouter(8, 4, 8)
	if _, err := r.SessionState("missing"); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("err = %v, want ErrSessionNotFound", err)
	}
}

func TestSnapshotRestoreKeepsRoutingState(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 9)
	write(t, r, "s-2", 8)
	if err := r.ReportReplica("r-a", 10, true); err != nil {
		t.Fatalf("report r-a: %v", err)
	}
	if err := r.ReportReplica("r-b", 7, true); err != nil {
		t.Fatalf("report r-b: %v", err)
	}
	snapshot, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newRouter(8, 4, 8)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	info, err := restored.SessionState("s-2")
	if err != nil {
		t.Fatalf("SessionState s-2: %v", err)
	}
	if info.Watermark != 8 || !info.HasWatermark {
		t.Fatalf("restored session = %+v, want watermark 8", info)
	}
	if got := len(restored.Replicas()); got != 2 {
		t.Fatalf("replicas = %d, want 2", got)
	}
	decision, err := restored.RouteRead("s-1")
	if err != nil {
		t.Fatalf("RouteRead: %v", err)
	}
	if decision.Route != impl.RouteReplica || decision.Replica != "r-a" {
		t.Fatalf("decision = %+v, want replica r-a", decision)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newRouter(8, 4, 8)
	write(t, r, "s-1", 5)

	if err := r.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("err = %v, want ErrBadSnapshot", err)
	}
	info, err := r.SessionState("s-1")
	if err != nil {
		t.Fatalf("state must survive a bad restore: %v", err)
	}
	if info.Watermark != 5 {
		t.Fatalf("watermark = %d, want 5", info.Watermark)
	}
}
