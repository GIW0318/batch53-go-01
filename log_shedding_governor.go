package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	// ErrInvalidTenant is returned when a tenant name is blank.
	ErrInvalidTenant = errors.New("invalid tenant")
	// ErrTenantExists is returned when a tenant is registered twice.
	ErrTenantExists = errors.New("tenant already registered")
	// ErrTenantLimit is returned when the tenant count limit is reached.
	ErrTenantLimit = errors.New("tenant limit reached")
	// ErrTenantNotFound is returned when a tenant is unknown.
	ErrTenantNotFound = errors.New("tenant not found")
	// ErrInvalidQuota is returned when a tenant quota is not positive.
	ErrInvalidQuota = errors.New("invalid tenant quota")
	// ErrInvalidBatch is returned when a batch identifier is blank.
	ErrInvalidBatch = errors.New("invalid batch id")
	// ErrInvalidBatchSize is returned when a batch line count is out of range.
	ErrInvalidBatchSize = errors.New("invalid batch line count")
	// ErrInvalidPriority is returned when a priority class is unknown.
	ErrInvalidPriority = errors.New("invalid priority")
	// ErrInvalidCycle is returned when a cycle identifier is blank.
	ErrInvalidCycle = errors.New("invalid cycle id")
	// ErrCycleUnchanged is returned when a cycle reset repeats the current cycle.
	ErrCycleUnchanged = errors.New("cycle already current")
	// ErrInvalidSeq is returned when a batch sequence is not positive.
	ErrInvalidSeq = errors.New("invalid batch sequence")
	// ErrStaleSeq is returned when a batch sequence is behind the last accepted one.
	ErrStaleSeq = errors.New("stale batch sequence")
	// ErrBatchNotFound is returned when a batch identifier is unknown.
	ErrBatchNotFound = errors.New("batch not found")
	// ErrReasonRequired is returned when a drop record carries no reason.
	ErrReasonRequired = errors.New("reason required")
	// ErrDropRecordLimit is returned when the retained drop records are exhausted.
	ErrDropRecordLimit = errors.New("drop record limit reached")
	// ErrRecovering is returned when a low priority batch arrives during recovery.
	ErrRecovering = errors.New("tenant recovering, critical priority only")
	// ErrBadSnapshot is returned when a snapshot payload cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// DefaultCycle is the quota cycle a tenant starts in.
const DefaultCycle = "c1"

const snapshotFormatVersion = 1

// Priority is the class of one log batch.
type Priority string

const (
	// PriorityAudit is the highest class, never shed first.
	PriorityAudit Priority = "audit"
	// PriorityError is the second class, protected like audit.
	PriorityError Priority = "error"
	// PriorityWarning is the third class, shed before the protected ones.
	PriorityWarning Priority = "warning"
	// PriorityInfo is the lowest class, shed first.
	PriorityInfo Priority = "info"
)

// TenantState is the shedding lifecycle state of one tenant.
type TenantState string

const (
	// StateNormal means the tenant is served from its own quota.
	StateNormal TenantState = "normal"
	// StateThrottled means the own quota is exhausted and shared headroom is in use.
	StateThrottled TenantState = "throttled"
	// StateShedding means at least one batch was rejected for lack of headroom.
	StateShedding TenantState = "shedding"
	// StateRecovering means a shedding tenant is proving itself after a cycle reset.
	StateRecovering TenantState = "recovering"
)

// GovernorConfig carries the hard limits of the governor.
type GovernorConfig struct {
	SharedLimit     int
	CriticalReserve int
	MaxBatchLines   int
	MaxTenants      int
	DropRecordLimit int
	RecoverAfter    int
}

// TenantQuota is the own allowance of one tenant per cycle.
type TenantQuota struct {
	OwnLimit int
}

// BatchDecision is the whole-batch outcome of one submitted log batch.
type BatchDecision struct {
	Tenant        string
	BatchID       string
	Cycle         string
	Admitted      bool
	Lines         int
	OwnCharged    int
	SharedCharged int
	State         TenantState
	Reason        string
}

// Usage reports the quota consumption of one tenant.
type Usage struct {
	Tenant     string
	Cycle      string
	OwnLimit   int
	OwnUsed    int
	SharedUsed int
	Admitted   int64
	Dropped    int64
	Late       int64
	State      TenantState
}

// DropRecord is one retained drop entry.
type DropRecord struct {
	Tenant  string
	BatchID string
	Reason  string
	Lines   int
}

// Stats reports governor wide counters.
type Stats struct {
	Tenants    int
	Admitted   int64
	Dropped    int64
	Late       int64
	SharedUsed int
}

type batchRecord struct {
	priority Priority
	seq      int64
	decision BatchDecision
}

type tenantRecord struct {
	mu sync.Mutex

	ownLimit int
	cycle    string

	ownUsed    int
	sharedUsed int

	admitted int64
	dropped  int64
	late     int64

	state         TenantState
	recoveryCount int
	lastSeq       int64

	batches map[string]*batchRecord
	drops   []DropRecord
}

// LogSheddingGovernor decides which log batches are admitted per tenant and class.
type LogSheddingGovernor struct {
	// stateMu makes snapshots and restores atomic with respect to all mutations.
	// Mutations hold it for read; registration, snapshots and restores take it
	// exclusively. Per-tenant locks then serialise decisions for one tenant only.
	stateMu sync.RWMutex
	tenants map[string]*tenantRecord
	cfg     GovernorConfig

	// sharedMu protects the governor-wide shared pool. It is always acquired
	// after a tenant lock, so concurrent tenants contend only on this short
	// critical section rather than on each other's batch queues.
	sharedMu   sync.Mutex
	sharedUsed int
}

// NewLogSheddingGovernor builds an empty governor with the given limits.
func NewLogSheddingGovernor(cfg GovernorConfig) *LogSheddingGovernor {
	return &LogSheddingGovernor{
		cfg:     normalizeConfig(cfg),
		tenants: make(map[string]*tenantRecord),
	}
}

func normalizeConfig(cfg GovernorConfig) GovernorConfig {
	if cfg.SharedLimit < 0 {
		cfg.SharedLimit = 0
	}
	if cfg.CriticalReserve < 0 {
		cfg.CriticalReserve = 0
	}
	if cfg.CriticalReserve > cfg.SharedLimit {
		cfg.CriticalReserve = cfg.SharedLimit
	}
	if cfg.MaxBatchLines < 0 {
		cfg.MaxBatchLines = 0
	}
	if cfg.MaxTenants < 0 {
		cfg.MaxTenants = 0
	}
	if cfg.DropRecordLimit < 0 {
		cfg.DropRecordLimit = 0
	}
	if cfg.RecoverAfter < 0 {
		cfg.RecoverAfter = 0
	}
	return cfg
}

func validPriority(p Priority) bool {
	switch p {
	case PriorityAudit, PriorityError, PriorityWarning, PriorityInfo:
		return true
	default:
		return false
	}
}

func criticalPriority(p Priority) bool {
	return p == PriorityAudit || p == PriorityError
}

func validState(s TenantState) bool {
	switch s {
	case StateNormal, StateThrottled, StateShedding, StateRecovering:
		return true
	default:
		return false
	}
}

// RegisterTenant registers one tenant with its own per cycle quota.
func (g *LogSheddingGovernor) RegisterTenant(tenant string, q TenantQuota) error {
	if strings.TrimSpace(tenant) == "" {
		return ErrInvalidTenant
	}
	if q.OwnLimit <= 0 {
		return ErrInvalidQuota
	}

	g.stateMu.Lock()
	defer g.stateMu.Unlock()

	if _, exists := g.tenants[tenant]; exists {
		return ErrTenantExists
	}
	if len(g.tenants) >= g.cfg.MaxTenants {
		return ErrTenantLimit
	}

	g.tenants[tenant] = &tenantRecord{
		ownLimit: q.OwnLimit,
		cycle:    DefaultCycle,
		state:    StateNormal,
		batches:  make(map[string]*batchRecord),
	}
	return nil
}

// SetQuota changes the own quota of one tenant for later batches.
func (g *LogSheddingGovernor) SetQuota(tenant string, q TenantQuota) error {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return ErrTenantNotFound
	}
	if q.OwnLimit <= 0 {
		return ErrInvalidQuota
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	// Deliberately keep ownUsed unchanged: lowering a quota affects only later
	// decisions and never rewrites already admitted batches.
	t.ownLimit = q.OwnLimit
	return nil
}

// SubmitBatch decides one log batch as a whole.
func (g *LogSheddingGovernor) SubmitBatch(tenant, batchID, cycle string, seq int64, p Priority, lines int) (BatchDecision, error) {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return BatchDecision{}, ErrTenantNotFound
	}
	if strings.TrimSpace(batchID) == "" {
		return BatchDecision{}, ErrInvalidBatch
	}
	if strings.TrimSpace(cycle) == "" {
		return BatchDecision{}, ErrInvalidCycle
	}
	if lines <= 0 || lines > g.cfg.MaxBatchLines {
		return BatchDecision{}, ErrInvalidBatchSize
	}
	if !validPriority(p) {
		return BatchDecision{}, ErrInvalidPriority
	}
	if seq <= 0 {
		return BatchDecision{}, ErrInvalidSeq
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	// Idempotency is checked before sequence and cycle checks so a replay gets
	// the exact first outcome without charging or changing any counter.
	if b := t.batches[batchID]; b != nil {
		return b.decision, nil
	}

	if cycle != t.cycle {
		t.late += int64(lines)
		d := BatchDecision{
			Tenant:   tenant,
			BatchID:  batchID,
			Cycle:    cycle,
			Admitted: false,
			Lines:    lines,
			State:    t.state,
			Reason:   "late cycle",
		}
		t.batches[batchID] = &batchRecord{priority: p, seq: seq, decision: d}
		return d, nil
	}

	if seq <= t.lastSeq {
		return BatchDecision{}, ErrStaleSeq
	}

	if t.state == StateRecovering && !criticalPriority(p) {
		return BatchDecision{}, ErrRecovering
	}

	ownCharged, sharedCharged, admitted := g.charge(t, p, lines)
	d := BatchDecision{
		Tenant:        tenant,
		BatchID:       batchID,
		Cycle:         cycle,
		Admitted:      admitted,
		Lines:         lines,
		OwnCharged:    ownCharged,
		SharedCharged: sharedCharged,
	}

	t.lastSeq = seq
	if admitted {
		t.admitted += int64(lines)
		g.markAdmitted(t, p)
		d.Reason = "admitted"
	} else {
		t.dropped += int64(lines)
		t.state = StateShedding
		t.recoveryCount = 0
		d.Reason = "shared headroom exhausted"
	}
	d.State = t.state
	t.batches[batchID] = &batchRecord{priority: p, seq: seq, decision: d}
	return d, nil
}

// Admit decides one unnamed batch by priority without recording a batch id.
func (g *LogSheddingGovernor) Admit(tenant string, p Priority, lines int) (bool, error) {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return false, ErrTenantNotFound
	}
	if !validPriority(p) {
		return false, ErrInvalidPriority
	}
	if lines <= 0 || lines > g.cfg.MaxBatchLines {
		return false, ErrInvalidBatchSize
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.state == StateRecovering && !criticalPriority(p) {
		return false, ErrRecovering
	}

	_, _, admitted := g.charge(t, p, lines)
	if admitted {
		t.admitted += int64(lines)
		g.markAdmitted(t, p)
		return true, nil
	}

	t.dropped += int64(lines)
	t.state = StateShedding
	t.recoveryCount = 0
	return false, nil
}

// charge applies a whole batch exactly once. It returns zero charges when the
// shared pool cannot cover the own-quota gap.
func (g *LogSheddingGovernor) charge(t *tenantRecord, p Priority, lines int) (ownCharged, sharedCharged int, admitted bool) {
	ownRemaining := t.ownLimit - t.ownUsed
	if ownRemaining < 0 {
		ownRemaining = 0
	}
	if ownRemaining > lines {
		ownRemaining = lines
	}
	gap := lines - ownRemaining

	g.sharedMu.Lock()
	defer g.sharedMu.Unlock()

	cap := g.cfg.SharedLimit
	if !criticalPriority(p) {
		cap -= g.cfg.CriticalReserve
		if cap < 0 {
			cap = 0
		}
	}
	if gap > 0 && gap > cap-g.sharedUsed {
		return 0, 0, false
	}

	t.ownUsed += ownRemaining
	t.sharedUsed += gap
	g.sharedUsed += gap
	return ownRemaining, gap, true
}

func (g *LogSheddingGovernor) markAdmitted(t *tenantRecord, p Priority) {
	if t.state == StateRecovering {
		t.recoveryCount++
		if g.cfg.RecoverAfter == 0 || t.recoveryCount >= g.cfg.RecoverAfter {
			t.state = StateNormal
			t.recoveryCount = 0
		}
		return
	}
	if t.state == StateShedding {
		return
	}
	if t.ownUsed >= t.ownLimit {
		t.state = StateThrottled
	} else {
		t.state = StateNormal
	}
}

// RegisterDrop records an externally dropped batch.
func (g *LogSheddingGovernor) RegisterDrop(tenant, batchID, reason string, lines int) error {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return ErrTenantNotFound
	}
	if strings.TrimSpace(batchID) == "" {
		return ErrInvalidBatch
	}
	if strings.TrimSpace(reason) == "" {
		return ErrReasonRequired
	}
	if lines <= 0 || lines > g.cfg.MaxBatchLines {
		return ErrInvalidBatchSize
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.drops) >= g.cfg.DropRecordLimit {
		return ErrDropRecordLimit
	}

	t.dropped += int64(lines)
	t.drops = append(t.drops, DropRecord{
		Tenant:  tenant,
		BatchID: batchID,
		Reason:  reason,
		Lines:   lines,
	})
	if t.batches[batchID] == nil {
		// A dropped batch is terminal too. Keeping this terminal decision means
		// a later replay cannot turn it into an admitted batch.
		t.batches[batchID] = &batchRecord{
			priority: PriorityInfo,
			decision: BatchDecision{
				Tenant:   tenant,
				BatchID:  batchID,
				Cycle:    t.cycle,
				Admitted: false,
				Lines:    lines,
				State:    t.state,
				Reason:   reason,
			},
		}
	}
	return nil
}

// SetPriority relabels the priority of an already recorded batch.
func (g *LogSheddingGovernor) SetPriority(tenant, batchID string, p Priority) error {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return ErrTenantNotFound
	}
	if !validPriority(p) {
		return ErrInvalidPriority
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.batches[batchID]
	if b == nil {
		return ErrBatchNotFound
	}
	b.priority = p
	return nil
}

// Usage reports quota consumption and state of one tenant.
func (g *LogSheddingGovernor) Usage(tenant string) (Usage, error) {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return Usage{}, ErrTenantNotFound
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return Usage{
		Tenant:     tenant,
		Cycle:      t.cycle,
		OwnLimit:   t.ownLimit,
		OwnUsed:    t.ownUsed,
		SharedUsed: t.sharedUsed,
		Admitted:   t.admitted,
		Dropped:    t.dropped,
		Late:       t.late,
		State:      t.state,
	}, nil
}

// ResetCycle advances one tenant to a new quota cycle.
func (g *LogSheddingGovernor) ResetCycle(tenant, cycleID string) error {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return ErrTenantNotFound
	}
	if strings.TrimSpace(cycleID) == "" {
		return ErrInvalidCycle
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if cycleID == t.cycle {
		return ErrCycleUnchanged
	}

	g.sharedMu.Lock()
	g.sharedUsed -= t.sharedUsed
	if g.sharedUsed < 0 {
		g.sharedUsed = 0
	}
	t.sharedUsed = 0
	g.sharedMu.Unlock()

	t.cycle = cycleID
	t.ownUsed = 0
	t.recoveryCount = 0
	switch t.state {
	case StateShedding:
		t.state = StateRecovering
	case StateThrottled:
		t.state = StateNormal
	}
	return nil
}

// State returns the shedding lifecycle state of one tenant.
func (g *LogSheddingGovernor) State(tenant string) (TenantState, error) {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return "", ErrTenantNotFound
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state, nil
}

// Drops lists the retained drop records of one tenant.
func (g *LogSheddingGovernor) Drops(tenant string) []DropRecord {
	g.stateMu.RLock()
	defer g.stateMu.RUnlock()

	t := g.tenants[tenant]
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.drops) == 0 {
		return nil
	}
	out := make([]DropRecord, len(t.drops))
	copy(out, t.drops)
	return out
}

// Stats reports governor wide counters.
func (g *LogSheddingGovernor) Stats() Stats {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()

	s := Stats{Tenants: len(g.tenants), SharedUsed: g.sharedUsed}
	for _, t := range g.tenants {
		s.Admitted += t.admitted
		s.Dropped += t.dropped
		s.Late += t.late
	}
	return s
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotState struct {
	Config  GovernorConfig   `json:"config"`
	Tenants []tenantSnapshot `json:"tenants"`
}

type tenantSnapshot struct {
	Tenant        string          `json:"tenant"`
	OwnLimit      int             `json:"own_limit"`
	Cycle         string          `json:"cycle"`
	OwnUsed       int             `json:"own_used"`
	SharedUsed    int             `json:"shared_used"`
	Admitted      int64           `json:"admitted"`
	Dropped       int64           `json:"dropped"`
	Late          int64           `json:"late"`
	State         TenantState     `json:"state"`
	RecoveryCount int             `json:"recovery_count"`
	LastSeq       int64           `json:"last_seq"`
	Batches       []batchSnapshot `json:"batches"`
	Drops         []DropRecord    `json:"drops"`
}

type batchSnapshot struct {
	BatchID  string        `json:"batch_id"`
	Priority Priority      `json:"priority"`
	Seq      int64         `json:"seq"`
	Decision BatchDecision `json:"decision"`
}

// Snapshot serialises quotas, cycles, counters and drop records.
func (g *LogSheddingGovernor) Snapshot() ([]byte, error) {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()

	state := snapshotState{
		Config:  g.cfg,
		Tenants: make([]tenantSnapshot, 0, len(g.tenants)),
	}
	names := make([]string, 0, len(g.tenants))
	for name := range g.tenants {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t := g.tenants[name]
		ts := tenantSnapshot{
			Tenant:        name,
			OwnLimit:      t.ownLimit,
			Cycle:         t.cycle,
			OwnUsed:       t.ownUsed,
			SharedUsed:    t.sharedUsed,
			Admitted:      t.admitted,
			Dropped:       t.dropped,
			Late:          t.late,
			State:         t.state,
			RecoveryCount: t.recoveryCount,
			LastSeq:       t.lastSeq,
			Batches:       make([]batchSnapshot, 0, len(t.batches)),
			Drops:         make([]DropRecord, len(t.drops)),
		}
		copy(ts.Drops, t.drops)
		batchIDs := make([]string, 0, len(t.batches))
		for id := range t.batches {
			batchIDs = append(batchIDs, id)
		}
		sort.Strings(batchIDs)
		for _, id := range batchIDs {
			b := t.batches[id]
			ts.Batches = append(ts.Batches, batchSnapshot{
				BatchID:  id,
				Priority: b.priority,
				Seq:      b.seq,
				Decision: b.decision,
			})
		}
		state.Tenants = append(state.Tenants, ts)
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope, err := json.Marshal(snapshotEnvelope{
		Version:  snapshotFormatVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

// Restore replaces the governor state from a snapshot payload.
func (g *LogSheddingGovernor) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil || envelope.Version != snapshotFormatVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := decodeStrict(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	tenants, sharedUsed, cfg, err := buildRestoredState(state)
	if err != nil {
		return ErrBadSnapshot
	}

	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	g.cfg = cfg
	g.tenants = tenants
	g.sharedUsed = sharedUsed
	return nil
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func buildRestoredState(state snapshotState) (map[string]*tenantRecord, int, GovernorConfig, error) {
	cfg := normalizeConfig(state.Config)
	if len(state.Tenants) > cfg.MaxTenants {
		return nil, 0, GovernorConfig{}, ErrBadSnapshot
	}

	tenants := make(map[string]*tenantRecord, len(state.Tenants))
	sharedUsed := 0
	for _, ts := range state.Tenants {
		if strings.TrimSpace(ts.Tenant) == "" || ts.OwnLimit <= 0 || strings.TrimSpace(ts.Cycle) == "" {
			return nil, 0, GovernorConfig{}, ErrBadSnapshot
		}
		if _, exists := tenants[ts.Tenant]; exists {
			return nil, 0, GovernorConfig{}, ErrBadSnapshot
		}
		if ts.OwnUsed < 0 || ts.SharedUsed < 0 || ts.SharedUsed > cfg.SharedLimit {
			return nil, 0, GovernorConfig{}, ErrBadSnapshot
		}
		if ts.Admitted < 0 || ts.Dropped < 0 || ts.Late < 0 || ts.RecoveryCount < 0 || ts.LastSeq < 0 {
			return nil, 0, GovernorConfig{}, ErrBadSnapshot
		}
		if !validState(ts.State) {
			return nil, 0, GovernorConfig{}, ErrBadSnapshot
		}
		if ts.SharedUsed > cfg.SharedLimit-sharedUsed {
			return nil, 0, GovernorConfig{}, ErrBadSnapshot
		}
		sharedUsed += ts.SharedUsed

		t := &tenantRecord{
			ownLimit:      ts.OwnLimit,
			cycle:         ts.Cycle,
			ownUsed:       ts.OwnUsed,
			sharedUsed:    ts.SharedUsed,
			admitted:      ts.Admitted,
			dropped:       ts.Dropped,
			late:          ts.Late,
			state:         ts.State,
			recoveryCount: ts.RecoveryCount,
			lastSeq:       ts.LastSeq,
			batches:       make(map[string]*batchRecord, len(ts.Batches)),
			drops:         make([]DropRecord, len(ts.Drops)),
		}
		copy(t.drops, ts.Drops)

		if len(ts.Drops) > cfg.DropRecordLimit {
			return nil, 0, GovernorConfig{}, ErrBadSnapshot
		}
		for _, drop := range t.drops {
			if drop.Tenant != ts.Tenant || strings.TrimSpace(drop.BatchID) == "" ||
				strings.TrimSpace(drop.Reason) == "" || drop.Lines <= 0 || drop.Lines > cfg.MaxBatchLines {
				return nil, 0, GovernorConfig{}, ErrBadSnapshot
			}
		}

		for _, bs := range ts.Batches {
			if strings.TrimSpace(bs.BatchID) == "" || !validPriority(bs.Priority) || bs.Seq < 0 {
				return nil, 0, GovernorConfig{}, ErrBadSnapshot
			}
			if _, exists := t.batches[bs.BatchID]; exists {
				return nil, 0, GovernorConfig{}, ErrBadSnapshot
			}
			d := bs.Decision
			if d.Tenant != ts.Tenant || d.BatchID != bs.BatchID || strings.TrimSpace(d.Cycle) == "" ||
				d.Lines <= 0 || d.Lines > cfg.MaxBatchLines || !validState(d.State) {
				return nil, 0, GovernorConfig{}, ErrBadSnapshot
			}
			if d.OwnCharged < 0 || d.SharedCharged < 0 {
				return nil, 0, GovernorConfig{}, ErrBadSnapshot
			}
			if d.Admitted {
				if d.OwnCharged+d.SharedCharged != d.Lines {
					return nil, 0, GovernorConfig{}, ErrBadSnapshot
				}
			} else if d.OwnCharged != 0 || d.SharedCharged != 0 {
				return nil, 0, GovernorConfig{}, ErrBadSnapshot
			}
			t.batches[bs.BatchID] = &batchRecord{priority: bs.Priority, seq: bs.Seq, decision: d}
		}
		tenants[ts.Tenant] = t
	}

	return tenants, sharedUsed, cfg, nil
}
