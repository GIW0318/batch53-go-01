package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSwitch       = errors.New("invalid degradation switch")
	ErrDuplicateSwitch     = errors.New("duplicate degradation switch")
	ErrUnknownSwitch       = errors.New("unknown degradation switch")
	ErrSwitchLimit         = errors.New("degradation switch limit reached")
	ErrDependencyCycle     = errors.New("dependency cycle rejected")
	ErrDependencyDepth     = errors.New("dependency depth limit reached")
	ErrNotOwner            = errors.New("switch is owned by another operator")
	ErrMutexConflict       = errors.New("mutex group already has a disabled switch")
	ErrUpstreamNotReady    = errors.New("upstream switch is not recovered and healthy")
	ErrRecoveryWaitTooLong = errors.New("recovery wait exceeds the limit")
	ErrInvalidRecovery     = errors.New("invalid recovery request")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// Switch states.
const (
	SwitchEnabled  = "enabled"
	SwitchDisabled = "disabled"
)

const (
	recoveryPending = "pending"
	recoveryBlocked = "blocked"

	snapshotMagic   = "gsb.degradation-switch-graph"
	snapshotVersion = 1
	maxWarnings     = 64
)

// GraphConfig bounds the graph and the recovery waits. MaxDependencyDepth is
// the longest dependency chain measured in edges.
type GraphConfig struct {
	MaxSwitches        int
	MaxDependencyDepth int
	MaxRecoveryWait    time.Duration
}

// SwitchSpec is the registration description of a switch.
type SwitchSpec struct {
	ID         string
	Owner      string
	MutexGroup string
}

// Switch is one node of the degradation graph.
type Switch struct {
	ID         string
	Owner      string
	MutexGroup string
	State      string
	Version    int64
	Healthy    bool
}

// SwitchChange is one applied state transition.
type SwitchChange struct {
	SwitchID string
	From     string
	To       string
	Version  int64
	Reason   string
}

// RecoveryRequest is a scheduled recovery of one switch.
type RecoveryRequest struct {
	SwitchID string
	Due      time.Time
	Status   string
}

// GraphStats reports the switch graph counters.
type GraphStats struct {
	Switches          int
	Edges             int
	Disabled          int
	PendingRecoveries int
}

type dependencyEdge struct {
	Dependent  string `json:"dependent"`
	Dependency string `json:"dependency"`
}

type recoveryRecord struct {
	Request RecoveryRequest
	Version int64
}

type snapshotRecovery struct {
	SwitchID string    `json:"switchID"`
	Due      time.Time `json:"due"`
	Status   string    `json:"status"`
	Version  int64     `json:"version"`
}

type snapshotPayload struct {
	Switches     []Switch           `json:"switches"`
	Edges        []dependencyEdge   `json:"edges"`
	Recoveries   []snapshotRecovery `json:"recoveries"`
	Warnings     []string           `json:"warnings,omitempty"`
	WarningCount int                `json:"warningCount,omitempty"`
}

type snapshotEnvelope struct {
	Magic   string          `json:"magic"`
	Version int             `json:"version"`
	Payload json.RawMessage `json:"payload"`
	Digest  string          `json:"digest"`
}

// DegradationSwitchGraph keeps switches, dependency edges and owners.
type DegradationSwitchGraph struct {
	mu sync.RWMutex

	cfg GraphConfig

	switches map[string]*Switch
	order    []string

	dependencies   map[string]map[string]struct{}
	dependents     map[string]map[string]struct{}
	dependentOrder map[string][]string
	edges          []dependencyEdge

	recoveries map[string]recoveryRecord
	warnings   []string
	warnCount  int
}

// NewDegradationSwitchGraph builds an empty switch graph.
func NewDegradationSwitchGraph(cfg GraphConfig) *DegradationSwitchGraph {
	return &DegradationSwitchGraph{
		cfg:            cfg,
		switches:       make(map[string]*Switch),
		dependencies:   make(map[string]map[string]struct{}),
		dependents:     make(map[string]map[string]struct{}),
		dependentOrder: make(map[string][]string),
		recoveries:     make(map[string]recoveryRecord),
	}
}

// Register adds a switch in the enabled state.
func (g *DegradationSwitchGraph) Register(spec SwitchSpec) error {
	id := strings.TrimSpace(spec.ID)
	owner := strings.TrimSpace(spec.Owner)
	if id == "" || owner == "" {
		return ErrInvalidSwitch
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.switches[id]; exists {
		return ErrDuplicateSwitch
	}
	if len(g.switches) >= g.cfg.MaxSwitches {
		return ErrSwitchLimit
	}

	g.switches[id] = &Switch{
		ID:         id,
		Owner:      owner,
		MutexGroup: strings.TrimSpace(spec.MutexGroup),
		State:      SwitchEnabled,
		Version:    0,
		Healthy:    true,
	}
	g.order = append(g.order, id)
	return nil
}

// AddDependency declares that dependent relies on dependency.
func (g *DegradationSwitchGraph) AddDependency(dependent, dependency string) error {
	dependent = strings.TrimSpace(dependent)
	dependency = strings.TrimSpace(dependency)

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.switches[dependent]; !ok {
		return ErrUnknownSwitch
	}
	if _, ok := g.switches[dependency]; !ok {
		return ErrUnknownSwitch
	}
	if dependent == dependency || pathExists(dependency, dependent, g.dependencies) {
		return ErrDependencyCycle
	}
	if _, exists := g.dependencies[dependent][dependency]; exists {
		return nil
	}
	if g.pathThroughNewEdge(dependent, dependency) > g.cfg.MaxDependencyDepth {
		return ErrDependencyDepth
	}

	if g.dependencies[dependent] == nil {
		g.dependencies[dependent] = make(map[string]struct{})
	}
	if g.dependents[dependency] == nil {
		g.dependents[dependency] = make(map[string]struct{})
	}
	g.dependencies[dependent][dependency] = struct{}{}
	g.dependents[dependency][dependent] = struct{}{}
	g.dependentOrder[dependency] = append(g.dependentOrder[dependency], dependent)
	g.edges = append(g.edges, dependencyEdge{Dependent: dependent, Dependency: dependency})
	return nil
}

// Disable turns a switch off and propagates to its dependents.
func (g *DegradationSwitchGraph) Disable(id, actor string) ([]SwitchChange, error) {
	id = strings.TrimSpace(id)
	actor = strings.TrimSpace(actor)

	g.mu.Lock()
	defer g.mu.Unlock()

	sw, ok := g.switches[id]
	if !ok {
		return nil, ErrUnknownSwitch
	}
	if sw.Owner != actor {
		return nil, ErrNotOwner
	}
	if sw.State == SwitchDisabled {
		return nil, nil
	}

	order := g.reverseDependencyOrder(id)
	planned := make([]string, 0, len(order))
	for _, switchID := range order {
		if g.switches[switchID].State == SwitchEnabled {
			planned = append(planned, switchID)
		}
	}
	if g.mutexConflictLocked(planned) {
		return nil, ErrMutexConflict
	}

	changes := make([]SwitchChange, 0, len(planned))
	for _, switchID := range planned {
		reason := "dependency propagation"
		if switchID == id {
			reason = "manual disable"
		}
		changes = append(changes, g.applyStateLocked(switchID, SwitchDisabled, reason))
	}
	return changes, nil
}

// Enable turns a switch on after its upstreams are recovered and healthy.
func (g *DegradationSwitchGraph) Enable(id, actor string) ([]SwitchChange, error) {
	id = strings.TrimSpace(id)
	actor = strings.TrimSpace(actor)

	g.mu.Lock()
	defer g.mu.Unlock()

	sw, ok := g.switches[id]
	if !ok {
		return nil, ErrUnknownSwitch
	}
	if sw.Owner != actor {
		return nil, ErrNotOwner
	}
	if sw.State == SwitchEnabled {
		return nil, nil
	}
	if !g.upstreamsReadyLocked(id) {
		return nil, ErrUpstreamNotReady
	}

	return []SwitchChange{g.applyStateLocked(id, SwitchEnabled, "manual enable")}, nil
}

// RequestRecovery schedules an automatic recovery of a disabled switch.
func (g *DegradationSwitchGraph) RequestRecovery(id string, now, due time.Time) (RecoveryRequest, error) {
	id = strings.TrimSpace(id)

	g.mu.Lock()
	defer g.mu.Unlock()

	sw, ok := g.switches[id]
	if !ok {
		return RecoveryRequest{}, ErrUnknownSwitch
	}
	if sw.State != SwitchDisabled {
		return RecoveryRequest{}, ErrInvalidRecovery
	}
	wait := due.Sub(now)
	if wait < 0 {
		return RecoveryRequest{}, ErrInvalidRecovery
	}
	if wait > g.cfg.MaxRecoveryWait {
		return RecoveryRequest{}, ErrRecoveryWaitTooLong
	}

	req := RecoveryRequest{
		SwitchID: id,
		Due:      due,
		Status:   recoveryPending,
	}
	g.recoveries[id] = recoveryRecord{Request: req, Version: sw.Version}
	return req, nil
}

// RecoverDue applies the recovery requests whose deadline has passed.
func (g *DegradationSwitchGraph) RecoverDue(now time.Time) ([]SwitchChange, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	due := make([]string, 0, len(g.recoveries))
	for id, record := range g.recoveries {
		if !record.Request.Due.After(now) {
			due = append(due, id)
		}
	}
	if len(due) == 0 {
		return nil, nil
	}

	// Recover dependencies first so a due chain can recover in one pass.
	index := make(map[string]int, len(g.order))
	for i, id := range g.order {
		index[id] = i
	}
	sort.SliceStable(due, func(i, j int) bool {
		left, right := due[i], due[j]
		leftDepth, rightDepth := g.dependencyDepthLocked(left), g.dependencyDepthLocked(right)
		if leftDepth != rightDepth {
			return leftDepth < rightDepth
		}
		return index[left] < index[right]
	})

	changes := make([]SwitchChange, 0, len(due))
	for _, id := range due {
		record, exists := g.recoveries[id]
		if !exists {
			continue
		}
		sw, exists := g.switches[id]
		if !exists {
			delete(g.recoveries, id)
			g.addWarningLocked("recovery request references an unknown switch: " + id)
			continue
		}
		if record.Version != sw.Version || sw.State != SwitchDisabled {
			delete(g.recoveries, id)
			g.addWarningLocked("stale recovery request discarded for " + id)
			continue
		}
		if !g.upstreamsReadyLocked(id) {
			record.Request.Status = recoveryBlocked
			g.recoveries[id] = record
			g.addWarningLocked("recovery blocked because an upstream is unavailable: " + id)
			continue
		}
		changes = append(changes, g.applyStateLocked(id, SwitchEnabled, "automatic recovery"))
	}
	return changes, nil
}

// StateOf returns one switch.
func (g *DegradationSwitchGraph) StateOf(id string) (Switch, error) {
	id = strings.TrimSpace(id)

	g.mu.RLock()
	defer g.mu.RUnlock()

	sw, ok := g.switches[id]
	if !ok {
		return Switch{}, ErrUnknownSwitch
	}
	return *sw, nil
}

// TransferOwnership hands a switch over to another operator.
func (g *DegradationSwitchGraph) TransferOwnership(id, newOwner string) error {
	id = strings.TrimSpace(id)
	newOwner = strings.TrimSpace(newOwner)

	g.mu.Lock()
	defer g.mu.Unlock()

	sw, ok := g.switches[id]
	if !ok {
		return ErrUnknownSwitch
	}
	if newOwner == "" {
		return ErrInvalidSwitch
	}
	sw.Owner = newOwner
	return nil
}

// SetHealth records the health signal of a switch.
func (g *DegradationSwitchGraph) SetHealth(id string, healthy bool) error {
	id = strings.TrimSpace(id)

	g.mu.Lock()
	defer g.mu.Unlock()

	sw, ok := g.switches[id]
	if !ok {
		return ErrUnknownSwitch
	}
	sw.Healthy = healthy
	return nil
}

// Stats returns the graph counters.
func (g *DegradationSwitchGraph) Stats() GraphStats {
	g.mu.RLock()
	defer g.mu.RUnlock()

	stats := GraphStats{
		Switches:          len(g.switches),
		Edges:             len(g.edges),
		PendingRecoveries: len(g.recoveries),
	}
	for _, sw := range g.switches {
		if sw.State == SwitchDisabled {
			stats.Disabled++
		}
	}
	return stats
}

// Warnings returns retained recovery warnings, oldest first.
func (g *DegradationSwitchGraph) Warnings() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return append([]string(nil), g.warnings...)
}

// Snapshot serialises switches, edges, versions and pending recoveries.
func (g *DegradationSwitchGraph) Snapshot() ([]byte, error) {
	g.mu.RLock()
	payload := snapshotPayload{
		Switches:     make([]Switch, 0, len(g.order)),
		Edges:        append([]dependencyEdge(nil), g.edges...),
		Recoveries:   make([]snapshotRecovery, 0, len(g.recoveries)),
		Warnings:     append([]string(nil), g.warnings...),
		WarningCount: g.warnCount,
	}
	for _, id := range g.order {
		payload.Switches = append(payload.Switches, *g.switches[id])
	}
	index := make(map[string]int, len(g.order))
	for i, id := range g.order {
		index[id] = i
	}
	for _, record := range g.recoveries {
		payload.Recoveries = append(payload.Recoveries, snapshotRecovery{
			SwitchID: record.Request.SwitchID,
			Due:      record.Request.Due,
			Status:   record.Request.Status,
			Version:  record.Version,
		})
	}
	g.mu.RUnlock()

	sort.SliceStable(payload.Recoveries, func(i, j int) bool {
		return index[payload.Recoveries[i].SwitchID] < index[payload.Recoveries[j].SwitchID]
	})

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("snapshot encode: %w", err)
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Payload: raw,
		Digest:  hex.EncodeToString(sum[:]),
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("snapshot envelope encode: %w", err)
	}
	return data, nil
}

// Restore replaces the graph from a snapshot payload.
func (g *DegradationSwitchGraph) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Digest != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	candidate, err := g.candidateFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.switches = candidate.switches
	g.order = candidate.order
	g.dependencies = candidate.dependencies
	g.dependents = candidate.dependents
	g.dependentOrder = candidate.dependentOrder
	g.edges = candidate.edges
	g.recoveries = candidate.recoveries
	g.warnings = candidate.warnings
	g.warnCount = candidate.warnCount
	g.mu.Unlock()
	return nil
}

func (g *DegradationSwitchGraph) candidateFromSnapshot(payload snapshotPayload) (*DegradationSwitchGraph, error) {
	candidate := NewDegradationSwitchGraph(g.cfg)

	for _, sw := range payload.Switches {
		if sw.ID != strings.TrimSpace(sw.ID) || sw.Owner != strings.TrimSpace(sw.Owner) ||
			sw.MutexGroup != strings.TrimSpace(sw.MutexGroup) {
			return nil, ErrBadSnapshot
		}
		if sw.State != SwitchEnabled && sw.State != SwitchDisabled {
			return nil, ErrBadSnapshot
		}
		if sw.Version < 0 {
			return nil, ErrBadSnapshot
		}
		if err := candidate.Register(SwitchSpec{ID: sw.ID, Owner: sw.Owner, MutexGroup: sw.MutexGroup}); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
		}
		node := candidate.switches[sw.ID]
		node.State = sw.State
		node.Version = sw.Version
		node.Healthy = sw.Healthy
	}

	seenEdges := make(map[dependencyEdge]struct{}, len(payload.Edges))
	for _, edge := range payload.Edges {
		if edge.Dependent != strings.TrimSpace(edge.Dependent) || edge.Dependency != strings.TrimSpace(edge.Dependency) {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := seenEdges[edge]; duplicate {
			return nil, ErrBadSnapshot
		}
		seenEdges[edge] = struct{}{}
		if err := candidate.AddDependency(edge.Dependent, edge.Dependency); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
		}
	}

	disabledGroups := make(map[string]string)
	for _, id := range candidate.order {
		sw := candidate.switches[id]
		if sw.State != SwitchDisabled || sw.MutexGroup == "" {
			continue
		}
		if other, exists := disabledGroups[sw.MutexGroup]; exists {
			return nil, fmt.Errorf("%w: mutex group %q has disabled switches %s and %s", ErrBadSnapshot, sw.MutexGroup, other, id)
		}
		disabledGroups[sw.MutexGroup] = id
	}

	for _, req := range payload.Recoveries {
		if req.SwitchID != strings.TrimSpace(req.SwitchID) || (req.Status != recoveryPending && req.Status != recoveryBlocked) {
			return nil, ErrBadSnapshot
		}
		sw, exists := candidate.switches[req.SwitchID]
		if !exists || sw.State != SwitchDisabled || req.Version != sw.Version {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := candidate.recoveries[req.SwitchID]; duplicate {
			return nil, ErrBadSnapshot
		}
		candidate.recoveries[req.SwitchID] = recoveryRecord{
			Request: RecoveryRequest{SwitchID: req.SwitchID, Due: req.Due, Status: req.Status},
			Version: req.Version,
		}
	}

	if payload.WarningCount < 0 {
		return nil, ErrBadSnapshot
	}
	candidate.warnCount = payload.WarningCount
	if candidate.warnCount < len(payload.Warnings) {
		candidate.warnCount = len(payload.Warnings)
	}
	candidate.warnings = append([]string(nil), payload.Warnings...)
	if len(candidate.warnings) > maxWarnings {
		candidate.warnings = append([]string(nil), candidate.warnings[len(candidate.warnings)-maxWarnings:]...)
	}
	return candidate, nil
}

func (g *DegradationSwitchGraph) pathThroughNewEdge(dependent, dependency string) int {
	toMemo := make(map[string]int)
	fromMemo := make(map[string]int)
	var pathTo func(string) int
	pathTo = func(id string) int {
		if value, ok := toMemo[id]; ok {
			return value
		}
		best := 0
		for child := range g.dependents[id] {
			if candidate := 1 + pathTo(child); candidate > best {
				best = candidate
			}
		}
		toMemo[id] = best
		return best
	}
	var pathFrom func(string) int
	pathFrom = func(id string) int {
		if value, ok := fromMemo[id]; ok {
			return value
		}
		best := 0
		for upstream := range g.dependencies[id] {
			if candidate := 1 + pathFrom(upstream); candidate > best {
				best = candidate
			}
		}
		fromMemo[id] = best
		return best
	}
	return pathTo(dependent) + 1 + pathFrom(dependency)
}

func pathExists(start, target string, dependencies map[string]map[string]struct{}) bool {
	stack := []string{start}
	seen := make(map[string]struct{})
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == target {
			return true
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		for next := range dependencies[id] {
			stack = append(stack, next)
		}
	}
	return false
}

func (g *DegradationSwitchGraph) reverseDependencyOrder(target string) []string {
	seen := make(map[string]struct{})
	order := make([]string, 0)
	var visit func(string)
	visit = func(id string) {
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		for _, dependent := range g.dependentOrder[id] {
			visit(dependent)
		}
		order = append(order, id)
	}
	visit(target)
	return order
}

func (g *DegradationSwitchGraph) mutexConflictLocked(planned []string) bool {
	disabledGroups := make(map[string]struct{})
	for _, sw := range g.switches {
		if sw.State == SwitchDisabled && sw.MutexGroup != "" {
			disabledGroups[sw.MutexGroup] = struct{}{}
		}
	}
	claimedGroups := make(map[string]struct{})
	for _, id := range planned {
		group := g.switches[id].MutexGroup
		if group == "" {
			continue
		}
		if _, disabled := disabledGroups[group]; disabled {
			return true
		}
		if _, claimed := claimedGroups[group]; claimed {
			return true
		}
		claimedGroups[group] = struct{}{}
	}
	return false
}

func (g *DegradationSwitchGraph) upstreamsReadyLocked(id string) bool {
	stack := make([]string, 0, len(g.dependencies[id]))
	for dependency := range g.dependencies[id] {
		stack = append(stack, dependency)
	}
	seen := make(map[string]struct{})
	for len(stack) > 0 {
		index := len(stack) - 1
		upstream := stack[index]
		stack = stack[:index]
		if _, ok := seen[upstream]; ok {
			continue
		}
		seen[upstream] = struct{}{}
		sw, exists := g.switches[upstream]
		if !exists || sw.State != SwitchEnabled || !sw.Healthy {
			return false
		}
		for dependency := range g.dependencies[upstream] {
			stack = append(stack, dependency)
		}
	}
	return true
}

func (g *DegradationSwitchGraph) dependencyDepthLocked(id string) int {
	memo := make(map[string]int)
	var depth func(string) int
	depth = func(current string) int {
		if value, ok := memo[current]; ok {
			return value
		}
		best := 0
		for dependency := range g.dependencies[current] {
			if candidate := 1 + depth(dependency); candidate > best {
				best = candidate
			}
		}
		memo[current] = best
		return best
	}
	return depth(id)
}

func (g *DegradationSwitchGraph) applyStateLocked(id, to, reason string) SwitchChange {
	sw := g.switches[id]
	from := sw.State
	sw.State = to
	sw.Version++
	delete(g.recoveries, id)
	return SwitchChange{
		SwitchID: id,
		From:     from,
		To:       to,
		Version:  sw.Version,
		Reason:   reason,
	}
}

func (g *DegradationSwitchGraph) addWarningLocked(message string) {
	g.warnCount++
	if len(g.warnings) >= maxWarnings {
		g.warnings = append([]string(nil), g.warnings[len(g.warnings)-maxWarnings+1:]...)
	}
	g.warnings = append(g.warnings, message)
}
