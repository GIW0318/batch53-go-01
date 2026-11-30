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
	ErrInvalidContract   = errors.New("invalid contract id")
	ErrContractNotFound  = errors.New("contract not found")
	ErrBaseNotFound      = errors.New("base contract not found")
	ErrDuplicateVariable = errors.New("duplicate variable declaration")
	ErrVariableLimit     = errors.New("variable limit exceeded")
	ErrContractLimit     = errors.New("contract limit exceeded")
	ErrInheritanceDepth  = errors.New("inheritance depth exceeded")
	ErrSnapshotTooLarge  = errors.New("snapshot too large")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Variable kinds.
const (
	KindState     = "state"
	KindConstant  = "constant"
	KindImmutable = "immutable"
)

// Collision reasons.
const (
	CollisionSlotMoved   = "slot_moved"
	CollisionTypeChanged = "type_changed"
)

// LayoutConfig carries the hard limits of one auditor.
type LayoutConfig struct {
	MaxContracts        int
	MaxVariables        int
	MaxInheritanceDepth int
	MaxSnapshotBytes    int
}

// VariableDecl is one declared variable of a contract.
type VariableDecl struct {
	Name string
	Type string
	Kind string
}

// ContractSpec is one contract declaration with its direct bases.
type ContractSpec struct {
	ID          string
	Bases       []string
	Variables   []VariableDecl
	Proxy       bool
	Initializer string
}

// SlotAssignment is the resolved slot of one state variable.
type SlotAssignment struct {
	Contract string
	Variable string
	Type     string
	Slot     int
}

// SlotChange is one variable whose slot or type moved between versions.
type SlotChange struct {
	Variable string
	OldSlot  int
	NewSlot  int
	OldType  string
	NewType  string
}

// LayoutDiff is the difference between two layout versions.
type LayoutDiff struct {
	Old     string
	New     string
	Added   []SlotAssignment
	Removed []SlotAssignment
	Changed []SlotChange
}

// Collision is one layout collision between two versions.
type Collision struct {
	Variable string
	OldSlot  int
	NewSlot  int
	OldType  string
	NewType  string
	Reason   string
}

// LayoutVerdict summarises the audited layouts.
type LayoutVerdict struct {
	Contracts  int
	Variables  int
	Collisions int
	Findings   []string
}

type contractRecord struct {
	ID          string
	Bases       []string
	Variables   []VariableDecl
	Proxy       bool
	Initializer string
}

type versionPair struct {
	Old string
	New string
}

// StorageLayoutAuditor keeps contracts and their computed layouts.
type StorageLayoutAuditor struct {
	mu sync.RWMutex

	cfg LayoutConfig

	contracts      map[string]*contractRecord
	collisions     map[versionPair][]Collision
	collisionOrder []versionPair
}

// NewStorageLayoutAuditor builds an empty auditor with the given limits.
func NewStorageLayoutAuditor(cfg LayoutConfig) *StorageLayoutAuditor {
	return &StorageLayoutAuditor{
		cfg:        cfg,
		contracts:  make(map[string]*contractRecord),
		collisions: make(map[versionPair][]Collision),
	}
}

func exceedsLimit(n, limit int) bool {
	return limit >= 0 && n > limit
}

func occupiesSlot(kind string) bool {
	switch kind {
	case KindConstant, KindImmutable:
		return false
	default:
		return true
	}
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneVariables(in []VariableDecl) []VariableDecl {
	if in == nil {
		return nil
	}
	out := make([]VariableDecl, len(in))
	copy(out, in)
	return out
}

func cloneCollisions(in []Collision) []Collision {
	if in == nil {
		return nil
	}
	out := make([]Collision, len(in))
	copy(out, in)
	return out
}

// linearizeContracts computes a declaration-order depth-first linearization.
// The optional candidate is used when a not-yet-committed contract is the root
// of the traversal (registration validation).
func linearizeContracts(contracts map[string]*contractRecord, root string, candidate *contractRecord) ([]string, error) {
	state := make(map[string]uint8, len(contracts)+1)
	order := make([]string, 0, len(contracts)+1)

	var visit func(string) error
	visit = func(id string) error {
		switch state[id] {
		case 2:
			return nil
		case 1:
			return ErrInheritanceDepth
		}

		var rec *contractRecord
		if id == root && candidate != nil {
			rec = candidate
		} else {
			rec = contracts[id]
			if rec == nil {
				if id == root {
					return ErrContractNotFound
				}
				return ErrBaseNotFound
			}
		}

		state[id] = 1
		for _, base := range rec.Bases {
			if base == id {
				return ErrInheritanceDepth
			}
			if _, ok := contracts[base]; !ok && !(base == root && candidate != nil) {
				return ErrBaseNotFound
			}
			if err := visit(base); err != nil {
				return err
			}
		}
		state[id] = 2
		order = append(order, id)
		return nil
	}

	if err := visit(root); err != nil {
		return nil, err
	}
	return order, nil
}

func (a *StorageLayoutAuditor) linearizeLocked(root string, candidate *contractRecord) ([]string, error) {
	return linearizeContracts(a.contracts, root, candidate)
}

func (a *StorageLayoutAuditor) ensureMapsLocked() {
	if a.contracts == nil {
		a.contracts = make(map[string]*contractRecord)
	}
	if a.collisions == nil {
		a.collisions = make(map[versionPair][]Collision)
	}
}

// RegisterContract stores one contract declaration.
func (a *StorageLayoutAuditor) RegisterContract(id string, spec ContractSpec) error {
	if strings.TrimSpace(id) == "" {
		return ErrInvalidContract
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureMapsLocked()

	if _, exists := a.contracts[id]; exists {
		return ErrInvalidContract
	}
	if exceedsLimit(len(a.contracts)+1, a.cfg.MaxContracts) {
		return ErrContractLimit
	}

	rec := &contractRecord{
		ID:          id,
		Bases:       cloneStrings(spec.Bases),
		Variables:   cloneVariables(spec.Variables),
		Proxy:       spec.Proxy,
		Initializer: spec.Initializer,
	}

	for _, base := range rec.Bases {
		if strings.TrimSpace(base) == "" {
			return ErrBaseNotFound
		}
		if _, ok := a.contracts[base]; !ok {
			return ErrBaseNotFound
		}
	}

	totalVariables := len(rec.Variables)
	for _, c := range a.contracts {
		totalVariables += len(c.Variables)
	}
	if exceedsLimit(totalVariables, a.cfg.MaxVariables) {
		return ErrVariableLimit
	}

	order, err := a.linearizeLocked(rec.ID, rec)
	if err != nil {
		return err
	}
	if exceedsLimit(len(order), a.cfg.MaxInheritanceDepth) {
		return ErrInheritanceDepth
	}

	names := make(map[string]struct{}, totalVariables)
	for _, contractID := range order {
		var current *contractRecord
		if contractID == rec.ID {
			current = rec
		} else {
			current = a.contracts[contractID]
		}
		for _, decl := range current.Variables {
			if _, exists := names[decl.Name]; exists {
				return ErrDuplicateVariable
			}
			names[decl.Name] = struct{}{}
		}
	}

	a.contracts[rec.ID] = rec
	return nil
}

// DeclareVariable appends one variable declaration to a stored contract.
func (a *StorageLayoutAuditor) DeclareVariable(contractID string, decl VariableDecl) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec, ok := a.contracts[contractID]
	if !ok {
		return ErrContractNotFound
	}

	if _, err := a.linearizeLocked(contractID, nil); err != nil {
		return err
	}

	// Appending to a base changes every descendant's inherited layout.  Check
	// all affected linearizations, not only the target contract, so shadowing
	// cannot be introduced after registration.
	checked := make(map[string]struct{})
	for id := range a.contracts {
		affectedOrder, err := a.linearizeLocked(id, nil)
		if err != nil {
			continue
		}
		containsTarget := false
		for _, affectedID := range affectedOrder {
			if affectedID == contractID {
				containsTarget = true
				break
			}
		}
		if !containsTarget {
			continue
		}
		for _, affectedID := range affectedOrder {
			if _, ok := checked[affectedID]; ok {
				continue
			}
			checked[affectedID] = struct{}{}
			current := a.contracts[affectedID]
			for _, existing := range current.Variables {
				if existing.Name == decl.Name {
					return ErrDuplicateVariable
				}
			}
		}
	}

	totalVariables := 1
	for _, current := range a.contracts {
		totalVariables += len(current.Variables)
	}
	if exceedsLimit(totalVariables, a.cfg.MaxVariables) {
		return ErrVariableLimit
	}

	rec.Variables = append(rec.Variables, decl)
	return nil
}

// Linearization returns the contract order used for slot assignment.
func (a *StorageLayoutAuditor) Linearization(contractID string) ([]string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if _, ok := a.contracts[contractID]; !ok {
		return nil, ErrContractNotFound
	}
	order, err := a.linearizeLocked(contractID, nil)
	if err != nil {
		return nil, err
	}
	if exceedsLimit(len(order), a.cfg.MaxInheritanceDepth) {
		return nil, ErrInheritanceDepth
	}
	return append([]string(nil), order...), nil
}

func (a *StorageLayoutAuditor) assignSlotsLocked(contractID string) ([]SlotAssignment, error) {
	if _, ok := a.contracts[contractID]; !ok {
		return nil, ErrContractNotFound
	}
	order, err := a.linearizeLocked(contractID, nil)
	if err != nil {
		return nil, err
	}
	if exceedsLimit(len(order), a.cfg.MaxInheritanceDepth) {
		return nil, ErrInheritanceDepth
	}

	slots := make([]SlotAssignment, 0)
	nextSlot := 0
	for _, id := range order {
		rec := a.contracts[id]
		for _, decl := range rec.Variables {
			if !occupiesSlot(decl.Kind) {
				continue
			}
			slots = append(slots, SlotAssignment{
				Contract: rec.ID,
				Variable: decl.Name,
				Type:     decl.Type,
				Slot:     nextSlot,
			})
			nextSlot++
		}
	}
	return slots, nil
}

// AssignSlots resolves the slot of every state variable.
func (a *StorageLayoutAuditor) AssignSlots(contractID string) ([]SlotAssignment, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.assignSlotsLocked(contractID)
}

// SlotOf reports the slot of one variable, including inherited variables.
func (a *StorageLayoutAuditor) SlotOf(contractID, variable string) (int, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	slots, err := a.assignSlotsLocked(contractID)
	if err != nil {
		return 0, false
	}
	for _, slot := range slots {
		if slot.Variable == variable {
			return slot.Slot, true
		}
	}
	return 0, false
}

func (a *StorageLayoutAuditor) compareVersionsLocked(oldID, newID string) (LayoutDiff, error) {
	oldSlots, err := a.assignSlotsLocked(oldID)
	if err != nil {
		return LayoutDiff{}, err
	}
	newSlots, err := a.assignSlotsLocked(newID)
	if err != nil {
		return LayoutDiff{}, err
	}

	oldByName := make(map[string]SlotAssignment, len(oldSlots))
	newByName := make(map[string]SlotAssignment, len(newSlots))
	for _, slot := range oldSlots {
		oldByName[slot.Variable] = slot
	}
	for _, slot := range newSlots {
		newByName[slot.Variable] = slot
	}

	diff := LayoutDiff{Old: oldID, New: newID}
	for _, slot := range newSlots {
		if _, ok := oldByName[slot.Variable]; !ok {
			diff.Added = append(diff.Added, slot)
		}
	}
	for _, slot := range oldSlots {
		newSlot, ok := newByName[slot.Variable]
		if !ok {
			diff.Removed = append(diff.Removed, slot)
			continue
		}
		if slot.Slot != newSlot.Slot || slot.Type != newSlot.Type {
			diff.Changed = append(diff.Changed, SlotChange{
				Variable: slot.Variable,
				OldSlot:  slot.Slot,
				NewSlot:  newSlot.Slot,
				OldType:  slot.Type,
				NewType:  newSlot.Type,
			})
		}
	}
	return diff, nil
}

// CompareVersions diffs the layouts of two contract versions.
func (a *StorageLayoutAuditor) CompareVersions(oldID, newID string) (LayoutDiff, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.compareVersionsLocked(oldID, newID)
}

func collisionIdentity(c Collision) string {
	return c.Variable + "\x00" + c.Reason
}

// MarkCollision records the collisions between two contract versions.
func (a *StorageLayoutAuditor) MarkCollision(oldID, newID string) []Collision {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureMapsLocked()

	diff, err := a.compareVersionsLocked(oldID, newID)
	if err != nil {
		return nil
	}

	pair := versionPair{Old: oldID, New: newID}
	existing, pairKnown := a.collisions[pair]
	seen := make(map[string]struct{}, len(existing))
	for _, collision := range existing {
		seen[collisionIdentity(collision)] = struct{}{}
	}

	added := false
	appendCollision := func(collision Collision) {
		identity := collisionIdentity(collision)
		if _, ok := seen[identity]; ok {
			return
		}
		seen[identity] = struct{}{}
		existing = append(existing, collision)
		added = true
	}

	for _, change := range diff.Changed {
		if change.OldSlot != change.NewSlot {
			appendCollision(Collision{
				Variable: change.Variable,
				OldSlot:  change.OldSlot,
				NewSlot:  change.NewSlot,
				OldType:  change.OldType,
				NewType:  change.NewType,
				Reason:   CollisionSlotMoved,
			})
		}
		if change.OldType != change.NewType {
			appendCollision(Collision{
				Variable: change.Variable,
				OldSlot:  change.OldSlot,
				NewSlot:  change.NewSlot,
				OldType:  change.OldType,
				NewType:  change.NewType,
				Reason:   CollisionTypeChanged,
			})
		}
	}

	if added {
		if !pairKnown {
			a.collisionOrder = append(a.collisionOrder, pair)
		}
		a.collisions[pair] = existing
	}

	if stored, ok := a.collisions[pair]; ok {
		return cloneCollisions(stored)
	}
	return nil
}

// Verdict reports the audited totals and collisions.
func (a *StorageLayoutAuditor) Verdict() LayoutVerdict {
	a.mu.RLock()
	defer a.mu.RUnlock()

	verdict := LayoutVerdict{
		Contracts: len(a.contracts),
	}

	for _, rec := range a.contracts {
		verdict.Variables += len(rec.Variables)
	}

	for _, pair := range a.collisionOrder {
		for _, collision := range a.collisions[pair] {
			verdict.Collisions++
			verdict.Findings = append(verdict.Findings, fmt.Sprintf(
				"%s -> %s: variable %s %s (slot %d -> %d, type %s -> %s)",
				pair.Old, pair.New, collision.Variable, collision.Reason,
				collision.OldSlot, collision.NewSlot, collision.OldType, collision.NewType,
			))
		}
	}

	ids := make([]string, 0, len(a.contracts))
	for id := range a.contracts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		rec := a.contracts[id]
		if !rec.Proxy || strings.TrimSpace(rec.Initializer) == "" {
			continue
		}
		finding := fmt.Sprintf(
			"proxy contract %s initializer %s: repeated initialization / reinitialization risk",
			rec.ID, rec.Initializer,
		)
		verdict.Findings = append(verdict.Findings, finding)
	}

	return verdict
}

const snapshotVersion = 1

type snapshotContract struct {
	ID          string         `json:"id"`
	Bases       []string       `json:"bases,omitempty"`
	Variables   []VariableDecl `json:"variables,omitempty"`
	Proxy       bool           `json:"proxy,omitempty"`
	Initializer string         `json:"initializer,omitempty"`
}

type snapshotPair struct {
	Old        string      `json:"old"`
	New        string      `json:"new"`
	Collisions []Collision `json:"collisions"`
}

type snapshotPayload struct {
	Version    int                `json:"version"`
	Contracts  []snapshotContract `json:"contracts"`
	Collisions []snapshotPair     `json:"collisions"`
}

// ExportSnapshot serialises the whole auditor state.
func (a *StorageLayoutAuditor) ExportSnapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ids := make([]string, 0, len(a.contracts))
	for id := range a.contracts {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	payload := snapshotPayload{
		Version:    snapshotVersion,
		Contracts:  make([]snapshotContract, 0, len(ids)),
		Collisions: make([]snapshotPair, 0, len(a.collisionOrder)),
	}
	for _, id := range ids {
		rec := a.contracts[id]
		payload.Contracts = append(payload.Contracts, snapshotContract{
			ID:          rec.ID,
			Bases:       cloneStrings(rec.Bases),
			Variables:   cloneVariables(rec.Variables),
			Proxy:       rec.Proxy,
			Initializer: rec.Initializer,
		})
	}
	for _, pair := range a.collisionOrder {
		payload.Collisions = append(payload.Collisions, snapshotPair{
			Old:        pair.Old,
			New:        pair.New,
			Collisions: cloneCollisions(a.collisions[pair]),
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if exceedsLimit(len(data), a.cfg.MaxSnapshotBytes) {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

func collisionReasonValid(reason string) bool {
	return reason == CollisionSlotMoved || reason == CollisionTypeChanged
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *StorageLayoutAuditor) RestoreSnapshot(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if exceedsLimit(len(data), a.cfg.MaxSnapshotBytes) {
		return ErrSnapshotTooLarge
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if payload.Contracts == nil || payload.Collisions == nil {
		return ErrBadSnapshot
	}
	if exceedsLimit(len(payload.Contracts), a.cfg.MaxContracts) {
		return ErrContractLimit
	}

	totalVariables := 0
	for _, contract := range payload.Contracts {
		totalVariables += len(contract.Variables)
	}
	if exceedsLimit(totalVariables, a.cfg.MaxVariables) {
		return ErrVariableLimit
	}

	contracts := make(map[string]*contractRecord, len(payload.Contracts))
	for _, contract := range payload.Contracts {
		id := contract.ID
		if strings.TrimSpace(id) == "" {
			return ErrBadSnapshot
		}
		if _, exists := contracts[id]; exists {
			return ErrBadSnapshot
		}
		contracts[id] = &contractRecord{
			ID:          id,
			Bases:       cloneStrings(contract.Bases),
			Variables:   cloneVariables(contract.Variables),
			Proxy:       contract.Proxy,
			Initializer: contract.Initializer,
		}
	}

	for _, rec := range contracts {
		for _, base := range rec.Bases {
			if strings.TrimSpace(base) == "" {
				return ErrBadSnapshot
			}
			if _, ok := contracts[base]; !ok {
				return ErrBadSnapshot
			}
		}
	}

	for _, rec := range contracts {
		order, err := linearizeContracts(contracts, rec.ID, nil)
		if err != nil {
			return ErrBadSnapshot
		}
		if exceedsLimit(len(order), a.cfg.MaxInheritanceDepth) {
			return ErrInheritanceDepth
		}
		names := make(map[string]struct{}, totalVariables)
		for _, id := range order {
			for _, decl := range contracts[id].Variables {
				if _, exists := names[decl.Name]; exists {
					return ErrBadSnapshot
				}
				names[decl.Name] = struct{}{}
			}
		}
	}

	collisions := make(map[versionPair][]Collision)
	collisionOrder := make([]versionPair, 0, len(payload.Collisions))
	seenPairs := make(map[versionPair]struct{}, len(payload.Collisions))
	for _, pairSnapshot := range payload.Collisions {
		if _, ok := contracts[pairSnapshot.Old]; !ok {
			return ErrBadSnapshot
		}
		if _, ok := contracts[pairSnapshot.New]; !ok {
			return ErrBadSnapshot
		}
		pair := versionPair{Old: pairSnapshot.Old, New: pairSnapshot.New}
		if _, exists := seenPairs[pair]; exists {
			return ErrBadSnapshot
		}
		seenPairs[pair] = struct{}{}

		seenCollisions := make(map[string]struct{}, len(pairSnapshot.Collisions))
		for _, collision := range pairSnapshot.Collisions {
			if !collisionReasonValid(collision.Reason) {
				return ErrBadSnapshot
			}
			identity := collisionIdentity(collision)
			if _, exists := seenCollisions[identity]; exists {
				continue
			}
			seenCollisions[identity] = struct{}{}
			collisions[pair] = append(collisions[pair], collision)
		}
		collisionOrder = append(collisionOrder, pair)
	}

	a.contracts = contracts
	a.collisions = collisions
	a.collisionOrder = collisionOrder
	return nil
}
