package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant        = errors.New("invalid tenant")
	ErrInvalidDataset       = errors.New("invalid dataset")
	ErrDatasetNotFound      = errors.New("dataset not found")
	ErrDuplicateDataset     = errors.New("duplicate dataset version")
	ErrDatasetCapacity      = errors.New("tenant dataset capacity exhausted")
	ErrInvalidLicense       = errors.New("invalid license terms")
	ErrLicenseBound         = errors.New("license already bound to dataset version")
	ErrLicenseMissing       = errors.New("license not bound")
	ErrLicenseExpired       = errors.New("license expired")
	ErrLicenseRevoked       = errors.New("license revoked")
	ErrInvalidUse           = errors.New("invalid use request")
	ErrPurposeNotAllowed    = errors.New("purpose not allowed by license")
	ErrTerritoryNotAllowed  = errors.New("territory not allowed by license")
	ErrRedistributionDenied = errors.New("redistribution not allowed by license")
	ErrAttributionRequired  = errors.New("attribution required for redistribution")
	ErrInvalidDerivative    = errors.New("invalid derivative request")
	ErrDerivativeDuplicate  = errors.New("duplicate derivative")
	ErrDerivationDepth      = errors.New("derivation depth exhausted")
	ErrGrantNotFound        = errors.New("grant not found")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Dataset states.
const (
	DatasetRegistered = "registered"
	DatasetLicensed   = "licensed"
	DatasetDerived    = "derived"
	DatasetRevoked    = "revoked"
)

// License and grant states.
const (
	LicenseActive = "active"
	LicenseRevoke = "revoked"
	GrantActive   = "active"
)

// Obligation names reported for a dataset version.
const (
	ObligationAttribution      = "attribution"
	ObligationNoRedistribution = "no_redistribution"
	ObligationTerritory        = "territory_restricted"
)

// Defaults applied when the registry configuration leaves a field unset.
const (
	DefaultMaxDatasetsPerTenant = 100
	DefaultMaxDerivationDepth   = 5
)

// RegistryConfig carries the per-tenant capacity of the registry.
type RegistryConfig struct {
	MaxDatasetsPerTenant int
	MaxDerivationDepth   int
}

// DatasetSpec is the registration payload of one dataset version.
type DatasetSpec struct {
	ID      string
	Name    string
	Version string
}

// Dataset is one registered dataset version.
type Dataset struct {
	Tenant       string
	ID           string
	Name         string
	Version      string
	Status       string
	RegisteredAt time.Time
	Depth        int
}

// LicenseTerms are the obligations attached to one dataset version.
type LicenseTerms struct {
	Type                string
	AllowedPurposes     []string
	Redistribution      bool
	AttributionRequired bool
	ValidFrom           time.Time
	ValidUntil          time.Time
	Territories         []string
}

// License is one bound license of a dataset version.
type License struct {
	DatasetID      string
	Version        string
	Terms          LicenseTerms
	Status         string
	BoundAt        time.Time
	LicenseVersion int
}

// UseRequest is one application to use a licensed dataset version.
type UseRequest struct {
	DatasetID          string
	Version            string
	Purpose            string
	Territory          string
	At                 time.Time
	Redistribute       bool
	AttributionOffered bool
}

// Grant is one approved use of a dataset version.
type Grant struct {
	ID             string
	Tenant         string
	DatasetID      string
	Version        string
	Purpose        string
	Territory      string
	At             time.Time
	LicenseVersion int
	Status         string
}

// DerivativeRequest is the registration payload of a derived dataset.
type DerivativeRequest struct {
	ChildID      string
	Version      string
	Name         string
	ParentGrants []string
}

// Derivative is one registered derived dataset with inherited terms.
type Derivative struct {
	ChildID      string
	Tenant       string
	Name         string
	ParentGrants []string
	Terms        LicenseTerms
	Depth        int
	RegisteredAt time.Time
}

// TenantStats reports the tenant wide counters of the registry.
type TenantStats struct {
	Datasets    int
	Licensed    int
	Derivatives int
	Grants      int
}

// DatasetLicenseRegistry is the dataset license and derivative registry.
type DatasetLicenseRegistry struct {
	mu  sync.Mutex
	cfg RegistryConfig
}

// NewDatasetLicenseRegistry builds an empty registry with the given capacity.
func NewDatasetLicenseRegistry(cfg RegistryConfig) *DatasetLicenseRegistry {
	return &DatasetLicenseRegistry{cfg: cfg}
}

// SetNow injects the clock used by registration and use evaluation.
func (r *DatasetLicenseRegistry) SetNow(now time.Time) {
}

// RegisterDataset registers one dataset version for a tenant.
func (r *DatasetLicenseRegistry) RegisterDataset(tenant string, spec DatasetSpec) (Dataset, error) {
	return Dataset{}, errNotImplemented
}

// BindLicense attaches license terms to one dataset version.
func (r *DatasetLicenseRegistry) BindLicense(tenant, datasetID, version string, terms LicenseTerms) (License, error) {
	return License{}, errNotImplemented
}

// ApplyUse evaluates one use application against the bound license.
func (r *DatasetLicenseRegistry) ApplyUse(tenant string, req UseRequest) (Grant, error) {
	return Grant{}, errNotImplemented
}

// RegisterDerivative registers a derived dataset that inherits the strictest
// terms of its parent grants.
func (r *DatasetLicenseRegistry) RegisterDerivative(tenant string, req DerivativeRequest) (Derivative, error) {
	return Derivative{}, errNotImplemented
}

// RevokeLicense revokes the license of one dataset version.
func (r *DatasetLicenseRegistry) RevokeLicense(tenant, datasetID, version, reason string) error {
	return errNotImplemented
}

// Obligations lists the active obligations of one dataset version.
func (r *DatasetLicenseRegistry) Obligations(tenant, datasetID, version string) ([]string, error) {
	return nil, errNotImplemented
}

// Grants returns the approved uses of one dataset version.
func (r *DatasetLicenseRegistry) Grants(tenant, datasetID, version string) []Grant {
	return nil
}

// DatasetOf returns one dataset version record.
func (r *DatasetLicenseRegistry) DatasetOf(tenant, datasetID, version string) (Dataset, bool) {
	return Dataset{}, false
}

// LicenseOf returns the bound license of one dataset version.
func (r *DatasetLicenseRegistry) LicenseOf(tenant, datasetID, version string) (License, bool) {
	return License{}, false
}

// Stats reports the tenant wide counters.
func (r *DatasetLicenseRegistry) Stats(tenant string) TenantStats {
	return TenantStats{}
}

// Snapshot serialises the complete registry state.
func (r *DatasetLicenseRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the registry state from a snapshot payload.
func (r *DatasetLicenseRegistry) Restore(data []byte) error {
	return errNotImplemented
}
