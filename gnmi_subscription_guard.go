package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidSubscriber    = errors.New("invalid subscriber")
	ErrInvalidPath          = errors.New("invalid path")
	ErrUnauthorizedPath     = errors.New("path outside the authorized subtree")
	ErrSubscriptionLimit    = errors.New("subscription limit reached")
	ErrPathLimit            = errors.New("path entry limit reached")
	ErrSubscriptionNotFound = errors.New("subscription not found")
	ErrInvalidRequest       = errors.New("invalid subscription request")
	ErrNotSynced            = errors.New("subscription not synchronized")
	ErrSequenceGap          = errors.New("update sequence gap")
	ErrSequenceConflict     = errors.New("update sequence already applied")
	ErrStaleUpdate          = errors.New("update belongs to a reclaimed subscription")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Default limits applied when the corresponding field is left at zero.
const (
	DefaultMaxSubscriptions = 8
	DefaultMaxPaths         = 32
)

// Subscription lifecycle phases.
const (
	SubRequested  = "requested"
	SubAuthorized = "authorized"
	SubSyncing    = "syncing"
	SubActive     = "active"
	SubCancelled  = "cancelled"
)

const (
	snapshotFormat  = "gsb.gnmi-subscription-guard"
	snapshotVersion = 1
)

// Limits carries the hard capacity of one subscription guard.
type Limits struct {
	MaxSubscriptions int
	MaxPaths         int
}

// SubscribeRequest is one subscription proposal.
type SubscribeRequest struct {
	Subscriber string
	RequestID  string
	Paths      []string
	Mode       string
}

// SubscriptionInfo is a read-only view of one subscription.
type SubscriptionInfo struct {
	ID         string
	Subscriber string
	RequestID  string
	Paths      []string
	State      string
	Generation int
	LastSeq    uint64
	Synced     bool
	Pending    int
}

// Update is one streamed path update.
type Update struct {
	SubscriptionID string
	Seq            uint64
	Path           string
	Value          string
}

// PushOutcome reports how one update was handled.
type PushOutcome struct {
	Accepted bool
	LastSeq  uint64
	Pending  int
}

// SyncOutcome reports the result of a synchronization confirmation.
type SyncOutcome struct {
	Delivered int
	Dropped   int
}

// CancelOutcome reports the effect of one cancellation.
type CancelOutcome struct {
	SubscriptionID string
	Generation     int
	Reclaimed      bool
}

// SubscriptionStats reports the aggregate subscription counters.
type SubscriptionStats struct {
	Subscriptions int
	Active        int
	Syncing       int
	Cancelled     int
	Subscribers   int
	Pushed        int
	Rejected      int
}

type grantEntry struct {
	path     string
	segments []string
}

type subscription struct {
	id         string
	subscriber string
	requestID  string
	paths      []string
	patterns   [][]string
	state      string
	generation int
	lastSeq    uint64
	synced     bool

	pending        []Update
	pendingLastSeq uint64
	pendingDropped int
}

// GnmiSubscriptionGuard keeps the authorized subtrees and streamed subscriptions.
type GnmiSubscriptionGuard struct {
	mu sync.RWMutex

	limits Limits
	grants map[string]map[string]grantEntry
	subs   map[string]*subscription

	// Retired IDs remain known after cancellation/reconnect. A late update for
	// one of them is stale rather than a request for an unrelated subscription.
	retired        map[string]int
	nextGeneration int
	cancelled      int
	pushed         int
	rejected       int
}

// NewGnmiSubscriptionGuard builds an empty guard with the given limits.
func NewGnmiSubscriptionGuard(limits Limits) *GnmiSubscriptionGuard {
	if limits.MaxSubscriptions < 0 {
		limits.MaxSubscriptions = 0
	}
	if limits.MaxPaths < 0 {
		limits.MaxPaths = 0
	}
	return &GnmiSubscriptionGuard{
		limits:  limits,
		grants:  make(map[string]map[string]grantEntry),
		subs:    make(map[string]*subscription),
		retired: make(map[string]int),
	}
}

// GrantSubtree authorizes one path subtree for a subscriber.
func (g *GnmiSubscriptionGuard) GrantSubtree(subscriber, subtree string) error {
	subscriber = normalizeSubscriber(subscriber)
	if subscriber == "" {
		return ErrInvalidSubscriber
	}

	segments, canonical, ok := parsePath(subtree)
	if !ok {
		return ErrInvalidPath
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureMapsLocked()
	granted := g.grants[subscriber]
	if granted == nil {
		granted = make(map[string]grantEntry)
		g.grants[subscriber] = granted
	}
	granted[canonical] = grantEntry{path: canonical, segments: segments}
	return nil
}

// Authorized reports whether a path stays inside the granted subtrees.
func (g *GnmiSubscriptionGuard) Authorized(subscriber, path string) bool {
	subscriber = normalizeSubscriber(subscriber)
	if subscriber == "" {
		return false
	}
	segments, _, ok := parsePath(path)
	if !ok {
		return false
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.authorizedSegmentsLocked(subscriber, segments)
}

// Subscribe validates the paths and opens one subscription.
func (g *GnmiSubscriptionGuard) Subscribe(req SubscribeRequest) (SubscriptionInfo, error) {
	subscriber := normalizeSubscriber(req.Subscriber)
	if subscriber == "" {
		return SubscriptionInfo{}, ErrInvalidSubscriber
	}
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		return SubscriptionInfo{}, ErrInvalidRequest
	}
	if len(req.Paths) == 0 {
		return SubscriptionInfo{}, ErrInvalidPath
	}

	paths := make([]string, len(req.Paths))
	patterns := make([][]string, len(req.Paths))
	for i, raw := range req.Paths {
		segments, canonical, ok := parsePath(raw)
		if !ok {
			return SubscriptionInfo{}, ErrInvalidPath
		}
		paths[i] = canonical
		patterns[i] = segments
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureMapsLocked()

	if len(paths) > g.maxPathsLocked() {
		return SubscriptionInfo{}, ErrPathLimit
	}
	for _, segments := range patterns {
		if !g.authorizedSegmentsLocked(subscriber, segments) {
			return SubscriptionInfo{}, ErrUnauthorizedPath
		}
	}

	// Idempotency is checked before capacity so a retried request still receives
	// its existing subscription even when the subscriber is already at its cap.
	subscriberCount := 0
	for _, sub := range g.subs {
		if sub.subscriber != subscriber {
			continue
		}
		subscriberCount++
		if sub.requestID == requestID && samePathSet(sub.paths, paths) {
			return infoFor(sub), nil
		}
	}
	if subscriberCount >= g.maxSubscriptionsLocked() {
		return SubscriptionInfo{}, ErrSubscriptionLimit
	}

	g.nextGeneration++
	sub := &subscription{
		id:         "sub-" + strconv.Itoa(g.nextGeneration),
		subscriber: subscriber,
		requestID:  requestID,
		paths:      append([]string(nil), paths...),
		patterns:   clonePatterns(patterns),
		state:      SubSyncing,
		generation: g.nextGeneration,
	}
	g.subs[sub.id] = sub
	return infoFor(sub), nil
}

// CompleteSync activates a subscription once its initial snapshot is done.
func (g *GnmiSubscriptionGuard) CompleteSync(id string) (SyncOutcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	sub, ok := g.subs[id]
	if !ok {
		return SyncOutcome{}, ErrSubscriptionNotFound
	}
	if sub.state == SubActive {
		return SyncOutcome{}, nil
	}
	if sub.state != SubSyncing {
		return SyncOutcome{}, ErrNotSynced
	}

	outcome := SyncOutcome{Delivered: len(sub.pending), Dropped: sub.pendingDropped}
	sub.state = SubActive
	sub.synced = true
	sub.lastSeq = sub.pendingLastSeq
	sub.pending = nil
	sub.pendingLastSeq = 0
	sub.pendingDropped = 0
	return outcome, nil
}

// PushUpdate applies one streamed update of an active subscription. Updates
// that arrive while syncing are queued up to the MaxPaths boundary; overflow is
// rejected explicitly and is reported as Dropped by the next CompleteSync.
func (g *GnmiSubscriptionGuard) PushUpdate(update Update) (PushOutcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	sub, ok := g.subs[update.SubscriptionID]
	if !ok {
		g.rejected++
		if _, retired := g.retired[update.SubscriptionID]; retired {
			return PushOutcome{Accepted: false}, ErrStaleUpdate
		}
		return PushOutcome{Accepted: false}, ErrSubscriptionNotFound
	}

	switch sub.state {
	case SubSyncing:
		if update.Seq <= sub.pendingLastSeq {
			g.rejected++
			return PushOutcome{Accepted: false, LastSeq: sub.lastSeq, Pending: len(sub.pending)}, ErrSequenceConflict
		}
		if update.Seq != sub.pendingLastSeq+1 {
			g.rejected++
			return PushOutcome{Accepted: false, LastSeq: sub.lastSeq, Pending: len(sub.pending)}, ErrSequenceGap
		}
		if err := g.validateUpdateLocked(sub, update); err != nil {
			g.rejected++
			return PushOutcome{Accepted: false, LastSeq: sub.lastSeq, Pending: len(sub.pending)}, err
		}
		if len(sub.pending) >= g.maxPathsLocked() {
			// The cache is a hard boundary. The overflow is explicitly accounted
			// for and reported at sync; no cached item is silently discarded.
			sub.pendingDropped++
			g.rejected++
			return PushOutcome{Accepted: false, LastSeq: sub.lastSeq, Pending: len(sub.pending)}, ErrNotSynced
		}
		sub.pending = append(sub.pending, update)
		sub.pendingLastSeq = update.Seq
		g.pushed++
		return PushOutcome{Accepted: true, LastSeq: sub.lastSeq, Pending: len(sub.pending)}, nil

	case SubActive:
		if update.Seq <= sub.lastSeq {
			g.rejected++
			return PushOutcome{Accepted: false, LastSeq: sub.lastSeq}, ErrSequenceConflict
		}
		if update.Seq != sub.lastSeq+1 {
			g.rejected++
			return PushOutcome{Accepted: false, LastSeq: sub.lastSeq}, ErrSequenceGap
		}
		if err := g.validateUpdateLocked(sub, update); err != nil {
			g.rejected++
			return PushOutcome{Accepted: false, LastSeq: sub.lastSeq}, err
		}
		sub.lastSeq = update.Seq
		g.pushed++
		return PushOutcome{Accepted: true, LastSeq: sub.lastSeq}, nil

	default:
		g.rejected++
		return PushOutcome{Accepted: false, LastSeq: sub.lastSeq, Pending: len(sub.pending)}, ErrNotSynced
	}
}

// Cancel terminates one subscription and frees its identifier.
func (g *GnmiSubscriptionGuard) Cancel(id string, reason string) (CancelOutcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureMapsLocked()

	sub, ok := g.subs[id]
	if !ok {
		return CancelOutcome{}, ErrSubscriptionNotFound
	}
	delete(g.subs, id)
	g.retired[id] = sub.generation
	g.cancelled++
	return CancelOutcome{SubscriptionID: id, Generation: sub.generation, Reclaimed: true}, nil
}

// Reconnect clears the subscriptions of one subscriber after a disconnect.
func (g *GnmiSubscriptionGuard) Reconnect(subscriber string) (int, error) {
	subscriber = normalizeSubscriber(subscriber)
	if subscriber == "" {
		return 0, ErrInvalidSubscriber
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureMapsLocked()

	removed := 0
	for id, sub := range g.subs {
		if sub.subscriber != subscriber {
			continue
		}
		delete(g.subs, id)
		g.retired[id] = sub.generation
		removed++
	}
	g.cancelled += removed
	return removed, nil
}

// Lookup returns one subscription by identifier.
func (g *GnmiSubscriptionGuard) Lookup(id string) (SubscriptionInfo, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	sub, ok := g.subs[id]
	if !ok {
		return SubscriptionInfo{}, false
	}
	return infoFor(sub), true
}

// Subscriptions lists the live subscriptions of one subscriber.
func (g *GnmiSubscriptionGuard) Subscriptions(subscriber string) []SubscriptionInfo {
	subscriber = normalizeSubscriber(subscriber)
	if subscriber == "" {
		return []SubscriptionInfo{}
	}

	g.mu.RLock()
	defer g.mu.RUnlock()

	subs := make([]*subscription, 0)
	for _, sub := range g.subs {
		if sub.subscriber == subscriber {
			subs = append(subs, sub)
		}
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].generation < subs[j].generation })

	out := make([]SubscriptionInfo, len(subs))
	for i, sub := range subs {
		out[i] = infoFor(sub)
	}
	return out
}

// Pending reports the buffered updates of one subscription.
func (g *GnmiSubscriptionGuard) Pending(id string) (int, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	sub, ok := g.subs[id]
	if !ok {
		return 0, ErrSubscriptionNotFound
	}
	return len(sub.pending), nil
}

// Stats reports the aggregate subscription counters.
func (g *GnmiSubscriptionGuard) Stats() SubscriptionStats {
	g.mu.RLock()
	defer g.mu.RUnlock()

	stats := SubscriptionStats{
		Subscriptions: len(g.subs),
		Cancelled:     g.cancelled,
		Pushed:        g.pushed,
		Rejected:      g.rejected,
	}
	subscribers := make(map[string]struct{})
	for _, sub := range g.subs {
		subscribers[sub.subscriber] = struct{}{}
		switch sub.state {
		case SubActive:
			stats.Active++
		case SubSyncing:
			stats.Syncing++
		}
	}
	stats.Subscribers = len(subscribers)
	return stats
}

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotState struct {
	Limits         Limits                 `json:"limits"`
	Grants         map[string][]string    `json:"grants"`
	Subscriptions  []snapshotSubscription `json:"subscriptions"`
	Retired        map[string]int         `json:"retired"`
	NextGeneration int                    `json:"next_generation"`
	Cancelled      int                    `json:"cancelled"`
	Pushed         int                    `json:"pushed"`
	Rejected       int                    `json:"rejected"`
}

type restoredState struct {
	Limits         Limits
	Grants         map[string]map[string]grantEntry
	Subscriptions  map[string]*subscription
	Retired        map[string]int
	NextGeneration int
	Cancelled      int
	Pushed         int
	Rejected       int
}

type snapshotSubscription struct {
	ID             string   `json:"id"`
	Subscriber     string   `json:"subscriber"`
	RequestID      string   `json:"request_id"`
	Paths          []string `json:"paths"`
	State          string   `json:"state"`
	Generation     int      `json:"generation"`
	LastSeq        uint64   `json:"last_seq"`
	Synced         bool     `json:"synced"`
	Pending        []Update `json:"pending,omitempty"`
	PendingLastSeq uint64   `json:"pending_last_seq"`
	PendingDropped int      `json:"pending_dropped"`
}

// Snapshot serialises subtrees, subscriptions and sequence numbers.
func (g *GnmiSubscriptionGuard) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	state := snapshotState{
		Limits:         g.limits,
		Grants:         make(map[string][]string, len(g.grants)),
		Subscriptions:  make([]snapshotSubscription, 0, len(g.subs)),
		Retired:        make(map[string]int, len(g.retired)),
		NextGeneration: g.nextGeneration,
		Cancelled:      g.cancelled,
		Pushed:         g.pushed,
		Rejected:       g.rejected,
	}

	for subscriber, granted := range g.grants {
		paths := make([]string, 0, len(granted))
		for _, entry := range granted {
			paths = append(paths, entry.path)
		}
		sort.Strings(paths)
		state.Grants[subscriber] = paths
	}
	for id, generation := range g.retired {
		state.Retired[id] = generation
	}

	subs := make([]*subscription, 0, len(g.subs))
	for _, sub := range g.subs {
		subs = append(subs, sub)
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].generation < subs[j].generation })
	for _, sub := range subs {
		state.Subscriptions = append(state.Subscriptions, snapshotSubscription{
			ID:             sub.id,
			Subscriber:     sub.subscriber,
			RequestID:      sub.requestID,
			Paths:          append([]string(nil), sub.paths...),
			State:          sub.state,
			Generation:     sub.generation,
			LastSeq:        sub.lastSeq,
			Synced:         sub.synced,
			Pending:        append([]Update(nil), sub.pending...),
			PendingLastSeq: sub.pendingLastSeq,
			PendingDropped: sub.pendingDropped,
		})
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope, err := json.Marshal(snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(digest[:]),
		Payload:  payload,
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

// Restore replaces the guard state from a snapshot payload.
func (g *GnmiSubscriptionGuard) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.limits = state.Limits
	g.grants = state.Grants
	g.subs = state.Subscriptions
	g.retired = state.Retired
	g.nextGeneration = state.NextGeneration
	g.cancelled = state.Cancelled
	g.pushed = state.Pushed
	g.rejected = state.Rejected
	return nil
}

func decodeSnapshot(data []byte) (restoredState, error) {
	if len(data) == 0 {
		return restoredState{}, ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return restoredState{}, err
	}
	if envelope.Format != snapshotFormat || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return restoredState{}, ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(digest[:]) {
		return restoredState{}, ErrBadSnapshot
	}

	var raw snapshotState
	if err := json.Unmarshal(envelope.Payload, &raw); err != nil {
		return restoredState{}, err
	}
	return validateSnapshot(raw)
}

func validateSnapshot(raw snapshotState) (restoredState, error) {
	if raw.Limits.MaxSubscriptions < 0 || raw.Limits.MaxPaths < 0 ||
		raw.NextGeneration < 0 || raw.Cancelled < 0 || raw.Pushed < 0 || raw.Rejected < 0 {
		return restoredState{}, ErrBadSnapshot
	}
	maxSubscriptions := effectiveMaxSubscriptions(raw.Limits)
	maxPaths := effectiveMaxPaths(raw.Limits)

	grants := make(map[string]map[string]grantEntry, len(raw.Grants))
	for subscriber, paths := range raw.Grants {
		canonicalSubscriber := normalizeSubscriber(subscriber)
		if canonicalSubscriber == "" || canonicalSubscriber != subscriber {
			return restoredState{}, ErrBadSnapshot
		}
		granted := make(map[string]grantEntry, len(paths))
		for _, path := range paths {
			segments, canonical, ok := parsePath(path)
			if !ok || canonical != path {
				return restoredState{}, ErrBadSnapshot
			}
			granted[canonical] = grantEntry{path: canonical, segments: segments}
		}
		grants[subscriber] = granted
	}

	subs := make(map[string]*subscription, len(raw.Subscriptions))
	perSubscriber := make(map[string]int)
	maxGeneration := 0
	for _, snap := range raw.Subscriptions {
		if snap.ID == "" || snap.Generation < 1 || snap.Generation > raw.NextGeneration {
			return restoredState{}, ErrBadSnapshot
		}
		if _, exists := subs[snap.ID]; exists {
			return restoredState{}, ErrBadSnapshot
		}
		subscriber := normalizeSubscriber(snap.Subscriber)
		if subscriber == "" || subscriber != snap.Subscriber {
			return restoredState{}, ErrBadSnapshot
		}
		if strings.TrimSpace(snap.RequestID) == "" || strings.TrimSpace(snap.RequestID) != snap.RequestID {
			return restoredState{}, ErrBadSnapshot
		}
		if len(snap.Paths) == 0 || len(snap.Paths) > maxPaths {
			return restoredState{}, ErrBadSnapshot
		}
		if snap.State != SubSyncing && snap.State != SubActive {
			return restoredState{}, ErrBadSnapshot
		}

		paths := make([]string, len(snap.Paths))
		patterns := make([][]string, len(snap.Paths))
		for i, path := range snap.Paths {
			segments, canonical, ok := parsePath(path)
			if !ok || canonical != path || !authorizedAgainst(grants, subscriber, segments) {
				return restoredState{}, ErrBadSnapshot
			}
			paths[i] = canonical
			patterns[i] = segments
		}

		sub := &subscription{
			id:             snap.ID,
			subscriber:     subscriber,
			requestID:      snap.RequestID,
			paths:          paths,
			patterns:       patterns,
			state:          snap.State,
			generation:     snap.Generation,
			lastSeq:        snap.LastSeq,
			synced:         snap.Synced,
			pending:        append([]Update(nil), snap.Pending...),
			pendingLastSeq: snap.PendingLastSeq,
			pendingDropped: snap.PendingDropped,
		}
		if sub.pendingDropped < 0 {
			return restoredState{}, ErrBadSnapshot
		}
		switch sub.state {
		case SubSyncing:
			if sub.synced || sub.lastSeq != 0 || len(sub.pending) > maxPaths {
				return restoredState{}, ErrBadSnapshot
			}
			expectedSeq := uint64(1)
			for _, update := range sub.pending {
				if update.SubscriptionID != sub.id || update.Seq != expectedSeq {
					return restoredState{}, ErrBadSnapshot
				}
				if err := validateUpdateAgainst(grants, sub, update); err != nil {
					return restoredState{}, ErrBadSnapshot
				}
				expectedSeq++
			}
			if len(sub.pending) == 0 {
				if sub.pendingLastSeq != 0 {
					return restoredState{}, ErrBadSnapshot
				}
			} else if sub.pendingLastSeq != expectedSeq-1 {
				return restoredState{}, ErrBadSnapshot
			}
		case SubActive:
			if !sub.synced || len(sub.pending) != 0 || sub.pendingLastSeq != 0 || sub.pendingDropped != 0 {
				return restoredState{}, ErrBadSnapshot
			}
		}

		perSubscriber[subscriber]++
		if perSubscriber[subscriber] > maxSubscriptions {
			return restoredState{}, ErrBadSnapshot
		}
		if sub.generation > maxGeneration {
			maxGeneration = sub.generation
		}
		subs[sub.id] = sub
	}

	retired := make(map[string]int, len(raw.Retired))
	for id, generation := range raw.Retired {
		if id == "" || generation < 1 || generation > raw.NextGeneration {
			return restoredState{}, ErrBadSnapshot
		}
		if _, live := subs[id]; live {
			return restoredState{}, ErrBadSnapshot
		}
		retired[id] = generation
		if generation > maxGeneration {
			maxGeneration = generation
		}
	}
	if maxGeneration > raw.NextGeneration {
		return restoredState{}, ErrBadSnapshot
	}
	if raw.NextGeneration == 0 && maxGeneration != 0 {
		return restoredState{}, ErrBadSnapshot
	}

	return restoredState{
		Limits:         raw.Limits,
		Grants:         grants,
		Subscriptions:  subs,
		Retired:        retired,
		NextGeneration: raw.NextGeneration,
		Cancelled:      raw.Cancelled,
		Pushed:         raw.Pushed,
		Rejected:       raw.Rejected,
	}, nil
}

func (g *GnmiSubscriptionGuard) ensureMapsLocked() {
	if g.grants == nil {
		g.grants = make(map[string]map[string]grantEntry)
	}
	if g.subs == nil {
		g.subs = make(map[string]*subscription)
	}
	if g.retired == nil {
		g.retired = make(map[string]int)
	}
}

func (g *GnmiSubscriptionGuard) maxSubscriptionsLocked() int {
	return effectiveMaxSubscriptions(g.limits)
}

func (g *GnmiSubscriptionGuard) maxPathsLocked() int {
	return effectiveMaxPaths(g.limits)
}

func effectiveMaxSubscriptions(limits Limits) int {
	if limits.MaxSubscriptions <= 0 {
		return DefaultMaxSubscriptions
	}
	return limits.MaxSubscriptions
}

func effectiveMaxPaths(limits Limits) int {
	if limits.MaxPaths <= 0 {
		return DefaultMaxPaths
	}
	return limits.MaxPaths
}

func (g *GnmiSubscriptionGuard) authorizedSegmentsLocked(subscriber string, requested []string) bool {
	return authorizedAgainst(g.grants, subscriber, requested)
}

func authorizedAgainst(grants map[string]map[string]grantEntry, subscriber string, requested []string) bool {
	for _, grant := range grants[subscriber] {
		if grantContains(grant.segments, requested) {
			return true
		}
	}
	return false
}

// grantContains checks containment for both concrete paths and wildcard
// patterns. A wildcard may appear only after the complete granted prefix; it
// can never stand in for a required grant segment or cross that boundary.
func grantContains(grant, requested []string) bool {
	if hasWildcardSegment(grant) {
		return patternSubset(requested, grant)
	}
	for i := range grant {
		if i >= len(requested) {
			return false
		}
		segment := requested[i]
		if isWildcardSegment(segment) || segment != grant[i] {
			return false
		}
	}
	return true
}

// patternSubset reports whether every concrete path selected by pattern is also
// selected by container. Both patterns use the gNMI segment wildcards: '*' is
// exactly one segment and '...' is zero or more segments.
func patternSubset(pattern, container []string) bool {
	literals := make(map[string]struct{})
	for _, tokens := range [][]string{pattern, container} {
		for _, token := range tokens {
			if !isWildcardSegment(token) {
				literals[token] = struct{}{}
			}
		}
	}
	alphabet := make([]string, 0, len(literals)+1)
	for literal := range literals {
		alphabet = append(alphabet, literal)
	}
	sort.Strings(alphabet)
	other := "\x00other"
	for {
		if _, exists := literals[other]; !exists {
			break
		}
		other += "_"
	}
	alphabet = append(alphabet, other)

	startPattern := epsilonClosure(pattern, []int{0})
	startContainer := epsilonClosure(container, []int{0})
	type product struct {
		pattern   []int
		container []int
	}
	queue := []product{{pattern: startPattern, container: startContainer}}
	visited := map[string]struct{}{productKey(startPattern, startContainer): {}}

	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if stateSetAccepts(pattern, current.pattern) && !stateSetAccepts(container, current.container) {
			return false
		}
		for _, symbol := range alphabet {
			nextPattern := advancePattern(pattern, current.pattern, symbol)
			if len(nextPattern) == 0 {
				continue
			}
			nextContainer := advancePattern(container, current.container, symbol)
			key := productKey(nextPattern, nextContainer)
			if _, seen := visited[key]; seen {
				continue
			}
			visited[key] = struct{}{}
			queue = append(queue, product{pattern: nextPattern, container: nextContainer})
		}
	}
	return true
}

func epsilonClosure(pattern []string, initial []int) []int {
	states := make(map[int]struct{}, len(initial))
	for _, state := range initial {
		states[state] = struct{}{}
	}
	queue := append([]int(nil), initial...)
	for len(queue) > 0 {
		state := queue[0]
		queue = queue[1:]
		if state < len(pattern) && pattern[state] == "..." {
			if _, seen := states[state+1]; !seen {
				states[state+1] = struct{}{}
				queue = append(queue, state+1)
			}
		}
	}
	out := make([]int, 0, len(states))
	for state := range states {
		out = append(out, state)
	}
	sort.Ints(out)
	return out
}

func advancePattern(pattern []string, states []int, symbol string) []int {
	next := make([]int, 0, len(states))
	for _, state := range states {
		if state == len(pattern) {
			next = append(next, state)
			continue
		}
		switch pattern[state] {
		case "...":
			next = append(next, state)
		case "*":
			next = append(next, state+1)
		default:
			if pattern[state] == symbol {
				next = append(next, state+1)
			}
		}
	}
	return epsilonClosure(pattern, next)
}

func stateSetAccepts(pattern []string, states []int) bool {
	for _, state := range states {
		if state == len(pattern) {
			return true
		}
	}
	return false
}

func productKey(pattern, container []int) string {
	return intSetKey(pattern) + "|" + intSetKey(container)
}

func intSetKey(states []int) string {
	var builder strings.Builder
	for i, state := range states {
		if i > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(strconv.Itoa(state))
	}
	return builder.String()
}

func (g *GnmiSubscriptionGuard) validateUpdateLocked(sub *subscription, update Update) error {
	if update.Path == "" {
		return nil
	}
	segments, _, ok := parsePath(update.Path)
	if !ok || hasWildcardSegment(segments) {
		return ErrInvalidPath
	}
	if !g.authorizedSegmentsLocked(sub.subscriber, segments) || !anyPatternSelects(sub.patterns, segments) {
		return ErrUnauthorizedPath
	}
	return nil
}

func validateUpdateAgainst(grants map[string]map[string]grantEntry, sub *subscription, update Update) error {
	if update.Path == "" {
		return nil
	}
	segments, _, ok := parsePath(update.Path)
	if !ok || hasWildcardSegment(segments) {
		return ErrInvalidPath
	}
	if !authorizedAgainst(grants, sub.subscriber, segments) || !anyPatternSelects(sub.patterns, segments) {
		return ErrUnauthorizedPath
	}
	return nil
}

func anyPatternSelects(patterns [][]string, path []string) bool {
	for _, pattern := range patterns {
		if patternSelectsPath(pattern, path) {
			return true
		}
	}
	return false
}

// patternSelectsPath reports whether path is a concrete path in the subtree
// selected by pattern. '*' consumes exactly one segment; '...' consumes zero or
// more. Once the pattern is exhausted, remaining path segments are descendants.
func patternSelectsPath(pattern, path []string) bool {
	type state struct{ i, j int }
	memo := make(map[state]bool)
	seen := make(map[state]bool)

	var match func(int, int) bool
	match = func(i, j int) bool {
		key := state{i: i, j: j}
		if seen[key] {
			return memo[key]
		}
		seen[key] = true
		result := false
		switch {
		case i == len(pattern):
			result = true
		case j == len(path):
			result = true
			for k := i; k < len(pattern); k++ {
				if pattern[k] != "..." {
					result = false
					break
				}
			}
		case pattern[i] == "...":
			for k := j; k <= len(path); k++ {
				if match(i+1, k) {
					result = true
					break
				}
			}
		case pattern[i] == "*":
			result = match(i+1, j+1)
		default:
			result = pattern[i] == path[j] && match(i+1, j+1)
		}
		memo[key] = result
		return result
	}
	return match(0, 0)
}

func parsePath(raw string) ([]string, string, bool) {
	if raw == "" || raw[0] != '/' {
		return nil, "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw[0] != '/' {
		return nil, "", false
	}

	parts := strings.Split(raw[1:], "/")
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		segments = append(segments, part)
	}
	canonical := "/" + strings.Join(segments, "/")
	if canonical == "/" && raw != "/" {
		return nil, "", false
	}
	return segments, canonical, true
}

func normalizeSubscriber(subscriber string) string {
	return strings.TrimSpace(subscriber)
}

func isWildcardSegment(segment string) bool {
	return segment == "*" || segment == "..."
}

func hasWildcardSegment(segments []string) bool {
	for _, segment := range segments {
		if isWildcardSegment(segment) {
			return true
		}
	}
	return false
}

func samePathSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	left := append([]string(nil), a...)
	right := append([]string(nil), b...)
	sort.Strings(left)
	sort.Strings(right)
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func clonePatterns(patterns [][]string) [][]string {
	out := make([][]string, len(patterns))
	for i, pattern := range patterns {
		out[i] = append([]string(nil), pattern...)
	}
	return out
}

func infoFor(sub *subscription) SubscriptionInfo {
	return SubscriptionInfo{
		ID:         sub.id,
		Subscriber: sub.subscriber,
		RequestID:  sub.requestID,
		Paths:      append([]string(nil), sub.paths...),
		State:      sub.state,
		Generation: sub.generation,
		LastSeq:    sub.lastSeq,
		Synced:     sub.synced,
		Pending:    len(sub.pending),
	}
}
