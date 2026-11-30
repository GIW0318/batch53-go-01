package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-net2-02"
)

const pipelineConn = "10.33.4.5:52001"

func newPipelineGuard(limits impl.Limits) *impl.PipelineOrderGuard {
	return impl.NewPipelineOrderGuard(limits)
}

func mustOpenPipeline(t *testing.T, g *impl.PipelineOrderGuard, conn string) {
	t.Helper()
	if err := g.Open(conn); err != nil {
		t.Fatalf("Open(%s) failed: %v", conn, err)
	}
}

func mustRegisterPipeline(t *testing.T, g *impl.PipelineOrderGuard, conn string, spec impl.RequestSpec) impl.RequestInfo {
	t.Helper()
	info, err := g.RegisterRequest(conn, spec)
	if err != nil {
		t.Fatalf("RegisterRequest(%s, seq=%d) failed: %v", conn, spec.Seq, err)
	}
	return info
}

func mustReadyPipeline(t *testing.T, g *impl.PipelineOrderGuard, conn string, seq, status int) int {
	t.Helper()
	inFlight, err := g.ReadyResponse(conn, impl.ResponseSpec{Seq: seq, Status: status, Body: "payload"})
	if err != nil {
		t.Fatalf("ReadyResponse(%s, seq=%d) failed: %v", conn, seq, err)
	}
	return inFlight
}

func TestOpenValidatesAndRejectsDuplicate(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})

	if err := g.Open("  "); !errors.Is(err, impl.ErrInvalidConnection) {
		t.Fatalf("blank connection error = %v, want ErrInvalidConnection", err)
	}
	mustOpenPipeline(t, g, pipelineConn)
	if err := g.Open(pipelineConn); !errors.Is(err, impl.ErrConnectionExists) {
		t.Fatalf("duplicate open error = %v, want ErrConnectionExists", err)
	}
	stats, ok := g.Connection(pipelineConn)
	if !ok || stats.State != impl.ConnIdle || stats.InFlight != 0 {
		t.Fatalf("connection view = %+v ok=%v, want idle", stats, ok)
	}
}

func TestRegisterValidatesConnectionAndSpec(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)

	if _, err := g.RegisterRequest("  ", impl.RequestSpec{Seq: 1, Method: "GET", Path: "/a"}); !errors.Is(err, impl.ErrInvalidConnection) {
		t.Fatalf("blank connection register error = %v, want ErrInvalidConnection", err)
	}
	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 1, Method: " ", Path: "/a"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank method error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 0, Method: "GET", Path: "/a"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero sequence error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/a", HeaderBytes: -1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative header error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/a"}); !errors.Is(err, impl.ErrSequenceOutOfOrder) {
		t.Fatalf("skipped sequence error = %v, want ErrSequenceOutOfOrder", err)
	}
	info := mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/a", BodyBytes: 3})
	if info.State != impl.ReqQueued || info.BodyBytes != 3 || info.BodyRead != 0 {
		t.Fatalf("registered request = %+v, want queued with body 3", info)
	}
	if _, err := g.RegisterRequest("missing-conn", impl.RequestSpec{Seq: 1, Method: "GET", Path: "/a"}); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("unknown connection error = %v, want ErrConnectionNotFound", err)
	}
}

func TestRegisterHeaderLimitEnforced(t *testing.T) {
	g := newPipelineGuard(impl.Limits{MaxHeaderBytes: 64})
	mustOpenPipeline(t, g, pipelineConn)

	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/big", HeaderBytes: 65}); !errors.Is(err, impl.ErrHeaderTooLarge) {
		t.Fatalf("oversized header error = %v, want ErrHeaderTooLarge", err)
	}
	if _, ok := g.Request(pipelineConn, 1); ok {
		t.Fatal("oversized request was registered")
	}
	info := mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/ok", HeaderBytes: 64})
	if info.HeaderBytes != 64 || info.State != impl.ReqQueued {
		t.Fatalf("boundary request = %+v, want queued at header limit", info)
	}
}

func TestRegisterPipelineLimitKeepsQueued(t *testing.T) {
	g := newPipelineGuard(impl.Limits{MaxInFlight: 2})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"})

	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 3, Method: "GET", Path: "/three"}); !errors.Is(err, impl.ErrPipelineLimit) {
		t.Fatalf("over-limit register error = %v, want ErrPipelineLimit", err)
	}
	if inFlight, err := g.InFlight(pipelineConn); err != nil || inFlight != 2 {
		t.Fatalf("InFlight = %d err=%v, want 2", inFlight, err)
	}
	if _, ok := g.Request(pipelineConn, 1); !ok {
		t.Fatal("first queued request disappeared after limit rejection")
	}
	mustReadyPipeline(t, g, pipelineConn, 1, 200)
	if out, err := g.WriteResponse(pipelineConn); err != nil || out.Written != 1 {
		t.Fatalf("WriteResponse = %+v err=%v, want one written", out, err)
	}
	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 3, Method: "GET", Path: "/three"}); err != nil {
		t.Fatalf("register after freeing a seat failed: %v", err)
	}
}

func TestRegisterSequenceMustBeConsecutive(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})

	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 3, Method: "GET", Path: "/three"}); !errors.Is(err, impl.ErrSequenceOutOfOrder) {
		t.Fatalf("gap register error = %v, want ErrSequenceOutOfOrder", err)
	}
	second := mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"})
	if second.Seq != 2 || second.State != impl.ReqQueued {
		t.Fatalf("second request = %+v, want seq 2 queued", second)
	}
	if inFlight, err := g.InFlight(pipelineConn); err != nil || inFlight != 2 {
		t.Fatalf("InFlight = %d err=%v, want 2", inFlight, err)
	}
}

func TestReadyResponseRequiresQueuedRequest(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})

	if _, err := g.ReadyResponse(pipelineConn, impl.ResponseSpec{Seq: 2, Status: 200}); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("unknown request response error = %v, want ErrRequestNotFound", err)
	}
	if _, err := g.ReadyResponse(pipelineConn, impl.ResponseSpec{Seq: 1, Status: 99}); !errors.Is(err, impl.ErrInvalidResponse) {
		t.Fatalf("bad status error = %v, want ErrInvalidResponse", err)
	}
	inFlight := mustReadyPipeline(t, g, pipelineConn, 1, 200)
	if inFlight != 1 {
		t.Fatalf("ready response in-flight = %d, want 1", inFlight)
	}
	info, ok := g.Request(pipelineConn, 1)
	if !ok || info.State != impl.ReqResponded {
		t.Fatalf("request after ready = %+v ok=%v, want responded", info, ok)
	}
}

func TestReadyResponseRejectsDuplicate(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})
	mustReadyPipeline(t, g, pipelineConn, 1, 200)

	if _, err := g.ReadyResponse(pipelineConn, impl.ResponseSpec{Seq: 1, Status: 201}); !errors.Is(err, impl.ErrResponseAlreadyReady) {
		t.Fatalf("duplicate response error = %v, want ErrResponseAlreadyReady", err)
	}
}

func TestWriteResponseRespectsOrder(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"})
	mustReadyPipeline(t, g, pipelineConn, 2, 200)

	blocked, err := g.WriteResponse(pipelineConn)
	if err != nil {
		t.Fatalf("WriteResponse on blocked head failed: %v", err)
	}
	if blocked.Written != 0 || len(blocked.Seqs) != 0 || blocked.Remaining != 2 {
		t.Fatalf("blocked write = %+v, want nothing written and 2 remaining", blocked)
	}
	mustReadyPipeline(t, g, pipelineConn, 1, 201)
	out, err := g.WriteResponse(pipelineConn)
	if err != nil {
		t.Fatalf("WriteResponse failed: %v", err)
	}
	if out.Written != 2 || out.Remaining != 0 {
		t.Fatalf("drain outcome = %+v, want 2 written", out)
	}
	if len(out.Seqs) != 2 || out.Seqs[0] != 1 || out.Seqs[1] != 2 {
		t.Fatalf("written order = %v, want [1 2]", out.Seqs)
	}
}

func TestWriteResponseReportsRemaining(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"})
	mustReadyPipeline(t, g, pipelineConn, 1, 200)

	out, err := g.WriteResponse(pipelineConn)
	if err != nil {
		t.Fatalf("WriteResponse failed: %v", err)
	}
	if out.Written != 1 || out.Remaining != 1 || len(out.Seqs) != 1 || out.Seqs[0] != 1 {
		t.Fatalf("partial write = %+v, want only seq 1 written with 1 remaining", out)
	}
	first, ok := g.Request(pipelineConn, 1)
	if !ok || first.State != impl.ReqWritten {
		t.Fatalf("first request = %+v ok=%v, want written", first, ok)
	}
	second, ok := g.Request(pipelineConn, 2)
	if !ok || second.State != impl.ReqQueued {
		t.Fatalf("second request = %+v ok=%v, want queued", second, ok)
	}
	if inFlight, err := g.InFlight(pipelineConn); err != nil || inFlight != 1 {
		t.Fatalf("InFlight = %d err=%v, want 1", inFlight, err)
	}
}

func TestReadBodyConsumesDeclaredLength(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "POST", Path: "/upload", BodyBytes: 10})

	if n, err := g.ReadBody(pipelineConn, 1, 4); err != nil || n != 4 {
		t.Fatalf("first ReadBody = %d err=%v, want 4", n, err)
	}
	if n, err := g.ReadBody(pipelineConn, 1, 6); err != nil || n != 10 {
		t.Fatalf("second ReadBody = %d err=%v, want 10", n, err)
	}
	if _, err := g.ReadBody(pipelineConn, 1, 1); !errors.Is(err, impl.ErrBodyOverrun) {
		t.Fatalf("overrun error = %v, want ErrBodyOverrun", err)
	}
	info, ok := g.Request(pipelineConn, 1)
	if !ok || info.BodyRead != 10 {
		t.Fatalf("request after body reads = %+v ok=%v, want BodyRead 10", info, ok)
	}
	if _, err := g.ReadBody(pipelineConn, 99, 1); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("unknown read error = %v, want ErrRequestNotFound", err)
	}
	if _, err := g.ReadBody(pipelineConn, 1, -1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative read error = %v, want ErrInvalidRequest", err)
	}
}

func TestHalfCloseRejectsNewRequests(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})

	if err := g.HalfClose(pipelineConn); err != nil {
		t.Fatalf("HalfClose failed: %v", err)
	}
	state, ok := g.Connection(pipelineConn)
	if !ok || state.State != impl.ConnHalfClosed || state.InFlight != 1 {
		t.Fatalf("half-closed connection = %+v ok=%v, want half_closed with one in-flight", state, ok)
	}
	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"}); !errors.Is(err, impl.ErrConnectionHalfClosed) {
		t.Fatalf("register after half-close error = %v, want ErrConnectionHalfClosed", err)
	}
}

func TestCloseDropsUnwrittenRequests(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"})
	mustReadyPipeline(t, g, pipelineConn, 1, 200)

	out, err := g.Close(pipelineConn)
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if out.Dropped != 2 || out.Written != 0 {
		t.Fatalf("close outcome = %+v, want 2 dropped 0 written", out)
	}
	first, ok := g.Request(pipelineConn, 1)
	if !ok || first.State != impl.ReqDropped {
		t.Fatalf("first request after close = %+v ok=%v, want dropped", first, ok)
	}
	second, ok := g.Request(pipelineConn, 2)
	if !ok || second.State != impl.ReqDropped {
		t.Fatalf("second request after close = %+v ok=%v, want dropped", second, ok)
	}
}

func TestClosedConnectionRejectsRegistration(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	if _, err := g.Close(pipelineConn); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	if _, err := g.RegisterRequest(pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"}); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("register on closed error = %v, want ErrConnectionClosed", err)
	}
	if _, err := g.ReadyResponse(pipelineConn, impl.ResponseSpec{Seq: 1, Status: 200}); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("ready on closed error = %v, want ErrConnectionClosed", err)
	}
	if _, err := g.ReadBody(pipelineConn, 1, 1); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("read on closed error = %v, want ErrConnectionClosed", err)
	}
	state, ok := g.Connection(pipelineConn)
	if !ok || state.State != impl.ConnClosed {
		t.Fatalf("closed connection = %+v ok=%v", state, ok)
	}
}

func TestSnapshotRestoreKeepsOrderAndStates(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	mustOpenPipeline(t, g, pipelineConn)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "POST", Path: "/one", BodyBytes: 5})
	if n, err := g.ReadBody(pipelineConn, 1, 5); err != nil || n != 5 {
		t.Fatalf("ReadBody = %d err=%v, want 5", n, err)
	}
	mustReadyPipeline(t, g, pipelineConn, 1, 200)
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"})

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newPipelineGuard(impl.Limits{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	first, ok := restored.Request(pipelineConn, 1)
	if !ok || first.State != impl.ReqResponded || first.BodyRead != 5 {
		t.Fatalf("restored first request = %+v ok=%v", first, ok)
	}
	second, ok := restored.Request(pipelineConn, 2)
	if !ok || second.State != impl.ReqQueued {
		t.Fatalf("restored second request = %+v ok=%v", second, ok)
	}
	if inFlight, err := restored.InFlight(pipelineConn); err != nil || inFlight != 2 {
		t.Fatalf("restored InFlight = %d err=%v, want 2", inFlight, err)
	}
	out, err := restored.WriteResponse(pipelineConn)
	if err != nil {
		t.Fatalf("restored WriteResponse failed: %v", err)
	}
	if out.Written != 1 || len(out.Seqs) != 1 || out.Seqs[0] != 1 {
		t.Fatalf("restored drain = %+v, want only seq 1", out)
	}
	mustReadyPipeline(t, restored, pipelineConn, 2, 200)
	out, err = restored.WriteResponse(pipelineConn)
	if err != nil || out.Written != 1 || len(out.Seqs) != 1 || out.Seqs[0] != 2 {
		t.Fatalf("restored second drain = %+v err=%v, want only seq 2", out, err)
	}
}

func TestStatsCountsConnectionsAndRequests(t *testing.T) {
	g := newPipelineGuard(impl.Limits{})
	other := "10.33.4.6:52002"
	mustOpenPipeline(t, g, pipelineConn)
	mustOpenPipeline(t, g, other)

	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/one"})
	mustReadyPipeline(t, g, pipelineConn, 1, 200)
	if out, err := g.WriteResponse(pipelineConn); err != nil || out.Written != 1 {
		t.Fatalf("WriteResponse = %+v err=%v", out, err)
	}
	mustRegisterPipeline(t, g, pipelineConn, impl.RequestSpec{Seq: 2, Method: "GET", Path: "/two"})
	mustRegisterPipeline(t, g, other, impl.RequestSpec{Seq: 1, Method: "GET", Path: "/three"})
	if err := g.HalfClose(other); err != nil {
		t.Fatalf("HalfClose(other) failed: %v", err)
	}

	stats := g.Stats()
	if stats.Connections != 2 || stats.Open != 1 || stats.HalfClosed != 1 || stats.Closed != 0 {
		t.Fatalf("connection counters = %+v", stats)
	}
	if stats.Requests != 3 || stats.Queued != 2 || stats.Ready != 0 || stats.Written != 1 || stats.InFlight != 2 {
		t.Fatalf("request counters = %+v", stats)
	}
}
