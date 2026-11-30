package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidChunk     = errors.New("invalid chunk specification")
	ErrDuplicateChunk   = errors.New("chunk already registered")
	ErrUnknownChunk     = errors.New("unknown chunk")
	ErrUnknownDebris    = errors.New("unknown debris")
	ErrNegativeDamage   = errors.New("negative damage")
	ErrAlreadyFractured = errors.New("chunk already fractured")
	ErrParentMismatch   = errors.New("debris belongs to another chunk")
	ErrInvalidCount     = errors.New("invalid piece count")
	ErrInvalidLifetime  = errors.New("invalid debris lifetime")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Vec3 is a world space position.
type Vec3 struct {
	X float64
	Y float64
	Z float64
}

// ChunkState is the lifecycle state of one fracture chunk.
type ChunkState string

const (
	ChunkIntact    ChunkState = "intact"
	ChunkDamaged   ChunkState = "damaged"
	ChunkFractured ChunkState = "fractured"
)

// ChunkSpec is the registered description of one chunk. A pre-generated child
// chunk points at its parent through ParentID.
type ChunkSpec struct {
	ID       string
	ParentID string
	HP       int
	Material string
	Layer    int
	Size     float64
	Position Vec3
}

// ChunkInfo is the read-only state of one chunk.
type ChunkInfo struct {
	ID       string
	ParentID string
	State    ChunkState
	HP       int
	Damage   int
	Material string
	Layer    int
	Size     float64
}

// DamageResult reports the outcome of one damage application.
type DamageResult struct {
	ChunkID  string
	State    ChunkState
	Spawned  int
	Absorbed int
}

// FractureResult reports the outcome of one explicit fracture.
type FractureResult struct {
	ChunkID string
	State   ChunkState
	Spawned int
}

// Debris is one spawned fracture piece.
type Debris struct {
	ID         string
	ChunkID    string
	Size       float64
	Position   Vec3
	LifetimeMs int
	ExpiresAt  int64
}

// SchedulerLimits carries the debris and body limits. A zero field falls back
// to the corresponding default.
type SchedulerLimits struct {
	MaxDebris     int
	MaxPerFrame   int
	MaxBodies     int
	MaxLifetimeMs int
}

const (
	DefaultMaxDebris     = 64
	DefaultMaxPerFrame   = 8
	DefaultMaxBodies     = 32
	DefaultMaxLifetimeMs = 5000

	HardMaxDebris     = 512
	HardMaxPerFrame   = 32
	HardMaxBodies     = 256
	HardMaxLifetimeMs = 60000
)

// BudgetReport is the read-only usage summary of the scheduler.
type BudgetReport struct {
	Debris          int
	Bodies          int
	ChunksFractured int
	SpawnedTotal    int
	Remaining       int
}

type chunkRecord struct {
	spec     ChunkSpec
	state    ChunkState
	damage   int
	children []string
}

type pendingPiece struct {
	chunkID    string
	debrisID   string
	size       float64
	position   Vec3
	lifetimeMs int
	createdAt  int64
	group      uint64
	seq        uint64
	distanceSq float64
}

// FractureChunkScheduler manages pre-fractured chunks and their debris.
type FractureChunkScheduler struct {
	mu sync.RWMutex

	limits  SchedulerLimits
	chunks  map[string]*chunkRecord
	debris  map[string]Debris
	pending []pendingPiece

	chunksFractured int
	spawnedTotal    int
	nextSeq         uint64
	nextGroup       uint64

	lastNow      int64
	frameNow     int64
	frameSpawned int
	frameValid   bool
}

// NewFractureChunkScheduler creates a scheduler, filling every zero limit with
// its documented default.
func NewFractureChunkScheduler(cfg SchedulerLimits) *FractureChunkScheduler {
	return &FractureChunkScheduler{
		limits: normalizeLimits(cfg),
		chunks: make(map[string]*chunkRecord),
		debris: make(map[string]Debris),
	}
}

func normalizeLimits(cfg SchedulerLimits) SchedulerLimits {
	if cfg.MaxDebris <= 0 {
		cfg.MaxDebris = DefaultMaxDebris
	}
	if cfg.MaxPerFrame <= 0 {
		cfg.MaxPerFrame = DefaultMaxPerFrame
	}
	if cfg.MaxBodies <= 0 {
		cfg.MaxBodies = DefaultMaxBodies
	}
	if cfg.MaxLifetimeMs <= 0 {
		cfg.MaxLifetimeMs = DefaultMaxLifetimeMs
	}

	if cfg.MaxDebris > HardMaxDebris {
		cfg.MaxDebris = HardMaxDebris
	}
	if cfg.MaxPerFrame > HardMaxPerFrame {
		cfg.MaxPerFrame = HardMaxPerFrame
	}
	if cfg.MaxBodies > HardMaxBodies {
		cfg.MaxBodies = HardMaxBodies
	}
	if cfg.MaxLifetimeMs > HardMaxLifetimeMs {
		cfg.MaxLifetimeMs = HardMaxLifetimeMs
	}
	return cfg
}

// Limits returns the effective debris and body limits.
func (s *FractureChunkScheduler) Limits() SchedulerLimits {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.limits
}

// RegisterChunk adds one chunk or pre-generated child chunk.
func (s *FractureChunkScheduler) RegisterChunk(spec ChunkSpec) error {
	if strings.TrimSpace(spec.ID) == "" || spec.HP <= 0 || spec.Size <= 0 ||
		math.IsNaN(spec.Size) || math.IsInf(spec.Size, 0) {
		return ErrInvalidChunk
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.chunks[spec.ID]; ok {
		return ErrDuplicateChunk
	}
	if spec.ParentID != "" {
		if _, ok := s.chunks[spec.ParentID]; !ok {
			return ErrUnknownChunk
		}
	}

	s.chunks[spec.ID] = &chunkRecord{
		spec:  spec,
		state: ChunkIntact,
	}
	if spec.ParentID != "" {
		parent := s.chunks[spec.ParentID]
		parent.children = append(parent.children, spec.ID)
	}
	return nil
}

// ApplyDamage accumulates damage on a chunk and fractures it when the
// threshold is reached.
func (s *FractureChunkScheduler) ApplyDamage(chunkID string, amount int) (DamageResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chunk, ok := s.chunks[chunkID]
	if !ok {
		return DamageResult{}, ErrUnknownChunk
	}
	if amount < 0 {
		return DamageResult{}, ErrNegativeDamage
	}
	if amount == 0 {
		return DamageResult{
			ChunkID: chunkID,
			State:   chunk.state,
		}, nil
	}

	s.advanceOperationFrameLocked()

	if chunk.state == ChunkFractured {
		chunk.damage = saturatingAddInt(chunk.damage, amount)
		return DamageResult{
			ChunkID:  chunkID,
			State:    ChunkFractured,
			Absorbed: amount,
		}, nil
	}

	chunk.damage = saturatingAddInt(chunk.damage, amount)
	if chunk.damage < chunk.spec.HP {
		chunk.state = ChunkDamaged
		return DamageResult{
			ChunkID: chunkID,
			State:   chunk.state,
		}, nil
	}

	spawned := s.fractureLocked(chunk)
	return DamageResult{
		ChunkID: chunkID,
		State:   ChunkFractured,
		Spawned: spawned,
	}, nil
}

// Fracture forces a chunk to fracture.
func (s *FractureChunkScheduler) Fracture(chunkID string) (FractureResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chunk, ok := s.chunks[chunkID]
	if !ok {
		return FractureResult{}, ErrUnknownChunk
	}
	if chunk.state == ChunkFractured {
		return FractureResult{}, ErrAlreadyFractured
	}

	s.advanceOperationFrameLocked()
	spawned := s.fractureLocked(chunk)
	return FractureResult{
		ChunkID: chunkID,
		State:   ChunkFractured,
		Spawned: spawned,
	}, nil
}

func (s *FractureChunkScheduler) fractureLocked(chunk *chunkRecord) int {
	chunk.state = ChunkFractured
	s.chunksFractured++

	group := s.nextGroup
	s.nextGroup++
	s.enqueueChildrenLocked(chunk, group)

	counts := make(map[uint64]int)
	s.processPendingLocked(s.lastNow, counts)
	return counts[group]
}

func (s *FractureChunkScheduler) enqueueChildrenLocked(parent *chunkRecord, group uint64) {
	children := make([]*chunkRecord, 0, len(parent.children))
	for _, id := range parent.children {
		if child, ok := s.chunks[id]; ok {
			children = append(children, child)
		}
	}
	sort.Slice(children, func(i, j int) bool {
		di := distanceSquared(children[i].spec.Position)
		dj := distanceSquared(children[j].spec.Position)
		if di != dj {
			return di < dj
		}
		return children[i].spec.ID < children[j].spec.ID
	})

	for _, child := range children {
		size := child.spec.Size
		if size > parent.spec.Size {
			size = parent.spec.Size
		}
		distance := distanceSquared(child.spec.Position)
		if isZeroVec(child.spec.Position) {
			distance = distanceSquared(parent.spec.Position)
		}
		s.enqueuePieceLocked(pendingPiece{
			chunkID:    parent.spec.ID,
			debrisID:   child.spec.ID,
			size:       size,
			position:   child.spec.Position,
			lifetimeMs: s.limits.MaxLifetimeMs,
			createdAt:  s.lastNow,
			group:      group,
			distanceSq: distance,
		})
	}
}

func (s *FractureChunkScheduler) enqueuePieceLocked(piece pendingPiece) bool {
	if len(s.pending) >= s.pendingLimitLocked() {
		return false
	}
	s.nextSeq++
	piece.seq = s.nextSeq
	s.pending = append(s.pending, piece)
	return true
}

// SpawnDebris spawns debris pieces for a chunk.
func (s *FractureChunkScheduler) SpawnDebris(chunkID string, count, lifetimeMs int, nowMs int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chunk, ok := s.chunks[chunkID]
	if !ok {
		return 0, ErrUnknownChunk
	}
	if count <= 0 {
		return 0, ErrInvalidCount
	}
	if lifetimeMs <= 0 {
		return 0, ErrInvalidLifetime
	}
	if lifetimeMs > s.limits.MaxLifetimeMs {
		lifetimeMs = s.limits.MaxLifetimeMs
	}

	s.advanceTimeLocked(nowMs)

	group := s.nextGroup
	s.nextGroup++
	for i := 0; i < count; i++ {
		if !s.enqueuePieceLocked(pendingPiece{
			chunkID:    chunkID,
			size:       chunk.spec.Size,
			position:   chunk.spec.Position,
			lifetimeMs: lifetimeMs,
			createdAt:  nowMs,
			group:      group,
			distanceSq: distanceSquared(chunk.spec.Position),
		}) {
			break
		}
	}

	counts := make(map[uint64]int)
	s.processPendingLocked(nowMs, counts)
	return counts[group], nil
}

// MergePieces merges two or more debris pieces of the same chunk.
func (s *FractureChunkScheduler) MergePieces(ids []string) (Debris, error) {
	if len(ids) < 2 {
		return Debris{}, ErrInvalidCount
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	pieces := make([]Debris, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		piece, ok := s.debris[id]
		if !ok {
			return Debris{}, ErrUnknownDebris
		}
		if _, duplicate := seen[id]; duplicate {
			return Debris{}, ErrInvalidCount
		}
		seen[id] = struct{}{}
		pieces = append(pieces, piece)
	}

	chunkID := pieces[0].ChunkID
	for _, piece := range pieces[1:] {
		if piece.ChunkID != chunkID {
			return Debris{}, ErrParentMismatch
		}
	}

	parent, ok := s.chunks[chunkID]
	if !ok {
		return Debris{}, ErrUnknownDebris
	}

	totalSize := 0.0
	maxSize := 0.0
	maxExpiresAt := pieces[0].ExpiresAt
	maxLifetime := pieces[0].LifetimeMs
	var weighted Vec3
	for _, piece := range pieces {
		totalSize += piece.Size
		if piece.Size > maxSize {
			maxSize = piece.Size
		}
		if piece.ExpiresAt > maxExpiresAt {
			maxExpiresAt = piece.ExpiresAt
		}
		if piece.LifetimeMs > maxLifetime {
			maxLifetime = piece.LifetimeMs
		}
		weighted.X += piece.Position.X * piece.Size
		weighted.Y += piece.Position.Y * piece.Size
		weighted.Z += piece.Position.Z * piece.Size
	}

	size := totalSize
	if math.IsInf(size, 0) || math.IsNaN(size) {
		size = maxSize
	}
	if size > parent.spec.Size {
		size = parent.spec.Size
	}
	if size < maxSize && maxSize <= parent.spec.Size {
		size = maxSize
	}

	position := pieces[0].Position
	if totalSize > 0 && !math.IsInf(totalSize, 0) && !math.IsNaN(totalSize) {
		position = Vec3{
			X: weighted.X / totalSize,
			Y: weighted.Y / totalSize,
			Z: weighted.Z / totalSize,
		}
	}

	remainingLifetime := maxExpiresAt - s.lastNow
	if remainingLifetime <= 0 || remainingLifetime > int64(s.limits.MaxLifetimeMs) {
		remainingLifetime = int64(maxLifetime)
	}
	if remainingLifetime <= 0 {
		remainingLifetime = 1
	}

	for _, id := range ids {
		delete(s.debris, id)
	}
	merged := Debris{
		ID:         s.allocateDebrisIDLocked(chunkID, ""),
		ChunkID:    chunkID,
		Size:       size,
		Position:   position,
		LifetimeMs: int(remainingLifetime),
		ExpiresAt:  maxExpiresAt,
	}
	s.debris[merged.ID] = merged

	s.advanceOperationFrameLocked()
	s.processPendingLocked(s.lastNow, nil)
	return merged, nil
}

// ExpireDebris removes every debris whose lifetime has elapsed.
func (s *FractureChunkScheduler) ExpireDebris(nowMs int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.advanceTimeLocked(nowMs)

	removed := 0
	for id, piece := range s.debris {
		if piece.ExpiresAt <= nowMs {
			delete(s.debris, id)
			removed++
		}
	}
	s.processPendingLocked(nowMs, nil)
	return removed
}

// QueryState returns the lifecycle state of one chunk.
func (s *FractureChunkScheduler) QueryState(chunkID string) (ChunkState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	chunk, ok := s.chunks[chunkID]
	if !ok {
		return "", ErrUnknownChunk
	}
	return chunk.state, nil
}

// ChunkInfo returns the read-only state of one chunk.
func (s *FractureChunkScheduler) ChunkInfo(chunkID string) (ChunkInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	chunk, ok := s.chunks[chunkID]
	if !ok {
		return ChunkInfo{}, false
	}
	return ChunkInfo{
		ID:       chunk.spec.ID,
		ParentID: chunk.spec.ParentID,
		State:    chunk.state,
		HP:       chunk.spec.HP,
		Damage:   chunk.damage,
		Material: chunk.spec.Material,
		Layer:    chunk.spec.Layer,
		Size:     chunk.spec.Size,
	}, true
}

// DebrisFor returns the live debris of one chunk ordered by id.
func (s *FractureChunkScheduler) DebrisFor(chunkID string) []Debris {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var pieces []Debris
	for _, piece := range s.debris {
		if piece.ChunkID == chunkID {
			pieces = append(pieces, piece)
		}
	}
	sort.Slice(pieces, func(i, j int) bool {
		return pieces[i].ID < pieces[j].ID
	})
	return pieces
}

// Budget returns the current usage summary.
func (s *FractureChunkScheduler) Budget() BudgetReport {
	s.mu.RLock()
	defer s.mu.RUnlock()

	debris := len(s.debris)
	remaining := s.limits.MaxDebris - debris
	if remaining < 0 {
		remaining = 0
	}
	return BudgetReport{
		Debris:          debris,
		Bodies:          debris,
		ChunksFractured: s.chunksFractured,
		SpawnedTotal:    s.spawnedTotal,
		Remaining:       remaining,
	}
}

func (s *FractureChunkScheduler) advanceTimeLocked(now int64) {
	if !s.frameValid || s.frameNow != now {
		s.frameNow = now
		s.frameSpawned = 0
		s.frameValid = true
	}
	if now > s.lastNow {
		s.lastNow = now
	}
}

func (s *FractureChunkScheduler) advanceOperationFrameLocked() {
	s.frameNow = s.lastNow
	s.frameSpawned = 0
	s.frameValid = true
}

func (s *FractureChunkScheduler) pendingLimitLocked() int {
	// Pending work has its own finite bound. It must be larger than the live
	// debris budget so several exhausted requests can still be ordered by
	// distance, but it must never grow without limit.
	return HardMaxDebris
}

func (s *FractureChunkScheduler) remainingCapacityLocked() int {
	debris := len(s.debris)
	limit := s.limits.MaxDebris
	if s.limits.MaxBodies < limit {
		limit = s.limits.MaxBodies
	}
	remaining := limit - debris
	if remaining < 0 {
		return 0
	}
	return remaining
}

func (s *FractureChunkScheduler) processPendingLocked(now int64, counts map[uint64]int) {
	if len(s.pending) == 0 {
		return
	}

	// Waiting is bounded independently from an individual debris lifetime;
	// otherwise a short maximum lifetime could starve the rest of the queue.
	maxWait := int64(HardMaxLifetimeMs)
	kept := s.pending[:0]
	for _, piece := range s.pending {
		if now > piece.createdAt && now-piece.createdAt > maxWait {
			continue
		}
		kept = append(kept, piece)
	}
	s.pending = kept

	sort.Slice(s.pending, func(i, j int) bool {
		if s.pending[i].distanceSq != s.pending[j].distanceSq {
			return s.pending[i].distanceSq < s.pending[j].distanceSq
		}
		return s.pending[i].seq < s.pending[j].seq
	})

	frameRemaining := s.limits.MaxPerFrame - s.frameSpawned
	if frameRemaining < 0 {
		frameRemaining = 0
	}

	remaining := make([]pendingPiece, 0, len(s.pending))
	for i, piece := range s.pending {
		if frameRemaining == 0 || s.remainingCapacityLocked() == 0 {
			remaining = append(remaining, s.pending[i:]...)
			break
		}

		lifetime := piece.lifetimeMs
		if lifetime <= 0 {
			continue
		}
		if lifetime > s.limits.MaxLifetimeMs {
			lifetime = s.limits.MaxLifetimeMs
		}

		id := s.allocateDebrisIDLocked(piece.chunkID, piece.debrisID)
		debris := Debris{
			ID:         id,
			ChunkID:    piece.chunkID,
			Size:       piece.size,
			Position:   piece.position,
			LifetimeMs: lifetime,
			ExpiresAt:  saturatingAddInt64(now, int64(lifetime)),
		}
		s.debris[id] = debris
		s.spawnedTotal++
		s.frameSpawned++
		frameRemaining--
		if counts != nil {
			counts[piece.group]++
		}
	}
	s.pending = remaining
}

func (s *FractureChunkScheduler) allocateDebrisIDLocked(chunkID, preferred string) string {
	if preferred != "" {
		if _, exists := s.debris[preferred]; !exists {
			return preferred
		}
	}
	for {
		s.nextSeq++
		id := fmt.Sprintf("%s-debris-%d", chunkID, s.nextSeq)
		if _, exists := s.debris[id]; !exists {
			return id
		}
	}
}

func saturatingAddInt(a, b int) int {
	maxInt := int(^uint(0) >> 1)
	if b > 0 && a > maxInt-b {
		return maxInt
	}
	return a + b
}

func saturatingAddInt64(a, b int64) int64 {
	maxInt64 := int64(^uint64(0) >> 1)
	if b > 0 && a > maxInt64-b {
		return maxInt64
	}
	return a + b
}

func distanceSquared(position Vec3) float64 {
	x := position.X * position.X
	y := position.Y * position.Y
	z := position.Z * position.Z
	return x + y + z
}

func isZeroVec(position Vec3) bool {
	return position.X == 0 && position.Y == 0 && position.Z == 0
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotData struct {
	Limits          SchedulerLimits   `json:"limits,omitempty"`
	Chunks          []snapshotChunk   `json:"chunks"`
	Debris          []Debris          `json:"debris"`
	Pending         []snapshotPending `json:"pending,omitempty"`
	ChunksFractured int               `json:"chunks_fractured"`
	SpawnedTotal    int               `json:"spawned_total"`
	NextSeq         uint64            `json:"next_seq"`
	NextGroup       uint64            `json:"next_group"`
	LastNow         int64             `json:"last_now"`
	FrameNow        int64             `json:"frame_now"`
	FrameSpawned    int               `json:"frame_spawned"`
	FrameValid      bool              `json:"frame_valid"`
}

type snapshotChunk struct {
	ID       string     `json:"id"`
	ParentID string     `json:"parent_id,omitempty"`
	HP       int        `json:"hp"`
	Material string     `json:"material,omitempty"`
	Layer    int        `json:"layer,omitempty"`
	Size     float64    `json:"size"`
	Position Vec3       `json:"position"`
	State    ChunkState `json:"state"`
	Damage   int        `json:"damage"`
}

type snapshotPending struct {
	ChunkID    string  `json:"chunk_id"`
	DebrisID   string  `json:"debris_id,omitempty"`
	Size       float64 `json:"size"`
	Position   Vec3    `json:"position"`
	LifetimeMs int     `json:"lifetime_ms"`
	CreatedAt  int64   `json:"created_at"`
	Group      uint64  `json:"group"`
	Seq        uint64  `json:"seq"`
	DistanceSq float64 `json:"distance_sq"`
}

// Snapshot serialises damage, states, debris and counters.
func (s *FractureChunkScheduler) Snapshot() ([]byte, error) {
	s.mu.RLock()
	data := s.snapshotDataLocked()
	s.mu.RUnlock()

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(digest[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

func (s *FractureChunkScheduler) snapshotDataLocked() snapshotData {
	data := snapshotData{
		Limits:          s.limits,
		ChunksFractured: s.chunksFractured,
		SpawnedTotal:    s.spawnedTotal,
		NextSeq:         s.nextSeq,
		NextGroup:       s.nextGroup,
		LastNow:         s.lastNow,
		FrameNow:        s.frameNow,
		FrameSpawned:    s.frameSpawned,
		FrameValid:      s.frameValid,
	}

	chunkIDs := make([]string, 0, len(s.chunks))
	for id := range s.chunks {
		chunkIDs = append(chunkIDs, id)
	}
	sort.Strings(chunkIDs)
	data.Chunks = make([]snapshotChunk, 0, len(chunkIDs))
	for _, id := range chunkIDs {
		chunk := s.chunks[id]
		data.Chunks = append(data.Chunks, snapshotChunk{
			ID:       chunk.spec.ID,
			ParentID: chunk.spec.ParentID,
			HP:       chunk.spec.HP,
			Material: chunk.spec.Material,
			Layer:    chunk.spec.Layer,
			Size:     chunk.spec.Size,
			Position: chunk.spec.Position,
			State:    chunk.state,
			Damage:   chunk.damage,
		})
	}

	debrisIDs := make([]string, 0, len(s.debris))
	for id := range s.debris {
		debrisIDs = append(debrisIDs, id)
	}
	sort.Strings(debrisIDs)
	data.Debris = make([]Debris, 0, len(debrisIDs))
	for _, id := range debrisIDs {
		data.Debris = append(data.Debris, s.debris[id])
	}

	data.Pending = make([]snapshotPending, len(s.pending))
	for i, piece := range s.pending {
		data.Pending[i] = snapshotPending{
			ChunkID:    piece.chunkID,
			DebrisID:   piece.debrisID,
			Size:       piece.size,
			Position:   piece.position,
			LifetimeMs: piece.lifetimeMs,
			CreatedAt:  piece.createdAt,
			Group:      piece.group,
			Seq:        piece.seq,
			DistanceSq: piece.distanceSq,
		}
	}
	sort.Slice(data.Pending, func(i, j int) bool {
		if data.Pending[i].DistanceSq != data.Pending[j].DistanceSq {
			return data.Pending[i].DistanceSq < data.Pending[j].DistanceSq
		}
		return data.Pending[i].Seq < data.Pending[j].Seq
	})
	return data
}

// Restore replaces the current state with a previously taken snapshot.
func (s *FractureChunkScheduler) Restore(data []byte) error {
	s.mu.RLock()
	limits := normalizeLimits(s.limits)
	s.mu.RUnlock()

	restored, err := decodeSnapshot(data, limits)
	if err != nil {
		return ErrBadSnapshot
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = limits
	s.chunks = restored.chunks
	s.debris = restored.debris
	s.pending = restored.pending
	s.chunksFractured = restored.chunksFractured
	s.spawnedTotal = restored.spawnedTotal
	s.nextSeq = restored.nextSeq
	s.nextGroup = restored.nextGroup
	s.lastNow = restored.lastNow
	s.frameNow = restored.frameNow
	s.frameSpawned = restored.frameSpawned
	s.frameValid = restored.frameValid
	return nil
}

type restoredState struct {
	chunks          map[string]*chunkRecord
	debris          map[string]Debris
	pending         []pendingPiece
	chunksFractured int
	spawnedTotal    int
	nextSeq         uint64
	nextGroup       uint64
	lastNow         int64
	frameNow        int64
	frameSpawned    int
	frameValid      bool
}

func decodeSnapshot(data []byte, limits SchedulerLimits) (restoredState, error) {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return restoredState{}, ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 || envelope.Checksum == "" {
		return restoredState{}, ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.Payload)
	checksum, err := hex.DecodeString(envelope.Checksum)
	if err != nil || !bytes.Equal(checksum, digest[:]) {
		return restoredState{}, ErrBadSnapshot
	}

	var snapshot snapshotData
	decoder := json.NewDecoder(bytes.NewReader(envelope.Payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return restoredState{}, ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return restoredState{}, ErrBadSnapshot
	}

	chunks := make(map[string]*chunkRecord, len(snapshot.Chunks))
	for _, saved := range snapshot.Chunks {
		if strings.TrimSpace(saved.ID) == "" || saved.HP <= 0 || saved.Size <= 0 ||
			math.IsNaN(saved.Size) || math.IsInf(saved.Size, 0) {
			return restoredState{}, ErrBadSnapshot
		}
		if saved.State != ChunkIntact && saved.State != ChunkDamaged && saved.State != ChunkFractured {
			return restoredState{}, ErrBadSnapshot
		}
		if saved.Damage < 0 {
			return restoredState{}, ErrBadSnapshot
		}
		if _, exists := chunks[saved.ID]; exists {
			return restoredState{}, ErrBadSnapshot
		}
		chunks[saved.ID] = &chunkRecord{
			spec: ChunkSpec{
				ID:       saved.ID,
				ParentID: saved.ParentID,
				HP:       saved.HP,
				Material: saved.Material,
				Layer:    saved.Layer,
				Size:     saved.Size,
				Position: saved.Position,
			},
			state:  saved.State,
			damage: saved.Damage,
		}
	}
	for id, chunk := range chunks {
		if chunk.spec.ParentID == id {
			return restoredState{}, ErrBadSnapshot
		}
		if chunk.spec.ParentID != "" {
			parent, ok := chunks[chunk.spec.ParentID]
			if !ok {
				return restoredState{}, ErrBadSnapshot
			}
			parent.children = append(parent.children, id)
		}
	}
	for _, chunk := range chunks {
		sort.Strings(chunk.children)
	}
	if hasParentCycle(chunks) {
		return restoredState{}, ErrBadSnapshot
	}

	if snapshot.ChunksFractured < 0 || snapshot.SpawnedTotal < 0 ||
		snapshot.FrameSpawned < 0 || snapshot.FrameSpawned > limits.MaxPerFrame {
		return restoredState{}, ErrBadSnapshot
	}
	fractured := 0
	for _, chunk := range chunks {
		if chunk.state == ChunkFractured {
			fractured++
		}
	}
	if fractured != snapshot.ChunksFractured || snapshot.SpawnedTotal < len(snapshot.Debris) {
		return restoredState{}, ErrBadSnapshot
	}
	if len(snapshot.Debris) > limits.MaxDebris || len(snapshot.Debris) > limits.MaxBodies {
		return restoredState{}, ErrBadSnapshot
	}

	debris := make(map[string]Debris, len(snapshot.Debris))
	for _, piece := range snapshot.Debris {
		if piece.ID == "" || piece.ChunkID == "" || piece.Size <= 0 ||
			math.IsNaN(piece.Size) || math.IsInf(piece.Size, 0) ||
			piece.LifetimeMs <= 0 || piece.LifetimeMs > limits.MaxLifetimeMs {
			return restoredState{}, ErrBadSnapshot
		}
		if _, ok := chunks[piece.ChunkID]; !ok {
			return restoredState{}, ErrBadSnapshot
		}
		if _, exists := debris[piece.ID]; exists {
			return restoredState{}, ErrBadSnapshot
		}
		debris[piece.ID] = piece
	}

	if len(snapshot.Pending) > HardMaxDebris {
		return restoredState{}, ErrBadSnapshot
	}
	pending := make([]pendingPiece, 0, len(snapshot.Pending))
	for _, saved := range snapshot.Pending {
		if saved.ChunkID == "" || saved.Size <= 0 ||
			math.IsNaN(saved.Size) || math.IsInf(saved.Size, 0) ||
			saved.LifetimeMs <= 0 || saved.LifetimeMs > limits.MaxLifetimeMs {
			return restoredState{}, ErrBadSnapshot
		}
		if _, ok := chunks[saved.ChunkID]; !ok {
			return restoredState{}, ErrBadSnapshot
		}
		pending = append(pending, pendingPiece{
			chunkID:    saved.ChunkID,
			debrisID:   saved.DebrisID,
			size:       saved.Size,
			position:   saved.Position,
			lifetimeMs: saved.LifetimeMs,
			createdAt:  saved.CreatedAt,
			group:      saved.Group,
			seq:        saved.Seq,
			distanceSq: saved.DistanceSq,
		})
	}

	return restoredState{
		chunks:          chunks,
		debris:          debris,
		pending:         pending,
		chunksFractured: snapshot.ChunksFractured,
		spawnedTotal:    snapshot.SpawnedTotal,
		nextSeq:         snapshot.NextSeq,
		nextGroup:       snapshot.NextGroup,
		lastNow:         snapshot.LastNow,
		frameNow:        snapshot.FrameNow,
		frameSpawned:    snapshot.FrameSpawned,
		frameValid:      snapshot.FrameValid,
	}, nil
}

func hasParentCycle(chunks map[string]*chunkRecord) bool {
	const (
		unvisited = iota
		visiting
		visited
	)
	marks := make(map[string]int, len(chunks))
	var visit func(string) bool
	visit = func(id string) bool {
		switch marks[id] {
		case visiting:
			return true
		case visited:
			return false
		}
		marks[id] = visiting
		chunk := chunks[id]
		if chunk != nil && chunk.spec.ParentID != "" {
			if visit(chunk.spec.ParentID) {
				return true
			}
		}
		marks[id] = visited
		return false
	}
	for id := range chunks {
		if visit(id) {
			return true
		}
	}
	return false
}
