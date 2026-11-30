package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidArgument    = errors.New("invalid argument")
	ErrInvalidNode        = errors.New("invalid tech node")
	ErrDuplicateNode      = errors.New("duplicate tech node")
	ErrUnknownNode        = errors.New("unknown tech node")
	ErrNodeCap            = errors.New("tech node limit reached")
	ErrInvalidPoints      = errors.New("invalid contribution points")
	ErrPointCap           = errors.New("contribution point cap reached")
	ErrInvalidGuildLevel  = errors.New("invalid guild level")
	ErrGuildLevelTooLow   = errors.New("guild level too low for node")
	ErrPrerequisiteUnmet  = errors.New("prerequisite level not met")
	ErrInsufficientPoints = errors.New("insufficient contribution points")
	ErrMaxLevel           = errors.New("node already at maximum level")
	ErrInvalidState       = errors.New("invalid state transition")
	ErrUnknownPlayer      = errors.New("unknown contributor")
	ErrRespecCooldown     = errors.New("respec is cooling down")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// TechNode describes one node of the guild technology tree. Costs holds the
// contribution cost of every level step, so the maximum level equals len(Costs).
type TechNode struct {
	ID            string
	Requires      string
	RequiresLevel int
	Costs         []int
	GuildLevel    int
}

// TechState is the observable state of the guild technology tree.
type TechState struct {
	GuildLevel          int
	Points              int
	Levels              map[string]int
	RespecCount         int
	RespecCooldownUntil time.Time
}

// GuildTechTree stores node definitions, levels, contributions and cooldowns.
type GuildTechTree struct {
	maxNodes       int
	pointCap       int
	refundPercent  int
	respecCooldown time.Duration
}

// NewGuildTechTree builds an empty technology tree.
func NewGuildTechTree(maxNodes, pointCap, refundPercent int, respecCooldown time.Duration) *GuildTechTree {
	return &GuildTechTree{
		maxNodes:       maxNodes,
		pointCap:       pointCap,
		refundPercent:  refundPercent,
		respecCooldown: respecCooldown,
	}
}

// SetNow injects the clock used by respec cooldown decisions.
func (t *GuildTechTree) SetNow(now time.Time) {
}

// Register adds a node definition to the tree.
func (t *GuildTechTree) Register(node TechNode) error {
	return errNotImplemented
}

// SetGuildLevel changes the guild level used by node gates.
func (t *GuildTechTree) SetGuildLevel(level int) error {
	return errNotImplemented
}

// Contribute adds contribution points of one player to the shared pool.
func (t *GuildTechTree) Contribute(playerID, nodeID string, points int) error {
	return errNotImplemented
}

// Unlock opens a node at its first level.
func (t *GuildTechTree) Unlock(nodeID string) error {
	return errNotImplemented
}

// Upgrade raises a node by one level.
func (t *GuildTechTree) Upgrade(nodeID string) error {
	return errNotImplemented
}

// Respec clears every node level and refunds part of the contributions.
func (t *GuildTechTree) Respec() error {
	return errNotImplemented
}

// State reports the observable technology state.
func (t *GuildTechTree) State() (TechState, error) {
	return TechState{}, errNotImplemented
}

// PlayerPoints reports the lifetime contribution of one player.
func (t *GuildTechTree) PlayerPoints(playerID string) (int, error) {
	return 0, errNotImplemented
}

// Leave removes a player and deducts the unspent part of the contribution.
func (t *GuildTechTree) Leave(playerID string) error {
	return errNotImplemented
}

// Snapshot serialises nodes, levels, contributions and cooldowns.
func (t *GuildTechTree) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the tree from a snapshot payload.
func (t *GuildTechTree) Restore(data []byte) error {
	return errNotImplemented
}
