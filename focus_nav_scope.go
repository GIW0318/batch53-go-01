package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

var (
	ErrInvalidScope     = errors.New("invalid focus scope")
	ErrScopeNotFound    = errors.New("focus scope not found")
	ErrScopeLimit       = errors.New("focus scope depth limit reached")
	ErrDuplicateNode    = errors.New("duplicate focus node")
	ErrNodeNotFound     = errors.New("focus node not found")
	ErrNodeDestroyed    = errors.New("focus node already destroyed")
	ErrEmptyScope       = errors.New("focus scope has no focusable node")
	ErrFocusOutOfScope  = errors.New("focus node belongs to another scope")
	ErrNoFocusable      = errors.New("focus node is not focusable")
	ErrStepLimit        = errors.New("move step count out of range")
	ErrInvalidDirection = errors.New("invalid move direction")
	ErrBadSnapshot      = errors.New("malformed focus snapshot")
	ErrInvalidNode      = errors.New("invalid focus node")
)

// Direction is one of the four navigation directions.
type Direction int

const (
	DirUp Direction = iota
	DirDown
	DirLeft
	DirRight
)

// Defaults applied to unset configuration fields.
const (
	DefaultMaxScopeDepth = 8
	DefaultMaxNodes      = 256
	DefaultMaxMoveSteps  = 4
	DefaultMaxRestore    = 16
)

// NavConfig carries the graph and movement budgets.
type NavConfig struct {
	MaxScopeDepth int
	MaxNodes      int
	MaxMoveSteps  int
	MaxRestore    int
	Wrap          bool
}

// Node is one focusable element of the interface graph.
type Node struct {
	ID        string
	ScopeID   string
	X         int
	Y         int
	Disabled  bool
	Hidden    bool
	Destroyed bool
}

// ScopeSpec describes one pushed navigation scope.
type ScopeSpec struct {
	ID          string
	Modal       bool
	DefaultNode string
}

// Focus is the current focus position.
type Focus struct {
	ScopeID string
	NodeID  string
}

type navScope struct {
	id          string
	modal       bool
	defaultNode string
	focus       string
	nodes       []string
	opener      Focus
}

// FocusNavScope owns the scope stack and directional focus graph.
type FocusNavScope struct {
	mu       sync.Mutex
	cfg      NavConfig
	scopes   []*navScope
	byScope  map[string]*navScope
	nodes    map[string]Node
	order    []string
	restores []Focus
}

// NewFocusNavScope builds an empty navigation graph with the given budgets.
func NewFocusNavScope(cfg NavConfig) *FocusNavScope {
	return &FocusNavScope{
		cfg:     normalizeConfig(cfg),
		byScope: make(map[string]*navScope),
		nodes:   make(map[string]Node),
	}
}

func normalizeConfig(cfg NavConfig) NavConfig {
	if cfg.MaxScopeDepth <= 0 {
		cfg.MaxScopeDepth = DefaultMaxScopeDepth
	}
	if cfg.MaxNodes <= 0 {
		cfg.MaxNodes = DefaultMaxNodes
	}
	if cfg.MaxMoveSteps <= 0 {
		cfg.MaxMoveSteps = DefaultMaxMoveSteps
	}
	if cfg.MaxRestore <= 0 {
		cfg.MaxRestore = DefaultMaxRestore
	}
	return cfg
}

// PushScope opens a new navigation scope above the current one.
func (s *FocusNavScope) PushScope(spec ScopeSpec) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if spec.ID == "" {
		return ErrInvalidScope
	}
	if _, exists := s.byScope[spec.ID]; exists {
		return ErrInvalidScope
	}
	if len(s.scopes) >= s.cfg.MaxScopeDepth {
		return ErrScopeLimit
	}

	opener := Focus{}
	if len(s.scopes) > 0 {
		parent := s.scopes[len(s.scopes)-1]
		if nodeID, ok := s.ensureScopeFocusLocked(parent); ok {
			opener = Focus{ScopeID: parent.id, NodeID: nodeID}
			if err := s.recordRestoreLocked(opener, true); err != nil {
				return err
			}
		}
	}

	scope := &navScope{
		id:          spec.ID,
		modal:       spec.Modal,
		defaultNode: spec.DefaultNode,
		opener:      opener,
	}
	s.scopes = append(s.scopes, scope)
	s.byScope[scope.id] = scope
	return nil
}

// PopScope closes the top scope and restores the focus that opened it.
func (s *FocusNavScope) PopScope(scopeID string) (Focus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if scopeID == "" {
		return Focus{}, ErrScopeNotFound
	}
	if len(s.scopes) == 0 {
		return Focus{}, ErrScopeNotFound
	}
	top := s.scopes[len(s.scopes)-1]
	if top.id != scopeID {
		if _, exists := s.byScope[scopeID]; exists {
			return Focus{}, ErrInvalidScope
		}
		return Focus{}, ErrScopeNotFound
	}

	s.removeScopeNodesLocked(top)
	delete(s.byScope, top.id)
	s.scopes = s.scopes[:len(s.scopes)-1]
	removeRestoreForScope(s.restores, top.id)
	if top.opener.NodeID != "" {
		removeRestoreEntry(s.restores, top.opener)
	}

	if len(s.scopes) == 0 {
		return Focus{}, nil
	}

	parent := s.scopes[len(s.scopes)-1]
	if nodeID, ok := s.openerFocusLocked(parent, top.opener); ok {
		parent.focus = nodeID
		return Focus{ScopeID: parent.id, NodeID: nodeID}, nil
	}
	parent.focus = ""
	return Focus{}, nil
}

// RegisterNode adds a node to an active scope.
func (s *FocusNavScope) RegisterNode(n Node) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if n.ID == "" {
		return ErrInvalidNode
	}
	scope, exists := s.byScope[n.ScopeID]
	if !exists {
		return ErrScopeNotFound
	}
	if _, exists := s.nodes[n.ID]; exists {
		return ErrDuplicateNode
	}
	if n.Destroyed {
		return ErrNodeDestroyed
	}
	if len(s.nodes) >= s.cfg.MaxNodes {
		return ErrScopeLimit
	}

	s.nodes[n.ID] = n
	s.order = append(s.order, n.ID)
	scope.nodes = append(scope.nodes, n.ID)
	return nil
}

// SetEnabled changes whether a node accepts focus.
func (s *FocusNavScope) SetEnabled(nodeID string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	node, exists := s.nodes[nodeID]
	if !exists {
		return ErrNodeNotFound
	}
	node.Disabled = !enabled
	s.nodes[nodeID] = node

	scope := s.byScope[node.ScopeID]
	if scope != nil && scope.focus == nodeID && !enabled {
		if replacement, ok := s.fallbackFocusLocked(scope); ok {
			scope.focus = replacement
		} else {
			scope.focus = ""
		}
	}
	return nil
}

// Focus moves the focus to one node of the top scope.
func (s *FocusNavScope) Focus(nodeID string) (Focus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.scopes) == 0 {
		return Focus{}, ErrEmptyScope
	}
	top := s.scopes[len(s.scopes)-1]
	node, exists := s.nodes[nodeID]
	if !exists {
		return Focus{}, ErrNodeNotFound
	}
	if node.ScopeID != top.id {
		return Focus{}, ErrFocusOutOfScope
	}
	if !focusable(node) {
		return Focus{}, ErrNoFocusable
	}

	if top.focus != nodeID {
		if err := s.recordRestoreLocked(Focus{ScopeID: top.id, NodeID: top.focus}, true); err != nil {
			return Focus{}, err
		}
		top.focus = nodeID
	}
	return Focus{ScopeID: top.id, NodeID: top.focus}, nil
}

// Move walks the graph in one direction for the requested number of steps.
func (s *FocusNavScope) Move(dir Direction, steps int) (Focus, error) {
	if dir < DirUp || dir > DirRight {
		return Focus{}, ErrInvalidDirection
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if steps <= 0 || steps > s.cfg.MaxMoveSteps {
		return Focus{}, ErrStepLimit
	}
	if len(s.scopes) == 0 {
		return Focus{}, ErrEmptyScope
	}

	top := s.scopes[len(s.scopes)-1]
	current, ok := s.ensureScopeFocusLocked(top)
	if !ok {
		return Focus{}, ErrEmptyScope
	}
	start := current

	for i := 0; i < steps; i++ {
		next, ok := s.nextFocusLocked(top, current, dir)
		if !ok || next == current {
			break
		}
		current = next
	}
	top.focus = current
	if current != start {
		_ = s.recordRestoreLocked(Focus{ScopeID: top.id, NodeID: start}, false)
	}
	return Focus{ScopeID: top.id, NodeID: current}, nil
}

// RestoreFocus returns the focus to the last saved restore point.
func (s *FocusNavScope) RestoreFocus() (Focus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.scopes) == 0 {
		return Focus{}, ErrEmptyScope
	}
	top := s.scopes[len(s.scopes)-1]

	for i := len(s.restores) - 1; i >= 0; i-- {
		entry := s.restores[i]
		if entry.ScopeID != top.id {
			continue
		}
		node, exists := s.nodes[entry.NodeID]
		if !exists || node.ScopeID != top.id || !focusable(node) {
			continue
		}
		s.restores = append(s.restores[:i], s.restores[i+1:]...)
		top.focus = node.ID
		return Focus{ScopeID: top.id, NodeID: node.ID}, nil
	}

	if nodeID, ok := s.fallbackFocusLocked(top); ok {
		top.focus = nodeID
		return Focus{ScopeID: top.id, NodeID: nodeID}, nil
	}
	top.focus = ""
	return Focus{}, ErrEmptyScope
}

// Query returns the current focus.
func (s *FocusNavScope) Query() (Focus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.scopes) == 0 {
		return Focus{}, ErrEmptyScope
	}
	top := s.scopes[len(s.scopes)-1]
	nodeID, ok := s.ensureScopeFocusLocked(top)
	if !ok {
		return Focus{}, ErrEmptyScope
	}
	return Focus{ScopeID: top.id, NodeID: nodeID}, nil
}

// Nodes lists the nodes of one scope in registration order.
func (s *FocusNavScope) Nodes(scopeID string) []Node {
	s.mu.Lock()
	defer s.mu.Unlock()

	scope, exists := s.byScope[scopeID]
	if !exists {
		return nil
	}
	result := make([]Node, 0, len(scope.nodes))
	for _, nodeID := range scope.nodes {
		result = append(result, s.nodes[nodeID])
	}
	return result
}

const snapshotVersion = 1

type scopeSnapshot struct {
	ID          string `json:"id"`
	Modal       bool   `json:"modal"`
	DefaultNode string `json:"default_node"`
	Focus       string `json:"focus"`
	Opener      Focus  `json:"opener"`
}

type focusSnapshot struct {
	Version int             `json:"version"`
	Config  NavConfig       `json:"config"`
	Scopes  []scopeSnapshot `json:"scopes"`
	Nodes   []Node          `json:"nodes"`
	Restore []Focus         `json:"restore"`
}

// Snapshot serialises the scope stack, focus paths and node states.
func (s *FocusNavScope) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snapshot := focusSnapshot{
		Version: snapshotVersion,
		Config:  s.cfg,
		Scopes:  make([]scopeSnapshot, 0, len(s.scopes)),
		Nodes:   make([]Node, 0, len(s.order)),
		Restore: append(make([]Focus, 0, len(s.restores)), s.restores...),
	}
	for _, scope := range s.scopes {
		snapshot.Scopes = append(snapshot.Scopes, scopeSnapshot{
			ID:          scope.id,
			Modal:       scope.modal,
			DefaultNode: scope.defaultNode,
			Focus:       scope.focus,
			Opener:      scope.opener,
		})
	}
	for _, nodeID := range s.order {
		snapshot.Nodes = append(snapshot.Nodes, s.nodes[nodeID])
	}
	return json.Marshal(snapshot)
}

// Restore replaces the graph from a snapshot payload.
func (s *FocusNavScope) Restore(data []byte) error {
	var snapshot focusSnapshot
	if len(data) == 0 || json.Unmarshal(data, &snapshot) != nil || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	cfg := normalizeConfig(snapshot.Config)
	if snapshot.Config.MaxScopeDepth <= 0 || snapshot.Config.MaxNodes <= 0 ||
		snapshot.Config.MaxMoveSteps <= 0 || snapshot.Config.MaxRestore <= 0 {
		return ErrBadSnapshot
	}
	if len(snapshot.Scopes) > cfg.MaxScopeDepth || len(snapshot.Nodes) > cfg.MaxNodes ||
		len(snapshot.Restore) > cfg.MaxRestore {
		return ErrScopeLimit
	}

	byScope := make(map[string]*navScope, len(snapshot.Scopes))
	scopes := make([]*navScope, 0, len(snapshot.Scopes))
	for _, item := range snapshot.Scopes {
		if item.ID == "" {
			return ErrBadSnapshot
		}
		if _, exists := byScope[item.ID]; exists {
			return ErrBadSnapshot
		}
		scope := &navScope{
			id:          item.ID,
			modal:       item.Modal,
			defaultNode: item.DefaultNode,
			focus:       item.Focus,
			opener:      item.Opener,
		}
		scopes = append(scopes, scope)
		byScope[scope.id] = scope
	}
	for _, scope := range scopes {
		if scope.opener.NodeID != "" {
			if _, exists := byScope[scope.opener.ScopeID]; !exists {
				return ErrBadSnapshot
			}
		}
	}

	nodes := make(map[string]Node, len(snapshot.Nodes))
	order := make([]string, 0, len(snapshot.Nodes))
	for _, node := range snapshot.Nodes {
		if node.ID == "" {
			return ErrBadSnapshot
		}
		if _, exists := nodes[node.ID]; exists {
			return ErrBadSnapshot
		}
		scope, exists := byScope[node.ScopeID]
		if !exists {
			return ErrBadSnapshot
		}
		nodes[node.ID] = node
		order = append(order, node.ID)
		scope.nodes = append(scope.nodes, node.ID)
	}

	restores := make([]Focus, len(snapshot.Restore))
	copy(restores, snapshot.Restore)
	for _, entry := range restores {
		node, exists := nodes[entry.NodeID]
		if entry.ScopeID == "" || entry.NodeID == "" || !exists || node.ScopeID != entry.ScopeID {
			return ErrBadSnapshot
		}
	}

	for _, scope := range scopes {
		if scope.focus == "" {
			continue
		}
		node, exists := nodes[scope.focus]
		if !exists || node.ScopeID != scope.id || !focusable(node) {
			if replacement, ok := fallbackFocus(scope, nodes); ok {
				scope.focus = replacement
			} else {
				scope.focus = ""
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
	s.scopes = scopes
	s.byScope = byScope
	s.nodes = nodes
	s.order = order
	s.restores = restores
	return nil
}

func focusable(node Node) bool {
	return !node.Disabled && !node.Hidden && !node.Destroyed
}

func (s *FocusNavScope) ensureScopeFocusLocked(scope *navScope) (string, bool) {
	if node, exists := s.nodes[scope.focus]; exists && node.ScopeID == scope.id && focusable(node) {
		return scope.focus, true
	}
	nodeID, ok := s.fallbackFocusLocked(scope)
	if ok {
		scope.focus = nodeID
	} else {
		scope.focus = ""
	}
	return nodeID, ok
}

func (s *FocusNavScope) fallbackFocusLocked(scope *navScope) (string, bool) {
	return fallbackFocus(scope, s.nodes)
}

func fallbackFocus(scope *navScope, nodes map[string]Node) (string, bool) {
	if scope.defaultNode != "" {
		if node, exists := nodes[scope.defaultNode]; exists && node.ScopeID == scope.id && focusable(node) {
			return node.ID, true
		}
	}
	for _, nodeID := range scope.nodes {
		if node, exists := nodes[nodeID]; exists && node.ScopeID == scope.id && focusable(node) {
			return node.ID, true
		}
	}
	return "", false
}

func (s *FocusNavScope) openerFocusLocked(scope *navScope, opener Focus) (string, bool) {
	if opener.NodeID != "" && opener.ScopeID == scope.id {
		if node, exists := s.nodes[opener.NodeID]; exists && node.ScopeID == scope.id && focusable(node) {
			return node.ID, true
		}
	}
	return s.fallbackFocusLocked(scope)
}

func (s *FocusNavScope) recordRestoreLocked(entry Focus, strict bool) error {
	if entry.ScopeID == "" || entry.NodeID == "" {
		return nil
	}
	if len(s.restores) >= s.cfg.MaxRestore {
		if strict {
			return ErrScopeLimit
		}
		copy(s.restores, s.restores[1:])
		s.restores[len(s.restores)-1] = entry
		return nil
	}
	s.restores = append(s.restores, entry)
	return nil
}

func removeRestoreForScope(entries []Focus, scopeID string) []Focus {
	kept := entries[:0]
	for _, entry := range entries {
		if entry.ScopeID != scopeID {
			kept = append(kept, entry)
		}
	}
	return kept
}

func removeRestoreEntry(entries []Focus, target Focus) []Focus {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i] == target {
			return append(entries[:i], entries[i+1:]...)
		}
	}
	return entries
}

func (s *FocusNavScope) removeScopeNodesLocked(scope *navScope) {
	for _, nodeID := range scope.nodes {
		delete(s.nodes, nodeID)
	}
	removed := make(map[string]struct{}, len(scope.nodes))
	for _, nodeID := range scope.nodes {
		removed[nodeID] = struct{}{}
	}
	kept := s.order[:0]
	for _, nodeID := range s.order {
		if _, exists := removed[nodeID]; !exists {
			kept = append(kept, nodeID)
		}
	}
	s.order = kept
}

func (s *FocusNavScope) nextFocusLocked(scope *navScope, current string, dir Direction) (string, bool) {
	origin, exists := s.nodes[current]
	if !exists {
		return "", false
	}

	candidates := make([]Node, 0, len(scope.nodes))
	for _, nodeID := range scope.nodes {
		node := s.nodes[nodeID]
		if node.ID == current || !focusable(node) || !inDirection(origin, node, dir) {
			continue
		}
		candidates = append(candidates, node)
	}
	if len(candidates) > 0 {
		sort.Slice(candidates, func(i, j int) bool {
			return nearer(origin, candidates[i], candidates[j])
		})
		return candidates[0].ID, true
	}
	if !s.cfg.Wrap {
		return current, true
	}

	candidates = candidates[:0]
	for _, nodeID := range scope.nodes {
		node := s.nodes[nodeID]
		if node.ID == current || !focusable(node) || !oppositeSide(origin, node, dir) {
			continue
		}
		candidates = append(candidates, node)
	}
	if len(candidates) == 0 {
		return current, true
	}
	sort.Slice(candidates, func(i, j int) bool {
		return wrapsBefore(origin, candidates[i], candidates[j], dir)
	})
	return candidates[0].ID, true
}

func inDirection(origin, node Node, dir Direction) bool {
	switch dir {
	case DirUp:
		return node.Y < origin.Y
	case DirDown:
		return node.Y > origin.Y
	case DirLeft:
		return node.X < origin.X
	case DirRight:
		return node.X > origin.X
	default:
		return false
	}
}

func oppositeSide(origin, node Node, dir Direction) bool {
	switch dir {
	case DirUp:
		return node.Y > origin.Y
	case DirDown:
		return node.Y < origin.Y
	case DirLeft:
		return node.X > origin.X
	case DirRight:
		return node.X < origin.X
	default:
		return false
	}
}

func nearer(origin, a, b Node) bool {
	da := abs(origin.X-a.X) + abs(origin.Y-a.Y)
	db := abs(origin.X-b.X) + abs(origin.Y-b.Y)
	if da != db {
		return da < db
	}
	if a.X != b.X {
		return a.X < b.X
	}
	if a.Y != b.Y {
		return a.Y < b.Y
	}
	return a.ID < b.ID
}

func wrapsBefore(origin, a, b Node, dir Direction) bool {
	ca, cb := wrapCoordinate(a, dir), wrapCoordinate(b, dir)
	if ca != cb {
		if dir == DirLeft || dir == DirUp {
			return ca > cb
		}
		return ca < cb
	}
	pa, pb := perpendicularDistance(origin, a, dir), perpendicularDistance(origin, b, dir)
	if pa != pb {
		return pa < pb
	}
	if a.X != b.X {
		return a.X < b.X
	}
	if a.Y != b.Y {
		return a.Y < b.Y
	}
	return a.ID < b.ID
}

func wrapCoordinate(node Node, dir Direction) int {
	if dir == DirUp || dir == DirDown {
		return node.Y
	}
	return node.X
}

func perpendicularDistance(origin, node Node, dir Direction) int {
	if dir == DirUp || dir == DirDown {
		return abs(origin.X - node.X)
	}
	return abs(origin.Y - node.Y)
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
