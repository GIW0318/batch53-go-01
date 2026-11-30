package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidAggregateID  = errors.New("invalid aggregate id")
	ErrStreamExists        = errors.New("stream already exists")
	ErrStreamNotFound      = errors.New("stream not found")
	ErrVersionConflict     = errors.New("expected version conflict")
	ErrAppendEmpty         = errors.New("append batch is empty")
	ErrAppendBatchTooLarge = errors.New("append batch exceeds limit")
	ErrStreamCapacity      = errors.New("stream event capacity reached")
	ErrStreamLimit         = errors.New("stream count limit reached")
	ErrSnapshotLimit       = errors.New("snapshot count limit reached")
	ErrSnapshotAhead       = errors.New("snapshot version exceeds stream version")
	ErrNoSnapshot          = errors.New("no snapshot for stream")
	ErrTruncateRange       = errors.New("truncate range invalid")
	ErrRestoreRegression   = errors.New("restore would move stream version backwards")
	ErrBadStoreSnapshot    = errors.New("malformed store payload")
)

// Per-stream lifecycle states reported by the store.
const (
	StreamStateNew         = "new"
	StreamStateAppending   = "appending"
	StreamStateConflicted  = "conflict"
	StreamStateSnapshotted = "snapshotted"
)

// EventStoreConfig carries the hard limits of the store.
type EventStoreConfig struct {
	MaxEventsPerStream int
	MaxEventsPerAppend int
	MaxSnapshots       int
	MaxStreams         int
}

// Event is one immutable fact inside an aggregate stream.
type Event struct {
	AggregateID string
	Version     int
	Kind        string
	Payload     string
}

// Snapshot captures the stream version and the events covered by it.
type Snapshot struct {
	AggregateID string
	Version     int
	Events      []Event
}

// StoreStats reports the occupancy of the store.
type StoreStats struct {
	Streams   int
	Events    int
	Snapshots int
	Commands  int
}

// AggregateEventStore keeps one append-only stream per aggregate.
type AggregateEventStore struct {
	cfg EventStoreConfig
}

// NewAggregateEventStore builds an empty store with the given limits.
func NewAggregateEventStore(cfg EventStoreConfig) *AggregateEventStore {
	return &AggregateEventStore{cfg: cfg}
}

// CreateStream creates an empty stream at version zero.
func (s *AggregateEventStore) CreateStream(aggregateID string) error {
	return errNotImplemented
}

// Append writes a batch when the expected version still matches.
func (s *AggregateEventStore) Append(aggregateID, commandID string, expectedVersion int, events []Event) (int, error) {
	return 0, errNotImplemented
}

// EventsAfter returns the retained events with a version above the argument.
func (s *AggregateEventStore) EventsAfter(aggregateID string, version int) ([]Event, error) {
	return nil, errNotImplemented
}

// StreamVersion reports the current version of a stream.
func (s *AggregateEventStore) StreamVersion(aggregateID string) (int, bool) {
	return 0, false
}

// Streams lists the aggregate identifiers held by the store.
func (s *AggregateEventStore) Streams() []string {
	return nil
}

// SaveSnapshot records a snapshot at the requested stream version.
func (s *AggregateEventStore) SaveSnapshot(aggregateID string, atVersion int) (Snapshot, error) {
	return Snapshot{}, errNotImplemented
}

// LoadSnapshot returns the newest snapshot of a stream.
func (s *AggregateEventStore) LoadSnapshot(aggregateID string) (Snapshot, bool) {
	return Snapshot{}, false
}

// Truncate removes events already covered by the saved snapshot.
func (s *AggregateEventStore) Truncate(aggregateID string, upToVersion int) (int, error) {
	return 0, errNotImplemented
}

// Replay rebuilds a stream from its snapshot and the retained tail.
func (s *AggregateEventStore) Replay(aggregateID string) ([]Event, error) {
	return nil, errNotImplemented
}

// CommandVersion returns the version first committed for a command identifier.
func (s *AggregateEventStore) CommandVersion(aggregateID, commandID string) (int, bool) {
	return 0, false
}

// Export serialises the whole store for recovery.
func (s *AggregateEventStore) Export() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the store content with a previously exported payload.
func (s *AggregateEventStore) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports the current occupancy of the store.
func (s *AggregateEventStore) Stats() StoreStats {
	return StoreStats{}
}
