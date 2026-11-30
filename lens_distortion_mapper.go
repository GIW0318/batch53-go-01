package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// DistortionMapper owns the calibration profiles and the warp map cache.
type DistortionMapper struct {
}

// NewDistortionMapper builds an empty mapper.
func NewDistortionMapper() *DistortionMapper {
	return &DistortionMapper{}
}

// SetNow injects the clock used for calibration expiry.
func (d *DistortionMapper) SetNow(now time.Time) {
}

// AddProfile registers one lens and zoom calibration step.
func (d *DistortionMapper) AddProfile(profile LensProfile) error {
	return errNotImplemented
}

// SelectProfile picks the profile that serves the requested zoom.
func (d *DistortionMapper) SelectProfile(lens string, zoom float64) (ProfileID, error) {
	return 0, errNotImplemented
}

// ActiveProfile reports the profile currently used for application.
func (d *DistortionMapper) ActiveProfile() (ProfileID, bool) {
	return 0, false
}

// SetOutput changes the output resolution.
func (d *DistortionMapper) SetOutput(size Size) error {
	return errNotImplemented
}

// SetCropMode changes the edge handling mode.
func (d *DistortionMapper) SetCropMode(mode CropMode) error {
	return errNotImplemented
}

// BuildMap returns the warp map of a profile at the configured output size.
func (d *DistortionMapper) BuildMap(profile ProfileID) (WarpMap, error) {
	return WarpMap{}, errNotImplemented
}

// Apply undistorts one frame with the active profile.
func (d *DistortionMapper) Apply(frame Frame) (Frame, error) {
	return Frame{}, errNotImplemented
}

// UndistortPoint maps an output pixel to its source pixel.
func (d *DistortionMapper) UndistortPoint(p Point) (Point, error) {
	return Point{}, errNotImplemented
}

// ProjectPoint maps a source pixel back to the output pixel.
func (d *DistortionMapper) ProjectPoint(p Point) (Point, error) {
	return Point{}, errNotImplemented
}

// Invalidate drops every cached map of a profile.
func (d *DistortionMapper) Invalidate(profile ProfileID) error {
	return errNotImplemented
}

// SetCacheLimit bounds the number of cached warp maps.
func (d *DistortionMapper) SetCacheLimit(n int) error {
	return errNotImplemented
}

// MapStats reports the profile and cache counters.
func (d *DistortionMapper) MapStats() MapStats {
	return MapStats{}
}

// Snapshot serialises profiles, selection, output and cached map keys.
func (d *DistortionMapper) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the mapper state from a snapshot payload.
func (d *DistortionMapper) Restore(data []byte) error {
	return errNotImplemented
}
