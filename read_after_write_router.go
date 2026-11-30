package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

var (
	ErrInvalidSession   = errors.New("invalid session")
	ErrInvalidLSN       = errors.New("invalid lsn")
	ErrStaleWatermark   = errors.New("session watermark would regress")
	ErrSessionCapacity  = errors.New("session capacity exceeded")
	ErrSessionNotFound  = errors.New("session not found")
	ErrInvalidReplica   = errors.New("invalid replica")
	ErrReplicaCapacity  = errors.New("replica capacity exceeded")
	ErrReplicaRegressed = errors.New("replica watermark regressed")
	ErrInvalidPrimary   = errors.New("invalid primary")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Route values reported by RouteRead.
const (
	RoutePrimary = "primary"
	RouteReplica = "replica"
	RouteWait    = "wait"
)

// Reasons attached to a routing decision.
const (
	ReasonNoWatermark    = "no_watermark"
	ReasonReplicaReady   = "replica_ready"
	ReasonReplicaLagging = "replica_lagging"
	ReasonNoReplica      = "no_replica"
	ReasonWaitQueueFull  = "wait_queue_full"
)

// Defaults applied when RouterConfig leaves a field unset.
const (
	DefaultSessionCapacity = 1024
	DefaultReplicaCapacity = 16
	DefaultWaitCapacity    = 256
)

const snapshotVersion = 1

// RouterConfig carries the hard capacities of the router.
type RouterConfig struct {
	SessionCapacity int
	ReplicaCapacity int
	WaitCapacity    int
}

// RouteDecision is the outcome of one read routing attempt.
type RouteDecision struct {
	Route     string
	Session   string
	Replica   string
	Watermark uint64
	Reason    string
}

// SessionInfo describes the watermark state of one session.
type SessionInfo struct {
	Session      string
	Watermark    uint64
	HasWatermark bool
	PendingWait  int
	ReplicaReads int
	PrimaryReads int
}

// ReplicaInfo describes one registered replica.
type ReplicaInfo struct {
	Name    string
	LSN     uint64
	Healthy bool
	Stale   bool
}

// RouterStats reports the routing counters of the router.
type RouterStats struct {
	Writes        uint64
	Reads         uint64
	ReplicaReads  uint64
	PrimaryReads  uint64
	Waits         uint64
	WaitsReleased uint64
	WaitsFallback uint64
	WaitsRejected uint64
	Failovers     uint64
}

type sessionState struct {
	watermark    uint64
	hasWatermark bool
	pendingWait  bool
	waitReplica  string
	replicaReads int
	primaryReads int
}

type replicaState struct {
	name    string
	lsn     uint64
	healthy bool
	stale   bool
}

// ReadAfterWriteRouter routes session reads to a replica that has already
// applied the session write watermark, or falls back to the primary.
type ReadAfterWriteRouter struct {
	mu           sync.Mutex
	cfg          RouterConfig
	primary      string
	sessions     map[string]*sessionState
	replicas     map[string]*replicaState
	pendingWaits int
	stats        RouterStats
}

// NewReadAfterWriteRouter builds an empty router with the given capacities.
func NewReadAfterWriteRouter(cfg RouterConfig) *ReadAfterWriteRouter {
	if cfg.SessionCapacity <= 0 {
		cfg.SessionCapacity = DefaultSessionCapacity
	}
	if cfg.ReplicaCapacity <= 0 {
		cfg.ReplicaCapacity = DefaultReplicaCapacity
	}
	if cfg.WaitCapacity <= 0 {
		cfg.WaitCapacity = DefaultWaitCapacity
	}
	return &ReadAfterWriteRouter{
		cfg:      cfg,
		sessions: make(map[string]*sessionState),
		replicas: make(map[string]*replicaState),
	}
}

// RecordWrite stores the committed log position of a successful write.
func (r *ReadAfterWriteRouter) RecordWrite(session string, lsn uint64) error {
	if session == "" {
		return ErrInvalidSession
	}
	if lsn == 0 {
		return ErrInvalidLSN
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	sess, ok := r.sessions[session]
	if !ok {
		if len(r.sessions) >= r.cfg.SessionCapacity {
			return ErrSessionCapacity
		}
		sess = &sessionState{}
		r.sessions[session] = sess
	}
	if sess.hasWatermark && lsn < sess.watermark {
		return ErrStaleWatermark
	}
	sess.watermark = lsn
	sess.hasWatermark = true
	r.stats.Writes++
	return nil
}

// RouteRead decides where a session read may be served.
func (r *ReadAfterWriteRouter) RouteRead(session string) (RouteDecision, error) {
	if session == "" {
		return RouteDecision{}, ErrInvalidSession
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.stats.Reads++
	decision := RouteDecision{Route: RoutePrimary, Session: session, Reason: ReasonNoWatermark}

	sess, ok := r.sessions[session]
	if !ok || !sess.hasWatermark {
		r.stats.PrimaryReads++
		if ok {
			sess.primaryReads++
		}
		return decision, nil
	}
	decision.Watermark = sess.watermark

	best, candidates := r.bestReplicaLocked(sess.watermark)
	if best != nil {
		if sess.pendingWait {
			r.releaseWaitLocked(sess)
		}
		sess.replicaReads++
		r.stats.ReplicaReads++
		decision.Route = RouteReplica
		decision.Replica = best.name
		decision.Reason = ReasonReplicaReady
		return decision, nil
	}
	if candidates == 0 {
		r.stats.PrimaryReads++
		sess.primaryReads++
		decision.Reason = ReasonNoReplica
		return decision, nil
	}
	if sess.pendingWait {
		decision.Route = RouteWait
		decision.Reason = ReasonReplicaLagging
		decision.Replica = sess.waitReplica
		return decision, nil
	}
	if r.pendingWaits >= r.cfg.WaitCapacity {
		r.stats.WaitsRejected++
		r.stats.PrimaryReads++
		sess.primaryReads++
		decision.Reason = ReasonWaitQueueFull
		return decision, nil
	}
	lagging := r.bestCandidateLocked()
	sess.pendingWait = true
	sess.waitReplica = lagging.name
	r.pendingWaits++
	r.stats.Waits++
	decision.Route = RouteWait
	decision.Reason = ReasonReplicaLagging
	decision.Replica = lagging.name
	return decision, nil
}

// ReportReplica publishes the applied position and health of a replica.
func (r *ReadAfterWriteRouter) ReportReplica(name string, lsn uint64, healthy bool) error {
	if name == "" {
		return ErrInvalidReplica
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	rep, ok := r.replicas[name]
	if !ok {
		if len(r.replicas) >= r.cfg.ReplicaCapacity {
			return ErrReplicaCapacity
		}
		rep = &replicaState{name: name}
		r.replicas[name] = rep
	} else if lsn < rep.lsn {
		rep.stale = true
		rep.healthy = false
		r.fallbackWaitingLocked(name)
		return ErrReplicaRegressed
	}
	rep.lsn = lsn
	rep.healthy = healthy
	r.releaseWaitingLocked()
	return nil
}

// SessionState returns the watermark state of one session.
func (r *ReadAfterWriteRouter) SessionState(session string) (SessionInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	sess, ok := r.sessions[session]
	if !ok {
		return SessionInfo{}, ErrSessionNotFound
	}
	info := SessionInfo{
		Session:      session,
		Watermark:    sess.watermark,
		HasWatermark: sess.hasWatermark,
		ReplicaReads: sess.replicaReads,
		PrimaryReads: sess.primaryReads,
	}
	if sess.pendingWait {
		info.PendingWait = 1
	}
	return info, nil
}

// Replicas lists the registered replicas ordered by name.
func (r *ReadAfterWriteRouter) Replicas() []ReplicaInfo {
	r.mu.Lock()
	defer r.mu.Unlock()

	infos := make([]ReplicaInfo, 0, len(r.replicas))
	for _, rep := range r.replicas {
		infos = append(infos, ReplicaInfo{
			Name:    rep.name,
			LSN:     rep.lsn,
			Healthy: rep.healthy,
			Stale:   rep.stale,
		})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos
}

// Failover moves routing to a new primary and invalidates old watermarks.
func (r *ReadAfterWriteRouter) Failover(primary string) error {
	if primary == "" {
		return ErrInvalidPrimary
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.primary = primary
	for _, sess := range r.sessions {
		sess.watermark = 0
		sess.hasWatermark = false
		if sess.pendingWait {
			sess.pendingWait = false
			sess.waitReplica = ""
			r.pendingWaits--
			r.stats.WaitsFallback++
		}
	}
	r.stats.Failovers++
	return nil
}

// Stats returns a copy of the routing counters.
func (r *ReadAfterWriteRouter) Stats() RouterStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

type snapshotSession struct {
	Session      string `json:"session"`
	Watermark    uint64 `json:"watermark"`
	HasWatermark bool   `json:"has_watermark"`
	PendingWait  bool   `json:"pending_wait"`
	WaitReplica  string `json:"wait_replica,omitempty"`
	ReplicaReads int    `json:"replica_reads"`
	PrimaryReads int    `json:"primary_reads"`
}

type snapshotReplica struct {
	Name    string `json:"name"`
	LSN     uint64 `json:"lsn"`
	Healthy bool   `json:"healthy"`
	Stale   bool   `json:"stale"`
}

type snapshotDoc struct {
	Version  int               `json:"version"`
	Primary  string            `json:"primary"`
	Sessions []snapshotSession `json:"sessions"`
	Replicas []snapshotReplica `json:"replicas"`
	Stats    RouterStats       `json:"stats"`
}

// Snapshot serialises session watermarks and replica registrations.
func (r *ReadAfterWriteRouter) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	doc := snapshotDoc{
		Version:  snapshotVersion,
		Primary:  r.primary,
		Sessions: make([]snapshotSession, 0, len(r.sessions)),
		Replicas: make([]snapshotReplica, 0, len(r.replicas)),
		Stats:    r.stats,
	}
	for name, sess := range r.sessions {
		doc.Sessions = append(doc.Sessions, snapshotSession{
			Session:      name,
			Watermark:    sess.watermark,
			HasWatermark: sess.hasWatermark,
			PendingWait:  sess.pendingWait,
			WaitReplica:  sess.waitReplica,
			ReplicaReads: sess.replicaReads,
			PrimaryReads: sess.primaryReads,
		})
	}
	for _, rep := range r.replicas {
		doc.Replicas = append(doc.Replicas, snapshotReplica{
			Name:    rep.name,
			LSN:     rep.lsn,
			Healthy: rep.healthy,
			Stale:   rep.stale,
		})
	}
	sort.Slice(doc.Sessions, func(i, j int) bool { return doc.Sessions[i].Session < doc.Sessions[j].Session })
	sort.Slice(doc.Replicas, func(i, j int) bool { return doc.Replicas[i].Name < doc.Replicas[j].Name })
	return json.Marshal(doc)
}

// Restore replaces routing state from a snapshot payload.
func (r *ReadAfterWriteRouter) Restore(data []byte) error {
	var doc snapshotDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return ErrBadSnapshot
	}
	if doc.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if len(doc.Sessions) > r.cfg.SessionCapacity || len(doc.Replicas) > r.cfg.ReplicaCapacity {
		return ErrBadSnapshot
	}

	sessions := make(map[string]*sessionState, len(doc.Sessions))
	pendingWaits := 0
	for _, entry := range doc.Sessions {
		if entry.Session == "" {
			return ErrBadSnapshot
		}
		if _, dup := sessions[entry.Session]; dup {
			return ErrBadSnapshot
		}
		sessions[entry.Session] = &sessionState{
			watermark:    entry.Watermark,
			hasWatermark: entry.HasWatermark,
			pendingWait:  entry.PendingWait,
			waitReplica:  entry.WaitReplica,
			replicaReads: entry.ReplicaReads,
			primaryReads: entry.PrimaryReads,
		}
		if entry.PendingWait {
			pendingWaits++
		}
	}
	if pendingWaits > r.cfg.WaitCapacity {
		return ErrBadSnapshot
	}
	replicas := make(map[string]*replicaState, len(doc.Replicas))
	for _, entry := range doc.Replicas {
		if entry.Name == "" {
			return ErrBadSnapshot
		}
		if _, dup := replicas[entry.Name]; dup {
			return ErrBadSnapshot
		}
		replicas[entry.Name] = &replicaState{
			name:    entry.Name,
			lsn:     entry.LSN,
			healthy: entry.Healthy,
			stale:   entry.Stale,
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.primary = doc.Primary
	r.sessions = sessions
	r.replicas = replicas
	r.pendingWaits = pendingWaits
	r.stats = doc.Stats
	return nil
}

// bestReplicaLocked returns the qualified replica with the highest LSN and the
// number of routing candidates (healthy, non-stale replicas).
func (r *ReadAfterWriteRouter) bestReplicaLocked(watermark uint64) (*replicaState, int) {
	var best *replicaState
	candidates := 0
	for _, rep := range r.replicas {
		if rep.stale || !rep.healthy {
			continue
		}
		candidates++
		if rep.lsn < watermark {
			continue
		}
		if betterReplica(rep, best) {
			best = rep
		}
	}
	return best, candidates
}

// bestCandidateLocked returns the routing candidate with the highest LSN.
func (r *ReadAfterWriteRouter) bestCandidateLocked() *replicaState {
	var best *replicaState
	for _, rep := range r.replicas {
		if rep.stale || !rep.healthy {
			continue
		}
		if betterReplica(rep, best) {
			best = rep
		}
	}
	return best
}

func betterReplica(rep, best *replicaState) bool {
	return best == nil || rep.lsn > best.lsn || (rep.lsn == best.lsn && rep.name < best.name)
}

func (r *ReadAfterWriteRouter) releaseWaitLocked(sess *sessionState) {
	sess.pendingWait = false
	sess.waitReplica = ""
	r.pendingWaits--
	r.stats.WaitsReleased++
}

// releaseWaitingLocked releases every pending wait that a replica now serves.
func (r *ReadAfterWriteRouter) releaseWaitingLocked() {
	for _, sess := range r.sessions {
		if !sess.pendingWait || !sess.hasWatermark {
			continue
		}
		best, _ := r.bestReplicaLocked(sess.watermark)
		if best == nil {
			continue
		}
		r.releaseWaitLocked(sess)
		r.stats.ReplicaReads++
		sess.replicaReads++
	}
}

// fallbackWaitingLocked moves reads waiting on the given replica to the primary.
func (r *ReadAfterWriteRouter) fallbackWaitingLocked(replicaName string) {
	for _, sess := range r.sessions {
		if sess.pendingWait && sess.waitReplica == replicaName {
			sess.pendingWait = false
			sess.waitReplica = ""
			r.pendingWaits--
			r.stats.WaitsFallback++
			r.stats.PrimaryReads++
			sess.primaryReads++
		}
	}
}
