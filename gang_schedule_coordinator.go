package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	ErrInvalidGroup       = errors.New("invalid group name")
	ErrGroupExists        = errors.New("group already exists")
	ErrGroupNotFound      = errors.New("group not found")
	ErrInvalidQueue       = errors.New("invalid queue name")
	ErrInvalidMembers     = errors.New("invalid member list")
	ErrInvalidWeight      = errors.New("invalid queue weight")
	ErrMemberLimit        = errors.New("member count exceeds limit")
	ErrQueueFull          = errors.New("queue group limit reached")
	ErrInvalidState       = errors.New("group is not in a valid state for this action")
	ErrNoReservation      = errors.New("group has no reservation")
	ErrReservationExpired = errors.New("reservation has expired")
	ErrUnknownMember      = errors.New("member not part of the reservation")
	ErrNoCapacity         = errors.New("insufficient capacity for the gang")
	ErrLimitExceeded      = errors.New("reservation limit reached")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Group states of the gang lifecycle.
const (
	GroupQueued    = "queued"
	GroupReserved  = "reserved"
	GroupStarting  = "starting"
	GroupRunning   = "running"
	GroupCancelled = "cancelled"
	GroupExpired   = "expired"
)

// GangConfig carries coordinator defaults.
type GangConfig struct {
	Capacity           int64
	ReservationTimeout time.Duration
	WaitBucket         time.Duration
	MaxGroupsPerQueue  int
	MaxMembersPerGroup int
	MaxReservations    int
}

// GroupSpec is the client supplied description of a gang.
type GroupSpec struct {
	Name       string
	Queue      string
	Members    []string
	MinMembers int
	Weight     int
}

// GroupStatus is the observable state of one gang.
type GroupStatus struct {
	Name          string
	Queue         string
	State         string
	MemberCount   int
	MinMembers    int
	Weight        int
	ReservationID string
	QueuedAt      time.Time
}

// Reservation is the capacity held for a gang.
type Reservation struct {
	ID        string
	Group     string
	Queue     string
	Members   []string
	Units     int64
	ExpiresAt time.Time
	Confirmed bool
}

// GangStats aggregates the coordinator state.
type GangStats struct {
	Groups       int
	Queued       int
	Reserved     int
	Starting     int
	Running      int
	Cancelled    int
	Capacity     int64
	UsedCapacity int64
}

type gangState struct {
	name          string
	queue         string
	members       []string
	minMembers    int
	weight        int
	state         string
	queuedAt      time.Time
	sequence      uint64
	tailBarrier   uint64
	reservationID string
	ready         map[string]bool
}

type reservationState struct {
	id        string
	group     string
	queue     string
	members   []string
	units     int64
	expiresAt time.Time
	confirmed bool
	sequence  uint64
}

// GangScheduleCoordinator queues gangs and reserves capacity for them.
type GangScheduleCoordinator struct {
	mu sync.Mutex

	cfg          GangConfig
	now          time.Time
	groups       map[string]*gangState
	reservations map[string]*reservationState

	nextGroupSequence       uint64
	nextReservationSequence uint64
}

// NewGangScheduleCoordinator builds an empty coordinator.
func NewGangScheduleCoordinator(cfg GangConfig) *GangScheduleCoordinator {
	return &GangScheduleCoordinator{
		cfg:                     cfg,
		now:                     time.Now(),
		groups:                  make(map[string]*gangState),
		reservations:            make(map[string]*reservationState),
		nextGroupSequence:       1,
		nextReservationSequence: 1,
	}
}

// SetNow injects the clock used by queue ordering and reservations.
func (c *GangScheduleCoordinator) SetNow(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

// SubmitGroup places a gang at the tail of its queue.
func (c *GangScheduleCoordinator) SubmitGroup(spec GroupSpec) (GroupStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if strings.TrimSpace(spec.Name) == "" {
		return GroupStatus{}, ErrInvalidGroup
	}
	if strings.TrimSpace(spec.Queue) == "" {
		return GroupStatus{}, ErrInvalidQueue
	}
	if len(spec.Members) == 0 {
		return GroupStatus{}, ErrInvalidMembers
	}
	if c.cfg.MaxMembersPerGroup > 0 && len(spec.Members) > c.cfg.MaxMembersPerGroup {
		return GroupStatus{}, ErrMemberLimit
	}
	if spec.MinMembers < 1 || spec.MinMembers > len(spec.Members) {
		return GroupStatus{}, ErrInvalidMembers
	}
	if spec.Weight < 1 || spec.Weight > 10 {
		return GroupStatus{}, ErrInvalidWeight
	}
	if _, exists := c.groups[spec.Name]; exists {
		return GroupStatus{}, ErrGroupExists
	}
	if c.cfg.MaxGroupsPerQueue > 0 && c.queuedCountLocked(spec.Queue) >= c.cfg.MaxGroupsPerQueue {
		return GroupStatus{}, ErrQueueFull
	}

	g := &gangState{
		name:       spec.Name,
		queue:      spec.Queue,
		members:    append([]string(nil), spec.Members...),
		minMembers: spec.MinMembers,
		weight:     spec.Weight,
		state:      GroupQueued,
		queuedAt:   c.now,
		sequence:   c.nextGroupSequence,
	}
	c.nextGroupSequence++
	c.groups[g.name] = g
	return statusOf(g), nil
}

// CancelGroup removes a gang and releases its reservation.
func (c *GangScheduleCoordinator) CancelGroup(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.groups[name]
	if !ok {
		return ErrGroupNotFound
	}
	if g.state == GroupCancelled {
		return nil
	}
	c.releaseReservationLocked(g)
	g.state = GroupCancelled
	g.ready = nil
	return nil
}

// QueuePosition reports the one based position of a queued gang.
func (c *GangScheduleCoordinator) QueuePosition(name string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.groups[name]
	if !ok {
		return 0, ErrGroupNotFound
	}
	if g.state != GroupQueued {
		return 0, ErrInvalidState
	}
	queued := c.queuedLocked(g.queue)
	for i, candidate := range queued {
		if candidate.name == name {
			return i + 1, nil
		}
	}
	return 0, ErrInvalidState
}

// TryReserve reserves capacity for the minimum member count of a gang.
func (c *GangScheduleCoordinator) TryReserve(name string) (Reservation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.groups[name]
	if !ok {
		return Reservation{}, ErrGroupNotFound
	}
	if existing, ok := c.reservations[name]; ok {
		if !existing.confirmed && !c.now.Before(existing.expiresAt) {
			c.expireGroupLocked(g, existing)
			return Reservation{}, ErrReservationExpired
		}
		if g.reservationID != existing.id {
			return Reservation{}, ErrInvalidState
		}
		return copyReservation(existing), nil
	}
	if g.state != GroupQueued {
		return Reservation{}, ErrInvalidState
	}
	queued := c.queuedLocked(g.queue)
	if len(queued) == 0 || queued[0].name != name {
		return Reservation{}, ErrInvalidState
	}
	if c.cfg.MaxReservations > 0 && len(c.reservations) >= c.cfg.MaxReservations {
		return Reservation{}, ErrLimitExceeded
	}

	units := int64(g.minMembers)
	if units > c.cfg.Capacity || c.usedCapacityLocked()+units > c.cfg.Capacity {
		return Reservation{}, ErrNoCapacity
	}

	id := c.newReservationIDLocked()
	res := &reservationState{
		id:        id,
		group:     g.name,
		queue:     g.queue,
		members:   append([]string(nil), g.members[:g.minMembers]...),
		units:     units,
		expiresAt: c.now.Add(c.cfg.ReservationTimeout),
		sequence:  c.nextReservationSequence,
	}
	c.nextReservationSequence++
	c.reservations[g.name] = res
	g.state = GroupReserved
	g.reservationID = id
	g.ready = nil
	return copyReservation(res), nil
}

// ConfirmStart turns a reservation into a starting gang.
func (c *GangScheduleCoordinator) ConfirmStart(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.groups[name]
	if !ok {
		return ErrGroupNotFound
	}
	res, ok := c.reservations[name]
	if !ok {
		return ErrNoReservation
	}
	if g.state == GroupReserved && !res.confirmed {
		if !c.now.Before(res.expiresAt) {
			c.expireGroupLocked(g, res)
			return ErrReservationExpired
		}
		res.confirmed = true
		g.state = GroupStarting
		g.ready = make(map[string]bool)
		return nil
	}
	return ErrInvalidState
}

// ReportMember records the readiness or failure of one member.
func (c *GangScheduleCoordinator) ReportMember(name, member string, ready bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.groups[name]
	if !ok {
		return ErrGroupNotFound
	}
	if g.state != GroupStarting {
		return ErrInvalidState
	}
	res, ok := c.reservations[name]
	if !ok || !res.confirmed {
		return ErrInvalidState
	}
	if !containsString(res.members, member) {
		return ErrUnknownMember
	}
	if !ready {
		c.releaseReservationLocked(g)
		g.state = GroupCancelled
		g.ready = nil
		return nil
	}
	if g.ready == nil {
		g.ready = make(map[string]bool)
	}
	g.ready[member] = true
	for _, reservedMember := range res.members {
		if !g.ready[reservedMember] {
			return nil
		}
	}
	g.state = GroupRunning
	return nil
}

// ReclaimExpired releases expired reservations and requeues their gangs.
func (c *GangScheduleCoordinator) ReclaimExpired() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	expired := make([]*reservationState, 0)
	for _, res := range c.reservations {
		if !res.confirmed && !c.now.Before(res.expiresAt) {
			expired = append(expired, res)
		}
	}
	sort.Slice(expired, func(i, j int) bool {
		return expired[i].sequence < expired[j].sequence
	})
	for _, res := range expired {
		if g, ok := c.groups[res.group]; ok {
			c.expireGroupLocked(g, res)
		} else {
			delete(c.reservations, res.group)
		}
	}
	return len(expired), nil
}

// Group returns one gang status by name.
func (c *GangScheduleCoordinator) Group(name string) (GroupStatus, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.groups[name]
	if !ok {
		return GroupStatus{}, false
	}
	return statusOf(g), true
}

// ReservationOf returns the active reservation of a gang.
func (c *GangScheduleCoordinator) ReservationOf(name string) (Reservation, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	res, ok := c.reservations[name]
	if !ok {
		return Reservation{}, false
	}
	return copyReservation(res), true
}

// Stats aggregates groups, states and capacity.
func (c *GangScheduleCoordinator) Stats() GangStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	stats := GangStats{
		Groups:   len(c.groups),
		Capacity: c.cfg.Capacity,
	}
	for _, g := range c.groups {
		switch g.state {
		case GroupQueued:
			stats.Queued++
		case GroupReserved:
			stats.Reserved++
		case GroupStarting:
			stats.Starting++
		case GroupRunning:
			stats.Running++
		case GroupCancelled:
			stats.Cancelled++
		}
	}
	stats.UsedCapacity = c.usedCapacityLocked()
	return stats
}

const (
	snapshotMagic   = "GSC1:"
	snapshotVersion = 1
)

type groupSnapshot struct {
	Name          string          `json:"name"`
	Queue         string          `json:"queue"`
	Members       []string        `json:"members"`
	MinMembers    int             `json:"min_members"`
	Weight        int             `json:"weight"`
	State         string          `json:"state"`
	QueuedAt      time.Time       `json:"queued_at"`
	Sequence      uint64          `json:"sequence"`
	TailBarrier   uint64          `json:"tail_barrier,omitempty"`
	ReservationID string          `json:"reservation_id,omitempty"`
	Ready         map[string]bool `json:"ready,omitempty"`
}

type reservationSnapshot struct {
	ID        string    `json:"id"`
	Group     string    `json:"group"`
	Queue     string    `json:"queue"`
	Members   []string  `json:"members"`
	Units     int64     `json:"units"`
	ExpiresAt time.Time `json:"expires_at"`
	Confirmed bool      `json:"confirmed"`
	Sequence  uint64    `json:"sequence"`
}

type coordinatorSnapshot struct {
	Version                 int                   `json:"version"`
	Config                  GangConfig            `json:"config"`
	Now                     time.Time             `json:"now"`
	NextGroupSequence       uint64                `json:"next_group_sequence"`
	NextReservationSequence uint64                `json:"next_reservation_sequence"`
	Queues                  map[string][]string   `json:"queues"`
	Groups                  []groupSnapshot       `json:"groups"`
	Reservations            []reservationSnapshot `json:"reservations"`
}

// Snapshot serialises the queue, groups and reservations.
func (c *GangScheduleCoordinator) Snapshot() ([]byte, error) {
	c.mu.Lock()
	snap := c.snapshotLocked()
	c.mu.Unlock()

	body, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	payload := make([]byte, 0, len(snapshotMagic)+hex.EncodedLen(len(sum))+1+len(body))
	payload = append(payload, snapshotMagic...)
	payload = append(payload, make([]byte, hex.EncodedLen(len(sum)))...)
	hex.Encode(payload[len(snapshotMagic):], sum[:])
	payload = append(payload, '\n')
	payload = append(payload, body...)
	return payload, nil
}

// Restore replaces the coordinator state from a snapshot payload.
func (c *GangScheduleCoordinator) Restore(data []byte) error {
	snap, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	restoreNow := c.now
	if snap.Now.After(restoreNow) {
		restoreNow = snap.Now
	}
	restored, err := restoreSnapshot(snap, restoreNow)
	if err != nil {
		c.mu.Unlock()
		return ErrBadSnapshot
	}
	c.cfg = restored.cfg
	c.now = restored.now
	c.groups = restored.groups
	c.reservations = restored.reservations
	c.nextGroupSequence = restored.nextGroupSequence
	c.nextReservationSequence = restored.nextReservationSequence
	c.mu.Unlock()
	return nil
}

func (c *GangScheduleCoordinator) snapshotLocked() coordinatorSnapshot {
	snap := coordinatorSnapshot{
		Version:                 snapshotVersion,
		Config:                  c.cfg,
		Now:                     c.now,
		NextGroupSequence:       c.nextGroupSequence,
		NextReservationSequence: c.nextReservationSequence,
		Queues:                  make(map[string][]string),
		Groups:                  make([]groupSnapshot, 0, len(c.groups)),
		Reservations:            make([]reservationSnapshot, 0, len(c.reservations)),
	}

	names := make([]string, 0, len(c.groups))
	for name := range c.groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		g := c.groups[name]
		gs := groupSnapshot{
			Name:          g.name,
			Queue:         g.queue,
			Members:       append([]string(nil), g.members...),
			MinMembers:    g.minMembers,
			Weight:        g.weight,
			State:         g.state,
			QueuedAt:      g.queuedAt,
			Sequence:      g.sequence,
			TailBarrier:   g.tailBarrier,
			ReservationID: g.reservationID,
		}
		if len(g.ready) > 0 {
			gs.Ready = make(map[string]bool, len(g.ready))
			for member, ready := range g.ready {
				gs.Ready[member] = ready
			}
		}
		snap.Groups = append(snap.Groups, gs)
	}

	resGroups := make([]string, 0, len(c.reservations))
	for group := range c.reservations {
		resGroups = append(resGroups, group)
	}
	sort.Strings(resGroups)
	for _, group := range resGroups {
		res := c.reservations[group]
		snap.Reservations = append(snap.Reservations, reservationSnapshot{
			ID:        res.id,
			Group:     res.group,
			Queue:     res.queue,
			Members:   append([]string(nil), res.members...),
			Units:     res.units,
			ExpiresAt: res.expiresAt,
			Confirmed: res.confirmed,
			Sequence:  res.sequence,
		})
	}

	queues := make([]string, 0)
	for _, g := range c.groups {
		if g.state == GroupQueued {
			queues = append(queues, g.queue)
		}
	}
	sort.Strings(queues)
	for i, queue := range queues {
		if i > 0 && queues[i-1] == queue {
			continue
		}
		queued := c.queuedLocked(queue)
		ordered := make([]string, 0, len(queued))
		for _, g := range queued {
			ordered = append(ordered, g.name)
		}
		snap.Queues[queue] = ordered
	}
	return snap
}

func decodeSnapshot(data []byte) (coordinatorSnapshot, error) {
	var snap coordinatorSnapshot
	if !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return snap, ErrBadSnapshot
	}
	rest := data[len(snapshotMagic):]
	newline := bytes.IndexByte(rest, '\n')
	if newline != sha256.Size*2 {
		return snap, ErrBadSnapshot
	}
	want := rest[:newline]
	body := rest[newline+1:]
	sum := sha256.Sum256(body)
	got := make([]byte, sha256.Size*2)
	hex.Encode(got, sum[:])
	if !bytes.Equal(got, want) {
		return snap, ErrBadSnapshot
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snap); err != nil {
		return coordinatorSnapshot{}, ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return coordinatorSnapshot{}, ErrBadSnapshot
	}
	if snap.Version != snapshotVersion {
		return coordinatorSnapshot{}, ErrBadSnapshot
	}
	return snap, nil
}

func restoreSnapshot(snap coordinatorSnapshot, now time.Time) (*GangScheduleCoordinator, error) {
	c := &GangScheduleCoordinator{
		cfg:                     snap.Config,
		now:                     now,
		groups:                  make(map[string]*gangState, len(snap.Groups)),
		reservations:            make(map[string]*reservationState, len(snap.Reservations)),
		nextGroupSequence:       snap.NextGroupSequence,
		nextReservationSequence: snap.NextReservationSequence,
	}
	if c.nextGroupSequence == 0 {
		c.nextGroupSequence = 1
	}
	if c.nextReservationSequence == 0 {
		c.nextReservationSequence = 1
	}

	maxGroupSequence := uint64(0)
	for _, gs := range snap.Groups {
		if strings.TrimSpace(gs.Name) == "" || strings.TrimSpace(gs.Queue) == "" || len(gs.Members) == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := c.groups[gs.Name]; exists {
			return nil, ErrBadSnapshot
		}
		if c.cfg.MaxMembersPerGroup > 0 && len(gs.Members) > c.cfg.MaxMembersPerGroup {
			return nil, ErrBadSnapshot
		}
		if gs.MinMembers < 1 || gs.MinMembers > len(gs.Members) || gs.Weight < 1 || gs.Weight > 10 {
			return nil, ErrBadSnapshot
		}
		if !validGroupState(gs.State) {
			return nil, ErrBadSnapshot
		}
		g := &gangState{
			name:          gs.Name,
			queue:         gs.Queue,
			members:       append([]string(nil), gs.Members...),
			minMembers:    gs.MinMembers,
			weight:        gs.Weight,
			state:         gs.State,
			queuedAt:      gs.QueuedAt,
			sequence:      gs.Sequence,
			tailBarrier:   gs.TailBarrier,
			reservationID: gs.ReservationID,
		}
		if len(gs.Ready) > 0 {
			g.ready = make(map[string]bool, len(gs.Ready))
			for member, ready := range gs.Ready {
				g.ready[member] = ready
			}
		}
		c.groups[g.name] = g
		if g.sequence > maxGroupSequence {
			maxGroupSequence = g.sequence
		}
	}

	reservationIDs := make(map[string]string, len(snap.Reservations))
	maxReservationSequence := uint64(0)
	for _, rs := range snap.Reservations {
		if rs.ID == "" || rs.Group == "" || rs.Queue == "" || len(rs.Members) == 0 || rs.Units <= 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := reservationIDs[rs.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := c.reservations[rs.Group]; exists {
			return nil, ErrBadSnapshot
		}
		g, ok := c.groups[rs.Group]
		if !ok || g.queue != rs.Queue || g.reservationID != rs.ID {
			return nil, ErrBadSnapshot
		}
		if rs.Units != int64(len(rs.Members)) || len(rs.Members) != g.minMembers {
			return nil, ErrBadSnapshot
		}
		for i, member := range rs.Members {
			if i >= len(g.members) || g.members[i] != member {
				return nil, ErrBadSnapshot
			}
		}
		switch g.state {
		case GroupReserved:
			if rs.Confirmed {
				return nil, ErrBadSnapshot
			}
		case GroupStarting, GroupRunning:
			if !rs.Confirmed {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}
		if len(g.ready) > 0 {
			for member := range g.ready {
				if !containsString(rs.Members, member) {
					return nil, ErrBadSnapshot
				}
			}
		}
		res := &reservationState{
			id:        rs.ID,
			group:     rs.Group,
			queue:     rs.Queue,
			members:   append([]string(nil), rs.Members...),
			units:     rs.Units,
			expiresAt: rs.ExpiresAt,
			confirmed: rs.Confirmed,
			sequence:  rs.Sequence,
		}
		c.reservations[res.group] = res
		reservationIDs[res.id] = res.group
		if res.sequence > maxReservationSequence {
			maxReservationSequence = res.sequence
		}
	}
	if c.nextGroupSequence <= maxGroupSequence {
		c.nextGroupSequence = maxGroupSequence + 1
	}
	if c.nextReservationSequence <= maxReservationSequence {
		c.nextReservationSequence = maxReservationSequence + 1
	}

	expired := make([]*gangState, 0)
	for _, g := range c.groups {
		res, hasReservation := c.reservations[g.name]
		switch g.state {
		case GroupQueued, GroupCancelled:
			if hasReservation || g.reservationID != "" {
				return nil, ErrBadSnapshot
			}
		case GroupReserved, GroupStarting, GroupRunning:
			if !hasReservation {
				return nil, ErrBadSnapshot
			}
		case GroupExpired:
			if hasReservation || g.reservationID != "" {
				return nil, ErrBadSnapshot
			}
			g.state = GroupQueued
		}
		if g.state == GroupReserved && !res.confirmed && !c.now.Before(res.expiresAt) {
			expired = append(expired, g)
		}
	}
	sort.Slice(expired, func(i, j int) bool {
		return c.reservations[expired[i].name].sequence < c.reservations[expired[j].name].sequence
	})
	for _, g := range expired {
		expireRestoredGroup(c, g)
	}
	if c.cfg.MaxReservations > 0 && len(c.reservations) > c.cfg.MaxReservations {
		return nil, ErrBadSnapshot
	}
	if c.usedCapacityLocked() > c.cfg.Capacity {
		return nil, ErrBadSnapshot
	}
	return c, nil
}

func expireRestoredGroup(c *GangScheduleCoordinator, g *gangState) {
	delete(c.reservations, g.name)
	g.reservationID = ""
	g.ready = nil
	g.state = GroupQueued
	g.queuedAt = c.now
	g.tailBarrier = c.nextGroupSequence
	g.sequence = c.nextGroupSequence
	c.nextGroupSequence++
}

func validGroupState(state string) bool {
	switch state {
	case GroupQueued, GroupReserved, GroupStarting, GroupRunning, GroupCancelled, GroupExpired:
		return true
	default:
		return false
	}
}

func (c *GangScheduleCoordinator) queuedCountLocked(queue string) int {
	count := 0
	for _, g := range c.groups {
		if g.state == GroupQueued && g.queue == queue {
			count++
		}
	}
	return count
}

func (c *GangScheduleCoordinator) queuedLocked(queue string) []*gangState {
	queued := make([]*gangState, 0)
	for _, g := range c.groups {
		if g.state == GroupQueued && g.queue == queue {
			queued = append(queued, g)
		}
	}
	sort.Slice(queued, func(i, j int) bool {
		return c.queuedBeforeLocked(queued[i], queued[j])
	})
	return queued
}

func (c *GangScheduleCoordinator) queuedBeforeLocked(a, b *gangState) bool {
	aTier := c.waitTierLocked(a)
	bTier := c.waitTierLocked(b)
	if aTier != bTier {
		return aTier > bTier
	}

	// A reclaimed gang is inserted behind every gang that was already queued
	// when it was requeued, even if its weight would otherwise put it first.
	if a.tailBarrier != 0 && b.sequence < a.tailBarrier && a.sequence > b.sequence {
		return false
	}
	if b.tailBarrier != 0 && a.sequence < b.tailBarrier && b.sequence > a.sequence {
		return true
	}
	if a.weight != b.weight {
		return a.weight > b.weight
	}
	return a.sequence < b.sequence
}

func (c *GangScheduleCoordinator) waitTierLocked(g *gangState) int64 {
	if c.cfg.WaitBucket <= 0 {
		return 0
	}
	elapsed := c.now.Sub(g.queuedAt)
	if elapsed < 0 {
		return 0
	}
	return int64(elapsed / c.cfg.WaitBucket)
}

func (c *GangScheduleCoordinator) usedCapacityLocked() int64 {
	var used int64
	for _, res := range c.reservations {
		used += res.units
	}
	return used
}

func (c *GangScheduleCoordinator) newReservationIDLocked() string {
	for {
		id := fmt.Sprintf("reservation-%d", c.nextReservationSequence)
		c.nextReservationSequence++
		used := false
		for _, res := range c.reservations {
			if res.id == id {
				used = true
				break
			}
		}
		if !used {
			return id
		}
	}
}

func (c *GangScheduleCoordinator) expireGroupLocked(g *gangState, res *reservationState) {
	delete(c.reservations, g.name)
	g.reservationID = ""
	g.ready = nil
	g.state = GroupQueued
	g.queuedAt = c.now
	g.tailBarrier = c.maxGroupSequenceLocked() + 1
	g.sequence = c.nextGroupSequence
	c.nextGroupSequence++
}

func (c *GangScheduleCoordinator) maxGroupSequenceLocked() uint64 {
	var max uint64
	for _, g := range c.groups {
		if g.sequence > max {
			max = g.sequence
		}
	}
	return max
}

func (c *GangScheduleCoordinator) releaseReservationLocked(g *gangState) {
	delete(c.reservations, g.name)
	g.reservationID = ""
}

func statusOf(g *gangState) GroupStatus {
	return GroupStatus{
		Name:          g.name,
		Queue:         g.queue,
		State:         g.state,
		MemberCount:   len(g.members),
		MinMembers:    g.minMembers,
		Weight:        g.weight,
		ReservationID: g.reservationID,
		QueuedAt:      g.queuedAt,
	}
}

func copyReservation(res *reservationState) Reservation {
	return Reservation{
		ID:        res.id,
		Group:     res.group,
		Queue:     res.queue,
		Members:   append([]string(nil), res.members...),
		Units:     res.units,
		ExpiresAt: res.expiresAt,
		Confirmed: res.confirmed,
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
