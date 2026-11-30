package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// ContainerLifecycleMachine advances containers through creation, running,
// stopped and deleted states while keeping one process per generation.
type ContainerLifecycleMachine struct {
	mu      sync.Mutex
	opts    MachineOptions
	runtime ContainerRuntime
}

// NewContainerLifecycleMachine builds an empty machine with the given limits.
func NewContainerLifecycleMachine(opts MachineOptions, runtime ContainerRuntime) *ContainerLifecycleMachine {
	return &ContainerLifecycleMachine{opts: opts, runtime: runtime}
}

// Create registers a fresh container record in the created state.
func (m *ContainerLifecycleMachine) Create(id, image string) (ContainerRecord, error) {
	return ContainerRecord{}, errNotImplemented
}

// Start moves a created or stopped container into a new running generation.
func (m *ContainerLifecycleMachine) Start(id string) (ContainerRecord, error) {
	return ContainerRecord{}, errNotImplemented
}

// Stop ends the running process, gracefully first and forcefully if needed.
func (m *ContainerLifecycleMachine) Stop(id string) (StopResult, error) {
	return StopResult{}, errNotImplemented
}

// Delete removes a non-running container and keeps its tombstone.
func (m *ContainerLifecycleMachine) Delete(id string) (DeleteResult, error) {
	return DeleteResult{}, errNotImplemented
}

// Status returns the current record of one container.
func (m *ContainerLifecycleMachine) Status(id string) (ContainerRecord, error) {
	return ContainerRecord{}, errNotImplemented
}

// List returns every live container ordered by identifier.
func (m *ContainerLifecycleMachine) List() []ContainerRecord {
	return nil
}

// Reconcile corrects the recorded state from a runtime probe of the handle.
func (m *ContainerLifecycleMachine) Reconcile(id string) (ContainerRecord, error) {
	return ContainerRecord{}, errNotImplemented
}

// Snapshot serialises every record and tombstone.
func (m *ContainerLifecycleMachine) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the machine state from a snapshot payload.
func (m *ContainerLifecycleMachine) Restore(data []byte) error {
	return errNotImplemented
}
