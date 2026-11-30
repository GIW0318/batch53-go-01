package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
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

	snapshotVersion = 1
	dateLayout      = "2006-01-02"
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

type ruleRecord struct {
	id         string
	limitHours int
	holidays   map[string]struct{}
}

type eventRecord struct {
	id          string
	awarenessAt time.Time
	severity    string
	escalated   bool
	escalatedAt time.Time
}

type exemptionRecord struct {
	expiresAt time.Time
	basis     string
}

type noticeRecord struct {
	at time.Time
}

type clockState struct {
	rules       map[string]ruleRecord
	events      map[string]eventRecord
	subjects    map[string]map[string]map[string]struct{}
	affected    map[string]map[string]struct{}
	exemptions  map[string]map[string]exemptionRecord
	notices     map[string]map[string]noticeRecord
	subjectSize int
	noticeSize  int
}

// BreachNoticeClock tracks notice deadlines and completion per jurisdiction.
type BreachNoticeClock struct {
	mu  sync.RWMutex
	cfg ClockConfig
	clockState
}

// NewBreachNoticeClock builds an empty clock with the given bounds.
func NewBreachNoticeClock(cfg ClockConfig) *BreachNoticeClock {
	return &BreachNoticeClock{
		cfg:        cfg,
		clockState: newClockState(),
	}
}

func newClockState() clockState {
	return clockState{
		rules:      make(map[string]ruleRecord),
		events:     make(map[string]eventRecord),
		subjects:   make(map[string]map[string]map[string]struct{}),
		affected:   make(map[string]map[string]struct{}),
		exemptions: make(map[string]map[string]exemptionRecord),
		notices:    make(map[string]map[string]noticeRecord),
	}
}

func (c *BreachNoticeClock) ensureStateLocked() {
	if c.rules == nil {
		c.rules = make(map[string]ruleRecord)
	}
	if c.events == nil {
		c.events = make(map[string]eventRecord)
	}
	if c.subjects == nil {
		c.subjects = make(map[string]map[string]map[string]struct{})
	}
	if c.affected == nil {
		c.affected = make(map[string]map[string]struct{})
	}
	if c.exemptions == nil {
		c.exemptions = make(map[string]map[string]exemptionRecord)
	}
	if c.notices == nil {
		c.notices = make(map[string]map[string]noticeRecord)
	}
}

// RegisterEvent opens a breach incident and fixes its awareness instant.
func (c *BreachNoticeClock) RegisterEvent(event BreachEvent) error {
	id := strings.TrimSpace(event.ID)
	if id == "" || event.AwarenessAt.IsZero() {
		return ErrInvalidEvent
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureStateLocked()

	if _, exists := c.events[id]; exists {
		return ErrEventExists
	}
	c.events[id] = eventRecord{
		id:          id,
		awarenessAt: event.AwarenessAt,
		severity:    strings.TrimSpace(event.Severity),
	}
	return nil
}

// RegisterJurisdiction adds the notice window of one jurisdiction.
func (c *BreachNoticeClock) RegisterJurisdiction(rule JurisdictionRule) error {
	id := strings.TrimSpace(rule.ID)
	if id == "" || rule.LimitHours <= 0 {
		return ErrInvalidRule
	}

	holidays := make(map[string]struct{}, len(rule.Holidays))
	for _, holiday := range rule.Holidays {
		holiday = strings.TrimSpace(holiday)
		if _, err := time.Parse(dateLayout, holiday); err != nil {
			return ErrInvalidRule
		}
		holidays[holiday] = struct{}{}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureStateLocked()

	if _, exists := c.rules[id]; exists {
		return ErrRuleExists
	}
	if c.cfg.MaxJurisdictions > 0 && len(c.rules) >= c.cfg.MaxJurisdictions {
		return ErrJurisdictionLimit
	}
	c.rules[id] = ruleRecord{
		id:         id,
		limitHours: rule.LimitHours,
		holidays:   holidays,
	}
	return nil
}

// Deadline reports the notice deadline of one jurisdiction for one event.
func (c *BreachNoticeClock) Deadline(eventID, jurisdiction string) (time.Time, error) {
	eventID = strings.TrimSpace(eventID)
	jurisdiction = strings.TrimSpace(jurisdiction)

	c.mu.RLock()
	defer c.mu.RUnlock()

	event, ok := c.events[eventID]
	if !ok {
		return time.Time{}, ErrEventNotFound
	}
	rule, ok := c.rules[jurisdiction]
	if !ok {
		return time.Time{}, ErrUnknownJurisdiction
	}
	return noticeDeadline(event, rule), nil
}

func noticeDeadline(event eventRecord, rule ruleRecord) time.Time {
	deadline := event.awarenessAt.Add(time.Duration(rule.limitHours) * time.Hour)
	for {
		if _, holiday := rule.holidays[deadline.Format(dateLayout)]; !holiday {
			return deadline
		}
		deadline = deadline.AddDate(0, 0, 1)
	}
}

// RegisterSubject records affected subjects and returns the distinct total of
// the event.
func (c *BreachNoticeClock) RegisterSubject(eventID, subjectID string, jurisdictions []string) (int, error) {
	eventID = strings.TrimSpace(eventID)
	subjectID = strings.TrimSpace(subjectID)
	if subjectID == "" {
		return 0, ErrInvalidSubject
	}
	if len(jurisdictions) == 0 {
		return 0, ErrInvalidSubject
	}

	uniqueJurisdictions := make([]string, 0, len(jurisdictions))
	seen := make(map[string]struct{}, len(jurisdictions))
	for _, jurisdiction := range jurisdictions {
		jurisdiction = strings.TrimSpace(jurisdiction)
		if jurisdiction == "" {
			return 0, ErrUnknownJurisdiction
		}
		if _, exists := seen[jurisdiction]; exists {
			continue
		}
		seen[jurisdiction] = struct{}{}
		uniqueJurisdictions = append(uniqueJurisdictions, jurisdiction)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureStateLocked()

	if _, exists := c.events[eventID]; !exists {
		return 0, ErrEventNotFound
	}
	for _, jurisdiction := range uniqueJurisdictions {
		if _, exists := c.rules[jurisdiction]; !exists {
			return 0, ErrUnknownJurisdiction
		}
	}

	eventSubjects := c.subjects[eventID]
	if eventSubjects == nil {
		eventSubjects = make(map[string]map[string]struct{})
		c.subjects[eventID] = eventSubjects
	}
	subjectJurisdictions, exists := eventSubjects[subjectID]
	if !exists {
		if c.cfg.MaxSubjects > 0 && c.subjectSize >= c.cfg.MaxSubjects {
			return 0, ErrSubjectLimit
		}
		subjectJurisdictions = make(map[string]struct{})
		eventSubjects[subjectID] = subjectJurisdictions
		c.subjectSize++
	}

	eventAffected := c.affected[eventID]
	if eventAffected == nil {
		eventAffected = make(map[string]struct{})
		c.affected[eventID] = eventAffected
	}
	for _, jurisdiction := range uniqueJurisdictions {
		subjectJurisdictions[jurisdiction] = struct{}{}
		eventAffected[jurisdiction] = struct{}{}
	}
	return len(eventSubjects), nil
}

// AffectedCount reports the distinct number of affected subjects of an event.
func (c *BreachNoticeClock) AffectedCount(eventID string) (int, error) {
	eventID = strings.TrimSpace(eventID)

	c.mu.RLock()
	defer c.mu.RUnlock()

	if _, exists := c.events[eventID]; !exists {
		return 0, ErrEventNotFound
	}
	return len(c.subjects[eventID]), nil
}

// RequestExemption attaches an evidenced exemption to one jurisdiction.
func (c *BreachNoticeClock) RequestExemption(eventID, jurisdiction, basis string, expiresAt time.Time) error {
	eventID = strings.TrimSpace(eventID)
	jurisdiction = strings.TrimSpace(jurisdiction)
	basis = strings.TrimSpace(basis)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureStateLocked()

	event, exists := c.events[eventID]
	if !exists {
		return ErrEventNotFound
	}
	if _, exists := c.rules[jurisdiction]; !exists {
		return ErrUnknownJurisdiction
	}
	if !c.isAffectedLocked(eventID, jurisdiction) {
		return ErrJurisdictionNotAffected
	}
	if basis == "" {
		return ErrExemptionBasis
	}
	if expiresAt.IsZero() || !expiresAt.After(event.awarenessAt) {
		return ErrInvalidExemption
	}

	eventExemptions := c.exemptions[eventID]
	if eventExemptions == nil {
		eventExemptions = make(map[string]exemptionRecord)
		c.exemptions[eventID] = eventExemptions
	}
	if _, exists := eventExemptions[jurisdiction]; exists {
		return ErrExemptionExists
	}
	eventExemptions[jurisdiction] = exemptionRecord{
		expiresAt: expiresAt,
		basis:     basis,
	}
	return nil
}

// RecordNotice records the completion instant of one jurisdiction notice.
func (c *BreachNoticeClock) RecordNotice(eventID, jurisdiction string, at time.Time) error {
	eventID = strings.TrimSpace(eventID)
	jurisdiction = strings.TrimSpace(jurisdiction)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureStateLocked()

	event, exists := c.events[eventID]
	if !exists {
		return ErrEventNotFound
	}
	if _, exists := c.rules[jurisdiction]; !exists {
		return ErrUnknownJurisdiction
	}
	if !c.isAffectedLocked(eventID, jurisdiction) {
		return ErrJurisdictionNotAffected
	}
	if at.Before(event.awarenessAt) {
		return ErrInvalidNotice
	}

	eventNotices := c.notices[eventID]
	if eventNotices == nil {
		eventNotices = make(map[string]noticeRecord)
		c.notices[eventID] = eventNotices
	}
	if _, exists := eventNotices[jurisdiction]; exists {
		return ErrNoticeExists
	}
	if c.cfg.MaxNotices > 0 && c.noticeSize >= c.cfg.MaxNotices {
		return ErrNoticeLimit
	}
	eventNotices[jurisdiction] = noticeRecord{at: at}
	c.noticeSize++
	return nil
}

// Status reports one jurisdiction state as seen at the given instant.
func (c *BreachNoticeClock) Status(eventID, jurisdiction string, at time.Time) (NoticeStatus, bool) {
	eventID = strings.TrimSpace(eventID)
	jurisdiction = strings.TrimSpace(jurisdiction)

	c.mu.RLock()
	defer c.mu.RUnlock()

	event, exists := c.events[eventID]
	if !exists {
		return NoticeStatus{}, false
	}
	rule, exists := c.rules[jurisdiction]
	if !exists || !c.isAffectedLocked(eventID, jurisdiction) {
		return NoticeStatus{}, false
	}
	return c.statusLocked(event, rule, jurisdiction, at), true
}

func (c *BreachNoticeClock) statusLocked(event eventRecord, rule ruleRecord, jurisdiction string, at time.Time) NoticeStatus {
	status := NoticeStatus{
		Event:        event.id,
		Jurisdiction: jurisdiction,
		Deadline:     noticeDeadline(event, rule),
		State:        StatePending,
	}

	exemption, hasExemption := c.exemptions[event.id][jurisdiction]
	if hasExemption {
		status.ExemptUntil = exemption.expiresAt
		status.Basis = exemption.basis
	}

	notice, hasNotice := c.notices[event.id][jurisdiction]
	if hasNotice && !notice.at.After(at) {
		status.Notified = true
		status.NotifiedAt = notice.at
		if notice.at.After(status.Deadline) {
			status.State = StateLate
		} else {
			status.State = StateOnTime
		}
		return status
	}

	if hasExemption && at.Before(exemption.expiresAt) {
		status.State = StateExempt
		return status
	}
	if at.After(status.Deadline) {
		status.State = StateOverdue
	}
	return status
}

// Overdue lists every unnotified jurisdiction past its deadline.
func (c *BreachNoticeClock) Overdue(now time.Time) ([]NoticeStatus, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]NoticeStatus, 0)
	for eventID, event := range c.events {
		for jurisdiction := range c.affected[eventID] {
			rule, exists := c.rules[jurisdiction]
			if !exists {
				continue
			}
			status := c.statusLocked(event, rule, jurisdiction, now)
			if status.State == StateOverdue {
				result = append(result, status)
			}
		}
	}

	sort.Slice(result, func(i, j int) bool {
		if !result[i].Deadline.Equal(result[j].Deadline) {
			return result[i].Deadline.Before(result[j].Deadline)
		}
		if result[i].Jurisdiction != result[j].Jurisdiction {
			return result[i].Jurisdiction < result[j].Jurisdiction
		}
		return result[i].Event < result[j].Event
	})
	return result, nil
}

// Escalate raises the severity of an event without moving its deadlines.
func (c *BreachNoticeClock) Escalate(eventID string, at time.Time) error {
	eventID = strings.TrimSpace(eventID)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.ensureStateLocked()

	event, exists := c.events[eventID]
	if !exists {
		return ErrEventNotFound
	}
	event.escalated = true
	event.escalatedAt = at
	c.events[eventID] = event
	return nil
}

func (c *BreachNoticeClock) isAffectedLocked(eventID, jurisdiction string) bool {
	_, exists := c.affected[eventID][jurisdiction]
	return exists
}

type snapshotRule struct {
	ID         string   `json:"id"`
	LimitHours int      `json:"limit_hours"`
	Holidays   []string `json:"holidays"`
}

type snapshotEvent struct {
	ID          string    `json:"id"`
	AwarenessAt time.Time `json:"awareness_at"`
	Severity    string    `json:"severity"`
}

type snapshotSubject struct {
	Event         string   `json:"event"`
	Subject       string   `json:"subject"`
	Jurisdictions []string `json:"jurisdictions"`
}

type snapshotExemption struct {
	Event        string    `json:"event"`
	Jurisdiction string    `json:"jurisdiction"`
	Basis        string    `json:"basis"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type snapshotNotice struct {
	Event        string    `json:"event"`
	Jurisdiction string    `json:"jurisdiction"`
	At           time.Time `json:"at"`
}

type snapshotEscalation struct {
	Event string    `json:"event"`
	At    time.Time `json:"at"`
}

type snapshotState struct {
	Rules       []snapshotRule       `json:"rules"`
	Events      []snapshotEvent      `json:"events"`
	Subjects    []snapshotSubject    `json:"subjects"`
	Exemptions  []snapshotExemption  `json:"exemptions"`
	Notices     []snapshotNotice     `json:"notices"`
	Escalations []snapshotEscalation `json:"escalations"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

// Snapshot serialises rules, events, subjects, exemptions and notices.
func (c *BreachNoticeClock) Snapshot() ([]byte, error) {
	c.mu.RLock()
	state := c.snapshotStateLocked()
	maxBytes := c.cfg.MaxSnapshotBytes
	c.mu.RUnlock()

	stateBytes, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	checksum := checksumFor(snapshotVersion, stateBytes)
	data, err := json.Marshal(snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: checksum,
		State:    stateBytes,
	})
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && len(data) > maxBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

func (c *BreachNoticeClock) snapshotStateLocked() snapshotState {
	state := snapshotState{
		Rules:       make([]snapshotRule, 0, len(c.rules)),
		Events:      make([]snapshotEvent, 0, len(c.events)),
		Subjects:    make([]snapshotSubject, 0, c.subjectSize),
		Exemptions:  make([]snapshotExemption, 0),
		Notices:     make([]snapshotNotice, 0, c.noticeSize),
		Escalations: make([]snapshotEscalation, 0),
	}

	for _, rule := range c.rules {
		holidays := make([]string, 0, len(rule.holidays))
		for holiday := range rule.holidays {
			holidays = append(holidays, holiday)
		}
		sort.Strings(holidays)
		state.Rules = append(state.Rules, snapshotRule{
			ID:         rule.id,
			LimitHours: rule.limitHours,
			Holidays:   holidays,
		})
	}
	sort.Slice(state.Rules, func(i, j int) bool {
		return state.Rules[i].ID < state.Rules[j].ID
	})

	for _, event := range c.events {
		state.Events = append(state.Events, snapshotEvent{
			ID:          event.id,
			AwarenessAt: event.awarenessAt,
			Severity:    event.severity,
		})
		if event.escalated {
			state.Escalations = append(state.Escalations, snapshotEscalation{
				Event: event.id,
				At:    event.escalatedAt,
			})
		}
	}
	sort.Slice(state.Events, func(i, j int) bool {
		return state.Events[i].ID < state.Events[j].ID
	})
	sort.Slice(state.Escalations, func(i, j int) bool {
		return state.Escalations[i].Event < state.Escalations[j].Event
	})

	for eventID, subjects := range c.subjects {
		for subjectID, jurisdictions := range subjects {
			subjectJurisdictions := make([]string, 0, len(jurisdictions))
			for jurisdiction := range jurisdictions {
				subjectJurisdictions = append(subjectJurisdictions, jurisdiction)
			}
			sort.Strings(subjectJurisdictions)
			state.Subjects = append(state.Subjects, snapshotSubject{
				Event:         eventID,
				Subject:       subjectID,
				Jurisdictions: subjectJurisdictions,
			})
		}
	}
	sort.Slice(state.Subjects, func(i, j int) bool {
		if state.Subjects[i].Event != state.Subjects[j].Event {
			return state.Subjects[i].Event < state.Subjects[j].Event
		}
		return state.Subjects[i].Subject < state.Subjects[j].Subject
	})

	for eventID, exemptions := range c.exemptions {
		for jurisdiction, exemption := range exemptions {
			state.Exemptions = append(state.Exemptions, snapshotExemption{
				Event:        eventID,
				Jurisdiction: jurisdiction,
				Basis:        exemption.basis,
				ExpiresAt:    exemption.expiresAt,
			})
		}
	}
	sort.Slice(state.Exemptions, func(i, j int) bool {
		if state.Exemptions[i].Event != state.Exemptions[j].Event {
			return state.Exemptions[i].Event < state.Exemptions[j].Event
		}
		return state.Exemptions[i].Jurisdiction < state.Exemptions[j].Jurisdiction
	})

	for eventID, notices := range c.notices {
		for jurisdiction, notice := range notices {
			state.Notices = append(state.Notices, snapshotNotice{
				Event:        eventID,
				Jurisdiction: jurisdiction,
				At:           notice.at,
			})
		}
	}
	sort.Slice(state.Notices, func(i, j int) bool {
		if state.Notices[i].Event != state.Notices[j].Event {
			return state.Notices[i].Event < state.Notices[j].Event
		}
		return state.Notices[i].Jurisdiction < state.Notices[j].Jurisdiction
	})

	return state
}

func checksumFor(version int, state []byte) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte(strconv.Itoa(version)))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write(state)
	return hex.EncodeToString(hash.Sum(nil))
}

// Restore replaces the clock registers from a snapshot payload.
func (c *BreachNoticeClock) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	c.mu.RLock()
	maxBytes := c.cfg.MaxSnapshotBytes
	cfg := c.cfg
	c.mu.RUnlock()
	if maxBytes > 0 && len(data) > maxBytes {
		return ErrSnapshotTooLarge
	}

	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	wantChecksum := checksumFor(envelope.Version, envelope.State)
	if subtle.ConstantTimeCompare([]byte(envelope.Checksum), []byte(wantChecksum)) != 1 {
		return ErrBadSnapshot
	}

	var snapshot snapshotState
	if err := decodeStrict(envelope.State, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	state, err := restoreState(snapshot, cfg)
	if err != nil {
		return err
	}

	c.mu.Lock()
	c.clockState = state
	c.mu.Unlock()
	return nil
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("trailing snapshot data")
	}
	return nil
}

func restoreState(snapshot snapshotState, cfg ClockConfig) (clockState, error) {
	state := newClockState()

	for _, snapRule := range snapshot.Rules {
		id := strings.TrimSpace(snapRule.ID)
		if id == "" || id != snapRule.ID || snapRule.LimitHours <= 0 {
			return clockState{}, ErrBadSnapshot
		}
		if _, exists := state.rules[id]; exists {
			return clockState{}, ErrBadSnapshot
		}
		if cfg.MaxJurisdictions > 0 && len(state.rules) >= cfg.MaxJurisdictions {
			return clockState{}, ErrJurisdictionLimit
		}
		holidays := make(map[string]struct{}, len(snapRule.Holidays))
		for _, holiday := range snapRule.Holidays {
			if holiday != strings.TrimSpace(holiday) {
				return clockState{}, ErrBadSnapshot
			}
			if _, err := time.Parse(dateLayout, holiday); err != nil {
				return clockState{}, ErrBadSnapshot
			}
			holidays[holiday] = struct{}{}
		}
		state.rules[id] = ruleRecord{
			id:         id,
			limitHours: snapRule.LimitHours,
			holidays:   holidays,
		}
	}

	for _, snapEvent := range snapshot.Events {
		id := strings.TrimSpace(snapEvent.ID)
		if id == "" || id != snapEvent.ID || snapEvent.AwarenessAt.IsZero() {
			return clockState{}, ErrBadSnapshot
		}
		if _, exists := state.events[id]; exists {
			return clockState{}, ErrBadSnapshot
		}
		state.events[id] = eventRecord{
			id:          id,
			awarenessAt: snapEvent.AwarenessAt,
			severity:    snapEvent.Severity,
		}
	}

	for _, snapSubject := range snapshot.Subjects {
		eventID := strings.TrimSpace(snapSubject.Event)
		subjectID := strings.TrimSpace(snapSubject.Subject)
		if eventID == "" || eventID != snapSubject.Event || subjectID == "" || subjectID != snapSubject.Subject {
			return clockState{}, ErrBadSnapshot
		}
		if _, exists := state.events[eventID]; !exists {
			return clockState{}, ErrBadSnapshot
		}
		if len(snapSubject.Jurisdictions) == 0 {
			return clockState{}, ErrBadSnapshot
		}

		eventSubjects := state.subjects[eventID]
		if eventSubjects == nil {
			eventSubjects = make(map[string]map[string]struct{})
			state.subjects[eventID] = eventSubjects
		}
		if _, exists := eventSubjects[subjectID]; exists {
			return clockState{}, ErrBadSnapshot
		}
		if cfg.MaxSubjects > 0 && state.subjectSize >= cfg.MaxSubjects {
			return clockState{}, ErrSubjectLimit
		}

		jurisdictions := make(map[string]struct{}, len(snapSubject.Jurisdictions))
		for _, jurisdiction := range snapSubject.Jurisdictions {
			if jurisdiction != strings.TrimSpace(jurisdiction) {
				return clockState{}, ErrBadSnapshot
			}
			if _, exists := state.rules[jurisdiction]; !exists {
				return clockState{}, ErrBadSnapshot
			}
			jurisdictions[jurisdiction] = struct{}{}
		}
		if len(jurisdictions) == 0 {
			return clockState{}, ErrBadSnapshot
		}

		eventSubjects[subjectID] = jurisdictions
		eventAffected := state.affected[eventID]
		if eventAffected == nil {
			eventAffected = make(map[string]struct{})
			state.affected[eventID] = eventAffected
		}
		for jurisdiction := range jurisdictions {
			eventAffected[jurisdiction] = struct{}{}
		}
		state.subjectSize++
	}

	for _, snapExemption := range snapshot.Exemptions {
		eventID := strings.TrimSpace(snapExemption.Event)
		jurisdiction := strings.TrimSpace(snapExemption.Jurisdiction)
		basis := strings.TrimSpace(snapExemption.Basis)
		if eventID == "" || eventID != snapExemption.Event ||
			jurisdiction == "" || jurisdiction != snapExemption.Jurisdiction {
			return clockState{}, ErrBadSnapshot
		}
		event, exists := state.events[eventID]
		if !exists {
			return clockState{}, ErrBadSnapshot
		}
		if _, exists := state.rules[jurisdiction]; !exists {
			return clockState{}, ErrBadSnapshot
		}
		if _, affected := state.affected[eventID][jurisdiction]; !affected {
			return clockState{}, ErrBadSnapshot
		}
		if basis == "" || snapExemption.ExpiresAt.IsZero() || !snapExemption.ExpiresAt.After(event.awarenessAt) {
			return clockState{}, ErrBadSnapshot
		}
		eventExemptions := state.exemptions[eventID]
		if eventExemptions == nil {
			eventExemptions = make(map[string]exemptionRecord)
			state.exemptions[eventID] = eventExemptions
		}
		if _, exists := eventExemptions[jurisdiction]; exists {
			return clockState{}, ErrBadSnapshot
		}
		eventExemptions[jurisdiction] = exemptionRecord{
			expiresAt: snapExemption.ExpiresAt,
			basis:     basis,
		}
	}

	for _, snapNotice := range snapshot.Notices {
		eventID := strings.TrimSpace(snapNotice.Event)
		jurisdiction := strings.TrimSpace(snapNotice.Jurisdiction)
		if eventID == "" || eventID != snapNotice.Event ||
			jurisdiction == "" || jurisdiction != snapNotice.Jurisdiction {
			return clockState{}, ErrBadSnapshot
		}
		event, exists := state.events[eventID]
		if !exists {
			return clockState{}, ErrBadSnapshot
		}
		if _, exists := state.rules[jurisdiction]; !exists {
			return clockState{}, ErrBadSnapshot
		}
		if _, affected := state.affected[eventID][jurisdiction]; !affected {
			return clockState{}, ErrBadSnapshot
		}
		if snapNotice.At.Before(event.awarenessAt) {
			return clockState{}, ErrBadSnapshot
		}
		eventNotices := state.notices[eventID]
		if eventNotices == nil {
			eventNotices = make(map[string]noticeRecord)
			state.notices[eventID] = eventNotices
		}
		if _, exists := eventNotices[jurisdiction]; exists {
			return clockState{}, ErrBadSnapshot
		}
		if cfg.MaxNotices > 0 && state.noticeSize >= cfg.MaxNotices {
			return clockState{}, ErrNoticeLimit
		}
		eventNotices[jurisdiction] = noticeRecord{at: snapNotice.At}
		state.noticeSize++
	}

	escalated := make(map[string]struct{}, len(snapshot.Escalations))
	for _, snapEscalation := range snapshot.Escalations {
		eventID := strings.TrimSpace(snapEscalation.Event)
		if eventID == "" || eventID != snapEscalation.Event {
			return clockState{}, ErrBadSnapshot
		}
		if _, exists := state.events[eventID]; !exists {
			return clockState{}, ErrBadSnapshot
		}
		if _, exists := escalated[eventID]; exists {
			return clockState{}, ErrBadSnapshot
		}
		escalated[eventID] = struct{}{}
		event := state.events[eventID]
		event.escalated = true
		event.escalatedAt = snapEscalation.At
		state.events[eventID] = event
	}

	return state, nil
}
