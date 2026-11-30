package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRegistration    = errors.New("invalid persistent reservation registration")
	ErrKeyConflict            = errors.New("registration key already used by another host")
	ErrNotRegistered          = errors.New("host is not registered on the logical unit")
	ErrRegistrantLimit        = errors.New("registrant limit reached for the logical unit")
	ErrInvalidReservationType = errors.New("invalid persistent reservation type")
	ErrReservationExists      = errors.New("logical unit already has a reservation")
	ErrNoReservation          = errors.New("logical unit has no reservation")
	ErrNotHolder              = errors.New("host is not the reservation holder")
	ErrAlreadyHolder          = errors.New("host already holds the reservation")
	ErrStaleGeneration        = errors.New("write carries a stale reservation generation")
	ErrReservationActive      = errors.New("registration is still holding a reservation")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
)

// Persistent reservation types understood by the guard.
const (
	ReservationWriteExclusive                = "write-exclusive"
	ReservationExclusiveAccess               = "exclusive-access"
	ReservationWriteExclusiveRegistrantsOnly = "write-exclusive-registrants-only"
)

// DefaultMaxRegistrantsPerLUN is used when the limit is left unset.
const DefaultMaxRegistrantsPerLUN = 8

// GuardConfig carries the per logical unit limits.
type GuardConfig struct {
	MaxRegistrantsPerLUN  int
	MaxReservationRecords int
}

// Registration is one host key registered on a logical unit.
type Registration struct {
	LUN  string
	Host string
	Key  uint64
	Path string
}

// Reservation is the current persistent reservation of a logical unit.
type Reservation struct {
	LUN        string
	Type       string
	Holder     string
	Key        uint64
	Generation uint64
}

// PreemptResult reports the outcome of a preemption.
type PreemptResult struct {
	Generation uint64
	Removed    []string
	Remaining  []string
}

// LUNStats summarizes the registrations and reservations.
type LUNStats struct {
	LUNs        int
	Registrants int
	Reserved    int
}

// PersistentReservationGuard keeps the keys and reservations of all LUNs.
type PersistentReservationGuard struct {
	cfg GuardConfig
}

// NewPersistentReservationGuard builds an empty reservation registry.
func NewPersistentReservationGuard(cfg GuardConfig) *PersistentReservationGuard {
	return &PersistentReservationGuard{cfg: cfg}
}

// Register adds a host key for one path of a logical unit.
func (g *PersistentReservationGuard) Register(lun, host string, key uint64, path string) (Registration, error) {
	return Registration{}, errNotImplemented
}

// Unregister removes a host key from a logical unit.
func (g *PersistentReservationGuard) Unregister(lun, host string, key uint64) error {
	return errNotImplemented
}

// Reserve establishes a persistent reservation for a registered host.
func (g *PersistentReservationGuard) Reserve(lun, host string, key uint64, resType string) (Reservation, error) {
	return Reservation{}, errNotImplemented
}

// Release drops the reservation of the holder and reports the new generation.
func (g *PersistentReservationGuard) Release(lun, host string, key uint64) (uint64, error) {
	return 0, errNotImplemented
}

// Preempt takes the reservation away from the current holder.
func (g *PersistentReservationGuard) Preempt(lun, host string, key uint64) (PreemptResult, error) {
	return PreemptResult{}, errNotImplemented
}

// CheckWrite decides whether a write may reach the logical unit.
func (g *PersistentReservationGuard) CheckWrite(lun, host string, key uint64, generation uint64) error {
	return errNotImplemented
}

// Registrants lists the distinct hosts registered on a logical unit.
func (g *PersistentReservationGuard) Registrants(lun string) []string {
	return nil
}

// Generation reports the current reservation generation of a logical unit.
func (g *PersistentReservationGuard) Generation(lun string) (uint64, error) {
	return 0, errNotImplemented
}

// Holder reports the host currently holding the reservation.
func (g *PersistentReservationGuard) Holder(lun string) (string, error) {
	return "", errNotImplemented
}

// CleanupHost removes every registration of a host across all logical units.
func (g *PersistentReservationGuard) CleanupHost(host string) int {
	return 0
}

// Stats reports the registry counters.
func (g *PersistentReservationGuard) Stats() LUNStats {
	return LUNStats{}
}

// Snapshot serialises the registrations, reservations and generations.
func (g *PersistentReservationGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the registry from a snapshot payload.
func (g *PersistentReservationGuard) Restore(data []byte) error {
	return errNotImplemented
}
