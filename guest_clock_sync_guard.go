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
	"time"
)

var (
	ErrInvalidGuest      = errors.New("invalid guest id")
	ErrGuestNotFound     = errors.New("guest not found")
	ErrGuestLimit        = errors.New("guest limit reached")
	ErrInvalidPolicy     = errors.New("invalid clock policy")
	ErrAlreadySuspended  = errors.New("guest clock already suspended")
	ErrNotSuspended      = errors.New("guest clock is not suspended")
	ErrGuestPaused       = errors.New("guest clock is suspended")
	ErrDriftExceeded     = errors.New("guest clock drift exceeds the limit")
	ErrTimeWentBackwards = errors.New("clock reading went backwards")
	ErrQueueFull         = errors.New("correction queue is full")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// ClockPolicy carries the correction limits applied to every guest.
type ClockPolicy struct {
	MaxDrift      time.Duration
	MaxSingleStep time.Duration
	MaxQueue      int
	MaxGuests     int
}

// GuestClock is one reading reported by a guest.
type GuestClock struct {
	Wall      time.Time
	Monotonic time.Duration
}

// ClockState is the observable clock of one guest.
type ClockState struct {
	GuestID    string
	Wall       time.Time
	Monotonic  time.Duration
	Paused     bool
	Drift      time.Duration
	Pending    int
	Generation uint64
}

// GuestClockSyncGuard corrects guest clocks after pauses, migrations and host
// time calibration.
type GuestClockSyncGuard struct {
	mu     sync.Mutex
	policy ClockPolicy
	guests map[string]*guestClock
}

type guestClock struct {
	wall       time.Time
	monotonic  time.Duration
	drift      time.Duration
	generation uint64
	paused     bool
	pausedAt   time.Time
	queue      []time.Duration
}

const (
	snapshotMagic   = "guest-clock-sync-guard"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotState struct {
	Policy ClockPolicy     `json:"policy"`
	Guests []snapshotGuest `json:"guests"`
}

type snapshotGuest struct {
	GuestID    string          `json:"guest_id"`
	Wall       time.Time       `json:"wall"`
	Monotonic  time.Duration   `json:"monotonic"`
	Drift      time.Duration   `json:"drift"`
	Generation uint64          `json:"generation"`
	Paused     bool            `json:"paused"`
	PausedAt   time.Time       `json:"paused_at,omitempty"`
	Queue      []time.Duration `json:"queue,omitempty"`
}

// NewGuestClockSyncGuard builds an empty guard with the given policy.
func NewGuestClockSyncGuard(policy ClockPolicy) *GuestClockSyncGuard {
	return &GuestClockSyncGuard{
		policy: policy,
		guests: make(map[string]*guestClock),
	}
}

// SetPolicy replaces the correction limits used by later operations.
func (g *GuestClockSyncGuard) SetPolicy(policy ClockPolicy) error {
	if !validPolicy(policy) {
		return ErrInvalidPolicy
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.guests == nil {
		g.guests = make(map[string]*guestClock)
	}
	if len(g.guests) > policy.MaxGuests {
		return ErrInvalidPolicy
	}

	resegmented := make(map[string][]time.Duration, len(g.guests))
	for id, clock := range g.guests {
		queue := make([]time.Duration, 0, len(clock.queue))
		for _, offset := range clock.queue {
			segments, err := splitDuration(offset, policy.MaxSingleStep, policy.MaxQueue-len(queue))
			if err != nil {
				return err
			}
			queue = append(queue, segments...)
		}
		resegmented[id] = queue
	}

	for id, queue := range resegmented {
		g.guests[id].queue = queue
	}
	g.policy = policy
	return nil
}

// Observe records a guest reading and updates the drift of that guest.
func (g *GuestClockSyncGuard) Observe(guestID string, reading GuestClock) error {
	if blankGuest(guestID) {
		return ErrInvalidGuest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if !validPolicy(g.policy) {
		return ErrInvalidPolicy
	}
	if g.guests == nil {
		g.guests = make(map[string]*guestClock)
	}

	clock, ok := g.guests[guestID]
	if !ok {
		if len(g.guests) >= g.policy.MaxGuests {
			return ErrGuestLimit
		}
		g.guests[guestID] = &guestClock{
			wall:       reading.Wall,
			monotonic:  reading.Monotonic,
			generation: 1,
		}
		return nil
	}

	if clock.paused {
		return ErrGuestPaused
	}
	if reading.Monotonic < clock.monotonic {
		return ErrTimeWentBackwards
	}

	expected := clock.wall.Add(reading.Monotonic - clock.monotonic)
	drift := reading.Wall.Sub(expected)
	if drift > g.policy.MaxDrift || drift < -g.policy.MaxDrift {
		return ErrDriftExceeded
	}

	clock.wall = reading.Wall
	clock.monotonic = reading.Monotonic
	clock.drift = drift
	clock.generation++
	return nil
}

// Suspend freezes the guest clock at the given host time.
func (g *GuestClockSyncGuard) Suspend(guestID string, at time.Time) error {
	if blankGuest(guestID) {
		return ErrInvalidGuest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	clock, ok := g.guests[guestID]
	if !ok {
		return ErrGuestNotFound
	}
	if clock.paused {
		return ErrAlreadySuspended
	}

	clock.paused = true
	clock.pausedAt = at
	clock.generation++
	return nil
}

// Resume restarts a suspended guest clock at the given host time.
func (g *GuestClockSyncGuard) Resume(guestID string, at time.Time) error {
	if blankGuest(guestID) {
		return ErrInvalidGuest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	clock, ok := g.guests[guestID]
	if !ok {
		return ErrGuestNotFound
	}
	if !clock.paused {
		return ErrNotSuspended
	}
	if at.Before(clock.pausedAt) {
		return ErrTimeWentBackwards
	}
	if !validPolicy(g.policy) {
		return ErrInvalidPolicy
	}

	gap := at.Sub(clock.pausedAt)
	if gap > g.policy.MaxSingleStep {
		if err := queueCorrection(clock, gap, g.policy.MaxSingleStep, g.policy.MaxQueue); err != nil {
			return err
		}
	} else if gap > 0 {
		clock.wall = clock.wall.Add(gap)
	}

	clock.paused = false
	clock.pausedAt = time.Time{}
	clock.generation++
	return nil
}

// Adjust shifts the wall clock of one guest by the given offset.
func (g *GuestClockSyncGuard) Adjust(guestID string, offset time.Duration) error {
	if blankGuest(guestID) {
		return ErrInvalidGuest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	clock, ok := g.guests[guestID]
	if !ok {
		return ErrGuestNotFound
	}
	if clock.paused {
		return ErrGuestPaused
	}
	if !validPolicy(g.policy) {
		return ErrInvalidPolicy
	}
	if offset == 0 {
		return nil
	}

	magnitude := durationMagnitude(offset)
	if magnitude <= uint64(g.policy.MaxSingleStep) {
		clock.wall = clock.wall.Add(offset)
		clock.generation++
		return nil
	}

	if err := queueCorrection(clock, offset, g.policy.MaxSingleStep, g.policy.MaxQueue); err != nil {
		return err
	}
	clock.generation++
	return nil
}

// Step advances the pending correction queue of one guest by one segment.
func (g *GuestClockSyncGuard) Step(guestID string) (ClockState, error) {
	if blankGuest(guestID) {
		return ClockState{}, ErrInvalidGuest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	clock, ok := g.guests[guestID]
	if !ok {
		return ClockState{}, ErrGuestNotFound
	}
	if clock.paused {
		return ClockState{}, ErrGuestPaused
	}
	if len(clock.queue) == 0 {
		return clockState(guestID, clock), nil
	}

	clock.wall = clock.wall.Add(clock.queue[0])
	clock.queue = clock.queue[1:]
	clock.generation++
	return clockState(guestID, clock), nil
}

// State returns the current clock of one guest.
func (g *GuestClockSyncGuard) State(guestID string) (ClockState, error) {
	if blankGuest(guestID) {
		return ClockState{}, ErrInvalidGuest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	clock, ok := g.guests[guestID]
	if !ok {
		return ClockState{}, ErrGuestNotFound
	}
	return clockState(guestID, clock), nil
}

// Pending reports how many correction segments are still queued.
func (g *GuestClockSyncGuard) Pending(guestID string) (int, error) {
	if blankGuest(guestID) {
		return 0, ErrInvalidGuest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	clock, ok := g.guests[guestID]
	if !ok {
		return 0, ErrGuestNotFound
	}
	return len(clock.queue), nil
}

// Guests lists the registered guest identifiers in ascending order.
func (g *GuestClockSyncGuard) Guests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	guests := make([]string, 0, len(g.guests))
	for guestID := range g.guests {
		guests = append(guests, guestID)
	}
	sort.Strings(guests)
	return guests
}

// Snapshot serialises every guest clock together with the policy.
func (g *GuestClockSyncGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	state := snapshotState{
		Policy: g.policy,
		Guests: make([]snapshotGuest, 0, len(g.guests)),
	}
	for _, guestID := range sortedGuestIDs(g.guests) {
		clock := g.guests[guestID]
		state.Guests = append(state.Guests, snapshotGuest{
			GuestID:    guestID,
			Wall:       clock.wall,
			Monotonic:  clock.monotonic,
			Drift:      clock.drift,
			Generation: clock.generation,
			Paused:     clock.paused,
			PausedAt:   clock.pausedAt,
			Queue:      append([]time.Duration(nil), clock.queue...),
		})
	}
	g.mu.Unlock()

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the guard state from a snapshot payload.
func (g *GuestClockSyncGuard) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := decodeJSON(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := decodeJSON(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	if !validPolicy(state.Policy) || len(state.Guests) > state.Policy.MaxGuests {
		return ErrBadSnapshot
	}

	guests := make(map[string]*guestClock, len(state.Guests))
	for _, saved := range state.Guests {
		if blankGuest(saved.GuestID) || saved.Generation == 0 || len(saved.Queue) > state.Policy.MaxQueue {
			return ErrBadSnapshot
		}
		if _, exists := guests[saved.GuestID]; exists {
			return ErrBadSnapshot
		}
		for _, segment := range saved.Queue {
			if segment == 0 || durationMagnitude(segment) > uint64(state.Policy.MaxSingleStep) {
				return ErrBadSnapshot
			}
		}
		guests[saved.GuestID] = &guestClock{
			wall:       saved.Wall,
			monotonic:  saved.Monotonic,
			drift:      saved.Drift,
			generation: saved.Generation,
			paused:     saved.Paused,
			pausedAt:   saved.PausedAt,
			queue:      append([]time.Duration(nil), saved.Queue...),
		}
	}

	g.mu.Lock()
	g.policy = state.Policy
	g.guests = guests
	g.mu.Unlock()
	return nil
}

func validPolicy(policy ClockPolicy) bool {
	return policy.MaxDrift > 0 &&
		policy.MaxSingleStep > 0 &&
		policy.MaxQueue > 0 &&
		policy.MaxGuests > 0
}

func blankGuest(guestID string) bool {
	return strings.TrimSpace(guestID) == ""
}

func clockState(guestID string, clock *guestClock) ClockState {
	return ClockState{
		GuestID:    guestID,
		Wall:       clock.wall,
		Monotonic:  clock.monotonic,
		Paused:     clock.paused,
		Drift:      clock.drift,
		Pending:    len(clock.queue),
		Generation: clock.generation,
	}
}

func sortedGuestIDs(guests map[string]*guestClock) []string {
	ids := make([]string, 0, len(guests))
	for guestID := range guests {
		ids = append(ids, guestID)
	}
	sort.Strings(ids)
	return ids
}

func queueCorrection(clock *guestClock, offset, maxStep time.Duration, maxQueue int) error {
	segments, err := splitDuration(offset, maxStep, maxQueue-len(clock.queue))
	if err != nil {
		return err
	}
	queue := make([]time.Duration, 0, len(clock.queue)+len(segments))
	queue = append(queue, clock.queue...)
	queue = append(queue, segments...)
	clock.queue = queue
	return nil
}

func splitDuration(offset, maxStep time.Duration, capacity int) ([]time.Duration, error) {
	if maxStep <= 0 {
		return nil, ErrInvalidPolicy
	}
	if offset == 0 {
		return nil, nil
	}
	if capacity < 0 {
		return nil, ErrQueueFull
	}

	magnitude := durationMagnitude(offset)
	step := uint64(maxStep)
	count := magnitude / step
	remainder := magnitude % step
	if remainder != 0 {
		count++
	}
	if count > uint64(capacity) {
		return nil, ErrQueueFull
	}

	segments := make([]time.Duration, 0, int(count))
	for count > 0 {
		segmentMagnitude := step
		if count == 1 && remainder != 0 {
			segmentMagnitude = remainder
		}
		segments = append(segments, durationFromMagnitude(offset < 0, segmentMagnitude))
		count--
	}
	return segments, nil
}

func durationMagnitude(value time.Duration) uint64 {
	if value >= 0 {
		return uint64(value)
	}
	return uint64(-(value + 1)) + 1
}

func durationFromMagnitude(negative bool, magnitude uint64) time.Duration {
	if !negative {
		return time.Duration(magnitude)
	}
	if magnitude == uint64(1)<<63 {
		return time.Duration(-1 << 63)
	}
	return -time.Duration(magnitude)
}

func decodeJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return ErrBadSnapshot
	}
	return nil
}
