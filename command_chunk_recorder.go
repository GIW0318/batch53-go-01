package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidPass     = errors.New("invalid render pass")
	ErrInvalidState    = errors.New("invalid render state")
	ErrStateDepth      = errors.New("state stack depth exceeded")
	ErrChunkNotFound   = errors.New("chunk not found")
	ErrChunkLimit      = errors.New("chunk limit reached")
	ErrFrameLimit      = errors.New("per frame chunk limit reached")
	ErrNotRecording    = errors.New("chunk is not recording")
	ErrNotSealed       = errors.New("chunk is not sealed")
	ErrInvalidPhase    = errors.New("chunk phase does not allow the operation")
	ErrInvalidChunk    = errors.New("chunk has been invalidated")
	ErrEmptyChunk      = errors.New("chunk contains no draw calls")
	ErrInvalidQueue    = errors.New("invalid submission queue")
	ErrStaleResource   = errors.New("stale resource generation")
	ErrInvalidResource = errors.New("invalid resource reference")
	ErrInvalidSlot     = errors.New("resource slot out of range")
	ErrInvalidDraw     = errors.New("invalid draw call")
	ErrDrawLimit       = errors.New("draw call limit reached")
	ErrReasonRequired  = errors.New("invalidation reason required")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Chunk phases reported by Query and Stats.
const (
	PhaseRecording = "recording"
	PhaseSealed    = "sealed"
	PhaseSubmitted = "submitted"
	PhaseRetired   = "retired"
	PhaseInvalid   = "invalid"
)

// Defaults applied when the recorder configuration leaves a field unset.
const (
	DefaultMaxChunks         = 256
	DefaultMaxChunksPerFrame = 32
	DefaultMaxDrawsPerChunk  = 1024
	DefaultMaxSlots          = 8
	DefaultMaxStateDepth     = 8
	HardMaxChunks            = 4096
	HardMaxChunksPerFrame    = 128
	HardMaxDrawsPerChunk     = 4096
	HardMaxSlots             = 16
	HardMaxStateDepth        = 16
)

const (
	snapshotVersion = 1
	snapshotFormat  = "command-chunk-recorder"
)

// ChunkID identifies one recorded command chunk.
type ChunkID string

// StateKey is a render state declaration inherited by a chunk.
type StateKey struct {
	BlendMode  int
	DepthWrite bool
	CullMode   int
}

// ResourceRef points at one version of a rendering resource.
type ResourceRef struct {
	Name       string
	Generation uint64
	Kind       string
}

// DrawCall is one recorded draw command.
type DrawCall struct {
	Vertices  int
	Instances int
	Slot      int
}

// ChunkInfo is the summary returned when a chunk is sealed.
type ChunkInfo struct {
	ID        ChunkID
	Pass      string
	Draws     int
	Resources int
	Queue     string
}

// ChunkState is the stored description of one command chunk.
type ChunkState struct {
	ID        ChunkID
	Pass      string
	Phase     string
	Base      StateKey
	State     StateKey
	Draws     int
	Resources []ResourceRef
	Queue     string
	Reason    string
	Frame     int
}

// ChunkStats aggregates the recorder contents.
type ChunkStats struct {
	Recording int
	Sealed    int
	Submitted int
	Retired   int
	Invalid   int
	Draws     int
	Frame     int
}

// RecorderConfig carries the hard limits of the recorder.
type RecorderConfig struct {
	MaxChunks         int
	MaxChunksPerFrame int
	MaxDrawsPerChunk  int
	MaxSlots          int
	MaxStateDepth     int
}

type chunkRecord struct {
	id          ChunkID
	seq         uint64
	pass        string
	phase       string
	base        StateKey
	state       StateKey
	stateDepth  int
	draws       int
	resources   []ResourceRef
	queue       string
	reason      string
	frame       int
	sealSeq     uint64
	submitSeq   uint64
	invalidated bool
}

// CommandChunkRecorder owns the command chunks and the resource generations.
type CommandChunkRecorder struct {
	mu sync.Mutex

	cfg           RecorderConfig
	frame         int
	frameChunks   int
	nextChunk     uint64
	nextSealSeq   uint64
	nextSubmitSeq uint64
	chunks        map[ChunkID]*chunkRecord
	resources     map[string]uint64
	pending       []ChunkID
	submitOrder   []ChunkID
}

// NewCommandChunkRecorder builds an empty recorder with the given limits.
func NewCommandChunkRecorder(cfg RecorderConfig) *CommandChunkRecorder {
	return &CommandChunkRecorder{
		cfg:           normalizeConfig(cfg),
		nextChunk:     1,
		nextSealSeq:   1,
		nextSubmitSeq: 1,
		chunks:        make(map[ChunkID]*chunkRecord),
		resources:     make(map[string]uint64),
	}
}

func normalizeLimit(value, fallback, hardMax int) int {
	if value <= 0 {
		value = fallback
	}
	if value > hardMax {
		value = hardMax
	}
	return value
}

func normalizeConfig(cfg RecorderConfig) RecorderConfig {
	return RecorderConfig{
		MaxChunks:         normalizeLimit(cfg.MaxChunks, DefaultMaxChunks, HardMaxChunks),
		MaxChunksPerFrame: normalizeLimit(cfg.MaxChunksPerFrame, DefaultMaxChunksPerFrame, HardMaxChunksPerFrame),
		MaxDrawsPerChunk:  normalizeLimit(cfg.MaxDrawsPerChunk, DefaultMaxDrawsPerChunk, HardMaxDrawsPerChunk),
		MaxSlots:          normalizeLimit(cfg.MaxSlots, DefaultMaxSlots, HardMaxSlots),
		MaxStateDepth:     normalizeLimit(cfg.MaxStateDepth, DefaultMaxStateDepth, HardMaxStateDepth),
	}
}

// Config returns the effective hard limits of the recorder.
func (r *CommandChunkRecorder) Config() RecorderConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// BeginFrame closes the previous recording frame and returns the new number.
func (r *CommandChunkRecorder) BeginFrame() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frame++
	r.frameChunks = 0
	return r.frame
}

// RegisterResource publishes a resource generation for binding checks.
func (r *CommandChunkRecorder) RegisterResource(name string, generation uint64) error {
	if strings.TrimSpace(name) == "" || generation == 0 {
		return ErrInvalidResource
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if current, ok := r.resources[name]; ok && generation <= current {
		return ErrStaleResource
	}
	r.resources[name] = generation
	return nil
}

func validState(state StateKey) bool {
	return state.BlendMode >= 0 && state.BlendMode <= 3 &&
		state.CullMode >= 0 && state.CullMode <= 2
}

// BeginChunk opens a chunk that inherits exactly the supplied base state.
func (r *CommandChunkRecorder) BeginChunk(pass string, base StateKey) (ChunkID, error) {
	if strings.TrimSpace(pass) == "" {
		return "", ErrInvalidPass
	}
	if !validState(base) {
		return "", ErrInvalidState
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frameChunks >= r.cfg.MaxChunksPerFrame {
		return "", ErrFrameLimit
	}
	if len(r.chunks) >= r.cfg.MaxChunks {
		return "", ErrChunkLimit
	}

	seq := r.nextChunk
	r.nextChunk++
	id := ChunkID(fmt.Sprintf("chunk-%d", seq))
	rec := &chunkRecord{
		id:         id,
		seq:        seq,
		pass:       pass,
		phase:      PhaseRecording,
		base:       base,
		state:      base,
		stateDepth: 1,
		resources:  make([]ResourceRef, r.cfg.MaxSlots),
		frame:      r.frame,
	}
	r.chunks[id] = rec
	r.frameChunks++
	return id, nil
}

func (r *CommandChunkRecorder) lookup(chunk ChunkID) (*chunkRecord, error) {
	rec, ok := r.chunks[chunk]
	if !ok {
		return nil, ErrChunkNotFound
	}
	return rec, nil
}

func requireRecording(rec *chunkRecord) error {
	if rec.phase == PhaseInvalid {
		return ErrInvalidChunk
	}
	if rec.phase != PhaseRecording {
		return ErrNotRecording
	}
	return nil
}

// SetState replaces the current state of a recording chunk.
func (r *CommandChunkRecorder) SetState(chunk ChunkID, state StateKey) error {
	if !validState(state) {
		return ErrInvalidState
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return err
	}
	if err := requireRecording(rec); err != nil {
		return err
	}
	if rec.stateDepth >= r.cfg.MaxStateDepth {
		return ErrStateDepth
	}
	rec.state = state
	rec.stateDepth++
	return nil
}

func (r *CommandChunkRecorder) resourceIsCurrent(ref ResourceRef) bool {
	if strings.TrimSpace(ref.Name) == "" || ref.Generation == 0 {
		return false
	}
	generation, ok := r.resources[ref.Name]
	return ok && generation == ref.Generation
}

// BindResource binds a resource reference to one slot of a recording chunk.
func (r *CommandChunkRecorder) BindResource(chunk ChunkID, slot int, res ResourceRef) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return err
	}
	if err := requireRecording(rec); err != nil {
		return err
	}
	if slot < 0 || slot >= r.cfg.MaxSlots {
		return ErrInvalidSlot
	}
	if strings.TrimSpace(res.Name) == "" || res.Generation == 0 {
		return ErrInvalidResource
	}
	if !r.resourceIsCurrent(res) {
		return ErrStaleResource
	}
	rec.resources[slot] = res
	return nil
}

// RecordDraw appends one draw call to a recording chunk.
func (r *CommandChunkRecorder) RecordDraw(chunk ChunkID, draw DrawCall) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return err
	}
	if err := requireRecording(rec); err != nil {
		return err
	}
	if draw.Vertices <= 0 || draw.Instances <= 0 {
		return ErrInvalidDraw
	}
	if rec.draws >= r.cfg.MaxDrawsPerChunk {
		return ErrDrawLimit
	}
	rec.draws++
	return nil
}

func resourceCount(resources []ResourceRef) int {
	count := 0
	for _, ref := range resources {
		if strings.TrimSpace(ref.Name) != "" {
			count++
		}
	}
	return count
}

// EndChunk seals a recording chunk and returns its summary.
func (r *CommandChunkRecorder) EndChunk(chunk ChunkID) (ChunkInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return ChunkInfo{}, err
	}
	if err := requireRecording(rec); err != nil {
		return ChunkInfo{}, err
	}

	rec.phase = PhaseSealed
	rec.sealSeq = r.nextSealSeq
	r.nextSealSeq++
	if rec.draws > 0 {
		r.pending = append(r.pending, rec.id)
	}
	return ChunkInfo{
		ID:        rec.id,
		Pass:      rec.pass,
		Draws:     rec.draws,
		Resources: resourceCount(rec.resources),
		Queue:     rec.queue,
	}, nil
}

func (r *CommandChunkRecorder) invalidate(rec *chunkRecord, reason string) {
	rec.phase = PhaseInvalid
	rec.reason = reason
	rec.queue = ""
	rec.invalidated = true
	r.removePending(rec.id)
}

func (r *CommandChunkRecorder) removePending(chunk ChunkID) {
	for i, id := range r.pending {
		if id == chunk {
			r.pending = append(r.pending[:i], r.pending[i+1:]...)
			return
		}
	}
}

func (r *CommandChunkRecorder) removeSubmitOrder(chunk ChunkID) {
	for i, id := range r.submitOrder {
		if id == chunk {
			r.submitOrder = append(r.submitOrder[:i], r.submitOrder[i+1:]...)
			return
		}
	}
}

func (r *CommandChunkRecorder) validateResources(rec *chunkRecord) error {
	for _, ref := range rec.resources {
		if strings.TrimSpace(ref.Name) == "" {
			continue
		}
		if !r.resourceIsCurrent(ref) {
			r.invalidate(rec, fmt.Sprintf("stale resource generation for %s", ref.Name))
			return ErrStaleResource
		}
	}
	return nil
}

// Reuse moves a retired chunk back to recording with an empty draw list.
func (r *CommandChunkRecorder) Reuse(chunk ChunkID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return err
	}
	if rec.phase == PhaseInvalid {
		return ErrInvalidPhase
	}
	if rec.phase != PhaseRetired {
		return ErrInvalidPhase
	}
	if rec.invalidated {
		return ErrInvalidPhase
	}
	if err := r.validateResources(rec); err != nil {
		return err
	}

	rec.phase = PhaseRecording
	rec.draws = 0
	rec.queue = ""
	rec.reason = ""
	rec.sealSeq = 0
	rec.submitSeq = 0
	r.removeSubmitOrder(rec.id)
	return nil
}

// Retire releases a sealed, submitted or invalid chunk identifier.
func (r *CommandChunkRecorder) Retire(chunk ChunkID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return err
	}
	switch rec.phase {
	case PhaseSealed, PhaseSubmitted, PhaseInvalid:
		rec.phase = PhaseRetired
		rec.queue = ""
		r.removePending(rec.id)
		return nil
	default:
		return ErrInvalidPhase
	}
}

// Invalidate marks a chunk unusable and records the reason.
func (r *CommandChunkRecorder) Invalidate(chunk ChunkID, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return ErrReasonRequired
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return err
	}
	switch rec.phase {
	case PhaseRecording, PhaseSealed, PhaseSubmitted:
		r.invalidate(rec, reason)
		return nil
	default:
		return ErrInvalidPhase
	}
}

// Submit enqueues a sealed chunk on one submission queue.
func (r *CommandChunkRecorder) Submit(chunk ChunkID, queue string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return err
	}
	if rec.phase == PhaseInvalid {
		return ErrInvalidChunk
	}
	if rec.phase != PhaseSealed {
		return ErrNotSealed
	}
	if rec.draws == 0 {
		return ErrEmptyChunk
	}
	if strings.TrimSpace(queue) == "" {
		return ErrInvalidQueue
	}
	if err := r.validateResources(rec); err != nil {
		return err
	}
	if len(r.pending) == 0 || r.pending[0] != rec.id {
		return ErrInvalidPhase
	}

	rec.phase = PhaseSubmitted
	rec.queue = queue
	rec.submitSeq = r.nextSubmitSeq
	r.nextSubmitSeq++
	r.pending = r.pending[1:]
	r.submitOrder = append(r.submitOrder, rec.id)
	return nil
}

// Stats reports the aggregate chunk counters.
func (r *CommandChunkRecorder) Stats() ChunkStats {
	r.mu.Lock()
	defer r.mu.Unlock()

	stats := ChunkStats{Frame: r.frame}
	for _, rec := range r.chunks {
		switch rec.phase {
		case PhaseRecording:
			stats.Recording++
		case PhaseSealed:
			stats.Sealed++
		case PhaseSubmitted:
			stats.Submitted++
		case PhaseRetired:
			stats.Retired++
		case PhaseInvalid:
			stats.Invalid++
		}
		stats.Draws += rec.draws
	}
	return stats
}

func cloneResources(resources []ResourceRef) []ResourceRef {
	cloned := make([]ResourceRef, len(resources))
	copy(cloned, resources)
	return cloned
}

// Query returns the stored state of one chunk.
func (r *CommandChunkRecorder) Query(chunk ChunkID) (ChunkState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.lookup(chunk)
	if err != nil {
		return ChunkState{}, err
	}
	return ChunkState{
		ID:        rec.id,
		Pass:      rec.pass,
		Phase:     rec.phase,
		Base:      rec.base,
		State:     rec.state,
		Draws:     rec.draws,
		Resources: cloneResources(rec.resources),
		Queue:     rec.queue,
		Reason:    rec.reason,
		Frame:     rec.frame,
	}, nil
}

type snapshotChunk struct {
	ID          ChunkID       `json:"id"`
	Seq         uint64        `json:"seq"`
	Pass        string        `json:"pass"`
	Phase       string        `json:"phase"`
	Base        StateKey      `json:"base"`
	State       StateKey      `json:"state"`
	StateDepth  int           `json:"state_depth"`
	Draws       int           `json:"draws"`
	Resources   []ResourceRef `json:"resources"`
	Queue       string        `json:"queue"`
	Reason      string        `json:"reason"`
	Frame       int           `json:"frame"`
	SealSeq     uint64        `json:"seal_seq"`
	SubmitSeq   uint64        `json:"submit_seq"`
	Invalidated bool          `json:"invalidated"`
}

type snapshotPayload struct {
	Version         int               `json:"version"`
	Format          string            `json:"format"`
	Frame           int               `json:"frame"`
	FrameChunks     int               `json:"frame_chunks"`
	NextChunk       uint64            `json:"next_chunk"`
	NextSealSeq     uint64            `json:"next_seal_seq"`
	NextSubmitSeq   uint64            `json:"next_submit_seq"`
	Config          RecorderConfig    `json:"config"`
	Resources       map[string]uint64 `json:"resources"`
	Chunks          []snapshotChunk   `json:"chunks"`
	Pending         []ChunkID         `json:"pending"`
	SubmissionOrder []ChunkID         `json:"submission_order"`
}

// Snapshot serialises the chunk table, resource generations and submission order.
func (r *CommandChunkRecorder) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	payload := snapshotPayload{
		Version:         snapshotVersion,
		Format:          snapshotFormat,
		Frame:           r.frame,
		FrameChunks:     r.frameChunks,
		NextChunk:       r.nextChunk,
		NextSealSeq:     r.nextSealSeq,
		NextSubmitSeq:   r.nextSubmitSeq,
		Config:          r.cfg,
		Resources:       make(map[string]uint64, len(r.resources)),
		Pending:         append([]ChunkID(nil), r.pending...),
		SubmissionOrder: append([]ChunkID(nil), r.submitOrder...),
	}
	for name, generation := range r.resources {
		payload.Resources[name] = generation
	}
	for _, rec := range r.chunks {
		payload.Chunks = append(payload.Chunks, snapshotChunk{
			ID:          rec.id,
			Seq:         rec.seq,
			Pass:        rec.pass,
			Phase:       rec.phase,
			Base:        rec.base,
			State:       rec.state,
			StateDepth:  rec.stateDepth,
			Draws:       rec.draws,
			Resources:   cloneResources(rec.resources),
			Queue:       rec.queue,
			Reason:      rec.reason,
			Frame:       rec.frame,
			SealSeq:     rec.sealSeq,
			SubmitSeq:   rec.submitSeq,
			Invalidated: rec.invalidated,
		})
	}
	sort.Slice(payload.Chunks, func(i, j int) bool {
		return payload.Chunks[i].Seq < payload.Chunks[j].Seq
	})
	return json.Marshal(payload)
}

func validConfig(cfg RecorderConfig) bool {
	return cfg.MaxChunks > 0 && cfg.MaxChunks <= HardMaxChunks &&
		cfg.MaxChunksPerFrame > 0 && cfg.MaxChunksPerFrame <= HardMaxChunksPerFrame &&
		cfg.MaxDrawsPerChunk > 0 && cfg.MaxDrawsPerChunk <= HardMaxDrawsPerChunk &&
		cfg.MaxSlots > 0 && cfg.MaxSlots <= HardMaxSlots &&
		cfg.MaxStateDepth > 0 && cfg.MaxStateDepth <= HardMaxStateDepth
}

func validateSnapshot(payload snapshotPayload) error {
	if payload.Version != snapshotVersion || payload.Format != snapshotFormat {
		return ErrBadSnapshot
	}
	if !validConfig(payload.Config) {
		return ErrBadSnapshot
	}
	if payload.Frame < 0 || payload.FrameChunks < 0 ||
		payload.FrameChunks > payload.Config.MaxChunksPerFrame ||
		payload.NextChunk == 0 || payload.NextSealSeq == 0 || payload.NextSubmitSeq == 0 {
		return ErrBadSnapshot
	}
	if len(payload.Chunks) > payload.Config.MaxChunks {
		return ErrBadSnapshot
	}

	resources := make(map[string]uint64, len(payload.Resources))
	for name, generation := range payload.Resources {
		if strings.TrimSpace(name) == "" || generation == 0 {
			return ErrBadSnapshot
		}
		resources[name] = generation
	}

	ids := make(map[ChunkID]struct{}, len(payload.Chunks))
	seqs := make(map[uint64]struct{}, len(payload.Chunks))
	sealSeqs := make(map[uint64]struct{}, len(payload.Chunks))
	submitSeqs := make(map[uint64]struct{}, len(payload.Chunks))
	maxSeq := uint64(0)
	maxSeal := uint64(0)
	maxSubmit := uint64(0)
	frameChunkCount := 0
	for _, item := range payload.Chunks {
		if item.ID == "" || item.Seq == 0 || strings.TrimSpace(item.Pass) == "" {
			return ErrBadSnapshot
		}
		if _, ok := ids[item.ID]; ok {
			return ErrBadSnapshot
		}
		ids[item.ID] = struct{}{}
		if _, ok := seqs[item.Seq]; ok {
			return ErrBadSnapshot
		}
		seqs[item.Seq] = struct{}{}
		if item.Seq > maxSeq {
			maxSeq = item.Seq
		}
		if item.SealSeq > maxSeal {
			maxSeal = item.SealSeq
		}
		if item.SubmitSeq > maxSubmit {
			maxSubmit = item.SubmitSeq
		}
		if item.SealSeq != 0 {
			if _, ok := sealSeqs[item.SealSeq]; ok {
				return ErrBadSnapshot
			}
			sealSeqs[item.SealSeq] = struct{}{}
		}
		if item.SubmitSeq != 0 {
			if _, ok := submitSeqs[item.SubmitSeq]; ok {
				return ErrBadSnapshot
			}
			submitSeqs[item.SubmitSeq] = struct{}{}
		}
		if item.Frame > payload.Frame {
			return ErrBadSnapshot
		}
		if item.Frame == payload.Frame {
			frameChunkCount++
		}

		if !validState(item.Base) || !validState(item.State) ||
			item.StateDepth < 1 || item.StateDepth > payload.Config.MaxStateDepth ||
			item.Draws < 0 || item.Draws > payload.Config.MaxDrawsPerChunk ||
			item.Frame < 0 || len(item.Resources) != payload.Config.MaxSlots {
			return ErrBadSnapshot
		}
		for _, ref := range item.Resources {
			if strings.TrimSpace(ref.Name) == "" {
				if ref.Generation != 0 || ref.Kind != "" {
					return ErrBadSnapshot
				}
				continue
			}
			if ref.Generation == 0 {
				return ErrBadSnapshot
			}
			current, ok := resources[ref.Name]
			if !ok || current < ref.Generation {
				return ErrBadSnapshot
			}
		}

		switch item.Phase {
		case PhaseRecording:
			if item.Invalidated || item.SealSeq != 0 || item.SubmitSeq != 0 || item.Queue != "" || item.Reason != "" {
				return ErrBadSnapshot
			}
		case PhaseSealed:
			if item.Invalidated || item.SealSeq == 0 || item.SubmitSeq != 0 || item.Queue != "" || item.Reason != "" {
				return ErrBadSnapshot
			}
		case PhaseSubmitted:
			if item.Invalidated || item.SealSeq == 0 || item.SubmitSeq == 0 || item.SubmitSeq >= payload.NextSubmitSeq ||
				strings.TrimSpace(item.Queue) == "" || item.Draws == 0 || item.Reason != "" {
				return ErrBadSnapshot
			}
		case PhaseRetired:
			if item.Queue != "" {
				return ErrBadSnapshot
			}
			if item.Invalidated && strings.TrimSpace(item.Reason) == "" {
				return ErrBadSnapshot
			}
			if !item.Invalidated && item.Reason != "" {
				return ErrBadSnapshot
			}
		case PhaseInvalid:
			if !item.Invalidated || strings.TrimSpace(item.Reason) == "" || item.Queue != "" {
				return ErrBadSnapshot
			}
		default:
			return ErrBadSnapshot
		}
	}
	if payload.NextChunk <= maxSeq || payload.NextSealSeq <= maxSeal || payload.NextSubmitSeq <= maxSubmit {
		return ErrBadSnapshot
	}
	if frameChunkCount != payload.FrameChunks {
		return ErrBadSnapshot
	}

	expectedPendingChunks := make([]snapshotChunk, 0, len(payload.Pending))
	for _, item := range payload.Chunks {
		if item.Phase == PhaseSealed && item.Draws > 0 {
			expectedPendingChunks = append(expectedPendingChunks, item)
		}
	}
	sort.Slice(expectedPendingChunks, func(i, j int) bool {
		return expectedPendingChunks[i].SealSeq < expectedPendingChunks[j].SealSeq
	})
	if len(expectedPendingChunks) != len(payload.Pending) {
		return ErrBadSnapshot
	}
	for i, item := range expectedPendingChunks {
		if item.ID != payload.Pending[i] {
			return ErrBadSnapshot
		}
	}

	expectedSubmissions := make([]snapshotChunk, 0)
	for _, item := range payload.Chunks {
		if item.SubmitSeq != 0 {
			expectedSubmissions = append(expectedSubmissions, item)
		}
	}
	sort.Slice(expectedSubmissions, func(i, j int) bool {
		return expectedSubmissions[i].SubmitSeq < expectedSubmissions[j].SubmitSeq
	})
	if len(expectedSubmissions) != len(payload.SubmissionOrder) {
		return ErrBadSnapshot
	}
	for i, item := range expectedSubmissions {
		if item.ID != payload.SubmissionOrder[i] {
			return ErrBadSnapshot
		}
	}
	return nil
}

func buildRestoredState(payload snapshotPayload) *CommandChunkRecorder {
	restored := &CommandChunkRecorder{
		cfg:           payload.Config,
		frame:         payload.Frame,
		frameChunks:   payload.FrameChunks,
		nextChunk:     payload.NextChunk,
		nextSealSeq:   payload.NextSealSeq,
		nextSubmitSeq: payload.NextSubmitSeq,
		chunks:        make(map[ChunkID]*chunkRecord, len(payload.Chunks)),
		resources:     make(map[string]uint64, len(payload.Resources)),
		pending:       append([]ChunkID(nil), payload.Pending...),
		submitOrder:   append([]ChunkID(nil), payload.SubmissionOrder...),
	}
	for name, generation := range payload.Resources {
		restored.resources[name] = generation
	}
	for _, item := range payload.Chunks {
		restored.chunks[item.ID] = &chunkRecord{
			id:          item.ID,
			seq:         item.Seq,
			pass:        item.Pass,
			phase:       item.Phase,
			base:        item.Base,
			state:       item.State,
			stateDepth:  item.StateDepth,
			draws:       item.Draws,
			resources:   cloneResources(item.Resources),
			queue:       item.Queue,
			reason:      item.Reason,
			frame:       item.Frame,
			sealSeq:     item.SealSeq,
			submitSeq:   item.SubmitSeq,
			invalidated: item.Invalidated,
		}
	}
	return restored
}

// Restore replaces the recorder state from a snapshot payload.
func (r *CommandChunkRecorder) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(payload); err != nil {
		return ErrBadSnapshot
	}

	restored := buildRestoredState(payload)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = restored.cfg
	r.frame = restored.frame
	r.frameChunks = restored.frameChunks
	r.nextChunk = restored.nextChunk
	r.nextSealSeq = restored.nextSealSeq
	r.nextSubmitSeq = restored.nextSubmitSeq
	r.chunks = restored.chunks
	r.resources = restored.resources
	r.pending = restored.pending
	r.submitOrder = restored.submitOrder
	return nil
}
