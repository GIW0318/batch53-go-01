package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	// ErrInvalidSite reports a blank site identifier.
	ErrInvalidSite = errors.New("invalid site")
	// ErrInvalidProfile reports a profile with a negative minimum length.
	ErrInvalidProfile = errors.New("invalid site profile")
	// ErrInvalidMinLength reports a non-positive minimum length.
	ErrInvalidMinLength = errors.New("invalid minimum article length")
	// ErrTooManyHints reports a noise hint list above the configured limit.
	ErrTooManyHints = errors.New("too many noise hints")
	// ErrInvalidHint reports a blank noise hint.
	ErrInvalidHint = errors.New("invalid noise hint")
	// ErrEmptyPage reports a page without nodes.
	ErrEmptyPage = errors.New("page has no nodes")
	// ErrEmptyCandidate reports a candidate without text.
	ErrEmptyCandidate = errors.New("candidate has no text")
	// ErrNoiseCandidate reports a boundary request on a noise block.
	ErrNoiseCandidate = errors.New("candidate is a noise block")
	// ErrSiteNotFound reports a site without profile or cached structure.
	ErrSiteNotFound = errors.New("site not known")
	// ErrBadSnapshot reports a snapshot payload that cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// Reasons reported on an article that was not extracted.
const (
	// ReasonBelowMin marks an article shorter than the minimum length.
	ReasonBelowMin = "below_min"
	// ReasonNoCandidates marks a page without usable candidate blocks.
	ReasonNoCandidates = "no_candidates"
)

// Node is one block of the captured page structure.
type Node struct {
	ID       string
	Tag      string
	Text     string
	LinkText string
	Depth    int
	Column   int
}

// Page is the immutable structure snapshot handed to the extractor.
type Page struct {
	URL   string
	Site  string
	Nodes []Node
}

// SiteProfile carries the per-site extraction settings.
type SiteProfile struct {
	MinLength int
	NoiseTags []string
}

// Candidate is one non-noise block considered for the article body.
type Candidate struct {
	ID             string
	Index          int
	Depth          int
	Column         int
	Text           string
	LinkChars      int
	Punctuation    int
	Noise          bool
	LeftSpan       int
	RightSpan      int
	NoiseNeighbors int
}

// Score is the ranking score of one candidate block.
type Score struct {
	TextDensity float64
	LinkDensity float64
	Punctuation float64
	Sibling     float64
	Total       float64
}

// Range is the inclusive node index range of an article body.
type Range struct {
	Start int
	End   int
}

// Article is the extraction result of one page.
type Article struct {
	URL       string
	Text      string
	Range     Range
	Chars     int
	Extracted bool
	Reason    string
}

// ExplainReport describes how the extractor reached its decision.
type ExplainReport struct {
	Candidates int
	Chosen     string
	Score      float64
	Range      Range
	CacheHit   bool
}

// CacheStats reports the site template cache counters.
type CacheStats struct {
	Entries  int
	Hits     int
	Misses   int
	Capacity int
}

// ExtractorConfig carries the hard limits of the extractor.
type ExtractorConfig struct {
	CacheCapacity int
	MinLength     int
	MaxNoiseHints int
}

// BodyExtractor picks the article body of a captured page and keeps a per-site
// template cache.
type BodyExtractor struct {
	cfg ExtractorConfig
}

// NewBodyExtractor builds an empty extractor with the given limits.
func NewBodyExtractor(cfg ExtractorConfig) *BodyExtractor {
	return &BodyExtractor{cfg: cfg}
}

// SetProfile installs or replaces the extraction profile of a site.
func (b *BodyExtractor) SetProfile(site string, profile SiteProfile) error {
	return errNotImplemented
}

// Extract returns the article body of a page.
func (b *BodyExtractor) Extract(page Page, site string) (Article, error) {
	return Article{}, errNotImplemented
}

// Candidates lists the non-noise blocks of a page.
func (b *BodyExtractor) Candidates(page Page) ([]Candidate, error) {
	return nil, errNotImplemented
}

// Score computes the ranking score of one candidate.
func (b *BodyExtractor) Score(candidate Candidate) (Score, error) {
	return Score{}, errNotImplemented
}

// Boundary returns the node range covered by a candidate.
func (b *BodyExtractor) Boundary(candidate Candidate) (Range, error) {
	return Range{}, errNotImplemented
}

// SetMinLength sets the default minimum article length.
func (b *BodyExtractor) SetMinLength(n int) error {
	return errNotImplemented
}

// SetNoiseHints replaces the extra noise tags applied to every site.
func (b *BodyExtractor) SetNoiseHints(hints []string) error {
	return errNotImplemented
}

// CacheStats reports the template cache counters.
func (b *BodyExtractor) CacheStats() CacheStats {
	return CacheStats{}
}

// Invalidate drops the cached template entries of a site.
func (b *BodyExtractor) Invalidate(site string) error {
	return errNotImplemented
}

// Explain reports how a page would be extracted without changing the cache.
func (b *BodyExtractor) Explain(page Page) (ExplainReport, error) {
	return ExplainReport{}, errNotImplemented
}

// Snapshot serialises the extractor state.
func (b *BodyExtractor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the extractor state from a snapshot payload.
func (b *BodyExtractor) Restore(data []byte) error {
	return errNotImplemented
}
