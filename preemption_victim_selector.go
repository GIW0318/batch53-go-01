package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPod        = errors.New("pod spec invalid")
	ErrPodExists         = errors.New("pod already registered")
	ErrPodNotFound       = errors.New("pod not found")
	ErrInvalidPreemptor  = errors.New("preemptor is not registered")
	ErrInvalidTime       = errors.New("decision time must not be negative")
	ErrNoSafeVictims     = errors.New("no safe victim set")
	ErrAlreadyReserved   = errors.New("preemptor already holds a reservation")
	ErrVictimUnavailable = errors.New("victim unavailable")
	ErrNoDecision        = errors.New("no decision recorded for preemptor")
	ErrPodLimit          = errors.New("pod registry limit reached")
	ErrCandidateLimit    = errors.New("node candidate limit reached")
	ErrReservationLimit  = errors.New("reservation limit reached")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Defaults applied when the selector configuration leaves a field unset.
const (
	DefaultMaxPods         = 5000
	DefaultMaxCandidates   = 128
	DefaultMaxReservations = 512
)

// Resource is the CPU and memory footprint of a pod.
type Resource struct {
	CPU    int64
	Memory int64
}

// InterruptBudget is the minimum number of replicas a workload must keep.
type InterruptBudget struct {
	MinAvailable int
}

// PodSpec describes one schedulable pod on a node.
type PodSpec struct {
	ID       string
	Node     string
	Priority int
	Cost     int
	Workload string
	Budget   InterruptBudget
	Requests Resource
}

// Reservation is an atomic claim on a group of victim pods.
type Reservation struct {
	Preemptor string
	Node      string
	Victims   []string
}

// Decision is the outcome of a victim selection or reservation.
type Decision struct {
	Preemptor string
	Node      string
	At        int64
	Victims   []string
	Freed     Resource
	Reserved  bool
}

// SelectorConfig carries the hard limits of the selector.
type SelectorConfig struct {
	MaxPods         int
	MaxCandidates   int
	MaxReservations int
}

// PreemptionVictimSelector chooses and reserves preemption victims.
type PreemptionVictimSelector struct {
	cfg SelectorConfig
}

// NewPreemptionVictimSelector builds an empty selector with the given limits.
func NewPreemptionVictimSelector(cfg SelectorConfig) *PreemptionVictimSelector {
	return &PreemptionVictimSelector{cfg: cfg}
}

// RegisterPod adds a pod to the registry.
func (s *PreemptionVictimSelector) RegisterPod(pod PodSpec) error {
	return errNotImplemented
}

// RemovePod removes a pod from the registry.
func (s *PreemptionVictimSelector) RemovePod(id string) error {
	return errNotImplemented
}

// Pods lists the registered pods in identifier order.
func (s *PreemptionVictimSelector) Pods() []PodSpec {
	return nil
}

// Victims selects an ordered victim set for the preemptor on a node.
func (s *PreemptionVictimSelector) Victims(preemptor string, node string, at int64) ([]string, error) {
	return nil, errNotImplemented
}

// Reserve atomically claims the given victims for the preemptor.
func (s *PreemptionVictimSelector) Reserve(preemptor string, victims []string) error {
	return errNotImplemented
}

// Release drops the reservation held by the preemptor.
func (s *PreemptionVictimSelector) Release(preemptor string) error {
	return errNotImplemented
}

// Explain replays the latest decision recorded for the preemptor.
func (s *PreemptionVictimSelector) Explain(preemptor string) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Reserved reports the active reservation of the preemptor.
func (s *PreemptionVictimSelector) Reserved(preemptor string) (Reservation, bool) {
	return Reservation{}, false
}

// Snapshot serialises pods, reservations and decisions.
func (s *PreemptionVictimSelector) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the registry from a snapshot payload.
func (s *PreemptionVictimSelector) Restore(data []byte) error {
	return errNotImplemented
}
