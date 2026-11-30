package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

var (
	ErrInvalidEntry    = errors.New("invalid boot entry")
	ErrDuplicateEntry  = errors.New("boot entry already exists")
	ErrEntryLimit      = errors.New("boot entry limit reached")
	ErrUnknownEntry    = errors.New("unknown boot entry")
	ErrInvalidOrder    = errors.New("invalid boot order")
	ErrDepthExceeded   = errors.New("fallback depth exceeded")
	ErrStaleAttempt    = errors.New("boot attempt token is stale")
	ErrAttemptActive   = errors.New("another boot attempt is in progress")
	ErrMaintenanceMode = errors.New("system is in maintenance boot")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// FallbackOptions carries the hard limits of the fallback chain.
type FallbackOptions struct {
	MaxEntries       int
	MaxAttempts      int
	MaxFallbackDepth int
}

// BootEntry describes one bootable configuration.
type BootEntry struct {
	ID          string
	Label       string
	MaxAttempts int
	OneTime     bool
}

// BootAttempt is the token of one boot in progress.
type BootAttempt struct {
	Token      string
	EntryID    string
	Generation uint64
}

// BootOutcome reports what happened to one boot attempt.
type BootOutcome struct {
	EntryID     string
	Success     bool
	Attempts    int
	LastGood    string
	Maintenance bool
}

// entryState is the per-entry bookkeeping kept behind the mutex.
type entryState struct {
	Entry    BootEntry
	Attempts int
	Consumed bool
}

// activeAttempt is the single boot attempt that has not been reported yet.
type activeAttempt struct {
	Token      string
	EntryID    string
	Generation uint64
}

type snapshotEntry struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	MaxAttempts int    `json:"max_attempts"`
	OneTime     bool   `json:"one_time"`
	Attempts    int    `json:"attempts"`
	Consumed    bool   `json:"consumed"`
}

type snapshotPayload struct {
	Order        []snapshotEntry `json:"order"`
	Registration []string        `json:"registration"`
	Cursor       int             `json:"cursor"`
	Generation   uint64          `json:"generation"`
	LastGood     string          `json:"last_good"`
	HasGood      bool            `json:"has_good"`
	Active       *activeAttempt  `json:"active,omitempty"`
}

// BootEntryFallback walks an ordered boot chain, counting attempts and keeping
// the last known good configuration.
type BootEntryFallback struct {
	mu           sync.Mutex
	opts         FallbackOptions
	entries      map[string]*entryState
	order        []string
	registration []string
	cursor       int
	generation   uint64
	lastGood     string
	hasGood      bool
	active       *activeAttempt
}

// NewBootEntryFallback builds an empty fallback chain with the given limits.
func NewBootEntryFallback(opts FallbackOptions) *BootEntryFallback {
	return &BootEntryFallback{
		opts:    opts,
		entries: make(map[string]*entryState),
	}
}

// AddEntry registers one boot entry at the end of the order.
func (b *BootEntryFallback) AddEntry(entry BootEntry) error {
	if strings.TrimSpace(entry.ID) == "" || strings.TrimSpace(entry.Label) == "" || entry.MaxAttempts < 0 {
		return ErrInvalidEntry
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.entries[entry.ID]; exists {
		return ErrDuplicateEntry
	}
	if b.opts.MaxEntries > 0 && len(b.entries) >= b.opts.MaxEntries {
		return ErrEntryLimit
	}

	maxAttempts := entry.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = b.opts.MaxAttempts
	}
	if b.opts.MaxAttempts > 0 && maxAttempts > b.opts.MaxAttempts {
		maxAttempts = b.opts.MaxAttempts
	}

	stored := entry
	stored.MaxAttempts = maxAttempts
	b.entries[entry.ID] = &entryState{Entry: stored}
	b.order = append(b.order, entry.ID)
	b.registration = append(b.registration, entry.ID)
	return nil
}

// RemoveEntry drops one entry from the chain.
func (b *BootEntryFallback) RemoveEntry(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.entries[id]; !exists {
		return ErrUnknownEntry
	}

	delete(b.entries, id)
	b.order = removeID(b.order, id)
	b.registration = removeID(b.registration, id)

	if b.hasGood && b.lastGood == id {
		b.hasGood = false
		b.lastGood = ""
		b.cursor = 0
	}
	if b.cursor >= len(b.order) {
		b.cursor = 0
	}
	if b.active != nil && b.active.EntryID == id {
		b.active = nil
	}
	return nil
}

// SetOrder replaces the fallback order with a permutation of every entry.
func (b *BootEntryFallback) SetOrder(ids []string) error {
	if len(ids) == 0 {
		return ErrInvalidOrder
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			return ErrInvalidOrder
		}
		if _, dup := seen[id]; dup {
			return ErrInvalidOrder
		}
		seen[id] = struct{}{}
		if _, exists := b.entries[id]; !exists {
			return ErrUnknownEntry
		}
	}
	if b.opts.MaxFallbackDepth > 0 && len(ids) > b.opts.MaxFallbackDepth {
		return ErrDepthExceeded
	}

	b.order = append([]string(nil), ids...)
	b.cursor = 0
	return nil
}

// SetOneTime marks one entry as usable only once.
func (b *BootEntryFallback) SetOneTime(id string, oneTime bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	state, exists := b.entries[id]
	if !exists {
		return ErrUnknownEntry
	}
	state.Entry.OneTime = oneTime
	if !oneTime {
		state.Consumed = false
	}
	return nil
}

// BeginBoot selects the next eligible entry and returns its attempt token.
func (b *BootEntryFallback) BeginBoot() (BootAttempt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.active != nil {
		return BootAttempt{}, ErrAttemptActive
	}

	idx := b.scanEligible(b.cursor)
	if idx < 0 {
		return BootAttempt{}, ErrMaintenanceMode
	}

	state := b.entries[b.order[idx]]
	state.Attempts++
	if state.Entry.OneTime {
		state.Consumed = true
	}
	b.generation++
	b.cursor = idx

	token, err := newToken()
	if err != nil {
		return BootAttempt{}, err
	}
	b.active = &activeAttempt{
		Token:      token,
		EntryID:    state.Entry.ID,
		Generation: b.generation,
	}
	return BootAttempt{
		Token:      token,
		EntryID:    state.Entry.ID,
		Generation: b.generation,
	}, nil
}

// ReportResult records the result of one boot attempt.
func (b *BootEntryFallback) ReportResult(token string, success bool) (BootOutcome, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.active == nil || b.active.Token != token {
		return BootOutcome{}, ErrStaleAttempt
	}

	active := b.active
	b.active = nil

	state, exists := b.entries[active.EntryID]
	if !exists {
		return BootOutcome{}, ErrStaleAttempt
	}

	outcome := BootOutcome{
		EntryID:  active.EntryID,
		Success:  success,
		Attempts: state.Attempts,
	}

	if success {
		b.hasGood = true
		b.lastGood = active.EntryID
		outcome.LastGood = b.lastGood
		b.cursor = 0
	} else {
		outcome.LastGood = b.lastGood
		if b.cursor+1 < len(b.order) {
			b.cursor++
		} else {
			b.cursor = 0
		}
	}

	outcome.Maintenance = b.inMaintenanceLocked()
	return outcome, nil
}

// MarkGood marks an existing entry as the last known good configuration.
func (b *BootEntryFallback) MarkGood(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.entries[id]; !exists {
		return ErrUnknownEntry
	}
	b.hasGood = true
	b.lastGood = id
	return nil
}

// LastGood returns the last known good entry identifier.
func (b *BootEntryFallback) LastGood() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.hasGood {
		return "", false
	}
	return b.lastGood, true
}

// MaintenanceMode reports whether every entry has been exhausted.
func (b *BootEntryFallback) MaintenanceMode() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.inMaintenanceLocked()
}

// Entries lists the registered entries in their current order.
func (b *BootEntryFallback) Entries() []BootEntry {
	b.mu.Lock()
	defer b.mu.Unlock()

	result := make([]BootEntry, 0, len(b.entries))
	seen := make(map[string]struct{}, len(b.entries))
	for _, id := range b.order {
		if state, exists := b.entries[id]; exists {
			result = append(result, state.Entry)
			seen[id] = struct{}{}
		}
	}
	for _, id := range b.registration {
		if _, ordered := seen[id]; ordered {
			continue
		}
		if state, exists := b.entries[id]; exists {
			result = append(result, state.Entry)
		}
	}
	return result
}

// Snapshot serialises the chain, its counters and the last known good entry.
func (b *BootEntryFallback) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	payload := snapshotPayload{
		Order:        make([]snapshotEntry, 0, len(b.order)),
		Registration: append([]string(nil), b.registration...),
		Cursor:       b.cursor,
		Generation:   b.generation,
		LastGood:     b.lastGood,
		HasGood:      b.hasGood,
	}
	for _, id := range b.order {
		state, exists := b.entries[id]
		if !exists {
			continue
		}
		payload.Order = append(payload.Order, snapshotEntry{
			ID:          state.Entry.ID,
			Label:       state.Entry.Label,
			MaxAttempts: state.Entry.MaxAttempts,
			OneTime:     state.Entry.OneTime,
			Attempts:    state.Attempts,
			Consumed:    state.Consumed,
		})
	}
	if b.active != nil {
		activeCopy := *b.active
		payload.Active = &activeCopy
	}

	data, err := json.Marshal(&payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the chain state from a snapshot payload.
func (b *BootEntryFallback) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if len(payload.Order) == 0 {
		return ErrBadSnapshot
	}

	entries := make(map[string]*entryState, len(payload.Order))
	order := make([]string, 0, len(payload.Order))
	seen := make(map[string]struct{}, len(payload.Order))
	for _, snap := range payload.Order {
		if strings.TrimSpace(snap.ID) == "" || strings.TrimSpace(snap.Label) == "" || snap.MaxAttempts < 0 || snap.Attempts < 0 || snap.Attempts > snap.MaxAttempts {
			return ErrBadSnapshot
		}
		if _, dup := seen[snap.ID]; dup {
			return ErrBadSnapshot
		}
		seen[snap.ID] = struct{}{}
		entry := BootEntry{
			ID:          snap.ID,
			Label:       snap.Label,
			MaxAttempts: snap.MaxAttempts,
			OneTime:     snap.OneTime,
		}
		entries[snap.ID] = &entryState{
			Entry:    entry,
			Attempts: snap.Attempts,
			Consumed: snap.Consumed,
		}
		order = append(order, snap.ID)
	}

	registration := make([]string, 0, len(payload.Registration))
	regSeen := make(map[string]struct{}, len(payload.Registration))
	for _, id := range payload.Registration {
		if _, exists := entries[id]; !exists {
			return ErrBadSnapshot
		}
		if _, dup := regSeen[id]; dup {
			return ErrBadSnapshot
		}
		regSeen[id] = struct{}{}
		registration = append(registration, id)
	}
	if len(registration) != len(entries) {
		return ErrBadSnapshot
	}

	if payload.Cursor < 0 || payload.Cursor >= len(order) {
		return ErrBadSnapshot
	}
	if payload.HasGood {
		if _, exists := entries[payload.LastGood]; !exists {
			return ErrBadSnapshot
		}
	}
	if payload.Active != nil {
		state, exists := entries[payload.Active.EntryID]
		if !exists || payload.Active.Token == "" || payload.Active.Generation == 0 {
			return ErrBadSnapshot
		}
		if state.Attempts == 0 {
			return ErrBadSnapshot
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.entries = entries
	b.order = order
	b.registration = registration
	b.cursor = payload.Cursor
	b.generation = payload.Generation
	b.lastGood = payload.LastGood
	b.hasGood = payload.HasGood
	b.active = payload.Active
	return nil
}

// scanEligible returns the index of the next bootable entry starting at start,
// wrapping around once. It returns -1 when every entry is unavailable.
func (b *BootEntryFallback) scanEligible(start int) int {
	if len(b.order) == 0 {
		return -1
	}
	for step := 0; step < len(b.order); step++ {
		idx := (start + step) % len(b.order)
		state := b.entries[b.order[idx]]
		if state == nil {
			continue
		}
		if state.Consumed {
			continue
		}
		if state.Entry.MaxAttempts > 0 && state.Attempts >= state.Entry.MaxAttempts {
			continue
		}
		return idx
	}
	return -1
}

func (b *BootEntryFallback) inMaintenanceLocked() bool {
	for _, state := range b.entries {
		if state.Consumed {
			continue
		}
		if state.Entry.MaxAttempts == 0 || state.Attempts < state.Entry.MaxAttempts {
			return false
		}
	}
	return true
}

func removeID(ids []string, target string) []string {
	next := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != target {
			next = append(next, id)
		}
	}
	return next
}

func newToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
