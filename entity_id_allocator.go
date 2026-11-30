package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidKind         = errors.New("invalid entity kind")
	ErrInvalidOwner        = errors.New("invalid entity owner")
	ErrInvalidCount        = errors.New("invalid allocation count")
	ErrInvalidTTL          = errors.New("invalid reservation ttl")
	ErrInvalidCapacity     = errors.New("invalid capacity")
	ErrIDSpaceExhausted    = errors.New("entity id space exhausted")
	ErrRefInvalid          = errors.New("entity reference is not current")
	ErrSlotNotFound        = errors.New("entity slot not found")
	ErrReservationNotFound = errors.New("reservation not found")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

// EntityRef is one client visible network entity reference. The identifier is
// built from a slot and a generation; a fresh allocation of the same slot must
// carry a higher generation so stale client references stop matching.
type EntityRef struct {
	ID         uint32
	Slot       uint32
	Generation uint32
	Kind       string
	Owner      string
}

// Reservation is a held block of slots that has not produced identifiers yet.
type Reservation struct {
	ID        string
	Kind      string
	Count     int
	ExpiresAt time.Time
}

// IDStats reports the occupancy of the identifier space.
type IDStats struct {
	Capacity  int
	Allocated int
	Pending   int
	Reserved  int
	Free      int
}

// EntityIDAllocator stores slots, generations, pending batches and reservations.
type EntityIDAllocator struct {
	capacity int
}

// NewEntityIDAllocator builds an empty allocator with the given capacity.
func NewEntityIDAllocator(capacity int) *EntityIDAllocator {
	return &EntityIDAllocator{capacity: capacity}
}

// SetNow injects the clock used to expire reservations.
func (a *EntityIDAllocator) SetNow(now time.Time) {
}

// Allocate hands out one live identifier.
func (a *EntityIDAllocator) Allocate(kind, owner string) (EntityRef, error) {
	return EntityRef{}, errNotImplemented
}

// AllocateBatch hands out a pending batch of identifiers.
func (a *EntityIDAllocator) AllocateBatch(kind string, n int) ([]EntityRef, error) {
	return nil, errNotImplemented
}

// Commit makes a pending batch usable.
func (a *EntityIDAllocator) Commit(refs []EntityRef) error {
	return errNotImplemented
}

// Release frees a live identifier for later reuse with a higher generation.
func (a *EntityIDAllocator) Release(ref EntityRef) error {
	return errNotImplemented
}

// Reserve holds a block of slots for later commit.
func (a *EntityIDAllocator) Reserve(kind string, n int, ttl time.Duration) (Reservation, error) {
	return Reservation{}, errNotImplemented
}

// ReservationCommit turns a held reservation into live identifiers.
func (a *EntityIDAllocator) ReservationCommit(res Reservation) ([]EntityRef, error) {
	return nil, errNotImplemented
}

// ReservationCancel returns a whole held block to the free space.
func (a *EntityIDAllocator) ReservationCancel(res Reservation) error {
	return errNotImplemented
}

// Lookup finds the live reference that currently owns an identifier.
func (a *EntityIDAllocator) Lookup(id uint32) (EntityRef, bool) {
	return EntityRef{}, false
}

// Validate reports whether the reference still matches the current generation.
func (a *EntityIDAllocator) Validate(ref EntityRef) bool {
	return false
}

// SetCapacity changes how many slots the allocator may hand out.
func (a *EntityIDAllocator) SetCapacity(limit int) error {
	return errNotImplemented
}

// Stats reports the current occupancy of the identifier space.
func (a *EntityIDAllocator) Stats() IDStats {
	return IDStats{}
}

// Snapshot serialises capacity, the free table, generation watermarks and reservations.
func (a *EntityIDAllocator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the allocator from a snapshot payload.
func (a *EntityIDAllocator) Restore(data []byte) error {
	return errNotImplemented
}
