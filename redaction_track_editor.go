package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidClip      = errors.New("invalid clip identifier")
	ErrInvalidRect      = errors.New("invalid region rectangle")
	ErrInvalidWindow    = errors.New("invalid track time window")
	ErrUnknownTrack     = errors.New("unknown redaction track")
	ErrTrackLimit       = errors.New("track limit reached")
	ErrKeyframeLimit    = errors.New("keyframe limit reached")
	ErrKeyframeOrder    = errors.New("keyframe time is not strictly increasing")
	ErrOutOfRange       = errors.New("time outside the track window")
	ErrBadIndex         = errors.New("keyframe index out of range")
	ErrLastKeyframe     = errors.New("the only keyframe cannot be removed")
	ErrInvalidBlur      = errors.New("invalid blur radius")
	ErrOcclusionLimit   = errors.New("occlusion interval limit reached")
	ErrInvalidOcclusion = errors.New("invalid occlusion interval")
	ErrForeignClip      = errors.New("frame belongs to another clip")
	ErrReviewerRequired = errors.New("reviewer name is required")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Hard limits of the editor.
const (
	MaxTracks      = 64
	MaxKeyframes   = 32
	MaxOcclusions  = 8
	MaxBlurRadius  = 64.0
	DefaultBlurRad = 8.0
)

// ClipID identifies the source clip of a track.
type ClipID string

// TrackID identifies a redaction track.
type TrackID string

// Rect is an axis aligned region in pixel coordinates.
type Rect struct {
	X float64
	Y float64
	W float64
	H float64
}

// Region is the redaction result for one moment of a track.
type Region struct {
	Track      TrackID
	Rect       Rect
	BlurRadius float64
	Visible    bool
}

// Frame is one video frame travelling through the editor.
type Frame struct {
	Clip    ClipID
	At      time.Time
	Width   int
	Height  int
	Region  Region
	Blurred bool
}

// Keyframe is one anchored region inside a track path.
type Keyframe struct {
	At   time.Time
	Rect Rect
}

// TrackStats reports the editor counters.
type TrackStats struct {
	Tracks        int
	Keyframes     int
	Occlusions    int
	Reviewed      int
	PendingReview int
	Renders       int64
}

// RedactionTrack owns the redaction paths of one editing session.
type RedactionTrack struct {
}

// NewRedactionTrack builds an empty editor.
func NewRedactionTrack() *RedactionTrack {
	return &RedactionTrack{}
}

// CreateTrack registers a new path for the given clip and window.
func (r *RedactionTrack) CreateTrack(clip ClipID, region Rect, start, end time.Time) (TrackID, error) {
	return "", errNotImplemented
}

// AddKeyframe appends a keyframe after the last one.
func (r *RedactionTrack) AddKeyframe(track TrackID, at time.Time, region Rect) error {
	return errNotImplemented
}

// MoveKeyframe replaces the rectangle of an existing keyframe.
func (r *RedactionTrack) MoveKeyframe(track TrackID, index int, region Rect) error {
	return errNotImplemented
}

// RemoveKeyframe drops one keyframe of a track.
func (r *RedactionTrack) RemoveKeyframe(track TrackID, index int) error {
	return errNotImplemented
}

// SetBlur changes the blur radius of a track.
func (r *RedactionTrack) SetBlur(track TrackID, radius float64) error {
	return errNotImplemented
}

// MarkOcclusion records a hidden interval of a track.
func (r *RedactionTrack) MarkOcclusion(track TrackID, from, to time.Time) error {
	return errNotImplemented
}

// FrameAt reports the region of a track at one moment.
func (r *RedactionTrack) FrameAt(track TrackID, at time.Time) (Region, bool, error) {
	return Region{}, false, errNotImplemented
}

// Render applies one track to a frame.
func (r *RedactionTrack) Render(track TrackID, frame Frame) (Frame, error) {
	return Frame{}, errNotImplemented
}

// RenderClip merges every active track of a clip into one frame.
func (r *RedactionTrack) RenderClip(clip ClipID, frame Frame) (Frame, error) {
	return Frame{}, errNotImplemented
}

// Review marks a track as checked by a reviewer.
func (r *RedactionTrack) Review(track TrackID, reviewer string) error {
	return errNotImplemented
}

// Keyframes lists the keyframes of a track in time order.
func (r *RedactionTrack) Keyframes(track TrackID) ([]Keyframe, error) {
	return nil, errNotImplemented
}

// Stats reports the editor counters.
func (r *RedactionTrack) Stats() TrackStats {
	return TrackStats{}
}

// Snapshot serialises tracks, keyframes, occlusions and review marks.
func (r *RedactionTrack) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the editor state from a snapshot payload.
func (r *RedactionTrack) Restore(data []byte) error {
	return errNotImplemented
}
