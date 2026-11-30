package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDataset    = errors.New("invalid dataset")
	ErrDatasetExists     = errors.New("dataset already registered")
	ErrUnknownDataset    = errors.New("unknown dataset")
	ErrInvalidVersion    = errors.New("invalid version")
	ErrVersionConflict   = errors.New("version conflict")
	ErrCandidatePending  = errors.New("candidate already pending")
	ErrUnknownVersion    = errors.New("unknown version")
	ErrNotValidated      = errors.New("version not validated")
	ErrIncompatibleRead  = errors.New("read compatibility violated")
	ErrIncompatibleWrite = errors.New("write compatibility violated")
	ErrAliasAmbiguous    = errors.New("alias is ambiguous")
	ErrAliasCycle        = errors.New("alias chain contains a cycle")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot")
	ErrActiveConflict    = errors.New("snapshot active version conflict")
)

// CompatDirection tells the gate which side of a schema change is being
// judged: new version reading old data, or old writers writing into the new
// version.
type CompatDirection int

const (
	DirectionRead CompatDirection = iota
	DirectionWrite
)

// FieldType is the wire type of one dataset field.
type FieldType int

const (
	TypeInt FieldType = iota
	TypeFloat
	TypeString
)

// VersionStatus is the lifecycle state of a schema version.
type VersionStatus string

const (
	VersionDraft     VersionStatus = "draft"
	VersionValidated VersionStatus = "validated"
	VersionActive    VersionStatus = "active"
	VersionRetired   VersionStatus = "retired"
)

// FieldSpec describes one field of a candidate schema version.
type FieldSpec struct {
	Name     string
	Type     FieldType
	Required bool
	Default  string
	Aliases  []string
}

// SchemaVersion is one immutable entry of a dataset version chain.
type SchemaVersion struct {
	Version string
	Dataset string
	Fields  []FieldSpec
}

// GateLimits bounds the size of a dataset version chain.
type GateLimits struct {
	MaxVersions         int
	MaxFieldsPerVersion int
	MaxAliasesPerField  int
}

// SchemaDiff reports the change between two versions of the same dataset.
type SchemaDiff struct {
	Added         []string
	Removed       []string
	Widened       []string
	Narrowed      []string
	DefaultsAdded []string
}

// SchemaCompatGate keeps the per-dataset schema version chains and decides
// whether a candidate can be published.
type SchemaCompatGate struct {
	limits GateLimits
}

// NewSchemaCompatGate builds an empty gate with the given limits.
func NewSchemaCompatGate(limits GateLimits) *SchemaCompatGate {
	return &SchemaCompatGate{limits: limits}
}

// RegisterDataset creates an empty version chain for a dataset.
func (g *SchemaCompatGate) RegisterDataset(dataset string) error {
	return errNotImplemented
}

// SubmitCandidate appends a candidate version to the dataset chain and
// returns its version name.
func (g *SchemaCompatGate) SubmitCandidate(v SchemaVersion) (string, error) {
	return "", errNotImplemented
}

// Validate checks a candidate against the currently active version for one
// direction and marks it validated on success.
func (g *SchemaCompatGate) Validate(dataset, version string, dir CompatDirection) error {
	return errNotImplemented
}

// Publish promotes a validated version to active and retires the previous
// active version.
func (g *SchemaCompatGate) Publish(dataset, version string) error {
	return errNotImplemented
}

// Retire moves an active version to retired without promoting another one.
func (g *SchemaCompatGate) Retire(dataset, version string) error {
	return errNotImplemented
}

// ActiveVersion reports the version currently receiving writes.
func (g *SchemaCompatGate) ActiveVersion(dataset string) (string, bool) {
	return "", false
}

// ResolveField maps a historical field name to the canonical name used by the
// requested version.
func (g *SchemaCompatGate) ResolveField(dataset, version, name string) (string, bool, error) {
	return "", false, errNotImplemented
}

// Compare reports the structural difference between two versions.
func (g *SchemaCompatGate) Compare(dataset, from, to string) (SchemaDiff, error) {
	return SchemaDiff{}, errNotImplemented
}

// Status reports the lifecycle state of one version.
func (g *SchemaCompatGate) Status(dataset, version string) (VersionStatus, bool) {
	return "", false
}

// FillDefaults completes a record with the defaults declared by a version.
func (g *SchemaCompatGate) FillDefaults(dataset, version string, record map[string]string) (map[string]string, error) {
	return nil, errNotImplemented
}

// Versions lists the version names of a dataset in registration order.
func (g *SchemaCompatGate) Versions(dataset string) []string {
	return nil
}

// Snapshot serialises the version chains, aliases and active pointers.
func (g *SchemaCompatGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the gate state from a snapshot payload.
func (g *SchemaCompatGate) Restore(data []byte) error {
	return errNotImplemented
}
