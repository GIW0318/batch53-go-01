package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidVersion     = errors.New("invalid version name")
	ErrVersionExists      = errors.New("version already registered")
	ErrVersionUnknown     = errors.New("version not registered")
	ErrVersionNotServed   = errors.New("version is not served")
	ErrVersionLimit       = errors.New("version limit reached")
	ErrStorageVersion     = errors.New("storage version is not configured")
	ErrInvalidConversion  = errors.New("invalid conversion edge")
	ErrConversionExists   = errors.New("conversion edge already registered")
	ErrNoConversionPath   = errors.New("no conversion path")
	ErrObjectNotFound     = errors.New("object not found")
	ErrGenerationConflict = errors.New("object generation conflict")
	ErrValidation         = errors.New("object failed validation")
	ErrFieldLimit         = errors.New("object field limit reached")
	ErrObjectLimit        = errors.New("object limit reached")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Defaults applied when the router configuration leaves a field unset.
const (
	DefaultMaxVersions = 8
	DefaultMaxFields   = 64
	DefaultMaxObjects  = 10000
)

// VersionSpec describes one served version of a custom resource.
type VersionSpec struct {
	Name     string
	Served   bool
	Defaults map[string]any
	Required []string
}

// Conversion describes a directed field conversion between two versions.
type Conversion struct {
	From    string
	To      string
	Renames map[string]string
	Drop    []string
}

// ObjectView is an object rendered in one version.
type ObjectView struct {
	ID         string
	Version    string
	Generation int64
	Body       map[string]any
}

// VersionInfo summarises one registered version.
type VersionInfo struct {
	Name           string
	Served         bool
	Storage        bool
	DefaultFields  int
	RequiredFields int
}

// RouterConfig carries the hard limits of the router.
type RouterConfig struct {
	MaxVersions int
	MaxFields   int
	MaxObjects  int
}

// CRDConversionRouter routes reads and writes across resource versions.
type CRDConversionRouter struct {
	cfg RouterConfig
}

// NewCRDConversionRouter builds an empty router with the given limits.
func NewCRDConversionRouter(cfg RouterConfig) *CRDConversionRouter {
	return &CRDConversionRouter{cfg: cfg}
}

// RegisterVersion adds a version to the version graph.
func (r *CRDConversionRouter) RegisterVersion(spec VersionSpec) error {
	return errNotImplemented
}

// RegisterConversion adds a directed conversion edge.
func (r *CRDConversionRouter) RegisterConversion(c Conversion) error {
	return errNotImplemented
}

// SetStorageVersion pins the version used for persisted objects.
func (r *CRDConversionRouter) SetStorageVersion(version string) error {
	return errNotImplemented
}

// SetServed toggles the served flag of a registered version.
func (r *CRDConversionRouter) SetServed(version string, served bool) error {
	return errNotImplemented
}

// Convert renders an object body from one version into another.
func (r *CRDConversionRouter) Convert(obj map[string]any, from string, to string) (map[string]any, error) {
	return nil, errNotImplemented
}

// Read returns an object rendered in the requested version.
func (r *CRDConversionRouter) Read(id string, version string) (ObjectView, error) {
	return ObjectView{}, errNotImplemented
}

// Write persists an object supplied in the requested version.
func (r *CRDConversionRouter) Write(id string, version string, body map[string]any, expectedGeneration int64) (int64, error) {
	return 0, errNotImplemented
}

// Validate checks required fields and the field count of one version.
func (r *CRDConversionRouter) Validate(version string, body map[string]any) error {
	return errNotImplemented
}

// Versions lists the registered versions in name order.
func (r *CRDConversionRouter) Versions() []VersionInfo {
	return nil
}

// Object returns the stored object without applying defaults.
func (r *CRDConversionRouter) Object(id string) (ObjectView, bool) {
	return ObjectView{}, false
}

// DeleteObject removes a stored object.
func (r *CRDConversionRouter) DeleteObject(id string) error {
	return errNotImplemented
}

// Snapshot serialises versions, conversions, storage version and objects.
func (r *CRDConversionRouter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the router state from a snapshot payload.
func (r *CRDConversionRouter) Restore(data []byte) error {
	return errNotImplemented
}
