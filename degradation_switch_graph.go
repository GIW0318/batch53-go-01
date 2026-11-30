package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSwitch       = errors.New("invalid degradation switch")
	ErrDuplicateSwitch     = errors.New("duplicate degradation switch")
	ErrUnknownSwitch       = errors.New("unknown degradation switch")
	ErrSwitchLimit         = errors.New("degradation switch limit reached")
	ErrDependencyCycle     = errors.New("dependency cycle rejected")
	ErrDependencyDepth     = errors.New("dependency depth limit reached")
	ErrNotOwner            = errors.New("switch is owned by another operator")
	ErrMutexConflict       = errors.New("mutex group already has a disabled switch")
	ErrUpstreamNotReady    = errors.New("upstream switch is not recovered and healthy")
	ErrRecoveryWaitTooLong = errors.New("recovery wait exceeds the limit")
	ErrInvalidRecovery     = errors.New("invalid recovery request")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Switch states.
const (
	SwitchEnabled  = "enabled"
	SwitchDisabled = "disabled"
)

// GraphConfig bounds the graph and the recovery waits. MaxDependencyDepth is
// the longest dependency chain measured in edges.
type GraphConfig struct {
	MaxSwitches        int
	MaxDependencyDepth int
	MaxRecoveryWait    time.Duration
}

// SwitchSpec is the registration description of a switch.
type SwitchSpec struct {
	ID         string
	Owner      string
	MutexGroup string
}

// Switch is one node of the degradation graph.
type Switch struct {
	ID         string
	Owner      string
	MutexGroup string
	State      string
	Version    int64
	Healthy    bool
}

// SwitchChange is one applied state transition.
type SwitchChange struct {
	SwitchID string
	From     string
	To       string
	Version  int64
	Reason   string
}

// RecoveryRequest is a scheduled recovery of one switch.
type RecoveryRequest struct {
	SwitchID string
	Due      time.Time
	Status   string
}

// GraphStats reports the switch graph counters.
type GraphStats struct {
	Switches          int
	Edges             int
	Disabled          int
	PendingRecoveries int
}

// DegradationSwitchGraph keeps switches, dependency edges and owners.
type DegradationSwitchGraph struct {
	cfg GraphConfig
}

// NewDegradationSwitchGraph builds an empty switch graph.
func NewDegradationSwitchGraph(cfg GraphConfig) *DegradationSwitchGraph {
	return &DegradationSwitchGraph{cfg: cfg}
}

// Register adds a switch in the enabled state.
func (g *DegradationSwitchGraph) Register(spec SwitchSpec) error {
	return errNotImplemented
}

// AddDependency declares that dependent relies on dependency.
func (g *DegradationSwitchGraph) AddDependency(dependent, dependency string) error {
	return errNotImplemented
}

// Disable turns a switch off and propagates to its dependents.
func (g *DegradationSwitchGraph) Disable(id, actor string) ([]SwitchChange, error) {
	return nil, errNotImplemented
}

// Enable turns a switch on after its upstreams are recovered and healthy.
func (g *DegradationSwitchGraph) Enable(id, actor string) ([]SwitchChange, error) {
	return nil, errNotImplemented
}

// RequestRecovery schedules an automatic recovery of a disabled switch.
func (g *DegradationSwitchGraph) RequestRecovery(id string, now, due time.Time) (RecoveryRequest, error) {
	return RecoveryRequest{}, errNotImplemented
}

// RecoverDue applies the recovery requests whose deadline has passed.
func (g *DegradationSwitchGraph) RecoverDue(now time.Time) ([]SwitchChange, error) {
	return nil, errNotImplemented
}

// StateOf returns one switch.
func (g *DegradationSwitchGraph) StateOf(id string) (Switch, error) {
	return Switch{}, errNotImplemented
}

// TransferOwnership hands a switch over to another operator.
func (g *DegradationSwitchGraph) TransferOwnership(id, newOwner string) error {
	return errNotImplemented
}

// SetHealth records the health signal of a switch.
func (g *DegradationSwitchGraph) SetHealth(id string, healthy bool) error {
	return errNotImplemented
}

// Stats returns the graph counters.
func (g *DegradationSwitchGraph) Stats() GraphStats {
	return GraphStats{}
}

// Snapshot serialises switches, edges and versions.
func (g *DegradationSwitchGraph) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the graph from a snapshot payload.
func (g *DegradationSwitchGraph) Restore(data []byte) error {
	return errNotImplemented
}
