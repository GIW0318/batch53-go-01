package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidChange       = errors.New("invalid change request")
	ErrDuplicateChange     = errors.New("duplicate change request")
	ErrUnknownChange       = errors.New("unknown change request")
	ErrResourcesUndeclared = errors.New("resource set must be declared explicitly")
	ErrTooManyResources    = errors.New("change resource limit reached")
	ErrQueueFull           = errors.New("change queue is full")
	ErrClosureDepth        = errors.New("dependency closure depth limit reached")
	ErrDependencyPending   = errors.New("change dependencies are not completed")
	ErrResourceConflict    = errors.New("exclusive resource already reserved")
	ErrInvalidState        = errors.New("change is not in a valid state for this operation")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Change states.
const (
	ChangeQueued    = "queued"
	ChangeActive    = "active"
	ChangeCompleted = "completed"
	ChangeAborted   = "aborted"
	ChangeManual    = "manual"
)

// ArbiterConfig bounds the queues and dependency closures. MaxClosureDepth is
// the longest dependency chain measured in edges.
type ArbiterConfig struct {
	MaxResourcesPerChange int
	MaxQueueLength        int
	MaxClosureDepth       int
	QueueTimeout          time.Duration
}

// Resource is one resource occupied by a change.
type Resource struct {
	ID        string
	Exclusive bool
}

// ChangeSpec is the submission description of a change.
type ChangeSpec struct {
	ID          string
	Owner       string
	Priority    int
	Emergency   bool
	Resources   []Resource
	DependsOn   []string
	SubmittedAt time.Time
}

// Change is one change ticket tracked by the arbiter.
type Change struct {
	ID          string
	Owner       string
	Priority    int
	Emergency   bool
	State       string
	Resources   []Resource
	DependsOn   []string
	SubmittedAt time.Time
	ActivatedAt time.Time
}

// Conflict is one resource conflict against an active change.
type Conflict struct {
	ChangeID   string
	ResourceID string
	HolderID   string
}

// QueueEntry is one queued change in arbitration order.
type QueueEntry struct {
	ChangeID  string
	Priority  int
	Emergency bool
	Since     time.Time
	State     string
}

// ArbiterStats reports the change counters.
type ArbiterStats struct {
	Total     int
	Queued    int
	Active    int
	Completed int
	Aborted   int
	Manual    int
}

type changeRecord struct {
	change  Change
	closure []string
	depth   int
}

// ChangeConflictArbiter arbitrates resource conflicts between change tickets.
type ChangeConflictArbiter struct {
	mu           sync.RWMutex
	cfg          ArbiterConfig
	changes      map[string]*changeRecord
	reservations map[string]string
}

// NewChangeConflictArbiter builds an empty arbiter.
func NewChangeConflictArbiter(cfg ArbiterConfig) *ChangeConflictArbiter {
	return &ChangeConflictArbiter{
		cfg:          cfg,
		changes:      make(map[string]*changeRecord),
		reservations: make(map[string]string),
	}
}

// Submit enqueues a change and computes its dependency closure.
func (a *ChangeConflictArbiter) Submit(spec ChangeSpec) (Change, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if strings.TrimSpace(spec.ID) == "" || strings.TrimSpace(spec.Owner) == "" {
		return Change{}, ErrInvalidChange
	}
	if _, exists := a.changes[spec.ID]; exists {
		return Change{}, ErrDuplicateChange
	}
	if spec.Resources == nil {
		return Change{}, ErrResourcesUndeclared
	}
	if err := validateResourceSet(spec.Resources, a.cfg.MaxResourcesPerChange); err != nil {
		return Change{}, err
	}

	dependencies, closure, depth, err := a.dependencyInfoLocked(spec.DependsOn)
	if err != nil {
		return Change{}, err
	}
	if depth > a.cfg.MaxClosureDepth {
		return Change{}, ErrClosureDepth
	}
	if a.queuedCountLocked() >= a.cfg.MaxQueueLength {
		return Change{}, ErrQueueFull
	}

	change := Change{
		ID:          spec.ID,
		Owner:       spec.Owner,
		Priority:    spec.Priority,
		Emergency:   spec.Emergency,
		State:       ChangeQueued,
		Resources:   cloneResources(spec.Resources),
		DependsOn:   dependencies,
		SubmittedAt: spec.SubmittedAt,
	}
	a.changes[change.ID] = &changeRecord{
		change:  cloneChange(change),
		closure: append([]string(nil), closure...),
		depth:   depth,
	}
	return cloneChange(change), nil
}

// Closure lists the transitive dependencies of a change in ascending order.
func (a *ChangeConflictArbiter) Closure(id string) ([]string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	record, ok := a.changes[id]
	if !ok {
		return nil, ErrUnknownChange
	}
	return append([]string(nil), record.closure...), nil
}

// Conflicts lists the active reservations that block a change.
func (a *ChangeConflictArbiter) Conflicts(id string) ([]Conflict, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	record, ok := a.changes[id]
	if !ok {
		return nil, ErrUnknownChange
	}
	return a.conflictsLocked(record.change), nil
}

// Activate reserves the resources of a queued change.
func (a *ChangeConflictArbiter) Activate(id string, at time.Time) (Change, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	record, ok := a.changes[id]
	if !ok {
		return Change{}, ErrUnknownChange
	}
	if record.change.State != ChangeQueued {
		return Change{}, ErrInvalidState
	}
	if a.queueExpired(record.change, at) {
		record.change.State = ChangeManual
		return Change{}, ErrInvalidState
	}
	for _, dependency := range record.closure {
		dep, exists := a.changes[dependency]
		if !exists {
			return Change{}, ErrUnknownChange
		}
		if dep.change.State != ChangeCompleted {
			return Change{}, ErrDependencyPending
		}
	}
	if conflicts := a.conflictsLocked(record.change); len(conflicts) != 0 {
		return Change{}, ErrResourceConflict
	}

	for _, resource := range record.change.Resources {
		if resource.Exclusive {
			a.reservations[resource.ID] = record.change.ID
		}
	}
	record.change.State = ChangeActive
	record.change.ActivatedAt = at
	return cloneChange(record.change), nil
}

// Complete releases the reservations of an active change.
func (a *ChangeConflictArbiter) Complete(id string, at time.Time) (Change, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	record, ok := a.changes[id]
	if !ok {
		return Change{}, ErrUnknownChange
	}
	if record.change.State != ChangeActive {
		return Change{}, ErrInvalidState
	}
	a.releaseReservationsLocked(id)
	record.change.State = ChangeCompleted
	return cloneChange(record.change), nil
}

// Abort cancels a change and releases all reservations.
func (a *ChangeConflictArbiter) Abort(id, reason string) (Change, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	record, ok := a.changes[id]
	if !ok {
		return Change{}, ErrUnknownChange
	}
	if record.change.State == ChangeCompleted || record.change.State == ChangeAborted {
		return Change{}, ErrInvalidState
	}
	a.releaseReservationsLocked(id)
	record.change.State = ChangeAborted
	return cloneChange(record.change), nil
}

// Queue lists the queued changes in arbitration order.
func (a *ChangeConflictArbiter) Queue() []QueueEntry {
	a.mu.RLock()
	defer a.mu.RUnlock()

	records := a.orderedQueuedLocked()
	entries := make([]QueueEntry, 0, len(records))
	for _, record := range records {
		entries = append(entries, QueueEntry{
			ChangeID:  record.change.ID,
			Priority:  record.change.Priority,
			Emergency: record.change.Emergency,
			Since:     record.change.SubmittedAt,
			State:     record.change.State,
		})
	}
	return entries
}

// Expire moves queued changes past their timeout to manual handling.
func (a *ChangeConflictArbiter) Expire(now time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	expired := 0
	for _, record := range a.changes {
		if record.change.State != ChangeQueued || !a.queueExpired(record.change, now) {
			continue
		}
		a.releaseReservationsLocked(record.change.ID)
		record.change.State = ChangeManual
		expired++
	}
	return expired
}

// StateOf returns one change.
func (a *ChangeConflictArbiter) StateOf(id string) (Change, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	record, ok := a.changes[id]
	if !ok {
		return Change{}, ErrUnknownChange
	}
	return cloneChange(record.change), nil
}

// Stats returns the arbiter counters.
func (a *ChangeConflictArbiter) Stats() ArbiterStats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stats := ArbiterStats{Total: len(a.changes)}
	for _, record := range a.changes {
		switch record.change.State {
		case ChangeQueued:
			stats.Queued++
		case ChangeActive:
			stats.Active++
		case ChangeCompleted:
			stats.Completed++
		case ChangeAborted:
			stats.Aborted++
		case ChangeManual:
			stats.Manual++
		}
	}
	return stats
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version      int               `json:"version"`
	Changes      []snapshotChange  `json:"changes"`
	QueueOrder   []string          `json:"queue_order"`
	Reservations map[string]string `json:"reservations"`
}

type snapshotChange struct {
	ID          string     `json:"id"`
	Owner       string     `json:"owner"`
	Priority    int        `json:"priority"`
	Emergency   bool       `json:"emergency"`
	State       string     `json:"state"`
	Resources   []Resource `json:"resources"`
	DependsOn   []string   `json:"depends_on"`
	SubmittedAt time.Time  `json:"submitted_at"`
	ActivatedAt time.Time  `json:"activated_at"`
}

// Snapshot serialises reservations, queue order and change states.
func (a *ChangeConflictArbiter) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	records := make([]*changeRecord, 0, len(a.changes))
	for _, record := range a.changes {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].change.ID < records[j].change.ID
	})

	payload := snapshotPayload{
		Version:      snapshotVersion,
		Changes:      make([]snapshotChange, 0, len(records)),
		QueueOrder:   make([]string, 0, len(records)),
		Reservations: make(map[string]string, len(a.reservations)),
	}
	for _, record := range records {
		payload.Changes = append(payload.Changes, snapshotChange{
			ID:          record.change.ID,
			Owner:       record.change.Owner,
			Priority:    record.change.Priority,
			Emergency:   record.change.Emergency,
			State:       record.change.State,
			Resources:   cloneResources(record.change.Resources),
			DependsOn:   cloneStrings(record.change.DependsOn),
			SubmittedAt: record.change.SubmittedAt,
			ActivatedAt: record.change.ActivatedAt,
		})
	}
	for _, record := range a.orderedQueuedLocked() {
		payload.QueueOrder = append(payload.QueueOrder, record.change.ID)
	}
	for resource, holder := range a.reservations {
		payload.Reservations[resource] = holder
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the arbiter state from a snapshot payload.
func (a *ChangeConflictArbiter) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return err
	}
	changes, reservations, err := a.validateSnapshot(payload)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.changes = changes
	a.reservations = reservations
	return nil
}

func validateResourceSet(resources []Resource, max int) error {
	if len(resources) > max {
		return ErrTooManyResources
	}
	seen := make(map[string]struct{}, len(resources))
	for _, resource := range resources {
		if strings.TrimSpace(resource.ID) == "" {
			return ErrInvalidChange
		}
		if _, exists := seen[resource.ID]; exists {
			return ErrInvalidChange
		}
		seen[resource.ID] = struct{}{}
	}
	return nil
}

func (a *ChangeConflictArbiter) dependencyInfoLocked(dependencies []string) ([]string, []string, int, error) {
	normalized := make([]string, 0, len(dependencies))
	seen := make(map[string]struct{}, len(dependencies))
	closureSet := make(map[string]struct{})
	depth := 0

	for _, dependency := range dependencies {
		record, ok := a.changes[dependency]
		if !ok {
			return nil, nil, 0, ErrUnknownChange
		}
		if _, exists := seen[dependency]; exists {
			continue
		}
		seen[dependency] = struct{}{}
		normalized = append(normalized, dependency)
		closureSet[dependency] = struct{}{}
		for _, transitive := range record.closure {
			closureSet[transitive] = struct{}{}
		}
		if dependencyDepth := record.depth + 1; dependencyDepth > depth {
			depth = dependencyDepth
		}
	}

	closure := make([]string, 0, len(closureSet))
	for dependency := range closureSet {
		closure = append(closure, dependency)
	}
	sort.Strings(closure)
	return normalized, closure, depth, nil
}

func (a *ChangeConflictArbiter) queuedCountLocked() int {
	count := 0
	for _, record := range a.changes {
		if record.change.State == ChangeQueued {
			count++
		}
	}
	return count
}

func (a *ChangeConflictArbiter) orderedQueuedLocked() []*changeRecord {
	records := make([]*changeRecord, 0)
	for _, record := range a.changes {
		if record.change.State == ChangeQueued {
			records = append(records, record)
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return queueBefore(records[i].change, records[j].change)
	})
	return records
}

func queueBefore(left, right Change) bool {
	if left.Emergency != right.Emergency {
		return left.Emergency
	}
	if left.Priority != right.Priority {
		return left.Priority > right.Priority
	}
	leftSubmitted := left.SubmittedAt.Round(0).UnixNano()
	rightSubmitted := right.SubmittedAt.Round(0).UnixNano()
	if leftSubmitted != rightSubmitted {
		return leftSubmitted < rightSubmitted
	}
	return left.ID < right.ID
}

func (a *ChangeConflictArbiter) queueExpired(change Change, now time.Time) bool {
	if a.cfg.QueueTimeout <= 0 {
		return false
	}
	deadline := change.SubmittedAt.Round(0).Add(a.cfg.QueueTimeout)
	return !now.Round(0).Before(deadline)
}

func (a *ChangeConflictArbiter) conflictsLocked(target Change) []Conflict {
	conflicts := make(map[string]Conflict)
	add := func(resourceID, holderID string) {
		key := resourceID + "\x00" + holderID
		conflicts[key] = Conflict{
			ChangeID:   target.ID,
			ResourceID: resourceID,
			HolderID:   holderID,
		}
	}

	for _, holder := range a.changes {
		if holder.change.State != ChangeActive || holder.change.ID == target.ID {
			continue
		}
		for _, targetResource := range target.Resources {
			for _, holderResource := range holder.change.Resources {
				if targetResource.ID != holderResource.ID {
					continue
				}
				if targetResource.Exclusive || holderResource.Exclusive {
					add(targetResource.ID, holder.change.ID)
				}
			}
		}
	}
	for _, resource := range target.Resources {
		if holderID, reserved := a.reservations[resource.ID]; reserved && holderID != target.ID {
			add(resource.ID, holderID)
		}
	}

	result := make([]Conflict, 0, len(conflicts))
	for _, conflict := range conflicts {
		result = append(result, conflict)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ChangeID != result[j].ChangeID {
			return result[i].ChangeID < result[j].ChangeID
		}
		if result[i].ResourceID != result[j].ResourceID {
			return result[i].ResourceID < result[j].ResourceID
		}
		return result[i].HolderID < result[j].HolderID
	})
	return result
}

func (a *ChangeConflictArbiter) releaseReservationsLocked(changeID string) {
	for resource, holder := range a.reservations {
		if holder == changeID {
			delete(a.reservations, resource)
		}
	}
}

func cloneChange(change Change) Change {
	change.Resources = cloneResources(change.Resources)
	change.DependsOn = cloneStrings(change.DependsOn)
	return change
}

func cloneResources(resources []Resource) []Resource {
	if resources == nil {
		return nil
	}
	cloned := make([]Resource, len(resources))
	copy(cloned, resources)
	return cloned
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	cloned := make([]string, len(values))
	copy(cloned, values)
	return cloned
}

func decodeSnapshot(data []byte) (*snapshotPayload, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var payload snapshotPayload
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data", ErrBadSnapshot)
	}
	return &payload, nil
}

func (a *ChangeConflictArbiter) validateSnapshot(payload *snapshotPayload) (map[string]*changeRecord, map[string]string, error) {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
	}

	if payload.Version != snapshotVersion || payload.Changes == nil || payload.QueueOrder == nil || payload.Reservations == nil {
		return nil, nil, bad("missing or unsupported snapshot fields")
	}

	changes := make(map[string]*changeRecord, len(payload.Changes))
	for _, snapshot := range payload.Changes {
		if strings.TrimSpace(snapshot.ID) == "" || strings.TrimSpace(snapshot.Owner) == "" {
			return nil, nil, bad("invalid change identity")
		}
		if _, exists := changes[snapshot.ID]; exists {
			return nil, nil, bad("duplicate change %q", snapshot.ID)
		}
		if !validState(snapshot.State) || snapshot.Resources == nil {
			return nil, nil, bad("invalid change %q", snapshot.ID)
		}
		if err := validateResourceSet(snapshot.Resources, a.cfg.MaxResourcesPerChange); err != nil {
			return nil, nil, bad("invalid resources for %q", snapshot.ID)
		}
		seenDependencies := make(map[string]struct{}, len(snapshot.DependsOn))
		for _, dependency := range snapshot.DependsOn {
			if _, exists := seenDependencies[dependency]; exists {
				return nil, nil, bad("duplicate dependency for %q", snapshot.ID)
			}
			seenDependencies[dependency] = struct{}{}
		}
		changes[snapshot.ID] = &changeRecord{change: Change{
			ID:          snapshot.ID,
			Owner:       snapshot.Owner,
			Priority:    snapshot.Priority,
			Emergency:   snapshot.Emergency,
			State:       snapshot.State,
			Resources:   cloneResources(snapshot.Resources),
			DependsOn:   cloneStrings(snapshot.DependsOn),
			SubmittedAt: snapshot.SubmittedAt,
			ActivatedAt: snapshot.ActivatedAt,
		}}
	}

	const (
		visiting = 1
		visited  = 2
	)
	status := make(map[string]int, len(changes))
	var visit func(string) error
	visit = func(id string) error {
		switch status[id] {
		case visiting:
			return bad("dependency cycle at %q", id)
		case visited:
			return nil
		}
		status[id] = visiting
		record := changes[id]
		closureSet := make(map[string]struct{})
		depth := 0
		for _, dependency := range record.change.DependsOn {
			dependencyRecord, exists := changes[dependency]
			if !exists {
				return bad("unknown dependency %q for %q", dependency, id)
			}
			if err := visit(dependency); err != nil {
				return err
			}
			closureSet[dependency] = struct{}{}
			for _, transitive := range dependencyRecord.closure {
				closureSet[transitive] = struct{}{}
			}
			if dependencyDepth := dependencyRecord.depth + 1; dependencyDepth > depth {
				depth = dependencyDepth
			}
		}
		record.depth = depth
		record.closure = make([]string, 0, len(closureSet))
		for dependency := range closureSet {
			record.closure = append(record.closure, dependency)
		}
		sort.Strings(record.closure)
		if depth > a.cfg.MaxClosureDepth {
			return bad("closure depth exceeded for %q", id)
		}
		status[id] = visited
		return nil
	}
	for id := range changes {
		if err := visit(id); err != nil {
			return nil, nil, err
		}
	}

	queued := make([]*changeRecord, 0)
	for _, record := range changes {
		if record.change.State == ChangeQueued {
			queued = append(queued, record)
		}
	}
	if len(queued) > a.cfg.MaxQueueLength {
		return nil, nil, bad("queue limit exceeded")
	}
	sort.Slice(queued, func(i, j int) bool {
		return queueBefore(queued[i].change, queued[j].change)
	})
	if len(payload.QueueOrder) != len(queued) {
		return nil, nil, bad("queue order length mismatch")
	}
	for index, id := range payload.QueueOrder {
		if queued[index].change.ID != id {
			return nil, nil, bad("queue order mismatch")
		}
	}

	claims := make(map[string][]struct {
		changeID  string
		exclusive bool
	})
	for id, record := range changes {
		if record.change.State != ChangeActive {
			continue
		}
		for _, resource := range record.change.Resources {
			claims[resource.ID] = append(claims[resource.ID], struct {
				changeID  string
				exclusive bool
			}{changeID: id, exclusive: resource.Exclusive})
		}
	}
	expectedReservations := make(map[string]string)
	for resourceID, resourceClaims := range claims {
		anyExclusive := false
		for _, claim := range resourceClaims {
			if claim.exclusive {
				anyExclusive = true
				expectedReservations[resourceID] = claim.changeID
			}
		}
		if len(resourceClaims) > 1 && anyExclusive {
			return nil, nil, bad("active resource conflict for %q", resourceID)
		}
	}
	if len(payload.Reservations) != len(expectedReservations) {
		return nil, nil, bad("reservation set mismatch")
	}
	for resourceID, holderID := range expectedReservations {
		if payload.Reservations[resourceID] != holderID {
			return nil, nil, bad("reservation mismatch for %q", resourceID)
		}
	}
	for resourceID := range payload.Reservations {
		if _, exists := expectedReservations[resourceID]; !exists {
			return nil, nil, bad("unexpected reservation for %q", resourceID)
		}
	}

	reservations := make(map[string]string, len(expectedReservations))
	for resourceID, holderID := range expectedReservations {
		reservations[resourceID] = holderID
	}
	return changes, reservations, nil
}

func validState(state string) bool {
	switch state {
	case ChangeQueued, ChangeActive, ChangeCompleted, ChangeAborted, ChangeManual:
		return true
	default:
		return false
	}
}
