package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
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

type representationKey struct {
	id      string
	version uint64
}

type representationState struct {
	rep  Representation
	body []byte
}

type downloadState struct {
	download Download
	rep      *representationState
	plan     *RangePlan
}

// RangeDownloadResolver resolves byte ranges against a stable representation
// version and serves them from the published body.
type RangeDownloadResolver struct {
	mu              sync.Mutex
	cfg             ResolverConfig
	current         map[string]*representationState
	representations map[representationKey]*representationState
	downloads       map[string]*downloadState
	nextDownload    uint64
	activeDownloads int
	stats           DownloadStats
}

// NewRangeDownloadResolver builds an empty resolver.
func NewRangeDownloadResolver(cfg ResolverConfig) *RangeDownloadResolver {
	return &RangeDownloadResolver{
		cfg:             normalizeConfig(cfg),
		current:         make(map[string]*representationState),
		representations: make(map[representationKey]*representationState),
		downloads:       make(map[string]*downloadState),
		nextDownload:    1,
	}
}

func normalizeConfig(cfg ResolverConfig) ResolverConfig {
	if cfg.MaxRangesPerRequest <= 0 {
		cfg.MaxRangesPerRequest = DefaultMaxRangesPerRequest
	}
	if cfg.MaxTotalBytes <= 0 {
		cfg.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if cfg.MaxDownloads <= 0 {
		cfg.MaxDownloads = DefaultMaxDownloads
	}
	return cfg
}

func (r *RangeDownloadResolver) effectiveConfig() ResolverConfig {
	return normalizeConfig(r.cfg)
}

func (r *RangeDownloadResolver) ensureMaps() {
	if r.current == nil {
		r.current = make(map[string]*representationState)
	}
	if r.representations == nil {
		r.representations = make(map[representationKey]*representationState)
	}
	if r.downloads == nil {
		r.downloads = make(map[string]*downloadState)
	}
	if r.nextDownload == 0 {
		r.nextDownload = 1
	}
}

// Publish registers a representation version together with its body.
func (r *RangeDownloadResolver) Publish(rep Representation, body []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureMaps()

	if rep.ID == "" || rep.Checksum == "" {
		return ErrInvalidRepresentation
	}
	if rep.Length < 0 {
		return ErrInvalidLength
	}
	if int64(len(body)) != rep.Length {
		return ErrLengthMismatch
	}

	if previous := r.current[rep.ID]; previous != nil && rep.Version <= previous.rep.Version {
		return ErrStaleVersion
	}

	stored := &representationState{
		rep:  rep,
		body: append([]byte(nil), body...),
	}
	key := representationKey{id: rep.ID, version: rep.Version}
	if _, exists := r.representations[key]; exists {
		return ErrStaleVersion
	}
	r.representations[key] = stored
	r.current[rep.ID] = stored
	r.stats.Published++
	return nil
}

// Open binds a new download to the current representation version.
func (r *RangeDownloadResolver) Open(repID string, opts OpenOptions) (Download, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureMaps()

	current := r.current[repID]
	if current == nil {
		return Download{}, ErrUnknownRepresentation
	}
	cfg := r.effectiveConfig()
	if r.activeDownloads >= cfg.MaxDownloads {
		return Download{}, ErrDownloadLimit
	}

	id := "dl-" + strconv.FormatUint(r.nextDownload, 10)
	r.nextDownload++
	download := Download{
		ID:      id,
		RepID:   current.rep.ID,
		Version: current.rep.Version,
		Length:  current.rep.Length,
	}
	r.downloads[id] = &downloadState{download: download, rep: current}
	r.activeDownloads++
	r.stats.Opened++
	return download, nil
}

// ParseRanges normalises, merges and validates a range spec.
func (r *RangeDownloadResolver) ParseRanges(spec string, length int64) ([]ByteRange, error) {
	return parseRanges(spec, length, r.effectiveConfig())
}

func parseRanges(spec string, length int64, cfg ResolverConfig) ([]ByteRange, error) {
	cfg = normalizeConfig(cfg)
	if length < 0 {
		return nil, ErrInvalidLength
	}
	if strings.TrimSpace(spec) == "" {
		return nil, ErrBadSpec
	}
	if !strings.HasPrefix(spec, "bytes=") {
		return nil, ErrBadUnit
	}

	items := strings.Split(strings.TrimPrefix(spec, "bytes="), ",")
	if len(items) == 1 && items[0] == "" {
		return nil, ErrBadSpec
	}
	if len(items) > cfg.MaxRangesPerRequest {
		return nil, ErrTooManyRanges
	}

	parsed := make([]ByteRange, 0, len(items))
	for _, item := range items {
		if item == "" {
			return nil, ErrBadSpec
		}
		rng, err := parseByteRange(item, length)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, rng)
	}

	sort.Slice(parsed, func(i, j int) bool {
		if parsed[i].Start == parsed[j].Start {
			return parsed[i].End < parsed[j].End
		}
		return parsed[i].Start < parsed[j].Start
	})

	merged := make([]ByteRange, 0, len(parsed))
	for _, rng := range parsed {
		if len(merged) == 0 {
			merged = append(merged, rng)
			continue
		}
		last := &merged[len(merged)-1]
		if rng.Start <= last.End || rng.Start == last.End+1 {
			if rng.End > last.End {
				last.End = rng.End
			}
			continue
		}
		merged = append(merged, rng)
	}

	var total int64
	for _, rng := range merged {
		total += rng.End - rng.Start + 1
	}
	if total > cfg.MaxTotalBytes {
		return nil, ErrRangeTooLarge
	}
	return merged, nil
}

func parseByteRange(item string, length int64) (ByteRange, error) {
	startText, endText, ok := strings.Cut(item, "-")
	if !ok {
		return ByteRange{}, ErrBadRange
	}
	if startText == "" {
		if endText == "" {
			return ByteRange{}, ErrBadRange
		}
		suffix, err := parseDecimal(endText)
		if err != nil {
			return ByteRange{}, ErrBadRange
		}
		if suffix == 0 || length == 0 {
			return ByteRange{}, ErrUnsatisfiable
		}
		if suffix >= length {
			return ByteRange{Start: 0, End: length - 1}, nil
		}
		return ByteRange{Start: length - suffix, End: length - 1}, nil
	}

	start, err := parseDecimal(startText)
	if err != nil {
		return ByteRange{}, ErrBadRange
	}
	if endText == "" {
		if start >= length {
			return ByteRange{}, ErrUnsatisfiable
		}
		return ByteRange{Start: start, End: length - 1}, nil
	}

	end, err := parseDecimal(endText)
	if err != nil {
		return ByteRange{}, ErrBadRange
	}
	if start > end {
		return ByteRange{}, ErrBadRange
	}
	if start >= length || end >= length {
		return ByteRange{}, ErrUnsatisfiable
	}
	return ByteRange{Start: start, End: end}, nil
}

func parseDecimal(text string) (int64, error) {
	if text == "" {
		return 0, ErrBadRange
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, ErrBadRange
		}
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, ErrBadRange
	}
	return value, nil
}

// Resolve builds the response plan of an open download.
func (r *RangeDownloadResolver) Resolve(downloadID, spec string) (RangePlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	download := r.downloads[downloadID]
	if download == nil {
		return RangePlan{}, ErrUnknownDownload
	}
	if download.download.Closed {
		return RangePlan{}, ErrDownloadClosed
	}

	ranges, err := parseRanges(spec, download.rep.rep.Length, r.effectiveConfig())
	if err != nil {
		return RangePlan{}, err
	}
	var total int64
	for _, rng := range ranges {
		total += rng.End - rng.Start + 1
	}
	plan := RangePlan{
		Download: downloadID,
		Version:  download.rep.rep.Version,
		Ranges:   append([]ByteRange(nil), ranges...),
		Total:    total,
		Full:     total == download.rep.rep.Length,
	}
	download.plan = clonePlan(plan)
	r.stats.Resolved++
	if plan.Full {
		r.stats.FullPlans++
	}
	return plan, nil
}

func clonePlan(plan RangePlan) *RangePlan {
	cloned := plan
	cloned.Ranges = append([]ByteRange(nil), plan.Ranges...)
	return &cloned
}

// Read serves bytes covered by the resolved plan.
func (r *RangeDownloadResolver) Read(downloadID string, rng ByteRange) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	download := r.downloads[downloadID]
	if download == nil {
		return nil, ErrUnknownDownload
	}
	if download.download.Closed {
		return nil, ErrDownloadClosed
	}
	if download.plan == nil {
		return nil, ErrNotResolved
	}
	if rng.Start < 0 || rng.Start > rng.End {
		return nil, ErrRangeNotPlanned
	}

	planned := false
	for _, candidate := range download.plan.Ranges {
		if rng.Start >= candidate.Start && rng.End <= candidate.End {
			planned = true
			break
		}
	}
	if !planned {
		return nil, ErrRangeNotPlanned
	}

	result := append([]byte(nil), download.rep.body[rng.Start:rng.End+1]...)
	r.stats.BytesServed += int64(len(result))
	return result, nil
}

// Close releases one download slot.
func (r *RangeDownloadResolver) Close(downloadID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	download := r.downloads[downloadID]
	if download == nil {
		return ErrUnknownDownload
	}
	if download.download.Closed {
		return ErrDownloadClosed
	}
	download.download.Closed = true
	if r.activeDownloads > 0 {
		r.activeDownloads--
	}
	r.stats.Closed++
	return nil
}

// Representation returns one published representation.
func (r *RangeDownloadResolver) Representation(repID string) (Representation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	rep := r.current[repID]
	if rep == nil {
		return Representation{}, false
	}
	return rep.rep, true
}

// Stats returns a copy of the resolver counters.
func (r *RangeDownloadResolver) Stats() DownloadStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

const (
	snapshotMagic  = "RDRSNAP\x01"
	snapshotSchema = 1
)

type snapshotRepresentation struct {
	Rep  Representation `json:"rep"`
	Body []byte         `json:"body"`
}

type snapshotDownload struct {
	Download Download   `json:"download"`
	Plan     *RangePlan `json:"plan,omitempty"`
}

type snapshotData struct {
	Schema          int                      `json:"schema"`
	Current         map[string]uint64        `json:"current"`
	Representations []snapshotRepresentation `json:"representations"`
	Downloads       []snapshotDownload       `json:"downloads"`
	NextDownload    uint64                   `json:"next_download"`
	Stats           DownloadStats            `json:"stats"`
}

// Snapshot serialises representations and open downloads.
func (r *RangeDownloadResolver) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	data := snapshotData{
		Schema:       snapshotSchema,
		Current:      make(map[string]uint64, len(r.current)),
		NextDownload: r.nextDownload,
		Stats:        r.stats,
	}
	for id, rep := range r.current {
		data.Current[id] = rep.rep.Version
	}

	for _, rep := range r.representations {
		data.Representations = append(data.Representations, snapshotRepresentation{
			Rep:  rep.rep,
			Body: append([]byte(nil), rep.body...),
		})
	}
	sort.Slice(data.Representations, func(i, j int) bool {
		left := data.Representations[i].Rep
		right := data.Representations[j].Rep
		if left.ID == right.ID {
			return left.Version < right.Version
		}
		return left.ID < right.ID
	})

	for _, download := range r.downloads {
		if download.download.Closed {
			continue
		}
		var plan *RangePlan
		if download.plan != nil {
			plan = clonePlan(*download.plan)
		}
		data.Downloads = append(data.Downloads, snapshotDownload{
			Download: download.download,
			Plan:     plan,
		})
	}
	sort.Slice(data.Downloads, func(i, j int) bool {
		return data.Downloads[i].Download.ID < data.Downloads[j].Download.ID
	})

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	result := make([]byte, 0, len(snapshotMagic)+len(payload)+sha256.Size)
	result = append(result, snapshotMagic...)
	result = append(result, payload...)
	sum := sha256.Sum256(payload)
	result = append(result, sum[:]...)
	return result, nil
}

// Restore replaces resolver state from a snapshot payload.
func (r *RangeDownloadResolver) Restore(data []byte) error {
	payload, ok := openSnapshot(data)
	if !ok {
		return ErrBadSnapshot
	}
	var snapshot snapshotData
	if err := json.Unmarshal(payload, &snapshot); err != nil || snapshot.Schema != snapshotSchema {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.ensureMaps()
	cfg := r.effectiveConfig()

	representations := make(map[representationKey]*representationState, len(snapshot.Representations))
	byID := make(map[string]map[uint64]*representationState)
	for _, item := range snapshot.Representations {
		rep := item.Rep
		if rep.ID == "" || rep.Checksum == "" || rep.Length < 0 || int64(len(item.Body)) != rep.Length {
			return ErrBadSnapshot
		}
		key := representationKey{id: rep.ID, version: rep.Version}
		if _, exists := representations[key]; exists {
			return ErrBadSnapshot
		}
		state := &representationState{
			rep:  rep,
			body: append([]byte(nil), item.Body...),
		}
		representations[key] = state
		versions := byID[rep.ID]
		if versions == nil {
			versions = make(map[uint64]*representationState)
			byID[rep.ID] = versions
		}
		versions[rep.Version] = state
	}

	current := make(map[string]*representationState, len(snapshot.Current))
	for id, version := range snapshot.Current {
		versions := byID[id]
		state := versions[version]
		if state == nil {
			return ErrBadSnapshot
		}
		for candidateVersion := range versions {
			if candidateVersion > version {
				return ErrBadSnapshot
			}
		}
		current[id] = state
	}
	for id := range byID {
		if current[id] == nil {
			return ErrBadSnapshot
		}
	}

	downloads := make(map[string]*downloadState, len(snapshot.Downloads))
	var maxDownloadNumber uint64
	for _, item := range snapshot.Downloads {
		download := item.Download
		if download.ID == "" || download.Closed {
			return ErrBadSnapshot
		}
		if _, exists := downloads[download.ID]; exists {
			return ErrBadSnapshot
		}
		key := representationKey{id: download.RepID, version: download.Version}
		rep := representations[key]
		if rep == nil || rep.rep.Length != download.Length {
			return ErrBadSnapshot
		}
		state := &downloadState{download: download, rep: rep}
		if item.Plan != nil {
			if !validSnapshotPlan(*item.Plan, download, rep, cfg) {
				return ErrBadSnapshot
			}
			state.plan = clonePlan(*item.Plan)
		}
		downloads[download.ID] = state
		if number, ok := generatedDownloadNumber(download.ID); ok && number > maxDownloadNumber {
			maxDownloadNumber = number
		}
	}
	if len(downloads) > cfg.MaxDownloads {
		return ErrBadSnapshot
	}

	nextDownload := snapshot.NextDownload
	if nextDownload == 0 {
		nextDownload = 1
	}
	if maxDownloadNumber == ^uint64(0) {
		return ErrBadSnapshot
	}
	if nextDownload <= maxDownloadNumber {
		nextDownload = maxDownloadNumber + 1
	}

	r.current = current
	r.representations = representations
	r.downloads = downloads
	r.nextDownload = nextDownload
	r.activeDownloads = len(downloads)
	r.stats = snapshot.Stats
	return nil
}

func openSnapshot(data []byte) ([]byte, bool) {
	minLength := len(snapshotMagic) + sha256.Size
	if len(data) < minLength || !bytes.Equal(data[:len(snapshotMagic)], []byte(snapshotMagic)) {
		return nil, false
	}
	payloadEnd := len(data) - sha256.Size
	payload := data[len(snapshotMagic):payloadEnd]
	sum := sha256.Sum256(payload)
	if !bytes.Equal(sum[:], data[payloadEnd:]) {
		return nil, false
	}
	return payload, true
}

func validSnapshotPlan(plan RangePlan, download Download, rep *representationState, cfg ResolverConfig) bool {
	if plan.Download != download.ID || plan.Version != download.Version || len(plan.Ranges) == 0 {
		return false
	}
	if len(plan.Ranges) > cfg.MaxRangesPerRequest {
		return false
	}

	var total int64
	for index, rng := range plan.Ranges {
		if rng.Start < 0 || rng.End < rng.Start || rng.End >= rep.rep.Length {
			return false
		}
		if index > 0 {
			previous := plan.Ranges[index-1]
			if rng.Start <= previous.End || rng.Start == previous.End+1 {
				return false
			}
		}
		total += rng.End - rng.Start + 1
	}
	if total != plan.Total || total <= 0 || total > cfg.MaxTotalBytes {
		return false
	}
	return plan.Full == (total == rep.rep.Length)
}

func generatedDownloadNumber(id string) (uint64, bool) {
	if !strings.HasPrefix(id, "dl-") {
		return 0, false
	}
	number, err := strconv.ParseUint(strings.TrimPrefix(id, "dl-"), 10, 64)
	if err != nil {
		return 0, false
	}
	return number, true
}
