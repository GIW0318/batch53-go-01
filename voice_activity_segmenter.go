package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// VoiceActivitySegmenter turns a stream of fixed size frames into speech spans.
type VoiceActivitySegmenter struct {
	cfg VadConfig
}

// NewVoiceActivitySegmenter builds a segmenter that must be configured before use.
func NewVoiceActivitySegmenter(cfg VadConfig) *VoiceActivitySegmenter {
	return &VoiceActivitySegmenter{cfg: cfg}
}

// Configure validates and applies the stream settings.
func (s *VoiceActivitySegmenter) Configure(cfg VadConfig) error {
	return errNotImplemented
}

// Push consumes one frame of the stream.
func (s *VoiceActivitySegmenter) Push(frame AudioFrame) error {
	return errNotImplemented
}

// Pull drains the segments that are complete.
func (s *VoiceActivitySegmenter) Pull() ([]Segment, error) {
	return nil, errNotImplemented
}

// Flush closes the stream and emits the unfinished segment.
func (s *VoiceActivitySegmenter) Flush() error {
	return errNotImplemented
}

// Segments returns every segment kept for the stream so far.
func (s *VoiceActivitySegmenter) Segments() ([]Segment, error) {
	return nil, errNotImplemented
}

// Reset clears the stream state while keeping the configuration.
func (s *VoiceActivitySegmenter) Reset() error {
	return errNotImplemented
}

// NoiseFloorDB returns the current noise floor estimate.
func (s *VoiceActivitySegmenter) NoiseFloorDB() float64 {
	return 0
}

// Stats reports the stream counters.
func (s *VoiceActivitySegmenter) Stats() VadStats {
	return VadStats{}
}

// Snapshot serialises the configuration, the noise floor and the open segment.
func (s *VoiceActivitySegmenter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the stream state from a snapshot payload.
func (s *VoiceActivitySegmenter) Restore(data []byte) error {
	return errNotImplemented
}
