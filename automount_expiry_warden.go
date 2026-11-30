package task

import (
	"encoding/json"
	"errors"
	"path"
	"sort"
	"sync"
)

var (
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

const snapshotVersion = 1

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

func (c WardenConfig) normalized() WardenConfig {
	if c.MaxMountPoints <= 0 {
		c.MaxMountPoints = DefaultMaxMountPoints
	}
	if c.MaxDepth <= 0 {
		c.MaxDepth = DefaultMaxDepth
	}
	if c.ExpireBatch <= 0 {
		c.ExpireBatch = DefaultExpireBatch
	}
	if c.MaxSnapshotBytes <= 0 {
		c.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	if c.IdleTTLSeconds <= 0 {
		c.IdleTTLSeconds = DefaultIdleTTLSeconds
	}
	return c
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

type mountNode struct {
	MountNode
	parent *mountNode
}

// AutomountExpiryWarden manages the automount map, the mount tree and expiry.
type AutomountExpiryWarden struct {
	mu         sync.Mutex
	cfg        WardenConfig
	now        int64
	generation uint64
	maps       map[string]MapEntry
	points     map[string]*mountNode
}

// NewAutomountExpiryWarden builds an empty warden.
func NewAutomountExpiryWarden(cfg WardenConfig) *AutomountExpiryWarden {
	return &AutomountExpiryWarden{
		cfg:    cfg.normalized(),
		maps:   make(map[string]MapEntry),
		points: make(map[string]*mountNode),
	}
}

// SetNow sets the logical clock used by triggers and scans.
func (w *AutomountExpiryWarden) SetNow(seconds int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = seconds
}

// RegisterMap records a mapping table entry.
func (w *AutomountExpiryWarden) RegisterMap(entry MapEntry) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if entry.Key == "" || entry.Key == " " {
		return ErrMapKeyRequired
	}
	if entry.Source == "" || entry.Source == " " {
		return ErrMapSourceRequired
	}
	if _, ok := w.maps[entry.Key]; ok {
		return ErrMapKeyExists
	}
	entry.Options = append([]string(nil), entry.Options...)
	w.maps[entry.Key] = entry
	return nil
}

// RemoveMap drops a mapping table entry.
func (w *AutomountExpiryWarden) RemoveMap(key string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.maps[key]; !ok {
		return ErrMapKeyNotFound
	}
	delete(w.maps, key)
	return nil
}

// RegisterMountPoint adds a node to the mount tree.
func (w *AutomountExpiryWarden) RegisterMountPoint(p, parent, key string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !path.IsAbs(p) || path.Clean(p) != p {
		return ErrMountPointInvalid
	}
	if _, ok := w.points[p]; ok {
		return ErrMountPointExists
	}
	depth := 0
	var parentNode *mountNode
	if parent != "" {
		parentNode = w.points[parent]
		if parentNode == nil {
			return ErrParentMissing
		}
		depth = parentNode.Depth + 1
	}
	if len(w.points) >= w.cfg.MaxMountPoints {
		return ErrMountLimitReached
	}
	if depth > w.cfg.MaxDepth {
		return ErrMountDepthExceeded
	}
	w.points[p] = &mountNode{
		MountNode: MountNode{
			Path:   p,
			Parent: parent,
			Key:    key,
			Depth:  depth,
			State:  MountIdle,
		},
		parent: parentNode,
	}
	return nil
}

// TriggerMount mounts a path and any unmounted ancestors exactly once.
func (w *AutomountExpiryWarden) TriggerMount(p string) (TriggerResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p = path.Clean(p)
	node := w.points[p]
	if node == nil {
		return TriggerResult{}, ErrMountPointNotFound
	}
	res := TriggerResult{Path: node.Path, Depth: node.Depth}

	chain := []*mountNode{}
	for cur := node; cur != nil; cur = cur.parent {
		chain = append(chain, cur)
	}
	pending := []*mountNode{}
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].State != MountMounted {
			pending = append(pending, chain[i])
		}
	}
	if len(pending) == 0 {
		node.MountedAt = w.now
		res.AlreadyMounted = true
		return res, nil
	}
	entries := make([]MapEntry, len(pending))
	for i, n := range pending {
		entry, ok := w.maps[n.Key]
		if !ok {
			return TriggerResult{}, ErrMapKeyNotFound
		}
		entries[i] = entry
	}
	for i, n := range pending {
		w.generation++
		n.State = MountMounted
		n.Busy = false
		n.RefCount = 0
		n.Generation = w.generation
		n.MountedAt = w.now
		n.Source = entries[i].Source
		n.FSType = entries[i].FSType
		n.Options = append([]string(nil), entries[i].Options...)
		res.MountedPaths = append(res.MountedPaths, n.Path)
	}
	res.Mounted = true
	return res, nil
}

// SetBusy marks or clears the busy flag of a mounted point.
func (w *AutomountExpiryWarden) SetBusy(p string, busy bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	node, err := w.mountedNode(p)
	if err != nil {
		return err
	}
	node.Busy = busy
	return nil
}

// Acquire adds one reference to a mounted point.
func (w *AutomountExpiryWarden) Acquire(p string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	node, err := w.mountedNode(p)
	if err != nil {
		return err
	}
	node.RefCount++
	return nil
}

// Release drops one reference from a mounted point.
func (w *AutomountExpiryWarden) Release(p string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	node, err := w.mountedNode(p)
	if err != nil {
		return err
	}
	if node.RefCount == 0 {
		return ErrReferenceUnderflow
	}
	node.RefCount--
	return nil
}

func (w *AutomountExpiryWarden) mountedNode(p string) (*mountNode, error) {
	node := w.points[path.Clean(p)]
	if node == nil {
		return nil, ErrMountPointNotFound
	}
	if node.State != MountMounted {
		return nil, ErrMountPointNotMounted
	}
	return node, nil
}

// MountTree returns the whole mount forest in pre-order.
func (w *AutomountExpiryWarden) MountTree() []MountNode {
	w.mu.Lock()
	defer w.mu.Unlock()
	children := make(map[string][]string)
	roots := []string{}
	for p, n := range w.points {
		if n.parent == nil {
			roots = append(roots, p)
		} else {
			children[n.Parent] = append(children[n.Parent], p)
		}
	}
	for _, list := range children {
		sort.Strings(list)
	}
	sort.Strings(roots)
	out := make([]MountNode, 0, len(w.points))
	var walk func(p string)
	walk = func(p string) {
		node := w.points[p]
		snap := node.MountNode
		snap.Options = append([]string(nil), snap.Options...)
		out = append(out, snap)
		for _, child := range children[p] {
			walk(child)
		}
	}
	for _, root := range roots {
		walk(root)
	}
	return out
}

// SweepExpired removes idle unreferenced leaves bottom-up within the batch cap.
func (w *AutomountExpiryWarden) SweepExpired() ExpireReport {
	w.mu.Lock()
	defer w.mu.Unlock()
	scanStart := w.now
	report := ExpireReport{}
	for len(report.Unmounted) < w.cfg.ExpireBatch {
		var victim *mountNode
		for _, candidate := range w.expirableLeaves(scanStart) {
			if victim == nil || lessBottomUp(candidate, victim) {
				victim = candidate
			}
		}
		if victim == nil {
			break
		}
		w.unmount(victim)
		report.Unmounted = append(report.Unmounted, victim.Path)
	}
	report.Remaining = len(w.expirableLeaves(scanStart))
	return report
}

// lessBottomUp orders deeper paths first and same-depth paths ascending.
func lessBottomUp(a, b *mountNode) bool {
	if a.Depth != b.Depth {
		return a.Depth > b.Depth
	}
	return a.Path < b.Path
}

// expirableLeaves lists mounted, idle, unreferenced, non-busy leaf paths.
func (w *AutomountExpiryWarden) expirableLeaves(scanStart int64) []*mountNode {
	mountedChildren := make(map[string]int)
	for _, n := range w.points {
		if n.State == MountMounted && n.parent != nil {
			mountedChildren[n.Parent]++
		}
	}
	out := []*mountNode{}
	for p, n := range w.points {
		if n.State != MountMounted || n.Busy || n.RefCount != 0 {
			continue
		}
		if mountedChildren[p] > 0 {
			continue
		}
		if scanStart-n.MountedAt < w.cfg.IdleTTLSeconds {
			continue
		}
		out = append(out, n)
	}
	return out
}

func (w *AutomountExpiryWarden) unmount(n *mountNode) {
	n.State = MountUnmounted
	n.Busy = false
	n.RefCount = 0
	n.MountedAt = 0
}

// ForceUnmount unloads a whole subtree bottom-up.
func (w *AutomountExpiryWarden) ForceUnmount(p string) (ExpireReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p = path.Clean(p)
	node := w.points[p]
	if node == nil {
		return ExpireReport{}, ErrMountPointNotFound
	}
	if node.State != MountMounted {
		return ExpireReport{}, ErrMountPointNotMounted
	}
	subtree := []*mountNode{}
	var collect func(n *mountNode)
	collect = func(n *mountNode) {
		subtree = append(subtree, n)
		for _, other := range w.points {
			if other.parent == n {
				collect(other)
			}
		}
	}
	collect(node)
	for _, n := range subtree {
		if n.RefCount > 0 {
			return ExpireReport{}, ErrMountReferenced
		}
	}
	mounted := []*mountNode{}
	for _, n := range subtree {
		if n.State == MountMounted {
			mounted = append(mounted, n)
		}
	}
	sort.Slice(mounted, func(i, j int) bool {
		if mounted[i].Depth != mounted[j].Depth {
			return mounted[i].Depth > mounted[j].Depth
		}
		return mounted[i].Path < mounted[j].Path
	})
	report := ExpireReport{}
	for _, n := range mounted {
		w.unmount(n)
		report.Unmounted = append(report.Unmounted, n.Path)
	}
	return report, nil
}

type snapshotDoc struct {
	Version    int         `json:"version"`
	Generation uint64      `json:"generation"`
	Maps       []MapEntry  `json:"maps"`
	Nodes      []MountNode `json:"nodes"`
}

// Snapshot serialises the map table and the mount tree.
func (w *AutomountExpiryWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	doc := snapshotDoc{
		Version:    snapshotVersion,
		Generation: w.generation,
		Maps:       make([]MapEntry, 0, len(w.maps)),
		Nodes:      make([]MountNode, 0, len(w.points)),
	}
	for _, entry := range w.maps {
		entry.Options = append([]string(nil), entry.Options...)
		doc.Maps = append(doc.Maps, entry)
	}
	sort.Slice(doc.Maps, func(i, j int) bool { return doc.Maps[i].Key < doc.Maps[j].Key })
	for _, n := range w.points {
		snap := n.MountNode
		snap.Options = append([]string(nil), snap.Options...)
		doc.Nodes = append(doc.Nodes, snap)
	}
	sort.Slice(doc.Nodes, func(i, j int) bool { return doc.Nodes[i].Path < doc.Nodes[j].Path })
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the map table and the mount tree from a snapshot.
func (w *AutomountExpiryWarden) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}
	var doc snapshotDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return ErrBadSnapshot
	}
	if doc.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	maps := make(map[string]MapEntry, len(doc.Maps))
	for _, entry := range doc.Maps {
		if entry.Key == "" || entry.Source == "" {
			return ErrBadSnapshot
		}
		if _, ok := maps[entry.Key]; ok {
			return ErrBadSnapshot
		}
		entry.Options = append([]string(nil), entry.Options...)
		maps[entry.Key] = entry
	}
	points := make(map[string]*mountNode, len(doc.Nodes))
	for _, node := range doc.Nodes {
		if !path.IsAbs(node.Path) || path.Clean(node.Path) != node.Path {
			return ErrBadSnapshot
		}
		if _, ok := points[node.Path]; ok {
			return ErrBadSnapshot
		}
		node.Options = append([]string(nil), node.Options...)
		points[node.Path] = &mountNode{MountNode: node}
	}
	maxGeneration := doc.Generation
	for _, n := range points {
		var parent *mountNode
		if n.Parent != "" {
			parent = points[n.Parent]
			if parent == nil {
				return ErrBadSnapshot
			}
		}
		n.parent = parent
		if n.Generation > maxGeneration {
			maxGeneration = n.Generation
		}
	}
	w.maps = maps
	w.points = points
	w.generation = maxGeneration
	return nil
}
