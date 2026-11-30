package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrNamespaceRequired      = errors.New("namespace name required")
	ErrNamespaceExists        = errors.New("namespace already registered")
	ErrNamespaceNotFound      = errors.New("namespace not found")
	ErrNamespaceBusy          = errors.New("namespace still in use")
	ErrInvalidRange           = errors.New("invalid id range")
	ErrRangeOverlap           = errors.New("id ranges overlap")
	ErrTooManyRanges          = errors.New("too many id ranges")
	ErrMountIDRequired        = errors.New("mount id required")
	ErrMountExists            = errors.New("mount already exists")
	ErrMountNotFound          = errors.New("mount not found")
	ErrMountLimitReached      = errors.New("mount limit reached")
	ErrPathInvalid            = errors.New("invalid mount path")
	ErrNamespaceNotAuthorized = errors.New("namespace not authorized for propagation")
	ErrPropagationDepth       = errors.New("propagation depth exceeded")
	ErrMappingMismatch        = errors.New("target mapping is not a subset")
	ErrMappingNarrowed        = errors.New("mapping narrowed below mount intervals")
	ErrReadOnlyLocked         = errors.New("read-only mount cannot become writable")
	ErrMappingNotSubset       = errors.New("new mapping is not a subset")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge       = errors.New("snapshot payload too large")
)

// OverflowID is shown when an owner id has no mapping in the namespace.
const OverflowID uint32 = 65534

const (
	DefaultMaxMounts           = 32
	DefaultMaxRanges           = 8
	DefaultMaxPropagationDepth = 3
	DefaultMaxSnapshotBytes    = 64 * 1024
)

// IDRange maps one contiguous container id interval onto a host interval.
type IDRange struct {
	ContainerStart uint32
	HostStart      uint32
	Length         uint32
}

// IdmapConfig bounds mounts, ranges, propagation and snapshots.
type IdmapConfig struct {
	MaxMounts           int
	MaxRanges           int
	MaxPropagationDepth int
	MaxSnapshotBytes    int
}

// MapMount is the view of one id mapped mount.
type MapMount struct {
	ID         string
	Namespace  string
	Path       string
	ReadOnly   bool
	Intervals  []IDRange
	Propagated []string
	Generation uint64
}

// OwnerView is the container visible owner of a host file.
type OwnerView struct {
	ID       uint32
	Overflow bool
}

// IdmapMountWarden manages id mapped mounts and namespace mappings.
type IdmapMountWarden struct {
	cfg IdmapConfig
}

// NewIdmapMountWarden builds an empty warden.
func NewIdmapMountWarden(cfg IdmapConfig) *IdmapMountWarden {
	return &IdmapMountWarden{cfg: cfg}
}

// RegisterNamespace registers a user namespace with its id mapping.
func (w *IdmapMountWarden) RegisterNamespace(namespace, parent string, ranges []IDRange) error {
	return errNotImplemented
}

// CreateMapMount creates a mount that snapshots the namespace mapping.
func (w *IdmapMountWarden) CreateMapMount(mountID, namespace, mountPath string, readOnly bool) (MapMount, error) {
	return MapMount{}, errNotImplemented
}

// MountView returns a copy of one mount view.
func (w *IdmapMountWarden) MountView(mountID string) (MapMount, error) {
	return MapMount{}, errNotImplemented
}

// TranslateOwner converts a host owner id into the container visible id.
func (w *IdmapMountWarden) TranslateOwner(mountID string, hostID uint32) (OwnerView, error) {
	return OwnerView{}, errNotImplemented
}

// SetReadOnly upgrades a mount to read-only.
func (w *IdmapMountWarden) SetReadOnly(mountID string, readOnly bool) (MapMount, error) {
	return MapMount{}, errNotImplemented
}

// AuthorizeNamespace allows propagation of one mount into a namespace.
func (w *IdmapMountWarden) AuthorizeNamespace(mountID, namespace string) error {
	return errNotImplemented
}

// Propagate attaches a mount to one authorized descendant namespace.
func (w *IdmapMountWarden) Propagate(mountID, targetNamespace string) (int, error) {
	return 0, errNotImplemented
}

// Unbind removes one mount.
func (w *IdmapMountWarden) Unbind(mountID string) error {
	return errNotImplemented
}

// DestroyNamespace removes a namespace that has no mounts and no children.
func (w *IdmapMountWarden) DestroyNamespace(namespace string) error {
	return errNotImplemented
}

// NarrowMapping shrinks the mapping of a namespace.
func (w *IdmapMountWarden) NarrowMapping(namespace string, ranges []IDRange) error {
	return errNotImplemented
}

// Snapshot serialises namespaces and mounts.
func (w *IdmapMountWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces namespaces and mounts from a snapshot.
func (w *IdmapMountWarden) Restore(data []byte) error {
	return errNotImplemented
}
