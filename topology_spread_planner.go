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
)

var (
	ErrInvalidConstraint    = errors.New("invalid topology spread constraint")
	ErrConstraintLimit      = errors.New("constraint limit reached")
	ErrInvalidNode          = errors.New("invalid node")
	ErrNodeUnknown          = errors.New("node not observed")
	ErrNodeLimit            = errors.New("node limit reached")
	ErrPodLimit             = errors.New("pod limit reached")
	ErrDomainLimit          = errors.New("topology domain limit reached")
	ErrPodNodeMismatch      = errors.New("pod does not belong to the observed node")
	ErrDuplicatePod         = errors.New("duplicate pod in observation")
	ErrMissingTopologyKey   = errors.New("node misses a topology key")
	ErrUnschedulable        = errors.New("node violates a hard spread constraint")
	ErrNoConstraints        = errors.New("no spread constraint configured")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
	ErrSnapshotInconsistent = errors.New("snapshot counts do not match the pods")
)

// Allowed values of Constraint.WhenUnsatisfiable.
const (
	DoNotSchedule  = "DoNotSchedule"
	ScheduleAnyway = "ScheduleAnyway"
)

// Defaults applied when the planner configuration leaves a field unset.
const (
	DefaultMaxConstraints = 8
	DefaultMaxNodes       = 1000
	DefaultMaxPods        = 20000
	DefaultMaxDomains     = 64
)

const snapshotVersion = 1

// Constraint is one topology spread constraint.
type Constraint struct {
	Name              string
	TopologyKey       string
	Selector          map[string]string
	MaxSkew           int
	MinDomains        int
	WhenUnsatisfiable string
}

// NodeInfo is one observed node with its topology labels.
type NodeInfo struct {
	Name   string
	Labels map[string]string
}

// PodInfo is one observed pod and its owning node.
type PodInfo struct {
	Name   string
	Node   string
	Labels map[string]string
}

// Score is the placement score of one node.
type Score struct {
	Node    string
	Domain  string
	Skew    int
	Value   int
	Details []string
}

// PlannerConfig carries the hard limits of the planner.
type PlannerConfig struct {
	MaxConstraints int
	MaxNodes       int
	MaxPods        int
	MaxDomains     int
}

type nodeState struct {
	labels map[string]string
	pods   map[string]PodInfo
}

type plannerState struct {
	constraints []Constraint
	nodes       map[string]nodeState
	podOwners   map[string]string
	version     uint64
}

// TopologySpreadPlanner scores nodes against topology spread constraints.
type TopologySpreadPlanner struct {
	mu    sync.RWMutex
	cfg   PlannerConfig
	state *plannerState
}

// NewTopologySpreadPlanner builds an empty planner with the given limits.
func NewTopologySpreadPlanner(cfg PlannerConfig) *TopologySpreadPlanner {
	if cfg.MaxConstraints <= 0 {
		cfg.MaxConstraints = DefaultMaxConstraints
	}
	if cfg.MaxNodes <= 0 {
		cfg.MaxNodes = DefaultMaxNodes
	}
	if cfg.MaxPods <= 0 {
		cfg.MaxPods = DefaultMaxPods
	}
	if cfg.MaxDomains <= 0 {
		cfg.MaxDomains = DefaultMaxDomains
	}

	return &TopologySpreadPlanner{
		cfg: cfg,
		state: &plannerState{
			constraints: []Constraint{},
			nodes:       map[string]nodeState{},
			podOwners:   map[string]string{},
		},
	}
}

// SetConstraints replaces the configured constraints.
func (p *TopologySpreadPlanner) SetConstraints(constraints []Constraint) error {
	if len(constraints) > p.cfg.MaxConstraints {
		return ErrConstraintLimit
	}
	if err := validateConstraints(constraints); err != nil {
		return err
	}

	copied := make([]Constraint, len(constraints))
	for i, constraint := range constraints {
		copied[i] = cloneConstraint(constraint)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	st := p.state
	if err := checkDomainLimit(copied, st.nodes, "", nil, p.cfg.MaxDomains); err != nil {
		return err
	}
	p.state = &plannerState{
		constraints: copied,
		nodes:       st.nodes,
		podOwners:   st.podOwners,
		version:     st.version + 1,
	}
	return nil
}

// Constraints lists the configured constraints.
func (p *TopologySpreadPlanner) Constraints() []Constraint {
	st := p.currentState()
	out := make([]Constraint, len(st.constraints))
	for i, constraint := range st.constraints {
		out[i] = cloneConstraint(constraint)
	}
	return out
}

// Observe records one node and its pods.
func (p *TopologySpreadPlanner) Observe(node NodeInfo, pods []PodInfo) error {
	if strings.TrimSpace(node.Name) == "" {
		return ErrInvalidNode
	}

	incoming := make(map[string]PodInfo, len(pods))
	for _, pod := range pods {
		if strings.TrimSpace(pod.Name) == "" {
			return ErrInvalidNode
		}
		if pod.Node != node.Name {
			return ErrPodNodeMismatch
		}
		if _, exists := incoming[pod.Name]; exists {
			return ErrDuplicatePod
		}
		incoming[pod.Name] = clonePod(pod)
	}
	labels := cloneStringMap(node.Labels)

	p.mu.Lock()
	defer p.mu.Unlock()

	st := p.state
	oldNode, nodeExists := st.nodes[node.Name]
	if !nodeExists && len(st.nodes) >= p.cfg.MaxNodes {
		return ErrNodeLimit
	}

	removed := 0
	for name := range oldNode.pods {
		if _, kept := incoming[name]; kept {
			continue
		}
		if owner, ok := st.podOwners[name]; ok && owner == node.Name {
			removed++
		}
	}
	added := 0
	for name := range incoming {
		if _, exists := st.podOwners[name]; !exists {
			added++
		}
	}
	if len(st.podOwners)-removed+added > p.cfg.MaxPods {
		return ErrPodLimit
	}

	if err := checkDomainLimit(st.constraints, st.nodes, node.Name, labels, p.cfg.MaxDomains); err != nil {
		return ErrDomainLimit
	}

	nodes := make(map[string]nodeState, len(st.nodes)+1)
	for name, observed := range st.nodes {
		nodes[name] = observed
	}
	owners := make(map[string]string, len(st.podOwners)+added)
	for name, owner := range st.podOwners {
		owners[name] = owner
	}

	for name := range oldNode.pods {
		if _, kept := incoming[name]; kept {
			continue
		}
		if owner, ok := owners[name]; ok && owner == node.Name {
			delete(owners, name)
		}
	}

	for name := range incoming {
		if owner, ok := owners[name]; ok && owner != node.Name {
			other := nodes[owner]
			otherPods := make(map[string]PodInfo, len(other.pods))
			for podName, podInfo := range other.pods {
				otherPods[podName] = podInfo
			}
			delete(otherPods, name)
			other.pods = otherPods
			nodes[owner] = other
		}
		owners[name] = node.Name
	}

	podMap := make(map[string]PodInfo, len(incoming))
	for name, pod := range incoming {
		podMap[name] = pod
	}
	nodes[node.Name] = nodeState{labels: labels, pods: podMap}
	p.state = &plannerState{
		constraints: st.constraints,
		nodes:       nodes,
		podOwners:   owners,
		version:     st.version + 1,
	}
	return nil
}

// Nodes lists the observed node names in order.
func (p *TopologySpreadPlanner) Nodes() []string {
	st := p.currentState()
	names := make([]string, 0, len(st.nodes))
	for name := range st.nodes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// DomainCounts reports the per-domain matching pod counts of one constraint.
func (p *TopologySpreadPlanner) DomainCounts(constraint string) (map[string]int, error) {
	st := p.currentState()
	for _, configured := range st.constraints {
		if configured.Name == constraint {
			return domainCountsFor(configured, st.nodes), nil
		}
	}
	return nil, ErrInvalidConstraint
}

// Score evaluates placing the pod on the node.
func (p *TopologySpreadPlanner) Score(pod PodInfo, node string) (Score, error) {
	st := p.currentState()
	evaluations, err := evaluatePlacement(st, pod, node)
	if err != nil {
		return Score{}, err
	}

	score := Score{Node: node, Details: make([]string, 0, len(evaluations))}
	for i, evaluation := range evaluations {
		if i == 0 {
			score.Domain = evaluation.domain
		}
		score.Skew += evaluation.skew
		if evaluation.constraint.WhenUnsatisfiable == ScheduleAnyway {
			score.Value -= evaluation.skew
		}
		if evaluation.constraint.WhenUnsatisfiable == DoNotSchedule && evaluation.skew > evaluation.constraint.MaxSkew {
			return Score{}, ErrUnschedulable
		}
		score.Details = append(score.Details, explainEvaluation(evaluation))
	}
	return score, nil
}

// Feasible reports whether the node satisfies every hard constraint.
func (p *TopologySpreadPlanner) Feasible(pod PodInfo, node string) (bool, error) {
	st := p.currentState()
	evaluations, err := evaluatePlacement(st, pod, node)
	if err != nil {
		return false, err
	}
	for _, evaluation := range evaluations {
		if evaluation.constraint.WhenUnsatisfiable == DoNotSchedule && evaluation.skew > evaluation.constraint.MaxSkew {
			return false, nil
		}
	}
	return true, nil
}

// Explain reports the per-constraint calculation for one placement.
func (p *TopologySpreadPlanner) Explain(pod PodInfo, node string) ([]string, error) {
	st := p.currentState()
	evaluations, err := evaluatePlacement(st, pod, node)
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(evaluations))
	for _, evaluation := range evaluations {
		lines = append(lines, explainEvaluation(evaluation))
	}
	return lines, nil
}

// Rebalance orders the observed nodes by their placement skew.
func (p *TopologySpreadPlanner) Rebalance(pod PodInfo) ([]string, error) {
	st := p.currentState()
	if len(st.constraints) == 0 {
		return nil, ErrNoConstraints
	}

	type candidate struct {
		name string
		skew int
	}
	candidates := make([]candidate, 0, len(st.nodes))
	for name := range st.nodes {
		evaluations, err := evaluatePlacement(st, pod, name)
		if errors.Is(err, ErrMissingTopologyKey) {
			continue
		}
		if err != nil {
			return nil, err
		}

		feasible := true
		skew := 0
		for _, evaluation := range evaluations {
			skew += evaluation.skew
			if evaluation.constraint.WhenUnsatisfiable == DoNotSchedule && evaluation.skew > evaluation.constraint.MaxSkew {
				feasible = false
				break
			}
		}
		if feasible {
			candidates = append(candidates, candidate{name: name, skew: skew})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].skew != candidates[j].skew {
			return candidates[i].skew < candidates[j].skew
		}
		return candidates[i].name < candidates[j].name
	})
	result := make([]string, len(candidates))
	for i, candidate := range candidates {
		result[i] = candidate.name
	}
	return result, nil
}

type snapshotPayload struct {
	Version      int                    `json:"version"`
	Revision     uint64                 `json:"revision"`
	Constraints  []Constraint           `json:"constraints"`
	Nodes        []snapshotNode         `json:"nodes"`
	DomainCounts []snapshotDomainCounts `json:"domainCounts"`
}

type snapshotNode struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
	Pods   []PodInfo         `json:"pods"`
}

type snapshotDomainCounts struct {
	Constraint string         `json:"constraint"`
	Counts     map[string]int `json:"counts"`
}

// Snapshot serialises constraints, nodes, pods and domain counts.
func (p *TopologySpreadPlanner) Snapshot() ([]byte, error) {
	st := p.currentState()
	payload := snapshotPayload{
		Version:      snapshotVersion,
		Revision:     st.version,
		Constraints:  make([]Constraint, len(st.constraints)),
		Nodes:        make([]snapshotNode, 0, len(st.nodes)),
		DomainCounts: make([]snapshotDomainCounts, 0, len(st.constraints)),
	}
	for i, constraint := range st.constraints {
		payload.Constraints[i] = cloneConstraint(constraint)
		payload.DomainCounts = append(payload.DomainCounts, snapshotDomainCounts{
			Constraint: constraint.Name,
			Counts:     domainCountsFor(constraint, st.nodes),
		})
	}

	nodeNames := make([]string, 0, len(st.nodes))
	for name := range st.nodes {
		nodeNames = append(nodeNames, name)
	}
	sort.Strings(nodeNames)
	for _, name := range nodeNames {
		observed := st.nodes[name]
		podNames := make([]string, 0, len(observed.pods))
		for podName := range observed.pods {
			podNames = append(podNames, podName)
		}
		sort.Strings(podNames)

		pods := make([]PodInfo, 0, len(podNames))
		for _, podName := range podNames {
			pods = append(pods, clonePod(observed.pods[podName]))
		}
		payload.Nodes = append(payload.Nodes, snapshotNode{
			Name:   name,
			Labels: cloneStringMap(observed.labels),
			Pods:   pods,
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the planner state from a snapshot payload.
func (p *TopologySpreadPlanner) Restore(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var payload snapshotPayload
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if len(payload.Constraints) > p.cfg.MaxConstraints {
		return ErrConstraintLimit
	}
	if err := validateConstraints(payload.Constraints); err != nil {
		return ErrBadSnapshot
	}
	if len(payload.Nodes) > p.cfg.MaxNodes {
		return ErrNodeLimit
	}

	constraints := make([]Constraint, len(payload.Constraints))
	for i, constraint := range payload.Constraints {
		constraints[i] = cloneConstraint(constraint)
	}

	nodes := make(map[string]nodeState, len(payload.Nodes))
	owners := make(map[string]string)
	for _, snapshot := range payload.Nodes {
		if strings.TrimSpace(snapshot.Name) == "" {
			return ErrBadSnapshot
		}
		if _, exists := nodes[snapshot.Name]; exists {
			return ErrBadSnapshot
		}
		pods := make(map[string]PodInfo, len(snapshot.Pods))
		for _, pod := range snapshot.Pods {
			if strings.TrimSpace(pod.Name) == "" || pod.Node != snapshot.Name {
				return ErrBadSnapshot
			}
			if _, exists := owners[pod.Name]; exists {
				return ErrBadSnapshot
			}
			pods[pod.Name] = clonePod(pod)
			owners[pod.Name] = snapshot.Name
		}
		nodes[snapshot.Name] = nodeState{
			labels: cloneStringMap(snapshot.Labels),
			pods:   pods,
		}
	}
	if len(owners) > p.cfg.MaxPods {
		return ErrPodLimit
	}
	for _, constraint := range constraints {
		if len(domainCountsFor(constraint, nodes)) > p.cfg.MaxDomains {
			return ErrDomainLimit
		}
	}

	if len(payload.DomainCounts) != len(constraints) {
		return ErrSnapshotInconsistent
	}
	serializedCounts := make(map[string]map[string]int, len(payload.DomainCounts))
	for _, entry := range payload.DomainCounts {
		if _, exists := serializedCounts[entry.Constraint]; exists {
			return ErrSnapshotInconsistent
		}
		serializedCounts[entry.Constraint] = entry.Counts
	}
	for _, constraint := range constraints {
		expected, ok := serializedCounts[constraint.Name]
		if !ok {
			return ErrSnapshotInconsistent
		}
		actual := domainCountsFor(constraint, nodes)
		if !equalCounts(expected, actual) {
			return ErrSnapshotInconsistent
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.state = &plannerState{
		constraints: constraints,
		nodes:       nodes,
		podOwners:   owners,
		version:     payload.Revision,
	}
	return nil
}

func (p *TopologySpreadPlanner) currentState() *plannerState {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.state
}

func validateConstraints(constraints []Constraint) error {
	seen := make(map[string]struct{}, len(constraints))
	for _, constraint := range constraints {
		if strings.TrimSpace(constraint.Name) == "" ||
			strings.TrimSpace(constraint.TopologyKey) == "" ||
			constraint.MaxSkew < 1 ||
			constraint.MinDomains < 0 {
			return ErrInvalidConstraint
		}
		if constraint.WhenUnsatisfiable != DoNotSchedule && constraint.WhenUnsatisfiable != ScheduleAnyway {
			return ErrInvalidConstraint
		}
		if _, exists := seen[constraint.Name]; exists {
			return ErrInvalidConstraint
		}
		seen[constraint.Name] = struct{}{}
	}
	return nil
}

func checkDomainLimit(constraints []Constraint, nodes map[string]nodeState, overrideName string, overrideLabels map[string]string, limit int) error {
	if len(constraints) == 0 {
		return nil
	}
	domains := make([]map[string]struct{}, len(constraints))
	for i := range domains {
		domains[i] = map[string]struct{}{}
	}
	for name, observed := range nodes {
		if name == overrideName {
			continue
		}
		for i, constraint := range constraints {
			if domain, ok := observed.labels[constraint.TopologyKey]; ok {
				domains[i][domain] = struct{}{}
			}
		}
	}
	if overrideName != "" || overrideLabels != nil {
		for i, constraint := range constraints {
			if domain, ok := overrideLabels[constraint.TopologyKey]; ok {
				domains[i][domain] = struct{}{}
			}
		}
	}
	for _, values := range domains {
		if len(values) > limit {
			return ErrDomainLimit
		}
	}
	return nil
}

func domainCountsFor(constraint Constraint, nodes map[string]nodeState) map[string]int {
	counts := make(map[string]int)
	for _, observed := range nodes {
		domain, ok := observed.labels[constraint.TopologyKey]
		if !ok {
			continue
		}
		if _, exists := counts[domain]; !exists {
			counts[domain] = 0
		}
	}
	for _, observed := range nodes {
		domain, ok := observed.labels[constraint.TopologyKey]
		if !ok {
			continue
		}
		for _, pod := range observed.pods {
			if selectorMatches(pod.Labels, constraint.Selector) {
				counts[domain]++
			}
		}
	}
	return counts
}

type placementEvaluation struct {
	constraint   Constraint
	domain       string
	landingCount int
	minimum      int
	maximum      int
	skew         int
}

func evaluatePlacement(st *plannerState, pod PodInfo, nodeName string) ([]placementEvaluation, error) {
	if len(st.constraints) == 0 {
		return nil, ErrNoConstraints
	}
	target, ok := st.nodes[nodeName]
	if !ok {
		return nil, ErrNodeUnknown
	}

	evaluations := make([]placementEvaluation, 0, len(st.constraints))
	for _, constraint := range st.constraints {
		domain, ok := target.labels[constraint.TopologyKey]
		if !ok {
			return nil, ErrMissingTopologyKey
		}

		counts := domainCountsFor(constraint, st.nodes)
		if sourceName, ok := st.podOwners[pod.Name]; ok {
			if source, ok := st.nodes[sourceName]; ok {
				if sourceDomain, ok := source.labels[constraint.TopologyKey]; ok {
					if sourcePod, ok := source.pods[pod.Name]; ok && selectorMatches(sourcePod.Labels, constraint.Selector) {
						counts[sourceDomain]--
						if counts[sourceDomain] < 0 {
							counts[sourceDomain] = 0
						}
					}
				}
			}
		}
		if selectorMatches(pod.Labels, constraint.Selector) {
			counts[domain]++
		}

		minimum, maximum := 0, 0
		if len(counts) > 0 {
			first := true
			for _, count := range counts {
				if first || count < minimum {
					minimum = count
					first = false
				}
				if count > maximum {
					maximum = count
				}
			}
			if constraint.MinDomains > 0 && len(counts) < constraint.MinDomains {
				minimum = 0
			}
		}

		evaluations = append(evaluations, placementEvaluation{
			constraint:   constraint,
			domain:       domain,
			landingCount: counts[domain],
			minimum:      minimum,
			maximum:      maximum,
			skew:         maximum - minimum,
		})
	}
	return evaluations, nil
}

func explainEvaluation(evaluation placementEvaluation) string {
	return fmt.Sprintf(
		"%s: domain=%s count=%d skew=%d maxSkew=%d mode=%s",
		evaluation.constraint.Name,
		evaluation.domain,
		evaluation.landingCount,
		evaluation.skew,
		evaluation.constraint.MaxSkew,
		evaluation.constraint.WhenUnsatisfiable,
	)
}

func equalCounts(left, right map[string]int) bool {
	if len(left) != len(right) {
		return false
	}
	for domain, count := range left {
		if right[domain] != count {
			return false
		}
	}
	return true
}

func selectorMatches(labels, selector map[string]string) bool {
	for key, want := range selector {
		got, ok := labels[key]
		if !ok || got != want {
			return false
		}
	}
	return true
}

func cloneConstraint(constraint Constraint) Constraint {
	constraint.Selector = cloneStringMap(constraint.Selector)
	return constraint
}

func clonePod(pod PodInfo) PodInfo {
	pod.Labels = cloneStringMap(pod.Labels)
	return pod
}

func cloneStringMap(source map[string]string) map[string]string {
	if source == nil {
		return nil
	}
	cloned := make(map[string]string, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}
