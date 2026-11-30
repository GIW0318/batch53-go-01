package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other-01"
)

var spoolBase = time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)

func spoolConfig() impl.SpoolConfig {
	return impl.SpoolConfig{
		MaxBundles:           10,
		MaxTotalBytes:        10000,
		MaxBundleBytes:       1000,
		Retention:            time.Hour,
		MaxRetries:           3,
		MaxConcurrentUploads: 2,
	}
}

func newSpool(cfg impl.SpoolConfig) *impl.CrashBundleSpooler {
	s := impl.NewCrashBundleSpooler(cfg)
	s.SetNow(spoolBase)
	return s
}

func bundle(id, device string) impl.CrashBundle {
	return impl.CrashBundle{
		ID:            id,
		Stack:         "panic: nil map\n  at world.Tick\n  at game.Loop",
		ModuleVersion: "3.8.1",
		DeviceID:      device,
		SizeBytes:     512,
		CapturedAt:    spoolBase,
	}
}

func TestCaptureRejectsInvalidBundle(t *testing.T) {
	s := newSpool(spoolConfig())

	bad := bundle("", "device-a")
	bad.Stack = "   "
	if _, err := s.Capture(bad); !errors.Is(err, impl.ErrInvalidBundle) {
		t.Fatalf("blank stack error = %v, want ErrInvalidBundle", err)
	}

	bad = bundle("", "device-a")
	bad.ModuleVersion = ""
	if _, err := s.Capture(bad); !errors.Is(err, impl.ErrInvalidBundle) {
		t.Fatalf("blank module version error = %v, want ErrInvalidBundle", err)
	}

	bad = bundle("", "device-a")
	bad.SizeBytes = 0
	if _, err := s.Capture(bad); !errors.Is(err, impl.ErrInvalidBundle) {
		t.Fatalf("zero size error = %v, want ErrInvalidBundle", err)
	}
}

func TestCaptureRejectsOversizedBundle(t *testing.T) {
	s := newSpool(spoolConfig())

	big := bundle("", "device-a")
	big.SizeBytes = 1001
	if _, err := s.Capture(big); !errors.Is(err, impl.ErrBundleTooLarge) {
		t.Fatalf("oversized bundle error = %v, want ErrBundleTooLarge", err)
	}
	if got := len(s.Spool()); got != 0 {
		t.Fatalf("spool length after rejection = %d, want 0", got)
	}
}

func TestFingerprintIsStableAcrossCalls(t *testing.T) {
	s := newSpool(spoolConfig())
	b := bundle("", "device-a")

	first, err := s.Fingerprint(b)
	if err != nil {
		t.Fatalf("Fingerprint failed: %v", err)
	}
	if first == "" {
		t.Fatal("Fingerprint returned an empty value")
	}
	second, err := s.Fingerprint(b)
	if err != nil {
		t.Fatalf("second Fingerprint failed: %v", err)
	}
	if second != first {
		t.Fatalf("fingerprint changed between calls: %q != %q", first, second)
	}

	other := bundle("", "device-b")
	third, err := s.Fingerprint(other)
	if err != nil {
		t.Fatalf("Fingerprint for other device failed: %v", err)
	}
	if third == first {
		t.Fatalf("different devices produced the same fingerprint %q", first)
	}
}

func TestCaptureAssignsIDAndCapturedState(t *testing.T) {
	s := newSpool(spoolConfig())

	res, err := s.Capture(bundle("", "device-a"))
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	if res.BundleID == "" || res.Fingerprint == "" {
		t.Fatalf("capture result lacks identity: %+v", res)
	}
	if res.Deduped {
		t.Fatalf("fresh capture reported Deduped: %+v", res)
	}
	view, ok := s.Query(res.BundleID)
	if !ok {
		t.Fatalf("Query(%s) missing after capture", res.BundleID)
	}
	if view.State != impl.StateCaptured || view.SizeBytes != 512 || view.Attempts != 0 {
		t.Fatalf("captured view = %+v", view)
	}
}

func TestEnqueueRejectsUnknownBundle(t *testing.T) {
	s := newSpool(spoolConfig())

	if _, err := s.Enqueue("bundle-missing"); !errors.Is(err, impl.ErrBundleNotFound) {
		t.Fatalf("enqueue missing error = %v, want ErrBundleNotFound", err)
	}
}

func TestUploadOfflineKeepsBundleSpooled(t *testing.T) {
	s := newSpool(spoolConfig())

	res, err := s.Capture(bundle("", "device-a"))
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	ticket, err := s.Enqueue(res.BundleID)
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}

	up, err := s.Upload(ticket, false)
	if !errors.Is(err, impl.ErrOffline) {
		t.Fatalf("offline upload error = %v, want ErrOffline", err)
	}
	if up.Sent {
		t.Fatalf("offline upload reported Sent: %+v", up)
	}
	view, ok := s.Query(res.BundleID)
	if !ok || view.State != impl.StateQueued {
		t.Fatalf("view after offline upload = %+v ok=%v, want queued", view, ok)
	}
	if got := len(s.Spool()); got != 1 {
		t.Fatalf("spool length after offline upload = %d, want 1", got)
	}
}

func TestUploadWaitsForAckBeforeRemoval(t *testing.T) {
	s := newSpool(spoolConfig())

	res, err := s.Capture(bundle("", "device-a"))
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	ticket, err := s.Enqueue(res.BundleID)
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}
	if ticket.BundleID != res.BundleID || ticket.IdempotencyKey == "" {
		t.Fatalf("upload ticket = %+v", ticket)
	}

	up, err := s.Upload(ticket, true)
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	if !up.Sent || !up.AwaitingAck || up.Attempts != 1 {
		t.Fatalf("upload result = %+v", up)
	}
	view, ok := s.Query(res.BundleID)
	if !ok || view.State != impl.StateUploading || view.Attempts != 1 {
		t.Fatalf("view before ack = %+v ok=%v", view, ok)
	}
	quota := s.Quota()
	if quota.InFlight != 1 || quota.Pending != 0 {
		t.Fatalf("quota before ack = %+v", quota)
	}

	if err := s.Ack(res.BundleID, ticket.IdempotencyKey); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}
	if _, ok := s.Query(res.BundleID); ok {
		t.Fatalf("acked bundle %s remains in spool", res.BundleID)
	}
	if quota := s.Quota(); quota.Bundles != 0 || quota.InFlight != 0 {
		t.Fatalf("quota after ack = %+v", quota)
	}
}

func TestAckRejectsMismatchedAndUnknownTickets(t *testing.T) {
	s := newSpool(spoolConfig())

	res, err := s.Capture(bundle("", "device-a"))
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	ticket, err := s.Enqueue(res.BundleID)
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}

	if err := s.Ack(res.BundleID, "wrong-key"); !errors.Is(err, impl.ErrAckMismatch) {
		t.Fatalf("mismatched ack error = %v, want ErrAckMismatch", err)
	}
	if err := s.Ack("bundle-missing", ticket.IdempotencyKey); !errors.Is(err, impl.ErrUnknownAck) {
		t.Fatalf("unknown ack error = %v, want ErrUnknownAck", err)
	}
}

func TestCaptureRejectsWhenBundleQuotaFull(t *testing.T) {
	cfg := spoolConfig()
	cfg.MaxBundles = 2
	s := newSpool(cfg)

	if _, err := s.Capture(bundle("", "device-a")); err != nil {
		t.Fatalf("first capture failed: %v", err)
	}
	if _, err := s.Capture(bundle("", "device-b")); err != nil {
		t.Fatalf("second capture failed: %v", err)
	}
	_, err := s.Capture(bundle("", "device-c"))
	if !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("third capture error = %v, want ErrQuotaExceeded", err)
	}
	if got := s.Quota().Bundles; got != 2 {
		t.Fatalf("bundle count = %d, want 2", got)
	}
}

func TestCaptureRejectsWhenByteQuotaExceeded(t *testing.T) {
	cfg := spoolConfig()
	cfg.MaxTotalBytes = 1000
	cfg.MaxBundleBytes = 600
	s := newSpool(cfg)

	if _, err := s.Capture(bundle("", "device-a")); err != nil {
		t.Fatalf("first capture failed: %v", err)
	}
	second := bundle("", "device-b")
	second.SizeBytes = 600
	if _, err := s.Capture(second); !errors.Is(err, impl.ErrQuotaExceeded) {
		t.Fatalf("second capture error = %v, want ErrQuotaExceeded", err)
	}
	if got := s.Quota().TotalBytes; got != 512 {
		t.Fatalf("total bytes = %d, want 512", got)
	}
}

func TestEvictRemovesExpiredBundles(t *testing.T) {
	s := newSpool(spoolConfig())

	res, err := s.Capture(bundle("", "device-a"))
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	later := spoolBase.Add(2 * time.Hour)
	if removed := s.Evict(later); removed != 1 {
		t.Fatalf("Evict removed %d, want 1", removed)
	}
	if _, ok := s.Query(res.BundleID); ok {
		t.Fatalf("expired bundle %s still visible", res.BundleID)
	}
	if got := s.Quota().Bundles; got != 0 {
		t.Fatalf("bundle count after eviction = %d, want 0", got)
	}
}

func TestUploadRetryLimitEnforced(t *testing.T) {
	cfg := spoolConfig()
	cfg.MaxRetries = 2
	s := newSpool(cfg)

	res, err := s.Capture(bundle("", "device-a"))
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	ticket, err := s.Enqueue(res.BundleID)
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := s.Upload(ticket, true); err != nil {
			t.Fatalf("upload attempt %d failed: %v", i, err)
		}
	}
	if _, err := s.Upload(ticket, true); !errors.Is(err, impl.ErrRetryExhausted) {
		t.Fatalf("third upload error = %v, want ErrRetryExhausted", err)
	}
}

func TestConcurrentCaptureRespectsBundleQuota(t *testing.T) {
	cfg := spoolConfig()
	cfg.MaxBundles = 4
	s := newSpool(cfg)

	const workers = 12
	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		accepted   int
		rejected   int
		unexpected int
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.Capture(bundle("", "device-"+string(rune('a'+i))))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				accepted++
			case errors.Is(err, impl.ErrQuotaExceeded):
				rejected++
			default:
				unexpected++
			}
		}(i)
	}
	wg.Wait()

	if accepted != 4 || rejected != 8 || unexpected != 0 {
		t.Fatalf("concurrent capture accepted=%d rejected=%d unexpected=%d, want 4/8/0", accepted, rejected, unexpected)
	}
	if got := s.Quota().Bundles; got != 4 {
		t.Fatalf("bundle count = %d, want 4", got)
	}
}

func TestSnapshotRestoreKeepsUnackedUploadOnly(t *testing.T) {
	s := newSpool(spoolConfig())

	acked, err := s.Capture(bundle("", "device-a"))
	if err != nil {
		t.Fatalf("Capture acked bundle failed: %v", err)
	}
	ackedTicket, err := s.Enqueue(acked.BundleID)
	if err != nil {
		t.Fatalf("Enqueue acked bundle failed: %v", err)
	}
	if _, err := s.Upload(ackedTicket, true); err != nil {
		t.Fatalf("Upload acked bundle failed: %v", err)
	}
	if err := s.Ack(acked.BundleID, ackedTicket.IdempotencyKey); err != nil {
		t.Fatalf("Ack failed: %v", err)
	}

	pending, err := s.Capture(bundle("", "device-b"))
	if err != nil {
		t.Fatalf("Capture pending bundle failed: %v", err)
	}
	pendingTicket, err := s.Enqueue(pending.BundleID)
	if err != nil {
		t.Fatalf("Enqueue pending bundle failed: %v", err)
	}
	if _, err := s.Upload(pendingTicket, true); err != nil {
		t.Fatalf("Upload pending bundle failed: %v", err)
	}

	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newSpool(spoolConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if _, ok := restored.Query(acked.BundleID); ok {
		t.Fatalf("acked bundle %s came back after restore", acked.BundleID)
	}
	view, ok := restored.Query(pending.BundleID)
	if !ok || view.State != impl.StateUploading || view.Attempts != 1 {
		t.Fatalf("restored pending view = %+v ok=%v", view, ok)
	}
	if err := restored.Ack(pending.BundleID, pendingTicket.IdempotencyKey); err != nil {
		t.Fatalf("Ack after restore failed: %v", err)
	}
	if quota := restored.Quota(); quota.Bundles != 0 || quota.InFlight != 0 {
		t.Fatalf("restored quota after ack = %+v", quota)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	s := newSpool(spoolConfig())

	if err := s.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
}
