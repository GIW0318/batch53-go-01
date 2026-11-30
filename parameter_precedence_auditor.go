package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// ParameterPrecedenceAuditor keeps layer rules, ingested requests and the
// adjudicated cross layer results.
type ParameterPrecedenceAuditor struct {
	cfg AuditConfig
}

// NewParameterPrecedenceAuditor builds an empty auditor with the given limits.
func NewParameterPrecedenceAuditor(cfg AuditConfig) *ParameterPrecedenceAuditor {
	return &ParameterPrecedenceAuditor{cfg: cfg}
}

// DeclareLayer records the resolution rule of one layer.
func (a *ParameterPrecedenceAuditor) DeclareLayer(rule LayerRule) error {
	return errNotImplemented
}

// Ingest records one request and returns its identifier.
func (a *ParameterPrecedenceAuditor) Ingest(req Request) (string, error) {
	return "", errNotImplemented
}

// ParseLayer resolves one layer of one request into key value pairs.
func (a *ParameterPrecedenceAuditor) ParseLayer(reqID, layer string) (map[string]string, error) {
	return nil, errNotImplemented
}

// Compare reports every key whose values differ between two layers.
func (a *ParameterPrecedenceAuditor) Compare(reqID string) ([]Divergence, error) {
	return nil, errNotImplemented
}

// Effective reports the adjudicated value of one key.
func (a *ParameterPrecedenceAuditor) Effective(reqID, key string) (EffectiveValue, error) {
	return EffectiveValue{}, errNotImplemented
}

// Explain renders the request adjudication as one line.
func (a *ParameterPrecedenceAuditor) Explain(reqID string) string {
	return ""
}

// State reports the current state of one request.
func (a *ParameterPrecedenceAuditor) State(reqID string) string {
	return ""
}

// Snapshot serialises layer rules, requests and adjudications.
func (a *ParameterPrecedenceAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the auditor state from a snapshot payload.
func (a *ParameterPrecedenceAuditor) Restore(data []byte) error {
	return errNotImplemented
}

// Stats reports the per endpoint counters.
func (a *ParameterPrecedenceAuditor) Stats(endpoint string) EndpointStats {
	return EndpointStats{}
}
