package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// HreflangCluster groups pages that declare each other as language alternates
// and elects one canonical page per locale.
type HreflangCluster struct {
	cfg ClusterConfig
}

// NewHreflangCluster builds an empty ledger with the given limits.
func NewHreflangCluster(cfg ClusterConfig) *HreflangCluster {
	return &HreflangCluster{cfg: cfg}
}

// Register adds a page together with its hreflang declarations.
func (c *HreflangCluster) Register(page PageRef, locale string, alternates []Alternate) (PageID, error) {
	return "", errNotImplemented
}

// Resolve returns the cluster a page currently belongs to.
func (c *HreflangCluster) Resolve(page PageID) (ClusterID, error) {
	return "", errNotImplemented
}

// Canonical returns the canonical page of one locale inside a cluster.
func (c *HreflangCluster) Canonical(cluster ClusterID, locale string) (PageRef, error) {
	return PageRef{}, errNotImplemented
}

// SetDefault makes a member page the x-default of its cluster.
func (c *HreflangCluster) SetDefault(cluster ClusterID, page PageID) error {
	return errNotImplemented
}

// DefaultPage reports the x-default page of a cluster.
func (c *HreflangCluster) DefaultPage(cluster ClusterID) (PageRef, bool) {
	return PageRef{}, false
}

// Merge joins two clusters and re-runs the canonical election.
func (c *HreflangCluster) Merge(a, b ClusterID) (ClusterID, error) {
	return "", errNotImplemented
}

// Split moves every page of one locale into a fresh cluster.
func (c *HreflangCluster) Split(cluster ClusterID, locale string) error {
	return errNotImplemented
}

// Conflicts lists the declarations of a cluster that could not be honoured.
func (c *HreflangCluster) Conflicts(cluster ClusterID) ([]Conflict, error) {
	return nil, errNotImplemented
}

// PageLocales lists the pages of a cluster grouped by normalised locale.
func (c *HreflangCluster) PageLocales(cluster ClusterID) (map[string][]PageRef, error) {
	return nil, errNotImplemented
}

// Snapshot serialises the ledger state.
func (c *HreflangCluster) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger state from a snapshot payload.
func (c *HreflangCluster) Restore(data []byte) error {
	return errNotImplemented
}
