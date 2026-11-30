package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig  = errors.New("invalid audit config")
	ErrInvalidLayer   = errors.New("invalid layer rule")
	ErrUnknownLayer   = errors.New("layer not declared")
	ErrUnknownRequest = errors.New("request not ingested")
	ErrInvalidRequest = errors.New("invalid request")
	ErrDecodeFailure  = errors.New("parameter decoding failed")
	ErrParamLimit     = errors.New("parameter entry limit exceeded")
	ErrValueTooLong   = errors.New("parameter value too long")
	ErrNotLayered     = errors.New("request not fully layered")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Request states, advanced by Ingest, ParseLayer and Compare.
const (
	ParamRaw         = "raw"
	ParamDecoded     = "decoded"
	ParamLayered     = "layered"
	ParamAdjudicated = "adjudicated"
)

// Layer names accepted by DeclareLayer.
const (
	LayerProxy     = "proxy"
	LayerFramework = "framework"
	LayerHandler   = "handler"
)

// Parameter sources accepted in a layer rule.
const (
	SourceQuery  = "query"
	SourceForm   = "form"
	SourceBody   = "body"
	SourceHeader = "header"
)

// Duplicate handling accepted in a layer rule.
const (
	DuplicateFirst = "first"
	DuplicateLast  = "last"
)

const snapshotVersion = 1

const (
	rejectDecode = "decode"
	rejectParam  = "param_limit"
	rejectValue  = "value_too_long"
)

// AuditConfig carries the hard limits of one auditor.
type AuditConfig struct {
	MaxParams   int
	MaxValueLen int
	MaxLayers   int
	MaxSnapshot int
}

// LayerRule declares how one layer resolves its sources and duplicate keys.
type LayerRule struct {
	Layer     string
	Sources   []string
	Duplicate string
}

// Request is one inbound request handed to the auditor.
type Request struct {
	ID       string
	Endpoint string
	Query    string
	Form     string
	Body     string
	Headers  map[string][]string
}

// Divergence is one key whose values differ between two layers.
type Divergence struct {
	Key    string
	LayerA string
	LayerB string
	ValueA string
	ValueB string
}

// EffectiveValue is the adjudicated value of one key.
type EffectiveValue struct {
	Key       string
	Value     string
	Layer     string
	Divergent bool
	Values    map[string]string
}

// EndpointStats reports the per endpoint counters.
type EndpointStats struct {
	Requests    int
	Rejected    int
	Divergences int
	LimitHits   int
}

type paramEntry struct {
	key   string
	value string
}

type requestState struct {
	request     Request
	state       string
	decoded     map[string]map[string][]string
	parsed      map[string]map[string]string
	divergences []Divergence
	effective   map[string]EffectiveValue
	rejectCode  string
}

// ParameterPrecedenceAuditor keeps layer rules, ingested requests and the
// adjudicated cross layer results.
type ParameterPrecedenceAuditor struct {
	mu       sync.Mutex
	cfg      AuditConfig
	rules    []LayerRule
	requests map[string]*requestState
	stats    map[string]EndpointStats
}

// NewParameterPrecedenceAuditor builds an empty auditor with the given limits.
func NewParameterPrecedenceAuditor(cfg AuditConfig) *ParameterPrecedenceAuditor {
	return &ParameterPrecedenceAuditor{
		cfg:      cfg,
		requests: make(map[string]*requestState),
		stats:    make(map[string]EndpointStats),
	}
}

func (a *ParameterPrecedenceAuditor) validConfig() bool {
	return a != nil && a.cfg.MaxParams > 0 && a.cfg.MaxValueLen > 0 &&
		a.cfg.MaxLayers > 0 && a.cfg.MaxSnapshot > 0
}

func validLayerName(layer string) bool {
	switch layer {
	case LayerProxy, LayerFramework, LayerHandler:
		return true
	default:
		return false
	}
}

func validSource(source string) bool {
	switch source {
	case SourceQuery, SourceForm, SourceBody, SourceHeader:
		return true
	default:
		return false
	}
}

func normalizeRule(rule LayerRule) (LayerRule, error) {
	if !validLayerName(rule.Layer) || len(rule.Sources) == 0 {
		return LayerRule{}, ErrInvalidLayer
	}
	if rule.Duplicate == "" {
		rule.Duplicate = DuplicateFirst
	}
	if rule.Duplicate != DuplicateFirst && rule.Duplicate != DuplicateLast {
		return LayerRule{}, ErrInvalidLayer
	}
	for _, source := range rule.Sources {
		if !validSource(source) {
			return LayerRule{}, ErrInvalidLayer
		}
	}
	rule.Sources = append([]string(nil), rule.Sources...)
	return rule, nil
}

// DeclareLayer records the resolution rule of one layer.
func (a *ParameterPrecedenceAuditor) DeclareLayer(rule LayerRule) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validConfig() {
		return ErrInvalidConfig
	}

	normalized, err := normalizeRule(rule)
	if err != nil {
		return err
	}
	for _, existing := range a.rules {
		if existing.Layer == normalized.Layer {
			return ErrInvalidLayer
		}
	}
	if len(a.rules) >= a.cfg.MaxLayers {
		return errors.Join(ErrInvalidLayer, ErrParamLimit)
	}

	a.rules = append(a.rules, normalized)
	if len(a.rules) > 1 {
		for _, req := range a.requests {
			if req.state == ParamLayered {
				req.state = ParamDecoded
			}
		}
	}
	return nil
}

// Ingest records one request and returns its identifier.
func (a *ParameterPrecedenceAuditor) Ingest(req Request) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validConfig() {
		return "", ErrInvalidConfig
	}

	id := strings.TrimSpace(req.ID)
	endpoint := strings.TrimSpace(req.Endpoint)
	if id == "" || endpoint == "" {
		a.rejectIngest(endpoint)
		return "", ErrInvalidRequest
	}
	if _, exists := a.requests[id]; exists {
		a.rejectIngest(endpoint)
		return "", ErrInvalidRequest
	}

	req.ID = id
	req.Endpoint = endpoint
	req = cloneRequest(req)
	a.requests[id] = &requestState{
		request: req,
		state:   ParamRaw,
		parsed:  make(map[string]map[string]string),
	}
	stats := a.stats[endpoint]
	stats.Requests++
	a.stats[endpoint] = stats
	return id, nil
}

func (a *ParameterPrecedenceAuditor) rejectIngest(endpoint string) {
	if endpoint == "" {
		return
	}
	stats := a.stats[endpoint]
	stats.Rejected++
	a.stats[endpoint] = stats
}

// ParseLayer resolves one layer of one request into key value pairs.
func (a *ParameterPrecedenceAuditor) ParseLayer(reqID, layer string) (map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validConfig() {
		return nil, ErrInvalidConfig
	}

	rs, ok := a.requests[reqID]
	if !ok {
		return nil, ErrUnknownRequest
	}
	target := -1
	for i, rule := range a.rules {
		if rule.Layer == layer {
			target = i
			break
		}
	}
	if target < 0 {
		return nil, ErrUnknownLayer
	}
	if err := a.ensureDecoded(rs); err != nil {
		return nil, err
	}

	for i := 0; i <= target; i++ {
		rule := a.rules[i]
		if _, exists := rs.parsed[rule.Layer]; exists {
			continue
		}
		rs.parsed[rule.Layer] = resolveLayer(rs.decoded, rule)
	}
	a.advanceLayerState(rs)
	return cloneStringMap(rs.parsed[layer]), nil
}

func (a *ParameterPrecedenceAuditor) advanceLayerState(rs *requestState) {
	if rs.state == ParamAdjudicated {
		return
	}
	if a.allLayersParsed(rs) {
		rs.state = ParamLayered
		return
	}
	rs.state = ParamDecoded
}

func (a *ParameterPrecedenceAuditor) allLayersParsed(rs *requestState) bool {
	for _, rule := range a.rules {
		if _, ok := rs.parsed[rule.Layer]; !ok {
			return false
		}
	}
	return len(a.rules) > 0
}

func (a *ParameterPrecedenceAuditor) ensureDecoded(rs *requestState) error {
	if rs.rejectCode != "" {
		return rejectionError(rs.rejectCode)
	}
	if rs.decoded != nil {
		return nil
	}

	decoded, err := a.decodeRequest(rs.request)
	if err != nil {
		a.markRejected(rs, rejectionCode(err))
		return err
	}
	rs.decoded = decoded
	if rs.state == ParamRaw {
		rs.state = ParamDecoded
	}
	return nil
}

func (a *ParameterPrecedenceAuditor) markRejected(rs *requestState, code string) {
	if rs.rejectCode != "" {
		return
	}
	rs.rejectCode = code
	rs.decoded = nil
	rs.parsed = make(map[string]map[string]string)
	rs.divergences = nil
	rs.effective = nil
	rs.state = ParamRaw

	stats := a.stats[rs.request.Endpoint]
	stats.Rejected++
	if code == rejectParam || code == rejectValue {
		stats.LimitHits++
	}
	a.stats[rs.request.Endpoint] = stats
}

func rejectionError(code string) error {
	switch code {
	case rejectDecode:
		return ErrDecodeFailure
	case rejectParam:
		return ErrParamLimit
	case rejectValue:
		return ErrValueTooLong
	default:
		return ErrInvalidRequest
	}
}

func rejectionCode(err error) string {
	switch {
	case errors.Is(err, ErrDecodeFailure):
		return rejectDecode
	case errors.Is(err, ErrParamLimit):
		return rejectParam
	case errors.Is(err, ErrValueTooLong):
		return rejectValue
	default:
		return ""
	}
}

func (a *ParameterPrecedenceAuditor) decodeRequest(req Request) (map[string]map[string][]string, error) {
	entries := make([]paramEntry, 0)
	var body []paramEntry

	query, err := parseFormEncoded(strings.TrimPrefix(req.Query, "?"))
	if err != nil {
		return nil, ErrDecodeFailure
	}
	entries = append(entries, query...)
	if len(entries) > a.cfg.MaxParams {
		return nil, ErrParamLimit
	}

	form, err := parseFormEncoded(req.Form)
	if err != nil {
		return nil, ErrDecodeFailure
	}
	entries = append(entries, form...)
	if len(entries) > a.cfg.MaxParams {
		return nil, ErrParamLimit
	}

	if strings.TrimSpace(req.Body) != "" {
		body, err = parseJSONBody(req.Body)
		if err != nil {
			return nil, ErrDecodeFailure
		}
		entries = append(entries, body...)
		if len(entries) > a.cfg.MaxParams {
			return nil, ErrParamLimit
		}
	}

	headers := parseHeaders(req.Headers)
	entries = append(entries, headers...)
	if len(entries) > a.cfg.MaxParams {
		return nil, ErrParamLimit
	}
	for _, entry := range entries {
		if len(entry.value) > a.cfg.MaxValueLen {
			return nil, ErrValueTooLong
		}
	}

	decoded := map[string]map[string][]string{
		SourceQuery:  groupEntries(query),
		SourceForm:   groupEntries(form),
		SourceBody:   groupEntries(body),
		SourceHeader: groupEntries(headers),
	}
	return decoded, nil
}

func parseFormEncoded(raw string) ([]paramEntry, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, "&")
	entries := make([]paramEntry, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		rawKey, rawValue, hasValue := strings.Cut(part, "=")
		if !hasValue {
			rawValue = ""
		}
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			return nil, ErrDecodeFailure
		}
		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			return nil, ErrDecodeFailure
		}
		entries = append(entries, paramEntry{key: strings.ToLower(key), value: value})
	}
	return entries, nil
}

func parseJSONBody(raw string) ([]paramEntry, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, ErrDecodeFailure
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return nil, ErrDecodeFailure
	}

	entries := make([]paramEntry, 0)
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, ErrDecodeFailure
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, ErrDecodeFailure
		}
		var valueRaw json.RawMessage
		if err := decoder.Decode(&valueRaw); err != nil {
			return nil, ErrDecodeFailure
		}
		value, err := jsonValueToString(valueRaw)
		if err != nil {
			return nil, ErrDecodeFailure
		}
		entries = append(entries, paramEntry{key: strings.ToLower(key), value: value})
	}
	token, err = decoder.Token()
	if err != nil {
		return nil, ErrDecodeFailure
	}
	if delim, ok := token.(json.Delim); !ok || delim != '}' {
		return nil, ErrDecodeFailure
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, ErrDecodeFailure
	}
	return entries, nil
}

func jsonValueToString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", ErrDecodeFailure
	}
	if trimmed[0] == '"' {
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return "", ErrDecodeFailure
		}
		return value, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		var compact bytes.Buffer
		if err := json.Compact(&compact, trimmed); err != nil {
			return "", ErrDecodeFailure
		}
		return compact.String(), nil
	}
	return string(trimmed), nil
}

func parseHeaders(headers map[string][]string) []paramEntry {
	if len(headers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		left, right := strings.ToLower(keys[i]), strings.ToLower(keys[j])
		if left == right {
			return keys[i] < keys[j]
		}
		return left < right
	})

	entries := make([]paramEntry, 0)
	for _, key := range keys {
		normalized := strings.ToLower(key)
		for _, value := range headers[key] {
			entries = append(entries, paramEntry{key: normalized, value: value})
		}
	}
	return entries
}

func groupEntries(entries []paramEntry) map[string][]string {
	grouped := make(map[string][]string)
	for _, entry := range entries {
		grouped[entry.key] = append(grouped[entry.key], entry.value)
	}
	return grouped
}

func resolveLayer(decoded map[string]map[string][]string, rule LayerRule) map[string]string {
	resolved := make(map[string]string)
	for _, source := range rule.Sources {
		valuesByKey := decoded[source]
		for key, values := range valuesByKey {
			if _, exists := resolved[key]; exists || len(values) == 0 {
				continue
			}
			if rule.Duplicate == DuplicateLast {
				resolved[key] = values[len(values)-1]
			} else {
				resolved[key] = values[0]
			}
		}
	}
	return resolved
}

// Compare reports every key whose values differ between two layers.
func (a *ParameterPrecedenceAuditor) Compare(reqID string) ([]Divergence, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validConfig() {
		return nil, ErrInvalidConfig
	}
	rs, ok := a.requests[reqID]
	if !ok {
		return nil, ErrUnknownRequest
	}
	if rs.rejectCode != "" {
		return nil, rejectionError(rs.rejectCode)
	}
	if rs.state == ParamAdjudicated {
		return cloneDivergences(rs.divergences), nil
	}
	if !a.allLayersParsed(rs) {
		return nil, ErrNotLayered
	}

	divergences, effective := adjudicate(a.rules, rs.parsed)
	rs.divergences = divergences
	rs.effective = effective
	rs.state = ParamAdjudicated
	stats := a.stats[rs.request.Endpoint]
	stats.Divergences += len(divergences)
	a.stats[rs.request.Endpoint] = stats
	return cloneDivergences(divergences), nil
}

func adjudicate(rules []LayerRule, parsed map[string]map[string]string) ([]Divergence, map[string]EffectiveValue) {
	var divergences []Divergence
	for i := 0; i < len(rules); i++ {
		left := parsed[rules[i].Layer]
		if left == nil {
			continue
		}
		for j := i + 1; j < len(rules); j++ {
			right := parsed[rules[j].Layer]
			if right == nil {
				continue
			}
			keys := make([]string, 0)
			for key := range left {
				if _, ok := right[key]; ok {
					keys = append(keys, key)
				}
			}
			sort.Strings(keys)
			for _, key := range keys {
				if left[key] == right[key] {
					continue
				}
				divergences = append(divergences, Divergence{
					Key:    key,
					LayerA: rules[i].Layer,
					LayerB: rules[j].Layer,
					ValueA: left[key],
					ValueB: right[key],
				})
			}
		}
	}

	keySet := make(map[string]struct{})
	for _, rule := range rules {
		for key := range parsed[rule.Layer] {
			keySet[key] = struct{}{}
		}
	}
	keys := make([]string, 0, len(keySet))
	for key := range keySet {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	effective := make(map[string]EffectiveValue, len(keys))
	for _, key := range keys {
		result := EffectiveValue{Key: key, Values: make(map[string]string)}
		seen := false
		var first string
		for _, rule := range rules {
			value, ok := parsed[rule.Layer][key]
			if !ok {
				continue
			}
			result.Values[rule.Layer] = value
			result.Value = value
			result.Layer = rule.Layer
			if !seen {
				first = value
				seen = true
			} else if value != first {
				result.Divergent = true
			}
		}
		effective[key] = result
	}
	return divergences, effective
}

// Effective reports the adjudicated value of one key.
func (a *ParameterPrecedenceAuditor) Effective(reqID, key string) (EffectiveValue, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validConfig() {
		return EffectiveValue{}, ErrInvalidConfig
	}
	rs, ok := a.requests[reqID]
	if !ok {
		return EffectiveValue{}, ErrUnknownRequest
	}
	if rs.rejectCode != "" {
		return EffectiveValue{}, rejectionError(rs.rejectCode)
	}
	if !a.allLayersParsed(rs) {
		return EffectiveValue{}, ErrNotLayered
	}

	normalized := strings.ToLower(key)
	if rs.state == ParamAdjudicated && rs.effective != nil {
		if result, ok := rs.effective[normalized]; ok {
			return cloneEffective(result), nil
		}
		return EffectiveValue{Key: normalized, Values: make(map[string]string)}, nil
	}

	_, effective := adjudicate(a.rules, rs.parsed)
	if result, ok := effective[normalized]; ok {
		return cloneEffective(result), nil
	}
	return EffectiveValue{Key: normalized, Values: make(map[string]string)}, nil
}

// Explain renders the request adjudication as one line.
func (a *ParameterPrecedenceAuditor) Explain(reqID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	rs, ok := a.requests[reqID]
	if !ok {
		return ""
	}
	return "req=" + reqID + " state=" + rs.state +
		" layers=" + itoa(len(a.rules)) +
		" divergences=" + itoa(len(rs.divergences))
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[index:])
}

// State reports the current state of one request.
func (a *ParameterPrecedenceAuditor) State(reqID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	rs, ok := a.requests[reqID]
	if !ok {
		return ""
	}
	return rs.state
}

type snapshotRequest struct {
	Request     Request                      `json:"request"`
	State       string                       `json:"state"`
	Parsed      map[string]map[string]string `json:"parsed,omitempty"`
	Divergences []Divergence                 `json:"divergences"`
	Effective   map[string]EffectiveValue    `json:"effective"`
	RejectCode  string                       `json:"reject_code,omitempty"`
}

type snapshotPayload struct {
	Version  int                      `json:"version"`
	Rules    []LayerRule              `json:"rules"`
	Requests []snapshotRequest        `json:"requests"`
	Stats    map[string]EndpointStats `json:"stats"`
}

// Snapshot serialises layer rules, requests and adjudications.
func (a *ParameterPrecedenceAuditor) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validConfig() {
		return nil, ErrInvalidConfig
	}

	ids := make([]string, 0, len(a.requests))
	for id := range a.requests {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	requests := make([]snapshotRequest, 0, len(ids))
	for _, id := range ids {
		rs := a.requests[id]
		requests = append(requests, snapshotRequest{
			Request:     cloneRequest(rs.request),
			State:       rs.state,
			Parsed:      cloneParsed(rs.parsed),
			Divergences: cloneDivergences(rs.divergences),
			Effective:   cloneEffectiveMap(rs.effective),
			RejectCode:  rs.rejectCode,
		})
	}
	payload := snapshotPayload{
		Version:  snapshotVersion,
		Rules:    cloneRules(a.rules),
		Requests: requests,
		Stats:    cloneStats(a.stats),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > a.cfg.MaxSnapshot {
		return nil, errors.Join(ErrBadSnapshot, ErrParamLimit)
	}
	return data, nil
}

// Restore replaces the auditor state from a snapshot payload.
func (a *ParameterPrecedenceAuditor) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validConfig() {
		return ErrInvalidConfig
	}
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if len(data) > a.cfg.MaxSnapshot {
		return errors.Join(ErrBadSnapshot, ErrParamLimit)
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	rules := make([]LayerRule, 0, len(payload.Rules))
	seenLayers := make(map[string]struct{})
	for _, rule := range payload.Rules {
		normalized, err := normalizeRule(rule)
		if err != nil {
			return errors.Join(ErrBadSnapshot, err)
		}
		if _, exists := seenLayers[normalized.Layer]; exists {
			return ErrBadSnapshot
		}
		if len(rules) >= a.cfg.MaxLayers {
			return errors.Join(ErrBadSnapshot, ErrParamLimit)
		}
		seenLayers[normalized.Layer] = struct{}{}
		rules = append(rules, normalized)
	}

	stats := cloneStats(payload.Stats)
	for endpoint, stat := range stats {
		if endpoint == "" || stat.Requests < 0 || stat.Rejected < 0 || stat.Divergences < 0 || stat.LimitHits < 0 {
			return ErrBadSnapshot
		}
	}

	requests := make(map[string]*requestState, len(payload.Requests))
	for _, saved := range payload.Requests {
		req := cloneRequest(saved.Request)
		if req.ID == "" || req.ID != strings.TrimSpace(req.ID) ||
			req.Endpoint == "" || req.Endpoint != strings.TrimSpace(req.Endpoint) {
			return ErrBadSnapshot
		}
		if _, exists := requests[req.ID]; exists {
			return ErrBadSnapshot
		}
		rs, err := a.restoreRequest(saved, req, rules)
		if err != nil {
			return err
		}
		requests[req.ID] = rs
	}

	a.rules = rules
	a.requests = requests
	a.stats = stats
	return nil
}

func (a *ParameterPrecedenceAuditor) restoreRequest(saved snapshotRequest, req Request, rules []LayerRule) (*requestState, error) {
	switch saved.State {
	case ParamRaw, ParamDecoded, ParamLayered, ParamAdjudicated:
	default:
		return nil, ErrBadSnapshot
	}
	if saved.RejectCode != "" && saved.RejectCode != rejectDecode && saved.RejectCode != rejectParam && saved.RejectCode != rejectValue {
		return nil, ErrBadSnapshot
	}
	if saved.RejectCode != "" && saved.State != ParamRaw {
		return nil, ErrBadSnapshot
	}

	decoded, decodeErr := a.decodeRequest(req)
	if saved.RejectCode != "" {
		if decodeErr == nil || rejectionCode(decodeErr) != saved.RejectCode {
			return nil, ErrBadSnapshot
		}
		return &requestState{
			request:    req,
			state:      ParamRaw,
			parsed:     make(map[string]map[string]string),
			rejectCode: saved.RejectCode,
		}, nil
	}
	if saved.State == ParamRaw {
		if len(saved.Parsed) != 0 || len(saved.Divergences) != 0 || len(saved.Effective) != 0 {
			return nil, ErrBadSnapshot
		}
		return &requestState{
			request: req,
			state:   ParamRaw,
			parsed:  make(map[string]map[string]string),
		}, nil
	}
	if decodeErr != nil {
		return nil, ErrBadSnapshot
	}

	parsed, err := validateParsed(saved.Parsed, rules, a.cfg.MaxValueLen)
	if err != nil {
		return nil, err
	}
	allParsed := layersParsed(parsed, rules)
	switch saved.State {
	case ParamDecoded:
		if allParsed {
			return nil, ErrBadSnapshot
		}
	case ParamLayered:
		if !allParsed || len(saved.Divergences) != 0 || len(saved.Effective) != 0 {
			return nil, ErrBadSnapshot
		}
	case ParamAdjudicated:
		if !allParsed {
			return nil, ErrBadSnapshot
		}
		expectedDivergences, expectedEffective := adjudicate(rules, parsed)
		if !reflect.DeepEqual(expectedDivergences, saved.Divergences) ||
			!reflect.DeepEqual(expectedEffective, cloneEffectiveMap(saved.Effective)) {
			return nil, ErrBadSnapshot
		}
	}

	rs := &requestState{
		request:     req,
		state:       saved.State,
		decoded:     decoded,
		parsed:      parsed,
		divergences: cloneDivergences(saved.Divergences),
		effective:   cloneEffectiveMap(saved.Effective),
	}
	return rs, nil
}

func validateParsed(saved map[string]map[string]string, rules []LayerRule, maxValueLen int) (map[string]map[string]string, error) {
	allowed := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		allowed[rule.Layer] = struct{}{}
	}
	parsed := make(map[string]map[string]string, len(saved))
	for layer, values := range saved {
		if _, ok := allowed[layer]; !ok {
			return nil, ErrBadSnapshot
		}
		copied := make(map[string]string, len(values))
		for key, value := range values {
			if key != strings.ToLower(key) || len(value) > maxValueLen {
				return nil, ErrBadSnapshot
			}
			copied[key] = value
		}
		parsed[layer] = copied
	}
	return parsed, nil
}

func layersParsed(parsed map[string]map[string]string, rules []LayerRule) bool {
	if len(rules) == 0 {
		return false
	}
	for _, rule := range rules {
		if _, ok := parsed[rule.Layer]; !ok {
			return false
		}
	}
	return true
}

// Stats reports the per endpoint counters.
func (a *ParameterPrecedenceAuditor) Stats(endpoint string) EndpointStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats[endpoint]
}

func cloneRequest(req Request) Request {
	cloned := req
	if req.Headers == nil {
		return cloned
	}
	cloned.Headers = make(map[string][]string, len(req.Headers))
	for key, values := range req.Headers {
		cloned.Headers[key] = append([]string(nil), values...)
	}
	return cloned
}

func cloneRules(rules []LayerRule) []LayerRule {
	cloned := make([]LayerRule, len(rules))
	for i, rule := range rules {
		cloned[i] = rule
		cloned[i].Sources = append([]string(nil), rule.Sources...)
	}
	return cloned
}

func cloneStringMap(values map[string]string) map[string]string {
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func cloneParsed(parsed map[string]map[string]string) map[string]map[string]string {
	if parsed == nil {
		return nil
	}
	cloned := make(map[string]map[string]string, len(parsed))
	for layer, values := range parsed {
		cloned[layer] = cloneStringMap(values)
	}
	return cloned
}

func cloneDivergences(divergences []Divergence) []Divergence {
	if divergences == nil {
		return nil
	}
	return append([]Divergence(nil), divergences...)
}

func cloneEffective(value EffectiveValue) EffectiveValue {
	cloned := value
	cloned.Values = cloneStringMap(value.Values)
	return cloned
}

func cloneEffectiveMap(values map[string]EffectiveValue) map[string]EffectiveValue {
	if values == nil {
		return nil
	}
	cloned := make(map[string]EffectiveValue, len(values))
	for key, value := range values {
		cloned[key] = cloneEffective(value)
	}
	return cloned
}

func cloneStats(stats map[string]EndpointStats) map[string]EndpointStats {
	cloned := make(map[string]EndpointStats, len(stats))
	for endpoint, value := range stats {
		cloned[endpoint] = value
	}
	return cloned
}
