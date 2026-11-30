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

type eventStream struct {
	version   int
	events    []Event
	snapshots []Snapshot
	commands  map[string]int
}

// AggregateEventStore keeps one append-only stream per aggregate.
type AggregateEventStore struct {
	cfg EventStoreConfig

	mu            sync.RWMutex
	streams       map[string]*eventStream
	snapshotTotal int
}

// NewAggregateEventStore builds an empty store with the given limits.
func NewAggregateEventStore(cfg EventStoreConfig) *AggregateEventStore {
	cfg.MaxEventsPerStream = nonNegative(cfg.MaxEventsPerStream)
	cfg.MaxEventsPerAppend = nonNegative(cfg.MaxEventsPerAppend)
	cfg.MaxSnapshots = nonNegative(cfg.MaxSnapshots)
	cfg.MaxStreams = nonNegative(cfg.MaxStreams)
	return &AggregateEventStore{
		cfg:     cfg,
		streams: make(map[string]*eventStream),
	}
}

func nonNegative(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

// CreateStream creates an empty stream at version zero.
func (s *AggregateEventStore) CreateStream(aggregateID string) error {
	if strings.TrimSpace(aggregateID) == "" {
		return ErrInvalidAggregateID
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureStreams()

	if _, exists := s.streams[aggregateID]; exists {
		return ErrStreamExists
	}
	if len(s.streams) >= s.cfg.MaxStreams {
		return ErrStreamLimit
	}

	s.streams[aggregateID] = &eventStream{
		commands: make(map[string]int),
	}
	return nil
}

// Append writes a batch when the expected version still matches.
func (s *AggregateEventStore) Append(aggregateID, commandID string, expectedVersion int, events []Event) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stream, exists := s.streams[aggregateID]
	if !exists {
		return 0, ErrStreamNotFound
	}

	if version, recorded := stream.commands[commandID]; recorded {
		return version, nil
	}
	if expectedVersion != stream.version {
		return 0, ErrVersionConflict
	}
	if len(events) == 0 {
		return 0, ErrAppendEmpty
	}
	if len(events) > s.cfg.MaxEventsPerAppend {
		return 0, ErrAppendBatchTooLarge
	}
	if stream.version+len(events) > s.cfg.MaxEventsPerStream {
		return 0, ErrStreamCapacity
	}

	appended := make([]Event, len(events))
	for i, event := range events {
		event.AggregateID = aggregateID
		event.Version = stream.version + i + 1
		appended[i] = event
	}

	stream.events = append(stream.events, appended...)
	stream.version += len(appended)
	stream.commands[commandID] = stream.version
	return stream.version, nil
}

// EventsAfter returns the retained events with a version above the argument.
func (s *AggregateEventStore) EventsAfter(aggregateID string, version int) ([]Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stream, exists := s.streams[aggregateID]
	if !exists {
		return nil, ErrStreamNotFound
	}

	events := make([]Event, 0, len(stream.events))
	for _, event := range stream.events {
		if event.Version > version {
			events = append(events, event)
		}
	}
	return events, nil
}

// StreamVersion reports the current version of a stream.
func (s *AggregateEventStore) StreamVersion(aggregateID string) (int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stream, exists := s.streams[aggregateID]
	if !exists {
		return 0, false
	}
	return stream.version, true
}

// Streams lists the aggregate identifiers held by the store.
func (s *AggregateEventStore) Streams() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := make([]string, 0, len(s.streams))
	for id := range s.streams {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// SaveSnapshot records a snapshot at the requested stream version.
func (s *AggregateEventStore) SaveSnapshot(aggregateID string, atVersion int) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stream, exists := s.streams[aggregateID]
	if !exists {
		return Snapshot{}, ErrStreamNotFound
	}
	if atVersion < 0 || atVersion > stream.version {
		return Snapshot{}, ErrSnapshotAhead
	}
	if s.snapshotTotal >= s.cfg.MaxSnapshots {
		return Snapshot{}, ErrSnapshotLimit
	}

	snapshot := Snapshot{
		AggregateID: aggregateID,
		Version:     atVersion,
		Events:      stream.eventsThrough(atVersion),
	}
	stream.snapshots = append(stream.snapshots, snapshot)
	s.snapshotTotal++
	return cloneSnapshot(snapshot), nil
}

// LoadSnapshot returns the newest snapshot of a stream.
func (s *AggregateEventStore) LoadSnapshot(aggregateID string) (Snapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stream, exists := s.streams[aggregateID]
	if !exists || len(stream.snapshots) == 0 {
		return Snapshot{}, false
	}
	return cloneSnapshot(stream.snapshots[len(stream.snapshots)-1]), true
}

// Truncate removes events already covered by the saved snapshot.
func (s *AggregateEventStore) Truncate(aggregateID string, upToVersion int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	stream, exists := s.streams[aggregateID]
	if !exists {
		return 0, ErrStreamNotFound
	}
	if upToVersion < 0 || upToVersion > stream.version {
		return 0, ErrTruncateRange
	}

	coveredThrough := 0
	if len(stream.snapshots) > 0 {
		coveredThrough = stream.snapshots[len(stream.snapshots)-1].Version
	}
	deleteThrough := upToVersion
	if deleteThrough > coveredThrough {
		deleteThrough = coveredThrough
	}

	removeCount := 0
	for removeCount < len(stream.events) && stream.events[removeCount].Version <= deleteThrough {
		removeCount++
	}
	if removeCount == 0 {
		return 0, nil
	}

	remaining := make([]Event, len(stream.events)-removeCount)
	copy(remaining, stream.events[removeCount:])
	stream.events = remaining
	return removeCount, nil
}

// Replay rebuilds a stream from its snapshot and the retained tail.
func (s *AggregateEventStore) Replay(aggregateID string) ([]Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stream, exists := s.streams[aggregateID]
	if !exists {
		return nil, ErrStreamNotFound
	}

	baseVersion := 0
	events := make([]Event, 0, stream.version)
	if len(stream.snapshots) > 0 {
		snapshot := stream.snapshots[len(stream.snapshots)-1]
		baseVersion = snapshot.Version
		events = cloneEvents(snapshot.Events)
	}
	for _, event := range stream.events {
		if event.Version > baseVersion {
			events = append(events, event)
		}
	}
	sort.Slice(events, func(i, j int) bool {
		return events[i].Version < events[j].Version
	})
	return events, nil
}

// CommandVersion returns the version first committed for a command identifier.
func (s *AggregateEventStore) CommandVersion(aggregateID, commandID string) (int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stream, exists := s.streams[aggregateID]
	if !exists {
		return 0, false
	}
	version, recorded := stream.commands[commandID]
	return version, recorded
}

type exportEnvelope struct {
	Format   string          `json:"format"`
	Checksum string          `json:"checksum"`
	Data     json.RawMessage `json:"data"`
}

type storePayload struct {
	Streams []streamPayload `json:"streams"`
}

type streamPayload struct {
	AggregateID string           `json:"aggregateId"`
	Version     int              `json:"version"`
	Events      []Event          `json:"events"`
	Snapshots   []Snapshot       `json:"snapshots"`
	Commands    []commandPayload `json:"commands"`
}

type commandPayload struct {
	CommandID string `json:"commandId"`
	Version   int    `json:"version"`
}

const storeExportFormat = "aggregate-event-store/v1"

// Export serialises the whole store for recovery.
func (s *AggregateEventStore) Export() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ids := make([]string, 0, len(s.streams))
	for id := range s.streams {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	payload := storePayload{Streams: make([]streamPayload, 0, len(ids))}
	for _, id := range ids {
		stream := s.streams[id]

		commandIDs := make([]string, 0, len(stream.commands))
		for commandID := range stream.commands {
			commandIDs = append(commandIDs, commandID)
		}
		sort.Strings(commandIDs)
		commands := make([]commandPayload, 0, len(commandIDs))
		for _, commandID := range commandIDs {
			commands = append(commands, commandPayload{
				CommandID: commandID,
				Version:   stream.commands[commandID],
			})
		}

		payload.Streams = append(payload.Streams, streamPayload{
			AggregateID: id,
			Version:     stream.version,
			Events:      cloneEvents(stream.events),
			Snapshots:   cloneSnapshots(stream.snapshots),
			Commands:    commands,
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadStoreSnapshot
	}
	sum := sha256.Sum256(data)
	return json.Marshal(exportEnvelope{
		Format:   storeExportFormat,
		Checksum: hex.EncodeToString(sum[:]),
		Data:     data,
	})
}

// Restore replaces the store content with a previously exported payload.
func (s *AggregateEventStore) Restore(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	payload, err := decodeStorePayload(data)
	if err != nil {
		return ErrBadStoreSnapshot
	}
	streams, snapshotTotal, err := s.buildRestoredStreams(payload)
	if err != nil {
		return ErrBadStoreSnapshot
	}

	for aggregateID, current := range s.streams {
		restored, exists := streams[aggregateID]
		if !exists || restored.version < current.version {
			return ErrRestoreRegression
		}
	}

	s.streams = streams
	s.snapshotTotal = snapshotTotal
	return nil
}

func decodeStorePayload(data []byte) (storePayload, error) {
	var envelope exportEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return storePayload{}, ErrBadStoreSnapshot
	}
	if envelope.Format != storeExportFormat || envelope.Checksum == "" || len(envelope.Data) == 0 {
		return storePayload{}, ErrBadStoreSnapshot
	}

	var payload storePayload
	if err := decodeStrict(envelope.Data, &payload); err != nil {
		return storePayload{}, ErrBadStoreSnapshot
	}
	canonical, err := json.Marshal(payload)
	if err != nil {
		return storePayload{}, ErrBadStoreSnapshot
	}
	sum := sha256.Sum256(canonical)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return storePayload{}, ErrBadStoreSnapshot
	}
	return payload, nil
}

func decodeStrict(data []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}

	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func (s *AggregateEventStore) buildRestoredStreams(payload storePayload) (map[string]*eventStream, int, error) {
	if len(payload.Streams) > s.cfg.MaxStreams {
		return nil, 0, ErrBadStoreSnapshot
	}

	streams := make(map[string]*eventStream, len(payload.Streams))
	snapshotTotal := 0
	for _, candidate := range payload.Streams {
		if strings.TrimSpace(candidate.AggregateID) == "" {
			return nil, 0, ErrBadStoreSnapshot
		}
		if _, exists := streams[candidate.AggregateID]; exists {
			return nil, 0, ErrBadStoreSnapshot
		}
		if candidate.Version < 0 || candidate.Version > s.cfg.MaxEventsPerStream {
			return nil, 0, ErrBadStoreSnapshot
		}
		if len(candidate.Events) > candidate.Version {
			return nil, 0, ErrBadStoreSnapshot
		}

		for i, event := range candidate.Events {
			if event.AggregateID != candidate.AggregateID ||
				event.Version <= 0 ||
				event.Version > candidate.Version {
				return nil, 0, ErrBadStoreSnapshot
			}
			if i > 0 && event.Version != candidate.Events[i-1].Version+1 {
				return nil, 0, ErrBadStoreSnapshot
			}
		}
		if len(candidate.Events) > 0 {
			firstVersion := candidate.Events[0].Version
			if firstVersion > 1 && !snapshotsCover(candidate.Snapshots, firstVersion-1) {
				return nil, 0, ErrBadStoreSnapshot
			}
			if candidate.Events[len(candidate.Events)-1].Version != candidate.Version {
				return nil, 0, ErrBadStoreSnapshot
			}
		} else if candidate.Version > 0 && !snapshotsCover(candidate.Snapshots, candidate.Version) {
			return nil, 0, ErrBadStoreSnapshot
		}

		snapshotTotal += len(candidate.Snapshots)
		if snapshotTotal > s.cfg.MaxSnapshots {
			return nil, 0, ErrBadStoreSnapshot
		}
		for _, snapshot := range candidate.Snapshots {
			if snapshot.AggregateID != candidate.AggregateID ||
				snapshot.Version < 0 ||
				snapshot.Version > candidate.Version ||
				len(snapshot.Events) != snapshot.Version {
				return nil, 0, ErrBadStoreSnapshot
			}
			for i, event := range snapshot.Events {
				if event.AggregateID != candidate.AggregateID || event.Version != i+1 {
					return nil, 0, ErrBadStoreSnapshot
				}
			}
		}

		commands := make(map[string]int, len(candidate.Commands))
		for _, command := range candidate.Commands {
			if _, exists := commands[command.CommandID]; exists ||
				command.Version <= 0 ||
				command.Version > candidate.Version {
				return nil, 0, ErrBadStoreSnapshot
			}
			commands[command.CommandID] = command.Version
		}

		streams[candidate.AggregateID] = &eventStream{
			version:   candidate.Version,
			events:    cloneEvents(candidate.Events),
			snapshots: cloneSnapshots(candidate.Snapshots),
			commands:  commands,
		}
	}
	return streams, snapshotTotal, nil
}

func snapshotsCover(snapshots []Snapshot, version int) bool {
	for _, snapshot := range snapshots {
		if snapshot.Version >= version {
			return true
		}
	}
	return false
}

// Stats reports the current occupancy of the store.
func (s *AggregateEventStore) Stats() StoreStats {
	s.mu.RLock()
	defer s.mu.RUnlock()

	stats := StoreStats{Streams: len(s.streams)}
	for _, stream := range s.streams {
		stats.Events += len(stream.events)
		stats.Snapshots += len(stream.snapshots)
		stats.Commands += len(stream.commands)
	}
	return stats
}

func (s *AggregateEventStore) ensureStreams() {
	if s.streams == nil {
		s.streams = make(map[string]*eventStream)
	}
}

func (stream *eventStream) eventsThrough(atVersion int) []Event {
	if atVersion <= 0 {
		return []Event{}
	}

	var upper *Snapshot
	for i := range stream.snapshots {
		snapshot := &stream.snapshots[i]
		if snapshot.Version >= atVersion && (upper == nil || snapshot.Version < upper.Version) {
			upper = snapshot
		}
	}
	if upper != nil && len(upper.Events) >= atVersion {
		return cloneEvents(upper.Events[:atVersion])
	}

	var base *Snapshot
	for i := range stream.snapshots {
		snapshot := &stream.snapshots[i]
		if snapshot.Version <= atVersion && (base == nil || snapshot.Version > base.Version) {
			base = snapshot
		}
	}

	baseVersion := 0
	events := make([]Event, 0, atVersion)
	if base != nil {
		baseVersion = base.Version
		events = cloneEvents(base.Events)
	}
	for _, event := range stream.events {
		if event.Version > baseVersion && event.Version <= atVersion {
			events = append(events, event)
		}
	}
	sort.Slice(events, func(i, j int) bool {
		return events[i].Version < events[j].Version
	})
	return events
}

func cloneEvents(events []Event) []Event {
	if events == nil {
		return nil
	}
	cloned := make([]Event, len(events))
	copy(cloned, events)
	return cloned
}

func cloneSnapshot(snapshot Snapshot) Snapshot {
	snapshot.Events = cloneEvents(snapshot.Events)
	return snapshot
}

func cloneSnapshots(snapshots []Snapshot) []Snapshot {
	if snapshots == nil {
		return nil
	}
	cloned := make([]Snapshot, len(snapshots))
	for i, snapshot := range snapshots {
		cloned[i] = cloneSnapshot(snapshot)
	}
	return cloned
}
