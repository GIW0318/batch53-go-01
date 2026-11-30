package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSubject    = errors.New("invalid subject")
	ErrInvalidSource     = errors.New("invalid source declaration")
	ErrDuplicateSource   = errors.New("duplicate source")
	ErrSourceNotFound    = errors.New("source not found")
	ErrSourceLimit       = errors.New("source limit reached")
	ErrSourceUnavailable = errors.New("source already unavailable")
	ErrInvalidRequest    = errors.New("invalid aggregate request")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds size limit")
)

// Source states reported by Sources.
const (
	SourceStateActive  = "active"
	SourceStateRetired = "retired"
)

// Per source outcomes recorded for every aggregation.
const (
	OutcomeOK       = "ok"
	OutcomeTimeout  = "timeout"
	OutcomeRejected = "rejected"
	OutcomeError    = "error"
	OutcomeRetired  = "retired"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultSourceLimit   = 8
	DefaultCacheLimit    = 32
	DefaultSourceTimeout = 200 * time.Millisecond
	DefaultSnapshotLimit = 64 * 1024
)

// MergerConfig carries the federation wide limits.
type MergerConfig struct {
	SourceLimit   int
	CacheLimit    int
	SourceTimeout time.Duration
	SnapshotLimit int
}

// SourceSpec is the declaration of one identity attribute provider.
type SourceSpec struct {
	ID       string
	Audience string
	Priority int
	MaxAge   time.Duration
	Timeout  time.Duration
	Fetch    func(subject string, required []string) (Envelope, error)
	Verify   func(Envelope) error
}

// Envelope is one provider response for a subject.
type Envelope struct {
	SourceID   string
	Subject    string
	Audience   string
	IssuedAt   time.Time
	ExpiresAt  time.Time
	Attributes map[string]string
}

// AggregateRequest asks for a merged view of the listed attributes.
type AggregateRequest struct {
	Subject  string
	Required []string
}

// SourceOutcome is the result of contacting one source for one subject.
type SourceOutcome struct {
	SourceID   string
	Priority   int
	Status     string
	Err        string
	Attributes map[string]string
}

// AggregateResult is the cached outcome of one aggregation.
type AggregateResult struct {
	Subject    string
	Attributes map[string]string
	Origins    map[string]string
	Missing    []string
	Complete   bool
	Sources    []SourceOutcome
	At         time.Time
}

// MergedValue is one attribute in the merged view.
type MergedValue struct {
	Value    string
	SourceID string
	Priority int
	Conflict bool
}

// MergedView is the attribute level projection of one subject.
type MergedView struct {
	Subject  string
	Values   map[string]MergedValue
	Missing  []string
	Complete bool
	At       time.Time
}

// SourceStatus describes one registered source.
type SourceStatus struct {
	ID         string
	Audience   string
	Priority   int
	State      string
	LastStatus string
}

type sourceEntry struct {
	spec       SourceSpec
	state      string
	lastStatus string
}

type cachedRecord struct {
	result AggregateResult
	view   MergedView
	seq    uint64
}

type subjectGate struct {
	mu   sync.Mutex
	refs int
}

// AttributeFederationMerger aggregates identity attributes from many sources.
type AttributeFederationMerger struct {
	mu sync.Mutex

	cfg    MergerConfig
	now    time.Time
	nowSet bool

	sources map[string]*sourceEntry
	cache   map[string]*cachedRecord
	seq     uint64

	stateEpoch  uint64
	subjectGen  map[string]uint64
	subjectLock map[string]*subjectGate
}

// NewAttributeFederationMerger builds an empty merger.
func NewAttributeFederationMerger(cfg MergerConfig) *AttributeFederationMerger {
	return &AttributeFederationMerger{
		cfg:         normalizeMergerConfig(cfg),
		sources:     make(map[string]*sourceEntry),
		cache:       make(map[string]*cachedRecord),
		subjectGen:  make(map[string]uint64),
		subjectLock: make(map[string]*subjectGate),
	}
}

func normalizeMergerConfig(cfg MergerConfig) MergerConfig {
	if cfg.SourceLimit <= 0 {
		cfg.SourceLimit = DefaultSourceLimit
	}
	if cfg.CacheLimit <= 0 {
		cfg.CacheLimit = DefaultCacheLimit
	}
	if cfg.SourceTimeout <= 0 {
		cfg.SourceTimeout = DefaultSourceTimeout
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultSnapshotLimit
	}
	return cfg
}

// Config reports the effective limits.
func (m *AttributeFederationMerger) Config() MergerConfig {
	return m.cfg
}

// SetNow injects the clock used by validation and caching.
func (m *AttributeFederationMerger) SetNow(now time.Time) {
	m.mu.Lock()
	m.now = now
	m.nowSet = true
	m.mu.Unlock()
}

func (m *AttributeFederationMerger) nowLocked() time.Time {
	if m.nowSet {
		return m.now
	}
	return time.Now()
}

func validText(s string) bool {
	return strings.TrimSpace(s) != ""
}

// RegisterSource adds one provider declaration.
func (m *AttributeFederationMerger) RegisterSource(spec SourceSpec) error {
	if !validText(spec.ID) || !validText(spec.Audience) ||
		spec.Priority < 1 || spec.Priority > 100 ||
		spec.Fetch == nil || spec.Verify == nil {
		return ErrInvalidSource
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sources[spec.ID]; ok {
		return ErrDuplicateSource
	}
	if len(m.sources) >= m.cfg.SourceLimit {
		return ErrSourceLimit
	}
	m.sources[spec.ID] = &sourceEntry{spec: spec, state: SourceStateActive}
	return nil
}

// RetireSource takes one provider offline.
func (m *AttributeFederationMerger) RetireSource(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.sources[id]
	if !ok {
		return ErrSourceNotFound
	}
	if entry.state == SourceStateRetired {
		return ErrSourceUnavailable
	}
	entry.state = SourceStateRetired
	entry.lastStatus = OutcomeRetired
	return nil
}

// Sources lists the registered providers ordered by priority and identifier.
func (m *AttributeFederationMerger) Sources() []SourceStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SourceStatus, 0, len(m.sources))
	for _, entry := range m.sources {
		out = append(out, SourceStatus{
			ID:         entry.spec.ID,
			Audience:   entry.spec.Audience,
			Priority:   entry.spec.Priority,
			State:      entry.state,
			LastStatus: entry.lastStatus,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func normalizeRequired(required []string) []string {
	seen := make(map[string]struct{}, len(required))
	out := make([]string, 0, len(required))
	for _, name := range required {
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

func (m *AttributeFederationMerger) sourceTimeout(spec SourceSpec) time.Duration {
	timeout := m.cfg.SourceTimeout
	if spec.Timeout > 0 && spec.Timeout < timeout {
		timeout = spec.Timeout
	}
	if timeout <= 0 {
		timeout = DefaultSourceTimeout
	}
	return timeout
}

func (m *AttributeFederationMerger) lockSubject(subject string) func() {
	m.mu.Lock()
	gate := m.subjectLock[subject]
	if gate == nil {
		gate = &subjectGate{}
		m.subjectLock[subject] = gate
	}
	gate.refs++
	m.mu.Unlock()

	gate.mu.Lock()
	return func() {
		gate.mu.Unlock()
		m.mu.Lock()
		gate.refs--
		if gate.refs == 0 && m.subjectLock[subject] == gate {
			delete(m.subjectLock, subject)
		}
		m.mu.Unlock()
	}
}

func evaluateSource(spec SourceSpec, subject string, required []string, now time.Time) (out SourceOutcome) {
	out = SourceOutcome{SourceID: spec.ID, Priority: spec.Priority}
	defer func() {
		if r := recover(); r != nil {
			out.Status = OutcomeError
			out.Err = fmt.Sprintf("source panicked: %v", r)
			out.Attributes = nil
		}
	}()

	env, err := spec.Fetch(subject, append([]string(nil), required...))
	if err != nil {
		out.Status = OutcomeError
		out.Err = err.Error()
		return out
	}
	if err := spec.Verify(env); err != nil {
		out.Status = OutcomeRejected
		out.Err = err.Error()
		return out
	}
	if env.Subject != subject {
		out.Status = OutcomeRejected
		out.Err = "envelope subject does not match request"
		return out
	}
	if env.Audience != spec.Audience {
		out.Status = OutcomeRejected
		out.Err = "envelope audience does not match source"
		return out
	}
	if env.SourceID != "" && env.SourceID != spec.ID {
		out.Status = OutcomeRejected
		out.Err = "envelope source identifier does not match source"
		return out
	}
	if env.IssuedAt.After(now) {
		out.Status = OutcomeRejected
		out.Err = "envelope issued in the future"
		return out
	}
	if spec.MaxAge > 0 && now.Sub(env.IssuedAt) > spec.MaxAge {
		out.Status = OutcomeRejected
		out.Err = "envelope exceeds maximum age"
		return out
	}
	if env.ExpiresAt.IsZero() || !now.Before(env.ExpiresAt) {
		out.Status = OutcomeRejected
		out.Err = "envelope has expired"
		return out
	}

	out.Status = OutcomeOK
	out.Attributes = copyStringMap(env.Attributes)
	return out
}

// Aggregate fetches and merges the attributes of one subject.
func (m *AttributeFederationMerger) Aggregate(req AggregateRequest) (AggregateResult, error) {
	if !validText(req.Subject) {
		return AggregateResult{}, ErrInvalidSubject
	}
	required := normalizeRequired(req.Required)

	unlockSubject := m.lockSubject(req.Subject)
	defer unlockSubject()

	type sourceSlot struct {
		spec SourceSpec
		ch   chan SourceOutcome
	}

	m.mu.Lock()
	now := m.nowLocked()
	epoch := m.stateEpoch
	generation := m.subjectGen[req.Subject]
	slots := make([]sourceSlot, 0, len(m.sources))
	for _, entry := range m.sources {
		if entry.state != SourceStateActive {
			continue
		}
		slots = append(slots, sourceSlot{spec: entry.spec, ch: make(chan SourceOutcome, 1)})
	}
	m.mu.Unlock()

	sort.Slice(slots, func(i, j int) bool {
		if slots[i].spec.Priority != slots[j].spec.Priority {
			return slots[i].spec.Priority < slots[j].spec.Priority
		}
		return slots[i].spec.ID < slots[j].spec.ID
	})

	for i := range slots {
		slot := &slots[i]
		go func(spec SourceSpec, ch chan<- SourceOutcome) {
			ch <- evaluateSource(spec, req.Subject, required, now)
		}(slot.spec, slot.ch)
	}

	outcomes := make([]SourceOutcome, len(slots))
	for i := range slots {
		slot := &slots[i]
		timer := time.NewTimer(m.sourceTimeout(slot.spec))
		select {
		case out := <-slot.ch:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			outcomes[i] = out
		case <-timer.C:
			outcomes[i] = SourceOutcome{
				SourceID: slot.spec.ID,
				Priority: slot.spec.Priority,
				Status:   OutcomeTimeout,
				Err:      "source timed out",
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	currentEpoch := m.stateEpoch == epoch
	result := AggregateResult{
		Subject:    req.Subject,
		Attributes: make(map[string]string),
		Origins:    make(map[string]string),
		Sources:    make([]SourceOutcome, 0, len(outcomes)),
		At:         now,
	}
	values := make(map[string]MergedValue)

	for i := range outcomes {
		out := outcomes[i]
		active := currentEpoch
		if active {
			entry, ok := m.sources[out.SourceID]
			if !ok || entry.state != SourceStateActive {
				active = false
				out.Status = OutcomeRetired
				out.Err = "source retired during aggregation"
				out.Attributes = nil
			} else {
				entry.lastStatus = out.Status
			}
		}

		if active && out.Status == OutcomeOK {
			for name, value := range out.Attributes {
				current, exists := values[name]
				if !exists {
					values[name] = MergedValue{
						Value:    value,
						SourceID: out.SourceID,
						Priority: out.Priority,
					}
					result.Attributes[name] = value
					result.Origins[name] = out.SourceID
					continue
				}
				if current.Value != value {
					current.Conflict = true
					values[name] = current
				}
			}
		}
		result.Sources = append(result.Sources, cloneOutcome(out))
	}

	for _, name := range required {
		if _, ok := result.Attributes[name]; !ok {
			result.Missing = append(result.Missing, name)
		}
	}
	sort.Strings(result.Missing)
	result.Complete = len(result.Missing) == 0

	view := MergedView{
		Subject:  req.Subject,
		Values:   values,
		Missing:  append([]string(nil), result.Missing...),
		Complete: result.Complete,
		At:       now,
	}

	if currentEpoch && generation == m.subjectGen[req.Subject] {
		m.seq++
		record := &cachedRecord{
			result: cloneResult(result),
			view:   cloneView(view),
			seq:    m.seq,
		}
		m.cache[req.Subject] = record
		m.evictLocked()
	}

	return result, nil
}

func (m *AttributeFederationMerger) evictLocked() {
	for len(m.cache) > m.cfg.CacheLimit {
		var oldestSubject string
		var oldestSeq uint64
		first := true
		for subject, record := range m.cache {
			if first || record.seq < oldestSeq {
				oldestSubject = subject
				oldestSeq = record.seq
				first = false
			}
		}
		if first {
			return
		}
		delete(m.cache, oldestSubject)
	}
}

// LastResult returns the cached aggregation of one subject.
func (m *AttributeFederationMerger) LastResult(subject string) (AggregateResult, bool) {
	m.mu.Lock()
	record, ok := m.cache[subject]
	var result AggregateResult
	if ok {
		result = cloneResult(record.result)
	}
	m.mu.Unlock()
	if !ok {
		return AggregateResult{}, false
	}
	return result, true
}

// SourceLast returns the latest outcome of one source for one subject.
func (m *AttributeFederationMerger) SourceLast(sourceID, subject string) (SourceOutcome, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.cache[subject]
	if !ok {
		return SourceOutcome{}, false
	}
	for _, out := range record.result.Sources {
		if out.SourceID == sourceID && out.Status != OutcomeRetired {
			return cloneOutcome(out), true
		}
	}
	return SourceOutcome{}, false
}

// Merged returns the attribute level view of one cached subject.
func (m *AttributeFederationMerger) Merged(subject string) (MergedView, bool) {
	m.mu.Lock()
	record, ok := m.cache[subject]
	var view MergedView
	if ok {
		view = cloneView(record.view)
	}
	m.mu.Unlock()
	if !ok {
		return MergedView{}, false
	}
	return view, true
}

// PurgeSubject drops the cached records of one subject.
func (m *AttributeFederationMerger) PurgeSubject(subject string) error {
	if !validText(subject) {
		return ErrInvalidSubject
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.cache, subject)
	m.subjectGen[subject]++
	return nil
}

const snapshotVersion = 1

type snapshotSource struct {
	ID         string        `json:"id"`
	Audience   string        `json:"audience"`
	Priority   int           `json:"priority"`
	MaxAge     time.Duration `json:"maxAge,omitempty"`
	Timeout    time.Duration `json:"timeout,omitempty"`
	State      string        `json:"state"`
	LastStatus string        `json:"lastStatus,omitempty"`
}

type snapshotRecord struct {
	Subject string          `json:"subject"`
	Seq     uint64          `json:"seq"`
	Result  AggregateResult `json:"result"`
	View    MergedView      `json:"view"`
}

type snapshotPayload struct {
	Version  int              `json:"version"`
	CacheSeq uint64           `json:"cacheSeq,omitempty"`
	Sources  []snapshotSource `json:"sources"`
	Records  []snapshotRecord `json:"records"`
}

// Snapshot exports the source declarations and every cached record.
func (m *AttributeFederationMerger) Snapshot() ([]byte, error) {
	m.mu.Lock()
	payload := snapshotPayload{
		Version:  snapshotVersion,
		CacheSeq: m.seq,
		Sources:  make([]snapshotSource, 0, len(m.sources)),
		Records:  make([]snapshotRecord, 0, len(m.cache)),
	}
	for _, entry := range m.sources {
		payload.Sources = append(payload.Sources, snapshotSource{
			ID:         entry.spec.ID,
			Audience:   entry.spec.Audience,
			Priority:   entry.spec.Priority,
			MaxAge:     entry.spec.MaxAge,
			Timeout:    entry.spec.Timeout,
			State:      entry.state,
			LastStatus: entry.lastStatus,
		})
	}
	for subject, record := range m.cache {
		payload.Records = append(payload.Records, snapshotRecord{
			Subject: subject,
			Seq:     record.seq,
			Result:  cloneResult(record.result),
			View:    cloneView(record.view),
		})
	}
	m.mu.Unlock()

	sort.Slice(payload.Sources, func(i, j int) bool {
		if payload.Sources[i].Priority != payload.Sources[j].Priority {
			return payload.Sources[i].Priority < payload.Sources[j].Priority
		}
		return payload.Sources[i].ID < payload.Sources[j].ID
	})
	sort.Slice(payload.Records, func(i, j int) bool {
		return payload.Records[i].Subject < payload.Records[j].Subject
	})

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("snapshot encode: %w", err)
	}
	if len(data) > m.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

func validateSnapshot(payload snapshotPayload, cfg MergerConfig) (map[string]struct{}, uint64, error) {
	if payload.Version != snapshotVersion {
		return nil, 0, ErrBadSnapshot
	}
	if len(payload.Sources) > cfg.SourceLimit {
		return nil, 0, ErrBadSnapshot
	}

	sourceIDs := make(map[string]struct{}, len(payload.Sources))
	for _, source := range payload.Sources {
		if !validText(source.ID) || !validText(source.Audience) ||
			source.Priority < 1 || source.Priority > 100 {
			return nil, 0, ErrBadSnapshot
		}
		if source.State != SourceStateActive && source.State != SourceStateRetired {
			return nil, 0, ErrBadSnapshot
		}
		if _, exists := sourceIDs[source.ID]; exists {
			return nil, 0, ErrBadSnapshot
		}
		sourceIDs[source.ID] = struct{}{}
	}

	if len(payload.Records) > cfg.CacheLimit {
		return nil, 0, ErrBadSnapshot
	}
	subjects := make(map[string]struct{}, len(payload.Records))
	maxSeq := payload.CacheSeq
	for _, record := range payload.Records {
		if !validText(record.Subject) {
			return nil, 0, ErrBadSnapshot
		}
		if record.Result.Subject != record.Subject || record.View.Subject != record.Subject {
			return nil, 0, ErrBadSnapshot
		}
		if _, exists := subjects[record.Subject]; exists {
			return nil, 0, ErrBadSnapshot
		}
		subjects[record.Subject] = struct{}{}
		if record.Seq > maxSeq {
			maxSeq = record.Seq
		}
		for _, out := range record.Result.Sources {
			if _, exists := sourceIDs[out.SourceID]; !exists {
				return nil, 0, ErrBadSnapshot
			}
		}
	}
	return sourceIDs, maxSeq, nil
}

func restoredFetch(string, []string) (Envelope, error) {
	return Envelope{}, errors.New("source fetcher unavailable after restore")
}

func restoredVerify(Envelope) error {
	return errors.New("source verifier unavailable after restore")
}

// Restore replaces the merger state from a snapshot payload.
func (m *AttributeFederationMerger) Restore(data []byte) error {
	if len(data) > m.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	_, maxSeq, err := validateSnapshot(payload, m.cfg)
	if err != nil {
		return err
	}

	sources := make(map[string]*sourceEntry, len(payload.Sources))
	for _, source := range payload.Sources {
		sources[source.ID] = &sourceEntry{
			spec: SourceSpec{
				ID:       source.ID,
				Audience: source.Audience,
				Priority: source.Priority,
				MaxAge:   source.MaxAge,
				Timeout:  source.Timeout,
				Fetch:    restoredFetch,
				Verify:   restoredVerify,
			},
			state:      source.State,
			lastStatus: source.LastStatus,
		}
	}
	cache := make(map[string]*cachedRecord, len(payload.Records))
	for _, record := range payload.Records {
		cache[record.Subject] = &cachedRecord{
			result: cloneResult(record.Result),
			view:   cloneView(record.View),
			seq:    record.Seq,
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// Keep live callbacks when the same merger restores its own sources. A
	// fresh process cannot serialize function values and receives placeholders.
	for id := range sources {
		if current, ok := m.sources[id]; ok {
			sources[id].spec.Fetch = current.spec.Fetch
			sources[id].spec.Verify = current.spec.Verify
		}
	}
	m.sources = sources
	m.cache = cache
	m.seq = maxSeq
	m.subjectGen = make(map[string]uint64)
	m.stateEpoch++
	return nil
}

func copyStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneOutcome(in SourceOutcome) SourceOutcome {
	out := in
	out.Attributes = copyStringMap(in.Attributes)
	return out
}

func cloneResult(in AggregateResult) AggregateResult {
	out := in
	out.Attributes = copyStringMap(in.Attributes)
	if in.Origins != nil {
		out.Origins = make(map[string]string, len(in.Origins))
		for key, value := range in.Origins {
			out.Origins[key] = value
		}
	}
	out.Missing = append([]string(nil), in.Missing...)
	out.Sources = make([]SourceOutcome, len(in.Sources))
	for i, source := range in.Sources {
		out.Sources[i] = cloneOutcome(source)
	}
	return out
}

func cloneView(in MergedView) MergedView {
	out := in
	if in.Values != nil {
		out.Values = make(map[string]MergedValue, len(in.Values))
		for key, value := range in.Values {
			out.Values[key] = value
		}
	}
	out.Missing = append([]string(nil), in.Missing...)
	return out
}
