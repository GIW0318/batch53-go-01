package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidDomain      = errors.New("invalid stream domain")
	ErrInvalidOwner       = errors.New("invalid stream owner")
	ErrInvalidCount       = errors.New("invalid draw count")
	ErrInvalidCap         = errors.New("invalid draw cap")
	ErrInvalidLabel       = errors.New("invalid checkpoint label")
	ErrStreamNotFound     = errors.New("stream not found")
	ErrStreamInvalid      = errors.New("stream invalidated by rollback")
	ErrStreamCap          = errors.New("stream limit reached")
	ErrDrawCapReached     = errors.New("draw cap reached")
	ErrCheckpointNotFound = errors.New("checkpoint not found")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// StreamID identifies one random stream.
type StreamID string

// CheckpointID identifies one checkpoint of the result streams.
type CheckpointID string

// Well known stream domains. Battle, loot and spawn are result streams;
// presentation streams never take part in a rollback.
const (
	DomainBattle       = "battle"
	DomainLoot         = "loot"
	DomainSpawn        = "spawn"
	DomainPresentation = "presentation"
)

// StreamInfo is the registry visible description of a stream.
type StreamInfo struct {
	ID      StreamID
	Domain  string
	Owner   string
	Parent  StreamID
	Counter uint64
	Draws   int
}

// StreamState is the detailed state of a single stream.
type StreamState struct {
	ID      StreamID
	Domain  string
	Owner   string
	Counter uint64
	Draws   int
	DrawCap int
	Invalid bool
}

type randomStream struct {
	id      StreamID
	domain  string
	owner   string
	parent  StreamID
	seed    uint64
	counter uint64
	draws   int
	drawCap int
	invalid bool
}

type checkpointStreamState struct {
	counter uint64
	draws   int
}

type checkpointState struct {
	id      CheckpointID
	label   string
	streams map[StreamID]checkpointStreamState
}

// StreamRegistry stores streams, counters, checkpoints and invalidation marks.
type StreamRegistry struct {
	mu sync.RWMutex

	maxStreams int

	nextStreamSeq uint64
	streams       map[StreamID]*randomStream

	nextCheckpointSeq uint64
	checkpoints       map[CheckpointID]*checkpointState
}

// NewStreamRegistry builds an empty registry with the given stream limit.
func NewStreamRegistry(maxStreams int) *StreamRegistry {
	if maxStreams < 0 {
		maxStreams = 0
	}
	return &StreamRegistry{
		maxStreams:  maxStreams,
		streams:     make(map[StreamID]*randomStream),
		checkpoints: make(map[CheckpointID]*checkpointState),
	}
}

// OpenStream creates an independent random stream for a domain and owner.
func (r *StreamRegistry) OpenStream(domain, owner string, seed uint64) (StreamID, error) {
	if strings.TrimSpace(domain) == "" {
		return "", ErrInvalidDomain
	}
	if strings.TrimSpace(owner) == "" {
		return "", ErrInvalidOwner
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.streams) >= r.maxStreams {
		return "", ErrStreamCap
	}

	seq := r.nextStreamSeq + 1
	id := streamIDForSeq(seq)
	streamSeed := mix64(seed ^ mix64(seq) ^ openSeedSalt)
	r.streams[id] = &randomStream{
		id:     id,
		domain: domain,
		owner:  owner,
		seed:   streamSeed,
	}
	r.nextStreamSeq = seq
	return id, nil
}

// Fork creates a child stream without advancing the parent position.
func (r *StreamRegistry) Fork(parent StreamID, childDomain string) (StreamID, error) {
	if strings.TrimSpace(childDomain) == "" {
		return "", ErrInvalidDomain
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	parentStream, ok := r.streams[parent]
	if !ok {
		return "", ErrStreamNotFound
	}
	if parentStream.invalid {
		return "", ErrStreamInvalid
	}
	if len(r.streams) >= r.maxStreams {
		return "", ErrStreamCap
	}

	seq := r.nextStreamSeq + 1
	id := streamIDForSeq(seq)
	r.streams[id] = &randomStream{
		id:     id,
		domain: childDomain,
		owner:  parentStream.owner,
		parent: parent,
		seed:   mix64(parentStream.seed ^ mix64(seq) ^ forkSeedSalt),
	}
	r.nextStreamSeq = seq
	return id, nil
}

// Draw returns n values and advances the stream counter by n.
func (r *StreamRegistry) Draw(stream StreamID, n int) ([]uint64, error) {
	if n <= 0 {
		return nil, ErrInvalidCount
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	s, ok := r.streams[stream]
	if !ok {
		return nil, ErrStreamNotFound
	}
	if s.invalid {
		return nil, ErrStreamInvalid
	}
	if s.drawCap > 0 {
		capValue := uint64(s.drawCap)
		if s.counter >= capValue || uint64(n) > capValue-s.counter {
			return nil, ErrDrawCapReached
		}
	}
	if uint64(n) > ^uint64(0)-s.counter {
		return nil, ErrDrawCapReached
	}

	start := s.counter
	values := make([]uint64, n)
	for i := range values {
		values[i] = streamValue(s.seed, start+uint64(i))
	}
	s.counter = start + uint64(n)
	s.draws++
	return values, nil
}

// DrawIntn returns one value in [0,n) and advances the stream by one.
func (r *StreamRegistry) DrawIntn(stream StreamID, n int) (int, error) {
	if n <= 0 {
		return 0, ErrInvalidCount
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	s, ok := r.streams[stream]
	if !ok {
		return 0, ErrStreamNotFound
	}
	if s.invalid {
		return 0, ErrStreamInvalid
	}
	if s.drawCap > 0 && s.counter >= uint64(s.drawCap) {
		return 0, ErrDrawCapReached
	}

	raw := streamValue(s.seed, s.counter)
	s.counter++
	s.draws++
	if n == 1 {
		return 0, nil
	}
	return int(raw % uint64(n)), nil
}

// Checkpoint records the counters and the set of the result streams.
func (r *StreamRegistry) Checkpoint(label string) (CheckpointID, error) {
	if strings.TrimSpace(label) == "" {
		return "", ErrInvalidLabel
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	seq := r.nextCheckpointSeq + 1
	id := checkpointIDForSeq(seq)
	snapshot := make(map[StreamID]checkpointStreamState)
	for streamID, s := range r.streams {
		if s.invalid || s.domain == DomainPresentation {
			continue
		}
		snapshot[streamID] = checkpointStreamState{
			counter: s.counter,
			draws:   s.draws,
		}
	}
	r.checkpoints[id] = &checkpointState{
		id:      id,
		label:   label,
		streams: snapshot,
	}
	r.nextCheckpointSeq = seq
	return id, nil
}

// Rollback restores the result streams covered by the checkpoint.
func (r *StreamRegistry) Rollback(checkpoint CheckpointID) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	cp, ok := r.checkpoints[checkpoint]
	if !ok {
		return ErrCheckpointNotFound
	}

	for streamID, s := range r.streams {
		if s.domain == DomainPresentation {
			continue
		}
		if s.invalid {
			continue
		}
		if saved, exists := cp.streams[streamID]; exists {
			s.counter = saved.counter
			s.draws = saved.draws
			continue
		}
		s.invalid = true
	}
	return nil
}

// Release drops a stream from the registry.
func (r *StreamRegistry) Release(stream StreamID) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.streams[stream]; !ok {
		return ErrStreamNotFound
	}
	delete(r.streams, stream)
	return nil
}

// State reports the detailed state of one stream.
func (r *StreamRegistry) State(stream StreamID) (StreamState, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	s, ok := r.streams[stream]
	if !ok {
		return StreamState{}, ErrStreamNotFound
	}
	if s.invalid {
		return StreamState{}, ErrStreamInvalid
	}
	return StreamState{
		ID:      s.id,
		Domain:  s.domain,
		Owner:   s.owner,
		Counter: s.counter,
		Draws:   s.draws,
		DrawCap: s.drawCap,
		Invalid: false,
	}, nil
}

// Streams lists the streams of a domain ordered by identifier.
func (r *StreamRegistry) Streams(domain string) ([]StreamInfo, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	list := make([]StreamInfo, 0)
	for _, s := range r.streams {
		if s.domain != domain {
			continue
		}
		list = append(list, StreamInfo{
			ID:      s.id,
			Domain:  s.domain,
			Owner:   s.owner,
			Parent:  s.parent,
			Counter: s.counter,
			Draws:   s.draws,
		})
	}
	sort.Slice(list, func(i, j int) bool {
		return string(list[i].ID) < string(list[j].ID)
	})
	return list, nil
}

// SetDrawCap limits how many values a stream may produce in total.
func (r *StreamRegistry) SetDrawCap(stream StreamID, max int) error {
	if max <= 0 {
		return ErrInvalidCap
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	s, ok := r.streams[stream]
	if !ok {
		return ErrStreamNotFound
	}
	if s.invalid {
		return ErrStreamInvalid
	}
	s.drawCap = max
	return nil
}

const (
	snapshotMagic   = "gsb.random-stream-registry"
	snapshotVersion = 1

	openSeedSalt uint64 = 0xD1B54A32D192ED03
	forkSeedSalt uint64 = 0x94D049BB133111EB
	mixGamma     uint64 = 0x9E3779B97F4A7C15
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type snapshotStream struct {
	ID      string `json:"id"`
	Domain  string `json:"domain"`
	Owner   string `json:"owner"`
	Parent  string `json:"parent,omitempty"`
	Seed    uint64 `json:"seed"`
	Counter uint64 `json:"counter"`
	Draws   int    `json:"draws"`
	DrawCap int    `json:"draw_cap"`
	Invalid bool   `json:"invalid"`
}

type snapshotCheckpointStream struct {
	ID      string `json:"id"`
	Counter uint64 `json:"counter"`
	Draws   int    `json:"draws"`
}

type snapshotCheckpoint struct {
	ID      string                     `json:"id"`
	Label   string                     `json:"label"`
	Streams []snapshotCheckpointStream `json:"streams"`
}

type snapshotState struct {
	NextStreamSeq     uint64               `json:"next_stream_seq"`
	NextCheckpointSeq uint64               `json:"next_checkpoint_seq"`
	Streams           []snapshotStream     `json:"streams"`
	Checkpoints       []snapshotCheckpoint `json:"checkpoints"`
}

// Snapshot serialises streams, counters, checkpoints and invalidation marks.
func (r *StreamRegistry) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	streamIDs := make([]StreamID, 0, len(r.streams))
	for id := range r.streams {
		streamIDs = append(streamIDs, id)
	}
	sort.Slice(streamIDs, func(i, j int) bool {
		return string(streamIDs[i]) < string(streamIDs[j])
	})

	state := snapshotState{
		NextStreamSeq:     r.nextStreamSeq,
		NextCheckpointSeq: r.nextCheckpointSeq,
		Streams:           make([]snapshotStream, 0, len(streamIDs)),
	}
	for _, id := range streamIDs {
		s := r.streams[id]
		state.Streams = append(state.Streams, snapshotStream{
			ID:      string(s.id),
			Domain:  s.domain,
			Owner:   s.owner,
			Parent:  string(s.parent),
			Seed:    s.seed,
			Counter: s.counter,
			Draws:   s.draws,
			DrawCap: s.drawCap,
			Invalid: s.invalid,
		})
	}

	checkpointIDs := make([]CheckpointID, 0, len(r.checkpoints))
	for id := range r.checkpoints {
		checkpointIDs = append(checkpointIDs, id)
	}
	sort.Slice(checkpointIDs, func(i, j int) bool {
		return string(checkpointIDs[i]) < string(checkpointIDs[j])
	})

	state.Checkpoints = make([]snapshotCheckpoint, 0, len(checkpointIDs))
	for _, id := range checkpointIDs {
		cp := r.checkpoints[id]
		refs := make([]snapshotCheckpointStream, 0, len(cp.streams))
		for streamID, saved := range cp.streams {
			refs = append(refs, snapshotCheckpointStream{
				ID:      string(streamID),
				Counter: saved.counter,
				Draws:   saved.draws,
			})
		}
		sort.Slice(refs, func(i, j int) bool {
			return refs[i].ID < refs[j].ID
		})
		state.Checkpoints = append(state.Checkpoints, snapshotCheckpoint{
			ID:      string(cp.id),
			Label:   cp.label,
			Streams: refs,
		})
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the registry from a snapshot payload.
func (r *StreamRegistry) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}
	if len(state.Streams) > r.maxStreams {
		return ErrBadSnapshot
	}

	streams := make(map[StreamID]*randomStream, len(state.Streams))
	var maxStreamSeq uint64
	for _, saved := range state.Streams {
		id := StreamID(saved.ID)
		seq, ok := streamSeqFromID(id)
		if !ok || seq == 0 {
			return ErrBadSnapshot
		}
		if _, exists := streams[id]; exists {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(saved.Domain) == "" || strings.TrimSpace(saved.Owner) == "" {
			return ErrBadSnapshot
		}
		if saved.Draws < 0 || saved.DrawCap < 0 {
			return ErrBadSnapshot
		}
		streams[id] = &randomStream{
			id:      id,
			domain:  saved.Domain,
			owner:   saved.Owner,
			parent:  StreamID(saved.Parent),
			seed:    saved.Seed,
			counter: saved.Counter,
			draws:   saved.Draws,
			drawCap: saved.DrawCap,
			invalid: saved.Invalid,
		}
		if seq > maxStreamSeq {
			maxStreamSeq = seq
		}
	}
	if state.NextStreamSeq < maxStreamSeq {
		return ErrBadSnapshot
	}

	checkpoints := make(map[CheckpointID]*checkpointState, len(state.Checkpoints))
	var maxCheckpointSeq uint64
	for _, saved := range state.Checkpoints {
		id := CheckpointID(saved.ID)
		seq, ok := checkpointSeqFromID(id)
		if !ok || seq == 0 {
			return ErrBadSnapshot
		}
		if _, exists := checkpoints[id]; exists {
			return ErrBadSnapshot
		}
		if strings.TrimSpace(saved.Label) == "" {
			return ErrBadSnapshot
		}
		refs := make(map[StreamID]checkpointStreamState, len(saved.Streams))
		for _, ref := range saved.Streams {
			streamID := StreamID(ref.ID)
			if _, ok := streamSeqFromID(streamID); !ok {
				return ErrBadSnapshot
			}
			if _, exists := refs[streamID]; exists {
				return ErrBadSnapshot
			}
			if ref.Draws < 0 {
				return ErrBadSnapshot
			}
			refs[streamID] = checkpointStreamState{
				counter: ref.Counter,
				draws:   ref.Draws,
			}
		}
		checkpoints[id] = &checkpointState{
			id:      id,
			label:   saved.Label,
			streams: refs,
		}
		if seq > maxCheckpointSeq {
			maxCheckpointSeq = seq
		}
	}
	if state.NextCheckpointSeq < maxCheckpointSeq {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextStreamSeq = state.NextStreamSeq
	r.streams = streams
	r.nextCheckpointSeq = state.NextCheckpointSeq
	r.checkpoints = checkpoints
	return nil
}

func streamIDForSeq(seq uint64) StreamID {
	return StreamID(fmt.Sprintf("s%016x", seq))
}

func checkpointIDForSeq(seq uint64) CheckpointID {
	return CheckpointID(fmt.Sprintf("c%016x", seq))
}

func streamSeqFromID(id StreamID) (uint64, bool) {
	return seqFromID(string(id), 's')
}

func checkpointSeqFromID(id CheckpointID) (uint64, bool) {
	return seqFromID(string(id), 'c')
}

func seqFromID(id string, prefix byte) (uint64, bool) {
	if len(id) != 17 || id[0] != prefix {
		return 0, false
	}
	var seq uint64
	for i := 1; i < len(id); i++ {
		c := id[i]
		var digit uint64
		switch {
		case c >= '0' && c <= '9':
			digit = uint64(c - '0')
		case c >= 'a' && c <= 'f':
			digit = uint64(c-'a') + 10
		default:
			return 0, false
		}
		seq = seq*16 + digit
	}
	return seq, true
}

func mix64(x uint64) uint64 {
	x += mixGamma
	x = (x ^ (x >> 30)) * 0xBF58476D1CE4E5B9
	x = (x ^ (x >> 27)) * 0x94D049BB133111EB
	return x ^ (x >> 31)
}

func streamValue(seed, index uint64) uint64 {
	return mix64(seed ^ mix64(index+1))
}
