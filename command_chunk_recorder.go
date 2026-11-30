package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPass     = errors.New("invalid render pass")
	ErrInvalidState    = errors.New("invalid render state")
	ErrStateDepth      = errors.New("state stack depth exceeded")
	ErrChunkNotFound   = errors.New("chunk not found")
	ErrChunkLimit      = errors.New("chunk limit reached")
	ErrFrameLimit      = errors.New("per frame chunk limit reached")
	ErrNotRecording    = errors.New("chunk is not recording")
	ErrNotSealed       = errors.New("chunk is not sealed")
	ErrInvalidPhase    = errors.New("chunk phase does not allow the operation")
	ErrInvalidChunk    = errors.New("chunk has been invalidated")
	ErrEmptyChunk      = errors.New("chunk contains no draw calls")
	ErrInvalidQueue    = errors.New("invalid submission queue")
	ErrStaleResource   = errors.New("stale resource generation")
	ErrInvalidResource = errors.New("invalid resource reference")
	ErrInvalidSlot     = errors.New("resource slot out of range")
	ErrInvalidDraw     = errors.New("invalid draw call")
	ErrDrawLimit       = errors.New("draw call limit reached")
	ErrReasonRequired  = errors.New("invalidation reason required")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Chunk phases reported by Query and Stats.
const (
	PhaseRecording = "recording"
	PhaseSealed    = "sealed"
	PhaseSubmitted = "submitted"
	PhaseRetired   = "retired"
	PhaseInvalid   = "invalid"
)

// Defaults applied when the recorder configuration leaves a field unset.
const (
	DefaultMaxChunks         = 256
	DefaultMaxChunksPerFrame = 32
	DefaultMaxDrawsPerChunk  = 1024
	DefaultMaxSlots          = 8
	DefaultMaxStateDepth     = 8
	HardMaxChunks            = 4096
	HardMaxChunksPerFrame    = 128
	HardMaxDrawsPerChunk     = 4096
	HardMaxSlots             = 16
	HardMaxStateDepth        = 16
)

// ChunkID identifies one recorded command chunk.
type ChunkID string

// StateKey is a render state declaration inherited by a chunk.
type StateKey struct {
	BlendMode  int
	DepthWrite bool
	CullMode   int
}

// ResourceRef points at one version of a rendering resource.
type ResourceRef struct {
	Name       string
	Generation uint64
	Kind       string
}

// DrawCall is one recorded draw command.
type DrawCall struct {
	Vertices  int
	Instances int
	Slot      int
}

// ChunkInfo is the summary returned when a chunk is sealed.
type ChunkInfo struct {
	ID        ChunkID
	Pass      string
	Draws     int
	Resources int
	Queue     string
}

// ChunkState is the stored description of one command chunk.
type ChunkState struct {
	ID        ChunkID
	Pass      string
	Phase     string
	Base      StateKey
	State     StateKey
	Draws     int
	Resources []ResourceRef
	Queue     string
	Reason    string
	Frame     int
}

// ChunkStats aggregates the recorder contents.
type ChunkStats struct {
	Recording int
	Sealed    int
	Submitted int
	Retired   int
	Invalid   int
	Draws     int
	Frame     int
}

// RecorderConfig carries the hard limits of the recorder.
type RecorderConfig struct {
	MaxChunks         int
	MaxChunksPerFrame int
	MaxDrawsPerChunk  int
	MaxSlots          int
	MaxStateDepth     int
}

// CommandChunkRecorder owns the command chunks and the resource generations.
type CommandChunkRecorder struct {
	mu  sync.Mutex
	cfg RecorderConfig
}

// NewCommandChunkRecorder builds an empty recorder with the given limits.
func NewCommandChunkRecorder(cfg RecorderConfig) *CommandChunkRecorder {
	return &CommandChunkRecorder{cfg: cfg}
}

// Config returns the effective hard limits of the recorder.
func (r *CommandChunkRecorder) Config() RecorderConfig {
	return RecorderConfig{}
}

// BeginFrame closes the previous recording frame and returns the new number.
func (r *CommandChunkRecorder) BeginFrame() int {
	return 0
}

// RegisterResource publishes a resource generation for binding checks.
func (r *CommandChunkRecorder) RegisterResource(name string, generation uint64) error {
	return errNotImplemented
}

// BeginChunk opens a chunk that inherits exactly the supplied base state.
func (r *CommandChunkRecorder) BeginChunk(pass string, base StateKey) (ChunkID, error) {
	return "", errNotImplemented
}

// SetState replaces the current state of a recording chunk.
func (r *CommandChunkRecorder) SetState(chunk ChunkID, state StateKey) error {
	return errNotImplemented
}

// BindResource binds a resource reference to one slot of a recording chunk.
func (r *CommandChunkRecorder) BindResource(chunk ChunkID, slot int, res ResourceRef) error {
	return errNotImplemented
}

// RecordDraw appends one draw call to a recording chunk.
func (r *CommandChunkRecorder) RecordDraw(chunk ChunkID, draw DrawCall) error {
	return errNotImplemented
}

// EndChunk seals a recording chunk and returns its summary.
func (r *CommandChunkRecorder) EndChunk(chunk ChunkID) (ChunkInfo, error) {
	return ChunkInfo{}, errNotImplemented
}

// Reuse moves a retired chunk back to recording with an empty draw list.
func (r *CommandChunkRecorder) Reuse(chunk ChunkID) error {
	return errNotImplemented
}

// Retire releases a sealed, submitted or invalid chunk identifier.
func (r *CommandChunkRecorder) Retire(chunk ChunkID) error {
	return errNotImplemented
}

// Invalidate marks a chunk unusable and records the reason.
func (r *CommandChunkRecorder) Invalidate(chunk ChunkID, reason string) error {
	return errNotImplemented
}

// Submit enqueues a sealed chunk on one submission queue.
func (r *CommandChunkRecorder) Submit(chunk ChunkID, queue string) error {
	return errNotImplemented
}

// Stats reports the aggregate chunk counters.
func (r *CommandChunkRecorder) Stats() ChunkStats {
	return ChunkStats{}
}

// Query returns the stored state of one chunk.
func (r *CommandChunkRecorder) Query(chunk ChunkID) (ChunkState, error) {
	return ChunkState{}, errNotImplemented
}

// Snapshot serialises the chunk table, resource generations and submission order.
func (r *CommandChunkRecorder) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the recorder state from a snapshot payload.
func (r *CommandChunkRecorder) Restore(data []byte) error {
	return errNotImplemented
}
