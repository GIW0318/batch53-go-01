package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-sys-02"
)

func brokerConfig() impl.NotifyConfig {
	return impl.NotifyConfig{
		MaxPending:            8,
		MaxInjectedPerProcess: 4,
		MaxWaitMillis:         5000,
		MaxSnapshotBytes:      64 * 1024,
	}
}

func newBroker(t *testing.T) *impl.SeccompNotifyBroker {
	t.Helper()
	return impl.NewSeccompNotifyBroker(brokerConfig())
}

func mustInstall(t *testing.T, b *impl.SeccompNotifyBroker, id string, pid int) impl.Listener {
	t.Helper()
	l, err := b.InstallListener(id, pid)
	if err != nil {
		t.Fatalf("InstallListener(%s,%d) failed: %v", id, pid, err)
	}
	return l
}

func mustReceive(t *testing.T, b *impl.SeccompNotifyBroker, id string, notifID uint64, syscall int) impl.Notification {
	t.Helper()
	n, err := b.ReceiveNotification(id, notifID, syscall, 0)
	if err != nil {
		t.Fatalf("ReceiveNotification(%s,%d) failed: %v", id, notifID, err)
	}
	return n
}

func mustContext(t *testing.T, b *impl.SeccompNotifyBroker, notifID uint64) impl.Notification {
	t.Helper()
	n, err := b.NotificationContext(notifID)
	if err != nil {
		t.Fatalf("NotificationContext(%d) failed: %v", notifID, err)
	}
	return n
}

func TestInstallListenerValidatesAndRejectsDuplicates(t *testing.T) {
	b := newBroker(t)

	if _, err := b.InstallListener(" ", 10); !errors.Is(err, impl.ErrListenerIDRequired) {
		t.Fatalf("blank listener error = %v, want ErrListenerIDRequired", err)
	}
	if _, err := b.InstallListener("L1", 0); !errors.Is(err, impl.ErrInvalidPID) {
		t.Fatalf("zero pid error = %v, want ErrInvalidPID", err)
	}
	l := mustInstall(t, b, "L1", 10)
	if l.ID != "L1" || l.TargetPID != 10 || !l.Open || l.Pending != 0 {
		t.Fatalf("installed listener = %+v", l)
	}
	if _, err := b.InstallListener("L1", 11); !errors.Is(err, impl.ErrListenerExists) {
		t.Fatalf("duplicate listener error = %v, want ErrListenerExists", err)
	}
	state, err := b.ListenerState("L1")
	if err != nil || state.TargetPID != 10 || !state.Open {
		t.Fatalf("ListenerState = %+v err=%v", state, err)
	}
	if _, err := b.ListenerState("missing"); !errors.Is(err, impl.ErrListenerNotFound) {
		t.Fatalf("unknown listener error = %v, want ErrListenerNotFound", err)
	}
}

func TestReceiveNotificationBoundToListener(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustInstall(t, b, "L2", 20)

	n := mustReceive(t, b, "L1", 100, 1)
	if n.ID != 100 || n.ListenerID != "L1" || n.PID != 10 || n.Syscall != 1 || n.State != impl.NotificationPending {
		t.Fatalf("received notification = %+v", n)
	}
	l, err := b.ListenerState("L1")
	if err != nil || l.Pending != 1 {
		t.Fatalf("listener pending = %+v err=%v, want 1", l, err)
	}
	if _, err := b.ReceiveNotification("L1", 100, 1, 0); !errors.Is(err, impl.ErrNotificationIDTaken) {
		t.Fatalf("duplicate id error = %v, want ErrNotificationIDTaken", err)
	}
	if _, err := b.ReceiveNotification("L2", 100, 1, 0); !errors.Is(err, impl.ErrNotificationIDTaken) {
		t.Fatalf("cross-listener id error = %v, want ErrNotificationIDTaken", err)
	}
	if _, err := b.ReceiveNotification("L1", 0, 1, 0); !errors.Is(err, impl.ErrInvalidNotificationID) {
		t.Fatalf("zero id error = %v, want ErrInvalidNotificationID", err)
	}
	if _, err := b.NotificationContext(999); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("missing context error = %v, want ErrNotificationNotFound", err)
	}
}

func TestReceiveNotificationPendingLimit(t *testing.T) {
	cfg := brokerConfig()
	cfg.MaxPending = 2
	b := impl.NewSeccompNotifyBroker(cfg)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 1, 1)
	mustReceive(t, b, "L1", 2, 1)

	if _, err := b.ReceiveNotification("L1", 3, 1, 0); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("over limit error = %v, want ErrPendingLimit", err)
	}
	if _, err := b.NotificationContext(3); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("rejected notification error = %v, want ErrNotificationNotFound", err)
	}
	l, err := b.ListenerState("L1")
	if err != nil || l.Pending != 2 {
		t.Fatalf("listener pending = %+v err=%v, want 2", l, err)
	}
}

func TestReceiveNotificationWaitBudget(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)

	if _, err := b.ReceiveNotification("L1", 1, 1, -1); !errors.Is(err, impl.ErrInvalidNotification) {
		t.Fatalf("negative wait error = %v, want ErrInvalidNotification", err)
	}
	if _, err := b.ReceiveNotification("L1", 2, -1, 0); !errors.Is(err, impl.ErrInvalidNotification) {
		t.Fatalf("negative syscall error = %v, want ErrInvalidNotification", err)
	}
	if _, err := b.ReceiveNotification("L1", 3, 1, 5001); !errors.Is(err, impl.ErrWaitExceeded) {
		t.Fatalf("over wait error = %v, want ErrWaitExceeded", err)
	}
	mustReceive(t, b, "L1", 4, 1)
	if _, err := b.ReceiveNotification("L1", 5, 1, 5000); err != nil {
		t.Fatalf("exact wait budget rejected: %v", err)
	}
}

func TestInjectFDValidates(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 100, 1)

	if err := b.InjectFD(100, -1); !errors.Is(err, impl.ErrInvalidFD) {
		t.Fatalf("negative fd error = %v, want ErrInvalidFD", err)
	}
	if err := b.InjectFD(100, 7); err != nil {
		t.Fatalf("first injection failed: %v", err)
	}
	if err := b.InjectFD(100, 7); !errors.Is(err, impl.ErrFDAlreadyInjected) {
		t.Fatalf("duplicate fd error = %v, want ErrFDAlreadyInjected", err)
	}
	if err := b.InjectFD(999, 8); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("unknown notification error = %v, want ErrNotificationNotFound", err)
	}
	n := mustContext(t, b, 100)
	if len(n.Injected) != 1 || n.Injected[0] != 7 {
		t.Fatalf("injected fds = %v, want [7]", n.Injected)
	}
}

func TestInjectFDPerProcessLimit(t *testing.T) {
	cfg := brokerConfig()
	cfg.MaxInjectedPerProcess = 2
	b := impl.NewSeccompNotifyBroker(cfg)
	mustInstall(t, b, "L1", 10)
	mustInstall(t, b, "L2", 10)
	mustReceive(t, b, "L1", 1, 1)
	mustReceive(t, b, "L1", 2, 1)
	mustReceive(t, b, "L2", 3, 1)

	if err := b.InjectFD(1, 10); err != nil {
		t.Fatalf("first injection failed: %v", err)
	}
	if err := b.InjectFD(2, 11); err != nil {
		t.Fatalf("second injection failed: %v", err)
	}
	if err := b.InjectFD(3, 12); !errors.Is(err, impl.ErrInjectionLimit) {
		t.Fatalf("per-process over limit error = %v, want ErrInjectionLimit", err)
	}
	if err := b.InjectFD(2, 13); !errors.Is(err, impl.ErrInjectionLimit) {
		t.Fatalf("same notification over limit error = %v, want ErrInjectionLimit", err)
	}
}

func TestDecideContinueReclaimsFDs(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 100, 1)
	if err := b.InjectFD(100, 7); err != nil {
		t.Fatalf("InjectFD failed: %v", err)
	}

	if err := b.Decide(100, impl.VerdictContinue); err != nil {
		t.Fatalf("Decide continue failed: %v", err)
	}
	n := mustContext(t, b, 100)
	if n.State != impl.NotificationDecided || n.Verdict != impl.VerdictContinue {
		t.Fatalf("decided notification = %+v", n)
	}
	if len(n.Injected) != 0 || len(n.Delivered) != 0 {
		t.Fatalf("fds after continue = injected %v delivered %v, want none", n.Injected, n.Delivered)
	}
	if _, err := b.ReclaimFDs(100); !errors.Is(err, impl.ErrNotificationNotPending) {
		t.Fatalf("reclaim after decision error = %v, want ErrNotificationNotPending", err)
	}
	l, err := b.ListenerState("L1")
	if err != nil || l.Pending != 0 {
		t.Fatalf("listener pending = %+v err=%v, want 0", l, err)
	}
}

func TestDecideInjectTransfersFDs(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 100, 1)
	if err := b.InjectFD(100, 7); err != nil {
		t.Fatalf("InjectFD(7) failed: %v", err)
	}
	if err := b.InjectFD(100, 8); err != nil {
		t.Fatalf("InjectFD(8) failed: %v", err)
	}

	if err := b.Decide(100, impl.VerdictInject); err != nil {
		t.Fatalf("Decide inject failed: %v", err)
	}
	n := mustContext(t, b, 100)
	if n.State != impl.NotificationDecided || n.Verdict != impl.VerdictInject {
		t.Fatalf("decided notification = %+v", n)
	}
	if len(n.Delivered) != 2 || n.Delivered[0] != 7 || n.Delivered[1] != 8 {
		t.Fatalf("delivered fds = %v, want [7 8]", n.Delivered)
	}
	if len(n.Injected) != 0 {
		t.Fatalf("injected fds after transfer = %v, want none", n.Injected)
	}
}

func TestDecideRejectsUnknownVerdict(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 100, 1)

	if err := b.Decide(100, impl.Verdict("allow")); !errors.Is(err, impl.ErrInvalidVerdict) {
		t.Fatalf("unknown verdict error = %v, want ErrInvalidVerdict", err)
	}
	if err := b.Decide(999, impl.VerdictContinue); !errors.Is(err, impl.ErrNotificationNotFound) {
		t.Fatalf("unknown notification error = %v, want ErrNotificationNotFound", err)
	}
	if err := b.Decide(100, impl.VerdictInject); !errors.Is(err, impl.ErrNothingToInject) {
		t.Fatalf("inject without fd error = %v, want ErrNothingToInject", err)
	}
	if n := mustContext(t, b, 100); n.State != impl.NotificationPending {
		t.Fatalf("state after rejected verdict = %s, want pending", n.State)
	}
}

func TestConcurrentDecideHasSingleWinner(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 100, 1)

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := b.Decide(100, impl.VerdictDeny); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if wins != 1 {
		t.Fatalf("successful decisions = %d, want 1", wins)
	}
	n := mustContext(t, b, 100)
	if n.State != impl.NotificationDecided || n.Verdict != impl.VerdictDeny {
		t.Fatalf("final notification = %+v, want decided deny", n)
	}
}

func TestCloseListenerFailsPendingNotifications(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 100, 1)
	mustReceive(t, b, "L1", 101, 2)
	if err := b.InjectFD(101, 9); err != nil {
		t.Fatalf("InjectFD failed: %v", err)
	}

	failed, err := b.CloseListener("L1")
	if err != nil {
		t.Fatalf("CloseListener failed: %v", err)
	}
	if failed != 2 {
		t.Fatalf("failed notifications = %d, want 2", failed)
	}
	l, err := b.ListenerState("L1")
	if err != nil || l.Open || l.Pending != 0 {
		t.Fatalf("listener after close = %+v err=%v", l, err)
	}
	for _, id := range []uint64{100, 101} {
		if n := mustContext(t, b, id); n.State != impl.NotificationFailed {
			t.Fatalf("notification %d state = %s, want failed", id, n.State)
		}
	}
	if err := b.Decide(100, impl.VerdictContinue); !errors.Is(err, impl.ErrListenerClosed) {
		t.Fatalf("decide after close error = %v, want ErrListenerClosed", err)
	}
	if _, err := b.ReceiveNotification("L1", 102, 1, 0); !errors.Is(err, impl.ErrListenerClosed) {
		t.Fatalf("receive after close error = %v, want ErrListenerClosed", err)
	}
}

func TestCloseListenerUnknownAndRepeated(t *testing.T) {
	b := newBroker(t)
	if _, err := b.CloseListener("missing"); !errors.Is(err, impl.ErrListenerNotFound) {
		t.Fatalf("unknown close error = %v, want ErrListenerNotFound", err)
	}
	mustInstall(t, b, "L1", 10)
	if n, err := b.CloseListener("L1"); err != nil || n != 0 {
		t.Fatalf("empty close = %d,%v want 0,nil", n, err)
	}
	if _, err := b.CloseListener("L1"); !errors.Is(err, impl.ErrListenerClosed) {
		t.Fatalf("second close error = %v, want ErrListenerClosed", err)
	}
}

func TestSnapshotRestoreKeepsPendingState(t *testing.T) {
	b := newBroker(t)
	mustInstall(t, b, "L1", 10)
	mustReceive(t, b, "L1", 100, 1)
	mustReceive(t, b, "L1", 101, 2)
	if err := b.InjectFD(100, 5); err != nil {
		t.Fatalf("InjectFD failed: %v", err)
	}

	data, err := b.PendingSnapshot()
	if err != nil {
		t.Fatalf("PendingSnapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("snapshot payload was empty")
	}

	restored := impl.NewSeccompNotifyBroker(brokerConfig())
	if err := restored.RestoreSnapshot(data); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	l, err := restored.ListenerState("L1")
	if err != nil || !l.Open || l.Pending != 2 {
		t.Fatalf("restored listener = %+v err=%v, want open pending 2", l, err)
	}
	n := mustContext(t, restored, 100)
	if n.State != impl.NotificationPending || len(n.Injected) != 1 || n.Injected[0] != 5 {
		t.Fatalf("restored notification = %+v", n)
	}
	if err := restored.Decide(100, impl.VerdictContinue); err != nil {
		t.Fatalf("decide after restore failed: %v", err)
	}
	if l, err := restored.ListenerState("L1"); err != nil || l.Pending != 1 {
		t.Fatalf("pending after restore decision = %+v err=%v, want 1", l, err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	b := newBroker(t)

	if err := b.RestoreSnapshot([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated payload error = %v, want ErrBadSnapshot", err)
	}
	if err := b.RestoreSnapshot([]byte(`{"version":9}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("wrong version error = %v, want ErrBadSnapshot", err)
	}
	if err := b.RestoreSnapshot(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil payload error = %v, want ErrBadSnapshot", err)
	}
}

func TestSnapshotSizeLimitEnforced(t *testing.T) {
	cfg := brokerConfig()
	cfg.MaxSnapshotBytes = 32
	b := impl.NewSeccompNotifyBroker(cfg)
	mustInstall(t, b, "listener-with-a-long-identifier", 10)

	if _, err := b.PendingSnapshot(); !errors.Is(err, impl.ErrSnapshotTooLarge) {
		t.Fatalf("oversized snapshot error = %v, want ErrSnapshotTooLarge", err)
	}
}
