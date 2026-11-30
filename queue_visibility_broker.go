package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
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

type storedMessage struct {
	ID            string
	Queue         string
	Body          string
	State         string
	DeliveryCount int
	VisibleAt     time.Time
	Handle        string
	DeadAt        time.Time
}

type queueState struct {
	name      string
	messages  map[string]*storedMessage
	order     []string
	deadOrder []string
}

// QueueVisibilityBroker manages visibility leases of queued messages.
type QueueVisibilityBroker struct {
	mu          sync.Mutex
	cfg         BrokerConfig
	now         time.Time
	queues      map[string]*queueState
	nextMessage uint64
	nextHandle  uint64
}

// NewQueueVisibilityBroker builds an empty broker.
func NewQueueVisibilityBroker(cfg BrokerConfig) *QueueVisibilityBroker {
	return &QueueVisibilityBroker{
		cfg:    cfg,
		now:    time.Now(),
		queues: make(map[string]*queueState),
	}
}

// SetNow injects the clock used by leases and visibility changes.
func (b *QueueVisibilityBroker) SetNow(now time.Time) {
	b.mu.Lock()
	b.now = now
	b.mu.Unlock()
}

// CreateQueue registers a queue with the broker defaults.
func (b *QueueVisibilityBroker) CreateQueue(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrInvalidQueue
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.queues[name]; ok {
		return ErrQueueExists
	}
	b.queues[name] = &queueState{
		name:     name,
		messages: make(map[string]*storedMessage),
	}
	return nil
}

// Send appends a message to a queue and returns its identifier.
func (b *QueueVisibilityBroker) Send(queue, body string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return "", ErrQueueNotFound
	}
	if strings.TrimSpace(body) == "" {
		return "", ErrEmptyBody
	}
	b.settleQueueLocked(q, b.now)
	if b.cfg.MaxMessagesPerQueue <= 0 || b.activeMessageCountLocked(q) >= b.cfg.MaxMessagesPerQueue {
		return "", ErrLimitExceeded
	}

	b.nextMessage++
	id := fmt.Sprintf("msg-%d", b.nextMessage)
	msg := &storedMessage{
		ID:        id,
		Queue:     queue,
		Body:      body,
		State:     MsgVisible,
		VisibleAt: b.now,
	}
	q.messages[id] = msg
	q.order = append(q.order, id)
	return id, nil
}

// Receive claims up to max visible messages with a visibility lease.
func (b *QueueVisibilityBroker) Receive(queue string, max int, visibility time.Duration) ([]Receipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return nil, ErrQueueNotFound
	}
	if max <= 0 || b.cfg.MaxBatch <= 0 {
		return nil, ErrInvalidBatch
	}

	now := b.now
	b.settleQueueLocked(q, now)

	if visibility < 0 {
		return nil, ErrInvalidVisibility
	}
	if visibility == 0 {
		visibility = b.cfg.DefaultVisibility
	}
	if visibility <= 0 || (b.cfg.MaxVisibility > 0 && visibility > b.cfg.MaxVisibility) {
		return nil, ErrInvalidVisibility
	}

	limit := max
	if limit > b.cfg.MaxBatch {
		limit = b.cfg.MaxBatch
	}

	candidates := make([]*storedMessage, 0, limit)
	for _, id := range q.order {
		msg := q.messages[id]
		if msg == nil || msg.State != MsgVisible || msg.VisibleAt.After(now) {
			continue
		}
		candidates = append(candidates, msg)
	}
	if len(candidates) == 0 {
		return []Receipt{}, nil
	}

	inFlight := b.inFlightCountLocked(q)
	if b.cfg.MaxInFlight <= 0 || inFlight >= b.cfg.MaxInFlight {
		return nil, ErrLimitExceeded
	}

	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	available := b.cfg.MaxInFlight - inFlight
	if len(candidates) > available {
		candidates = candidates[:available]
	}

	receipts := make([]Receipt, 0, len(candidates))
	visibleAt := now.Add(visibility)
	for _, msg := range candidates {
		if msg.DeliveryCount >= b.cfg.MaxDeliveries && b.cfg.MaxDeliveries > 0 {
			b.moveToDeadLocked(q, msg, now)
			continue
		}

		msg.DeliveryCount++
		b.nextHandle++
		msg.Handle = fmt.Sprintf("receipt-%d", b.nextHandle)
		msg.State = MsgInFlight
		msg.VisibleAt = visibleAt
		receipts = append(receipts, Receipt{
			Handle:        msg.Handle,
			MessageID:     msg.ID,
			Queue:         queue,
			DeliveryCount: msg.DeliveryCount,
			VisibleAt:     msg.VisibleAt,
		})
	}
	return receipts, nil
}

// ExtendVisibility pushes out the lease of the current delivery.
func (b *QueueVisibilityBroker) ExtendVisibility(queue, handle string, d time.Duration) (time.Time, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return time.Time{}, ErrQueueNotFound
	}
	now := b.now
	b.settleQueueLocked(q, now)

	msg := b.findLeaseLocked(q, handle)
	if msg == nil {
		return time.Time{}, ErrUnknownHandle
	}
	if d <= 0 || (b.cfg.MaxVisibility > 0 && d > b.cfg.MaxVisibility) {
		return time.Time{}, ErrInvalidVisibility
	}

	deadline := now.Add(d)
	msg.VisibleAt = deadline
	return deadline, nil
}

// ChangeVisibility sets an explicit visibility instant for the current delivery.
func (b *QueueVisibilityBroker) ChangeVisibility(queue, handle string, at time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return ErrQueueNotFound
	}
	now := b.now
	b.settleQueueLocked(q, now)

	msg := b.findLeaseLocked(q, handle)
	if msg == nil {
		return ErrUnknownHandle
	}

	if at.After(now) {
		if b.cfg.MaxVisibility > 0 && at.After(now.Add(b.cfg.MaxVisibility)) {
			return ErrInvalidVisibility
		}
		msg.Handle = ""
		msg.State = MsgDelayed
		msg.VisibleAt = at
		return nil
	}

	msg.Handle = ""
	msg.DeliveryCount++
	msg.State = MsgVisible
	msg.VisibleAt = now
	return nil
}

// Delete removes the message bound to the current delivery.
func (b *QueueVisibilityBroker) Delete(queue, handle string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return ErrQueueNotFound
	}
	now := b.now
	b.settleQueueLocked(q, now)

	msg := b.findLeaseLocked(q, handle)
	if msg == nil {
		return ErrUnknownHandle
	}

	delete(q.messages, msg.ID)
	removeValue(&q.order, msg.ID)
	removeValue(&q.deadOrder, msg.ID)
	return nil
}

// Message returns one message by identifier.
func (b *QueueVisibilityBroker) Message(queue, id string) (Message, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return Message{}, false
	}
	b.settleQueueLocked(q, b.now)
	msg, ok := q.messages[id]
	if !ok {
		return Message{}, false
	}
	return Message{
		ID:            msg.ID,
		Queue:         msg.Queue,
		Body:          msg.Body,
		State:         msg.State,
		DeliveryCount: msg.DeliveryCount,
		VisibleAt:     msg.VisibleAt,
	}, true
}

// InFlight lists the active leases of a queue.
func (b *QueueVisibilityBroker) InFlight(queue string) ([]InFlight, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return nil, ErrQueueNotFound
	}
	b.settleQueueLocked(q, b.now)

	result := make([]InFlight, 0)
	for _, id := range q.order {
		msg := q.messages[id]
		if msg == nil || msg.State != MsgInFlight {
			continue
		}
		result = append(result, InFlight{
			MessageID:     msg.ID,
			Handle:        msg.Handle,
			DeliveryCount: msg.DeliveryCount,
			VisibleAt:     msg.VisibleAt,
		})
	}
	return result, nil
}

// DeadLetters lists the dead letter queue.
func (b *QueueVisibilityBroker) DeadLetters(queue string) ([]DeadLetter, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return nil, ErrQueueNotFound
	}
	b.settleQueueLocked(q, b.now)

	result := make([]DeadLetter, 0, len(q.deadOrder))
	for _, id := range q.deadOrder {
		msg := q.messages[id]
		if msg == nil || msg.State != MsgDeadLetter {
			continue
		}
		result = append(result, DeadLetter{
			MessageID:     msg.ID,
			Queue:         msg.Queue,
			Body:          msg.Body,
			DeliveryCount: msg.DeliveryCount,
			DeadAt:        msg.DeadAt,
		})
	}
	return result, nil
}

// RedeliverDeadLetter moves a dead letter message back to the queue.
func (b *QueueVisibilityBroker) RedeliverDeadLetter(queue, messageID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return ErrQueueNotFound
	}
	now := b.now
	b.settleQueueLocked(q, now)

	msg, ok := q.messages[messageID]
	if !ok || msg.State != MsgDeadLetter {
		return ErrNoDeadLetter
	}
	if b.cfg.MaxMessagesPerQueue <= 0 || b.activeMessageCountLocked(q) >= b.cfg.MaxMessagesPerQueue {
		return ErrLimitExceeded
	}

	removeValue(&q.deadOrder, msg.ID)
	removeValue(&q.order, msg.ID)
	msg.State = MsgVisible
	msg.DeliveryCount = 0
	msg.VisibleAt = now
	msg.Handle = ""
	msg.DeadAt = time.Time{}
	q.order = append(q.order, msg.ID)
	return nil
}

// Purge removes visible and delayed messages from a queue.
func (b *QueueVisibilityBroker) Purge(queue string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return 0, ErrQueueNotFound
	}
	b.settleQueueLocked(q, b.now)

	removed := 0
	kept := make([]string, 0, len(q.order))
	for _, id := range q.order {
		msg := q.messages[id]
		if msg != nil && (msg.State == MsgVisible || msg.State == MsgDelayed) {
			delete(q.messages, id)
			removeValue(&q.deadOrder, id)
			removed++
			continue
		}
		kept = append(kept, id)
	}
	q.order = kept
	return removed, nil
}

// Stats aggregates the message counts of a queue.
func (b *QueueVisibilityBroker) Stats(queue string) (QueueStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	q, ok := b.queues[queue]
	if !ok {
		return QueueStats{}, ErrQueueNotFound
	}
	b.settleQueueLocked(q, b.now)

	stats := QueueStats{MaxDeliveries: b.cfg.MaxDeliveries}
	for _, msg := range q.messages {
		switch msg.State {
		case MsgVisible:
			stats.Visible++
		case MsgInFlight:
			stats.InFlight++
		case MsgDelayed:
			stats.Delayed++
		case MsgDeadLetter:
			stats.DeadLetter++
		}
	}
	return stats, nil
}

const (
	snapshotMagic   = "queue-visibility-broker"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type brokerSnapshot struct {
	Config      BrokerConfig    `json:"config"`
	NextMessage uint64          `json:"next_message"`
	NextHandle  uint64          `json:"next_handle"`
	Queues      []queueSnapshot `json:"queues"`
}

type queueSnapshot struct {
	Name      string                  `json:"name"`
	Order     []string                `json:"order"`
	DeadOrder []string                `json:"dead_order"`
	Messages  []storedMessageSnapshot `json:"messages"`
}

type storedMessageSnapshot struct {
	ID               string `json:"id"`
	Body             string `json:"body"`
	State            string `json:"state"`
	DeliveryCount    int    `json:"delivery_count"`
	VisibleRemaining int64  `json:"visible_remaining"`
	Handle           string `json:"handle,omitempty"`
	DeadAtUnixNano   int64  `json:"dead_at,omitempty"`
}

// Snapshot serialises queues, messages, leases and counters.
func (b *QueueVisibilityBroker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.now
	for _, q := range b.queues {
		b.settleQueueLocked(q, now)
	}

	snap := brokerSnapshot{
		Config:      b.cfg,
		NextMessage: b.nextMessage,
		NextHandle:  b.nextHandle,
		Queues:      make([]queueSnapshot, 0, len(b.queues)),
	}
	names := make([]string, 0, len(b.queues))
	for name := range b.queues {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		q := b.queues[name]
		qs := queueSnapshot{
			Name:      q.name,
			Order:     append([]string(nil), q.order...),
			DeadOrder: append([]string(nil), q.deadOrder...),
			Messages:  make([]storedMessageSnapshot, 0, len(q.order)),
		}
		for _, id := range q.order {
			msg := q.messages[id]
			if msg == nil {
				continue
			}
			item := storedMessageSnapshot{
				ID:            msg.ID,
				Body:          msg.Body,
				State:         msg.State,
				DeliveryCount: msg.DeliveryCount,
				Handle:        msg.Handle,
			}
			if msg.State == MsgInFlight || msg.State == MsgDelayed {
				remaining := msg.VisibleAt.Sub(now)
				if remaining < 0 {
					remaining = 0
				}
				item.VisibleRemaining = int64(remaining)
			}
			if msg.State == MsgDeadLetter {
				item.DeadAtUnixNano = msg.DeadAt.UnixNano()
			}
			qs.Messages = append(qs.Messages, item)
		}
		snap.Queues = append(snap.Queues, qs)
	}

	payload, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return json.Marshal(snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	})
}

// Restore replaces the broker state from a snapshot payload.
func (b *QueueVisibilityBroker) Restore(data []byte) error {
	snap, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	b.mu.Lock()
	queues, nextMessage, nextHandle, err := b.buildSnapshotState(snap, b.now)
	if err != nil {
		b.mu.Unlock()
		return ErrBadSnapshot
	}

	b.cfg = snap.Config
	b.queues = queues
	b.nextMessage = nextMessage
	b.nextHandle = nextHandle
	b.mu.Unlock()
	return nil
}

func (b *QueueVisibilityBroker) activeMessageCountLocked(q *queueState) int {
	count := 0
	for _, msg := range q.messages {
		if msg.State != MsgDeadLetter {
			count++
		}
	}
	return count
}

func (b *QueueVisibilityBroker) inFlightCountLocked(q *queueState) int {
	count := 0
	for _, msg := range q.messages {
		if msg.State == MsgInFlight {
			count++
		}
	}
	return count
}

func (b *QueueVisibilityBroker) settleQueueLocked(q *queueState, now time.Time) {
	ids := append([]string(nil), q.order...)
	for _, id := range ids {
		msg := q.messages[id]
		if msg == nil {
			continue
		}
		switch msg.State {
		case MsgInFlight:
			if !msg.VisibleAt.After(now) {
				msg.Handle = ""
				if b.cfg.MaxDeliveries > 0 && msg.DeliveryCount >= b.cfg.MaxDeliveries {
					b.moveToDeadLocked(q, msg, now)
				} else {
					msg.State = MsgVisible
					msg.VisibleAt = now
				}
			}
		case MsgDelayed:
			if !msg.VisibleAt.After(now) {
				msg.State = MsgVisible
				msg.VisibleAt = now
			}
		}
	}
}

func (b *QueueVisibilityBroker) moveToDeadLocked(q *queueState, msg *storedMessage, now time.Time) {
	msg.State = MsgDeadLetter
	msg.Handle = ""
	msg.VisibleAt = now
	msg.DeadAt = now
	removeValue(&q.deadOrder, msg.ID)
	q.deadOrder = append(q.deadOrder, msg.ID)

	maxDead := b.cfg.MaxDeadLetters
	if maxDead < 0 {
		maxDead = 0
	}
	for len(q.deadOrder) > maxDead {
		oldest := q.deadOrder[0]
		q.deadOrder = q.deadOrder[1:]
		delete(q.messages, oldest)
		removeValue(&q.order, oldest)
	}
}

func (b *QueueVisibilityBroker) findLeaseLocked(q *queueState, handle string) *storedMessage {
	if handle == "" {
		return nil
	}
	for _, id := range q.order {
		msg := q.messages[id]
		if msg != nil && msg.State == MsgInFlight && msg.Handle == handle {
			return msg
		}
	}
	return nil
}

func removeValue(values *[]string, target string) {
	for i, value := range *values {
		if value == target {
			copy((*values)[i:], (*values)[i+1:])
			*values = (*values)[:len(*values)-1]
			return
		}
	}
}

func decodeSnapshot(data []byte) (*brokerSnapshot, error) {
	var env snapshotEnvelope
	if err := decodeJSONStrict(data, &env); err != nil {
		return nil, err
	}
	if env.Magic != snapshotMagic || env.Version != snapshotVersion || len(env.Payload) == 0 || env.Checksum == "" {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(env.Payload)
	if !strings.EqualFold(env.Checksum, hex.EncodeToString(sum[:])) {
		return nil, ErrBadSnapshot
	}

	var snap brokerSnapshot
	if err := decodeJSONStrict(env.Payload, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func decodeJSONStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return ErrBadSnapshot
		}
		return err
	}
	return nil
}

func (b *QueueVisibilityBroker) buildSnapshotState(snap *brokerSnapshot, now time.Time) (map[string]*queueState, uint64, uint64, error) {
	queues := make(map[string]*queueState, len(snap.Queues))
	seenHandles := make(map[string]struct{})

	for _, qs := range snap.Queues {
		if strings.TrimSpace(qs.Name) == "" {
			return nil, 0, 0, ErrBadSnapshot
		}
		if _, exists := queues[qs.Name]; exists {
			return nil, 0, 0, ErrBadSnapshot
		}

		q := &queueState{
			name:      qs.Name,
			messages:  make(map[string]*storedMessage, len(qs.Messages)),
			order:     append([]string(nil), qs.Order...),
			deadOrder: append([]string(nil), qs.DeadOrder...),
		}

		seenIDs := make(map[string]struct{}, len(qs.Messages))
		for _, item := range qs.Messages {
			if item.ID == "" || strings.TrimSpace(item.Body) == "" || item.DeliveryCount < 0 || item.VisibleRemaining < 0 {
				return nil, 0, 0, ErrBadSnapshot
			}
			if _, exists := seenIDs[item.ID]; exists {
				return nil, 0, 0, ErrBadSnapshot
			}
			seenIDs[item.ID] = struct{}{}

			msg := &storedMessage{
				ID:            item.ID,
				Queue:         qs.Name,
				Body:          item.Body,
				State:         item.State,
				DeliveryCount: item.DeliveryCount,
				Handle:        item.Handle,
			}
			switch item.State {
			case MsgVisible:
				msg.VisibleAt = now
			case MsgInFlight:
				if item.Handle == "" {
					return nil, 0, 0, ErrBadSnapshot
				}
				msg.VisibleAt = now.Add(time.Duration(item.VisibleRemaining))
			case MsgDelayed:
				if item.Handle != "" {
					return nil, 0, 0, ErrBadSnapshot
				}
				msg.VisibleAt = now.Add(time.Duration(item.VisibleRemaining))
			case MsgDeadLetter:
				if item.Handle != "" {
					return nil, 0, 0, ErrBadSnapshot
				}
				msg.DeadAt = time.Unix(0, item.DeadAtUnixNano).UTC()
			default:
				return nil, 0, 0, ErrBadSnapshot
			}
			if item.State == MsgInFlight {
				if _, exists := seenHandles[item.Handle]; exists {
					return nil, 0, 0, ErrBadSnapshot
				}
				seenHandles[item.Handle] = struct{}{}
			}
			q.messages[item.ID] = msg
		}

		if len(q.order) != len(q.messages) {
			return nil, 0, 0, ErrBadSnapshot
		}
		orderSeen := make(map[string]struct{}, len(q.order))
		for _, id := range q.order {
			if _, exists := q.messages[id]; !exists {
				return nil, 0, 0, ErrBadSnapshot
			}
			if _, exists := orderSeen[id]; exists {
				return nil, 0, 0, ErrBadSnapshot
			}
			orderSeen[id] = struct{}{}
		}

		deadSeen := make(map[string]struct{}, len(q.deadOrder))
		for _, id := range q.deadOrder {
			msg, exists := q.messages[id]
			if !exists || msg.State != MsgDeadLetter {
				return nil, 0, 0, ErrBadSnapshot
			}
			if _, exists := deadSeen[id]; exists {
				return nil, 0, 0, ErrBadSnapshot
			}
			deadSeen[id] = struct{}{}
		}
		for _, msg := range q.messages {
			if msg.State != MsgDeadLetter {
				continue
			}
			if _, exists := deadSeen[msg.ID]; !exists {
				return nil, 0, 0, ErrBadSnapshot
			}
		}

		queues[qs.Name] = q
	}

	nextMessage := snap.NextMessage
	nextHandle := snap.NextHandle
	for _, q := range queues {
		for id := range q.messages {
			if n, ok := generatedNumber(id, "msg-"); ok && n >= nextMessage {
				nextMessage = n + 1
			}
			msg := q.messages[id]
			if n, ok := generatedNumber(msg.Handle, "receipt-"); ok && n >= nextHandle {
				nextHandle = n + 1
			}
		}
	}
	return queues, nextMessage, nextHandle, nil
}

func generatedNumber(value, prefix string) (uint64, bool) {
	if !strings.HasPrefix(value, prefix) {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(value, prefix), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
