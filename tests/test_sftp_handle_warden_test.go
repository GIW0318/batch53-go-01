package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-net-03"
)

func sftpBaseConfig() impl.SessionConfig {
	return impl.SessionConfig{
		MaxHandles:       4,
		MaxInFlight:      8,
		WindowBytes:      256,
		MaxReadLength:    64,
		MaxWriteLength:   64,
		MaxSnapshotBytes: 1 << 20,
	}
}

func openSftpSession(t *testing.T, w *impl.SftpHandleWarden, sessionID string) impl.SessionInfo {
	t.Helper()
	info, err := w.OpenSession(sessionID)
	if err != nil {
		t.Fatalf("OpenSession(%q) failed: %v", sessionID, err)
	}
	return info
}

func openSftpHandle(t *testing.T, w *impl.SftpHandleWarden, sessionID, path string, flags impl.HandleFlags) impl.HandleInfo {
	t.Helper()
	info, err := w.OpenHandle(sessionID, path, flags)
	if err != nil {
		t.Fatalf("OpenHandle(%q,%q) failed: %v", sessionID, path, err)
	}
	return info
}

func readWriteFlags() impl.HandleFlags {
	return impl.HandleFlags{Read: true, Write: true}
}

func TestOpenSessionValidation(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())

	if _, err := w.OpenSession("  "); !errors.Is(err, impl.ErrInvalidSession) {
		t.Fatalf("blank session error = %v, want ErrInvalidSession", err)
	}
	info := openSftpSession(t, w, "sess-a")
	if info.ID != "sess-a" || info.State != impl.SessionEstablished || info.Handles != 0 {
		t.Fatalf("opened session = %+v", info)
	}
	if _, err := w.OpenSession("sess-a"); !errors.Is(err, impl.ErrSessionExists) {
		t.Fatalf("duplicate session error = %v, want ErrSessionExists", err)
	}
	if _, err := w.Window("sess-missing"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("window on missing session error = %v, want ErrSessionClosed", err)
	}
}

func TestOpenHandleRequiresFlags(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")

	if _, err := w.OpenHandle("sess-a", "in.txt", impl.HandleFlags{}); !errors.Is(err, impl.ErrInvalidFlags) {
		t.Fatalf("empty flags error = %v, want ErrInvalidFlags", err)
	}
	info := openSftpHandle(t, w, "sess-a", "in.txt", impl.HandleFlags{Read: true})
	if info.Path != "in.txt" || info.State != impl.HandleOpen || !info.Flags.Read || info.Flags.Write {
		t.Fatalf("read handle = %+v", info)
	}
	if _, err := w.OpenHandle("sess-missing", "x", impl.HandleFlags{Read: true}); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("handle on missing session error = %v, want ErrSessionClosed", err)
	}
}

func TestHandleLimitEnforced(t *testing.T) {
	cfg := sftpBaseConfig()
	cfg.MaxHandles = 2
	w := impl.NewSftpHandleWarden(cfg)
	openSftpSession(t, w, "sess-a")

	openSftpHandle(t, w, "sess-a", "a", readWriteFlags())
	openSftpHandle(t, w, "sess-a", "b", readWriteFlags())
	if _, err := w.OpenHandle("sess-a", "c", readWriteFlags()); !errors.Is(err, impl.ErrHandleLimit) {
		t.Fatalf("over-limit handle error = %v, want ErrHandleLimit", err)
	}
}

func TestWriteThenReadOffsets(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	written, err := w.WriteAt("sess-a", h.ID, 0, []byte("hello"))
	if err != nil {
		t.Fatalf("WriteAt failed: %v", err)
	}
	if written.Written != 5 || written.Offset != 0 || written.Queued {
		t.Fatalf("write result = %+v", written)
	}

	part, err := w.ReadAt("sess-a", h.ID, 1, 3)
	if err != nil {
		t.Fatalf("ReadAt(1,3) failed: %v", err)
	}
	if string(part.Data) != "ell" || part.Offset != 1 || part.Truncated || part.Queued {
		t.Fatalf("partial read = %+v (%q)", part, string(part.Data))
	}

	tail, err := w.ReadAt("sess-a", h.ID, 1, 10)
	if err != nil {
		t.Fatalf("ReadAt(1,10) failed: %v", err)
	}
	if string(tail.Data) != "ello" || !tail.Truncated {
		t.Fatalf("tail read = %+v (%q), want ello truncated", tail, string(tail.Data))
	}
}

func TestWriteBeyondEOFRejected(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("hello")); err != nil {
		t.Fatalf("initial WriteAt failed: %v", err)
	}
	if _, err := w.WriteAt("sess-a", h.ID, 6, []byte("!")); !errors.Is(err, impl.ErrOffsetBeyondEOF) {
		t.Fatalf("gap write error = %v, want ErrOffsetBeyondEOF", err)
	}
	info, ok := w.HandleInfo("sess-a", h.ID)
	if !ok || info.Size != 5 {
		t.Fatalf("size after rejected gap write = %+v/%v, want 5", info, ok)
	}

	appended, err := w.WriteAt("sess-a", h.ID, 5, []byte("!"))
	if err != nil {
		t.Fatalf("append WriteAt failed: %v", err)
	}
	if appended.Written != 1 {
		t.Fatalf("append written = %d, want 1", appended.Written)
	}
	all, err := w.ReadAt("sess-a", h.ID, 0, 6)
	if err != nil {
		t.Fatalf("ReadAt(0,6) failed: %v", err)
	}
	if string(all.Data) != "hello!" {
		t.Fatalf("content after append = %q, want hello!", string(all.Data))
	}
}

func TestReadBeyondEOFRejected(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("abc")); err != nil {
		t.Fatalf("WriteAt failed: %v", err)
	}
	if _, err := w.ReadAt("sess-a", h.ID, 3, 1); !errors.Is(err, impl.ErrOffsetBeyondEOF) {
		t.Fatalf("read at EOF error = %v, want ErrOffsetBeyondEOF", err)
	}
	res, err := w.ReadAt("sess-a", h.ID, 2, 5)
	if err != nil {
		t.Fatalf("read past tail failed: %v", err)
	}
	if string(res.Data) != "c" || !res.Truncated {
		t.Fatalf("read past tail = %+v (%q), want c truncated", res, string(res.Data))
	}
}

func TestLengthAndOffsetValidation(t *testing.T) {
	cfg := sftpBaseConfig()
	cfg.MaxReadLength = 4
	cfg.MaxWriteLength = 3
	w := impl.NewSftpHandleWarden(cfg)
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("abcd")); !errors.Is(err, impl.ErrLengthLimit) {
		t.Fatalf("oversized write error = %v, want ErrLengthLimit", err)
	}
	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("abc")); err != nil {
		t.Fatalf("at-limit write failed: %v", err)
	}
	if _, err := w.ReadAt("sess-a", h.ID, 0, 5); !errors.Is(err, impl.ErrLengthLimit) {
		t.Fatalf("oversized read error = %v, want ErrLengthLimit", err)
	}
	if _, err := w.ReadAt("sess-a", h.ID, 0, 0); !errors.Is(err, impl.ErrInvalidLength) {
		t.Fatalf("zero-length read error = %v, want ErrInvalidLength", err)
	}
	if _, err := w.ReadAt("sess-a", h.ID, -1, 1); !errors.Is(err, impl.ErrInvalidOffset) {
		t.Fatalf("negative read offset error = %v, want ErrInvalidOffset", err)
	}
	if _, err := w.WriteAt("sess-a", h.ID, -1, []byte("x")); !errors.Is(err, impl.ErrInvalidOffset) {
		t.Fatalf("negative write offset error = %v, want ErrInvalidOffset", err)
	}
}

func TestAccessModeEnforced(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")
	reader := openSftpHandle(t, w, "sess-a", "read.bin", impl.HandleFlags{Read: true})
	writer := openSftpHandle(t, w, "sess-a", "write.bin", impl.HandleFlags{Write: true})

	if _, err := w.WriteAt("sess-a", reader.ID, 0, []byte("x")); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("write on read-only handle error = %v, want ErrAccessDenied", err)
	}
	if _, err := w.ReadAt("sess-a", writer.ID, 0, 1); !errors.Is(err, impl.ErrAccessDenied) {
		t.Fatalf("read on write-only handle error = %v, want ErrAccessDenied", err)
	}
}

func TestClosedHandleRejectsOps(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if err := w.CloseHandle("sess-a", h.ID); err != nil {
		t.Fatalf("CloseHandle failed: %v", err)
	}
	if _, err := w.ReadAt("sess-a", h.ID, 0, 1); !errors.Is(err, impl.ErrHandleClosed) {
		t.Fatalf("read on closed handle error = %v, want ErrHandleClosed", err)
	}
	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("x")); !errors.Is(err, impl.ErrHandleClosed) {
		t.Fatalf("write on closed handle error = %v, want ErrHandleClosed", err)
	}
	if err := w.CloseHandle("sess-a", h.ID); !errors.Is(err, impl.ErrHandleClosed) {
		t.Fatalf("double handle close error = %v, want ErrHandleClosed", err)
	}
}

func TestWindowQueuesAndAckDrains(t *testing.T) {
	cfg := sftpBaseConfig()
	cfg.WindowBytes = 8
	cfg.MaxInFlight = 8
	w := impl.NewSftpHandleWarden(cfg)
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("12345678")); err != nil {
		t.Fatalf("first WriteAt failed: %v", err)
	}
	state, err := w.Window("sess-a")
	if err != nil {
		t.Fatalf("Window failed: %v", err)
	}
	if state.Capacity != 8 || state.Outstanding != 8 || state.Count != 1 || state.Queued != 0 {
		t.Fatalf("window after first write = %+v", state)
	}

	queued, err := w.WriteAt("sess-a", h.ID, 8, []byte("ABCDEFGH"))
	if err != nil {
		t.Fatalf("second WriteAt failed: %v", err)
	}
	if !queued.Queued {
		t.Fatalf("second write = %+v, want queued", queued)
	}
	if got := w.PendingRequests("sess-a"); got != 1 {
		t.Fatalf("pending after second write = %d, want 1", got)
	}
	info, _ := w.HandleInfo("sess-a", h.ID)
	if info.Size != 8 {
		t.Fatalf("size before release = %d, want 8", info.Size)
	}

	released, err := w.AckRequests("sess-a", 1)
	if err != nil {
		t.Fatalf("AckRequests failed: %v", err)
	}
	if released.Outstanding != 8 || released.Count != 1 || released.Queued != 0 {
		t.Fatalf("window after release = %+v, want drained request outstanding", released)
	}
	done := w.PollCompletions("sess-a")
	if len(done) != 1 {
		t.Fatalf("completion count = %d, want 1", len(done))
	}
	if done[0].Kind != impl.CompletionWrite || done[0].Offset != 8 || done[0].Written != 8 {
		t.Fatalf("completion = %+v", done[0])
	}
	info, _ = w.HandleInfo("sess-a", h.ID)
	if info.Size != 16 {
		t.Fatalf("size after release = %d, want 16", info.Size)
	}

	if _, err := w.AckRequests("sess-a", 1); err != nil {
		t.Fatalf("second AckRequests failed: %v", err)
	}
	res, err := w.ReadAt("sess-a", h.ID, 8, 8)
	if err != nil {
		t.Fatalf("read after release failed: %v", err)
	}
	if string(res.Data) != "ABCDEFGH" {
		t.Fatalf("released content = %q, want ABCDEFGH", string(res.Data))
	}
}

func TestRequestLargerThanWindowRejected(t *testing.T) {
	cfg := sftpBaseConfig()
	cfg.WindowBytes = 8
	w := impl.NewSftpHandleWarden(cfg)
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("123456789012")); !errors.Is(err, impl.ErrWindowTooLarge) {
		t.Fatalf("oversized window request error = %v, want ErrWindowTooLarge", err)
	}
	info, _ := w.HandleInfo("sess-a", h.ID)
	if info.Size != 0 {
		t.Fatalf("size after rejected request = %d, want 0", info.Size)
	}
}

func TestInFlightLimitEnforced(t *testing.T) {
	cfg := sftpBaseConfig()
	cfg.MaxInFlight = 1
	w := impl.NewSftpHandleWarden(cfg)
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("abcd")); err != nil {
		t.Fatalf("first WriteAt failed: %v", err)
	}
	if _, err := w.WriteAt("sess-a", h.ID, 4, []byte("efgh")); !errors.Is(err, impl.ErrInFlightLimit) {
		t.Fatalf("over-limit request error = %v, want ErrInFlightLimit", err)
	}
	if got := w.PendingRequests("sess-a"); got != 0 {
		t.Fatalf("pending after in-flight rejection = %d, want 0", got)
	}
	if _, err := w.AckRequests("sess-a", 1); err != nil {
		t.Fatalf("AckRequests failed: %v", err)
	}
	if _, err := w.WriteAt("sess-a", h.ID, 4, []byte("efgh")); err != nil {
		t.Fatalf("write after ack failed: %v", err)
	}
}

func TestCloseSessionRejectsOps(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if err := w.CloseSession("sess-a", "peer disconnected"); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	if _, err := w.ReadAt("sess-a", h.ID, 0, 1); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("read after session close error = %v, want ErrSessionClosed", err)
	}
	if _, err := w.OpenHandle("sess-a", "next.bin", readWriteFlags()); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("open after session close error = %v, want ErrSessionClosed", err)
	}
	if err := w.CloseSession("sess-a", "again"); !errors.Is(err, impl.ErrSessionClosed) {
		t.Fatalf("double session close error = %v, want ErrSessionClosed", err)
	}
}

func TestSnapshotRestoreKeepsHandlesAndWindow(t *testing.T) {
	w := impl.NewSftpHandleWarden(sftpBaseConfig())
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())

	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("payload")); err != nil {
		t.Fatalf("WriteAt failed: %v", err)
	}
	if _, err := w.ReadAt("sess-a", h.ID, 0, 4); err != nil {
		t.Fatalf("ReadAt failed: %v", err)
	}
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSftpHandleWarden(sftpBaseConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	info, ok := restored.HandleInfo("sess-a", h.ID)
	if !ok || info.Size != 7 || info.State != impl.HandleOpen {
		t.Fatalf("restored handle = %+v/%v", info, ok)
	}
	state, err := restored.Window("sess-a")
	if err != nil {
		t.Fatalf("restored Window failed: %v", err)
	}
	if state.Outstanding != 11 || state.Count != 2 {
		t.Fatalf("restored window = %+v, want outstanding 11 count 2", state)
	}
	res, err := restored.ReadAt("sess-a", h.ID, 0, 7)
	if err != nil {
		t.Fatalf("restored ReadAt failed: %v", err)
	}
	if string(res.Data) != "payload" {
		t.Fatalf("restored content = %q, want payload", string(res.Data))
	}
}

func TestConcurrentReadsReturnConsistentData(t *testing.T) {
	cfg := sftpBaseConfig()
	cfg.MaxInFlight = 16
	cfg.WindowBytes = 1024
	w := impl.NewSftpHandleWarden(cfg)
	openSftpSession(t, w, "sess-a")
	h := openSftpHandle(t, w, "sess-a", "data.bin", readWriteFlags())
	if _, err := w.WriteAt("sess-a", h.ID, 0, []byte("hello")); err != nil {
		t.Fatalf("seed WriteAt failed: %v", err)
	}

	const workers = 12
	results := make(chan string, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := w.ReadAt("sess-a", h.ID, 0, 5)
			if err != nil {
				errs <- err
				return
			}
			results <- string(res.Data)
		}()
	}
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent read failed: %v", err)
	}
	seen := 0
	for got := range results {
		seen++
		if got != "hello" {
			t.Fatalf("concurrent read data = %q, want hello", got)
		}
	}
	if seen != workers {
		t.Fatalf("successful concurrent reads = %d, want %d", seen, workers)
	}
}
