package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const (
	snapshotFormat  = "gsb/dataset-license-registry"
	snapshotVersion = 1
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

type datasetKey struct {
	tenant  string
	id      string
	version string
}

// DatasetLicenseRegistry is the dataset license and derivative registry.
type DatasetLicenseRegistry struct {
	mu sync.Mutex

	cfg      RegistryConfig
	now      time.Time
	clockSet bool

	datasets    map[datasetKey]Dataset
	licenses    map[datasetKey]License
	grants      map[string]Grant
	derivatives map[datasetKey]Derivative
	nextGrant   uint64
}

// NewDatasetLicenseRegistry builds an empty registry with the given capacity.
func NewDatasetLicenseRegistry(cfg RegistryConfig) *DatasetLicenseRegistry {
	return &DatasetLicenseRegistry{
		cfg:         normalizeConfig(cfg),
		datasets:    make(map[datasetKey]Dataset),
		licenses:    make(map[datasetKey]License),
		grants:      make(map[string]Grant),
		derivatives: make(map[datasetKey]Derivative),
	}
}

// SetNow injects the clock used by registration and use evaluation.
func (r *DatasetLicenseRegistry) SetNow(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
	r.clockSet = true
}

// RegisterDataset registers one dataset version for a tenant.
func (r *DatasetLicenseRegistry) RegisterDataset(tenant string, spec DatasetSpec) (Dataset, error) {
	tenant = strings.TrimSpace(tenant)
	id := strings.TrimSpace(spec.ID)
	version := strings.TrimSpace(spec.Version)
	if tenant == "" {
		return Dataset{}, ErrInvalidTenant
	}
	if id == "" || version == "" {
		return Dataset{}, ErrInvalidDataset
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	key := datasetKey{tenant: tenant, id: id, version: version}
	if _, exists := r.datasets[key]; exists {
		return Dataset{}, ErrDuplicateDataset
	}
	if r.tenantDatasetCountLocked(tenant) >= r.cfg.MaxDatasetsPerTenant {
		return Dataset{}, ErrDatasetCapacity
	}

	ds := Dataset{
		Tenant:       tenant,
		ID:           id,
		Name:         strings.TrimSpace(spec.Name),
		Version:      version,
		Status:       DatasetRegistered,
		RegisteredAt: r.currentTimeLocked(),
		Depth:        0,
	}
	r.datasets[key] = ds
	return ds, nil
}

// BindLicense attaches license terms to one dataset version.
func (r *DatasetLicenseRegistry) BindLicense(tenant, datasetID, version string, terms LicenseTerms) (License, error) {
	tenant = strings.TrimSpace(tenant)
	datasetID = strings.TrimSpace(datasetID)
	version = strings.TrimSpace(version)
	if tenant == "" {
		return License{}, ErrInvalidTenant
	}
	if datasetID == "" || version == "" {
		return License{}, ErrInvalidDataset
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	key := datasetKey{tenant: tenant, id: datasetID, version: version}
	ds, ok := r.datasets[key]
	if !ok {
		return License{}, ErrDatasetNotFound
	}
	if _, exists := r.licenses[key]; exists {
		return License{}, ErrLicenseBound
	}
	normalized, ok := normalizeTerms(terms)
	if !ok {
		return License{}, ErrInvalidLicense
	}

	license := License{
		DatasetID:      datasetID,
		Version:        version,
		Terms:          normalized,
		Status:         LicenseActive,
		BoundAt:        r.currentTimeLocked(),
		LicenseVersion: 1,
	}
	ds.Status = DatasetLicensed
	r.datasets[key] = ds
	r.licenses[key] = license
	return cloneLicense(license), nil
}

// ApplyUse evaluates one use application against the bound license.
func (r *DatasetLicenseRegistry) ApplyUse(tenant string, req UseRequest) (Grant, error) {
	tenant = strings.TrimSpace(tenant)
	datasetID := strings.TrimSpace(req.DatasetID)
	version := strings.TrimSpace(req.Version)
	if tenant == "" {
		return Grant{}, ErrInvalidTenant
	}
	if datasetID == "" || version == "" {
		return Grant{}, errors.Join(ErrInvalidUse, ErrInvalidDataset)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	key := datasetKey{tenant: tenant, id: datasetID, version: version}
	if _, ok := r.datasets[key]; !ok {
		return Grant{}, ErrDatasetNotFound
	}
	license, ok := r.licenses[key]
	if !ok {
		return Grant{}, ErrLicenseMissing
	}
	if license.Status == LicenseRevoke {
		return Grant{}, ErrLicenseRevoked
	}

	at := req.At
	if at.IsZero() {
		at = r.currentTimeLocked()
	}
	if at.Before(license.Terms.ValidFrom) || at.After(license.Terms.ValidUntil) {
		return Grant{}, ErrLicenseExpired
	}

	purpose := strings.TrimSpace(req.Purpose)
	if !containsString(license.Terms.AllowedPurposes, purpose) {
		return Grant{}, ErrPurposeNotAllowed
	}
	territory := strings.TrimSpace(req.Territory)
	if !containsString(license.Terms.Territories, territory) {
		return Grant{}, ErrTerritoryNotAllowed
	}
	if req.Redistribute && !license.Terms.Redistribution {
		return Grant{}, ErrRedistributionDenied
	}
	if req.Redistribute && license.Terms.AttributionRequired && !req.AttributionOffered {
		return Grant{}, ErrAttributionRequired
	}

	r.nextGrant++
	grant := Grant{
		ID:             fmt.Sprintf("grant-%016d", r.nextGrant),
		Tenant:         tenant,
		DatasetID:      datasetID,
		Version:        version,
		Purpose:        purpose,
		Territory:      territory,
		At:             at,
		LicenseVersion: license.LicenseVersion,
		Status:         GrantActive,
	}
	r.grants[grant.ID] = grant
	return grant, nil
}

// RegisterDerivative registers a derived dataset that inherits the strictest
// terms of its parent grants.
func (r *DatasetLicenseRegistry) RegisterDerivative(tenant string, req DerivativeRequest) (Derivative, error) {
	tenant = strings.TrimSpace(tenant)
	childID := strings.TrimSpace(req.ChildID)
	version := strings.TrimSpace(req.Version)
	if tenant == "" {
		return Derivative{}, ErrInvalidTenant
	}
	if childID == "" || version == "" {
		return Derivative{}, errors.Join(ErrInvalidDerivative, ErrInvalidDataset)
	}
	if len(req.ParentGrants) == 0 {
		return Derivative{}, ErrInvalidDerivative
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	key := datasetKey{tenant: tenant, id: childID, version: version}
	if _, exists := r.datasets[key]; exists {
		return Derivative{}, errors.Join(ErrDuplicateDataset, ErrDerivativeDuplicate)
	}
	if r.tenantDatasetCountLocked(tenant) >= r.cfg.MaxDatasetsPerTenant {
		return Derivative{}, ErrDatasetCapacity
	}

	now := r.currentTimeLocked()
	parentIDs := make([]string, 0, len(req.ParentGrants))
	seenParents := make(map[string]struct{}, len(req.ParentGrants))
	parentTerms := make([]LicenseTerms, 0, len(req.ParentGrants))
	maxParentDepth := 0

	for _, rawID := range req.ParentGrants {
		grantID := strings.TrimSpace(rawID)
		if grantID == "" {
			return Derivative{}, ErrInvalidDerivative
		}
		if _, seen := seenParents[grantID]; seen {
			continue
		}
		seenParents[grantID] = struct{}{}

		grant, ok := r.grants[grantID]
		if !ok || grant.Tenant != tenant || grant.Status != GrantActive {
			return Derivative{}, errors.Join(ErrGrantNotFound, ErrInvalidDerivative)
		}
		parentKey := datasetKey{tenant: tenant, id: grant.DatasetID, version: grant.Version}
		parentDataset, ok := r.datasets[parentKey]
		if !ok {
			return Derivative{}, ErrDatasetNotFound
		}
		parentLicense, ok := r.licenses[parentKey]
		if !ok {
			return Derivative{}, ErrLicenseMissing
		}
		if parentLicense.LicenseVersion != grant.LicenseVersion {
			return Derivative{}, ErrLicenseMissing
		}
		if parentLicense.Status == LicenseRevoke {
			return Derivative{}, ErrLicenseRevoked
		}
		if now.Before(parentLicense.Terms.ValidFrom) || now.After(parentLicense.Terms.ValidUntil) {
			return Derivative{}, ErrLicenseExpired
		}

		parentIDs = append(parentIDs, grantID)
		parentTerms = append(parentTerms, cloneTerms(parentLicense.Terms))
		if parentDataset.Depth > maxParentDepth {
			maxParentDepth = parentDataset.Depth
		}
	}

	depth := maxParentDepth + 1
	if depth > r.cfg.MaxDerivationDepth {
		return Derivative{}, ErrDerivationDepth
	}
	terms, ok := mergeStrictTerms(parentTerms)
	if !ok {
		return Derivative{}, ErrInvalidDerivative
	}

	ds := Dataset{
		Tenant:       tenant,
		ID:           childID,
		Name:         strings.TrimSpace(req.Name),
		Version:      version,
		Status:       DatasetDerived,
		RegisteredAt: now,
		Depth:        depth,
	}
	derived := Derivative{
		ChildID:      childID,
		Tenant:       tenant,
		Name:         ds.Name,
		ParentGrants: append([]string(nil), parentIDs...),
		Terms:        cloneTerms(terms),
		Depth:        depth,
		RegisteredAt: now,
	}
	license := License{
		DatasetID:      childID,
		Version:        version,
		Terms:          cloneTerms(terms),
		Status:         LicenseActive,
		BoundAt:        now,
		LicenseVersion: 1,
	}

	r.datasets[key] = ds
	r.licenses[key] = license
	r.derivatives[key] = derived
	return cloneDerivative(derived), nil
}

// RevokeLicense revokes the license of one dataset version.
func (r *DatasetLicenseRegistry) RevokeLicense(tenant, datasetID, version, reason string) error {
	tenant = strings.TrimSpace(tenant)
	datasetID = strings.TrimSpace(datasetID)
	version = strings.TrimSpace(version)
	if tenant == "" {
		return ErrInvalidTenant
	}
	if datasetID == "" || version == "" {
		return ErrInvalidDataset
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	key := datasetKey{tenant: tenant, id: datasetID, version: version}
	ds, ok := r.datasets[key]
	if !ok {
		return ErrDatasetNotFound
	}
	license, ok := r.licenses[key]
	if !ok {
		return ErrLicenseMissing
	}
	if license.Status == LicenseRevoke {
		return ErrLicenseRevoked
	}

	license.Status = LicenseRevoke
	ds.Status = DatasetRevoked
	r.licenses[key] = license
	r.datasets[key] = ds
	return nil
}

// Obligations lists the active obligations of one dataset version.
func (r *DatasetLicenseRegistry) Obligations(tenant, datasetID, version string) ([]string, error) {
	tenant = strings.TrimSpace(tenant)
	datasetID = strings.TrimSpace(datasetID)
	version = strings.TrimSpace(version)
	if tenant == "" {
		return nil, ErrInvalidTenant
	}
	if datasetID == "" || version == "" {
		return nil, ErrInvalidDataset
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	key := datasetKey{tenant: tenant, id: datasetID, version: version}
	if _, ok := r.datasets[key]; !ok {
		return nil, ErrDatasetNotFound
	}
	license, ok := r.licenses[key]
	if !ok {
		return nil, ErrLicenseMissing
	}
	return obligationsFor(license.Terms), nil
}

// Grants returns the approved uses of one dataset version.
func (r *DatasetLicenseRegistry) Grants(tenant, datasetID, version string) []Grant {
	tenant = strings.TrimSpace(tenant)
	datasetID = strings.TrimSpace(datasetID)
	version = strings.TrimSpace(version)
	if tenant == "" || datasetID == "" || version == "" {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	ids := make([]string, 0)
	for id, grant := range r.grants {
		if grant.Tenant == tenant && grant.DatasetID == datasetID && grant.Version == version {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]Grant, 0, len(ids))
	for _, id := range ids {
		out = append(out, r.grants[id])
	}
	return out
}

// DatasetOf returns one dataset version record.
func (r *DatasetLicenseRegistry) DatasetOf(tenant, datasetID, version string) (Dataset, bool) {
	tenant = strings.TrimSpace(tenant)
	datasetID = strings.TrimSpace(datasetID)
	version = strings.TrimSpace(version)
	if tenant == "" || datasetID == "" || version == "" {
		return Dataset{}, false
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	ds, ok := r.datasets[datasetKey{tenant: tenant, id: datasetID, version: version}]
	return ds, ok
}

// LicenseOf returns the bound license of one dataset version.
func (r *DatasetLicenseRegistry) LicenseOf(tenant, datasetID, version string) (License, bool) {
	tenant = strings.TrimSpace(tenant)
	datasetID = strings.TrimSpace(datasetID)
	version = strings.TrimSpace(version)
	if tenant == "" || datasetID == "" || version == "" {
		return License{}, false
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	license, ok := r.licenses[datasetKey{tenant: tenant, id: datasetID, version: version}]
	if !ok {
		return License{}, false
	}
	return cloneLicense(license), true
}

// Stats reports the tenant wide counters.
func (r *DatasetLicenseRegistry) Stats(tenant string) TenantStats {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return TenantStats{}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	var stats TenantStats
	for key, ds := range r.datasets {
		if key.tenant != tenant {
			continue
		}
		stats.Datasets++
		if ds.Status == DatasetLicensed {
			stats.Licensed++
		}
	}
	for key := range r.derivatives {
		if key.tenant == tenant {
			stats.Derivatives++
		}
	}
	for _, grant := range r.grants {
		if grant.Tenant == tenant {
			stats.Grants++
		}
	}
	return stats
}

type snapshotLicenseRecord struct {
	Tenant  string  `json:"tenant"`
	License License `json:"license"`
}

type snapshotDerivativeRecord struct {
	Tenant     string     `json:"tenant"`
	Version    string     `json:"version"`
	Derivative Derivative `json:"derivative"`
}

type registrySnapshot struct {
	Format      string                     `json:"format"`
	Version     int                        `json:"version"`
	Config      RegistryConfig             `json:"config"`
	Now         time.Time                  `json:"now,omitempty"`
	NextGrant   uint64                     `json:"next_grant"`
	Datasets    []Dataset                  `json:"datasets"`
	Licenses    []snapshotLicenseRecord    `json:"licenses"`
	Grants      []Grant                    `json:"grants"`
	Derivatives []snapshotDerivativeRecord `json:"derivatives"`
}

// Snapshot serialises the complete registry state.
func (r *DatasetLicenseRegistry) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	snap := registrySnapshot{
		Format:      snapshotFormat,
		Version:     snapshotVersion,
		Config:      r.cfg,
		Now:         r.now,
		NextGrant:   r.nextGrant,
		Datasets:    make([]Dataset, 0, len(r.datasets)),
		Licenses:    make([]snapshotLicenseRecord, 0, len(r.licenses)),
		Grants:      make([]Grant, 0, len(r.grants)),
		Derivatives: make([]snapshotDerivativeRecord, 0, len(r.derivatives)),
	}

	datasetKeys := sortedDatasetKeys(r.datasets)
	for _, key := range datasetKeys {
		snap.Datasets = append(snap.Datasets, r.datasets[key])
	}
	licenseKeys := sortedDatasetKeys(r.licenses)
	for _, key := range licenseKeys {
		snap.Licenses = append(snap.Licenses, snapshotLicenseRecord{
			Tenant:  key.tenant,
			License: cloneLicense(r.licenses[key]),
		})
	}
	grantIDs := make([]string, 0, len(r.grants))
	for id := range r.grants {
		grantIDs = append(grantIDs, id)
	}
	sort.Strings(grantIDs)
	for _, id := range grantIDs {
		snap.Grants = append(snap.Grants, r.grants[id])
	}
	derivativeKeys := sortedDatasetKeys(r.derivatives)
	for _, key := range derivativeKeys {
		snap.Derivatives = append(snap.Derivatives, snapshotDerivativeRecord{
			Tenant:     key.tenant,
			Version:    key.version,
			Derivative: cloneDerivative(r.derivatives[key]),
		})
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("snapshot registry: %w", err)
	}
	return data, nil
}

// Restore replaces the registry state from a snapshot payload.
func (r *DatasetLicenseRegistry) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snap registrySnapshot
	if err := decoder.Decode(&snap); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if snap.Format != snapshotFormat || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snap.Config.MaxDatasetsPerTenant <= 0 || snap.Config.MaxDerivationDepth <= 0 {
		return ErrBadSnapshot
	}

	restored, err := buildRestoredState(snap)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	clockSet := r.clockSet
	now := r.now
	r.cfg = restored.cfg
	r.datasets = restored.datasets
	r.licenses = restored.licenses
	r.grants = restored.grants
	r.derivatives = restored.derivatives
	r.nextGrant = restored.nextGrant
	r.clockSet = clockSet
	r.now = now
	if !clockSet && !snap.Now.IsZero() {
		r.now = snap.Now
		r.clockSet = true
	}
	return nil
}

type restoredState struct {
	cfg         RegistryConfig
	datasets    map[datasetKey]Dataset
	licenses    map[datasetKey]License
	grants      map[string]Grant
	derivatives map[datasetKey]Derivative
	nextGrant   uint64
}

func buildRestoredState(snap registrySnapshot) (restoredState, error) {
	state := restoredState{
		cfg:         snap.Config,
		datasets:    make(map[datasetKey]Dataset, len(snap.Datasets)),
		licenses:    make(map[datasetKey]License, len(snap.Licenses)),
		grants:      make(map[string]Grant, len(snap.Grants)),
		derivatives: make(map[datasetKey]Derivative, len(snap.Derivatives)),
		nextGrant:   snap.NextGrant,
	}
	tenantCounts := make(map[string]int)

	for _, ds := range snap.Datasets {
		ds.Tenant = strings.TrimSpace(ds.Tenant)
		ds.ID = strings.TrimSpace(ds.ID)
		ds.Version = strings.TrimSpace(ds.Version)
		if ds.Tenant == "" || ds.ID == "" || ds.Version == "" || ds.Depth < 0 {
			return restoredState{}, ErrBadSnapshot
		}
		if !validDatasetStatus(ds.Status) {
			return restoredState{}, ErrBadSnapshot
		}
		if (ds.Status == DatasetDerived && ds.Depth < 1) || ((ds.Status == DatasetRegistered || ds.Status == DatasetLicensed) && ds.Depth != 0) {
			return restoredState{}, ErrBadSnapshot
		}
		key := datasetKey{tenant: ds.Tenant, id: ds.ID, version: ds.Version}
		if _, exists := state.datasets[key]; exists {
			return restoredState{}, ErrBadSnapshot
		}
		state.datasets[key] = ds
		tenantCounts[ds.Tenant]++
		if tenantCounts[ds.Tenant] > state.cfg.MaxDatasetsPerTenant {
			return restoredState{}, ErrBadSnapshot
		}
	}

	for _, rec := range snap.Licenses {
		tenant := strings.TrimSpace(rec.Tenant)
		license := rec.License
		license.DatasetID = strings.TrimSpace(license.DatasetID)
		license.Version = strings.TrimSpace(license.Version)
		if tenant == "" || license.DatasetID == "" || license.Version == "" || license.LicenseVersion < 1 {
			return restoredState{}, ErrBadSnapshot
		}
		if license.Status != LicenseActive && license.Status != LicenseRevoke {
			return restoredState{}, ErrBadSnapshot
		}
		normalized, ok := normalizeTerms(license.Terms)
		if !ok {
			return restoredState{}, ErrBadSnapshot
		}
		license.Terms = normalized
		key := datasetKey{tenant: tenant, id: license.DatasetID, version: license.Version}
		ds, exists := state.datasets[key]
		if !exists {
			return restoredState{}, ErrBadSnapshot
		}
		if _, duplicate := state.licenses[key]; duplicate {
			return restoredState{}, ErrBadSnapshot
		}
		if license.Status == LicenseRevoke {
			if ds.Status != DatasetRevoked {
				return restoredState{}, ErrBadSnapshot
			}
		} else if ds.Status != DatasetLicensed && ds.Status != DatasetDerived {
			return restoredState{}, ErrBadSnapshot
		}
		state.licenses[key] = cloneLicense(license)
	}

	for key, ds := range state.datasets {
		_, hasLicense := state.licenses[key]
		if ds.Status == DatasetRegistered && hasLicense {
			return restoredState{}, ErrBadSnapshot
		}
		if (ds.Status == DatasetLicensed || ds.Status == DatasetDerived || ds.Status == DatasetRevoked) && !hasLicense {
			return restoredState{}, ErrBadSnapshot
		}
	}

	for _, grant := range snap.Grants {
		grant.ID = strings.TrimSpace(grant.ID)
		grant.Tenant = strings.TrimSpace(grant.Tenant)
		grant.DatasetID = strings.TrimSpace(grant.DatasetID)
		grant.Version = strings.TrimSpace(grant.Version)
		if grant.ID == "" || grant.Tenant == "" || grant.DatasetID == "" || grant.Version == "" || grant.Status != GrantActive {
			return restoredState{}, ErrBadSnapshot
		}
		if _, duplicate := state.grants[grant.ID]; duplicate {
			return restoredState{}, ErrBadSnapshot
		}
		key := datasetKey{tenant: grant.Tenant, id: grant.DatasetID, version: grant.Version}
		if _, exists := state.datasets[key]; !exists {
			return restoredState{}, ErrBadSnapshot
		}
		license, exists := state.licenses[key]
		if !exists || license.LicenseVersion != grant.LicenseVersion {
			return restoredState{}, ErrBadSnapshot
		}
		state.grants[grant.ID] = grant
		if seq, ok := grantSequence(grant.ID); ok && seq > state.nextGrant {
			state.nextGrant = seq
		}
	}

	for _, rec := range snap.Derivatives {
		tenant := strings.TrimSpace(rec.Tenant)
		version := strings.TrimSpace(rec.Version)
		derived := rec.Derivative
		derived.Tenant = strings.TrimSpace(derived.Tenant)
		derived.ChildID = strings.TrimSpace(derived.ChildID)
		if tenant == "" || version == "" || derived.Tenant != tenant || derived.ChildID == "" || derived.Depth < 1 || len(derived.ParentGrants) == 0 {
			return restoredState{}, ErrBadSnapshot
		}
		terms, ok := normalizeTerms(derived.Terms)
		if !ok {
			return restoredState{}, ErrBadSnapshot
		}
		derived.Terms = terms
		key := datasetKey{tenant: tenant, id: derived.ChildID, version: version}
		ds, exists := state.datasets[key]
		if !exists || (ds.Status != DatasetDerived && ds.Status != DatasetRevoked) || ds.Depth != derived.Depth {
			return restoredState{}, ErrBadSnapshot
		}
		license, exists := state.licenses[key]
		if !exists {
			return restoredState{}, ErrBadSnapshot
		}
		if (ds.Status == DatasetDerived && license.Status != LicenseActive) || (ds.Status == DatasetRevoked && license.Status != LicenseRevoke) {
			return restoredState{}, ErrBadSnapshot
		}
		if !terms.Equal(license.Terms) {
			return restoredState{}, ErrBadSnapshot
		}
		for _, parentID := range derived.ParentGrants {
			parentID = strings.TrimSpace(parentID)
			if parentID == "" {
				return restoredState{}, ErrBadSnapshot
			}
			parentGrant, exists := state.grants[parentID]
			if !exists || parentGrant.Tenant != tenant {
				return restoredState{}, ErrBadSnapshot
			}
		}
		if _, duplicate := state.derivatives[key]; duplicate {
			return restoredState{}, ErrBadSnapshot
		}
		derived.ParentGrants = trimUniqueStrings(derived.ParentGrants)
		state.derivatives[key] = cloneDerivative(derived)
	}

	for key, ds := range state.datasets {
		_, hasDerivative := state.derivatives[key]
		if ds.Depth > state.cfg.MaxDerivationDepth {
			return restoredState{}, ErrBadSnapshot
		}
		if (ds.Status == DatasetDerived || (ds.Status == DatasetRevoked && ds.Depth > 0)) && !hasDerivative {
			return restoredState{}, ErrBadSnapshot
		}
	}

	return state, nil
}

func normalizeConfig(cfg RegistryConfig) RegistryConfig {
	if cfg.MaxDatasetsPerTenant <= 0 {
		cfg.MaxDatasetsPerTenant = DefaultMaxDatasetsPerTenant
	}
	if cfg.MaxDerivationDepth <= 0 {
		cfg.MaxDerivationDepth = DefaultMaxDerivationDepth
	}
	return cfg
}

func (r *DatasetLicenseRegistry) currentTimeLocked() time.Time {
	if !r.now.IsZero() {
		return r.now
	}
	return time.Now()
}

func (r *DatasetLicenseRegistry) tenantDatasetCountLocked(tenant string) int {
	count := 0
	for key := range r.datasets {
		if key.tenant == tenant {
			count++
		}
	}
	return count
}

func normalizeTerms(terms LicenseTerms) (LicenseTerms, bool) {
	terms.Type = strings.TrimSpace(terms.Type)
	terms.AllowedPurposes = trimUniqueStrings(terms.AllowedPurposes)
	terms.Territories = trimUniqueStrings(terms.Territories)
	if terms.Type == "" || len(terms.AllowedPurposes) == 0 || len(terms.Territories) == 0 {
		return LicenseTerms{}, false
	}
	if terms.ValidFrom.IsZero() || terms.ValidUntil.IsZero() || !terms.ValidFrom.Before(terms.ValidUntil) {
		return LicenseTerms{}, false
	}
	return terms, true
}

func (terms LicenseTerms) Equal(other LicenseTerms) bool {
	if terms.Type != other.Type || terms.Redistribution != other.Redistribution || terms.AttributionRequired != other.AttributionRequired {
		return false
	}
	if !terms.ValidFrom.Equal(other.ValidFrom) || !terms.ValidUntil.Equal(other.ValidUntil) {
		return false
	}
	return equalStrings(terms.AllowedPurposes, other.AllowedPurposes) && equalStrings(terms.Territories, other.Territories)
}

func mergeStrictTerms(parents []LicenseTerms) (LicenseTerms, bool) {
	if len(parents) == 0 {
		return LicenseTerms{}, false
	}
	merged := cloneTerms(parents[0])
	for _, parent := range parents[1:] {
		merged.AllowedPurposes = intersectStrings(merged.AllowedPurposes, parent.AllowedPurposes)
		merged.Territories = intersectStrings(merged.Territories, parent.Territories)
		merged.Redistribution = merged.Redistribution && parent.Redistribution
		merged.AttributionRequired = merged.AttributionRequired || parent.AttributionRequired
		if parent.ValidFrom.After(merged.ValidFrom) {
			merged.ValidFrom = parent.ValidFrom
		}
		if parent.ValidUntil.Before(merged.ValidUntil) {
			merged.ValidUntil = parent.ValidUntil
		}
	}
	if len(merged.AllowedPurposes) == 0 || len(merged.Territories) == 0 || !merged.ValidFrom.Before(merged.ValidUntil) {
		return LicenseTerms{}, false
	}
	return merged, true
}

func obligationsFor(terms LicenseTerms) []string {
	obligations := make([]string, 0, 3)
	if terms.AttributionRequired {
		obligations = append(obligations, ObligationAttribution)
	}
	if !terms.Redistribution {
		obligations = append(obligations, ObligationNoRedistribution)
	}
	if len(terms.Territories) > 0 {
		obligations = append(obligations, ObligationTerritory)
	}
	sort.Strings(obligations)
	return obligations
}

func trimUniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func intersectStrings(left, right []string) []string {
	if len(left) == 0 || len(right) == 0 {
		return nil
	}
	keep := make(map[string]struct{}, len(right))
	for _, value := range right {
		keep[value] = struct{}{}
	}
	out := make([]string, 0, len(left))
	for _, value := range left {
		if _, ok := keep[value]; ok {
			out = append(out, value)
		}
	}
	return out
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func cloneTerms(terms LicenseTerms) LicenseTerms {
	terms.AllowedPurposes = append([]string(nil), terms.AllowedPurposes...)
	terms.Territories = append([]string(nil), terms.Territories...)
	return terms
}

func cloneLicense(license License) License {
	license.Terms = cloneTerms(license.Terms)
	return license
}

func cloneDerivative(derived Derivative) Derivative {
	derived.ParentGrants = append([]string(nil), derived.ParentGrants...)
	derived.Terms = cloneTerms(derived.Terms)
	return derived
}

func sortedDatasetKeys[T any](values map[datasetKey]T) []datasetKey {
	keys := make([]datasetKey, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].tenant != keys[j].tenant {
			return keys[i].tenant < keys[j].tenant
		}
		if keys[i].id != keys[j].id {
			return keys[i].id < keys[j].id
		}
		return keys[i].version < keys[j].version
	})
	return keys
}

func validDatasetStatus(status string) bool {
	switch status {
	case DatasetRegistered, DatasetLicensed, DatasetDerived, DatasetRevoked:
		return true
	default:
		return false
	}
}

func grantSequence(id string) (uint64, bool) {
	var seq uint64
	if _, err := fmt.Sscanf(id, "grant-%d", &seq); err != nil {
		return 0, false
	}
	return seq, seq > 0
}
