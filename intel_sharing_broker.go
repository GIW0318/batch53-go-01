package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidIntel           = errors.New("invalid intel")
	ErrIntelNotFound          = errors.New("intel not found")
	ErrDuplicateIntel         = errors.New("duplicate intel")
	ErrInvalidClassification  = errors.New("invalid classification")
	ErrAlreadyClassified      = errors.New("intel already classified")
	ErrIntelNotClassified     = errors.New("intel not classified")
	ErrIntelNotShared         = errors.New("intel not shared")
	ErrAlreadyRetracted       = errors.New("intel already retracted")
	ErrInvalidCircle          = errors.New("invalid sharing circle")
	ErrCircleNotFound         = errors.New("sharing circle not found")
	ErrRecipientCapacity      = errors.New("sharing circle recipient capacity exhausted")
	ErrRecipientNotAuthorized = errors.New("recipient not authorized in circle")
	ErrClassificationTooHigh  = errors.New("intel classification exceeds circle clearance")
	ErrCopyCapacity           = errors.New("intel copy capacity exhausted")
	ErrCopyNotFound           = errors.New("copy not found")
	ErrNotRetracted           = errors.New("intel not retracted")
	ErrAlreadyPurged          = errors.New("copy already purged")
	ErrInvalidReason          = errors.New("invalid reason")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
)

// MaskedValue replaces every masked field in a delivered copy.
const MaskedValue = "[redacted]"

// Classification is the disclosure level of an intel item.
type Classification int

const (
	ClassUnclassified Classification = iota
	ClassInternal
	ClassConfidential
	ClassSecret
)

// Intel states.
const (
	IntelDraft      = "draft"
	IntelClassified = "classified"
	IntelShared     = "shared"
	IntelRetracted  = "retracted"
)

// Defaults applied when the broker configuration leaves a field unset.
const (
	DefaultMaxRecipientsPerCircle = 100
	DefaultMaxCopiesPerIntel      = 200
	DefaultPurgeDeadline          = 24 * time.Hour
)

// BrokerConfig carries the per-circle and per-intel limits.
type BrokerConfig struct {
	MaxRecipientsPerCircle int
	MaxCopiesPerIntel      int
	PurgeDeadline          time.Duration
}

// IntelSpec is the creation payload of one intel item.
type IntelSpec struct {
	ID           string
	Title        string
	Payload      map[string]string
	MaskedFields []string
}

// Intel is one threat intel item.
type Intel struct {
	ID           string
	Title        string
	Level        Classification
	Status       string
	Payload      map[string]string
	MaskedFields []string
	Version      int
	Circles      []string
	RetractedAt  time.Time
	Reason       string
}

// Copy is one per-recipient disclosure of an intel item.
type Copy struct {
	ID         string
	IntelID    string
	CircleID   string
	Recipient  string
	Level      Classification
	Payload    map[string]string
	CreatedAt  time.Time
	Exported   bool
	ReceivedAt time.Time
	PurgedAt   time.Time
}

// RetractResult reports the copies affected by a retraction.
type RetractResult struct {
	IntelID     string
	Copies      int
	Unconfirmed int
	Exported    int
	RetractedAt time.Time
}

// PurgeReport reports the confirmation and purge state of one intel item.
type PurgeReport struct {
	IntelID     string
	Total       int
	Confirmed   int
	Unconfirmed int
	Overdue     int
}

// CircleStats reports the counters of one sharing circle.
type CircleStats struct {
	Recipients int
	Copies     int
	Retracted  int
}

type intelRecord struct {
	item      Intel
	copies    map[string]Copy
	copyOrder []string
}

type circleRecord struct {
	maxLevel       Classification
	recipients     map[string]struct{}
	recipientOrder []string
}

// IntelSharingBroker is the graded intel disclosure and retraction broker.
type IntelSharingBroker struct {
	mu      sync.Mutex
	cfg     BrokerConfig
	now     time.Time
	intels  map[string]*intelRecord
	circles map[string]*circleRecord
	seq     uint64
}

// NewIntelSharingBroker builds an empty broker with the given limits.
func NewIntelSharingBroker(cfg BrokerConfig) *IntelSharingBroker {
	return &IntelSharingBroker{
		cfg:     normalizeConfig(cfg),
		intels:  make(map[string]*intelRecord),
		circles: make(map[string]*circleRecord),
	}
}

func normalizeConfig(cfg BrokerConfig) BrokerConfig {
	if cfg.MaxRecipientsPerCircle <= 0 {
		cfg.MaxRecipientsPerCircle = DefaultMaxRecipientsPerCircle
	}
	if cfg.MaxCopiesPerIntel <= 0 {
		cfg.MaxCopiesPerIntel = DefaultMaxCopiesPerIntel
	}
	if cfg.PurgeDeadline <= 0 {
		cfg.PurgeDeadline = DefaultPurgeDeadline
	}
	return cfg
}

func (b *IntelSharingBroker) ensureInitializedLocked() {
	if b.intels == nil {
		b.intels = make(map[string]*intelRecord)
	}
	if b.circles == nil {
		b.circles = make(map[string]*circleRecord)
	}
	b.cfg = normalizeConfig(b.cfg)
}

func (b *IntelSharingBroker) currentTimeLocked() time.Time {
	if b.now.IsZero() {
		return time.Now()
	}
	return b.now
}

func validClassification(level Classification) bool {
	return level >= ClassInternal && level <= ClassSecret
}

func validStatus(status string) bool {
	switch status {
	case IntelDraft, IntelClassified, IntelShared, IntelRetracted:
		return true
	default:
		return false
	}
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func clonePayload(payload map[string]string) map[string]string {
	if payload == nil {
		return nil
	}
	cloned := make(map[string]string, len(payload))
	for key, value := range payload {
		cloned[key] = value
	}
	return cloned
}

func cloneIntel(item Intel) Intel {
	item.Payload = clonePayload(item.Payload)
	item.MaskedFields = cloneStrings(item.MaskedFields)
	item.Circles = cloneStrings(item.Circles)
	return item
}

func cloneCopy(copied Copy) Copy {
	copied.Payload = clonePayload(copied.Payload)
	return copied
}

func maskedPayload(payload map[string]string, fields []string) map[string]string {
	cloned := clonePayload(payload)
	if cloned == nil {
		cloned = make(map[string]string)
	}
	for _, field := range fields {
		if _, ok := cloned[field]; ok {
			cloned[field] = MaskedValue
		}
	}
	return cloned
}

// SetNow injects the clock used by classification, distribution and purge.
func (b *IntelSharingBroker) SetNow(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.now = now
}

// CreateIntel records one intel item in draft state.
func (b *IntelSharingBroker) CreateIntel(spec IntelSpec) (Intel, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	if strings.TrimSpace(spec.ID) == "" || strings.TrimSpace(spec.Title) == "" {
		return Intel{}, ErrInvalidIntel
	}
	if _, exists := b.intels[spec.ID]; exists {
		return Intel{}, ErrDuplicateIntel
	}

	item := Intel{
		ID:           spec.ID,
		Title:        spec.Title,
		Status:       IntelDraft,
		Payload:      clonePayload(spec.Payload),
		MaskedFields: cloneStrings(spec.MaskedFields),
		Version:      1,
	}
	b.intels[item.ID] = &intelRecord{
		item:   item,
		copies: make(map[string]Copy),
	}
	return cloneIntel(item), nil
}

// Classify sets the disclosure level of a draft intel item.
func (b *IntelSharingBroker) Classify(intelID string, level Classification) (Intel, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	if !validClassification(level) {
		return Intel{}, ErrInvalidClassification
	}
	record, ok := b.intels[intelID]
	if !ok {
		return Intel{}, ErrIntelNotFound
	}
	if record.item.Status != IntelDraft {
		return Intel{}, ErrAlreadyClassified
	}

	record.item.Level = level
	record.item.Status = IntelClassified
	record.item.Version++
	return cloneIntel(record.item), nil
}

// AuthorizeCircle creates or extends a sharing circle with a clearance level.
func (b *IntelSharingBroker) AuthorizeCircle(circleID string, maxLevel Classification, recipients []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	if strings.TrimSpace(circleID) == "" {
		return ErrInvalidCircle
	}
	if !validClassification(maxLevel) {
		return ErrInvalidClassification
	}

	ordered, unique := uniqueNonBlank(recipients)
	if ordered == nil {
		return ErrInvalidCircle
	}

	record, exists := b.circles[circleID]
	if !exists {
		if len(unique) > b.cfg.MaxRecipientsPerCircle {
			return ErrRecipientCapacity
		}
		record = &circleRecord{
			maxLevel:       maxLevel,
			recipients:     make(map[string]struct{}, len(unique)),
			recipientOrder: make([]string, 0, len(unique)),
		}
		for _, recipient := range unique {
			record.recipients[recipient] = struct{}{}
			record.recipientOrder = append(record.recipientOrder, recipient)
		}
		b.circles[circleID] = record
		return nil
	}

	newRecipients := make([]string, 0)
	for _, recipient := range unique {
		if _, alreadyMember := record.recipients[recipient]; !alreadyMember {
			newRecipients = append(newRecipients, recipient)
		}
	}
	if len(record.recipientOrder)+len(newRecipients) > b.cfg.MaxRecipientsPerCircle {
		return ErrRecipientCapacity
	}

	for _, recipient := range newRecipients {
		record.recipients[recipient] = struct{}{}
		record.recipientOrder = append(record.recipientOrder, recipient)
	}
	record.maxLevel = maxLevel
	return nil
}

func uniqueNonBlank(values []string) ([]string, []string) {
	ordered := make([]string, 0, len(values))
	unique := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return nil, nil
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		ordered = append(ordered, value)
		unique = append(unique, value)
	}
	return ordered, unique
}

// Distribute produces masked per-recipient copies of a classified intel item.
func (b *IntelSharingBroker) Distribute(intelID, circleID string, recipients []string) ([]Copy, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return nil, ErrIntelNotFound
	}
	switch record.item.Status {
	case IntelDraft:
		return nil, ErrIntelNotClassified
	case IntelRetracted:
		return nil, ErrAlreadyRetracted
	case IntelClassified, IntelShared:
		// Distribution is allowed.
	default:
		return nil, ErrIntelNotClassified
	}

	circle, ok := b.circles[circleID]
	if !ok {
		return nil, ErrCircleNotFound
	}
	if record.item.Level > circle.maxLevel {
		return nil, ErrClassificationTooHigh
	}

	ordered, _ := uniqueNonBlank(recipients)
	if ordered == nil {
		return nil, ErrRecipientNotAuthorized
	}
	for _, recipient := range ordered {
		if _, authorized := circle.recipients[recipient]; !authorized {
			return nil, ErrRecipientNotAuthorized
		}
	}

	newRecipients := 0
	for _, recipient := range ordered {
		if _, exists := record.copies[recipient]; !exists {
			newRecipients++
		}
	}
	if len(record.copies)+newRecipients > b.cfg.MaxCopiesPerIntel {
		return nil, ErrCopyCapacity
	}

	now := b.currentTimeLocked()
	result := make([]Copy, 0, len(ordered))
	created := 0
	for _, recipient := range ordered {
		if existing, exists := record.copies[recipient]; exists {
			result = append(result, cloneCopy(existing))
			continue
		}

		b.seq++
		copied := Copy{
			ID:        fmt.Sprintf("%s-copy-%d", record.item.ID, b.seq),
			IntelID:   record.item.ID,
			CircleID:  circleID,
			Recipient: recipient,
			Level:     record.item.Level,
			Payload:   maskedPayload(record.item.Payload, record.item.MaskedFields),
			CreatedAt: now,
		}
		record.copies[recipient] = copied
		record.copyOrder = append(record.copyOrder, recipient)
		result = append(result, cloneCopy(copied))
		created++
	}

	circleAdded := !containsString(record.item.Circles, circleID)
	if created > 0 || (len(ordered) > 0 && circleAdded) {
		if record.item.Status == IntelClassified {
			record.item.Status = IntelShared
		}
		if circleAdded {
			record.item.Circles = append(record.item.Circles, circleID)
		}
		record.item.Version++
	}
	return result, nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// Retract withdraws an intel item and marks every copy for purge.
func (b *IntelSharingBroker) Retract(intelID, reason string) (RetractResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return RetractResult{}, ErrIntelNotFound
	}
	if record.item.Status == IntelRetracted {
		return RetractResult{}, ErrAlreadyRetracted
	}
	if record.item.Status != IntelShared {
		return RetractResult{}, ErrIntelNotShared
	}
	if strings.TrimSpace(reason) == "" {
		return RetractResult{}, ErrInvalidReason
	}

	now := b.currentTimeLocked()
	exported := 0
	for _, recipient := range record.copyOrder {
		copied := record.copies[recipient]
		copied.ReceivedAt = time.Time{}
		copied.PurgedAt = time.Time{}
		if copied.Exported {
			exported++
		}
		record.copies[recipient] = copied
	}

	record.item.Status = IntelRetracted
	record.item.RetractedAt = now
	record.item.Reason = reason
	record.item.Version++

	return RetractResult{
		IntelID:     intelID,
		Copies:      len(record.copyOrder),
		Unconfirmed: len(record.copyOrder),
		Exported:    exported,
		RetractedAt: now,
	}, nil
}

// ConfirmReceipt records that one recipient received a copy.
func (b *IntelSharingBroker) ConfirmReceipt(intelID, recipient string, at time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return ErrIntelNotFound
	}
	copied, ok := record.copies[recipient]
	if !ok {
		return ErrCopyNotFound
	}
	if !copied.ReceivedAt.Equal(at) {
		copied.ReceivedAt = at
		record.copies[recipient] = copied
		record.item.Version++
	}
	return nil
}

// ConfirmPurge records that one recipient deleted a retracted copy locally.
func (b *IntelSharingBroker) ConfirmPurge(intelID, recipient string, at time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return ErrIntelNotFound
	}
	if record.item.Status != IntelRetracted {
		return ErrNotRetracted
	}
	copied, ok := record.copies[recipient]
	if !ok {
		return ErrCopyNotFound
	}
	if !copied.PurgedAt.IsZero() {
		return ErrAlreadyPurged
	}

	copied.PurgedAt = at
	record.copies[recipient] = copied
	record.item.Version++
	return nil
}

// MarkCopyExported records that a recipient exported a copy before retraction.
func (b *IntelSharingBroker) MarkCopyExported(intelID, recipient string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return ErrIntelNotFound
	}
	copied, ok := record.copies[recipient]
	if !ok {
		return ErrCopyNotFound
	}
	if !copied.Exported {
		copied.Exported = true
		record.copies[recipient] = copied
		record.item.Version++
	}
	return nil
}

// PurgeStatus reports the confirmation and purge counters of one intel item.
func (b *IntelSharingBroker) PurgeStatus(intelID string) (PurgeReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return PurgeReport{}, ErrIntelNotFound
	}

	now := b.currentTimeLocked()
	report := PurgeReport{IntelID: intelID, Total: len(record.copyOrder)}
	deadline := record.item.RetractedAt.Add(b.cfg.PurgeDeadline)
	overdue := record.item.Status == IntelRetracted && now.After(deadline)
	for _, recipient := range record.copyOrder {
		copied := record.copies[recipient]
		cleared := !copied.PurgedAt.IsZero() && !copied.Exported
		if cleared {
			report.Confirmed++
			continue
		}
		report.Unconfirmed++
		if overdue {
			report.Overdue++
		}
	}
	return report, nil
}

// CopyFor returns the copy held by one recipient.
func (b *IntelSharingBroker) CopyFor(intelID, recipient string) (Copy, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return Copy{}, false
	}
	copied, ok := record.copies[recipient]
	if !ok {
		return Copy{}, false
	}
	return cloneCopy(copied), true
}

// Copies returns all copies of one intel item.
func (b *IntelSharingBroker) Copies(intelID string) []Copy {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return nil
	}
	copies := make([]Copy, 0, len(record.copyOrder))
	for _, recipient := range record.copyOrder {
		copies = append(copies, cloneCopy(record.copies[recipient]))
	}
	return copies
}

// IntelOf returns one intel item by identifier.
func (b *IntelSharingBroker) IntelOf(intelID string) (Intel, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	record, ok := b.intels[intelID]
	if !ok {
		return Intel{}, false
	}
	return cloneIntel(record.item), true
}

// CircleRecipients returns the members of one sharing circle.
func (b *IntelSharingBroker) CircleRecipients(circleID string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	circle, ok := b.circles[circleID]
	if !ok {
		return nil, ErrCircleNotFound
	}
	return append([]string(nil), circle.recipientOrder...), nil
}

// Stats reports the counters of one sharing circle.
func (b *IntelSharingBroker) Stats(circleID string) CircleStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	circle, ok := b.circles[circleID]
	if !ok {
		return CircleStats{}
	}
	stats := CircleStats{Recipients: len(circle.recipientOrder)}
	for _, record := range b.intels {
		for _, recipient := range record.copyOrder {
			copied := record.copies[recipient]
			if copied.CircleID != circleID {
				continue
			}
			stats.Copies++
			if record.item.Status == IntelRetracted {
				stats.Retracted++
			}
		}
	}
	return stats
}

const snapshotFormat = 1

type snapshotPayload struct {
	Format   int              `json:"format"`
	Checksum string           `json:"checksum"`
	Config   BrokerConfig     `json:"config"`
	Now      time.Time        `json:"now"`
	Seq      uint64           `json:"seq"`
	Intels   []snapshotIntel  `json:"intels"`
	Circles  []snapshotCircle `json:"circles"`
}

type snapshotIntel struct {
	Item   Intel  `json:"item"`
	Copies []Copy `json:"copies"`
}

type snapshotCircle struct {
	ID         string         `json:"id"`
	MaxLevel   Classification `json:"max_level"`
	Recipients []string       `json:"recipients"`
}

func snapshotChecksum(snapshot snapshotPayload) (string, error) {
	snapshot.Checksum = ""
	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum), nil
}

// Snapshot serialises the complete broker state.
func (b *IntelSharingBroker) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	snapshot := snapshotPayload{
		Format: snapshotFormat,
		Config: b.cfg,
		Now:    b.now,
		Seq:    b.seq,
	}

	intelIDs := make([]string, 0, len(b.intels))
	for intelID := range b.intels {
		intelIDs = append(intelIDs, intelID)
	}
	sort.Strings(intelIDs)
	snapshot.Intels = make([]snapshotIntel, 0, len(intelIDs))
	for _, intelID := range intelIDs {
		record := b.intels[intelID]
		entry := snapshotIntel{Item: cloneIntel(record.item)}
		entry.Copies = make([]Copy, 0, len(record.copyOrder))
		for _, recipient := range record.copyOrder {
			entry.Copies = append(entry.Copies, cloneCopy(record.copies[recipient]))
		}
		snapshot.Intels = append(snapshot.Intels, entry)
	}

	circleIDs := make([]string, 0, len(b.circles))
	for circleID := range b.circles {
		circleIDs = append(circleIDs, circleID)
	}
	sort.Strings(circleIDs)
	snapshot.Circles = make([]snapshotCircle, 0, len(circleIDs))
	for _, circleID := range circleIDs {
		circle := b.circles[circleID]
		snapshot.Circles = append(snapshot.Circles, snapshotCircle{
			ID:         circleID,
			MaxLevel:   circle.maxLevel,
			Recipients: append([]string(nil), circle.recipientOrder...),
		})
	}

	checksum, err := snapshotChecksum(snapshot)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	snapshot.Checksum = checksum

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the broker state from a snapshot payload.
func (b *IntelSharingBroker) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot snapshotPayload
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Format != snapshotFormat {
		return ErrBadSnapshot
	}
	checksum := snapshot.Checksum
	expected, err := snapshotChecksum(snapshot)
	if err != nil || checksum == "" || checksum != expected {
		return ErrBadSnapshot
	}
	cfg := snapshot.Config
	if cfg.MaxRecipientsPerCircle <= 0 || cfg.MaxCopiesPerIntel <= 0 || cfg.PurgeDeadline <= 0 {
		return ErrBadSnapshot
	}

	circles := make(map[string]*circleRecord, len(snapshot.Circles))
	for _, entry := range snapshot.Circles {
		if strings.TrimSpace(entry.ID) == "" || !validClassification(entry.MaxLevel) {
			return ErrBadSnapshot
		}
		if _, exists := circles[entry.ID]; exists {
			return ErrBadSnapshot
		}
		if len(entry.Recipients) > cfg.MaxRecipientsPerCircle {
			return ErrBadSnapshot
		}
		circle := &circleRecord{
			maxLevel:       entry.MaxLevel,
			recipients:     make(map[string]struct{}, len(entry.Recipients)),
			recipientOrder: make([]string, 0, len(entry.Recipients)),
		}
		for _, recipient := range entry.Recipients {
			if strings.TrimSpace(recipient) == "" {
				return ErrBadSnapshot
			}
			if _, exists := circle.recipients[recipient]; exists {
				return ErrBadSnapshot
			}
			circle.recipients[recipient] = struct{}{}
			circle.recipientOrder = append(circle.recipientOrder, recipient)
		}
		circles[entry.ID] = circle
	}

	intels := make(map[string]*intelRecord, len(snapshot.Intels))
	copyIDs := make(map[string]struct{})
	for _, entry := range snapshot.Intels {
		item := cloneIntel(entry.Item)
		if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Title) == "" {
			return ErrBadSnapshot
		}
		if _, exists := intels[item.ID]; exists {
			return ErrBadSnapshot
		}
		if !validStatus(item.Status) {
			return ErrBadSnapshot
		}
		switch item.Status {
		case IntelDraft:
			if item.Level != ClassUnclassified || len(entry.Copies) != 0 {
				return ErrBadSnapshot
			}
		case IntelClassified, IntelShared, IntelRetracted:
			if !validClassification(item.Level) {
				return ErrBadSnapshot
			}
		}
		if item.Status == IntelRetracted {
			if item.RetractedAt.IsZero() || strings.TrimSpace(item.Reason) == "" {
				return ErrBadSnapshot
			}
		}
		if len(entry.Copies) > cfg.MaxCopiesPerIntel {
			return ErrBadSnapshot
		}

		record := &intelRecord{
			item:   item,
			copies: make(map[string]Copy, len(entry.Copies)),
		}
		for _, rawCopy := range entry.Copies {
			copied := cloneCopy(rawCopy)
			if copied.ID == "" || strings.TrimSpace(copied.Recipient) == "" {
				return ErrBadSnapshot
			}
			if copied.IntelID != item.ID || copied.CircleID == "" || !validClassification(copied.Level) {
				return ErrBadSnapshot
			}
			if copied.Level != item.Level {
				return ErrBadSnapshot
			}
			if _, exists := circles[copied.CircleID]; !exists {
				return ErrBadSnapshot
			}
			if _, exists := copyIDs[copied.ID]; exists {
				return ErrBadSnapshot
			}
			if _, exists := record.copies[copied.Recipient]; exists {
				return ErrBadSnapshot
			}
			copyIDs[copied.ID] = struct{}{}
			record.copies[copied.Recipient] = copied
			record.copyOrder = append(record.copyOrder, copied.Recipient)
		}
		intels[item.ID] = record
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = cfg
	b.now = snapshot.Now
	b.seq = snapshot.Seq
	b.intels = intels
	b.circles = circles
	return nil
}
