package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidStore   = errors.New("invalid store declaration")
	ErrDuplicateStore = errors.New("store already registered")
	ErrUnknownStore   = errors.New("store is not registered")
	ErrUnknownZone    = errors.New("unknown time zone")
	ErrZoneRule       = errors.New("time zone rule version must not regress")
	ErrInvalidDay     = errors.New("day must be formatted as 2006-01-02")
	ErrInvalidEvent   = errors.New("invalid event")
	ErrDuplicateEvent = errors.New("event already assigned")
	ErrUnknownEvent   = errors.New("event not found in day bucket")
	ErrBucketNotFound = errors.New("day bucket not found")
	ErrBucketClosed   = errors.New("day bucket is closed")
	ErrAlreadyClosed  = errors.New("day bucket already closed")
	ErrNotClosed      = errors.New("day bucket is still open")
	ErrAmendReason    = errors.New("amendment reason required")
	ErrDuplicateAmend = errors.New("event already amended")
	ErrBucketLimit    = errors.New("open day bucket limit reached")
	ErrPendingLimit   = errors.New("pending late event limit reached")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

const (
	// DefaultMaxOpenBuckets is the default number of simultaneously open day
	// buckets kept per store.
	DefaultMaxOpenBuckets = 8

	// DefaultMaxPendingLate is the default size of the late event waiting list
	// of one store.
	DefaultMaxPendingLate = 64

	snapshotVersion = 1
)

// LedgerConfig carries the per store resource limits. Zero values fall back to
// the package defaults.
type LedgerConfig struct {
	MaxOpenBucketsPerStore int
	MaxPendingLate         int
}

// LedgerLimits is the effective limit set of a ledger.
type LedgerLimits struct {
	MaxOpenBucketsPerStore int
	MaxPendingLate         int
}

// StoreSpec declares one store together with the time zone rule used to map
// instants onto local calendar days. An empty Zone leaves the store without a
// zone; such stores hold their events in the unassigned queue.
type StoreSpec struct {
	ID          string
	Zone        string
	RuleVersion int
}

// Event is one store transaction carrying an absolute instant.
type Event struct {
	ID         string
	Store      string
	OccurredAt time.Time
	Amount     int64
}

// BucketKey identifies one local calendar day of one store.
type BucketKey struct {
	Store string
	Day   string
}

// Bucket is the current view of a day bucket.
type Bucket struct {
	Key            BucketKey
	Zone           string
	RuleVersion    int
	Closed         bool
	EventCount     int
	AmendmentCount int
	Version        int64
}

// CloseResult reports the bucket state after a close attempt.
type CloseResult struct {
	Bucket     Bucket
	LateEvents int
}

// Amendment is one post close correction of a recorded event. Original keeps
// the amount captured when the event entered the bucket.
type Amendment struct {
	Store    string
	Day      string
	EventID  string
	Original int64
	Delta    int64
	Total    int64
	Reason   string
	Version  int64
	Sequence int64
}

// DayTotals is the aggregate view of one day bucket.
type DayTotals struct {
	Store          string
	Day            string
	Gross          int64
	Adjustment     int64
	Net            int64
	EventCount     int
	AmendmentCount int
	Closed         bool
}

type eventState struct {
	event Event
}

type bucketState struct {
	key         BucketKey
	zone        string
	ruleVersion int
	loc         *time.Location
	closed      bool

	events     []*eventState
	eventIndex map[string]*eventState
	amendments []Amendment
	amended    map[string]bool

	gross      int64
	adjustment int64
	version    int64
	sequence   int64
}

type storeState struct {
	spec        StoreSpec
	loc         *time.Location
	buckets     map[string]*bucketState
	pendingLate []Event
}

// LocalDayBucketLedger groups store transactions into local calendar day
// buckets, closes days and accepts append only corrections afterwards.
type LocalDayBucketLedger struct {
	mu         sync.RWMutex
	cfg        LedgerConfig
	now        time.Time
	stores     map[string]*storeState
	eventIDs   map[string]struct{}
	unassigned []Event
}

// NewLocalDayBucketLedger builds an empty ledger with the given limits.
func NewLocalDayBucketLedger(cfg LedgerConfig) *LocalDayBucketLedger {
	return &LocalDayBucketLedger{
		cfg:      normalizeConfig(cfg),
		stores:   make(map[string]*storeState),
		eventIDs: make(map[string]struct{}),
	}
}

func normalizeConfig(cfg LedgerConfig) LedgerConfig {
	if cfg.MaxOpenBucketsPerStore <= 0 {
		cfg.MaxOpenBucketsPerStore = DefaultMaxOpenBuckets
	}
	if cfg.MaxPendingLate <= 0 {
		cfg.MaxPendingLate = DefaultMaxPendingLate
	}
	return cfg
}

func validDay(day string) bool {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return false
	}
	return t.Format("2006-01-02") == day
}

func (b *bucketState) view() Bucket {
	return Bucket{
		Key:            b.key,
		Zone:           b.zone,
		RuleVersion:    b.ruleVersion,
		Closed:         b.closed,
		EventCount:     len(b.events),
		AmendmentCount: len(b.amendments),
		Version:        b.version,
	}
}

func (b *bucketState) addEvent(ev Event) {
	b.events = append(b.events, &eventState{event: ev})
	b.eventIndex[ev.ID] = b.events[len(b.events)-1]
	b.gross += ev.Amount
	b.version++
}

func (l *LocalDayBucketLedger) openBucketCount(s *storeState) int {
	count := 0
	for _, b := range s.buckets {
		if !b.closed {
			count++
		}
	}
	return count
}

func (l *LocalDayBucketLedger) registerEventIDLocked(id string) bool {
	if _, ok := l.eventIDs[id]; ok {
		return false
	}
	l.eventIDs[id] = struct{}{}
	return true
}

// Limits returns the effective resource limits.
func (l *LocalDayBucketLedger) Limits() LedgerLimits {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return LedgerLimits{
		MaxOpenBucketsPerStore: l.cfg.MaxOpenBucketsPerStore,
		MaxPendingLate:         l.cfg.MaxPendingLate,
	}
}

// SetNow injects the clock used for bucket opening and close ordering.
func (l *LocalDayBucketLedger) SetNow(now time.Time) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

// RegisterStore registers a store and the zone rule version it starts with.
func (l *LocalDayBucketLedger) RegisterStore(spec StoreSpec) error {
	if strings.TrimSpace(spec.ID) == "" {
		return ErrInvalidStore
	}

	zone := strings.TrimSpace(spec.Zone)
	spec.Zone = zone
	var loc *time.Location
	var err error
	if zone != "" {
		loc, err = time.LoadLocation(zone)
		if err != nil {
			return ErrUnknownZone
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.stores[spec.ID]; exists {
		return ErrDuplicateStore
	}
	l.stores[spec.ID] = &storeState{
		spec:    spec,
		loc:     loc,
		buckets: make(map[string]*bucketState),
	}
	return nil
}

// UpdateZoneRule installs a newer zone rule for a store. Buckets that are
// already closed keep the rule version they were opened with.
func (l *LocalDayBucketLedger) UpdateZoneRule(store, zone string, ruleVersion int) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	s, ok := l.stores[store]
	if !ok {
		return ErrUnknownStore
	}
	if ruleVersion < s.spec.RuleVersion {
		return ErrZoneRule
	}

	var loc *time.Location
	zone = strings.TrimSpace(zone)
	if zone != "" {
		var err error
		loc, err = time.LoadLocation(zone)
		if err != nil {
			return ErrUnknownZone
		}
	}

	// Existing buckets retain the location captured when they were opened.
	// Only buckets opened after this update see the new rule.
	s.spec.Zone = zone
	s.spec.RuleVersion = ruleVersion
	s.loc = loc
	return nil
}

// Assign places one event into the local calendar day bucket of its store.
func (l *LocalDayBucketLedger) Assign(ev Event) (BucketKey, error) {
	if strings.TrimSpace(ev.ID) == "" || strings.TrimSpace(ev.Store) == "" || ev.OccurredAt.IsZero() {
		return BucketKey{}, ErrInvalidEvent
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	s, ok := l.stores[ev.Store]
	if !ok {
		return BucketKey{}, ErrUnknownStore
	}
	if _, exists := l.eventIDs[ev.ID]; exists {
		return BucketKey{}, ErrDuplicateEvent
	}

	if s.loc == nil {
		l.unassigned = append(l.unassigned, ev)
		l.eventIDs[ev.ID] = struct{}{}
		return BucketKey{Store: ev.Store}, nil
	}

	day := ev.OccurredAt.In(s.loc).Format("2006-01-02")
	key := BucketKey{Store: ev.Store, Day: day}

	if b, exists := s.buckets[day]; exists {
		if b.closed {
			if len(s.pendingLate) >= l.cfg.MaxPendingLate {
				return key, ErrPendingLimit
			}
			s.pendingLate = append(s.pendingLate, ev)
			l.eventIDs[ev.ID] = struct{}{}
			return key, ErrBucketClosed
		}
		b.addEvent(ev)
		l.eventIDs[ev.ID] = struct{}{}
		return key, nil
	}

	if l.openBucketCount(s) >= l.cfg.MaxOpenBucketsPerStore {
		return key, ErrBucketLimit
	}

	b := &bucketState{
		key:         key,
		zone:        s.spec.Zone,
		ruleVersion: s.spec.RuleVersion,
		loc:         s.loc,
		eventIndex:  make(map[string]*eventState),
		amended:     make(map[string]bool),
	}
	b.addEvent(ev)
	s.buckets[day] = b
	l.eventIDs[ev.ID] = struct{}{}
	return key, nil
}

// BucketOf returns the current state of one day bucket.
func (l *LocalDayBucketLedger) BucketOf(store, day string) (Bucket, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	s, ok := l.stores[store]
	if !ok {
		return Bucket{}, ErrUnknownStore
	}
	if !validDay(day) {
		return Bucket{}, ErrInvalidDay
	}
	b, ok := s.buckets[day]
	if !ok {
		return Bucket{}, ErrBucketNotFound
	}
	return b.view(), nil
}

// OpenBuckets lists the buckets of a store that are still open, ordered by
// day.
func (l *LocalDayBucketLedger) OpenBuckets(store string) ([]Bucket, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	s, ok := l.stores[store]
	if !ok {
		return nil, ErrUnknownStore
	}
	out := make([]Bucket, 0)
	for _, b := range s.buckets {
		if !b.closed {
			out = append(out, b.view())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key.Day < out[j].Key.Day })
	return out, nil
}

// CloseDay closes one local calendar day of a store.
func (l *LocalDayBucketLedger) CloseDay(store, day string) (CloseResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	s, ok := l.stores[store]
	if !ok {
		return CloseResult{}, ErrUnknownStore
	}
	if !validDay(day) {
		return CloseResult{}, ErrInvalidDay
	}
	b, ok := s.buckets[day]
	if !ok {
		return CloseResult{}, ErrBucketNotFound
	}
	if b.closed {
		return CloseResult{}, ErrAlreadyClosed
	}
	b.closed = true
	b.version++
	return CloseResult{Bucket: b.view(), LateEvents: len(s.pendingLate)}, nil
}

// Amend appends one correction to a closed bucket.
func (l *LocalDayBucketLedger) Amend(store, day, eventID string, delta int64, reason string) (Amendment, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	s, ok := l.stores[store]
	if !ok {
		return Amendment{}, ErrUnknownStore
	}
	if !validDay(day) {
		return Amendment{}, ErrInvalidDay
	}
	b, ok := s.buckets[day]
	if !ok {
		return Amendment{}, ErrBucketNotFound
	}
	if !b.closed {
		return Amendment{}, ErrNotClosed
	}
	if strings.TrimSpace(reason) == "" {
		return Amendment{}, ErrAmendReason
	}
	es, ok := b.eventIndex[eventID]
	if !ok {
		return Amendment{}, ErrUnknownEvent
	}
	if b.amended[eventID] {
		return Amendment{}, ErrDuplicateAmend
	}

	original := es.event.Amount
	b.version++
	b.sequence++
	amend := Amendment{
		Store:    store,
		Day:      day,
		EventID:  eventID,
		Original: original,
		Delta:    delta,
		Total:    original + delta,
		Reason:   reason,
		Version:  b.version,
		Sequence: b.sequence,
	}
	b.amendments = append(b.amendments, amend)
	b.amended[eventID] = true
	b.adjustment += delta
	return amend, nil
}

// Totals returns the gross amount, the accumulated correction and the net
// amount of one day bucket.
func (l *LocalDayBucketLedger) Totals(store, day string) (DayTotals, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	s, ok := l.stores[store]
	if !ok {
		return DayTotals{}, ErrUnknownStore
	}
	if !validDay(day) {
		return DayTotals{}, ErrInvalidDay
	}
	b, ok := s.buckets[day]
	if !ok {
		return DayTotals{}, ErrBucketNotFound
	}
	return DayTotals{
		Store:          store,
		Day:            day,
		Gross:          b.gross,
		Adjustment:     b.adjustment,
		Net:            b.gross + b.adjustment,
		EventCount:     len(b.events),
		AmendmentCount: len(b.amendments),
		Closed:         b.closed,
	}, nil
}

// PendingLate lists the events of a store that arrived after their day was
// closed, in arrival order.
func (l *LocalDayBucketLedger) PendingLate(store string) ([]Event, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	s, ok := l.stores[store]
	if !ok {
		return nil, ErrUnknownStore
	}
	out := make([]Event, len(s.pendingLate))
	copy(out, s.pendingLate)
	return out, nil
}

// PendingUnassigned lists the events whose store has no time zone rule yet.
func (l *LocalDayBucketLedger) PendingUnassigned() []Event {
	l.mu.RLock()
	defer l.mu.RUnlock()

	out := make([]Event, len(l.unassigned))
	copy(out, l.unassigned)
	return out
}

type snapshotPayload struct {
	Version                int             `json:"version"`
	MaxOpenBucketsPerStore int             `json:"maxOpenBucketsPerStore"`
	MaxPendingLate         int             `json:"maxPendingLate"`
	Stores                 []storeSnapshot `json:"stores"`
	Unassigned             []Event         `json:"unassigned,omitempty"`
}

type storeSnapshot struct {
	ID          string           `json:"id"`
	Zone        string           `json:"zone"`
	RuleVersion int              `json:"ruleVersion"`
	Buckets     []bucketSnapshot `json:"buckets,omitempty"`
	PendingLate []Event          `json:"pendingLate,omitempty"`
}

type bucketSnapshot struct {
	Store       string      `json:"store"`
	Day         string      `json:"day"`
	Zone        string      `json:"zone"`
	RuleVersion int         `json:"ruleVersion"`
	Closed      bool        `json:"closed"`
	Version     int64       `json:"version"`
	Events      []Event     `json:"events,omitempty"`
	Amendments  []Amendment `json:"amendments,omitempty"`
}

// Snapshot serialises stores, buckets, amendments and waiting queues.
func (l *LocalDayBucketLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	payload := snapshotPayload{
		Version:                snapshotVersion,
		MaxOpenBucketsPerStore: l.cfg.MaxOpenBucketsPerStore,
		MaxPendingLate:         l.cfg.MaxPendingLate,
		Unassigned:             append([]Event(nil), l.unassigned...),
	}

	storeIDs := make([]string, 0, len(l.stores))
	for id := range l.stores {
		storeIDs = append(storeIDs, id)
	}
	sort.Strings(storeIDs)

	for _, id := range storeIDs {
		s := l.stores[id]
		ss := storeSnapshot{
			ID:          s.spec.ID,
			Zone:        s.spec.Zone,
			RuleVersion: s.spec.RuleVersion,
			PendingLate: append([]Event(nil), s.pendingLate...),
		}

		days := make([]string, 0, len(s.buckets))
		for day := range s.buckets {
			days = append(days, day)
		}
		sort.Strings(days)
		for _, day := range days {
			b := s.buckets[day]
			bs := bucketSnapshot{
				Store:       b.key.Store,
				Day:         b.key.Day,
				Zone:        b.zone,
				RuleVersion: b.ruleVersion,
				Closed:      b.closed,
				Version:     b.version,
			}
			for _, es := range b.events {
				bs.Events = append(bs.Events, es.event)
			}
			bs.Amendments = append(bs.Amendments, b.amendments...)
			ss.Buckets = append(ss.Buckets, bs)
		}
		payload.Stores = append(payload.Stores, ss)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the ledger from a snapshot payload.
func (l *LocalDayBucketLedger) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	stores := make(map[string]*storeState, len(payload.Stores))
	eventIDs := make(map[string]struct{})
	unassigned := append([]Event(nil), payload.Unassigned...)
	for _, ev := range unassigned {
		if strings.TrimSpace(ev.ID) == "" || strings.TrimSpace(ev.Store) == "" || ev.OccurredAt.IsZero() {
			return ErrBadSnapshot
		}
		if _, dup := eventIDs[ev.ID]; dup {
			return ErrBadSnapshot
		}
		eventIDs[ev.ID] = struct{}{}
	}

	for _, ss := range payload.Stores {
		if strings.TrimSpace(ss.ID) == "" {
			return ErrBadSnapshot
		}
		if _, dup := stores[ss.ID]; dup {
			return ErrBadSnapshot
		}

		var loc *time.Location
		zone := strings.TrimSpace(ss.Zone)
		if zone != "" {
			var err error
			loc, err = time.LoadLocation(zone)
			if err != nil {
				return ErrBadSnapshot
			}
		}

		st := &storeState{
			spec: StoreSpec{
				ID:          ss.ID,
				Zone:        zone,
				RuleVersion: ss.RuleVersion,
			},
			loc:     loc,
			buckets: make(map[string]*bucketState),
		}

		for _, ev := range ss.PendingLate {
			if strings.TrimSpace(ev.ID) == "" || strings.TrimSpace(ev.Store) == "" || ev.OccurredAt.IsZero() {
				return ErrBadSnapshot
			}
			if _, dup := eventIDs[ev.ID]; dup {
				return ErrBadSnapshot
			}
			eventIDs[ev.ID] = struct{}{}
			st.pendingLate = append(st.pendingLate, ev)
		}

		for _, bs := range ss.Buckets {
			if !validDay(bs.Day) {
				return ErrBadSnapshot
			}
			if _, dup := st.buckets[bs.Day]; dup {
				return ErrBadSnapshot
			}
			bucketZone := strings.TrimSpace(bs.Zone)
			var bucketLoc *time.Location
			if bucketZone != "" {
				var err error
				bucketLoc, err = time.LoadLocation(bucketZone)
				if err != nil {
					return ErrBadSnapshot
				}
			}
			b := &bucketState{
				key:         BucketKey{Store: ss.ID, Day: bs.Day},
				zone:        bucketZone,
				ruleVersion: bs.RuleVersion,
				loc:         bucketLoc,
				closed:      bs.Closed,
				eventIndex:  make(map[string]*eventState),
				amended:     make(map[string]bool),
				version:     bs.Version,
			}
			if b.version < 0 {
				return ErrBadSnapshot
			}
			for _, ev := range bs.Events {
				if strings.TrimSpace(ev.ID) == "" || strings.TrimSpace(ev.Store) == "" || ev.OccurredAt.IsZero() {
					return ErrBadSnapshot
				}
				if _, dup := eventIDs[ev.ID]; dup {
					return ErrBadSnapshot
				}
				if _, dup := b.eventIndex[ev.ID]; dup {
					return ErrBadSnapshot
				}
				eventIDs[ev.ID] = struct{}{}
				es := &eventState{event: ev}
				b.events = append(b.events, es)
				b.eventIndex[ev.ID] = es
				b.gross += ev.Amount
			}
			for _, am := range bs.Amendments {
				es, ok := b.eventIndex[am.EventID]
				if !ok {
					return ErrBadSnapshot
				}
				if b.amended[am.EventID] {
					return ErrBadSnapshot
				}
				if am.Original != es.event.Amount {
					return ErrBadSnapshot
				}
				b.amended[am.EventID] = true
				b.amendments = append(b.amendments, am)
				b.adjustment += am.Delta
				if am.Sequence > b.sequence {
					b.sequence = am.Sequence
				}
			}
			st.buckets[bs.Day] = b
		}
		stores[ss.ID] = st
	}

	cfg := normalizeConfig(LedgerConfig{
		MaxOpenBucketsPerStore: payload.MaxOpenBucketsPerStore,
		MaxPendingLate:         payload.MaxPendingLate,
	})

	l.mu.Lock()
	l.cfg = cfg
	l.stores = stores
	l.eventIDs = eventIDs
	l.unassigned = unassigned
	l.mu.Unlock()
	return nil
}
