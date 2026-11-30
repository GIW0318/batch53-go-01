package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
}

// NewGuestClockSyncGuard builds an empty guard with the given policy.
func NewGuestClockSyncGuard(policy ClockPolicy) *GuestClockSyncGuard {
	return &GuestClockSyncGuard{policy: policy}
}

// SetPolicy replaces the correction limits used by later operations.
func (g *GuestClockSyncGuard) SetPolicy(policy ClockPolicy) error {
	return errNotImplemented
}

// Observe records a guest reading and updates the drift of that guest.
func (g *GuestClockSyncGuard) Observe(guestID string, reading GuestClock) error {
	return errNotImplemented
}

// Suspend freezes the guest clock at the given host time.
func (g *GuestClockSyncGuard) Suspend(guestID string, at time.Time) error {
	return errNotImplemented
}

// Resume restarts a suspended guest clock at the given host time.
func (g *GuestClockSyncGuard) Resume(guestID string, at time.Time) error {
	return errNotImplemented
}

// Adjust shifts the wall clock of one guest by the given offset.
func (g *GuestClockSyncGuard) Adjust(guestID string, offset time.Duration) error {
	return errNotImplemented
}

// Step advances the pending correction queue of one guest by one segment.
func (g *GuestClockSyncGuard) Step(guestID string) (ClockState, error) {
	return ClockState{}, errNotImplemented
}

// State returns the current clock of one guest.
func (g *GuestClockSyncGuard) State(guestID string) (ClockState, error) {
	return ClockState{}, errNotImplemented
}

// Pending reports how many correction segments are still queued.
func (g *GuestClockSyncGuard) Pending(guestID string) (int, error) {
	return 0, errNotImplemented
}

// Guests lists the registered guest identifiers in ascending order.
func (g *GuestClockSyncGuard) Guests() []string {
	return nil
}

// Snapshot serialises every guest clock together with the policy.
func (g *GuestClockSyncGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the guard state from a snapshot payload.
func (g *GuestClockSyncGuard) Restore(data []byte) error {
	return errNotImplemented
}
