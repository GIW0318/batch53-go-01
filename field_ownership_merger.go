package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidManager  = errors.New("invalid manager name")
	ErrInvalidObject   = errors.New("invalid object name")
	ErrEmptyMerge      = errors.New("merge carries no fields")
	ErrObjectNotFound  = errors.New("object not found")
	ErrVersionConflict = errors.New("object version conflict")
	ErrNotOwner        = errors.New("manager does not own the field")
	ErrLimitExceeded   = errors.New("ownership table limit reached")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Merge outcomes of one submission.
const (
	MergeApplied  = "applied"
	MergeConflict = "conflict"
	MergePending  = "pending"
)

// FieldRef addresses one scalar, list element or map key.
type FieldRef struct {
	Path string
	Key  string
}

// MergeRequest is one manager submission against an object version.
type MergeRequest struct {
	Manager     string
	Object      string
	BaseVersion int64
	Force       bool
	Scalar      map[string]string
	List        map[string]map[string]string
	Map         map[string]map[string]string
}

// DesiredState is the expected content used by Compare.
type DesiredState struct {
	Scalar map[string]string
	List   map[string]map[string]string
	Map    map[string]map[string]string
}

// Conflict records one field owned by another manager.
type Conflict struct {
	Field       FieldRef
	Owner       string
	RequestedBy string
}

// Takeover records one forced ownership transfer.
type Takeover struct {
	Field FieldRef
	From  string
	To    string
}

// MergeResult reports the outcome of one merge.
type MergeResult struct {
	State     string
	Version   int64
	Changed   bool
	Conflicts []Conflict
	Takeovers []Takeover
}

// FieldDiff is one difference between actual and desired content.
type FieldDiff struct {
	Field       FieldRef
	Actual      string
	Desired     string
	OnlyActual  bool
	OnlyDesired bool
}

// MergerConfig carries ownership table limits.
type MergerConfig struct {
	MaxManagersPerObject int
	MaxFieldsPerManager  int
	MaxConflicts         int
}

// FieldOwnershipMerger applies manager submissions with field ownership.
type FieldOwnershipMerger struct {
	cfg MergerConfig
}

// NewFieldOwnershipMerger builds an empty merger.
func NewFieldOwnershipMerger(cfg MergerConfig) *FieldOwnershipMerger {
	return &FieldOwnershipMerger{cfg: cfg}
}

// Merge applies one manager submission to an object.
func (m *FieldOwnershipMerger) Merge(req MergeRequest) (MergeResult, error) {
	return MergeResult{}, errNotImplemented
}

// FieldOwner returns the manager owning one field.
func (m *FieldOwnershipMerger) FieldOwner(object, path, key string) (string, bool) {
	return "", false
}

// Value returns one field value of an object.
func (m *FieldOwnershipMerger) Value(object, path, key string) (string, bool) {
	return "", false
}

// Transfer moves one field from its current owner to another manager.
func (m *FieldOwnershipMerger) Transfer(object, from, to string, field FieldRef) error {
	return errNotImplemented
}

// ForceTakeover records one forced ownership change.
func (m *FieldOwnershipMerger) ForceTakeover(object, manager string, field FieldRef) error {
	return errNotImplemented
}

// RemoveManager releases the fields exclusively owned by a manager.
func (m *FieldOwnershipMerger) RemoveManager(object, manager string) ([]FieldRef, error) {
	return nil, errNotImplemented
}

// Compare reports the differences between an object and a desired state.
func (m *FieldOwnershipMerger) Compare(object string, desired DesiredState) ([]FieldDiff, error) {
	return nil, errNotImplemented
}

// Conflicts returns the conflicts recorded for the latest submission.
func (m *FieldOwnershipMerger) Conflicts(object string) ([]Conflict, error) {
	return nil, errNotImplemented
}

// Version returns the current version of an object.
func (m *FieldOwnershipMerger) Version(object string) (int64, error) {
	return 0, errNotImplemented
}

// Snapshot serialises objects, ownership and versions.
func (m *FieldOwnershipMerger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the merger state from a snapshot payload.
func (m *FieldOwnershipMerger) Restore(data []byte) error {
	return errNotImplemented
}
