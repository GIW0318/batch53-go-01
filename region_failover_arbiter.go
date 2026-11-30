package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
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

type shardState struct {
	spec    ShardSpec
	phase   ShardPhase
	token   Token
	lag     LagMillis
	traffic string

	isolated []string

	previousPrimary string
	previousStandby string

	plan    SwitchPlan
	hasPlan bool
}

// RegionFailoverArbiter coordinates region level primary and standby roles.
type RegionFailoverArbiter struct {
	mu sync.RWMutex

	cfg           FailoverConfig
	regions       map[string]struct{}
	regionShards  map[string]int
	shards        map[string]*shardState
	switchRecords int
}

// NewRegionFailoverArbiter builds an empty arbiter with the given limits.
func NewRegionFailoverArbiter(cfg FailoverConfig) *RegionFailoverArbiter {
	return &RegionFailoverArbiter{
		cfg:          cfg,
		regions:      make(map[string]struct{}),
		regionShards: make(map[string]int),
		shards:       make(map[string]*shardState),
	}
}

// RegisterRegion records one region that may take a shard role.
func (a *RegionFailoverArbiter) RegisterRegion(region string) error {
	region = strings.TrimSpace(region)
	if region == "" {
		return ErrInvalidRegion
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.regions[region]; ok {
		return ErrRegionExists
	}
	a.regions[region] = struct{}{}
	a.regionShards[region] = 0
	return nil
}

// RegisterShard records the initial primary and standby of one shard.
func (a *RegionFailoverArbiter) RegisterShard(spec ShardSpec) error {
	spec.Shard = strings.TrimSpace(spec.Shard)
	spec.Primary = strings.TrimSpace(spec.Primary)
	spec.Standby = strings.TrimSpace(spec.Standby)
	if spec.Shard == "" || spec.Primary == "" || spec.Standby == "" || spec.Primary == spec.Standby {
		return ErrInvalidShard
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.shards[spec.Shard]; ok {
		return ErrShardExists
	}
	if _, ok := a.regions[spec.Primary]; !ok {
		return ErrInvalidRegion
	}
	if _, ok := a.regions[spec.Standby]; !ok {
		return ErrInvalidRegion
	}

	if a.cfg.MaxShardsPerRegion > 0 {
		if a.regionShards[spec.Primary]+1 > a.cfg.MaxShardsPerRegion ||
			a.regionShards[spec.Standby]+1 > a.cfg.MaxShardsPerRegion {
			return ErrRegionShardLimit
		}
	}

	a.shards[spec.Shard] = &shardState{
		spec:    spec,
		phase:   PhaseStable,
		token:   1,
		traffic: spec.Primary,
	}
	a.regionShards[spec.Primary]++
	a.regionShards[spec.Standby]++
	return nil
}

// ReportReplication records the current standby lag of one shard.
func (a *RegionFailoverArbiter) ReportReplication(shard string, lagMillis LagMillis) error {
	shard = strings.TrimSpace(shard)

	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.shards[shard]
	if !ok {
		return ErrShardNotFound
	}
	if lagMillis < 0 {
		return ErrInvalidLag
	}
	st.lag = lagMillis
	return nil
}

// Assess reports whether a shard may be switched in the given mode.
func (a *RegionFailoverArbiter) Assess(shard string, mode FailoverMode) (Assessment, error) {
	shard = strings.TrimSpace(shard)

	a.mu.RLock()
	defer a.mu.RUnlock()

	st, ok := a.shards[shard]
	if !ok {
		return Assessment{}, ErrShardNotFound
	}
	if mode != ModePlanned && mode != ModeForced {
		return Assessment{}, ErrInvalidMode
	}

	result := Assessment{
		Shard:           shard,
		Mode:            mode,
		LagMillis:       int64(st.lag),
		ThresholdMillis: a.cfg.MaxLagMillis,
	}
	if mode == ModeForced || st.lag <= LagMillis(a.cfg.MaxLagMillis) {
		result.Switchable = true
		return result, nil
	}
	result.Reason = "replication lag exceeds the configured threshold"
	return result, nil
}

// RequestFailover starts a planned or forced role switch for one shard.
func (a *RegionFailoverArbiter) RequestFailover(shard, target, reason string, mode FailoverMode) (SwitchPlan, error) {
	shard = strings.TrimSpace(shard)
	target = strings.TrimSpace(target)

	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.shards[shard]
	if !ok {
		return SwitchPlan{}, ErrShardNotFound
	}
	if mode != ModePlanned && mode != ModeForced {
		return SwitchPlan{}, ErrInvalidMode
	}

	if isActivePhase(st.phase) && st.hasPlan {
		plan := st.plan
		plan.Duplicate = true
		return plan, nil
	}
	if strings.TrimSpace(reason) == "" {
		return SwitchPlan{}, ErrReasonRequired
	}
	if target != st.spec.Standby {
		return SwitchPlan{}, ErrInvalidTarget
	}
	if mode == ModePlanned && st.lag > LagMillis(a.cfg.MaxLagMillis) {
		return SwitchPlan{}, ErrLagTooHigh
	}
	if reachesLimit(a.switchRecords, a.cfg.MaxSwitchRecords) {
		return SwitchPlan{}, ErrSwitchLimit
	}
	if wouldExceed(a.isolationPressureLocked(), a.cfg.MaxIsolatedPrimaries) {
		return SwitchPlan{}, ErrIsolatedLimit
	}

	st.previousPrimary = st.spec.Primary
	st.previousStandby = st.spec.Standby
	st.bumpToken()
	st.phase = PhaseSwitching
	st.plan = SwitchPlan{
		Shard:  shard,
		Target: target,
		Mode:   mode,
		Token:  uint64(st.token),
		Phase:  PhaseSwitching,
	}
	st.hasPlan = true
	a.switchRecords++
	return st.plan, nil
}

// Promote activates the standby of a switching shard as the new primary.
func (a *RegionFailoverArbiter) Promote(shard string) (RoleState, error) {
	shard = strings.TrimSpace(shard)

	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.shards[shard]
	if !ok {
		return RoleState{}, ErrShardNotFound
	}
	if st.phase != PhaseSwitching {
		return RoleState{}, ErrInvalidPhase
	}

	st.spec.Primary, st.spec.Standby = st.spec.Standby, st.spec.Primary
	st.phase = PhasePromoted
	st.bumpToken()
	st.traffic = ""
	return a.roleStateLocked(st), nil
}

// IsolateOldPrimary fences the previous primary of a promoted shard.
func (a *RegionFailoverArbiter) IsolateOldPrimary(shard string) (RoleState, error) {
	shard = strings.TrimSpace(shard)

	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.shards[shard]
	if !ok {
		return RoleState{}, ErrShardNotFound
	}
	if st.phase != PhasePromoted {
		return RoleState{}, ErrInvalidPhase
	}

	oldPrimary := st.spec.Standby
	if !contains(st.isolated, oldPrimary) {
		if reachesLimit(a.isolatedCountLocked(), a.cfg.MaxIsolatedPrimaries) {
			return RoleState{}, ErrIsolatedLimit
		}
		st.isolated = append(st.isolated, oldPrimary)
	}
	st.phase = PhaseIsolated
	return a.roleStateLocked(st), nil
}

// SwitchTraffic points client traffic at the committed primary.
func (a *RegionFailoverArbiter) SwitchTraffic(shard, target string) error {
	shard = strings.TrimSpace(shard)
	target = strings.TrimSpace(target)

	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.shards[shard]
	if !ok {
		return ErrShardNotFound
	}
	if st.phase == PhaseSwitching || st.phase == PhaseRollingBack {
		return ErrTrafficBeforeRole
	}
	if st.phase != PhaseStable && st.phase != PhasePromoted && st.phase != PhaseIsolated {
		return ErrInvalidPhase
	}
	if target != st.spec.Primary {
		return ErrInvalidTarget
	}
	st.traffic = target
	return nil
}

// Rollback returns a shard to its previous stable role pair.
func (a *RegionFailoverArbiter) Rollback(shard, reason string) (RoleState, error) {
	shard = strings.TrimSpace(shard)

	a.mu.Lock()
	defer a.mu.Unlock()

	st, ok := a.shards[shard]
	if !ok {
		return RoleState{}, ErrShardNotFound
	}
	if strings.TrimSpace(reason) == "" {
		return RoleState{}, ErrReasonRequired
	}
	if !isActivePhase(st.phase) || st.previousPrimary == "" || st.previousStandby == "" {
		return RoleState{}, ErrInvalidPhase
	}

	st.spec.Primary = st.previousPrimary
	st.spec.Standby = st.previousStandby
	st.phase = PhaseStable
	st.traffic = ""
	st.isolated = nil
	st.previousPrimary = ""
	st.previousStandby = ""
	st.plan = SwitchPlan{}
	st.hasPlan = false
	st.bumpToken()
	return a.roleStateLocked(st), nil
}

// AcceptWrite checks that a write carries the current fencing token.
func (a *RegionFailoverArbiter) AcceptWrite(shard string, token Token) error {
	shard = strings.TrimSpace(shard)

	a.mu.RLock()
	defer a.mu.RUnlock()

	st, ok := a.shards[shard]
	if !ok {
		return ErrShardNotFound
	}
	if token < st.token {
		return ErrStaleToken
	}
	return nil
}

// Role returns the current role state of a shard.
func (a *RegionFailoverArbiter) Role(shard string) (RoleState, bool) {
	shard = strings.TrimSpace(shard)

	a.mu.RLock()
	defer a.mu.RUnlock()

	st, ok := a.shards[shard]
	if !ok {
		return RoleState{}, false
	}
	return a.roleStateLocked(st), true
}

// Stats reports arbiter wide counters.
func (a *RegionFailoverArbiter) Stats() Stats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	return Stats{
		Regions:  len(a.regions),
		Shards:   len(a.shards),
		Switches: a.switchRecords,
		Isolated: a.isolatedCountLocked(),
	}
}

const snapshotVersion = 1

type snapshotShard struct {
	Shard           string      `json:"shard"`
	Primary         string      `json:"primary"`
	Standby         string      `json:"standby"`
	Phase           ShardPhase  `json:"phase"`
	Token           Token       `json:"token"`
	LagMillis       LagMillis   `json:"lag_millis"`
	TrafficTo       string      `json:"traffic_to,omitempty"`
	Isolated        []string    `json:"isolated,omitempty"`
	PreviousPrimary string      `json:"previous_primary,omitempty"`
	PreviousStandby string      `json:"previous_standby,omitempty"`
	Plan            *SwitchPlan `json:"plan,omitempty"`
}

type snapshotPayload struct {
	Version       int             `json:"version"`
	Config        FailoverConfig  `json:"config"`
	Regions       []string        `json:"regions"`
	Shards        []snapshotShard `json:"shards"`
	SwitchRecords int             `json:"switch_records"`
}

// Snapshot serialises regions, shards, roles, tokens and isolation state.
func (a *RegionFailoverArbiter) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{
		Version:       snapshotVersion,
		Config:        a.cfg,
		SwitchRecords: a.switchRecords,
	}

	regions := make([]string, 0, len(a.regions))
	for region := range a.regions {
		regions = append(regions, region)
	}
	sort.Strings(regions)
	payload.Regions = regions

	names := make([]string, 0, len(a.shards))
	for shard := range a.shards {
		names = append(names, shard)
	}
	sort.Strings(names)
	payload.Shards = make([]snapshotShard, 0, len(names))
	for _, shard := range names {
		st := a.shards[shard]
		entry := snapshotShard{
			Shard:           st.spec.Shard,
			Primary:         st.spec.Primary,
			Standby:         st.spec.Standby,
			Phase:           st.phase,
			Token:           st.token,
			LagMillis:       st.lag,
			TrafficTo:       st.traffic,
			Isolated:        append([]string(nil), st.isolated...),
			PreviousPrimary: st.previousPrimary,
			PreviousStandby: st.previousStandby,
		}
		if st.hasPlan {
			plan := st.plan
			entry.Plan = &plan
		}
		payload.Shards = append(payload.Shards, entry)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the arbiter state from a snapshot payload.
func (a *RegionFailoverArbiter) Restore(data []byte) error {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}

	restored, err := stateFromSnapshot(payload)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	// A restore may replace an older image, but a fencing token already issued by
	// this process must never be reused by the restored shard.
	for shard, st := range restored.shards {
		current, ok := a.shards[shard]
		if !ok || current.token <= st.token {
			continue
		}
		st.token = current.token
		if st.hasPlan && st.plan.Token < uint64(st.token) {
			st.plan.Token = uint64(st.token)
		}
	}

	a.cfg = restored.cfg
	a.regions = restored.regions
	a.regionShards = restored.regionShards
	a.shards = restored.shards
	a.switchRecords = restored.switchRecords
	return nil
}

func stateFromSnapshot(payload snapshotPayload) (*RegionFailoverArbiter, error) {
	if payload.Version != snapshotVersion || payload.SwitchRecords < 0 {
		return nil, ErrBadSnapshot
	}

	restored := NewRegionFailoverArbiter(payload.Config)

	for _, rawRegion := range payload.Regions {
		region := strings.TrimSpace(rawRegion)
		if region == "" {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.regions[region]; ok {
			return nil, ErrBadSnapshot
		}
		restored.regions[region] = struct{}{}
		restored.regionShards[region] = 0
	}

	activePlans := 0
	for _, entry := range payload.Shards {
		shard := strings.TrimSpace(entry.Shard)
		primary := strings.TrimSpace(entry.Primary)
		standby := strings.TrimSpace(entry.Standby)
		if shard == "" || primary == "" || standby == "" || primary == standby {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.shards[shard]; ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.regions[primary]; !ok {
			return nil, ErrBadSnapshot
		}
		if _, ok := restored.regions[standby]; !ok {
			return nil, ErrBadSnapshot
		}
		if entry.Token == 0 || entry.LagMillis < 0 || !validPhase(entry.Phase) {
			return nil, ErrBadSnapshot
		}

		traffic := strings.TrimSpace(entry.TrafficTo)
		if traffic != "" && traffic != primary {
			return nil, ErrBadSnapshot
		}

		isolated := make([]string, 0, len(entry.Isolated))
		for _, rawRole := range entry.Isolated {
			role := strings.TrimSpace(rawRole)
			if role == primary {
				return nil, ErrBadSnapshot
			}
			if _, ok := restored.regions[role]; !ok || contains(isolated, role) {
				return nil, ErrBadSnapshot
			}
			isolated = append(isolated, role)
		}

		previousPrimary := strings.TrimSpace(entry.PreviousPrimary)
		previousStandby := strings.TrimSpace(entry.PreviousStandby)
		switch entry.Phase {
		case PhaseStable:
			if previousPrimary != "" || previousStandby != "" {
				if previousPrimary == "" || previousStandby == "" || previousPrimary == previousStandby {
					return nil, ErrBadSnapshot
				}
			}
		case PhaseSwitching:
			if previousPrimary != primary || previousStandby != standby || previousPrimary == previousStandby {
				return nil, ErrBadSnapshot
			}
		case PhasePromoted, PhaseIsolated:
			if previousPrimary != standby || previousStandby != primary || previousPrimary == previousStandby {
				return nil, ErrBadSnapshot
			}
		case PhaseRollingBack:
			if previousPrimary == "" || previousStandby == "" || previousPrimary == previousStandby {
				return nil, ErrBadSnapshot
			}
		}
		if entry.Phase == PhaseIsolated && !contains(isolated, previousPrimary) {
			return nil, ErrBadSnapshot
		}

		st := &shardState{
			spec: ShardSpec{
				Shard:   shard,
				Primary: primary,
				Standby: standby,
			},
			phase:           entry.Phase,
			token:           entry.Token,
			lag:             entry.LagMillis,
			traffic:         traffic,
			isolated:        isolated,
			previousPrimary: previousPrimary,
			previousStandby: previousStandby,
		}

		if entry.Plan != nil {
			plan := *entry.Plan
			plan.Shard = strings.TrimSpace(plan.Shard)
			plan.Target = strings.TrimSpace(plan.Target)
			if plan.Shard != shard || plan.Token == 0 || plan.Token > uint64(entry.Token) ||
				(plan.Mode != ModePlanned && plan.Mode != ModeForced) || plan.Duplicate {
				return nil, ErrBadSnapshot
			}
			if entry.Phase == PhaseSwitching && plan.Target != standby {
				return nil, ErrBadSnapshot
			}
			if (entry.Phase == PhasePromoted || entry.Phase == PhaseIsolated) && plan.Target != primary {
				return nil, ErrBadSnapshot
			}
			st.plan = plan
			st.hasPlan = true
			activePlans++
		} else if isActivePhase(entry.Phase) {
			return nil, ErrBadSnapshot
		}

		restored.shards[shard] = st
		restored.regionShards[primary]++
		restored.regionShards[standby]++
	}

	restored.switchRecords = payload.SwitchRecords
	if restored.switchRecords < activePlans {
		return nil, ErrBadSnapshot
	}
	if restored.cfg.MaxSwitchRecords > 0 && restored.switchRecords > restored.cfg.MaxSwitchRecords {
		return nil, ErrBadSnapshot
	}
	if restored.cfg.MaxShardsPerRegion > 0 {
		for _, count := range restored.regionShards {
			if count > restored.cfg.MaxShardsPerRegion {
				return nil, ErrBadSnapshot
			}
		}
	}
	if (restored.cfg.MaxIsolatedPrimaries > 0 && restored.isolationPressureLocked() > restored.cfg.MaxIsolatedPrimaries) ||
		(restored.cfg.MaxIsolatedPrimaries > 0 && restored.isolatedCountLocked() > restored.cfg.MaxIsolatedPrimaries) {
		return nil, ErrBadSnapshot
	}

	return restored, nil
}

func (a *RegionFailoverArbiter) roleStateLocked(st *shardState) RoleState {
	return RoleState{
		Shard:     st.spec.Shard,
		Primary:   st.spec.Primary,
		Standby:   st.spec.Standby,
		Phase:     st.phase,
		Token:     uint64(st.token),
		LagMillis: int64(st.lag),
		TrafficTo: st.traffic,
		Isolated:  append([]string(nil), st.isolated...),
	}
}

func (a *RegionFailoverArbiter) isolatedCountLocked() int {
	total := 0
	for _, st := range a.shards {
		total += len(st.isolated)
	}
	return total
}

func (a *RegionFailoverArbiter) isolationPressureLocked() int {
	pressure := a.isolatedCountLocked()
	for _, st := range a.shards {
		if st.phase != PhaseSwitching && st.phase != PhasePromoted {
			continue
		}
		if !contains(st.isolated, st.previousPrimary) {
			pressure++
		}
	}
	return pressure
}

func (st *shardState) bumpToken() {
	if st.token < ^Token(0) {
		st.token++
	}
}

func isActivePhase(phase ShardPhase) bool {
	return phase == PhaseSwitching || phase == PhasePromoted || phase == PhaseIsolated || phase == PhaseRollingBack
}

func validPhase(phase ShardPhase) bool {
	return phase == PhaseStable || isActivePhase(phase)
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func reachesLimit(current, max int) bool {
	return max > 0 && current >= max
}

func wouldExceed(current, max int) bool {
	return max > 0 && current+1 > max
}
