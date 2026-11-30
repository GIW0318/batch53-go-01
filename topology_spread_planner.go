package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConstraint    = errors.New("invalid topology spread constraint")
	ErrConstraintLimit      = errors.New("constraint limit reached")
	ErrInvalidNode          = errors.New("invalid node")
	ErrNodeUnknown          = errors.New("node not observed")
	ErrNodeLimit            = errors.New("node limit reached")
	ErrPodLimit             = errors.New("pod limit reached")
	ErrDomainLimit          = errors.New("topology domain limit reached")
	ErrPodNodeMismatch      = errors.New("pod does not belong to the observed node")
	ErrDuplicatePod         = errors.New("duplicate pod in observation")
	ErrMissingTopologyKey   = errors.New("node misses a topology key")
	ErrUnschedulable        = errors.New("node violates a hard spread constraint")
	ErrNoConstraints        = errors.New("no spread constraint configured")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
	ErrSnapshotInconsistent = errors.New("snapshot counts do not match the pods")
)

// Allowed values of Constraint.WhenUnsatisfiable.
const (
	DoNotSchedule  = "DoNotSchedule"
	ScheduleAnyway = "ScheduleAnyway"
)

// Defaults applied when the planner configuration leaves a field unset.
const (
	DefaultMaxConstraints = 8
	DefaultMaxNodes       = 1000
	DefaultMaxPods        = 20000
	DefaultMaxDomains     = 64
)

// Constraint is one topology spread constraint.
type Constraint struct {
	Name              string
	TopologyKey       string
	Selector          map[string]string
	MaxSkew           int
	MinDomains        int
	WhenUnsatisfiable string
}

// NodeInfo is one observed node with its topology labels.
type NodeInfo struct {
	Name   string
	Labels map[string]string
}

// PodInfo is one observed pod and its owning node.
type PodInfo struct {
	Name   string
	Node   string
	Labels map[string]string
}

// Score is the placement score of one node.
type Score struct {
	Node    string
	Domain  string
	Skew    int
	Value   int
	Details []string
}

// PlannerConfig carries the hard limits of the planner.
type PlannerConfig struct {
	MaxConstraints int
	MaxNodes       int
	MaxPods        int
	MaxDomains     int
}

// TopologySpreadPlanner scores nodes against topology spread constraints.
type TopologySpreadPlanner struct {
	cfg PlannerConfig
}

// NewTopologySpreadPlanner builds an empty planner with the given limits.
func NewTopologySpreadPlanner(cfg PlannerConfig) *TopologySpreadPlanner {
	return &TopologySpreadPlanner{cfg: cfg}
}

// SetConstraints replaces the configured constraints.
func (p *TopologySpreadPlanner) SetConstraints(constraints []Constraint) error {
	return errNotImplemented
}

// Constraints lists the configured constraints.
func (p *TopologySpreadPlanner) Constraints() []Constraint {
	return nil
}

// Observe records one node and its pods.
func (p *TopologySpreadPlanner) Observe(node NodeInfo, pods []PodInfo) error {
	return errNotImplemented
}

// Nodes lists the observed node names in order.
func (p *TopologySpreadPlanner) Nodes() []string {
	return nil
}

// DomainCounts reports the per-domain matching pod counts of one constraint.
func (p *TopologySpreadPlanner) DomainCounts(constraint string) (map[string]int, error) {
	return nil, errNotImplemented
}

// Score evaluates placing the pod on the node.
func (p *TopologySpreadPlanner) Score(pod PodInfo, node string) (Score, error) {
	return Score{}, errNotImplemented
}

// Feasible reports whether the node satisfies every hard constraint.
func (p *TopologySpreadPlanner) Feasible(pod PodInfo, node string) (bool, error) {
	return false, errNotImplemented
}

// Explain reports the per-constraint calculation for one placement.
func (p *TopologySpreadPlanner) Explain(pod PodInfo, node string) ([]string, error) {
	return nil, errNotImplemented
}

// Rebalance orders the observed nodes by their placement skew.
func (p *TopologySpreadPlanner) Rebalance(pod PodInfo) ([]string, error) {
	return nil, errNotImplemented
}

// Snapshot serialises constraints, nodes, pods and domain counts.
func (p *TopologySpreadPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner state from a snapshot payload.
func (p *TopologySpreadPlanner) Restore(data []byte) error {
	return errNotImplemented
}
