package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrListenerIDRequired     = errors.New("listener id required")
	ErrInvalidPID             = errors.New("invalid pid")
	ErrListenerExists         = errors.New("listener already installed")
	ErrListenerNotFound       = errors.New("listener not found")
	ErrListenerClosed         = errors.New("listener closed")
	ErrNotificationNotFound   = errors.New("notification not found")
	ErrNotificationIDTaken    = errors.New("notification id already bound")
	ErrInvalidNotificationID  = errors.New("invalid notification id")
	ErrInvalidNotification    = errors.New("invalid notification field")
	ErrWaitExceeded           = errors.New("notification wait exceeded")
	ErrPendingLimit           = errors.New("pending notification limit reached")
	ErrInvalidFD              = errors.New("invalid file descriptor")
	ErrFDAlreadyInjected      = errors.New("file descriptor already injected")
	ErrInjectionLimit         = errors.New("per-process injection limit reached")
	ErrNotificationNotPending = errors.New("notification not pending")
	ErrAlreadyDecided         = errors.New("notification already decided")
	ErrTargetGone             = errors.New("target process gone")
	ErrInvalidVerdict         = errors.New("invalid verdict")
	ErrNothingToInject        = errors.New("no injected descriptor for inject verdict")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge       = errors.New("snapshot payload too large")
)

const (
	DefaultMaxPending            = 8
	DefaultMaxInjectedPerProcess = 4
	DefaultMaxWaitMillis         = int64(5000)
	DefaultMaxSnapshotBytes      = 64 * 1024
)

// Verdict is the supervisor answer for one notification.
type Verdict string

const (
	VerdictContinue Verdict = "continue"
	VerdictDeny     Verdict = "deny"
	VerdictInject   Verdict = "inject"
)

// NotifyState is the lifecycle state of one notification.
type NotifyState string

const (
	NotificationPending NotifyState = "pending"
	NotificationDecided NotifyState = "decided"
	NotificationFailed  NotifyState = "failed"
)

// NotifyConfig bounds pending notifications, injections, waits and snapshots.
type NotifyConfig struct {
	MaxPending            int
	MaxInjectedPerProcess int
	MaxWaitMillis         int64
	MaxSnapshotBytes      int
}

// Listener is one installed user notification listener.
type Listener struct {
	ID        string
	TargetPID int
	Open      bool
	Pending   int
}

// Notification is one syscall notification routed to the supervisor.
type Notification struct {
	ID           uint64
	ListenerID   string
	PID          int
	Syscall      int
	State        NotifyState
	WaitedMillis int64
	Injected     []int
	Delivered    []int
	Verdict      Verdict
	Failure      string
}

// SeccompNotifyBroker forwards notifications and file descriptor injections.
type SeccompNotifyBroker struct {
	cfg NotifyConfig
}

// NewSeccompNotifyBroker builds an empty broker.
func NewSeccompNotifyBroker(cfg NotifyConfig) *SeccompNotifyBroker {
	return &SeccompNotifyBroker{cfg: cfg}
}

// InstallListener registers a listener bound to one target process.
func (b *SeccompNotifyBroker) InstallListener(listenerID string, targetPID int) (Listener, error) {
	return Listener{}, errNotImplemented
}

// ListenerState reports the current listener record.
func (b *SeccompNotifyBroker) ListenerState(listenerID string) (Listener, error) {
	return Listener{}, errNotImplemented
}

// ReceiveNotification records one pending notification of a listener.
func (b *SeccompNotifyBroker) ReceiveNotification(listenerID string, notifID uint64, syscall int, waitedMillis int64) (Notification, error) {
	return Notification{}, errNotImplemented
}

// NotificationContext returns one notification by identifier.
func (b *SeccompNotifyBroker) NotificationContext(notifID uint64) (Notification, error) {
	return Notification{}, errNotImplemented
}

// InjectFD stages one file descriptor for a pending notification.
func (b *SeccompNotifyBroker) InjectFD(notifID uint64, fd int) error {
	return errNotImplemented
}

// ReclaimFDs withdraws the descriptors staged for a pending notification.
func (b *SeccompNotifyBroker) ReclaimFDs(notifID uint64) (int, error) {
	return 0, errNotImplemented
}

// Decide commits the supervisor verdict for one notification.
func (b *SeccompNotifyBroker) Decide(notifID uint64, verdict Verdict) error {
	return errNotImplemented
}

// CloseListener fails every pending notification of a listener.
func (b *SeccompNotifyBroker) CloseListener(listenerID string) (int, error) {
	return 0, errNotImplemented
}

// ReportTargetExit reclaims injections and fails pending notifications of a process.
func (b *SeccompNotifyBroker) ReportTargetExit(pid int) (int, error) {
	return 0, errNotImplemented
}

// PendingSnapshot serialises listeners and pending notifications.
func (b *SeccompNotifyBroker) PendingSnapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// RestoreSnapshot replaces listeners and pending notifications from a snapshot.
func (b *SeccompNotifyBroker) RestoreSnapshot(data []byte) error {
	return errNotImplemented
}
