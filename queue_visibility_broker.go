package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidQueue      = errors.New("invalid queue name")
	ErrQueueExists       = errors.New("queue already exists")
	ErrQueueNotFound     = errors.New("queue not found")
	ErrEmptyBody         = errors.New("empty message body")
	ErrLimitExceeded     = errors.New("queue limit reached")
	ErrInvalidBatch      = errors.New("invalid receive batch")
	ErrInvalidVisibility = errors.New("invalid visibility duration")
	ErrUnknownHandle     = errors.New("unknown receipt handle")
	ErrLeaseExpired      = errors.New("lease has expired")
	ErrMessageNotFound   = errors.New("message not found")
	ErrNoDeadLetter      = errors.New("message is not in the dead letter queue")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Message states of the visibility lifecycle.
const (
	MsgVisible    = "visible"
	MsgInFlight   = "in_flight"
	MsgDelayed    = "delayed"
	MsgDeleted    = "deleted"
	MsgDeadLetter = "dead_letter"
)

// BrokerConfig carries queue defaults.
type BrokerConfig struct {
	MaxMessagesPerQueue int
	MaxInFlight         int
	MaxDeadLetters      int
	MaxBatch            int
	MaxVisibility       time.Duration
	DefaultVisibility   time.Duration
	MaxDeliveries       int
}

// Message is one queued message.
type Message struct {
	ID            string
	Queue         string
	Body          string
	State         string
	DeliveryCount int
	VisibleAt     time.Time
}

// Receipt binds one delivery to a receipt handle.
type Receipt struct {
	Handle        string
	MessageID     string
	Queue         string
	DeliveryCount int
	VisibleAt     time.Time
}

// InFlight reports one active lease.
type InFlight struct {
	MessageID     string
	Handle        string
	DeliveryCount int
	VisibleAt     time.Time
}

// DeadLetter is one message moved to the dead letter queue.
type DeadLetter struct {
	MessageID     string
	Queue         string
	Body          string
	DeliveryCount int
	DeadAt        time.Time
}

// QueueStats aggregates message counts of one queue.
type QueueStats struct {
	Visible       int
	InFlight      int
	Delayed       int
	DeadLetter    int
	MaxDeliveries int
}

// QueueVisibilityBroker manages visibility leases of queued messages.
type QueueVisibilityBroker struct {
	cfg BrokerConfig
}

// NewQueueVisibilityBroker builds an empty broker.
func NewQueueVisibilityBroker(cfg BrokerConfig) *QueueVisibilityBroker {
	return &QueueVisibilityBroker{cfg: cfg}
}

// SetNow injects the clock used by leases and visibility changes.
func (b *QueueVisibilityBroker) SetNow(now time.Time) {
}

// CreateQueue registers a queue with the broker defaults.
func (b *QueueVisibilityBroker) CreateQueue(name string) error {
	return errNotImplemented
}

// Send appends a message to a queue and returns its identifier.
func (b *QueueVisibilityBroker) Send(queue, body string) (string, error) {
	return "", errNotImplemented
}

// Receive claims up to max visible messages with a visibility lease.
func (b *QueueVisibilityBroker) Receive(queue string, max int, visibility time.Duration) ([]Receipt, error) {
	return nil, errNotImplemented
}

// ExtendVisibility pushes out the lease of the current delivery.
func (b *QueueVisibilityBroker) ExtendVisibility(queue, handle string, d time.Duration) (time.Time, error) {
	return time.Time{}, errNotImplemented
}

// ChangeVisibility sets an explicit visibility instant for the current delivery.
func (b *QueueVisibilityBroker) ChangeVisibility(queue, handle string, at time.Time) error {
	return errNotImplemented
}

// Delete removes the message bound to the current delivery.
func (b *QueueVisibilityBroker) Delete(queue, handle string) error {
	return errNotImplemented
}

// Message returns one message by identifier.
func (b *QueueVisibilityBroker) Message(queue, id string) (Message, bool) {
	return Message{}, false
}

// InFlight lists the active leases of a queue.
func (b *QueueVisibilityBroker) InFlight(queue string) ([]InFlight, error) {
	return nil, errNotImplemented
}

// DeadLetters lists the dead letter queue.
func (b *QueueVisibilityBroker) DeadLetters(queue string) ([]DeadLetter, error) {
	return nil, errNotImplemented
}

// RedeliverDeadLetter moves a dead letter message back to the queue.
func (b *QueueVisibilityBroker) RedeliverDeadLetter(queue, messageID string) error {
	return errNotImplemented
}

// Purge removes visible and delayed messages from a queue.
func (b *QueueVisibilityBroker) Purge(queue string) (int, error) {
	return 0, errNotImplemented
}

// Stats aggregates the message counts of a queue.
func (b *QueueVisibilityBroker) Stats(queue string) (QueueStats, error) {
	return QueueStats{}, errNotImplemented
}

// Snapshot serialises queues, messages, leases and counters.
func (b *QueueVisibilityBroker) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the broker state from a snapshot payload.
func (b *QueueVisibilityBroker) Restore(data []byte) error {
	return errNotImplemented
}
