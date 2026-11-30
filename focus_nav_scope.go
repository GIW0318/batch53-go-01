package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// FocusNavScope owns the scope stack and directional focus graph.
type FocusNavScope struct {
	cfg NavConfig
}

// NewFocusNavScope builds an empty navigation graph with the given budgets.
func NewFocusNavScope(cfg NavConfig) *FocusNavScope {
	return &FocusNavScope{cfg: cfg}
}

// PushScope opens a new navigation scope above the current one.
func (s *FocusNavScope) PushScope(spec ScopeSpec) error {
	return errNotImplemented
}

// PopScope closes the top scope and restores the focus that opened it.
func (s *FocusNavScope) PopScope(scopeID string) (Focus, error) {
	return Focus{}, errNotImplemented
}

// RegisterNode adds a node to an active scope.
func (s *FocusNavScope) RegisterNode(n Node) error {
	return errNotImplemented
}

// SetEnabled changes whether a node accepts focus.
func (s *FocusNavScope) SetEnabled(nodeID string, enabled bool) error {
	return errNotImplemented
}

// Focus moves the focus to one node of the top scope.
func (s *FocusNavScope) Focus(nodeID string) (Focus, error) {
	return Focus{}, errNotImplemented
}

// Move walks the graph in one direction for the requested number of steps.
func (s *FocusNavScope) Move(dir Direction, steps int) (Focus, error) {
	return Focus{}, errNotImplemented
}

// RestoreFocus returns the focus to the last saved restore point.
func (s *FocusNavScope) RestoreFocus() (Focus, error) {
	return Focus{}, errNotImplemented
}

// Query returns the current focus.
func (s *FocusNavScope) Query() (Focus, error) {
	return Focus{}, errNotImplemented
}

// Nodes lists the nodes of one scope in registration order.
func (s *FocusNavScope) Nodes(scopeID string) []Node {
	return nil
}

// Snapshot serialises the scope stack, focus paths and node states.
func (s *FocusNavScope) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the graph from a snapshot payload.
func (s *FocusNavScope) Restore(data []byte) error {
	return errNotImplemented
}
