package task

import (
	"encoding/json"
	"errors"
	"hash/crc32"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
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

const (
	snapshotVersion  = 1
	maxEntityID      = ^uint32(0)
	maxSlotCapacity  = int64(1)<<32 - 1
	reservationIDFmt = "res-"
)

// EntityRef is one client visible network entity reference. ID is allocated
// monotonically and is never reused; Slot and Generation identify the current
// occupant of a reusable slot.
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

type slotState uint8

const (
	slotFree slotState = iota
	slotPending
	slotLive
	slotReserved
)

type slotRecord struct {
	mu            sync.Mutex
	state         slotState
	generation    uint32
	id            uint32
	kind          string
	owner         string
	reservationID string
}

type reservationRecord struct {
	id        string
	kind      string
	slots     []uint32
	expiresAt time.Time
}

// EntityIDAllocator stores slots, generations, pending batches and reservations.
type EntityIDAllocator struct {
	mu        sync.Mutex
	lookupMu  sync.RWMutex
	capacity  int
	records   map[uint32]*slotRecord
	lookup    map[uint32]EntityRef
	nextID    uint32
	searchAt  int
	free      int
	now       time.Time
	nextResID uint64
	reserves  map[string]*reservationRecord
}

// NewEntityIDAllocator builds an empty allocator with the given capacity.
func NewEntityIDAllocator(capacity int) *EntityIDAllocator {
	if capacity < 0 {
		capacity = 0
	}
	if int64(capacity) > maxSlotCapacity {
		capacity = int(maxSlotCapacity)
	}
	return &EntityIDAllocator{
		capacity: capacity,
		records:  make(map[uint32]*slotRecord),
		lookup:   make(map[uint32]EntityRef),
		nextID:   1,
		free:     capacity,
		now:      time.Now(),
		reserves: make(map[string]*reservationRecord),
	}
}

// SetNow injects the clock used to expire reservations.
func (a *EntityIDAllocator) SetNow(now time.Time) {
	a.mu.Lock()
	a.now = now
	a.mu.Unlock()
}

// Allocate hands out one live identifier.
func (a *EntityIDAllocator) Allocate(kind, owner string) (EntityRef, error) {
	if strings.TrimSpace(kind) == "" {
		return EntityRef{}, ErrInvalidKind
	}
	if strings.TrimSpace(owner) == "" {
		return EntityRef{}, ErrInvalidOwner
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireReservationsLocked()

	slots, err := a.findFreeSlotsLocked(1)
	if err != nil {
		return EntityRef{}, err
	}
	ids, err := a.takeIDsLocked(1)
	if err != nil {
		return EntityRef{}, err
	}

	slot := slots[0]
	rec := a.recordLocked(slot)
	rec.mu.Lock()
	ref := EntityRef{ID: ids[0], Slot: slot, Generation: nextGeneration(rec.generation), Kind: kind, Owner: owner}
	rec.id = ref.ID
	rec.generation = ref.Generation
	rec.kind = kind
	rec.owner = owner
	rec.reservationID = ""
	a.setStateLocked(slot, rec, slotLive)
	a.searchAt = int(slot) + 1
	rec.mu.Unlock()

	a.publishLocked(ref)
	return ref, nil
}

// AllocateBatch hands out a pending batch of identifiers.
func (a *EntityIDAllocator) AllocateBatch(kind string, n int) ([]EntityRef, error) {
	if strings.TrimSpace(kind) == "" {
		return nil, ErrInvalidKind
	}
	if n <= 0 {
		return nil, ErrInvalidCount
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireReservationsLocked()

	slots, err := a.findFreeSlotsLocked(n)
	if err != nil {
		return nil, err
	}
	ids, err := a.takeIDsLocked(n)
	if err != nil {
		return nil, err
	}

	refs := make([]EntityRef, n)
	for i, slot := range slots {
		rec := a.recordLocked(slot)
		rec.mu.Lock()
		refs[i] = EntityRef{
			ID:         ids[i],
			Slot:       slot,
			Generation: nextGeneration(rec.generation),
			Kind:       kind,
		}
		rec.id = refs[i].ID
		rec.generation = refs[i].Generation
		rec.kind = kind
		rec.owner = ""
		rec.reservationID = ""
		a.setStateLocked(slot, rec, slotPending)
		rec.mu.Unlock()
	}
	a.searchAt = int(slots[len(slots)-1]) + 1
	return refs, nil
}

// Commit makes a pending batch usable.
func (a *EntityIDAllocator) Commit(refs []EntityRef) error {
	if len(refs) == 0 {
		return nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	pending := make([]EntityRef, 0, len(refs))
	seenIDs := make(map[uint32]struct{}, len(refs))
	seenSlots := make(map[uint32]struct{}, len(refs))
	for _, ref := range refs {
		if ref.ID == 0 {
			return ErrRefInvalid
		}
		if _, ok := seenIDs[ref.ID]; ok {
			return ErrRefInvalid
		}
		if _, ok := seenSlots[ref.Slot]; ok {
			return ErrRefInvalid
		}
		seenIDs[ref.ID] = struct{}{}
		seenSlots[ref.Slot] = struct{}{}

		rec := a.records[ref.Slot]
		if rec == nil || !refMatchesRecord(ref, rec) {
			return ErrRefInvalid
		}
		switch rec.state {
		case slotLive:
			// Re-committing an already live reference is intentionally idempotent.
		case slotPending:
			if int64(ref.Slot) >= int64(a.capacity) {
				return ErrIDSpaceExhausted
			}
			pending = append(pending, ref)
		default:
			return ErrRefInvalid
		}
	}
	if len(pending) == 0 {
		return nil
	}

	sort.Slice(pending, func(i, j int) bool { return pending[i].Slot < pending[j].Slot })

	// Validate the whole batch before changing any slot.
	a.lookupMu.RLock()
	for _, ref := range pending {
		if _, exists := a.lookup[ref.ID]; exists {
			a.lookupMu.RUnlock()
			return ErrRefInvalid
		}
	}
	a.lookupMu.RUnlock()

	for _, ref := range pending {
		rec := a.records[ref.Slot]
		rec.mu.Lock()
		rec.id = ref.ID
		rec.generation = ref.Generation
		rec.kind = ref.Kind
		rec.owner = ref.Owner
		rec.reservationID = ""
		a.setStateLocked(ref.Slot, rec, slotLive)
		rec.mu.Unlock()
	}

	a.lookupMu.Lock()
	for _, ref := range pending {
		a.lookup[ref.ID] = ref
	}
	a.lookupMu.Unlock()
	return nil
}

// Release frees a live identifier for later reuse with a higher generation.
func (a *EntityIDAllocator) Release(ref EntityRef) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	rec := a.records[ref.Slot]
	if rec == nil {
		if int64(ref.Slot) < int64(a.capacity) {
			return ErrRefInvalid
		}
		return ErrSlotNotFound
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.state != slotLive || !refMatchesRecord(ref, rec) {
		return ErrRefInvalid
	}

	a.lookupMu.Lock()
	if current, ok := a.lookup[ref.ID]; ok && current == ref {
		delete(a.lookup, ref.ID)
	}
	a.lookupMu.Unlock()

	rec.id = 0
	rec.kind = ""
	rec.owner = ""
	rec.reservationID = ""
	a.setStateLocked(ref.Slot, rec, slotFree)
	if int(ref.Slot) < a.searchAt {
		a.searchAt = int(ref.Slot)
	}
	return nil
}

// Reserve holds a block of slots for later commit.
func (a *EntityIDAllocator) Reserve(kind string, n int, ttl time.Duration) (Reservation, error) {
	if strings.TrimSpace(kind) == "" {
		return Reservation{}, ErrInvalidKind
	}
	if n <= 0 {
		return Reservation{}, ErrInvalidCount
	}
	if ttl <= 0 {
		return Reservation{}, ErrInvalidTTL
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireReservationsLocked()

	slots, err := a.findFreeSlotsLocked(n)
	if err != nil {
		return Reservation{}, err
	}

	id := a.nextReservationIDLocked()
	res := &reservationRecord{
		id:        id,
		kind:      kind,
		slots:     append([]uint32(nil), slots...),
		expiresAt: a.now.Add(ttl),
	}
	a.reserves[id] = res
	for _, slot := range slots {
		rec := a.recordLocked(slot)
		rec.mu.Lock()
		rec.id = 0
		rec.kind = kind
		rec.owner = ""
		rec.reservationID = id
		a.setStateLocked(slot, rec, slotReserved)
		rec.mu.Unlock()
	}
	a.searchAt = int(slots[len(slots)-1]) + 1

	return Reservation{ID: id, Kind: kind, Count: n, ExpiresAt: res.expiresAt}, nil
}

// ReservationCommit turns a held reservation into live identifiers.
func (a *EntityIDAllocator) ReservationCommit(res Reservation) ([]EntityRef, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireReservationsLocked()

	held := a.reserves[res.ID]
	if held == nil {
		return nil, ErrReservationNotFound
	}
	if len(held.slots) == 0 {
		return nil, ErrReservationNotFound
	}

	for _, slot := range held.slots {
		rec := a.records[slot]
		if rec == nil || rec.state != slotReserved || rec.reservationID != held.id {
			return nil, ErrReservationNotFound
		}
		if int64(slot) >= int64(a.capacity) {
			return nil, ErrIDSpaceExhausted
		}
	}
	ids, err := a.takeIDsLocked(len(held.slots))
	if err != nil {
		return nil, err
	}

	refs := make([]EntityRef, len(held.slots))
	for i, slot := range held.slots {
		rec := a.records[slot]
		rec.mu.Lock()
		refs[i] = EntityRef{
			ID:         ids[i],
			Slot:       slot,
			Generation: nextGeneration(rec.generation),
			Kind:       held.kind,
		}
		rec.id = refs[i].ID
		rec.generation = refs[i].Generation
		rec.kind = held.kind
		rec.owner = ""
		rec.reservationID = ""
		a.setStateLocked(slot, rec, slotLive)
		rec.mu.Unlock()
	}
	delete(a.reserves, held.id)

	a.lookupMu.Lock()
	for _, ref := range refs {
		a.lookup[ref.ID] = ref
	}
	a.lookupMu.Unlock()
	return refs, nil
}

// ReservationCancel returns a whole held block to the free space.
func (a *EntityIDAllocator) ReservationCancel(res Reservation) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireReservationsLocked()

	held := a.reserves[res.ID]
	if held == nil {
		return ErrReservationNotFound
	}
	for _, slot := range held.slots {
		rec := a.records[slot]
		if rec == nil || rec.state != slotReserved || rec.reservationID != held.id {
			return ErrReservationNotFound
		}
	}

	for _, slot := range held.slots {
		rec := a.records[slot]
		rec.mu.Lock()
		rec.id = 0
		rec.kind = ""
		rec.owner = ""
		rec.reservationID = ""
		a.setStateLocked(slot, rec, slotFree)
		rec.mu.Unlock()
		if int(slot) < a.searchAt {
			a.searchAt = int(slot)
		}
	}
	delete(a.reserves, held.id)
	return nil
}

// Lookup finds the live reference that currently owns an identifier.
func (a *EntityIDAllocator) Lookup(id uint32) (EntityRef, bool) {
	if id == 0 {
		return EntityRef{}, false
	}
	a.lookupMu.RLock()
	ref, ok := a.lookup[id]
	a.lookupMu.RUnlock()
	return ref, ok
}

// Validate reports whether the reference still matches the current generation.
func (a *EntityIDAllocator) Validate(ref EntityRef) bool {
	if ref.ID == 0 || ref.Generation == 0 {
		return false
	}
	a.lookupMu.RLock()
	current, ok := a.lookup[ref.ID]
	a.lookupMu.RUnlock()
	return ok && current == ref
}

// SetCapacity changes how many slots the allocator may hand out.
func (a *EntityIDAllocator) SetCapacity(limit int) error {
	if limit <= 0 || int64(limit) > maxSlotCapacity {
		return ErrInvalidCapacity
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.capacity = limit
	a.recomputeFreeLocked()
	a.searchAt = 0
	return nil
}

// Stats reports the current occupancy of the identifier space.
func (a *EntityIDAllocator) Stats() IDStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireReservationsLocked()

	stats := IDStats{Capacity: a.capacity}
	for _, rec := range a.records {
		switch rec.state {
		case slotLive:
			stats.Allocated++
		case slotPending:
			stats.Pending++
		case slotReserved:
			stats.Reserved++
		}
	}
	stats.Free = a.capacity
	for slot, rec := range a.records {
		if int64(slot) < int64(a.capacity) && rec.state != slotFree {
			stats.Free--
		}
	}
	return stats
}

type snapshotEnvelope struct {
	Version  int    `json:"version"`
	Checksum uint32 `json:"checksum"`
	Payload  []byte `json:"payload"`
}

type snapshotPayload struct {
	Capacity        int                   `json:"capacity"`
	NextID          uint32                `json:"next_id"`
	NextReservation uint64                `json:"next_reservation"`
	Now             time.Time             `json:"now"`
	Slots           []snapshotSlot        `json:"slots"`
	Reservations    []snapshotReservation `json:"reservations"`
}

type snapshotSlot struct {
	Slot          uint32    `json:"slot"`
	State         slotState `json:"state"`
	Generation    uint32    `json:"generation"`
	ID            uint32    `json:"id"`
	Kind          string    `json:"kind"`
	Owner         string    `json:"owner"`
	ReservationID string    `json:"reservation_id"`
}

type snapshotReservation struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Slots     []uint32  `json:"slots"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Snapshot serialises capacity, the free table, generation watermarks and reservations.
func (a *EntityIDAllocator) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireReservationsLocked()

	payload := snapshotPayload{
		Capacity:        a.capacity,
		NextID:          a.nextID,
		NextReservation: a.nextResID,
		Now:             a.now,
		Slots:           make([]snapshotSlot, 0, len(a.records)),
		Reservations:    make([]snapshotReservation, 0, len(a.reserves)),
	}
	for slot, rec := range a.records {
		payload.Slots = append(payload.Slots, snapshotSlot{
			Slot:          slot,
			State:         rec.state,
			Generation:    rec.generation,
			ID:            rec.id,
			Kind:          rec.kind,
			Owner:         rec.owner,
			ReservationID: rec.reservationID,
		})
	}
	sort.Slice(payload.Slots, func(i, j int) bool { return payload.Slots[i].Slot < payload.Slots[j].Slot })
	for _, held := range a.reserves {
		slots := append([]uint32(nil), held.slots...)
		sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
		payload.Reservations = append(payload.Reservations, snapshotReservation{
			ID:        held.id,
			Kind:      held.kind,
			Slots:     slots,
			ExpiresAt: held.expiresAt,
		})
	}
	sort.Slice(payload.Reservations, func(i, j int) bool { return payload.Reservations[i].ID < payload.Reservations[j].ID })

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: crc32.ChecksumIEEE(raw),
		Payload:  raw,
	})
}

type restoredAllocator struct {
	capacity  int
	records   map[uint32]*slotRecord
	lookup    map[uint32]EntityRef
	nextID    uint32
	nextResID uint64
	reserves  map[string]*reservationRecord
	now       time.Time
	free      int
}

// Restore replaces the allocator from a snapshot payload.
func (a *EntityIDAllocator) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.lookupMu.Lock()
	// Capacity and per-slot generations come from the snapshot. The global ID
	// watermark, however, must never move backwards: doing so could hand an
	// identifier from the replaced table to a future entity and make a cached
	// reference look alive again.
	a.capacity = restored.capacity
	a.records = restored.records
	a.lookup = restored.lookup
	a.nextID = mergeWatermark(a.nextID, restored.nextID)
	a.nextResID = mergeReservationWatermark(a.nextResID, restored.nextResID)
	a.reserves = restored.reserves
	a.free = restored.free
	a.searchAt = 0
	a.lookupMu.Unlock()
	return nil
}

func mergeWatermark(current, restored uint32) uint32 {
	if current == 0 || restored == 0 {
		return 0
	}
	if current > restored {
		return current
	}
	return restored
}

func mergeReservationWatermark(current, restored uint64) uint64 {
	if current > restored {
		return current
	}
	return restored
}

func decodeSnapshot(data []byte) (*restoredAllocator, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, ErrBadSnapshot
	}
	if env.Version != snapshotVersion || crc32.ChecksumIEEE(env.Payload) != env.Checksum {
		return nil, ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return nil, ErrBadSnapshot
	}
	if payload.Capacity < 0 || int64(payload.Capacity) > maxSlotCapacity {
		return nil, ErrBadSnapshot
	}

	restored := &restoredAllocator{
		capacity:  payload.Capacity,
		records:   make(map[uint32]*slotRecord, len(payload.Slots)),
		lookup:    make(map[uint32]EntityRef),
		nextID:    payload.NextID,
		nextResID: payload.NextReservation,
		reserves:  make(map[string]*reservationRecord, len(payload.Reservations)),
		now:       payload.Now,
	}
	allIDs := make(map[uint32]struct{}, len(payload.Slots))
	for _, stored := range payload.Slots {
		if _, exists := restored.records[stored.Slot]; exists {
			return nil, ErrBadSnapshot
		}
		if stored.State > slotReserved {
			return nil, ErrBadSnapshot
		}
		rec := &slotRecord{
			state:         stored.State,
			generation:    stored.Generation,
			id:            stored.ID,
			kind:          stored.Kind,
			owner:         stored.Owner,
			reservationID: stored.ReservationID,
		}
		switch stored.State {
		case slotFree:
			rec.id = 0
			rec.kind = ""
			rec.owner = ""
			rec.reservationID = ""
		case slotPending, slotLive:
			if stored.ID == 0 || stored.Generation == 0 || strings.TrimSpace(stored.Kind) == "" {
				return nil, ErrBadSnapshot
			}
			if _, exists := allIDs[stored.ID]; exists {
				return nil, ErrBadSnapshot
			}
			allIDs[stored.ID] = struct{}{}
			ref := EntityRef{
				ID:         stored.ID,
				Slot:       stored.Slot,
				Generation: stored.Generation,
				Kind:       stored.Kind,
				Owner:      stored.Owner,
			}
			if stored.State == slotLive {
				restored.lookup[stored.ID] = ref
			}
		case slotReserved:
			if stored.ReservationID == "" || stored.ID != 0 {
				return nil, ErrBadSnapshot
			}
		}
		restored.records[stored.Slot] = rec
	}
	for id := range allIDs {
		if restored.nextID != 0 && id >= restored.nextID {
			return nil, ErrBadSnapshot
		}
	}

	reservedSlots := make(map[uint32]string, len(payload.Slots))
	for _, stored := range payload.Reservations {
		if stored.ID == "" || strings.TrimSpace(stored.Kind) == "" || len(stored.Slots) == 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.reserves[stored.ID]; exists {
			return nil, ErrBadSnapshot
		}
		slots := append([]uint32(nil), stored.Slots...)
		sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
		for i, slot := range slots {
			if i > 0 && slots[i-1] == slot {
				return nil, ErrBadSnapshot
			}
			if _, exists := reservedSlots[slot]; exists {
				return nil, ErrBadSnapshot
			}
			rec := restored.records[slot]
			if rec == nil || rec.state != slotReserved || rec.reservationID != stored.ID {
				return nil, ErrBadSnapshot
			}
			reservedSlots[slot] = stored.ID
		}
		restored.reserves[stored.ID] = &reservationRecord{
			id:        stored.ID,
			kind:      stored.Kind,
			slots:     slots,
			expiresAt: stored.ExpiresAt,
		}
	}
	for slot, rec := range restored.records {
		if rec.state == slotReserved {
			if _, ok := reservedSlots[slot]; !ok {
				return nil, ErrBadSnapshot
			}
		}
	}

	restored.free = payload.Capacity
	for slot, rec := range restored.records {
		if int64(slot) < int64(payload.Capacity) && rec.state != slotFree {
			restored.free--
		}
	}
	if restored.free < 0 {
		return nil, ErrBadSnapshot
	}
	return restored, nil
}

func nextGeneration(previous uint32) uint32 {
	next := previous + 1
	if next == 0 {
		// Generation zero is the tombstone value used by stale references.
		next = 1
	}
	return next
}

func (a *EntityIDAllocator) recordLocked(slot uint32) *slotRecord {
	rec := a.records[slot]
	if rec == nil {
		rec = &slotRecord{state: slotFree}
		a.records[slot] = rec
	}
	return rec
}

func (a *EntityIDAllocator) setStateLocked(slot uint32, rec *slotRecord, state slotState) {
	if int64(slot) < int64(a.capacity) {
		if rec.state == slotFree && state != slotFree {
			a.free--
		} else if rec.state != slotFree && state == slotFree {
			a.free++
		}
	}
	rec.state = state
}

func (a *EntityIDAllocator) findFreeSlotsLocked(n int) ([]uint32, error) {
	if n <= 0 {
		return nil, ErrInvalidCount
	}
	if a.free < n || a.capacity == 0 {
		return nil, ErrIDSpaceExhausted
	}
	slots := make([]uint32, 0, n)
	start := a.searchAt
	if start < 0 || start >= a.capacity {
		start = 0
	}
	for slot := start; slot < a.capacity && len(slots) < n; slot++ {
		rec := a.records[uint32(slot)]
		if rec == nil || rec.state == slotFree {
			slots = append(slots, uint32(slot))
		}
	}
	if len(slots) < n {
		slots = slots[:0]
		for slot := 0; slot < a.capacity && len(slots) < n; slot++ {
			rec := a.records[uint32(slot)]
			if rec == nil || rec.state == slotFree {
				slots = append(slots, uint32(slot))
			}
		}
	}
	if len(slots) < n {
		return nil, ErrIDSpaceExhausted
	}
	return slots, nil
}

func (a *EntityIDAllocator) takeIDsLocked(n int) ([]uint32, error) {
	if n < 0 {
		return nil, ErrInvalidCount
	}
	if n == 0 {
		return []uint32{}, nil
	}
	if a.nextID == 0 || uint64(n) > uint64(maxEntityID)-uint64(a.nextID)+1 {
		return nil, ErrIDSpaceExhausted
	}
	ids := make([]uint32, n)
	for i := 0; i < n; i++ {
		ids[i] = a.nextID
		if a.nextID == maxEntityID {
			a.nextID = 0
		} else {
			a.nextID++
		}
	}
	return ids, nil
}

func (a *EntityIDAllocator) publishLocked(ref EntityRef) {
	a.lookupMu.Lock()
	a.lookup[ref.ID] = ref
	a.lookupMu.Unlock()
}

func refMatchesRecord(ref EntityRef, rec *slotRecord) bool {
	return ref.ID != 0 &&
		ref.Generation != 0 &&
		rec.id == ref.ID &&
		rec.generation == ref.Generation &&
		rec.kind == ref.Kind &&
		rec.owner == ref.Owner
}

func (a *EntityIDAllocator) nextReservationIDLocked() string {
	for {
		a.nextResID++
		if a.nextResID == 0 {
			a.nextResID = 1
		}
		id := reservationIDFmt + strconv.FormatUint(a.nextResID, 10)
		if _, exists := a.reserves[id]; !exists {
			return id
		}
	}
}

func (a *EntityIDAllocator) recomputeFreeLocked() {
	free := a.capacity
	for slot, rec := range a.records {
		if int64(slot) < int64(a.capacity) && rec.state != slotFree {
			free--
		}
	}
	a.free = free
}

func (a *EntityIDAllocator) expireReservationsLocked() {
	if len(a.reserves) == 0 {
		return
	}
	ids := make([]string, 0, len(a.reserves))
	for id, held := range a.reserves {
		if !a.now.Before(held.expiresAt) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		held := a.reserves[id]
		for _, slot := range held.slots {
			rec := a.records[slot]
			if rec == nil || rec.state != slotReserved || rec.reservationID != held.id {
				continue
			}
			rec.mu.Lock()
			rec.id = 0
			rec.kind = ""
			rec.owner = ""
			rec.reservationID = ""
			a.setStateLocked(slot, rec, slotFree)
			rec.mu.Unlock()
			if int(slot) < a.searchAt {
				a.searchAt = int(slot)
			}
		}
		delete(a.reserves, id)
	}
}
