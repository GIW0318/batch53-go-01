package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidVersion     = errors.New("invalid version string")
	ErrInvalidPool        = errors.New("invalid node pool")
	ErrPoolExists         = errors.New("node pool already registered")
	ErrPoolNotFound       = errors.New("node pool not found")
	ErrNodeExists         = errors.New("node already belongs to a pool")
	ErrNodeUnknown        = errors.New("node not found")
	ErrNodeLimit          = errors.New("node limit reached")
	ErrBatchLimit         = errors.New("batch limit reached")
	ErrControlPlaneNotSet = errors.New("control plane version is not set")
	ErrControlPlaneBehind = errors.New("control plane version is behind the target")
	ErrCrossMinorUpgrade  = errors.New("upgrade crosses more than one minor version")
	ErrSkewExceeded       = errors.New("version skew exceeds the configured limit")
	ErrPlanActive         = errors.New("node pool already has an active plan")
	ErrPlanNotFound       = errors.New("plan not found")
	ErrInvalidPlan        = errors.New("invalid upgrade plan")
	ErrBatchNotRunning    = errors.New("batch is not running")
	ErrBatchIncomplete    = errors.New("current batch is still running")
	ErrNodeNotInBatch     = errors.New("node does not belong to the running batch")
	ErrVerifyFailed       = errors.New("batch verification failed")
	ErrRollbackBeyondPlan = errors.New("rollback would leave the plan boundary")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Batch and plan states.
const (
	BatchPending  = "pending"
	BatchRunning  = "running"
	BatchVerified = "verified"
	BatchFailed   = "failed"

	PlanPlanned    = "planned"
	PlanRunning    = "running"
	PlanCompleted  = "completed"
	PlanPaused     = "paused"
	PlanRolledBack = "rolled_back"
)

// Defaults applied when the gate configuration leaves a field unset.
const (
	DefaultMaxNodesPerPool = 1000
	DefaultMaxBatches      = 32
	DefaultMaxSkew         = 2

	snapshotFormat = 1
)

// Version is a parsed cluster version.
type Version struct {
	Major int
	Minor int
	Patch int
}

// PoolSpec describes one node pool at registration time.
type PoolSpec struct {
	Name    string
	Version string
	Nodes   []string
}

// Batch is one upgrade batch of a plan.
type Batch struct {
	Index int
	Nodes []string
	State string
}

// NodeState is the observed version of one node.
type NodeState struct {
	ID      string
	Pool    string
	Version string
	Batch   int
}

// PlanStatus is the externally visible state of an upgrade plan.
type PlanStatus struct {
	ID            string
	Pool          string
	FromVersion   string
	TargetVersion string
	ControlPlane  string
	CurrentBatch  int
	TotalBatches  int
	State         string
	Batches       []Batch
	NodeVersions  map[string]string
}

// PoolStatus is the externally visible state of a node pool.
type PoolStatus struct {
	Name       string
	Version    string
	NodeCount  int
	ActivePlan string
}

// GateConfig carries the hard limits of the gate.
type GateConfig struct {
	MaxNodesPerPool int
	MaxBatches      int
	MaxSkew         int
}

type poolRecord struct {
	Name       string
	Version    string
	Nodes      []string
	ActivePlan string
	SkewLimit  int
}

type nodeRecord struct {
	ID      string
	Pool    string
	Version string
	Batch   int
}

type batchRecord struct {
	Index int
	Nodes []string
	State string
}

type planRecord struct {
	ID                 string
	Sequence           int
	Pool               string
	FromVersion        string
	TargetVersion      string
	ControlPlaneAtPlan string
	MaxUnavailable     int
	MaxSkew            int
	CurrentBatch       int
	TotalBatches       int
	State              string
	Batches            []batchRecord
	NodeVersions       map[string]string
	StartNodeVersions  map[string]string
	Reported           map[string]bool
}

// NodePoolSkewGate gates node pool upgrades by version skew and batches.
type NodePoolSkewGate struct {
	mu           sync.RWMutex
	cfg          GateConfig
	controlPlane string
	pools        map[string]*poolRecord
	nodes        map[string]*nodeRecord
	plans        map[string]*planRecord
	nextPlanID   int
}

// NewNodePoolSkewGate builds an empty gate with the given limits.
func NewNodePoolSkewGate(cfg GateConfig) *NodePoolSkewGate {
	if cfg.MaxNodesPerPool <= 0 {
		cfg.MaxNodesPerPool = DefaultMaxNodesPerPool
	}
	if cfg.MaxBatches <= 0 {
		cfg.MaxBatches = DefaultMaxBatches
	}
	if cfg.MaxSkew <= 0 {
		cfg.MaxSkew = DefaultMaxSkew
	}
	return &NodePoolSkewGate{
		cfg:        cfg,
		pools:      make(map[string]*poolRecord),
		nodes:      make(map[string]*nodeRecord),
		plans:      make(map[string]*planRecord),
		nextPlanID: 1,
	}
}

// SetControlPlane records the control plane version.
func (g *NodePoolSkewGate) SetControlPlane(version string) error {
	_, canonical, err := parseVersion(version)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.controlPlane = canonical
	g.mu.Unlock()
	return nil
}

// ControlPlane returns the canonical control plane version.
func (g *NodePoolSkewGate) ControlPlane() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.controlPlane
}

// RegisterPool adds a node pool with its initial nodes.
func (g *NodePoolSkewGate) RegisterPool(spec PoolSpec) error {
	if strings.TrimSpace(spec.Name) == "" {
		return ErrInvalidPool
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.pools[spec.Name]; ok {
		return ErrPoolExists
	}
	_, canonical, err := parseVersion(spec.Version)
	if err != nil {
		return err
	}
	if len(spec.Nodes) == 0 {
		return ErrInvalidPool
	}
	if len(spec.Nodes) > g.cfg.MaxNodesPerPool {
		return ErrNodeLimit
	}

	seen := make(map[string]struct{}, len(spec.Nodes))
	for _, id := range spec.Nodes {
		if strings.TrimSpace(id) == "" {
			return ErrInvalidPool
		}
		if _, duplicate := seen[id]; duplicate {
			return ErrInvalidPool
		}
		if _, exists := g.nodes[id]; exists {
			return ErrNodeExists
		}
		seen[id] = struct{}{}
	}

	nodes := append([]string(nil), spec.Nodes...)
	g.pools[spec.Name] = &poolRecord{
		Name:      spec.Name,
		Version:   canonical,
		Nodes:     nodes,
		SkewLimit: g.cfg.MaxSkew,
	}
	for _, id := range nodes {
		g.nodes[id] = &nodeRecord{ID: id, Pool: spec.Name, Version: canonical, Batch: -1}
	}
	return nil
}

// Pool reports the visible state of one node pool.
func (g *NodePoolSkewGate) Pool(name string) (PoolStatus, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	pool, ok := g.pools[name]
	if !ok {
		return PoolStatus{}, false
	}
	return PoolStatus{
		Name:       pool.Name,
		Version:    pool.Version,
		NodeCount:  len(pool.Nodes),
		ActivePlan: pool.ActivePlan,
	}, true
}

// RegisterNode adds one node to an existing pool.
func (g *NodePoolSkewGate) RegisterNode(pool string, nodeID string, version string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	p, ok := g.pools[pool]
	if !ok {
		return ErrPoolNotFound
	}
	if strings.TrimSpace(nodeID) == "" {
		return ErrInvalidPool
	}
	parsed, canonical, err := parseVersion(version)
	if err != nil {
		return err
	}
	if _, exists := g.nodes[nodeID]; exists {
		return ErrNodeExists
	}
	if len(p.Nodes) >= g.cfg.MaxNodesPerPool {
		return ErrNodeLimit
	}

	limit := p.SkewLimit
	if limit <= 0 {
		limit = g.cfg.MaxSkew
	}
	if g.controlPlane != "" {
		cp, _, _ := parseVersion(g.controlPlane)
		poolVersion, _, _ := parseVersion(p.Version)
		if minorSkew(cp, parsed) >= limit || minorSkew(cp, poolVersion) >= limit {
			return ErrSkewExceeded
		}
	}

	p.Nodes = append(p.Nodes, nodeID)
	g.nodes[nodeID] = &nodeRecord{ID: nodeID, Pool: pool, Version: canonical, Batch: -1}
	return nil
}

// Plan builds a batched upgrade plan for the pool.
func (g *NodePoolSkewGate) Plan(pool string, targetVersion string, maxUnavailable int, maxSkew int) (PlanStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	p, ok := g.pools[pool]
	if !ok {
		return PlanStatus{}, ErrPoolNotFound
	}
	if p.ActivePlan != "" {
		return PlanStatus{}, ErrPlanActive
	}
	if g.controlPlane == "" {
		return PlanStatus{}, ErrControlPlaneNotSet
	}

	target, targetCanonical, err := parseVersion(targetVersion)
	if err != nil {
		return PlanStatus{}, err
	}
	if maxUnavailable < 1 || maxSkew < 0 {
		return PlanStatus{}, ErrInvalidPlan
	}
	current, _, err := parseVersion(p.Version)
	if err != nil {
		return PlanStatus{}, err
	}
	if versionsEqual(target, current) {
		return PlanStatus{}, ErrInvalidPlan
	}
	cp, _, err := parseVersion(g.controlPlane)
	if err != nil {
		return PlanStatus{}, err
	}
	if compareVersions(target, cp) > 0 {
		return PlanStatus{}, ErrControlPlaneBehind
	}
	minorDelta := target.Minor - current.Minor
	if compareVersions(target, current) <= 0 || minorDelta < 0 || minorDelta > 1 {
		return PlanStatus{}, ErrCrossMinorUpgrade
	}

	effectiveSkew := maxSkew
	if effectiveSkew == 0 {
		effectiveSkew = g.cfg.MaxSkew
	}
	if effectiveSkew > g.cfg.MaxSkew || minorSkew(target, cp) > effectiveSkew {
		return PlanStatus{}, ErrSkewExceeded
	}
	if len(p.Nodes) > g.cfg.MaxNodesPerPool {
		return PlanStatus{}, ErrNodeLimit
	}
	batchCount := 1
	if maxUnavailable < len(p.Nodes) {
		batchCount = (len(p.Nodes)-1)/maxUnavailable + 1
	}
	if batchCount > g.cfg.MaxBatches {
		return PlanStatus{}, ErrBatchLimit
	}

	nodes := append([]string(nil), p.Nodes...)
	sort.Strings(nodes)
	startVersions := make(map[string]string, len(nodes))
	nodeVersions := make(map[string]string, len(nodes))
	for _, id := range nodes {
		node := g.nodes[id]
		if node == nil {
			return PlanStatus{}, ErrNodeUnknown
		}
		startVersions[id] = node.Version
		nodeVersions[id] = node.Version
	}

	batchRecords := make([]batchRecord, 0, batchCount)
	for start := 0; start < len(nodes); start += maxUnavailable {
		end := start + maxUnavailable
		if end > len(nodes) {
			end = len(nodes)
		}
		batchRecords = append(batchRecords, batchRecord{
			Index: len(batchRecords),
			Nodes: append([]string(nil), nodes[start:end]...),
			State: BatchPending,
		})
	}

	sequence := g.nextPlanID
	planID := g.newPlanID()
	plan := &planRecord{
		ID:                 planID,
		Sequence:           sequence,
		Pool:               pool,
		FromVersion:        p.Version,
		TargetVersion:      targetCanonical,
		ControlPlaneAtPlan: g.controlPlane,
		MaxUnavailable:     maxUnavailable,
		MaxSkew:            effectiveSkew,
		CurrentBatch:       -1,
		TotalBatches:       len(batchRecords),
		State:              PlanPlanned,
		Batches:            batchRecords,
		NodeVersions:       nodeVersions,
		StartNodeVersions:  startVersions,
		Reported:           make(map[string]bool, len(nodes)),
	}
	g.plans[planID] = plan
	p.ActivePlan = planID
	p.SkewLimit = effectiveSkew

	return g.planStatus(plan), nil
}

// StartBatch starts the next pending batch of the plan.
func (g *NodePoolSkewGate) StartBatch(planID string) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	plan, ok := g.plans[planID]
	if !ok {
		return 0, ErrPlanNotFound
	}
	switch plan.State {
	case PlanPaused:
		return 0, ErrVerifyFailed
	case PlanCompleted, PlanRolledBack:
		return 0, ErrBatchNotRunning
	}

	next := 0
	if plan.State == PlanRunning {
		if plan.CurrentBatch < 0 || plan.CurrentBatch >= len(plan.Batches) {
			return 0, ErrBatchNotRunning
		}
		current := &plan.Batches[plan.CurrentBatch]
		if current.State == BatchRunning || current.State != BatchVerified {
			return 0, ErrBatchIncomplete
		}
		next = plan.CurrentBatch + 1
	} else if plan.State != PlanPlanned || plan.CurrentBatch != -1 {
		return 0, ErrBatchNotRunning
	}
	if next >= len(plan.Batches) {
		return 0, ErrBatchNotRunning
	}

	plan.Batches[next].State = BatchRunning
	plan.CurrentBatch = next
	plan.State = PlanRunning
	return next, nil
}

// ReportNode records the observed version of a node in the running batch.
func (g *NodePoolSkewGate) ReportNode(planID string, nodeID string, version string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	plan, ok := g.plans[planID]
	if !ok {
		return ErrPlanNotFound
	}
	if plan.State == PlanPaused {
		return ErrVerifyFailed
	}
	if plan.State != PlanRunning || plan.CurrentBatch < 0 || plan.CurrentBatch >= len(plan.Batches) {
		return ErrBatchNotRunning
	}
	batch := &plan.Batches[plan.CurrentBatch]
	if batch.State != BatchRunning {
		return ErrBatchNotRunning
	}

	node, ok := g.nodes[nodeID]
	if !ok {
		return ErrNodeUnknown
	}
	if node.Pool != plan.Pool || !containsNode(batch.Nodes, nodeID) {
		return ErrNodeNotInBatch
	}
	_, canonical, err := parseVersion(version)
	if err != nil {
		return err
	}

	node.Version = canonical
	node.Batch = plan.CurrentBatch
	plan.NodeVersions[nodeID] = canonical
	plan.Reported[nodeID] = true
	return nil
}

// Verify checks the running batch and advances or pauses the plan.
func (g *NodePoolSkewGate) Verify(planID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	plan, ok := g.plans[planID]
	if !ok {
		return ErrPlanNotFound
	}
	if plan.State == PlanPaused {
		return ErrVerifyFailed
	}
	if plan.State != PlanRunning || plan.CurrentBatch < 0 || plan.CurrentBatch >= len(plan.Batches) {
		return ErrBatchNotRunning
	}
	batch := &plan.Batches[plan.CurrentBatch]
	if batch.State != BatchRunning {
		return ErrBatchNotRunning
	}

	allAtTarget := true
	target, _, _ := parseVersion(plan.TargetVersion)
	for _, id := range batch.Nodes {
		version, _, err := parseVersion(plan.NodeVersions[id])
		if err != nil || !plan.Reported[id] || !versionsEqual(version, target) {
			allAtTarget = false
			break
		}
	}
	if !allAtTarget {
		batch.State = BatchFailed
		plan.State = PlanPaused
		return ErrVerifyFailed
	}

	batch.State = BatchVerified
	if plan.CurrentBatch == len(plan.Batches)-1 {
		plan.State = PlanCompleted
		p := g.pools[plan.Pool]
		p.Version = plan.TargetVersion
		p.ActivePlan = ""
	}
	return nil
}

// Rollback returns the pool and its nodes to the plan start version.
func (g *NodePoolSkewGate) Rollback(planID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	plan, ok := g.plans[planID]
	if !ok {
		return ErrPlanNotFound
	}
	if plan.State == PlanRolledBack {
		return ErrRollbackBeyondPlan
	}

	p := g.pools[plan.Pool]
	if p == nil {
		return ErrPlanNotFound
	}
	for _, other := range g.plans {
		if other.Pool == plan.Pool && other.Sequence > plan.Sequence {
			return ErrRollbackBeyondPlan
		}
	}
	if plan.CurrentBatch >= 0 && plan.CurrentBatch < len(plan.Batches) && plan.Batches[plan.CurrentBatch].State == BatchRunning {
		plan.Batches[plan.CurrentBatch].State = BatchFailed
	}
	for id, version := range plan.StartNodeVersions {
		plan.NodeVersions[id] = version
		if node := g.nodes[id]; node != nil && node.Pool == plan.Pool {
			node.Version = version
		}
	}
	p.Version = plan.FromVersion
	p.ActivePlan = ""
	plan.State = PlanRolledBack
	return nil
}

// Status reports the visible state of one plan.
func (g *NodePoolSkewGate) Status(planID string) (PlanStatus, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	plan, ok := g.plans[planID]
	if !ok {
		return PlanStatus{}, ErrPlanNotFound
	}
	return g.planStatus(plan), nil
}

type snapshotGate struct {
	Format       int            `json:"format"`
	ControlPlane string         `json:"controlPlane"`
	Pools        []snapshotPool `json:"pools"`
	Nodes        []snapshotNode `json:"nodes"`
	Plans        []snapshotPlan `json:"plans"`
	NextPlanID   int            `json:"nextPlanID"`
}

type snapshotPool struct {
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Nodes      []string `json:"nodes"`
	ActivePlan string   `json:"activePlan"`
	SkewLimit  int      `json:"skewLimit"`
}

type snapshotNode struct {
	ID      string `json:"id"`
	Pool    string `json:"pool"`
	Version string `json:"version"`
	Batch   int    `json:"batch"`
}

type snapshotPlan struct {
	ID                 string            `json:"id"`
	Sequence           int               `json:"sequence"`
	Pool               string            `json:"pool"`
	FromVersion        string            `json:"fromVersion"`
	TargetVersion      string            `json:"targetVersion"`
	ControlPlaneAtPlan string            `json:"controlPlaneAtPlan"`
	MaxUnavailable     int               `json:"maxUnavailable"`
	MaxSkew            int               `json:"maxSkew"`
	CurrentBatch       int               `json:"currentBatch"`
	TotalBatches       int               `json:"totalBatches"`
	State              string            `json:"state"`
	Batches            []snapshotBatch   `json:"batches"`
	NodeVersions       map[string]string `json:"nodeVersions"`
	StartNodeVersions  map[string]string `json:"startNodeVersions"`
	Reported           map[string]bool   `json:"reported"`
}

type snapshotBatch struct {
	Index int      `json:"index"`
	Nodes []string `json:"nodes"`
	State string   `json:"state"`
}

// Snapshot serialises pools, nodes, control plane version and plans.
func (g *NodePoolSkewGate) Snapshot() ([]byte, error) {
	g.mu.RLock()
	snap := snapshotGate{
		Format:       snapshotFormat,
		ControlPlane: g.controlPlane,
		NextPlanID:   g.nextPlanID,
	}

	poolNames := make([]string, 0, len(g.pools))
	for name := range g.pools {
		poolNames = append(poolNames, name)
	}
	sort.Strings(poolNames)
	for _, name := range poolNames {
		p := g.pools[name]
		snap.Pools = append(snap.Pools, snapshotPool{
			Name:       p.Name,
			Version:    p.Version,
			Nodes:      append([]string(nil), p.Nodes...),
			ActivePlan: p.ActivePlan,
			SkewLimit:  p.SkewLimit,
		})
	}

	nodeIDs := make([]string, 0, len(g.nodes))
	for id := range g.nodes {
		nodeIDs = append(nodeIDs, id)
	}
	sort.Strings(nodeIDs)
	for _, id := range nodeIDs {
		n := g.nodes[id]
		snap.Nodes = append(snap.Nodes, snapshotNode{ID: n.ID, Pool: n.Pool, Version: n.Version, Batch: n.Batch})
	}

	planIDs := make([]string, 0, len(g.plans))
	for id := range g.plans {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)
	for _, id := range planIDs {
		plan := g.plans[id]
		batches := make([]snapshotBatch, len(plan.Batches))
		for i, batch := range plan.Batches {
			batches[i] = snapshotBatch{Index: batch.Index, Nodes: append([]string(nil), batch.Nodes...), State: batch.State}
		}
		snap.Plans = append(snap.Plans, snapshotPlan{
			ID:                 plan.ID,
			Sequence:           plan.Sequence,
			Pool:               plan.Pool,
			FromVersion:        plan.FromVersion,
			TargetVersion:      plan.TargetVersion,
			ControlPlaneAtPlan: plan.ControlPlaneAtPlan,
			MaxUnavailable:     plan.MaxUnavailable,
			MaxSkew:            plan.MaxSkew,
			CurrentBatch:       plan.CurrentBatch,
			TotalBatches:       plan.TotalBatches,
			State:              plan.State,
			Batches:            batches,
			NodeVersions:       cloneStringMap(plan.NodeVersions),
			StartNodeVersions:  cloneStringMap(plan.StartNodeVersions),
			Reported:           cloneBoolMap(plan.Reported),
		})
	}
	g.mu.RUnlock()

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the gate state from a snapshot payload.
func (g *NodePoolSkewGate) Restore(data []byte) error {
	var snap snapshotGate
	if err := json.Unmarshal(data, &snap); err != nil || snap.Format != snapshotFormat {
		return ErrBadSnapshot
	}

	restored, err := g.validateSnapshot(&snap)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.controlPlane = restored.controlPlane
	g.pools = restored.pools
	g.nodes = restored.nodes
	g.plans = restored.plans
	g.nextPlanID = restored.nextPlanID
	g.mu.Unlock()
	return nil
}

type restoredState struct {
	controlPlane string
	pools        map[string]*poolRecord
	nodes        map[string]*nodeRecord
	plans        map[string]*planRecord
	nextPlanID   int
}

func (g *NodePoolSkewGate) validateSnapshot(snap *snapshotGate) (*restoredState, error) {
	state := &restoredState{
		pools:      make(map[string]*poolRecord, len(snap.Pools)),
		nodes:      make(map[string]*nodeRecord, len(snap.Nodes)),
		plans:      make(map[string]*planRecord, len(snap.Plans)),
		nextPlanID: snap.NextPlanID,
	}

	if snap.ControlPlane != "" {
		_, canonical, err := parseVersion(snap.ControlPlane)
		if err != nil {
			return nil, err
		}
		state.controlPlane = canonical
	}

	for _, stored := range snap.Pools {
		if strings.TrimSpace(stored.Name) == "" || len(stored.Nodes) == 0 || len(stored.Nodes) > g.cfg.MaxNodesPerPool {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.pools[stored.Name]; exists {
			return nil, ErrBadSnapshot
		}
		_, canonical, err := parseVersion(stored.Version)
		if err != nil || stored.SkewLimit < 0 || stored.SkewLimit > g.cfg.MaxSkew {
			return nil, ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(stored.Nodes))
		for _, id := range stored.Nodes {
			if strings.TrimSpace(id) == "" {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := seen[id]; duplicate {
				return nil, ErrBadSnapshot
			}
			seen[id] = struct{}{}
		}
		state.pools[stored.Name] = &poolRecord{
			Name:       stored.Name,
			Version:    canonical,
			Nodes:      append([]string(nil), stored.Nodes...),
			ActivePlan: stored.ActivePlan,
			SkewLimit:  stored.SkewLimit,
		}
	}

	for _, stored := range snap.Nodes {
		if strings.TrimSpace(stored.ID) == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.nodes[stored.ID]; exists {
			return nil, ErrBadSnapshot
		}
		pool := state.pools[stored.Pool]
		if pool == nil || !containsNode(pool.Nodes, stored.ID) {
			return nil, ErrBadSnapshot
		}
		_, canonical, err := parseVersion(stored.Version)
		if err != nil {
			return nil, err
		}
		state.nodes[stored.ID] = &nodeRecord{ID: stored.ID, Pool: stored.Pool, Version: canonical, Batch: stored.Batch}
	}
	for _, pool := range state.pools {
		for _, id := range pool.Nodes {
			if state.nodes[id] == nil {
				return nil, ErrBadSnapshot
			}
		}
	}

	for _, stored := range snap.Plans {
		if stored.ID == "" || stored.Sequence <= 0 || stored.Pool == "" || state.plans[stored.ID] != nil {
			return nil, ErrBadSnapshot
		}
		pool := state.pools[stored.Pool]
		if pool == nil || stored.MaxUnavailable < 1 || stored.MaxSkew < 1 || stored.MaxSkew > g.cfg.MaxSkew {
			return nil, ErrBadSnapshot
		}
		from, _, err := parseVersion(stored.FromVersion)
		if err != nil {
			return nil, err
		}
		target, _, err := parseVersion(stored.TargetVersion)
		if err != nil {
			return nil, err
		}
		cpAtPlan := stored.ControlPlaneAtPlan
		if cpAtPlan != "" {
			if _, _, err := parseVersion(cpAtPlan); err != nil {
				return nil, err
			}
		}
		if !validPlanState(stored.State) || stored.TotalBatches < 1 || stored.TotalBatches != len(stored.Batches) || stored.TotalBatches > g.cfg.MaxBatches {
			return nil, ErrBadSnapshot
		}
		if stored.CurrentBatch < -1 || stored.CurrentBatch >= stored.TotalBatches {
			return nil, ErrBadSnapshot
		}

		batches := make([]batchRecord, len(stored.Batches))
		batchNodeIDs := make(map[string]bool)
		for i, batch := range stored.Batches {
			if batch.Index != i || len(batch.Nodes) == 0 || !validBatchState(batch.State) {
				return nil, ErrBadSnapshot
			}
			batches[i] = batchRecord{Index: batch.Index, Nodes: append([]string(nil), batch.Nodes...), State: batch.State}
			for _, id := range batch.Nodes {
				if batchNodeIDs[id] || state.nodes[id] == nil || state.nodes[id].Pool != stored.Pool {
					return nil, ErrBadSnapshot
				}
				batchNodeIDs[id] = true
			}
		}
		if !validPlanProgress(stored.State, stored.CurrentBatch, batches) {
			return nil, ErrBadSnapshot
		}

		nodeVersions := make(map[string]string, len(stored.NodeVersions))
		for id, version := range stored.NodeVersions {
			if state.nodes[id] == nil || state.nodes[id].Pool != stored.Pool {
				return nil, ErrBadSnapshot
			}
			_, canonical, err := parseVersion(version)
			if err != nil {
				return nil, err
			}
			nodeVersions[id] = canonical
		}
		startVersions := make(map[string]string, len(stored.StartNodeVersions))
		for id, version := range stored.StartNodeVersions {
			if state.nodes[id] == nil || state.nodes[id].Pool != stored.Pool {
				return nil, ErrBadSnapshot
			}
			_, canonical, err := parseVersion(version)
			if err != nil {
				return nil, err
			}
			startVersions[id] = canonical
		}
		for id := range batchNodeIDs {
			if _, ok := nodeVersions[id]; !ok {
				return nil, ErrBadSnapshot
			}
			if _, ok := startVersions[id]; !ok {
				return nil, ErrBadSnapshot
			}
		}
		reported := make(map[string]bool, len(stored.Reported))
		for id, value := range stored.Reported {
			if state.nodes[id] == nil || state.nodes[id].Pool != stored.Pool {
				return nil, ErrBadSnapshot
			}
			reported[id] = value
		}

		state.plans[stored.ID] = &planRecord{
			ID:                 stored.ID,
			Sequence:           stored.Sequence,
			Pool:               stored.Pool,
			FromVersion:        formatVersion(from),
			TargetVersion:      formatVersion(target),
			ControlPlaneAtPlan: cpAtPlan,
			MaxUnavailable:     stored.MaxUnavailable,
			MaxSkew:            stored.MaxSkew,
			CurrentBatch:       stored.CurrentBatch,
			TotalBatches:       stored.TotalBatches,
			State:              stored.State,
			Batches:            batches,
			NodeVersions:       nodeVersions,
			StartNodeVersions:  startVersions,
			Reported:           reported,
		}
	}

	for _, pool := range state.pools {
		if pool.ActivePlan == "" {
			continue
		}
		plan := state.plans[pool.ActivePlan]
		if plan == nil || plan.Pool != pool.Name || !planIsActive(plan.State) {
			return nil, ErrBadSnapshot
		}
	}
	activeByPool := make(map[string]bool)
	for _, plan := range state.plans {
		if !planIsActive(plan.State) {
			continue
		}
		if activeByPool[plan.Pool] || state.pools[plan.Pool].ActivePlan != plan.ID {
			return nil, ErrBadSnapshot
		}
		activeByPool[plan.Pool] = true
	}

	if state.nextPlanID <= 0 {
		state.nextPlanID = 1
	}
	for id := range state.plans {
		var number int
		if _, err := fmt.Sscanf(id, "plan-%d", &number); err == nil && number >= state.nextPlanID {
			state.nextPlanID = number + 1
		}
	}
	return state, nil
}

func (g *NodePoolSkewGate) newPlanID() string {
	for {
		id := fmt.Sprintf("plan-%d", g.nextPlanID)
		g.nextPlanID++
		if _, exists := g.plans[id]; !exists {
			return id
		}
	}
}

func (g *NodePoolSkewGate) planStatus(plan *planRecord) PlanStatus {
	batches := make([]Batch, len(plan.Batches))
	for i, batch := range plan.Batches {
		batches[i] = Batch{
			Index: batch.Index,
			Nodes: append([]string(nil), batch.Nodes...),
			State: batch.State,
		}
	}
	return PlanStatus{
		ID:            plan.ID,
		Pool:          plan.Pool,
		FromVersion:   plan.FromVersion,
		TargetVersion: plan.TargetVersion,
		ControlPlane:  g.controlPlane,
		CurrentBatch:  plan.CurrentBatch,
		TotalBatches:  plan.TotalBatches,
		State:         plan.State,
		Batches:       batches,
		NodeVersions:  cloneStringMap(plan.NodeVersions),
	}
}

func parseVersion(raw string) (Version, string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return Version{}, "", ErrInvalidVersion
	}
	values := [3]int{}
	for i, part := range parts {
		if part == "" {
			return Version{}, "", ErrInvalidVersion
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return Version{}, "", ErrInvalidVersion
			}
		}
		value, err := strconv.Atoi(part)
		if err != nil {
			return Version{}, "", ErrInvalidVersion
		}
		values[i] = value
	}
	version := Version{Major: values[0], Minor: values[1], Patch: values[2]}
	return version, formatVersion(version), nil
}

func formatVersion(version Version) string {
	return fmt.Sprintf("%d.%d.%d", version.Major, version.Minor, version.Patch)
}

func compareVersions(a, b Version) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	return 0
}

func versionsEqual(a, b Version) bool {
	return a == b
}

func minorSkew(a, b Version) int {
	diff := a.Minor - b.Minor
	if diff < 0 {
		return -diff
	}
	return diff
}

func containsNode(nodes []string, target string) bool {
	for _, id := range nodes {
		if id == target {
			return true
		}
	}
	return false
}

func cloneStringMap(source map[string]string) map[string]string {
	result := make(map[string]string, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func cloneBoolMap(source map[string]bool) map[string]bool {
	result := make(map[string]bool, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func validPlanState(state string) bool {
	switch state {
	case PlanPlanned, PlanRunning, PlanCompleted, PlanPaused, PlanRolledBack:
		return true
	default:
		return false
	}
}

func validBatchState(state string) bool {
	switch state {
	case BatchPending, BatchRunning, BatchVerified, BatchFailed:
		return true
	default:
		return false
	}
}

func planIsActive(state string) bool {
	return state == PlanPlanned || state == PlanRunning || state == PlanPaused
}

func validPlanProgress(state string, current int, batches []batchRecord) bool {
	if len(batches) == 0 {
		return false
	}
	if state == PlanPlanned {
		if current != -1 {
			return false
		}
		for _, batch := range batches {
			if batch.State != BatchPending {
				return false
			}
		}
		return true
	}
	if current < 0 || current >= len(batches) {
		return false
	}
	for i, batch := range batches {
		if i < current && batch.State != BatchVerified {
			return false
		}
		if i > current && batch.State != BatchPending {
			return false
		}
	}
	switch state {
	case PlanRunning:
		return batches[current].State == BatchRunning || batches[current].State == BatchVerified
	case PlanPaused:
		return batches[current].State == BatchFailed
	case PlanCompleted:
		return current == len(batches)-1 && batches[current].State == BatchVerified
	case PlanRolledBack:
		return validBatchState(batches[current].State)
	default:
		return false
	}
}
