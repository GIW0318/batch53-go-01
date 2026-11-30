package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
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

	mu            sync.Mutex
	listeners     map[string]*Listener
	notifications map[uint64]*Notification
}

// NewSeccompNotifyBroker builds an empty broker.
func NewSeccompNotifyBroker(cfg NotifyConfig) *SeccompNotifyBroker {
	return &SeccompNotifyBroker{
		cfg:           cfg,
		listeners:     make(map[string]*Listener),
		notifications: make(map[uint64]*Notification),
	}
}

// InstallListener registers a listener bound to one target process.
func (b *SeccompNotifyBroker) InstallListener(listenerID string, targetPID int) (Listener, error) {
	if strings.TrimSpace(listenerID) == "" {
		return Listener{}, ErrListenerIDRequired
	}
	if targetPID <= 0 {
		return Listener{}, ErrInvalidPID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.listeners[listenerID]; ok {
		return Listener{}, ErrListenerExists
	}
	listener := &Listener{
		ID:        listenerID,
		TargetPID: targetPID,
		Open:      true,
	}
	b.listeners[listenerID] = listener
	return *listener, nil
}

// ListenerState reports the current listener record.
func (b *SeccompNotifyBroker) ListenerState(listenerID string) (Listener, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	listener, ok := b.listeners[listenerID]
	if !ok {
		return Listener{}, ErrListenerNotFound
	}
	return *listener, nil
}

// ReceiveNotification records one pending notification of a listener.
func (b *SeccompNotifyBroker) ReceiveNotification(listenerID string, notifID uint64, syscall int, waitedMillis int64) (Notification, error) {
	if notifID == 0 {
		return Notification{}, ErrInvalidNotificationID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	listener, ok := b.listeners[listenerID]
	if !ok {
		return Notification{}, ErrListenerNotFound
	}
	if _, taken := b.notifications[notifID]; taken {
		return Notification{}, ErrNotificationIDTaken
	}
	if syscall < 0 || waitedMillis < 0 {
		return Notification{}, ErrInvalidNotification
	}
	if waitedMillis > b.effectiveConfig().MaxWaitMillis {
		return Notification{}, ErrWaitExceeded
	}
	if !listener.Open {
		return Notification{}, ErrListenerClosed
	}
	if listener.Pending >= b.effectiveConfig().MaxPending {
		return Notification{}, ErrPendingLimit
	}

	notification := &Notification{
		ID:           notifID,
		ListenerID:   listener.ID,
		PID:          listener.TargetPID,
		Syscall:      syscall,
		State:        NotificationPending,
		WaitedMillis: waitedMillis,
	}
	b.notifications[notifID] = notification
	listener.Pending++
	return cloneNotification(notification), nil
}

// NotificationContext returns one notification by identifier.
func (b *SeccompNotifyBroker) NotificationContext(notifID uint64) (Notification, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	notification, ok := b.notifications[notifID]
	if !ok {
		return Notification{}, ErrNotificationNotFound
	}
	return cloneNotification(notification), nil
}

// InjectFD stages one file descriptor for a pending notification.
func (b *SeccompNotifyBroker) InjectFD(notifID uint64, fd int) error {
	if fd < 0 {
		return ErrInvalidFD
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	notification, ok := b.notifications[notifID]
	if !ok {
		return ErrNotificationNotFound
	}
	if notification.State != NotificationPending {
		return ErrNotificationNotPending
	}
	for _, injected := range notification.Injected {
		if injected == fd {
			return ErrFDAlreadyInjected
		}
	}
	if b.pendingInjectionCountLocked(notification.PID) >= b.effectiveConfig().MaxInjectedPerProcess {
		return ErrInjectionLimit
	}

	notification.Injected = append(notification.Injected, fd)
	return nil
}

// ReclaimFDs withdraws the descriptors staged for a pending notification.
func (b *SeccompNotifyBroker) ReclaimFDs(notifID uint64) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	notification, ok := b.notifications[notifID]
	if !ok {
		return 0, ErrNotificationNotFound
	}
	if notification.State != NotificationPending {
		return 0, ErrNotificationNotPending
	}

	count := len(notification.Injected)
	notification.Injected = nil
	return count, nil
}

// Decide commits the supervisor verdict for one notification.
func (b *SeccompNotifyBroker) Decide(notifID uint64, verdict Verdict) error {
	switch verdict {
	case VerdictContinue, VerdictDeny, VerdictInject:
	default:
		return ErrInvalidVerdict
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	notification, ok := b.notifications[notifID]
	if !ok {
		return ErrNotificationNotFound
	}
	switch notification.State {
	case NotificationDecided:
		return ErrAlreadyDecided
	case NotificationFailed:
		if notification.Failure == ErrTargetGone.Error() {
			return ErrTargetGone
		}
		if notification.Failure == ErrListenerClosed.Error() {
			return ErrListenerClosed
		}
		return ErrNotificationNotPending
	case NotificationPending:
	default:
		return ErrNotificationNotPending
	}

	listener, ok := b.listeners[notification.ListenerID]
	if !ok {
		return ErrListenerNotFound
	}
	if !listener.Open {
		return ErrListenerClosed
	}
	if verdict == VerdictInject && len(notification.Injected) == 0 {
		return ErrNothingToInject
	}

	notification.State = NotificationDecided
	notification.Verdict = verdict
	switch verdict {
	case VerdictInject:
		notification.Delivered = append([]int(nil), notification.Injected...)
	case VerdictContinue, VerdictDeny:
		notification.Delivered = nil
	}
	notification.Injected = nil
	listener.Pending--
	return nil
}

// CloseListener fails every pending notification of a listener.
func (b *SeccompNotifyBroker) CloseListener(listenerID string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	listener, ok := b.listeners[listenerID]
	if !ok {
		return 0, ErrListenerNotFound
	}
	if !listener.Open {
		return 0, ErrListenerClosed
	}

	failed := 0
	for _, notification := range b.notifications {
		if notification.ListenerID != listenerID || notification.State != NotificationPending {
			continue
		}
		notification.State = NotificationFailed
		notification.Failure = ErrListenerClosed.Error()
		notification.Injected = nil
		failed++
	}
	listener.Open = false
	listener.Pending = 0
	return failed, nil
}

// ReportTargetExit reclaims injections and fails pending notifications of a process.
func (b *SeccompNotifyBroker) ReportTargetExit(pid int) (int, error) {
	if pid <= 0 {
		return 0, ErrInvalidPID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	failed := 0
	for _, notification := range b.notifications {
		if notification.PID != pid || notification.State != NotificationPending {
			continue
		}
		notification.State = NotificationFailed
		notification.Failure = ErrTargetGone.Error()
		notification.Injected = nil
		if listener, ok := b.listeners[notification.ListenerID]; ok && listener.Pending > 0 {
			listener.Pending--
		}
		failed++
	}
	return failed, nil
}

// PendingSnapshot serialises listeners and pending notifications.
func (b *SeccompNotifyBroker) PendingSnapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	snapshot := snapshotV1{
		Version:       snapshotVersion,
		Listeners:     make([]snapshotListener, 0, len(b.listeners)),
		Notifications: make([]snapshotNotification, 0),
	}
	for _, listener := range b.listeners {
		snapshot.Listeners = append(snapshot.Listeners, snapshotListener{
			ID:        listener.ID,
			TargetPID: listener.TargetPID,
			Open:      listener.Open,
		})
	}
	for _, notification := range b.notifications {
		if notification.State != NotificationPending {
			continue
		}
		snapshot.Notifications = append(snapshot.Notifications, snapshotNotification{
			ID:           notification.ID,
			ListenerID:   notification.ListenerID,
			Syscall:      notification.Syscall,
			WaitedMillis: notification.WaitedMillis,
			Injected:     append([]int(nil), notification.Injected...),
		})
	}
	sort.Slice(snapshot.Listeners, func(i, j int) bool {
		return snapshot.Listeners[i].ID < snapshot.Listeners[j].ID
	})
	sort.Slice(snapshot.Notifications, func(i, j int) bool {
		return snapshot.Notifications[i].ID < snapshot.Notifications[j].ID
	})

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("marshal snapshot: %w", err)
	}
	if len(data) > b.effectiveConfig().MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// RestoreSnapshot replaces listeners and pending notifications from a snapshot.
func (b *SeccompNotifyBroker) RestoreSnapshot(data []byte) error {
	if len(data) > b.effectiveConfig().MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}

	var snapshot snapshotV1
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	cfg := b.effectiveConfig()
	listeners := make(map[string]*Listener, len(snapshot.Listeners))
	for _, saved := range snapshot.Listeners {
		if strings.TrimSpace(saved.ID) == "" || saved.TargetPID <= 0 {
			return ErrBadSnapshot
		}
		if _, ok := listeners[saved.ID]; ok {
			return ErrBadSnapshot
		}
		listeners[saved.ID] = &Listener{
			ID:        saved.ID,
			TargetPID: saved.TargetPID,
			Open:      saved.Open,
		}
	}

	notifications := make(map[uint64]*Notification, len(snapshot.Notifications))
	injectionsPerProcess := make(map[int]int)
	for _, saved := range snapshot.Notifications {
		if saved.ID == 0 || saved.Syscall < 0 || saved.WaitedMillis < 0 {
			return ErrBadSnapshot
		}
		if saved.WaitedMillis > cfg.MaxWaitMillis {
			return ErrBadSnapshot
		}
		if _, ok := notifications[saved.ID]; ok {
			return ErrBadSnapshot
		}
		listener, ok := listeners[saved.ListenerID]
		if !ok || !listener.Open {
			return ErrBadSnapshot
		}
		if listener.Pending >= cfg.MaxPending {
			return ErrBadSnapshot
		}

		seenFDs := make(map[int]struct{}, len(saved.Injected))
		for _, fd := range saved.Injected {
			if fd < 0 {
				return ErrBadSnapshot
			}
			if _, duplicate := seenFDs[fd]; duplicate {
				return ErrBadSnapshot
			}
			seenFDs[fd] = struct{}{}
		}
		if injectionsPerProcess[listener.TargetPID]+len(saved.Injected) > cfg.MaxInjectedPerProcess {
			return ErrBadSnapshot
		}
		injectionsPerProcess[listener.TargetPID] += len(saved.Injected)

		listener.Pending++
		notifications[saved.ID] = &Notification{
			ID:           saved.ID,
			ListenerID:   listener.ID,
			PID:          listener.TargetPID,
			Syscall:      saved.Syscall,
			State:        NotificationPending,
			WaitedMillis: saved.WaitedMillis,
			Injected:     append([]int(nil), saved.Injected...),
		}
	}

	b.mu.Lock()
	b.listeners = listeners
	b.notifications = notifications
	b.mu.Unlock()
	return nil
}

const snapshotVersion = 1

type snapshotV1 struct {
	Version       int                    `json:"version"`
	Listeners     []snapshotListener     `json:"listeners"`
	Notifications []snapshotNotification `json:"notifications"`
}

type snapshotListener struct {
	ID        string `json:"id"`
	TargetPID int    `json:"target_pid"`
	Open      bool   `json:"open"`
}

type snapshotNotification struct {
	ID           uint64 `json:"id"`
	ListenerID   string `json:"listener_id"`
	Syscall      int    `json:"syscall"`
	WaitedMillis int64  `json:"waited_millis"`
	Injected     []int  `json:"injected,omitempty"`
}

func (b *SeccompNotifyBroker) effectiveConfig() NotifyConfig {
	cfg := b.cfg
	if cfg.MaxPending <= 0 {
		cfg.MaxPending = DefaultMaxPending
	}
	if cfg.MaxInjectedPerProcess <= 0 {
		cfg.MaxInjectedPerProcess = DefaultMaxInjectedPerProcess
	}
	if cfg.MaxWaitMillis <= 0 {
		cfg.MaxWaitMillis = DefaultMaxWaitMillis
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	return cfg
}

func (b *SeccompNotifyBroker) pendingInjectionCountLocked(pid int) int {
	count := 0
	for _, notification := range b.notifications {
		if notification.PID == pid && notification.State == NotificationPending {
			count += len(notification.Injected)
		}
	}
	return count
}

func cloneNotification(notification *Notification) Notification {
	cloned := *notification
	cloned.Injected = append([]int(nil), notification.Injected...)
	cloned.Delivered = append([]int(nil), notification.Delivered...)
	return cloned
}
