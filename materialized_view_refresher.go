package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidView        = errors.New("invalid view name")
	ErrViewExists         = errors.New("view already registered")
	ErrUnknownView        = errors.New("unknown view")
	ErrDependencyCycle    = errors.New("dependency cycle")
	ErrInvalidWatermark   = errors.New("invalid watermark")
	ErrStaleWatermark     = errors.New("stale base table watermark")
	ErrViewNotDirty       = errors.New("view is not dirty")
	ErrRefreshInProgress  = errors.New("refresh already in progress")
	ErrUnknownJob         = errors.New("unknown refresh job")
	ErrStaleRead          = errors.New("refresh read an older base table version")
	ErrGenerationConflict = errors.New("generation conflict")
	ErrLimitExceeded      = errors.New("limit exceeded")
	ErrBadSnapshot        = errors.New("malformed snapshot")
	ErrViewHasDependents  = errors.New("view has downstream dependents")
)

// ViewState is the lifecycle state of one materialized view.
type ViewState string

const (
	ViewClean      ViewState = "clean"
	ViewDirty      ViewState = "dirty"
	ViewRefreshing ViewState = "refreshing"
	ViewPublished  ViewState = "published"
	ViewFailed     ViewState = "failed"
)

// RefresherConfig bounds the dependency graph and refresh resources.
type RefresherConfig struct {
	MaxDirty               int
	MaxDepsPerView         int
	MaxRetainedGenerations int
	MaxNodes               int
}

// ViewNode is one materialized view in the dependency graph.
type ViewNode struct {
	Name         string
	Dependencies []string
	State        ViewState
	Watermark    int64
}

// RefreshJob is handed out when a dirty view starts refreshing.
type RefreshJob struct {
	View             string
	TriggerWatermark int64
	Generation       int64
}

// RefreshResult is submitted when a refresh has read its inputs.
type RefreshResult struct {
	View       string
	Generation int64
	Watermark  int64
}

type refreshView struct {
	name       string
	deps       []string
	watermark  int64
	dirty      bool
	lastDirty  uint64
	job        *RefreshJob
	jobDirty   uint64
	submitted  *RefreshResult
	submitFrom uint64
}

// MaterializedViewRefresher maintains the dependency graph, base table
// watermarks and published generations of materialized views.
type MaterializedViewRefresher struct {
	mu sync.RWMutex

	cfg RefresherConfig

	views      map[string]*refreshView
	dependents map[string]map[string]struct{}
	base       map[string]int64

	currentGeneration int64
	pendingGeneration int64
	retained          []int64
	dirtySeq          uint64
}

// NewMaterializedViewRefresher builds an empty refresher.
func NewMaterializedViewRefresher(cfg RefresherConfig) *MaterializedViewRefresher {
	return &MaterializedViewRefresher{
		cfg:        cfg,
		views:      make(map[string]*refreshView),
		dependents: make(map[string]map[string]struct{}),
		base:       make(map[string]int64),
	}
}

// RegisterView adds a view with its dependencies to the graph.
func (r *MaterializedViewRefresher) RegisterView(name string, dependencies []string) error {
	if strings.TrimSpace(name) == "" {
		return ErrInvalidView
	}
	deps := uniqueSorted(dependencies)

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.views[name]; ok {
		return ErrViewExists
	}
	if r.cfg.MaxDepsPerView > 0 && len(deps) > r.cfg.MaxDepsPerView {
		return ErrLimitExceeded
	}
	if r.cfg.MaxNodes > 0 && len(r.views) >= r.cfg.MaxNodes {
		return ErrLimitExceeded
	}

	candidateDeps := make(map[string][]string, len(r.views)+1)
	for viewName, view := range r.views {
		candidateDeps[viewName] = view.deps
	}
	candidateDeps[name] = deps
	if graphHasCycle(candidateDeps) {
		return ErrDependencyCycle
	}

	willBeDirty := false
	for _, dep := range deps {
		if upstream, ok := r.views[dep]; ok && upstream.dirty {
			willBeDirty = true
			break
		}
	}
	affected := make(map[string]struct{})
	if willBeDirty {
		affected[name] = struct{}{}
		for downstream := range r.downstreamLocked(name, false) {
			affected[downstream] = struct{}{}
		}
	}
	if r.wouldExceedDirtyLimitLocked(affected) {
		return ErrLimitExceeded
	}

	view := &refreshView{name: name, deps: deps}
	r.views[name] = view
	for _, dep := range deps {
		r.addDependentLocked(dep, name)
	}
	if willBeDirty {
		r.dirtySeq++
		view.dirty = true
		view.lastDirty = r.dirtySeq
		for downstream := range affected {
			node := r.views[downstream]
			node.dirty = true
			node.lastDirty = r.dirtySeq
		}
	}

	delete(r.base, name)
	return nil
}

// BaseTableVersion records a new version of a base table and dirties its
// dependents.
func (r *MaterializedViewRefresher) BaseTableVersion(table string, version int64) error {
	if strings.TrimSpace(table) == "" {
		return ErrInvalidView
	}
	if version <= 0 {
		return ErrInvalidWatermark
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.views[table]; ok {
		return ErrInvalidView
	}
	if old, ok := r.base[table]; ok {
		if version < old {
			return ErrStaleWatermark
		}
		if version == old {
			return nil
		}
	}

	affected := r.downstreamLocked(table, false)
	if r.wouldExceedDirtyLimitLocked(affected) {
		return ErrLimitExceeded
	}

	r.base[table] = version
	if len(affected) == 0 {
		return nil
	}

	r.dirtySeq++
	for name := range affected {
		view := r.views[name]
		view.dirty = true
		view.lastDirty = r.dirtySeq
	}
	return nil
}

// BaseWatermark reports the latest recorded version of a base table.
func (r *MaterializedViewRefresher) BaseWatermark(table string) (int64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if _, ok := r.views[table]; ok {
		return 0, false
	}
	version, ok := r.base[table]
	return version, ok
}

// DirtySet lists the dirty views in stable order.
func (r *MaterializedViewRefresher) DirtySet() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	dirty := make([]string, 0, r.dirtyCountLocked())
	for name, view := range r.views {
		if view.dirty {
			dirty = append(dirty, name)
		}
	}
	sort.Strings(dirty)
	return dirty
}

// RefreshOrder returns the dirty views in dependency order.
func (r *MaterializedViewRefresher) RefreshOrder() ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	dirty := make(map[string]*refreshView)
	remaining := make([]string, 0)
	for name, view := range r.views {
		if view.dirty {
			dirty[name] = view
			remaining = append(remaining, name)
		}
	}
	sort.Strings(remaining)

	indegree := make(map[string]int, len(dirty))
	children := make(map[string][]string, len(dirty))
	for name, view := range dirty {
		for _, dep := range view.deps {
			if _, ok := dirty[dep]; ok {
				indegree[name]++
				children[dep] = append(children[dep], name)
			}
		}
	}
	for child := range children {
		sort.Strings(children[child])
	}

	ordered := make([]string, 0, len(dirty))
	for len(remaining) > 0 {
		picked := -1
		for i, name := range remaining {
			if indegree[name] == 0 {
				picked = i
				break
			}
		}
		if picked < 0 {
			return nil, ErrDependencyCycle
		}
		name := remaining[picked]
		remaining = append(remaining[:picked], remaining[picked+1:]...)
		ordered = append(ordered, name)
		for _, child := range children[name] {
			indegree[child]--
		}
	}
	return ordered, nil
}

// StartRefresh begins a refresh for one dirty view.
func (r *MaterializedViewRefresher) StartRefresh(view string) (RefreshJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	node, ok := r.views[view]
	if !ok {
		return RefreshJob{}, ErrUnknownView
	}
	if node.job != nil || node.submitted != nil {
		return RefreshJob{}, ErrRefreshInProgress
	}
	if !node.dirty {
		return RefreshJob{}, ErrViewNotDirty
	}

	if r.pendingGeneration <= r.currentGeneration {
		r.pendingGeneration = r.currentGeneration + 1
	}
	job := RefreshJob{
		View:             view,
		TriggerWatermark: r.triggerWatermarkLocked(node),
		Generation:       r.pendingGeneration,
	}
	node.job = &job
	node.jobDirty = node.lastDirty
	return job, nil
}

// SubmitRefresh records the inputs read by an in-flight refresh.
func (r *MaterializedViewRefresher) SubmitRefresh(job RefreshJob, readWatermark int64) (RefreshResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	node, ok := r.views[job.View]
	if !ok || node.job == nil || *node.job != job {
		return RefreshResult{}, ErrUnknownJob
	}
	if job.Generation != r.pendingGeneration || job.Generation <= r.currentGeneration || node.submitted != nil {
		return RefreshResult{}, ErrUnknownJob
	}
	if readWatermark < 0 {
		return RefreshResult{}, ErrInvalidWatermark
	}
	if readWatermark < job.TriggerWatermark {
		node.job = nil
		node.jobDirty = 0
		node.dirty = true
		node.submitted = nil
		return RefreshResult{}, ErrStaleRead
	}

	result := RefreshResult{
		View:       job.View,
		Generation: job.Generation,
		Watermark:  readWatermark,
	}
	node.submitFrom = node.jobDirty
	node.job = nil
	node.jobDirty = 0
	node.submitted = &result
	return result, nil
}

// Publish atomically switches all submitted views of a generation.
func (r *MaterializedViewRefresher) Publish(generation int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if generation <= r.currentGeneration || generation != r.pendingGeneration {
		return ErrGenerationConflict
	}

	submitted := make([]*refreshView, 0)
	for _, node := range r.views {
		if node.submitted == nil {
			continue
		}
		if node.submitted.Generation != generation {
			return ErrGenerationConflict
		}
		submitted = append(submitted, node)
	}
	if len(submitted) == 0 {
		return ErrGenerationConflict
	}

	submittedSet := make(map[string]struct{}, len(submitted))
	for _, node := range submitted {
		submittedSet[node.name] = struct{}{}
	}

	for _, node := range submitted {
		for _, dep := range node.deps {
			upstream, ok := r.views[dep]
			if !ok {
				continue
			}
			if upstream.dirty {
				if _, included := submittedSet[dep]; !included {
					return ErrGenerationConflict
				}
			}
			upstreamWatermark := upstream.watermark
			if upstream.submitted != nil && upstream.submitted.Generation == generation {
				upstreamWatermark = upstream.submitted.Watermark
			}
			if node.submitted.Watermark < upstreamWatermark {
				return ErrGenerationConflict
			}
		}
	}

	sort.Slice(submitted, func(i, j int) bool { return submitted[i].name < submitted[j].name })
	for _, node := range submitted {
		result := *node.submitted
		node.watermark = result.Watermark
		node.submitted = nil
		if node.lastDirty == node.submitFrom {
			node.dirty = false
		} else {
			node.dirty = true
		}
		node.submitFrom = 0
	}

	for _, node := range r.views {
		if node.job != nil && node.job.Generation == generation {
			node.job = nil
			node.jobDirty = 0
			node.dirty = true
		}
	}

	r.currentGeneration = generation
	r.pendingGeneration = 0
	r.retainGenerationLocked(generation)
	return nil
}

// CurrentGeneration reports the currently published generation.
func (r *MaterializedViewRefresher) CurrentGeneration() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.currentGeneration
}

// Invalidate marks a view and its downstream views dirty.
func (r *MaterializedViewRefresher) Invalidate(view string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.views[view]; !ok {
		return ErrUnknownView
	}
	affected := r.downstreamLocked(view, true)
	if r.wouldExceedDirtyLimitLocked(affected) {
		return ErrLimitExceeded
	}

	r.dirtySeq++
	for name := range affected {
		node := r.views[name]
		node.dirty = true
		node.lastDirty = r.dirtySeq
	}
	return nil
}

// State reports the lifecycle state of one view.
func (r *MaterializedViewRefresher) State(view string) (ViewState, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	node, ok := r.views[view]
	if !ok {
		return "", false
	}
	return stateOf(node), true
}

// DeleteView removes a view that has no downstream dependents.
func (r *MaterializedViewRefresher) DeleteView(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	node, ok := r.views[name]
	if !ok {
		return ErrUnknownView
	}
	if len(r.dependents[name]) > 0 {
		return ErrViewHasDependents
	}
	if node.job != nil || node.submitted != nil {
		return ErrRefreshInProgress
	}

	for _, dep := range node.deps {
		delete(r.dependents[dep], name)
		if len(r.dependents[dep]) == 0 {
			delete(r.dependents, dep)
		}
	}
	delete(r.views, name)
	return nil
}

type snapshotPayload struct {
	Format              int              `json:"format"`
	Views               []snapshotView   `json:"views"`
	BaseWatermarks      map[string]int64 `json:"base_watermarks"`
	CurrentGeneration   int64            `json:"current_generation"`
	PendingGeneration   int64            `json:"pending_generation"`
	RetainedGenerations []int64          `json:"retained_generations,omitempty"`
	DirtySeq            uint64           `json:"dirty_seq"`
}

type snapshotView struct {
	Name          string         `json:"name"`
	Dependencies  []string       `json:"dependencies,omitempty"`
	Watermark     int64          `json:"watermark"`
	Dirty         bool           `json:"dirty"`
	LastDirtySeq  uint64         `json:"last_dirty_seq,omitempty"`
	SubmitFromSeq uint64         `json:"submit_from_seq,omitempty"`
	Submitted     *RefreshResult `json:"submitted,omitempty"`
}

// Snapshot serialises the dependency graph, watermarks and generation pointer.
func (r *MaterializedViewRefresher) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.views))
	for name := range r.views {
		names = append(names, name)
	}
	sort.Strings(names)

	payload := snapshotPayload{
		Format:              1,
		Views:               make([]snapshotView, 0, len(names)),
		BaseWatermarks:      make(map[string]int64, len(r.base)),
		CurrentGeneration:   r.currentGeneration,
		PendingGeneration:   r.pendingGeneration,
		RetainedGenerations: append([]int64(nil), r.retained...),
		DirtySeq:            r.dirtySeq,
	}
	for _, name := range names {
		node := r.views[name]
		item := snapshotView{
			Name:          name,
			Dependencies:  append([]string(nil), node.deps...),
			Watermark:     node.watermark,
			Dirty:         node.dirty,
			LastDirtySeq:  node.lastDirty,
			SubmitFromSeq: node.submitFrom,
		}
		if node.submitted != nil {
			result := *node.submitted
			item.Submitted = &result
		}
		payload.Views = append(payload.Views, item)
	}
	for table, version := range r.base {
		payload.BaseWatermarks[table] = version
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the refresher state from a snapshot payload.
func (r *MaterializedViewRefresher) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Format != 1 {
		return ErrBadSnapshot
	}
	if payload.CurrentGeneration < 0 || payload.PendingGeneration < 0 {
		return ErrBadSnapshot
	}
	for _, generation := range payload.RetainedGenerations {
		if generation <= 0 || generation > payload.CurrentGeneration {
			return ErrBadSnapshot
		}
	}

	restored := &MaterializedViewRefresher{
		cfg:               r.cfg,
		views:             make(map[string]*refreshView, len(payload.Views)),
		dependents:        make(map[string]map[string]struct{}),
		base:              make(map[string]int64, len(payload.BaseWatermarks)),
		currentGeneration: payload.CurrentGeneration,
		pendingGeneration: payload.PendingGeneration,
		dirtySeq:          payload.DirtySeq,
		retained:          append([]int64(nil), payload.RetainedGenerations...),
	}
	if r.cfg.MaxNodes > 0 && len(payload.Views) > r.cfg.MaxNodes {
		return ErrBadSnapshot
	}

	depsByName := make(map[string][]string, len(payload.Views))
	for _, item := range payload.Views {
		if strings.TrimSpace(item.Name) == "" || item.Watermark < 0 {
			return ErrBadSnapshot
		}
		if _, exists := restored.views[item.Name]; exists {
			return ErrBadSnapshot
		}
		deps := uniqueSorted(item.Dependencies)
		if r.cfg.MaxDepsPerView > 0 && len(deps) > r.cfg.MaxDepsPerView {
			return ErrBadSnapshot
		}
		node := &refreshView{
			name:       item.Name,
			deps:       deps,
			watermark:  item.Watermark,
			dirty:      item.Dirty,
			lastDirty:  item.LastDirtySeq,
			submitFrom: item.SubmitFromSeq,
		}
		if item.Submitted != nil {
			result := *item.Submitted
			if result.View != item.Name || result.Generation <= 0 || result.Watermark < 0 {
				return ErrBadSnapshot
			}
			node.submitted = &result
			depsByName[item.Name] = deps
			restored.views[item.Name] = node
			continue
		}
		restored.views[item.Name] = node
		depsByName[item.Name] = deps
	}
	if graphHasCycle(depsByName) {
		return ErrBadSnapshot
	}
	if r.cfg.MaxDirty > 0 && restored.dirtyCountLocked() > r.cfg.MaxDirty {
		return ErrBadSnapshot
	}

	hasSubmitted := false
	for _, node := range restored.views {
		if node.submitted != nil {
			hasSubmitted = true
			if node.submitted.Generation != payload.PendingGeneration {
				return ErrBadSnapshot
			}
			if !node.dirty {
				return ErrBadSnapshot
			}
		}
	}
	if payload.PendingGeneration > 0 {
		if payload.PendingGeneration <= payload.CurrentGeneration {
			return ErrBadSnapshot
		}
	} else if hasSubmitted {
		return ErrBadSnapshot
	}

	for table, version := range payload.BaseWatermarks {
		if strings.TrimSpace(table) == "" || version <= 0 {
			return ErrBadSnapshot
		}
		if _, isView := restored.views[table]; isView {
			continue
		}
		restored.base[table] = version
	}
	for name, node := range restored.views {
		for _, dep := range node.deps {
			restored.addDependentLocked(dep, name)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	current := restored.currentGeneration
	if r.currentGeneration > current {
		current = r.currentGeneration
	}
	restored.currentGeneration = current
	if restored.pendingGeneration <= current {
		restored.pendingGeneration = 0
		for _, node := range restored.views {
			if node.submitted != nil {
				node.submitted = nil
				node.dirty = true
			}
		}
	}
	restored.retainGenerationLocked(current)
	for _, generation := range r.retained {
		if generation > 0 {
			restored.retained = append(restored.retained, generation)
		}
	}
	sort.Slice(restored.retained, func(i, j int) bool { return restored.retained[i] < restored.retained[j] })
	restored.retained = uniqueInt64(restored.retained)
	restored.trimRetainedLocked()

	r.views = restored.views
	r.dependents = restored.dependents
	r.base = restored.base
	r.currentGeneration = restored.currentGeneration
	r.pendingGeneration = restored.pendingGeneration
	r.retained = restored.retained
	r.dirtySeq = restored.dirtySeq
	return nil
}

func stateOf(node *refreshView) ViewState {
	if node.job != nil {
		return ViewRefreshing
	}
	if node.submitted != nil {
		return ViewPublished
	}
	if node.dirty {
		return ViewDirty
	}
	return ViewClean
}

func (r *MaterializedViewRefresher) dirtyCountLocked() int {
	count := 0
	for _, node := range r.views {
		if node.dirty {
			count++
		}
	}
	return count
}

func (r *MaterializedViewRefresher) wouldExceedDirtyLimitLocked(affected map[string]struct{}) bool {
	if r.cfg.MaxDirty <= 0 {
		return false
	}
	total := r.dirtyCountLocked()
	for name := range affected {
		if node := r.views[name]; node != nil && !node.dirty {
			total++
		}
	}
	return total > r.cfg.MaxDirty
}

func (r *MaterializedViewRefresher) downstreamLocked(start string, includeStart bool) map[string]struct{} {
	affected := make(map[string]struct{})
	queue := make([]string, 0)
	if includeStart {
		if _, ok := r.views[start]; ok {
			affected[start] = struct{}{}
		}
	}
	for child := range r.dependents[start] {
		queue = append(queue, child)
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, seen := affected[name]; seen {
			continue
		}
		if _, ok := r.views[name]; !ok {
			continue
		}
		affected[name] = struct{}{}
		for child := range r.dependents[name] {
			queue = append(queue, child)
		}
	}
	return affected
}

func (r *MaterializedViewRefresher) addDependentLocked(dependency, dependent string) {
	if r.dependents[dependency] == nil {
		r.dependents[dependency] = make(map[string]struct{})
	}
	r.dependents[dependency][dependent] = struct{}{}
}

func (r *MaterializedViewRefresher) triggerWatermarkLocked(node *refreshView) int64 {
	watermark := node.watermark
	visited := make(map[string]struct{})
	var walk func(*refreshView)
	walk = func(current *refreshView) {
		if _, seen := visited[current.name]; seen {
			return
		}
		visited[current.name] = struct{}{}
		if current.watermark > watermark {
			watermark = current.watermark
		}
		for _, dep := range current.deps {
			if upstream, ok := r.views[dep]; ok {
				walk(upstream)
				continue
			}
			if version, ok := r.base[dep]; ok && version > watermark {
				watermark = version
			}
		}
	}
	walk(node)
	return watermark
}

func (r *MaterializedViewRefresher) retainGenerationLocked(generation int64) {
	if generation <= 0 {
		return
	}
	r.retained = append(r.retained, generation)
	sort.Slice(r.retained, func(i, j int) bool { return r.retained[i] < r.retained[j] })
	r.retained = uniqueInt64(r.retained)
	r.trimRetainedLocked()
}

func (r *MaterializedViewRefresher) trimRetainedLocked() {
	max := r.cfg.MaxRetainedGenerations
	if max > 0 && len(r.retained) > max {
		r.retained = append([]int64(nil), r.retained[len(r.retained)-max:]...)
	}
}

func uniqueSorted(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func uniqueInt64(values []int64) []int64 {
	if len(values) == 0 {
		return []int64{}
	}
	result := make([]int64, 0, len(values))
	var previous int64
	for i, value := range values {
		if i == 0 || value != previous {
			result = append(result, value)
		}
		previous = value
	}
	return result
}

func graphHasCycle(deps map[string][]string) bool {
	const (
		unvisited = iota
		visiting
		visited
	)
	colors := make(map[string]int, len(deps))
	var visit func(string) bool
	visit = func(name string) bool {
		switch colors[name] {
		case visiting:
			return true
		case visited:
			return false
		}
		colors[name] = visiting
		for _, dep := range deps[name] {
			if _, ok := deps[dep]; !ok {
				continue
			}
			if visit(dep) {
				return true
			}
		}
		colors[name] = visited
		return false
	}
	for name := range deps {
		if visit(name) {
			return true
		}
	}
	return false
}
