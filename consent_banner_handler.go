package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidSite         = errors.New("invalid site")
	ErrUnknownJurisdiction = errors.New("unknown jurisdiction")
	ErrPolicyNotFound      = errors.New("consent policy not configured")
	ErrInvalidMode         = errors.New("invalid consent mode")
	ErrModeNotAllowed      = errors.New("consent mode not allowed by policy")
	ErrBannerNotDetected   = errors.New("consent banner not detected")
	ErrAlreadyClosed       = errors.New("consent banner already closed")
	ErrInvalidCategory     = errors.New("invalid consent category")
	ErrCategoryLimit       = errors.New("consent category limit reached")
	ErrInvalidLayer        = errors.New("invalid banner layer")
	ErrAttemptsExhausted   = errors.New("consent attempts exhausted")
	ErrNoPendingChoice     = errors.New("no pending consent choice")
	ErrNoMemory            = errors.New("no remembered consent choice")
	ErrSiteLimit           = errors.New("site limit reached")
	ErrSiteNotFound        = errors.New("site not tracked")
	ErrMemoryLimit         = errors.New("site memory limit reached")
	ErrBadSnapshot         = errors.New("malformed consent snapshot")
)

// Consent modes.
const (
	ConsentAcceptAll     = "accept_all"
	ConsentEssentialOnly = "essential_only"
	ConsentReject        = "reject"
)

// Jurisdictions known by the handler.
const (
	JurisdictionEU         = "EU"
	JurisdictionCalifornia = "US-CA"
	JurisdictionBrazil     = "BR"
	JurisdictionChina      = "CN"
)

// KnownJurisdictions lists the jurisdiction codes accepted by SetPolicy.
var KnownJurisdictions = []string{
	JurisdictionEU,
	JurisdictionCalifornia,
	JurisdictionBrazil,
	JurisdictionChina,
}

// Defaults applied when the handler configuration leaves a field unset.
const (
	DefaultMaxSites      = 32
	DefaultMaxAttempts   = 3
	DefaultMaxLayer      = 2
	DefaultMaxCategories = 8
	DefaultMaxMemory     = 64
)

// ConsentPolicy is the per site and jurisdiction consent strategy.
type ConsentPolicy struct {
	Site         string
	Jurisdiction string
	Mode         string
	Categories   []string
}

// BannerElement is one candidate button found in the page.
type BannerElement struct {
	Selector    string
	Categories  []string
	InShadowDOM bool
	InIframe    bool
	Visible     bool
	Clickable   bool
}

// BannerProbe is the detection result reported by the page driver.
type BannerProbe struct {
	Layer    int
	Elements []BannerElement
}

// DetectedBanner describes the banner found on a page.
type DetectedBanner struct {
	Site       string
	Layer      int
	Buttons    int
	Categories []string
}

// ConsentChoice is one selection attempt on a banner.
type ConsentChoice struct {
	Site       string
	Mode       string
	Categories []string
	Attempt    int
	Verified   bool
	Reason     string
}

// SiteMemory is the verified choice remembered for a site.
type SiteMemory struct {
	Site       string
	Mode       string
	Categories []string
	VerifiedAt time.Time
}

// SiteState reports the consent tracking state of one site.
type SiteState struct {
	Site       string
	PolicySet  bool
	Detected   bool
	Open       bool
	Closed     bool
	Attempts   int
	LastChoice ConsentChoice
	Memory     SiteMemory
	HasMemory  bool
}

// HandlerConfig carries the hard limits of the handler.
type HandlerConfig struct {
	MaxSites      int
	MaxAttempts   int
	MaxLayer      int
	MaxCategories int
	MaxMemory     int
}

// ConsentBannerHandler handles consent banners per site and jurisdiction.
type ConsentBannerHandler struct {
	mu    sync.Mutex
	cfg   HandlerConfig
	now   time.Time
	sites map[string]*siteConsent
}

type siteConsent struct {
	policy     ConsentPolicy
	hasPolicy  bool
	detected   bool
	layer      int
	open       bool
	closed     bool
	attempts   int
	pending    bool
	lastChoice ConsentChoice
	memory     SiteMemory
	hasMemory  bool
}

func normalizedConfig(cfg HandlerConfig) HandlerConfig {
	if cfg.MaxSites <= 0 {
		cfg.MaxSites = DefaultMaxSites
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = DefaultMaxAttempts
	}
	if cfg.MaxLayer <= 0 {
		cfg.MaxLayer = DefaultMaxLayer
	}
	if cfg.MaxCategories <= 0 {
		cfg.MaxCategories = DefaultMaxCategories
	}
	if cfg.MaxMemory <= 0 {
		cfg.MaxMemory = DefaultMaxMemory
	}
	return cfg
}

func normalizeSite(site string) (string, error) {
	site = strings.TrimSpace(site)
	if site == "" {
		return "", ErrInvalidSite
	}
	return site, nil
}

func validMode(mode string) bool {
	switch mode {
	case ConsentAcceptAll, ConsentEssentialOnly, ConsentReject:
		return true
	default:
		return false
	}
}

func validJurisdiction(jurisdiction string) bool {
	switch strings.TrimSpace(jurisdiction) {
	case JurisdictionEU, JurisdictionCalifornia, JurisdictionBrazil, JurisdictionChina:
		return true
	default:
		return false
	}
}

func copyStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

func normalizeCategories(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func categoryEntryCount(values []string) int {
	count := 0
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			count++
		}
	}
	return count
}

func copyPolicy(policy ConsentPolicy) ConsentPolicy {
	policy.Categories = copyStrings(policy.Categories)
	return policy
}

func copyChoice(choice ConsentChoice) ConsentChoice {
	choice.Categories = copyStrings(choice.Categories)
	return choice
}

func copyMemory(memory SiteMemory) SiteMemory {
	memory.Categories = copyStrings(memory.Categories)
	return memory
}

// NewConsentBannerHandler builds an empty handler with the given limits.
func NewConsentBannerHandler(cfg HandlerConfig) *ConsentBannerHandler {
	return &ConsentBannerHandler{
		cfg:   normalizedConfig(cfg),
		now:   time.Now(),
		sites: map[string]*siteConsent{},
	}
}

// SetNow injects the clock used by memory records.
func (h *ConsentBannerHandler) SetNow(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = now
}

// SetPolicy stores the consent strategy of a site.
func (h *ConsentBannerHandler) SetPolicy(p ConsentPolicy) error {
	site, err := normalizeSite(p.Site)
	if err != nil {
		return err
	}
	jurisdiction := strings.TrimSpace(p.Jurisdiction)
	if !validJurisdiction(jurisdiction) {
		return ErrUnknownJurisdiction
	}
	if !validMode(p.Mode) {
		return ErrInvalidMode
	}
	if categoryEntryCount(p.Categories) > h.cfg.MaxCategories {
		return ErrCategoryLimit
	}
	categories := normalizeCategories(p.Categories)

	h.mu.Lock()
	defer h.mu.Unlock()

	s := h.sites[site]
	if s == nil {
		if len(h.sites) >= h.cfg.MaxSites {
			return ErrSiteLimit
		}
		s = &siteConsent{}
		h.sites[site] = s
	}
	s.policy = ConsentPolicy{
		Site:         site,
		Jurisdiction: jurisdiction,
		Mode:         p.Mode,
		Categories:   categories,
	}
	s.hasPolicy = true
	return nil
}

// Detect inspects a page probe and records the banner of a site.
func (h *ConsentBannerHandler) Detect(site string, probe BannerProbe) (DetectedBanner, error) {
	site, err := normalizeSite(site)
	if err != nil {
		return DetectedBanner{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s := h.sites[site]
	if s == nil || !s.hasPolicy {
		return DetectedBanner{}, ErrPolicyNotFound
	}
	if probe.Layer < 0 || probe.Layer > h.cfg.MaxLayer {
		return DetectedBanner{}, ErrInvalidLayer
	}

	buttons := 0
	categorySet := make(map[string]struct{})
	for _, element := range probe.Elements {
		if !element.Visible || !element.Clickable {
			continue
		}
		buttons++
		for _, category := range normalizeCategories(element.Categories) {
			categorySet[category] = struct{}{}
		}
	}
	if buttons == 0 {
		s.detected = false
		s.open = false
		s.pending = false
		return DetectedBanner{}, ErrBannerNotDetected
	}

	categories := make([]string, 0, len(categorySet))
	for category := range categorySet {
		categories = append(categories, category)
	}
	sort.Strings(categories)

	s.detected = true
	s.layer = probe.Layer
	s.open = true
	s.closed = false
	s.pending = false

	return DetectedBanner{
		Site:       site,
		Layer:      probe.Layer,
		Buttons:    buttons,
		Categories: copyStrings(categories),
	}, nil
}

// Choose records one consent selection attempt.
func (h *ConsentBannerHandler) Choose(site, mode string, categories []string) (ConsentChoice, error) {
	site, err := normalizeSite(site)
	if err != nil {
		return ConsentChoice{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s := h.sites[site]
	if s == nil {
		return ConsentChoice{}, ErrBannerNotDetected
	}
	if s.closed {
		return ConsentChoice{}, ErrAlreadyClosed
	}
	if !s.detected || !s.open {
		return ConsentChoice{}, ErrBannerNotDetected
	}

	selectedMode := mode
	if selectedMode == "" {
		selectedMode = s.policy.Mode
	} else if !validMode(selectedMode) {
		return ConsentChoice{}, ErrInvalidMode
	}
	if selectedMode != s.policy.Mode {
		return ConsentChoice{}, ErrModeNotAllowed
	}

	var chosen []string
	if selectedMode == ConsentEssentialOnly {
		if categoryEntryCount(categories) > h.cfg.MaxCategories {
			return ConsentChoice{}, ErrCategoryLimit
		}
		chosen = normalizeCategories(categories)
		allowed := make(map[string]struct{}, len(s.policy.Categories))
		for _, category := range s.policy.Categories {
			allowed[category] = struct{}{}
		}
		for _, category := range chosen {
			if _, exists := allowed[category]; !exists {
				return ConsentChoice{}, ErrInvalidCategory
			}
		}
	}

	// A verified site memory is reused without clicking again or consuming a retry.
	if s.hasMemory {
		choice := ConsentChoice{
			Site:       site,
			Mode:       s.memory.Mode,
			Categories: copyStrings(s.memory.Categories),
			Attempt:    s.attempts,
			Verified:   true,
		}
		s.lastChoice = choice
		s.pending = false
		s.open = false
		s.closed = true
		s.detected = true
		return copyChoice(choice), nil
	}

	if s.attempts >= h.cfg.MaxAttempts {
		return ConsentChoice{}, ErrAttemptsExhausted
	}
	s.attempts++
	choice := ConsentChoice{
		Site:       site,
		Mode:       selectedMode,
		Categories: copyStrings(chosen),
		Attempt:    s.attempts,
	}
	s.lastChoice = choice
	s.pending = true
	s.open = true
	s.closed = false
	s.detected = true
	return copyChoice(choice), nil
}

// Verify records whether the previous consent choice actually took effect.
func (h *ConsentBannerHandler) Verify(site string, verified bool, reason string) error {
	site, err := normalizeSite(site)
	if err != nil {
		return err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s := h.sites[site]
	if s == nil || !s.pending {
		return ErrNoPendingChoice
	}

	if !verified {
		s.lastChoice.Verified = false
		s.lastChoice.Reason = reason
		s.pending = false
		s.detected = true
		s.open = true
		s.closed = false
		return nil
	}

	if !s.hasMemory {
		memoryCount := 0
		for _, candidate := range h.sites {
			if candidate.hasMemory {
				memoryCount++
			}
		}
		if memoryCount >= h.cfg.MaxMemory {
			return ErrMemoryLimit
		}
	}

	memory := SiteMemory{
		Site:       site,
		Mode:       s.lastChoice.Mode,
		Categories: copyStrings(s.lastChoice.Categories),
		VerifiedAt: h.now,
	}
	s.memory = memory
	s.hasMemory = true
	s.lastChoice.Verified = true
	s.lastChoice.Reason = reason
	s.pending = false
	s.detected = true
	s.open = false
	s.closed = true
	return nil
}

// Remember returns the verified consent memory of a site.
func (h *ConsentBannerHandler) Remember(site string) (SiteMemory, error) {
	site, err := normalizeSite(site)
	if err != nil {
		return SiteMemory{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s := h.sites[site]
	if s == nil || !s.hasMemory {
		return SiteMemory{}, ErrNoMemory
	}
	return copyMemory(s.memory), nil
}

// Reopen makes the banner of a site active again.
func (h *ConsentBannerHandler) Reopen(site string) error {
	site, err := normalizeSite(site)
	if err != nil {
		return err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s := h.sites[site]
	if s == nil || !s.hasMemory {
		return ErrNoMemory
	}
	s.detected = true
	s.open = true
	s.closed = false
	s.pending = false
	s.lastChoice = ConsentChoice{
		Site:       site,
		Mode:       s.memory.Mode,
		Categories: copyStrings(s.memory.Categories),
		Attempt:    s.attempts,
		Verified:   true,
	}
	return nil
}

// Query reports the consent state of a site.
func (h *ConsentBannerHandler) Query(site string) (SiteState, error) {
	site, err := normalizeSite(site)
	if err != nil {
		return SiteState{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	s := h.sites[site]
	if s == nil {
		return SiteState{}, ErrSiteNotFound
	}
	return SiteState{
		Site:       site,
		PolicySet:  s.hasPolicy,
		Detected:   s.detected,
		Open:       s.open,
		Closed:     s.closed,
		Attempts:   s.attempts,
		LastChoice: copyChoice(s.lastChoice),
		Memory:     copyMemory(s.memory),
		HasMemory:  s.hasMemory,
	}, nil
}

const consentSnapshotVersion = 1

type consentSnapshot struct {
	Version int            `json:"version"`
	Sites   []siteSnapshot `json:"sites"`
}

type siteSnapshot struct {
	Site       string        `json:"site"`
	Policy     ConsentPolicy `json:"policy"`
	HasPolicy  bool          `json:"has_policy"`
	Detected   bool          `json:"detected"`
	Layer      int           `json:"layer"`
	Open       bool          `json:"open"`
	Closed     bool          `json:"closed"`
	Pending    bool          `json:"pending"`
	Attempts   int           `json:"attempts"`
	LastChoice ConsentChoice `json:"last_choice"`
	Memory     SiteMemory    `json:"memory"`
	HasMemory  bool          `json:"has_memory"`
}

// Snapshot serialises policies, memories and attempt counters.
func (h *ConsentBannerHandler) Snapshot() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	snapshot := consentSnapshot{
		Version: consentSnapshotVersion,
		Sites:   make([]siteSnapshot, 0, len(h.sites)),
	}
	for site, state := range h.sites {
		snapshot.Sites = append(snapshot.Sites, siteSnapshot{
			Site:       site,
			Policy:     copyPolicy(state.policy),
			HasPolicy:  state.hasPolicy,
			Detected:   state.detected,
			Layer:      state.layer,
			Open:       state.open,
			Closed:     state.closed,
			Pending:    state.pending,
			Attempts:   state.attempts,
			LastChoice: copyChoice(state.lastChoice),
			Memory:     copyMemory(state.memory),
			HasMemory:  state.hasMemory,
		})
	}
	sort.Slice(snapshot.Sites, func(i, j int) bool {
		return snapshot.Sites[i].Site < snapshot.Sites[j].Site
	})
	return json.Marshal(snapshot)
}

// Restore replaces the handler from a snapshot payload.
func (h *ConsentBannerHandler) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot consentSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Version != consentSnapshotVersion {
		return ErrBadSnapshot
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if len(snapshot.Sites) > h.cfg.MaxSites {
		return ErrBadSnapshot
	}

	restored := make(map[string]*siteConsent, len(snapshot.Sites))
	memoryCount := 0
	for _, item := range snapshot.Sites {
		site, err := normalizeSite(item.Site)
		if err != nil || !item.HasPolicy {
			return ErrBadSnapshot
		}
		if _, exists := restored[site]; exists {
			return ErrBadSnapshot
		}

		policySite, err := normalizeSite(item.Policy.Site)
		if err != nil || policySite != site || !validJurisdiction(item.Policy.Jurisdiction) || !validMode(item.Policy.Mode) {
			return ErrBadSnapshot
		}
		if categoryEntryCount(item.Policy.Categories) > h.cfg.MaxCategories {
			return ErrBadSnapshot
		}
		policyCategories := normalizeCategories(item.Policy.Categories)
		if item.Attempts < 0 || item.Attempts > h.cfg.MaxAttempts {
			return ErrBadSnapshot
		}
		if item.Layer < 0 || item.Layer > h.cfg.MaxLayer {
			return ErrBadSnapshot
		}
		if item.Open && item.Closed {
			return ErrBadSnapshot
		}
		if item.Open && !item.Detected {
			return ErrBadSnapshot
		}
		if item.Closed && !item.HasMemory {
			return ErrBadSnapshot
		}

		lastChoice := copyChoice(item.LastChoice)
		if categoryEntryCount(lastChoice.Categories) > h.cfg.MaxCategories {
			return ErrBadSnapshot
		}
		if item.Attempts == 0 {
			if lastChoice.Mode != "" || lastChoice.Attempt != 0 {
				return ErrBadSnapshot
			}
		} else {
			lastChoiceSite, err := normalizeSite(lastChoice.Site)
			if err != nil || lastChoiceSite != site || !validMode(lastChoice.Mode) || lastChoice.Attempt <= 0 || lastChoice.Attempt > item.Attempts {
				return ErrBadSnapshot
			}
		}
		if item.Pending {
			if item.Attempts == 0 || item.Closed || !item.Open || !item.Detected {
				return ErrBadSnapshot
			}
		}

		memory := copyMemory(item.Memory)
		if item.HasMemory {
			memorySite, err := normalizeSite(memory.Site)
			if err != nil || memorySite != site || !validMode(memory.Mode) || categoryEntryCount(memory.Categories) > h.cfg.MaxCategories {
				return ErrBadSnapshot
			}
			memoryCount++
		}

		restored[site] = &siteConsent{
			policy: ConsentPolicy{
				Site:         site,
				Jurisdiction: strings.TrimSpace(item.Policy.Jurisdiction),
				Mode:         item.Policy.Mode,
				Categories:   policyCategories,
			},
			hasPolicy:  true,
			detected:   item.Detected,
			layer:      item.Layer,
			open:       item.Open,
			closed:     item.Closed,
			attempts:   item.Attempts,
			pending:    item.Pending,
			lastChoice: lastChoice,
			memory:     memory,
			hasMemory:  item.HasMemory,
		}
	}
	if memoryCount > h.cfg.MaxMemory {
		return ErrBadSnapshot
	}

	h.sites = restored
	return nil
}
