package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
	cfg EvictorConfig
}

// NewEphemeralStorageEvictor builds an empty ledger with the given defaults.
func NewEphemeralStorageEvictor(cfg EvictorConfig) *EphemeralStorageEvictor {
	return &EphemeralStorageEvictor{cfg: cfg}
}

// SetNow injects the clock used by pressure evaluation and grace checks.
func (e *EphemeralStorageEvictor) SetNow(now time.Time) {
}

// ReportUsage merges one workload usage sample into the per-workload ledger.
func (e *EphemeralStorageEvictor) ReportUsage(name, qos string, bytes, seq int64) error {
	return errNotImplemented
}

// SetThresholds replaces the soft and hard watermarks.
func (e *EphemeralStorageEvictor) SetThresholds(soft, hard int64) error {
	return errNotImplemented
}

// Thresholds returns the active watermarks.
func (e *EphemeralStorageEvictor) Thresholds() Thresholds {
	return Thresholds{}
}

// Evaluate samples the ledger and moves the pressure state machine.
func (e *EphemeralStorageEvictor) Evaluate() (PressureReport, error) {
	return PressureReport{}, errNotImplemented
}

// Pressure returns the last evaluated pressure band.
func (e *EphemeralStorageEvictor) Pressure() (PressureReport, error) {
	return PressureReport{}, errNotImplemented
}

// EvictionCandidates lists the workloads ordered for the current band.
func (e *EphemeralStorageEvictor) EvictionCandidates() ([]Candidate, error) {
	return nil, errNotImplemented
}

// Evict removes one workload from the available capacity.
func (e *EphemeralStorageEvictor) Evict(name string) (EvictionResult, error) {
	return EvictionResult{}, errNotImplemented
}

// RegisterReclaim records reclaimed bytes for an evicted workload.
func (e *EphemeralStorageEvictor) RegisterReclaim(name string, bytes int64) error {
	return errNotImplemented
}

// SetGrace arms the grace period of one workload.
func (e *EphemeralStorageEvictor) SetGrace(name string, d time.Duration) error {
	return errNotImplemented
}

// Workload returns one ledger row by name.
func (e *EphemeralStorageEvictor) Workload(name string) (Workload, bool) {
	return Workload{}, false
}

// Episodes returns the recorded pressure episodes.
func (e *EphemeralStorageEvictor) Episodes() []EpisodeRecord {
	return nil
}

// ResetPressure closes the current episode and clears the evicted set.
func (e *EphemeralStorageEvictor) ResetPressure() error {
	return errNotImplemented
}

// Snapshot serialises the ledger together with the pressure state.
func (e *EphemeralStorageEvictor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (e *EphemeralStorageEvictor) Restore(data []byte) error {
	return errNotImplemented
}
