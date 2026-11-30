package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sync"
)

var (
	ErrInvalidConfig = errors.New("invalid voice activity configuration")
	ErrNotConfigured = errors.New("segmenter is not configured")
	ErrConfigLocked  = errors.New("configuration is locked after frames were pushed")
	ErrFrameMismatch = errors.New("frame format does not match the configured format")
	ErrFrameGap      = errors.New("frame start sample does not continue the stream")
	ErrBufferFull    = errors.New("frame buffer limit reached")
	ErrSegmentLimit  = errors.New("segment limit reached")
	ErrStreamClosed  = errors.New("stream is closed")
	ErrBadSnapshot   = errors.New("malformed snapshot payload")
)

// Hard limits accepted by Configure.
const (
	MinSampleRate        = 8000
	MaxSampleRate        = 192000
	MinFrameSamples      = 80
	MaxFrameSamples      = 4096
	MaxChannels          = 8
	MaxHangoverFrames    = 100
	MaxBufferedFramesCap = 65536
	MaxSegmentsCap       = 1024
	DefaultNoiseFloorDB  = -60.0
)

const (
	minLevelDB       = -120.0
	noiseUpdateAlpha = 0.05
	snapshotVersion  = 1
)

var snapshotMagic = []byte{'G', 'S', 'B', 'V', 'A', 'D', '0', '1'}

// VadConfig carries the framing and detection settings of a stream.
type VadConfig struct {
	SampleRate        int
	FrameSamples      int
	Channels          int
	EnterDB           float64
	ExitDB            float64
	HangoverFrames    int
	MinSpeechFrames   int
	MaxSegmentFrames  int
	MaxBufferedFrames int
	MaxSegments       int
}

// DefaultVadConfig returns a usable baseline for 16 kHz mono analysis.
func DefaultVadConfig() VadConfig {
	return VadConfig{
		SampleRate:        16000,
		FrameSamples:      320,
		Channels:          1,
		EnterDB:           -30,
		ExitDB:            -40,
		HangoverFrames:    3,
		MinSpeechFrames:   3,
		MaxSegmentFrames:  100,
		MaxBufferedFrames: 200,
		MaxSegments:       64,
	}
}

// AudioFrame is one fixed size block of interleaved samples.
type AudioFrame struct {
	SampleRate  int
	Channels    int
	StartSample int64
	Samples     []float64
}

// Segment is one detected speech span expressed in sample positions.
type Segment struct {
	ID           int
	StartSample  int64
	EndSample    int64
	SpeechFrames int
}

// VadStats reports the counters of the current stream.
type VadStats struct {
	Frames       int64
	SpeechFrames int64
	Segments     int
	Ready        int
	Buffered     int
	NoiseFloorDB float64
}

type openSegment struct {
	startSample  int64
	lastVoiceEnd int64
	speechFrames int
	frames       int
}

// VoiceActivitySegmenter turns a stream of fixed size frames into speech spans.
type VoiceActivitySegmenter struct {
	mu sync.Mutex

	cfg        VadConfig
	configured bool

	frames       int64
	speechFrames int64
	history      []Segment
	ready        []Segment
	nextID       int
	nextSample   int64
	buffered     int
	closed       bool
	noiseFloorDB float64
	limitBlocked bool

	inSpeech        bool
	trailingSilence int
	open            *openSegment
}

// NewVoiceActivitySegmenter builds a segmenter. A valid non-zero configuration
// is applied immediately; an unusable value leaves the stream unconfigured.
func NewVoiceActivitySegmenter(cfg VadConfig) *VoiceActivitySegmenter {
	s := &VoiceActivitySegmenter{
		nextID:       1,
		noiseFloorDB: DefaultNoiseFloorDB,
	}
	if validateVadConfig(cfg) == nil {
		s.cfg = cfg
		s.configured = true
	}
	return s
}

// Configure validates and applies the stream settings.
func (s *VoiceActivitySegmenter) Configure(cfg VadConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.frames > 0 {
		return ErrConfigLocked
	}
	if err := validateVadConfig(cfg); err != nil {
		return err
	}

	s.cfg = cfg
	s.configured = true
	s.clearStreamLocked()
	return nil
}

// Push consumes one frame of the stream.
func (s *VoiceActivitySegmenter) Push(frame AudioFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.configured {
		return ErrNotConfigured
	}
	if s.closed {
		return ErrStreamClosed
	}

	expectedSamples := s.cfg.FrameSamples * s.cfg.Channels
	if frame.SampleRate != s.cfg.SampleRate ||
		frame.Channels != s.cfg.Channels ||
		len(frame.Samples) != expectedSamples {
		return ErrFrameMismatch
	}
	if s.limitBlocked {
		return ErrSegmentLimit
	}
	if s.buffered >= s.cfg.MaxBufferedFrames {
		return ErrBufferFull
	}

	frameEnd := frame.StartSample + int64(s.cfg.FrameSamples)
	if frameEnd < frame.StartSample || frame.StartSample != s.nextSample {
		return ErrFrameGap
	}

	level := frameLevelDB(frame.Samples)
	voice := level >= s.cfg.EnterDB
	if s.inSpeech {
		voice = level >= s.cfg.ExitDB
	}
	// At the retained-segment cap, trailing silence can still drain without
	// creating a segment. The first frame that could form or continue a span
	// latches the back-pressure error instead of silently dropping that span.
	if len(s.history) >= s.cfg.MaxSegments && (s.inSpeech || voice) {
		s.limitBlocked = true
		return ErrSegmentLimit
	}

	// From this point every mutation belongs to an accepted frame.
	s.frames++
	s.nextSample = frameEnd
	s.buffered++
	if voice {
		s.speechFrames++
	} else {
		s.updateNoiseFloorLocked(level)
	}

	if !s.inSpeech {
		if !voice {
			return nil
		}
		s.inSpeech = true
		s.trailingSilence = 0
		s.open = &openSegment{
			startSample:  frame.StartSample,
			lastVoiceEnd: frameEnd,
			speechFrames: 1,
			frames:       1,
		}
		s.finishIfAtLimitLocked(voice)
		return nil
	}

	if s.open == nil {
		if voice {
			s.trailingSilence = 0
			s.open = &openSegment{
				startSample:  frame.StartSample,
				lastVoiceEnd: frameEnd,
				speechFrames: 1,
				frames:       1,
			}
			s.finishIfAtLimitLocked(true)
			return nil
		}

		s.trailingSilence++
		if s.trailingSilence >= s.cfg.HangoverFrames {
			s.inSpeech = false
			s.trailingSilence = 0
		}
		return nil
	}

	s.open.frames++
	if voice {
		s.open.speechFrames++
		s.open.lastVoiceEnd = frameEnd
		s.trailingSilence = 0
	} else {
		s.trailingSilence++
	}

	if s.open.frames >= s.cfg.MaxSegmentFrames {
		s.finishOpenLocked()
		if !voice && s.inSpeech && s.trailingSilence >= s.cfg.HangoverFrames {
			s.inSpeech = false
			s.trailingSilence = 0
		}
		return nil
	}

	if !voice && s.trailingSilence >= s.cfg.HangoverFrames {
		s.finishOpenLocked()
		s.inSpeech = false
		s.trailingSilence = 0
	}
	return nil
}

// Pull drains the segments that are complete.
func (s *VoiceActivitySegmenter) Pull() ([]Segment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.configured {
		return nil, ErrNotConfigured
	}

	out := cloneSegments(s.ready)
	s.ready = nil
	if len(out) > 0 {
		// A successful drain releases the frames accumulated since the previous
		// successful drain.
		s.buffered = 0
	}
	return out, nil
}

// Flush closes the stream and emits the unfinished segment.
func (s *VoiceActivitySegmenter) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.configured {
		return ErrNotConfigured
	}
	if s.closed {
		return nil
	}
	if s.open != nil {
		s.finishOpenLocked()
	}
	s.open = nil
	s.inSpeech = false
	s.trailingSilence = 0
	s.closed = true
	return nil
}

// Segments returns every segment kept for the stream so far.
func (s *VoiceActivitySegmenter) Segments() ([]Segment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.configured {
		return nil, ErrNotConfigured
	}
	return cloneSegments(s.history), nil
}

// Reset clears the stream state while keeping the configuration.
func (s *VoiceActivitySegmenter) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.clearStreamLocked()
	return nil
}

// NoiseFloorDB returns the current noise floor estimate.
func (s *VoiceActivitySegmenter) NoiseFloorDB() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.noiseFloorDB
}

// Stats reports the stream counters.
func (s *VoiceActivitySegmenter) Stats() VadStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return VadStats{
		Frames:       s.frames,
		SpeechFrames: s.speechFrames,
		Segments:     len(s.history),
		Ready:        len(s.ready),
		Buffered:     s.buffered,
		NoiseFloorDB: s.noiseFloorDB,
	}
}

type snapshotDoc struct {
	Version       int           `json:"version"`
	Config        VadConfig     `json:"config"`
	NoiseFloorDB  float64       `json:"noise_floor_db"`
	Frames        int64         `json:"frames"`
	SpeechFrames  int64         `json:"speech_frames"`
	NextSegmentID int           `json:"next_segment_id"`
	NextSample    int64         `json:"next_sample"`
	Buffered      int           `json:"buffered"`
	Closed        bool          `json:"closed"`
	LimitBlocked  bool          `json:"limit_blocked"`
	History       []Segment     `json:"history"`
	Ready         []Segment     `json:"ready"`
	InSpeech      bool          `json:"in_speech"`
	Trailing      int           `json:"trailing_silence"`
	Open          *snapshotOpen `json:"open,omitempty"`
}

type snapshotOpen struct {
	StartSample  int64 `json:"start_sample"`
	LastVoiceEnd int64 `json:"last_voice_end"`
	SpeechFrames int   `json:"speech_frames"`
	Frames       int   `json:"frames"`
}

// Snapshot serialises the configuration, the noise floor and the open segment.
func (s *VoiceActivitySegmenter) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.configured {
		return nil, ErrNotConfigured
	}

	doc := snapshotDoc{
		Version:       snapshotVersion,
		Config:        s.cfg,
		NoiseFloorDB:  s.noiseFloorDB,
		Frames:        s.frames,
		SpeechFrames:  s.speechFrames,
		NextSegmentID: s.nextID,
		NextSample:    s.nextSample,
		Buffered:      s.buffered,
		Closed:        s.closed,
		LimitBlocked:  s.limitBlocked,
		History:       cloneSegments(s.history),
		Ready:         cloneSegments(s.ready),
		InSpeech:      s.inSpeech,
		Trailing:      s.trailingSilence,
	}
	if s.open != nil {
		doc.Open = &snapshotOpen{
			StartSample:  s.open.startSample,
			LastVoiceEnd: s.open.lastVoiceEnd,
			SpeechFrames: s.open.speechFrames,
			Frames:       s.open.frames,
		}
	}

	payload, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	out := make([]byte, 0, len(snapshotMagic)+len(sum)+len(payload))
	out = append(out, snapshotMagic...)
	out = append(out, sum[:]...)
	out = append(out, payload...)
	return out, nil
}

// Restore replaces the stream state from a snapshot payload.
func (s *VoiceActivitySegmenter) Restore(data []byte) error {
	doc, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.cfg = doc.Config
	s.configured = true
	s.noiseFloorDB = doc.NoiseFloorDB
	s.frames = doc.Frames
	s.speechFrames = doc.SpeechFrames
	s.nextID = doc.NextSegmentID
	s.nextSample = doc.NextSample
	s.buffered = doc.Buffered
	s.closed = doc.Closed
	s.limitBlocked = doc.LimitBlocked
	s.history = cloneSegments(doc.History)
	s.ready = cloneSegments(doc.Ready)
	s.inSpeech = doc.InSpeech
	s.trailingSilence = doc.Trailing
	s.open = nil
	if doc.Open != nil {
		s.open = &openSegment{
			startSample:  doc.Open.StartSample,
			lastVoiceEnd: doc.Open.LastVoiceEnd,
			speechFrames: doc.Open.SpeechFrames,
			frames:       doc.Open.Frames,
		}
	}
	return nil
}

func validateVadConfig(cfg VadConfig) error {
	if cfg.SampleRate < MinSampleRate || cfg.SampleRate > MaxSampleRate ||
		cfg.FrameSamples < MinFrameSamples || cfg.FrameSamples > MaxFrameSamples ||
		cfg.Channels < 1 || cfg.Channels > MaxChannels ||
		!finite(cfg.EnterDB) || !finite(cfg.ExitDB) || cfg.EnterDB <= cfg.ExitDB ||
		cfg.HangoverFrames < 0 || cfg.HangoverFrames > MaxHangoverFrames ||
		cfg.MinSpeechFrames < 1 ||
		cfg.MaxSegmentFrames < 1 || cfg.MaxSegmentFrames > MaxBufferedFramesCap ||
		cfg.MinSpeechFrames > cfg.MaxSegmentFrames ||
		cfg.MaxBufferedFrames < cfg.MaxSegmentFrames ||
		cfg.MaxBufferedFrames > MaxBufferedFramesCap ||
		cfg.MaxSegments < 1 || cfg.MaxSegments > MaxSegmentsCap {
		return ErrInvalidConfig
	}
	return nil
}

func (s *VoiceActivitySegmenter) clearStreamLocked() {
	s.frames = 0
	s.speechFrames = 0
	s.history = nil
	s.ready = nil
	s.nextID = 1
	s.nextSample = 0
	s.buffered = 0
	s.closed = false
	s.noiseFloorDB = DefaultNoiseFloorDB
	s.inSpeech = false
	s.limitBlocked = false
	s.trailingSilence = 0
	s.open = nil
}

func (s *VoiceActivitySegmenter) finishIfAtLimitLocked(voice bool) {
	if s.open != nil && s.open.frames >= s.cfg.MaxSegmentFrames {
		s.finishOpenLocked()
		if !voice && s.trailingSilence >= s.cfg.HangoverFrames {
			s.inSpeech = false
			s.trailingSilence = 0
		}
	}
}

func (s *VoiceActivitySegmenter) finishOpenLocked() {
	o := s.open
	s.open = nil
	if o == nil || o.speechFrames < s.cfg.MinSpeechFrames {
		return
	}
	if len(s.history) >= s.cfg.MaxSegments {
		return
	}

	seg := Segment{
		ID:           s.nextID,
		StartSample:  o.startSample,
		EndSample:    o.lastVoiceEnd,
		SpeechFrames: o.speechFrames,
	}
	s.nextID++
	s.history = append(s.history, seg)
	s.ready = append(s.ready, seg)
}

func (s *VoiceActivitySegmenter) updateNoiseFloorLocked(level float64) {
	if !finite(level) {
		return
	}
	next := s.noiseFloorDB + noiseUpdateAlpha*(level-s.noiseFloorDB)
	if next < minLevelDB {
		next = minLevelDB
	}
	if next > 20 {
		next = 20
	}
	s.noiseFloorDB = next
}

func frameLevelDB(samples []float64) float64 {
	if len(samples) == 0 {
		return minLevelDB
	}
	var sum float64
	for _, sample := range samples {
		if math.IsNaN(sample) || math.IsInf(sample, 0) {
			continue
		}
		sum += sample * sample
	}
	if sum <= 0 {
		return minLevelDB
	}
	level := 10 * math.Log10(sum/float64(len(samples)))
	if !finite(level) {
		return minLevelDB
	}
	if level < minLevelDB {
		return minLevelDB
	}
	return level
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func cloneSegments(src []Segment) []Segment {
	if len(src) == 0 {
		return []Segment{}
	}
	dst := make([]Segment, len(src))
	copy(dst, src)
	return dst
}

func decodeSnapshot(data []byte) (snapshotDoc, error) {
	var doc snapshotDoc
	headerLen := len(snapshotMagic) + sha256.Size
	if len(data) < headerLen || !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic) {
		return doc, ErrBadSnapshot
	}

	want := data[len(snapshotMagic):headerLen]
	payload := data[headerLen:]
	got := sha256.Sum256(payload)
	if !bytes.Equal(want, got[:]) {
		return doc, ErrBadSnapshot
	}

	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return snapshotDoc{}, ErrBadSnapshot
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return snapshotDoc{}, ErrBadSnapshot
	}
	if err := validateSnapshot(doc); err != nil {
		return snapshotDoc{}, ErrBadSnapshot
	}
	return doc, nil
}

func validateSnapshot(doc snapshotDoc) error {
	if doc.Version != snapshotVersion || validateVadConfig(doc.Config) != nil {
		return ErrBadSnapshot
	}
	if !finite(doc.NoiseFloorDB) || doc.NoiseFloorDB < minLevelDB || doc.NoiseFloorDB > 20 {
		return ErrBadSnapshot
	}
	if doc.Frames < 0 || doc.SpeechFrames < 0 || doc.SpeechFrames > doc.Frames ||
		doc.NextSample < 0 || doc.Buffered < 0 || doc.Buffered > doc.Config.MaxBufferedFrames ||
		doc.Trailing < 0 || doc.Trailing > doc.Config.HangoverFrames {
		return ErrBadSnapshot
	}
	if doc.LimitBlocked && len(doc.History) < doc.Config.MaxSegments {
		return ErrBadSnapshot
	}
	if doc.Frames > math.MaxInt64/int64(doc.Config.FrameSamples) ||
		doc.NextSample != doc.Frames*int64(doc.Config.FrameSamples) {
		return ErrBadSnapshot
	}
	if len(doc.History) > doc.Config.MaxSegments || doc.NextSegmentID != len(doc.History)+1 {
		return ErrBadSnapshot
	}

	frameSamples := int64(doc.Config.FrameSamples)
	var previousEnd int64
	for i, seg := range doc.History {
		if seg.ID != i+1 || seg.StartSample < 0 || seg.StartSample >= seg.EndSample ||
			seg.EndSample > doc.NextSample || seg.SpeechFrames < doc.Config.MinSpeechFrames ||
			seg.SpeechFrames > doc.Config.MaxSegmentFrames ||
			seg.StartSample%frameSamples != 0 || seg.EndSample%frameSamples != 0 ||
			seg.StartSample < previousEnd {
			return ErrBadSnapshot
		}
		previousEnd = seg.EndSample
	}

	if len(doc.Ready) > len(doc.History) {
		return ErrBadSnapshot
	}
	readyStart := len(doc.History) - len(doc.Ready)
	for i := range doc.Ready {
		if doc.Ready[i] != doc.History[readyStart+i] {
			return ErrBadSnapshot
		}
	}

	if doc.Open != nil {
		open := doc.Open
		if !doc.InSpeech || open.StartSample < 0 || open.StartSample >= open.LastVoiceEnd ||
			open.LastVoiceEnd > doc.NextSample || open.SpeechFrames < 1 ||
			open.SpeechFrames > doc.Config.MaxSegmentFrames || open.Frames < open.SpeechFrames ||
			open.Frames < 1 || open.Frames > doc.Config.MaxSegmentFrames ||
			open.StartSample%frameSamples != 0 || open.LastVoiceEnd%frameSamples != 0 ||
			open.StartSample < previousEnd {
			return ErrBadSnapshot
		}
	} else if doc.Closed && doc.InSpeech {
		return ErrBadSnapshot
	}
	return nil
}
