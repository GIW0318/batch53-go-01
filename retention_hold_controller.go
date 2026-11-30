package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidPlan        = errors.New("invalid retention plan")
	ErrPlanExists         = errors.New("retention plan already registered")
	ErrPlanLimit          = errors.New("retention plan limit reached")
	ErrUnknownClass       = errors.New("unknown retention class")
	ErrInvalidObject      = errors.New("invalid object")
	ErrObjectExists       = errors.New("object already classified")
	ErrObjectLimit        = errors.New("object limit for class reached")
	ErrObjectNotFound     = errors.New("object not found")
	ErrInvalidHold        = errors.New("invalid legal hold")
	ErrHoldExists         = errors.New("legal hold already exists")
	ErrHoldLimit          = errors.New("legal hold limit reached")
	ErrHoldNotFound       = errors.New("legal hold not found")
	ErrRetentionShrink    = errors.New("retention may only be extended")
	ErrInvalidReclass     = errors.New("invalid reclassification")
	ErrObjectHeld         = errors.New("object is under legal hold")
	ErrAlreadyDisposed    = errors.New("object already disposed")
	ErrInvalidDisposition = errors.New("invalid disposition record")
	ErrSnapshotTooLarge   = errors.New("snapshot exceeds size limit")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	DispositionDisposed    = "disposed"
	DispositionBlockedHold = "blocked_hold"
	DispositionFailed      = "failed"

	ObjectStatusActive   = "active"
	ObjectStatusFailed   = "failed"
	ObjectStatusDisposed = "disposed"
)

// RetentionConfig bounds the catalog owned by the controller. A zero value
// disables the corresponding limit.
type RetentionConfig struct {
	MaxPlans           int
	MaxObjectsPerClass int
	MaxHolds           int
	MaxSnapshotBytes   int
}

// RetentionPlan maps a dataset classification to a retention duration.
type RetentionPlan struct {
	Class     string
	RetainFor time.Duration
}

// LegalHold freezes the disposition of one object for a stated reason.
type LegalHold struct {
	ID       string
	ObjectID string
	Reason   string
	PlacedAt time.Time
}

// ObjectRecord is the catalog view of one stored object.
type ObjectRecord struct {
	ObjectID    string
	Dataset     string
	Class       string
	StoredAt    time.Time
	ExpiresAt   time.Time
	HoldIDs     []string
	Status      string
	LastReason  string
	NextClass   string
	NextClassAt time.Time
}

// Disposition is one entry of a due scan or one recorded disposal outcome.
type Disposition struct {
	ObjectID string
	Class    string
	Outcome  string
	Reason   string
	At       time.Time
}

// RetentionHoldController owns retention plans, object classifications,
// legal holds and disposition records.
type RetentionHoldController struct {
	cfg RetentionConfig
}

// NewRetentionHoldController builds an empty catalog with the given bounds.
func NewRetentionHoldController(cfg RetentionConfig) *RetentionHoldController {
	return &RetentionHoldController{cfg: cfg}
}

// RegisterPlan adds a retention plan for a dataset classification.
func (c *RetentionHoldController) RegisterPlan(plan RetentionPlan) error {
	return errNotImplemented
}

// ExtendRetention moves every live object of the class forward.
func (c *RetentionHoldController) ExtendRetention(class string, extra time.Duration) error {
	return errNotImplemented
}

// ClassifyObject files one object under a registered retention class.
func (c *RetentionHoldController) ClassifyObject(dataset, objectID, class string, storedAt time.Time) error {
	return errNotImplemented
}

// Reclassify schedules a class change that takes effect at a later instant.
func (c *RetentionHoldController) Reclassify(objectID, class string, effectiveAt time.Time) error {
	return errNotImplemented
}

// DueDate reports the instant at which the object becomes eligible for
// disposition.
func (c *RetentionHoldController) DueDate(objectID string) (time.Time, bool, error) {
	return time.Time{}, false, errNotImplemented
}

// PlaceHold freezes one object under a legal hold.
func (c *RetentionHoldController) PlaceHold(hold LegalHold) error {
	return errNotImplemented
}

// ReleaseHold lifts one legal hold. The original due date is preserved.
func (c *RetentionHoldController) ReleaseHold(holdID string, at time.Time) error {
	return errNotImplemented
}

// ScanDue lists the objects eligible for disposition at the given instant.
func (c *RetentionHoldController) ScanDue(now time.Time) ([]Disposition, error) {
	return nil, errNotImplemented
}

// RecordDisposition persists the outcome of one disposal attempt.
func (c *RetentionHoldController) RecordDisposition(d Disposition) error {
	return errNotImplemented
}

// ObjectRecord returns the catalog entry of one object.
func (c *RetentionHoldController) ObjectRecord(objectID string) (ObjectRecord, bool) {
	return ObjectRecord{}, false
}

// Snapshot serialises plans, objects, holds and disposition state.
func (c *RetentionHoldController) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the catalog from a snapshot payload.
func (c *RetentionHoldController) Restore(data []byte) error {
	return errNotImplemented
}
