package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-net-02"
)

func amqpBaseConfig() impl.WardenConfig {
	return impl.WardenConfig{
		MaxChannels:      2,
		MaxFrameBytes:    64,
		MaxPendingFrames: 4,
		HeartbeatTimeout: 10 * time.Second,
		MaxSnapshotBytes: 1 << 20,
	}
}

func openAmqpConnection(t *testing.T, w *impl.AmqpChannelWarden, connID string) {
	t.Helper()
	if err := w.OpenConnection(connID); err != nil {
		t.Fatalf("OpenConnection(%q) failed: %v", connID, err)
	}
}

func openAmqpChannel(t *testing.T, w *impl.AmqpChannelWarden, connID string, channel uint16) impl.ChannelInfo {
	t.Helper()
	info, err := w.OpenChannel(connID, channel)
	if err != nil {
		t.Fatalf("OpenChannel(%q,%d) failed: %v", connID, channel, err)
	}
	return info
}

func TestOpenConnectionValidation(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())

	if err := w.OpenConnection(" "); !errors.Is(err, impl.ErrInvalidConnection) {
		t.Fatalf("blank connection error = %v, want ErrInvalidConnection", err)
	}
	openAmqpConnection(t, w, "conn-a")
	if err := w.OpenConnection("conn-a"); !errors.Is(err, impl.ErrConnectionExists) {
		t.Fatalf("duplicate connection error = %v, want ErrConnectionExists", err)
	}
	if err := w.CloseConnection("conn-a", "drain"); err != nil {
		t.Fatalf("CloseConnection failed: %v", err)
	}
	openAmqpConnection(t, w, "conn-a")
}

func TestOpenChannelAndDuplicate(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")

	info := openAmqpChannel(t, w, "conn-a", 1)
	if info.Connection != "conn-a" || info.Channel != 1 || info.State != impl.ChannelOpen {
		t.Fatalf("opened channel = %+v", info)
	}
	if info.Credit != 0 || info.Queued != 0 {
		t.Fatalf("fresh channel credit/queued = %d/%d, want 0/0", info.Credit, info.Queued)
	}
	if _, err := w.OpenChannel("conn-a", 1); !errors.Is(err, impl.ErrChannelInUse) {
		t.Fatalf("duplicate channel error = %v, want ErrChannelInUse", err)
	}
	if _, ok := w.ChannelInfo("conn-b", 1); ok {
		t.Fatalf("ChannelInfo for unopened connection reported present")
	}
}

func TestChannelLimitEnforced(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")

	openAmqpChannel(t, w, "conn-a", 1)
	openAmqpChannel(t, w, "conn-a", 2)
	if _, err := w.OpenChannel("conn-a", 3); !errors.Is(err, impl.ErrChannelLimit) {
		t.Fatalf("over-limit channel error = %v, want ErrChannelLimit", err)
	}
	if _, ok := w.ChannelInfo("conn-a", 3); ok {
		t.Fatalf("rejected channel 3 reported present")
	}
}

func TestCloseChannelAllowsReuse(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)

	out, err := w.CloseChannel("conn-a", 1)
	if err != nil {
		t.Fatalf("CloseChannel failed: %v", err)
	}
	if !out.Closed || out.Channel != 1 || out.Queued != 0 {
		t.Fatalf("close outcome = %+v", out)
	}
	info, ok := w.ChannelInfo("conn-a", 1)
	if !ok || info.State != impl.ChannelClosed {
		t.Fatalf("closed channel info = %+v/%v", info, ok)
	}
	if _, err := w.CloseChannel("conn-a", 1); !errors.Is(err, impl.ErrChannelClosed) {
		t.Fatalf("double close error = %v, want ErrChannelClosed", err)
	}

	reopened := openAmqpChannel(t, w, "conn-a", 1)
	if reopened.State != impl.ChannelOpen {
		t.Fatalf("reopened channel state = %q, want open", reopened.State)
	}
	if _, err := w.CloseChannel("conn-a", 5); !errors.Is(err, impl.ErrChannelClosed) {
		t.Fatalf("close unknown channel error = %v, want ErrChannelClosed", err)
	}
}

func TestSendMethodRequiresOpenChannel(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")

	if err := w.SendMethod("conn-a", 1, impl.Method{ClassID: 60, MethodID: 40, Payload: []byte("m")}); !errors.Is(err, impl.ErrChannelClosed) {
		t.Fatalf("method on unopened channel error = %v, want ErrChannelClosed", err)
	}
}

func TestContentPairStaysAdjacent(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)
	openAmqpChannel(t, w, "conn-a", 2)
	if _, err := w.SetFlow("conn-a", 1, 100); err != nil {
		t.Fatalf("SetFlow(1) failed: %v", err)
	}
	if _, err := w.SetFlow("conn-a", 2, 100); err != nil {
		t.Fatalf("SetFlow(2) failed: %v", err)
	}

	if _, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H1"), Body: []byte("B1")}); err != nil {
		t.Fatalf("SendContent(H1) failed: %v", err)
	}
	if err := w.SendMethod("conn-a", 2, impl.Method{ClassID: 60, MethodID: 40, Payload: []byte("M")}); err != nil {
		t.Fatalf("SendMethod failed: %v", err)
	}
	if _, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H2"), Body: []byte("B2")}); err != nil {
		t.Fatalf("SendContent(H2) failed: %v", err)
	}

	frames := w.DrainFrames("conn-a")
	wantKind := []impl.FrameKind{
		impl.FrameContentHeader,
		impl.FrameContentBody,
		impl.FrameMethod,
		impl.FrameContentHeader,
		impl.FrameContentBody,
	}
	wantChannel := []uint16{1, 1, 2, 1, 1}
	wantPayload := []string{"H1", "B1", "M", "H2", "B2"}
	if len(frames) != len(wantKind) {
		t.Fatalf("drained frame count = %d, want %d (%+v)", len(frames), len(wantKind), frames)
	}
	for i, f := range frames {
		if f.Kind != wantKind[i] || f.Channel != wantChannel[i] || string(f.Payload) != wantPayload[i] {
			t.Fatalf("frame %d = %s/%d/%q, want %s/%d/%q", i, f.Kind, f.Channel, string(f.Payload), wantKind[i], wantChannel[i], wantPayload[i])
		}
	}
}

func TestMethodFrameTooLargeRejected(t *testing.T) {
	cfg := amqpBaseConfig()
	cfg.MaxFrameBytes = 4
	w := impl.NewAmqpChannelWarden(cfg)
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)

	if err := w.SendMethod("conn-a", 1, impl.Method{ClassID: 60, MethodID: 40, Payload: []byte("12345")}); !errors.Is(err, impl.ErrFrameTooLarge) {
		t.Fatalf("oversized method error = %v, want ErrFrameTooLarge", err)
	}
	if frames := w.DrainFrames("conn-a"); len(frames) != 0 {
		t.Fatalf("oversized method emitted %d frames", len(frames))
	}
}

func TestContentFrameTooLargeRejected(t *testing.T) {
	cfg := amqpBaseConfig()
	cfg.MaxFrameBytes = 4
	w := impl.NewAmqpChannelWarden(cfg)
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)
	if _, err := w.SetFlow("conn-a", 1, 100); err != nil {
		t.Fatalf("SetFlow failed: %v", err)
	}

	if _, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("12345"), Body: []byte("B")}); !errors.Is(err, impl.ErrFrameTooLarge) {
		t.Fatalf("oversized header error = %v, want ErrFrameTooLarge", err)
	}
	if _, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H"), Body: []byte("12345")}); !errors.Is(err, impl.ErrFrameTooLarge) {
		t.Fatalf("oversized body error = %v, want ErrFrameTooLarge", err)
	}
	if got := w.PendingFrames("conn-a", 1); got != 0 {
		t.Fatalf("pending after oversized content = %d, want 0", got)
	}
}

func TestFlowQueuesContentUntilCredit(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)

	flow, err := w.SetFlow("conn-a", 1, 10)
	if err != nil {
		t.Fatalf("SetFlow failed: %v", err)
	}
	if flow.Credit != 10 || flow.Queued != 0 {
		t.Fatalf("initial flow = %+v, want 10/0", flow)
	}

	first, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H"), Body: []byte("12345678")})
	if err != nil {
		t.Fatalf("first SendContent failed: %v", err)
	}
	if first.Queued || first.Bytes != 8 || first.Credit != 2 {
		t.Fatalf("first send = %+v, want immediate 8 bytes and credit 2", first)
	}

	second, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H"), Body: []byte("ABCDEFGH")})
	if err != nil {
		t.Fatalf("second SendContent failed: %v", err)
	}
	if !second.Queued || second.Bytes != 8 || second.Credit != 2 {
		t.Fatalf("second send = %+v, want queued with credit 2", second)
	}
	if got := w.PendingFrames("conn-a", 1); got != 1 {
		t.Fatalf("pending after second send = %d, want 1", got)
	}
	if frames := w.DrainFrames("conn-a"); len(frames) != 2 {
		t.Fatalf("frames before credit release = %d, want 2", len(frames))
	}

	released, err := w.SetFlow("conn-a", 1, 20)
	if err != nil {
		t.Fatalf("releasing SetFlow failed: %v", err)
	}
	if released.Credit != 12 || released.Queued != 0 {
		t.Fatalf("released flow = %+v, want credit 12 and queue 0", released)
	}
	if got := w.PendingFrames("conn-a", 1); got != 0 {
		t.Fatalf("pending after release = %d, want 0", got)
	}
	frames := w.DrainFrames("conn-a")
	if len(frames) != 2 {
		t.Fatalf("frames after release = %d, want 2", len(frames))
	}
	if string(frames[0].Payload) != "H" || string(frames[1].Payload) != "ABCDEFGH" {
		t.Fatalf("released pair payloads = %q/%q", string(frames[0].Payload), string(frames[1].Payload))
	}
}

func TestPendingLimitRejectsNewContent(t *testing.T) {
	cfg := amqpBaseConfig()
	cfg.MaxPendingFrames = 1
	w := impl.NewAmqpChannelWarden(cfg)
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)
	if _, err := w.SetFlow("conn-a", 1, 0); err != nil {
		t.Fatalf("SetFlow failed: %v", err)
	}

	first, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H"), Body: []byte("B")})
	if err != nil {
		t.Fatalf("first queued send failed: %v", err)
	}
	if !first.Queued {
		t.Fatalf("first send with zero credit = %+v, want queued", first)
	}
	if _, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H"), Body: []byte("C")}); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("over-limit pending error = %v, want ErrPendingLimit", err)
	}
	if got := w.PendingFrames("conn-a", 1); got != 1 {
		t.Fatalf("pending after rejection = %d, want 1", got)
	}
}

func TestNegativeFlowRejected(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)

	if _, err := w.SetFlow("conn-a", 1, -1); !errors.Is(err, impl.ErrInvalidFlow) {
		t.Fatalf("negative flow error = %v, want ErrInvalidFlow", err)
	}
	flow, err := w.SetFlow("conn-a", 1, 5)
	if err != nil {
		t.Fatalf("positive SetFlow failed: %v", err)
	}
	if flow.Credit != 5 {
		t.Fatalf("credit after positive set = %d, want 5", flow.Credit)
	}
}

func TestCloseConnectionClearsChannels(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)
	openAmqpChannel(t, w, "conn-a", 2)

	if err := w.CloseConnection("conn-a", "shutdown"); err != nil {
		t.Fatalf("CloseConnection failed: %v", err)
	}
	if _, ok := w.ChannelInfo("conn-a", 1); ok {
		t.Fatalf("channel 1 still present after connection close")
	}
	if err := w.SendMethod("conn-a", 1, impl.Method{ClassID: 60, MethodID: 40}); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("send after connection close error = %v, want ErrConnectionClosed", err)
	}
	if err := w.CloseConnection("conn-a", "again"); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("double connection close error = %v, want ErrConnectionClosed", err)
	}
}

func TestHeartbeatBelowTimeoutKeepsChannels(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)

	out, err := w.Heartbeat("conn-a", 9*time.Second)
	if err != nil {
		t.Fatalf("Heartbeat failed: %v", err)
	}
	if out.Closed || out.Channels != 0 {
		t.Fatalf("heartbeat below timeout outcome = %+v, want no close", out)
	}
	info, ok := w.ChannelInfo("conn-a", 1)
	if !ok || info.State != impl.ChannelOpen {
		t.Fatalf("channel after short heartbeat = %+v/%v", info, ok)
	}
}

func TestSnapshotRestoreKeepsChannelsAndQueue(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")
	openAmqpChannel(t, w, "conn-a", 1)
	openAmqpChannel(t, w, "conn-a", 2)
	if _, err := w.SetFlow("conn-a", 1, 10); err != nil {
		t.Fatalf("SetFlow failed: %v", err)
	}
	if _, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H"), Body: []byte("12345678")}); err != nil {
		t.Fatalf("first SendContent failed: %v", err)
	}
	if _, err := w.SendContent("conn-a", 1, impl.Content{Header: []byte("H"), Body: []byte("ABCDEFGH")}); err != nil {
		t.Fatalf("second SendContent failed: %v", err)
	}

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAmqpChannelWarden(amqpBaseConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	info, ok := restored.ChannelInfo("conn-a", 1)
	if !ok || info.State != impl.ChannelOpen {
		t.Fatalf("restored channel = %+v/%v", info, ok)
	}
	if info.Credit != 2 || info.Queued != 1 {
		t.Fatalf("restored credit/queued = %d/%d, want 2/1", info.Credit, info.Queued)
	}
	if got := restored.PendingFrames("conn-a", 1); got != 1 {
		t.Fatalf("restored pending = %d, want 1", got)
	}
	flow, err := restored.SetFlow("conn-a", 1, 20)
	if err != nil {
		t.Fatalf("restored SetFlow failed: %v", err)
	}
	if flow.Credit != 12 || flow.Queued != 0 {
		t.Fatalf("restored released flow = %+v, want 12/0", flow)
	}
}

func TestConcurrentOpenSameChannelOneWinner(t *testing.T) {
	w := impl.NewAmqpChannelWarden(amqpBaseConfig())
	openAmqpConnection(t, w, "conn-a")

	const workers = 16
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := w.OpenChannel("conn-a", 1)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	winners := 0
	for err := range errs {
		if err == nil {
			winners++
			continue
		}
		if !errors.Is(err, impl.ErrChannelInUse) {
			t.Fatalf("losing open error = %v, want ErrChannelInUse", err)
		}
	}
	if winners != 1 {
		t.Fatalf("channel open winners = %d, want exactly 1", winners)
	}
	info, ok := w.ChannelInfo("conn-a", 1)
	if !ok || info.State != impl.ChannelOpen {
		t.Fatalf("channel after concurrent open = %+v/%v", info, ok)
	}
}
