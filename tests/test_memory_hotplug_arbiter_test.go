package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-sys-virt-01"
)

const memBlockBytes = int64(1 << 30)

func newMemArbiter(t *testing.T, maxBlocks, maxPending int) *impl.MemoryHotplugArbiter {
	t.Helper()
	arbiter, err := impl.NewMemoryHotplugArbiter(impl.LayoutConfig{
		BlockSizeBytes: memBlockBytes,
		Slots:          8,
		MaxBlocks:      maxBlocks,
		MaxPending:     maxPending,
		NUMACapacity:   map[int]int{0: 8, 1: 8},
	})
	if err != nil {
		t.Fatalf("NewMemoryHotplugArbiter failed: %v", err)
	}
	return arbiter
}

func initialMemLayout(t *testing.T, arbiter *impl.MemoryHotplugArbiter) {
	t.Helper()
	err := arbiter.InitLayout([]impl.BlockSpec{
		{ID: "b0", Slot: 0, NUMA: 0, SizeBytes: memBlockBytes},
		{ID: "b1", Slot: 3, NUMA: 1, SizeBytes: memBlockBytes},
	})
	if err != nil {
		t.Fatalf("InitLayout failed: %v", err)
	}
}

func TestNewArbiterValidatesLayout(t *testing.T) {
	cases := []impl.LayoutConfig{
		{},
		{BlockSizeBytes: memBlockBytes, Slots: 4, MaxBlocks: 5, MaxPending: 2, NUMACapacity: map[int]int{0: 4}},
		{BlockSizeBytes: memBlockBytes, Slots: 4, MaxBlocks: 2, MaxPending: 0, NUMACapacity: map[int]int{0: 4}},
		{BlockSizeBytes: memBlockBytes, Slots: 4, MaxBlocks: 2, MaxPending: 1, NUMACapacity: map[int]int{0: 0}},
	}
	for i, cfg := range cases {
		if _, err := impl.NewMemoryHotplugArbiter(cfg); !errors.Is(err, impl.ErrInvalidLayout) {
			t.Fatalf("case %d: error = %v, want ErrInvalidLayout", i, err)
		}
	}
}

func TestInitLayoutSeedsOnlineBlocks(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)

	block, ok := arbiter.Block("b0")
	if !ok {
		t.Fatal("Block(b0) not found after InitLayout")
	}
	if block.State != impl.BlockOnline || block.Slot != 0 || block.NUMA != 0 || block.SizeBytes != memBlockBytes {
		t.Fatalf("block b0 = %+v", block)
	}
	second, ok := arbiter.Block("b1")
	if !ok || second.Slot != 3 || second.NUMA != 1 || second.State != impl.BlockOnline {
		t.Fatalf("block b1 = %+v ok=%v", second, ok)
	}
	stats := arbiter.Stats()
	if stats.TotalBlocks != 2 || stats.OnlineBlocks != 2 || stats.PendingOps != 0 {
		t.Fatalf("stats = %+v, want 2 total, 2 online, 0 pending", stats)
	}
	if stats.AvailableBytes != 2*memBlockBytes {
		t.Fatalf("AvailableBytes = %d, want %d", stats.AvailableBytes, 2*memBlockBytes)
	}
	if stats.FreeSlots != 6 {
		t.Fatalf("FreeSlots = %d, want 6", stats.FreeSlots)
	}
}

func TestInitLayoutRejectsConflicts(t *testing.T) {
	duplicateID := newMemArbiter(t, 4, 2)
	err := duplicateID.InitLayout([]impl.BlockSpec{
		{ID: "b0", Slot: 0, NUMA: 0, SizeBytes: memBlockBytes},
		{ID: "b0", Slot: 1, NUMA: 0, SizeBytes: memBlockBytes},
	})
	if !errors.Is(err, impl.ErrBlockExists) {
		t.Fatalf("duplicate id error = %v, want ErrBlockExists", err)
	}
	if got := duplicateID.Stats().TotalBlocks; got != 0 {
		t.Fatalf("failed init left %d blocks", got)
	}

	duplicateSlot := newMemArbiter(t, 4, 2)
	err = duplicateSlot.InitLayout([]impl.BlockSpec{
		{ID: "b0", Slot: 2, NUMA: 0, SizeBytes: memBlockBytes},
		{ID: "b1", Slot: 2, NUMA: 0, SizeBytes: memBlockBytes},
	})
	if !errors.Is(err, impl.ErrSlotInUse) {
		t.Fatalf("duplicate slot error = %v, want ErrSlotInUse", err)
	}

	outOfRange := newMemArbiter(t, 4, 2)
	err = outOfRange.InitLayout([]impl.BlockSpec{
		{ID: "b0", Slot: 8, NUMA: 0, SizeBytes: memBlockBytes},
	})
	if !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("out of range slot error = %v, want ErrSlotOutOfRange", err)
	}
}

func TestInitLayoutRejectsSizeMismatch(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	err := arbiter.InitLayout([]impl.BlockSpec{
		{ID: "b0", Slot: 0, NUMA: 0, SizeBytes: memBlockBytes / 2},
	})
	if !errors.Is(err, impl.ErrSizeMismatch) {
		t.Fatalf("error = %v, want ErrSizeMismatch", err)
	}
}

func TestRequestAddBlockCreatesPendingOperation(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	op, err := arbiter.RequestAddBlock("b1", 2, 1)
	if err != nil {
		t.Fatalf("RequestAddBlock failed: %v", err)
	}
	if op.ID == "" || op.BlockID != "b1" || op.Kind != impl.OpAdd || op.State != impl.OpPending {
		t.Fatalf("op = %+v, want pending add for b1", op)
	}
	block, ok := arbiter.Block("b1")
	if !ok {
		t.Fatal("block b1 missing while pending add")
	}
	if block.Slot != 2 || block.NUMA != 1 {
		t.Fatalf("pending block = %+v", block)
	}
	pending := arbiter.PendingOperations()
	if len(pending) != 1 || pending[0].ID != op.ID {
		t.Fatalf("PendingOperations = %+v, want [%s]", pending, op.ID)
	}
	stats := arbiter.Stats()
	if stats.TotalBlocks != 1 || stats.PendingOps != 1 {
		t.Fatalf("stats = %+v, want 1 total and 1 pending", stats)
	}
}

func TestRequestAddBlockRejectsInvalidTarget(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)

	if _, err := arbiter.RequestAddBlock("b0", 1, 0); !errors.Is(err, impl.ErrBlockExists) {
		t.Fatalf("existing id error = %v, want ErrBlockExists", err)
	}
	if _, err := arbiter.RequestAddBlock("b2", 0, 0); !errors.Is(err, impl.ErrSlotInUse) {
		t.Fatalf("used slot error = %v, want ErrSlotInUse", err)
	}
	if _, err := arbiter.RequestAddBlock("b3", 9, 0); !errors.Is(err, impl.ErrSlotOutOfRange) {
		t.Fatalf("slot range error = %v, want ErrSlotOutOfRange", err)
	}
	if _, err := arbiter.RequestAddBlock("b4", 2, 7); !errors.Is(err, impl.ErrNUMAUnknown) {
		t.Fatalf("numa error = %v, want ErrNUMAUnknown", err)
	}
}

func TestDuplicateAddReturnsSameOperation(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	first, err := arbiter.RequestAddBlock("b1", 1, 0)
	if err != nil {
		t.Fatalf("first RequestAddBlock failed: %v", err)
	}
	second, err := arbiter.RequestAddBlock("b1", 1, 0)
	if !errors.Is(err, impl.ErrOpInProgress) {
		t.Fatalf("second RequestAddBlock error = %v, want ErrOpInProgress", err)
	}
	if second.ID != first.ID {
		t.Fatalf("duplicate op id = %s, want %s", second.ID, first.ID)
	}
	if got := len(arbiter.PendingOperations()); got != 1 {
		t.Fatalf("pending ops = %d, want 1", got)
	}
}

func TestConfirmAddMakesBlockOnline(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)
	op, err := arbiter.RequestAddBlock("b2", 2, 0)
	if err != nil {
		t.Fatalf("RequestAddBlock failed: %v", err)
	}
	block, err := arbiter.ConfirmGuest(op.ID, true)
	if err != nil {
		t.Fatalf("ConfirmGuest failed: %v", err)
	}
	if block.ID != "b2" || block.State != impl.BlockOnline {
		t.Fatalf("confirmed block = %+v", block)
	}
	stats := arbiter.Stats()
	if stats.OnlineBlocks != 3 || stats.PendingOps != 0 {
		t.Fatalf("stats = %+v, want 3 online and 0 pending", stats)
	}
	if stats.AvailableBytes != 3*memBlockBytes {
		t.Fatalf("AvailableBytes = %d, want %d", stats.AvailableBytes, 3*memBlockBytes)
	}
	if _, err := arbiter.ConfirmGuest(op.ID, true); !errors.Is(err, impl.ErrOpNotFound) {
		t.Fatalf("second confirm error = %v, want ErrOpNotFound", err)
	}
}

func TestConfirmAddRejectedFailsBlockAndFreesSlot(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	op, err := arbiter.RequestAddBlock("b1", 2, 1)
	if err != nil {
		t.Fatalf("RequestAddBlock failed: %v", err)
	}
	block, err := arbiter.ConfirmGuest(op.ID, false)
	if err != nil {
		t.Fatalf("ConfirmGuest(false) failed: %v", err)
	}
	if block.State != impl.BlockFailed {
		t.Fatalf("rejected block state = %q, want %q", block.State, impl.BlockFailed)
	}
	stats := arbiter.Stats()
	if stats.OnlineBlocks != 0 || stats.TotalBlocks != 0 || stats.PendingOps != 0 {
		t.Fatalf("stats after rejection = %+v", stats)
	}
	reused, err := arbiter.RequestAddBlock("b2", 2, 1)
	if err != nil {
		t.Fatalf("slot was not freed after rejection: %v", err)
	}
	if reused.BlockID != "b2" {
		t.Fatalf("reused op = %+v", reused)
	}
}

func TestRequestRemoveRequiresOnlineBlock(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)

	if _, err := arbiter.RequestRemoveBlock("missing"); !errors.Is(err, impl.ErrBlockNotFound) {
		t.Fatalf("missing block error = %v, want ErrBlockNotFound", err)
	}

	op, err := arbiter.RequestAddBlock("b2", 5, 0)
	if err != nil {
		t.Fatalf("RequestAddBlock failed: %v", err)
	}
	if _, err := arbiter.RequestRemoveBlock("b2"); !errors.Is(err, impl.ErrOpInProgress) {
		t.Fatalf("remove pending block error = %v, want ErrOpInProgress", err)
	}
	if _, err := arbiter.ConfirmGuest(op.ID, true); err != nil {
		t.Fatalf("ConfirmGuest failed: %v", err)
	}

	removeOp, err := arbiter.RequestRemoveBlock("b0")
	if err != nil {
		t.Fatalf("RequestRemoveBlock failed: %v", err)
	}
	if removeOp.Kind != impl.OpRemove || removeOp.BlockID != "b0" || removeOp.State != impl.OpPending {
		t.Fatalf("remove op = %+v", removeOp)
	}
	block, ok := arbiter.Block("b0")
	if !ok || block.State != impl.BlockPendingOffline {
		t.Fatalf("block b0 = %+v ok=%v, want pending_offline", block, ok)
	}
	stats := arbiter.Stats()
	if stats.AvailableBytes != 3*memBlockBytes {
		t.Fatalf("AvailableBytes while remove pending = %d, want %d", stats.AvailableBytes, 3*memBlockBytes)
	}
	if _, err := arbiter.RequestRemoveBlock("b0"); !errors.Is(err, impl.ErrOpInProgress) {
		t.Fatalf("duplicate remove error = %v, want ErrOpInProgress", err)
	}
}

func TestConfirmRemoveDropsBlockAndFreesSlot(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)
	op, err := arbiter.RequestRemoveBlock("b0")
	if err != nil {
		t.Fatalf("RequestRemoveBlock failed: %v", err)
	}
	block, err := arbiter.ConfirmGuest(op.ID, true)
	if err != nil {
		t.Fatalf("ConfirmGuest failed: %v", err)
	}
	if block.ID != "b0" || block.State != impl.BlockRemoved {
		t.Fatalf("confirmed remove = %+v, want removed b0", block)
	}
	if _, ok := arbiter.Block("b0"); ok {
		t.Fatal("removed block b0 still visible")
	}
	stats := arbiter.Stats()
	if stats.TotalBlocks != 1 || stats.OnlineBlocks != 1 || stats.PendingOps != 0 {
		t.Fatalf("stats after removal = %+v", stats)
	}
	if stats.AvailableBytes != memBlockBytes {
		t.Fatalf("AvailableBytes = %d, want %d", stats.AvailableBytes, memBlockBytes)
	}
	if stats.FreeSlots != 7 {
		t.Fatalf("FreeSlots = %d, want 7", stats.FreeSlots)
	}
}

func TestCancelOperationRestoresState(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)

	addOp, err := arbiter.RequestAddBlock("b2", 4, 0)
	if err != nil {
		t.Fatalf("RequestAddBlock failed: %v", err)
	}
	if err := arbiter.CancelOperation(addOp.ID); err != nil {
		t.Fatalf("CancelOperation(add) failed: %v", err)
	}
	block, ok := arbiter.Block("b2")
	if !ok || block.State != impl.BlockFailed {
		t.Fatalf("cancelled add block = %+v ok=%v, want failed", block, ok)
	}
	if err := arbiter.CancelOperation(addOp.ID); !errors.Is(err, impl.ErrOpNotFound) {
		t.Fatalf("second cancel error = %v, want ErrOpNotFound", err)
	}
	if err := arbiter.CancelOperation("op-missing"); !errors.Is(err, impl.ErrOpNotFound) {
		t.Fatalf("unknown cancel error = %v, want ErrOpNotFound", err)
	}

	removeOp, err := arbiter.RequestRemoveBlock("b0")
	if err != nil {
		t.Fatalf("RequestRemoveBlock failed: %v", err)
	}
	if err := arbiter.CancelOperation(removeOp.ID); err != nil {
		t.Fatalf("CancelOperation(remove) failed: %v", err)
	}
	back, ok := arbiter.Block("b0")
	if !ok || back.State != impl.BlockOnline {
		t.Fatalf("cancelled remove block = %+v ok=%v, want online", back, ok)
	}
}

func TestSetNUMANodeValidates(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)

	if err := arbiter.SetNUMANode("b0", 1); err != nil {
		t.Fatalf("SetNUMANode failed: %v", err)
	}
	block, ok := arbiter.Block("b0")
	if !ok || block.NUMA != 1 {
		t.Fatalf("block after numa move = %+v ok=%v", block, ok)
	}
	if err := arbiter.SetNUMANode("b0", 9); !errors.Is(err, impl.ErrNUMAUnknown) {
		t.Fatalf("unknown node error = %v, want ErrNUMAUnknown", err)
	}
	if err := arbiter.SetNUMANode("missing", 0); !errors.Is(err, impl.ErrBlockNotFound) {
		t.Fatalf("missing block error = %v, want ErrBlockNotFound", err)
	}
	op, err := arbiter.RequestAddBlock("b2", 6, 0)
	if err != nil {
		t.Fatalf("RequestAddBlock failed: %v", err)
	}
	if err := arbiter.SetNUMANode("b2", 1); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("pending block numa error = %v, want ErrInvalidState", err)
	}
	_ = op
}

func TestConcurrentAddSameBlockYieldsSinglePending(t *testing.T) {
	arbiter := newMemArbiter(t, 8, 8)

	const workers = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	opIDs := make(map[string]int)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			op, err := arbiter.RequestAddBlock("b1", 3, 0)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if !errors.Is(err, impl.ErrOpInProgress) {
					t.Errorf("unexpected error: %v", err)
				}
				if op.ID != "" {
					opIDs[op.ID]++
				}
				return
			}
			accepted++
			if op.ID == "" {
				t.Error("accepted op has empty id")
			}
			opIDs[op.ID]++
		}()
	}
	wg.Wait()

	if accepted != 1 {
		t.Fatalf("accepted = %d, want 1", accepted)
	}
	if len(opIDs) != 1 {
		t.Fatalf("distinct op ids = %v, want exactly one", opIDs)
	}
	if got := len(arbiter.PendingOperations()); got != 1 {
		t.Fatalf("pending operations = %d, want 1", got)
	}
	if got := arbiter.Stats().PendingOps; got != 1 {
		t.Fatalf("stats pending = %d, want 1", got)
	}
}

func TestSnapshotRestoreFailsPendingKeepsOnline(t *testing.T) {
	arbiter := newMemArbiter(t, 4, 2)
	initialMemLayout(t, arbiter)
	op, err := arbiter.RequestAddBlock("b2", 7, 1)
	if err != nil {
		t.Fatalf("RequestAddBlock failed: %v", err)
	}
	if op.State != impl.OpPending {
		t.Fatalf("op state = %q, want pending", op.State)
	}
	data, err := arbiter.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newMemArbiter(t, 4, 2)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	online, ok := restored.Block("b0")
	if !ok || online.State != impl.BlockOnline {
		t.Fatalf("restored b0 = %+v ok=%v, want online", online, ok)
	}
	pending, ok := restored.Block("b2")
	if !ok || pending.State != impl.BlockFailed {
		t.Fatalf("restored pending add = %+v ok=%v, want failed", pending, ok)
	}
	if got := restored.Stats().PendingOps; got != 0 {
		t.Fatalf("restored pending ops = %d, want 0", got)
	}
	if got := restored.Stats().AvailableBytes; got != 2*memBlockBytes {
		t.Fatalf("restored available bytes = %d, want %d", got, 2*memBlockBytes)
	}
	if len(restored.PendingOperations()) != 0 {
		t.Fatalf("restored pending list = %+v, want empty", restored.PendingOperations())
	}
	for i := 0; i < 2; i++ {
		if _, err := restored.RequestAddBlock(fmt.Sprintf("c%d", i), 4+i, 0); err != nil {
			t.Fatalf("post restore add failed: %v", err)
		}
	}
}
