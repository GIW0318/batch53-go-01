package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidID        = errors.New("invalid container id")
	ErrInvalidImage     = errors.New("invalid container image")
	ErrContainerExists  = errors.New("container already exists")
	ErrContainerMissing = errors.New("container not found")
	ErrDeleted          = errors.New("container already deleted")
	ErrStillRunning     = errors.New("container is still running")
	ErrNotRunning       = errors.New("container is not running")
	ErrContainerLimit   = errors.New("container limit reached")
	ErrGenerationLimit  = errors.New("generation span exceeded")
	ErrStartFailed      = errors.New("container start failed")
	ErrStopFailed       = errors.New("container stop failed")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// ContainerState is the lifecycle position of one container record.
type ContainerState string

const (
	StateCreated ContainerState = "created"
	StateRunning ContainerState = "running"
	StateStopped ContainerState = "stopped"
	StateDeleted ContainerState = "deleted"
	StateFailed  ContainerState = "failed"
)

// MachineOptions carries the hard limits of the lifecycle machine.
type MachineOptions struct {
	MaxContainers     int
	MaxGenerationSpan uint64
}

// ContainerRecord is the observable description of one container.
type ContainerRecord struct {
	ID         string
	Image      string
	State      ContainerState
	Generation uint64
	HandleID   string
}

// StopResult reports how a stop request ended.
type StopResult struct {
	ID         string
	State      ContainerState
	Generation uint64
	Graceful   bool
	Forced     bool
}

// DeleteResult reports the tombstone of a removed container.
type DeleteResult struct {
	ID         string
	Generation uint64
}

// ContainerRuntime is the runtime side of the lifecycle machine. Spawn starts
// one process for the container identifier and returns its handle, Signal asks
// the process to terminate gracefully or forcefully, and Probe reports whether
// an existing handle is still alive.
type ContainerRuntime interface {
	Spawn(id string) (string, error)
	Signal(handle string, force bool) error
	Probe(handle string) (bool, error)
}

// containerEntry is the internal record. The lock serialises every lifecycle
// transition for one container so its generation can never regress or fork.
type containerEntry struct {
	mu sync.Mutex

	ID         string
	Image      string
	State      ContainerState
	Generation uint64
	HandleID   string
	Deleted    bool
}

func (e *containerEntry) record() ContainerRecord {
	return ContainerRecord{
		ID:         e.ID,
		Image:      e.Image,
		State:      e.State,
		Generation: e.Generation,
		HandleID:   e.HandleID,
	}
}

// ContainerLifecycleMachine advances containers through creation, running,
// stopped and deleted states while keeping one process per generation.
type ContainerLifecycleMachine struct {
	indexMu sync.RWMutex
	opts    MachineOptions
	runtime ContainerRuntime
	entries map[string]*containerEntry
}

// NewContainerLifecycleMachine builds an empty machine with the given limits.
func NewContainerLifecycleMachine(opts MachineOptions, runtime ContainerRuntime) *ContainerLifecycleMachine {
	return &ContainerLifecycleMachine{
		opts:    opts,
		runtime: runtime,
		entries: make(map[string]*containerEntry),
	}
}

// Create registers a fresh container record in the created state.
func (m *ContainerLifecycleMachine) Create(id, image string) (ContainerRecord, error) {
	if strings.TrimSpace(id) == "" {
		return ContainerRecord{}, ErrInvalidID
	}
	if strings.TrimSpace(image) == "" {
		return ContainerRecord{}, ErrInvalidImage
	}

	m.indexMu.Lock()
	defer m.indexMu.Unlock()

	// Tombstones are retained: a deleted identifier can never be recreated to
	// dodge the container or generation limits.
	if _, exists := m.entries[id]; exists {
		return ContainerRecord{}, ErrContainerExists
	}

	live := 0
	for _, entry := range m.entries {
		if !entry.Deleted {
			live++
		}
	}
	if m.opts.MaxContainers > 0 && live >= m.opts.MaxContainers {
		return ContainerRecord{}, ErrContainerLimit
	}

	entry := &containerEntry{
		ID:         id,
		Image:      image,
		State:      StateCreated,
		Generation: 1,
	}
	m.entries[id] = entry
	return entry.record(), nil
}

// lookup returns the entry for id. A deleted entry yields ErrDeleted, an
// unknown identifier yields ErrContainerMissing.
func (m *ContainerLifecycleMachine) lookup(id string) (*containerEntry, error) {
	m.indexMu.RLock()
	entry, ok := m.entries[id]
	m.indexMu.RUnlock()
	if !ok {
		return nil, ErrContainerMissing
	}
	if entry.Deleted {
		return nil, ErrDeleted
	}
	return entry, nil
}

// Start moves a created or stopped container into a new running generation.
func (m *ContainerLifecycleMachine) Start(id string) (ContainerRecord, error) {
	entry, err := m.lookup(id)
	if err != nil {
		return ContainerRecord{}, err
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	// Idempotent while running: never spawn a second process.
	if entry.State == StateRunning {
		return entry.record(), nil
	}
	if entry.State != StateCreated && entry.State != StateStopped {
		return entry.record(), ErrStartFailed
	}

	nextGeneration := entry.Generation
	if entry.State == StateStopped {
		nextGeneration = entry.Generation + 1
		if m.opts.MaxGenerationSpan > 0 && nextGeneration > m.opts.MaxGenerationSpan {
			return entry.record(), ErrGenerationLimit
		}
	}

	handle, spawnErr := m.runtime.Spawn(id)
	if spawnErr != nil {
		entry.State = StateFailed
		entry.HandleID = ""
		return entry.record(), errors.Join(ErrStartFailed, spawnErr)
	}
	// A runtime that reports success without a handle cannot be trusted: never
	// record a running process we cannot later signal or probe.
	if handle == "" {
		entry.State = StateFailed
		entry.HandleID = ""
		return entry.record(), ErrStartFailed
	}

	entry.HandleID = handle
	entry.Generation = nextGeneration
	entry.State = StateRunning
	return entry.record(), nil
}

// Stop ends the running process, gracefully first and forcefully if needed.
func (m *ContainerLifecycleMachine) Stop(id string) (StopResult, error) {
	entry, err := m.lookup(id)
	if err != nil {
		return StopResult{}, err
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	result := func(graceful, forced bool) StopResult {
		return StopResult{
			ID:         entry.ID,
			State:      entry.State,
			Generation: entry.Generation,
			Graceful:   graceful,
			Forced:     forced,
		}
	}

	// Idempotent: an already stopped container succeeds without touching the
	// runtime, so repeated stop requests cannot trample one another.
	if entry.State == StateStopped {
		return result(false, false), nil
	}
	if entry.State != StateRunning {
		return StopResult{}, ErrNotRunning
	}
	// Defensive: a running record without a handle cannot be signalled; let
	// Reconcile correct it rather than inventing a process.
	if entry.HandleID == "" {
		return StopResult{}, ErrNotRunning
	}

	if signalErr := m.runtime.Signal(entry.HandleID, false); signalErr != nil {
		if forceErr := m.runtime.Signal(entry.HandleID, true); forceErr != nil {
			return StopResult{}, errors.Join(ErrStopFailed, forceErr)
		}
		entry.State = StateStopped
		entry.HandleID = ""
		return result(false, true), nil
	}

	entry.State = StateStopped
	entry.HandleID = ""
	return result(true, false), nil
}

// Delete removes a non-running container and keeps its tombstone.
func (m *ContainerLifecycleMachine) Delete(id string) (DeleteResult, error) {
	m.indexMu.RLock()
	entry, ok := m.entries[id]
	m.indexMu.RUnlock()
	if !ok {
		return DeleteResult{}, ErrContainerMissing
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	// Idempotent for an already deleted identifier: repeated delete requests
	// return the same tombstone instead of racing and failing.
	if entry.Deleted {
		return DeleteResult{ID: entry.ID, Generation: entry.Generation}, nil
	}
	if entry.State == StateRunning {
		return DeleteResult{}, ErrStillRunning
	}

	entry.Deleted = true
	entry.State = StateDeleted
	entry.HandleID = ""
	return DeleteResult{ID: entry.ID, Generation: entry.Generation}, nil
}

// Status returns the current record of one container.
func (m *ContainerLifecycleMachine) Status(id string) (ContainerRecord, error) {
	entry, err := m.lookup(id)
	if err != nil {
		return ContainerRecord{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.record(), nil
}

// List returns every live container ordered by identifier.
func (m *ContainerLifecycleMachine) List() []ContainerRecord {
	m.indexMu.RLock()
	entries := make([]*containerEntry, 0, len(m.entries))
	for _, entry := range m.entries {
		entries = append(entries, entry)
	}
	m.indexMu.RUnlock()

	records := make([]ContainerRecord, 0, len(entries))
	for _, entry := range entries {
		entry.mu.Lock()
		if !entry.Deleted {
			records = append(records, entry.record())
		}
		entry.mu.Unlock()
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].ID < records[j].ID
	})
	return records
}

// Reconcile corrects the recorded state from a runtime probe of the handle.
func (m *ContainerLifecycleMachine) Reconcile(id string) (ContainerRecord, error) {
	entry, err := m.lookup(id)
	if err != nil {
		return ContainerRecord{}, err
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	// Only a supposedly running process needs a probe; other states are taken
	// at face value.
	if entry.State != StateRunning {
		return entry.record(), nil
	}
	// A lost handle can never be re-started from a probe: mark the record
	// stopped instead of claiming a process we cannot reach.
	if entry.HandleID == "" {
		entry.State = StateStopped
		return entry.record(), nil
	}

	alive, probeErr := m.runtime.Probe(entry.HandleID)
	if probeErr != nil || !alive {
		// A failed or negative probe must never leave the container marked
		// running, so billing stops even when the runtime cannot confirm it.
		entry.State = StateStopped
		entry.HandleID = ""
	}
	return entry.record(), nil
}

// snapshotEntry is the persisted form of one record or tombstone.
type snapshotEntry struct {
	ID         string         `json:"id"`
	Image      string         `json:"image"`
	State      ContainerState `json:"state"`
	Generation uint64         `json:"generation"`
	HandleID   string         `json:"handle_id"`
	Deleted    bool           `json:"deleted"`
}

type snapshotPayload struct {
	Entries []snapshotEntry `json:"entries"`
}

// Snapshot serialises every record and tombstone. The payload is built from a
// single locked read so it can never observe a half-applied transition.
func (m *ContainerLifecycleMachine) Snapshot() ([]byte, error) {
	m.indexMu.RLock()
	payload := snapshotPayload{Entries: make([]snapshotEntry, 0, len(m.entries))}
	for _, entry := range m.entries {
		entry.mu.Lock()
		payload.Entries = append(payload.Entries, snapshotEntry{
			ID:         entry.ID,
			Image:      entry.Image,
			State:      entry.State,
			Generation: entry.Generation,
			HandleID:   entry.HandleID,
			Deleted:    entry.Deleted,
		})
		entry.mu.Unlock()
	}
	m.indexMu.RUnlock()

	sort.Slice(payload.Entries, func(i, j int) bool {
		return payload.Entries[i].ID < payload.Entries[j].ID
	})

	data, err := json.Marshal(&payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the machine state from a snapshot payload. The whole payload
// is decoded and validated before any state is touched, so a malformed payload
// leaves the current records intact. No container is spawned on restore.
func (m *ContainerLifecycleMachine) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if decoder.More() {
		return ErrBadSnapshot
	}

	next := make(map[string]*containerEntry, len(payload.Entries))
	for _, item := range payload.Entries {
		if strings.TrimSpace(item.ID) == "" || item.Generation < 1 {
			return ErrBadSnapshot
		}
		if _, duplicate := next[item.ID]; duplicate {
			return ErrBadSnapshot
		}
		switch item.State {
		case StateCreated, StateRunning, StateStopped, StateDeleted, StateFailed:
		default:
			return ErrBadSnapshot
		}
		if item.Deleted && item.State != StateDeleted {
			return ErrBadSnapshot
		}
		next[item.ID] = &containerEntry{
			ID:         item.ID,
			Image:      item.Image,
			State:      item.State,
			Generation: item.Generation,
			HandleID:   item.HandleID,
			Deleted:    item.Deleted,
		}
	}

	m.indexMu.Lock()
	m.entries = next
	m.indexMu.Unlock()
	return nil
}
