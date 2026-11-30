package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig         = errors.New("invalid auditor config")
	ErrInvalidPolicy         = errors.New("invalid range policy")
	ErrInvalidRepresentation = errors.New("invalid representation")
	ErrUnknownResource       = errors.New("resource not registered")
	ErrRangeLimit            = errors.New("range count limit exceeded")
	ErrByteBudget            = errors.New("response byte budget exceeded")
	ErrInvalidRange          = errors.New("invalid range header")
	ErrUnsatisfiableRange    = errors.New("range not satisfiable")
	ErrRepresentationLimit   = errors.New("representation limit exceeded")
	ErrBadSnapshot           = errors.New("malformed snapshot payload")
)

// Decision status values reported by Evaluate.
const (
	RangeAccepted = "accepted"
	RangeRejected = "rejected"
	RangeFull     = "full"
)

// Defaults applied when the auditor configuration leaves a field unset.
const (
	DefaultMaxRangesPerRequest = 8
	DefaultMaxResponseBytes    = int64(1 << 20)
	DefaultMaxCacheEntries     = 64
	DefaultMaxRepresentations  = 32
)

// AuditorConfig carries the hard limits of one auditor.
type AuditorConfig struct {
	MaxRangesPerRequest int
	MaxResponseBytes    int64
	MaxCacheEntries     int
	MaxRepresentations  int
}

// RangePolicy overrides the range count limit for one resource.
type RangePolicy struct {
	MaxRanges int
}

// RangeSpec is one written part of a Range header. Suffix is greater than zero
// for the -N form; End is -1 for the open ended N- form.
type RangeSpec struct {
	Start  int64
	End    int64
	Suffix int64
}

// ByteRange is one closed, inclusive byte interval.
type ByteRange struct {
	Start int64
	End   int64
}

// RangeDecision is the outcome of one evaluated Range header.
type RangeDecision struct {
	RequestID  string
	Resource   string
	Version    int
	Validator  string
	Status     string
	Ranges     []ByteRange
	TotalBytes int64
	Reason     string
}

// Settlement is the accounting outcome of one decision.
type Settlement struct {
	RequestID    string
	ChargedBytes int64
	Cached       bool
}

// ResourceStats reports the per resource ledger counters.
type ResourceStats struct {
	Requests     int
	Accepted     int
	Rejected     int
	ChargedBytes int64
	Settled      int
}

// RangeRequestAuditor keeps the per resource representation ledger and the
// range settlement cache.
type RangeRequestAuditor struct {
	cfg AuditorConfig
}

// NewRangeRequestAuditor builds an empty auditor with the given limits.
func NewRangeRequestAuditor(cfg AuditorConfig) *RangeRequestAuditor {
	return &RangeRequestAuditor{cfg: cfg}
}

// SetPolicy replaces the range policy of one resource.
func (a *RangeRequestAuditor) SetPolicy(resource string, p RangePolicy) error {
	return errNotImplemented
}

// RegisterRepresentation records the validator and length of one resource.
func (a *RangeRequestAuditor) RegisterRepresentation(resource, validator string, size int64) error {
	return errNotImplemented
}

// ParseRange parses a Range header into written range parts.
func (a *RangeRequestAuditor) ParseRange(header string) ([]RangeSpec, error) {
	return nil, errNotImplemented
}

// Normalize resolves suffix and open forms, clamps and merges the ranges.
func (a *RangeRequestAuditor) Normalize(specs []RangeSpec, size int64) ([]ByteRange, error) {
	return nil, errNotImplemented
}

// Evaluate parses, normalizes and judges one Range header for a resource.
func (a *RangeRequestAuditor) Evaluate(resource, validator, header string) (RangeDecision, error) {
	return RangeDecision{}, errNotImplemented
}

// Settle charges the union byte count of a decision exactly once.
func (a *RangeRequestAuditor) Settle(d RangeDecision) (Settlement, error) {
	return Settlement{}, errNotImplemented
}

// Explain renders the per resource counters as one line.
func (a *RangeRequestAuditor) Explain(resource string) string {
	return ""
}

// Snapshot serialises representations, policies, settlements and counters.
func (a *RangeRequestAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the auditor state from a snapshot payload.
func (a *RangeRequestAuditor) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports the per resource counters.
func (a *RangeRequestAuditor) Stats(resource string) ResourceStats {
	return ResourceStats{}
}
