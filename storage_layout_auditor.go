package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// StorageLayoutAuditor keeps contracts and their computed layouts.
type StorageLayoutAuditor struct {
	cfg LayoutConfig
}

// NewStorageLayoutAuditor builds an empty auditor with the given limits.
func NewStorageLayoutAuditor(cfg LayoutConfig) *StorageLayoutAuditor {
	return &StorageLayoutAuditor{cfg: cfg}
}

// RegisterContract stores one contract declaration.
func (a *StorageLayoutAuditor) RegisterContract(id string, spec ContractSpec) error {
	return errNotImplemented
}

// DeclareVariable appends one variable declaration to a stored contract.
func (a *StorageLayoutAuditor) DeclareVariable(contractID string, decl VariableDecl) error {
	return errNotImplemented
}

// Linearization returns the contract order used for slot assignment.
func (a *StorageLayoutAuditor) Linearization(contractID string) ([]string, error) {
	return nil, errNotImplemented
}

// AssignSlots resolves the slot of every state variable.
func (a *StorageLayoutAuditor) AssignSlots(contractID string) ([]SlotAssignment, error) {
	return nil, errNotImplemented
}

// SlotOf reports the slot of one variable, including inherited variables.
func (a *StorageLayoutAuditor) SlotOf(contractID, variable string) (int, bool) {
	return 0, false
}

// CompareVersions diffs the layouts of two contract versions.
func (a *StorageLayoutAuditor) CompareVersions(oldID, newID string) (LayoutDiff, error) {
	return LayoutDiff{}, errNotImplemented
}

// MarkCollision records the collisions between two contract versions.
func (a *StorageLayoutAuditor) MarkCollision(oldID, newID string) []Collision {
	return nil
}

// Verdict reports the audited totals and collisions.
func (a *StorageLayoutAuditor) Verdict() LayoutVerdict {
	return LayoutVerdict{}
}

// ExportSnapshot serialises the whole auditor state.
func (a *StorageLayoutAuditor) ExportSnapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *StorageLayoutAuditor) RestoreSnapshot(data []byte) error {
	return errNotImplemented
}
