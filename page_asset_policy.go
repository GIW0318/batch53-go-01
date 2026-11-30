package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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
	cfg PolicyConfig
}

// NewAssetPolicy builds an empty policy engine with the given limits.
func NewAssetPolicy(cfg PolicyConfig) *AssetPolicy {
	return &AssetPolicy{cfg: cfg}
}

// SetPolicy installs or replaces the interception policy of a site.
func (p *AssetPolicy) SetPolicy(site string, policy SitePolicy) error {
	return errNotImplemented
}

// Decide returns the load verdict for one resource.
func (p *AssetPolicy) Decide(site, url string, kind AssetKind) (Decision, error) {
	return Decision{}, errNotImplemented
}

// MarkCritical adds addresses to the critical asset list of a site.
func (p *AssetPolicy) MarkCritical(site string, urls []string) error {
	return errNotImplemented
}

// Verify checks the loaded critical assets against the declared digests.
func (p *AssetPolicy) Verify(site string, loaded []LoadedAsset) (IntegrityReport, error) {
	return IntegrityReport{}, errNotImplemented
}

// Fallback returns the full load plan of the current page.
func (p *AssetPolicy) Fallback(site, reason string) (LoadPlan, error) {
	return LoadPlan{}, errNotImplemented
}

// Stats reports the counters of a site.
func (p *AssetPolicy) Stats(site string) (AssetStats, error) {
	return AssetStats{}, errNotImplemented
}

// Reset drops every record of a site.
func (p *AssetPolicy) Reset(site string) error {
	return errNotImplemented
}

// Query returns the installed policy of a site.
func (p *AssetPolicy) Query(site string) (SitePolicy, error) {
	return SitePolicy{}, errNotImplemented
}

// Snapshot serialises the policy engine state.
func (p *AssetPolicy) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the policy engine state from a snapshot payload.
func (p *AssetPolicy) Restore(data []byte) error {
	return errNotImplemented
}
