package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidApp         = errors.New("invalid application id")
	ErrAppNotFound        = errors.New("application not found")
	ErrDuplicateComponent = errors.New("duplicate component")
	ErrComponentLimit     = errors.New("component limit exceeded")
	ErrFilterLimit        = errors.New("intent filter limit exceeded")
	ErrPermissionLimit    = errors.New("permission reference limit exceeded")
	ErrUnknownComponent   = errors.New("component not found")
	ErrInvalidPermission  = errors.New("invalid permission name")
	ErrSnapshotTooLarge   = errors.New("snapshot too large")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Component kinds.
const (
	KindActivity = "activity"
	KindService  = "service"
	KindReceiver = "receiver"
	KindProvider = "provider"
)

// Permission protection levels.
const (
	LevelNormal    = "normal"
	LevelDangerous = "dangerous"
	LevelSignature = "signature"
	LevelUndefined = "undefined"
)

// Export reasons reported by ExportedState.
const (
	ReasonExplicit       = "explicit"
	ReasonImplicitFilter = "implicit_filter"
	ReasonNotExported    = "not_exported"
)

// AuditConfig carries the hard limits of one auditor.
type AuditConfig struct {
	MaxComponents     int
	MaxFilters        int
	MaxPermissionRefs int
	MaxSnapshotBytes  int
}

// IntentFilter is one intent filter declared by a component.
type IntentFilter struct {
	Actions    []string
	Categories []string
	Schemes    []string
}

// Component is one manifest component declaration.
type Component struct {
	Name       string
	Kind       string
	Exported   *bool
	Permission string
	Filters    []IntentFilter
}

// PermissionDecl is one permission declaration of the application.
type PermissionDecl struct {
	Name  string
	Level string
}

// AppManifest is the extracted description of one application package.
type AppManifest struct {
	Package     string
	Debuggable  bool
	Components  []Component
	Permissions []PermissionDecl
}

// ManifestSummary reports the parsed sizes of one application.
type ManifestSummary struct {
	Package     string
	Components  int
	Filters     int
	Permissions int
}

// ExportState is the resolved export state of one component.
type ExportState struct {
	Exported bool
	Reason   string
}

// FilterHit is one action and category reachable through a filter.
type FilterHit struct {
	Action   string
	Category string
}

// Exposure is one externally reachable component.
type Exposure struct {
	Component string
	Kind      string
	Entry     string
	Reason    string
}

// ExposureVerdict summarises the exposure surface of one application.
type ExposureVerdict struct {
	App        string
	Total      int
	Exposures  []Exposure
	Debuggable bool
}

// AndroidComponentAuditor keeps registered applications and their exposure.
type AndroidComponentAuditor struct {
	cfg AuditConfig
}

// NewAndroidComponentAuditor builds an empty auditor with the given limits.
func NewAndroidComponentAuditor(cfg AuditConfig) *AndroidComponentAuditor {
	return &AndroidComponentAuditor{cfg: cfg}
}

// RegisterApplication stores one application manifest.
func (a *AndroidComponentAuditor) RegisterApplication(appID string, manifest AppManifest) error {
	return errNotImplemented
}

// MergeSplitPackages merges the parts of a split application package.
func (a *AndroidComponentAuditor) MergeSplitPackages(appID string, parts []AppManifest) error {
	return errNotImplemented
}

// ParseManifest reports the parsed sizes of one application.
func (a *AndroidComponentAuditor) ParseManifest(appID string) (ManifestSummary, error) {
	return ManifestSummary{}, errNotImplemented
}

// EnumerateComponents lists the components of one application.
func (a *AndroidComponentAuditor) EnumerateComponents(appID string) ([]Component, error) {
	return nil, errNotImplemented
}

// ExportedState resolves the export state of one component.
func (a *AndroidComponentAuditor) ExportedState(appID, componentName string) (ExportState, error) {
	return ExportState{}, errNotImplemented
}

// CheckPermissionLevel returns the protection level of a referenced permission.
func (a *AndroidComponentAuditor) CheckPermissionLevel(appID, permission string) (string, error) {
	return "", errNotImplemented
}

// AnalyzeIntentFilters lists the reachable entries of one component.
func (a *AndroidComponentAuditor) AnalyzeIntentFilters(appID, componentName string) ([]FilterHit, error) {
	return nil, errNotImplemented
}

// ExposureVerdict summarises the reachable components of one application.
func (a *AndroidComponentAuditor) ExposureVerdict(appID string) (ExposureVerdict, error) {
	return ExposureVerdict{}, errNotImplemented
}

// Debuggable reports whether the application was registered as debuggable.
func (a *AndroidComponentAuditor) Debuggable(appID string) bool {
	return false
}

// ExportSnapshot serialises the whole auditor state.
func (a *AndroidComponentAuditor) ExportSnapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *AndroidComponentAuditor) RestoreSnapshot(data []byte) error {
	return errNotImplemented
}
