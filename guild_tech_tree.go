package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

type guildNode struct {
	def   TechNode
	level int
}

// GuildTechTree stores node definitions, levels, contributions and cooldowns.
type GuildTechTree struct {
	mu sync.RWMutex

	maxNodes       int
	pointCap       int
	refundPercent  int
	respecCooldown time.Duration
	now            time.Time

	guildLevel          int
	points              int
	nodes               map[string]*guildNode
	playerPoints        map[string]int
	respecCount         int
	respecCooldownUntil time.Time
}

// NewGuildTechTree builds an empty technology tree.
func NewGuildTechTree(maxNodes, pointCap, refundPercent int, respecCooldown time.Duration) *GuildTechTree {
	if maxNodes < 0 {
		maxNodes = 0
	}
	if pointCap < 0 {
		pointCap = 0
	}
	if respecCooldown < 0 {
		respecCooldown = 0
	}
	return &GuildTechTree{
		maxNodes:       maxNodes,
		pointCap:       pointCap,
		refundPercent:  refundPercent,
		respecCooldown: respecCooldown,
		now:            time.Now(),
		nodes:          make(map[string]*guildNode),
		playerPoints:   make(map[string]int),
	}
}

// SetNow injects the clock used by respec cooldown decisions.
func (t *GuildTechTree) SetNow(now time.Time) {
	t.mu.Lock()
	t.now = now
	t.mu.Unlock()
}

// Register adds a node definition to the tree.
func (t *GuildTechTree) Register(node TechNode) error {
	id := strings.TrimSpace(node.ID)
	requires := strings.TrimSpace(node.Requires)
	if id == "" || len(node.Costs) == 0 || node.GuildLevel < 0 {
		return ErrInvalidNode
	}
	for _, cost := range node.Costs {
		if cost <= 0 {
			return ErrInvalidNode
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, ok := t.nodes[id]; ok {
		return ErrDuplicateNode
	}
	if requires != "" {
		if _, ok := t.nodes[requires]; !ok {
			return ErrUnknownNode
		}
	}
	if len(t.nodes) >= t.maxNodes {
		return ErrNodeCap
	}

	costs := append([]int(nil), node.Costs...)
	node.ID = id
	node.Requires = requires
	node.Costs = costs
	t.nodes[id] = &guildNode{def: node}
	return nil
}

// SetGuildLevel changes the guild level used by node gates.
func (t *GuildTechTree) SetGuildLevel(level int) error {
	if level <= 0 {
		return ErrInvalidGuildLevel
	}
	t.mu.Lock()
	t.guildLevel = level
	t.mu.Unlock()
	return nil
}

// Contribute adds contribution points of one player to the shared pool.
func (t *GuildTechTree) Contribute(playerID, nodeID string, points int) error {
	playerID = strings.TrimSpace(playerID)
	nodeID = strings.TrimSpace(nodeID)
	if playerID == "" || nodeID == "" {
		return ErrInvalidArgument
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, ok := t.nodes[nodeID]; !ok {
		return ErrUnknownNode
	}
	if points <= 0 {
		return ErrInvalidPoints
	}
	if points > t.pointCap-t.points {
		return ErrPointCap
	}
	t.points += points
	t.playerPoints[playerID] += points
	return nil
}

// Unlock opens a node at its first level.
func (t *GuildTechTree) Unlock(nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)

	t.mu.Lock()
	defer t.mu.Unlock()

	node, ok := t.nodes[nodeID]
	if !ok {
		return ErrUnknownNode
	}
	if node.level != 0 {
		return ErrInvalidState
	}
	if t.guildLevel < node.def.GuildLevel {
		return ErrGuildLevelTooLow
	}
	if node.def.Requires != "" {
		prerequisite := t.nodes[node.def.Requires]
		if prerequisite == nil || prerequisite.level < node.def.RequiresLevel {
			return ErrPrerequisiteUnmet
		}
	}
	cost := node.def.Costs[0]
	if t.points < cost {
		return ErrInsufficientPoints
	}

	t.points -= cost
	node.level = 1
	return nil
}

// Upgrade raises a node by one level.
func (t *GuildTechTree) Upgrade(nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)

	t.mu.Lock()
	defer t.mu.Unlock()

	node, ok := t.nodes[nodeID]
	if !ok {
		return ErrUnknownNode
	}
	if node.level == 0 {
		return ErrInvalidState
	}
	if node.level >= len(node.def.Costs) {
		return ErrMaxLevel
	}
	cost := node.def.Costs[node.level]
	if t.points < cost {
		return ErrInsufficientPoints
	}

	t.points -= cost
	node.level++
	return nil
}

// Respec clears every node level and refunds part of the contributions.
func (t *GuildTechTree) Respec() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.now.Before(t.respecCooldownUntil) {
		return ErrRespecCooldown
	}
	if t.refundPercent < 0 || t.refundPercent > 100 {
		return ErrInvalidArgument
	}

	spent := int64(0)
	for _, node := range t.nodes {
		for level := 0; level < node.level; level++ {
			spent += int64(node.def.Costs[level])
		}
	}
	refund := spent * int64(t.refundPercent) / 100
	room := t.pointCap - t.points
	if refund > int64(room) {
		refund = int64(room)
	}
	t.points += int(refund)
	for _, node := range t.nodes {
		node.level = 0
	}
	t.respecCount++
	t.respecCooldownUntil = t.now.Add(t.respecCooldown)
	return nil
}

// State reports the observable technology state.
func (t *GuildTechTree) State() (TechState, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	levels := make(map[string]int, len(t.nodes))
	for id, node := range t.nodes {
		levels[id] = node.level
	}
	return TechState{
		GuildLevel:          t.guildLevel,
		Points:              t.points,
		Levels:              levels,
		RespecCount:         t.respecCount,
		RespecCooldownUntil: t.respecCooldownUntil,
	}, nil
}

// PlayerPoints reports the lifetime contribution of one player.
func (t *GuildTechTree) PlayerPoints(playerID string) (int, error) {
	playerID = strings.TrimSpace(playerID)

	t.mu.RLock()
	defer t.mu.RUnlock()

	points, ok := t.playerPoints[playerID]
	if !ok {
		return 0, ErrUnknownPlayer
	}
	return points, nil
}

// Leave removes a player and deducts the unspent part of the contribution.
func (t *GuildTechTree) Leave(playerID string) error {
	playerID = strings.TrimSpace(playerID)

	t.mu.Lock()
	defer t.mu.Unlock()

	contributed, ok := t.playerPoints[playerID]
	if !ok {
		return ErrUnknownPlayer
	}
	deduction := contributed
	if deduction > t.points {
		deduction = t.points
	}
	t.points -= deduction
	delete(t.playerPoints, playerID)
	return nil
}

type nodeSnapshot struct {
	ID            string `json:"id"`
	Requires      string `json:"requires,omitempty"`
	RequiresLevel int    `json:"requires_level,omitempty"`
	Costs         []int  `json:"costs"`
	GuildLevel    int    `json:"guild_level,omitempty"`
	Level         int    `json:"level"`
}

type techSnapshot struct {
	Version             int            `json:"version"`
	MaxNodes            int            `json:"max_nodes"`
	PointCap            int            `json:"point_cap"`
	RefundPercent       int            `json:"refund_percent"`
	RespecCooldownNanos int64          `json:"respec_cooldown_nanos"`
	GuildLevel          int            `json:"guild_level"`
	Points              int            `json:"points"`
	Nodes               []nodeSnapshot `json:"nodes"`
	PlayerPoints        map[string]int `json:"player_points"`
	RespecCount         int            `json:"respec_count"`
	RespecCooldownUntil time.Time      `json:"respec_cooldown_until"`
}

const snapshotVersion = 1

// Snapshot serialises nodes, levels, contributions and cooldowns.
func (t *GuildTechTree) Snapshot() ([]byte, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	nodes := make([]nodeSnapshot, 0, len(t.nodes))
	for _, node := range t.nodes {
		nodes = append(nodes, nodeSnapshot{
			ID:            node.def.ID,
			Requires:      node.def.Requires,
			RequiresLevel: node.def.RequiresLevel,
			Costs:         append([]int(nil), node.def.Costs...),
			GuildLevel:    node.def.GuildLevel,
			Level:         node.level,
		})
	}
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].ID < nodes[j].ID
	})
	players := make(map[string]int, len(t.playerPoints))
	for playerID, points := range t.playerPoints {
		players[playerID] = points
	}
	payload, err := json.Marshal(techSnapshot{
		Version:             snapshotVersion,
		MaxNodes:            t.maxNodes,
		PointCap:            t.pointCap,
		RefundPercent:       t.refundPercent,
		RespecCooldownNanos: int64(t.respecCooldown),
		GuildLevel:          t.guildLevel,
		Points:              t.points,
		Nodes:               nodes,
		PlayerPoints:        players,
		RespecCount:         t.respecCount,
		RespecCooldownUntil: t.respecCooldownUntil,
	})
	if err != nil {
		return nil, err
	}
	return payload, nil
}

// Restore replaces the tree from a snapshot payload.
func (t *GuildTechTree) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.applySnapshot(restored)
	return nil
}

func decodeSnapshot(data []byte) (*techSnapshot, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, ErrBadSnapshot
	}
	for _, field := range []string{
		"version",
		"max_nodes",
		"point_cap",
		"refund_percent",
		"respec_cooldown_nanos",
		"guild_level",
		"points",
		"nodes",
		"player_points",
		"respec_count",
		"respec_cooldown_until",
	} {
		if _, ok := fields[field]; !ok {
			return nil, ErrBadSnapshot
		}
	}

	var snapshot techSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.Version != snapshotVersion ||
		snapshot.MaxNodes < 0 ||
		snapshot.PointCap < 0 ||
		snapshot.RefundPercent < 0 ||
		snapshot.RefundPercent > 100 ||
		snapshot.RespecCooldownNanos < 0 ||
		snapshot.GuildLevel < 0 ||
		snapshot.Points < 0 ||
		snapshot.Points > snapshot.PointCap ||
		snapshot.RespecCount < 0 ||
		len(snapshot.Nodes) > snapshot.MaxNodes {
		return nil, ErrBadSnapshot
	}

	nodes := make(map[string]struct{}, len(snapshot.Nodes))
	for _, node := range snapshot.Nodes {
		id := strings.TrimSpace(node.ID)
		if id == "" ||
			len(node.Costs) == 0 ||
			node.GuildLevel < 0 ||
			node.Level < 0 ||
			node.Level > len(node.Costs) {
			return nil, ErrBadSnapshot
		}
		for _, cost := range node.Costs {
			if cost <= 0 {
				return nil, ErrBadSnapshot
			}
		}
		if _, ok := nodes[id]; ok {
			return nil, ErrBadSnapshot
		}
		nodes[id] = struct{}{}
	}
	for _, node := range snapshot.Nodes {
		if requires := strings.TrimSpace(node.Requires); requires != "" {
			if requires == strings.TrimSpace(node.ID) {
				return nil, ErrBadSnapshot
			}
			if _, ok := nodes[requires]; !ok {
				return nil, ErrBadSnapshot
			}
		}
	}
	players := make(map[string]struct{}, len(snapshot.PlayerPoints))
	for playerID, points := range snapshot.PlayerPoints {
		playerID = strings.TrimSpace(playerID)
		if playerID == "" || points <= 0 {
			return nil, ErrBadSnapshot
		}
		if _, ok := players[playerID]; ok {
			return nil, ErrBadSnapshot
		}
		players[playerID] = struct{}{}
	}
	return &snapshot, nil
}

func (t *GuildTechTree) applySnapshot(snapshot *techSnapshot) {
	t.maxNodes = snapshot.MaxNodes
	t.pointCap = snapshot.PointCap
	t.refundPercent = snapshot.RefundPercent
	t.respecCooldown = time.Duration(snapshot.RespecCooldownNanos)
	t.guildLevel = snapshot.GuildLevel
	t.points = snapshot.Points
	t.respecCount = snapshot.RespecCount
	t.respecCooldownUntil = snapshot.RespecCooldownUntil

	t.nodes = make(map[string]*guildNode, len(snapshot.Nodes))
	for _, node := range snapshot.Nodes {
		t.nodes[strings.TrimSpace(node.ID)] = &guildNode{
			def: TechNode{
				ID:            strings.TrimSpace(node.ID),
				Requires:      strings.TrimSpace(node.Requires),
				RequiresLevel: node.RequiresLevel,
				Costs:         append([]int(nil), node.Costs...),
				GuildLevel:    node.GuildLevel,
			},
			level: node.Level,
		}
	}
	t.playerPoints = make(map[string]int, len(snapshot.PlayerPoints))
	for playerID, points := range snapshot.PlayerPoints {
		t.playerPoints[strings.TrimSpace(playerID)] = points
	}
}
