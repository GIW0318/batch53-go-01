package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// GangScheduleCoordinator queues gangs and reserves capacity for them.
type GangScheduleCoordinator struct {
	cfg GangConfig
}

// NewGangScheduleCoordinator builds an empty coordinator.
func NewGangScheduleCoordinator(cfg GangConfig) *GangScheduleCoordinator {
	return &GangScheduleCoordinator{cfg: cfg}
}

// SetNow injects the clock used by queue ordering and reservations.
func (c *GangScheduleCoordinator) SetNow(now time.Time) {
}

// SubmitGroup places a gang at the tail of its queue.
func (c *GangScheduleCoordinator) SubmitGroup(spec GroupSpec) (GroupStatus, error) {
	return GroupStatus{}, errNotImplemented
}

// CancelGroup removes a gang and releases its reservation.
func (c *GangScheduleCoordinator) CancelGroup(name string) error {
	return errNotImplemented
}

// QueuePosition reports the one based position of a queued gang.
func (c *GangScheduleCoordinator) QueuePosition(name string) (int, error) {
	return 0, errNotImplemented
}

// TryReserve reserves capacity for the minimum member count of a gang.
func (c *GangScheduleCoordinator) TryReserve(name string) (Reservation, error) {
	return Reservation{}, errNotImplemented
}

// ConfirmStart turns a reservation into a starting gang.
func (c *GangScheduleCoordinator) ConfirmStart(name string) error {
	return errNotImplemented
}

// ReportMember records the readiness or failure of one member.
func (c *GangScheduleCoordinator) ReportMember(name, member string, ready bool) error {
	return errNotImplemented
}

// ReclaimExpired releases expired reservations and requeues their gangs.
func (c *GangScheduleCoordinator) ReclaimExpired() (int, error) {
	return 0, errNotImplemented
}

// Group returns one gang status by name.
func (c *GangScheduleCoordinator) Group(name string) (GroupStatus, bool) {
	return GroupStatus{}, false
}

// ReservationOf returns the active reservation of a gang.
func (c *GangScheduleCoordinator) ReservationOf(name string) (Reservation, bool) {
	return Reservation{}, false
}

// Stats aggregates groups, states and capacity.
func (c *GangScheduleCoordinator) Stats() GangStats {
	return GangStats{}
}

// Snapshot serialises the queue, groups and reservations.
func (c *GangScheduleCoordinator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the coordinator state from a snapshot payload.
func (c *GangScheduleCoordinator) Restore(data []byte) error {
	return errNotImplemented
}
