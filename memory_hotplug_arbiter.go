package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
)

var (
	ErrInvalidLayout  = errors.New("invalid memory layout")
	ErrInvalidBlock   = errors.New("invalid memory block")
	ErrBlockExists    = errors.New("memory block already exists")
	ErrBlockNotFound  = errors.New("memory block not found")
	ErrSlotInUse      = errors.New("memory slot already occupied")
	ErrSlotOutOfRange = errors.New("memory slot out of range")
	ErrSizeMismatch   = errors.New("memory block size does not match layout")
	ErrNUMAUnknown    = errors.New("unknown numa node")
	ErrNUMAExceeded   = errors.New("numa node capacity exceeded")
	ErrBlockLimit     = errors.New("memory block limit reached")
	ErrPendingLimit   = errors.New("pending hotplug operation limit reached")
	ErrOpInProgress   = errors.New("hotplug operation already in progress")
	ErrOpNotFound     = errors.New("hotplug operation not found")
	ErrNoPendingOp    = errors.New("no pending hotplug operation")
	ErrInvalidState   = errors.New("invalid memory block state")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Memory block lifecycle states.
const (
	BlockOffline        = "offline"
	BlockPendingOnline  = "pending_online"
	BlockOnline         = "online"
	BlockPendingOffline = "pending_offline"
	BlockRemoved        = "removed"
	BlockFailed         = "failed"
)

// Hotplug operation kinds and states.
const (
	OpAdd    = "add"
	OpRemove = "remove"

	OpPending  = "pending"
	OpApplied  = "applied"
	OpCanceled = "canceled"
)

// LayoutConfig fixes the memory geometry of one virtual machine.
type LayoutConfig struct {
	BlockSizeBytes int64
	Slots          int
	MaxBlocks      int
	MaxPending     int
	NUMACapacity   map[int]int
}

// BlockSpec describes one memory block of the initial layout.
type BlockSpec struct {
	ID        string
	Slot      int
	NUMA      int
	SizeBytes int64
}

// MemoryBlock is one DIMM style memory block and its slot assignment.
type MemoryBlock struct {
	ID        string
	Slot      int
	NUMA      int
	SizeBytes int64
	State     string
}

// HotplugOp tracks one add or remove request waiting for guest confirmation.
type HotplugOp struct {
	ID      string
	BlockID string
	Kind    string
	State   string
}

// LayoutStats reports the current memory geometry to operators.
type LayoutStats struct {
	TotalBlocks    int
	OnlineBlocks   int
	PendingOps     int
	AvailableBytes int64
	FreeSlots      int
}

// MemoryHotplugArbiter arbitrates block hotplug on a single virtual machine.
type MemoryHotplugArbiter struct {
	mu sync.RWMutex

	cfg LayoutConfig

	blocks     map[string]MemoryBlock
	ops        map[string]HotplugOp
	blockOps   map[string]string
	opOrder    []string
	slotOwners map[int]string
	usedIDs    map[string]struct{}
	nextOpID   uint64
}

type snapshotDocument struct {
	Version    int           `json:"version"`
	NextOpID   uint64        `json:"next_op_id"`
	Blocks     []MemoryBlock `json:"blocks"`
	Operations []HotplugOp   `json:"operations"`
	UsedIDs    []string      `json:"used_ids"`
}

// NewMemoryHotplugArbiter validates the layout and builds an empty arbiter.
func NewMemoryHotplugArbiter(cfg LayoutConfig) (*MemoryHotplugArbiter, error) {
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &MemoryHotplugArbiter{
		cfg:        normalized,
		blocks:     make(map[string]MemoryBlock),
		ops:        make(map[string]HotplugOp),
		blockOps:   make(map[string]string),
		slotOwners: make(map[int]string),
		usedIDs:    make(map[string]struct{}),
		nextOpID:   1,
	}, nil
}

// InitLayout seeds the initial online blocks of the virtual machine.
func (a *MemoryHotplugArbiter) InitLayout(blocks []BlockSpec) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(blocks) > a.cfg.MaxBlocks {
		return ErrBlockLimit
	}

	nextBlocks := make(map[string]MemoryBlock, len(blocks))
	nextSlots := make(map[int]string, len(blocks))
	nextUsed := make(map[string]struct{}, len(blocks))
	nextNUMAUsage := make(map[int]int)

	for _, spec := range blocks {
		if spec.ID == "" {
			return ErrInvalidBlock
		}
		if spec.SizeBytes != a.cfg.BlockSizeBytes {
			return ErrSizeMismatch
		}
		if spec.Slot < 0 || spec.Slot >= a.cfg.Slots {
			return ErrSlotOutOfRange
		}
		if _, exists := nextBlocks[spec.ID]; exists {
			return ErrBlockExists
		}
		if _, occupied := nextSlots[spec.Slot]; occupied {
			return ErrSlotInUse
		}
		capacity, exists := a.cfg.NUMACapacity[spec.NUMA]
		if !exists {
			return ErrNUMAUnknown
		}
		if nextNUMAUsage[spec.NUMA] >= capacity {
			return ErrNUMAExceeded
		}

		nextBlocks[spec.ID] = MemoryBlock{
			ID:        spec.ID,
			Slot:      spec.Slot,
			NUMA:      spec.NUMA,
			SizeBytes: a.cfg.BlockSizeBytes,
			State:     BlockOnline,
		}
		nextSlots[spec.Slot] = spec.ID
		nextUsed[spec.ID] = struct{}{}
		nextNUMAUsage[spec.NUMA]++
	}

	a.blocks = nextBlocks
	a.ops = make(map[string]HotplugOp)
	a.blockOps = make(map[string]string)
	a.opOrder = nil
	a.slotOwners = nextSlots
	a.usedIDs = nextUsed
	a.nextOpID = 1
	return nil
}

// RequestAddBlock asks the guest to add one block in the given slot and node.
func (a *MemoryHotplugArbiter) RequestAddBlock(id string, slot, numa int) (HotplugOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if id == "" {
		return HotplugOp{}, ErrInvalidBlock
	}
	if op, ok := a.activeOperationForBlockLocked(id); ok {
		return op, ErrOpInProgress
	}
	if _, used := a.usedIDs[id]; used {
		return HotplugOp{}, ErrBlockExists
	}
	if len(a.slotOwners) >= a.cfg.MaxBlocks {
		return HotplugOp{}, ErrBlockLimit
	}
	if len(a.ops) >= a.cfg.MaxPending {
		return HotplugOp{}, ErrPendingLimit
	}
	if slot < 0 || slot >= a.cfg.Slots {
		return HotplugOp{}, ErrSlotOutOfRange
	}
	if _, occupied := a.slotOwners[slot]; occupied {
		return HotplugOp{}, ErrSlotInUse
	}
	capacity, exists := a.cfg.NUMACapacity[numa]
	if !exists {
		return HotplugOp{}, ErrNUMAUnknown
	}
	if a.numaUsageLocked(numa) >= capacity {
		return HotplugOp{}, ErrNUMAExceeded
	}

	op := HotplugOp{
		ID:      a.newOpIDLocked(),
		BlockID: id,
		Kind:    OpAdd,
		State:   OpPending,
	}
	a.blocks[id] = MemoryBlock{
		ID:        id,
		Slot:      slot,
		NUMA:      numa,
		SizeBytes: a.cfg.BlockSizeBytes,
		State:     BlockPendingOnline,
	}
	a.slotOwners[slot] = id
	a.usedIDs[id] = struct{}{}
	a.ops[op.ID] = op
	a.blockOps[id] = op.ID
	a.opOrder = append(a.opOrder, op.ID)
	return op, nil
}

// RequestRemoveBlock asks the guest to release one online block.
func (a *MemoryHotplugArbiter) RequestRemoveBlock(id string) (HotplugOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	block, exists := a.blocks[id]
	if !exists {
		return HotplugOp{}, ErrBlockNotFound
	}
	if op, ok := a.activeOperationForBlockLocked(id); ok {
		return op, ErrOpInProgress
	}
	if block.State != BlockOnline {
		return HotplugOp{}, ErrInvalidState
	}
	if len(a.ops) >= a.cfg.MaxPending {
		return HotplugOp{}, ErrPendingLimit
	}

	op := HotplugOp{
		ID:      a.newOpIDLocked(),
		BlockID: id,
		Kind:    OpRemove,
		State:   OpPending,
	}
	block.State = BlockPendingOffline
	a.blocks[id] = block
	a.ops[op.ID] = op
	a.blockOps[id] = op.ID
	a.opOrder = append(a.opOrder, op.ID)
	return op, nil
}

// ConfirmGuest records the guest verdict for a pending hotplug operation.
func (a *MemoryHotplugArbiter) ConfirmGuest(opID string, accepted bool) (MemoryBlock, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	op, exists := a.ops[opID]
	if !exists {
		return MemoryBlock{}, ErrOpNotFound
	}
	block, exists := a.blocks[op.BlockID]
	if !exists {
		return MemoryBlock{}, ErrInvalidState
	}

	switch op.Kind {
	case OpAdd:
		if block.State != BlockPendingOnline {
			return MemoryBlock{}, ErrInvalidState
		}
		if accepted {
			block.State = BlockOnline
			a.blocks[op.BlockID] = block
		} else {
			block.State = BlockFailed
			a.blocks[op.BlockID] = block
			a.releaseSlotLocked(block)
		}
	case OpRemove:
		if block.State != BlockPendingOffline {
			return MemoryBlock{}, ErrInvalidState
		}
		if accepted {
			block.State = BlockRemoved
			a.releaseSlotLocked(block)
			delete(a.blocks, op.BlockID)
		} else {
			block.State = BlockOnline
			a.blocks[op.BlockID] = block
		}
	default:
		return MemoryBlock{}, ErrInvalidState
	}

	a.finishOperationLocked(op.ID)
	return block, nil
}

// Block returns one block by identifier.
func (a *MemoryHotplugArbiter) Block(id string) (MemoryBlock, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	block, ok := a.blocks[id]
	return block, ok
}

// SetNUMANode changes the numa ownership of one online block.
func (a *MemoryHotplugArbiter) SetNUMANode(id string, numa int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	block, exists := a.blocks[id]
	if !exists {
		return ErrBlockNotFound
	}
	if block.State != BlockOnline {
		return ErrInvalidState
	}
	capacity, exists := a.cfg.NUMACapacity[numa]
	if !exists {
		return ErrNUMAUnknown
	}
	if block.NUMA == numa {
		return nil
	}
	if a.numaUsageLocked(numa) >= capacity {
		return ErrNUMAExceeded
	}

	block.NUMA = numa
	a.blocks[id] = block
	return nil
}

// CancelOperation aborts one pending hotplug operation.
func (a *MemoryHotplugArbiter) CancelOperation(opID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	op, exists := a.ops[opID]
	if !exists {
		return ErrOpNotFound
	}
	block, exists := a.blocks[op.BlockID]
	if !exists {
		return ErrInvalidState
	}
	if err := a.rollbackOperationLocked(op, block); err != nil {
		return err
	}
	a.finishOperationLocked(op.ID)
	return nil
}

// RollbackPending reverts the unconfirmed change of one block.
func (a *MemoryHotplugArbiter) RollbackPending(id string) (MemoryBlock, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	block, exists := a.blocks[id]
	if !exists {
		return MemoryBlock{}, ErrBlockNotFound
	}
	op, exists := a.activeOperationForBlockLocked(id)
	if !exists {
		return MemoryBlock{}, ErrNoPendingOp
	}
	if err := a.rollbackOperationLocked(op, block); err != nil {
		return MemoryBlock{}, err
	}
	a.finishOperationLocked(op.ID)
	block, _ = a.blocks[id]
	return block, nil
}

// PendingOperations lists the operations still waiting for the guest.
func (a *MemoryHotplugArbiter) PendingOperations() []HotplugOp {
	a.mu.RLock()
	defer a.mu.RUnlock()

	result := make([]HotplugOp, 0, len(a.ops))
	for _, opID := range a.opOrder {
		if op, exists := a.ops[opID]; exists {
			result = append(result, op)
		}
	}
	return result
}

// Stats reports block, slot and memory usage counters.
func (a *MemoryHotplugArbiter) Stats() LayoutStats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stats := LayoutStats{
		PendingOps: len(a.ops),
		FreeSlots:  a.cfg.Slots - len(a.slotOwners),
	}
	for _, block := range a.blocks {
		switch block.State {
		case BlockOnline:
			stats.TotalBlocks++
			stats.OnlineBlocks++
			stats.AvailableBytes += block.SizeBytes
		case BlockPendingOffline:
			stats.TotalBlocks++
			stats.OnlineBlocks++
			stats.AvailableBytes += block.SizeBytes
		case BlockPendingOnline:
			stats.TotalBlocks++
		}
	}
	return stats
}

// Snapshot serialises blocks, slots and confirmation states.
func (a *MemoryHotplugArbiter) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	doc := snapshotDocument{
		Version:    1,
		NextOpID:   a.nextOpID,
		Blocks:     make([]MemoryBlock, 0, len(a.blocks)),
		Operations: make([]HotplugOp, 0, len(a.ops)),
		UsedIDs:    make([]string, 0, len(a.usedIDs)),
	}
	for _, block := range a.blocks {
		doc.Blocks = append(doc.Blocks, block)
	}
	for _, opID := range a.opOrder {
		if op, exists := a.ops[opID]; exists {
			doc.Operations = append(doc.Operations, op)
		}
	}
	for id := range a.usedIDs {
		doc.UsedIDs = append(doc.UsedIDs, id)
	}
	sort.Slice(doc.Blocks, func(i, j int) bool { return doc.Blocks[i].ID < doc.Blocks[j].ID })
	sort.Strings(doc.UsedIDs)

	data, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("snapshot encode: %w", err)
	}
	return data, nil
}

// Restore replaces the memory layout from a snapshot payload.
func (a *MemoryHotplugArbiter) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}
	var doc snapshotDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: trailing data", ErrBadSnapshot)
	}
	if doc.Version != 1 || doc.NextOpID == 0 {
		return fmt.Errorf("%w: invalid version or operation sequence", ErrBadSnapshot)
	}

	opsByBlock := make(map[string]HotplugOp, len(doc.Operations))
	opIDs := make(map[string]struct{}, len(doc.Operations))
	if len(doc.Operations) > a.cfg.MaxPending {
		return fmt.Errorf("%w: too many pending operations", ErrBadSnapshot)
	}
	for _, op := range doc.Operations {
		if op.ID == "" || op.BlockID == "" || op.State != OpPending {
			return fmt.Errorf("%w: invalid pending operation", ErrBadSnapshot)
		}
		if op.Kind != OpAdd && op.Kind != OpRemove {
			return fmt.Errorf("%w: invalid operation kind", ErrBadSnapshot)
		}
		if _, duplicate := opIDs[op.ID]; duplicate {
			return fmt.Errorf("%w: duplicate operation id", ErrBadSnapshot)
		}
		if _, duplicate := opsByBlock[op.BlockID]; duplicate {
			return fmt.Errorf("%w: duplicate operation for block", ErrBadSnapshot)
		}
		opIDs[op.ID] = struct{}{}
		opsByBlock[op.BlockID] = op
	}

	nextBlocks := make(map[string]MemoryBlock, len(doc.Blocks))
	nextSlots := make(map[int]string, len(doc.Blocks))
	nextUsed := make(map[string]struct{}, len(doc.Blocks)+len(doc.UsedIDs))
	nextNUMAUsage := make(map[int]int)
	matchedOps := 0

	for _, original := range doc.Blocks {
		if original.ID == "" {
			return fmt.Errorf("%w: empty block id", ErrBadSnapshot)
		}
		if original.SizeBytes != a.cfg.BlockSizeBytes {
			return fmt.Errorf("%w: block size mismatch", ErrBadSnapshot)
		}
		if original.Slot < 0 || original.Slot >= a.cfg.Slots {
			return fmt.Errorf("%w: block slot out of range", ErrBadSnapshot)
		}
		if _, duplicate := nextBlocks[original.ID]; duplicate {
			return fmt.Errorf("%w: duplicate block id", ErrBadSnapshot)
		}
		if _, exists := a.cfg.NUMACapacity[original.NUMA]; !exists {
			return fmt.Errorf("%w: unknown numa node", ErrBadSnapshot)
		}

		block := original
		switch original.State {
		case BlockPendingOnline:
			op, exists := opsByBlock[original.ID]
			if !exists || op.Kind != OpAdd {
				return fmt.Errorf("%w: pending add has no matching operation", ErrBadSnapshot)
			}
			block.State = BlockFailed
			matchedOps++
		case BlockPendingOffline:
			op, exists := opsByBlock[original.ID]
			if !exists || op.Kind != OpRemove {
				return fmt.Errorf("%w: pending remove has no matching operation", ErrBadSnapshot)
			}
			block.State = BlockOnline
			matchedOps++
		case BlockOnline, BlockFailed:
			if _, exists := opsByBlock[original.ID]; exists {
				return fmt.Errorf("%w: operation targets non-pending block", ErrBadSnapshot)
			}
		default:
			return fmt.Errorf("%w: invalid block state", ErrBadSnapshot)
		}

		if occupiesSlot(block.State) {
			if _, occupied := nextSlots[block.Slot]; occupied {
				return fmt.Errorf("%w: duplicate occupied slot", ErrBadSnapshot)
			}
			nextSlots[block.Slot] = block.ID
			capacity := a.cfg.NUMACapacity[block.NUMA]
			if nextNUMAUsage[block.NUMA] >= capacity {
				return fmt.Errorf("%w: numa capacity exceeded", ErrBadSnapshot)
			}
			nextNUMAUsage[block.NUMA]++
		}
		nextBlocks[block.ID] = block
		nextUsed[block.ID] = struct{}{}
	}
	if matchedOps != len(doc.Operations) {
		return fmt.Errorf("%w: operation targets no pending block", ErrBadSnapshot)
	}
	if len(nextSlots) > a.cfg.MaxBlocks {
		return fmt.Errorf("%w: block limit exceeded", ErrBadSnapshot)
	}

	seenSnapshotUsed := make(map[string]struct{}, len(doc.UsedIDs))
	for _, id := range doc.UsedIDs {
		if id == "" {
			return fmt.Errorf("%w: empty used block id", ErrBadSnapshot)
		}
		if _, duplicate := seenSnapshotUsed[id]; duplicate {
			return fmt.Errorf("%w: duplicate used block id", ErrBadSnapshot)
		}
		seenSnapshotUsed[id] = struct{}{}
		nextUsed[id] = struct{}{}
	}

	a.blocks = nextBlocks
	a.ops = make(map[string]HotplugOp)
	a.blockOps = make(map[string]string)
	a.opOrder = nil
	a.slotOwners = nextSlots
	a.usedIDs = nextUsed
	a.nextOpID = doc.NextOpID
	return nil
}

func normalizeConfig(cfg LayoutConfig) (LayoutConfig, error) {
	if cfg.BlockSizeBytes <= 0 || cfg.Slots <= 0 || cfg.MaxBlocks <= 0 ||
		cfg.MaxPending <= 0 || len(cfg.NUMACapacity) == 0 || cfg.MaxBlocks > cfg.Slots {
		return LayoutConfig{}, ErrInvalidLayout
	}
	capacity := make(map[int]int, len(cfg.NUMACapacity))
	for node, blocks := range cfg.NUMACapacity {
		if node < 0 || blocks <= 0 {
			return LayoutConfig{}, ErrInvalidLayout
		}
		capacity[node] = blocks
	}
	cfg.NUMACapacity = capacity
	return cfg, nil
}

func occupiesSlot(state string) bool {
	return state == BlockOnline || state == BlockPendingOnline || state == BlockPendingOffline
}

func (a *MemoryHotplugArbiter) activeOperationForBlockLocked(id string) (HotplugOp, bool) {
	opID, exists := a.blockOps[id]
	if !exists {
		return HotplugOp{}, false
	}
	op, exists := a.ops[opID]
	return op, exists
}

func (a *MemoryHotplugArbiter) newOpIDLocked() string {
	id := fmt.Sprintf("op-%d", a.nextOpID)
	a.nextOpID++
	return id
}

func (a *MemoryHotplugArbiter) numaUsageLocked(numa int) int {
	usage := 0
	for _, block := range a.blocks {
		if block.NUMA == numa && occupiesSlot(block.State) {
			usage++
		}
	}
	return usage
}

func (a *MemoryHotplugArbiter) releaseSlotLocked(block MemoryBlock) {
	if owner, exists := a.slotOwners[block.Slot]; exists && owner == block.ID {
		delete(a.slotOwners, block.Slot)
	}
}

func (a *MemoryHotplugArbiter) rollbackOperationLocked(op HotplugOp, block MemoryBlock) error {
	switch op.Kind {
	case OpAdd:
		if block.State != BlockPendingOnline {
			return ErrInvalidState
		}
		block.State = BlockFailed
		a.blocks[block.ID] = block
		a.releaseSlotLocked(block)
	case OpRemove:
		if block.State != BlockPendingOffline {
			return ErrInvalidState
		}
		block.State = BlockOnline
		a.blocks[block.ID] = block
	default:
		return ErrInvalidState
	}
	return nil
}

func (a *MemoryHotplugArbiter) finishOperationLocked(opID string) {
	op, exists := a.ops[opID]
	if !exists {
		return
	}
	delete(a.ops, opID)
	if current, exists := a.blockOps[op.BlockID]; exists && current == opID {
		delete(a.blockOps, op.BlockID)
	}
	for i, id := range a.opOrder {
		if id == opID {
			a.opOrder = append(a.opOrder[:i], a.opOrder[i+1:]...)
			break
		}
	}
}
