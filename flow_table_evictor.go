package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig    = errors.New("invalid flow table configuration")
	ErrInvalidKey       = errors.New("empty flow match key")
	ErrTooManyFields    = errors.New("too many flow match fields")
	ErrInvalidPriority  = errors.New("invalid flow priority")
	ErrInvalidTimeout   = errors.New("invalid flow timeout")
	ErrLowerPriority    = errors.New("lower priority flow rejected")
	ErrPriorityConflict = errors.New("equal priority flow conflict")
	ErrCapacity         = errors.New("flow table capacity reached")
	ErrFlowNotFound     = errors.New("flow entry not found")
	ErrFlowExpired      = errors.New("flow entry expired")
	ErrReorgLimit       = errors.New("pending reorganization limit reached")
	ErrInvalidState     = errors.New("invalid flow state")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Flow entry lifecycle states.
const (
	FlowInstalled    = "installed"
	FlowIdle         = "idle"
	FlowEvicted      = "evicted"
	FlowReorganizing = "reorganizing"
)

// Install outcomes reported in InstallResult.Reason.
const (
	InstallFresh    = "fresh"
	InstallReplaced = "replaced"
)

// FlowKey identifies one flow by the match fields supported by the switch.
type FlowKey struct {
	InPort int
	SrcIP  string
	DstIP  string
	Proto  int
	VNI    int
}

// FieldCount reports how many match fields are populated.
func (k FlowKey) FieldCount() int {
	return 0
}

// FlowConfig bounds one virtual switch flow table.
type FlowConfig struct {
	Capacity       int
	MaxMatchFields int
	MaxReorg       int
	MaxEvictions   int
	DefaultIdle    time.Duration
	DefaultHard    time.Duration
}

// FlowSpec is a request to install one flow.
type FlowSpec struct {
	Key         FlowKey
	Priority    int
	IdleTimeout time.Duration
	HardTimeout time.Duration
}

// FlowEntry is one installed flow and its counters.
type FlowEntry struct {
	ID               string
	Key              FlowKey
	Priority         int
	PolicyGeneration uint64
	State            string
	Hits             uint64
	InstalledAt      time.Time
	LastHit          time.Time
	IdleTimeout      time.Duration
	HardTimeout      time.Duration
}

// InstallResult reports how an install request was resolved.
type InstallResult struct {
	Entry      FlowEntry
	Replaced   bool
	ReplacedID string
	Reason     string
}

// FlowCapacity reports table occupancy and policy generation.
type FlowCapacity struct {
	Used             int
	Capacity         int
	Reorg            int
	PolicyGeneration uint64
}

// FlowStats reports flow counters and eviction totals.
type FlowStats struct {
	Installed int
	Idle      int
	Reorg     int
	Hits      uint64
	Evictions uint64
}

// FlowTableEvictor arbitrates flow installation and eviction on one switch.
type FlowTableEvictor struct {
	cfg FlowConfig
}

// NewFlowTableEvictor validates the table bounds and starts empty.
func NewFlowTableEvictor(cfg FlowConfig) (*FlowTableEvictor, error) {
	return &FlowTableEvictor{cfg: cfg}, nil
}

// SetNow injects the clock used by hits and timeout accounting.
func (f *FlowTableEvictor) SetNow(now time.Time) {
}

// Install adds or replaces the flow matching spec.Key.
func (f *FlowTableEvictor) Install(spec FlowSpec) (InstallResult, error) {
	return InstallResult{}, errNotImplemented
}

// Remove deletes the flow matching key.
func (f *FlowTableEvictor) Remove(key FlowKey) error {
	return errNotImplemented
}

// Flow returns one flow by match key.
func (f *FlowTableEvictor) Flow(key FlowKey) (FlowEntry, bool) {
	return FlowEntry{}, false
}

// Hit records one packet hit against the flow.
func (f *FlowTableEvictor) Hit(key FlowKey) (FlowEntry, error) {
	return FlowEntry{}, errNotImplemented
}

// SetTimeout overrides the idle and hard timeouts of one flow.
func (f *FlowTableEvictor) SetTimeout(key FlowKey, idle, hard time.Duration) error {
	return errNotImplemented
}

// AdvancePolicy moves the switch to the next policy generation.
func (f *FlowTableEvictor) AdvancePolicy() (uint64, error) {
	return 0, errNotImplemented
}

// Reorganize moves old generation flows onto the current policy.
func (f *FlowTableEvictor) Reorganize() (int, error) {
	return 0, errNotImplemented
}

// EvictExpired drops every flow whose idle or hard timeout has passed.
func (f *FlowTableEvictor) EvictExpired() ([]string, error) {
	return nil, errNotImplemented
}

// Capacity reports table occupancy and the current policy generation.
func (f *FlowTableEvictor) Capacity() FlowCapacity {
	return FlowCapacity{}
}

// Stats reports flow state counters.
func (f *FlowTableEvictor) Stats() FlowStats {
	return FlowStats{}
}

// Snapshot serialises flows, timeouts and the policy generation.
func (f *FlowTableEvictor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the flow table from a snapshot payload.
func (f *FlowTableEvictor) Restore(data []byte) error {
	return errNotImplemented
}
