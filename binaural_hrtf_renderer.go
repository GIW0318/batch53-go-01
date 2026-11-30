package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidFilterSet  = errors.New("invalid hrtf filter set")
	ErrNoFilterSet       = errors.New("hrtf filter set not loaded")
	ErrFilterSetMismatch = errors.New("hrtf filter set does not match loaded set")
	ErrInvalidSource     = errors.New("invalid audio source")
	ErrDuplicateSource   = errors.New("duplicate audio source")
	ErrUnknownSource     = errors.New("unknown audio source")
	ErrSourceLimit       = errors.New("audio source limit reached")
	ErrInvalidListener   = errors.New("invalid listener pose")
	ErrInvalidDelta      = errors.New("invalid head tracking delta")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Defaults applied when HRTFConfig leaves a field unset.
const (
	DefaultMaxConvolutions    = 16
	DefaultMaxTaps            = 128
	DefaultMaxInterpolations  = 32
	DefaultCrossfadeFrames    = 8
	DefaultMaxSources         = 64
	DefaultMaxAngularVelocity = 720.0
	MinSampleRate             = 8000
	MaxSampleRate             = 192000

	snapshotVersion = 1
)

// HRTFConfig carries the per renderer limits.
type HRTFConfig struct {
	MaxConvolutions    int
	MaxTaps            int
	MaxInterpolations  int
	CrossfadeFrames    int
	MaxSources         int
	MaxAngularVelocity float64
}

// FilterSet describes one loaded head related filter bank.
type FilterSet struct {
	Name       string
	SampleRate int
	Azimuths   []float64
	Taps       int
}

// Source is one positional audio source.
type Source struct {
	ID        string
	Azimuth   float64
	Elevation float64
	Distance  float64
	Priority  int
	Gain      float64
}

// Listener is the current head pose in degrees.
type Listener struct {
	Yaw   float64
	Pitch float64
	Roll  float64
}

// RenderedSource is one source placed in the current render frame.
type RenderedSource struct {
	ID        string
	Azimuth   float64
	Elevation float64
	Gain      float64
	Priority  int
	Distance  float64
	Virtual   bool
}

// RenderFrame is the outcome of one render pass.
type RenderFrame struct {
	Frame       int
	FilterSet   string
	Sources     []RenderedSource
	Active      int
	Virtualized int
	Crossfade   float64
}

// RenderBudget reports the limits and current consumption of one render pass.
type RenderBudget struct {
	Convolutions      int
	MaxConvolutions   int
	Taps              int
	MaxTaps           int
	Interpolations    int
	MaxInterpolations int
	CrossfadeFrames   int
}

// SourceState reports one source together with its current placement.
type SourceState struct {
	Source          Source
	RelativeAzimuth float64
	Virtual         bool
}

type sourceEntry struct {
	source  Source
	virtual bool
}

// BinauralHrtfRenderer renders positional sources through a head related filter bank.
type BinauralHrtfRenderer struct {
	mu sync.RWMutex

	cfg HRTFConfig

	loaded         bool
	filterSet      FilterSet
	outgoing       FilterSet
	pending        FilterSet
	hasOutgoing    bool
	hasPending     bool
	crossfade      float64
	frame          int
	listener       Listener
	trackingLost   bool
	sources        map[string]*sourceEntry
	convolutions   int
	interpolations int
}

type snapshotSource struct {
	Source  Source `json:"source"`
	Virtual bool   `json:"virtual"`
}

type snapshotState struct {
	Config         HRTFConfig       `json:"config"`
	Loaded         bool             `json:"loaded"`
	FilterSet      *FilterSet       `json:"filter_set,omitempty"`
	Outgoing       *FilterSet       `json:"outgoing,omitempty"`
	Pending        *FilterSet       `json:"pending,omitempty"`
	Crossfade      float64          `json:"crossfade"`
	Frame          int              `json:"frame"`
	Listener       Listener         `json:"listener"`
	TrackingLost   bool             `json:"tracking_lost"`
	Sources        []snapshotSource `json:"sources"`
	Convolutions   int              `json:"convolutions"`
	Interpolations int              `json:"interpolations"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

// NewBinauralHrtfRenderer creates a renderer with the supplied limits.
func NewBinauralHrtfRenderer(cfg HRTFConfig) *BinauralHrtfRenderer {
	cfg = normalizeConfig(cfg)
	return &BinauralHrtfRenderer{
		cfg:     cfg,
		sources: make(map[string]*sourceEntry),
	}
}

// LoadFilterSet loads a filter bank, crossfading from the previous one.
func (r *BinauralHrtfRenderer) LoadFilterSet(fs FilterSet) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	validated, err := validateFilterSet(fs, r.cfg)
	if err != nil {
		return err
	}

	if !r.loaded {
		r.loaded = true
		r.filterSet = validated
		r.clearTransition()
		r.crossfade = 0
		r.convolutions = 0
		r.interpolations = 0
		return nil
	}

	if r.hasPending && filterSetsEqual(validated, r.pending) {
		return nil
	}
	if !r.hasPending && filterSetsEqual(validated, r.filterSet) {
		return nil
	}
	if filterSetsEqual(validated, r.filterSet) {
		r.clearTransition()
		r.crossfade = 1
		return nil
	}

	r.outgoing = r.filterSet
	r.hasOutgoing = true
	r.pending = validated
	r.hasPending = true
	r.crossfade = 0
	return nil
}

// AddSource registers one positional audio source.
func (r *BinauralHrtfRenderer) AddSource(s Source) error {
	if !validSource(s) {
		return ErrInvalidSource
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.sources == nil {
		r.sources = make(map[string]*sourceEntry)
	}
	if _, exists := r.sources[s.ID]; exists {
		return ErrDuplicateSource
	}
	if len(r.sources) >= r.cfg.MaxSources {
		return ErrSourceLimit
	}
	r.sources[s.ID] = &sourceEntry{source: s}
	return nil
}

// MoveSource updates the position of one source.
func (r *BinauralHrtfRenderer) MoveSource(id string, az, el, dist float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, exists := r.sources[id]
	if !exists {
		return ErrUnknownSource
	}
	if !validPosition(az, el, dist) {
		return ErrInvalidSource
	}
	entry.source.Azimuth = az
	entry.source.Elevation = el
	entry.source.Distance = dist
	return nil
}

// SetListener replaces the listener pose.
func (r *BinauralHrtfRenderer) SetListener(l Listener) error {
	if !validListener(l) {
		return ErrInvalidListener
	}
	r.mu.Lock()
	r.listener = l
	r.mu.Unlock()
	return nil
}

// TrackHead applies one head tracking sample and returns the resulting pose.
func (r *BinauralHrtfRenderer) TrackHead(yaw, pitch, dtMs float64) (Listener, error) {
	if !finite(dtMs) || dtMs <= 0 {
		return Listener{}, ErrInvalidDelta
	}
	if !finite(yaw) || !finite(pitch) ||
		yaw < -180 || yaw > 180 || pitch < -90 || pitch > 90 {
		return Listener{}, ErrInvalidListener
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.trackingLost {
		return r.listener, nil
	}

	maxStep := r.cfg.MaxAngularVelocity * dtMs / 1000.0
	if math.IsNaN(maxStep) || math.IsInf(maxStep, -1) || maxStep <= 0 {
		return r.listener, nil
	}

	yawDelta := wrapSigned(yaw - r.listener.Yaw)
	pitchDelta := pitch - r.listener.Pitch
	if distance := math.Hypot(yawDelta, pitchDelta); distance > maxStep {
		scale := maxStep / distance
		yawDelta *= scale
		pitchDelta *= scale
	}

	r.listener.Yaw = wrapSigned(r.listener.Yaw + yawDelta)
	r.listener.Pitch = r.listener.Pitch + pitchDelta
	if r.listener.Pitch < -90 {
		r.listener.Pitch = -90
	} else if r.listener.Pitch > 90 {
		r.listener.Pitch = 90
	}
	return r.listener, nil
}

// SetTrackingLost marks the head tracker as degraded.
func (r *BinauralHrtfRenderer) SetTrackingLost(lost bool) error {
	r.mu.Lock()
	r.trackingLost = lost
	r.mu.Unlock()
	return nil
}

// Render produces one binaural render frame.
func (r *BinauralHrtfRenderer) Render() (RenderFrame, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.loaded {
		return RenderFrame{}, ErrNoFilterSet
	}

	r.frame++
	if r.hasPending {
		r.crossfade += 1.0 / float64(r.cfg.CrossfadeFrames)
		if r.crossfade >= 1.0 {
			r.crossfade = 1.0
		}
	}

	entries := make([]*sourceEntry, 0, len(r.sources))
	for _, entry := range r.sources {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].source.Priority != entries[j].source.Priority {
			return entries[i].source.Priority > entries[j].source.Priority
		}
		if entries[i].source.Distance != entries[j].source.Distance {
			return entries[i].source.Distance < entries[j].source.Distance
		}
		return entries[i].source.ID < entries[j].source.ID
	})

	active := len(entries)
	if active > r.cfg.MaxConvolutions {
		active = r.cfg.MaxConvolutions
	}

	frame := RenderFrame{
		Frame:       r.frame,
		FilterSet:   r.filterSet.Name,
		Sources:     make([]RenderedSource, 0, len(entries)),
		Active:      active,
		Virtualized: len(entries) - active,
		Crossfade:   r.crossfade,
	}
	for i, entry := range entries {
		virtual := i >= active
		entry.virtual = virtual
		frame.Sources = append(frame.Sources, RenderedSource{
			ID:        entry.source.ID,
			Azimuth:   wrapSigned(entry.source.Azimuth - r.listener.Yaw),
			Elevation: wrapSigned(entry.source.Elevation - r.listener.Pitch),
			Gain:      entry.source.Gain,
			Priority:  entry.source.Priority,
			Distance:  entry.source.Distance,
			Virtual:   virtual,
		})
	}

	r.convolutions = active
	r.interpolations = 0
	if r.hasPending {
		r.interpolations = active
		if r.interpolations > r.cfg.MaxInterpolations {
			r.interpolations = r.cfg.MaxInterpolations
		}
	}

	if r.hasPending && r.crossfade >= 1.0 {
		r.filterSet = r.pending
		frame.FilterSet = r.filterSet.Name
		r.clearTransition()
		r.crossfade = 1.0
	}

	return frame, nil
}

// Crossfade reports the progress of the active filter set crossfade.
func (r *BinauralHrtfRenderer) Crossfade() (float64, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.loaded {
		return 0, ErrNoFilterSet
	}
	return r.crossfade, nil
}

// Budget reports the per frame limits and current consumption.
func (r *BinauralHrtfRenderer) Budget() (RenderBudget, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	taps := 0
	if r.loaded {
		taps = r.filterSet.Taps
	}
	return RenderBudget{
		Convolutions:      r.convolutions,
		MaxConvolutions:   r.cfg.MaxConvolutions,
		Taps:              taps,
		MaxTaps:           r.cfg.MaxTaps,
		Interpolations:    r.interpolations,
		MaxInterpolations: r.cfg.MaxInterpolations,
		CrossfadeFrames:   r.cfg.CrossfadeFrames,
	}, nil
}

// Query reports one source together with its current placement.
func (r *BinauralHrtfRenderer) Query(id string) (SourceState, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, exists := r.sources[id]
	if !exists {
		return SourceState{}, ErrUnknownSource
	}
	return SourceState{
		Source:          entry.source,
		RelativeAzimuth: wrapSigned(entry.source.Azimuth - r.listener.Yaw),
		Virtual:         entry.virtual,
	}, nil
}

// Snapshot serializes the renderer state.
func (r *BinauralHrtfRenderer) Snapshot() ([]byte, error) {
	r.mu.RLock()
	state := snapshotState{
		Config:         r.cfg,
		Loaded:         r.loaded,
		Crossfade:      r.crossfade,
		Frame:          r.frame,
		Listener:       r.listener,
		TrackingLost:   r.trackingLost,
		Convolutions:   r.convolutions,
		Interpolations: r.interpolations,
		Sources:        make([]snapshotSource, 0, len(r.sources)),
	}
	if r.loaded {
		fs := cloneFilterSet(r.filterSet)
		state.FilterSet = &fs
	}
	if r.hasOutgoing {
		fs := cloneFilterSet(r.outgoing)
		state.Outgoing = &fs
	}
	if r.hasPending {
		fs := cloneFilterSet(r.pending)
		state.Pending = &fs
	}

	ids := make([]string, 0, len(r.sources))
	for id := range r.sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		entry := r.sources[id]
		state.Sources = append(state.Sources, snapshotSource{
			Source:  entry.source,
			Virtual: entry.virtual,
		})
	}
	r.mu.RUnlock()

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  json.RawMessage(payload),
	}
	return json.Marshal(envelope)
}

// Restore replaces the renderer state from a snapshot payload.
func (r *BinauralHrtfRenderer) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	state, err := decodeSnapshotPayload(envelope.Payload)
	if err != nil {
		return ErrBadSnapshot
	}
	if !finite(state.Crossfade) || state.Crossfade < 0 || state.Crossfade > 1 || state.Frame < 0 {
		return ErrBadSnapshot
	}
	cfg, ok := validSnapshotConfig(state.Config)
	if !ok {
		return ErrBadSnapshot
	}
	if !validListener(state.Listener) {
		return ErrBadSnapshot
	}

	if state.Loaded {
		if state.FilterSet == nil {
			return ErrBadSnapshot
		}
		fs, err := validateFilterSet(*state.FilterSet, cfg)
		if err != nil {
			return ErrBadSnapshot
		}
		state.FilterSet = &fs
	} else {
		if state.FilterSet != nil || state.Outgoing != nil || state.Pending != nil {
			return ErrBadSnapshot
		}
	}

	if state.Pending != nil {
		if !state.Loaded || state.Outgoing == nil || state.Crossfade >= 1 {
			return ErrBadSnapshot
		}
		fs, err := validateFilterSet(*state.Pending, cfg)
		if err != nil {
			return ErrBadSnapshot
		}
		state.Pending = &fs
	} else if state.Outgoing != nil {
		return ErrBadSnapshot
	}
	if state.Outgoing != nil {
		fs, err := validateFilterSet(*state.Outgoing, cfg)
		if err != nil {
			return ErrBadSnapshot
		}
		state.Outgoing = &fs
	}

	if len(state.Sources) > cfg.MaxSources ||
		state.Convolutions < 0 || state.Convolutions > cfg.MaxConvolutions ||
		state.Interpolations < 0 || state.Interpolations > cfg.MaxInterpolations {
		return ErrBadSnapshot
	}
	sources := make(map[string]*sourceEntry, len(state.Sources))
	for _, saved := range state.Sources {
		if !validSource(saved.Source) {
			return ErrBadSnapshot
		}
		if _, exists := sources[saved.Source.ID]; exists {
			return ErrBadSnapshot
		}
		sources[saved.Source.ID] = &sourceEntry{
			source:  saved.Source,
			virtual: saved.Virtual,
		}
	}

	restored := &BinauralHrtfRenderer{
		cfg:            cfg,
		loaded:         state.Loaded,
		crossfade:      state.Crossfade,
		frame:          state.Frame,
		listener:       state.Listener,
		trackingLost:   state.TrackingLost,
		sources:        sources,
		convolutions:   state.Convolutions,
		interpolations: state.Interpolations,
	}
	if state.FilterSet != nil {
		restored.filterSet = cloneFilterSet(*state.FilterSet)
	}
	if state.Outgoing != nil {
		restored.outgoing = cloneFilterSet(*state.Outgoing)
		restored.hasOutgoing = true
	}
	if state.Pending != nil {
		restored.pending = cloneFilterSet(*state.Pending)
		restored.hasPending = true
	}

	r.mu.Lock()
	r.cfg = restored.cfg
	r.loaded = restored.loaded
	r.filterSet = restored.filterSet
	r.outgoing = restored.outgoing
	r.pending = restored.pending
	r.hasOutgoing = restored.hasOutgoing
	r.hasPending = restored.hasPending
	r.crossfade = restored.crossfade
	r.frame = restored.frame
	r.listener = restored.listener
	r.trackingLost = restored.trackingLost
	r.sources = restored.sources
	r.convolutions = restored.convolutions
	r.interpolations = restored.interpolations
	r.mu.Unlock()
	return nil
}

func (r *BinauralHrtfRenderer) clearTransition() {
	r.hasOutgoing = false
	r.hasPending = false
	r.outgoing = FilterSet{}
	r.pending = FilterSet{}
}

func normalizeConfig(cfg HRTFConfig) HRTFConfig {
	if cfg.MaxConvolutions <= 0 {
		cfg.MaxConvolutions = DefaultMaxConvolutions
	}
	if cfg.MaxTaps <= 0 {
		cfg.MaxTaps = DefaultMaxTaps
	}
	if cfg.MaxInterpolations <= 0 {
		cfg.MaxInterpolations = DefaultMaxInterpolations
	}
	if cfg.CrossfadeFrames <= 0 {
		cfg.CrossfadeFrames = DefaultCrossfadeFrames
	}
	if cfg.MaxSources <= 0 {
		cfg.MaxSources = DefaultMaxSources
	}
	if !finite(cfg.MaxAngularVelocity) || cfg.MaxAngularVelocity <= 0 {
		cfg.MaxAngularVelocity = DefaultMaxAngularVelocity
	}
	return cfg
}

func validSnapshotConfig(cfg HRTFConfig) (HRTFConfig, bool) {
	if cfg.MaxConvolutions <= 0 || cfg.MaxTaps <= 0 || cfg.MaxInterpolations <= 0 ||
		cfg.CrossfadeFrames <= 0 || cfg.MaxSources <= 0 ||
		!finite(cfg.MaxAngularVelocity) || cfg.MaxAngularVelocity <= 0 {
		return HRTFConfig{}, false
	}
	return cfg, true
}

func validateFilterSet(fs FilterSet, cfg HRTFConfig) (FilterSet, error) {
	if strings.TrimSpace(fs.Name) == "" || fs.SampleRate < MinSampleRate || fs.SampleRate > MaxSampleRate ||
		fs.Taps < 1 || fs.Taps > cfg.MaxTaps || len(fs.Azimuths) == 0 {
		return FilterSet{}, ErrInvalidFilterSet
	}
	azimuths := make([]float64, len(fs.Azimuths))
	for i, az := range fs.Azimuths {
		if !finite(az) || az < -180 || az > 180 {
			return FilterSet{}, ErrInvalidFilterSet
		}
		azimuths[i] = az
	}
	fs.Azimuths = azimuths
	return fs, nil
}

func cloneFilterSet(fs FilterSet) FilterSet {
	fs.Azimuths = append([]float64(nil), fs.Azimuths...)
	return fs
}

func filterSetsEqual(a, b FilterSet) bool {
	return a.Name == b.Name && a.SampleRate == b.SampleRate && a.Taps == b.Taps &&
		slices.Equal(a.Azimuths, b.Azimuths)
}

func validSource(s Source) bool {
	return strings.TrimSpace(s.ID) != "" && validPosition(s.Azimuth, s.Elevation, s.Distance) &&
		finite(s.Gain) && s.Gain >= 0 && s.Gain <= 1
}

func validPosition(az, el, dist float64) bool {
	return finite(az) && az >= -180 && az <= 180 &&
		finite(el) && el >= -90 && el <= 90 &&
		finite(dist) && dist > 0
}

func validListener(l Listener) bool {
	return finite(l.Yaw) && l.Yaw >= -180 && l.Yaw <= 180 &&
		finite(l.Pitch) && l.Pitch >= -90 && l.Pitch <= 90 &&
		finite(l.Roll) && l.Roll >= -180 && l.Roll <= 180
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func wrapSigned(v float64) float64 {
	v = math.Mod(v, 360)
	if v > 180 {
		v -= 360
	} else if v < -180 {
		v += 360
	}
	if v == 0 {
		return 0
	}
	return v
}

func decodeSnapshotPayload(payload []byte) (snapshotState, error) {
	var state snapshotState
	if err := decodeStrict(payload, &state); err != nil {
		return snapshotState{}, ErrBadSnapshot
	}
	return state, nil
}

func decodeStrict(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("trailing snapshot data")
	}
	return nil
}
