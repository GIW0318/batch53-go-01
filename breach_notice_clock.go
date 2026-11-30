package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidEvent            = errors.New("invalid breach event")
	ErrEventExists             = errors.New("breach event already registered")
	ErrEventNotFound           = errors.New("breach event not found")
	ErrInvalidRule             = errors.New("invalid jurisdiction rule")
	ErrRuleExists              = errors.New("jurisdiction rule already registered")
	ErrUnknownJurisdiction     = errors.New("unknown jurisdiction")
	ErrJurisdictionLimit       = errors.New("jurisdiction limit reached")
	ErrInvalidSubject          = errors.New("invalid affected subject")
	ErrSubjectLimit            = errors.New("affected subject limit reached")
	ErrJurisdictionNotAffected = errors.New("jurisdiction has no affected subject")
	ErrInvalidExemption        = errors.New("invalid exemption")
	ErrExemptionBasis          = errors.New("exemption basis required")
	ErrExemptionExists         = errors.New("active exemption already exists")
	ErrInvalidNotice           = errors.New("invalid notice record")
	ErrNoticeExists            = errors.New("notice already recorded")
	ErrNoticeLimit             = errors.New("notice record limit reached")
	ErrSnapshotTooLarge        = errors.New("snapshot exceeds size limit")
	ErrBadSnapshot             = errors.New("malformed snapshot payload")
)

const (
	StatePending = "pending"
	StateExempt  = "exempt"
	StateOnTime  = "on_time"
	StateLate    = "late"
	StateOverdue = "overdue"
)

// ClockConfig bounds the registers owned by the clock. A zero value disables
// the corresponding limit.
type ClockConfig struct {
	MaxJurisdictions int
	MaxSubjects      int
	MaxNotices       int
	MaxSnapshotBytes int
}

// BreachEvent is one incident that starts every jurisdiction clock.
type BreachEvent struct {
	ID          string
	AwarenessAt time.Time
	Severity    string
}

// JurisdictionRule describes the notice window of one jurisdiction.
type JurisdictionRule struct {
	ID         string
	LimitHours int
	Holidays   []string
}

// NoticeStatus is the per-jurisdiction state of one breach event.
type NoticeStatus struct {
	Event        string
	Jurisdiction string
	Deadline     time.Time
	State        string
	Notified     bool
	NotifiedAt   time.Time
	ExemptUntil  time.Time
	Basis        string
}

// BreachNoticeClock tracks notice deadlines and completion per jurisdiction.
type BreachNoticeClock struct {
	cfg ClockConfig
}

// NewBreachNoticeClock builds an empty clock with the given bounds.
func NewBreachNoticeClock(cfg ClockConfig) *BreachNoticeClock {
	return &BreachNoticeClock{cfg: cfg}
}

// RegisterEvent opens a breach incident and fixes its awareness instant.
func (c *BreachNoticeClock) RegisterEvent(event BreachEvent) error {
	return errNotImplemented
}

// RegisterJurisdiction adds the notice window of one jurisdiction.
func (c *BreachNoticeClock) RegisterJurisdiction(rule JurisdictionRule) error {
	return errNotImplemented
}

// Deadline reports the notice deadline of one jurisdiction for one event.
func (c *BreachNoticeClock) Deadline(eventID, jurisdiction string) (time.Time, error) {
	return time.Time{}, errNotImplemented
}

// RegisterSubject records affected subjects and returns the distinct total of
// the event.
func (c *BreachNoticeClock) RegisterSubject(eventID, subjectID string, jurisdictions []string) (int, error) {
	return 0, errNotImplemented
}

// AffectedCount reports the distinct number of affected subjects of an event.
func (c *BreachNoticeClock) AffectedCount(eventID string) (int, error) {
	return 0, errNotImplemented
}

// RequestExemption attaches an evidenced exemption to one jurisdiction.
func (c *BreachNoticeClock) RequestExemption(eventID, jurisdiction, basis string, expiresAt time.Time) error {
	return errNotImplemented
}

// RecordNotice records the completion instant of one jurisdiction notice.
func (c *BreachNoticeClock) RecordNotice(eventID, jurisdiction string, at time.Time) error {
	return errNotImplemented
}

// Status reports one jurisdiction state as seen at the given instant.
func (c *BreachNoticeClock) Status(eventID, jurisdiction string, at time.Time) (NoticeStatus, bool) {
	return NoticeStatus{}, false
}

// Overdue lists every unnotified jurisdiction past its deadline.
func (c *BreachNoticeClock) Overdue(now time.Time) ([]NoticeStatus, error) {
	return nil, errNotImplemented
}

// Escalate raises the severity of an event without moving its deadlines.
func (c *BreachNoticeClock) Escalate(eventID string, at time.Time) error {
	return errNotImplemented
}

// Snapshot serialises rules, events, subjects, exemptions and notices.
func (c *BreachNoticeClock) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the clock registers from a snapshot payload.
func (c *BreachNoticeClock) Restore(data []byte) error {
	return errNotImplemented
}
