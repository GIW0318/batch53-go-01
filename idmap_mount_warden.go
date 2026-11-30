package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var (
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

	snapshotVersion = 1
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

type namespaceRecord struct {
	name           string
	parent         string
	ranges         []IDRange
	mappingVersion uint64
}

type mountRecord struct {
	id             string
	namespace      string
	path           string
	readOnly       bool
	intervals      []IDRange
	authorized     map[string]struct{}
	propagated     []string
	generation     uint64
	mappingVersion uint64
}

// IdmapMountWarden manages id mapped mounts and namespace mappings.
type IdmapMountWarden struct {
	mu             sync.Mutex
	cfg            IdmapConfig
	namespaces     map[string]*namespaceRecord
	mounts         map[string]*mountRecord
	nextGeneration uint64
}

// NewIdmapMountWarden builds an empty warden.
func NewIdmapMountWarden(cfg IdmapConfig) *IdmapMountWarden {
	cfg = normalizeConfig(cfg)
	return &IdmapMountWarden{
		cfg:            cfg,
		namespaces:     make(map[string]*namespaceRecord),
		mounts:         make(map[string]*mountRecord),
		nextGeneration: 1,
	}
}

func normalizeConfig(cfg IdmapConfig) IdmapConfig {
	if cfg.MaxMounts <= 0 {
		cfg.MaxMounts = DefaultMaxMounts
	}
	if cfg.MaxRanges <= 0 {
		cfg.MaxRanges = DefaultMaxRanges
	}
	if cfg.MaxPropagationDepth <= 0 {
		cfg.MaxPropagationDepth = DefaultMaxPropagationDepth
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	return cfg
}

// RegisterNamespace registers a user namespace with its id mapping.
func (w *IdmapMountWarden) RegisterNamespace(namespace, parent string, ranges []IDRange) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if strings.TrimSpace(namespace) == "" {
		return ErrNamespaceRequired
	}
	if _, exists := w.namespaces[namespace]; exists {
		return ErrNamespaceExists
	}
	if parent != "" {
		if _, exists := w.namespaces[parent]; !exists {
			return ErrNamespaceNotFound
		}
	}
	if err := validateRanges(ranges, w.cfg.MaxRanges); err != nil {
		return err
	}

	w.namespaces[namespace] = &namespaceRecord{
		name:           namespace,
		parent:         parent,
		ranges:         cloneRanges(ranges),
		mappingVersion: 1,
	}
	return nil
}

// CreateMapMount creates a mount that snapshots the namespace mapping.
func (w *IdmapMountWarden) CreateMapMount(mountID, namespace, mountPath string, readOnly bool) (MapMount, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if strings.TrimSpace(mountID) == "" {
		return MapMount{}, ErrMountIDRequired
	}
	if !validMountPath(mountPath) {
		return MapMount{}, ErrPathInvalid
	}
	ns, exists := w.namespaces[namespace]
	if !exists {
		return MapMount{}, ErrNamespaceNotFound
	}
	if _, exists := w.mounts[mountID]; exists {
		return MapMount{}, ErrMountExists
	}
	if len(w.mounts) >= w.cfg.MaxMounts {
		return MapMount{}, ErrMountLimitReached
	}

	mount := &mountRecord{
		id:             mountID,
		namespace:      namespace,
		path:           mountPath,
		readOnly:       readOnly,
		intervals:      cloneRanges(ns.ranges),
		authorized:     make(map[string]struct{}),
		generation:     w.nextGeneration,
		mappingVersion: ns.mappingVersion,
	}
	w.nextGeneration++
	w.mounts[mountID] = mount
	return w.mountViewLocked(mount), nil
}

// MountView returns a copy of one mount view.
func (w *IdmapMountWarden) MountView(mountID string) (MapMount, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	mount, exists := w.mounts[mountID]
	if !exists {
		return MapMount{}, ErrMountNotFound
	}
	return w.mountViewLocked(mount), nil
}

// TranslateOwner converts a host owner id into the container visible id.
func (w *IdmapMountWarden) TranslateOwner(mountID string, hostID uint32) (OwnerView, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	mount, exists := w.mounts[mountID]
	if !exists {
		return OwnerView{}, ErrMountNotFound
	}
	ns, exists := w.namespaces[mount.namespace]
	if !exists || ns.mappingVersion != mount.mappingVersion {
		return OwnerView{}, ErrMappingNarrowed
	}

	for _, interval := range mount.intervals {
		if hostID < interval.HostStart {
			continue
		}
		offset := uint64(hostID) - uint64(interval.HostStart)
		if offset < uint64(interval.Length) {
			return OwnerView{
				ID:       interval.ContainerStart + uint32(offset),
				Overflow: false,
			}, nil
		}
	}
	return OwnerView{ID: OverflowID, Overflow: true}, nil
}

// SetReadOnly upgrades a mount to read-only.
func (w *IdmapMountWarden) SetReadOnly(mountID string, readOnly bool) (MapMount, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	mount, exists := w.mounts[mountID]
	if !exists {
		return MapMount{}, ErrMountNotFound
	}
	if !readOnly && mount.readOnly {
		return w.mountViewLocked(mount), ErrReadOnlyLocked
	}
	mount.readOnly = mount.readOnly || readOnly
	return w.mountViewLocked(mount), nil
}

// AuthorizeNamespace allows propagation of one mount into a namespace.
func (w *IdmapMountWarden) AuthorizeNamespace(mountID, namespace string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	mount, exists := w.mounts[mountID]
	if !exists {
		return ErrMountNotFound
	}
	if _, exists := w.namespaces[namespace]; !exists {
		return ErrNamespaceNotFound
	}
	if w.depthFromLocked(mount.namespace, namespace) <= 0 {
		return ErrNamespaceNotAuthorized
	}
	mount.authorized[namespace] = struct{}{}
	return nil
}

// Propagate attaches a mount to one authorized descendant namespace.
func (w *IdmapMountWarden) Propagate(mountID, targetNamespace string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	mount, exists := w.mounts[mountID]
	if !exists {
		return 0, ErrMountNotFound
	}
	target, exists := w.namespaces[targetNamespace]
	if !exists {
		return 0, ErrNamespaceNotFound
	}
	if w.depthFromLocked(mount.namespace, targetNamespace) <= 0 {
		return 0, ErrNamespaceNotAuthorized
	}
	if _, authorized := mount.authorized[targetNamespace]; !authorized {
		return 0, ErrNamespaceNotAuthorized
	}
	if containsString(mount.propagated, targetNamespace) {
		return len(mount.propagated), nil
	}

	depth := w.depthFromLocked(mount.namespace, targetNamespace)
	if depth > w.cfg.MaxPropagationDepth {
		return 0, ErrPropagationDepth
	}
	if !rangesSubset(target.ranges, mount.intervals) {
		return 0, ErrMappingMismatch
	}

	mount.propagated = append(mount.propagated, targetNamespace)
	return len(mount.propagated), nil
}

// Unbind removes one mount.
func (w *IdmapMountWarden) Unbind(mountID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, exists := w.mounts[mountID]; !exists {
		return ErrMountNotFound
	}
	delete(w.mounts, mountID)
	return nil
}

// DestroyNamespace removes a namespace that has no mounts and no children.
func (w *IdmapMountWarden) DestroyNamespace(namespace string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, exists := w.namespaces[namespace]; !exists {
		return ErrNamespaceNotFound
	}
	for _, ns := range w.namespaces {
		if ns.parent == namespace {
			return ErrNamespaceBusy
		}
	}
	for _, mount := range w.mounts {
		if mount.namespace == namespace || containsString(mount.propagated, namespace) {
			return ErrNamespaceBusy
		}
	}

	delete(w.namespaces, namespace)
	for _, mount := range w.mounts {
		delete(mount.authorized, namespace)
	}
	return nil
}

// NarrowMapping shrinks the mapping of a namespace.
func (w *IdmapMountWarden) NarrowMapping(namespace string, ranges []IDRange) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	ns, exists := w.namespaces[namespace]
	if !exists {
		return ErrNamespaceNotFound
	}
	if err := validateRanges(ranges, w.cfg.MaxRanges); err != nil {
		return err
	}
	if !rangesSubset(ranges, ns.ranges) {
		return ErrMappingNotSubset
	}

	ns.ranges = cloneRanges(ranges)
	ns.mappingVersion++
	return nil
}

type snapshotNamespace struct {
	Name           string    `json:"name"`
	Parent         string    `json:"parent,omitempty"`
	Ranges         []IDRange `json:"ranges"`
	MappingVersion uint64    `json:"mapping_version"`
}

type snapshotMount struct {
	ID             string    `json:"id"`
	Namespace      string    `json:"namespace"`
	Path           string    `json:"path"`
	ReadOnly       bool      `json:"read_only"`
	Intervals      []IDRange `json:"intervals"`
	Authorized     []string  `json:"authorized,omitempty"`
	Propagated     []string  `json:"propagated,omitempty"`
	Generation     uint64    `json:"generation"`
	MappingVersion uint64    `json:"mapping_version"`
}

type snapshotPayload struct {
	Version        int                 `json:"version"`
	NextGeneration uint64              `json:"next_generation"`
	Namespaces     []snapshotNamespace `json:"namespaces"`
	Mounts         []snapshotMount     `json:"mounts"`
}

// Snapshot serialises namespaces and mounts.
func (w *IdmapMountWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	names := make([]string, 0, len(w.namespaces))
	for name := range w.namespaces {
		names = append(names, name)
	}
	sort.Strings(names)

	payload := snapshotPayload{
		Version:        snapshotVersion,
		NextGeneration: w.nextGeneration,
		Namespaces:     make([]snapshotNamespace, 0, len(names)),
	}
	for _, name := range names {
		ns := w.namespaces[name]
		payload.Namespaces = append(payload.Namespaces, snapshotNamespace{
			Name:           ns.name,
			Parent:         ns.parent,
			Ranges:         cloneRanges(ns.ranges),
			MappingVersion: ns.mappingVersion,
		})
	}

	ids := make([]string, 0, len(w.mounts))
	for id := range w.mounts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	payload.Mounts = make([]snapshotMount, 0, len(ids))
	for _, id := range ids {
		mount := w.mounts[id]
		authorized := make([]string, 0, len(mount.authorized))
		for target := range mount.authorized {
			authorized = append(authorized, target)
		}
		sort.Strings(authorized)
		payload.Mounts = append(payload.Mounts, snapshotMount{
			ID:             mount.id,
			Namespace:      mount.namespace,
			Path:           mount.path,
			ReadOnly:       mount.readOnly,
			Intervals:      cloneRanges(mount.intervals),
			Authorized:     authorized,
			Propagated:     append([]string(nil), mount.propagated...),
			Generation:     mount.generation,
			MappingVersion: mount.mappingVersion,
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces namespaces and mounts from a snapshot.
func (w *IdmapMountWarden) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}

	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	namespaces := make(map[string]*namespaceRecord, len(payload.Namespaces))
	for _, snap := range payload.Namespaces {
		if strings.TrimSpace(snap.Name) == "" || snap.MappingVersion == 0 {
			return ErrBadSnapshot
		}
		if _, exists := namespaces[snap.Name]; exists {
			return ErrBadSnapshot
		}
		if err := validateRanges(snap.Ranges, w.cfg.MaxRanges); err != nil {
			return ErrBadSnapshot
		}
		namespaces[snap.Name] = &namespaceRecord{
			name:           snap.Name,
			parent:         snap.Parent,
			ranges:         cloneRanges(snap.Ranges),
			mappingVersion: snap.MappingVersion,
		}
	}
	for _, ns := range namespaces {
		if ns.parent != "" {
			if _, exists := namespaces[ns.parent]; !exists {
				return ErrBadSnapshot
			}
		}
	}
	if namespacesHaveCycle(namespaces) {
		return ErrBadSnapshot
	}

	if len(payload.Mounts) > w.cfg.MaxMounts {
		return ErrBadSnapshot
	}
	mounts := make(map[string]*mountRecord, len(payload.Mounts))
	var maxGeneration uint64
	generations := make(map[uint64]struct{}, len(payload.Mounts))
	for _, snap := range payload.Mounts {
		if strings.TrimSpace(snap.ID) == "" || !validMountPath(snap.Path) {
			return ErrBadSnapshot
		}
		if _, exists := mounts[snap.ID]; exists {
			return ErrBadSnapshot
		}
		ns, exists := namespaces[snap.Namespace]
		if !exists || snap.MappingVersion == 0 || snap.MappingVersion > ns.mappingVersion {
			return ErrBadSnapshot
		}
		if err := validateRanges(snap.Intervals, w.cfg.MaxRanges); err != nil {
			return ErrBadSnapshot
		}
		if snap.MappingVersion == ns.mappingVersion && !rangesEqual(snap.Intervals, ns.ranges) {
			return ErrBadSnapshot
		}
		if snap.Generation == 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := generations[snap.Generation]; duplicate {
			return ErrBadSnapshot
		}
		generations[snap.Generation] = struct{}{}
		if snap.Generation > maxGeneration {
			maxGeneration = snap.Generation
		}

		authorized := make(map[string]struct{}, len(snap.Authorized))
		for _, target := range snap.Authorized {
			if _, exists := authorized[target]; exists {
				return ErrBadSnapshot
			}
			if !strictDescendant(namespaces, snap.Namespace, target) {
				return ErrBadSnapshot
			}
			authorized[target] = struct{}{}
		}
		seenPropagated := make(map[string]struct{}, len(snap.Propagated))
		for _, target := range snap.Propagated {
			if _, duplicate := seenPropagated[target]; duplicate {
				return ErrBadSnapshot
			}
			if _, authorized := authorized[target]; !authorized {
				return ErrBadSnapshot
			}
			if !strictDescendant(namespaces, snap.Namespace, target) {
				return ErrBadSnapshot
			}
			if descendantDepth(namespaces, snap.Namespace, target) > w.cfg.MaxPropagationDepth {
				return ErrBadSnapshot
			}
			seenPropagated[target] = struct{}{}
		}

		mounts[snap.ID] = &mountRecord{
			id:             snap.ID,
			namespace:      snap.Namespace,
			path:           snap.Path,
			readOnly:       snap.ReadOnly,
			intervals:      cloneRanges(snap.Intervals),
			authorized:     authorized,
			propagated:     append([]string(nil), snap.Propagated...),
			generation:     snap.Generation,
			mappingVersion: snap.MappingVersion,
		}
	}
	if payload.NextGeneration == 0 || payload.NextGeneration <= maxGeneration {
		return ErrBadSnapshot
	}

	w.namespaces = namespaces
	w.mounts = mounts
	w.nextGeneration = payload.NextGeneration
	return nil
}

func (w *IdmapMountWarden) mountViewLocked(mount *mountRecord) MapMount {
	return MapMount{
		ID:         mount.id,
		Namespace:  mount.namespace,
		Path:       mount.path,
		ReadOnly:   mount.readOnly,
		Intervals:  cloneRanges(mount.intervals),
		Propagated: append([]string(nil), mount.propagated...),
		Generation: mount.generation,
	}
}

func (w *IdmapMountWarden) depthFromLocked(ancestor, descendant string) int {
	return descendantDepth(w.namespaces, ancestor, descendant)
}

func validateRanges(ranges []IDRange, maxRanges int) error {
	if len(ranges) == 0 {
		return ErrInvalidRange
	}
	if len(ranges) > maxRanges {
		return ErrTooManyRanges
	}
	const maxUint32 = uint64(^uint32(0))
	for _, interval := range ranges {
		if interval.Length == 0 ||
			uint64(interval.ContainerStart)+uint64(interval.Length) > maxUint32 ||
			uint64(interval.HostStart)+uint64(interval.Length) > maxUint32 {
			return ErrInvalidRange
		}
	}
	for i := 0; i < len(ranges); i++ {
		for j := i + 1; j < len(ranges); j++ {
			if idIntervalsOverlap(ranges[i].ContainerStart, ranges[i].Length, ranges[j].ContainerStart, ranges[j].Length) ||
				idIntervalsOverlap(ranges[i].HostStart, ranges[i].Length, ranges[j].HostStart, ranges[j].Length) {
				return ErrRangeOverlap
			}
		}
	}
	return nil
}

func idIntervalsOverlap(firstStart, firstLength, secondStart, secondLength uint32) bool {
	firstEnd := uint64(firstStart) + uint64(firstLength)
	secondEnd := uint64(secondStart) + uint64(secondLength)
	return uint64(firstStart) < secondEnd && uint64(secondStart) < firstEnd
}

func rangesSubset(candidate, current []IDRange) bool {
	for _, next := range candidate {
		if !rangeCoveredBy(next, current) {
			return false
		}
	}
	return true
}

func rangeCoveredBy(candidate IDRange, current []IDRange) bool {
	candidateEnd := uint64(candidate.ContainerStart) + uint64(candidate.Length)
	candidateOffset := int64(candidate.HostStart) - int64(candidate.ContainerStart)
	for cursor := uint64(candidate.ContainerStart); cursor < candidateEnd; {
		covered := false
		for _, interval := range current {
			intervalStart := uint64(interval.ContainerStart)
			intervalEnd := intervalStart + uint64(interval.Length)
			intervalOffset := int64(interval.HostStart) - int64(interval.ContainerStart)
			if intervalOffset != candidateOffset || cursor < intervalStart || cursor >= intervalEnd {
				continue
			}
			cursor = intervalEnd
			if cursor > candidateEnd {
				cursor = candidateEnd
			}
			covered = true
			break
		}
		if !covered {
			return false
		}
	}
	return true
}

func rangesEqual(first, second []IDRange) bool {
	if len(first) != len(second) {
		return false
	}
	for i := range first {
		if first[i] != second[i] {
			return false
		}
	}
	return true
}

func cloneRanges(ranges []IDRange) []IDRange {
	if ranges == nil {
		return nil
	}
	return append([]IDRange(nil), ranges...)
}

func validMountPath(mountPath string) bool {
	return mountPath != "" &&
		!strings.ContainsRune(mountPath, '\x00') &&
		filepath.IsAbs(mountPath) &&
		filepath.Clean(mountPath) == mountPath
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func strictDescendant(namespaces map[string]*namespaceRecord, ancestor, descendant string) bool {
	return descendantDepth(namespaces, ancestor, descendant) > 0
}

func descendantDepth(namespaces map[string]*namespaceRecord, ancestor, descendant string) int {
	current, exists := namespaces[descendant]
	if !exists {
		return 0
	}
	seen := make(map[string]struct{}, len(namespaces))
	for depth := 1; current.parent != ""; depth++ {
		if _, repeated := seen[current.name]; repeated {
			return 0
		}
		seen[current.name] = struct{}{}
		if current.parent == ancestor {
			return depth
		}
		next, exists := namespaces[current.parent]
		if !exists {
			return 0
		}
		current = next
	}
	return 0
}

func namespacesHaveCycle(namespaces map[string]*namespaceRecord) bool {
	for name := range namespaces {
		seen := make(map[string]struct{}, len(namespaces))
		current := name
		for current != "" {
			if _, repeated := seen[current]; repeated {
				return true
			}
			seen[current] = struct{}{}
			ns, exists := namespaces[current]
			if !exists {
				break
			}
			current = ns.parent
		}
	}
	return false
}
