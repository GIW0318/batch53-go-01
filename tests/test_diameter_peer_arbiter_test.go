package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-net-01"
)

func diameterArbiterConfig() impl.ArbiterConfig {
	return impl.ArbiterConfig{
		MaxHop:              3,
		MaxInFlight:         2,
		MaxDuplicateEntries: 2,
		MaxSnapshotBytes:    1 << 20,
		WatchdogTimeout:     10 * time.Second,
	}
}

func newDiameterArbiter() *impl.DiameterPeerArbiter {
	return impl.NewDiameterPeerArbiter(diameterArbiterConfig())
}

func registerDiameterPeer(t *testing.T, a *impl.DiameterPeerArbiter, name string) impl.PeerInfo {
	t.Helper()
	info, err := a.RegisterPeer(name, impl.PeerConfig{
		OriginHost:   "ocs.example",
		OriginRealm:  "example",
		Applications: []string{"base"},
	})
	if err != nil {
		t.Fatalf("RegisterPeer(%q) failed: %v", name, err)
	}
	return info
}

func openDiameterPeer(t *testing.T, a *impl.DiameterPeerArbiter, name string) {
	t.Helper()
	registerDiameterPeer(t, a, name)
	if _, err := a.BeginCapabilityExchange(name, impl.CapabilityRequest{HopCount: 2, Applications: []string{"base"}}); err != nil {
		t.Fatalf("BeginCapabilityExchange(%q) failed: %v", name, err)
	}
	info, err := a.AcceptCapabilities(name, impl.CapabilityAnswer{ResultCode: impl.CapabilitySuccess, Applications: []string{"base"}})
	if err != nil {
		t.Fatalf("AcceptCapabilities(%q) failed: %v", name, err)
	}
	if info.State != impl.PeerOpen {
		t.Fatalf("peer %q state after accept = %q, want %q", name, info.State, impl.PeerOpen)
	}
}

func TestRegisterPeerStateAndDuplicate(t *testing.T) {
	a := newDiameterArbiter()

	if _, err := a.RegisterPeer("   ", impl.PeerConfig{}); !errors.Is(err, impl.ErrInvalidPeer) {
		t.Fatalf("blank peer error = %v, want ErrInvalidPeer", err)
	}

	info := registerDiameterPeer(t, a, "peer-a")
	if info.Name != "peer-a" || info.State != impl.PeerClosed {
		t.Fatalf("registered peer = %+v, want name peer-a in closed state", info)
	}
	if info.OriginHost != "ocs.example" || info.OriginRealm != "example" {
		t.Fatalf("registered peer origin = %q/%q", info.OriginHost, info.OriginRealm)
	}

	if _, err := a.RegisterPeer("peer-a", impl.PeerConfig{}); !errors.Is(err, impl.ErrPeerExists) {
		t.Fatalf("duplicate register error = %v, want ErrPeerExists", err)
	}

	if _, ok := a.PeerInfo("peer-a"); !ok {
		t.Fatalf("PeerInfo(peer-a) missing")
	}
	if _, ok := a.PeerInfo("peer-b"); ok {
		t.Fatalf("PeerInfo(peer-b) present, want absent")
	}
}

func TestCapabilityHopLimit(t *testing.T) {
	a := newDiameterArbiter()
	registerDiameterPeer(t, a, "peer-a")

	if _, err := a.BeginCapabilityExchange("peer-a", impl.CapabilityRequest{HopCount: 4}); !errors.Is(err, impl.ErrHopLimitExceeded) {
		t.Fatalf("over-limit hop error = %v, want ErrHopLimitExceeded", err)
	}
	info, ok := a.PeerInfo("peer-a")
	if !ok {
		t.Fatalf("PeerInfo(peer-a) missing")
	}
	if info.State != impl.PeerClosed {
		t.Fatalf("state after rejected hop = %q, want closed", info.State)
	}

	if _, err := a.BeginCapabilityExchange("peer-a", impl.CapabilityRequest{HopCount: 3}); err != nil {
		t.Fatalf("at-limit hop rejected: %v", err)
	}
}

func TestRequestRequiresOpenPeer(t *testing.T) {
	a := newDiameterArbiter()
	registerDiameterPeer(t, a, "peer-a")

	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 1, Application: "base", HopCount: 1}); !errors.Is(err, impl.ErrPeerNotReady) {
		t.Fatalf("request on closed peer error = %v, want ErrPeerNotReady", err)
	}
	if _, err := a.SubmitRequest("peer-x", impl.Request{EndToEndID: 1, Application: "base", HopCount: 1}); !errors.Is(err, impl.ErrUnknownPeer) {
		t.Fatalf("request on unknown peer error = %v, want ErrUnknownPeer", err)
	}
}

func TestCapabilityExchangeOpensPeer(t *testing.T) {
	a := newDiameterArbiter()
	registerDiameterPeer(t, a, "peer-a")

	waiting, err := a.BeginCapabilityExchange("peer-a", impl.CapabilityRequest{HopCount: 2, Applications: []string{"base"}})
	if err != nil {
		t.Fatalf("BeginCapabilityExchange failed: %v", err)
	}
	if waiting.State != impl.PeerCapabilityWait {
		t.Fatalf("state after begin = %q, want %q", waiting.State, impl.PeerCapabilityWait)
	}

	info, err := a.AcceptCapabilities("peer-a", impl.CapabilityAnswer{ResultCode: impl.CapabilitySuccess, Applications: []string{"base"}})
	if err != nil {
		t.Fatalf("AcceptCapabilities failed: %v", err)
	}
	if info.State != impl.PeerOpen {
		t.Fatalf("state after accept = %q, want open", info.State)
	}
	if len(info.Applications) != 1 || info.Applications[0] != "base" {
		t.Fatalf("applications after accept = %v", info.Applications)
	}

	stat, err := a.InFlight("peer-a")
	if err != nil {
		t.Fatalf("InFlight failed: %v", err)
	}
	if stat.Current != 0 || stat.Limit != 2 {
		t.Fatalf("in-flight stat = %+v, want 0/2", stat)
	}

	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 21, Application: "credit", HopCount: 1}); !errors.Is(err, impl.ErrUnsupportedApplication) {
		t.Fatalf("unnegotiated application error = %v, want ErrUnsupportedApplication", err)
	}
	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 22, Application: "base", HopCount: 1}); err != nil {
		t.Fatalf("negotiated application rejected: %v", err)
	}
	stat, err = a.InFlight("peer-a")
	if err != nil {
		t.Fatalf("InFlight after submit failed: %v", err)
	}
	if stat.Current != 1 {
		t.Fatalf("in-flight after one accepted request = %d, want 1", stat.Current)
	}
}

func TestCapabilityRejectionReturnsToClosed(t *testing.T) {
	a := newDiameterArbiter()
	registerDiameterPeer(t, a, "peer-a")

	if _, err := a.BeginCapabilityExchange("peer-a", impl.CapabilityRequest{HopCount: 1}); err != nil {
		t.Fatalf("BeginCapabilityExchange failed: %v", err)
	}
	if _, err := a.AcceptCapabilities("peer-a", impl.CapabilityAnswer{ResultCode: 5001}); !errors.Is(err, impl.ErrCapabilityRejected) {
		t.Fatalf("rejected capabilities error = %v, want ErrCapabilityRejected", err)
	}
	info, _ := a.PeerInfo("peer-a")
	if info.State != impl.PeerClosed {
		t.Fatalf("state after rejection = %q, want closed", info.State)
	}
	if _, err := a.BeginCapabilityExchange("peer-a", impl.CapabilityRequest{HopCount: 1}); err != nil {
		t.Fatalf("restart after rejection failed: %v", err)
	}
}

func TestSubmitCountsInFlight(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	first, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 11, CommandCode: 271, Application: "base", HopCount: 1, Payload: "credit"})
	if err != nil {
		t.Fatalf("SubmitRequest(11) failed: %v", err)
	}
	if !first.Accepted || first.Duplicate || first.InFlight != 1 {
		t.Fatalf("first submit outcome = %+v", first)
	}

	second, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 12, CommandCode: 271, Application: "base", HopCount: 1, Payload: "credit"})
	if err != nil {
		t.Fatalf("SubmitRequest(12) failed: %v", err)
	}
	if !second.Accepted || second.InFlight != 2 {
		t.Fatalf("second submit outcome = %+v", second)
	}

	stat, err := a.InFlight("peer-a")
	if err != nil {
		t.Fatalf("InFlight failed: %v", err)
	}
	if stat.Current != 2 || stat.Limit != 2 {
		t.Fatalf("in-flight stat = %+v, want 2/2", stat)
	}
	if _, ok := a.AnswerFor("peer-a", 11); ok {
		t.Fatalf("AnswerFor(11) present before delivery")
	}
}

func TestDuplicateConclusionReusedAndEvicted(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 42, CommandCode: 272, Application: "base", HopCount: 1}); err != nil {
		t.Fatalf("SubmitRequest(42) failed: %v", err)
	}
	if _, err := a.DeliverAnswer("peer-a", impl.Answer{EndToEndID: 42, ResultCode: 2001, Payload: "granted"}); err != nil {
		t.Fatalf("DeliverAnswer(42) failed: %v", err)
	}

	cached, ok := a.AnswerFor("peer-a", 42)
	if !ok || cached.ResultCode != 2001 || cached.Payload != "granted" {
		t.Fatalf("AnswerFor(42) = %+v/%v", cached, ok)
	}

	again, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 42, CommandCode: 272, Application: "base", HopCount: 1})
	if err != nil {
		t.Fatalf("duplicate SubmitRequest(42) failed: %v", err)
	}
	if again.Accepted || !again.Duplicate || !again.HasCached {
		t.Fatalf("duplicate outcome = %+v", again)
	}
	if again.Cached.ResultCode != 2001 || again.Cached.Payload != "granted" {
		t.Fatalf("cached answer = %+v", again.Cached)
	}
	if again.InFlight != 0 {
		t.Fatalf("in-flight after duplicate = %d, want 0", again.InFlight)
	}

	for _, e2e := range []uint32{43, 44} {
		if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: e2e, CommandCode: 272, Application: "base", HopCount: 1}); err != nil {
			t.Fatalf("SubmitRequest(%d) failed: %v", e2e, err)
		}
		if _, err := a.DeliverAnswer("peer-a", impl.Answer{EndToEndID: e2e, ResultCode: 2001}); err != nil {
			t.Fatalf("DeliverAnswer(%d) failed: %v", e2e, err)
		}
	}

	fresh, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 42, CommandCode: 272, Application: "base", HopCount: 1})
	if err != nil {
		t.Fatalf("re-submit 42 after eviction failed: %v", err)
	}
	if !fresh.Accepted || fresh.Duplicate {
		t.Fatalf("evicted request outcome = %+v, want fresh execution", fresh)
	}
}

func TestDuplicateWhileInFlightCountsOnce(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	first, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 42, CommandCode: 272, Application: "base", HopCount: 1})
	if err != nil {
		t.Fatalf("SubmitRequest(42) failed: %v", err)
	}
	if !first.Accepted || first.InFlight != 1 {
		t.Fatalf("first submit = %+v", first)
	}

	second, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 42, CommandCode: 272, Application: "base", HopCount: 1})
	if err != nil {
		t.Fatalf("duplicate submit failed: %v", err)
	}
	if second.Accepted || !second.Duplicate || second.InFlight != 1 {
		t.Fatalf("in-flight duplicate outcome = %+v, want not accepted, duplicate, in-flight 1", second)
	}
	if second.HasCached {
		t.Fatalf("in-flight duplicate reported a cached conclusion")
	}

	delivered, err := a.DeliverAnswer("peer-a", impl.Answer{EndToEndID: 42, ResultCode: 2001, Payload: "ok"})
	if err != nil {
		t.Fatalf("DeliverAnswer failed: %v", err)
	}
	if !delivered.Delivered || delivered.InFlight != 0 {
		t.Fatalf("delivery outcome = %+v", delivered)
	}

	third, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 42, CommandCode: 272, Application: "base", HopCount: 1})
	if err != nil {
		t.Fatalf("post-delivery duplicate failed: %v", err)
	}
	if third.Accepted || !third.Duplicate || !third.HasCached || third.Cached.Payload != "ok" {
		t.Fatalf("post-delivery duplicate outcome = %+v", third)
	}
}

func TestInFlightLimitEnforced(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	for _, e2e := range []uint32{1, 2} {
		if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: e2e, Application: "base", HopCount: 1}); err != nil {
			t.Fatalf("SubmitRequest(%d) failed: %v", e2e, err)
		}
	}
	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 3, Application: "base", HopCount: 1}); !errors.Is(err, impl.ErrInFlightLimit) {
		t.Fatalf("over-limit submit error = %v, want ErrInFlightLimit", err)
	}

	stat, err := a.InFlight("peer-a")
	if err != nil {
		t.Fatalf("InFlight failed: %v", err)
	}
	if stat.Current != 2 {
		t.Fatalf("in-flight after rejected submit = %d, want 2", stat.Current)
	}
}

func TestUnknownAnswerRejected(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	if _, err := a.DeliverAnswer("peer-a", impl.Answer{EndToEndID: 99, ResultCode: 2001}); !errors.Is(err, impl.ErrUnknownAnswer) {
		t.Fatalf("unknown answer error = %v, want ErrUnknownAnswer", err)
	}
	stat, err := a.InFlight("peer-a")
	if err != nil {
		t.Fatalf("InFlight failed: %v", err)
	}
	if stat.Current != 0 {
		t.Fatalf("in-flight after unknown answer = %d, want 0", stat.Current)
	}
}

func TestWatchdogTwoStageCloses(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	first, err := a.ProcessWatchdog("peer-a", 10*time.Second)
	if err != nil {
		t.Fatalf("ProcessWatchdog first failed: %v", err)
	}
	if !first.Suspicious || first.Closed {
		t.Fatalf("first watchdog outcome = %+v, want suspicious only", first)
	}
	info, _ := a.PeerInfo("peer-a")
	if info.State != impl.PeerSuspicious {
		t.Fatalf("state after first timeout = %q, want suspicious", info.State)
	}
	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 1, Application: "base", HopCount: 1}); !errors.Is(err, impl.ErrPeerNotReady) {
		t.Fatalf("request on suspicious peer error = %v, want ErrPeerNotReady", err)
	}

	second, err := a.ProcessWatchdog("peer-a", 10*time.Second)
	if err != nil {
		t.Fatalf("ProcessWatchdog second failed: %v", err)
	}
	if !second.Closed {
		t.Fatalf("second watchdog outcome = %+v, want closed", second)
	}
	info, _ = a.PeerInfo("peer-a")
	if info.State != impl.PeerClosed {
		t.Fatalf("state after second timeout = %q, want closed", info.State)
	}
}

func TestWatchdogBelowTimeoutKeepsOpen(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	out, err := a.ProcessWatchdog("peer-a", 9*time.Second)
	if err != nil {
		t.Fatalf("ProcessWatchdog failed: %v", err)
	}
	if out.Suspicious || out.Closed {
		t.Fatalf("watchdog below timeout outcome = %+v, want no transition", out)
	}
	info, _ := a.PeerInfo("peer-a")
	if info.State != impl.PeerOpen {
		t.Fatalf("state after short watchdog = %q, want open", info.State)
	}
}

func TestClosePeerInvalidatesInFlight(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 5, Application: "base", HopCount: 1}); err != nil {
		t.Fatalf("SubmitRequest failed: %v", err)
	}
	if err := a.ClosePeer("peer-a", "maintenance"); err != nil {
		t.Fatalf("ClosePeer failed: %v", err)
	}

	stat, err := a.InFlight("peer-a")
	if err != nil {
		t.Fatalf("InFlight failed: %v", err)
	}
	if stat.Current != 0 {
		t.Fatalf("in-flight after close = %d, want 0", stat.Current)
	}
	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 6, Application: "base", HopCount: 1}); !errors.Is(err, impl.ErrPeerNotReady) {
		t.Fatalf("request after close error = %v, want ErrPeerNotReady", err)
	}
	if err := a.ClosePeer("peer-a", "again"); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second close error = %v, want ErrInvalidState", err)
	}
}

func TestSnapshotRestoreKeepsState(t *testing.T) {
	a := newDiameterArbiter()
	openDiameterPeer(t, a, "peer-a")

	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 7, CommandCode: 272, Application: "base", HopCount: 1}); err != nil {
		t.Fatalf("SubmitRequest(7) failed: %v", err)
	}
	if _, err := a.DeliverAnswer("peer-a", impl.Answer{EndToEndID: 7, ResultCode: 2001, Payload: "done"}); err != nil {
		t.Fatalf("DeliverAnswer(7) failed: %v", err)
	}
	if _, err := a.SubmitRequest("peer-a", impl.Request{EndToEndID: 8, CommandCode: 272, Application: "base", HopCount: 1}); err != nil {
		t.Fatalf("SubmitRequest(8) failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newDiameterArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	info, ok := restored.PeerInfo("peer-a")
	if !ok || info.State != impl.PeerOpen {
		t.Fatalf("restored peer = %+v/%v, want open", info, ok)
	}
	stat, err := restored.InFlight("peer-a")
	if err != nil {
		t.Fatalf("restored InFlight failed: %v", err)
	}
	if stat.Current != 1 {
		t.Fatalf("restored in-flight = %d, want 1", stat.Current)
	}
	cached, ok := restored.AnswerFor("peer-a", 7)
	if !ok || cached.Payload != "done" {
		t.Fatalf("restored cached answer = %+v/%v", cached, ok)
	}
	out, err := restored.DeliverAnswer("peer-a", impl.Answer{EndToEndID: 8, ResultCode: 2001})
	if err != nil {
		t.Fatalf("restored DeliverAnswer failed: %v", err)
	}
	if !out.Delivered || out.InFlight != 0 {
		t.Fatalf("restored delivery outcome = %+v", out)
	}
}

func TestConcurrentBeginNegotiationOneWinner(t *testing.T) {
	a := newDiameterArbiter()
	registerDiameterPeer(t, a, "peer-a")

	const workers = 16
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.BeginCapabilityExchange("peer-a", impl.CapabilityRequest{HopCount: 1})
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
		if !errors.Is(err, impl.ErrInvalidState) {
			t.Fatalf("losing begin error = %v, want ErrInvalidState", err)
		}
	}
	if winners != 1 {
		t.Fatalf("negotiation winners = %d, want exactly 1", winners)
	}
	info, _ := a.PeerInfo("peer-a")
	if info.State != impl.PeerCapabilityWait {
		t.Fatalf("state after concurrent begin = %q, want capability wait", info.State)
	}
}
