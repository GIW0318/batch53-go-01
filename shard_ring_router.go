package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidNodeID         = errors.New("invalid node id")
	ErrNodeExists            = errors.New("node already joined")
	ErrNodeNotFound          = errors.New("node not found")
	ErrInvalidCapacity       = errors.New("invalid node capacity")
	ErrNodeLimit             = errors.New("node count limit reached")
	ErrVirtualNodeLimit      = errors.New("virtual node count limit reached")
	ErrVirtualNodesFixed     = errors.New("virtual node count is fixed at join")
	ErrNoPendingChange       = errors.New("no pending ring change")
	ErrPlanNotFound          = errors.New("migration plan not found")
	ErrInvalidBatch          = errors.New("invalid migration batch index")
	ErrMigrationIncomplete   = errors.New("migration batches still pending")
	ErrUnknownRingVersion    = errors.New("unknown ring version")
	ErrNoOwner               = errors.New("shard has no owner")
	ErrBadRingSnapshot       = errors.New("malformed ring snapshot")
	ErrRingVersionRegression = errors.New("restore would move ring version backwards")
	ErrPendingKeyLimit       = errors.New("pending migration limit reached")
)

// Node lifecycle states.
const (
	NodeStateWarming  = "warming"
	NodeStateActive   = "active"
	NodeStateDraining = "draining"
	NodeStateRemoved  = "removed"
)

// RingConfig carries the hard limits of the router.
type RingConfig struct {
	ShardCount          int
	VirtualNodesPerNode int
	MaxNodes            int
	MaxVirtualNodes     int
	BatchSize           int
	MaxPendingKeys      int
}

// Node is one member of the ring with a fixed number of virtual nodes.
type Node struct {
	ID           string
	Capacity     int
	VirtualNodes int
	State        string
}

// NodeLoadInfo reports the shard ownership of one node.
type NodeLoadInfo struct {
	NodeID   string
	Shards   int
	Capacity int
	State    string
}

// MigrationMove reassigns one shard from a node to another.
type MigrationMove struct {
	Shard int
	From  string
	To    string
}

// MigrationPlan groups the moves of one pending ring version into batches.
type MigrationPlan struct {
	ID      string
	Version int
	Moves   []MigrationMove
	Batches int
}

// MigrationBatch is the outcome of one executed batch.
type MigrationBatch struct {
	PlanID string
	Index  int
	Moves  []MigrationMove
	Done   bool
}

// RingStats reports the occupancy of the router.
type RingStats struct {
	RingVersion int
	Nodes       int
	Shards      int
	Migrations  int
	Migrated    int
}

type nodeRecord struct {
	ID           string
	Capacity     int
	VirtualNodes int
	State        string
}

type committedRing struct {
	version int
	owners  []string
}

type migrationPlanState struct {
	id           string
	version      int
	moves        []MigrationMove
	batches      int
	targetOwners []string
	completed    []bool
	migrated     int
}

// ShardRingRouter routes keys over a versioned consistent hash ring.
type ShardRingRouter struct {
	mu sync.RWMutex

	cfg       RingConfig
	nodes     map[string]*nodeRecord
	nodeOrder []string

	versions      map[int]*committedRing
	activeVersion int
	active        *committedRing

	dirty bool
	plan  *migrationPlanState

	planSeq        int
	lastMigrations int
	lastMigrated   int
}

type vnodePoint struct {
	hash uint64
	node string
	seq  int
}

// NewShardRingRouter builds an empty router.
func NewShardRingRouter(cfg RingConfig) *ShardRingRouter {
	return &ShardRingRouter{
		cfg:      cfg,
		nodes:    make(map[string]*nodeRecord),
		versions: make(map[int]*committedRing),
	}
}

// AddNode joins a node to the pending ring version and returns its virtual node count.
func (r *ShardRingRouter) AddNode(id string, capacity int) (int, error) {
	if isBlank(id) {
		return 0, ErrInvalidNodeID
	}
	if capacity < 1 {
		return 0, ErrInvalidCapacity
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.nodes[id]; ok {
		return 0, ErrNodeExists
	}
	if r.cfg.MaxNodes <= 0 || len(r.nodes) >= r.cfg.MaxNodes {
		return 0, ErrNodeLimit
	}
	if r.cfg.VirtualNodesPerNode <= 0 || r.cfg.MaxVirtualNodes <= 0 ||
		r.cfg.VirtualNodesPerNode > r.cfg.MaxVirtualNodes {
		return 0, ErrVirtualNodeLimit
	}
	if r.plan != nil && r.planStartedLocked() {
		return 0, ErrMigrationIncomplete
	}
	if r.activeVersion > 0 && r.cfg.MaxPendingKeys > 0 {
		r.nodes[id] = &nodeRecord{
			ID:           id,
			Capacity:     capacity,
			VirtualNodes: r.cfg.VirtualNodesPerNode,
			State:        NodeStateWarming,
		}
		r.nodeOrder = append(r.nodeOrder, id)
		prospective, err := r.computePlanLocked()
		delete(r.nodes, id)
		r.nodeOrder = r.nodeOrder[:len(r.nodeOrder)-1]
		if err != nil {
			return 0, err
		}
		if len(prospective.moves) > r.cfg.MaxPendingKeys {
			return 0, ErrPendingKeyLimit
		}
	}
	if r.plan != nil {
		r.plan = nil
	}

	r.nodes[id] = &nodeRecord{
		ID:           id,
		Capacity:     capacity,
		VirtualNodes: r.cfg.VirtualNodesPerNode,
		State:        NodeStateWarming,
	}
	r.nodeOrder = append(r.nodeOrder, id)
	r.dirty = true
	return r.cfg.VirtualNodesPerNode, nil
}

// RemoveNode marks a node as draining in the pending ring version.
func (r *ShardRingRouter) RemoveNode(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	node, ok := r.nodes[id]
	if !ok {
		return ErrNodeNotFound
	}
	if node.State == NodeStateRemoved || node.State == NodeStateDraining {
		return nil
	}
	if r.plan != nil {
		if r.planStartedLocked() {
			return ErrMigrationIncomplete
		}
		r.plan = nil
	}

	node.State = NodeStateDraining
	r.dirty = true
	return nil
}

// Owner returns the active owner of a key.
func (r *ShardRingRouter) Owner(key string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.active == nil || r.activeVersion == 0 {
		return "", ErrNoOwner
	}
	return ownerInRing(r.cfg.ShardCount, r.active.owners, key)
}

// OwnerAt returns the owner of a key on a committed ring version.
func (r *ShardRingRouter) OwnerAt(key string, version int) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	ring, ok := r.versions[version]
	if !ok {
		return "", ErrUnknownRingVersion
	}
	return ownerInRing(r.cfg.ShardCount, ring.owners, key)
}

// RingVersion returns the active ring version.
func (r *ShardRingRouter) RingVersion() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.activeVersion
}

// PlanMigration computes the moves of the pending ring version.
func (r *ShardRingRouter) PlanMigration() (MigrationPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.activeVersion == 0 || !r.dirty {
		return MigrationPlan{}, ErrNoPendingChange
	}
	if r.plan != nil {
		return r.publicPlanLocked(), nil
	}

	plan, err := r.computePlanLocked()
	if err != nil {
		return MigrationPlan{}, err
	}
	if r.cfg.MaxPendingKeys > 0 && len(plan.moves) > r.cfg.MaxPendingKeys {
		return MigrationPlan{}, ErrPendingKeyLimit
	}
	r.planSeq++
	plan.id = "plan-" + strconv.Itoa(plan.version) + "-" + strconv.Itoa(r.planSeq)
	r.plan = plan
	r.lastMigrations = len(plan.moves)
	r.lastMigrated = 0
	return r.publicPlanLocked(), nil
}

// RunBatch executes one migration batch of a plan.
func (r *ShardRingRouter) RunBatch(planID string, batch int) (MigrationBatch, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.plan == nil || r.plan.id != planID {
		return MigrationBatch{}, ErrPlanNotFound
	}
	if batch < 0 || batch >= r.plan.batches {
		return MigrationBatch{}, ErrInvalidBatch
	}

	moves := batchMoves(r.plan, batch)
	if !r.plan.completed[batch] {
		r.plan.completed[batch] = true
		r.plan.migrated += len(moves)
		r.lastMigrated = r.plan.migrated
	}

	return MigrationBatch{
		PlanID: planID,
		Index:  batch,
		Moves:  cloneMoves(moves),
		Done:   r.planCompleteLocked(),
	}, nil
}

// CommitRing activates the pending ring version once every batch is done.
func (r *ShardRingRouter) CommitRing() (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.activeVersion == 0 {
		if !r.hasReadyNodeLocked() {
			return 0, ErrNoOwner
		}
		owners, err := r.initialOwnersLocked()
		if err != nil {
			return 0, err
		}
		r.activeVersion = 1
		r.active = &committedRing{version: 1, owners: owners}
		r.versions[1] = r.active
		for _, node := range r.nodes {
			switch node.State {
			case NodeStateWarming:
				node.State = NodeStateActive
			case NodeStateDraining:
				node.State = NodeStateRemoved
			}
		}
		r.dirty = false
		r.plan = nil
		r.lastMigrations = 0
		r.lastMigrated = 0
		return r.activeVersion, nil
	}

	if !r.dirty {
		return 0, ErrNoPendingChange
	}
	if r.plan == nil {
		plan, err := r.computePlanLocked()
		if err != nil {
			return 0, err
		}
		if len(plan.moves) > 0 {
			return 0, ErrMigrationIncomplete
		}
		r.plan = plan
	}
	if !r.planCompleteLocked() {
		return 0, ErrMigrationIncomplete
	}

	version := r.activeVersion + 1
	owners := cloneStrings(r.plan.targetOwners)
	if len(owners) != r.cfg.ShardCount {
		return 0, ErrNoOwner
	}
	for _, owner := range owners {
		if owner == "" || r.nodes[owner] == nil {
			return 0, ErrNoOwner
		}
	}

	r.activeVersion = version
	r.active = &committedRing{version: version, owners: owners}
	r.versions[version] = r.active
	for _, node := range r.nodes {
		switch node.State {
		case NodeStateWarming:
			node.State = NodeStateActive
		case NodeStateDraining:
			node.State = NodeStateRemoved
		}
	}

	r.lastMigrations = len(r.plan.moves)
	r.lastMigrated = r.plan.migrated
	r.dirty = false
	r.plan = nil
	return version, nil
}

// NodeLoad reports the shard ownership of one node.
func (r *ShardRingRouter) NodeLoad(nodeID string) (NodeLoadInfo, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	node, ok := r.nodes[nodeID]
	if !ok {
		return NodeLoadInfo{}, false
	}
	shards := 0
	if r.active != nil {
		for _, owner := range r.active.owners {
			if owner == nodeID {
				shards++
			}
		}
	}
	return NodeLoadInfo{
		NodeID:   node.ID,
		Shards:   shards,
		Capacity: node.Capacity,
		State:    node.State,
	}, true
}

// Nodes lists every node known to the router.
func (r *ShardRingRouter) Nodes() []Node {
	r.mu.RLock()
	defer r.mu.RUnlock()

	nodes := make([]Node, 0, len(r.nodeOrder))
	for _, id := range r.nodeOrder {
		node, ok := r.nodes[id]
		if !ok {
			continue
		}
		nodes = append(nodes, Node{
			ID:           node.ID,
			Capacity:     node.Capacity,
			VirtualNodes: node.VirtualNodes,
			State:        node.State,
		})
	}
	return nodes
}

// SetCapacity updates the shard capacity of an existing node.
func (r *ShardRingRouter) SetCapacity(nodeID string, capacity int) error {
	if capacity < 1 {
		return ErrInvalidCapacity
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	node, ok := r.nodes[nodeID]
	if !ok {
		return ErrNodeNotFound
	}
	if r.plan != nil {
		if r.planStartedLocked() {
			return ErrMigrationIncomplete
		}
		r.plan = nil
	}
	node.Capacity = capacity
	return nil
}

// SetVirtualNodes rejects any change after the node joined.
func (r *ShardRingRouter) SetVirtualNodes(nodeID string, count int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.nodes[nodeID]; !ok {
		return ErrNodeNotFound
	}
	return ErrVirtualNodesFixed
}

// Export serialises the ring and its migration progress for recovery.
func (r *ShardRingRouter) Export() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	snapshot := routerSnapshot{
		Magic:          snapshotMagic,
		Config:         r.cfg,
		ActiveVersion:  r.activeVersion,
		NodeOrder:      cloneStrings(r.nodeOrder),
		PlanSeq:        r.planSeq,
		LastMigrations: r.lastMigrations,
		LastMigrated:   r.lastMigrated,
	}
	for _, id := range r.nodeOrder {
		node, ok := r.nodes[id]
		if !ok {
			continue
		}
		snapshot.Nodes = append(snapshot.Nodes, snapshotNode{
			ID:           node.ID,
			Capacity:     node.Capacity,
			VirtualNodes: node.VirtualNodes,
			State:        node.State,
		})
	}

	versionNumbers := make([]int, 0, len(r.versions))
	for version := range r.versions {
		versionNumbers = append(versionNumbers, version)
	}
	sort.Ints(versionNumbers)
	for _, version := range versionNumbers {
		ring := r.versions[version]
		snapshot.Versions = append(snapshot.Versions, snapshotVersion{
			Version: version,
			Owners:  cloneStrings(ring.owners),
		})
	}

	if r.dirty || r.plan != nil {
		pending := &snapshotPending{
			Version: r.activeVersion + 1,
			Dirty:   r.dirty,
		}
		if r.plan != nil {
			pending.Plan = &snapshotPlan{
				ID:           r.plan.id,
				Version:      r.plan.version,
				Moves:        cloneMoves(r.plan.moves),
				Batches:      r.plan.batches,
				TargetOwners: cloneStrings(r.plan.targetOwners),
				Completed:    cloneBools(r.plan.completed),
				Migrated:     r.plan.migrated,
			}
		}
		snapshot.Pending = pending
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the router content with a previously exported payload.
func (r *ShardRingRouter) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadRingSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if snapshot.ActiveVersion < r.activeVersion {
		return ErrRingVersionRegression
	}

	nodes := make(map[string]*nodeRecord, len(snapshot.Nodes))
	for _, item := range snapshot.Nodes {
		nodes[item.ID] = &nodeRecord{
			ID:           item.ID,
			Capacity:     item.Capacity,
			VirtualNodes: item.VirtualNodes,
			State:        item.State,
		}
	}
	versions := make(map[int]*committedRing, len(snapshot.Versions))
	for _, item := range snapshot.Versions {
		versions[item.Version] = &committedRing{
			version: item.Version,
			owners:  cloneStrings(item.Owners),
		}
	}

	var plan *migrationPlanState
	if snapshot.Pending != nil && snapshot.Pending.Plan != nil {
		source := snapshot.Pending.Plan
		plan = &migrationPlanState{
			id:           source.ID,
			version:      source.Version,
			moves:        cloneMoves(source.Moves),
			batches:      source.Batches,
			targetOwners: cloneStrings(source.TargetOwners),
			completed:    cloneBools(source.Completed),
			migrated:     source.Migrated,
		}
	}

	r.cfg = snapshot.Config
	r.nodes = nodes
	r.nodeOrder = cloneStrings(snapshot.NodeOrder)
	r.versions = versions
	r.activeVersion = snapshot.ActiveVersion
	r.active = versions[snapshot.ActiveVersion]
	r.dirty = snapshot.Pending != nil && snapshot.Pending.Dirty
	r.plan = plan
	r.planSeq = snapshot.PlanSeq
	r.lastMigrations = snapshot.LastMigrations
	r.lastMigrated = snapshot.LastMigrated
	return nil
}

// Stats reports the occupancy of the router.
func (r *ShardRingRouter) Stats() RingStats {
	r.mu.RLock()
	defer r.mu.RUnlock()

	nodes := 0
	for _, node := range r.nodes {
		if node.State != NodeStateRemoved {
			nodes++
		}
	}
	shards := r.cfg.ShardCount
	if r.active != nil {
		shards = len(r.active.owners)
	}
	migrations := r.lastMigrations
	migrated := r.lastMigrated
	if r.plan != nil {
		migrations = len(r.plan.moves)
		migrated = r.plan.migrated
	}
	return RingStats{
		RingVersion: r.activeVersion,
		Nodes:       nodes,
		Shards:      shards,
		Migrations:  migrations,
		Migrated:    migrated,
	}
}

func (r *ShardRingRouter) initialOwnersLocked() ([]string, error) {
	if r.cfg.ShardCount <= 0 {
		return nil, ErrNoOwner
	}
	points, capacities := r.pointsLocked()
	if len(points) == 0 {
		return nil, ErrNoOwner
	}
	loads := make(map[string]int, len(capacities))
	owners := make([]string, r.cfg.ShardCount)
	for shard := range owners {
		owner, ok := pickAvailableOwner(points, shardHash(shard), loads, capacities)
		if !ok {
			return nil, ErrNoOwner
		}
		owners[shard] = owner
		loads[owner]++
	}
	return owners, nil
}

func (r *ShardRingRouter) computePlanLocked() (*migrationPlanState, error) {
	if r.active == nil || r.cfg.ShardCount <= 0 || len(r.active.owners) != r.cfg.ShardCount {
		return nil, ErrNoOwner
	}
	points, capacities := r.pointsLocked()
	if len(points) == 0 {
		return nil, ErrNoOwner
	}

	target := cloneStrings(r.active.owners)
	loads := make(map[string]int, len(capacities))
	for _, owner := range target {
		if owner != "" {
			loads[owner]++
		}
	}

	moves := make([]MigrationMove, 0)
	for shard, current := range target {
		currentNode := r.nodes[current]
		mustMove := current == "" || currentNode == nil ||
			currentNode.State == NodeStateDraining || currentNode.State == NodeStateRemoved
		if mustMove {
			destination, ok := pickAvailableOwner(points, shardHash(shard), loads, capacities)
			if !ok {
				return nil, ErrNoOwner
			}
			if current != "" {
				loads[current]--
			}
			loads[destination]++
			target[shard] = destination
			moves = append(moves, MigrationMove{Shard: shard, From: current, To: destination})
			continue
		}

		desired := firstRingOwner(points, shardHash(shard))
		if desired == "" || desired == current {
			continue
		}
		destination := r.nodes[desired]
		if destination == nil || destination.State != NodeStateWarming {
			continue
		}
		if loads[desired] >= destination.Capacity {
			continue
		}
		loads[current]--
		loads[desired]++
		target[shard] = desired
		moves = append(moves, MigrationMove{Shard: shard, From: current, To: desired})
	}

	batchSize := r.cfg.BatchSize
	if batchSize <= 0 {
		batchSize = len(moves)
		if batchSize == 0 {
			batchSize = 1
		}
	}
	batches := 0
	if len(moves) > 0 {
		batches = (len(moves) + batchSize - 1) / batchSize
	}
	return &migrationPlanState{
		version:      r.activeVersion + 1,
		moves:        moves,
		batches:      batches,
		targetOwners: target,
		completed:    make([]bool, batches),
	}, nil
}

func (r *ShardRingRouter) pointsLocked() ([]vnodePoint, map[string]int) {
	points := make([]vnodePoint, 0)
	capacities := make(map[string]int)
	for _, id := range r.nodeOrder {
		node, ok := r.nodes[id]
		if !ok || (node.State != NodeStateActive && node.State != NodeStateWarming) {
			continue
		}
		capacities[id] = node.Capacity
		for index := 0; index < node.VirtualNodes; index++ {
			points = append(points, vnodePoint{
				hash: hashString(id + "#" + strconv.Itoa(index)),
				node: id,
				seq:  index,
			})
		}
	}
	sort.Slice(points, func(i, j int) bool {
		if points[i].hash != points[j].hash {
			return points[i].hash < points[j].hash
		}
		if points[i].node != points[j].node {
			return points[i].node < points[j].node
		}
		return points[i].seq < points[j].seq
	})
	return points, capacities
}

func (r *ShardRingRouter) publicPlanLocked() MigrationPlan {
	if r.plan == nil {
		return MigrationPlan{}
	}
	return MigrationPlan{
		ID:      r.plan.id,
		Version: r.plan.version,
		Moves:   cloneMoves(r.plan.moves),
		Batches: r.plan.batches,
	}
}

func (r *ShardRingRouter) planStartedLocked() bool {
	if r.plan == nil {
		return false
	}
	if r.plan.migrated > 0 {
		return true
	}
	for _, done := range r.plan.completed {
		if done {
			return true
		}
	}
	return false
}

func (r *ShardRingRouter) planCompleteLocked() bool {
	if r.plan == nil {
		return false
	}
	for _, done := range r.plan.completed {
		if !done {
			return false
		}
	}
	return true
}

func (r *ShardRingRouter) hasReadyNodeLocked() bool {
	for _, node := range r.nodes {
		if node.State == NodeStateWarming || node.State == NodeStateActive {
			return true
		}
	}
	return false
}

func ownerInRing(shardCount int, owners []string, key string) (string, error) {
	if shardCount <= 0 || len(owners) != shardCount {
		return "", ErrNoOwner
	}
	shard := int(hashString(key) % uint64(shardCount))
	owner := owners[shard]
	if owner == "" {
		return "", ErrNoOwner
	}
	return owner, nil
}

func firstRingOwner(points []vnodePoint, hash uint64) string {
	if len(points) == 0 {
		return ""
	}
	index := sort.Search(len(points), func(i int) bool { return points[i].hash >= hash })
	if index == len(points) {
		index = 0
	}
	return points[index].node
}

func pickAvailableOwner(points []vnodePoint, hash uint64, loads, capacities map[string]int) (string, bool) {
	if len(points) == 0 {
		return "", false
	}
	start := sort.Search(len(points), func(i int) bool { return points[i].hash >= hash })
	if start == len(points) {
		start = 0
	}
	for offset := 0; offset < len(points); offset++ {
		point := points[(start+offset)%len(points)]
		capacity, ok := capacities[point.node]
		if !ok || loads[point.node] >= capacity {
			continue
		}
		return point.node, true
	}
	return "", false
}

func batchMoves(plan *migrationPlanState, batch int) []MigrationMove {
	batchSize := len(plan.moves)
	if plan.batches > 0 {
		batchSize = (len(plan.moves) + plan.batches - 1) / plan.batches
	}
	if batchSize <= 0 {
		return nil
	}
	start := batch * batchSize
	if start >= len(plan.moves) {
		return nil
	}
	end := start + batchSize
	if end > len(plan.moves) {
		end = len(plan.moves)
	}
	return plan.moves[start:end]
}

func shardHash(shard int) uint64 {
	return hashString("shard:" + strconv.Itoa(shard))
}

func hashString(value string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	hash := uint64(offset64)
	for i := 0; i < len(value); i++ {
		hash ^= uint64(value[i])
		hash *= prime64
	}
	hash ^= hash >> 30
	hash *= 0xbf58476d1ce4e5b9
	hash ^= hash >> 27
	hash *= 0x94d049bb133111eb
	hash ^= hash >> 31
	return hash
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func cloneMoves(values []MigrationMove) []MigrationMove {
	if values == nil {
		return nil
	}
	result := make([]MigrationMove, len(values))
	copy(result, values)
	return result
}

func cloneBools(values []bool) []bool {
	if values == nil {
		return nil
	}
	result := make([]bool, len(values))
	copy(result, values)
	return result
}

const snapshotMagic = "shard-ring-router-v1"

type routerSnapshot struct {
	Magic          string            `json:"magic"`
	Config         RingConfig        `json:"config"`
	ActiveVersion  int               `json:"active_version"`
	NodeOrder      []string          `json:"node_order"`
	Nodes          []snapshotNode    `json:"nodes"`
	Versions       []snapshotVersion `json:"versions"`
	Pending        *snapshotPending  `json:"pending,omitempty"`
	PlanSeq        int               `json:"plan_seq"`
	LastMigrations int               `json:"last_migrations"`
	LastMigrated   int               `json:"last_migrated"`
}

type snapshotNode struct {
	ID           string `json:"id"`
	Capacity     int    `json:"capacity"`
	VirtualNodes int    `json:"virtual_nodes"`
	State        string `json:"state"`
}

type snapshotVersion struct {
	Version int      `json:"version"`
	Owners  []string `json:"owners"`
}

type snapshotPending struct {
	Version int           `json:"version"`
	Dirty   bool          `json:"dirty"`
	Plan    *snapshotPlan `json:"plan,omitempty"`
}

type snapshotPlan struct {
	ID           string          `json:"id"`
	Version      int             `json:"version"`
	Moves        []MigrationMove `json:"moves"`
	Batches      int             `json:"batches"`
	TargetOwners []string        `json:"target_owners"`
	Completed    []bool          `json:"completed"`
	Migrated     int             `json:"migrated"`
}

func decodeSnapshot(data []byte) (*routerSnapshot, error) {
	var snapshot routerSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, err
	}
	if err := validateSnapshot(&snapshot); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func validateSnapshot(snapshot *routerSnapshot) error {
	if snapshot == nil || snapshot.Magic != snapshotMagic {
		return ErrBadRingSnapshot
	}
	if snapshot.Config.ShardCount <= 0 || snapshot.Config.VirtualNodesPerNode <= 0 ||
		snapshot.Config.MaxNodes <= 0 || snapshot.Config.MaxVirtualNodes <= 0 ||
		snapshot.Config.VirtualNodesPerNode > snapshot.Config.MaxVirtualNodes {
		return ErrBadRingSnapshot
	}
	if snapshot.ActiveVersion < 0 {
		return ErrBadRingSnapshot
	}

	nodes := make(map[string]snapshotNode, len(snapshot.Nodes))
	for _, node := range snapshot.Nodes {
		if isBlank(node.ID) || node.Capacity < 1 || node.VirtualNodes < 1 ||
			node.VirtualNodes != snapshot.Config.VirtualNodesPerNode || !validNodeState(node.State) {
			return ErrBadRingSnapshot
		}
		if _, exists := nodes[node.ID]; exists {
			return ErrBadRingSnapshot
		}
		nodes[node.ID] = node
	}
	if len(nodes) > snapshot.Config.MaxNodes {
		return ErrBadRingSnapshot
	}
	if len(snapshot.NodeOrder) != len(snapshot.Nodes) {
		return ErrBadRingSnapshot
	}
	ordered := make(map[string]bool, len(snapshot.NodeOrder))
	for _, id := range snapshot.NodeOrder {
		if _, ok := nodes[id]; !ok || ordered[id] {
			return ErrBadRingSnapshot
		}
		ordered[id] = true
	}

	versions := make(map[int]snapshotVersion, len(snapshot.Versions))
	for _, ring := range snapshot.Versions {
		if ring.Version < 1 || ring.Version > snapshot.ActiveVersion {
			return ErrBadRingSnapshot
		}
		if _, exists := versions[ring.Version]; exists || len(ring.Owners) != snapshot.Config.ShardCount {
			return ErrBadRingSnapshot
		}
		for _, owner := range ring.Owners {
			if _, ok := nodes[owner]; !ok {
				return ErrBadRingSnapshot
			}
		}
		versions[ring.Version] = ring
	}
	if snapshot.ActiveVersion > 0 {
		for version := 1; version <= snapshot.ActiveVersion; version++ {
			if _, ok := versions[version]; !ok {
				return ErrBadRingSnapshot
			}
		}
	} else if len(versions) != 0 {
		return ErrBadRingSnapshot
	}

	if snapshot.Pending != nil {
		if !snapshot.Pending.Dirty || snapshot.Pending.Version != snapshot.ActiveVersion+1 {
			return ErrBadRingSnapshot
		}
		if snapshot.Pending.Plan != nil {
			plan := snapshot.Pending.Plan
			if plan.ID == "" || plan.Version != snapshot.Pending.Version ||
				len(plan.TargetOwners) != snapshot.Config.ShardCount {
				return ErrBadRingSnapshot
			}
			for _, owner := range plan.TargetOwners {
				node, ok := nodes[owner]
				if !ok || (node.State != NodeStateActive && node.State != NodeStateWarming) {
					return ErrBadRingSnapshot
				}
			}
			batchSize := snapshot.Config.BatchSize
			if batchSize <= 0 {
				batchSize = len(plan.Moves)
				if batchSize == 0 {
					batchSize = 1
				}
			}
			expectedBatches := 0
			if len(plan.Moves) > 0 {
				expectedBatches = (len(plan.Moves) + batchSize - 1) / batchSize
			}
			if plan.Batches != expectedBatches || len(plan.Completed) != plan.Batches || plan.Migrated < 0 {
				return ErrBadRingSnapshot
			}
			seen := make(map[int]bool, len(plan.Moves))
			migrated := 0
			for index, move := range plan.Moves {
				if move.Shard < 0 || move.Shard >= snapshot.Config.ShardCount || seen[move.Shard] ||
					move.From == move.To || move.To != plan.TargetOwners[move.Shard] {
					return ErrBadRingSnapshot
				}
				seen[move.Shard] = true
				if plan.Completed[index/batchSize] {
					migrated++
				}
			}
			if migrated != plan.Migrated {
				return ErrBadRingSnapshot
			}
		}
	}
	return nil
}

func validNodeState(state string) bool {
	switch state {
	case NodeStateWarming, NodeStateActive, NodeStateDraining, NodeStateRemoved:
		return true
	default:
		return false
	}
}
