package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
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

const (
	snapshotFormatVersion = 1
	snapshotMagic         = "RRAUDIT1"
	snapshotHeaderSize    = len(snapshotMagic) + sha256.Size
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

type representation struct {
	Validator string
	Size      int64
	Version   int
	Known     bool
}

type settlementRecord struct {
	RequestID    string
	Resource     string
	Version      int
	ChargedBytes int64
}

// RangeRequestAuditor keeps the per resource representation ledger and the
// range settlement cache.
type RangeRequestAuditor struct {
	cfg AuditorConfig

	mu              sync.RWMutex
	representations map[string]representation
	policies        map[string]RangePolicy
	stats           map[string]ResourceStats
	settlements     map[string]settlementRecord
	settlementOrder []string
	nextRequestID   uint64
}

// NewRangeRequestAuditor builds an empty auditor with the given limits.
func NewRangeRequestAuditor(cfg AuditorConfig) *RangeRequestAuditor {
	cfg = normalizeConfig(cfg)
	return &RangeRequestAuditor{
		cfg:             cfg,
		representations: make(map[string]representation),
		policies:        make(map[string]RangePolicy),
		stats:           make(map[string]ResourceStats),
		settlements:     make(map[string]settlementRecord),
		nextRequestID:   1,
	}
}

func normalizeConfig(cfg AuditorConfig) AuditorConfig {
	if cfg.MaxRangesPerRequest <= 0 {
		cfg.MaxRangesPerRequest = DefaultMaxRangesPerRequest
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if cfg.MaxCacheEntries <= 0 {
		cfg.MaxCacheEntries = DefaultMaxCacheEntries
	}
	if cfg.MaxRepresentations <= 0 {
		cfg.MaxRepresentations = DefaultMaxRepresentations
	}
	return cfg
}

// SetPolicy replaces the range policy of one resource.
func (a *RangeRequestAuditor) SetPolicy(resource string, p RangePolicy) error {
	if strings.TrimSpace(resource) == "" {
		return ErrUnknownResource
	}
	if p.MaxRanges <= 0 || p.MaxRanges > a.cfg.MaxRangesPerRequest {
		return ErrInvalidPolicy
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.policies[resource] = p
	return nil
}

// RegisterRepresentation records the validator and length of one resource.
func (a *RangeRequestAuditor) RegisterRepresentation(resource, validator string, size int64) error {
	if strings.TrimSpace(resource) == "" {
		return ErrUnknownResource
	}
	if strings.TrimSpace(validator) == "" || size < 0 {
		return ErrInvalidRepresentation
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	old, exists := a.representations[resource]
	if !exists && len(a.representations) >= a.cfg.MaxRepresentations {
		return ErrRepresentationLimit
	}

	version := 1
	if exists {
		version = old.Version + 1
	}
	a.representations[resource] = representation{
		Validator: validator,
		Size:      size,
		Version:   version,
		Known:     size > 0,
	}
	return nil
}

// ParseRange parses a Range header into written range parts.
func (a *RangeRequestAuditor) ParseRange(header string) ([]RangeSpec, error) {
	header = strings.TrimSpace(header)
	const prefix = "bytes="
	if !strings.HasPrefix(header, prefix) {
		return nil, ErrInvalidRange
	}

	body := header[len(prefix):]
	if body == "" {
		return nil, ErrInvalidRange
	}

	parts := strings.Split(body, ",")
	specs := make([]RangeSpec, 0, len(parts))
	for _, raw := range parts {
		part := strings.TrimSpace(raw)
		if part == "" {
			return nil, ErrInvalidRange
		}
		spec, err := parseRangePart(part)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	if len(specs) == 0 {
		return nil, ErrInvalidRange
	}
	return specs, nil
}

func parseRangePart(part string) (RangeSpec, error) {
	if strings.HasPrefix(part, "-") {
		suffixText := part[1:]
		if !isDecimal(suffixText) {
			return RangeSpec{}, ErrInvalidRange
		}
		suffix, err := strconv.ParseInt(suffixText, 10, 64)
		if err != nil || suffix <= 0 {
			return RangeSpec{}, ErrInvalidRange
		}
		return RangeSpec{Start: 0, End: -1, Suffix: suffix}, nil
	}

	dash := strings.IndexByte(part, '-')
	if dash < 0 || strings.IndexByte(part[dash+1:], '-') >= 0 {
		return RangeSpec{}, ErrInvalidRange
	}

	startText := part[:dash]
	endText := part[dash+1:]
	if !isDecimal(startText) || (endText != "" && !isDecimal(endText)) {
		return RangeSpec{}, ErrInvalidRange
	}

	start, err := strconv.ParseInt(startText, 10, 64)
	if err != nil {
		return RangeSpec{}, ErrInvalidRange
	}
	if endText == "" {
		return RangeSpec{Start: start, End: -1}, nil
	}
	end, err := strconv.ParseInt(endText, 10, 64)
	if err != nil || end < start {
		return RangeSpec{}, ErrInvalidRange
	}
	return RangeSpec{Start: start, End: end}, nil
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Normalize resolves suffix and open forms, clamps and merges the ranges.
func (a *RangeRequestAuditor) Normalize(specs []RangeSpec, size int64) ([]ByteRange, error) {
	if size <= 0 {
		return nil, ErrInvalidRepresentation
	}
	if len(specs) == 0 {
		return nil, ErrInvalidRange
	}

	resolved := make([]ByteRange, 0, len(specs))
	for _, spec := range specs {
		switch {
		case spec.Suffix > 0:
			start := int64(0)
			if spec.Suffix < size {
				start = size - spec.Suffix
			}
			resolved = append(resolved, ByteRange{Start: start, End: size - 1})
		case spec.Suffix < 0:
			return nil, ErrInvalidRange
		case spec.End == -1:
			if spec.Start < 0 {
				return nil, ErrInvalidRange
			}
			if spec.Start < size {
				resolved = append(resolved, ByteRange{Start: spec.Start, End: size - 1})
			}
		default:
			if spec.Start < 0 || spec.End < 0 || spec.End < spec.Start {
				return nil, ErrInvalidRange
			}
			if spec.Start < size {
				end := spec.End
				if end >= size {
					end = size - 1
				}
				resolved = append(resolved, ByteRange{Start: spec.Start, End: end})
			}
		}
	}

	if len(resolved) == 0 {
		return nil, ErrUnsatisfiableRange
	}
	return mergeByteRanges(resolved)
}

func normalizeClosedRanges(specs []RangeSpec) ([]ByteRange, error) {
	if len(specs) == 0 {
		return nil, ErrInvalidRange
	}
	ranges := make([]ByteRange, 0, len(specs))
	for _, spec := range specs {
		if spec.Suffix > 0 || (spec.Suffix == 0 && spec.End == -1) {
			return nil, ErrInvalidRepresentation
		}
		if spec.Suffix < 0 || spec.Start < 0 || spec.End < spec.Start {
			return nil, ErrInvalidRange
		}
		ranges = append(ranges, ByteRange{Start: spec.Start, End: spec.End})
	}
	return mergeByteRanges(ranges)
}

func mergeByteRanges(ranges []ByteRange) ([]ByteRange, error) {
	if len(ranges) == 0 {
		return nil, ErrUnsatisfiableRange
	}
	sorted := append([]ByteRange(nil), ranges...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].End < sorted[j].End
	})

	merged := make([]ByteRange, 0, len(sorted))
	for _, current := range sorted {
		if current.Start < 0 || current.End < current.Start {
			return nil, ErrInvalidRange
		}
		if len(merged) == 0 {
			merged = append(merged, current)
			continue
		}
		last := &merged[len(merged)-1]
		adjacent := last.End != math.MaxInt64 && current.Start == last.End+1
		if current.Start <= last.End || adjacent {
			if current.End > last.End {
				last.End = current.End
			}
			continue
		}
		merged = append(merged, current)
	}
	return merged, nil
}

func byteRangesSize(ranges []ByteRange) (int64, error) {
	var total int64
	for _, r := range ranges {
		if r.Start < 0 || r.End < r.Start {
			return 0, ErrInvalidRange
		}
		length := r.End - r.Start
		if length == math.MaxInt64 {
			return 0, ErrInvalidRange
		}
		length++
		if total > math.MaxInt64-length {
			return 0, ErrInvalidRange
		}
		total += length
	}
	return total, nil
}

// Evaluate parses, normalizes and judges one Range header for a resource.
func (a *RangeRequestAuditor) Evaluate(resource, validator, header string) (RangeDecision, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	rep, ok := a.representations[resource]
	if !ok {
		return RangeDecision{}, ErrUnknownResource
	}

	decision := RangeDecision{
		RequestID: a.requestIDLocked(),
		Resource:  resource,
		Version:   rep.Version,
		Validator: rep.Validator,
	}
	if strings.TrimSpace(validator) == "" {
		return a.rejectLocked(decision, "invalid validator", ErrInvalidRepresentation)
	}
	if validator != rep.Validator {
		decision.Status = RangeFull
		decision.Reason = "validator mismatch"
		decision.Ranges = nil
		decision.TotalBytes = 0
		a.acceptLocked(resource)
		return decision, nil
	}

	specs, err := a.ParseRange(header)
	if err != nil {
		return a.rejectLocked(decision, "invalid range header", err)
	}

	var ranges []ByteRange
	if rep.Known {
		ranges, err = a.Normalize(specs, rep.Size)
	} else {
		for _, spec := range specs {
			if spec.Suffix > 0 || (spec.Suffix == 0 && spec.End == -1) {
				return a.rejectLocked(decision, "unknown length", ErrInvalidRepresentation)
			}
		}
		ranges, err = normalizeClosedRanges(specs)
	}
	if err != nil {
		reason := "range not satisfiable"
		if errors.Is(err, ErrInvalidRange) {
			reason = "invalid range header"
		} else if !errors.Is(err, ErrUnsatisfiableRange) {
			reason = "invalid representation"
		}
		return a.rejectLocked(decision, reason, err)
	}

	total, err := byteRangesSize(ranges)
	if err != nil {
		return a.rejectLocked(decision, "invalid range", err)
	}
	decision.Ranges = ranges
	decision.TotalBytes = total

	maxRanges := a.maxRangesForLocked(resource)
	if len(ranges) > maxRanges {
		return a.rejectLocked(decision, "range count limit exceeded", ErrRangeLimit)
	}
	if total > a.cfg.MaxResponseBytes {
		return a.rejectLocked(decision, "response byte budget exceeded", ErrByteBudget)
	}

	decision.Status = RangeAccepted
	decision.Reason = "accepted"
	a.acceptLocked(resource)
	return decision, nil
}

func (a *RangeRequestAuditor) requestIDLocked() string {
	id := a.nextRequestID
	a.nextRequestID++
	if a.nextRequestID == 0 {
		a.nextRequestID = 1
	}
	return strconv.FormatUint(id, 10)
}

func (a *RangeRequestAuditor) maxRangesForLocked(resource string) int {
	limit := a.cfg.MaxRangesPerRequest
	if policy, ok := a.policies[resource]; ok && policy.MaxRanges > 0 && policy.MaxRanges < limit {
		limit = policy.MaxRanges
	}
	return limit
}

func (a *RangeRequestAuditor) rejectLocked(d RangeDecision, reason string, err error) (RangeDecision, error) {
	d.Status = RangeRejected
	d.Reason = reason
	stats := a.stats[d.Resource]
	stats.Requests++
	stats.Rejected++
	a.stats[d.Resource] = stats
	return d, err
}

func (a *RangeRequestAuditor) acceptLocked(resource string) {
	stats := a.stats[resource]
	stats.Requests++
	stats.Accepted++
	a.stats[resource] = stats
}

// Settle charges the union byte count of a decision exactly once.
func (a *RangeRequestAuditor) Settle(d RangeDecision) (Settlement, error) {
	if d.RequestID == "" {
		return Settlement{}, ErrInvalidRange
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if _, ok := a.settlements[d.RequestID]; ok {
		return Settlement{RequestID: d.RequestID, ChargedBytes: 0, Cached: true}, nil
	}

	charged := int64(0)
	if d.Status == RangeAccepted {
		var err error
		charged, err = settlementBytes(d)
		if err != nil {
			return Settlement{}, err
		}
	}

	record := settlementRecord{
		RequestID:    d.RequestID,
		Resource:     d.Resource,
		Version:      d.Version,
		ChargedBytes: charged,
	}
	a.settlements[d.RequestID] = record
	a.settlementOrder = append(a.settlementOrder, d.RequestID)
	for len(a.settlementOrder) > a.cfg.MaxCacheEntries {
		oldest := a.settlementOrder[0]
		a.settlementOrder = a.settlementOrder[1:]
		delete(a.settlements, oldest)
	}

	stats := a.stats[d.Resource]
	stats.ChargedBytes += charged
	stats.Settled++
	a.stats[d.Resource] = stats

	return Settlement{RequestID: d.RequestID, ChargedBytes: charged, Cached: false}, nil
}

func settlementBytes(d RangeDecision) (int64, error) {
	if len(d.Ranges) > 0 {
		merged, err := mergeByteRanges(d.Ranges)
		if err != nil {
			return 0, err
		}
		return byteRangesSize(merged)
	}
	if d.TotalBytes < 0 {
		return 0, ErrInvalidRange
	}
	return d.TotalBytes, nil
}

// Explain renders the per resource counters as one line.
func (a *RangeRequestAuditor) Explain(resource string) string {
	a.mu.RLock()
	stats := a.stats[resource]
	a.mu.RUnlock()
	return fmt.Sprintf("%s requests=%d accepted=%d rejected=%d charged=%d settled=%d",
		resource, stats.Requests, stats.Accepted, stats.Rejected, stats.ChargedBytes, stats.Settled)
}

type snapshotRepresentation struct {
	Resource  string `json:"resource"`
	Validator string `json:"validator"`
	Size      int64  `json:"size"`
	Version   int    `json:"version"`
	Known     bool   `json:"known"`
}

type snapshotPolicy struct {
	Resource  string `json:"resource"`
	MaxRanges int    `json:"max_ranges"`
}

type snapshotSettlement struct {
	RequestID    string `json:"request_id"`
	Resource     string `json:"resource"`
	Version      int    `json:"version"`
	ChargedBytes int64  `json:"charged_bytes"`
}

type snapshotStats struct {
	Resource     string `json:"resource"`
	Requests     int    `json:"requests"`
	Accepted     int    `json:"accepted"`
	Rejected     int    `json:"rejected"`
	ChargedBytes int64  `json:"charged_bytes"`
	Settled      int    `json:"settled"`
}

type snapshotPayload struct {
	FormatVersion   int                      `json:"format_version"`
	NextRequestID   uint64                   `json:"next_request_id"`
	Representations []snapshotRepresentation `json:"representations"`
	Policies        []snapshotPolicy         `json:"policies"`
	Settlements     []snapshotSettlement     `json:"settlements"`
	Stats           []snapshotStats          `json:"stats"`
}

// Snapshot serialises representations, policies, settlements and counters.
func (a *RangeRequestAuditor) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{
		FormatVersion:   snapshotFormatVersion,
		NextRequestID:   a.nextRequestID,
		Representations: make([]snapshotRepresentation, 0, len(a.representations)),
		Policies:        make([]snapshotPolicy, 0, len(a.policies)),
		Settlements:     make([]snapshotSettlement, 0, len(a.settlements)),
		Stats:           make([]snapshotStats, 0, len(a.stats)),
	}

	for resource, rep := range a.representations {
		payload.Representations = append(payload.Representations, snapshotRepresentation{
			Resource: resource, Validator: rep.Validator, Size: rep.Size,
			Version: rep.Version, Known: rep.Known,
		})
	}
	sort.Slice(payload.Representations, func(i, j int) bool {
		return payload.Representations[i].Resource < payload.Representations[j].Resource
	})

	for resource, policy := range a.policies {
		payload.Policies = append(payload.Policies, snapshotPolicy{
			Resource: resource, MaxRanges: policy.MaxRanges,
		})
	}
	sort.Slice(payload.Policies, func(i, j int) bool {
		return payload.Policies[i].Resource < payload.Policies[j].Resource
	})

	for _, requestID := range a.settlementOrder {
		record, ok := a.settlements[requestID]
		if !ok {
			continue
		}
		payload.Settlements = append(payload.Settlements, snapshotSettlement{
			RequestID: record.RequestID, Resource: record.Resource,
			Version: record.Version, ChargedBytes: record.ChargedBytes,
		})
	}

	for resource, stats := range a.stats {
		payload.Stats = append(payload.Stats, snapshotStats{
			Resource: resource, Requests: stats.Requests, Accepted: stats.Accepted,
			Rejected: stats.Rejected, ChargedBytes: stats.ChargedBytes, Settled: stats.Settled,
		})
	}
	sort.Slice(payload.Stats, func(i, j int) bool {
		return payload.Stats[i].Resource < payload.Stats[j].Resource
	})

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	out := make([]byte, 0, snapshotHeaderSize+len(body))
	out = append(out, snapshotMagic...)
	out = append(out, sum[:]...)
	out = append(out, body...)
	return out, nil
}

// Restore replaces the auditor state from a snapshot payload.
func (a *RangeRequestAuditor) Restore(data []byte) error {
	if len(data) < snapshotHeaderSize || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	expected := data[len(snapshotMagic):snapshotHeaderSize]
	body := data[snapshotHeaderSize:]
	sum := sha256.Sum256(body)
	if !bytes.Equal(expected, sum[:]) {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureEOF(decoder); err != nil {
		return ErrBadSnapshot
	}
	if payload.FormatVersion != snapshotFormatVersion || payload.NextRequestID == 0 {
		return ErrBadSnapshot
	}

	representations := make(map[string]representation, len(payload.Representations))
	if len(payload.Representations) > a.cfg.MaxRepresentations {
		return ErrBadSnapshot
	}
	for _, snap := range payload.Representations {
		if strings.TrimSpace(snap.Resource) == "" || strings.TrimSpace(snap.Validator) == "" || snap.Version <= 0 {
			return ErrBadSnapshot
		}
		if _, exists := representations[snap.Resource]; exists {
			return ErrBadSnapshot
		}
		if snap.Size < 0 || (snap.Known && snap.Size <= 0) || (!snap.Known && snap.Size != 0) {
			return ErrBadSnapshot
		}
		representations[snap.Resource] = representation{
			Validator: snap.Validator, Size: snap.Size, Version: snap.Version, Known: snap.Known,
		}
	}

	policies := make(map[string]RangePolicy, len(payload.Policies))
	for _, snap := range payload.Policies {
		if strings.TrimSpace(snap.Resource) == "" || snap.MaxRanges <= 0 || snap.MaxRanges > a.cfg.MaxRangesPerRequest {
			return ErrBadSnapshot
		}
		if _, exists := policies[snap.Resource]; exists {
			return ErrBadSnapshot
		}
		policies[snap.Resource] = RangePolicy{MaxRanges: snap.MaxRanges}
	}

	stats := make(map[string]ResourceStats, len(payload.Stats))
	for _, snap := range payload.Stats {
		if strings.TrimSpace(snap.Resource) == "" || snap.Requests < 0 || snap.Accepted < 0 ||
			snap.Rejected < 0 || snap.ChargedBytes < 0 || snap.Settled < 0 {
			return ErrBadSnapshot
		}
		if _, exists := stats[snap.Resource]; exists {
			return ErrBadSnapshot
		}
		stats[snap.Resource] = ResourceStats{
			Requests: snap.Requests, Accepted: snap.Accepted, Rejected: snap.Rejected,
			ChargedBytes: snap.ChargedBytes, Settled: snap.Settled,
		}
	}

	if len(payload.Settlements) > a.cfg.MaxCacheEntries {
		return ErrBadSnapshot
	}
	settlements := make(map[string]settlementRecord, len(payload.Settlements))
	settlementOrder := make([]string, 0, len(payload.Settlements))
	for _, snap := range payload.Settlements {
		if snap.RequestID == "" || strings.TrimSpace(snap.Resource) == "" || snap.ChargedBytes < 0 || snap.Version < 0 {
			return ErrBadSnapshot
		}
		if _, exists := settlements[snap.RequestID]; exists {
			return ErrBadSnapshot
		}
		if numeric, err := strconv.ParseUint(snap.RequestID, 10, 64); err == nil && numeric >= payload.NextRequestID {
			return ErrBadSnapshot
		}
		settlements[snap.RequestID] = settlementRecord{
			RequestID: snap.RequestID, Resource: snap.Resource,
			Version: snap.Version, ChargedBytes: snap.ChargedBytes,
		}
		settlementOrder = append(settlementOrder, snap.RequestID)
	}

	a.mu.Lock()
	a.representations = representations
	a.policies = policies
	a.stats = stats
	a.settlements = settlements
	a.settlementOrder = settlementOrder
	a.nextRequestID = payload.NextRequestID
	a.mu.Unlock()
	return nil
}

func ensureEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing snapshot data")
		}
		return err
	}
	return nil
}

// Stats reports the per resource counters.
func (a *RangeRequestAuditor) Stats(resource string) ResourceStats {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.stats[resource]
}
