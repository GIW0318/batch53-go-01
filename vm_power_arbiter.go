package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidConfig       = errors.New("invalid power arbiter configuration")
	ErrInvalidVM           = errors.New("invalid virtual machine id")
	ErrVMExists            = errors.New("virtual machine already registered")
	ErrVMLimit             = errors.New("virtual machine limit reached")
	ErrVMNotFound          = errors.New("virtual machine not found")
	ErrInvalidState        = errors.New("invalid power state")
	ErrOpInProgress        = errors.New("power operation already pending")
	ErrOpNotFound          = errors.New("power operation not found")
	ErrCapacityExceeded    = errors.New("host capacity exceeded")
	ErrGenerationMismatch  = errors.New("suspend generation mismatch")
	ErrGenerationExhausted = errors.New("boot generation exhausted")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Virtual machine power states.
const (
	PowerOff        = "off"
	PowerStarting   = "starting"
	PowerRunning    = "running"
	PowerPausing    = "pausing"
	PowerPaused     = "paused"
	PowerSuspending = "suspending"
	PowerSuspended  = "suspended"
	PowerStopping   = "stopping"
	PowerFailed     = "failed"
)

// Power operation kinds and states.
const (
	OpStart    = "start"
	OpShutdown = "shutdown"
	OpForceOff = "force_off"
	OpReset    = "reset"
	OpPause    = "pause"
	OpResume   = "resume"
	OpSuspend  = "suspend"
	OpRestore  = "restore"

	OpPending = "pending"
	OpApplied = "applied"
)

const powerSnapshotVersion = 1

// PowerConfig bounds the power state machine of one host.
type PowerConfig struct {
	HostCapacity   int
	GracePeriod    time.Duration
	MaxVMs         int
	MaxGenerations int
	MaxTransitions int
}

// VMRecord is the committed power state of one virtual machine.
type VMRecord struct {
	ID                  string
	State               string
	Generation          int
	SuspendedGeneration int
	Reserved            bool
}

// PowerOp is one power operation, pending or already applied.
type PowerOp struct {
	ID         string
	VMID       string
	Kind       string
	State      string
	Generation int
	Deadline   time.Time
}

// Transition is one committed power state change.
type Transition struct {
	From string
	To   string
	Kind string
	At   time.Time
}

// PowerStats reports host capacity and power state counters.
type PowerStats struct {
	VMs        int
	Running    int
	Paused     int
	Suspended  int
	Failed     int
	Reserved   int
	Capacity   int
	PendingOps int
}

type vmState struct {
	record      VMRecord
	pendingID   string
	transitions []Transition
}

// VmPowerArbiter arbitrates power transitions of the virtual machines of one host.
type VmPowerArbiter struct {
	mu        sync.RWMutex
	cfg       PowerConfig
	now       time.Time
	vms       map[string]*vmState
	ops       map[string]PowerOp
	nextOpSeq uint64
}

type snapshotVM struct {
	ID                  string       `json:"id"`
	State               string       `json:"state"`
	Generation          int          `json:"generation"`
	SuspendedGeneration int          `json:"suspended_generation,omitempty"`
	Reserved            bool         `json:"reserved"`
	Transitions         []Transition `json:"transitions,omitempty"`
}

type powerSnapshot struct {
	Version      int          `json:"version"`
	HostCapacity int          `json:"host_capacity"`
	Reserved     int          `json:"reserved"`
	NextOpSeq    uint64       `json:"next_op_sequence"`
	VMs          []snapshotVM `json:"vms"`
	Ops          []PowerOp    `json:"pending_operations,omitempty"`
}

// NewVmPowerArbiter validates the host bounds and starts empty.
func NewVmPowerArbiter(cfg PowerConfig) (*VmPowerArbiter, error) {
	if cfg.HostCapacity <= 0 || cfg.GracePeriod <= 0 || cfg.MaxVMs <= 0 ||
		cfg.MaxGenerations <= 0 || cfg.MaxTransitions <= 0 {
		return nil, ErrInvalidConfig
	}
	return &VmPowerArbiter{
		cfg: cfg,
		now: time.Now(),
		vms: make(map[string]*vmState),
		ops: make(map[string]PowerOp),
	}, nil
}

// SetNow injects the clock used by grace period accounting.
func (a *VmPowerArbiter) SetNow(now time.Time) {
	a.mu.Lock()
	a.now = now
	a.mu.Unlock()
}

// Register adds one virtual machine in the off state.
func (a *VmPowerArbiter) Register(vmID string) (VMRecord, error) {
	if strings.TrimSpace(vmID) == "" {
		return VMRecord{}, ErrInvalidVM
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.vms[vmID]; ok {
		return VMRecord{}, ErrVMExists
	}
	if len(a.vms) >= a.cfg.MaxVMs {
		return VMRecord{}, ErrVMLimit
	}

	vm := &vmState{record: VMRecord{ID: vmID, State: PowerOff}}
	a.vms[vmID] = vm
	return vm.record, nil
}

// Start begins a boot and reserves host capacity.
func (a *VmPowerArbiter) Start(vmID string) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State != PowerOff && vm.record.State != PowerFailed {
		return PowerOp{}, ErrInvalidState
	}

	if vm.record.Generation >= a.cfg.MaxGenerations {
		return PowerOp{}, ErrGenerationExhausted
	}
	nextGeneration := vm.record.Generation + 1
	if a.reservedLocked() >= a.cfg.HostCapacity {
		return PowerOp{}, ErrCapacityExceeded
	}

	from := vm.record.State
	vm.record.State = PowerStarting
	vm.record.Generation = nextGeneration
	vm.record.SuspendedGeneration = 0
	vm.record.Reserved = true
	a.addTransitionLocked(vm, from, PowerStarting, OpStart)

	op := a.newOpLocked(vm, OpStart, nextGeneration, time.Time{})
	return op, nil
}

// RequestShutdown begins a graceful shutdown with a grace period.
func (a *VmPowerArbiter) RequestShutdown(vmID string) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State != PowerRunning && vm.record.State != PowerPaused {
		return PowerOp{}, ErrInvalidState
	}

	from := vm.record.State
	vm.record.State = PowerStopping
	vm.record.Reserved = true
	a.addTransitionLocked(vm, from, PowerStopping, OpShutdown)

	deadline := a.now.Add(a.cfg.GracePeriod)
	op := a.newOpLocked(vm, OpShutdown, vm.record.Generation, deadline)
	return op, nil
}

// ForceOff cuts power immediately and releases host capacity.
func (a *VmPowerArbiter) ForceOff(vmID string) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State == PowerOff {
		return PowerOp{}, ErrInvalidState
	}

	from := vm.record.State
	vm.record.State = PowerOff
	vm.record.Reserved = false
	vm.record.SuspendedGeneration = 0
	a.addTransitionLocked(vm, from, PowerOff, OpForceOff)

	op := a.appliedOpLocked(vm, OpForceOff)
	return op, nil
}

// Reset restarts a running virtual machine and bumps its generation.
func (a *VmPowerArbiter) Reset(vmID string) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State != PowerRunning {
		return PowerOp{}, ErrInvalidState
	}

	if vm.record.Generation >= a.cfg.MaxGenerations {
		return PowerOp{}, ErrGenerationExhausted
	}
	nextGeneration := vm.record.Generation + 1

	vm.record.Generation = nextGeneration
	vm.record.Reserved = true
	a.addTransitionLocked(vm, PowerRunning, PowerRunning, OpReset)

	op := a.appliedOpLocked(vm, OpReset)
	return op, nil
}

// Pause begins a pause that keeps memory and capacity.
func (a *VmPowerArbiter) Pause(vmID string) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State != PowerRunning {
		return PowerOp{}, ErrInvalidState
	}

	vm.record.State = PowerPausing
	vm.record.Reserved = true
	a.addTransitionLocked(vm, PowerRunning, PowerPausing, OpPause)

	op := a.newOpLocked(vm, OpPause, vm.record.Generation, time.Time{})
	return op, nil
}

// Resume returns a paused virtual machine to running.
func (a *VmPowerArbiter) Resume(vmID string) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State != PowerPaused {
		return PowerOp{}, ErrInvalidState
	}

	vm.record.State = PowerRunning
	vm.record.Reserved = true
	a.addTransitionLocked(vm, PowerPaused, PowerRunning, OpResume)

	op := a.appliedOpLocked(vm, OpResume)
	return op, nil
}

// Suspend begins a suspend that persists state and releases capacity.
func (a *VmPowerArbiter) Suspend(vmID string) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State != PowerRunning && vm.record.State != PowerPaused {
		return PowerOp{}, ErrInvalidState
	}

	from := vm.record.State
	vm.record.State = PowerSuspending
	vm.record.Reserved = true
	a.addTransitionLocked(vm, from, PowerSuspending, OpSuspend)

	op := a.newOpLocked(vm, OpSuspend, vm.record.Generation, time.Time{})
	return op, nil
}

// RestoreSuspended resumes a suspended machine of the given generation.
func (a *VmPowerArbiter) RestoreSuspended(vmID string, generation int) (PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, ErrVMNotFound
	}
	if op, ok := a.pendingLocked(vm); ok {
		return op, ErrOpInProgress
	}
	if vm.record.State != PowerSuspended {
		return PowerOp{}, ErrInvalidState
	}
	if generation != vm.record.SuspendedGeneration {
		return PowerOp{}, ErrGenerationMismatch
	}
	if generation <= 0 || generation > a.cfg.MaxGenerations {
		return PowerOp{}, ErrGenerationExhausted
	}
	if a.reservedLocked() >= a.cfg.HostCapacity {
		return PowerOp{}, ErrCapacityExceeded
	}

	vm.record.State = PowerStarting
	vm.record.Generation = generation
	vm.record.SuspendedGeneration = 0
	vm.record.Reserved = true
	a.addTransitionLocked(vm, PowerSuspended, PowerStarting, OpRestore)

	op := a.newOpLocked(vm, OpRestore, generation, time.Time{})
	return op, nil
}

// Confirm completes one pending power operation.
func (a *VmPowerArbiter) Confirm(opID string) (VMRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	op, ok := a.ops[opID]
	if !ok {
		return VMRecord{}, ErrOpNotFound
	}
	vm, ok := a.vms[op.VMID]
	if !ok || vm.pendingID != op.ID {
		return VMRecord{}, ErrOpNotFound
	}

	from := vm.record.State
	switch op.Kind {
	case OpStart, OpRestore:
		vm.record.State = PowerRunning
		vm.record.Generation = op.Generation
		vm.record.Reserved = true
	case OpShutdown:
		vm.record.State = PowerOff
		vm.record.Reserved = false
		vm.record.SuspendedGeneration = 0
	case OpPause:
		vm.record.State = PowerPaused
		vm.record.Reserved = true
	case OpSuspend:
		vm.record.State = PowerSuspended
		vm.record.Reserved = false
		vm.record.SuspendedGeneration = vm.record.Generation
	default:
		return VMRecord{}, ErrOpNotFound
	}

	delete(a.ops, op.ID)
	vm.pendingID = ""
	a.addTransitionLocked(vm, from, vm.record.State, op.Kind)
	return vm.record, nil
}

// Tick enforces grace periods of pending shutdown operations.
func (a *VmPowerArbiter) Tick() ([]PowerOp, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	type expiredShutdown struct {
		vmID string
		opID string
	}
	expired := make([]expiredShutdown, 0)
	for vmID, vm := range a.vms {
		if vm.pendingID == "" {
			continue
		}
		op, ok := a.ops[vm.pendingID]
		if !ok || op.Kind != OpShutdown {
			continue
		}
		if !a.now.Before(op.Deadline) {
			expired = append(expired, expiredShutdown{vmID: vmID, opID: op.ID})
		}
	}
	sort.Slice(expired, func(i, j int) bool { return expired[i].vmID < expired[j].vmID })

	forced := make([]PowerOp, 0, len(expired))
	for _, item := range expired {
		vm := a.vms[item.vmID]
		if vm == nil || vm.pendingID != item.opID {
			continue
		}
		delete(a.ops, item.opID)
		vm.pendingID = ""

		from := vm.record.State
		vm.record.State = PowerOff
		vm.record.Reserved = false
		vm.record.SuspendedGeneration = 0
		a.addTransitionLocked(vm, from, PowerOff, OpForceOff)
		forced = append(forced, a.appliedOpLocked(vm, OpForceOff))
	}
	return forced, nil
}

// State returns the committed state of one virtual machine.
func (a *VmPowerArbiter) State(vmID string) (VMRecord, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return VMRecord{}, ErrVMNotFound
	}
	return vm.record, nil
}

// PendingOp returns the pending operation of one virtual machine.
func (a *VmPowerArbiter) PendingOp(vmID string) (PowerOp, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return PowerOp{}, false
	}
	return a.pendingLocked(vm)
}

// Transitions lists the retained state transitions of one virtual machine.
func (a *VmPowerArbiter) Transitions(vmID string) ([]Transition, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	vm, ok := a.vms[vmID]
	if !ok {
		return nil, ErrVMNotFound
	}
	transitions := make([]Transition, len(vm.transitions))
	copy(transitions, vm.transitions)
	return transitions, nil
}

// Stats reports host capacity and power state counters.
func (a *VmPowerArbiter) Stats() PowerStats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stats := PowerStats{
		VMs:        len(a.vms),
		Reserved:   a.reservedLocked(),
		Capacity:   a.cfg.HostCapacity,
		PendingOps: len(a.ops),
	}
	for _, vm := range a.vms {
		switch vm.record.State {
		case PowerRunning:
			stats.Running++
		case PowerPaused:
			stats.Paused++
		case PowerSuspended:
			stats.Suspended++
		case PowerFailed:
			stats.Failed++
		}
	}
	return stats
}

// Snapshot serialises power states, pending operations and generations.
func (a *VmPowerArbiter) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	snapshot := powerSnapshot{
		Version:      powerSnapshotVersion,
		HostCapacity: a.cfg.HostCapacity,
		Reserved:     a.reservedLocked(),
		NextOpSeq:    a.nextOpSeq,
		VMs:          make([]snapshotVM, 0, len(a.vms)),
		Ops:          make([]PowerOp, 0, len(a.ops)),
	}

	ids := make([]string, 0, len(a.vms))
	for vmID := range a.vms {
		ids = append(ids, vmID)
	}
	sort.Strings(ids)
	for _, vmID := range ids {
		vm := a.vms[vmID]
		transitions := make([]Transition, len(vm.transitions))
		copy(transitions, vm.transitions)
		snapshot.VMs = append(snapshot.VMs, snapshotVM{
			ID:                  vm.record.ID,
			State:               vm.record.State,
			Generation:          vm.record.Generation,
			SuspendedGeneration: vm.record.SuspendedGeneration,
			Reserved:            vm.record.Reserved,
			Transitions:         transitions,
		})
	}

	opIDs := make([]string, 0, len(a.ops))
	for opID := range a.ops {
		opIDs = append(opIDs, opID)
	}
	sort.Strings(opIDs)
	for _, opID := range opIDs {
		snapshot.Ops = append(snapshot.Ops, a.ops[opID])
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the power state from a snapshot payload.
func (a *VmPowerArbiter) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot powerSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != powerSnapshotVersion || snapshot.HostCapacity <= 0 {
		return ErrBadSnapshot
	}
	if len(snapshot.VMs) > a.cfg.MaxVMs {
		return ErrVMLimit
	}

	seenVMs := make(map[string]struct{}, len(snapshot.VMs))
	sourceReserved := 0
	restoredReserved := 0
	for _, item := range snapshot.VMs {
		if strings.TrimSpace(item.ID) == "" {
			return ErrBadSnapshot
		}
		if _, ok := seenVMs[item.ID]; ok {
			return ErrBadSnapshot
		}
		seenVMs[item.ID] = struct{}{}

		if !validPowerState(item.State) || item.Generation < 0 || item.Generation > a.cfg.MaxGenerations {
			return ErrBadSnapshot
		}
		if item.State == PowerSuspended &&
			(item.SuspendedGeneration <= 0 || item.SuspendedGeneration > a.cfg.MaxGenerations) {
			return ErrBadSnapshot
		}
		if item.Reserved != stateUsesCapacity(item.State) {
			return ErrBadSnapshot
		}
		if item.Reserved {
			sourceReserved++
		}
		if item.State == PowerRunning || item.State == PowerPaused {
			restoredReserved++
		}
	}
	if snapshot.Reserved != sourceReserved || snapshot.HostCapacity < sourceReserved {
		return ErrBadSnapshot
	}
	if restoredReserved > a.cfg.HostCapacity {
		return ErrCapacityExceeded
	}

	seenOps := make(map[string]struct{}, len(snapshot.Ops))
	for _, op := range snapshot.Ops {
		if op.ID == "" || op.VMID == "" || op.State != OpPending {
			return ErrBadSnapshot
		}
		if _, ok := seenOps[op.ID]; ok {
			return ErrBadSnapshot
		}
		seenOps[op.ID] = struct{}{}
		item, ok := snapshotVMByID(snapshot.VMs, op.VMID)
		if !ok || !pendingKindMatchesState(op.Kind, item.State) {
			return ErrBadSnapshot
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	vms := make(map[string]*vmState, len(snapshot.VMs))
	for _, item := range snapshot.VMs {
		state := item.State
		reserved := item.Reserved
		if isTransitionalState(state) {
			state = PowerFailed
			reserved = false
		}

		transitions := append([]Transition(nil), item.Transitions...)
		if len(transitions) > a.cfg.MaxTransitions {
			transitions = append([]Transition(nil), transitions[len(transitions)-a.cfg.MaxTransitions:]...)
		}
		vm := &vmState{
			record: VMRecord{
				ID:                  item.ID,
				State:               state,
				Generation:          item.Generation,
				SuspendedGeneration: item.SuspendedGeneration,
				Reserved:            reserved,
			},
			transitions: transitions,
		}
		if item.State != state {
			a.addTransitionLocked(vm, item.State, state, "")
		}
		if state == PowerSuspended {
			vm.record.Reserved = false
		}
		vms[item.ID] = vm
	}

	a.vms = vms
	a.ops = make(map[string]PowerOp)
	a.nextOpSeq = snapshot.NextOpSeq
	return nil
}

func (a *VmPowerArbiter) pendingLocked(vm *vmState) (PowerOp, bool) {
	if vm == nil || vm.pendingID == "" {
		return PowerOp{}, false
	}
	op, ok := a.ops[vm.pendingID]
	return op, ok
}

func (a *VmPowerArbiter) reservedLocked() int {
	reserved := 0
	for _, vm := range a.vms {
		if vm.record.Reserved {
			reserved++
		}
	}
	return reserved
}

func (a *VmPowerArbiter) newOpLocked(vm *vmState, kind string, generation int, deadline time.Time) PowerOp {
	a.nextOpSeq++
	op := PowerOp{
		ID:         fmt.Sprintf("op-%d", a.nextOpSeq),
		VMID:       vm.record.ID,
		Kind:       kind,
		State:      OpPending,
		Generation: generation,
		Deadline:   deadline,
	}
	a.ops[op.ID] = op
	vm.pendingID = op.ID
	return op
}

func (a *VmPowerArbiter) appliedOpLocked(vm *vmState, kind string) PowerOp {
	a.nextOpSeq++
	return PowerOp{
		ID:         fmt.Sprintf("op-%d", a.nextOpSeq),
		VMID:       vm.record.ID,
		Kind:       kind,
		State:      OpApplied,
		Generation: vm.record.Generation,
	}
}

func (a *VmPowerArbiter) addTransitionLocked(vm *vmState, from, to, kind string) {
	vm.transitions = append(vm.transitions, Transition{From: from, To: to, Kind: kind, At: a.now})
	if len(vm.transitions) > a.cfg.MaxTransitions {
		trimmed := len(vm.transitions) - a.cfg.MaxTransitions
		copy(vm.transitions, vm.transitions[trimmed:])
		vm.transitions = vm.transitions[:a.cfg.MaxTransitions]
	}
}

func validPowerState(state string) bool {
	switch state {
	case PowerOff, PowerStarting, PowerRunning, PowerPausing, PowerPaused,
		PowerSuspending, PowerSuspended, PowerStopping, PowerFailed:
		return true
	default:
		return false
	}
}

func stateUsesCapacity(state string) bool {
	switch state {
	case PowerStarting, PowerRunning, PowerPausing, PowerPaused, PowerSuspending, PowerStopping:
		return true
	default:
		return false
	}
}

func isTransitionalState(state string) bool {
	switch state {
	case PowerStarting, PowerStopping, PowerPausing, PowerSuspending:
		return true
	default:
		return false
	}
}

func pendingKindMatchesState(kind, state string) bool {
	switch kind {
	case OpStart:
		return state == PowerStarting
	case OpShutdown:
		return state == PowerStopping
	case OpPause:
		return state == PowerPausing
	case OpSuspend:
		return state == PowerSuspending
	case OpRestore:
		return state == PowerStarting
	default:
		return false
	}
}

func snapshotVMByID(vms []snapshotVM, vmID string) (snapshotVM, bool) {
	for _, vm := range vms {
		if vm.ID == vmID {
			return vm, true
		}
	}
	return snapshotVM{}, false
}
