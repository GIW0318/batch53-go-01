package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"unicode"
)

var (
	// ErrInvalidPage reports a blank or malformed page reference.
	ErrInvalidPage = errors.New("invalid page reference")
	// ErrDuplicatePage reports a page that is already registered.
	ErrDuplicatePage = errors.New("page already registered")
	// ErrInvalidLocale reports a blank or malformed locale tag.
	ErrInvalidLocale = errors.New("invalid locale tag")
	// ErrTooManyAlternates reports a declaration list above the per-page limit.
	ErrTooManyAlternates = errors.New("too many alternates")
	// ErrPageNotFound reports an unknown page identifier.
	ErrPageNotFound = errors.New("page not found")
	// ErrClusterNotFound reports an unknown cluster identifier.
	ErrClusterNotFound = errors.New("cluster not found")
	// ErrNotMember reports an operation on a page outside the cluster.
	ErrNotMember = errors.New("page does not belong to the cluster")
	// ErrLocaleNotFound reports a locale absent from the cluster.
	ErrLocaleNotFound = errors.New("locale not present in cluster")
	// ErrSameCluster reports a merge of one cluster with itself.
	ErrSameCluster = errors.New("clusters are identical")
	// ErrClusterLimit reports that no further cluster can be created.
	ErrClusterLimit = errors.New("cluster limit reached")
	// ErrClusterFull reports a cluster above its page limit.
	ErrClusterFull = errors.New("cluster page limit reached")
	// ErrBadSnapshot reports a snapshot payload that cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// Conflict codes reported by Conflicts.
const (
	// ConflictOneWay marks an alternate that the target page does not declare back.
	ConflictOneWay = "one_way"
	// ConflictForeign marks an alternate that points outside the cluster.
	ConflictForeign = "foreign"
	// ConflictCycle marks an alternate that closes a loop back to its declarer.
	ConflictCycle = "cycle"
	// ConflictDuplicateLocale marks a second page claiming an already taken locale.
	ConflictDuplicateLocale = "duplicate_locale"
)

// PageID identifies one registered page.
type PageID string

// ClusterID identifies one language cluster.
type ClusterID string

// PageRef is a page together with its normalised locale.
type PageRef struct {
	URL    string
	Locale string
}

// Alternate is one hreflang declaration found on a page.
type Alternate struct {
	URL    string
	Locale string
}

// Conflict is one declaration that could not be honoured.
type Conflict struct {
	Code   string
	Page   PageID
	URL    string
	Locale string
}

// ClusterConfig carries the hard limits of the ledger.
type ClusterConfig struct {
	MaxClusters          int
	MaxPagesPerCluster   int
	MaxAlternatesPerPage int
	MaxConflicts         int
	Aliases              map[string]string
}

type pageRecord struct {
	ID         PageID
	Ref        PageRef
	Order      uint64
	Alternates []Alternate
}

type clusterRecord struct {
	ID        ClusterID
	Order     uint64
	Pages     map[PageID]struct{}
	Default   PageID
	Conflicts []Conflict
}

// HreflangCluster groups pages that declare each other as language alternates
// and elects one canonical page per locale.
type HreflangCluster struct {
	mu sync.RWMutex

	cfg      ClusterConfig
	aliases  map[string]string
	pages    map[PageID]*pageRecord
	pageURLs map[string]PageID
	clusters map[ClusterID]*clusterRecord
	members  map[PageID]ClusterID

	nextPage    uint64
	nextCluster uint64
}

type snapshotPayload struct {
	Version     int               `json:"version"`
	NextPage    uint64            `json:"next_page"`
	NextCluster uint64            `json:"next_cluster"`
	Pages       []snapshotPage    `json:"pages"`
	Clusters    []snapshotCluster `json:"clusters"`
}

type snapshotPage struct {
	ID         PageID      `json:"id"`
	URL        string      `json:"url"`
	Locale     string      `json:"locale"`
	Order      uint64      `json:"order"`
	Alternates []Alternate `json:"alternates,omitempty"`
}

type snapshotCluster struct {
	ID        ClusterID  `json:"id"`
	Order     uint64     `json:"order"`
	Pages     []PageID   `json:"pages"`
	Default   PageID     `json:"default,omitempty"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
}

const snapshotVersion = 1

// NewHreflangCluster builds an empty ledger with the given limits.
func NewHreflangCluster(cfg ClusterConfig) *HreflangCluster {
	if cfg.MaxClusters < 0 {
		cfg.MaxClusters = 0
	}
	if cfg.MaxPagesPerCluster < 0 {
		cfg.MaxPagesPerCluster = 0
	}
	if cfg.MaxAlternatesPerPage < 0 {
		cfg.MaxAlternatesPerPage = 0
	}
	if cfg.MaxConflicts < 0 {
		cfg.MaxConflicts = 0
	}
	cfg.Aliases = buildAliases(cfg.Aliases)
	return &HreflangCluster{
		cfg:         cfg,
		aliases:     cfg.Aliases,
		pages:       make(map[PageID]*pageRecord),
		pageURLs:    make(map[string]PageID),
		clusters:    make(map[ClusterID]*clusterRecord),
		members:     make(map[PageID]ClusterID),
		nextPage:    1,
		nextCluster: 1,
	}
}

// Register adds a page together with its hreflang declarations.
func (c *HreflangCluster) Register(page PageRef, locale string, alternates []Alternate) (PageID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	url := strings.TrimSpace(page.URL)
	if url == "" {
		return "", ErrInvalidPage
	}
	normalisedLocale, ok := c.normaliseLocale(locale)
	if !ok {
		return "", ErrInvalidLocale
	}
	if _, exists := c.pageURLs[url]; exists {
		return "", ErrDuplicatePage
	}
	if len(alternates) > c.cfg.MaxAlternatesPerPage {
		return "", ErrTooManyAlternates
	}

	normalisedAlternates := make([]Alternate, len(alternates))
	for i, alternate := range alternates {
		normalisedAlternates[i] = Alternate{
			URL:    strings.TrimSpace(alternate.URL),
			Locale: c.normaliseAlternateLocale(alternate.Locale),
		}
	}

	targets := c.mutualTargetClustersLocked(url, normalisedAlternates)
	if len(targets) == 0 {
		if len(c.clusters) >= c.cfg.MaxClusters {
			return "", ErrClusterLimit
		}
		if c.cfg.MaxPagesPerCluster < 1 {
			return "", ErrClusterFull
		}
	} else {
		totalPages := 1
		for _, id := range targets {
			totalPages += len(c.clusters[id].Pages)
		}
		if totalPages > c.cfg.MaxPagesPerCluster {
			return "", ErrClusterFull
		}
	}

	id := c.newPageIDLocked()
	record := &pageRecord{
		ID:         id,
		Ref:        PageRef{URL: url, Locale: normalisedLocale},
		Order:      c.nextPage - 1,
		Alternates: normalisedAlternates,
	}
	c.pages[id] = record
	c.pageURLs[url] = id

	if len(targets) == 0 {
		cluster := &clusterRecord{
			ID:      c.newClusterIDLocked(),
			Order:   c.nextCluster - 1,
			Pages:   map[PageID]struct{}{id: {}},
			Default: "",
		}
		c.clusters[cluster.ID] = cluster
		c.members[id] = cluster.ID
	} else {
		keep := c.clusters[targets[0]]
		for _, targetID := range targets[1:] {
			c.absorbClusterLocked(keep, c.clusters[targetID])
		}
		keep.Pages[id] = struct{}{}
		c.members[id] = keep.ID
	}

	c.recomputeConflictsLocked()
	return id, nil
}

// Resolve returns the cluster a page currently belongs to.
func (c *HreflangCluster) Resolve(page PageID) (ClusterID, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	cluster, ok := c.members[page]
	if !ok {
		return "", ErrPageNotFound
	}
	return cluster, nil
}

// Canonical returns the canonical page of one locale inside a cluster.
func (c *HreflangCluster) Canonical(cluster ClusterID, locale string) (PageRef, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	current, ok := c.clusters[cluster]
	if !ok {
		return PageRef{}, ErrClusterNotFound
	}

	normalised := c.normaliseAlternateLocale(locale)
	if normalised == "" || normalised == "x-default" {
		if current.Default != "" {
			if page := c.pages[current.Default]; page != nil {
				return page.Ref, nil
			}
		}
		return c.primaryCanonicalLocked(current)
	}

	for _, page := range c.clusterPagesLocked(current) {
		if page.Ref.Locale == normalised {
			return page.Ref, nil
		}
	}
	return PageRef{}, ErrLocaleNotFound
}

// SetDefault makes a member page the x-default of its cluster.
func (c *HreflangCluster) SetDefault(cluster ClusterID, page PageID) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	current, ok := c.clusters[cluster]
	if !ok {
		return ErrClusterNotFound
	}
	if c.members[page] != cluster {
		return ErrNotMember
	}
	current.Default = page
	return nil
}

// DefaultPage reports the x-default page of a cluster.
func (c *HreflangCluster) DefaultPage(cluster ClusterID) (PageRef, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	current, ok := c.clusters[cluster]
	if !ok || current.Default == "" {
		return PageRef{}, false
	}
	page := c.pages[current.Default]
	if page == nil {
		return PageRef{}, false
	}
	return page.Ref, true
}

// Merge joins two clusters and re-runs the canonical election.
func (c *HreflangCluster) Merge(a, b ClusterID) (ClusterID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	first, ok := c.clusters[a]
	if !ok {
		return "", ErrClusterNotFound
	}
	second, ok := c.clusters[b]
	if !ok {
		return "", ErrClusterNotFound
	}
	if a == b {
		return "", ErrSameCluster
	}
	if len(first.Pages)+len(second.Pages) > c.cfg.MaxPagesPerCluster {
		return "", ErrClusterFull
	}

	c.absorbClusterLocked(first, second)
	c.recomputeConflictsLocked()
	return a, nil
}

// Split moves every page of one locale into a fresh cluster.
func (c *HreflangCluster) Split(cluster ClusterID, locale string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	current, ok := c.clusters[cluster]
	if !ok {
		return ErrClusterNotFound
	}
	normalised := c.normaliseAlternateLocale(locale)
	moving := make([]*pageRecord, 0)
	for _, page := range c.clusterPagesLocked(current) {
		if page.Ref.Locale == normalised {
			moving = append(moving, page)
		}
	}
	if len(moving) == 0 {
		return ErrLocaleNotFound
	}
	if len(c.clusters) >= c.cfg.MaxClusters {
		return ErrClusterLimit
	}

	newCluster := &clusterRecord{
		ID:      c.newClusterIDLocked(),
		Order:   c.nextCluster - 1,
		Pages:   make(map[PageID]struct{}, len(moving)),
		Default: "",
	}
	for _, page := range moving {
		delete(current.Pages, page.ID)
		newCluster.Pages[page.ID] = struct{}{}
		c.members[page.ID] = newCluster.ID
	}
	if current.Default != "" {
		if _, moved := newCluster.Pages[current.Default]; moved {
			current.Default = ""
		}
	}
	c.clusters[newCluster.ID] = newCluster
	c.recomputeConflictsLocked()
	return nil
}

// Conflicts lists the declarations of a cluster that could not be honoured.
func (c *HreflangCluster) Conflicts(cluster ClusterID) ([]Conflict, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	current, ok := c.clusters[cluster]
	if !ok {
		return nil, ErrClusterNotFound
	}
	return append([]Conflict(nil), current.Conflicts...), nil
}

// PageLocales lists the pages of a cluster grouped by normalised locale.
func (c *HreflangCluster) PageLocales(cluster ClusterID) (map[string][]PageRef, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	current, ok := c.clusters[cluster]
	if !ok {
		return nil, ErrClusterNotFound
	}
	grouped := make(map[string][]PageRef)
	for _, page := range c.clusterPagesLocked(current) {
		grouped[page.Ref.Locale] = append(grouped[page.Ref.Locale], page.Ref)
	}
	return grouped, nil
}

// Snapshot serialises the ledger state.
func (c *HreflangCluster) Snapshot() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	payload := snapshotPayload{
		Version:     snapshotVersion,
		NextPage:    c.nextPage,
		NextCluster: c.nextCluster,
		Pages:       make([]snapshotPage, 0, len(c.pages)),
		Clusters:    make([]snapshotCluster, 0, len(c.clusters)),
	}
	pages := make([]*pageRecord, 0, len(c.pages))
	for _, page := range c.pages {
		pages = append(pages, page)
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Order < pages[j].Order })
	for _, page := range pages {
		payload.Pages = append(payload.Pages, snapshotPage{
			ID:         page.ID,
			URL:        page.Ref.URL,
			Locale:     page.Ref.Locale,
			Order:      page.Order,
			Alternates: append([]Alternate(nil), page.Alternates...),
		})
	}

	clusters := make([]*clusterRecord, 0, len(c.clusters))
	for _, cluster := range c.clusters {
		clusters = append(clusters, cluster)
	}
	sort.Slice(clusters, func(i, j int) bool { return clusters[i].Order < clusters[j].Order })
	for _, cluster := range clusters {
		ids := make([]PageID, 0, len(cluster.Pages))
		for id := range cluster.Pages {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return c.pages[ids[i]].Order < c.pages[ids[j]].Order })
		payload.Clusters = append(payload.Clusters, snapshotCluster{
			ID:        cluster.ID,
			Order:     cluster.Order,
			Pages:     ids,
			Default:   cluster.Default,
			Conflicts: append([]Conflict(nil), cluster.Conflicts...),
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the ledger state from a snapshot payload.
func (c *HreflangCluster) Restore(data []byte) error {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if len(payload.Clusters) > c.cfg.MaxClusters {
		return ErrBadSnapshot
	}

	pages := make(map[PageID]*pageRecord, len(payload.Pages))
	pageURLs := make(map[string]PageID, len(payload.Pages))
	orderSeen := make(map[uint64]struct{}, len(payload.Pages))
	for _, saved := range payload.Pages {
		url := strings.TrimSpace(saved.URL)
		if saved.ID == "" || url == "" || url != saved.URL || saved.Order == 0 {
			return ErrBadSnapshot
		}
		if _, exists := pages[saved.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := pageURLs[saved.URL]; exists {
			return ErrBadSnapshot
		}
		if _, exists := orderSeen[saved.Order]; exists {
			return ErrBadSnapshot
		}
		locale, ok := c.normaliseLocale(saved.Locale)
		if !ok {
			return ErrBadSnapshot
		}
		if len(saved.Alternates) > c.cfg.MaxAlternatesPerPage {
			return ErrBadSnapshot
		}
		alternates := make([]Alternate, len(saved.Alternates))
		for i, alternate := range saved.Alternates {
			alternates[i] = Alternate{
				URL:    strings.TrimSpace(alternate.URL),
				Locale: c.normaliseAlternateLocale(alternate.Locale),
			}
		}
		pages[saved.ID] = &pageRecord{
			ID:         saved.ID,
			Ref:        PageRef{URL: url, Locale: locale},
			Order:      saved.Order,
			Alternates: alternates,
		}
		pageURLs[url] = saved.ID
		orderSeen[saved.Order] = struct{}{}
	}

	clusters := make(map[ClusterID]*clusterRecord, len(payload.Clusters))
	members := make(map[PageID]ClusterID, len(pages))
	clusterOrderSeen := make(map[uint64]struct{}, len(payload.Clusters))
	for _, saved := range payload.Clusters {
		if saved.ID == "" || saved.Order == 0 {
			return ErrBadSnapshot
		}
		if _, exists := clusters[saved.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := clusterOrderSeen[saved.Order]; exists {
			return ErrBadSnapshot
		}
		if len(saved.Pages) > c.cfg.MaxPagesPerCluster {
			return ErrBadSnapshot
		}
		if len(saved.Conflicts) > c.cfg.MaxConflicts {
			return ErrBadSnapshot
		}
		cluster := &clusterRecord{
			ID:        saved.ID,
			Order:     saved.Order,
			Pages:     make(map[PageID]struct{}, len(saved.Pages)),
			Default:   saved.Default,
			Conflicts: append([]Conflict(nil), saved.Conflicts...),
		}
		for _, conflict := range cluster.Conflicts {
			if !validConflictCode(conflict.Code) || conflict.Page == "" {
				return ErrBadSnapshot
			}
		}
		for _, id := range saved.Pages {
			if _, exists := pages[id]; !exists {
				return ErrBadSnapshot
			}
			if _, exists := members[id]; exists {
				return ErrBadSnapshot
			}
			cluster.Pages[id] = struct{}{}
			members[id] = saved.ID
		}
		for _, conflict := range cluster.Conflicts {
			if _, exists := cluster.Pages[conflict.Page]; !exists {
				return ErrBadSnapshot
			}
		}
		if saved.Default != "" {
			if _, exists := cluster.Pages[saved.Default]; !exists {
				return ErrBadSnapshot
			}
		}
		clusters[saved.ID] = cluster
		clusterOrderSeen[saved.Order] = struct{}{}
	}
	if len(members) != len(pages) {
		return ErrBadSnapshot
	}

	var maxPageOrder uint64
	for _, page := range pages {
		if page.Order > maxPageOrder {
			maxPageOrder = page.Order
		}
	}
	nextPage := payload.NextPage
	if nextPage <= maxPageOrder {
		nextPage = maxPageOrder + 1
	}
	if nextPage == 0 {
		nextPage = 1
	}
	for {
		candidate := PageID(fmt.Sprintf("p-%d", nextPage))
		if _, exists := pages[candidate]; !exists {
			break
		}
		nextPage++
	}
	var maxClusterOrder uint64
	for _, cluster := range clusters {
		if cluster.Order > maxClusterOrder {
			maxClusterOrder = cluster.Order
		}
	}
	nextCluster := payload.NextCluster
	if nextCluster <= maxClusterOrder {
		nextCluster = maxClusterOrder + 1
	}
	if nextCluster == 0 {
		nextCluster = 1
	}
	for {
		candidate := ClusterID(fmt.Sprintf("c-%d", nextCluster))
		if _, exists := clusters[candidate]; !exists {
			break
		}
		nextCluster++
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.pages = pages
	c.pageURLs = pageURLs
	c.clusters = clusters
	c.members = members
	c.nextPage = nextPage
	c.nextCluster = nextCluster
	return nil
}

func (c *HreflangCluster) mutualTargetClustersLocked(url string, alternates []Alternate) []ClusterID {
	seen := make(map[ClusterID]struct{})
	for _, alternate := range alternates {
		targetID, exists := c.pageURLs[alternate.URL]
		if !exists {
			continue
		}
		target := c.pages[targetID]
		if target == nil || !pageDeclaresURL(target, url) {
			continue
		}
		clusterID := c.members[targetID]
		if _, exists := c.clusters[clusterID]; exists {
			seen[clusterID] = struct{}{}
		}
	}
	result := make([]ClusterID, 0, len(seen))
	for id := range seen {
		result = append(result, id)
	}
	sort.Slice(result, func(i, j int) bool {
		return c.clusters[result[i]].Order < c.clusters[result[j]].Order
	})
	return result
}

func pageDeclaresURL(page *pageRecord, url string) bool {
	for _, alternate := range page.Alternates {
		if alternate.URL == url {
			return true
		}
	}
	return false
}

func (c *HreflangCluster) absorbClusterLocked(dst, src *clusterRecord) {
	if dst == nil || src == nil || dst.ID == src.ID {
		return
	}
	for id := range src.Pages {
		dst.Pages[id] = struct{}{}
		c.members[id] = dst.ID
	}
	if dst.Default == "" {
		dst.Default = src.Default
	}
	delete(c.clusters, src.ID)
}

func (c *HreflangCluster) recomputeConflictsLocked() {
	for _, cluster := range c.clusters {
		cluster.Conflicts = nil
		pages := c.clusterPagesLocked(cluster)
		for _, page := range pages {
			for _, alternate := range page.Alternates {
				if alternate.URL == page.Ref.URL {
					c.addConflictLocked(cluster, Conflict{
						Code:   ConflictCycle,
						Page:   page.ID,
						URL:    alternate.URL,
						Locale: alternate.Locale,
					})
					continue
				}
				targetID, exists := c.pageURLs[alternate.URL]
				if !exists {
					c.addConflictLocked(cluster, Conflict{
						Code:   ConflictForeign,
						Page:   page.ID,
						URL:    alternate.URL,
						Locale: alternate.Locale,
					})
					continue
				}
				target := c.pages[targetID]
				if target == nil || !pageDeclaresURL(target, page.Ref.URL) {
					c.addConflictLocked(cluster, Conflict{
						Code:   ConflictOneWay,
						Page:   page.ID,
						URL:    alternate.URL,
						Locale: alternate.Locale,
					})
				}
			}
		}
		firstByLocale := make(map[string]PageID)
		for _, page := range pages {
			if _, exists := firstByLocale[page.Ref.Locale]; exists {
				c.addConflictLocked(cluster, Conflict{
					Code:   ConflictDuplicateLocale,
					Page:   page.ID,
					URL:    page.Ref.URL,
					Locale: page.Ref.Locale,
				})
				continue
			}
			firstByLocale[page.Ref.Locale] = page.ID
		}
	}
}

func (c *HreflangCluster) addConflictLocked(cluster *clusterRecord, conflict Conflict) {
	if c.cfg.MaxConflicts == 0 || len(cluster.Conflicts) >= c.cfg.MaxConflicts {
		return
	}
	cluster.Conflicts = append(cluster.Conflicts, conflict)
}

func (c *HreflangCluster) primaryCanonicalLocked(cluster *clusterRecord) (PageRef, error) {
	pages := c.clusterPagesLocked(cluster)
	if len(pages) == 0 {
		return PageRef{}, ErrLocaleNotFound
	}
	primaryLocale := pages[0].Ref.Locale
	for _, page := range pages {
		if page.Ref.Locale == primaryLocale {
			return page.Ref, nil
		}
	}
	return PageRef{}, ErrLocaleNotFound
}

func (c *HreflangCluster) clusterPagesLocked(cluster *clusterRecord) []*pageRecord {
	pages := make([]*pageRecord, 0, len(cluster.Pages))
	for id := range cluster.Pages {
		if page := c.pages[id]; page != nil {
			pages = append(pages, page)
		}
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Order < pages[j].Order })
	return pages
}

func (c *HreflangCluster) newPageIDLocked() PageID {
	id := PageID(fmt.Sprintf("p-%d", c.nextPage))
	c.nextPage++
	return id
}

func (c *HreflangCluster) newClusterIDLocked() ClusterID {
	id := ClusterID(fmt.Sprintf("c-%d", c.nextCluster))
	c.nextCluster++
	return id
}

func (c *HreflangCluster) normaliseLocale(locale string) (string, bool) {
	normalised := normaliseTag(locale)
	if normalised == "" || !validTag(normalised) {
		return "", false
	}
	return c.applyAlias(normalised), true
}

func (c *HreflangCluster) normaliseAlternateLocale(locale string) string {
	normalised := normaliseTag(locale)
	if normalised == "" {
		return ""
	}
	return c.applyAlias(normalised)
}

func (c *HreflangCluster) applyAlias(locale string) string {
	seen := make(map[string]struct{})
	current := locale
	for {
		if _, exists := seen[current]; exists {
			return current
		}
		seen[current] = struct{}{}
		next, exists := c.aliases[current]
		if !exists || next == "" {
			return current
		}
		current = next
	}
}

func normaliseTag(tag string) string {
	tag = strings.TrimSpace(tag)
	tag = strings.ToLower(tag)
	return strings.ReplaceAll(tag, "_", "-")
}

func validTag(tag string) bool {
	parts := strings.Split(tag, "-")
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, r := range part {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return false
			}
		}
	}
	return true
}

func buildAliases(aliases map[string]string) map[string]string {
	normalised := make(map[string]string)
	for from, to := range aliases {
		key := normaliseTag(from)
		value := normaliseTag(to)
		if key == "" || value == "" || key == value || !validTag(key) || !validTag(value) {
			continue
		}
		normalised[key] = value
	}
	return normalised
}

func validConflictCode(code string) bool {
	switch code {
	case ConflictOneWay, ConflictForeign, ConflictCycle, ConflictDuplicateLocale:
		return true
	default:
		return false
	}
}
