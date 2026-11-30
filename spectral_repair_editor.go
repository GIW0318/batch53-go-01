package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// SpectralRepair owns the marked regions and the commit history of one clip.
type SpectralRepair struct {
}

// NewSpectralRepair builds an empty editor.
func NewSpectralRepair() *SpectralRepair {
	return &SpectralRepair{}
}

// LoadClip replaces the working clip and clears the marking state.
func (s *SpectralRepair) LoadClip(clip Clip) error {
	return errNotImplemented
}

// AddRegion marks one span of the working clip.
func (s *SpectralRepair) AddRegion(region Region) (RegionID, error) {
	return 0, errNotImplemented
}

// RemoveRegion drops one mark without touching the committed audio.
func (s *SpectralRepair) RemoveRegion(id RegionID) error {
	return errNotImplemented
}

// Analyze inspects one region and returns the repair plan for it.
func (s *SpectralRepair) Analyze(region RegionID) (RepairPlan, error) {
	return RepairPlan{}, errNotImplemented
}

// Preview renders a plan without changing the committed audio.
func (s *SpectralRepair) Preview(plan RepairPlan) (Audio, error) {
	return Audio{}, errNotImplemented
}

// Commit applies a plan and records it for undo.
func (s *SpectralRepair) Commit(plan RepairPlan) (CommitID, error) {
	return 0, errNotImplemented
}

// Undo reverts the latest commit.
func (s *SpectralRepair) Undo(commit CommitID) error {
	return errNotImplemented
}

// SetNoiseProfile replaces the noise profile used by later commits.
func (s *SpectralRepair) SetNoiseProfile(profile NoiseProfile) error {
	return errNotImplemented
}

// SetStrength changes the repair strength used by later commits.
func (s *SpectralRepair) SetStrength(strength float64) error {
	return errNotImplemented
}

// Regions lists the marks of the working clip in insertion order.
func (s *SpectralRepair) Regions() []Region {
	return nil
}

// Current returns the committed audio of the working clip.
func (s *SpectralRepair) Current() Audio {
	return Audio{}
}

// Stats reports the editor counters.
func (s *SpectralRepair) Stats() RepairStats {
	return RepairStats{}
}

// Snapshot serialises the clip, regions, profile, commits and undo stack.
func (s *SpectralRepair) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the editor state from a snapshot payload.
func (s *SpectralRepair) Restore(data []byte) error {
	return errNotImplemented
}
