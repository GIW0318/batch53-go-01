package task

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidProfile    = errors.New("invalid lens profile")
	ErrDuplicateProfile  = errors.New("duplicate lens profile")
	ErrProfileLimit      = errors.New("lens profile limit reached")
	ErrUnknownProfile    = errors.New("unknown lens profile")
	ErrNoProfile         = errors.New("no lens profile covers the zoom")
	ErrProfileExpired    = errors.New("lens profile calibration expired")
	ErrInvalidZoom       = errors.New("invalid zoom value")
	ErrInvalidSize       = errors.New("invalid output size")
	ErrNoOutput          = errors.New("output size is not set")
	ErrNoProfileSelected = errors.New("no lens profile selected")
	ErrInvalidCropMode   = errors.New("invalid crop mode")
	ErrInvalidCacheLimit = errors.New("invalid map cache limit")
	ErrFrameShape        = errors.New("frame does not match the calibration resolution")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Hard limits of the mapper.
const (
	MaxProfiles   = 8
	MinOutputSize = 16
	MaxOutputSize = 8192
	DefaultCache  = 4
	MaxCacheLimit = 32
)

// ProfileID identifies one calibration profile.
type ProfileID int

// LensProfile is one zoom step of a lens calibration.
type LensProfile struct {
	Lens      string
	Zoom      float64
	FocalX    float64
	FocalY    float64
	CenterX   float64
	CenterY   float64
	K1        float64
	K2        float64
	Width     int
	Height    int
	ExpiresAt time.Time
}

// Size is an output resolution.
type Size struct {
	Width  int
	Height int
}

// Point is a pixel position.
type Point struct {
	X float64
	Y float64
}

// Frame is one grayscale frame.
type Frame struct {
	Width  int
	Height int
	Pixels []float64
}

// CropMode selects how pixels outside the source picture are handled.
type CropMode int

// Supported crop modes.
const (
	CropFill  CropMode = iota // out of source pixels become black
	CropScale                 // the valid part is scaled to fill the output
)

// WarpMap is the per output pixel lookup table of one profile.
type WarpMap struct {
	Profile ProfileID
	Width   int
	Height  int
	SourceX []float64
	SourceY []float64
	Valid   []bool
}

// MapStats reports the profile and cache counters.
type MapStats struct {
	Profiles    int
	Maps        int
	Builds      int64
	CacheHits   int64
	Evictions   int
	Approximate int
}

type mapKey struct {
	profile ProfileID
	width   int
	height  int
}

type cacheEntry struct {
	key  mapKey
	warp *WarpMap
	seq  uint64
}

// DistortionMapper owns the calibration profiles and the warp map cache.
type DistortionMapper struct {
	mu sync.Mutex

	now       time.Time
	profiles  map[ProfileID]LensProfile
	nextID    ProfileID
	active    ProfileID
	hasActive bool

	output    Size
	hasOutput bool
	crop      CropMode

	cache      map[mapKey]*cacheEntry
	cacheSeq   uint64
	cacheLimit int

	builds      int64
	cacheHits   int64
	evictions   int
	approximate int
}

// NewDistortionMapper builds an empty mapper.
func NewDistortionMapper() *DistortionMapper {
	return &DistortionMapper{
		now:        time.Now(),
		profiles:   make(map[ProfileID]LensProfile),
		nextID:     1,
		crop:       CropFill,
		cache:      make(map[mapKey]*cacheEntry),
		cacheLimit: DefaultCache,
	}
}

// SetNow injects the clock used for calibration expiry.
func (d *DistortionMapper) SetNow(now time.Time) {
	d.mu.Lock()
	d.now = now
	d.mu.Unlock()
}

// AddProfile registers one lens and zoom calibration step.
func (d *DistortionMapper) AddProfile(profile LensProfile) error {
	profile, err := normalizeProfile(profile)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	for _, existing := range d.profiles {
		if existing.Lens == profile.Lens && existing.Zoom == profile.Zoom {
			return ErrDuplicateProfile
		}
	}
	if len(d.profiles) >= MaxProfiles {
		return ErrProfileLimit
	}

	id := d.nextID
	d.profiles[id] = profile
	d.nextID++
	return nil
}

// SelectProfile picks the profile that serves the requested zoom.
func (d *DistortionMapper) SelectProfile(lens string, zoom float64) (ProfileID, error) {
	lens = strings.TrimSpace(lens)
	if lens == "" {
		return 0, ErrInvalidProfile
	}
	if math.IsNaN(zoom) || math.IsInf(zoom, 0) || zoom <= 0 {
		return 0, ErrInvalidZoom
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	var bestID ProfileID
	var best LensProfile
	found := false
	for id, profile := range d.profiles {
		if profile.Lens != lens || profile.Zoom > zoom {
			continue
		}
		if !found || profile.Zoom > best.Zoom {
			bestID = id
			best = profile
			found = true
		}
	}
	if !found {
		return 0, ErrNoProfile
	}
	if d.isExpiredLocked(best) {
		return 0, ErrProfileExpired
	}

	d.active = bestID
	d.hasActive = true
	if best.Zoom != zoom {
		d.approximate++
	}
	return bestID, nil
}

// ActiveProfile reports the profile currently used for application.
func (d *DistortionMapper) ActiveProfile() (ProfileID, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.active, d.hasActive
}

// SetOutput changes the output resolution.
func (d *DistortionMapper) SetOutput(size Size) error {
	if !validSize(size) {
		return ErrInvalidSize
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.hasOutput || d.output != size {
		d.clearCacheLocked()
	}
	d.output = size
	d.hasOutput = true
	return nil
}

// SetCropMode changes the edge handling mode.
func (d *DistortionMapper) SetCropMode(mode CropMode) error {
	if mode != CropFill && mode != CropScale {
		return ErrInvalidCropMode
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if mode != d.crop {
		d.crop = mode
		d.clearCacheLocked()
	}
	return nil
}

// BuildMap returns the warp map of a profile at the configured output size.
func (d *DistortionMapper) BuildMap(profile ProfileID) (WarpMap, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.profiles[profile]; !ok {
		return WarpMap{}, ErrUnknownProfile
	}
	if !d.hasOutput {
		return WarpMap{}, ErrNoOutput
	}

	warp, err := d.loadOrBuildLocked(profile)
	if err != nil {
		return WarpMap{}, err
	}
	return cloneWarpMap(warp), nil
}

// Apply undistorts one frame with the active profile.
func (d *DistortionMapper) Apply(frame Frame) (Frame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.hasActive {
		return Frame{}, ErrNoProfileSelected
	}
	if !d.hasOutput {
		return Frame{}, ErrNoOutput
	}

	profile, ok := d.profiles[d.active]
	if !ok {
		return Frame{}, ErrUnknownProfile
	}
	if frame.Width != profile.Width || frame.Height != profile.Height || len(frame.Pixels) != profile.Width*profile.Height {
		return Frame{}, ErrFrameShape
	}

	warp, err := d.loadOrBuildLocked(d.active)
	if err != nil {
		return Frame{}, err
	}

	out := Frame{
		Width:  d.output.Width,
		Height: d.output.Height,
		Pixels: make([]float64, d.output.Width*d.output.Height),
	}
	for i := range out.Pixels {
		if !warp.Valid[i] {
			continue
		}
		out.Pixels[i] = sampleBilinear(frame.Pixels, profile.Width, profile.Height, warp.SourceX[i], warp.SourceY[i])
	}
	return out, nil
}

// UndistortPoint maps an output pixel to its source pixel.
func (d *DistortionMapper) UndistortPoint(p Point) (Point, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.hasActive {
		return Point{}, ErrNoProfileSelected
	}
	profile, ok := d.profiles[d.active]
	if !ok {
		return Point{}, ErrUnknownProfile
	}
	return distortPoint(profile, p), nil
}

// ProjectPoint maps a source pixel back to the output pixel.
func (d *DistortionMapper) ProjectPoint(p Point) (Point, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.hasActive {
		return Point{}, ErrNoProfileSelected
	}
	profile, ok := d.profiles[d.active]
	if !ok {
		return Point{}, ErrUnknownProfile
	}
	return projectPoint(profile, p), nil
}

// Invalidate drops every cached map of a profile.
func (d *DistortionMapper) Invalidate(profile ProfileID) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, ok := d.profiles[profile]; !ok {
		return ErrUnknownProfile
	}
	for key := range d.cache {
		if key.profile == profile {
			delete(d.cache, key)
		}
	}
	return nil
}

// SetCacheLimit bounds the number of cached warp maps.
func (d *DistortionMapper) SetCacheLimit(n int) error {
	if n <= 0 || n > MaxCacheLimit {
		return ErrInvalidCacheLimit
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	d.cacheLimit = n
	for len(d.cache) > d.cacheLimit {
		d.evictOldestLocked()
	}
	return nil
}

// MapStats reports the profile and cache counters.
func (d *DistortionMapper) MapStats() MapStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return MapStats{
		Profiles:    len(d.profiles),
		Maps:        len(d.cache),
		Builds:      d.builds,
		CacheHits:   d.cacheHits,
		Evictions:   d.evictions,
		Approximate: d.approximate,
	}
}

const snapshotFormat = "gsb/batch53-go-game-av2-04/lens-distortion-mapper/v1"

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Checksum string          `json:"checksum"`
	Data     json.RawMessage `json:"data"`
}

type snapshotProfile struct {
	ID      ProfileID   `json:"id"`
	Profile LensProfile `json:"profile"`
}

type snapshotCacheEntry struct {
	Profile ProfileID `json:"profile"`
	Width   int       `json:"width"`
	Height  int       `json:"height"`
	SourceX []float64 `json:"source_x"`
	SourceY []float64 `json:"source_y"`
	Valid   []bool    `json:"valid"`
}

type snapshotState struct {
	Profiles    []snapshotProfile    `json:"profiles"`
	Active      ProfileID            `json:"active"`
	HasActive   bool                 `json:"has_active"`
	Output      Size                 `json:"output"`
	HasOutput   bool                 `json:"has_output"`
	Crop        CropMode             `json:"crop"`
	CacheLimit  int                  `json:"cache_limit"`
	Cache       []snapshotCacheEntry `json:"cache"`
	Builds      int64                `json:"builds"`
	CacheHits   int64                `json:"cache_hits"`
	Evictions   int                  `json:"evictions"`
	Approximate int                  `json:"approximate"`
}

// Snapshot serialises profiles, selection, output and cached map keys.
func (d *DistortionMapper) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	state := snapshotState{
		Active:      d.active,
		HasActive:   d.hasActive,
		Output:      d.output,
		HasOutput:   d.hasOutput,
		Crop:        d.crop,
		CacheLimit:  d.cacheLimit,
		Builds:      d.builds,
		CacheHits:   d.cacheHits,
		Evictions:   d.evictions,
		Approximate: d.approximate,
	}

	ids := make([]int, 0, len(d.profiles))
	for id := range d.profiles {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	state.Profiles = make([]snapshotProfile, 0, len(ids))
	for _, rawID := range ids {
		id := ProfileID(rawID)
		state.Profiles = append(state.Profiles, snapshotProfile{ID: id, Profile: d.profiles[id]})
	}

	entries := make([]*cacheEntry, 0, len(d.cache))
	for _, entry := range d.cache {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].seq < entries[j].seq })
	state.Cache = make([]snapshotCacheEntry, 0, len(entries))
	for _, entry := range entries {
		state.Cache = append(state.Cache, snapshotCacheEntry{
			Profile: entry.key.profile,
			Width:   entry.key.width,
			Height:  entry.key.height,
			SourceX: append([]float64(nil), entry.warp.SourceX...),
			SourceY: append([]float64(nil), entry.warp.SourceY...),
			Valid:   append([]bool(nil), entry.warp.Valid...),
		})
	}

	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Checksum: hex.EncodeToString(sum[:]),
		Data:     json.RawMessage(data),
	}
	return json.Marshal(envelope)
}

// Restore replaces the mapper state from a snapshot payload.
func (d *DistortionMapper) Restore(data []byte) error {
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || len(envelope.Data) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Data)
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(envelope.Checksum)) != 1 {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.Data, &state); err != nil {
		return ErrBadSnapshot
	}

	profiles, restored, err := validateSnapshot(state)
	if err != nil {
		return ErrBadSnapshot
	}

	d.mu.Lock()
	d.profiles = profiles
	d.nextID = ProfileID(len(profiles) + 1)
	d.active = restored.active
	d.hasActive = restored.hasActive
	d.output = restored.output
	d.hasOutput = restored.hasOutput
	d.crop = restored.crop
	d.cache = restored.cache
	d.cacheSeq = uint64(len(restored.cache))
	d.cacheLimit = restored.cacheLimit
	d.builds = restored.builds
	d.cacheHits = restored.cacheHits
	d.evictions = restored.evictions
	d.approximate = restored.approximate
	d.mu.Unlock()
	return nil
}

type restoredMapper struct {
	active      ProfileID
	hasActive   bool
	output      Size
	hasOutput   bool
	crop        CropMode
	cache       map[mapKey]*cacheEntry
	cacheLimit  int
	builds      int64
	cacheHits   int64
	evictions   int
	approximate int
}

func validateSnapshot(state snapshotState) (map[ProfileID]LensProfile, *restoredMapper, error) {
	if len(state.Profiles) > MaxProfiles {
		return nil, nil, ErrBadSnapshot
	}
	if state.CacheLimit <= 0 || state.CacheLimit > MaxCacheLimit {
		return nil, nil, ErrBadSnapshot
	}
	if state.Crop != CropFill && state.Crop != CropScale {
		return nil, nil, ErrBadSnapshot
	}
	if state.HasOutput {
		if !validSize(state.Output) {
			return nil, nil, ErrBadSnapshot
		}
	} else if state.Output != (Size{}) {
		return nil, nil, ErrBadSnapshot
	}
	if state.Builds < 0 || state.CacheHits < 0 || state.Evictions < 0 || state.Approximate < 0 {
		return nil, nil, ErrBadSnapshot
	}

	profiles := make(map[ProfileID]LensProfile, len(state.Profiles))
	seen := make(map[string]bool, len(state.Profiles))
	for i, entry := range state.Profiles {
		if entry.ID != ProfileID(i+1) {
			return nil, nil, ErrBadSnapshot
		}
		profile, err := normalizeProfile(entry.Profile)
		if err != nil {
			return nil, nil, ErrBadSnapshot
		}
		key := profile.Lens + "\x00" + floatKey(profile.Zoom)
		if seen[key] {
			return nil, nil, ErrBadSnapshot
		}
		seen[key] = true
		profiles[entry.ID] = profile
	}
	if state.HasActive {
		if _, ok := profiles[state.Active]; !ok {
			return nil, nil, ErrBadSnapshot
		}
	} else if state.Active != 0 {
		return nil, nil, ErrBadSnapshot
	}
	if len(state.Cache) > state.CacheLimit {
		return nil, nil, ErrBadSnapshot
	}
	if !state.HasOutput && len(state.Cache) != 0 {
		return nil, nil, ErrBadSnapshot
	}

	cache := make(map[mapKey]*cacheEntry, len(state.Cache))
	for i, entry := range state.Cache {
		if _, ok := profiles[entry.Profile]; !ok {
			return nil, nil, ErrBadSnapshot
		}
		key := mapKey{profile: entry.Profile, width: entry.Width, height: entry.Height}
		if _, ok := cache[key]; ok {
			return nil, nil, ErrBadSnapshot
		}
		if !state.HasOutput || entry.Width != state.Output.Width || entry.Height != state.Output.Height {
			return nil, nil, ErrBadSnapshot
		}
		expected := entry.Width * entry.Height
		if entry.Width <= 0 || entry.Height <= 0 || expected <= 0 || len(entry.SourceX) != expected || len(entry.SourceY) != expected || len(entry.Valid) != expected {
			return nil, nil, ErrBadSnapshot
		}
		for n := 0; n < expected; n++ {
			if math.IsNaN(entry.SourceX[n]) || math.IsInf(entry.SourceX[n], 0) || math.IsNaN(entry.SourceY[n]) || math.IsInf(entry.SourceY[n], 0) {
				return nil, nil, ErrBadSnapshot
			}
		}
		warp := &WarpMap{
			Profile: entry.Profile,
			Width:   entry.Width,
			Height:  entry.Height,
			SourceX: append([]float64(nil), entry.SourceX...),
			SourceY: append([]float64(nil), entry.SourceY...),
			Valid:   append([]bool(nil), entry.Valid...),
		}
		cache[key] = &cacheEntry{key: key, warp: warp, seq: uint64(i + 1)}
	}

	return profiles, &restoredMapper{
		active:      state.Active,
		hasActive:   state.HasActive,
		output:      state.Output,
		hasOutput:   state.HasOutput,
		crop:        state.Crop,
		cache:       cache,
		cacheLimit:  state.CacheLimit,
		builds:      state.Builds,
		cacheHits:   state.CacheHits,
		evictions:   state.Evictions,
		approximate: state.Approximate,
	}, nil
}

func normalizeProfile(profile LensProfile) (LensProfile, error) {
	profile.Lens = strings.TrimSpace(profile.Lens)
	expiryYearOutOfRange := !profile.ExpiresAt.IsZero() && (profile.ExpiresAt.Year() < 0 || profile.ExpiresAt.Year() > 9999)
	if profile.Lens == "" ||
		!finite(profile.Zoom) || profile.Zoom <= 0 ||
		!finite(profile.FocalX) || profile.FocalX <= 0 ||
		!finite(profile.FocalY) || profile.FocalY <= 0 ||
		!finite(profile.CenterX) || !finite(profile.CenterY) ||
		!finite(profile.K1) || !finite(profile.K2) ||
		math.Abs(profile.K1) > 1 || math.Abs(profile.K2) > 1 ||
		profile.Width <= 0 || profile.Width > MaxOutputSize ||
		profile.Height <= 0 || profile.Height > MaxOutputSize ||
		profile.CenterX < 0 || profile.CenterX >= float64(profile.Width) ||
		profile.CenterY < 0 || profile.CenterY >= float64(profile.Height) ||
		expiryYearOutOfRange {
		return LensProfile{}, ErrInvalidProfile
	}
	return profile, nil
}

func validSize(size Size) bool {
	return size.Width >= MinOutputSize && size.Width <= MaxOutputSize &&
		size.Height >= MinOutputSize && size.Height <= MaxOutputSize
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func floatKey(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func (d *DistortionMapper) isExpiredLocked(profile LensProfile) bool {
	return !profile.ExpiresAt.IsZero() && !d.now.Before(profile.ExpiresAt)
}

func (d *DistortionMapper) clearCacheLocked() {
	d.cache = make(map[mapKey]*cacheEntry)
	d.cacheSeq = 0
}

func (d *DistortionMapper) loadOrBuildLocked(profileID ProfileID) (*WarpMap, error) {
	profile, ok := d.profiles[profileID]
	if !ok {
		return nil, ErrUnknownProfile
	}
	if !d.hasOutput {
		return nil, ErrNoOutput
	}

	key := mapKey{profile: profileID, width: d.output.Width, height: d.output.Height}
	if entry, ok := d.cache[key]; ok {
		d.cacheHits++
		return entry.warp, nil
	}

	warp := d.buildWarpLocked(profileID, profile, d.output, d.crop)
	d.builds++
	d.cacheSeq++
	d.cache[key] = &cacheEntry{key: key, warp: warp, seq: d.cacheSeq}
	for len(d.cache) > d.cacheLimit {
		d.evictOldestLocked()
	}
	return warp, nil
}

func (d *DistortionMapper) evictOldestLocked() {
	var oldestKey mapKey
	oldestSeq := ^uint64(0)
	found := false
	for key, entry := range d.cache {
		if !found || entry.seq < oldestSeq {
			oldestKey = key
			oldestSeq = entry.seq
			found = true
		}
	}
	if found {
		delete(d.cache, oldestKey)
		d.evictions++
	}
}

func (d *DistortionMapper) buildWarpLocked(profileID ProfileID, profile LensProfile, output Size, crop CropMode) *WarpMap {
	width, height := output.Width, output.Height
	warp := &WarpMap{
		Profile: profileID,
		Width:   width,
		Height:  height,
		SourceX: make([]float64, width*height),
		SourceY: make([]float64, width*height),
		Valid:   make([]bool, width*height),
	}

	scale := 1.0
	if crop == CropScale {
		base := math.Min(float64(profile.Width)/float64(width), float64(profile.Height)/float64(height))
		scale = largestValidScale(profile, output, base)
	}

	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			ideal := Point{X: float64(x), Y: float64(y)}
			if crop == CropScale {
				ideal.X = profile.CenterX + (float64(x)-float64(width)/2.0)*scale
				ideal.Y = profile.CenterY + (float64(y)-float64(height)/2.0)*scale
			}
			source := distortPoint(profile, ideal)
			valid := sourceInFrame(profile, source)
			if crop == CropScale && !valid {
				source = scalePointIntoFrame(profile, ideal)
				valid = true
			}
			if !finite(source.X) || !finite(source.Y) {
				source = Point{}
				valid = false
			}
			if crop == CropScale {
				source.X = clampSource(source.X, profile.Width)
				source.Y = clampSource(source.Y, profile.Height)
			}

			index := y*width + x
			warp.SourceX[index] = source.X
			warp.SourceY[index] = source.Y
			warp.Valid[index] = valid
		}
	}
	return warp
}

func largestValidScale(profile LensProfile, output Size, base float64) float64 {
	if !finite(base) || base <= 0 {
		return 0
	}
	if scaleBorderValid(profile, output, base) {
		return base
	}
	lo, hi := 0.0, base
	for i := 0; i < 64; i++ {
		mid := (lo + hi) / 2
		if scaleBorderValid(profile, output, mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo
}

func scaleBorderValid(profile LensProfile, output Size, scale float64) bool {
	width, height := output.Width, output.Height
	for x := 0; x < width; x++ {
		if !scaledPixelValid(profile, output, scale, x, 0) || !scaledPixelValid(profile, output, scale, x, height-1) {
			return false
		}
	}
	for y := 0; y < height; y++ {
		if !scaledPixelValid(profile, output, scale, 0, y) || !scaledPixelValid(profile, output, scale, width-1, y) {
			return false
		}
	}
	return true
}

func scaledPixelValid(profile LensProfile, output Size, scale float64, x, y int) bool {
	ideal := Point{
		X: profile.CenterX + (float64(x)-float64(output.Width)/2.0)*scale,
		Y: profile.CenterY + (float64(y)-float64(output.Height)/2.0)*scale,
	}
	return sourceInFrame(profile, distortPoint(profile, ideal))
}

func scalePointIntoFrame(profile LensProfile, ideal Point) Point {
	center := Point{X: profile.CenterX, Y: profile.CenterY}
	lo, hi := 0.0, 1.0
	best := distortPoint(profile, center)
	for i := 0; i < 64; i++ {
		mid := (lo + hi) / 2
		scaledIdeal := Point{
			X: center.X + (ideal.X-center.X)*mid,
			Y: center.Y + (ideal.Y-center.Y)*mid,
		}
		candidate := distortPoint(profile, scaledIdeal)
		if sourceInFrame(profile, candidate) {
			lo = mid
			best = candidate
		} else {
			hi = mid
		}
	}
	return best
}

func sourceInFrame(profile LensProfile, source Point) bool {
	return source.X >= 0 && source.X < float64(profile.Width) &&
		source.Y >= 0 && source.Y < float64(profile.Height)
}

func clampSource(v float64, limit int) float64 {
	if v < 0 {
		return 0
	}
	max := float64(limit)
	if v >= max {
		return math.Nextafter(max, 0)
	}
	return v
}

func distortPoint(profile LensProfile, p Point) Point {
	dx := (p.X - profile.CenterX) / profile.FocalX
	dy := (p.Y - profile.CenterY) / profile.FocalY
	r2 := dx*dx + dy*dy
	factor := 1 + profile.K1*r2 + profile.K2*r2*r2
	return Point{
		X: profile.CenterX + dx*factor*profile.FocalX,
		Y: profile.CenterY + dy*factor*profile.FocalY,
	}
}

func projectPoint(profile LensProfile, p Point) Point {
	dx := (p.X - profile.CenterX) / profile.FocalX
	dy := (p.Y - profile.CenterY) / profile.FocalY
	q := math.Hypot(dx, dy)
	if q == 0 {
		return Point{X: profile.CenterX, Y: profile.CenterY}
	}

	d := invertRadius(q, profile.K1, profile.K2)
	scale := d / q
	return Point{
		X: profile.CenterX + dx*scale*profile.FocalX,
		Y: profile.CenterY + dy*scale*profile.FocalY,
	}
}

func invertRadius(q, k1, k2 float64) float64 {
	if q <= 0 {
		return 0
	}
	g := func(d float64) float64 {
		d2 := d * d
		return d*(1+k1*d2+k2*d2*d2) - q
	}

	if g(q) == 0 {
		return q
	}
	if g(q) > 0 {
		lo, hi := 0.0, q
		for i := 0; i < 96; i++ {
			mid := (lo + hi) / 2
			if g(mid) > 0 {
				hi = mid
			} else {
				lo = mid
			}
		}
		return (lo + hi) / 2
	}

	hi := q
	for i := 0; i < 16; i++ {
		hi *= 1.5
		if g(hi) > 0 {
			lo := q
			for j := 0; j < 96; j++ {
				mid := (lo + hi) / 2
				if g(mid) > 0 {
					hi = mid
				} else {
					lo = mid
				}
			}
			return (lo + hi) / 2
		}
	}

	// The requested radius cannot be inverted by this calibration. Keep the
	// best-effort radius instead of letting the output depend on the previous
	// (possibly different) principal point.
	d := q
	for i := 0; i < 24; i++ {
		d2 := d * d
		f := d*(1+k1*d2+k2*d2*d2) - q
		fp := 1 + 3*k1*d2 + 5*k2*d2*d2
		if math.Abs(fp) < 1e-12 || !finite(fp) {
			break
		}
		next := d - f/fp
		if next <= 0 || !finite(next) || math.Abs(next-d) < 1e-12 {
			if next > 0 && finite(next) {
				d = next
			}
			break
		}
		d = next
	}
	return d
}

func sampleBilinear(pixels []float64, width, height int, x, y float64) float64 {
	if x < 0 {
		x = 0
	}
	lastX := float64(width - 1)
	if x > lastX {
		x = lastX
	}
	if y < 0 {
		y = 0
	}
	lastY := float64(height - 1)
	if y > lastY {
		y = lastY
	}

	x0 := int(math.Floor(x))
	y0 := int(math.Floor(y))
	x1, y1 := x0+1, y0+1
	if x1 >= width {
		x1 = width - 1
	}
	if y1 >= height {
		y1 = height - 1
	}
	tx := x - float64(x0)
	ty := y - float64(y0)

	v00 := pixels[y0*width+x0]
	v10 := pixels[y0*width+x1]
	v01 := pixels[y1*width+x0]
	v11 := pixels[y1*width+x1]
	return v00*(1-tx)*(1-ty) + v10*tx*(1-ty) + v01*(1-tx)*ty + v11*tx*ty
}

func cloneWarpMap(warp *WarpMap) WarpMap {
	return WarpMap{
		Profile: warp.Profile,
		Width:   warp.Width,
		Height:  warp.Height,
		SourceX: append([]float64(nil), warp.SourceX...),
		SourceY: append([]float64(nil), warp.SourceY...),
		Valid:   append([]bool(nil), warp.Valid...),
	}
}
