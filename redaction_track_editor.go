package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

const snapshotVersion = 1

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

type occlusion struct {
	From time.Time
	To   time.Time
}

type trackData struct {
	id         TrackID
	clip       ClipID
	start      time.Time
	end        time.Time
	keyframes  []Keyframe
	occlusions []occlusion
	blur       float64
	reviewed   bool
}

// RedactionTrack owns the redaction paths of one editing session.
type RedactionTrack struct {
	mu        sync.RWMutex
	tracks    map[TrackID]*trackData
	order     []TrackID
	nextTrack int
	renders   int64
}

type snapshotOcclusion struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type snapshotTrack struct {
	ID         TrackID             `json:"id"`
	Clip       ClipID              `json:"clip"`
	Start      time.Time           `json:"start"`
	End        time.Time           `json:"end"`
	Keyframes  []Keyframe          `json:"keyframes"`
	Occlusions []snapshotOcclusion `json:"occlusions"`
	Blur       float64             `json:"blur"`
	Reviewed   bool                `json:"reviewed"`
}

type snapshotPayload struct {
	Version   int             `json:"version"`
	NextTrack int             `json:"next_track"`
	Renders   int64           `json:"renders"`
	Tracks    []snapshotTrack `json:"tracks"`
}

// NewRedactionTrack builds an empty editor.
func NewRedactionTrack() *RedactionTrack {
	return &RedactionTrack{
		tracks:    make(map[TrackID]*trackData),
		nextTrack: 1,
	}
}

// CreateTrack registers a new path for the given clip and window.
func (r *RedactionTrack) CreateTrack(clip ClipID, region Rect, start, end time.Time) (TrackID, error) {
	if strings.TrimSpace(string(clip)) == "" {
		return "", ErrInvalidClip
	}
	if !validRect(region) {
		return "", ErrInvalidRect
	}
	if !start.Before(end) {
		return "", ErrInvalidWindow
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.order) >= MaxTracks {
		return "", ErrTrackLimit
	}
	r.ensureLocked()
	id := r.nextIDLocked()
	track := &trackData{
		id:        id,
		clip:      clip,
		start:     start,
		end:       end,
		keyframes: []Keyframe{{At: start, Rect: region}},
		blur:      DefaultBlurRad,
	}
	r.tracks[id] = track
	r.order = append(r.order, id)
	return id, nil
}

// AddKeyframe appends a keyframe after the last one.
func (r *RedactionTrack) AddKeyframe(track TrackID, at time.Time, region Rect) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return err
	}
	if len(t.keyframes) >= MaxKeyframes {
		return ErrKeyframeLimit
	}
	if !validRect(region) {
		return ErrInvalidRect
	}
	if at.Before(t.start) || at.After(t.end) {
		return ErrOutOfRange
	}
	last := t.keyframes[len(t.keyframes)-1]
	if !at.After(last.At) {
		return ErrKeyframeOrder
	}

	t.keyframes = append(t.keyframes, Keyframe{At: at, Rect: region})
	t.reviewed = false
	return nil
}

// MoveKeyframe replaces the rectangle of an existing keyframe.
func (r *RedactionTrack) MoveKeyframe(track TrackID, index int, region Rect) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(t.keyframes) {
		return ErrBadIndex
	}
	if !validRect(region) {
		return ErrInvalidRect
	}

	t.keyframes[index].Rect = region
	t.reviewed = false
	return nil
}

// RemoveKeyframe drops one keyframe of a track.
func (r *RedactionTrack) RemoveKeyframe(track TrackID, index int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(t.keyframes) {
		return ErrBadIndex
	}
	if len(t.keyframes) == 1 {
		return ErrLastKeyframe
	}

	copy(t.keyframes[index:], t.keyframes[index+1:])
	t.keyframes = t.keyframes[:len(t.keyframes)-1]
	t.reviewed = false
	return nil
}

// SetBlur changes the blur radius of a track.
func (r *RedactionTrack) SetBlur(track TrackID, radius float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return err
	}
	if !validBlur(radius) {
		return ErrInvalidBlur
	}
	t.blur = radius
	return nil
}

// MarkOcclusion records a hidden interval of a track.
func (r *RedactionTrack) MarkOcclusion(track TrackID, from, to time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return err
	}
	if !from.Before(to) {
		return ErrInvalidOcclusion
	}
	if from.Before(t.start) || to.After(t.end) {
		return ErrOutOfRange
	}
	if len(t.occlusions) >= MaxOcclusions {
		return ErrOcclusionLimit
	}

	t.occlusions = append(t.occlusions, occlusion{From: from, To: to})
	return nil
}

// FrameAt reports the region of a track at one moment.
func (r *RedactionTrack) FrameAt(track TrackID, at time.Time) (Region, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return Region{}, false, err
	}
	region := regionAt(t, at)
	return region, region.Visible, nil
}

// Render applies one track to a frame.
func (r *RedactionTrack) Render(track TrackID, frame Frame) (Frame, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return Frame{}, err
	}
	if frame.Clip != t.clip {
		return Frame{}, ErrForeignClip
	}
	if frame.At.Before(t.start) || frame.At.After(t.end) {
		return Frame{}, ErrOutOfRange
	}

	region := regionAt(t, frame.At)
	frame.Region = region
	frame.Blurred = region.Visible
	if region.Visible {
		r.renders++
	}
	return frame, nil
}

// RenderClip merges every active track of a clip into one frame.
func (r *RedactionTrack) RenderClip(clip ClipID, frame Frame) (Frame, error) {
	if strings.TrimSpace(string(clip)) == "" {
		return Frame{}, ErrInvalidClip
	}
	if frame.Clip != "" && frame.Clip != clip {
		return Frame{}, ErrForeignClip
	}
	frame.Clip = clip

	r.mu.Lock()
	defer r.mu.Unlock()

	var (
		hit     bool
		result  Region
		minX    float64
		minY    float64
		maxX    float64
		maxY    float64
		firstID TrackID
	)
	for _, id := range r.order {
		t := r.tracks[id]
		if t == nil || t.clip != clip {
			continue
		}
		region := regionAt(t, frame.At)
		if !region.Visible {
			continue
		}
		if !hit {
			hit = true
			firstID = region.Track
			minX, minY = region.Rect.X, region.Rect.Y
			maxX = region.Rect.X + region.Rect.W
			maxY = region.Rect.Y + region.Rect.H
			result.BlurRadius = region.BlurRadius
			continue
		}
		minX = math.Min(minX, region.Rect.X)
		minY = math.Min(minY, region.Rect.Y)
		maxX = math.Max(maxX, region.Rect.X+region.Rect.W)
		maxY = math.Max(maxY, region.Rect.Y+region.Rect.H)
		result.BlurRadius = math.Max(result.BlurRadius, region.BlurRadius)
	}

	if !hit {
		frame.Region = Region{}
		frame.Blurred = false
		return frame, nil
	}
	result.Track = firstID
	result.Rect = Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
	result.Visible = true
	frame.Region = result
	frame.Blurred = true
	r.renders++
	return frame, nil
}

// Review marks a track as checked by a reviewer.
func (r *RedactionTrack) Review(track TrackID, reviewer string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return err
	}
	reviewer = strings.TrimSpace(reviewer)
	if reviewer == "" {
		return ErrReviewerRequired
	}
	t.reviewed = true
	return nil
}

// Keyframes lists the keyframes of a track in time order.
func (r *RedactionTrack) Keyframes(track TrackID) ([]Keyframe, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	t, err := r.trackLocked(track)
	if err != nil {
		return nil, err
	}
	out := make([]Keyframe, len(t.keyframes))
	copy(out, t.keyframes)
	return out, nil
}

// Stats reports the editor counters.
func (r *RedactionTrack) Stats() TrackStats {
	r.mu.RLock()
	defer r.mu.RUnlock()

	stats := TrackStats{Tracks: len(r.order), Renders: r.renders}
	for _, id := range r.order {
		t := r.tracks[id]
		if t == nil {
			continue
		}
		stats.Keyframes += len(t.keyframes)
		stats.Occlusions += len(t.occlusions)
		if t.reviewed {
			stats.Reviewed++
		}
	}
	stats.PendingReview = stats.Tracks - stats.Reviewed
	return stats
}

// Snapshot serialises tracks, keyframes, occlusions and review marks.
func (r *RedactionTrack) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	nextTrack := r.nextTrack
	if nextTrack < 1 {
		nextTrack = 1
	}
	payload := snapshotPayload{
		Version:   snapshotVersion,
		NextTrack: nextTrack,
		Renders:   r.renders,
		Tracks:    make([]snapshotTrack, 0, len(r.order)),
	}
	for _, id := range r.order {
		t := r.tracks[id]
		if t == nil {
			continue
		}
		snap := snapshotTrack{
			ID:         t.id,
			Clip:       t.clip,
			Start:      t.start,
			End:        t.end,
			Keyframes:  make([]Keyframe, len(t.keyframes)),
			Occlusions: make([]snapshotOcclusion, len(t.occlusions)),
			Blur:       t.blur,
			Reviewed:   t.reviewed,
		}
		copy(snap.Keyframes, t.keyframes)
		for i, occl := range t.occlusions {
			snap.Occlusions[i] = snapshotOcclusion{From: occl.From, To: occl.To}
		}
		payload.Tracks = append(payload.Tracks, snap)
	}
	return json.Marshal(payload)
}

// Restore replaces the editor state from a snapshot payload.
func (r *RedactionTrack) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	tracks, order, err := restorePayload(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.tracks = tracks
	r.order = order
	r.nextTrack = payload.NextTrack
	r.renders = payload.Renders
	return nil
}

func (r *RedactionTrack) nextIDLocked() TrackID {
	for {
		id := TrackID(fmt.Sprintf("track-%d", r.nextTrack))
		r.nextTrack++
		if _, exists := r.tracks[id]; !exists {
			return id
		}
	}
}

func (r *RedactionTrack) ensureLocked() {
	if r.tracks == nil {
		r.tracks = make(map[TrackID]*trackData)
	}
	if r.nextTrack < 1 {
		r.nextTrack = 1
	}
}

func (r *RedactionTrack) trackLocked(id TrackID) (*trackData, error) {
	t, ok := r.tracks[id]
	if !ok || t == nil {
		return nil, ErrUnknownTrack
	}
	return t, nil
}

func validRect(rect Rect) bool {
	if math.IsNaN(rect.X) || math.IsNaN(rect.Y) || math.IsNaN(rect.W) || math.IsNaN(rect.H) {
		return false
	}
	if math.IsInf(rect.X, 0) || math.IsInf(rect.Y, 0) || math.IsInf(rect.W, 0) || math.IsInf(rect.H, 0) {
		return false
	}
	return rect.W > 0 && rect.H > 0
}

func validBlur(radius float64) bool {
	return !math.IsNaN(radius) && !math.IsInf(radius, 0) && radius > 0 && radius <= MaxBlurRadius
}

func regionAt(t *trackData, at time.Time) Region {
	if at.Before(t.start) || at.After(t.end) || isOccluded(t, at) {
		return Region{}
	}

	keyframes := t.keyframes
	if len(keyframes) == 0 {
		return Region{}
	}

	result := Region{Track: t.id, BlurRadius: t.blur, Visible: true}
	if len(keyframes) == 1 || !at.After(keyframes[0].At) {
		result.Rect = keyframes[0].Rect
		return result
	}
	last := keyframes[len(keyframes)-1]
	if !at.Before(last.At) {
		result.Rect = last.Rect
		return result
	}

	index := sort.Search(len(keyframes), func(i int) bool {
		return !keyframes[i].At.Before(at)
	})
	before := keyframes[index-1]
	after := keyframes[index]
	fraction := float64(at.Sub(before.At)) / float64(after.At.Sub(before.At))
	result.Rect = Rect{
		X: before.Rect.X + (after.Rect.X-before.Rect.X)*fraction,
		Y: before.Rect.Y + (after.Rect.Y-before.Rect.Y)*fraction,
		W: before.Rect.W + (after.Rect.W-before.Rect.W)*fraction,
		H: before.Rect.H + (after.Rect.H-before.Rect.H)*fraction,
	}
	return result
}

func isOccluded(t *trackData, at time.Time) bool {
	for _, occl := range t.occlusions {
		if !at.Before(occl.From) && !at.After(occl.To) {
			return true
		}
	}
	return false
}

func restorePayload(payload snapshotPayload) (map[TrackID]*trackData, []TrackID, error) {
	if payload.Version != snapshotVersion || payload.NextTrack < 1 || payload.Renders < 0 {
		return nil, nil, ErrBadSnapshot
	}
	if len(payload.Tracks) > MaxTracks {
		return nil, nil, ErrBadSnapshot
	}

	tracks := make(map[TrackID]*trackData, len(payload.Tracks))
	order := make([]TrackID, 0, len(payload.Tracks))
	for _, snap := range payload.Tracks {
		if snap.ID == "" {
			return nil, nil, ErrBadSnapshot
		}
		if _, duplicate := tracks[snap.ID]; duplicate {
			return nil, nil, ErrBadSnapshot
		}
		if strings.TrimSpace(string(snap.Clip)) == "" || !snap.Start.Before(snap.End) || !validBlur(snap.Blur) {
			return nil, nil, ErrBadSnapshot
		}
		if len(snap.Keyframes) == 0 || len(snap.Keyframes) > MaxKeyframes || len(snap.Occlusions) > MaxOcclusions {
			return nil, nil, ErrBadSnapshot
		}
		keyframes := make([]Keyframe, len(snap.Keyframes))
		for i, keyframe := range snap.Keyframes {
			if !validRect(keyframe.Rect) || keyframe.At.Before(snap.Start) || keyframe.At.After(snap.End) {
				return nil, nil, ErrBadSnapshot
			}
			if i > 0 && !keyframe.At.After(snap.Keyframes[i-1].At) {
				return nil, nil, ErrBadSnapshot
			}
			keyframes[i] = keyframe
		}

		occlusions := make([]occlusion, len(snap.Occlusions))
		for i, occl := range snap.Occlusions {
			if !occl.From.Before(occl.To) || occl.From.Before(snap.Start) || occl.To.After(snap.End) {
				return nil, nil, ErrBadSnapshot
			}
			occlusions[i] = occlusion{From: occl.From, To: occl.To}
		}

		tracks[snap.ID] = &trackData{
			id:         snap.ID,
			clip:       snap.Clip,
			start:      snap.Start,
			end:        snap.End,
			keyframes:  keyframes,
			occlusions: occlusions,
			blur:       snap.Blur,
			reviewed:   snap.Reviewed,
		}
		order = append(order, snap.ID)
	}
	return tracks, order, nil
}
