package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// CrashBundleSpooler keeps captured crash bundles until the collector acks them.
type CrashBundleSpooler struct {
	cfg SpoolConfig
	now time.Time
}

// NewCrashBundleSpooler builds an empty spool with the given budget.
func NewCrashBundleSpooler(cfg SpoolConfig) *CrashBundleSpooler {
	return &CrashBundleSpooler{cfg: cfg}
}

// SetNow injects the clock used by capture, retention and eviction.
func (s *CrashBundleSpooler) SetNow(now time.Time) {
}

// Fingerprint derives the stable identity of a crash bundle.
func (s *CrashBundleSpooler) Fingerprint(b CrashBundle) (string, error) {
	return "", errNotImplemented
}

// Capture stores a bundle or folds it into an equivalent retained entry.
func (s *CrashBundleSpooler) Capture(b CrashBundle) (CaptureResult, error) {
	return CaptureResult{}, errNotImplemented
}

// Enqueue moves a captured bundle into the upload queue.
func (s *CrashBundleSpooler) Enqueue(bundleID string) (UploadTicket, error) {
	return UploadTicket{}, errNotImplemented
}

// Spool lists the bundles still held by the device.
func (s *CrashBundleSpooler) Spool() []BundleView {
	return nil
}

// Upload sends a queued bundle and leaves it awaiting acknowledgement.
func (s *CrashBundleSpooler) Upload(ticket UploadTicket, online bool) (UploadResult, error) {
	return UploadResult{}, errNotImplemented
}

// Ack confirms that the collector stored the bundle.
func (s *CrashBundleSpooler) Ack(bundleID, idempotencyKey string) error {
	return errNotImplemented
}

// Evict drops acknowledged or expired bundles and reports the count.
func (s *CrashBundleSpooler) Evict(now time.Time) int {
	return 0
}

// Quota reports bundle count, bytes and in-flight upload usage.
func (s *CrashBundleSpooler) Quota() Quota {
	return Quota{}
}

// Query returns one bundle view by identifier.
func (s *CrashBundleSpooler) Query(bundleID string) (BundleView, bool) {
	return BundleView{}, false
}

// Snapshot serialises the index, budget and unacknowledged uploads.
func (s *CrashBundleSpooler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the spool from a snapshot payload.
func (s *CrashBundleSpooler) Restore(data []byte) error {
	return errNotImplemented
}
