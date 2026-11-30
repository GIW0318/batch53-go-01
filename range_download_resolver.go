package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRepresentation = errors.New("invalid representation")
	ErrInvalidLength         = errors.New("invalid representation length")
	ErrLengthMismatch        = errors.New("body length does not match representation length")
	ErrStaleVersion          = errors.New("representation version would regress")
	ErrUnknownRepresentation = errors.New("unknown representation")
	ErrDownloadLimit         = errors.New("download limit exceeded")
	ErrUnknownDownload       = errors.New("unknown download")
	ErrDownloadClosed        = errors.New("download already closed")
	ErrBadUnit               = errors.New("range spec must use bytes unit")
	ErrBadSpec               = errors.New("malformed range spec")
	ErrBadRange              = errors.New("malformed byte range")
	ErrUnsatisfiable         = errors.New("range set is not satisfiable")
	ErrTooManyRanges         = errors.New("range count limit exceeded")
	ErrRangeTooLarge         = errors.New("range byte budget exceeded")
	ErrNotResolved           = errors.New("download has no resolved plan")
	ErrRangeNotPlanned       = errors.New("range is outside the resolved plan")
	ErrBadSnapshot           = errors.New("malformed snapshot")
)

// Defaults applied when ResolverConfig leaves a field unset.
const (
	DefaultMaxRangesPerRequest = 16
	DefaultMaxTotalBytes       = int64(8 << 20)
	DefaultMaxDownloads        = 32
)

// ResolverConfig carries the hard limits of the resolver.
type ResolverConfig struct {
	MaxRangesPerRequest int
	MaxTotalBytes       int64
	MaxDownloads        int
}

// Representation describes one downloadable representation version.
type Representation struct {
	ID       string
	Version  uint64
	Length   int64
	Checksum string
}

// ByteRange is an inclusive byte interval.
type ByteRange struct {
	Start int64
	End   int64
}

// OpenOptions controls how a download is opened.
type OpenOptions struct {
	Checksum string
	Resume   bool
}

// Download is one open download bound to a representation version.
type Download struct {
	ID      string
	RepID   string
	Version uint64
	Length  int64
	Closed  bool
}

// RangePlan is the resolved range set of one download.
type RangePlan struct {
	Download string
	Version  uint64
	Ranges   []ByteRange
	Total    int64
	Full     bool
}

// DownloadStats reports the resolver counters.
type DownloadStats struct {
	Published   uint64
	Opened      uint64
	Closed      uint64
	Resolved    uint64
	FullPlans   uint64
	BytesServed int64
}

// RangeDownloadResolver resolves byte ranges against a stable representation
// version and serves them from the published body.
type RangeDownloadResolver struct {
	cfg ResolverConfig
}

// NewRangeDownloadResolver builds an empty resolver.
func NewRangeDownloadResolver(cfg ResolverConfig) *RangeDownloadResolver {
	return &RangeDownloadResolver{cfg: cfg}
}

// Publish registers a representation version together with its body.
func (r *RangeDownloadResolver) Publish(rep Representation, body []byte) error {
	return errNotImplemented
}

// Open binds a new download to the current representation version.
func (r *RangeDownloadResolver) Open(repID string, opts OpenOptions) (Download, error) {
	return Download{}, errNotImplemented
}

// ParseRanges normalises, merges and validates a range spec.
func (r *RangeDownloadResolver) ParseRanges(spec string, length int64) ([]ByteRange, error) {
	return nil, errNotImplemented
}

// Resolve builds the response plan of an open download.
func (r *RangeDownloadResolver) Resolve(downloadID, spec string) (RangePlan, error) {
	return RangePlan{}, errNotImplemented
}

// Read serves bytes covered by the resolved plan.
func (r *RangeDownloadResolver) Read(downloadID string, rng ByteRange) ([]byte, error) {
	return nil, errNotImplemented
}

// Close releases one download slot.
func (r *RangeDownloadResolver) Close(downloadID string) error {
	return errNotImplemented
}

// Representation returns one published representation.
func (r *RangeDownloadResolver) Representation(repID string) (Representation, bool) {
	return Representation{}, false
}

// Stats returns a copy of the resolver counters.
func (r *RangeDownloadResolver) Stats() DownloadStats {
	return DownloadStats{}
}

// Snapshot serialises representations and open downloads.
func (r *RangeDownloadResolver) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces resolver state from a snapshot payload.
func (r *RangeDownloadResolver) Restore(data []byte) error {
	return errNotImplemented
}
