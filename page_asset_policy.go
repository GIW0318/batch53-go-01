package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	// ErrInvalidSite reports a blank site identifier.
	ErrInvalidSite = errors.New("invalid site")
	// ErrInvalidURL reports a blank asset address.
	ErrInvalidURL = errors.New("invalid asset url")
	// ErrInvalidKind reports an unsupported asset kind.
	ErrInvalidKind = errors.New("invalid asset kind")
	// ErrInvalidRule reports a blank domain or path rule.
	ErrInvalidRule = errors.New("invalid asset rule")
	// ErrTooManyRules reports a rule set above the per-site limit.
	ErrTooManyRules = errors.New("too many asset rules")
	// ErrTooManyCritical reports a critical list above the per-site limit.
	ErrTooManyCritical = errors.New("too many critical assets")
	// ErrSiteNotFound reports a site without a policy.
	ErrSiteNotFound = errors.New("site policy not found")
	// ErrCriticalMissing reports that a critical asset did not pass integrity checks.
	ErrCriticalMissing = errors.New("critical asset not available")
	// ErrReasonRequired reports a fallback without a reason.
	ErrReasonRequired = errors.New("fallback reason required")
	// ErrFallbackLimit reports that the per-site fallback budget is used up.
	ErrFallbackLimit = errors.New("fallback limit reached")
	// ErrBadSnapshot reports a snapshot payload that cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// AssetKind classifies a page resource.
type AssetKind int

const (
	// AssetUnknown is the zero value and is not a valid decision input.
	AssetUnknown AssetKind = iota
	// AssetImage is an image resource.
	AssetImage
	// AssetFont is a font resource.
	AssetFont
	// AssetMedia is an audio or video resource.
	AssetMedia
	// AssetScript is a script resource.
	AssetScript
)

// Decision reason codes.
const (
	ReasonAllowed       = "allowed"
	ReasonBlockedKind   = "blocked_kind"
	ReasonBlockedDomain = "blocked_domain"
	ReasonBlockedPath   = "blocked_path"
	ReasonCritical      = "critical"
)

// Decision is the verdict for one resource of one page.
type Decision struct {
	Site    string
	URL     string
	Kind    AssetKind
	Allowed bool
	Reason  string
}

// SitePolicy is the interception policy configured for one site.
type SitePolicy struct {
	Site           string
	BlockedKinds   []AssetKind
	BlockedDomains []string
	BlockedPaths   []string
	Digests        map[string]string
}

// LoadedAsset is one resource reported by the page loader.
type LoadedAsset struct {
	URL      string
	Kind     AssetKind
	Digest   string
	TimedOut bool
}

// IntegrityReport is the outcome of one critical asset verification.
type IntegrityReport struct {
	Site       string
	Checked    int
	Missing    []string
	Mismatched []string
	TimedOut   []string
	OK         bool
}

// LoadMode selects the load plan of one page.
type LoadMode int

const (
	// LoadByPolicy applies the configured interception rules.
	LoadByPolicy LoadMode = iota
	// LoadFull loads every resource of the page.
	LoadFull
)

// LoadPlan describes how the current page must be loaded.
type LoadPlan struct {
	Site   string
	Mode   LoadMode
	Reload bool
	Reason string
}

// AssetStats reports the per-site counters of the policy engine.
type AssetStats struct {
	Site           string
	Decisions      int
	Allowed        int
	Blocked        int
	CriticalAssets int
	Fallbacks      int
	Verified       int
	Failures       int
}

// PolicyConfig carries the hard limits of the policy engine.
type PolicyConfig struct {
	MaxRulesPerSite   int
	MaxCriticalAssets int
	MaxFallbacks      int
}

// AssetPolicy decides which page resources are loaded for a site and verifies
// that the declared critical assets survived the load.
type AssetPolicy struct {
	mu    sync.Mutex
	cfg   PolicyConfig
	sites map[string]*siteState
}

type siteState struct {
	policy     SitePolicy
	critical   map[string]struct{}
	stats      AssetStats
	lastReport IntegrityReport
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	State    json.RawMessage `json:"state"`
	Checksum string          `json:"checksum"`
}

type snapshotState struct {
	Sites []snapshotSite `json:"sites"`
}

type snapshotSite struct {
	Site       string          `json:"site"`
	Policy     SitePolicy      `json:"policy"`
	Critical   []string        `json:"critical"`
	Stats      AssetStats      `json:"stats"`
	LastReport IntegrityReport `json:"last_report"`
}

// NewAssetPolicy builds an empty policy engine with the given limits.
func NewAssetPolicy(cfg PolicyConfig) *AssetPolicy {
	if cfg.MaxRulesPerSite < 0 {
		cfg.MaxRulesPerSite = 0
	}
	if cfg.MaxCriticalAssets < 0 {
		cfg.MaxCriticalAssets = 0
	}
	if cfg.MaxFallbacks < 0 {
		cfg.MaxFallbacks = 0
	}
	return &AssetPolicy{
		cfg:   cfg,
		sites: make(map[string]*siteState),
	}
}

// SetPolicy installs or replaces the interception policy of a site.
func (p *AssetPolicy) SetPolicy(site string, policy SitePolicy) error {
	site = strings.TrimSpace(site)
	if site == "" {
		return ErrInvalidSite
	}
	policy, err := p.normalizePolicy(site, policy)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sites == nil {
		p.sites = make(map[string]*siteState)
	}

	current := p.sites[site]
	critical := make(map[string]struct{})
	if current != nil {
		for assetURL := range current.critical {
			critical[assetURL] = struct{}{}
		}
	}
	for assetURL := range policy.Digests {
		critical[assetURL] = struct{}{}
	}
	if len(critical) > p.cfg.MaxCriticalAssets {
		return ErrTooManyCritical
	}

	if current == nil {
		current = &siteState{stats: AssetStats{Site: site}}
		p.sites[site] = current
	}
	current.policy = policy
	current.critical = critical
	return nil
}

// Decide returns the load verdict for one resource.
func (p *AssetPolicy) Decide(site, url string, kind AssetKind) (Decision, error) {
	site = strings.TrimSpace(site)
	if site == "" {
		return Decision{}, ErrInvalidSite
	}
	assetURL := strings.TrimSpace(url)
	if assetURL == "" {
		return Decision{}, ErrInvalidURL
	}
	if !validAssetKind(kind) {
		return Decision{}, ErrInvalidKind
	}
	parsed, err := parseAssetURL(assetURL)
	if err != nil {
		return Decision{}, ErrInvalidURL
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.sites[site]
	if current == nil {
		return Decision{}, ErrSiteNotFound
	}

	decision := Decision{Site: site, URL: assetURL, Kind: kind}
	if _, ok := current.critical[assetURL]; ok {
		decision.Allowed = true
		decision.Reason = ReasonCritical
	} else if containsKind(current.policy.BlockedKinds, kind) {
		decision.Reason = ReasonBlockedKind
	} else if blockedDomain(parsed, current.policy.BlockedDomains) {
		decision.Reason = ReasonBlockedDomain
	} else if blockedPath(parsed, current.policy.BlockedPaths) {
		decision.Reason = ReasonBlockedPath
	} else {
		decision.Allowed = true
		decision.Reason = ReasonAllowed
	}

	current.stats.Decisions++
	if decision.Allowed {
		current.stats.Allowed++
	} else {
		current.stats.Blocked++
	}
	return decision, nil
}

// MarkCritical adds addresses to the critical asset list of a site.
func (p *AssetPolicy) MarkCritical(site string, urls []string) error {
	site = strings.TrimSpace(site)
	if site == "" {
		return ErrInvalidSite
	}

	toAdd := make([]string, 0, len(urls))
	pending := make(map[string]struct{}, len(urls))
	for _, rawURL := range urls {
		assetURL := strings.TrimSpace(rawURL)
		if assetURL == "" {
			return ErrInvalidURL
		}
		if _, ok := pending[assetURL]; ok {
			continue
		}
		pending[assetURL] = struct{}{}
		toAdd = append(toAdd, assetURL)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.sites[site]
	if current == nil {
		return ErrSiteNotFound
	}

	newCount := len(current.critical)
	for _, assetURL := range toAdd {
		if _, ok := current.critical[assetURL]; !ok {
			newCount++
		}
	}
	if newCount > p.cfg.MaxCriticalAssets {
		return ErrTooManyCritical
	}
	for _, assetURL := range toAdd {
		current.critical[assetURL] = struct{}{}
	}
	return nil
}

// Verify checks the loaded critical assets against the declared digests.
func (p *AssetPolicy) Verify(site string, loaded []LoadedAsset) (IntegrityReport, error) {
	site = strings.TrimSpace(site)
	if site == "" {
		return IntegrityReport{}, ErrInvalidSite
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.sites[site]
	if current == nil {
		return IntegrityReport{}, ErrSiteNotFound
	}

	loadedByURL := make(map[string][]LoadedAsset)
	for _, asset := range loaded {
		assetURL := strings.TrimSpace(asset.URL)
		if assetURL == "" {
			continue
		}
		loadedByURL[assetURL] = append(loadedByURL[assetURL], asset)
	}

	criticalURLs := make([]string, 0, len(current.critical))
	for assetURL := range current.critical {
		criticalURLs = append(criticalURLs, assetURL)
	}
	sort.Strings(criticalURLs)

	report := IntegrityReport{
		Site:    site,
		Checked: len(criticalURLs),
		OK:      true,
	}
	for _, assetURL := range criticalURLs {
		assets := loadedByURL[assetURL]
		if len(assets) == 0 {
			report.Missing = append(report.Missing, assetURL)
			report.OK = false
			continue
		}

		expectedDigest, hasDigest := current.policy.Digests[assetURL]
		nonTimedOut := false
		mismatched := false
		passed := false
		for _, asset := range assets {
			if asset.TimedOut {
				continue
			}
			nonTimedOut = true
			if !hasDigest || asset.Digest == expectedDigest {
				passed = true
				break
			}
			mismatched = true
		}
		switch {
		case passed:
		case !nonTimedOut:
			report.TimedOut = append(report.TimedOut, assetURL)
			report.OK = false
		case mismatched:
			report.Mismatched = append(report.Mismatched, assetURL)
			report.OK = false
		default:
			report.Missing = append(report.Missing, assetURL)
			report.OK = false
		}
	}

	current.stats.Verified++
	current.lastReport = cloneIntegrityReport(report)
	if !report.OK {
		current.stats.Failures++
		return report, ErrCriticalMissing
	}
	return report, nil
}

// Fallback returns the full load plan of the current page.
func (p *AssetPolicy) Fallback(site, reason string) (LoadPlan, error) {
	site = strings.TrimSpace(site)
	if site == "" {
		return LoadPlan{}, ErrInvalidSite
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return LoadPlan{}, ErrReasonRequired
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.sites[site]
	if current == nil {
		return LoadPlan{}, ErrSiteNotFound
	}
	if current.stats.Fallbacks >= p.cfg.MaxFallbacks {
		return LoadPlan{}, ErrFallbackLimit
	}
	current.stats.Fallbacks++
	return LoadPlan{
		Site:   site,
		Mode:   LoadFull,
		Reload: true,
		Reason: reason,
	}, nil
}

// Stats reports the counters of a site.
func (p *AssetPolicy) Stats(site string) (AssetStats, error) {
	site = strings.TrimSpace(site)
	if site == "" {
		return AssetStats{}, ErrInvalidSite
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.sites[site]
	if current == nil {
		return AssetStats{}, ErrSiteNotFound
	}
	stats := current.stats
	stats.Site = site
	stats.CriticalAssets = len(current.critical)
	return stats, nil
}

// Reset drops every record of a site.
func (p *AssetPolicy) Reset(site string) error {
	site = strings.TrimSpace(site)
	if site == "" {
		return ErrInvalidSite
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.sites[site]; !ok {
		return ErrSiteNotFound
	}
	delete(p.sites, site)
	return nil
}

// Query returns the installed policy of a site.
func (p *AssetPolicy) Query(site string) (SitePolicy, error) {
	site = strings.TrimSpace(site)
	if site == "" {
		return SitePolicy{}, ErrInvalidSite
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.sites[site]
	if current == nil {
		return SitePolicy{}, ErrSiteNotFound
	}
	return cloneSitePolicy(current.policy), nil
}

// Snapshot serialises the policy engine state.
func (p *AssetPolicy) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	names := make([]string, 0, len(p.sites))
	for site := range p.sites {
		names = append(names, site)
	}
	sort.Strings(names)

	state := snapshotState{Sites: make([]snapshotSite, 0, len(names))}
	for _, site := range names {
		current := p.sites[site]
		critical := make([]string, 0, len(current.critical))
		for assetURL := range current.critical {
			critical = append(critical, assetURL)
		}
		sort.Strings(critical)

		stats := current.stats
		stats.Site = site
		stats.CriticalAssets = len(critical)
		state.Sites = append(state.Sites, snapshotSite{
			Site:       site,
			Policy:     cloneSitePolicy(current.policy),
			Critical:   critical,
			Stats:      stats,
			LastReport: cloneIntegrityReport(current.lastReport),
		})
	}

	encodedState, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		State:    encodedState,
		Checksum: snapshotChecksum(snapshotVersion, encodedState),
	}
	return json.Marshal(envelope)
}

// Restore replaces the policy engine state from a snapshot payload.
func (p *AssetPolicy) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	if envelope.Checksum != snapshotChecksum(envelope.Version, envelope.State) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}

	next := make(map[string]*siteState, len(state.Sites))
	for _, saved := range state.Sites {
		site := strings.TrimSpace(saved.Site)
		if site == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := next[site]; duplicate {
			return ErrBadSnapshot
		}

		policy, err := p.normalizePolicy(site, saved.Policy)
		if err != nil {
			return ErrBadSnapshot
		}
		critical := make(map[string]struct{}, len(saved.Critical))
		for _, rawURL := range saved.Critical {
			assetURL := strings.TrimSpace(rawURL)
			if assetURL == "" {
				return ErrBadSnapshot
			}
			if _, duplicate := critical[assetURL]; duplicate {
				return ErrBadSnapshot
			}
			critical[assetURL] = struct{}{}
		}
		for assetURL := range policy.Digests {
			if _, ok := critical[assetURL]; !ok {
				return ErrBadSnapshot
			}
		}
		if len(critical) > p.cfg.MaxCriticalAssets {
			return ErrBadSnapshot
		}

		stats := saved.Stats
		if stats.Site != "" && stats.Site != site {
			return ErrBadSnapshot
		}
		if stats.Decisions < 0 || stats.Allowed < 0 || stats.Blocked < 0 ||
			stats.CriticalAssets < 0 || stats.Fallbacks < 0 ||
			stats.Verified < 0 || stats.Failures < 0 {
			return ErrBadSnapshot
		}
		if stats.Decisions != stats.Allowed+stats.Blocked {
			return ErrBadSnapshot
		}
		if stats.CriticalAssets != len(critical) {
			return ErrBadSnapshot
		}
		if stats.Fallbacks > p.cfg.MaxFallbacks || stats.Failures > stats.Verified {
			return ErrBadSnapshot
		}
		stats.Site = site

		report := cloneIntegrityReport(saved.LastReport)
		if report.Site != "" && report.Site != site {
			return ErrBadSnapshot
		}
		report.Site = site
		if report.Checked < 0 {
			return ErrBadSnapshot
		}

		next[site] = &siteState{
			policy:     policy,
			critical:   critical,
			stats:      stats,
			lastReport: report,
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.sites = next
	return nil
}

func (p *AssetPolicy) normalizePolicy(site string, policy SitePolicy) (SitePolicy, error) {
	ruleCount := len(policy.BlockedKinds) + len(policy.BlockedDomains) + len(policy.BlockedPaths)
	if ruleCount > p.cfg.MaxRulesPerSite {
		return SitePolicy{}, ErrTooManyRules
	}

	blockedKinds := make([]AssetKind, len(policy.BlockedKinds))
	for i, kind := range policy.BlockedKinds {
		if !validAssetKind(kind) {
			return SitePolicy{}, ErrInvalidKind
		}
		blockedKinds[i] = kind
	}

	blockedDomains := make([]string, len(policy.BlockedDomains))
	for i, domain := range policy.BlockedDomains {
		domain = strings.TrimSpace(domain)
		if domain == "" {
			return SitePolicy{}, ErrInvalidRule
		}
		blockedDomains[i] = domain
	}

	blockedPaths := make([]string, len(policy.BlockedPaths))
	for i, path := range policy.BlockedPaths {
		path = strings.TrimSpace(path)
		if path == "" {
			return SitePolicy{}, ErrInvalidRule
		}
		blockedPaths[i] = path
	}

	var digests map[string]string
	if policy.Digests != nil {
		digests = make(map[string]string, len(policy.Digests))
		for rawURL, digest := range policy.Digests {
			assetURL := strings.TrimSpace(rawURL)
			if assetURL == "" {
				return SitePolicy{}, ErrInvalidURL
			}
			digests[assetURL] = digest
		}
	}

	return SitePolicy{
		Site:           site,
		BlockedKinds:   blockedKinds,
		BlockedDomains: blockedDomains,
		BlockedPaths:   blockedPaths,
		Digests:        digests,
	}, nil
}

func validAssetKind(kind AssetKind) bool {
	switch kind {
	case AssetImage, AssetFont, AssetMedia, AssetScript:
		return true
	default:
		return false
	}
}

func parseAssetURL(assetURL string) (*url.URL, error) {
	parsed, err := url.Parse(assetURL)
	if err != nil || parsed == nil {
		return nil, ErrInvalidURL
	}
	return parsed, nil
}

func containsKind(kinds []AssetKind, kind AssetKind) bool {
	for _, blocked := range kinds {
		if blocked == kind {
			return true
		}
	}
	return false
}

func blockedDomain(parsed *url.URL, blockedDomains []string) bool {
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return false
	}
	for _, blocked := range blockedDomains {
		blocked = strings.ToLower(strings.TrimSpace(blocked))
		if host == blocked || strings.HasSuffix(host, "."+blocked) {
			return true
		}
	}
	return false
}

func blockedPath(parsed *url.URL, blockedPaths []string) bool {
	path := parsed.Path
	if path == "" && parsed.Opaque != "" {
		path = parsed.Opaque
	}
	for _, blocked := range blockedPaths {
		if strings.HasPrefix(path, blocked) {
			return true
		}
	}
	return false
}

func cloneSitePolicy(policy SitePolicy) SitePolicy {
	out := SitePolicy{
		Site:           policy.Site,
		BlockedKinds:   append([]AssetKind(nil), policy.BlockedKinds...),
		BlockedDomains: append([]string(nil), policy.BlockedDomains...),
		BlockedPaths:   append([]string(nil), policy.BlockedPaths...),
	}
	if policy.Digests != nil {
		out.Digests = make(map[string]string, len(policy.Digests))
		for assetURL, digest := range policy.Digests {
			out.Digests[assetURL] = digest
		}
	}
	return out
}

func cloneIntegrityReport(report IntegrityReport) IntegrityReport {
	return IntegrityReport{
		Site:       report.Site,
		Checked:    report.Checked,
		Missing:    append([]string(nil), report.Missing...),
		Mismatched: append([]string(nil), report.Mismatched...),
		TimedOut:   append([]string(nil), report.TimedOut...),
		OK:         report.OK,
	}
}

func snapshotChecksum(version int, state []byte) string {
	hash := sha256.New()
	hash.Write([]byte(strconv.Itoa(version)))
	hash.Write([]byte{'\n'})
	hash.Write(state)
	return hex.EncodeToString(hash.Sum(nil))
}
