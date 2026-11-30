package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSession         = errors.New("invalid session")
	ErrInvalidOutput          = errors.New("invalid output index")
	ErrInvalidPayload         = errors.New("invalid payload bits")
	ErrDuplicateIssue         = errors.New("payload already issued for session output")
	ErrUnknownPayload         = errors.New("unknown payload")
	ErrSessionLimit           = errors.New("active session limit reached")
	ErrInvalidSegments        = errors.New("invalid segment count")
	ErrInsufficientRedundancy = errors.New("insufficient redundancy copies")
	ErrPlanMissing            = errors.New("segment plan missing")
	ErrFrameOutOfRange        = errors.New("frame index out of range")
	ErrInvalidStrength        = errors.New("invalid embed strength")
	ErrSegmentFull            = errors.New("segment embed slots exhausted")
	ErrConflictTie            = errors.New("conflict cannot be resolved")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
)

// Defaults applied when ForensicConfig leaves a field unset.
const (
	DefaultMaxPayloadBits      = 32
	DefaultMaxPerSegment       = 4
	DefaultMinRedundancy       = 3
	DefaultMaxActiveSessions   = 8
	DefaultMaxConflictRecords  = 16
	DefaultMaxFramesPerSegment = 1000
	DefaultMaxSegments         = 32
	DefaultMinConfidence       = 0.6
	MaxEmbedStrength           = 100

	sessionIdleTTL  = 30 * time.Minute
	snapshotFormat  = "forensic-mark-embedder"
	snapshotVersion = 1
)

// ForensicConfig carries the per embedder limits.
type ForensicConfig struct {
	MaxPayloadBits      int
	MaxPerSegment       int
	MinRedundancy       int
	MaxActiveSessions   int
	MaxConflictRecords  int
	MaxFramesPerSegment int
	MaxSegments         int
	MinConfidence       float64
}

// Payload is one forensic payload issued for a session output.
type Payload struct {
	ID         string
	Session    string
	Output     int
	Generation int
	Bits       []uint8
	Checksum   uint8
}

// SegmentMark is the embed plan of one segment.
type SegmentMark struct {
	Segment   int
	PayloadID string
	Positions []int
	Copies    int
}

// Vote is one extraction vote reported by a downstream detector.
type Vote struct {
	PayloadID  string
	Segment    int
	Position   int
	Confidence float64
	InFrame    bool
}

// ExtractReport is the outcome of one extraction batch.
type ExtractReport struct {
	PayloadID string
	Decided   bool
	Counted   int
	Required  int
	Conflict  bool
}

// ConflictRecord is one recorded payload conflict.
type ConflictRecord struct {
	Seq       int
	First     string
	Second    string
	EqualTies int
}

// PayloadState reports the ledger entry of one payload.
type PayloadState struct {
	Payload  Payload
	Segments int
	Embedded int
	Votes    int
	Decided  bool
}

type voteKey struct {
	segment  int
	position int
}

type sessionEntry struct {
	generation int
	expiresAt  time.Time
	outputs    map[int]string
}

type payloadEntry struct {
	payload Payload
	plan    []SegmentMark
	used    []int
	votes   map[voteKey]struct{}
}

type decision struct {
	winner string
	count  int
	tie    bool
	tieIDs []string
}

// ForensicMarkEmbedder plans forensic payloads, embeddings and extraction votes.
type ForensicMarkEmbedder struct {
	mu sync.Mutex

	cfg ForensicConfig

	payloads   map[string]*payloadEntry
	sessions   map[string]*sessionEntry
	generation map[string]int
	conflicts  []ConflictRecord

	nextPayloadSequence  uint64
	nextConflictSequence int
}

// NewForensicMarkEmbedder creates an embedder with the supplied limits.
func NewForensicMarkEmbedder(cfg ForensicConfig) *ForensicMarkEmbedder {
	e := &ForensicMarkEmbedder{cfg: normalizeConfig(cfg)}
	e.initLocked()
	return e
}

func normalizeConfig(cfg ForensicConfig) ForensicConfig {
	if cfg.MaxPayloadBits <= 0 {
		cfg.MaxPayloadBits = DefaultMaxPayloadBits
	}
	if cfg.MaxPerSegment <= 0 {
		cfg.MaxPerSegment = DefaultMaxPerSegment
	}
	if cfg.MinRedundancy <= 0 {
		cfg.MinRedundancy = DefaultMinRedundancy
	}
	if cfg.MaxActiveSessions <= 0 {
		cfg.MaxActiveSessions = DefaultMaxActiveSessions
	}
	if cfg.MaxConflictRecords <= 0 {
		cfg.MaxConflictRecords = DefaultMaxConflictRecords
	}
	if cfg.MaxFramesPerSegment <= 0 {
		cfg.MaxFramesPerSegment = DefaultMaxFramesPerSegment
	}
	if cfg.MaxSegments <= 0 {
		cfg.MaxSegments = DefaultMaxSegments
	}
	if cfg.MinConfidence <= 0 || math.IsNaN(cfg.MinConfidence) {
		cfg.MinConfidence = DefaultMinConfidence
	}
	return cfg
}

func (e *ForensicMarkEmbedder) initLocked() {
	if e.payloads == nil {
		e.cfg = normalizeConfig(e.cfg)
		e.payloads = make(map[string]*payloadEntry)
	}
	if e.sessions == nil {
		e.sessions = make(map[string]*sessionEntry)
	}
	if e.generation == nil {
		e.generation = make(map[string]int)
	}
}

func checksumBits(bits []uint8) uint8 {
	var sum uint8 = 0xa5
	for i, bit := range bits {
		sum ^= bit
		sum = (sum << 1) | (sum >> 7)
		sum ^= uint8((i*31 + 17) & 0xff)
	}
	return sum
}

func copyBits(bits []uint8) []uint8 {
	if bits == nil {
		return nil
	}
	return append([]uint8(nil), bits...)
}

func copyPayload(payload Payload) Payload {
	payload.Bits = copyBits(payload.Bits)
	return payload
}

func copyMarks(marks []SegmentMark) []SegmentMark {
	if marks == nil {
		return nil
	}
	out := make([]SegmentMark, len(marks))
	for i, mark := range marks {
		out[i] = mark
		out[i].Positions = append([]int(nil), mark.Positions...)
	}
	return out
}

func validBits(bits []uint8, limit int) bool {
	if len(bits) == 0 || len(bits) > limit {
		return false
	}
	for _, bit := range bits {
		if bit > 1 {
			return false
		}
	}
	return true
}

func (e *ForensicMarkEmbedder) pruneExpiredSessionsLocked(now time.Time) {
	for session, state := range e.sessions {
		if !state.expiresAt.IsZero() && !now.Before(state.expiresAt) {
			delete(e.sessions, session)
		}
	}
}

// IssuePayload allocates a payload for one session output.
func (e *ForensicMarkEmbedder) IssuePayload(session string, output int, bits []uint8) (Payload, error) {
	session = strings.TrimSpace(session)
	if session == "" {
		return Payload{}, ErrInvalidSession
	}
	if output < 0 {
		return Payload{}, ErrInvalidOutput
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	if !validBits(bits, e.cfg.MaxPayloadBits) {
		return Payload{}, ErrInvalidPayload
	}

	now := time.Now()
	e.pruneExpiredSessionsLocked(now)

	state, active := e.sessions[session]
	if active {
		if _, exists := state.outputs[output]; exists {
			return Payload{}, ErrDuplicateIssue
		}
	} else if len(e.sessions) >= e.cfg.MaxActiveSessions {
		return Payload{}, ErrSessionLimit
	}

	generation := e.generation[session] + 1
	if generation <= 0 {
		generation = 1
	}
	e.generation[session] = generation
	e.nextPayloadSequence++
	payloadID := fmt.Sprintf("fm-%016x", e.nextPayloadSequence)
	payloadBits := copyBits(bits)
	payload := Payload{
		ID:         payloadID,
		Session:    session,
		Output:     output,
		Generation: generation,
		Bits:       payloadBits,
		Checksum:   checksumBits(payloadBits),
	}

	e.payloads[payloadID] = &payloadEntry{
		payload: payload,
		votes:   make(map[voteKey]struct{}),
	}
	if !active {
		state = &sessionEntry{
			generation: generation,
			expiresAt:  now.Add(sessionIdleTTL),
			outputs:    make(map[int]string),
		}
		e.sessions[session] = state
	}
	state.generation = generation
	state.expiresAt = now.Add(sessionIdleTTL)
	state.outputs[output] = payloadID

	return copyPayload(payload), nil
}

// PlanSegments distributes one payload over the requested number of segments.
func (e *ForensicMarkEmbedder) PlanSegments(payloadID string, segments int) ([]SegmentMark, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	entry, ok := e.payloads[payloadID]
	if !ok {
		return nil, ErrUnknownPayload
	}
	if segments < 1 || segments > e.cfg.MaxSegments {
		return nil, ErrInvalidSegments
	}

	if len(entry.plan) == segments {
		return copyMarks(entry.plan), nil
	}

	if segments > math.MaxInt/e.cfg.MaxPerSegment {
		return nil, ErrInvalidSegments
	}
	totalCopies := segments * e.cfg.MaxPerSegment
	if totalCopies < e.cfg.MinRedundancy {
		return nil, ErrInsufficientRedundancy
	}
	positions := make([]int, e.cfg.MaxPerSegment)
	for i := range positions {
		positions[i] = i
	}

	marks := make([]SegmentMark, segments)
	for i := range marks {
		marks[i] = SegmentMark{
			Segment:   i,
			PayloadID: payloadID,
			Positions: append([]int(nil), positions...),
			Copies:    len(positions),
		}
	}
	entry.plan = marks
	entry.used = make([]int, segments)
	return copyMarks(marks), nil
}

// Embed records one embedded copy of a payload.
func (e *ForensicMarkEmbedder) Embed(payloadID string, segment, frame, strength int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	entry, ok := e.payloads[payloadID]
	if !ok {
		return ErrUnknownPayload
	}
	if len(entry.plan) == 0 || segment < 0 || segment >= len(entry.plan) {
		return ErrPlanMissing
	}
	if frame < 0 || frame >= e.cfg.MaxFramesPerSegment {
		return ErrFrameOutOfRange
	}
	if strength < 1 || strength > MaxEmbedStrength {
		return ErrInvalidStrength
	}

	capacity := len(entry.plan[segment].Positions)
	if entry.used[segment] >= capacity {
		return ErrSegmentFull
	}
	entry.used[segment]++
	return nil
}

func (e *ForensicMarkEmbedder) countVotesLocked(payloadID string) int {
	entry := e.payloads[payloadID]
	if entry == nil {
		return 0
	}
	return len(entry.votes)
}

func (e *ForensicMarkEmbedder) decisionLocked() decision {
	best := 0
	ids := make([]string, 0)
	for payloadID, entry := range e.payloads {
		count := len(entry.votes)
		if count == 0 || count < best {
			continue
		}
		if count > best {
			best = count
			ids = ids[:0]
		}
		ids = append(ids, payloadID)
	}

	if best == 0 || best < e.cfg.MinRedundancy {
		return decision{count: best}
	}
	sort.Strings(ids)
	if len(ids) > 1 {
		return decision{count: best, tie: true, tieIDs: ids}
	}
	return decision{winner: ids[0], count: best}
}

func (e *ForensicMarkEmbedder) addConflictLocked(first, second string, equalVotes int) {
	e.nextConflictSequence++
	record := ConflictRecord{
		Seq:       e.nextConflictSequence,
		First:     first,
		Second:    second,
		EqualTies: equalVotes,
	}
	e.conflicts = append(e.conflicts, record)
	if len(e.conflicts) > e.cfg.MaxConflictRecords {
		drop := len(e.conflicts) - e.cfg.MaxConflictRecords
		e.conflicts = append([]ConflictRecord(nil), e.conflicts[drop:]...)
	}
}

func (e *ForensicMarkEmbedder) recordTieLocked(ids []string, votes int) {
	if len(ids) < 2 {
		return
	}
	e.addConflictLocked(ids[0], ids[1], votes)
}

// Extract records extraction votes and reports the current decision.
func (e *ForensicMarkEmbedder) Extract(votes []Vote) (ExtractReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	newVotes := 0
	for _, vote := range votes {
		if !vote.InFrame || vote.Segment < 0 || vote.Position < 0 || math.IsNaN(vote.Confidence) || vote.Confidence < e.cfg.MinConfidence {
			continue
		}
		entry, ok := e.payloads[vote.PayloadID]
		if !ok {
			continue
		}
		if vote.Segment >= len(entry.plan) || !hasPlanPosition(entry.plan[vote.Segment], vote.Position) {
			continue
		}
		key := voteKey{segment: vote.Segment, position: vote.Position}
		if _, exists := entry.votes[key]; exists {
			continue
		}
		entry.votes[key] = struct{}{}
		newVotes++
	}

	decided := e.decisionLocked()
	report := ExtractReport{
		Counted:  decided.count,
		Required: e.cfg.MinRedundancy,
	}
	if decided.tie {
		report.Conflict = true
		if newVotes > 0 {
			e.recordTieLocked(decided.tieIDs, decided.count)
		}
		return report, nil
	}
	if decided.winner != "" {
		report.PayloadID = decided.winner
		report.Decided = true
	}
	return report, nil
}

func hasPlanPosition(mark SegmentMark, position int) bool {
	for _, planned := range mark.Positions {
		if planned == position {
			return true
		}
	}
	return false
}

// Verify reports whether the supplied bits match an issued payload.
func (e *ForensicMarkEmbedder) Verify(payloadID string, bits []uint8) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	entry, ok := e.payloads[payloadID]
	if !ok {
		return false, ErrUnknownPayload
	}
	stored := entry.payload
	if len(bits) != len(stored.Bits) || checksumBits(bits) != stored.Checksum {
		return false, nil
	}
	return bytes.Equal(bits, stored.Bits), nil
}

// Redundancy returns the number of embedded copies of a payload.
func (e *ForensicMarkEmbedder) Redundancy(payloadID string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	entry, ok := e.payloads[payloadID]
	if !ok {
		return 0, ErrUnknownPayload
	}
	total := 0
	for _, used := range entry.used {
		total += used
	}
	return total, nil
}

// ResolveConflict picks the payload with more verified votes.
func (e *ForensicMarkEmbedder) ResolveConflict(first, second string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	if _, ok := e.payloads[first]; !ok {
		return "", ErrUnknownPayload
	}
	if _, ok := e.payloads[second]; !ok {
		return "", ErrUnknownPayload
	}
	if first == second {
		return first, nil
	}

	firstVotes := e.countVotesLocked(first)
	secondVotes := e.countVotesLocked(second)
	if firstVotes > secondVotes {
		return first, nil
	}
	if secondVotes > firstVotes {
		return second, nil
	}
	if firstVotes >= e.cfg.MinRedundancy {
		if second < first {
			first, second = second, first
		}
		e.addConflictLocked(first, second, firstVotes)
	}
	return "", ErrConflictTie
}

// Conflicts returns a copy of the recorded conflict table.
func (e *ForensicMarkEmbedder) Conflicts() []ConflictRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	return append([]ConflictRecord(nil), e.conflicts...)
}

// Query reports the ledger entry of one payload.
func (e *ForensicMarkEmbedder) Query(payloadID string) (PayloadState, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	entry, ok := e.payloads[payloadID]
	if !ok {
		return PayloadState{}, ErrUnknownPayload
	}
	embedded := 0
	for _, used := range entry.used {
		embedded += used
	}
	current := e.decisionLocked()
	return PayloadState{
		Payload:  copyPayload(entry.payload),
		Segments: len(entry.plan),
		Embedded: embedded,
		Votes:    len(entry.votes),
		Decided:  current.winner == payloadID,
	}, nil
}

type snapshotVote struct {
	Segment  int `json:"segment"`
	Position int `json:"position"`
}

type snapshotPayload struct {
	Payload Payload        `json:"payload"`
	Plan    []SegmentMark  `json:"plan,omitempty"`
	Used    []int          `json:"used,omitempty"`
	Votes   []snapshotVote `json:"votes,omitempty"`
}

type snapshotOutput struct {
	Output    int    `json:"output"`
	PayloadID string `json:"payload_id"`
}

type snapshotSession struct {
	Session    string           `json:"session"`
	Generation int              `json:"generation"`
	ExpiresAt  time.Time        `json:"expires_at"`
	Outputs    []snapshotOutput `json:"outputs"`
}

type snapshotState struct {
	Config              ForensicConfig    `json:"config"`
	Payloads            []snapshotPayload `json:"payloads"`
	Sessions            []snapshotSession `json:"sessions"`
	Generations         map[string]int    `json:"generations"`
	Conflicts           []ConflictRecord  `json:"conflicts"`
	NextPayloadSequence uint64            `json:"next_payload_sequence"`
	NextConflictSeq     int               `json:"next_conflict_sequence"`
}

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

// Snapshot serializes the payload ledger.
func (e *ForensicMarkEmbedder) Snapshot() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.initLocked()

	state := snapshotState{
		Config:              e.cfg,
		Generations:         make(map[string]int, len(e.generation)),
		Conflicts:           append([]ConflictRecord(nil), e.conflicts...),
		NextPayloadSequence: e.nextPayloadSequence,
		NextConflictSeq:     e.nextConflictSequence,
	}
	for session, generation := range e.generation {
		state.Generations[session] = generation
	}

	payloadIDs := make([]string, 0, len(e.payloads))
	for payloadID := range e.payloads {
		payloadIDs = append(payloadIDs, payloadID)
	}
	sort.Strings(payloadIDs)
	for _, payloadID := range payloadIDs {
		entry := e.payloads[payloadID]
		sp := snapshotPayload{
			Payload: copyPayload(entry.payload),
			Plan:    copyMarks(entry.plan),
			Used:    append([]int(nil), entry.used...),
		}
		for key := range entry.votes {
			sp.Votes = append(sp.Votes, snapshotVote{Segment: key.segment, Position: key.position})
		}
		sort.Slice(sp.Votes, func(i, j int) bool {
			if sp.Votes[i].Segment != sp.Votes[j].Segment {
				return sp.Votes[i].Segment < sp.Votes[j].Segment
			}
			return sp.Votes[i].Position < sp.Votes[j].Position
		})
		state.Payloads = append(state.Payloads, sp)
	}

	sessions := make([]string, 0, len(e.sessions))
	for session := range e.sessions {
		sessions = append(sessions, session)
	}
	sort.Strings(sessions)
	for _, session := range sessions {
		entry := e.sessions[session]
		ss := snapshotSession{
			Session:    session,
			Generation: entry.generation,
			ExpiresAt:  entry.expiresAt,
		}
		outputs := make([]int, 0, len(entry.outputs))
		for output := range entry.outputs {
			outputs = append(outputs, output)
		}
		sort.Ints(outputs)
		for _, output := range outputs {
			ss.Outputs = append(ss.Outputs, snapshotOutput{Output: output, PayloadID: entry.outputs[output]})
		}
		state.Sessions = append(state.Sessions, ss)
	}

	rawState, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawState)
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    rawState,
	}
	return json.Marshal(envelope)
}

func invalidSnapshot() error {
	return ErrBadSnapshot
}

func validateSnapshotState(state snapshotState) (snapshotState, error) {
	state.Config = normalizeConfig(state.Config)
	cfg := state.Config
	if (state.NextPayloadSequence == 0 && len(state.Payloads) > 0) || state.NextConflictSeq < 0 {
		return snapshotState{}, invalidSnapshot()
	}
	if len(state.Conflicts) > cfg.MaxConflictRecords {
		return snapshotState{}, invalidSnapshot()
	}
	for i := 1; i < len(state.Conflicts); i++ {
		if state.Conflicts[i].Seq <= state.Conflicts[i-1].Seq {
			return snapshotState{}, invalidSnapshot()
		}
	}
	if len(state.Conflicts) > 0 && state.NextConflictSeq < state.Conflicts[len(state.Conflicts)-1].Seq {
		return snapshotState{}, invalidSnapshot()
	}

	payloads := make(map[string]struct{}, len(state.Payloads))
	for _, sp := range state.Payloads {
		payload := sp.Payload
		if payload.ID == "" || strings.TrimSpace(payload.Session) == "" || payload.Output < 0 || payload.Generation <= 0 {
			return snapshotState{}, invalidSnapshot()
		}
		if !validBits(payload.Bits, cfg.MaxPayloadBits) || payload.Checksum != checksumBits(payload.Bits) {
			return snapshotState{}, invalidSnapshot()
		}
		if _, duplicate := payloads[payload.ID]; duplicate {
			return snapshotState{}, invalidSnapshot()
		}
		payloads[payload.ID] = struct{}{}

		if len(sp.Plan) > cfg.MaxSegments || len(sp.Used) > cfg.MaxSegments {
			return snapshotState{}, invalidSnapshot()
		}
		if len(sp.Plan) == 0 && len(sp.Used) != 0 {
			return snapshotState{}, invalidSnapshot()
		}
		if len(sp.Plan) > 0 && len(sp.Used) != len(sp.Plan) {
			return snapshotState{}, invalidSnapshot()
		}
		for i, mark := range sp.Plan {
			if mark.Segment != i || mark.PayloadID != payload.ID || len(mark.Positions) > cfg.MaxPerSegment || mark.Copies != len(mark.Positions) {
				return snapshotState{}, invalidSnapshot()
			}
			if sp.Used[i] < 0 || sp.Used[i] > len(mark.Positions) {
				return snapshotState{}, invalidSnapshot()
			}
		}
		seenVotes := make(map[snapshotVote]struct{})
		for _, vote := range sp.Votes {
			if vote.Segment < 0 || vote.Position < 0 {
				return snapshotState{}, invalidSnapshot()
			}
			if vote.Segment >= len(sp.Plan) || !hasPlanPosition(sp.Plan[vote.Segment], vote.Position) {
				return snapshotState{}, invalidSnapshot()
			}
			if _, duplicate := seenVotes[vote]; duplicate {
				return snapshotState{}, invalidSnapshot()
			}
			seenVotes[vote] = struct{}{}
		}
	}

	if len(state.Sessions) > cfg.MaxActiveSessions {
		return snapshotState{}, invalidSnapshot()
	}
	seenSessions := make(map[string]struct{}, len(state.Sessions))
	usedPayloads := make(map[string]struct{})
	for _, session := range state.Sessions {
		if strings.TrimSpace(session.Session) == "" || session.Generation <= 0 {
			return snapshotState{}, invalidSnapshot()
		}
		if _, duplicate := seenSessions[session.Session]; duplicate {
			return snapshotState{}, invalidSnapshot()
		}
		seenSessions[session.Session] = struct{}{}
		if generation := state.Generations[session.Session]; generation < session.Generation {
			return snapshotState{}, invalidSnapshot()
		}
		seenOutputs := make(map[int]struct{}, len(session.Outputs))
		for _, output := range session.Outputs {
			if output.Output < 0 {
				return snapshotState{}, invalidSnapshot()
			}
			if _, duplicate := seenOutputs[output.Output]; duplicate {
				return snapshotState{}, invalidSnapshot()
			}
			seenOutputs[output.Output] = struct{}{}
			if _, ok := payloads[output.PayloadID]; !ok {
				return snapshotState{}, invalidSnapshot()
			}
			if _, duplicate := usedPayloads[output.PayloadID]; duplicate {
				return snapshotState{}, invalidSnapshot()
			}
			usedPayloads[output.PayloadID] = struct{}{}
		}
	}
	for _, sp := range state.Payloads {
		if sessionGeneration := state.Generations[sp.Payload.Session]; sessionGeneration < sp.Payload.Generation {
			return snapshotState{}, invalidSnapshot()
		}
	}
	return state, nil
}

// Restore replaces the embedder state from a snapshot payload.
func (e *ForensicMarkEmbedder) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || envelope.Version != snapshotVersion {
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
	state, err := validateSnapshotState(state)
	if err != nil {
		return ErrBadSnapshot
	}

	payloads := make(map[string]*payloadEntry, len(state.Payloads))
	for _, sp := range state.Payloads {
		entry := &payloadEntry{
			payload: copyPayload(sp.Payload),
			plan:    copyMarks(sp.Plan),
			used:    append([]int(nil), sp.Used...),
			votes:   make(map[voteKey]struct{}, len(sp.Votes)),
		}
		for _, vote := range sp.Votes {
			entry.votes[voteKey{segment: vote.Segment, position: vote.Position}] = struct{}{}
		}
		payloads[entry.payload.ID] = entry
	}
	sessions := make(map[string]*sessionEntry, len(state.Sessions))
	for _, ss := range state.Sessions {
		entry := &sessionEntry{
			generation: ss.Generation,
			expiresAt:  ss.ExpiresAt,
			outputs:    make(map[int]string, len(ss.Outputs)),
		}
		for _, output := range ss.Outputs {
			entry.outputs[output.Output] = output.PayloadID
		}
		sessions[ss.Session] = entry
	}
	generations := make(map[string]int, len(state.Generations))
	for session, generation := range state.Generations {
		generations[session] = generation
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg = state.Config
	e.payloads = payloads
	e.sessions = sessions
	e.generation = generations
	e.conflicts = append([]ConflictRecord(nil), state.Conflicts...)
	e.nextPayloadSequence = state.NextPayloadSequence
	e.nextConflictSequence = state.NextConflictSeq
	return nil
}
