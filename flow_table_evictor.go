package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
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

const (
	snapshotVersion = 1
	snapshotMagic   = "GSBFLOW1"
)

var snapshotMagicBytes = []byte(snapshotMagic)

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
	count := 0
	if k.InPort != 0 {
		count++
	}
	if k.SrcIP != "" {
		count++
	}
	if k.DstIP != "" {
		count++
	}
	if k.Proto != 0 {
		count++
	}
	if k.VNI != 0 {
		count++
	}
	return count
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

type storedFlow struct {
	entry FlowEntry
	seq   uint64
}

// FlowTableEvictor arbitrates flow installation and eviction on one switch.
type FlowTableEvictor struct {
	mu sync.RWMutex

	cfg        FlowConfig
	now        time.Time
	generation uint64
	nextSeq    uint64
	entries    map[FlowKey]*storedFlow

	totalHits       uint64
	totalEvictions  uint64
	evictionRecords []string
}

// NewFlowTableEvictor validates the table bounds and starts empty.
func NewFlowTableEvictor(cfg FlowConfig) (*FlowTableEvictor, error) {
	if cfg.Capacity <= 0 ||
		cfg.MaxMatchFields <= 0 || cfg.MaxMatchFields > 5 ||
		cfg.MaxReorg <= 0 ||
		cfg.MaxEvictions <= 0 ||
		cfg.DefaultIdle <= 0 ||
		cfg.DefaultHard <= 0 {
		return nil, ErrInvalidConfig
	}

	return &FlowTableEvictor{
		cfg:        cfg,
		now:        time.Now(),
		generation: 1,
		nextSeq:    1,
		entries:    make(map[FlowKey]*storedFlow),
	}, nil
}

// SetNow injects the clock used by hits and timeout accounting.
func (f *FlowTableEvictor) SetNow(now time.Time) {
	f.mu.Lock()
	f.now = now
	f.mu.Unlock()
}

// Install adds or replaces the flow matching spec.Key.
func (f *FlowTableEvictor) Install(spec FlowSpec) (InstallResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	idle, hard, err := f.validateSpecLocked(spec)
	if err != nil {
		return InstallResult{}, err
	}

	existing, ok := f.entries[spec.Key]
	if ok && existing.entry.PolicyGeneration < f.generation {
		// An old-policy flow remains visible for existing traffic, but it must
		// not arbitrate installation against the new policy generation.
		delete(f.entries, spec.Key)
		existing = nil
		ok = false
	}

	if ok {
		switch {
		case spec.Priority < existing.entry.Priority:
			return InstallResult{}, ErrLowerPriority
		case spec.Priority == existing.entry.Priority:
			return InstallResult{}, ErrPriorityConflict
		}

		entry := f.newEntryLocked(spec.Key, spec.Priority, idle, hard)
		replacedID := existing.entry.ID
		f.entries[spec.Key] = &storedFlow{entry: entry, seq: f.nextSeq - 1}
		return InstallResult{
			Entry:      entry,
			Replaced:   true,
			ReplacedID: replacedID,
			Reason:     InstallReplaced,
		}, nil
	}

	if len(f.entries) >= f.cfg.Capacity {
		return InstallResult{}, ErrCapacity
	}

	entry := f.newEntryLocked(spec.Key, spec.Priority, idle, hard)
	f.entries[spec.Key] = &storedFlow{entry: entry, seq: f.nextSeq - 1}
	return InstallResult{Entry: entry, Reason: InstallFresh}, nil
}

// Remove deletes the flow matching key.
func (f *FlowTableEvictor) Remove(key FlowKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.entries[key]; !ok {
		return ErrFlowNotFound
	}
	delete(f.entries, key)
	return nil
}

// Flow returns one flow by match key.
func (f *FlowTableEvictor) Flow(key FlowKey) (FlowEntry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	stored, ok := f.entries[key]
	if !ok {
		return FlowEntry{}, false
	}
	f.refreshStateLocked(stored)
	return stored.entry, true
}

// Hit records one packet hit against the flow.
func (f *FlowTableEvictor) Hit(key FlowKey) (FlowEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	stored, ok := f.entries[key]
	if !ok {
		return FlowEntry{}, ErrFlowNotFound
	}
	if f.expiredLocked(stored) {
		delete(f.entries, key)
		f.recordEvictionLocked(stored.entry.ID)
		return FlowEntry{}, ErrFlowExpired
	}

	f.refreshStateLocked(stored)
	stored.entry.LastHit = f.now
	stored.entry.Hits++
	f.totalHits++
	return stored.entry, nil
}

// SetTimeout overrides the idle and hard timeouts of one flow.
func (f *FlowTableEvictor) SetTimeout(key FlowKey, idle, hard time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	stored, ok := f.entries[key]
	if !ok {
		return ErrFlowNotFound
	}
	if idle <= 0 || hard <= 0 {
		return ErrInvalidTimeout
	}

	stored.entry.IdleTimeout = idle
	stored.entry.HardTimeout = hard
	f.refreshStateLocked(stored)
	return nil
}

// AdvancePolicy moves the switch to the next policy generation.
func (f *FlowTableEvictor) AdvancePolicy() (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.entries) > f.cfg.MaxReorg {
		return f.generation, ErrReorgLimit
	}
	if f.generation == ^uint64(0) {
		return f.generation, ErrInvalidState
	}

	f.generation++
	return f.generation, nil
}

// Reorganize moves old generation flows onto the current policy.
func (f *FlowTableEvictor) Reorganize() (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	reorganized := 0
	for _, stored := range f.entries {
		if stored.entry.PolicyGeneration >= f.generation {
			continue
		}
		stored.entry.PolicyGeneration = f.generation
		stored.entry.State = FlowInstalled
		reorganized++
	}
	return reorganized, nil
}

// EvictExpired drops every flow whose idle or hard timeout has passed.
func (f *FlowTableEvictor) EvictExpired() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	expired := make([]*storedFlow, 0)
	for _, stored := range f.entries {
		if f.expiredLocked(stored) {
			expired = append(expired, stored)
		}
	}

	sort.Slice(expired, func(i, j int) bool {
		left, right := expired[i].entry, expired[j].entry
		if left.Priority != right.Priority {
			return left.Priority < right.Priority
		}
		if !left.LastHit.Equal(right.LastHit) {
			return left.LastHit.Before(right.LastHit)
		}
		if !left.InstalledAt.Equal(right.InstalledAt) {
			return left.InstalledAt.Before(right.InstalledAt)
		}
		return expired[i].seq < expired[j].seq
	})

	evicted := make([]string, 0, len(expired))
	for _, stored := range expired {
		delete(f.entries, stored.entry.Key)
		f.recordEvictionLocked(stored.entry.ID)
		evicted = append(evicted, stored.entry.ID)
	}
	return evicted, nil
}

// Capacity reports table occupancy and the current policy generation.
func (f *FlowTableEvictor) Capacity() FlowCapacity {
	f.mu.RLock()
	defer f.mu.RUnlock()

	reorg := 0
	for _, stored := range f.entries {
		if stored.entry.PolicyGeneration < f.generation {
			reorg++
		}
	}
	return FlowCapacity{
		Used:             len(f.entries),
		Capacity:         f.cfg.Capacity,
		Reorg:            reorg,
		PolicyGeneration: f.generation,
	}
}

// Stats reports flow state counters.
func (f *FlowTableEvictor) Stats() FlowStats {
	f.mu.RLock()
	defer f.mu.RUnlock()

	stats := FlowStats{Hits: f.totalHits, Evictions: f.totalEvictions}
	for _, stored := range f.entries {
		switch {
		case stored.entry.PolicyGeneration < f.generation:
			stats.Reorg++
		case stored.entry.State == FlowIdle:
			stats.Idle++
		case stored.entry.State == FlowReorganizing:
			stats.Reorg++
		default:
			stats.Installed++
		}
	}
	return stats
}

// Snapshot serialises flows, timeouts and the policy generation.
func (f *FlowTableEvictor) Snapshot() ([]byte, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()

	entries := make([]snapshotEntry, 0, len(f.entries))
	for _, stored := range f.entries {
		entries = append(entries, snapshotEntry{Seq: stored.seq, Entry: stored.entry})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Seq != entries[j].Seq {
			return entries[i].Seq < entries[j].Seq
		}
		return entries[i].Entry.ID < entries[j].Entry.ID
	})

	payload, err := json.Marshal(snapshotPayload{
		Version:         snapshotVersion,
		Generation:      f.generation,
		Now:             f.now,
		NextSeq:         f.nextSeq,
		TotalHits:       f.totalHits,
		TotalEvictions:  f.totalEvictions,
		EvictionRecords: append([]string(nil), f.evictionRecords...),
		Entries:         entries,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode: %v", ErrBadSnapshot, err)
	}

	checksum := sha256.Sum256(payload)
	data := make([]byte, 0, len(snapshotMagicBytes)+len(checksum)+len(payload))
	data = append(data, snapshotMagicBytes...)
	data = append(data, checksum[:]...)
	data = append(data, payload...)
	return data, nil
}

// Restore replaces the flow table from a snapshot payload.
func (f *FlowTableEvictor) Restore(data []byte) error {
	restored, err := decodeSnapshot(data, f.cfg)
	if err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.now = restored.Now
	f.generation = restored.Generation
	f.nextSeq = restored.NextSeq
	f.entries = restored.entries
	f.totalHits = restored.TotalHits
	f.totalEvictions = restored.TotalEvictions
	f.evictionRecords = restored.EvictionRecords
	return nil
}

func (f *FlowTableEvictor) validateSpecLocked(spec FlowSpec) (time.Duration, time.Duration, error) {
	fields := spec.Key.FieldCount()
	if fields == 0 {
		return 0, 0, ErrInvalidKey
	}
	if fields > f.cfg.MaxMatchFields {
		return 0, 0, ErrTooManyFields
	}
	if spec.Priority < 0 {
		return 0, 0, ErrInvalidPriority
	}
	if spec.IdleTimeout < 0 || spec.HardTimeout < 0 {
		return 0, 0, ErrInvalidTimeout
	}

	idle := spec.IdleTimeout
	if idle == 0 {
		idle = f.cfg.DefaultIdle
	}
	hard := spec.HardTimeout
	if hard == 0 {
		hard = f.cfg.DefaultHard
	}
	if idle <= 0 || hard <= 0 {
		return 0, 0, ErrInvalidTimeout
	}
	return idle, hard, nil
}

func (f *FlowTableEvictor) newEntryLocked(key FlowKey, priority int, idle, hard time.Duration) FlowEntry {
	seq := f.nextSeq
	f.nextSeq++
	return FlowEntry{
		ID:               fmt.Sprintf("flow-%d", seq),
		Key:              key,
		Priority:         priority,
		PolicyGeneration: f.generation,
		State:            FlowInstalled,
		InstalledAt:      f.now,
		LastHit:          f.now,
		IdleTimeout:      idle,
		HardTimeout:      hard,
	}
}

func (f *FlowTableEvictor) expiredLocked(stored *storedFlow) bool {
	idleDeadline := stored.entry.LastHit.Add(stored.entry.IdleTimeout)
	hardDeadline := stored.entry.InstalledAt.Add(stored.entry.HardTimeout)
	return !f.now.Before(idleDeadline) || !f.now.Before(hardDeadline)
}

func (f *FlowTableEvictor) refreshStateLocked(stored *storedFlow) {
	if stored.entry.PolicyGeneration < f.generation {
		stored.entry.State = FlowReorganizing
		return
	}

	if stored.entry.State == FlowReorganizing {
		stored.entry.State = FlowInstalled
	}
	if !f.now.Before(stored.entry.LastHit.Add(stored.entry.IdleTimeout)) {
		stored.entry.State = FlowIdle
	} else if stored.entry.State == FlowIdle {
		stored.entry.State = FlowInstalled
	}
}

func (f *FlowTableEvictor) recordEvictionLocked(id string) {
	f.totalEvictions++
	if len(f.evictionRecords) >= f.cfg.MaxEvictions {
		copy(f.evictionRecords, f.evictionRecords[len(f.evictionRecords)-f.cfg.MaxEvictions+1:])
		f.evictionRecords = f.evictionRecords[:f.cfg.MaxEvictions-1]
	}
	f.evictionRecords = append(f.evictionRecords, id)
}

type snapshotEntry struct {
	Seq   uint64
	Entry FlowEntry
}

type snapshotPayload struct {
	Version         int
	Generation      uint64
	Now             time.Time
	NextSeq         uint64
	TotalHits       uint64
	TotalEvictions  uint64
	EvictionRecords []string
	Entries         []snapshotEntry
}

type decodedSnapshot struct {
	Now             time.Time
	Generation      uint64
	NextSeq         uint64
	TotalHits       uint64
	TotalEvictions  uint64
	EvictionRecords []string
	entries         map[FlowKey]*storedFlow
}

func decodeSnapshot(data []byte, cfg FlowConfig) (*decodedSnapshot, error) {
	headerLen := len(snapshotMagicBytes) + sha256.Size
	if len(data) < headerLen || !bytes.Equal(data[:len(snapshotMagicBytes)], snapshotMagicBytes) {
		return nil, fmt.Errorf("%w: invalid header", ErrBadSnapshot)
	}

	checksum := data[len(snapshotMagicBytes):headerLen]
	payload := data[headerLen:]
	actual := sha256.Sum256(payload)
	if !bytes.Equal(checksum, actual[:]) {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}

	var snapshot snapshotPayload
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return nil, fmt.Errorf("%w: decode: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != snapshotVersion || snapshot.Generation == 0 || snapshot.NextSeq == 0 {
		return nil, fmt.Errorf("%w: invalid metadata", ErrBadSnapshot)
	}

	entries := make(map[FlowKey]*storedFlow, len(snapshot.Entries))
	ids := make(map[string]struct{}, len(snapshot.Entries))
	stale := 0
	var maxSeq uint64
	var liveHits uint64
	for i, stored := range snapshot.Entries {
		entry := stored.Entry
		if stored.Seq == 0 || stored.Seq >= snapshot.NextSeq {
			return nil, fmt.Errorf("%w: invalid sequence at entry %d", ErrBadSnapshot, i)
		}
		if stored.Seq > maxSeq {
			maxSeq = stored.Seq
		}
		if entry.ID == "" {
			return nil, fmt.Errorf("%w: empty entry id at %d", ErrBadSnapshot, i)
		}
		if _, duplicate := ids[entry.ID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate entry id %q", ErrBadSnapshot, entry.ID)
		}
		ids[entry.ID] = struct{}{}

		fields := entry.Key.FieldCount()
		if fields == 0 {
			return nil, fmt.Errorf("%w: empty match key at entry %d", ErrBadSnapshot, i)
		}
		if fields > cfg.MaxMatchFields {
			return nil, fmt.Errorf("%w: too many match fields at entry %d", ErrBadSnapshot, i)
		}
		if entry.Priority < 0 || entry.PolicyGeneration == 0 || entry.PolicyGeneration > snapshot.Generation {
			return nil, fmt.Errorf("%w: invalid entry metadata at %d", ErrBadSnapshot, i)
		}
		if entry.State != FlowInstalled && entry.State != FlowIdle && entry.State != FlowReorganizing {
			return nil, fmt.Errorf("%w: invalid entry state at %d", ErrBadSnapshot, i)
		}
		if entry.IdleTimeout <= 0 || entry.HardTimeout <= 0 {
			return nil, fmt.Errorf("%w: invalid entry timing at %d", ErrBadSnapshot, i)
		}
		if _, duplicate := entries[entry.Key]; duplicate {
			return nil, fmt.Errorf("%w: duplicate match key at entry %d", ErrBadSnapshot, i)
		}
		if ^uint64(0)-liveHits < entry.Hits {
			return nil, fmt.Errorf("%w: hit counter overflow", ErrBadSnapshot)
		}
		liveHits += entry.Hits
		if entry.PolicyGeneration < snapshot.Generation {
			stale++
		}
		entries[entry.Key] = &storedFlow{entry: entry, seq: stored.Seq}
	}

	if len(entries) > cfg.Capacity || stale > cfg.MaxReorg {
		return nil, fmt.Errorf("%w: table bounds exceeded", ErrBadSnapshot)
	}
	if snapshot.TotalHits < liveHits {
		return nil, fmt.Errorf("%w: inconsistent hit counters", ErrBadSnapshot)
	}
	if snapshot.NextSeq <= maxSeq {
		return nil, fmt.Errorf("%w: invalid next sequence", ErrBadSnapshot)
	}

	records := append([]string(nil), snapshot.EvictionRecords...)
	if len(records) > cfg.MaxEvictions {
		records = append([]string(nil), records[len(records)-cfg.MaxEvictions:]...)
	}
	if snapshot.TotalEvictions < uint64(len(records)) {
		return nil, fmt.Errorf("%w: inconsistent eviction counters", ErrBadSnapshot)
	}

	return &decodedSnapshot{
		Now:             snapshot.Now,
		Generation:      snapshot.Generation,
		NextSeq:         snapshot.NextSeq,
		TotalHits:       snapshot.TotalHits,
		TotalEvictions:  snapshot.TotalEvictions,
		EvictionRecords: records,
		entries:         entries,
	}, nil
}
