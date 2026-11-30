package task

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	errNotImplemented = errors.New("not implemented")

	// ErrInvalidSite reports a blank site identifier.
	ErrInvalidSite = errors.New("invalid site")
	// ErrInvalidEncoding reports an unsupported encoding label.
	ErrInvalidEncoding = errors.New("invalid encoding")
	// ErrSampleTooLarge reports a sample above the configured byte limit.
	ErrSampleTooLarge = errors.New("encoding sample too large")
	// ErrProfileLimit reports a profile table above the configured limit.
	ErrProfileLimit = errors.New("encoding profile limit reached")
	// ErrSiteNotFound reports a site without profile or override.
	ErrSiteNotFound = errors.New("site profile not found")
	// ErrEmptyBody reports a detection request without bytes.
	ErrEmptyBody = errors.New("empty body")
	// ErrInvalidConfidence reports a threshold outside the open range zero to one.
	ErrInvalidConfidence = errors.New("invalid confidence threshold")
	// ErrReasonRequired reports an override without a reason.
	ErrReasonRequired = errors.New("override reason required")
	// ErrBadSnapshot reports a snapshot payload that cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// Encoding is one supported character set.
type Encoding string

const (
	// EncodingUnknown is the zero value and is not a valid profile value.
	EncodingUnknown Encoding = ""
	// EncodingUTF8 is UTF-8.
	EncodingUTF8 Encoding = "utf-8"
	// EncodingUTF16LE is UTF-16 little endian.
	EncodingUTF16LE Encoding = "utf-16le"
	// EncodingUTF16BE is UTF-16 big endian.
	EncodingUTF16BE Encoding = "utf-16be"
	// EncodingGB18030 covers GB18030 together with GBK and GB2312 declarations.
	EncodingGB18030 Encoding = "gb18030"
	// EncodingShiftJIS is Shift_JIS.
	EncodingShiftJIS Encoding = "shift_jis"
	// EncodingLatin1 is ISO-8859-1.
	EncodingLatin1 Encoding = "iso-8859-1"
)

// Confidence is the certainty of a detection, in the range zero to one.
type Confidence float64

// EncodingProfile is the stored encoding profile of one site.
type EncodingProfile struct {
	Site     string
	Encoding Encoding
	Sample   []byte
}

// EncodingReport is the outcome of one encoding verification.
type EncodingReport struct {
	Site         string
	Encoding     Encoding
	Confidence   Confidence
	BOM          bool
	Header       string
	Meta         string
	Conflict     bool
	Valid        bool
	InvalidBytes int
}

// EncodingStats reports the counters of one site.
type EncodingStats struct {
	Site         string
	Detected     int
	Decoded      int
	Overridden   int
	Conflicts    int
	InvalidBytes int
	Fallbacks    int
}

// CacheStats reports the site profile cache counters.
type CacheStats struct {
	Profiles  int
	Overrides int
	Samples   int
}

// ResolverConfig carries the hard limits of the resolver.
type ResolverConfig struct {
	MaxProfiles    int
	MaxSampleBytes int
	MinConfidence  float64
}

const (
	defaultMaxProfiles    = 256
	defaultMaxSampleBytes = 64 * 1024
)

type overrideState struct {
	Encoding Encoding
	Reason   string
}

type siteRecord struct {
	profile  EncodingProfile
	override *overrideState
	stats    EncodingStats
}

// EncodingResolver detects the character set of captured responses and decodes
// them into text, keeping one encoding profile per site.
type EncodingResolver struct {
	mu    sync.RWMutex
	cfg   ResolverConfig
	sites map[string]*siteRecord
}

// NewEncodingResolver builds an empty resolver with the given limits.
func NewEncodingResolver(cfg ResolverConfig) *EncodingResolver {
	return &EncodingResolver{cfg: cfg, sites: make(map[string]*siteRecord)}
}

func (r *EncodingResolver) maxProfiles() int {
	if r.cfg.MaxProfiles > 0 {
		return r.cfg.MaxProfiles
	}
	return defaultMaxProfiles
}

func (r *EncodingResolver) maxSampleBytes() int {
	if r.cfg.MaxSampleBytes > 0 {
		return r.cfg.MaxSampleBytes
	}
	return defaultMaxSampleBytes
}

func (r *EncodingResolver) threshold() float64 {
	if r.cfg.MinConfidence > 0 && r.cfg.MinConfidence <= 1 {
		return r.cfg.MinConfidence
	}
	return 0
}

func validEncoding(enc Encoding) bool {
	switch enc {
	case EncodingUTF8, EncodingUTF16LE, EncodingUTF16BE, EncodingGB18030, EncodingShiftJIS, EncodingLatin1:
		return true
	default:
		return false
	}
}

func normalizeSite(site string) string {
	return strings.TrimSpace(site)
}

// SetProfile installs or replaces the encoding profile of a site.
func (r *EncodingResolver) SetProfile(site string, profile EncodingProfile) error {
	site = normalizeSite(site)
	if site == "" {
		return ErrInvalidSite
	}
	if !validEncoding(profile.Encoding) {
		return ErrInvalidEncoding
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sites == nil {
		r.sites = make(map[string]*siteRecord)
	}
	if len(profile.Sample) > r.maxSampleBytes() {
		return ErrSampleTooLarge
	}
	rec, ok := r.sites[site]
	if !ok {
		if len(r.sites) >= r.maxProfiles() {
			return ErrProfileLimit
		}
		rec = &siteRecord{stats: EncodingStats{Site: site}}
		r.sites[site] = rec
	}
	profile.Site = site
	profile.Sample = append([]byte(nil), profile.Sample...)
	rec.profile = profile
	return nil
}

// Detect returns the encoding of one response and the confidence of the decision.
func (r *EncodingResolver) Detect(site string, header string, body []byte) (Encoding, Confidence, error) {
	site = normalizeSite(site)
	if site == "" {
		return EncodingUnknown, 0, ErrInvalidSite
	}
	if len(body) == 0 {
		return EncodingUnknown, 0, ErrEmptyBody
	}

	r.mu.RLock()
	var profileEncoding Encoding
	var hasProfile bool
	if rec := r.sites[site]; rec != nil {
		profileEncoding = rec.profile.Encoding
		hasProfile = profileEncoding != EncodingUnknown
	}
	minConfidence := r.threshold()
	r.mu.RUnlock()

	encoding, confidence, conflicts, fallback := detectResponse(profileEncoding, hasProfile, minConfidence, header, body)

	r.mu.Lock()
	if rec := r.sites[site]; rec != nil {
		rec.stats.Detected++
		rec.stats.Conflicts += conflicts
		if fallback {
			rec.stats.Fallbacks++
		}
	}
	r.mu.Unlock()
	return encoding, confidence, nil
}

func detectResponse(profile Encoding, hasProfile bool, minConfidence float64, header string, body []byte) (Encoding, Confidence, int, bool) {
	headerEncoding, headerDeclared, headerOK := parseHeaderCharset(header)
	metaEncoding, metaDeclared, metaOK := parseMetaCharset(body)

	conflicts := 0
	if headerDeclared && !headerOK {
		conflicts++
	}
	if metaDeclared && !metaOK {
		conflicts++
	}

	if bomEncoding, _ := detectBOM(body); bomEncoding != EncodingUnknown {
		if headerDeclared && headerOK && headerEncoding != bomEncoding {
			conflicts++
		}
		if metaDeclared && metaOK && metaEncoding != bomEncoding {
			conflicts++
		}
		if conflicts > 0 {
			conflicts = 1
		}
		return bomEncoding, 1, conflicts, false
	}

	var encoding Encoding
	var confidence Confidence
	switch {
	case headerOK && metaOK:
		if headerEncoding == metaEncoding {
			encoding, confidence = headerEncoding, 0.95
		} else {
			conflicts++
			if headerEncoding != EncodingUnknown {
				encoding, confidence = headerEncoding, 0.90
			} else {
				encoding, confidence = metaEncoding, 0.80
			}
		}
	case headerOK:
		encoding, confidence = headerEncoding, 0.90
	case metaOK:
		encoding, confidence = metaEncoding, 0.80
	default:
		encoding, confidence = detectByVotes(body)
	}
	if conflicts > 0 {
		conflicts = 1
	}

	if confidence < Confidence(minConfidence) {
		if hasProfile && profile != EncodingUnknown {
			return profile, 1, conflicts, true
		}
		return EncodingUTF8, confidence, conflicts, true
	}
	return encoding, confidence, conflicts, false
}

func detectBOM(body []byte) (Encoding, int) {
	if len(body) >= 3 && body[0] == 0xEF && body[1] == 0xBB && body[2] == 0xBF {
		return EncodingUTF8, 3
	}
	if len(body) >= 2 && body[0] == 0xFF && body[1] == 0xFE {
		return EncodingUTF16LE, 2
	}
	if len(body) >= 2 && body[0] == 0xFE && body[1] == 0xFF {
		return EncodingUTF16BE, 2
	}
	return EncodingUnknown, 0
}

func parseEncodingLabel(label string) (Encoding, bool) {
	label = strings.ToLower(strings.TrimSpace(label))
	label = strings.Trim(label, "\"'")
	label = strings.TrimRight(label, "/")
	label = strings.TrimSpace(label)
	switch label {
	case "utf-8", "utf8":
		return EncodingUTF8, true
	case "utf-16", "utf16", "utf-16le", "utf16le", "utf_16le":
		return EncodingUTF16LE, true
	case "utf-16be", "utf16be", "utf_16be":
		return EncodingUTF16BE, true
	case "gb18030", "gbk", "gb2312", "gb_2312", "gb_2312-80", "x-gbk", "cp936", "windows-936":
		return EncodingGB18030, true
	case "shift_jis", "shift-jis", "shiftjis", "sjis", "x-sjis", "windows-31j", "cp932", "ms_kanji":
		return EncodingShiftJIS, true
	case "iso-8859-1", "iso8859-1", "iso_8859-1", "latin1", "latin-1", "l1":
		return EncodingLatin1, true
	default:
		return EncodingUnknown, false
	}
}

var (
	headerCharsetPattern = regexp.MustCompile(`(?i)charset\s*=\s*["']?\s*([^"';\s,>]+)`)
	metaCharsetPattern   = regexp.MustCompile(`(?is)<meta\b[^>]*?\bcharset\s*=\s*["']?\s*([^"'\s;>]+)`)
	xmlEncodingPattern   = regexp.MustCompile(`(?is)<\?xml\b[^>]*?\bencoding\s*=\s*["']\s*([^"'\s>]+)`)
)

func parseHeaderCharset(header string) (Encoding, bool, bool) {
	if strings.TrimSpace(header) == "" {
		return EncodingUnknown, false, false
	}
	match := headerCharsetPattern.FindStringSubmatch(header)
	if match == nil {
		if encoding, ok := parseEncodingLabel(header); ok {
			return encoding, true, true
		}
		if strings.Contains(strings.ToLower(header), "charset") {
			return EncodingUnknown, true, false
		}
		return EncodingUnknown, false, false
	}
	encoding, ok := parseEncodingLabel(match[1])
	return encoding, true, ok
}

func parseMetaCharset(body []byte) (Encoding, bool, bool) {
	text := string(body)
	bestStart := -1
	label := ""
	for _, match := range metaCharsetPattern.FindAllStringSubmatchIndex(text, -1) {
		if bestStart == -1 || match[0] < bestStart {
			bestStart = match[0]
			label = text[match[2]:match[3]]
		}
	}
	for _, match := range xmlEncodingPattern.FindAllStringSubmatchIndex(text, -1) {
		if bestStart == -1 || match[0] < bestStart {
			bestStart = match[0]
			label = text[match[2]:match[3]]
		}
	}
	if bestStart == -1 {
		return EncodingUnknown, false, false
	}
	encoding, ok := parseEncodingLabel(label)
	return encoding, true, ok
}

func detectByVotes(body []byte) (Encoding, Confidence) {
	if encoding, confidence := voteUTF16(body); encoding != EncodingUnknown {
		return encoding, confidence
	}

	if utf8.Valid(body) {
		hasMultibyte := false
		for _, b := range body {
			if b >= utf8.RuneSelf {
				hasMultibyte = true
				break
			}
		}
		if hasMultibyte {
			return EncodingUTF8, 0.95
		}
		return EncodingUTF8, 0.30
	}

	gbValid, gbMultibyte, gbStyle := analyzeGB18030(body)
	sjisValid, sjisMultibyte, sjisStyle, sjisHalfwidth := analyzeShiftJIS(body)
	gbEvidence := gbValid && gbMultibyte > 0
	sjisEvidence := sjisValid && (sjisMultibyte > 0 || sjisHalfwidth > 0)

	switch {
	case gbEvidence && !sjisEvidence:
		return EncodingGB18030, 0.85
	case sjisEvidence && !gbEvidence:
		return EncodingShiftJIS, 0.85
	case gbEvidence && sjisEvidence:
		switch {
		case gbStyle > sjisStyle:
			return EncodingGB18030, boostConfidence(gbStyle, sjisStyle, 0.72)
		case sjisStyle > gbStyle:
			return EncodingShiftJIS, boostConfidence(sjisStyle, gbStyle, 0.72)
		default:
			gbText, _, _ := decodeBytes(EncodingGB18030, body, true)
			sjisText, _, _ := decodeBytes(EncodingShiftJIS, body, true)
			gbScore := plausibility(gbText, false)
			sjisScore := plausibility(sjisText, true)
			switch {
			case gbScore > sjisScore+2:
				return EncodingGB18030, 0.65
			case sjisScore > gbScore+2:
				return EncodingShiftJIS, 0.65
			default:
				return EncodingUTF8, 0.40
			}
		}
	case hasHighBytes(body):
		return EncodingLatin1, 0.55
	default:
		return EncodingUTF8, 0.30
	}
}

func boostConfidence(winner, loser int, base Confidence) Confidence {
	if winner <= 0 {
		return base
	}
	delta := float64(winner-loser) / float64(winner)
	if delta < 0 {
		delta = 0
	}
	if delta > 1 {
		delta = 1
	}
	value := float64(base) + 0.15*delta
	if value > 0.90 {
		value = 0.90
	}
	return Confidence(value)
}

func hasHighBytes(body []byte) bool {
	for _, b := range body {
		if b >= 0x80 {
			return true
		}
	}
	return false
}

func voteUTF16(body []byte) (Encoding, Confidence) {
	if len(body) < 4 {
		return EncodingUnknown, 0
	}
	evenZeros, oddZeros := 0, 0
	for i, b := range body {
		if b != 0 {
			continue
		}
		if i%2 == 0 {
			evenZeros++
		} else {
			oddZeros++
		}
	}
	pairs := len(body) / 2
	if pairs == 0 {
		return EncodingUnknown, 0
	}
	if oddZeros*4 >= pairs*3 && evenZeros*4 <= pairs {
		return EncodingUTF16LE, 0.85
	}
	if evenZeros*4 >= pairs*3 && oddZeros*4 <= pairs {
		return EncodingUTF16BE, 0.85
	}
	return EncodingUnknown, 0
}

func plausibility(text string, japanese bool) int {
	score := 0
	for _, r := range text {
		switch {
		case r == utf8.RuneError:
			score -= 8
		case r >= 0x3040 && r <= 0x30FF:
			score += 4
		case r >= 0x4E00 && r <= 0x9FFF:
			score += 3
		case r >= 0x3400 && r <= 0x4DBF:
			score += 2
		case r >= 0x3000 && r <= 0x303F:
			score += 2
		case r >= 0xFF61 && r <= 0xFF9F:
			if japanese {
				score += 2
			} else {
				score--
			}
		case r >= 0xFF00 && r <= 0xFFEF:
			score++
		}
	}
	return score
}

// Decode converts a response body into text using the site encoding.
func (r *EncodingResolver) Decode(site string, body []byte) (string, error) {
	site = normalizeSite(site)
	r.mu.RLock()
	rec := r.sites[site]
	if rec == nil {
		r.mu.RUnlock()
		return "", ErrSiteNotFound
	}
	encoding := effectiveEncoding(rec)
	r.mu.RUnlock()
	if encoding == EncodingUnknown {
		return "", ErrSiteNotFound
	}

	text, invalid := decodeFull(encoding, body)
	r.mu.Lock()
	if rec = r.sites[site]; rec != nil {
		rec.stats.Decoded++
		rec.stats.InvalidBytes += invalid
	}
	r.mu.Unlock()
	return text, nil
}

// Override forces the encoding used for the later responses of a site.
func (r *EncodingResolver) Override(site string, encoding Encoding, reason string) error {
	site = normalizeSite(site)
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.sites[site]
	if rec == nil {
		return ErrSiteNotFound
	}
	if !validEncoding(encoding) {
		return ErrInvalidEncoding
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrReasonRequired
	}
	rec.override = &overrideState{Encoding: encoding, Reason: reason}
	rec.stats.Overridden++
	return nil
}

// Verify checks one sample against the encoding stored for the site.
func (r *EncodingResolver) Verify(site string, sample []byte) (EncodingReport, error) {
	site = normalizeSite(site)
	r.mu.RLock()
	rec := r.sites[site]
	if rec == nil {
		r.mu.RUnlock()
		return EncodingReport{}, ErrSiteNotFound
	}
	encoding := rec.profile.Encoding
	r.mu.RUnlock()
	if encoding == EncodingUnknown {
		return EncodingReport{}, ErrSiteNotFound
	}

	_, invalid := decodeFull(encoding, sample)
	report := EncodingReport{
		Site:         site,
		Encoding:     encoding,
		BOM:          func() bool { enc, _ := detectBOM(sample); return enc != EncodingUnknown }(),
		Valid:        invalid == 0,
		InvalidBytes: invalid,
	}
	return report, nil
}

// SetMinConfidence sets the minimum confidence accepted as a detection.
func (r *EncodingResolver) SetMinConfidence(v float64) error {
	if !(v > 0 && v <= 1) {
		return ErrInvalidConfidence
	}
	r.mu.Lock()
	r.cfg.MinConfidence = v
	r.mu.Unlock()
	return nil
}

// CacheStats reports the profile cache counters.
func (r *EncodingResolver) CacheStats() CacheStats {
	r.mu.RLock()
	defer r.mu.RUnlock()
	stats := CacheStats{}
	for _, rec := range r.sites {
		stats.Profiles++
		if rec.override != nil {
			stats.Overrides++
		}
		if len(rec.profile.Sample) > 0 {
			stats.Samples++
		}
	}
	return stats
}

// Invalidate drops every record of a site.
func (r *EncodingResolver) Invalidate(site string) error {
	site = normalizeSite(site)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.sites[site]; !ok {
		return ErrSiteNotFound
	}
	delete(r.sites, site)
	return nil
}

// Stats reports the counters of a site.
func (r *EncodingResolver) Stats(site string) (EncodingStats, error) {
	site = normalizeSite(site)
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec := r.sites[site]
	if rec == nil {
		return EncodingStats{}, ErrSiteNotFound
	}
	stats := rec.stats
	stats.Site = site
	return stats, nil
}

// NewDecoder opens a streaming decoder for the site encoding.
func (r *EncodingResolver) NewDecoder(site string) (*Decoder, error) {
	site = normalizeSite(site)
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec := r.sites[site]
	if rec == nil {
		return nil, ErrSiteNotFound
	}
	encoding := effectiveEncoding(rec)
	if encoding == EncodingUnknown {
		return nil, ErrSiteNotFound
	}
	return &Decoder{resolver: r, site: site, encoding: encoding}, nil
}

func effectiveEncoding(rec *siteRecord) Encoding {
	if rec.override != nil {
		return rec.override.Encoding
	}
	return rec.profile.Encoding
}

type snapshotBody struct {
	Version       int            `json:"version"`
	MinConfidence float64        `json:"min_confidence"`
	Sites         []snapshotSite `json:"sites"`
}

type snapshotSite struct {
	Site             string          `json:"site"`
	Profile          EncodingProfile `json:"profile"`
	HasOverride      bool            `json:"has_override"`
	OverrideEncoding Encoding        `json:"override_encoding,omitempty"`
	OverrideReason   string          `json:"override_reason,omitempty"`
	Stats            EncodingStats   `json:"stats"`
}

const snapshotMagic = "gsb.encoding-resolver/v1"

// Snapshot serialises the resolver state.
func (r *EncodingResolver) Snapshot() ([]byte, error) {
	r.mu.RLock()
	body := snapshotBody{Version: 1, MinConfidence: r.threshold(), Sites: make([]snapshotSite, 0, len(r.sites))}
	orderedSites := make([]string, 0, len(r.sites))
	for site := range r.sites {
		orderedSites = append(orderedSites, site)
	}
	sort.Strings(orderedSites)
	for _, site := range orderedSites {
		rec := r.sites[site]
		entry := snapshotSite{
			Site:    site,
			Profile: rec.profile,
			Stats:   rec.stats,
		}
		if rec.override != nil {
			entry.HasOverride = true
			entry.OverrideEncoding = rec.override.Encoding
			entry.OverrideReason = rec.override.Reason
		}
		body.Sites = append(body.Sites, entry)
	}
	r.mu.RUnlock()

	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	var out bytes.Buffer
	out.WriteString(snapshotMagic)
	out.WriteByte('\n')
	out.WriteString(hex.EncodeToString(sum[:]))
	out.WriteByte('\n')
	out.Write(payload)
	return out.Bytes(), nil
}

// Restore replaces the resolver state from a snapshot payload.
func (r *EncodingResolver) Restore(data []byte) error {
	body, err := parseSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	if body.Sites == nil || body.MinConfidence < 0 || body.MinConfidence > 1 {
		return ErrBadSnapshot
	}

	sites := make(map[string]*siteRecord, len(body.Sites))
	for _, entry := range body.Sites {
		site := normalizeSite(entry.Site)
		if site == "" || entry.Site != site {
			return ErrBadSnapshot
		}
		if _, exists := sites[site]; exists {
			return ErrBadSnapshot
		}
		if !validEncoding(entry.Profile.Encoding) || normalizeSite(entry.Profile.Site) != site {
			return ErrBadSnapshot
		}
		rec := &siteRecord{
			profile: EncodingProfile{
				Site:     site,
				Encoding: entry.Profile.Encoding,
				Sample:   append([]byte(nil), entry.Profile.Sample...),
			},
			stats: entry.Stats,
		}
		rec.stats.Site = site
		if entry.HasOverride {
			if !validEncoding(entry.OverrideEncoding) || strings.TrimSpace(entry.OverrideReason) == "" {
				return ErrBadSnapshot
			}
			rec.override = &overrideState{
				Encoding: entry.OverrideEncoding,
				Reason:   entry.OverrideReason,
			}
		}
		sites[site] = rec
	}

	r.mu.Lock()
	r.sites = sites
	r.cfg.MinConfidence = body.MinConfidence
	r.mu.Unlock()
	return nil
}

func parseSnapshot(data []byte) (snapshotBody, error) {
	var body snapshotBody
	first := bytes.IndexByte(data, '\n')
	if first < 0 {
		return body, ErrBadSnapshot
	}
	secondRel := bytes.IndexByte(data[first+1:], '\n')
	if secondRel < 0 {
		return body, ErrBadSnapshot
	}
	second := first + 1 + secondRel
	if string(data[:first]) != snapshotMagic {
		return body, ErrBadSnapshot
	}
	want := string(data[first+1 : second])
	payload := data[second+1:]
	sum := sha256.Sum256(payload)
	if want != hex.EncodeToString(sum[:]) {
		return body, ErrBadSnapshot
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return body, ErrBadSnapshot
	}
	if body.Version != 1 {
		return body, ErrBadSnapshot
	}
	return body, nil
}

// Decoder converts one response stream in chunks.
type Decoder struct {
	resolver *EncodingResolver
	site     string
	encoding Encoding
	pending  []byte
	started  bool
	finished bool
}

// Write decodes the next chunk and returns the text that is already complete.
func (d *Decoder) Write(chunk []byte) (string, error) {
	if d.finished {
		return "", nil
	}
	data := make([]byte, 0, len(d.pending)+len(chunk))
	data = append(data, d.pending...)
	data = append(data, chunk...)
	d.pending = nil

	if !d.started {
		bom := bomForEncoding(d.encoding)
		if len(bom) > 0 {
			if len(data) < len(bom) {
				if bytes.Equal(data, bom[:len(data)]) {
					d.pending = append(d.pending[:0], data...)
					return "", nil
				}
			} else if bytes.HasPrefix(data, bom) {
				data = data[len(bom):]
			}
		}
		d.started = true
	}

	text, consumed, invalid := decodeBytes(d.encoding, data, false)
	if consumed < len(data) {
		d.pending = append(d.pending[:0], data[consumed:]...)
	}
	d.addInvalid(invalid)
	return text, nil
}

// Flush finishes the stream and returns any replacement for dangling bytes.
func (d *Decoder) Flush() (string, error) {
	if d.finished {
		return "", nil
	}
	d.finished = true
	d.started = true
	text, _, invalid := decodeBytes(d.encoding, d.pending, true)
	d.pending = nil
	d.addInvalid(invalid)
	return text, nil
}

func (d *Decoder) addInvalid(n int) {
	if n <= 0 || d.resolver == nil {
		return
	}
	d.resolver.mu.Lock()
	if rec := d.resolver.sites[d.site]; rec != nil {
		rec.stats.InvalidBytes += n
	}
	d.resolver.mu.Unlock()
}

func bomForEncoding(encoding Encoding) []byte {
	switch encoding {
	case EncodingUTF8:
		return []byte{0xEF, 0xBB, 0xBF}
	case EncodingUTF16LE:
		return []byte{0xFF, 0xFE}
	case EncodingUTF16BE:
		return []byte{0xFE, 0xFF}
	default:
		return nil
	}
}

func decodeFull(encoding Encoding, body []byte) (string, int) {
	if encoding == EncodingUnknown {
		return string(body), 0
	}
	if bom, size := detectBOM(body); bom == encoding {
		body = body[size:]
	}
	text, _, invalid := decodeBytes(encoding, body, true)
	return text, invalid
}

func decodeBytes(encoding Encoding, data []byte, atEOF bool) (string, int, int) {
	switch encoding {
	case EncodingUTF8:
		return decodeUTF8(data, atEOF)
	case EncodingUTF16LE:
		return decodeUTF16(data, true, atEOF)
	case EncodingUTF16BE:
		return decodeUTF16(data, false, atEOF)
	case EncodingGB18030:
		return decodeGB18030(data, atEOF)
	case EncodingShiftJIS:
		return decodeShiftJIS(data, atEOF)
	case EncodingLatin1:
		var b strings.Builder
		b.Grow(len(data))
		for _, c := range data {
			b.WriteRune(rune(c))
		}
		return b.String(), len(data), 0
	default:
		return string(data), len(data), 0
	}
}

func decodeUTF8(data []byte, atEOF bool) (string, int, int) {
	var b strings.Builder
	invalid := 0
	i := 0
	for i < len(data) {
		if data[i] < utf8.RuneSelf {
			b.WriteByte(data[i])
			i++
			continue
		}
		if !utf8.FullRune(data[i:]) {
			if !atEOF {
				break
			}
			b.WriteRune(utf8.RuneError)
			invalid++
			i = len(data)
			continue
		}
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			invalid++
			i++
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String(), i, invalid
}

func decodeUTF16(data []byte, little bool, atEOF bool) (string, int, int) {
	var b strings.Builder
	invalid := 0
	i := 0
	readUnit := func(pos int) uint16 {
		if little {
			return uint16(data[pos]) | uint16(data[pos+1])<<8
		}
		return uint16(data[pos])<<8 | uint16(data[pos+1])
	}
	for i+1 < len(data) {
		unit := readUnit(i)
		if unit >= 0xD800 && unit <= 0xDBFF {
			if i+3 < len(data) {
				next := readUnit(i + 2)
				if next >= 0xDC00 && next <= 0xDFFF {
					b.WriteRune(utf16.DecodeRune(rune(unit), rune(next)))
					i += 4
					continue
				}
				b.WriteRune(utf8.RuneError)
				invalid++
				i += 2
				continue
			}
			if !atEOF {
				break
			}
			b.WriteRune(utf8.RuneError)
			invalid++
			i += 2
			continue
		}
		if unit >= 0xDC00 && unit <= 0xDFFF {
			b.WriteRune(utf8.RuneError)
			invalid++
			i += 2
			continue
		}
		b.WriteRune(rune(unit))
		i += 2
	}
	if i < len(data) {
		if atEOF {
			b.WriteRune(utf8.RuneError)
			invalid++
			i = len(data)
		}
	}
	return b.String(), i, invalid
}

func decodeGB18030(data []byte, atEOF bool) (string, int, int) {
	var b strings.Builder
	invalid := 0
	i := 0
	for i < len(data) {
		c := data[i]
		if c < 0x80 {
			b.WriteByte(c)
			i++
			continue
		}
		if c < 0x81 || c > 0xFE {
			b.WriteRune(utf8.RuneError)
			invalid++
			i++
			continue
		}
		if i+1 >= len(data) {
			if !atEOF {
				break
			}
			b.WriteRune(utf8.RuneError)
			invalid++
			i = len(data)
			continue
		}
		second := data[i+1]
		if second >= 0x30 && second <= 0x39 {
			if i+3 >= len(data) {
				if !atEOF {
					break
				}
				b.WriteRune(utf8.RuneError)
				invalid++
				i = len(data)
				continue
			}
			third, fourth := data[i+2], data[i+3]
			if third >= 0x81 && third <= 0xFE && fourth >= 0x30 && fourth <= 0x39 {
				if r, ok := lookupGB18030Four(c, second, third, fourth); ok {
					b.WriteRune(r)
					i += 4
					continue
				}
			}
			b.WriteRune(utf8.RuneError)
			invalid++
			i++
			continue
		}
		if r := lookupGBK(c, second); r != 0 {
			b.WriteRune(r)
			i += 2
			continue
		}
		b.WriteRune(utf8.RuneError)
		invalid++
		i++
	}
	return b.String(), i, invalid
}

func decodeShiftJIS(data []byte, atEOF bool) (string, int, int) {
	var b strings.Builder
	invalid := 0
	i := 0
	for i < len(data) {
		c := data[i]
		if c < 0x80 {
			b.WriteByte(c)
			i++
			continue
		}
		if c >= 0xA1 && c <= 0xDF {
			b.WriteRune(rune(0xFF61 + int(c-0xA1)))
			i++
			continue
		}
		if isShiftJISLead(c) {
			if i+1 >= len(data) {
				if !atEOF {
					break
				}
				b.WriteRune(utf8.RuneError)
				invalid++
				i = len(data)
				continue
			}
			if r := lookupShiftJIS(c, data[i+1]); r != 0 {
				b.WriteRune(r)
				i += 2
				continue
			}
			b.WriteRune(utf8.RuneError)
			invalid++
			i++
			continue
		}
		if cp := sjisSingle[c]; cp != 0 {
			b.WriteRune(rune(cp))
			i++
			continue
		}
		b.WriteRune(utf8.RuneError)
		invalid++
		i++
	}
	return b.String(), i, invalid
}

func isShiftJISLead(c byte) bool {
	return (c >= 0x81 && c <= 0x9F) || (c >= 0xE0 && c <= 0xFC)
}

func analyzeGB18030(data []byte) (bool, int, int) {
	multibyte := 0
	style := 0
	i := 0
	for i < len(data) {
		c := data[i]
		if c < 0x80 {
			i++
			continue
		}
		if c < 0x81 || c > 0xFE || i+1 >= len(data) {
			return false, multibyte, style
		}
		second := data[i+1]
		if second >= 0x30 && second <= 0x39 {
			if i+3 >= len(data) {
				return false, multibyte, style
			}
			third, fourth := data[i+2], data[i+3]
			if third < 0x81 || third > 0xFE || fourth < 0x30 || fourth > 0x39 {
				return false, multibyte, style
			}
			if _, ok := lookupGB18030Four(c, second, third, fourth); !ok {
				return false, multibyte, style
			}
			multibyte++
			i += 4
			continue
		}
		if lookupGBK(c, second) == 0 {
			return false, multibyte, style
		}
		multibyte++
		if c >= 0xA1 && second >= 0xA1 {
			style++
		}
		i += 2
	}
	return true, multibyte, style
}

func analyzeShiftJIS(data []byte) (bool, int, int, int) {
	multibyte := 0
	style := 0
	halfwidth := 0
	i := 0
	for i < len(data) {
		c := data[i]
		if c < 0x80 {
			i++
			continue
		}
		if c >= 0xA1 && c <= 0xDF {
			halfwidth++
			i++
			continue
		}
		if isShiftJISLead(c) {
			if i+1 >= len(data) || lookupShiftJIS(c, data[i+1]) == 0 {
				return false, multibyte, style, halfwidth
			}
			multibyte++
			style++
			i += 2
			continue
		}
		if sjisSingle[c] != 0 {
			halfwidth++
			i++
			continue
		}
		return false, multibyte, style, halfwidth
	}
	return true, multibyte, style, halfwidth
}

//go:embed text_encoding_tables.bin
var encodingTableData []byte

type gb18030Range struct {
	start uint32
	end   uint32
	cp    uint32
}

var (
	gbkTable          []uint16
	sjisTable         []uint16
	sjisSingle        [256]uint16
	gb18030RangeTable []gb18030Range
)

func init() {
	data := encodingTableData
	if len(data) < 4 || string(data[:4]) != "TBL1" {
		panic("encoding table data is missing or corrupt")
	}
	offset := 4
	readU32 := func() uint32 {
		if offset+4 > len(data) {
			panic("encoding table data is truncated")
		}
		value := binary.LittleEndian.Uint32(data[offset:])
		offset += 4
		return value
	}
	readU16 := func() uint16 {
		if offset+2 > len(data) {
			panic("encoding table data is truncated")
		}
		value := binary.LittleEndian.Uint16(data[offset:])
		offset += 2
		return value
	}

	gbkCount := int(readU32())
	gbkTable = make([]uint16, gbkCount)
	for i := range gbkTable {
		gbkTable[i] = readU16()
	}

	sjisCount := int(readU32())
	sjisTable = make([]uint16, sjisCount)
	for i := range sjisTable {
		sjisTable[i] = readU16()
	}

	for i := range sjisSingle {
		sjisSingle[i] = readU16()
	}

	rangeCount := int(readU32())
	gb18030RangeTable = make([]gb18030Range, rangeCount)
	for i := range gb18030RangeTable {
		gb18030RangeTable[i] = gb18030Range{start: readU32(), end: readU32(), cp: readU32()}
	}
}

func lookupGBK(lead, trail byte) rune {
	if lead < 0x81 || lead > 0xFE || trail < 0x40 || trail > 0xFE || trail == 0x7F {
		return 0
	}
	trailIndex := int(trail - 0x40)
	if trail > 0x7F {
		trailIndex--
	}
	index := int(lead-0x81)*190 + trailIndex
	if index < 0 || index >= len(gbkTable) {
		return 0
	}
	return rune(gbkTable[index])
}

func lookupGB18030Four(first, second, third, fourth byte) (rune, bool) {
	index := (((uint32(first)-0x81)*10+(uint32(second)-0x30))*126+(uint32(third)-0x81))*10 + (uint32(fourth) - 0x30)
	low, high := 0, len(gb18030RangeTable)
	for low < high {
		mid := (low + high) / 2
		r := gb18030RangeTable[mid]
		switch {
		case index < r.start:
			high = mid
		case index > r.end:
			low = mid + 1
		default:
			return rune(r.cp + (index - r.start)), true
		}
	}
	return 0, false
}

func lookupShiftJIS(lead, trail byte) rune {
	if !isShiftJISLead(lead) || trail < 0x40 || trail > 0xFC || trail == 0x7F {
		return 0
	}
	leadIndex := 0
	if lead <= 0x9F {
		leadIndex = int(lead - 0x81)
	} else {
		leadIndex = 31 + int(lead-0xE0)
	}
	trailIndex := int(trail - 0x40)
	if trail > 0x7F {
		trailIndex--
	}
	index := leadIndex*188 + trailIndex
	if index < 0 || index >= len(sjisTable) {
		return 0
	}
	return rune(sjisTable[index])
}
