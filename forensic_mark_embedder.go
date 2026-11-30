package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// ForensicMarkEmbedder plans forensic payloads, embeddings and extraction votes.
type ForensicMarkEmbedder struct {
	cfg ForensicConfig
}

// NewForensicMarkEmbedder creates an embedder with the supplied limits.
func NewForensicMarkEmbedder(cfg ForensicConfig) *ForensicMarkEmbedder {
	return &ForensicMarkEmbedder{cfg: cfg}
}

// IssuePayload allocates a payload for one session output.
func (e *ForensicMarkEmbedder) IssuePayload(session string, output int, bits []uint8) (Payload, error) {
	return Payload{}, errNotImplemented
}

// PlanSegments distributes one payload over the requested number of segments.
func (e *ForensicMarkEmbedder) PlanSegments(payloadID string, segments int) ([]SegmentMark, error) {
	return nil, errNotImplemented
}

// Embed records one embedded copy of a payload.
func (e *ForensicMarkEmbedder) Embed(payloadID string, segment, frame, strength int) error {
	return errNotImplemented
}

// Extract records extraction votes and reports the current decision.
func (e *ForensicMarkEmbedder) Extract(votes []Vote) (ExtractReport, error) {
	return ExtractReport{}, errNotImplemented
}

// Verify reports whether the supplied bits match an issued payload.
func (e *ForensicMarkEmbedder) Verify(payloadID string, bits []uint8) (bool, error) {
	return false, errNotImplemented
}

// Redundancy returns the number of embedded copies of a payload.
func (e *ForensicMarkEmbedder) Redundancy(payloadID string) (int, error) {
	return 0, errNotImplemented
}

// ResolveConflict picks the payload with more verified votes.
func (e *ForensicMarkEmbedder) ResolveConflict(first, second string) (string, error) {
	return "", errNotImplemented
}

// Conflicts returns a copy of the recorded conflict table.
func (e *ForensicMarkEmbedder) Conflicts() []ConflictRecord {
	return nil
}

// Query reports the ledger entry of one payload.
func (e *ForensicMarkEmbedder) Query(payloadID string) (PayloadState, error) {
	return PayloadState{}, errNotImplemented
}

// Snapshot serializes the payload ledger.
func (e *ForensicMarkEmbedder) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the embedder state from a snapshot payload.
func (e *ForensicMarkEmbedder) Restore(data []byte) error {
	return errNotImplemented
}
