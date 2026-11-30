package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
)

var (
	ErrInvalidWaiter   = errors.New("invalid waiter")
	ErrInvalidSize     = errors.New("invalid request size")
	ErrItemTooLarge    = errors.New("request exceeds item size limit")
	ErrDuplicateWaiter = errors.New("duplicate waiter id")
	ErrWaitQueueFull   = errors.New("waiter capacity exceeded")
	ErrBatchLimit      = errors.New("open batch limit exceeded")
	ErrBatchNotFound   = errors.New("batch not found")
	ErrBatchSealed     = errors.New("batch already sealed")
	ErrNoBatch         = errors.New("no batch to flush")
	ErrOutOfOrder      = errors.New("commit or ack out of order")
	ErrAlreadyDurable  = errors.New("batch already durable")
	ErrAlreadyAcked    = errors.New("batch already acknowledged")
	ErrUnknownWaiter   = errors.New("waiter not found")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Batch lifecycle states.
const (
	BatchOpen    = "open"
	BatchSealed  = "sealed"
	BatchDurable = "durable"
	BatchFailed  = "failed"
)

// Waiter lifecycle states.
const (
	WaiterPending = "pending"
	WaiterDurable = "durable"
	WaiterAcked   = "acked"
	WaiterFailed  = "failed"
)

// Defaults applied when CoordinatorConfig leaves a field unset.
const (
	DefaultMaxBatchItems  = 64
	DefaultMaxBatchBytes  = 1 << 20
	DefaultMaxItemBytes   = 4 << 20
	DefaultMaxWaiters     = 4096
	DefaultMaxOpenBatches = 64
)

const snapshotVersion = 1

// CoordinatorConfig carries the hard capacities of the coordinator.
type CoordinatorConfig struct {
	MaxBatchItems  int
	MaxBatchBytes  int
	MaxItemBytes   int
	MaxWaiters     int
	MaxOpenBatches int
}

// CommitRequest is one write waiting for durable acknowledgement.
type CommitRequest struct {
	ID   string
	Size int
}

// CommitWaiter is the coordinator view of one waiting request.
type CommitWaiter struct {
	ID       string
	Size     int
	Batch    uint64
	Position uint64
	Status   string
}

// BatchInfo describes one commit batch.
type BatchInfo struct {
	ID       uint64
	State    string
	Items    int
	Bytes    int
	Position uint64
}

// CommitResult reports the position assigned to a committed batch.
type CommitResult struct {
	Batch    uint64
	Position uint64
	Acked    []string
}

// CommitStats reports the coordinator counters.
type CommitStats struct {
	Submitted      uint64
	SealedBatches  uint64
	DurableBatches uint64
	FailedBatches  uint64
	AckedWaiters   uint64
	LastPosition   uint64
	PendingWaiters int
	OpenBatches    int
}

type commitBatch struct {
	id       uint64
	state    string
	items    []string
	bytes    int
	position uint64
	acked    bool
	reason   string
}

// GroupCommitCoordinator batches writes and acknowledges them only after the
// batch became durable, strictly in commit order.
type GroupCommitCoordinator struct {
	mu sync.Mutex

	cfg CoordinatorConfig

	batches map[uint64]*commitBatch
	order   []uint64
	waiters map[string]*CommitWaiter

	openBatchID uint64

	nextBatchID     uint64
	lastPosition    uint64
	lastAckPosition uint64

	submitted      uint64
	sealedBatches  uint64
	durableBatches uint64
	failedBatches  uint64
	ackedWaiters   uint64
	activeBatches  int
}

// NewGroupCommitCoordinator builds an empty coordinator.
func NewGroupCommitCoordinator(cfg CoordinatorConfig) *GroupCommitCoordinator {
	if cfg.MaxBatchItems <= 0 {
		cfg.MaxBatchItems = DefaultMaxBatchItems
	}
	if cfg.MaxBatchBytes <= 0 {
		cfg.MaxBatchBytes = DefaultMaxBatchBytes
	}
	if cfg.MaxItemBytes <= 0 {
		cfg.MaxItemBytes = DefaultMaxItemBytes
	}
	if cfg.MaxWaiters <= 0 {
		cfg.MaxWaiters = DefaultMaxWaiters
	}
	if cfg.MaxOpenBatches <= 0 {
		cfg.MaxOpenBatches = DefaultMaxOpenBatches
	}

	return &GroupCommitCoordinator{
		cfg:         cfg,
		batches:     make(map[uint64]*commitBatch),
		waiters:     make(map[string]*CommitWaiter),
		nextBatchID: 1,
	}
}

// Submit places a request into the current open batch.
func (c *GroupCommitCoordinator) Submit(req CommitRequest) (CommitWaiter, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if req.ID == "" {
		return CommitWaiter{}, ErrInvalidWaiter
	}
	if req.Size <= 0 {
		return CommitWaiter{}, ErrInvalidSize
	}
	if req.Size > c.cfg.MaxItemBytes {
		return CommitWaiter{}, ErrItemTooLarge
	}
	if _, ok := c.waiters[req.ID]; ok {
		return CommitWaiter{}, ErrDuplicateWaiter
	}
	if len(c.waiters) >= c.cfg.MaxWaiters {
		return CommitWaiter{}, ErrWaitQueueFull
	}

	open := c.openBatchLocked()

	// An item larger than the normal batch budget is always alone. It may
	// still fit under the item limit, in which case it gets its own sealed
	// batch instead of being mixed with smaller requests.
	if req.Size > c.cfg.MaxBatchBytes {
		if c.activeBatches >= c.cfg.MaxOpenBatches {
			return CommitWaiter{}, ErrBatchLimit
		}
		if open != nil {
			c.sealBatchLocked(open)
		}
		batch := c.newBatchLocked()
		waiter := c.addWaiterLocked(batch, req)
		c.sealBatchLocked(batch)
		return *waiter, nil
	}

	if open == nil {
		if c.activeBatches >= c.cfg.MaxOpenBatches {
			return CommitWaiter{}, ErrBatchLimit
		}
		open = c.newBatchLocked()
	} else if len(open.items)+1 > c.cfg.MaxBatchItems || open.bytes+req.Size > c.cfg.MaxBatchBytes {
		if c.activeBatches >= c.cfg.MaxOpenBatches {
			return CommitWaiter{}, ErrBatchLimit
		}
		c.sealBatchLocked(open)
		open = c.newBatchLocked()
	}

	waiter := c.addWaiterLocked(open, req)
	if len(open.items) >= c.cfg.MaxBatchItems {
		c.sealBatchLocked(open)
	}
	return *waiter, nil
}

// Flush seals the open batch and commits every sealed batch in order.
func (c *GroupCommitCoordinator) Flush() (CommitResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	open := c.openBatchLocked()
	hasSealed := false
	for _, id := range c.order {
		if batch := c.batches[id]; batch != nil && batch.state == BatchSealed {
			hasSealed = true
			break
		}
	}
	if open == nil && !hasSealed {
		return CommitResult{}, ErrNoBatch
	}

	if open != nil {
		c.sealBatchLocked(open)
	}

	var (
		last      CommitResult
		committed bool
	)
	for _, id := range c.order {
		batch := c.batches[id]
		if batch == nil || batch.state != BatchSealed {
			continue
		}
		result, err := c.commitBatchLocked(batch)
		if err != nil {
			return CommitResult{}, err
		}
		last = result
		committed = true
	}
	if !committed {
		return CommitResult{}, ErrNoBatch
	}
	return last, nil
}

// Commit makes one sealed batch durable and assigns its position.
func (c *GroupCommitCoordinator) Commit(batchID uint64) (CommitResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	batch, ok := c.batches[batchID]
	if !ok {
		return CommitResult{}, ErrBatchNotFound
	}
	if batch.state == BatchOpen {
		return CommitResult{}, ErrBatchSealed
	}
	if batch.state != BatchSealed {
		return CommitResult{}, ErrOutOfOrder
	}

	for _, id := range c.order {
		if id >= batchID {
			break
		}
		previous := c.batches[id]
		if previous == nil {
			continue
		}
		if previous.state == BatchOpen || previous.state == BatchSealed {
			return CommitResult{}, ErrOutOfOrder
		}
	}

	return c.commitBatchLocked(batch)
}

// Fail rolls back a whole batch and notifies every waiter.
func (c *GroupCommitCoordinator) Fail(batchID uint64, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	batch, ok := c.batches[batchID]
	if !ok {
		return ErrBatchNotFound
	}

	switch batch.state {
	case BatchDurable:
		if batch.acked || c.batchAllAckedLocked(batch) {
			return ErrAlreadyAcked
		}
		return ErrAlreadyDurable
	case BatchFailed:
		return nil
	case BatchOpen, BatchSealed:
		c.failBatchLocked(batch, reason)
		return nil
	default:
		return ErrOutOfOrder
	}
}

// Ack confirms every durable waiter up to the given position.
func (c *GroupCommitCoordinator) Ack(position uint64) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if position <= c.lastAckPosition || position > c.lastPosition {
		return nil, ErrOutOfOrder
	}

	batches := make([]*commitBatch, 0, len(c.batches))
	for _, batch := range c.batches {
		if batch.state == BatchDurable && batch.position > c.lastAckPosition && batch.position <= position {
			batches = append(batches, batch)
		}
	}
	sort.Slice(batches, func(i, j int) bool {
		if batches[i].position == batches[j].position {
			return batches[i].id < batches[j].id
		}
		return batches[i].position < batches[j].position
	})

	acked := make([]string, 0)
	for _, batch := range batches {
		for _, id := range batch.items {
			waiter, ok := c.waiters[id]
			if !ok || waiter.Status != WaiterDurable {
				continue
			}
			waiter.Status = WaiterAcked
			acked = append(acked, id)
			c.ackedWaiters++
		}
		batch.acked = c.batchAllAckedLocked(batch)
	}
	c.lastAckPosition = position
	return acked, nil
}

// Cancel removes one waiter that has not entered the durable phase.
func (c *GroupCommitCoordinator) Cancel(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	waiter, ok := c.waiters[id]
	if !ok || waiter.Status != WaiterPending {
		return ErrUnknownWaiter
	}
	batch := c.batches[waiter.Batch]
	if batch == nil || batch.state != BatchOpen {
		return ErrUnknownWaiter
	}

	for i, itemID := range batch.items {
		if itemID == id {
			batch.items = append(batch.items[:i], batch.items[i+1:]...)
			break
		}
	}
	batch.bytes -= waiter.Size
	delete(c.waiters, id)

	if len(batch.items) == 0 {
		c.removeBatchLocked(batch)
	}
	return nil
}

// Stats returns a copy of the coordinator counters.
func (c *GroupCommitCoordinator) Stats() CommitStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	pending := 0
	for _, waiter := range c.waiters {
		if waiter.Status == WaiterPending || waiter.Status == WaiterDurable {
			pending++
		}
	}

	return CommitStats{
		Submitted:      c.submitted,
		SealedBatches:  c.sealedBatches,
		DurableBatches: c.durableBatches,
		FailedBatches:  c.failedBatches,
		AckedWaiters:   c.ackedWaiters,
		LastPosition:   c.lastPosition,
		PendingWaiters: pending,
		OpenBatches:    c.activeBatches,
	}
}

// Batch returns one batch by identifier.
func (c *GroupCommitCoordinator) Batch(batchID uint64) (BatchInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	batch, ok := c.batches[batchID]
	if !ok {
		return BatchInfo{}, false
	}
	return BatchInfo{
		ID:       batch.id,
		State:    batch.state,
		Items:    len(batch.items),
		Bytes:    batch.bytes,
		Position: batch.position,
	}, true
}

// Waiter returns one live waiter by identifier.
func (c *GroupCommitCoordinator) Waiter(id string) (CommitWaiter, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	waiter, ok := c.waiters[id]
	if !ok {
		return CommitWaiter{}, false
	}
	return *waiter, true
}

type snapshotBatch struct {
	ID       uint64   `json:"id"`
	State    string   `json:"state"`
	Items    []string `json:"items,omitempty"`
	Bytes    int      `json:"bytes"`
	Position uint64   `json:"position"`
	Acked    bool     `json:"acked,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

type snapshotWaiter struct {
	ID       string `json:"id"`
	Size     int    `json:"size"`
	Batch    uint64 `json:"batch"`
	Position uint64 `json:"position"`
	Status   string `json:"status"`
}

type coordinatorSnapshot struct {
	Version         int              `json:"version"`
	NextBatchID     uint64           `json:"next_batch_id"`
	LastPosition    uint64           `json:"last_position"`
	LastAckPosition uint64           `json:"last_ack_position"`
	Submitted       uint64           `json:"submitted"`
	SealedBatches   uint64           `json:"sealed_batches"`
	DurableBatches  uint64           `json:"durable_batches"`
	FailedBatches   uint64           `json:"failed_batches"`
	AckedWaiters    uint64           `json:"acked_waiters"`
	Batches         []snapshotBatch  `json:"batches,omitempty"`
	Waiters         []snapshotWaiter `json:"waiters,omitempty"`
}

// Snapshot serialises open batches, waiters and the durable position.
func (c *GroupCommitCoordinator) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	state := coordinatorSnapshot{
		Version:         snapshotVersion,
		NextBatchID:     c.nextBatchID,
		LastPosition:    c.lastPosition,
		LastAckPosition: c.lastAckPosition,
		Submitted:       c.submitted,
		SealedBatches:   c.sealedBatches,
		DurableBatches:  c.durableBatches,
		FailedBatches:   c.failedBatches,
		AckedWaiters:    c.ackedWaiters,
	}

	for _, id := range c.order {
		batch := c.batches[id]
		if batch == nil {
			continue
		}
		items := append([]string(nil), batch.items...)
		state.Batches = append(state.Batches, snapshotBatch{
			ID:       batch.id,
			State:    batch.state,
			Items:    items,
			Bytes:    batch.bytes,
			Position: batch.position,
			Acked:    batch.acked,
			Reason:   batch.reason,
		})
		for _, itemID := range batch.items {
			waiter := c.waiters[itemID]
			if waiter == nil {
				continue
			}
			state.Waiters = append(state.Waiters, snapshotWaiter{
				ID:       waiter.ID,
				Size:     waiter.Size,
				Batch:    waiter.Batch,
				Position: waiter.Position,
				Status:   waiter.Status,
			})
		}
	}

	return json.Marshal(state)
}

// Restore replaces coordinator state from a snapshot payload.
func (c *GroupCommitCoordinator) Restore(data []byte) error {
	var state coordinatorSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}

	restored, err := c.buildRestoredState(state)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if state.LastPosition < c.lastPosition ||
		state.LastAckPosition < c.lastAckPosition ||
		state.NextBatchID < c.nextBatchID {
		return ErrBadSnapshot
	}

	c.batches = restored.batches
	c.order = restored.order
	c.waiters = restored.waiters
	c.openBatchID = restored.openBatchID
	c.nextBatchID = restored.nextBatchID
	c.lastPosition = restored.lastPosition
	c.lastAckPosition = restored.lastAckPosition
	c.submitted = restored.submitted
	c.sealedBatches = restored.sealedBatches
	c.durableBatches = restored.durableBatches
	c.failedBatches = restored.failedBatches
	c.ackedWaiters = restored.ackedWaiters
	c.activeBatches = restored.activeBatches
	return nil
}

type restoredState struct {
	batches map[uint64]*commitBatch
	order   []uint64
	waiters map[string]*CommitWaiter

	openBatchID uint64
	nextBatchID uint64

	lastPosition    uint64
	lastAckPosition uint64

	submitted      uint64
	sealedBatches  uint64
	durableBatches uint64
	failedBatches  uint64
	ackedWaiters   uint64
	activeBatches  int
}

func (c *GroupCommitCoordinator) buildRestoredState(state coordinatorSnapshot) (*restoredState, error) {
	if state.Version != snapshotVersion || state.NextBatchID == 0 || state.LastAckPosition > state.LastPosition {
		return nil, ErrBadSnapshot
	}
	if state.Submitted < uint64(len(state.Waiters)) {
		return nil, ErrBadSnapshot
	}
	if state.AckedWaiters > state.Submitted {
		return nil, ErrBadSnapshot
	}

	waiterSizes := make(map[string]int, len(state.Waiters))
	for _, item := range state.Waiters {
		if item.ID == "" || item.Size <= 0 || item.Size > c.cfg.MaxItemBytes {
			return nil, ErrBadSnapshot
		}
		if _, exists := waiterSizes[item.ID]; exists {
			return nil, ErrBadSnapshot
		}
		waiterSizes[item.ID] = item.Size
	}

	restored := &restoredState{
		batches:         make(map[uint64]*commitBatch, len(state.Batches)),
		waiters:         make(map[string]*CommitWaiter, len(state.Waiters)),
		nextBatchID:     state.NextBatchID,
		lastPosition:    state.LastPosition,
		lastAckPosition: state.LastAckPosition,
		submitted:       state.Submitted,
		sealedBatches:   state.SealedBatches,
		durableBatches:  state.DurableBatches,
		failedBatches:   state.FailedBatches,
		ackedWaiters:    state.AckedWaiters,
	}

	var maxBatchID uint64
	var durableCount uint64
	var failedCount uint64
	var sealedLikeCount uint64
	positions := make(map[uint64]struct{})
	itemSeen := make(map[string]struct{})

	for _, item := range state.Batches {
		if item.ID == 0 || item.Bytes < 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.batches[item.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if item.ID > maxBatchID {
			maxBatchID = item.ID
		}
		if len(item.Items) > c.cfg.MaxBatchItems {
			return nil, ErrBadSnapshot
		}

		batch := &commitBatch{
			id:       item.ID,
			state:    item.State,
			items:    append([]string(nil), item.Items...),
			bytes:    item.Bytes,
			position: item.Position,
			acked:    item.Acked,
			reason:   item.Reason,
		}

		batchBytes := 0
		for _, itemID := range batch.items {
			size, exists := waiterSizes[itemID]
			if !exists {
				return nil, ErrBadSnapshot
			}
			batchBytes += size
		}
		if batchBytes != batch.bytes {
			return nil, ErrBadSnapshot
		}

		switch item.State {
		case BatchOpen, BatchSealed:
			if len(batch.items) == 0 || batch.bytes <= 0 || batch.position != 0 || batch.acked {
				return nil, ErrBadSnapshot
			}
			oversizedSingle := len(batch.items) == 1 && waiterSizes[batch.items[0]] > c.cfg.MaxBatchBytes
			if batch.bytes > c.cfg.MaxBatchBytes && (item.State == BatchOpen || !oversizedSingle) {
				return nil, ErrBadSnapshot
			}
			restored.activeBatches++
			if item.State == BatchOpen {
				if restored.openBatchID != 0 {
					return nil, ErrBadSnapshot
				}
				restored.openBatchID = item.ID
			} else {
				sealedLikeCount++
			}
		case BatchDurable:
			if len(batch.items) == 0 || batch.bytes <= 0 || batch.position == 0 || batch.position > state.LastPosition {
				return nil, ErrBadSnapshot
			}
			if batch.bytes > c.cfg.MaxBatchBytes &&
				!(len(batch.items) == 1 && waiterSizes[batch.items[0]] > c.cfg.MaxBatchBytes) {
				return nil, ErrBadSnapshot
			}
			if _, exists := positions[batch.position]; exists {
				return nil, ErrBadSnapshot
			}
			positions[batch.position] = struct{}{}
			durableCount++
			sealedLikeCount++
		case BatchFailed:
			if len(batch.items) != 0 || batch.bytes != 0 || batch.position != 0 || batch.acked {
				return nil, ErrBadSnapshot
			}
			failedCount++
		default:
			return nil, ErrBadSnapshot
		}

		for _, itemID := range batch.items {
			if itemID == "" {
				return nil, ErrBadSnapshot
			}
			if _, exists := itemSeen[itemID]; exists {
				return nil, ErrBadSnapshot
			}
			itemSeen[itemID] = struct{}{}
		}
		restored.batches[item.ID] = batch
		restored.order = append(restored.order, item.ID)
	}

	if maxBatchID >= state.NextBatchID {
		return nil, ErrBadSnapshot
	}
	if durableCount != state.DurableBatches || durableCount != state.LastPosition {
		return nil, ErrBadSnapshot
	}
	if failedCount != state.FailedBatches {
		return nil, ErrBadSnapshot
	}
	if state.SealedBatches < sealedLikeCount {
		return nil, ErrBadSnapshot
	}
	if state.SealedBatches > state.Submitted {
		return nil, ErrBadSnapshot
	}
	if restored.activeBatches > c.cfg.MaxOpenBatches || len(state.Waiters) > c.cfg.MaxWaiters {
		return nil, ErrBadSnapshot
	}
	for position := uint64(1); position <= state.LastPosition; position++ {
		if _, exists := positions[position]; !exists {
			return nil, ErrBadSnapshot
		}
	}

	for _, item := range state.Waiters {
		if _, exists := itemSeen[item.ID]; !exists {
			return nil, ErrBadSnapshot
		}
		batch := restored.batches[item.Batch]
		if batch == nil || batch.position != item.Position {
			return nil, ErrBadSnapshot
		}

		switch batch.state {
		case BatchOpen, BatchSealed:
			if item.Status != WaiterPending || item.Position != 0 {
				return nil, ErrBadSnapshot
			}
		case BatchDurable:
			wantStatus := WaiterDurable
			if batch.acked {
				wantStatus = WaiterAcked
			}
			if item.Status != wantStatus || item.Position == 0 {
				return nil, ErrBadSnapshot
			}
			if (batch.position <= state.LastAckPosition) != batch.acked {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}

		restored.waiters[item.ID] = &CommitWaiter{
			ID:       item.ID,
			Size:     item.Size,
			Batch:    item.Batch,
			Position: item.Position,
			Status:   item.Status,
		}
	}

	if len(restored.waiters) != len(itemSeen) {
		return nil, ErrBadSnapshot
	}

	var acked uint64
	for itemID := range itemSeen {
		waiter := restored.waiters[itemID]
		if waiter == nil {
			return nil, ErrBadSnapshot
		}
		batch := restored.batches[waiter.Batch]
		if batch == nil {
			return nil, ErrBadSnapshot
		}
		found := false
		for _, batchItem := range batch.items {
			if batchItem == itemID {
				found = true
				break
			}
		}
		if !found {
			return nil, ErrBadSnapshot
		}
		if waiter.Status == WaiterAcked {
			acked++
		}
	}
	if acked != state.AckedWaiters {
		return nil, ErrBadSnapshot
	}

	sort.Slice(restored.order, func(i, j int) bool { return restored.order[i] < restored.order[j] })
	for i := 1; i < len(restored.order); i++ {
		if restored.order[i] == restored.order[i-1] {
			return nil, ErrBadSnapshot
		}
	}
	return restored, nil
}

func (c *GroupCommitCoordinator) openBatchLocked() *commitBatch {
	if c.openBatchID == 0 {
		return nil
	}
	batch := c.batches[c.openBatchID]
	if batch == nil || batch.state != BatchOpen {
		c.openBatchID = 0
		return nil
	}
	return batch
}

func (c *GroupCommitCoordinator) newBatchLocked() *commitBatch {
	batch := &commitBatch{id: c.nextBatchID, state: BatchOpen}
	c.nextBatchID++
	c.batches[batch.id] = batch
	c.order = append(c.order, batch.id)
	c.openBatchID = batch.id
	c.activeBatches++
	return batch
}

func (c *GroupCommitCoordinator) addWaiterLocked(batch *commitBatch, req CommitRequest) *CommitWaiter {
	waiter := &CommitWaiter{
		ID:     req.ID,
		Size:   req.Size,
		Batch:  batch.id,
		Status: WaiterPending,
	}
	batch.items = append(batch.items, req.ID)
	batch.bytes += req.Size
	c.waiters[req.ID] = waiter
	c.submitted++
	return waiter
}

func (c *GroupCommitCoordinator) sealBatchLocked(batch *commitBatch) {
	if batch == nil || batch.state != BatchOpen {
		return
	}
	batch.state = BatchSealed
	if c.openBatchID == batch.id {
		c.openBatchID = 0
	}
	c.sealedBatches++
}

func (c *GroupCommitCoordinator) commitBatchLocked(batch *commitBatch) (CommitResult, error) {
	if batch.state != BatchSealed {
		return CommitResult{}, ErrOutOfOrder
	}

	c.lastPosition++
	batch.state = BatchDurable
	batch.position = c.lastPosition
	for _, id := range batch.items {
		if waiter := c.waiters[id]; waiter != nil {
			waiter.Position = batch.position
			waiter.Status = WaiterDurable
		}
	}
	c.durableBatches++
	if c.activeBatches > 0 {
		c.activeBatches--
	}
	return CommitResult{Batch: batch.id, Position: batch.position}, nil
}

func (c *GroupCommitCoordinator) failBatchLocked(batch *commitBatch, reason string) {
	for _, id := range batch.items {
		delete(c.waiters, id)
	}
	batch.items = nil
	batch.bytes = 0
	batch.position = 0
	batch.state = BatchFailed
	batch.reason = reason
	batch.acked = false
	if c.openBatchID == batch.id {
		c.openBatchID = 0
	}
	if c.activeBatches > 0 {
		c.activeBatches--
	}
	c.failedBatches++
}

func (c *GroupCommitCoordinator) removeBatchLocked(batch *commitBatch) {
	if batch == nil {
		return
	}
	if batch.state == BatchOpen || batch.state == BatchSealed {
		if c.activeBatches > 0 {
			c.activeBatches--
		}
	}
	if c.openBatchID == batch.id {
		c.openBatchID = 0
	}
	delete(c.batches, batch.id)
	for i, id := range c.order {
		if id == batch.id {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

func (c *GroupCommitCoordinator) batchAllAckedLocked(batch *commitBatch) bool {
	if batch == nil || batch.state != BatchDurable || len(batch.items) == 0 {
		return false
	}
	for _, id := range batch.items {
		waiter := c.waiters[id]
		if waiter == nil || waiter.Status != WaiterAcked {
			return false
		}
	}
	return true
}
