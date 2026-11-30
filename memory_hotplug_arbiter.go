package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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
	cfg LayoutConfig
}

// NewMemoryHotplugArbiter validates the layout and builds an empty arbiter.
func NewMemoryHotplugArbiter(cfg LayoutConfig) (*MemoryHotplugArbiter, error) {
	return &MemoryHotplugArbiter{cfg: cfg}, nil
}

// InitLayout seeds the initial online blocks of the virtual machine.
func (a *MemoryHotplugArbiter) InitLayout(blocks []BlockSpec) error {
	return errNotImplemented
}

// RequestAddBlock asks the guest to add one block in the given slot and node.
func (a *MemoryHotplugArbiter) RequestAddBlock(id string, slot, numa int) (HotplugOp, error) {
	return HotplugOp{}, errNotImplemented
}

// RequestRemoveBlock asks the guest to release one online block.
func (a *MemoryHotplugArbiter) RequestRemoveBlock(id string) (HotplugOp, error) {
	return HotplugOp{}, errNotImplemented
}

// ConfirmGuest records the guest verdict for a pending hotplug operation.
func (a *MemoryHotplugArbiter) ConfirmGuest(opID string, accepted bool) (MemoryBlock, error) {
	return MemoryBlock{}, errNotImplemented
}

// Block returns one block by identifier.
func (a *MemoryHotplugArbiter) Block(id string) (MemoryBlock, bool) {
	return MemoryBlock{}, false
}

// SetNUMANode changes the numa ownership of one online block.
func (a *MemoryHotplugArbiter) SetNUMANode(id string, numa int) error {
	return errNotImplemented
}

// CancelOperation aborts one pending hotplug operation.
func (a *MemoryHotplugArbiter) CancelOperation(opID string) error {
	return errNotImplemented
}

// RollbackPending reverts the unconfirmed change of one block.
func (a *MemoryHotplugArbiter) RollbackPending(id string) (MemoryBlock, error) {
	return MemoryBlock{}, errNotImplemented
}

// PendingOperations lists the operations still waiting for the guest.
func (a *MemoryHotplugArbiter) PendingOperations() []HotplugOp {
	return nil
}

// Stats reports block, slot and memory usage counters.
func (a *MemoryHotplugArbiter) Stats() LayoutStats {
	return LayoutStats{}
}

// Snapshot serialises blocks, slots and confirmation states.
func (a *MemoryHotplugArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the memory layout from a snapshot payload.
func (a *MemoryHotplugArbiter) Restore(data []byte) error {
	return errNotImplemented
}
