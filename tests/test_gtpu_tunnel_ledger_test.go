package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-net-04"
)

func gtpuBaseConfig() impl.LedgerConfig {
	return impl.LedgerConfig{
		MaxTunnels:       8,
		MaxPerPeer:       4,
		MaxEchoQueue:     4,
		MaxSnapshotBytes: 1 << 20,
	}
}

func createGtpuTunnel(t *testing.T, l *impl.GtpuTunnelLedger, peer string, teid, counter uint32) impl.Tunnel {
	t.Helper()
	tunnel, err := l.CreateTunnel(peer, impl.TunnelRequest{TEID: teid, RestartCounter: counter})
	if err != nil {
		t.Fatalf("CreateTunnel(%q,%d,%d) failed: %v", peer, teid, counter, err)
	}
	return tunnel
}

func TestCreateTunnelAndLookup(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"

	tunnel := createGtpuTunnel(t, l, peer, 100, 7)
	if tunnel.Peer != peer || tunnel.TEID != 100 || tunnel.RestartCounter != 7 || tunnel.State != impl.TunnelActive {
		t.Fatalf("created tunnel = %+v", tunnel)
	}

	found, ok := l.Lookup(peer, 100)
	if !ok || found.TEID != 100 || found.State != impl.TunnelActive {
		t.Fatalf("Lookup = %+v/%v", found, ok)
	}
	if _, ok := l.Lookup(peer, 101); ok {
		t.Fatalf("Lookup(101) present, want absent")
	}
	if all := l.Tunnels(peer); len(all) != 1 {
		t.Fatalf("Tunnels count = %d, want 1", len(all))
	}
}

func TestCreateRejectsBadInput(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())

	if _, err := l.CreateTunnel("   ", impl.TunnelRequest{TEID: 1, RestartCounter: 1}); !errors.Is(err, impl.ErrInvalidPeer) {
		t.Fatalf("blank peer error = %v, want ErrInvalidPeer", err)
	}
	if _, err := l.CreateTunnel("10.0.0.1:2152", impl.TunnelRequest{TEID: 0, RestartCounter: 1}); !errors.Is(err, impl.ErrInvalidTEID) {
		t.Fatalf("zero TEID error = %v, want ErrInvalidTEID", err)
	}
}

func TestDuplicateTEIDPerPeerRejected(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peerA = "10.0.0.1:2152"
	const peerB = "10.0.0.2:2152"

	createGtpuTunnel(t, l, peerA, 100, 7)
	if _, err := l.CreateTunnel(peerA, impl.TunnelRequest{TEID: 100, RestartCounter: 7}); !errors.Is(err, impl.ErrTEIDInUse) {
		t.Fatalf("duplicate TEID error = %v, want ErrTEIDInUse", err)
	}
	other := createGtpuTunnel(t, l, peerB, 100, 7)
	if other.Peer != peerB {
		t.Fatalf("same TEID on other peer = %+v", other)
	}
}

func TestTunnelLimits(t *testing.T) {
	cfg := gtpuBaseConfig()
	cfg.MaxTunnels = 3
	cfg.MaxPerPeer = 2
	l := impl.NewGtpuTunnelLedger(cfg)
	const peerA = "10.0.0.1:2152"
	const peerB = "10.0.0.2:2152"
	const peerC = "10.0.0.3:2152"

	createGtpuTunnel(t, l, peerA, 1, 1)
	createGtpuTunnel(t, l, peerA, 2, 1)
	if _, err := l.CreateTunnel(peerA, impl.TunnelRequest{TEID: 3, RestartCounter: 1}); !errors.Is(err, impl.ErrPerPeerLimit) {
		t.Fatalf("per-peer limit error = %v, want ErrPerPeerLimit", err)
	}
	createGtpuTunnel(t, l, peerB, 3, 1)
	if _, err := l.CreateTunnel(peerC, impl.TunnelRequest{TEID: 4, RestartCounter: 1}); !errors.Is(err, impl.ErrTunnelLimit) {
		t.Fatalf("global limit error = %v, want ErrTunnelLimit", err)
	}
}

func TestCreateWithStaleCounterRejected(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"

	createGtpuTunnel(t, l, peer, 100, 7)
	if _, err := l.UpdateRestartCounter(peer, 8); err != nil {
		t.Fatalf("UpdateRestartCounter failed: %v", err)
	}
	if _, err := l.CreateTunnel(peer, impl.TunnelRequest{TEID: 200, RestartCounter: 7}); !errors.Is(err, impl.ErrStaleCounter) {
		t.Fatalf("stale counter error = %v, want ErrStaleCounter", err)
	}
	createGtpuTunnel(t, l, peer, 200, 8)
	if got := len(l.Tunnels(peer)); got != 2 {
		t.Fatalf("tunnel count after restart = %d, want 2", got)
	}
}

func TestRestartCounterInvalidatesLiveTunnels(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"

	createGtpuTunnel(t, l, peer, 1, 7)
	createGtpuTunnel(t, l, peer, 2, 7)
	out, err := l.UpdateRestartCounter(peer, 8)
	if err != nil {
		t.Fatalf("UpdateRestartCounter failed: %v", err)
	}
	if out.Previous != 7 || out.Current != 8 || out.Stale != 2 {
		t.Fatalf("restart outcome = %+v, want 7->8 stale 2", out)
	}
	for _, teid := range []uint32{1, 2} {
		if _, ok := l.Lookup(peer, teid); ok {
			t.Fatalf("Lookup(%d) still present after restart", teid)
		}
	}
	all := l.Tunnels(peer)
	if len(all) != 2 {
		t.Fatalf("Tunnels count after restart = %d, want 2", len(all))
	}
	for _, tunnel := range all {
		if tunnel.State != impl.TunnelStale {
			t.Fatalf("tunnel %d state after restart = %q, want stale", tunnel.TEID, tunnel.State)
		}
	}
}

func TestRestartCounterMustIncrease(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"

	createGtpuTunnel(t, l, peer, 1, 7)
	if _, err := l.UpdateRestartCounter(peer, 7); !errors.Is(err, impl.ErrStaleCounter) {
		t.Fatalf("equal counter error = %v, want ErrStaleCounter", err)
	}
	if _, err := l.UpdateRestartCounter(peer, 6); !errors.Is(err, impl.ErrStaleCounter) {
		t.Fatalf("lower counter error = %v, want ErrStaleCounter", err)
	}
	found, ok := l.Lookup(peer, 1)
	if !ok || found.State != impl.TunnelActive {
		t.Fatalf("tunnel after rejected counter = %+v/%v", found, ok)
	}
}

func TestEchoQueueAndDuplicates(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"
	createGtpuTunnel(t, l, peer, 1, 1)

	out, err := l.HandleEchoRequest(peer, 1, 5)
	if err != nil {
		t.Fatalf("HandleEchoRequest failed: %v", err)
	}
	if !out.Queued || out.Pending != 1 {
		t.Fatalf("echo request outcome = %+v, want queued pending 1", out)
	}
	if _, err := l.HandleEchoRequest(peer, 1, 5); !errors.Is(err, impl.ErrEchoDuplicate) {
		t.Fatalf("duplicate echo error = %v, want ErrEchoDuplicate", err)
	}
	if _, err := l.HandleEchoRequest(peer, 1, 9); !errors.Is(err, impl.ErrEchoDuplicate) {
		t.Fatalf("second pending echo error = %v, want ErrEchoDuplicate", err)
	}

	matched, err := l.HandleEchoResponse(peer, 1, 5)
	if err != nil {
		t.Fatalf("HandleEchoResponse failed: %v", err)
	}
	if !matched.Matched || matched.Pending != 0 {
		t.Fatalf("echo response outcome = %+v, want matched pending 0", matched)
	}
	if _, err := l.HandleEchoRequest(peer, 1, 6); err != nil {
		t.Fatalf("echo request after match failed: %v", err)
	}
}

func TestEchoQueueLimit(t *testing.T) {
	cfg := gtpuBaseConfig()
	cfg.MaxEchoQueue = 2
	l := impl.NewGtpuTunnelLedger(cfg)
	const peer = "10.0.0.1:2152"

	createGtpuTunnel(t, l, peer, 1, 1)
	createGtpuTunnel(t, l, peer, 2, 1)
	createGtpuTunnel(t, l, peer, 3, 1)
	if _, err := l.HandleEchoRequest(peer, 1, 10); err != nil {
		t.Fatalf("first echo failed: %v", err)
	}
	if _, err := l.HandleEchoRequest(peer, 2, 11); err != nil {
		t.Fatalf("second echo failed: %v", err)
	}
	if _, err := l.HandleEchoRequest(peer, 3, 12); !errors.Is(err, impl.ErrEchoQueueFull) {
		t.Fatalf("over-limit echo error = %v, want ErrEchoQueueFull", err)
	}
}

func TestEchoResponseMismatch(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"
	createGtpuTunnel(t, l, peer, 1, 1)
	if _, err := l.HandleEchoRequest(peer, 1, 3); err != nil {
		t.Fatalf("HandleEchoRequest failed: %v", err)
	}

	miss, err := l.HandleEchoResponse(peer, 1, 4)
	if err != nil {
		t.Fatalf("mismatched response failed: %v", err)
	}
	if miss.Matched || miss.Pending != 1 {
		t.Fatalf("mismatched response outcome = %+v, want unmatched pending 1", miss)
	}
	found, ok := l.Lookup(peer, 1)
	if !ok || found.State != impl.TunnelActive {
		t.Fatalf("tunnel after mismatched response = %+v/%v", found, ok)
	}

	hit, err := l.HandleEchoResponse(peer, 1, 3)
	if err != nil {
		t.Fatalf("matched response failed: %v", err)
	}
	if !hit.Matched {
		t.Fatalf("matched response outcome = %+v", hit)
	}
}

func TestEchoTimeoutMarksSuspiciousNotDelete(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"
	createGtpuTunnel(t, l, peer, 1, 1)
	if _, err := l.HandleEchoRequest(peer, 1, 9); err != nil {
		t.Fatalf("HandleEchoRequest failed: %v", err)
	}

	out, err := l.EchoTimeout(peer, 1, 9)
	if err != nil {
		t.Fatalf("EchoTimeout failed: %v", err)
	}
	if !out.Marked || out.Pending != 0 {
		t.Fatalf("timeout outcome = %+v, want marked pending 0", out)
	}
	found, ok := l.Lookup(peer, 1)
	if !ok {
		t.Fatalf("tunnel deleted after echo timeout")
	}
	if found.State != impl.TunnelSuspicious {
		t.Fatalf("state after timeout = %q, want suspicious", found.State)
	}
	late, err := l.HandleEchoResponse(peer, 1, 9)
	if err != nil {
		t.Fatalf("late response failed: %v", err)
	}
	if late.Matched {
		t.Fatalf("late response matched an expired echo")
	}
	if _, ok := l.Lookup(peer, 1); !ok {
		t.Fatalf("tunnel missing after late response")
	}
}

func TestReclaimRules(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"
	createGtpuTunnel(t, l, peer, 1, 1)

	if _, err := l.Reclaim(peer, 1); !errors.Is(err, impl.ErrTunnelActive) {
		t.Fatalf("reclaim active error = %v, want ErrTunnelActive", err)
	}
	if err := l.MarkStale(peer, 1); err != nil {
		t.Fatalf("MarkStale failed: %v", err)
	}
	all := l.Tunnels(peer)
	if len(all) != 1 || all[0].State != impl.TunnelStale {
		t.Fatalf("tunnels after MarkStale = %+v", all)
	}

	removed, err := l.Reclaim(peer, 1)
	if err != nil {
		t.Fatalf("Reclaim failed: %v", err)
	}
	if removed.TEID != 1 || removed.State != impl.TunnelStale {
		t.Fatalf("reclaimed tunnel = %+v", removed)
	}
	if _, ok := l.Lookup(peer, 1); ok {
		t.Fatalf("tunnel still present after reclaim")
	}
	if _, err := l.Reclaim(peer, 1); !errors.Is(err, impl.ErrTunnelNotFound) {
		t.Fatalf("second reclaim error = %v, want ErrTunnelNotFound", err)
	}
}

func TestSweepStale(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"
	createGtpuTunnel(t, l, peer, 1, 1)
	createGtpuTunnel(t, l, peer, 2, 1)
	createGtpuTunnel(t, l, peer, 3, 1)
	if err := l.MarkStale(peer, 1); err != nil {
		t.Fatalf("MarkStale(1) failed: %v", err)
	}
	if err := l.MarkStale(peer, 2); err != nil {
		t.Fatalf("MarkStale(2) failed: %v", err)
	}

	if removed := l.SweepStale(peer); removed != 2 {
		t.Fatalf("SweepStale count = %d, want 2", removed)
	}
	all := l.Tunnels(peer)
	if len(all) != 1 || all[0].TEID != 3 || all[0].State != impl.TunnelActive {
		t.Fatalf("tunnels after sweep = %+v", all)
	}
}

func TestSnapshotRestoreKeepsTunnelsAndEcho(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"
	createGtpuTunnel(t, l, peer, 1, 7)
	createGtpuTunnel(t, l, peer, 2, 7)
	if _, err := l.HandleEchoRequest(peer, 2, 33); err != nil {
		t.Fatalf("HandleEchoRequest failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	if _, ok := restored.Lookup(peer, 1); !ok {
		t.Fatalf("restored tunnel 1 missing")
	}
	pending, ok := restored.Lookup(peer, 2)
	if !ok || !pending.HasPending || pending.EchoSeq != 33 {
		t.Fatalf("restored pending tunnel = %+v/%v", pending, ok)
	}
	if _, err := restored.CreateTunnel(peer, impl.TunnelRequest{TEID: 3, RestartCounter: 9}); !errors.Is(err, impl.ErrStaleCounter) {
		t.Fatalf("restored counter baseline error = %v, want ErrStaleCounter", err)
	}
	matched, err := restored.HandleEchoResponse(peer, 2, 33)
	if err != nil {
		t.Fatalf("restored echo response failed: %v", err)
	}
	if !matched.Matched {
		t.Fatalf("restored echo response outcome = %+v", matched)
	}
}

func TestConcurrentCreateSameTEIDOneWinner(t *testing.T) {
	l := impl.NewGtpuTunnelLedger(gtpuBaseConfig())
	const peer = "10.0.0.1:2152"

	const workers = 16
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := l.CreateTunnel(peer, impl.TunnelRequest{TEID: 50, RestartCounter: 1})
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
		if !errors.Is(err, impl.ErrTEIDInUse) {
			t.Fatalf("losing create error = %v, want ErrTEIDInUse", err)
		}
	}
	if winners != 1 {
		t.Fatalf("tunnel create winners = %d, want exactly 1", winners)
	}
	if all := l.Tunnels(peer); len(all) != 1 {
		t.Fatalf("tunnels after concurrent create = %d, want 1", len(all))
	}
}
