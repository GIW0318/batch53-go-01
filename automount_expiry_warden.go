package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig        = errors.New("invalid warden config")
	ErrMapKeyRequired       = errors.New("map key required")
	ErrMapSourceRequired    = errors.New("map source required")
	ErrMapKeyExists         = errors.New("map key already registered")
	ErrMapKeyNotFound       = errors.New("map key not found")
	ErrMountPointInvalid    = errors.New("invalid mount point path")
	ErrMountPointExists     = errors.New("mount point already registered")
	ErrMountPointNotFound   = errors.New("mount point not found")
	ErrParentMissing        = errors.New("parent mount point not registered")
	ErrMountLimitReached    = errors.New("mount point limit reached")
	ErrMountDepthExceeded   = errors.New("mount depth exceeded")
	ErrMountPointNotMounted = errors.New("mount point not mounted")
	ErrMountReferenced      = errors.New("mount point still referenced")
	ErrReferenceUnderflow   = errors.New("reference count underflow")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge     = errors.New("snapshot payload too large")
)

const (
	DefaultMaxMountPoints   = 64
	DefaultMaxDepth         = 8
	DefaultExpireBatch      = 32
	DefaultMaxSnapshotBytes = 64 * 1024
	DefaultIdleTTLSeconds   = 300
)

// MountState is the lifecycle state of a registered mount point.
type MountState string

const (
	MountIdle      MountState = "idle"
	MountMounted   MountState = "mounted"
	MountUnmounted MountState = "unmounted"
)

// WardenConfig bounds the mount table, the mount tree and the expiry scan.
type WardenConfig struct {
	MaxMountPoints   int
	MaxDepth         int
	ExpireBatch      int
	MaxSnapshotBytes int
	IdleTTLSeconds   int64
}

// MapEntry is one automount map record used when a mount point is triggered.
type MapEntry struct {
	Key     string
	Source  string
	FSType  string
	Options []string
}

// MountNode is one registered mount point in the mount tree.
type MountNode struct {
	Path       string
	Parent     string
	Key        string
	Source     string
	FSType     string
	Options    []string
	Depth      int
	State      MountState
	Busy       bool
	RefCount   int
	Generation uint64
	MountedAt  int64
}

// TriggerResult reports what an access-triggered mount actually did.
type TriggerResult struct {
	Path           string
	Mounted        bool
	AlreadyMounted bool
	MountedPaths   []string
	Depth          int
}

// ExpireReport reports the mounts removed by one scan or forced unload.
type ExpireReport struct {
	Unmounted []string
	Remaining int
}

// AutomountExpiryWarden manages the automount map, the mount tree and expiry.
type AutomountExpiryWarden struct {
	cfg WardenConfig
}

// NewAutomountExpiryWarden builds an empty warden.
func NewAutomountExpiryWarden(cfg WardenConfig) *AutomountExpiryWarden {
	return &AutomountExpiryWarden{cfg: cfg}
}

// SetNow sets the logical clock used by triggers and scans.
func (w *AutomountExpiryWarden) SetNow(seconds int64) {
}

// RegisterMap records a mapping table entry.
func (w *AutomountExpiryWarden) RegisterMap(entry MapEntry) error {
	return errNotImplemented
}

// RemoveMap drops a mapping table entry.
func (w *AutomountExpiryWarden) RemoveMap(key string) error {
	return errNotImplemented
}

// RegisterMountPoint adds a node to the mount tree.
func (w *AutomountExpiryWarden) RegisterMountPoint(p, parent, key string) error {
	return errNotImplemented
}

// TriggerMount mounts a path and any unmounted ancestors exactly once.
func (w *AutomountExpiryWarden) TriggerMount(p string) (TriggerResult, error) {
	return TriggerResult{}, errNotImplemented
}

// SetBusy marks or clears the busy flag of a mounted point.
func (w *AutomountExpiryWarden) SetBusy(p string, busy bool) error {
	return errNotImplemented
}

// Acquire adds one reference to a mounted point.
func (w *AutomountExpiryWarden) Acquire(p string) error {
	return errNotImplemented
}

// Release drops one reference from a mounted point.
func (w *AutomountExpiryWarden) Release(p string) error {
	return errNotImplemented
}

// MountTree returns the whole mount forest in pre-order.
func (w *AutomountExpiryWarden) MountTree() []MountNode {
	return nil
}

// SweepExpired removes idle unreferenced leaves bottom-up within the batch cap.
func (w *AutomountExpiryWarden) SweepExpired() ExpireReport {
	return ExpireReport{}
}

// ForceUnmount unloads a whole subtree bottom-up.
func (w *AutomountExpiryWarden) ForceUnmount(p string) (ExpireReport, error) {
	return ExpireReport{}, errNotImplemented
}

// Snapshot serialises the map table and the mount tree.
func (w *AutomountExpiryWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the map table and the mount tree from a snapshot.
func (w *AutomountExpiryWarden) Restore(data []byte) error {
	return errNotImplemented
}
