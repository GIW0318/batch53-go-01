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
	mu sync.RWMutex

	cfg SelectorConfig

	pods         map[string]PodSpec
	reservations map[string]Reservation
	reservedBy   map[string]string
	decisions    map[string]Decision
}

// NewPreemptionVictimSelector builds an empty selector with the given limits.
func NewPreemptionVictimSelector(cfg SelectorConfig) *PreemptionVictimSelector {
	if cfg.MaxPods <= 0 {
		cfg.MaxPods = DefaultMaxPods
	}
	if cfg.MaxCandidates <= 0 {
		cfg.MaxCandidates = DefaultMaxCandidates
	}
	if cfg.MaxReservations <= 0 {
		cfg.MaxReservations = DefaultMaxReservations
	}
	return &PreemptionVictimSelector{
		cfg:          cfg,
		pods:         make(map[string]PodSpec),
		reservations: make(map[string]Reservation),
		reservedBy:   make(map[string]string),
		decisions:    make(map[string]Decision),
	}
}

// RegisterPod adds a pod to the registry.
func (s *PreemptionVictimSelector) RegisterPod(pod PodSpec) error {
	if !validPodSpec(pod) {
		return ErrInvalidPod
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.pods[pod.ID]; ok {
		return ErrPodExists
	}
	if len(s.pods) >= s.cfg.MaxPods {
		return ErrPodLimit
	}
	s.pods[pod.ID] = pod
	return nil
}

// RemovePod removes a pod from the registry.
func (s *PreemptionVictimSelector) RemovePod(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.pods[id]; !ok {
		return ErrPodNotFound
	}
	delete(s.pods, id)

	if owner, ok := s.reservedBy[id]; ok {
		s.dropReservationLocked(owner)
	}
	if _, ok := s.reservations[id]; ok {
		s.dropReservationLocked(id)
	}
	return nil
}

// Pods lists the registered pods in identifier order.
func (s *PreemptionVictimSelector) Pods() []PodSpec {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]PodSpec, 0, len(s.pods))
	for _, pod := range s.pods {
		out = append(out, pod)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Victims selects an ordered victim set for the preemptor on a node.
func (s *PreemptionVictimSelector) Victims(preemptor string, node string, at int64) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pre, ok := s.pods[preemptor]
	if !ok {
		return nil, ErrInvalidPreemptor
	}
	if at < 0 {
		return nil, ErrInvalidTime
	}

	candidates := make([]PodSpec, 0)
	for id, pod := range s.pods {
		if _, reserved := s.reservedBy[id]; reserved {
			continue
		}
		if pod.Node != node || pod.Priority >= pre.Priority {
			continue
		}
		candidates = append(candidates, pod)
	}
	if len(candidates) > s.cfg.MaxCandidates {
		return nil, ErrCandidateLimit
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if a.Cost != b.Cost {
			return a.Cost < b.Cost
		}
		return a.ID < b.ID
	})

	totals, budgets, reserved := s.workloadCountsLocked()
	selectedCounts := make(map[string]int)
	selected := make([]string, 0)
	var freed Resource

	if resourceCovered(freed, pre.Requests) {
		return s.recordSelectionLocked(preemptor, node, at, selected, freed), nil
	}

	for _, pod := range candidates {
		workload := pod.Workload
		available := totals[workload] - reserved[workload] - selectedCounts[workload]
		if available-1 < budgets[workload] {
			continue
		}

		selected = append(selected, pod.ID)
		selectedCounts[workload]++
		freed.CPU += pod.Requests.CPU
		freed.Memory += pod.Requests.Memory
		if resourceCovered(freed, pre.Requests) {
			break
		}
	}

	if !resourceCovered(freed, pre.Requests) {
		return nil, ErrNoSafeVictims
	}
	return s.recordSelectionLocked(preemptor, node, at, selected, freed), nil
}

// Reserve atomically claims the given victims for the preemptor.
func (s *PreemptionVictimSelector) Reserve(preemptor string, victims []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	pre, ok := s.pods[preemptor]
	if !ok {
		return ErrInvalidPreemptor
	}
	if _, ok := s.reservations[preemptor]; ok {
		return ErrAlreadyReserved
	}
	if len(victims) == 0 {
		return ErrNoSafeVictims
	}
	if len(victims) > s.cfg.MaxCandidates {
		return ErrCandidateLimit
	}

	seen := make(map[string]struct{}, len(victims))
	selectedCounts := make(map[string]int)
	for _, id := range victims {
		if _, duplicate := seen[id]; duplicate {
			return ErrVictimUnavailable
		}
		seen[id] = struct{}{}

		pod, exists := s.pods[id]
		if !exists {
			return ErrVictimUnavailable
		}
		if pod.Node != pre.Node || pod.Priority >= pre.Priority {
			return ErrVictimUnavailable
		}
		if _, taken := s.reservedBy[id]; taken {
			return ErrVictimUnavailable
		}
		selectedCounts[pod.Workload]++
	}

	totals, budgets, reserved := s.workloadCountsLocked()
	for workload, count := range selectedCounts {
		available := totals[workload] - reserved[workload]
		if available-count < budgets[workload] {
			return ErrVictimUnavailable
		}
	}
	if len(s.reservations) >= s.cfg.MaxReservations {
		return ErrReservationLimit
	}

	reservation := Reservation{
		Preemptor: preemptor,
		Node:      pre.Node,
		Victims:   append([]string(nil), victims...),
	}
	s.reservations[preemptor] = reservation
	for _, id := range victims {
		s.reservedBy[id] = preemptor
	}
	s.recordReservationDecisionLocked(reservation)
	return nil
}

// Release drops the reservation held by the preemptor.
func (s *PreemptionVictimSelector) Release(preemptor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.reservations[preemptor]; !ok {
		return nil
	}
	s.dropReservationLocked(preemptor)
	return nil
}

// Explain replays the latest decision recorded for the preemptor.
func (s *PreemptionVictimSelector) Explain(preemptor string) (Decision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	decision, ok := s.decisions[preemptor]
	if !ok {
		return Decision{}, ErrNoDecision
	}
	decision.Victims = append([]string(nil), decision.Victims...)
	return decision, nil
}

// Reserved reports the active reservation of the preemptor.
func (s *PreemptionVictimSelector) Reserved(preemptor string) (Reservation, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	reservation, ok := s.reservations[preemptor]
	if !ok {
		return Reservation{}, false
	}
	reservation.Victims = append([]string(nil), reservation.Victims...)
	return reservation, true
}

// Snapshot serialises pods, reservations and decisions.
func (s *PreemptionVictimSelector) Snapshot() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	state := snapshotState{
		Pods:         make([]PodSpec, 0, len(s.pods)),
		Reservations: make([]Reservation, 0, len(s.reservations)),
		Decisions:    make([]Decision, 0, len(s.decisions)),
	}
	for _, pod := range s.pods {
		state.Pods = append(state.Pods, pod)
	}
	for _, reservation := range s.reservations {
		copy := reservation
		copy.Victims = append([]string(nil), reservation.Victims...)
		state.Reservations = append(state.Reservations, copy)
	}
	for _, decision := range s.decisions {
		copy := decision
		copy.Victims = append([]string(nil), decision.Victims...)
		state.Decisions = append(state.Decisions, copy)
	}
	sort.Slice(state.Pods, func(i, j int) bool { return state.Pods[i].ID < state.Pods[j].ID })
	sort.Slice(state.Reservations, func(i, j int) bool {
		return state.Reservations[i].Preemptor < state.Reservations[j].Preemptor
	})
	sort.Slice(state.Decisions, func(i, j int) bool {
		return state.Decisions[i].Preemptor < state.Decisions[j].Preemptor
	})

	stateBytes, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(stateBytes)
	payload := snapshotPayload{
		Version:      snapshotVersion,
		Checksum:     hex.EncodeToString(sum[:]),
		Pods:         state.Pods,
		Reservations: state.Reservations,
		Decisions:    state.Decisions,
	}
	return json.Marshal(payload)
}

// Restore replaces the registry from a snapshot payload.
func (s *PreemptionVictimSelector) Restore(data []byte) error {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	state := snapshotState{
		Pods:         payload.Pods,
		Reservations: payload.Reservations,
		Decisions:    payload.Decisions,
	}
	stateBytes, err := json.Marshal(state)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(stateBytes)
	if !strings.EqualFold(payload.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadSnapshot
	}

	pods, reservations, reservedBy, decisions, err := s.validateSnapshotState(state)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.pods = pods
	s.reservations = reservations
	s.reservedBy = reservedBy
	s.decisions = decisions
	return nil
}

const snapshotVersion = 1

type snapshotState struct {
	Pods         []PodSpec     `json:"pods"`
	Reservations []Reservation `json:"reservations"`
	Decisions    []Decision    `json:"decisions"`
}

type snapshotPayload struct {
	Version      int           `json:"version"`
	Checksum     string        `json:"checksum"`
	Pods         []PodSpec     `json:"pods"`
	Reservations []Reservation `json:"reservations"`
	Decisions    []Decision    `json:"decisions"`
}

func validPodSpec(pod PodSpec) bool {
	if strings.TrimSpace(pod.ID) == "" || strings.TrimSpace(pod.Node) == "" || strings.TrimSpace(pod.Workload) == "" {
		return false
	}
	return pod.Priority >= 0 && pod.Budget.MinAvailable >= 0
}

func resourceCovered(freed, requested Resource) bool {
	return freed.CPU >= requested.CPU && freed.Memory >= requested.Memory
}

func (s *PreemptionVictimSelector) workloadCountsLocked() (totals, budgets, reserved map[string]int) {
	totals = make(map[string]int)
	budgets = make(map[string]int)
	reserved = make(map[string]int)
	for id, pod := range s.pods {
		totals[pod.Workload]++
		if pod.Budget.MinAvailable > budgets[pod.Workload] {
			budgets[pod.Workload] = pod.Budget.MinAvailable
		}
		if _, ok := s.reservedBy[id]; ok {
			reserved[pod.Workload]++
		}
	}
	return totals, budgets, reserved
}

func (s *PreemptionVictimSelector) recordSelectionLocked(preemptor, node string, at int64, victims []string, freed Resource) []string {
	out := append([]string(nil), victims...)
	_, hasReservation := s.reservations[preemptor]
	s.decisions[preemptor] = Decision{
		Preemptor: preemptor,
		Node:      node,
		At:        at,
		Victims:   append([]string(nil), out...),
		Freed:     freed,
		Reserved:  hasReservation,
	}
	return out
}

func (s *PreemptionVictimSelector) recordReservationDecisionLocked(reservation Reservation) {
	decision := s.decisions[reservation.Preemptor]
	decision.Preemptor = reservation.Preemptor
	decision.Node = reservation.Node
	decision.Victims = append([]string(nil), reservation.Victims...)
	decision.Freed = Resource{}
	for _, id := range reservation.Victims {
		pod := s.pods[id]
		decision.Freed.CPU += pod.Requests.CPU
		decision.Freed.Memory += pod.Requests.Memory
	}
	decision.Reserved = true
	s.decisions[reservation.Preemptor] = decision
}

func (s *PreemptionVictimSelector) dropReservationLocked(preemptor string) {
	reservation, ok := s.reservations[preemptor]
	if !ok {
		return
	}
	delete(s.reservations, preemptor)
	for _, id := range reservation.Victims {
		if s.reservedBy[id] == preemptor {
			delete(s.reservedBy, id)
		}
	}
	if decision, ok := s.decisions[preemptor]; ok {
		decision.Reserved = false
		s.decisions[preemptor] = decision
	}
}

func (s *PreemptionVictimSelector) validateSnapshotState(state snapshotState) (map[string]PodSpec, map[string]Reservation, map[string]string, map[string]Decision, error) {
	if len(state.Pods) > s.cfg.MaxPods {
		return nil, nil, nil, nil, ErrPodLimit
	}
	if len(state.Reservations) > s.cfg.MaxReservations {
		return nil, nil, nil, nil, ErrReservationLimit
	}

	pods := make(map[string]PodSpec, len(state.Pods))
	for _, pod := range state.Pods {
		if !validPodSpec(pod) {
			return nil, nil, nil, nil, ErrBadSnapshot
		}
		if _, exists := pods[pod.ID]; exists {
			return nil, nil, nil, nil, ErrBadSnapshot
		}
		pods[pod.ID] = pod
	}

	reservations := make(map[string]Reservation, len(state.Reservations))
	reservedBy := make(map[string]string)
	for _, reservation := range state.Reservations {
		if reservation.Preemptor == "" || len(reservation.Victims) == 0 {
			return nil, nil, nil, nil, ErrBadSnapshot
		}
		if _, duplicate := reservations[reservation.Preemptor]; duplicate {
			return nil, nil, nil, nil, ErrBadSnapshot
		}
		pre, ok := pods[reservation.Preemptor]
		if !ok || reservation.Node != pre.Node {
			return nil, nil, nil, nil, ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(reservation.Victims))
		for _, id := range reservation.Victims {
			if _, duplicate := seen[id]; duplicate {
				return nil, nil, nil, nil, ErrBadSnapshot
			}
			seen[id] = struct{}{}
			pod, ok := pods[id]
			if !ok || pod.Node != pre.Node || pod.Priority >= pre.Priority {
				return nil, nil, nil, nil, ErrBadSnapshot
			}
			if _, taken := reservedBy[id]; taken {
				return nil, nil, nil, nil, ErrBadSnapshot
			}
			reservedBy[id] = reservation.Preemptor
		}
		copy := reservation
		copy.Victims = append([]string(nil), reservation.Victims...)
		reservations[reservation.Preemptor] = copy
	}

	decisions := make(map[string]Decision, len(state.Decisions))
	for _, decision := range state.Decisions {
		if decision.Preemptor == "" || decision.At < 0 {
			return nil, nil, nil, nil, ErrBadSnapshot
		}
		if _, duplicate := decisions[decision.Preemptor]; duplicate {
			return nil, nil, nil, nil, ErrBadSnapshot
		}
		copy := decision
		copy.Victims = append([]string(nil), decision.Victims...)
		decisions[decision.Preemptor] = copy
	}

	return pods, reservations, reservedBy, decisions, nil
}
