package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

var (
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

const (
	snapshotMagic   = "gsb-extraction-template-registry"
	snapshotVersion = 1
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
	mu    sync.RWMutex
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

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotState struct {
	Config RegistryConfig          `json:"config"`
	Now    time.Time               `json:"now"`
	Order  int                     `json:"order"`
	Sites  map[string]snapshotSite `json:"sites"`
}

type snapshotSite struct {
	Templates []Template       `json:"templates"`
	Active    string           `json:"active"`
	Previous  string           `json:"previous"`
	History   []RollbackRecord `json:"history"`
}

// NewExtractionTemplateRegistry builds an empty registry with the given limits.
func NewExtractionTemplateRegistry(cfg RegistryConfig) *ExtractionTemplateRegistry {
	return &ExtractionTemplateRegistry{
		cfg:   normalizeConfig(cfg),
		now:   time.Now(),
		sites: map[string]*siteRegistry{},
	}
}

// SetNow injects the clock used by creation, canary and activation records.
func (r *ExtractionTemplateRegistry) SetNow(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
}

// CreateTemplate adds a fresh draft version for a site.
func (r *ExtractionTemplateRegistry) CreateTemplate(spec TemplateSpec) (Template, error) {
	if strings.TrimSpace(spec.Site) == "" {
		return Template{}, ErrInvalidSite
	}
	if strings.TrimSpace(spec.Version) == "" {
		return Template{}, ErrInvalidVersion
	}
	if len(spec.Selectors) == 0 {
		return Template{}, ErrEmptySelectors
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(spec.Selectors) > r.cfg.MaxSelectors {
		return Template{}, ErrSelectorLimit
	}

	sr := r.sites[spec.Site]
	if sr != nil {
		if findTemplate(sr, spec.Version) != nil {
			return Template{}, ErrDuplicateVersion
		}
		if len(sr.templates) >= r.cfg.MaxVersionsPerSite {
			return Template{}, ErrVersionLimit
		}
	} else {
		sr = &siteRegistry{}
	}

	r.order++
	tpl := &Template{
		Site:         spec.Site,
		Version:      spec.Version,
		State:        TemplateDraft,
		Selectors:    append([]SelectorSpec(nil), spec.Selectors...),
		CreatedOrder: r.order,
		CreatedAt:    r.now,
		UpdatedAt:    r.now,
	}
	sr.templates = append(sr.templates, tpl)
	r.sites[spec.Site] = sr
	return cloneTemplate(tpl), nil
}

// Publish moves a draft version into canary.
func (r *ExtractionTemplateRegistry) Publish(site, version string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	tpl, err := r.lookup(site, version)
	if err != nil {
		return err
	}
	if tpl.State != TemplateDraft {
		return ErrInvalidState
	}
	tpl.State = TemplateCanary
	tpl.CanaryPassed = false
	tpl.LastCanary = CanaryRun{}
	tpl.UpdatedAt = r.now
	return nil
}

// Canary records one canary verification run for a version.
func (r *ExtractionTemplateRegistry) Canary(site, version string, trafficPercent int, hitRate, missingRate float64) (CanaryRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	tpl, err := r.lookup(site, version)
	if err != nil {
		return CanaryRun{}, err
	}
	if tpl.State != TemplateCanary {
		return CanaryRun{}, ErrInvalidState
	}
	if trafficPercent <= 0 || trafficPercent > 100 {
		return CanaryRun{}, ErrInvalidTraffic
	}
	if !validRate(hitRate) || !validRate(missingRate) {
		return CanaryRun{}, ErrInvalidRate
	}

	passed := trafficPercent >= r.cfg.MinCanaryPercent &&
		hitRate >= r.cfg.MinHitRate &&
		missingRate <= r.cfg.MaxMissingRate
	run := CanaryRun{
		Version:        version,
		TrafficPercent: trafficPercent,
		HitRate:        hitRate,
		MissingRate:    missingRate,
		Passed:         passed,
		RecordedAt:     r.now,
	}
	tpl.LastCanary = run
	tpl.CanaryPassed = passed
	tpl.UpdatedAt = r.now
	return run, nil
}

// Validate reports whether the latest canary run of a version passed.
func (r *ExtractionTemplateRegistry) Validate(site, version string) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	tpl, err := r.lookup(site, version)
	if err != nil {
		return false, err
	}
	if tpl.State != TemplateCanary {
		return false, ErrInvalidState
	}
	return tpl.CanaryPassed, nil
}

// Activate makes a verified version the only active version of its site.
func (r *ExtractionTemplateRegistry) Activate(site, version, reason string, force bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	tpl, err := r.lookup(site, version)
	if err != nil {
		return err
	}
	if force && strings.TrimSpace(reason) == "" {
		return ErrForceReasonRequired
	}

	sr := r.sites[site]
	if sr.active == version && tpl.State == TemplateActive {
		return nil
	}
	if tpl.State != TemplateCanary {
		return ErrInvalidState
	}
	if !force && !tpl.CanaryPassed {
		return ErrNotCanaryVerified
	}

	if sr.active != "" {
		if old := findTemplate(sr, sr.active); old != nil {
			old.State = TemplateRetired
			old.RetiredAt = r.now
			old.UpdatedAt = r.now
		}
		sr.previous = sr.active
	} else {
		sr.previous = ""
	}

	tpl.State = TemplateActive
	tpl.RetiredAt = time.Time{}
	tpl.UpdatedAt = r.now
	tpl.Forced = force
	if force {
		tpl.ForceReason = reason
	} else {
		tpl.ForceReason = ""
	}
	sr.active = version
	return nil
}

// Rollback restores the previous active version of a site.
func (r *ExtractionTemplateRegistry) Rollback(site, reason string) (string, error) {
	if strings.TrimSpace(reason) == "" {
		return "", ErrReasonRequired
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	sr := r.sites[site]
	if sr == nil {
		return "", ErrSiteNotFound
	}
	if sr.previous == "" {
		return "", ErrNoRollbackTarget
	}
	restored := findTemplate(sr, sr.previous)
	if restored == nil {
		return "", ErrNoRollbackTarget
	}

	replaced := sr.active
	if replaced != "" {
		if failed := findTemplate(sr, replaced); failed != nil {
			failed.State = TemplateRetired
			failed.RetiredAt = r.now
			failed.UpdatedAt = r.now
		}
	}
	restored.State = TemplateActive
	restored.RetiredAt = time.Time{}
	restored.UpdatedAt = r.now

	sr.history = append(sr.history, RollbackRecord{
		Site:       site,
		Restored:   restored.Version,
		Replaced:   replaced,
		Reason:     reason,
		RecordedAt: r.now,
	})
	if len(sr.history) > r.cfg.MaxHistory {
		sr.history = append([]RollbackRecord(nil), sr.history[len(sr.history)-r.cfg.MaxHistory:]...)
	}

	sr.active = restored.Version
	sr.previous = ""
	return restored.Version, nil
}

// Resolve returns the active template of a site.
func (r *ExtractionTemplateRegistry) Resolve(site string) (Template, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	sr := r.sites[site]
	if sr == nil {
		return Template{}, ErrSiteNotFound
	}
	if sr.active == "" {
		return Template{}, ErrNoActiveTemplate
	}
	tpl := findTemplate(sr, sr.active)
	if tpl == nil || tpl.State != TemplateActive {
		return Template{}, ErrNoActiveTemplate
	}
	return cloneTemplate(tpl), nil
}

// Query lists every version of a site in creation order.
func (r *ExtractionTemplateRegistry) Query(site string) ([]Template, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	sr := r.sites[site]
	if sr == nil {
		return nil, ErrSiteNotFound
	}
	out := make([]Template, 0, len(sr.templates))
	for _, tpl := range sr.templates {
		out = append(out, cloneTemplate(tpl))
	}
	return out, nil
}

// History lists the rollback records of a site.
func (r *ExtractionTemplateRegistry) History(site string) ([]RollbackRecord, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	sr := r.sites[site]
	if sr == nil {
		return nil, ErrSiteNotFound
	}
	return append([]RollbackRecord(nil), sr.history...), nil
}

// Snapshot serialises versions, activation pointers and rollback history.
func (r *ExtractionTemplateRegistry) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	state := snapshotState{
		Config: r.cfg,
		Now:    r.now,
		Order:  r.order,
		Sites:  make(map[string]snapshotSite, len(r.sites)),
	}
	for site, sr := range r.sites {
		siteSnap := snapshotSite{
			Active:    sr.active,
			Previous:  sr.previous,
			History:   append([]RollbackRecord(nil), sr.history...),
			Templates: make([]Template, 0, len(sr.templates)),
		}
		for _, tpl := range sr.templates {
			siteSnap.Templates = append(siteSnap.Templates, cloneTemplate(tpl))
		}
		state.Sites[site] = siteSnap
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the registry from a snapshot payload.
func (r *ExtractionTemplateRegistry) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = restored.cfg
	r.now = restored.now
	r.order = restored.order
	r.sites = restored.sites
	return nil
}

func normalizeConfig(cfg RegistryConfig) RegistryConfig {
	if cfg.MaxVersionsPerSite <= 0 {
		cfg.MaxVersionsPerSite = DefaultMaxVersionsPerSite
	}
	if cfg.MaxSelectors <= 0 {
		cfg.MaxSelectors = DefaultMaxSelectors
	}
	if cfg.MinCanaryPercent <= 0 {
		cfg.MinCanaryPercent = DefaultMinCanaryPercent
	}
	if cfg.MinCanaryPercent > 100 {
		cfg.MinCanaryPercent = 100
	}
	if cfg.MinHitRate <= 0 {
		cfg.MinHitRate = DefaultMinHitRate
	}
	if cfg.MinHitRate > 1 {
		cfg.MinHitRate = 1
	}
	if cfg.MaxMissingRate <= 0 {
		cfg.MaxMissingRate = DefaultMaxMissingRate
	}
	if cfg.MaxMissingRate > 1 {
		cfg.MaxMissingRate = 1
	}
	if cfg.MaxHistory <= 0 {
		cfg.MaxHistory = DefaultMaxHistory
	}
	return cfg
}

func validRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= 0 && rate <= 1
}

func cloneTemplate(tpl *Template) Template {
	if tpl == nil {
		return Template{}
	}
	out := *tpl
	out.Selectors = append([]SelectorSpec(nil), tpl.Selectors...)
	return out
}

func findTemplate(sr *siteRegistry, version string) *Template {
	if sr == nil {
		return nil
	}
	for _, tpl := range sr.templates {
		if tpl.Version == version {
			return tpl
		}
	}
	return nil
}

func (r *ExtractionTemplateRegistry) lookup(site, version string) (*Template, error) {
	sr := r.sites[site]
	if sr == nil {
		return nil, ErrSiteNotFound
	}
	tpl := findTemplate(sr, version)
	if tpl == nil {
		return nil, ErrVersionNotFound
	}
	return tpl, nil
}

type decodedRegistry struct {
	cfg   RegistryConfig
	now   time.Time
	order int
	sites map[string]*siteRegistry
}

func decodeSnapshot(data []byte) (*decodedRegistry, error) {
	var envelope snapshotEnvelope
	if err := decodeJSON(data, &envelope); err != nil {
		return nil, err
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return nil, ErrBadSnapshot
	}

	var state snapshotState
	if err := decodeJSON(envelope.Payload, &state); err != nil {
		return nil, err
	}

	cfg := normalizeConfig(state.Config)
	if state.Order < 0 {
		return nil, ErrBadSnapshot
	}
	sites := make(map[string]*siteRegistry, len(state.Sites))
	seenOrders := make(map[int]struct{})
	maxOrder := 0
	for site, siteSnap := range state.Sites {
		if strings.TrimSpace(site) == "" || len(siteSnap.Templates) == 0 || len(siteSnap.Templates) > cfg.MaxVersionsPerSite {
			return nil, ErrBadSnapshot
		}
		if len(siteSnap.History) > cfg.MaxHistory {
			return nil, ErrBadSnapshot
		}
		sr := &siteRegistry{
			templates: make([]*Template, 0, len(siteSnap.Templates)),
			active:    siteSnap.Active,
			previous:  siteSnap.Previous,
			history:   append([]RollbackRecord(nil), siteSnap.History...),
		}
		versions := make(map[string]*Template, len(siteSnap.Templates))
		activeCount := 0
		lastOrder := -1
		for i := range siteSnap.Templates {
			tpl := siteSnap.Templates[i]
			if strings.TrimSpace(tpl.Site) == "" || tpl.Site != site || strings.TrimSpace(tpl.Version) == "" {
				return nil, ErrBadSnapshot
			}
			if len(tpl.Selectors) == 0 || len(tpl.Selectors) > cfg.MaxSelectors {
				return nil, ErrBadSnapshot
			}
			if tpl.CreatedOrder <= 0 || tpl.CreatedOrder <= lastOrder {
				return nil, ErrBadSnapshot
			}
			if _, exists := seenOrders[tpl.CreatedOrder]; exists {
				return nil, ErrBadSnapshot
			}
			switch tpl.State {
			case TemplateDraft, TemplateCanary, TemplateActive, TemplateRetired:
			default:
				return nil, ErrBadSnapshot
			}
			if tpl.State == TemplateActive {
				activeCount++
				if tpl.Version != sr.active {
					return nil, ErrBadSnapshot
				}
			}
			tpl.Selectors = append([]SelectorSpec(nil), tpl.Selectors...)
			copied := tpl
			if prev := versions[copied.Version]; prev != nil {
				return nil, ErrBadSnapshot
			}
			versions[copied.Version] = &copied
			sr.templates = append(sr.templates, &copied)
			lastOrder = copied.CreatedOrder
			if copied.CreatedOrder > maxOrder {
				maxOrder = copied.CreatedOrder
			}
			seenOrders[copied.CreatedOrder] = struct{}{}
		}
		if sr.active == "" {
			if activeCount != 0 {
				return nil, ErrBadSnapshot
			}
		} else if activeCount != 1 || versions[sr.active] == nil {
			return nil, ErrBadSnapshot
		}
		if sr.previous != "" {
			prev := versions[sr.previous]
			if prev == nil || prev.State != TemplateRetired || sr.previous == sr.active {
				return nil, ErrBadSnapshot
			}
		}
		for _, record := range sr.history {
			if record.Site != site || strings.TrimSpace(record.Reason) == "" {
				return nil, ErrBadSnapshot
			}
			if versions[record.Restored] == nil || (record.Replaced != "" && versions[record.Replaced] == nil) {
				return nil, ErrBadSnapshot
			}
		}
		sites[site] = sr
	}
	if state.Order < maxOrder {
		return nil, ErrBadSnapshot
	}

	return &decodedRegistry{
		cfg:   cfg,
		now:   state.Now,
		order: state.Order,
		sites: sites,
	}, nil
}

func decodeJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	return nil
}
