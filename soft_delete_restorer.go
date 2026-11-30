package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTenant     = errors.New("invalid tenant")
	ErrInvalidResource   = errors.New("invalid resource")
	ErrDuplicateResource = errors.New("duplicate resource id")
	ErrNameConflict      = errors.New("resource name already active")
	ErrParentInactive    = errors.New("parent resource is missing or inactive")
	ErrResourceNotFound  = errors.New("resource not found")
	ErrAlreadyDeleted    = errors.New("resource already deleted")
	ErrNotDeleted        = errors.New("resource is not deleted")
	ErrHasChildren       = errors.New("resource still has active children")
	ErrCascadeLimit      = errors.New("cascade count limit exceeded")
	ErrTombstoneLimit    = errors.New("tombstone count limit exceeded")
	ErrAncestorInactive  = errors.New("ancestor is not active")
	ErrReadOnlyTombstone = errors.New("tombstone is read only")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Resource states.
const (
	ResourceActive  = "active"
	ResourceDeleted = "deleted"
	ResourcePurged  = "purged"
)

// Defaults applied when RestorerConfig leaves a field unset.
const (
	DefaultMaxCascade    = 256
	DefaultMaxTombstones = 10000
	DefaultRetention     = int64(86400)
)

// RestorerConfig carries the hard limits of the restorer.
type RestorerConfig struct {
	MaxCascade    int
	MaxTombstones int
	Retention     int64
}

// ResourceSpec is the caller supplied description of a new resource.
type ResourceSpec struct {
	ID     string
	Name   string
	Parent string
}

// Resource is one stored resource.
type Resource struct {
	ID       string
	Tenant   string
	Name     string
	Parent   string
	Children []string
	State    string
}

// Tombstone is the deletion record of one resource.
type Tombstone struct {
	ID             string
	Tenant         string
	Name           string
	DeletedAt      int64
	RetainUntil    int64
	PendingRestore bool
	ReadOnly       bool
}

// DeleteResult reports the resources removed by one delete or cascade.
type DeleteResult struct {
	Root       string
	Deleted    []string
	Tombstones int
}

// ResourceStatus is the observable state of one resource.
type ResourceStatus struct {
	ID             string
	State          string
	DeletedAt      int64
	RetainUntil    int64
	PendingRestore bool
	ReadOnly       bool
}

// SoftDeleteRestorer keeps per-tenant resources, tombstones and retention.
type SoftDeleteRestorer struct {
	cfg RestorerConfig
}

// NewSoftDeleteRestorer builds an empty restorer.
func NewSoftDeleteRestorer(cfg RestorerConfig) *SoftDeleteRestorer {
	return &SoftDeleteRestorer{cfg: cfg}
}

// Create registers a new active resource inside a tenant.
func (s *SoftDeleteRestorer) Create(tenant string, spec ResourceSpec) (Resource, error) {
	return Resource{}, errNotImplemented
}

// Delete tombstones a single resource that has no active children.
func (s *SoftDeleteRestorer) Delete(tenant, id string, at int64) (DeleteResult, error) {
	return DeleteResult{}, errNotImplemented
}

// Cascade tombstones a resource and every declared descendant.
func (s *SoftDeleteRestorer) Cascade(tenant, id string, at int64) (DeleteResult, error) {
	return DeleteResult{}, errNotImplemented
}

// Restore revives a tombstoned resource after ancestor checks.
func (s *SoftDeleteRestorer) Restore(tenant, id string, at int64) error {
	return errNotImplemented
}

// Purge permanently removes tombstones whose retention has ended.
func (s *SoftDeleteRestorer) Purge(tenant string, at int64) (int, error) {
	return 0, errNotImplemented
}

// ListDeleted returns the tombstones of one tenant in deletion order.
func (s *SoftDeleteRestorer) ListDeleted(tenant string) []Tombstone {
	return nil
}

// Status returns the observable state of one resource.
func (s *SoftDeleteRestorer) Status(tenant, id string) (ResourceStatus, error) {
	return ResourceStatus{}, errNotImplemented
}

// MarkPendingRestore marks a tombstone as waiting for a restore decision.
func (s *SoftDeleteRestorer) MarkPendingRestore(tenant, id string, pending bool) error {
	return errNotImplemented
}

// Snapshot serialises resources, tombstones and pending restore markers.
func (s *SoftDeleteRestorer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// RestoreState replaces restorer state from a snapshot payload.
func (s *SoftDeleteRestorer) RestoreState(data []byte) error {
	return errNotImplemented
}
