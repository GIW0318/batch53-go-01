package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSite         = errors.New("invalid site")
	ErrInvalidVersion      = errors.New("invalid template version")
	ErrEmptySelectors      = errors.New("template has no selectors")
	ErrDuplicateVersion    = errors.New("template version already exists")
	ErrVersionNotFound     = errors.New("template version not found")
	ErrNoActiveTemplate    = errors.New("site has no active template")
	ErrInvalidState        = errors.New("template state does not allow the operation")
	ErrInvalidTraffic      = errors.New("invalid canary traffic percentage")
	ErrInvalidRate         = errors.New("invalid canary rate")
	ErrNotCanaryVerified   = errors.New("canary verification is missing")
	ErrForceReasonRequired = errors.New("forced activation requires a reason")
	ErrReasonRequired      = errors.New("reason required")
	ErrVersionLimit        = errors.New("per site version limit reached")
	ErrSelectorLimit       = errors.New("selector limit reached")
	ErrNoRollbackTarget    = errors.New("no previous active version to restore")
	ErrSiteNotFound        = errors.New("site not found")
	ErrBadSnapshot         = errors.New("malformed registry snapshot")
)

// Template lifecycle states.
const (
	TemplateDraft   = "draft"
	TemplateCanary  = "canary"
	TemplateActive  = "active"
	TemplateRetired = "retired"
)

// Defaults applied when the registry configuration leaves a field unset.
const (
	DefaultMaxVersionsPerSite = 6
	DefaultMaxSelectors       = 12
	DefaultMinCanaryPercent   = 10
	DefaultMinHitRate         = 0.90
	DefaultMaxMissingRate     = 0.05
	DefaultMaxHistory         = 20
)

// SelectorSpec is one field extraction rule inside a template version.
type SelectorSpec struct {
	Name     string
	Expr     string
	Required bool
}

// TemplateSpec is the client supplied description of a new template version.
type TemplateSpec struct {
	Site      string
	Version   string
	Selectors []SelectorSpec
}

// CanaryRun is the recorded outcome of one canary evaluation.
type CanaryRun struct {
	Version        string
	TrafficPercent int
	HitRate        float64
	MissingRate    float64
	Passed         bool
	RecordedAt     time.Time
}

// Template is one version of the extraction rules of a site.
type Template struct {
	Site         string
	Version      string
	State        string
	Selectors    []SelectorSpec
	Forced       bool
	ForceReason  string
	CanaryPassed bool
	LastCanary   CanaryRun
	CreatedOrder int
	CreatedAt    time.Time
	UpdatedAt    time.Time
	RetiredAt    time.Time
}

// RollbackRecord describes one activation rollback.
type RollbackRecord struct {
	Site       string
	Restored   string
	Replaced   string
	Reason     string
	RecordedAt time.Time
}

// RegistryConfig carries the hard limits of the registry.
type RegistryConfig struct {
	MaxVersionsPerSite int
	MaxSelectors       int
	MinCanaryPercent   int
	MinHitRate         float64
	MaxMissingRate     float64
	MaxHistory         int
}

// ExtractionTemplateRegistry keeps template versions and the activation
// pointer of every site.
type ExtractionTemplateRegistry struct {
	mu    sync.Mutex
	cfg   RegistryConfig
	now   time.Time
	order int
	sites map[string]*siteRegistry
}

type siteRegistry struct {
	templates []*Template
	active    string
	previous  string
	history   []RollbackRecord
}

// NewExtractionTemplateRegistry builds an empty registry with the given limits.
func NewExtractionTemplateRegistry(cfg RegistryConfig) *ExtractionTemplateRegistry {
	return &ExtractionTemplateRegistry{
		cfg:   cfg,
		sites: map[string]*siteRegistry{},
	}
}

// SetNow injects the clock used by creation, canary and activation records.
func (r *ExtractionTemplateRegistry) SetNow(now time.Time) {
}

// CreateTemplate adds a fresh draft version for a site.
func (r *ExtractionTemplateRegistry) CreateTemplate(spec TemplateSpec) (Template, error) {
	return Template{}, errNotImplemented
}

// Publish moves a draft version into canary.
func (r *ExtractionTemplateRegistry) Publish(site, version string) error {
	return errNotImplemented
}

// Canary records one canary verification run for a version.
func (r *ExtractionTemplateRegistry) Canary(site, version string, trafficPercent int, hitRate, missingRate float64) (CanaryRun, error) {
	return CanaryRun{}, errNotImplemented
}

// Validate reports whether the latest canary run of a version passed.
func (r *ExtractionTemplateRegistry) Validate(site, version string) (bool, error) {
	return false, errNotImplemented
}

// Activate makes a verified version the only active version of its site.
func (r *ExtractionTemplateRegistry) Activate(site, version, reason string, force bool) error {
	return errNotImplemented
}

// Rollback restores the previous active version of a site.
func (r *ExtractionTemplateRegistry) Rollback(site, reason string) (string, error) {
	return "", errNotImplemented
}

// Resolve returns the active template of a site.
func (r *ExtractionTemplateRegistry) Resolve(site string) (Template, error) {
	return Template{}, errNotImplemented
}

// Query lists every version of a site in creation order.
func (r *ExtractionTemplateRegistry) Query(site string) ([]Template, error) {
	return nil, errNotImplemented
}

// History lists the rollback records of a site.
func (r *ExtractionTemplateRegistry) History(site string) ([]RollbackRecord, error) {
	return nil, errNotImplemented
}

// Snapshot serialises versions, activation pointers and rollback history.
func (r *ExtractionTemplateRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the registry from a snapshot payload.
func (r *ExtractionTemplateRegistry) Restore(data []byte) error {
	return errNotImplemented
}
