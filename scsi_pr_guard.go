package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidRegistration    = errors.New("invalid persistent reservation registration")
	ErrKeyConflict            = errors.New("registration key already used by another host")
	ErrNotRegistered          = errors.New("host is not registered on the logical unit")
	ErrRegistrantLimit        = errors.New("registrant limit reached for the logical unit")
	ErrReservationLimit       = errors.New("reservation record limit reached")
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

const snapshotVersion = 1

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

type registrationState struct {
	host  string
	key   uint64
	paths map[string]struct{}
}

type reservationState struct {
	host    string
	key     uint64
	resType string
}

type lunState struct {
	generation    uint64
	registrations map[uint64]*registrationState
	reservation   *reservationState
}

// PersistentReservationGuard keeps the keys and reservations of all LUNs.
type PersistentReservationGuard struct {
	mu   sync.Mutex
	cfg  GuardConfig
	luns map[string]*lunState
}

type snapshotPayload struct {
	Version int           `json:"version"`
	LUNs    []snapshotLUN `json:"luns"`
}

type snapshotLUN struct {
	LUN           string                 `json:"lun"`
	Generation    uint64                 `json:"generation"`
	Registrations []snapshotRegistration `json:"registrations"`
	Reservation   *snapshotReservation   `json:"reservation,omitempty"`
}

type snapshotRegistration struct {
	Host  string   `json:"host"`
	Key   uint64   `json:"key"`
	Paths []string `json:"paths"`
}

type snapshotReservation struct {
	Host string `json:"host"`
	Key  uint64 `json:"key"`
	Type string `json:"type"`
}

// NewPersistentReservationGuard builds an empty reservation registry.
func NewPersistentReservationGuard(cfg GuardConfig) *PersistentReservationGuard {
	if cfg.MaxRegistrantsPerLUN <= 0 {
		cfg.MaxRegistrantsPerLUN = DefaultMaxRegistrantsPerLUN
	}
	return &PersistentReservationGuard{
		cfg:  cfg,
		luns: make(map[string]*lunState),
	}
}

// Register adds a host key for one path of a logical unit.
func (g *PersistentReservationGuard) Register(lun, host string, key uint64, path string) (Registration, error) {
	if strings.TrimSpace(lun) == "" || strings.TrimSpace(host) == "" || strings.TrimSpace(path) == "" || key == 0 {
		return Registration{}, ErrInvalidRegistration
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.luns == nil {
		g.luns = make(map[string]*lunState)
	}
	st := g.luns[lun]
	if st == nil {
		st = newLUNState()
		g.luns[lun] = st
	}

	existing := st.registrations[key]
	if existing != nil && existing.host != host {
		return Registration{}, ErrKeyConflict
	}
	if existing == nil && !st.hasHost(host) && st.distinctHosts() >= g.registrantLimit() {
		return Registration{}, ErrRegistrantLimit
	}
	if existing == nil {
		existing = &registrationState{
			host:  host,
			key:   key,
			paths: make(map[string]struct{}),
		}
		st.registrations[key] = existing
	}
	existing.paths[path] = struct{}{}
	return Registration{LUN: lun, Host: host, Key: key, Path: path}, nil
}

// Unregister removes a host key from a logical unit.
func (g *PersistentReservationGuard) Unregister(lun, host string, key uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil {
		return ErrNotRegistered
	}
	reg := st.registrations[key]
	if reg == nil || reg.host != host {
		return ErrNotRegistered
	}
	if st.reservation != nil && st.reservation.host == host {
		return ErrReservationActive
	}
	delete(st.registrations, key)
	return nil
}

// Reserve establishes a persistent reservation for a registered host.
func (g *PersistentReservationGuard) Reserve(lun, host string, key uint64, resType string) (Reservation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil || !st.hasRegistration(host, key) {
		return Reservation{}, ErrNotRegistered
	}
	if !validReservationType(resType) {
		return Reservation{}, ErrInvalidReservationType
	}
	if st.reservation != nil {
		return Reservation{}, ErrReservationExists
	}
	if limit := g.cfg.MaxReservationRecords; limit > 0 && g.reservationCount() >= limit {
		return Reservation{}, ErrReservationLimit
	}

	st.generation++
	st.reservation = &reservationState{host: host, key: key, resType: resType}
	return Reservation{
		LUN:        lun,
		Type:       resType,
		Holder:     host,
		Key:        key,
		Generation: st.generation,
	}, nil
}

// Release drops the reservation of the holder and reports the new generation.
func (g *PersistentReservationGuard) Release(lun, host string, key uint64) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil || st.reservation == nil {
		return 0, ErrNoReservation
	}
	if st.reservation.host != host || st.reservation.key != key {
		return 0, ErrNotHolder
	}
	st.generation++
	st.reservation = nil
	return st.generation, nil
}

// Preempt takes the reservation away from the current holder.
func (g *PersistentReservationGuard) Preempt(lun, host string, key uint64) (PreemptResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil || !st.hasRegistration(host, key) {
		return PreemptResult{}, ErrNotRegistered
	}
	if st.reservation == nil {
		return PreemptResult{}, ErrNoReservation
	}
	if st.reservation.host == host {
		return PreemptResult{}, ErrAlreadyHolder
	}

	oldHolder := st.reservation.host
	resType := st.reservation.resType
	st.generation++
	st.removeHost(oldHolder)
	st.reservation = &reservationState{host: host, key: key, resType: resType}

	return PreemptResult{
		Generation: st.generation,
		Removed:    []string{oldHolder},
		Remaining:  st.registrantList(),
	}, nil
}

// CheckWrite decides whether a write may reach the logical unit.
func (g *PersistentReservationGuard) CheckWrite(lun, host string, key uint64, generation uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil {
		return ErrNoReservation
	}
	if generation != st.generation {
		return ErrStaleGeneration
	}
	if st.reservation == nil {
		return ErrNoReservation
	}
	if !st.hasRegistration(host, key) {
		return ErrNotRegistered
	}
	if st.reservation.host != host || st.reservation.key != key {
		return ErrNotHolder
	}
	return nil
}

// Registrants lists the distinct hosts registered on a logical unit.
func (g *PersistentReservationGuard) Registrants(lun string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil {
		return []string{}
	}
	return st.registrantList()
}

// Generation reports the current reservation generation of a logical unit.
func (g *PersistentReservationGuard) Generation(lun string) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil {
		return 0, ErrNoReservation
	}
	return st.generation, nil
}

// Holder reports the host currently holding the reservation.
func (g *PersistentReservationGuard) Holder(lun string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	st := g.luns[lun]
	if st == nil || st.reservation == nil {
		return "", ErrNoReservation
	}
	return st.reservation.host, nil
}

// CleanupHost removes every registration of a host across all logical units.
func (g *PersistentReservationGuard) CleanupHost(host string) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	affected := 0
	for _, st := range g.luns {
		changed := false
		if st.reservation != nil && st.reservation.host == host {
			st.generation++
			st.reservation = nil
			changed = true
		}
		for key, reg := range st.registrations {
			if reg.host == host {
				delete(st.registrations, key)
				changed = true
			}
		}
		if changed {
			affected++
		}
	}
	return affected
}

// Stats reports the registry counters.
func (g *PersistentReservationGuard) Stats() LUNStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	var stats LUNStats
	for _, st := range g.luns {
		if len(st.registrations) == 0 && st.reservation == nil {
			continue
		}
		stats.LUNs++
		stats.Registrants += st.distinctHosts()
		if st.reservation != nil {
			stats.Reserved++
		}
	}
	return stats
}

// Snapshot serialises the registrations, reservations and generations.
func (g *PersistentReservationGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	luns := make([]string, 0, len(g.luns))
	for lun := range g.luns {
		luns = append(luns, lun)
	}
	sort.Strings(luns)

	payload := snapshotPayload{Version: snapshotVersion, LUNs: make([]snapshotLUN, 0, len(luns))}
	for _, lun := range luns {
		st := g.luns[lun]
		entry := snapshotLUN{
			LUN:           lun,
			Generation:    st.generation,
			Registrations: make([]snapshotRegistration, 0, len(st.registrations)),
		}
		for _, reg := range st.registrations {
			paths := make([]string, 0, len(reg.paths))
			for path := range reg.paths {
				paths = append(paths, path)
			}
			sort.Strings(paths)
			entry.Registrations = append(entry.Registrations, snapshotRegistration{
				Host:  reg.host,
				Key:   reg.key,
				Paths: paths,
			})
		}
		sort.Slice(entry.Registrations, func(i, j int) bool {
			if entry.Registrations[i].Host == entry.Registrations[j].Host {
				return entry.Registrations[i].Key < entry.Registrations[j].Key
			}
			return entry.Registrations[i].Host < entry.Registrations[j].Host
		})
		if st.reservation != nil {
			entry.Reservation = &snapshotReservation{
				Host: st.reservation.host,
				Key:  st.reservation.key,
				Type: st.reservation.resType,
			}
		}
		payload.LUNs = append(payload.LUNs, entry)
	}
	return json.Marshal(payload)
}

// Restore replaces the registry from a snapshot payload.
func (g *PersistentReservationGuard) Restore(data []byte) error {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	restored, err := g.buildSnapshotState(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	for lun, current := range g.luns {
		next := restored[lun]
		if next == nil {
			if current.generation > 0 {
				return ErrBadSnapshot
			}
			continue
		}
		if next.generation < current.generation {
			return ErrBadSnapshot
		}
	}
	g.luns = restored
	return nil
}

func newLUNState() *lunState {
	return &lunState{registrations: make(map[uint64]*registrationState)}
}

func (g *PersistentReservationGuard) registrantLimit() int {
	if g.cfg.MaxRegistrantsPerLUN <= 0 {
		return DefaultMaxRegistrantsPerLUN
	}
	return g.cfg.MaxRegistrantsPerLUN
}

func (g *PersistentReservationGuard) reservationCount() int {
	count := 0
	for _, st := range g.luns {
		if st.reservation != nil {
			count++
		}
	}
	return count
}

func (st *lunState) hasRegistration(host string, key uint64) bool {
	reg := st.registrations[key]
	return reg != nil && reg.host == host
}

func (st *lunState) hasHost(host string) bool {
	for _, reg := range st.registrations {
		if reg.host == host {
			return true
		}
	}
	return false
}

func (st *lunState) distinctHosts() int {
	hosts := make(map[string]struct{})
	for _, reg := range st.registrations {
		hosts[reg.host] = struct{}{}
	}
	return len(hosts)
}

func (st *lunState) registrantList() []string {
	hosts := make([]string, 0, len(st.registrations))
	seen := make(map[string]struct{})
	for _, reg := range st.registrations {
		if _, ok := seen[reg.host]; ok {
			continue
		}
		seen[reg.host] = struct{}{}
		hosts = append(hosts, reg.host)
	}
	sort.Strings(hosts)
	return hosts
}

func (st *lunState) removeHost(host string) {
	for key, reg := range st.registrations {
		if reg.host == host {
			delete(st.registrations, key)
		}
	}
}

func validReservationType(resType string) bool {
	switch resType {
	case ReservationWriteExclusive, ReservationExclusiveAccess, ReservationWriteExclusiveRegistrantsOnly:
		return true
	default:
		return false
	}
}

func (g *PersistentReservationGuard) buildSnapshotState(payload snapshotPayload) (map[string]*lunState, error) {
	restored := make(map[string]*lunState, len(payload.LUNs))
	reservationCount := 0

	for _, entry := range payload.LUNs {
		if strings.TrimSpace(entry.LUN) == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored[entry.LUN]; exists {
			return nil, ErrBadSnapshot
		}

		st := newLUNState()
		st.generation = entry.Generation
		for _, snapshotReg := range entry.Registrations {
			if strings.TrimSpace(snapshotReg.Host) == "" || snapshotReg.Key == 0 || len(snapshotReg.Paths) == 0 {
				return nil, ErrBadSnapshot
			}
			reg := st.registrations[snapshotReg.Key]
			if reg != nil && reg.host != snapshotReg.Host {
				return nil, ErrBadSnapshot
			}
			if reg == nil {
				reg = &registrationState{
					host:  snapshotReg.Host,
					key:   snapshotReg.Key,
					paths: make(map[string]struct{}),
				}
				st.registrations[snapshotReg.Key] = reg
			}
			for _, path := range snapshotReg.Paths {
				if strings.TrimSpace(path) == "" {
					return nil, ErrBadSnapshot
				}
				reg.paths[path] = struct{}{}
			}
		}
		if st.distinctHosts() > g.registrantLimit() {
			return nil, ErrBadSnapshot
		}

		if entry.Reservation != nil {
			res := entry.Reservation
			if strings.TrimSpace(res.Host) == "" || res.Key == 0 || !validReservationType(res.Type) || entry.Generation == 0 {
				return nil, ErrBadSnapshot
			}
			reg := st.registrations[res.Key]
			if reg == nil || reg.host != res.Host {
				return nil, ErrBadSnapshot
			}
			st.reservation = &reservationState{host: res.Host, key: res.Key, resType: res.Type}
			reservationCount++
		}
		restored[entry.LUN] = st
	}

	if limit := g.cfg.MaxReservationRecords; limit > 0 && reservationCount > limit {
		return nil, ErrBadSnapshot
	}
	return restored, nil
}
