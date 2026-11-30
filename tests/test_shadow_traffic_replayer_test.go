package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-sre2-02"
)

func replayConfig() impl.ReplayConfig {
	return impl.ReplayConfig{
		SampleEvery:        2,
		MaxSessionRequests: 8,
		MaxReportEntries:   8,
		MaxInFlight:        4,
	}
}

func getRequest(id string) impl.RecordedRequest {
	return impl.RecordedRequest{
		ID:       id,
		Method:   "GET",
		Path:     "/api/" + id,
		Expected: impl.ShadowResponse{Status: 200, Body: "ok"},
	}
}

func startReplaySession(t *testing.T, r *impl.ShadowTrafficReplayer, id string) impl.SessionState {
	t.Helper()
	state, err := r.StartSession(id, impl.TargetSpec{Name: "shadow", Endpoint: "http://shadow.local"})
	if err != nil {
		t.Fatalf("StartSession(%s) failed: %v", id, err)
	}
	return state
}

func mustRecord(t *testing.T, r *impl.ShadowTrafficReplayer, req impl.RecordedRequest) bool {
	t.Helper()
	kept, err := r.Record(req)
	if err != nil {
		t.Fatalf("Record(%s) failed: %v", req.ID, err)
	}
	return kept
}

func mustDispatch(t *testing.T, r *impl.ShadowTrafficReplayer, sessionID, requestID string) impl.ReportEntry {
	t.Helper()
	entry, err := r.Dispatch(sessionID, requestID)
	if err != nil {
		t.Fatalf("Dispatch(%s,%s) failed: %v", sessionID, requestID, err)
	}
	return entry
}

func TestRecordSamplesAtFixedRatio(t *testing.T) {
	r := impl.NewShadowTrafficReplayer(replayConfig())

	wants := []bool{true, false, true, false, true}
	for i, want := range wants {
		req := getRequest("r" + string(rune('1'+i)))
		kept := mustRecord(t, r, req)
		if kept != want {
			t.Fatalf("record %d kept = %v, want %v", i+1, kept, want)
		}
	}
	stats := r.Stats()
	if stats.Recorded != 5 || stats.Sampled != 3 {
		t.Fatalf("stats = %+v, want 5 recorded and 3 sampled", stats)
	}
}

func TestRecordDuplicateKeepsSamplingDecision(t *testing.T) {
	r := impl.NewShadowTrafficReplayer(replayConfig())

	if kept := mustRecord(t, r, getRequest("r1")); !kept {
		t.Fatalf("first record not sampled")
	}
	if kept := mustRecord(t, r, getRequest("r1")); !kept {
		t.Fatalf("duplicate record changed sampling decision")
	}
	stats := r.Stats()
	if stats.Recorded != 1 || stats.Sampled != 1 {
		t.Fatalf("stats = %+v, want one recorded and one sampled", stats)
	}
}

func TestStartSessionValidatesArguments(t *testing.T) {
	r := impl.NewShadowTrafficReplayer(replayConfig())

	state := startReplaySession(t, r, "s1")
	if state.State != "running" || state.Target.Name != "shadow" {
		t.Fatalf("session state = %+v, want running against shadow", state)
	}
	if _, err := r.StartSession(" ", impl.TargetSpec{Name: "shadow"}); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank session id error = %v, want ErrInvalidSession", err)
	}
	if _, err := r.StartSession("s2", impl.TargetSpec{}); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank target error = %v, want ErrInvalidSession", err)
	}
}

func TestDispatchRejectsWriteMethod(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	r := impl.NewShadowTrafficReplayer(cfg)

	req := getRequest("w1")
	req.Method = "POST"
	if kept := mustRecord(t, r, req); !kept {
		t.Fatalf("write request not recorded")
	}
	startReplaySession(t, r, "s1")

	if _, err := r.Dispatch("s1", "w1"); !errors.Is(err, impl.ErrWriteMethod) {
		t.Fatalf("Dispatch write error = %v, want ErrWriteMethod", err)
	}
	state, err := r.Status("s1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.SkippedWrite != 1 || state.Dispatched != 0 {
		t.Fatalf("state = %+v, want one skipped write and no dispatch", state)
	}
}

func TestDispatchUnknownRequestRejected(t *testing.T) {
	r := impl.NewShadowTrafficReplayer(replayConfig())
	startReplaySession(t, r, "s1")

	if _, err := r.Dispatch("s1", "ghost"); !errors.Is(err, impl.ErrRequestNotFound) {
		t.Fatalf("Dispatch unknown error = %v, want ErrRequestNotFound", err)
	}
}

func TestDispatchSameRequestOnlyOnce(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	r := impl.NewShadowTrafficReplayer(cfg)
	mustRecord(t, r, getRequest("r1"))
	startReplaySession(t, r, "s1")

	mustDispatch(t, r, "s1", "r1")
	if _, err := r.Dispatch("s1", "r1"); !errors.Is(err, impl.ErrAlreadyDispatched) {
		t.Fatalf("second dispatch error = %v, want ErrAlreadyDispatched", err)
	}
	state, err := r.Status("s1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Dispatched != 1 || state.InFlight != 1 {
		t.Fatalf("state = %+v, want one dispatched and one in flight", state)
	}
}

func TestCompareMatchingResponseHasNoDiff(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	r := impl.NewShadowTrafficReplayer(cfg)
	mustRecord(t, r, getRequest("r1"))
	startReplaySession(t, r, "s1")
	mustDispatch(t, r, "s1", "r1")

	diff, err := r.Compare("s1", "r1", impl.ShadowResponse{Status: 200, Body: "ok"})
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if diff.Different || len(diff.Fields) != 0 {
		t.Fatalf("diff = %+v, want no difference", diff)
	}
	state, err := r.Status("s1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Compared != 1 || state.Differences != 0 || state.InFlight != 0 {
		t.Fatalf("state = %+v, want one compared without differences", state)
	}
}

func TestCompareMismatchListsChangedFields(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	r := impl.NewShadowTrafficReplayer(cfg)
	req := getRequest("r1")
	req.Expected = impl.ShadowResponse{Status: 200, Body: "v1"}
	if kept := mustRecord(t, r, req); !kept {
		t.Fatalf("request not recorded")
	}
	startReplaySession(t, r, "s1")
	mustDispatch(t, r, "s1", "r1")

	diff, err := r.Compare("s1", "r1", impl.ShadowResponse{Status: 200, Body: "v2"})
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if !diff.Different || len(diff.Fields) != 1 || diff.Fields[0] != "body" {
		t.Fatalf("diff = %+v, want a body change", diff)
	}
}

func TestCompareTwiceRejected(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	r := impl.NewShadowTrafficReplayer(cfg)
	mustRecord(t, r, getRequest("r1"))
	startReplaySession(t, r, "s1")
	mustDispatch(t, r, "s1", "r1")

	if _, err := r.Compare("s1", "r1", impl.ShadowResponse{Status: 200, Body: "ok"}); err != nil {
		t.Fatalf("first Compare failed: %v", err)
	}
	if _, err := r.Compare("s1", "r1", impl.ShadowResponse{Status: 200, Body: "ok"}); !errors.Is(err, impl.ErrAlreadyCompared) {
		t.Fatalf("second Compare error = %v, want ErrAlreadyCompared", err)
	}
}

func TestSessionRequestLimit(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	cfg.MaxSessionRequests = 2
	r := impl.NewShadowTrafficReplayer(cfg)
	for _, id := range []string{"r1", "r2", "r3"} {
		mustRecord(t, r, getRequest(id))
	}
	startReplaySession(t, r, "s1")
	mustDispatch(t, r, "s1", "r1")
	mustDispatch(t, r, "s1", "r2")

	if _, err := r.Dispatch("s1", "r3"); !errors.Is(err, impl.ErrSessionLimit) {
		t.Fatalf("third dispatch error = %v, want ErrSessionLimit", err)
	}
}

func TestConcurrentDispatchSingleWinner(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	r := impl.NewShadowTrafficReplayer(cfg)
	mustRecord(t, r, getRequest("r1"))
	startReplaySession(t, r, "s1")

	var wg sync.WaitGroup
	var mu sync.Mutex
	success, duplicate := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.Dispatch("s1", "r1")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				success++
			case errors.Is(err, impl.ErrAlreadyDispatched):
				duplicate++
			}
		}()
	}
	wg.Wait()
	if success != 1 || duplicate != 7 {
		t.Fatalf("success = %d duplicate = %d, want 1 and 7", success, duplicate)
	}
	state, err := r.Status("s1")
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if state.Dispatched != 1 {
		t.Fatalf("Dispatched = %d, want 1", state.Dispatched)
	}
}

func TestAbortStopsNewDispatchAndKeepsResults(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	r := impl.NewShadowTrafficReplayer(cfg)
	mustRecord(t, r, getRequest("r1"))
	mustRecord(t, r, getRequest("r2"))
	startReplaySession(t, r, "s1")
	mustDispatch(t, r, "s1", "r1")
	if _, err := r.Compare("s1", "r1", impl.ShadowResponse{Status: 200, Body: "different"}); err != nil {
		t.Fatalf("Compare failed: %v", err)
	}

	if _, err := r.Abort("s1", "release window closed"); err != nil {
		t.Fatalf("Abort failed: %v", err)
	}
	if _, err := r.Dispatch("s1", "r2"); !errors.Is(err, impl.ErrSessionAborted) {
		t.Fatalf("dispatch after abort error = %v, want ErrSessionAborted", err)
	}
	report, err := r.Report("s1")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if report.State != "aborted" || report.Compared != 1 || len(report.Entries) != 1 {
		t.Fatalf("report = %+v, want aborted session with one result", report)
	}
	if !report.Entries[0].Different {
		t.Fatalf("entry = %+v, want retained difference", report.Entries[0])
	}
}

func TestReportEntryCap(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 1
	cfg.MaxReportEntries = 2
	r := impl.NewShadowTrafficReplayer(cfg)
	for _, id := range []string{"r1", "r2", "r3"} {
		mustRecord(t, r, getRequest(id))
	}
	startReplaySession(t, r, "s1")
	for _, id := range []string{"r1", "r2", "r3"} {
		mustDispatch(t, r, "s1", id)
	}
	for _, id := range []string{"r1", "r2"} {
		if _, err := r.Compare("s1", id, impl.ShadowResponse{Status: 200, Body: "ok"}); err != nil {
			t.Fatalf("Compare(%s) failed: %v", id, err)
		}
	}
	if _, err := r.Compare("s1", "r3", impl.ShadowResponse{Status: 200, Body: "ok"}); !errors.Is(err, impl.ErrReportFull) {
		t.Fatalf("third compare error = %v, want ErrReportFull", err)
	}
	report, err := r.Report("s1")
	if err != nil {
		t.Fatalf("Report failed: %v", err)
	}
	if len(report.Entries) != 2 {
		t.Fatalf("report entries = %d, want 2", len(report.Entries))
	}
}

func TestSnapshotRestoreKeepsSamplingAndSession(t *testing.T) {
	cfg := replayConfig()
	cfg.SampleEvery = 2
	r := impl.NewShadowTrafficReplayer(cfg)
	for _, id := range []string{"r1", "r2", "r3", "r4"} {
		mustRecord(t, r, getRequest(id))
	}
	startReplaySession(t, r, "s1")
	mustDispatch(t, r, "s1", "r1")
	if _, err := r.Compare("s1", "r1", impl.ShadowResponse{Status: 200, Body: "ok"}); err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	snap, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewShadowTrafficReplayer(cfg)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, err := restored.Status("s1")
	if err != nil {
		t.Fatalf("Status after restore failed: %v", err)
	}
	if state.State != "running" || state.Compared != 1 {
		t.Fatalf("restored state = %+v, want running with one comparison", state)
	}
	if stats := restored.Stats(); stats.Sampled != 2 {
		t.Fatalf("restored sampled = %d, want 2", stats.Sampled)
	}
	if _, err := restored.Dispatch("s1", "r1"); !errors.Is(err, impl.ErrAlreadyDispatched) {
		t.Fatalf("dispatch confirmed request after restore error = %v, want ErrAlreadyDispatched", err)
	}
	if _, err := restored.Dispatch("s1", "r3"); err != nil {
		t.Fatalf("dispatch sampled request after restore failed: %v", err)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	r := impl.NewShadowTrafficReplayer(replayConfig())
	startReplaySession(t, r, "s1")

	if err := r.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore error = %v, want ErrBadSnapshot", err)
	}
	state, err := r.Status("s1")
	if err != nil {
		t.Fatalf("Status after failed restore failed: %v", err)
	}
	if state.State != "running" {
		t.Fatalf("state = %+v, want running after failed restore", state)
	}
}
