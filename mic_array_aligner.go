package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"
)

var (
	ErrInvalidLayout   = errors.New("invalid array layout")
	ErrInvalidChannel  = errors.New("channel index out of range")
	ErrNoLayout        = errors.New("array layout is not set")
	ErrNoFrames        = errors.New("no calibration frames supplied")
	ErrTooManyFrames   = errors.New("calibration frame limit reached")
	ErrFrameShape      = errors.New("frame does not match the array layout")
	ErrNotCalibrated   = errors.New("channel is not calibrated")
	ErrInvalidMaxDelay = errors.New("invalid maximum delay")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Hard limits of the aligner.
const (
	MaxChannels          = 16
	MinSampleRate        = 8000
	MaxSampleRate        = 192000
	MinBlockSamples      = 16
	MaxBlockSamples      = 4096
	MaxDelayCap          = 256
	MaxCalibrationFrames = 64
	DriftTolerance       = 1

	coherenceThreshold  = 0.5
	silenceEnergyFloor  = 1e-12
	relativeEnergyFloor = 1e-6
	maxSnapshotBytes    = 1 << 20
	snapshotMagic       = "gsb-mic-array-aligner"
	snapshotVersion     = 1
)

// ArrayLayout describes the physical capture format of the microphone array.
type ArrayLayout struct {
	Channels     int
	SampleRate   int
	BlockSamples int
	Positions    []float64
}

// Frame is one block of per-channel samples.
type Frame struct {
	Index    int64
	Channels [][]float64
}

// Alignment is the calibration result for every channel.
type Alignment struct {
	Reference int
	Delays    []int
	Polarity  []int
	Coherence []float64
	Phase     []float64
	Trusted   []bool
}

// DriftState reports the channel that moved the most during tracking.
type DriftState struct {
	Channel        int
	Delay          int
	Change         int
	Changed        bool
	Recalibrated   bool
	Recalibrations int
}

// AlignStats reports the counters of the aligner.
type AlignStats struct {
	Channels       int
	Calibrations   int
	TrackedBlocks  int64
	Recalibrations int
	Untrusted      int
	MaxDelay       int
}

type channelCalibration struct {
	calibrated bool
	offset     int
	polarity   int
	coherence  float64
	phase      float64
	trusted    bool
}

// MicArrayAligner keeps the per-channel delay table of one capture session.
type MicArrayAligner struct {
	mu sync.RWMutex

	layout     ArrayLayout
	hasLayout  bool
	maxDelay   int
	reference  int
	channels   [MaxChannels]channelCalibration
	calibrated bool

	calibrations   int
	trackedBlocks  int64
	recalibrations int
	lastTrack      time.Time
}

// NewMicArrayAligner builds an aligner without a layout.
func NewMicArrayAligner() *MicArrayAligner {
	a := &MicArrayAligner{
		maxDelay:  MaxDelayCap,
		reference: 0,
	}
	// Until a channel is explicitly found unreliable, it is simply neutral.
	for i := range a.channels {
		a.channels[i].polarity = 1
		a.channels[i].trusted = true
	}
	return a
}

// SetLayout validates and applies the capture layout.
func (a *MicArrayAligner) SetLayout(layout ArrayLayout) error {
	if err := validateLayout(layout); err != nil {
		return err
	}
	layout = cloneLayout(layout)

	a.mu.Lock()
	defer a.mu.Unlock()

	timingChanged := !a.hasLayout ||
		a.layout.SampleRate != layout.SampleRate ||
		a.layout.BlockSamples != layout.BlockSamples

	a.layout = layout
	a.hasLayout = true

	if timingChanged {
		a.clearCalibrationLocked()
		a.reference = 0
		return nil
	}

	if a.reference >= layout.Channels {
		a.reference = 0
	}
	// Channel records outside the new active range stay intact. They are
	// discarded only by the next successful calibration.
	return nil
}

// Layout returns the active capture layout.
func (a *MicArrayAligner) Layout() (ArrayLayout, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !a.hasLayout {
		return ArrayLayout{}, false
	}
	return cloneLayout(a.layout), true
}

// SetMaxDelay bounds the delay range searched during calibration.
func (a *MicArrayAligner) SetMaxDelay(n int) error {
	if n <= 0 || n > MaxDelayCap {
		return ErrInvalidMaxDelay
	}
	a.mu.Lock()
	a.maxDelay = n
	a.mu.Unlock()
	return nil
}

// SetReference selects the channel every other channel is measured against.
func (a *MicArrayAligner) SetReference(channel int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.hasLayout {
		if channel < 0 || channel >= a.layout.Channels {
			return ErrInvalidChannel
		}
	} else if channel != 0 {
		return ErrInvalidChannel
	}

	if channel != a.reference && a.hasLayout && a.calibrated &&
		a.channels[channel].calibrated {
		reference := &a.channels[channel]
		referencePolarity := reference.polarity
		if referencePolarity == 0 {
			referencePolarity = 1
		}
		referencePhase := reference.phase
		for current := 0; current < a.layout.Channels; current++ {
			st := &a.channels[current]
			if current == channel {
				st.polarity = 1
				st.phase = 0
				continue
			}
			if st.polarity*referencePolarity < 0 {
				st.polarity = -1
			} else {
				st.polarity = 1
			}
			if st.phase -= referencePhase; st.phase > 0.5 {
				st.phase = 0.5
			} else if st.phase < -0.5 {
				st.phase = -0.5
			}
		}
	}
	a.reference = channel
	return nil
}

// Reference returns the active reference channel.
func (a *MicArrayAligner) Reference() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.reference
}

// Calibrate estimates delays, polarity and coherence from a common source.
func (a *MicArrayAligner) Calibrate(frames []Frame) (Alignment, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.hasLayout {
		return Alignment{}, ErrNoLayout
	}
	if len(frames) == 0 {
		return Alignment{}, ErrNoFrames
	}
	if len(frames) > MaxCalibrationFrames {
		return Alignment{}, ErrTooManyFrames
	}
	for i := range frames {
		if err := validateFrameShape(frames[i], a.layout); err != nil {
			return Alignment{}, err
		}
	}

	// Work in a coordinate system whose origin is the current reference.
	// A successful calibration then always leaves the reference offset at 0.
	a.rebaseOffsetsLocked()

	activity := make([][]bool, len(frames))
	referenceActive := false
	for i := range frames {
		activity[i] = frameActivity(frames[i], a.layout.BlockSamples)
		if activity[i][a.reference] {
			referenceActive = true
		}
	}

	for channel := 0; channel < a.layout.Channels; channel++ {
		if channel == a.reference {
			st := &a.channels[channel]
			st.calibrated = true
			st.offset = 0
			st.polarity = 1
			st.phase = 0
			st.coherence = 0
			st.trusted = referenceActive
			if referenceActive {
				st.coherence = 1
			}
			continue
		}

		lag, polarity, coherence, phase, participated := estimateChannel(
			frames, activity, a.reference, channel, a.maxDelay, a.layout.BlockSamples,
		)
		trusted := participated && coherence >= coherenceThreshold

		st := &a.channels[channel]
		if trusted {
			st.calibrated = true
			st.offset = lag
			st.polarity = polarity
			st.coherence = coherence
			st.phase = phase
			st.trusted = true
			continue
		}

		// An unreliable channel does not vote. Keep its previous valid delay,
		// but expose the fresh coherence measurement and mark it untrusted.
		st.coherence = coherence
		st.trusted = false
		if st.calibrated {
			continue
		}
		st.offset = 0
		st.polarity = 1
		st.phase = 0
	}

	// Records for channels that are not part of this calibration are discarded
	// now. Until this point SetLayout deliberately retained them.
	for channel := a.layout.Channels; channel < MaxChannels; channel++ {
		a.channels[channel] = neutralChannel()
	}

	a.calibrated = true
	a.calibrations++
	return a.alignmentLocked(), nil
}

// Delay returns the calibrated delay of one channel.
func (a *MicArrayAligner) Delay(channel int) (int, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if !a.validChannelLocked(channel) {
		return 0, ErrInvalidChannel
	}
	if !a.channels[channel].calibrated {
		return 0, ErrNotCalibrated
	}
	return a.relativeDelayLocked(channel), nil
}

// Coherence returns the last coherence value of one channel.
func (a *MicArrayAligner) Coherence(channel int) (float64, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if !a.validChannelLocked(channel) {
		return 0, ErrInvalidChannel
	}
	if !a.channels[channel].calibrated {
		return 0, ErrNotCalibrated
	}
	return clampUnit(a.channels[channel].coherence), nil
}

// Align shifts and inverts the channels so they line up with the reference.
func (a *MicArrayAligner) Align(frame Frame) (Frame, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if !a.hasLayout {
		return Frame{}, ErrNoLayout
	}
	if err := validateFrameShape(frame, a.layout); err != nil {
		return Frame{}, err
	}
	if !a.calibrated {
		return Frame{}, ErrNotCalibrated
	}

	out := Frame{
		Index:    frame.Index,
		Channels: make([][]float64, a.layout.Channels),
	}
	for channel := 0; channel < a.layout.Channels; channel++ {
		dst := make([]float64, a.layout.BlockSamples)
		out.Channels[channel] = dst

		delay := 0
		polarity := 1
		st := &a.channels[channel]
		if st.calibrated {
			delay = a.relativeDelayLocked(channel)
			if st.polarity < 0 {
				polarity = -1
			}
		}

		src := frame.Channels[channel]
		for n := 0; n < a.layout.BlockSamples; n++ {
			srcIndex := n + delay
			if srcIndex < 0 || srcIndex >= len(src) {
				continue
			}
			dst[n] = float64(polarity) * src[srcIndex]
		}
	}
	return out, nil
}

// TrackDrift compares a running block against the stored delay table.
func (a *MicArrayAligner) TrackDrift(frame Frame, now time.Time) (DriftState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.hasLayout {
		return DriftState{}, ErrNoLayout
	}
	if err := validateFrameShape(frame, a.layout); err != nil {
		return DriftState{}, err
	}
	if !a.calibrated || !a.channels[a.reference].calibrated {
		return DriftState{}, ErrNotCalibrated
	}

	a.rebaseOffsetsLocked()
	activity := frameActivity(frame, a.layout.BlockSamples)

	state := DriftState{
		Channel:        -1,
		Recalibrations: a.recalibrations,
	}
	largestChange := -1
	recalibrate := false

	for channel := 0; channel < a.layout.Channels; channel++ {
		st := &a.channels[channel]
		if channel == a.reference {
			st.coherence = 0
			st.trusted = activity[channel]
			if activity[channel] {
				st.coherence = 1
			}
			continue
		}
		if !st.calibrated {
			continue
		}

		lag, polarity, coherence, phase, participated := estimateChannel(
			[]Frame{frame}, [][]bool{activity}, a.reference, channel, a.maxDelay,
			a.layout.BlockSamples,
		)
		trusted := participated && coherence >= coherenceThreshold
		if !trusted {
			st.coherence = coherence
			st.trusted = false
			continue
		}

		oldOffset := st.offset
		change := lag - oldOffset
		st.coherence = coherence
		st.trusted = true
		st.polarity = polarity
		st.phase = phase
		st.offset = lag

		absoluteChange := change
		if absoluteChange < 0 {
			absoluteChange = -absoluteChange
		}
		if absoluteChange > largestChange {
			largestChange = absoluteChange
			state.Channel = channel
			state.Delay = a.relativeDelayLocked(channel)
			state.Change = change
			state.Changed = true
		}
		if absoluteChange > DriftTolerance {
			recalibrate = true
		}
	}

	a.trackedBlocks++
	if recalibrate {
		a.recalibrations++
		state.Recalibrated = true
		state.Recalibrations = a.recalibrations
	}
	a.lastTrack = now
	return state, nil
}

// Reset drops the calibration of a single channel.
func (a *MicArrayAligner) Reset(channel int) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.validChannelLocked(channel) {
		return ErrInvalidChannel
	}

	// Resetting the reference must not change the relative delays reported for
	// the other channels, so move the internal origin with it.
	if channel == a.reference {
		oldOffset := a.channels[channel].offset
		if oldOffset != 0 {
			for i := 0; i < MaxChannels; i++ {
				a.channels[i].offset -= oldOffset
			}
		}
	}

	// Only this channel's delay and coherence are dropped. Its polarity and
	// trust marking do not affect any other channel.
	a.channels[channel].calibrated = false
	a.channels[channel].offset = 0
	a.channels[channel].coherence = 0
	return nil
}

// Stats reports the aligner counters.
func (a *MicArrayAligner) Stats() AlignStats {
	a.mu.RLock()
	defer a.mu.RUnlock()

	stats := AlignStats{
		Calibrations:   a.calibrations,
		TrackedBlocks:  a.trackedBlocks,
		Recalibrations: a.recalibrations,
		MaxDelay:       a.maxDelay,
	}
	if a.hasLayout {
		stats.Channels = a.layout.Channels
		for channel := 0; channel < a.layout.Channels; channel++ {
			if !a.channels[channel].trusted {
				stats.Untrusted++
			}
		}
	}
	return stats
}

// Snapshot serialises the layout, reference, delay table and drift state.
func (a *MicArrayAligner) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	body := alignerSnapshot{
		HasLayout:      a.hasLayout,
		Layout:         cloneLayout(a.layout),
		Reference:      a.reference,
		MaxDelay:       a.maxDelay,
		Calibrated:     a.calibrated,
		Calibrations:   a.calibrations,
		TrackedBlocks:  a.trackedBlocks,
		Recalibrations: a.recalibrations,
	}
	if !a.lastTrack.IsZero() {
		body.LastTrackUnixNano = a.lastTrack.UnixNano()
	}
	body.Channels = make([]snapshotChannel, MaxChannels)
	for i := range a.channels {
		body.Channels[i] = snapshotChannel{
			Calibrated: a.channels[i].calibrated,
			Offset:     a.channels[i].offset,
			Polarity:   a.channels[i].polarity,
			Coherence:  a.channels[i].coherence,
			Phase:      a.channels[i].phase,
			Trusted:    a.channels[i].trusted,
		}
	}

	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(bodyBytes)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Body:     json.RawMessage(bodyBytes),
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

// Restore replaces the aligner state from a snapshot payload.
func (a *MicArrayAligner) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.layout = cloneLayout(restored.Layout)
	a.hasLayout = restored.HasLayout
	a.reference = restored.Reference
	a.maxDelay = restored.MaxDelay
	a.calibrated = restored.Calibrated
	a.calibrations = restored.Calibrations
	a.trackedBlocks = restored.TrackedBlocks
	a.recalibrations = restored.Recalibrations
	if restored.LastTrackUnixNano != 0 {
		a.lastTrack = time.Unix(0, restored.LastTrackUnixNano)
	} else {
		a.lastTrack = time.Time{}
	}
	for i := range restored.Channels {
		a.channels[i] = channelCalibration{
			calibrated: restored.Channels[i].Calibrated,
			offset:     restored.Channels[i].Offset,
			polarity:   restored.Channels[i].Polarity,
			coherence:  restored.Channels[i].Coherence,
			phase:      restored.Channels[i].Phase,
			trusted:    restored.Channels[i].Trusted,
		}
	}
	return nil
}

func validateLayout(layout ArrayLayout) error {
	if layout.Channels <= 0 || layout.Channels > MaxChannels {
		return ErrInvalidLayout
	}
	if layout.SampleRate < MinSampleRate || layout.SampleRate > MaxSampleRate {
		return ErrInvalidLayout
	}
	if layout.BlockSamples < MinBlockSamples || layout.BlockSamples > MaxBlockSamples {
		return ErrInvalidLayout
	}
	if len(layout.Positions) != 0 && len(layout.Positions) != layout.Channels {
		return ErrInvalidLayout
	}
	for _, position := range layout.Positions {
		if math.IsNaN(position) || math.IsInf(position, 0) {
			return ErrInvalidLayout
		}
	}
	return nil
}

func validateFrameShape(frame Frame, layout ArrayLayout) error {
	if len(frame.Channels) != layout.Channels {
		return ErrFrameShape
	}
	for channel := range frame.Channels {
		if len(frame.Channels[channel]) != layout.BlockSamples {
			return ErrFrameShape
		}
	}
	return nil
}

func cloneLayout(layout ArrayLayout) ArrayLayout {
	out := layout
	if layout.Positions != nil {
		out.Positions = make([]float64, len(layout.Positions))
		copy(out.Positions, layout.Positions)
	}
	return out
}

func neutralChannel() channelCalibration {
	return channelCalibration{polarity: 1, trusted: true}
}

func (a *MicArrayAligner) clearCalibrationLocked() {
	for i := range a.channels {
		a.channels[i] = neutralChannel()
	}
	a.calibrated = false
}

func (a *MicArrayAligner) validChannelLocked(channel int) bool {
	return a.hasLayout && channel >= 0 && channel < a.layout.Channels
}

func (a *MicArrayAligner) relativeDelayLocked(channel int) int {
	return a.channels[channel].offset - a.channels[a.reference].offset
}

func (a *MicArrayAligner) rebaseOffsetsLocked() {
	if !a.hasLayout {
		return
	}
	base := a.channels[a.reference].offset
	if base == 0 {
		return
	}
	for i := 0; i < MaxChannels; i++ {
		a.channels[i].offset -= base
	}
}

func (a *MicArrayAligner) alignmentLocked() Alignment {
	channels := 0
	if a.hasLayout {
		channels = a.layout.Channels
	}
	alignment := Alignment{
		Reference: a.reference,
		Delays:    make([]int, channels),
		Polarity:  make([]int, channels),
		Coherence: make([]float64, channels),
		Phase:     make([]float64, channels),
		Trusted:   make([]bool, channels),
	}
	for channel := 0; channel < channels; channel++ {
		st := a.channels[channel]
		alignment.Polarity[channel] = 1
		if st.calibrated {
			alignment.Delays[channel] = a.relativeDelayLocked(channel)
			if st.polarity < 0 {
				alignment.Polarity[channel] = -1
			}
			alignment.Coherence[channel] = clampUnit(st.coherence)
			alignment.Phase[channel] = st.phase
		}
		alignment.Trusted[channel] = st.trusted
	}
	if a.reference >= 0 && a.reference < channels {
		alignment.Delays[a.reference] = 0
		alignment.Polarity[a.reference] = 1
		alignment.Phase[a.reference] = 0
	}
	return alignment
}

func frameActivity(frame Frame, blockSamples int) []bool {
	active := make([]bool, len(frame.Channels))
	energies := make([]float64, len(frame.Channels))
	maxEnergy := 0.0
	for channel := range frame.Channels {
		energy := meanSquare(frame.Channels[channel], blockSamples)
		energies[channel] = energy
		if energy > maxEnergy {
			maxEnergy = energy
		}
	}
	threshold := silenceEnergyFloor
	if relative := maxEnergy * relativeEnergyFloor; relative > threshold {
		threshold = relative
	}
	for channel := range active {
		active[channel] = energies[channel] >= threshold
	}
	return active
}

func meanSquare(samples []float64, count int) float64 {
	if count <= 0 {
		return 0
	}
	sum := 0.0
	used := 0
	for i := 0; i < len(samples) && i < count; i++ {
		sample := samples[i]
		if math.IsNaN(sample) || math.IsInf(sample, 0) {
			continue
		}
		sum += sample * sample
		used++
	}
	if used == 0 {
		return 0
	}
	return sum / float64(used)
}

func estimateChannel(
	frames []Frame,
	activity [][]bool,
	reference int,
	channel int,
	maxDelay int,
	blockSamples int,
) (lag int, polarity int, coherence float64, phase float64, participated bool) {
	minOverlap := blockSamples / 8
	if minOverlap < 4 {
		minOverlap = 4
	}
	if maxDelay > blockSamples-minOverlap {
		maxDelay = blockSamples - minOverlap
	}
	if maxDelay < 0 {
		maxDelay = 0
	}

	span := 2*maxDelay + 1
	scores := make([]float64, span)
	counts := make([]int, span)

	for frameIndex := range frames {
		if frameIndex >= len(activity) ||
			!activity[frameIndex][reference] ||
			!activity[frameIndex][channel] {
			continue
		}
		participated = true
		x := frames[frameIndex].Channels[reference]
		y := frames[frameIndex].Channels[channel]

		for candidate := -maxDelay; candidate <= maxDelay; candidate++ {
			start := 0
			if candidate < 0 {
				start = -candidate
			}
			end := blockSamples
			if candidate > 0 {
				end = blockSamples - candidate
			}
			if end-start < minOverlap {
				continue
			}

			dot := 0.0
			xEnergy := 0.0
			yEnergy := 0.0
			for n := start; n < end; n++ {
				xv := x[n]
				yv := y[n+candidate]
				if math.IsNaN(xv) || math.IsInf(xv, 0) ||
					math.IsNaN(yv) || math.IsInf(yv, 0) {
					continue
				}
				dot += xv * yv
				xEnergy += xv * xv
				yEnergy += yv * yv
			}
			if xEnergy <= 0 || yEnergy <= 0 {
				continue
			}
			correlation := dot / math.Sqrt(xEnergy*yEnergy)
			if math.IsNaN(correlation) || math.IsInf(correlation, 0) {
				continue
			}
			if correlation > 1 {
				correlation = 1
			} else if correlation < -1 {
				correlation = -1
			}
			scores[candidate+maxDelay] += correlation
			counts[candidate+maxDelay]++
		}
	}

	if !participated {
		return 0, 1, 0, 0, false
	}

	scoreAt := func(candidate int) (float64, bool) {
		if candidate < -maxDelay || candidate > maxDelay {
			return 0, false
		}
		index := candidate + maxDelay
		if counts[index] == 0 {
			return 0, false
		}
		return scores[index] / float64(counts[index]), true
	}

	bestCandidate := 0
	bestScore := 0.0
	bestMagnitude := -1.0
	bestDistance := maxDelay + 1
	found := false
	for candidate := -maxDelay; candidate <= maxDelay; candidate++ {
		score, ok := scoreAt(candidate)
		if !ok {
			continue
		}
		magnitude := math.Abs(score)
		distance := candidate
		if distance < 0 {
			distance = -distance
		}
		if magnitude > bestMagnitude+1e-12 ||
			(math.Abs(magnitude-bestMagnitude) <= 1e-12 && distance < bestDistance) {
			bestMagnitude = magnitude
			bestScore = score
			bestCandidate = candidate
			bestDistance = distance
			found = true
		}
	}
	if !found {
		return 0, 1, 0, 0, false
	}

	polarity = 1
	if bestScore < 0 {
		polarity = -1
	}
	coherence = clampUnit(bestMagnitude)

	center, centerOK := scoreAt(bestCandidate)
	left, leftOK := scoreAt(bestCandidate - 1)
	right, rightOK := scoreAt(bestCandidate + 1)
	if centerOK && leftOK && rightOK {
		denominator := left - 2*center + right
		if math.Abs(denominator) > 1e-12 {
			phase = 0.5 * (left - right) / denominator
			if math.IsNaN(phase) || math.IsInf(phase, 0) {
				phase = 0
			}
			if phase > 0.5 {
				phase = 0.5
			} else if phase < -0.5 {
				phase = -0.5
			}
		}
	}

	return bestCandidate, polarity, coherence, phase, true
}

func clampUnit(value float64) float64 {
	if math.IsNaN(value) || value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

type snapshotChannel struct {
	Calibrated bool    `json:"calibrated"`
	Offset     int     `json:"offset"`
	Polarity   int     `json:"polarity"`
	Coherence  float64 `json:"coherence"`
	Phase      float64 `json:"phase"`
	Trusted    bool    `json:"trusted"`
}

type alignerSnapshot struct {
	HasLayout         bool              `json:"has_layout"`
	Layout            ArrayLayout       `json:"layout"`
	Reference         int               `json:"reference"`
	MaxDelay          int               `json:"max_delay"`
	Calibrated        bool              `json:"calibrated"`
	Channels          []snapshotChannel `json:"channels"`
	Calibrations      int               `json:"calibrations"`
	TrackedBlocks     int64             `json:"tracked_blocks"`
	Recalibrations    int               `json:"recalibrations"`
	LastTrackUnixNano int64             `json:"last_track_unix_nano"`
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Body     json.RawMessage `json:"body"`
}

func decodeSnapshot(data []byte) (alignerSnapshot, error) {
	var restored alignerSnapshot
	if len(data) == 0 || len(data) > maxSnapshotBytes {
		return restored, ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeStrictJSON(data, &envelope); err != nil {
		return restored, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return restored, ErrBadSnapshot
	}

	checksum, err := hex.DecodeString(envelope.Checksum)
	if err != nil || len(checksum) != sha256.Size {
		return restored, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Body)
	if subtle.ConstantTimeCompare(checksum, sum[:]) != 1 {
		return restored, ErrBadSnapshot
	}

	if err := decodeStrictJSON(envelope.Body, &restored); err != nil {
		return alignerSnapshot{}, ErrBadSnapshot
	}
	if err := validateSnapshot(restored); err != nil {
		return alignerSnapshot{}, ErrBadSnapshot
	}
	return restored, nil
}

func decodeStrictJSON(data []byte, target interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing json: %w", err)
	}
	return nil
}

func validateSnapshot(snapshot alignerSnapshot) error {
	if snapshot.MaxDelay <= 0 || snapshot.MaxDelay > MaxDelayCap {
		return ErrBadSnapshot
	}
	if len(snapshot.Channels) != MaxChannels {
		return ErrBadSnapshot
	}
	if snapshot.Calibrations < 0 || snapshot.TrackedBlocks < 0 || snapshot.Recalibrations < 0 {
		return ErrBadSnapshot
	}
	if snapshot.HasLayout {
		if err := validateLayout(snapshot.Layout); err != nil {
			return ErrBadSnapshot
		}
		if snapshot.Reference < 0 || snapshot.Reference >= snapshot.Layout.Channels {
			return ErrBadSnapshot
		}
	} else {
		if snapshot.Reference != 0 || snapshot.Calibrated ||
			!layoutIsZero(snapshot.Layout) ||
			snapshot.Calibrations != 0 ||
			snapshot.TrackedBlocks != 0 ||
			snapshot.Recalibrations != 0 {
			return ErrBadSnapshot
		}
	}

	for channel := range snapshot.Channels {
		state := snapshot.Channels[channel]
		if state.Polarity != -1 && state.Polarity != 1 {
			return ErrBadSnapshot
		}
		if math.IsNaN(state.Coherence) || math.IsInf(state.Coherence, 0) ||
			state.Coherence < 0 || state.Coherence > 1 {
			return ErrBadSnapshot
		}
		if math.IsNaN(state.Phase) || math.IsInf(state.Phase, 0) ||
			state.Phase < -0.5 || state.Phase > 0.5 {
			return ErrBadSnapshot
		}
		// Switching reference and then resetting it can preserve a legal
		// relative offset spanning two delay ranges without rebasing yet.
		if state.Offset < -2*MaxDelayCap || state.Offset > 2*MaxDelayCap {
			return ErrBadSnapshot
		}
		if !snapshot.HasLayout && (state.Calibrated || state.Offset != 0 ||
			state.Coherence != 0 || state.Phase != 0) {
			return ErrBadSnapshot
		}
	}
	return nil
}

func layoutIsZero(layout ArrayLayout) bool {
	return layout.Channels == 0 &&
		layout.SampleRate == 0 &&
		layout.BlockSamples == 0 &&
		len(layout.Positions) == 0
}
