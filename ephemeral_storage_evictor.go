package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidWorkload  = errors.New("invalid workload name")
	ErrInvalidUsage     = errors.New("invalid usage bytes")
	ErrInvalidQoS       = errors.New("invalid qos class")
	ErrStaleReport      = errors.New("stale usage report")
	ErrLimitExceeded    = errors.New("node ledger limit exceeded")
	ErrInvalidThreshold = errors.New("invalid pressure thresholds")
	ErrUnknownWorkload  = errors.New("workload not found")
	ErrAlreadyEvicted   = errors.New("workload already evicted in current pressure episode")
	ErrNotEvicted       = errors.New("workload has not been evicted")
	ErrInvalidReclaim   = errors.New("invalid reclaim amount")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// QoS classes understood by the node ledger.
const (
	QoBBestEffort = "best_effort"
	QoBBurstable  = "burstable"
	QoSGuaranteed = "guaranteed"
)

// Pressure levels of the node.
const (
	PressureNormal     = "normal"
	PressureSoft       = "soft"
	PressureHard       = "hard"
	PressureRecovering = "recovering"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxWorkloads  = 64
	DefaultMaxCandidates = 32
	DefaultMaxEpisodes   = 16
)

// EvictorConfig carries the node level defaults.
type EvictorConfig struct {
	SoftBytes     int64
	HardBytes     int64
	MaxWorkloads  int
	MaxCandidates int
	MaxEpisodes   int
	DefaultGrace  time.Duration
}

// Workload is one row of the node occupancy ledger.
type Workload struct {
	Name       string
	QoS        string
	UsageBytes int64
	Seq        int64
	Evicted    bool
	GraceUntil time.Time
}

// Thresholds reports the soft and hard watermarks in bytes.
type Thresholds struct {
	SoftBytes int64
	HardBytes int64
}

// PressureReport is the current pressure band of the node.
type PressureReport struct {
	Level     string
	Usage     int64
	SoftBytes int64
	HardBytes int64
	Episode   int
	Since     time.Time
}

// Candidate is one eviction candidate ordered by class and usage.
type Candidate struct {
	Workload   string
	QoS        string
	UsageBytes int64
}

// EvictionResult reports the outcome of one eviction attempt.
type EvictionResult struct {
	Workload string
	Evicted  bool
	Deferred bool
}

// EpisodeRecord keeps one pressure episode and the evicted workloads.
type EpisodeRecord struct {
	ID        int
	Level     string
	StartedAt time.Time
	EndedAt   time.Time
	Evicted   []string
}

// EphemeralStorageEvictor tracks ephemeral storage usage and pressure bands.
type EphemeralStorageEvictor struct {
	mu sync.RWMutex

	cfg        EvictorConfig
	now        time.Time
	thresholds Thresholds

	workloads  map[string]*Workload
	totalUsage int64

	pressure         PressureReport
	episodes         []EpisodeRecord
	currentEpisodeID int
	nextEpisodeID    int
	evicted          map[string]struct{}
}

// NewEphemeralStorageEvictor builds an empty ledger with the given defaults.
func NewEphemeralStorageEvictor(cfg EvictorConfig) *EphemeralStorageEvictor {
	cfg = normalizeConfig(cfg)
	now := time.Now()
	return &EphemeralStorageEvictor{
		cfg:        cfg,
		now:        now,
		thresholds: Thresholds{SoftBytes: cfg.SoftBytes, HardBytes: cfg.HardBytes},
		workloads:  make(map[string]*Workload),
		pressure: PressureReport{
			Level:     PressureNormal,
			SoftBytes: cfg.SoftBytes,
			HardBytes: cfg.HardBytes,
			Since:     now,
		},
		evicted: make(map[string]struct{}),
	}
}

func normalizeConfig(cfg EvictorConfig) EvictorConfig {
	if cfg.MaxWorkloads <= 0 {
		cfg.MaxWorkloads = DefaultMaxWorkloads
	}
	if cfg.MaxCandidates <= 0 {
		cfg.MaxCandidates = DefaultMaxCandidates
	}
	if cfg.MaxEpisodes <= 0 {
		cfg.MaxEpisodes = DefaultMaxEpisodes
	}
	return cfg
}

// SetNow injects the clock used by pressure evaluation and grace checks.
func (e *EphemeralStorageEvictor) SetNow(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = now
	if e.pressure.Level == PressureNormal && e.currentEpisodeID == 0 && len(e.episodes) == 0 {
		e.pressure.Since = now
	}
}

// ReportUsage merges one workload usage sample into the per-workload ledger.
func (e *EphemeralStorageEvictor) ReportUsage(name, qos string, bytes, seq int64) error {
	if strings.TrimSpace(name) == "" {
		return ErrInvalidWorkload
	}
	if bytes < 0 {
		return ErrInvalidUsage
	}
	if !validQoS(qos) {
		return ErrInvalidQoS
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if w, ok := e.workloads[name]; ok {
		if seq <= w.Seq {
			return ErrStaleReport
		}
		if bytes > math.MaxInt64-(e.totalUsage-w.UsageBytes) {
			return ErrInvalidUsage
		}
		e.totalUsage = e.totalUsage - w.UsageBytes + bytes
		w.QoS = qos
		w.UsageBytes = bytes
		w.Seq = seq
		return nil
	}

	if len(e.workloads) >= e.cfg.MaxWorkloads {
		return ErrLimitExceeded
	}
	if bytes > math.MaxInt64-e.totalUsage {
		return ErrInvalidUsage
	}
	e.workloads[name] = &Workload{
		Name:       name,
		QoS:        qos,
		UsageBytes: bytes,
		Seq:        seq,
	}
	e.totalUsage += bytes
	return nil
}

func validQoS(qos string) bool {
	switch qos {
	case QoBBestEffort, QoBBurstable, QoSGuaranteed:
		return true
	default:
		return false
	}
}

func validThresholds(soft, hard int64) bool {
	return soft > 0 && soft < hard
}

// SetThresholds replaces the soft and hard watermarks.
func (e *EphemeralStorageEvictor) SetThresholds(soft, hard int64) error {
	if !validThresholds(soft, hard) {
		return ErrInvalidThreshold
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.thresholds = Thresholds{SoftBytes: soft, HardBytes: hard}
	e.pressure.SoftBytes = soft
	e.pressure.HardBytes = hard
	return nil
}

// Thresholds returns the active watermarks.
func (e *EphemeralStorageEvictor) Thresholds() Thresholds {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.thresholds
}

// Evaluate samples the ledger and moves the pressure state machine.
func (e *EphemeralStorageEvictor) Evaluate() (PressureReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.now
	usage := e.totalUsage
	oldLevel := e.pressure.Level
	newLevel := oldLevel

	switch {
	case usage > e.thresholds.HardBytes:
		newLevel = PressureHard
	case usage > e.thresholds.SoftBytes:
		newLevel = PressureSoft
	default:
		switch oldLevel {
		case PressureSoft, PressureHard:
			newLevel = PressureRecovering
		case PressureRecovering:
			newLevel = PressureNormal
		default:
			newLevel = PressureNormal
		}
	}

	if oldLevel == PressureNormal && newLevel != PressureNormal {
		e.startEpisodeLocked(newLevel, now)
	} else if oldLevel == PressureRecovering && newLevel == PressureNormal {
		e.endEpisodeLocked(now)
		e.clearEvictedLocked()
	} else if e.currentEpisodeID != 0 {
		e.promoteEpisodeLevelLocked(e.currentEpisodeID, newLevel)
	}

	if newLevel != oldLevel {
		e.pressure.Since = now
	}
	e.pressure.Level = newLevel
	e.pressure.Usage = usage
	e.pressure.SoftBytes = e.thresholds.SoftBytes
	e.pressure.HardBytes = e.thresholds.HardBytes
	e.pressure.Episode = e.currentEpisodeID

	return e.pressure, nil
}

// Pressure returns the last evaluated pressure band.
func (e *EphemeralStorageEvictor) Pressure() (PressureReport, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	rep := e.pressure
	rep.Usage = e.totalUsage
	rep.SoftBytes = e.thresholds.SoftBytes
	rep.HardBytes = e.thresholds.HardBytes
	rep.Episode = e.currentEpisodeID
	return rep, nil
}

func (e *EphemeralStorageEvictor) startEpisodeLocked(level string, now time.Time) {
	e.nextEpisodeID++
	record := EpisodeRecord{
		ID:        e.nextEpisodeID,
		Level:     level,
		StartedAt: now,
		Evicted:   []string{},
	}
	if len(e.episodes) >= e.cfg.MaxEpisodes {
		copy(e.episodes, e.episodes[len(e.episodes)-e.cfg.MaxEpisodes+1:])
		e.episodes = e.episodes[:e.cfg.MaxEpisodes-1]
	}
	e.episodes = append(e.episodes, record)
	e.currentEpisodeID = record.ID
}

func (e *EphemeralStorageEvictor) endEpisodeLocked(now time.Time) {
	if e.currentEpisodeID == 0 {
		return
	}
	for i := range e.episodes {
		if e.episodes[i].ID == e.currentEpisodeID {
			e.episodes[i].EndedAt = now
			break
		}
	}
	e.currentEpisodeID = 0
}

func (e *EphemeralStorageEvictor) promoteEpisodeLevelLocked(id int, level string) {
	if level != PressureSoft && level != PressureHard {
		return
	}
	for i := range e.episodes {
		if e.episodes[i].ID != id {
			continue
		}
		if e.episodes[i].Level != PressureHard {
			e.episodes[i].Level = level
		}
		return
	}
}

func (e *EphemeralStorageEvictor) clearEvictedLocked() {
	e.evicted = make(map[string]struct{})
	for _, w := range e.workloads {
		w.Evicted = false
	}
}

// EvictionCandidates lists the workloads ordered for the current band.
func (e *EphemeralStorageEvictor) EvictionCandidates() ([]Candidate, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	level := e.pressure.Level
	if level != PressureSoft && level != PressureHard {
		return []Candidate{}, nil
	}

	candidates := make([]Candidate, 0, len(e.workloads))
	for _, w := range e.workloads {
		if w.Evicted {
			continue
		}
		if level == PressureSoft && w.QoS == QoSGuaranteed {
			continue
		}
		candidates = append(candidates, Candidate{
			Workload:   w.Name,
			QoS:        w.QoS,
			UsageBytes: w.UsageBytes,
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		ri, rj := qosRank(candidates[i].QoS), qosRank(candidates[j].QoS)
		if ri != rj {
			return ri < rj
		}
		if candidates[i].UsageBytes != candidates[j].UsageBytes {
			return candidates[i].UsageBytes > candidates[j].UsageBytes
		}
		return candidates[i].Workload < candidates[j].Workload
	})
	if len(candidates) > e.cfg.MaxCandidates {
		candidates = candidates[:e.cfg.MaxCandidates]
	}
	return candidates, nil
}

func qosRank(qos string) int {
	switch qos {
	case QoBBestEffort:
		return 0
	case QoBBurstable:
		return 1
	case QoSGuaranteed:
		return 2
	default:
		return 3
	}
}

// Evict removes one workload from the available capacity.
func (e *EphemeralStorageEvictor) Evict(name string) (EvictionResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	w, ok := e.workloads[name]
	if !ok {
		return EvictionResult{Workload: name}, ErrUnknownWorkload
	}
	if w.Evicted {
		return EvictionResult{Workload: name}, ErrAlreadyEvicted
	}
	if e.now.Before(w.GraceUntil) {
		return EvictionResult{Workload: name, Deferred: true}, nil
	}

	w.Evicted = true
	e.evicted[name] = struct{}{}
	if e.currentEpisodeID != 0 {
		for i := range e.episodes {
			if e.episodes[i].ID != e.currentEpisodeID {
				continue
			}
			e.episodes[i].Evicted = append(e.episodes[i].Evicted, name)
			break
		}
	}
	return EvictionResult{Workload: name, Evicted: true}, nil
}

// RegisterReclaim records reclaimed bytes for an evicted workload.
func (e *EphemeralStorageEvictor) RegisterReclaim(name string, bytes int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	w, ok := e.workloads[name]
	if !ok {
		return ErrUnknownWorkload
	}
	if !w.Evicted {
		return ErrNotEvicted
	}
	if bytes <= 0 || bytes > w.UsageBytes {
		return ErrInvalidReclaim
	}
	w.UsageBytes -= bytes
	e.totalUsage -= bytes
	return nil
}

// SetGrace arms the grace period of one workload.
func (e *EphemeralStorageEvictor) SetGrace(name string, d time.Duration) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	w, ok := e.workloads[name]
	if !ok {
		return ErrUnknownWorkload
	}
	w.GraceUntil = e.now.Add(d)
	return nil
}

// Workload returns one ledger row by name.
func (e *EphemeralStorageEvictor) Workload(name string) (Workload, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	w, ok := e.workloads[name]
	if !ok {
		return Workload{}, false
	}
	return *w, true
}

// Episodes returns the recorded pressure episodes.
func (e *EphemeralStorageEvictor) Episodes() []EpisodeRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return copyEpisodes(e.episodes)
}

func copyEpisodes(records []EpisodeRecord) []EpisodeRecord {
	out := make([]EpisodeRecord, len(records))
	for i, record := range records {
		out[i] = record
		out[i].Evicted = append([]string(nil), record.Evicted...)
	}
	return out
}

// ResetPressure closes the current episode and clears the evicted set.
func (e *EphemeralStorageEvictor) ResetPressure() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.endEpisodeLocked(e.now)
	e.clearEvictedLocked()
	e.pressure.Level = PressureNormal
	e.pressure.Usage = e.totalUsage
	e.pressure.SoftBytes = e.thresholds.SoftBytes
	e.pressure.HardBytes = e.thresholds.HardBytes
	e.pressure.Episode = 0
	e.pressure.Since = e.now
	return nil
}

const (
	snapshotMagic   = "ephemeral-storage-evictor"
	snapshotVersion = 1
)

type snapshotPayload struct {
	Thresholds     Thresholds      `json:"thresholds"`
	Workloads      []Workload      `json:"workloads"`
	TotalUsage     int64           `json:"total_usage"`
	Pressure       PressureReport  `json:"pressure"`
	Episodes       []EpisodeRecord `json:"episodes"`
	CurrentEpisode int             `json:"current_episode"`
	NextEpisode    int             `json:"next_episode"`
	Evicted        []string        `json:"evicted"`
}

type snapshotEnvelope struct {
	Magic   string `json:"magic"`
	Version int    `json:"version"`
	Digest  string `json:"digest"`
	Payload []byte `json:"payload"`
}

// Snapshot serialises the ledger together with the pressure state.
func (e *EphemeralStorageEvictor) Snapshot() ([]byte, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	names := make([]string, 0, len(e.workloads))
	for name := range e.workloads {
		names = append(names, name)
	}
	sort.Strings(names)

	workloads := make([]Workload, 0, len(names))
	for _, name := range names {
		workloads = append(workloads, *e.workloads[name])
	}

	evicted := make([]string, 0, len(e.evicted))
	for name := range e.evicted {
		evicted = append(evicted, name)
	}
	sort.Strings(evicted)

	report := e.pressure
	report.Usage = e.totalUsage
	report.SoftBytes = e.thresholds.SoftBytes
	report.HardBytes = e.thresholds.HardBytes
	report.Episode = e.currentEpisodeID

	payload := snapshotPayload{
		Thresholds:     e.thresholds,
		Workloads:      workloads,
		TotalUsage:     e.totalUsage,
		Pressure:       report,
		Episodes:       copyEpisodes(e.episodes),
		CurrentEpisode: e.currentEpisodeID,
		NextEpisode:    e.nextEpisodeID,
		Evicted:        evicted,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payloadBytes)
	return json.Marshal(snapshotEnvelope{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Digest:  hex.EncodeToString(digest[:]),
		Payload: payloadBytes,
	})
}

// Restore replaces the ledger from a snapshot payload.
func (e *EphemeralStorageEvictor) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	if envelope.Digest != hex.EncodeToString(digest[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	return e.restorePayloadLocked(payload)
}

func (e *EphemeralStorageEvictor) restorePayloadLocked(payload snapshotPayload) error {
	if !validThresholds(payload.Thresholds.SoftBytes, payload.Thresholds.HardBytes) {
		return ErrBadSnapshot
	}
	if len(payload.Workloads) > e.cfg.MaxWorkloads || len(payload.Episodes) > e.cfg.MaxEpisodes {
		return ErrBadSnapshot
	}

	workloads := make(map[string]*Workload, len(payload.Workloads))
	var total int64
	for _, row := range payload.Workloads {
		if strings.TrimSpace(row.Name) == "" || row.UsageBytes < 0 || !validQoS(row.QoS) {
			return ErrBadSnapshot
		}
		if _, exists := workloads[row.Name]; exists {
			return ErrBadSnapshot
		}
		if row.UsageBytes > math.MaxInt64-total {
			return ErrBadSnapshot
		}
		total += row.UsageBytes
		copied := row
		workloads[row.Name] = &copied
	}
	if total != payload.TotalUsage {
		return ErrBadSnapshot
	}

	report := payload.Pressure
	if !validPressureLevel(report.Level) ||
		report.Usage != total ||
		report.SoftBytes != payload.Thresholds.SoftBytes ||
		report.HardBytes != payload.Thresholds.HardBytes {
		return ErrBadSnapshot
	}

	episodeIDs := make(map[int]struct{}, len(payload.Episodes))
	maxEpisodeID := 0
	for _, record := range payload.Episodes {
		if record.ID <= 0 || !validPressureLevel(record.Level) {
			return ErrBadSnapshot
		}
		if _, exists := episodeIDs[record.ID]; exists {
			return ErrBadSnapshot
		}
		episodeIDs[record.ID] = struct{}{}
		if record.ID > maxEpisodeID {
			maxEpisodeID = record.ID
		}
		seenEvicted := make(map[string]struct{}, len(record.Evicted))
		for _, name := range record.Evicted {
			if _, exists := workloads[name]; !exists {
				return ErrBadSnapshot
			}
			if _, exists := seenEvicted[name]; exists {
				return ErrBadSnapshot
			}
			seenEvicted[name] = struct{}{}
		}
	}
	if payload.NextEpisode < 0 || (maxEpisodeID > 0 && payload.NextEpisode < maxEpisodeID) {
		return ErrBadSnapshot
	}
	if payload.CurrentEpisode == 0 {
		if report.Level != PressureNormal || report.Episode != 0 {
			return ErrBadSnapshot
		}
	} else {
		if report.Level == PressureNormal || report.Episode != payload.CurrentEpisode {
			return ErrBadSnapshot
		}
		if _, exists := episodeIDs[payload.CurrentEpisode]; !exists {
			return ErrBadSnapshot
		}
	}

	evicted := make(map[string]struct{}, len(payload.Evicted))
	for _, name := range payload.Evicted {
		if _, exists := workloads[name]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := evicted[name]; exists {
			return ErrBadSnapshot
		}
		if !workloads[name].Evicted {
			return ErrBadSnapshot
		}
		evicted[name] = struct{}{}
	}
	for name, row := range workloads {
		if row.Evicted {
			if _, exists := evicted[name]; !exists {
				return ErrBadSnapshot
			}
		}
	}

	e.thresholds = payload.Thresholds
	e.workloads = workloads
	e.totalUsage = total
	e.pressure = report
	e.episodes = copyEpisodes(payload.Episodes)
	e.currentEpisodeID = payload.CurrentEpisode
	e.nextEpisodeID = payload.NextEpisode
	e.evicted = evicted
	return nil
}

func validPressureLevel(level string) bool {
	switch level {
	case PressureNormal, PressureSoft, PressureHard, PressureRecovering:
		return true
	default:
		return false
	}
}
