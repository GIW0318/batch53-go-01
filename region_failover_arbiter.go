package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	// ErrInvalidRegion is returned when a region name is blank.
	ErrInvalidRegion = errors.New("invalid region")
	// ErrRegionExists is returned when a region is registered twice.
	ErrRegionExists = errors.New("region already registered")
	// ErrInvalidShard is returned when a shard description is not usable.
	ErrInvalidShard = errors.New("invalid shard")
	// ErrShardExists is returned when a shard is registered twice.
	ErrShardExists = errors.New("shard already registered")
	// ErrShardNotFound is returned when a shard is unknown.
	ErrShardNotFound = errors.New("shard not found")
	// ErrRegionShardLimit is returned when a region already holds its shard budget.
	ErrRegionShardLimit = errors.New("region shard limit reached")
	// ErrInvalidLag is returned when a replication lag is negative.
	ErrInvalidLag = errors.New("invalid replication lag")
	// ErrInvalidMode is returned when a failover mode is unknown.
	ErrInvalidMode = errors.New("invalid failover mode")
	// ErrInvalidTarget is returned when the target region cannot take the role.
	ErrInvalidTarget = errors.New("invalid failover target")
	// ErrLagTooHigh is returned when a planned switch exceeds the lag budget.
	ErrLagTooHigh = errors.New("replication lag above threshold")
	// ErrInvalidPhase is returned when the shard is not in the phase the call needs.
	ErrInvalidPhase = errors.New("invalid shard phase")
	// ErrReasonRequired is returned when a switch or rollback carries no reason.
	ErrReasonRequired = errors.New("reason required")
	// ErrTrafficBeforeRole is returned when traffic is moved before the role commit.
	ErrTrafficBeforeRole = errors.New("traffic switch before role commit")
	// ErrStaleToken is returned when a write carries a token below the current one.
	ErrStaleToken = errors.New("stale fencing token")
	// ErrSwitchLimit is returned when the retained switch records are exhausted.
	ErrSwitchLimit = errors.New("switch record limit reached")
	// ErrIsolatedLimit is returned when too many old primaries wait for isolation.
	ErrIsolatedLimit = errors.New("isolated primary limit reached")
	// ErrBadSnapshot is returned when a snapshot payload cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// LagMillis is a replication lag expressed in milliseconds.
type LagMillis int64

// Token is the monotonic fencing token carried by role changes and writes.
type Token uint64

// FailoverMode tells whether a switch may relax the replication lag budget.
type FailoverMode string

const (
	// ModePlanned keeps the replication lag inside the configured threshold.
	ModePlanned FailoverMode = "planned"
	// ModeForced may promote a lagging standby but never leaves two primaries.
	ModeForced FailoverMode = "forced"
)

// ShardPhase is the lifecycle phase of one shard role pair.
type ShardPhase string

const (
	// PhaseStable means the pair serves from the current primary.
	PhaseStable ShardPhase = "stable"
	// PhaseSwitching means a failover was requested and roles are frozen.
	PhaseSwitching ShardPhase = "switching"
	// PhasePromoted means the standby was activated and waits for traffic.
	PhasePromoted ShardPhase = "promoted"
	// PhaseIsolated means the old primary is fenced and cannot write.
	PhaseIsolated ShardPhase = "isolated"
	// PhaseRollingBack means roles are moving back to the previous stable pair.
	PhaseRollingBack ShardPhase = "rolling_back"
)

// FailoverConfig carries the hard limits of the arbiter.
type FailoverConfig struct {
	MaxLagMillis         int64
	MaxShardsPerRegion   int
	MaxSwitchRecords     int
	MaxIsolatedPrimaries int
}

// ShardSpec is the registered role pair of one shard.
type ShardSpec struct {
	Shard   string
	Primary string
	Standby string
}

// RoleState is the public view of one shard role pair.
type RoleState struct {
	Shard     string
	Primary   string
	Standby   string
	Phase     ShardPhase
	Token     uint64
	LagMillis int64
	TrafficTo string
	Isolated  []string
}

// Assessment reports whether a shard may be switched in the given mode.
type Assessment struct {
	Shard           string
	Mode            FailoverMode
	Switchable      bool
	LagMillis       int64
	ThresholdMillis int64
	Reason          string
}

// SwitchPlan is the outcome of a failover request.
type SwitchPlan struct {
	Shard     string
	Target    string
	Mode      FailoverMode
	Token     uint64
	Phase     ShardPhase
	Duplicate bool
}

// Stats reports arbiter wide counters.
type Stats struct {
	Regions  int
	Shards   int
	Switches int
	Isolated int
}

// RegionFailoverArbiter coordinates region level primary and standby roles.
type RegionFailoverArbiter struct {
	cfg FailoverConfig
}

// NewRegionFailoverArbiter builds an empty arbiter with the given limits.
func NewRegionFailoverArbiter(cfg FailoverConfig) *RegionFailoverArbiter {
	return &RegionFailoverArbiter{cfg: cfg}
}

// RegisterRegion records one region that may take a shard role.
func (a *RegionFailoverArbiter) RegisterRegion(region string) error {
	return errNotImplemented
}

// RegisterShard records the initial primary and standby of one shard.
func (a *RegionFailoverArbiter) RegisterShard(spec ShardSpec) error {
	return errNotImplemented
}

// ReportReplication records the current standby lag of one shard.
func (a *RegionFailoverArbiter) ReportReplication(shard string, lagMillis LagMillis) error {
	return errNotImplemented
}

// Assess reports whether a shard may be switched in the given mode.
func (a *RegionFailoverArbiter) Assess(shard string, mode FailoverMode) (Assessment, error) {
	return Assessment{}, errNotImplemented
}

// RequestFailover starts a planned or forced role switch for one shard.
func (a *RegionFailoverArbiter) RequestFailover(shard, target, reason string, mode FailoverMode) (SwitchPlan, error) {
	return SwitchPlan{}, errNotImplemented
}

// Promote activates the standby of a switching shard as the new primary.
func (a *RegionFailoverArbiter) Promote(shard string) (RoleState, error) {
	return RoleState{}, errNotImplemented
}

// IsolateOldPrimary fences the previous primary of a promoted shard.
func (a *RegionFailoverArbiter) IsolateOldPrimary(shard string) (RoleState, error) {
	return RoleState{}, errNotImplemented
}

// SwitchTraffic points client traffic at the committed primary.
func (a *RegionFailoverArbiter) SwitchTraffic(shard, target string) error {
	return errNotImplemented
}

// Rollback returns a shard to its previous stable role pair.
func (a *RegionFailoverArbiter) Rollback(shard, reason string) (RoleState, error) {
	return RoleState{}, errNotImplemented
}

// AcceptWrite checks that a write carries the current fencing token.
func (a *RegionFailoverArbiter) AcceptWrite(shard string, token Token) error {
	return errNotImplemented
}

// Role returns the current role state of a shard.
func (a *RegionFailoverArbiter) Role(shard string) (RoleState, bool) {
	return RoleState{}, false
}

// Stats reports arbiter wide counters.
func (a *RegionFailoverArbiter) Stats() Stats {
	return Stats{}
}

// Snapshot serialises regions, shards, roles, tokens and isolation state.
func (a *RegionFailoverArbiter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the arbiter state from a snapshot payload.
func (a *RegionFailoverArbiter) Restore(data []byte) error {
	return errNotImplemented
}
