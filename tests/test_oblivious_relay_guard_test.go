package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-net2-03"
)

var relayBase = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

const relayTargetA = "https://gw-a.internal"

func newRelayGuard(limits impl.Limits) *impl.ObliviousRelayGuard {
	g := impl.NewObliviousRelayGuard(limits)
	g.SetNow(relayBase)
	return g
}

func relayConfig(gateway, keyID string, generation int) impl.KeyConfig {
	return impl.KeyConfig{
		Gateway:    gateway,
		KeyID:      keyID,
		Generation: generation,
		Tag:        "tag-" + keyID,
		Target:     "https://" + gateway + ".internal",
		NotBefore:  relayBase.Add(-time.Hour),
		NotAfter:   relayBase.Add(time.Hour),
	}
}

func relayEnc(gateway, keyID, nonce string) impl.Encapsulation {
	return impl.Encapsulation{
		Gateway:     gateway,
		KeyID:       keyID,
		Nonce:       nonce,
		InnerTarget: "https://" + gateway + ".internal",
		Payload:     []byte("inner-request"),
		Tag:         "tag-" + keyID,
		CreatedAt:   relayBase,
	}
}

func mustLoadRelay(t *testing.T, g *impl.ObliviousRelayGuard, configs ...impl.KeyConfig) {
	t.Helper()
	if _, err := g.LoadConfig(configs); err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
}

func mustUnsealRelay(t *testing.T, g *impl.ObliviousRelayGuard, enc impl.Encapsulation) impl.UnsealOutcome {
	t.Helper()
	out, err := g.Unseal(enc)
	if err != nil {
		t.Fatalf("Unseal(%s) failed: %v", enc.Nonce, err)
	}
	return out
}

func TestLoadConfigRejectsBlankFields(t *testing.T) {
	g := newRelayGuard(impl.Limits{})

	blankGateway := relayConfig("gw-a", "kid-1", 1)
	blankGateway.Gateway = " "
	if _, err := g.LoadConfig([]impl.KeyConfig{blankGateway}); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("blank gateway error = %v, want ErrInvalidConfig", err)
	}
	blankTarget := relayConfig("gw-a", "kid-1", 1)
	blankTarget.Target = ""
	if _, err := g.LoadConfig([]impl.KeyConfig{blankTarget}); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("blank target error = %v, want ErrInvalidConfig", err)
	}
	zeroGeneration := relayConfig("gw-a", "kid-1", 1)
	zeroGeneration.Generation = 0
	if _, err := g.LoadConfig([]impl.KeyConfig{zeroGeneration}); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero generation error = %v, want ErrInvalidConfig", err)
	}
	inverted := relayConfig("gw-a", "kid-1", 1)
	inverted.NotBefore = relayBase.Add(time.Hour)
	inverted.NotAfter = relayBase
	if _, err := g.LoadConfig([]impl.KeyConfig{inverted}); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("inverted window error = %v, want ErrInvalidConfig", err)
	}
}

func TestLoadConfigRejectsGenerationCap(t *testing.T) {
	g := newRelayGuard(impl.Limits{MaxGenerations: 2})
	configs := []impl.KeyConfig{
		relayConfig("gw-a", "kid-1", 1),
		relayConfig("gw-a", "kid-2", 2),
		relayConfig("gw-a", "kid-3", 3),
	}
	if _, err := g.LoadConfig(configs); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("generation cap error = %v, want ErrCapacity", err)
	}
	if _, ok := g.CurrentConfig("gw-a"); ok {
		t.Fatal("configuration visible after rejected load")
	}
}

func TestCurrentConfigReturnsHighestGeneration(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	count, err := g.LoadConfig([]impl.KeyConfig{
		relayConfig("gw-a", "kid-1", 1),
		relayConfig("gw-a", "kid-2", 2),
	})
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("LoadConfig count = %d, want 2", count)
	}
	cfg, ok := g.CurrentConfig("gw-a")
	if !ok || cfg.KeyID != "kid-2" || cfg.Generation != 2 {
		t.Fatalf("CurrentConfig = %+v ok=%v, want generation 2", cfg, ok)
	}
}

func TestUnsealRejectsUnknownGatewayOrKey(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))

	if _, err := g.Unseal(relayEnc("gw-x", "kid-1", "n1")); !errors.Is(err, impl.ErrUnknownGateway) {
		t.Fatalf("unknown gateway error = %v, want ErrUnknownGateway", err)
	}
	if _, err := g.Unseal(relayEnc("gw-a", "kid-x", "n2")); !errors.Is(err, impl.ErrUnknownKey) {
		t.Fatalf("unknown key error = %v, want ErrUnknownKey", err)
	}
}

func TestUnsealRejectsStaleEncapsulation(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))

	early := relayEnc("gw-a", "kid-1", "early")
	early.CreatedAt = relayBase.Add(-2 * time.Hour)
	if _, err := g.Unseal(early); !errors.Is(err, impl.ErrStale) {
		t.Fatalf("early encapsulation error = %v, want ErrStale", err)
	}
	late := relayEnc("gw-a", "kid-1", "late")
	late.CreatedAt = relayBase.Add(2 * time.Hour)
	if _, err := g.Unseal(late); !errors.Is(err, impl.ErrStale) {
		t.Fatalf("late encapsulation error = %v, want ErrStale", err)
	}
	if out := mustUnsealRelay(t, g, relayEnc("gw-a", "kid-1", "fresh")); out.RequestID == "" {
		t.Fatal("fresh encapsulation was not accepted")
	}
}

func TestUnsealRejectsBadIntegrityTag(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))

	bad := relayEnc("gw-a", "kid-1", "n-bad")
	bad.Tag = "forged-tag"
	if _, err := g.Unseal(bad); !errors.Is(err, impl.ErrIntegrity) {
		t.Fatalf("bad tag error = %v, want ErrIntegrity", err)
	}
}

func TestUnsealRejectsReplaySequentially(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))

	enc := relayEnc("gw-a", "kid-1", "n-replay")
	mustUnsealRelay(t, g, enc)
	if _, err := g.Unseal(enc); !errors.Is(err, impl.ErrReplayed) {
		t.Fatalf("replay error = %v, want ErrReplayed", err)
	}
	if stats := g.Stats(); stats.Replayed != 1 || stats.Accepted != 1 {
		t.Fatalf("stats after replay = %+v", stats)
	}
}

func TestUnsealUsesConfiguredTarget(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	cfg := relayConfig("gw-a", "kid-1", 1)
	mustLoadRelay(t, g, cfg)

	out := mustUnsealRelay(t, g, relayEnc("gw-a", "kid-1", "n-target"))
	if out.Target != cfg.Target || out.Generation != 1 || out.KeyID != "kid-1" {
		t.Fatalf("unseal outcome = %+v, want configured target %s", out, cfg.Target)
	}
	info, ok := g.Request(out.RequestID)
	if !ok || info.Target != cfg.Target || info.State != impl.RelayUnsealed {
		t.Fatalf("relay request = %+v ok=%v, want unsealed at configured target", info, ok)
	}
}

func TestUnsealRespectsPerTargetCapacity(t *testing.T) {
	g := newRelayGuard(impl.Limits{MaxInFlightPerTarget: 1})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))

	first := mustUnsealRelay(t, g, relayEnc("gw-a", "kid-1", "n-cap-1"))
	if _, err := g.Unseal(relayEnc("gw-a", "kid-1", "n-cap-2")); !errors.Is(err, impl.ErrCapacity) {
		t.Fatalf("capacity error = %v, want ErrCapacity", err)
	}
	if inFlight := g.InFlight(relayTargetA); inFlight != 1 {
		t.Fatalf("in-flight = %d, want 1", inFlight)
	}
	if _, err := g.Forward(first.RequestID); err != nil {
		t.Fatalf("Forward(first) failed: %v", err)
	}
	if _, err := g.WrapResponse(first.RequestID, []byte("response")); err != nil {
		t.Fatalf("WrapResponse(first) failed: %v", err)
	}
	if _, err := g.Unseal(relayEnc("gw-a", "kid-1", "n-cap-2")); err != nil {
		t.Fatalf("capacity was not released after response: %v", err)
	}
}

func TestForwardAndDoubleForwardRejected(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))
	out := mustUnsealRelay(t, g, relayEnc("gw-a", "kid-1", "n-forward"))

	if _, err := g.Forward("missing-request"); !errors.Is(err, impl.ErrUnknownRequest) {
		t.Fatalf("unknown forward error = %v, want ErrUnknownRequest", err)
	}
	forwarded, err := g.Forward(out.RequestID)
	if err != nil {
		t.Fatalf("Forward failed: %v", err)
	}
	if forwarded.Target != relayTargetA || forwarded.InFlight != 1 {
		t.Fatalf("forward outcome = %+v", forwarded)
	}
	if _, err := g.Forward(out.RequestID); !errors.Is(err, impl.ErrAlreadyForwarded) {
		t.Fatalf("double forward error = %v, want ErrAlreadyForwarded", err)
	}
	info, ok := g.Request(out.RequestID)
	if !ok || info.State != impl.RelayForwarded {
		t.Fatalf("request after forward = %+v ok=%v, want forwarded", info, ok)
	}
}

func TestWrapResponseCompletesAndReleasesCapacity(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))
	out := mustUnsealRelay(t, g, relayEnc("gw-a", "kid-1", "n-wrap"))
	if _, err := g.Forward(out.RequestID); err != nil {
		t.Fatalf("Forward failed: %v", err)
	}

	envelope, err := g.WrapResponse(out.RequestID, []byte("gateway-response"))
	if err != nil {
		t.Fatalf("WrapResponse failed: %v", err)
	}
	if envelope.Target != relayTargetA || envelope.Generation != 1 || string(envelope.Payload) != "gateway-response" {
		t.Fatalf("response envelope = %+v", envelope)
	}
	if inFlight := g.InFlight(relayTargetA); inFlight != 0 {
		t.Fatalf("in-flight after response = %d, want 0", inFlight)
	}
	info, ok := g.Request(out.RequestID)
	if !ok || info.State != impl.RelayResponded {
		t.Fatalf("request after response = %+v ok=%v, want responded", info, ok)
	}
	if _, err := g.WrapResponse(out.RequestID, []byte("second")); !errors.Is(err, impl.ErrNotForwarded) {
		t.Fatalf("second wrap error = %v, want ErrNotForwarded", err)
	}
}

func TestWrapResponseRequiresForwardedState(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))
	out := mustUnsealRelay(t, g, relayEnc("gw-a", "kid-1", "n-state"))

	if _, err := g.WrapResponse(out.RequestID, []byte("early")); !errors.Is(err, impl.ErrNotForwarded) {
		t.Fatalf("wrap before forward error = %v, want ErrNotForwarded", err)
	}
	if _, err := g.Forward(out.RequestID); err != nil {
		t.Fatalf("Forward failed: %v", err)
	}
	if _, err := g.WrapResponse(out.RequestID, nil); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty response error = %v, want ErrInvalidRequest", err)
	}
	info, ok := g.Request(out.RequestID)
	if !ok || info.State != impl.RelayForwarded {
		t.Fatalf("request after failed wrap = %+v ok=%v, want forwarded", info, ok)
	}
}

func TestConcurrentUnsealDistinctNoncesAllAccepted(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))

	const workers = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	var failures []error
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := g.Unseal(relayEnc("gw-a", "kid-1", fmt.Sprintf("nonce-c-%02d", i)))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures = append(failures, err)
				return
			}
			accepted++
		}(i)
	}
	wg.Wait()
	if len(failures) != 0 {
		t.Fatalf("concurrent unseal failures: %v", failures)
	}
	if accepted != workers {
		t.Fatalf("accepted = %d, want %d", accepted, workers)
	}
	if inFlight := g.InFlight(relayTargetA); inFlight != workers {
		t.Fatalf("in-flight = %d, want %d", inFlight, workers)
	}
	if stats := g.Stats(); stats.Accepted != workers {
		t.Fatalf("stats accepted = %d, want %d", stats.Accepted, workers)
	}
}

func TestSnapshotRestoreKeepsReplayMarksAndConfig(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t, g, relayConfig("gw-a", "kid-1", 1))
	enc := relayEnc("gw-a", "kid-1", "n-snapshot")
	out := mustUnsealRelay(t, g, enc)

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newRelayGuard(impl.Limits{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	cfg, ok := restored.CurrentConfig("gw-a")
	if !ok || cfg.Generation != 1 || cfg.KeyID != "kid-1" {
		t.Fatalf("restored config = %+v ok=%v", cfg, ok)
	}
	if _, err := restored.Unseal(enc); !errors.Is(err, impl.ErrReplayed) {
		t.Fatalf("replay after restore error = %v, want ErrReplayed", err)
	}
	if inFlight := restored.InFlight(relayTargetA); inFlight != 1 {
		t.Fatalf("restored in-flight = %d, want 1", inFlight)
	}
	info, ok := restored.Request(out.RequestID)
	if !ok || info.State != impl.RelayUnsealed {
		t.Fatalf("restored request = %+v ok=%v, want unsealed", info, ok)
	}
	if _, err := restored.Forward(out.RequestID); err != nil {
		t.Fatalf("Forward after restore failed: %v", err)
	}
	if _, err := restored.WrapResponse(out.RequestID, []byte("resp")); err != nil {
		t.Fatalf("WrapResponse after restore failed: %v", err)
	}
}

func TestStatsCountsTargetsAndGenerations(t *testing.T) {
	g := newRelayGuard(impl.Limits{})
	mustLoadRelay(t,
		g,
		relayConfig("gw-a", "kid-1", 1),
		relayConfig("gw-b", "kid-9", 1),
	)
	out := mustUnsealRelay(t, g, relayEnc("gw-a", "kid-1", "n-stats"))

	stats := g.Stats()
	if stats.Accepted != 1 || stats.Generations != 2 || stats.ActiveTargets != 1 || stats.InFlight != 1 {
		t.Fatalf("stats after unseal = %+v", stats)
	}
	if _, err := g.Forward(out.RequestID); err != nil {
		t.Fatalf("Forward failed: %v", err)
	}
	if stats := g.Stats(); stats.Forwarded != 1 {
		t.Fatalf("forwarded stat = %d, want 1", stats.Forwarded)
	}
	if _, err := g.WrapResponse(out.RequestID, []byte("done")); err != nil {
		t.Fatalf("WrapResponse failed: %v", err)
	}
	stats = g.Stats()
	if stats.Responded != 1 || stats.InFlight != 0 || stats.ActiveTargets != 0 {
		t.Fatalf("stats after response = %+v", stats)
	}
}
