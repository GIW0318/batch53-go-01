package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"unicode"
)

var (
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

const snapshotVersion = "gsb/batch53-go-data-crawl2-04/v1"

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

type cacheEntry struct {
	key         string
	site        string
	fingerprint string
	article     Article
	chosen      string
	score       float64
	lastUse     uint64
}

// BodyExtractor picks the article body of a captured page and keeps a per-site
// template cache.
type BodyExtractor struct {
	mu         sync.RWMutex
	cfg        ExtractorConfig
	minLength  int
	noiseHints []string
	profiles   map[string]SiteProfile
	cache      map[string]*cacheEntry
	tick       uint64
	hits       int
	misses     int
}

// NewBodyExtractor builds an empty extractor with the given limits.
func NewBodyExtractor(cfg ExtractorConfig) *BodyExtractor {
	if cfg.CacheCapacity < 0 {
		cfg.CacheCapacity = 0
	}
	if cfg.MinLength < 0 {
		cfg.MinLength = 0
	}
	if cfg.MaxNoiseHints < 0 {
		cfg.MaxNoiseHints = 0
	}
	return &BodyExtractor{
		cfg:       cfg,
		minLength: cfg.MinLength,
		profiles:  make(map[string]SiteProfile),
		cache:     make(map[string]*cacheEntry),
	}
}

// SetProfile installs or replaces the extraction profile of a site.
func (b *BodyExtractor) SetProfile(site string, profile SiteProfile) error {
	site = normalizeSite(site)
	if site == "" {
		return ErrInvalidSite
	}
	if profile.MinLength < 0 {
		return ErrInvalidProfile
	}

	profile = cloneProfile(profile)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.profiles == nil {
		b.profiles = make(map[string]SiteProfile)
	}
	b.profiles[site] = profile
	b.removeSiteCacheLocked(site)
	return nil
}

// Extract returns the article body of a page.
func (b *BodyExtractor) Extract(page Page, site string) (Article, error) {
	page = clonePage(page)
	site = normalizeSite(site)
	if site == "" {
		site = normalizeSite(page.Site)
	}
	if site == "" {
		return Article{URL: page.URL}, ErrInvalidSite
	}
	page.Site = site
	if len(page.Nodes) == 0 {
		return Article{URL: page.URL}, ErrEmptyPage
	}

	fingerprint := pageFingerprint(page)
	key := makeCacheKey(site, fingerprint)

	b.mu.Lock()
	defer b.mu.Unlock()

	if entry, ok := b.cache[key]; ok {
		b.hits++
		b.tick++
		entry.lastUse = b.tick
		article := entry.article
		article.URL = page.URL
		return article, nil
	}

	b.misses++
	b.removeSiteCacheLocked(site)

	profile := cloneProfile(b.profiles[site])
	hints := cloneStrings(b.noiseHints)
	candidates, err := buildCandidates(page, profile, hints)
	if err != nil {
		return Article{URL: page.URL}, err
	}

	if len(candidates) == 0 {
		article := Article{URL: page.URL, Reason: ReasonNoCandidates}
		b.putCacheLocked(site, fingerprint, article, "", 0)
		return article, nil
	}

	choice := chooseBody(candidates)
	article := Article{
		URL:       page.URL,
		Text:      choice.text,
		Range:     choice.boundary,
		Chars:     runeLen(choice.text),
		Extracted: true,
	}
	minLength := b.minLength
	if profile.MinLength > 0 {
		minLength = profile.MinLength
	}
	if article.Chars < minLength {
		article = Article{URL: page.URL, Reason: ReasonBelowMin}
	}

	b.putCacheLocked(site, fingerprint, article, choice.chosen.ID, choice.score.Total)
	return article, nil
}

// Candidates lists the non-noise blocks of a page.
func (b *BodyExtractor) Candidates(page Page) ([]Candidate, error) {
	page = clonePage(page)
	if len(page.Nodes) == 0 {
		return nil, ErrEmptyPage
	}

	b.mu.RLock()
	profile := cloneProfile(b.profiles[normalizeSite(page.Site)])
	hints := cloneStrings(b.noiseHints)
	b.mu.RUnlock()

	return buildCandidates(page, profile, hints)
}

// Score computes the ranking score of one candidate.
func (b *BodyExtractor) Score(candidate Candidate) (Score, error) {
	return scoreCandidate(candidate)
}

// Boundary returns the node range covered by a candidate.
func (b *BodyExtractor) Boundary(candidate Candidate) (Range, error) {
	if candidate.Noise {
		return Range{}, ErrNoiseCandidate
	}
	if strings.TrimSpace(candidate.Text) == "" {
		return Range{}, ErrEmptyCandidate
	}
	if candidate.Index < 0 {
		return Range{}, ErrEmptyCandidate
	}

	left := candidate.LeftSpan
	if left < 0 {
		left = 0
	}
	right := candidate.RightSpan
	if right < 0 {
		right = 0
	}
	start := candidate.Index - left
	if start < 0 {
		start = 0
	}
	return Range{Start: start, End: candidate.Index + right}, nil
}

// SetMinLength sets the default minimum article length.
func (b *BodyExtractor) SetMinLength(n int) error {
	if n <= 0 {
		return ErrInvalidMinLength
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.minLength = n
	b.clearCacheLocked()
	return nil
}

// SetNoiseHints replaces the extra noise tags applied to every site.
func (b *BodyExtractor) SetNoiseHints(hints []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(hints) > b.cfg.MaxNoiseHints && len(hints) > 0 {
		return ErrTooManyHints
	}
	normalized := make([]string, 0, len(hints))
	for _, hint := range hints {
		hint = strings.TrimSpace(hint)
		if hint == "" {
			return ErrInvalidHint
		}
		normalized = append(normalized, normalizeLabel(hint))
	}
	b.noiseHints = normalized
	b.clearCacheLocked()
	return nil
}

// CacheStats reports the template cache counters.
func (b *BodyExtractor) CacheStats() CacheStats {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return CacheStats{
		Entries:  len(b.cache),
		Hits:     b.hits,
		Misses:   b.misses,
		Capacity: b.cfg.CacheCapacity,
	}
}

// Invalidate drops the cached template entries of a site.
func (b *BodyExtractor) Invalidate(site string) error {
	site = normalizeSite(site)
	if site == "" {
		return ErrInvalidSite
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	_, hasProfile := b.profiles[site]
	hasCache := false
	for _, entry := range b.cache {
		if entry.site == site {
			hasCache = true
			break
		}
	}
	if !hasProfile && !hasCache {
		return ErrSiteNotFound
	}
	b.removeSiteCacheLocked(site)
	return nil
}

// Explain reports how a page would be extracted without changing the cache.
func (b *BodyExtractor) Explain(page Page) (ExplainReport, error) {
	page = clonePage(page)
	site := normalizeSite(page.Site)
	if site == "" {
		return ExplainReport{}, ErrInvalidSite
	}
	if len(page.Nodes) == 0 {
		return ExplainReport{}, ErrEmptyPage
	}
	page.Site = site

	b.mu.RLock()
	profile := cloneProfile(b.profiles[site])
	hints := cloneStrings(b.noiseHints)
	_, cacheHit := b.cache[makeCacheKey(site, pageFingerprint(page))]
	b.mu.RUnlock()

	candidates, err := buildCandidates(page, profile, hints)
	if err != nil {
		return ExplainReport{}, err
	}
	report := ExplainReport{Candidates: len(candidates), CacheHit: cacheHit}
	if len(candidates) == 0 {
		return report, nil
	}
	choice := chooseBody(candidates)
	report.Chosen = choice.chosen.ID
	report.Score = choice.score.Total
	report.Range = choice.boundary
	return report, nil
}

type snapshotEntry struct {
	Key         string  `json:"key"`
	Site        string  `json:"site"`
	Fingerprint string  `json:"fingerprint"`
	Article     Article `json:"article"`
	Chosen      string  `json:"chosen"`
	Score       float64 `json:"score"`
	LastUse     uint64  `json:"last_use"`
}

type snapshotState struct {
	Version    string                 `json:"version"`
	Config     ExtractorConfig        `json:"config"`
	MinLength  int                    `json:"min_length"`
	NoiseHints []string               `json:"noise_hints"`
	Profiles   map[string]SiteProfile `json:"profiles"`
	Entries    []snapshotEntry        `json:"cache_entries"`
	Hits       int                    `json:"hits"`
	Misses     int                    `json:"misses"`
	Tick       uint64                 `json:"tick"`
	Checksum   string                 `json:"checksum"`
}

// Snapshot serialises the extractor state.
func (b *BodyExtractor) Snapshot() ([]byte, error) {
	b.mu.RLock()
	state := snapshotState{
		Version:    snapshotVersion,
		Config:     b.cfg,
		MinLength:  b.minLength,
		NoiseHints: cloneStrings(b.noiseHints),
		Profiles:   make(map[string]SiteProfile, len(b.profiles)),
		Entries:    make([]snapshotEntry, 0, len(b.cache)),
		Hits:       b.hits,
		Misses:     b.misses,
		Tick:       b.tick,
	}
	for site, profile := range b.profiles {
		state.Profiles[site] = cloneProfile(profile)
	}
	for _, entry := range b.cache {
		state.Entries = append(state.Entries, snapshotEntry{
			Key:         entry.key,
			Site:        entry.site,
			Fingerprint: entry.fingerprint,
			Article:     entry.article,
			Chosen:      entry.chosen,
			Score:       entry.score,
			LastUse:     entry.lastUse,
		})
	}
	b.mu.RUnlock()

	sort.Slice(state.Entries, func(i, j int) bool {
		return state.Entries[i].Key < state.Entries[j].Key
	})
	state.Checksum = snapshotChecksum(state)
	return json.Marshal(state)
}

// Restore replaces the extractor state from a snapshot payload.
func (b *BodyExtractor) Restore(data []byte) error {
	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil {
		return ErrBadSnapshot
	}
	if state.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if state.Checksum == "" || state.Checksum != snapshotChecksum(state) {
		return ErrBadSnapshot
	}
	if state.Config.CacheCapacity < 0 || state.Config.MaxNoiseHints < 0 || state.Config.MinLength < 0 {
		return ErrBadSnapshot
	}
	if state.MinLength < 0 {
		return ErrBadSnapshot
	}
	if len(state.NoiseHints) > state.Config.MaxNoiseHints {
		return ErrBadSnapshot
	}
	hints := make([]string, 0, len(state.NoiseHints))
	for _, hint := range state.NoiseHints {
		hint = strings.TrimSpace(hint)
		if hint == "" {
			return ErrBadSnapshot
		}
		hints = append(hints, normalizeLabel(hint))
	}
	if len(state.Entries) > state.Config.CacheCapacity {
		return ErrBadSnapshot
	}
	if state.Hits < 0 || state.Misses < 0 {
		return ErrBadSnapshot
	}

	profiles := make(map[string]SiteProfile, len(state.Profiles))
	for site, profile := range state.Profiles {
		site = normalizeSite(site)
		if site == "" || profile.MinLength < 0 {
			return ErrBadSnapshot
		}
		profiles[site] = cloneProfile(profile)
	}

	entries := make(map[string]*cacheEntry, len(state.Entries))
	maxLastUse := uint64(0)
	for _, snapshot := range state.Entries {
		site := normalizeSite(snapshot.Site)
		if site == "" || snapshot.Fingerprint == "" {
			return ErrBadSnapshot
		}
		if snapshot.Key != makeCacheKey(site, snapshot.Fingerprint) {
			return ErrBadSnapshot
		}
		if _, exists := entries[snapshot.Key]; exists {
			return ErrBadSnapshot
		}
		if snapshot.Article.Range.Start < 0 || snapshot.Article.Range.End < snapshot.Article.Range.Start {
			return ErrBadSnapshot
		}
		entry := &cacheEntry{
			key:         snapshot.Key,
			site:        site,
			fingerprint: snapshot.Fingerprint,
			article:     snapshot.Article,
			chosen:      snapshot.Chosen,
			score:       snapshot.Score,
			lastUse:     snapshot.LastUse,
		}
		entries[entry.key] = entry
		if entry.lastUse > maxLastUse {
			maxLastUse = entry.lastUse
		}
	}

	config := state.Config
	tick := state.Tick
	if tick < maxLastUse {
		tick = maxLastUse
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = config
	b.minLength = state.MinLength
	b.noiseHints = hints
	b.profiles = profiles
	b.cache = entries
	b.hits = state.Hits
	b.misses = state.Misses
	b.tick = tick
	return nil
}

func snapshotChecksum(state snapshotState) string {
	state.Checksum = ""
	payload, err := json.Marshal(state)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

type bodyChoice struct {
	chosen   Candidate
	score    Score
	boundary Range
	text     string
}

func buildCandidates(page Page, profile SiteProfile, hints []string) ([]Candidate, error) {
	if len(page.Nodes) == 0 {
		return nil, ErrEmptyPage
	}

	noiseSet := make(map[string]struct{}, len(hints)+len(profile.NoiseTags))
	for _, hint := range hints {
		if key := normalizeLabel(hint); key != "" {
			noiseSet[key] = struct{}{}
		}
	}
	for _, hint := range profile.NoiseTags {
		if key := normalizeLabel(hint); key != "" {
			noiseSet[key] = struct{}{}
		}
	}

	noise := make([]bool, len(page.Nodes))
	usable := make([]bool, len(page.Nodes))
	for i, node := range page.Nodes {
		text := strings.TrimSpace(node.Text)
		noise[i] = isNoiseNode(node, noiseSet)
		usable[i] = !noise[i] && text != ""
	}

	candidates := make([]Candidate, 0, len(page.Nodes))
	for i, node := range page.Nodes {
		if !usable[i] {
			continue
		}
		text := strings.TrimSpace(node.Text)
		chars := runeLen(text)
		linkChars := runeLen(strings.TrimSpace(node.LinkText))
		if linkChars > chars {
			linkChars = chars
		}

		candidate := Candidate{
			ID:          node.ID,
			Index:       i,
			Depth:       node.Depth,
			Column:      node.Column,
			Text:        text,
			LinkChars:   linkChars,
			Punctuation: countPunctuation(text),
		}
		if i > 0 && noise[i-1] {
			candidate.NoiseNeighbors++
		}
		if i+1 < len(page.Nodes) && noise[i+1] {
			candidate.NoiseNeighbors++
		}
		for j := i - 1; j >= 0; j-- {
			if !usable[j] || page.Nodes[j].Depth != node.Depth {
				break
			}
			candidate.LeftSpan++
		}
		for j := i + 1; j < len(page.Nodes); j++ {
			if !usable[j] || page.Nodes[j].Depth != node.Depth {
				break
			}
			candidate.RightSpan++
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

func chooseBody(candidates []Candidate) bodyChoice {
	scores := make([]Score, len(candidates))
	best := 0
	for i, candidate := range candidates {
		score, err := scoreCandidate(candidate)
		if err != nil {
			continue
		}
		scores[i] = score
		if i == 0 || score.Total > scores[best].Total {
			best = i
			continue
		}
		if score.Total == scores[best].Total && candidate.Index < candidates[best].Index {
			best = i
		}
	}

	chosen := candidates[best]
	boundary := Range{Start: chosen.Index, End: chosen.Index}
	left := chosen.LeftSpan
	if left < 0 {
		left = 0
	}
	right := chosen.RightSpan
	if right < 0 {
		right = 0
	}
	boundary.Start = chosen.Index - left
	if boundary.Start < 0 {
		boundary.Start = 0
	}
	boundary.End = chosen.Index + right

	selected := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Index >= boundary.Start && candidate.Index <= boundary.End {
			selected = append(selected, candidate)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].Column != selected[j].Column {
			return selected[i].Column < selected[j].Column
		}
		return selected[i].Index < selected[j].Index
	})

	texts := make([]string, 0, len(selected))
	for _, candidate := range selected {
		if candidate.Text != "" {
			texts = append(texts, candidate.Text)
		}
	}

	return bodyChoice{
		chosen:   chosen,
		score:    scores[best],
		boundary: boundary,
		text:     strings.Join(texts, "\n"),
	}
}

func scoreCandidate(candidate Candidate) (Score, error) {
	if candidate.Noise {
		return Score{}, ErrNoiseCandidate
	}
	text := strings.TrimSpace(candidate.Text)
	if text == "" {
		return Score{}, ErrEmptyCandidate
	}
	chars := runeLen(text)
	if chars == 0 {
		return Score{}, ErrEmptyCandidate
	}

	linkChars := candidate.LinkChars
	if linkChars < 0 {
		linkChars = 0
	}
	if linkChars > chars {
		linkChars = chars
	}
	linkDensity := clamp01(float64(linkChars) / float64(chars))
	textDensity := clamp01(1 - linkDensity)

	punctuation := candidate.Punctuation
	if punctuation < 0 {
		punctuation = 0
	}
	if punctuation == 0 {
		punctuation = countPunctuation(text)
	}
	punctuationScore := clamp01(float64(punctuation) / float64(chars))

	left := candidate.LeftSpan
	if left < 0 {
		left = 0
	}
	right := candidate.RightSpan
	if right < 0 {
		right = 0
	}
	noiseNeighbors := candidate.NoiseNeighbors
	if noiseNeighbors < 0 {
		noiseNeighbors = 0
	}
	cleanNeighbors := left + right
	neighbors := cleanNeighbors + noiseNeighbors
	siblingScore := 0.0
	if neighbors > 0 {
		siblingScore = clamp01(float64(cleanNeighbors) / float64(neighbors))
	}

	total := 0.50*textDensity +
		0.20*(1-linkDensity) +
		0.15*punctuationScore +
		0.15*siblingScore

	return Score{
		TextDensity: textDensity,
		LinkDensity: linkDensity,
		Punctuation: punctuationScore,
		Sibling:     siblingScore,
		Total:       clamp01(total),
	}, nil
}

var builtinNoiseTags = map[string]struct{}{
	"ad":             {},
	"ads":            {},
	"advert":         {},
	"advertisement":  {},
	"aside":          {},
	"banner":         {},
	"footer":         {},
	"foot":           {},
	"form":           {},
	"header":         {},
	"head":           {},
	"menu":           {},
	"nav":            {},
	"navbar":         {},
	"navigation":     {},
	"noscript":       {},
	"promo":          {},
	"promotion":      {},
	"recommend":      {},
	"recommendation": {},
	"related":        {},
	"script":         {},
	"side":           {},
	"sidebar":        {},
	"side-bar":       {},
	"sponsor":        {},
	"sponsored":      {},
	"style":          {},
	"广告":             {},
	"推荐":             {},
	"侧栏":             {},
	"导航":             {},
	"表单":             {},
	"脚本":             {},
	"页头":             {},
	"页脚":             {},
}

func isNoiseNode(node Node, extra map[string]struct{}) bool {
	if len(extra) == 0 {
		return isBuiltinNoiseLabel(node.Tag) || isBuiltinNoiseLabel(node.ID)
	}
	if isBuiltinNoiseLabel(node.Tag) || isBuiltinNoiseLabel(node.ID) {
		return true
	}
	if _, ok := extra[normalizeLabel(node.Tag)]; ok {
		return true
	}
	if _, ok := extra[normalizeLabel(node.ID)]; ok {
		return true
	}
	return false
}

func isBuiltinNoiseLabel(label string) bool {
	_, ok := builtinNoiseTags[normalizeLabel(label)]
	return ok
}

func normalizeLabel(label string) string {
	label = strings.ToLower(strings.TrimSpace(label))
	if label == "" {
		return ""
	}
	label = strings.ReplaceAll(label, "_", "-")
	label = strings.ReplaceAll(label, " ", "-")
	label = strings.ReplaceAll(label, "\t", "-")
	for strings.Contains(label, "--") {
		label = strings.ReplaceAll(label, "--", "-")
	}
	return strings.Trim(label, "-")
}

func normalizeSite(site string) string {
	return strings.TrimSpace(site)
}

func clonePage(page Page) Page {
	page.Nodes = append([]Node(nil), page.Nodes...)
	return page
}

func cloneProfile(profile SiteProfile) SiteProfile {
	profile.NoiseTags = cloneStrings(profile.NoiseTags)
	return profile
}

func cloneStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func pageFingerprint(page Page) string {
	payload, _ := json.Marshal(page.Nodes)
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func makeCacheKey(site, fingerprint string) string {
	return site + "\x00" + fingerprint
}

func (b *BodyExtractor) putCacheLocked(site, fingerprint string, article Article, chosen string, score float64) {
	if b.cfg.CacheCapacity <= 0 {
		return
	}
	if b.cache == nil {
		b.cache = make(map[string]*cacheEntry)
	}
	key := makeCacheKey(site, fingerprint)
	b.tick++
	entry := &cacheEntry{
		key:         key,
		site:        site,
		fingerprint: fingerprint,
		article:     article,
		chosen:      chosen,
		score:       score,
		lastUse:     b.tick,
	}
	b.cache[key] = entry
	for len(b.cache) > b.cfg.CacheCapacity {
		b.evictLRULocked()
	}
}

func (b *BodyExtractor) evictLRULocked() {
	var oldest *cacheEntry
	for _, entry := range b.cache {
		if oldest == nil || entry.lastUse < oldest.lastUse ||
			(entry.lastUse == oldest.lastUse && entry.key < oldest.key) {
			oldest = entry
		}
	}
	if oldest != nil {
		delete(b.cache, oldest.key)
	}
}

func (b *BodyExtractor) removeSiteCacheLocked(site string) {
	for key, entry := range b.cache {
		if entry.site == site {
			delete(b.cache, key)
		}
	}
}

func (b *BodyExtractor) clearCacheLocked() {
	b.cache = make(map[string]*cacheEntry)
}

func countPunctuation(text string) int {
	count := 0
	for _, r := range text {
		if unicode.IsPunct(r) {
			count++
		}
	}
	return count
}

func runeLen(text string) int {
	return len([]rune(text))
}

func clamp01(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}
