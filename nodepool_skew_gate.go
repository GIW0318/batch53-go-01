package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// NodePoolSkewGate gates node pool upgrades by version skew and batches.
type NodePoolSkewGate struct {
	cfg GateConfig
}

// NewNodePoolSkewGate builds an empty gate with the given limits.
func NewNodePoolSkewGate(cfg GateConfig) *NodePoolSkewGate {
	return &NodePoolSkewGate{cfg: cfg}
}

// SetControlPlane records the control plane version.
func (g *NodePoolSkewGate) SetControlPlane(version string) error {
	return errNotImplemented
}

// ControlPlane returns the canonical control plane version.
func (g *NodePoolSkewGate) ControlPlane() string {
	return ""
}

// RegisterPool adds a node pool with its initial nodes.
func (g *NodePoolSkewGate) RegisterPool(spec PoolSpec) error {
	return errNotImplemented
}

// Pool reports the visible state of one node pool.
func (g *NodePoolSkewGate) Pool(name string) (PoolStatus, bool) {
	return PoolStatus{}, false
}

// RegisterNode adds one node to an existing pool.
func (g *NodePoolSkewGate) RegisterNode(pool string, nodeID string, version string) error {
	return errNotImplemented
}

// Plan builds a batched upgrade plan for the pool.
func (g *NodePoolSkewGate) Plan(pool string, targetVersion string, maxUnavailable int, maxSkew int) (PlanStatus, error) {
	return PlanStatus{}, errNotImplemented
}

// StartBatch starts the next pending batch of the plan.
func (g *NodePoolSkewGate) StartBatch(planID string) (int, error) {
	return 0, errNotImplemented
}

// ReportNode records the observed version of a node in the running batch.
func (g *NodePoolSkewGate) ReportNode(planID string, nodeID string, version string) error {
	return errNotImplemented
}

// Verify checks the running batch and advances or pauses the plan.
func (g *NodePoolSkewGate) Verify(planID string) error {
	return errNotImplemented
}

// Rollback returns the pool and its nodes to the plan start version.
func (g *NodePoolSkewGate) Rollback(planID string) error {
	return errNotImplemented
}

// Status reports the visible state of one plan.
func (g *NodePoolSkewGate) Status(planID string) (PlanStatus, error) {
	return PlanStatus{}, errNotImplemented
}

// Snapshot serialises pools, nodes, control plane version and plans.
func (g *NodePoolSkewGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the gate state from a snapshot payload.
func (g *NodePoolSkewGate) Restore(data []byte) error {
	return errNotImplemented
}
