package task

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidInstruction = errors.New("invalid build instruction")
	ErrInvalidKey         = errors.New("invalid cache key")
	ErrKeyNotFound        = errors.New("cache key not found")
	ErrLayerTooLarge      = errors.New("layer exceeds the size limit")
	ErrCacheFull          = errors.New("cache byte budget exhausted")
	ErrNodeLimit          = errors.New("cache node limit reached")
	ErrRefUnderflow       = errors.New("cache reference count underflow")
	ErrNoEvictable        = errors.New("not enough evictable cache bytes")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// CacheOptions carries the hard limits and the base image key of the graph.
type CacheOptions struct {
	MaxNodes     int
	MaxBytes     int64
	MaxLayerSize int64
	BaseKey      string
	Ignore       []string
}

// BuildStep is one instruction of a build together with the context paths it
// consumes.
type BuildStep struct {
	Instruction  string
	ContextPaths []string
}

// BuildContext maps context paths to their content digests.
type BuildContext struct {
	Files map[string]string
}

// PlannedStep is the key graph fragment produced for one build instruction.
type PlannedStep struct {
	Instruction   string
	Key           string
	Parent        string
	ContextDigest string
	Hit           bool
}

// PlanResult lists the planned steps together with the hit counters.
type PlanResult struct {
	Steps  []PlannedStep
	Hits   int
	Misses int
}

// CacheNode is one entry of the build cache key graph.
type CacheNode struct {
	Key           string
	Parent        string
	Instruction   string
	ContextDigest string
	Size          int64
	RefCount      int
}

// CacheStats reports the occupancy and the counters of the graph.
type CacheStats struct {
	Nodes         int
	Bytes         int64
	Hits          int
	Misses        int
	Evictions     int
	Invalidations int
}

type cacheEntry struct {
	node   CacheNode
	recent *list.Element
}

// BuildCacheKeyGraph stores build cache nodes keyed by parent, instruction and
// context digest, and propagates invalidation along the child edges.
type BuildCacheKeyGraph struct {
	mu sync.Mutex

	opts       CacheOptions
	ignore     map[string]struct{}
	nodes      map[string]*cacheEntry
	recent     *list.List
	totalBytes int64
	hits       int
	misses     int
	evictions  int
	invalids   int
}

type snapshotPayload struct {
	Version int          `json:"version"`
	Options CacheOptions `json:"options"`
	Nodes   []CacheNode  `json:"nodes"`
	Order   []string     `json:"order"`
	Stats   CacheStats   `json:"stats"`
}

// NewBuildCacheKeyGraph builds an empty key graph with the given limits.
func NewBuildCacheKeyGraph(opts CacheOptions) *BuildCacheKeyGraph {
	opts.Ignore = append([]string(nil), opts.Ignore...)
	return &BuildCacheKeyGraph{
		opts:   opts,
		ignore: ignoreSet(opts.Ignore),
		nodes:  make(map[string]*cacheEntry),
		recent: list.New(),
	}
}

// KeyFor derives the cache key of one instruction under a parent key.
func (g *BuildCacheKeyGraph) KeyFor(parentKey, instruction, contextDigest string) string {
	h := sha256.New()
	writeHashString(h, "task-build-cache-key-v1")
	writeHashString(h, parentKey)
	writeHashString(h, instruction)
	writeHashString(h, contextDigest)
	return hex.EncodeToString(h.Sum(nil))
}

// Plan derives the key chain of a build and reports which nodes already exist.
func (g *BuildCacheKeyGraph) Plan(steps []BuildStep, ctx BuildContext) (PlanResult, error) {
	if len(steps) == 0 {
		return PlanResult{}, ErrInvalidInstruction
	}
	for _, step := range steps {
		if strings.TrimSpace(step.Instruction) == "" {
			return PlanResult{}, ErrInvalidInstruction
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	parent := g.opts.BaseKey
	result := PlanResult{Steps: make([]PlannedStep, 0, len(steps))}
	for _, step := range steps {
		digest := digestContext(step.ContextPaths, ctx.Files, g.ignore)
		key := g.KeyFor(parent, step.Instruction, digest)
		_, hit := g.nodes[key]
		if hit {
			result.Hits++
			g.hits++
			g.touchKeyLocked(key)
		} else {
			result.Misses++
			g.misses++
		}
		result.Steps = append(result.Steps, PlannedStep{
			Instruction:   step.Instruction,
			Key:           key,
			Parent:        parent,
			ContextDigest: digest,
			Hit:           hit,
		})
		parent = key
	}
	return result, nil
}

// Lookup returns one cache node by key.
func (g *BuildCacheKeyGraph) Lookup(key string) (CacheNode, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	entry, ok := g.nodes[key]
	if !ok {
		return CacheNode{}, false
	}
	g.touchEntryLocked(entry)
	return entry.node, true
}

// Commit stores one planned step as a cache node of the given size.
func (g *BuildCacheKeyGraph) Commit(step PlannedStep, size int64) (CacheNode, error) {
	if strings.TrimSpace(step.Key) == "" {
		return CacheNode{}, ErrInvalidKey
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	if entry, ok := g.nodes[step.Key]; ok {
		g.touchEntryLocked(entry)
		return entry.node, nil
	}
	if size < 0 || size > g.opts.MaxLayerSize {
		return CacheNode{}, ErrLayerTooLarge
	}
	if len(g.nodes) >= g.opts.MaxNodes {
		return CacheNode{}, ErrNodeLimit
	}
	if g.totalBytes > g.opts.MaxBytes || size > g.opts.MaxBytes-g.totalBytes {
		return CacheNode{}, ErrCacheFull
	}

	node := CacheNode{
		Key:           step.Key,
		Parent:        step.Parent,
		Instruction:   step.Instruction,
		ContextDigest: step.ContextDigest,
		Size:          size,
		RefCount:      1,
	}
	entry := &cacheEntry{node: node}
	entry.recent = g.recent.PushBack(step.Key)
	g.nodes[step.Key] = entry
	g.totalBytes += size
	return node, nil
}

// Retain adds one reference to an existing node.
func (g *BuildCacheKeyGraph) Retain(key string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	entry, ok := g.nodes[key]
	if !ok {
		return ErrKeyNotFound
	}
	entry.node.RefCount++
	g.touchEntryLocked(entry)
	return nil
}

// Release drops one reference from an existing node.
func (g *BuildCacheKeyGraph) Release(key string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	entry, ok := g.nodes[key]
	if !ok {
		return ErrKeyNotFound
	}
	if entry.node.RefCount <= 0 {
		return ErrRefUnderflow
	}
	entry.node.RefCount--
	return nil
}

// Invalidate removes one node and every descendant below it.
func (g *BuildCacheKeyGraph) Invalidate(key string) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	if _, ok := g.nodes[key]; !ok {
		return 0, ErrKeyNotFound
	}

	children := make(map[string][]string)
	for childKey, entry := range g.nodes {
		if entry.node.Parent != "" {
			children[entry.node.Parent] = append(children[entry.node.Parent], childKey)
		}
	}

	stack := []string{key}
	seen := make(map[string]struct{})
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, visited := seen[current]; visited {
			continue
		}
		seen[current] = struct{}{}
		stack = append(stack, children[current]...)
	}

	removed := 0
	for current := range seen {
		entry, ok := g.nodes[current]
		if !ok {
			continue
		}
		g.removeEntryLocked(current, entry)
		removed++
	}
	g.invalids += removed
	return removed, nil
}

// Evict removes unreferenced nodes until the requested byte count is freed.
func (g *BuildCacheKeyGraph) Evict(need int64) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	freed := []string{}
	var freedBytes int64
	if need <= 0 {
		return freed, nil
	}

	var next *list.Element
	for elem := g.recent.Front(); elem != nil; elem = next {
		next = elem.Next()
		key, _ := elem.Value.(string)
		entry, ok := g.nodes[key]
		if !ok {
			g.recent.Remove(elem)
			continue
		}
		if entry.node.RefCount != 0 {
			continue
		}
		freed = append(freed, key)
		freedBytes += entry.node.Size
		g.removeEntryLocked(key, entry)
		g.evictions++
		if freedBytes >= need {
			return freed, nil
		}
	}
	return freed, ErrNoEvictable
}

// Stats reports the current occupancy and counters.
func (g *BuildCacheKeyGraph) Stats() CacheStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()
	return g.statsLocked()
}

// IgnoreList returns the context paths excluded from key computation.
func (g *BuildCacheKeyGraph) IgnoreList() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.opts.Ignore...)
}

// Snapshot serialises the key graph together with its counters.
func (g *BuildCacheKeyGraph) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureLocked()

	payload := snapshotPayload{
		Version: 1,
		Options: g.optionsCopyLocked(),
		Nodes:   make([]CacheNode, 0, len(g.nodes)),
		Order:   make([]string, 0, len(g.nodes)),
		Stats:   g.statsLocked(),
	}
	for _, entry := range g.nodes {
		payload.Nodes = append(payload.Nodes, entry.node)
	}
	sort.Slice(payload.Nodes, func(i, j int) bool {
		return payload.Nodes[i].Key < payload.Nodes[j].Key
	})
	for elem := g.recent.Front(); elem != nil; elem = elem.Next() {
		key, _ := elem.Value.(string)
		payload.Order = append(payload.Order, key)
	}
	return json.Marshal(payload)
}

// Restore replaces the graph from a snapshot payload.
func (g *BuildCacheKeyGraph) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != 1 {
		return ErrBadSnapshot
	}

	nodes := make(map[string]*cacheEntry, len(payload.Nodes))
	var totalBytes int64
	for _, node := range payload.Nodes {
		if strings.TrimSpace(node.Key) == "" || node.Size < 0 || node.RefCount < 0 {
			return ErrBadSnapshot
		}
		if _, exists := nodes[node.Key]; exists {
			return ErrBadSnapshot
		}
		if node.Size > 0 && totalBytes > maxInt64-node.Size {
			return ErrBadSnapshot
		}
		totalBytes += node.Size
		nodes[node.Key] = &cacheEntry{node: node}
	}
	if len(payload.Order) != len(nodes) {
		return ErrBadSnapshot
	}
	if payload.Stats.Nodes != len(nodes) || payload.Stats.Bytes != totalBytes ||
		payload.Stats.Hits < 0 || payload.Stats.Misses < 0 ||
		payload.Stats.Evictions < 0 || payload.Stats.Invalidations < 0 {
		return ErrBadSnapshot
	}

	recent := list.New()
	for _, key := range payload.Order {
		entry, ok := nodes[key]
		if !ok || entry.recent != nil {
			return ErrBadSnapshot
		}
		entry.recent = recent.PushBack(key)
	}

	payload.Options.Ignore = append([]string(nil), payload.Options.Ignore...)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.opts = payload.Options
	g.ignore = ignoreSet(payload.Options.Ignore)
	g.nodes = nodes
	g.recent = recent
	g.totalBytes = totalBytes
	g.hits = payload.Stats.Hits
	g.misses = payload.Stats.Misses
	g.evictions = payload.Stats.Evictions
	g.invalids = payload.Stats.Invalidations
	return nil
}

const maxInt64 = int64(^uint64(0) >> 1)

func writeHashString(h hash.Hash, value string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = h.Write(length[:])
	_, _ = h.Write([]byte(value))
}

func digestContext(paths []string, files map[string]string, ignored map[string]struct{}) string {
	included := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if _, skip := ignored[path]; skip {
			continue
		}
		if _, exists := seen[path]; exists {
			continue
		}
		seen[path] = struct{}{}
		included = append(included, path)
	}
	sort.Strings(included)

	h := sha256.New()
	writeHashString(h, "task-build-context-v1")
	for _, path := range included {
		writeHashString(h, path)
		writeHashString(h, files[path])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func ignoreSet(ignore []string) map[string]struct{} {
	set := make(map[string]struct{}, len(ignore))
	for _, path := range ignore {
		set[path] = struct{}{}
	}
	return set
}

func (g *BuildCacheKeyGraph) ensureLocked() {
	if g.nodes == nil {
		g.nodes = make(map[string]*cacheEntry)
	}
	if g.recent == nil {
		g.recent = list.New()
	}
	if g.ignore == nil {
		g.ignore = ignoreSet(g.opts.Ignore)
	}
}

func (g *BuildCacheKeyGraph) touchEntryLocked(entry *cacheEntry) {
	if entry.recent != nil && g.recent != nil {
		g.recent.MoveToBack(entry.recent)
	}
}

func (g *BuildCacheKeyGraph) touchKeyLocked(key string) {
	if entry, ok := g.nodes[key]; ok {
		g.touchEntryLocked(entry)
	}
}

func (g *BuildCacheKeyGraph) removeEntryLocked(key string, entry *cacheEntry) {
	if entry.recent != nil {
		g.recent.Remove(entry.recent)
	}
	delete(g.nodes, key)
	g.totalBytes -= entry.node.Size
}

func (g *BuildCacheKeyGraph) statsLocked() CacheStats {
	return CacheStats{
		Nodes:         len(g.nodes),
		Bytes:         g.totalBytes,
		Hits:          g.hits,
		Misses:        g.misses,
		Evictions:     g.evictions,
		Invalidations: g.invalids,
	}
}

func (g *BuildCacheKeyGraph) optionsCopyLocked() CacheOptions {
	opts := g.opts
	opts.Ignore = append([]string(nil), opts.Ignore...)
	return opts
}
