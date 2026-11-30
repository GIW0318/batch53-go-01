package task

import (
	"errors"
	"sync"
	"time"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidFunnel = errors.New("invalid funnel definition")
	ErrInvalidStep   = errors.New("invalid funnel step")
	ErrFunnelExists  = errors.New("funnel already defined")
	ErrFunnelLimit   = errors.New("funnel limit exceeded")
	ErrUnknownFunnel = errors.New("unknown funnel")
	ErrInvalidEvent  = errors.New("invalid event")
	ErrUnknownStep   = errors.New("unknown funnel step")
	ErrEventLimit    = errors.New("event limit exceeded")
	ErrEventTooLate  = errors.New("event older than the allowed lateness")
	ErrInvalidWindow = errors.New("invalid reporting window")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// Capacity and timing defaults applied when EngineConfig leaves a field unset.
const (
	DefaultMaxFunnels      = 16
	DefaultMaxSteps        = 8
	DefaultMaxEvents       = 2000
	DefaultSessionGap      = 30 * time.Minute
	DefaultAllowedLateness = 10 * time.Minute
)

// EngineConfig carries the capacity limits and the attribution windows.
type EngineConfig struct {
	MaxFunnels      int
	MaxSteps        int
	MaxEvents       int
	SessionGap      time.Duration
	AllowedLateness time.Duration
}

// Step is one ordered funnel step.
type Step struct {
	ID   string
	Name string
}

// FunnelSpec is the ordered step list of one funnel.
type FunnelSpec struct {
	ID    string
	Steps []Step
}

// Event is one ingested user action.
type Event struct {
	ID       string
	UserID   string
	FunnelID string
	StepID   string
	At       time.Time
}

// Window is a half open reporting interval.
type Window struct {
	From time.Time
	To   time.Time
}

// StepResult reports the user count of one step and the drop off from the previous one.
type StepResult struct {
	StepID  string
	Users   int
	Dropped int
}

// FunnelResult is the attribution result of one window.
type FunnelResult struct {
	FunnelID  string
	From      time.Time
	To        time.Time
	Total     int
	Converted int
	Steps     []StepResult
}

// StepHit is one recorded step advance of a single user.
type StepHit struct {
	StepID  string
	EventID string
	At      time.Time
	Session int
}

// Stats reports the ingestion counters of one funnel.
type Stats struct {
	FunnelID   string
	Events     int
	Users      int
	Hits       int
	Duplicates int
	Watermark  time.Time
}

// FunnelAttributionEngine owns funnel definitions, events and attribution hits.
type FunnelAttributionEngine struct {
	mu     sync.Mutex
	config EngineConfig
}

// NewFunnelAttributionEngine builds an empty engine with the given limits.
func NewFunnelAttributionEngine(config EngineConfig) *FunnelAttributionEngine {
	return &FunnelAttributionEngine{config: config}
}

// SetNow injects the clock used by ingestion bookkeeping.
func (e *FunnelAttributionEngine) SetNow(now time.Time) {
}

// DefineFunnel stores one ordered funnel definition.
func (e *FunnelAttributionEngine) DefineFunnel(funnel FunnelSpec) error {
	return errNotImplemented
}

// Ingest accepts one event, deduplicating by event identifier.
func (e *FunnelAttributionEngine) Ingest(event Event) error {
	return errNotImplemented
}

// Snapshot attributes the hits of one window to the funnel steps.
func (e *FunnelAttributionEngine) Snapshot(funnelID string, window Window) (FunnelResult, error) {
	return FunnelResult{}, errNotImplemented
}

// UserPath returns the ordered hits of one user inside one funnel.
func (e *FunnelAttributionEngine) UserPath(userID, funnelID string) ([]StepHit, error) {
	return nil, errNotImplemented
}

// Reset clears the events and hits of one funnel but keeps its definition.
func (e *FunnelAttributionEngine) Reset(funnelID string) error {
	return errNotImplemented
}

// Stats reports the ingestion counters of one funnel.
func (e *FunnelAttributionEngine) Stats(funnelID string) (Stats, error) {
	return Stats{}, errNotImplemented
}

// Funnel returns one funnel definition by identifier.
func (e *FunnelAttributionEngine) Funnel(funnelID string) (FunnelSpec, bool) {
	return FunnelSpec{}, false
}

// Funnels returns the defined funnel identifiers ordered ascending.
func (e *FunnelAttributionEngine) Funnels() []string {
	return nil
}

// Watermark reports the newest accepted event time of one funnel.
func (e *FunnelAttributionEngine) Watermark(funnelID string) (time.Time, error) {
	return time.Time{}, errNotImplemented
}

// SnapshotState serialises funnel definitions, events, duplicate counters and watermarks.
func (e *FunnelAttributionEngine) SnapshotState() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the complete engine state from a snapshot payload.
func (e *FunnelAttributionEngine) Restore(payload []byte) error {
	return errNotImplemented
}
