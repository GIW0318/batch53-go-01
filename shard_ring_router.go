package task

import "errors"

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

// ShardRingRouter routes keys over a versioned consistent hash ring.
type ShardRingRouter struct {
	cfg RingConfig
}

// NewShardRingRouter builds an empty router.
func NewShardRingRouter(cfg RingConfig) *ShardRingRouter {
	return &ShardRingRouter{cfg: cfg}
}

// AddNode joins a node to the pending ring version and returns its virtual node count.
func (r *ShardRingRouter) AddNode(id string, capacity int) (int, error) {
	return 0, errNotImplemented
}

// RemoveNode marks a node as draining in the pending ring version.
func (r *ShardRingRouter) RemoveNode(id string) error {
	return errNotImplemented
}

// Owner returns the active owner of a key.
func (r *ShardRingRouter) Owner(key string) (string, error) {
	return "", errNotImplemented
}

// OwnerAt returns the owner of a key on a committed ring version.
func (r *ShardRingRouter) OwnerAt(key string, version int) (string, error) {
	return "", errNotImplemented
}

// RingVersion returns the active ring version.
func (r *ShardRingRouter) RingVersion() int {
	return 0
}

// PlanMigration computes the moves of the pending ring version.
func (r *ShardRingRouter) PlanMigration() (MigrationPlan, error) {
	return MigrationPlan{}, errNotImplemented
}

// RunBatch executes one migration batch of a plan.
func (r *ShardRingRouter) RunBatch(planID string, batch int) (MigrationBatch, error) {
	return MigrationBatch{}, errNotImplemented
}

// CommitRing activates the pending ring version once every batch is done.
func (r *ShardRingRouter) CommitRing() (int, error) {
	return 0, errNotImplemented
}

// NodeLoad reports the shard ownership of one node.
func (r *ShardRingRouter) NodeLoad(nodeID string) (NodeLoadInfo, bool) {
	return NodeLoadInfo{}, false
}

// Nodes lists every node known to the router.
func (r *ShardRingRouter) Nodes() []Node {
	return nil
}

// SetCapacity updates the shard capacity of an existing node.
func (r *ShardRingRouter) SetCapacity(nodeID string, capacity int) error {
	return errNotImplemented
}

// SetVirtualNodes rejects any change after the node joined.
func (r *ShardRingRouter) SetVirtualNodes(nodeID string, count int) error {
	return errNotImplemented
}

// Export serialises the ring and its migration progress for recovery.
func (r *ShardRingRouter) Export() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the router content with a previously exported payload.
func (r *ShardRingRouter) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports the occupancy of the router.
func (r *ShardRingRouter) Stats() RingStats {
	return RingStats{}
}
