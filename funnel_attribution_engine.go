package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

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

type stepHit struct {
	UserID  string
	StepID  string
	EventID string
	At      time.Time
	Session int
}

type funnelState struct {
	spec       FunnelSpec
	stepIndex  map[string]int
	events     []Event
	hits       []stepHit
	duplicates int
	watermark  time.Time
}

// FunnelAttributionEngine owns funnel definitions, events and attribution hits.
type FunnelAttributionEngine struct {
	mu          sync.Mutex
	config      EngineConfig
	now         time.Time
	funnels     map[string]*funnelState
	eventOwners map[string]string
}

// NewFunnelAttributionEngine builds an empty engine with the given limits.
func NewFunnelAttributionEngine(config EngineConfig) *FunnelAttributionEngine {
	return &FunnelAttributionEngine{
		config:      normalizeConfig(config),
		funnels:     make(map[string]*funnelState),
		eventOwners: make(map[string]string),
	}
}

// SetNow injects the clock used by ingestion bookkeeping.
func (e *FunnelAttributionEngine) SetNow(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()
	e.now = now
}

// DefineFunnel stores one ordered funnel definition.
func (e *FunnelAttributionEngine) DefineFunnel(funnel FunnelSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	funnelID := strings.TrimSpace(funnel.ID)
	if funnelID == "" {
		return ErrInvalidFunnel
	}
	if _, exists := e.funnels[funnelID]; exists {
		return ErrFunnelExists
	}

	spec, err := normalizeFunnelSpec(funnel, e.config.MaxSteps)
	if err != nil {
		return err
	}
	if len(e.funnels) >= e.config.MaxFunnels {
		return ErrFunnelLimit
	}

	state := &funnelState{
		spec:      spec,
		stepIndex: make(map[string]int, len(spec.Steps)),
	}
	for i, step := range spec.Steps {
		state.stepIndex[step.ID] = i
	}
	e.funnels[funnelID] = state
	return nil
}

// Ingest accepts one event, deduplicating by event identifier.
func (e *FunnelAttributionEngine) Ingest(event Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	if strings.TrimSpace(event.ID) == "" ||
		strings.TrimSpace(event.UserID) == "" ||
		strings.TrimSpace(event.FunnelID) == "" ||
		strings.TrimSpace(event.StepID) == "" ||
		event.At.IsZero() {
		return ErrInvalidEvent
	}

	state, exists := e.funnels[event.FunnelID]
	if !exists {
		return ErrUnknownFunnel
	}
	if _, exists := state.stepIndex[event.StepID]; !exists {
		return ErrUnknownStep
	}

	if _, duplicate := e.eventOwners[event.ID]; duplicate {
		state.duplicates++
		return nil
	}

	if !state.watermark.IsZero() {
		cutoff := state.watermark.Add(-e.config.AllowedLateness)
		if event.At.Before(cutoff) {
			return ErrEventTooLate
		}
	}
	if len(state.events) >= e.config.MaxEvents {
		return ErrEventLimit
	}

	state.events = append(state.events, event)
	e.eventOwners[event.ID] = event.FunnelID
	if state.watermark.IsZero() || event.At.After(state.watermark) {
		state.watermark = event.At
	}
	state.recompute(e.config.SessionGap)
	return nil
}

// Snapshot attributes the hits of one window to the funnel steps.
func (e *FunnelAttributionEngine) Snapshot(funnelID string, window Window) (FunnelResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	if window.From.IsZero() || window.To.IsZero() || !window.From.Before(window.To) {
		return FunnelResult{}, ErrInvalidWindow
	}
	state, exists := e.funnels[funnelID]
	if !exists {
		return FunnelResult{}, ErrUnknownFunnel
	}

	stepUsers := make([]map[string]struct{}, len(state.spec.Steps))
	for i := range stepUsers {
		stepUsers[i] = make(map[string]struct{})
	}
	for _, hit := range state.hits {
		if hit.At.Before(window.From) || !hit.At.Before(window.To) {
			continue
		}
		stepUsers[state.stepIndex[hit.StepID]][hit.UserID] = struct{}{}
	}

	result := FunnelResult{
		FunnelID: state.spec.ID,
		From:     window.From,
		To:       window.To,
		Steps:    make([]StepResult, len(state.spec.Steps)),
	}
	for i, step := range state.spec.Steps {
		users := len(stepUsers[i])
		dropped := 0
		if i > 0 {
			dropped = len(stepUsers[i-1]) - users
		}
		result.Steps[i] = StepResult{StepID: step.ID, Users: users, Dropped: dropped}
	}
	result.Total = result.Steps[0].Users
	result.Converted = result.Steps[len(result.Steps)-1].Users
	return result, nil
}

// UserPath returns the ordered hits of one user inside one funnel.
func (e *FunnelAttributionEngine) UserPath(userID, funnelID string) ([]StepHit, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	state, exists := e.funnels[funnelID]
	if !exists {
		return nil, ErrUnknownFunnel
	}

	hits := make([]StepHit, 0)
	for _, hit := range state.hits {
		if hit.UserID == userID {
			hits = append(hits, StepHit{
				StepID:  hit.StepID,
				EventID: hit.EventID,
				At:      hit.At,
				Session: hit.Session,
			})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].At.Equal(hits[j].At) {
			return hits[i].EventID < hits[j].EventID
		}
		return hits[i].At.Before(hits[j].At)
	})
	return hits, nil
}

// Reset clears the events and hits of one funnel but keeps its definition.
func (e *FunnelAttributionEngine) Reset(funnelID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	state, exists := e.funnels[funnelID]
	if !exists {
		return ErrUnknownFunnel
	}
	for _, event := range state.events {
		if owner, ok := e.eventOwners[event.ID]; ok && owner == funnelID {
			delete(e.eventOwners, event.ID)
		}
	}
	state.events = nil
	state.hits = nil
	state.duplicates = 0
	state.watermark = time.Time{}
	return nil
}

// Stats reports the ingestion counters of one funnel.
func (e *FunnelAttributionEngine) Stats(funnelID string) (Stats, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	state, exists := e.funnels[funnelID]
	if !exists {
		return Stats{}, ErrUnknownFunnel
	}
	users := make(map[string]struct{})
	for _, event := range state.events {
		users[event.UserID] = struct{}{}
	}
	return Stats{
		FunnelID:   state.spec.ID,
		Events:     len(state.events),
		Users:      len(users),
		Hits:       len(state.hits),
		Duplicates: state.duplicates,
		Watermark:  state.watermark,
	}, nil
}

// Funnel returns one funnel definition by identifier.
func (e *FunnelAttributionEngine) Funnel(funnelID string) (FunnelSpec, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	state, exists := e.funnels[funnelID]
	if !exists {
		return FunnelSpec{}, false
	}
	return cloneFunnelSpec(state.spec), true
}

// Funnels returns the defined funnel identifiers ordered ascending.
func (e *FunnelAttributionEngine) Funnels() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	ids := make([]string, 0, len(e.funnels))
	for id := range e.funnels {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Watermark reports the newest accepted event time of one funnel.
func (e *FunnelAttributionEngine) Watermark(funnelID string) (time.Time, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	state, exists := e.funnels[funnelID]
	if !exists {
		return time.Time{}, ErrUnknownFunnel
	}
	return state.watermark, nil
}

type snapshotPayload struct {
	Version int              `json:"version"`
	Funnels []snapshotFunnel `json:"funnels"`
}

type snapshotFunnel struct {
	ID         string    `json:"id"`
	Steps      []Step    `json:"steps"`
	Events     []Event   `json:"events"`
	Duplicates int       `json:"duplicates"`
	Watermark  time.Time `json:"watermark"`
}

// SnapshotState serialises funnel definitions, events, duplicate counters and watermarks.
func (e *FunnelAttributionEngine) SnapshotState() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	funnelIDs := make([]string, 0, len(e.funnels))
	for id := range e.funnels {
		funnelIDs = append(funnelIDs, id)
	}
	sort.Strings(funnelIDs)

	payload := snapshotPayload{
		Version: 1,
		Funnels: make([]snapshotFunnel, 0, len(funnelIDs)),
	}
	for _, id := range funnelIDs {
		state := e.funnels[id]
		funnel := snapshotFunnel{
			ID:         state.spec.ID,
			Steps:      append([]Step(nil), state.spec.Steps...),
			Events:     append([]Event(nil), state.events...),
			Duplicates: state.duplicates,
			Watermark:  state.watermark,
		}
		payload.Funnels = append(payload.Funnels, funnel)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the complete engine state from a snapshot payload.
func (e *FunnelAttributionEngine) Restore(payload []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ensureInitialized()

	if len(payload) == 0 {
		return ErrBadSnapshot
	}
	var snapshot snapshotPayload
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != 1 || snapshot.Funnels == nil {
		return ErrBadSnapshot
	}

	restoredFunnels := make(map[string]*funnelState, len(snapshot.Funnels))
	restoredOwners := make(map[string]string)
	for _, stored := range snapshot.Funnels {
		if len(restoredFunnels) >= e.config.MaxFunnels || stored.Duplicates < 0 {
			return ErrBadSnapshot
		}
		spec, err := normalizeFunnelSpec(FunnelSpec{ID: stored.ID, Steps: stored.Steps}, e.config.MaxSteps)
		if err != nil || spec.ID != stored.ID || len(stored.Events) > e.config.MaxEvents {
			return ErrBadSnapshot
		}
		if _, exists := restoredFunnels[spec.ID]; exists {
			return ErrBadSnapshot
		}

		state := &funnelState{
			spec:       spec,
			stepIndex:  make(map[string]int, len(spec.Steps)),
			events:     append([]Event(nil), stored.Events...),
			duplicates: stored.Duplicates,
			watermark:  stored.Watermark,
		}
		for i, step := range spec.Steps {
			state.stepIndex[step.ID] = i
		}

		var newest time.Time
		for _, event := range state.events {
			if strings.TrimSpace(event.ID) == "" ||
				strings.TrimSpace(event.UserID) == "" ||
				strings.TrimSpace(event.FunnelID) == "" ||
				strings.TrimSpace(event.StepID) == "" ||
				event.At.IsZero() ||
				event.FunnelID != spec.ID {
				return ErrBadSnapshot
			}
			if _, exists := state.stepIndex[event.StepID]; !exists {
				return ErrBadSnapshot
			}
			if _, exists := restoredOwners[event.ID]; exists {
				return ErrBadSnapshot
			}
			restoredOwners[event.ID] = spec.ID
			if newest.IsZero() || event.At.After(newest) {
				newest = event.At
			}
		}
		if newest.IsZero() {
			if !stored.Watermark.IsZero() {
				return ErrBadSnapshot
			}
		} else if !stored.Watermark.Equal(newest) {
			return ErrBadSnapshot
		}
		state.recompute(e.config.SessionGap)
		restoredFunnels[spec.ID] = state
	}

	e.funnels = restoredFunnels
	e.eventOwners = restoredOwners
	return nil
}

func (e *FunnelAttributionEngine) ensureInitialized() {
	e.config = normalizeConfig(e.config)
	if e.funnels == nil {
		e.funnels = make(map[string]*funnelState)
	}
	if e.eventOwners == nil {
		e.eventOwners = make(map[string]string)
	}
}

func normalizeConfig(config EngineConfig) EngineConfig {
	if config.MaxFunnels <= 0 {
		config.MaxFunnels = DefaultMaxFunnels
	}
	if config.MaxSteps <= 0 {
		config.MaxSteps = DefaultMaxSteps
	}
	if config.MaxEvents <= 0 {
		config.MaxEvents = DefaultMaxEvents
	}
	if config.SessionGap <= 0 {
		config.SessionGap = DefaultSessionGap
	}
	if config.AllowedLateness <= 0 {
		config.AllowedLateness = DefaultAllowedLateness
	}
	return config
}

func normalizeFunnelSpec(funnel FunnelSpec, maxSteps int) (FunnelSpec, error) {
	spec := FunnelSpec{ID: strings.TrimSpace(funnel.ID)}
	if spec.ID == "" {
		return FunnelSpec{}, ErrInvalidFunnel
	}
	if len(funnel.Steps) < 2 {
		return FunnelSpec{}, ErrInvalidFunnel
	}
	if len(funnel.Steps) > maxSteps {
		return FunnelSpec{}, ErrInvalidStep
	}

	spec.Steps = make([]Step, len(funnel.Steps))
	seen := make(map[string]struct{}, len(funnel.Steps))
	for i, step := range funnel.Steps {
		stepID := strings.TrimSpace(step.ID)
		if stepID == "" {
			return FunnelSpec{}, ErrInvalidStep
		}
		if _, exists := seen[stepID]; exists {
			return FunnelSpec{}, ErrInvalidStep
		}
		seen[stepID] = struct{}{}
		spec.Steps[i] = Step{ID: stepID, Name: step.Name}
	}
	return spec, nil
}

func cloneFunnelSpec(spec FunnelSpec) FunnelSpec {
	clone := FunnelSpec{ID: spec.ID, Steps: make([]Step, len(spec.Steps))}
	copy(clone.Steps, spec.Steps)
	return clone
}

func (f *funnelState) recompute(sessionGap time.Duration) {
	eventsByUser := make(map[string][]Event)
	for _, event := range f.events {
		eventsByUser[event.UserID] = append(eventsByUser[event.UserID], event)
	}
	userIDs := make([]string, 0, len(eventsByUser))
	for userID := range eventsByUser {
		userIDs = append(userIDs, userID)
	}
	sort.Strings(userIDs)

	hits := make([]stepHit, 0)
	for _, userID := range userIDs {
		events := eventsByUser[userID]
		sort.Slice(events, func(i, j int) bool {
			if events[i].At.Equal(events[j].At) {
				return events[i].ID < events[j].ID
			}
			return events[i].At.Before(events[j].At)
		})

		expectedStep := 0
		session := 0
		for i, event := range events {
			if i > 0 && event.At.Sub(events[i-1].At) > sessionGap {
				session++
				expectedStep = 0
			}
			stepIndex := f.stepIndex[event.StepID]
			if stepIndex != expectedStep {
				continue
			}
			hits = append(hits, stepHit{
				UserID:  userID,
				StepID:  event.StepID,
				EventID: event.ID,
				At:      event.At,
				Session: session,
			})
			expectedStep++
		}
	}
	f.hits = hits
}
