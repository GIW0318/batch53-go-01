package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"sync"
)

var (
	ErrInvalidClip     = errors.New("invalid clip")
	ErrNoClip          = errors.New("no clip is loaded")
	ErrInvalidRegion   = errors.New("invalid repair region")
	ErrRegionLimit     = errors.New("repair region limit reached")
	ErrUnknownRegion   = errors.New("unknown repair region")
	ErrEmptyPlan       = errors.New("repair plan has nothing to apply")
	ErrForeignClip     = errors.New("repair plan belongs to another clip")
	ErrPreviewTooLong  = errors.New("preview length limit reached")
	ErrInvalidStrength = errors.New("invalid repair strength")
	ErrInvalidNoise    = errors.New("invalid noise profile")
	ErrUnknownCommit   = errors.New("unknown commit")
	ErrNotLatestCommit = errors.New("commit is not the latest one")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Repair kinds reported by the analyser.
const (
	KindClick = "click"
	KindHum   = "hum"
)

// Hard limits of the editor.
const (
	MaxSamplingRate   = 192000
	MinSamplingRate   = 8000
	MaxClipSeconds    = 60
	MaxPreviewSeconds = 3
	MaxRegions        = 32
	MaxUndoDepth      = 8
	MaxStrength       = 2.0
	MaxNoiseHums      = 8
	MinNoiseFloorDB   = -120.0
)

const (
	defaultStrength    = 1.0
	snapshotVersion    = 1
	clickCurvatureBase = 0.05
	humConcentration   = 0.6
)

// ClipID identifies one loaded audio clip.
type ClipID string

// RegionID identifies one marked region of a clip.
type RegionID int

// Region is one marked span of samples and frequencies.
type Region struct {
	StartSample int64
	EndSample   int64
	LowHz       float64
	HighHz      float64
}

// Clip is a loaded audio clip.
type Clip struct {
	ID         ClipID
	SampleRate int
	Samples    []float64
}

// Audio is a rendered sample buffer.
type Audio struct {
	SampleRate int
	Samples    []float64
}

// NoiseProfile carries the noise floor and the narrow band frequencies.
type NoiseProfile struct {
	FloorDB float64
	Hums    []float64
}

// RepairPlan is the analyser output applied by preview and commit.
type RepairPlan struct {
	Clip     ClipID
	Regions  []Region
	Kinds    []string
	Strength float64
}

// CommitID identifies one committed repair.
type CommitID int

// RepairStats reports the editor counters.
type RepairStats struct {
	Regions   int
	Commits   int
	Undos     int
	UndoDepth int
	MaxUndo   int
	Previews  int64
	Evicted   int
}

type markedRegion struct {
	id     RegionID
	region Region
}

type undoRecord struct {
	id     CommitID
	before []float64
}

// SpectralRepair owns the marked regions and the commit history of one clip.
type SpectralRepair struct {
	mu sync.RWMutex

	clip    *Clip
	current []float64

	regions      []markedRegion
	nextRegionID RegionID

	strength float64
	noise    NoiseProfile

	nextCommitID CommitID
	commitCount  int
	undos        int
	previews     int64
	evicted      int
	undoStack    []undoRecord
}

// NewSpectralRepair builds an empty editor.
func NewSpectralRepair() *SpectralRepair {
	return &SpectralRepair{
		nextRegionID: 1,
		strength:     defaultStrength,
		nextCommitID: 1,
	}
}

// LoadClip replaces the working clip and clears the marking state.
func (s *SpectralRepair) LoadClip(clip Clip) error {
	if !validClip(clip) {
		return ErrInvalidClip
	}
	samples := cloneSamples(clip.Samples)
	loaded := &Clip{
		ID:         clip.ID,
		SampleRate: clip.SampleRate,
		Samples:    cloneSamples(clip.Samples),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.clip = loaded
	s.current = samples
	s.regions = nil
	s.nextRegionID = 1
	s.nextCommitID = 1
	s.commitCount = 0
	s.undos = 0
	s.previews = 0
	s.evicted = 0
	s.undoStack = nil
	return nil
}

// AddRegion marks one span of the working clip.
func (s *SpectralRepair) AddRegion(region Region) (RegionID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clip == nil {
		return 0, ErrNoClip
	}
	if !validRegionForClip(region, s.clip) {
		return 0, ErrInvalidRegion
	}
	if len(s.regions) >= MaxRegions {
		return 0, ErrRegionLimit
	}
	id := s.nextRegionID
	s.nextRegionID++
	s.regions = append(s.regions, markedRegion{id: id, region: region})
	return id, nil
}

// RemoveRegion drops one mark without touching the committed audio.
func (s *SpectralRepair) RemoveRegion(id RegionID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.regions {
		if s.regions[i].id == id {
			copy(s.regions[i:], s.regions[i+1:])
			s.regions = s.regions[:len(s.regions)-1]
			return nil
		}
	}
	return ErrUnknownRegion
}

// Analyze inspects one region and returns the repair plan for it.
func (s *SpectralRepair) Analyze(region RegionID) (RepairPlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.clip == nil {
		return RepairPlan{}, ErrNoClip
	}
	marked, ok := s.findRegionLocked(region)
	if !ok {
		return RepairPlan{}, ErrUnknownRegion
	}

	kinds := make([]string, 0, 2)
	if hasClickInRegion(s.current, marked.region) {
		kinds = append(kinds, KindClick)
	}
	if hasHumInRegion(s.current, s.clip.SampleRate, marked.region, s.noise) {
		kinds = append(kinds, KindHum)
	}

	return RepairPlan{
		Clip:     s.clip.ID,
		Regions:  []Region{marked.region},
		Kinds:    kinds,
		Strength: s.strength,
	}, nil
}

// Preview renders a plan without changing the committed audio.
func (s *SpectralRepair) Preview(plan RepairPlan) (Audio, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clip == nil {
		return Audio{}, ErrNoClip
	}
	regions, kinds, err := s.validatePreviewPlanLocked(plan)
	if err != nil {
		return Audio{}, err
	}

	rendered := renderRepair(s.current, s.clip.SampleRate, regions, kinds, s.effectiveStrengthLocked(plan), s.noise)
	s.previews++
	return Audio{SampleRate: s.clip.SampleRate, Samples: rendered}, nil
}

// Commit applies a plan and records it for undo.
func (s *SpectralRepair) Commit(plan RepairPlan) (CommitID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clip == nil {
		return 0, ErrNoClip
	}
	regions, kinds, err := s.validatePlanLocked(plan)
	if err != nil {
		return 0, err
	}

	before := cloneSamples(s.current)
	rendered := renderRepair(s.current, s.clip.SampleRate, regions, kinds, s.effectiveStrengthLocked(plan), s.noise)
	id := s.nextCommitID
	s.nextCommitID++
	s.commitCount++
	s.current = rendered
	s.undoStack = append(s.undoStack, undoRecord{id: id, before: before})
	if len(s.undoStack) > MaxUndoDepth {
		drop := len(s.undoStack) - MaxUndoDepth
		copy(s.undoStack, s.undoStack[drop:])
		s.undoStack = s.undoStack[:MaxUndoDepth]
		s.evicted += drop
	}
	return id, nil
}

// Undo reverts the latest commit.
func (s *SpectralRepair) Undo(commit CommitID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.undoStack {
		if s.undoStack[i].id == commit {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrUnknownCommit
	}
	if idx != len(s.undoStack)-1 {
		return ErrNotLatestCommit
	}
	record := s.undoStack[idx]
	s.current = cloneSamples(record.before)
	s.undoStack = s.undoStack[:idx]
	s.undos++
	return nil
}

// SetNoiseProfile replaces the noise profile used by later commits.
func (s *SpectralRepair) SetNoiseProfile(profile NoiseProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validNoise(profile) {
		return ErrInvalidNoise
	}
	if s.clip != nil {
		nyquist := float64(s.clip.SampleRate) / 2
		for _, hz := range profile.Hums {
			if hz >= nyquist {
				return ErrInvalidNoise
			}
		}
	}
	copied := NoiseProfile{FloorDB: profile.FloorDB, Hums: append([]float64(nil), profile.Hums...)}
	s.noise = copied
	return nil
}

// SetStrength changes the repair strength used by later commits.
func (s *SpectralRepair) SetStrength(strength float64) error {
	if !validStrength(strength) {
		return ErrInvalidStrength
	}
	s.mu.Lock()
	s.strength = strength
	s.mu.Unlock()
	return nil
}

// Regions lists the marks of the working clip in insertion order.
func (s *SpectralRepair) Regions() []Region {
	s.mu.RLock()
	defer s.mu.RUnlock()
	regions := make([]Region, len(s.regions))
	for i := range s.regions {
		regions[i] = s.regions[i].region
	}
	return regions
}

// Current returns the committed audio of the working clip.
func (s *SpectralRepair) Current() Audio {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.clip == nil {
		return Audio{}
	}
	return Audio{SampleRate: s.clip.SampleRate, Samples: cloneSamples(s.current)}
}

// Stats reports the editor counters.
func (s *SpectralRepair) Stats() RepairStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return RepairStats{
		Regions:   len(s.regions),
		Commits:   s.commitCount,
		Undos:     s.undos,
		UndoDepth: len(s.undoStack),
		MaxUndo:   MaxUndoDepth,
		Previews:  s.previews,
		Evicted:   s.evicted,
	}
}

type snapshotState struct {
	HasClip      bool             `json:"hasClip"`
	ClipID       ClipID           `json:"clipID"`
	SampleRate   int              `json:"sampleRate"`
	ClipSamples  []float64        `json:"clipSamples,omitempty"`
	Current      []float64        `json:"current,omitempty"`
	Regions      []snapshotRegion `json:"regions,omitempty"`
	NextRegionID RegionID         `json:"nextRegionID"`
	Strength     float64          `json:"strength"`
	Noise        NoiseProfile     `json:"noise"`
	CommitCount  int              `json:"commitCount"`
	NextCommitID CommitID         `json:"nextCommitID"`
	Undos        int              `json:"undos"`
	Previews     int64            `json:"previews"`
	Evicted      int              `json:"evicted"`
	UndoStack    []snapshotCommit `json:"undoStack,omitempty"`
}

type snapshotRegion struct {
	ID     RegionID `json:"id"`
	Region Region   `json:"region"`
}

type snapshotCommit struct {
	ID     CommitID  `json:"id"`
	Before []float64 `json:"before"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

// Snapshot serialises the clip, regions, profile, commits and undo stack.
func (s *SpectralRepair) Snapshot() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	state := snapshotState{
		NextRegionID: s.nextRegionID,
		Strength:     s.strength,
		Noise: NoiseProfile{
			FloorDB: s.noise.FloorDB,
			Hums:    append([]float64(nil), s.noise.Hums...),
		},
		CommitCount:  s.commitCount,
		NextCommitID: s.nextCommitID,
		Undos:        s.undos,
		Previews:     s.previews,
		Evicted:      s.evicted,
	}
	if s.clip != nil {
		state.HasClip = true
		state.ClipID = s.clip.ID
		state.SampleRate = s.clip.SampleRate
		state.ClipSamples = cloneSamples(s.clip.Samples)
		state.Current = cloneSamples(s.current)
	}
	state.Regions = make([]snapshotRegion, len(s.regions))
	for i := range s.regions {
		state.Regions[i] = snapshotRegion{ID: s.regions[i].id, Region: s.regions[i].region}
	}
	state.UndoStack = make([]snapshotCommit, len(s.undoStack))
	for i := range s.undoStack {
		state.UndoStack[i] = snapshotCommit{ID: s.undoStack[i].id, Before: cloneSamples(s.undoStack[i].before)}
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the editor state from a snapshot payload.
func (s *SpectralRepair) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	s.mu.Lock()
	s.clip = restored.clip
	s.current = restored.current
	s.regions = restored.regions
	s.nextRegionID = restored.nextRegionID
	s.strength = restored.strength
	s.noise = restored.noise
	s.nextCommitID = restored.nextCommitID
	s.commitCount = restored.commitCount
	s.undos = restored.undos
	s.previews = restored.previews
	s.evicted = restored.evicted
	s.undoStack = restored.undoStack
	s.mu.Unlock()
	return nil
}

func validClip(clip Clip) bool {
	if clip.ID == "" || clip.SampleRate < MinSamplingRate || clip.SampleRate > MaxSamplingRate {
		return false
	}
	if len(clip.Samples) == 0 {
		return false
	}
	return int64(len(clip.Samples)) <= int64(MaxClipSeconds)*int64(clip.SampleRate)
}

func validStrength(strength float64) bool {
	return !math.IsNaN(strength) && !math.IsInf(strength, 0) && strength > 0 && strength <= MaxStrength
}

func validNoise(profile NoiseProfile) bool {
	if math.IsNaN(profile.FloorDB) || math.IsInf(profile.FloorDB, 0) {
		return false
	}
	if profile.FloorDB < MinNoiseFloorDB || profile.FloorDB > 0 {
		return false
	}
	if len(profile.Hums) > MaxNoiseHums {
		return false
	}
	maxHz := float64(MaxSamplingRate) / 2
	for _, hz := range profile.Hums {
		if math.IsNaN(hz) || math.IsInf(hz, 0) || hz <= 0 || hz >= maxHz {
			return false
		}
	}
	return true
}

func validRegionForClip(region Region, clip *Clip) bool {
	if clip == nil {
		return false
	}
	if region.StartSample < 0 || region.EndSample <= region.StartSample || region.EndSample > int64(len(clip.Samples)) {
		return false
	}
	return validRegionShapeForClip(region, clip)
}

func validRegionShapeForClip(region Region, clip *Clip) bool {
	if clip == nil || region.StartSample < 0 || region.EndSample <= region.StartSample {
		return false
	}
	if math.IsNaN(region.LowHz) || math.IsInf(region.LowHz, 0) || math.IsNaN(region.HighHz) || math.IsInf(region.HighHz, 0) {
		return false
	}
	nyquist := float64(clip.SampleRate) / 2
	if region.LowHz < 0 || region.HighHz <= region.LowHz || region.HighHz > nyquist {
		return false
	}
	return true
}

func (s *SpectralRepair) findRegionLocked(id RegionID) (markedRegion, bool) {
	for i := range s.regions {
		if s.regions[i].id == id {
			return s.regions[i], true
		}
	}
	return markedRegion{}, false
}

func (s *SpectralRepair) validatePlanLocked(plan RepairPlan) ([]Region, []string, error) {
	if len(plan.Regions) == 0 || !recognizedKinds(plan.Kinds) {
		return nil, nil, ErrEmptyPlan
	}
	if plan.Clip != s.clip.ID {
		return nil, nil, ErrForeignClip
	}
	if len(plan.Regions) > MaxRegions {
		return nil, nil, ErrRegionLimit
	}
	regions := append([]Region(nil), plan.Regions...)
	for _, region := range regions {
		if !validRegionForClip(region, s.clip) {
			return nil, nil, ErrInvalidRegion
		}
	}
	kinds := append([]string(nil), plan.Kinds...)
	return regions, kinds, nil
}

func (s *SpectralRepair) validatePreviewPlanLocked(plan RepairPlan) ([]Region, []string, error) {
	if len(plan.Regions) == 0 || !recognizedKinds(plan.Kinds) {
		return nil, nil, ErrEmptyPlan
	}
	if plan.Clip != s.clip.ID {
		return nil, nil, ErrForeignClip
	}
	if len(plan.Regions) > MaxRegions {
		return nil, nil, ErrRegionLimit
	}
	regions := append([]Region(nil), plan.Regions...)
	for _, region := range regions {
		if !validRegionShapeForClip(region, s.clip) {
			return nil, nil, ErrInvalidRegion
		}
	}
	if countIntervalSamples(mergeIntervals(regions)) > int64(MaxPreviewSeconds*s.clip.SampleRate) {
		return nil, nil, ErrPreviewTooLong
	}
	for _, region := range regions {
		if !validRegionForClip(region, s.clip) {
			return nil, nil, ErrInvalidRegion
		}
	}
	kinds := append([]string(nil), plan.Kinds...)
	return regions, kinds, nil
}

func (s *SpectralRepair) effectiveStrengthLocked(plan RepairPlan) float64 {
	if validStrength(plan.Strength) {
		return plan.Strength
	}
	return s.strength
}

func recognizedKinds(kinds []string) bool {
	if len(kinds) == 0 {
		return false
	}
	for _, kind := range kinds {
		if kind != KindClick && kind != KindHum {
			return false
		}
	}
	return true
}

func wantsKind(kinds []string, wanted string) bool {
	for _, kind := range kinds {
		if kind == wanted {
			return true
		}
	}
	return false
}

type sampleInterval struct {
	start int64
	end   int64
}

func mergeIntervals(regions []Region) []sampleInterval {
	all := make([]sampleInterval, len(regions))
	for i, region := range regions {
		all[i] = sampleInterval{start: region.StartSample, end: region.EndSample}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].start == all[j].start {
			return all[i].end < all[j].end
		}
		return all[i].start < all[j].start
	})
	merged := make([]sampleInterval, 0, len(all))
	for _, current := range all {
		if len(merged) == 0 || current.start > merged[len(merged)-1].end {
			merged = append(merged, current)
			continue
		}
		if current.end > merged[len(merged)-1].end {
			merged[len(merged)-1].end = current.end
		}
	}
	return merged
}

func countIntervalSamples(intervals []sampleInterval) int64 {
	var total int64
	for _, interval := range intervals {
		total += interval.end - interval.start
	}
	return total
}

func renderRepair(source []float64, sampleRate int, regions []Region, kinds []string, strength float64, noise NoiseProfile) []float64 {
	out := cloneSamples(source)
	union := mergeIntervals(regions)
	if wantsKind(kinds, KindClick) {
		applyClickRepair(out, source, union)
	}
	if wantsKind(kinds, KindHum) {
		applyHumRepair(out, sampleRate, regions, noise)
	}
	gain := 1.0 / (1.0 + strength)
	for _, interval := range union {
		for i := interval.start; i < interval.end; i++ {
			out[i] *= gain
		}
	}
	return out
}

func applyClickRepair(out, source []float64, union []sampleInterval) {
	if len(source) < 3 {
		return
	}
	click := detectClicksForIntervals(source, union)
	if len(click) == 0 {
		return
	}

	for start := 0; start < len(click); {
		end := start + 1
		for end < len(click) && click[end] == click[end-1]+1 {
			end++
		}
		first := click[start]
		last := click[end-1]
		left := first - 1
		right := last + 1
		if left < 0 && right >= len(source) {
			for i := first; i <= last; i++ {
				out[i] = 0
			}
		} else if left < 0 {
			value := source[right]
			for i := first; i <= last; i++ {
				out[i] = value
			}
		} else if right >= len(source) {
			value := source[left]
			for i := first; i <= last; i++ {
				out[i] = value
			}
		} else {
			leftValue := source[left]
			rightValue := source[right]
			span := float64(right - left)
			for i := first; i <= last; i++ {
				t := float64(i-left) / span
				out[i] = leftValue + (rightValue-leftValue)*t
			}
		}
		start = end
	}
}

func detectClicksForIntervals(samples []float64, intervals []sampleInterval) []int {
	if len(samples) < 2 {
		return nil
	}
	mark := make([]bool, len(samples))
	curvatures := make([]float64, 0)
	for _, interval := range intervals {
		from := interval.start
		if from < 0 {
			from = 0
		}
		to := interval.end
		if to > int64(len(samples)) {
			to = int64(len(samples))
		}
		for i := from; i < to; i++ {
			if i > 0 && i < int64(len(samples)-1) {
				curvatures = append(curvatures, math.Abs(samples[i]-(samples[i-1]+samples[i+1])/2))
			}
		}
	}
	threshold := clickCurvatureBase
	if len(curvatures) >= 5 {
		if baseline := percentileFloat(curvatures, 0.25); 6*baseline > threshold {
			threshold = 6 * baseline
		}
		if threshold > 0.5 {
			threshold = 0.5
		}
	}
	for _, interval := range intervals {
		from := interval.start
		if from < 0 {
			from = 0
		}
		to := interval.end
		if to > int64(len(samples)) {
			to = int64(len(samples))
		}
		for i := from; i < to; i++ {
			if i == 0 {
				if math.Abs(samples[0]-samples[1]) > threshold {
					mark[0] = true
				}
				continue
			}
			if i == int64(len(samples)-1) {
				if math.Abs(samples[i]-samples[i-1]) > threshold {
					mark[i] = true
				}
				continue
			}
			curvature := math.Abs(samples[i] - (samples[i-1]+samples[i+1])/2)
			if curvature <= threshold {
				continue
			}
			leftJump := math.Abs(samples[i] - samples[i-1])
			rightJump := math.Abs(samples[i] - samples[i+1])
			if leftJump > threshold && rightJump > threshold {
				mark[i] = true
			}
		}
	}
	clicks := make([]int, 0)
	for i := range mark {
		if mark[i] {
			clicks = append(clicks, i)
		}
	}
	return clicks
}

func hasClickInRegion(samples []float64, region Region) bool {
	start := region.StartSample
	end := region.EndSample
	intervals := []sampleInterval{{start: start, end: end}}
	return len(detectClicksForIntervals(samples, intervals)) > 0
}

func applyHumRepair(out []float64, sampleRate int, regions []Region, noise NoiseProfile) {
	if len(noise.Hums) == 0 {
		return
	}
	seen := make(map[uint64]struct{}, len(noise.Hums))
	for _, hz := range noise.Hums {
		key := math.Float64bits(hz)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		intervals := intervalsForHum(regions, hz)
		for _, interval := range intervals {
			analysisStart, analysisEnd := humAnalysisWindow(len(out), sampleRate, interval)
			amplitude, phase, ok := estimateTone(out, sampleRate, analysisStart, analysisEnd, hz)
			if !ok {
				continue
			}
			angular := 2 * math.Pi * hz / float64(sampleRate)
			for i := interval.start; i < interval.end; i++ {
				out[i] -= amplitude * math.Sin(angular*float64(i)+phase)
			}
		}
	}
}

func intervalsForHum(regions []Region, hz float64) []sampleInterval {
	matched := make([]Region, 0)
	for _, region := range regions {
		if hz >= region.LowHz && hz <= region.HighHz {
			matched = append(matched, region)
		}
	}
	return mergeIntervals(matched)
}

func estimateTone(samples []float64, sampleRate int, start, end int64, hz float64) (float64, float64, bool) {
	if end <= start {
		return 0, 0, false
	}
	mean := 0.0
	for i := start; i < end; i++ {
		mean += samples[i]
	}
	mean /= float64(end - start)

	angular := 2 * math.Pi * hz / float64(sampleRate)
	re, im := 0.0, 0.0
	for i := start; i < end; i++ {
		value := samples[i] - mean
		re += value * math.Cos(angular*float64(i))
		im += value * math.Sin(angular*float64(i))
	}
	n := float64(end - start)
	amplitude := 2 * math.Sqrt(re*re+im*im) / n
	phase := math.Atan2(re, im)
	return amplitude, phase, amplitude > 0
}

func hasHumInRegion(samples []float64, sampleRate int, region Region, noise NoiseProfile) bool {
	if len(noise.Hums) == 0 || region.EndSample <= region.StartSample {
		return false
	}
	analysisStart, analysisEnd := humAnalysisWindow(len(samples), sampleRate, sampleInterval{start: region.StartSample, end: region.EndSample})
	totalEnergy := 0.0
	mean := 0.0
	for i := analysisStart; i < analysisEnd; i++ {
		mean += samples[i]
	}
	mean /= float64(analysisEnd - analysisStart)
	for i := analysisStart; i < analysisEnd; i++ {
		delta := samples[i] - mean
		totalEnergy += delta * delta
	}
	if totalEnergy <= 1e-18 {
		return false
	}
	rms := math.Sqrt(totalEnergy / float64(analysisEnd-analysisStart))
	linearFloor := math.Pow(10, noise.FloorDB/20)
	minimumAmplitude := math.Max(0.005, 2*linearFloor)

	for _, hz := range noise.Hums {
		if hz < region.LowHz || hz > region.HighHz || hz <= 0 || hz >= float64(sampleRate)/2 {
			continue
		}
		amplitude, _, ok := estimateTone(samples, sampleRate, analysisStart, analysisEnd, hz)
		if !ok || amplitude <= minimumAmplitude {
			continue
		}
		if amplitude/rms >= humConcentration {
			return true
		}
	}
	return false
}

func humAnalysisWindow(sampleCount int, sampleRate int, interval sampleInterval) (int64, int64) {
	padding := int64(sampleRate / 10)
	if padding < 64 {
		padding = 64
	}
	start := interval.start - padding
	if start < 0 {
		start = 0
	}
	end := interval.end + padding
	if end > int64(sampleCount) {
		end = int64(sampleCount)
	}
	if end <= start {
		return interval.start, interval.end
	}
	return start, end
}

func percentileFloat(values []float64, fraction float64) float64 {
	if len(values) == 0 {
		return 0
	}
	copied := append([]float64(nil), values...)
	sort.Float64s(copied)
	if fraction <= 0 {
		return copied[0]
	}
	if fraction >= 1 {
		return copied[len(copied)-1]
	}
	index := int(fraction * float64(len(copied)-1))
	return copied[index]
}

func cloneSamples(samples []float64) []float64 {
	if samples == nil {
		return nil
	}
	return append([]float64(nil), samples...)
}

type decodedSnapshot struct {
	clip         *Clip
	current      []float64
	regions      []markedRegion
	nextRegionID RegionID
	strength     float64
	noise        NoiseProfile
	nextCommitID CommitID
	commitCount  int
	undos        int
	previews     int64
	evicted      int
	undoStack    []undoRecord
}

func decodeSnapshot(data []byte) (*decodedSnapshot, error) {
	var envelope snapshotEnvelope
	if err := decodeJSONStrict(data, &envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return nil, ErrBadSnapshot
	}
	expected, err := hex.DecodeString(envelope.Checksum)
	if err != nil || len(expected) != sha256.Size {
		return nil, ErrBadSnapshot
	}
	actual := sha256.Sum256(envelope.State)
	if subtle.ConstantTimeCompare(expected, actual[:]) != 1 {
		return nil, ErrBadSnapshot
	}

	var state snapshotState
	if err := decodeJSONStrict(envelope.State, &state); err != nil {
		return nil, ErrBadSnapshot
	}
	return validateSnapshotState(state)
}

func decodeJSONStrict(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing json value")
		}
		return err
	}
	return nil
}

func validateSnapshotState(state snapshotState) (*decodedSnapshot, error) {
	if !validStrength(state.Strength) || !validNoise(state.Noise) {
		return nil, ErrBadSnapshot
	}
	if state.CommitCount < 0 || state.NextCommitID != CommitID(state.CommitCount+1) ||
		state.Undos < 0 || state.Previews < 0 || state.Evicted < 0 {
		return nil, ErrBadSnapshot
	}
	if state.Evicted > state.CommitCount || len(state.UndoStack) > MaxUndoDepth {
		return nil, ErrBadSnapshot
	}

	result := &decodedSnapshot{
		strength:     state.Strength,
		noise:        NoiseProfile{FloorDB: state.Noise.FloorDB, Hums: append([]float64(nil), state.Noise.Hums...)},
		nextCommitID: state.NextCommitID,
		commitCount:  state.CommitCount,
		undos:        state.Undos,
		previews:     state.Previews,
		evicted:      state.Evicted,
		nextRegionID: state.NextRegionID,
	}

	if !state.HasClip {
		if len(state.ClipSamples) != 0 || len(state.Current) != 0 || len(state.Regions) != 0 || len(state.UndoStack) != 0 || state.CommitCount != 0 || state.Undos != 0 || state.Evicted != 0 {
			return nil, ErrBadSnapshot
		}
		if state.NextRegionID < 1 || state.NextRegionID != 1 {
			return nil, ErrBadSnapshot
		}
		result.nextRegionID = 1
		return result, nil
	}

	clip := Clip{ID: state.ClipID, SampleRate: state.SampleRate, Samples: state.ClipSamples}
	if !validClip(clip) || len(state.Current) != len(clip.Samples) {
		return nil, ErrBadSnapshot
	}
	if state.NextRegionID < 1 || len(state.Regions) > MaxRegions {
		return nil, ErrBadSnapshot
	}

	result.clip = &Clip{ID: clip.ID, SampleRate: clip.SampleRate, Samples: cloneSamples(clip.Samples)}
	result.current = cloneSamples(state.Current)
	result.regions = make([]markedRegion, len(state.Regions))
	seenRegions := make(map[RegionID]bool, len(state.Regions))
	maxRegionID := RegionID(0)
	for i, marked := range state.Regions {
		if marked.ID < 1 || seenRegions[marked.ID] || !validRegionForClip(marked.Region, result.clip) {
			return nil, ErrBadSnapshot
		}
		seenRegions[marked.ID] = true
		if marked.ID > maxRegionID {
			maxRegionID = marked.ID
		}
		result.regions[i] = markedRegion{id: marked.ID, region: marked.Region}
	}
	if state.NextRegionID <= maxRegionID {
		return nil, ErrBadSnapshot
	}

	result.undoStack = make([]undoRecord, len(state.UndoStack))
	previousID := CommitID(0)
	for i, commit := range state.UndoStack {
		if commit.ID <= previousID || commit.ID >= state.NextCommitID || len(commit.Before) != len(clip.Samples) {
			return nil, ErrBadSnapshot
		}
		previousID = commit.ID
		result.undoStack[i] = undoRecord{id: commit.ID, before: cloneSamples(commit.Before)}
	}
	if len(state.UndoStack)+state.Evicted+state.Undos != state.CommitCount {
		return nil, ErrBadSnapshot
	}
	return result, nil
}
