package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidBundle  = errors.New("invalid crash bundle")
	ErrBundleTooLarge = errors.New("bundle exceeds single bundle limit")
	ErrQuotaExceeded  = errors.New("crash spool quota exceeded")
	ErrBundleNotFound = errors.New("crash bundle not found")
	ErrInvalidState   = errors.New("bundle state does not allow the operation")
	ErrOffline        = errors.New("upload channel is offline")
	ErrUploadBusy     = errors.New("concurrent upload limit reached")
	ErrRetryExhausted = errors.New("upload retry limit reached")
	ErrUnknownAck     = errors.New("unknown upload acknowledgement")
	ErrAckMismatch    = errors.New("acknowledgement key mismatch")
	ErrBadSnapshot    = errors.New("malformed spool snapshot")
)

// Bundle states reported by Query.
const (
	StateCaptured  = "captured"
	StateQueued    = "queued"
	StateUploading = "uploading"
	StateAcked     = "acked"
)

// Defaults applied to unset configuration fields.
const (
	DefaultMaxBundles           = 32
	DefaultMaxTotalBytes        = 8 << 20
	DefaultMaxBundleBytes       = 1 << 20
	DefaultRetention            = 24 * time.Hour
	DefaultMaxRetries           = 3
	DefaultMaxConcurrentUploads = 2
)

// SpoolConfig carries the local spool budget and upload limits.
type SpoolConfig struct {
	MaxBundles           int
	MaxTotalBytes        int
	MaxBundleBytes       int
	Retention            time.Duration
	MaxRetries           int
	MaxConcurrentUploads int
}

// CrashBundle is one captured client crash report.
type CrashBundle struct {
	ID            string
	Stack         string
	ModuleVersion string
	DeviceID      string
	SizeBytes     int
	CapturedAt    time.Time
}

// CaptureResult describes what Capture stored or folded into an existing entry.
type CaptureResult struct {
	BundleID    string
	Fingerprint string
	Deduped     bool
	Occurrences int
	Evicted     []string
}

// BundleView is the externally visible state of one spooled bundle.
type BundleView struct {
	ID          string
	Fingerprint string
	State       string
	SizeBytes   int
	Occurrences int
	Attempts    int
	CapturedAt  time.Time
}

// UploadTicket carries the stable identity of one upload attempt.
type UploadTicket struct {
	BundleID       string
	IdempotencyKey string
	Attempt        int
}

// UploadResult reports whether the payload left the device and awaits an ack.
type UploadResult struct {
	Sent        bool
	Attempts    int
	AwaitingAck bool
}

// Quota reports the local spool budget usage.
type Quota struct {
	Bundles    int
	TotalBytes int
	Pending    int
	InFlight   int
	Evicted    int
}

type spoolEntry struct {
	ID             string
	Fingerprint    string
	Stack          string
	ModuleVersion  string
	DeviceID       string
	SizeBytes      int
	CapturedAt     time.Time
	State          string
	Occurrences    int
	Attempts       int
	IdempotencyKey string
}

// CrashBundleSpooler keeps captured crash bundles until the collector acks them.
type CrashBundleSpooler struct {
	mu            sync.Mutex
	cfg           SpoolConfig
	now           time.Time
	entries       map[string]*spoolEntry
	byFingerprint map[string]string
	evicted       int
}

// NewCrashBundleSpooler builds an empty spool with the given budget.
func NewCrashBundleSpooler(cfg SpoolConfig) *CrashBundleSpooler {
	return &CrashBundleSpooler{
		cfg:           normalizeConfig(cfg),
		now:           time.Now(),
		entries:       make(map[string]*spoolEntry),
		byFingerprint: make(map[string]string),
	}
}

func normalizeConfig(cfg SpoolConfig) SpoolConfig {
	if cfg.MaxBundles <= 0 {
		cfg.MaxBundles = DefaultMaxBundles
	}
	if cfg.MaxTotalBytes <= 0 {
		cfg.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if cfg.MaxBundleBytes <= 0 {
		cfg.MaxBundleBytes = DefaultMaxBundleBytes
	}
	if cfg.Retention <= 0 {
		cfg.Retention = DefaultRetention
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	if cfg.MaxConcurrentUploads <= 0 {
		cfg.MaxConcurrentUploads = DefaultMaxConcurrentUploads
	}
	return cfg
}

// SetNow injects the clock used by capture, retention and eviction.
func (s *CrashBundleSpooler) SetNow(now time.Time) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// Fingerprint derives the stable identity of a crash bundle.
func (s *CrashBundleSpooler) Fingerprint(b CrashBundle) (string, error) {
	if strings.TrimSpace(b.Stack) == "" ||
		strings.TrimSpace(b.ModuleVersion) == "" ||
		strings.TrimSpace(b.DeviceID) == "" {
		return "", ErrInvalidBundle
	}
	return fingerprintBundle(b), nil
}

func fingerprintBundle(b CrashBundle) string {
	h := sha256.New()
	writeHashPart(h, b.Stack)
	writeHashPart(h, b.ModuleVersion)
	writeHashPart(h, b.DeviceID)
	return hex.EncodeToString(h.Sum(nil))
}

func writeHashPart(w io.Writer, value string) {
	var size [8]byte
	n := uint64(len(value))
	for i := 0; i < len(size); i++ {
		size[i] = byte(n >> (8 * i))
	}
	_, _ = w.Write(size[:])
	_, _ = io.WriteString(w, value)
}

func assignedBundleID(fingerprint string) string {
	return "crash-" + fingerprint
}

func idempotencyKey(bundleID, fingerprint string) string {
	sum := sha256.Sum256([]byte("upload\x00" + bundleID + "\x00" + fingerprint))
	return "upload-" + hex.EncodeToString(sum[:])
}

// Capture stores a bundle or folds it into an equivalent retained entry.
func (s *CrashBundleSpooler) Capture(b CrashBundle) (CaptureResult, error) {
	if strings.TrimSpace(b.Stack) == "" ||
		strings.TrimSpace(b.ModuleVersion) == "" ||
		strings.TrimSpace(b.DeviceID) == "" ||
		b.SizeBytes <= 0 {
		return CaptureResult{}, ErrInvalidBundle
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if b.SizeBytes > s.cfg.MaxBundleBytes {
		return CaptureResult{}, ErrBundleTooLarge
	}

	fingerprint := fingerprintBundle(b)
	capturedAt := b.CapturedAt
	if capturedAt.IsZero() {
		capturedAt = s.clockOrNowLocked()
	}

	evicted := s.evictExpiredLocked(s.clockOrNowLocked())

	if existingID, ok := s.byFingerprint[fingerprint]; ok {
		if entry, exists := s.entries[existingID]; exists && entry.State != StateAcked {
			entry.Occurrences++
			return CaptureResult{
				BundleID:    entry.ID,
				Fingerprint: entry.Fingerprint,
				Deduped:     true,
				Occurrences: entry.Occurrences,
				Evicted:     evicted,
			}, nil
		}
		delete(s.byFingerprint, fingerprint)
	}

	if s.bundleCountLocked() >= s.cfg.MaxBundles {
		return CaptureResult{Evicted: evicted}, ErrQuotaExceeded
	}
	if s.totalBytesLocked()+b.SizeBytes > s.cfg.MaxTotalBytes {
		return CaptureResult{Evicted: evicted}, ErrQuotaExceeded
	}

	id := b.ID
	if id == "" {
		id = assignedBundleID(fingerprint)
	}
	if entry, exists := s.entries[id]; exists {
		if entry.Fingerprint != fingerprint {
			return CaptureResult{Evicted: evicted}, ErrInvalidBundle
		}
		entry.Occurrences++
		return CaptureResult{
			BundleID:    entry.ID,
			Fingerprint: entry.Fingerprint,
			Deduped:     true,
			Occurrences: entry.Occurrences,
			Evicted:     evicted,
		}, nil
	}

	entry := &spoolEntry{
		ID:            id,
		Fingerprint:   fingerprint,
		Stack:         b.Stack,
		ModuleVersion: b.ModuleVersion,
		DeviceID:      b.DeviceID,
		SizeBytes:     b.SizeBytes,
		CapturedAt:    capturedAt,
		State:         StateCaptured,
		Occurrences:   1,
	}
	s.entries[id] = entry
	s.byFingerprint[fingerprint] = id

	return CaptureResult{
		BundleID:    id,
		Fingerprint: fingerprint,
		Occurrences: 1,
		Evicted:     evicted,
	}, nil
}

// Enqueue moves a captured bundle into the upload queue.
func (s *CrashBundleSpooler) Enqueue(bundleID string) (UploadTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[bundleID]
	if !ok || entry.State == StateAcked {
		return UploadTicket{}, ErrBundleNotFound
	}

	if entry.State == StateCaptured {
		entry.State = StateQueued
		entry.IdempotencyKey = idempotencyKey(entry.ID, entry.Fingerprint)
	}

	return UploadTicket{
		BundleID:       entry.ID,
		IdempotencyKey: entry.IdempotencyKey,
		Attempt:        entry.Attempts,
	}, nil
}

// Spool lists the bundles still held by the device.
func (s *CrashBundleSpooler) Spool() []BundleView {
	s.mu.Lock()
	defer s.mu.Unlock()

	views := make([]BundleView, 0, len(s.entries))
	for _, entry := range s.entries {
		if entry.State != StateAcked {
			views = append(views, viewOf(entry))
		}
	}
	sort.Slice(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	return views
}

// Upload sends a queued bundle and leaves it awaiting acknowledgement.
func (s *CrashBundleSpooler) Upload(ticket UploadTicket, online bool) (UploadResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[ticket.BundleID]
	if !ok || entry.State == StateAcked {
		return UploadResult{}, ErrBundleNotFound
	}
	if entry.State != StateQueued && entry.State != StateUploading {
		return UploadResult{Attempts: entry.Attempts}, ErrInvalidState
	}
	if ticket.IdempotencyKey == "" || ticket.IdempotencyKey != entry.IdempotencyKey {
		return UploadResult{Attempts: entry.Attempts}, ErrInvalidState
	}

	if !online {
		return UploadResult{Attempts: entry.Attempts}, ErrOffline
	}
	if entry.Attempts >= s.cfg.MaxRetries {
		return UploadResult{Attempts: entry.Attempts}, ErrRetryExhausted
	}
	if entry.State == StateQueued && s.inFlightLocked() >= s.cfg.MaxConcurrentUploads {
		return UploadResult{Attempts: entry.Attempts}, ErrUploadBusy
	}

	entry.State = StateUploading
	entry.Attempts++
	return UploadResult{
		Sent:        true,
		Attempts:    entry.Attempts,
		AwaitingAck: true,
	}, nil
}

// Ack confirms that the collector stored the bundle.
func (s *CrashBundleSpooler) Ack(bundleID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[bundleID]
	if !ok || entry.State == StateAcked {
		return ErrUnknownAck
	}
	if entry.IdempotencyKey == "" || key != entry.IdempotencyKey {
		return ErrAckMismatch
	}

	delete(s.entries, bundleID)
	if current, exists := s.byFingerprint[entry.Fingerprint]; exists && current == bundleID {
		delete(s.byFingerprint, entry.Fingerprint)
	}
	return nil
}

// Evict drops acknowledged or expired bundles and reports the count.
func (s *CrashBundleSpooler) Evict(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	if now.IsZero() {
		now = s.clockOrNowLocked()
	}
	return len(s.evictExpiredLocked(now))
}

// Quota reports bundle count, bytes and in-flight upload usage.
func (s *CrashBundleSpooler) Quota() Quota {
	s.mu.Lock()
	defer s.mu.Unlock()

	quota := Quota{Evicted: s.evicted}
	for _, entry := range s.entries {
		if entry.State == StateAcked {
			continue
		}
		quota.Bundles++
		quota.TotalBytes += entry.SizeBytes
		switch entry.State {
		case StateQueued:
			quota.Pending++
		case StateUploading:
			quota.InFlight++
		}
	}
	return quota
}

// Query returns one bundle view by identifier.
func (s *CrashBundleSpooler) Query(bundleID string) (BundleView, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[bundleID]
	if !ok || entry.State == StateAcked {
		return BundleView{}, false
	}
	return viewOf(entry), true
}

func viewOf(entry *spoolEntry) BundleView {
	return BundleView{
		ID:          entry.ID,
		Fingerprint: entry.Fingerprint,
		State:       entry.State,
		SizeBytes:   entry.SizeBytes,
		Occurrences: entry.Occurrences,
		Attempts:    entry.Attempts,
		CapturedAt:  entry.CapturedAt,
	}
}

func (s *CrashBundleSpooler) clockOrNowLocked() time.Time {
	if s.now.IsZero() {
		return time.Now()
	}
	return s.now
}

func (s *CrashBundleSpooler) isExpiredLocked(entry *spoolEntry, now time.Time) bool {
	return !now.Before(entry.CapturedAt.Add(s.cfg.Retention))
}

func (s *CrashBundleSpooler) evictExpiredLocked(now time.Time) []string {
	evicted := make([]string, 0)
	for id, entry := range s.entries {
		if entry.State == StateAcked || !s.isExpiredLocked(entry, now) {
			continue
		}
		if entry.State == StateUploading {
			continue
		}
		delete(s.entries, id)
		if current, exists := s.byFingerprint[entry.Fingerprint]; exists && current == id {
			delete(s.byFingerprint, entry.Fingerprint)
		}
		evicted = append(evicted, id)
	}
	sort.Strings(evicted)
	s.evicted += len(evicted)
	return evicted
}

func (s *CrashBundleSpooler) bundleCountLocked() int {
	count := 0
	for _, entry := range s.entries {
		if entry.State != StateAcked {
			count++
		}
	}
	return count
}

func (s *CrashBundleSpooler) totalBytesLocked() int {
	total := 0
	for _, entry := range s.entries {
		if entry.State != StateAcked {
			total += entry.SizeBytes
		}
	}
	return total
}

func (s *CrashBundleSpooler) inFlightLocked() int {
	count := 0
	for _, entry := range s.entries {
		if entry.State == StateUploading {
			count++
		}
	}
	return count
}

const snapshotVersion = 1
const snapshotFormat = "crash-bundle-spooler"

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotData struct {
	Format  string          `json:"format"`
	Config  SpoolConfig     `json:"config"`
	Now     time.Time       `json:"now"`
	Quota   Quota           `json:"quota"`
	Entries []snapshotEntry `json:"entries"`
}

type snapshotEntry struct {
	ID             string    `json:"id"`
	Fingerprint    string    `json:"fingerprint"`
	Stack          string    `json:"stack"`
	ModuleVersion  string    `json:"module_version"`
	DeviceID       string    `json:"device_id"`
	SizeBytes      int       `json:"size_bytes"`
	CapturedAt     time.Time `json:"captured_at"`
	State          string    `json:"state"`
	Occurrences    int       `json:"occurrences"`
	Attempts       int       `json:"attempts"`
	IdempotencyKey string    `json:"idempotency_key"`
}

// Snapshot serialises the index, budget and unacknowledged uploads.
func (s *CrashBundleSpooler) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries := make([]snapshotEntry, 0, len(s.entries))
	for _, entry := range s.entries {
		if entry.State == StateAcked {
			continue
		}
		entries = append(entries, snapshotEntry{
			ID:             entry.ID,
			Fingerprint:    entry.Fingerprint,
			Stack:          entry.Stack,
			ModuleVersion:  entry.ModuleVersion,
			DeviceID:       entry.DeviceID,
			SizeBytes:      entry.SizeBytes,
			CapturedAt:     entry.CapturedAt,
			State:          entry.State,
			Occurrences:    entry.Occurrences,
			Attempts:       entry.Attempts,
			IdempotencyKey: entry.IdempotencyKey,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })

	data := snapshotData{
		Format:  snapshotFormat,
		Config:  s.cfg,
		Now:     s.now,
		Quota:   s.quotaLocked(),
		Entries: entries,
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

func (s *CrashBundleSpooler) quotaLocked() Quota {
	quota := Quota{Evicted: s.evicted}
	for _, entry := range s.entries {
		if entry.State == StateAcked {
			continue
		}
		quota.Bundles++
		quota.TotalBytes += entry.SizeBytes
		switch entry.State {
		case StateQueued:
			quota.Pending++
		case StateUploading:
			quota.InFlight++
		}
	}
	return quota
}

// Restore replaces the spool from a snapshot payload.
func (s *CrashBundleSpooler) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	s.mu.Lock()
	s.cfg = restored.cfg
	s.now = restored.now
	s.entries = restored.entries
	s.byFingerprint = restored.byFingerprint
	s.evicted = restored.evicted
	s.mu.Unlock()
	return nil
}

type restoredSpool struct {
	cfg           SpoolConfig
	now           time.Time
	entries       map[string]*spoolEntry
	byFingerprint map[string]string
	evicted       int
}

func decodeSnapshot(data []byte) (restoredSpool, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return restoredSpool{}, ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return restoredSpool{}, ErrBadSnapshot
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return restoredSpool{}, ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || envelope.Checksum == "" || len(envelope.Payload) == 0 {
		return restoredSpool{}, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return restoredSpool{}, ErrBadSnapshot
	}

	var snapshot snapshotData
	payloadDecoder := json.NewDecoder(bytes.NewReader(envelope.Payload))
	payloadDecoder.DisallowUnknownFields()
	if err := payloadDecoder.Decode(&snapshot); err != nil {
		return restoredSpool{}, ErrBadSnapshot
	}
	if err := ensureJSONEOF(payloadDecoder); err != nil {
		return restoredSpool{}, ErrBadSnapshot
	}
	if snapshot.Format != snapshotFormat || !validConfig(snapshot.Config) {
		return restoredSpool{}, ErrBadSnapshot
	}

	restored := restoredSpool{
		cfg:           snapshot.Config,
		now:           snapshot.Now,
		entries:       make(map[string]*spoolEntry, len(snapshot.Entries)),
		byFingerprint: make(map[string]string, len(snapshot.Entries)),
		evicted:       snapshot.Quota.Evicted,
	}
	if snapshot.Quota.Evicted < 0 {
		return restoredSpool{}, ErrBadSnapshot
	}

	keys := make(map[string]struct{}, len(snapshot.Entries))
	for _, serialized := range snapshot.Entries {
		entry, err := validateSnapshotEntry(serialized, snapshot.Config)
		if err != nil {
			return restoredSpool{}, ErrBadSnapshot
		}
		if _, exists := restored.entries[entry.ID]; exists {
			return restoredSpool{}, ErrBadSnapshot
		}
		if _, exists := restored.byFingerprint[entry.Fingerprint]; exists {
			return restoredSpool{}, ErrBadSnapshot
		}
		if entry.IdempotencyKey != "" {
			if _, exists := keys[entry.IdempotencyKey]; exists {
				return restoredSpool{}, ErrBadSnapshot
			}
			keys[entry.IdempotencyKey] = struct{}{}
		}
		restored.entries[entry.ID] = entry
		restored.byFingerprint[entry.Fingerprint] = entry.ID
	}

	if err := validateSnapshotQuota(snapshot.Quota, restored.entries, snapshot.Config); err != nil {
		return restoredSpool{}, ErrBadSnapshot
	}
	return restored, nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("extra JSON value")
		}
		return err
	}
	return nil
}

func validConfig(cfg SpoolConfig) bool {
	return cfg.MaxBundles > 0 &&
		cfg.MaxTotalBytes > 0 &&
		cfg.MaxBundleBytes > 0 &&
		cfg.Retention > 0 &&
		cfg.MaxRetries > 0 &&
		cfg.MaxConcurrentUploads > 0
}

func validateSnapshotEntry(serialized snapshotEntry, cfg SpoolConfig) (*spoolEntry, error) {
	if serialized.ID == "" ||
		serialized.Fingerprint == "" ||
		strings.TrimSpace(serialized.Stack) == "" ||
		strings.TrimSpace(serialized.ModuleVersion) == "" ||
		strings.TrimSpace(serialized.DeviceID) == "" ||
		serialized.SizeBytes <= 0 ||
		serialized.SizeBytes > cfg.MaxBundleBytes ||
		serialized.CapturedAt.IsZero() ||
		serialized.Occurrences < 1 ||
		serialized.Attempts < 0 ||
		serialized.Attempts > cfg.MaxRetries {
		return nil, ErrBadSnapshot
	}

	bundle := CrashBundle{
		Stack:         serialized.Stack,
		ModuleVersion: serialized.ModuleVersion,
		DeviceID:      serialized.DeviceID,
	}
	if fingerprintBundle(bundle) != serialized.Fingerprint {
		return nil, ErrBadSnapshot
	}

	entry := &spoolEntry{
		ID:             serialized.ID,
		Fingerprint:    serialized.Fingerprint,
		Stack:          serialized.Stack,
		ModuleVersion:  serialized.ModuleVersion,
		DeviceID:       serialized.DeviceID,
		SizeBytes:      serialized.SizeBytes,
		CapturedAt:     serialized.CapturedAt,
		State:          serialized.State,
		Occurrences:    serialized.Occurrences,
		Attempts:       serialized.Attempts,
		IdempotencyKey: serialized.IdempotencyKey,
	}
	switch serialized.State {
	case StateCaptured:
		if serialized.IdempotencyKey != "" || serialized.Attempts != 0 {
			return nil, ErrBadSnapshot
		}
	case StateQueued:
		if serialized.IdempotencyKey == "" {
			return nil, ErrBadSnapshot
		}
	case StateUploading:
		if serialized.IdempotencyKey == "" || serialized.Attempts == 0 {
			return nil, ErrBadSnapshot
		}
	default:
		return nil, ErrBadSnapshot
	}
	return entry, nil
}

func validateSnapshotQuota(quota Quota, entries map[string]*spoolEntry, cfg SpoolConfig) error {
	computed := Quota{Evicted: quota.Evicted}
	for _, entry := range entries {
		computed.Bundles++
		computed.TotalBytes += entry.SizeBytes
		switch entry.State {
		case StateQueued:
			computed.Pending++
		case StateUploading:
			computed.InFlight++
		}
	}
	if quota != computed ||
		computed.Bundles > cfg.MaxBundles ||
		computed.TotalBytes > cfg.MaxTotalBytes ||
		computed.InFlight > cfg.MaxConcurrentUploads {
		return ErrBadSnapshot
	}
	return nil
}
