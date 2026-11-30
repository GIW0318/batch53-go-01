package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

type objectState struct {
	ObjectID    string    `json:"object_id"`
	Dataset     string    `json:"dataset"`
	Class       string    `json:"class"`
	StoredAt    time.Time `json:"stored_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	HoldIDs     []string  `json:"hold_ids"`
	Status      string    `json:"status"`
	LastReason  string    `json:"last_reason"`
	NextClass   string    `json:"next_class"`
	NextClassAt time.Time `json:"next_class_at"`
}

type holdState struct {
	ID       string    `json:"id"`
	ObjectID string    `json:"object_id"`
	Reason   string    `json:"reason"`
	PlacedAt time.Time `json:"placed_at"`
}

type snapshotPayload struct {
	Plans   map[string]int64 `json:"plans"`
	Objects []objectState    `json:"objects"`
	Holds   []holdState      `json:"holds"`
}

// RetentionHoldController owns retention plans, object classifications,
// legal holds and disposition records.
type RetentionHoldController struct {
	mu      sync.Mutex
	cfg     RetentionConfig
	plans   map[string]time.Duration
	objects map[string]*objectState
	holds   map[string]holdState
}

// NewRetentionHoldController builds an empty catalog with the given bounds.
func NewRetentionHoldController(cfg RetentionConfig) *RetentionHoldController {
	return &RetentionHoldController{
		cfg:     cfg,
		plans:   make(map[string]time.Duration),
		objects: make(map[string]*objectState),
		holds:   make(map[string]holdState),
	}
}

// RegisterPlan adds a retention plan for a dataset classification.
func (c *RetentionHoldController) RegisterPlan(plan RetentionPlan) error {
	class := strings.TrimSpace(plan.Class)
	if class == "" || plan.RetainFor <= 0 {
		return ErrInvalidPlan
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.plans[class]; ok {
		return ErrPlanExists
	}
	if c.cfg.MaxPlans > 0 && len(c.plans) >= c.cfg.MaxPlans {
		return ErrPlanLimit
	}
	c.plans[class] = plan.RetainFor
	return nil
}

// ExtendRetention moves every live object of the class forward.
func (c *RetentionHoldController) ExtendRetention(class string, extra time.Duration) error {
	class = strings.TrimSpace(class)
	c.mu.Lock()
	defer c.mu.Unlock()
	retain, ok := c.plans[class]
	if !ok {
		return ErrUnknownClass
	}
	if extra <= 0 {
		return ErrRetentionShrink
	}
	c.plans[class] = retain + extra
	for _, obj := range c.objects {
		if obj.Class == class && obj.Status != ObjectStatusDisposed {
			obj.ExpiresAt = obj.ExpiresAt.Add(extra)
		}
	}
	return nil
}

// ClassifyObject files one object under a registered retention class.
func (c *RetentionHoldController) ClassifyObject(dataset, objectID, class string, storedAt time.Time) error {
	dataset = strings.TrimSpace(dataset)
	objectID = strings.TrimSpace(objectID)
	class = strings.TrimSpace(class)
	if dataset == "" || objectID == "" || storedAt.IsZero() {
		return ErrInvalidObject
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	retain, ok := c.plans[class]
	if !ok {
		return ErrUnknownClass
	}
	if _, ok := c.objects[objectID]; ok {
		return ErrObjectExists
	}
	if c.cfg.MaxObjectsPerClass > 0 {
		count := 0
		for _, obj := range c.objects {
			if obj.Class == class {
				count++
			}
		}
		if count >= c.cfg.MaxObjectsPerClass {
			return ErrObjectLimit
		}
	}
	c.objects[objectID] = &objectState{
		ObjectID:  objectID,
		Dataset:   dataset,
		Class:     class,
		StoredAt:  storedAt,
		ExpiresAt: storedAt.Add(retain),
		Status:    ObjectStatusActive,
	}
	return nil
}

// Reclassify schedules a class change that takes effect at a later instant.
func (c *RetentionHoldController) Reclassify(objectID, class string, effectiveAt time.Time) error {
	class = strings.TrimSpace(class)
	c.mu.Lock()
	defer c.mu.Unlock()
	obj, ok := c.objects[objectID]
	if !ok {
		return ErrObjectNotFound
	}
	if _, ok := c.plans[class]; !ok {
		return ErrUnknownClass
	}
	if effectiveAt.IsZero() || !effectiveAt.After(obj.StoredAt) {
		return ErrInvalidReclass
	}
	obj.NextClass = class
	obj.NextClassAt = effectiveAt
	return nil
}

// DueDate reports the instant at which the object becomes eligible for
// disposition.
func (c *RetentionHoldController) DueDate(objectID string) (time.Time, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	obj, ok := c.objects[objectID]
	if !ok {
		return time.Time{}, false, ErrObjectNotFound
	}
	return c.dueAtLocked(obj, time.Now()), true, nil
}

// dueAtLocked resolves the effective due date at the given instant. Once a
// scheduled reclassification takes effect, the new plan takes over and the
// due date never moves earlier than the previously effective one.
func (c *RetentionHoldController) dueAtLocked(obj *objectState, now time.Time) time.Time {
	due := obj.ExpiresAt
	if obj.NextClass != "" && !now.Before(obj.NextClassAt) {
		if retain, ok := c.plans[obj.NextClass]; ok {
			if next := obj.NextClassAt.Add(retain); next.After(due) {
				due = next
			}
		}
	}
	return due
}

// PlaceHold freezes one object under a legal hold.
func (c *RetentionHoldController) PlaceHold(hold LegalHold) error {
	id := strings.TrimSpace(hold.ID)
	objectID := strings.TrimSpace(hold.ObjectID)
	reason := strings.TrimSpace(hold.Reason)
	if id == "" || objectID == "" || reason == "" {
		return ErrInvalidHold
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	obj, ok := c.objects[objectID]
	if !ok {
		return ErrObjectNotFound
	}
	if _, ok := c.holds[id]; ok {
		return ErrHoldExists
	}
	if c.cfg.MaxHolds > 0 && len(c.holds) >= c.cfg.MaxHolds {
		return ErrHoldLimit
	}
	c.holds[id] = holdState{ID: id, ObjectID: objectID, Reason: reason, PlacedAt: hold.PlacedAt}
	obj.HoldIDs = append(obj.HoldIDs, id)
	return nil
}

// ReleaseHold lifts one legal hold. The original due date is preserved.
func (c *RetentionHoldController) ReleaseHold(holdID string, at time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	hold, ok := c.holds[holdID]
	if !ok {
		return ErrHoldNotFound
	}
	delete(c.holds, holdID)
	if obj, ok := c.objects[hold.ObjectID]; ok {
		kept := obj.HoldIDs[:0]
		for _, id := range obj.HoldIDs {
			if id != holdID {
				kept = append(kept, id)
			}
		}
		if len(kept) == 0 {
			obj.HoldIDs = nil
		} else {
			obj.HoldIDs = kept
		}
	}
	return nil
}

// ScanDue lists the objects eligible for disposition at the given instant.
func (c *RetentionHoldController) ScanDue(now time.Time) ([]Disposition, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.objects))
	for id := range c.objects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []Disposition
	for _, id := range ids {
		obj := c.objects[id]
		if obj.Status == ObjectStatusDisposed {
			continue
		}
		if now.Before(c.dueAtLocked(obj, now)) {
			continue
		}
		entry := Disposition{ObjectID: obj.ObjectID, Class: obj.Class, At: now}
		if len(obj.HoldIDs) > 0 {
			entry.Outcome = DispositionBlockedHold
			entry.Reason = c.holds[obj.HoldIDs[0]].Reason
		} else {
			entry.Outcome = DispositionDisposed
		}
		out = append(out, entry)
	}
	return out, nil
}

// RecordDisposition persists the outcome of one disposal attempt.
func (c *RetentionHoldController) RecordDisposition(d Disposition) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	obj, ok := c.objects[d.ObjectID]
	if !ok {
		return ErrObjectNotFound
	}
	if d.Outcome != DispositionDisposed && d.Outcome != DispositionFailed {
		return ErrInvalidDisposition
	}
	if obj.Status == ObjectStatusDisposed {
		return ErrAlreadyDisposed
	}
	if d.Outcome == DispositionDisposed {
		if len(obj.HoldIDs) > 0 {
			return ErrObjectHeld
		}
		if d.At.Before(c.dueAtLocked(obj, d.At)) {
			return ErrInvalidDisposition
		}
		obj.Status = ObjectStatusDisposed
		obj.LastReason = d.Reason
		return nil
	}
	if strings.TrimSpace(d.Reason) == "" {
		return ErrInvalidDisposition
	}
	obj.Status = ObjectStatusFailed
	obj.LastReason = d.Reason
	return nil
}

// ObjectRecord returns the catalog entry of one object.
func (c *RetentionHoldController) ObjectRecord(objectID string) (ObjectRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	obj, ok := c.objects[objectID]
	if !ok {
		return ObjectRecord{}, false
	}
	rec := ObjectRecord{
		ObjectID:    obj.ObjectID,
		Dataset:     obj.Dataset,
		Class:       obj.Class,
		StoredAt:    obj.StoredAt,
		ExpiresAt:   obj.ExpiresAt,
		Status:      obj.Status,
		LastReason:  obj.LastReason,
		NextClass:   obj.NextClass,
		NextClassAt: obj.NextClassAt,
	}
	if len(obj.HoldIDs) > 0 {
		rec.HoldIDs = append([]string(nil), obj.HoldIDs...)
	}
	return rec, true
}

// Snapshot serialises plans, objects, holds and disposition state.
func (c *RetentionHoldController) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	payload := snapshotPayload{Plans: make(map[string]int64, len(c.plans))}
	for class, retain := range c.plans {
		payload.Plans[class] = int64(retain)
	}
	objIDs := make([]string, 0, len(c.objects))
	for id := range c.objects {
		objIDs = append(objIDs, id)
	}
	sort.Strings(objIDs)
	for _, id := range objIDs {
		obj := c.objects[id]
		payload.Objects = append(payload.Objects, *obj)
	}
	holdIDs := make([]string, 0, len(c.holds))
	for id := range c.holds {
		holdIDs = append(holdIDs, id)
	}
	sort.Strings(holdIDs)
	for _, id := range holdIDs {
		payload.Holds = append(payload.Holds, c.holds[id])
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if c.cfg.MaxSnapshotBytes > 0 && len(data) > c.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the catalog from a snapshot payload.
func (c *RetentionHoldController) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	plans := make(map[string]time.Duration, len(payload.Plans))
	for class, retain := range payload.Plans {
		if strings.TrimSpace(class) == "" || retain <= 0 {
			return ErrBadSnapshot
		}
		plans[class] = time.Duration(retain)
	}
	objects := make(map[string]*objectState, len(payload.Objects))
	for i := range payload.Objects {
		obj := payload.Objects[i]
		if obj.ObjectID == "" || obj.Dataset == "" || obj.Class == "" || obj.StoredAt.IsZero() {
			return ErrBadSnapshot
		}
		if _, ok := plans[obj.Class]; !ok {
			return ErrBadSnapshot
		}
		if obj.NextClass != "" {
			if _, ok := plans[obj.NextClass]; !ok {
				return ErrBadSnapshot
			}
		}
		switch obj.Status {
		case ObjectStatusActive, ObjectStatusFailed, ObjectStatusDisposed:
		default:
			return ErrBadSnapshot
		}
		if _, dup := objects[obj.ObjectID]; dup {
			return ErrBadSnapshot
		}
		objects[obj.ObjectID] = &obj
	}
	holds := make(map[string]holdState, len(payload.Holds))
	for _, hold := range payload.Holds {
		if hold.ID == "" || hold.ObjectID == "" || hold.Reason == "" {
			return ErrBadSnapshot
		}
		obj, ok := objects[hold.ObjectID]
		if !ok {
			return ErrBadSnapshot
		}
		if _, dup := holds[hold.ID]; dup {
			return ErrBadSnapshot
		}
		found := false
		for _, id := range obj.HoldIDs {
			if id == hold.ID {
				found = true
				break
			}
		}
		if !found {
			return ErrBadSnapshot
		}
		holds[hold.ID] = hold
	}
	for _, obj := range objects {
		for _, id := range obj.HoldIDs {
			if _, ok := holds[id]; !ok {
				return ErrBadSnapshot
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.plans = plans
	c.objects = objects
	c.holds = holds
	return nil
}
