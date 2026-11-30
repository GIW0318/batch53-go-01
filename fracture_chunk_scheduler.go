package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidChunk     = errors.New("invalid chunk specification")
	ErrDuplicateChunk   = errors.New("chunk already registered")
	ErrUnknownChunk     = errors.New("unknown chunk")
	ErrUnknownDebris    = errors.New("unknown debris")
	ErrNegativeDamage   = errors.New("negative damage")
	ErrAlreadyFractured = errors.New("chunk already fractured")
	ErrParentMismatch   = errors.New("debris belongs to another chunk")
	ErrInvalidCount     = errors.New("invalid piece count")
	ErrInvalidLifetime  = errors.New("invalid debris lifetime")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Vec3 is a world space position.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// ChunkState is the lifecycle state of one fracture chunk.
type ChunkState string

const (
	ChunkIntact    ChunkState = "intact"
	ChunkDamaged   ChunkState = "damaged"
	ChunkFractured ChunkState = "fractured"
)

// ChunkSpec is the registered description of one chunk. A pre-generated child
// chunk points at its parent through ParentID.
type ChunkSpec struct {
	ID       string
	ParentID string
	HP       int
	Material string
	Layer    int
	Size     float64
	Position Vec3
}

// ChunkInfo is the read-only state of one chunk.
type ChunkInfo struct {
	ID       string
	ParentID string
	State    ChunkState
	HP       int
	Damage   int
	Material string
	Layer    int
	Size     float64
}

// DamageResult reports the outcome of one damage application.
type DamageResult struct {
	ChunkID  string
	State    ChunkState
	Spawned  int
	Absorbed int
}

// FractureResult reports the outcome of one explicit fracture.
type FractureResult struct {
	ChunkID string
	State   ChunkState
	Spawned int
}

// Debris is one spawned fracture piece.
type Debris struct {
	ID         string
	ChunkID    string
	Size       float64
	Position   Vec3
	LifetimeMs int
	ExpiresAt  int64
}

// SchedulerLimits carries the debris and body limits. A zero field falls back
// to the corresponding default.
type SchedulerLimits struct {
	MaxDebris     int
	MaxPerFrame   int
	MaxBodies     int
	MaxLifetimeMs int
}

const (
	DefaultMaxDebris     = 64
	DefaultMaxPerFrame   = 8
	DefaultMaxBodies     = 32
	DefaultMaxLifetimeMs = 5000

	HardMaxDebris     = 512
	HardMaxPerFrame   = 32
	HardMaxBodies     = 256
	HardMaxLifetimeMs = 60000
)

// BudgetReport is the read-only usage summary of the scheduler.
type BudgetReport struct {
	Debris          int
	Bodies          int
	ChunksFractured int
	SpawnedTotal    int
	Remaining       int
}

// FractureChunkScheduler manages pre-fractured chunks and their debris.
type FractureChunkScheduler struct{}

// NewFractureChunkScheduler creates a scheduler, filling every zero limit with
// its documented default.
func NewFractureChunkScheduler(cfg SchedulerLimits) *FractureChunkScheduler {
	return &FractureChunkScheduler{}
}

// Limits returns the effective debris and body limits.
func (s *FractureChunkScheduler) Limits() SchedulerLimits {
	return SchedulerLimits{}
}

// RegisterChunk adds one chunk or pre-generated child chunk.
func (s *FractureChunkScheduler) RegisterChunk(spec ChunkSpec) error {
	return errNotImplemented
}

// ApplyDamage accumulates damage on a chunk and fractures it when the
// threshold is reached.
func (s *FractureChunkScheduler) ApplyDamage(chunkID string, amount int) (DamageResult, error) {
	return DamageResult{}, errNotImplemented
}

// Fracture forces a chunk to fracture.
func (s *FractureChunkScheduler) Fracture(chunkID string) (FractureResult, error) {
	return FractureResult{}, errNotImplemented
}

// SpawnDebris spawns debris pieces for a chunk.
func (s *FractureChunkScheduler) SpawnDebris(chunkID string, count, lifetimeMs int, nowMs int64) (int, error) {
	return 0, errNotImplemented
}

// MergePieces merges two or more debris pieces of the same chunk.
func (s *FractureChunkScheduler) MergePieces(ids []string) (Debris, error) {
	return Debris{}, errNotImplemented
}

// ExpireDebris removes every debris whose lifetime has elapsed.
func (s *FractureChunkScheduler) ExpireDebris(nowMs int64) int {
	return 0
}

// QueryState returns the lifecycle state of one chunk.
func (s *FractureChunkScheduler) QueryState(chunkID string) (ChunkState, error) {
	return "", errNotImplemented
}

// ChunkInfo returns the read-only state of one chunk.
func (s *FractureChunkScheduler) ChunkInfo(chunkID string) (ChunkInfo, bool) {
	return ChunkInfo{}, false
}

// DebrisFor returns the live debris of one chunk ordered by id.
func (s *FractureChunkScheduler) DebrisFor(chunkID string) []Debris {
	return nil
}

// Budget returns the current usage summary.
func (s *FractureChunkScheduler) Budget() BudgetReport {
	return BudgetReport{}
}

// Snapshot serialises damage, states, debris and counters.
func (s *FractureChunkScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the current state with a previously taken snapshot.
func (s *FractureChunkScheduler) Restore(data []byte) error {
	return errNotImplemented
}
