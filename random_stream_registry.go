package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidDomain      = errors.New("invalid stream domain")
	ErrInvalidOwner       = errors.New("invalid stream owner")
	ErrInvalidCount       = errors.New("invalid draw count")
	ErrInvalidCap         = errors.New("invalid draw cap")
	ErrInvalidLabel       = errors.New("invalid checkpoint label")
	ErrStreamNotFound     = errors.New("stream not found")
	ErrStreamInvalid      = errors.New("stream invalidated by rollback")
	ErrStreamCap          = errors.New("stream limit reached")
	ErrDrawCapReached     = errors.New("draw cap reached")
	ErrCheckpointNotFound = errors.New("checkpoint not found")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// StreamID identifies one random stream.
type StreamID string

// CheckpointID identifies one checkpoint of the result streams.
type CheckpointID string

// Well known stream domains. Battle, loot and spawn are result streams;
// presentation streams never take part in a rollback.
const (
	DomainBattle       = "battle"
	DomainLoot         = "loot"
	DomainSpawn        = "spawn"
	DomainPresentation = "presentation"
)

// StreamInfo is the registry visible description of a stream.
type StreamInfo struct {
	ID      StreamID
	Domain  string
	Owner   string
	Parent  StreamID
	Counter uint64
	Draws   int
}

// StreamState is the detailed state of a single stream.
type StreamState struct {
	ID      StreamID
	Domain  string
	Owner   string
	Counter uint64
	Draws   int
	DrawCap int
	Invalid bool
}

// StreamRegistry stores streams, counters, checkpoints and invalidation marks.
type StreamRegistry struct {
	maxStreams int
}

// NewStreamRegistry builds an empty registry with the given stream limit.
func NewStreamRegistry(maxStreams int) *StreamRegistry {
	return &StreamRegistry{maxStreams: maxStreams}
}

// OpenStream creates an independent random stream for a domain and owner.
func (r *StreamRegistry) OpenStream(domain, owner string, seed uint64) (StreamID, error) {
	return "", errNotImplemented
}

// Fork creates a child stream without advancing the parent position.
func (r *StreamRegistry) Fork(parent StreamID, childDomain string) (StreamID, error) {
	return "", errNotImplemented
}

// Draw returns n values and advances the stream counter by n.
func (r *StreamRegistry) Draw(stream StreamID, n int) ([]uint64, error) {
	return nil, errNotImplemented
}

// DrawIntn returns one value in [0,n) and advances the stream by one.
func (r *StreamRegistry) DrawIntn(stream StreamID, n int) (int, error) {
	return 0, errNotImplemented
}

// Checkpoint records the counters and the set of the result streams.
func (r *StreamRegistry) Checkpoint(label string) (CheckpointID, error) {
	return "", errNotImplemented
}

// Rollback restores the result streams covered by the checkpoint.
func (r *StreamRegistry) Rollback(checkpoint CheckpointID) error {
	return errNotImplemented
}

// Release drops a stream from the registry.
func (r *StreamRegistry) Release(stream StreamID) error {
	return errNotImplemented
}

// State reports the detailed state of one stream.
func (r *StreamRegistry) State(stream StreamID) (StreamState, error) {
	return StreamState{}, errNotImplemented
}

// Streams lists the streams of a domain ordered by identifier.
func (r *StreamRegistry) Streams(domain string) ([]StreamInfo, error) {
	return nil, errNotImplemented
}

// SetDrawCap limits how many values a stream may produce in total.
func (r *StreamRegistry) SetDrawCap(stream StreamID, max int) error {
	return errNotImplemented
}

// Snapshot serialises streams, counters, checkpoints and invalidation marks.
func (r *StreamRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the registry from a snapshot payload.
func (r *StreamRegistry) Restore(data []byte) error {
	return errNotImplemented
}
