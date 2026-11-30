package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidManifest  = errors.New("invalid descriptor manifest")
	ErrServiceExists    = errors.New("service manifest already registered")
	ErrServiceNotFound  = errors.New("service manifest not found")
	ErrManifestCapacity = errors.New("descriptor manifest entry limit reached")
	ErrVersionConflict  = errors.New("descriptor manifest version conflict")
	ErrSensitiveHandle  = errors.New("sensitive descriptor must not be inherited")
	ErrInvalidInstance  = errors.New("invalid service instance")
	ErrInstanceLimit    = errors.New("service instance limit reached")
	ErrLeakedHandle     = errors.New("unlisted descriptor survived the exec")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Descriptor kinds understood by the manifest.
const (
	KindStdio     = "stdio"
	KindListen    = "listen"
	KindFile      = "file"
	KindPipe      = "pipe"
	KindEphemeral = "ephemeral"
)

// Defaults used when the guard configuration leaves a limit unset.
const (
	DefaultMaxEntriesPerService   = 8
	DefaultMaxInstancesPerService = 4
)

// GuardConfig carries the per service limits.
type GuardConfig struct {
	MaxEntriesPerService   int
	MaxInstancesPerService int
}

// Handle is one open descriptor seen before or after an exec.
type Handle struct {
	FD        int
	Kind      string
	Target    string
	Sensitive bool
}

// ServiceManifest lists what a service may keep across an exec.
type ServiceManifest struct {
	Service    string
	AllowKinds []string
	AllowFDs   []int
	DenyFDs    []int
	Version    int
}

// ExecPlan is the descriptor settlement computed before an exec.
type ExecPlan struct {
	Service         string
	ManifestVersion int
	Kept            []int
	Closed          []int
	Blocked         []int
}

// VerifyResult reports the post exec verification of one instance.
type VerifyResult struct {
	Service  string
	Instance string
	Leaked   []int
	Verified bool
}

// Issue is one recorded manifest violation.
type Issue struct {
	Service string
	FD      int
	Reason  string
}

// Stats summarizes the manifest and verification counters.
type Stats struct {
	Services int
	Verified int
	Blocked  int
	Issues   int
}

// ExecFdManifest keeps the service manifests and the instance ledger.
type ExecFdManifest struct {
	cfg GuardConfig
}

// NewExecFdManifest builds an empty descriptor manifest set.
func NewExecFdManifest(cfg GuardConfig) *ExecFdManifest {
	return &ExecFdManifest{cfg: cfg}
}

// RegisterService adds a manifest and assigns version one.
func (m *ExecFdManifest) RegisterService(spec ServiceManifest) (int, error) {
	return 0, errNotImplemented
}

// UpdateManifest replaces a manifest when the expected version matches.
func (m *ExecFdManifest) UpdateManifest(spec ServiceManifest, expectedVersion int) (int, error) {
	return 0, errNotImplemented
}

// ComputeInherited returns the descriptor numbers the service may keep.
func (m *ExecFdManifest) ComputeInherited(service string, handles []Handle) ([]int, error) {
	return nil, errNotImplemented
}

// CheckBeforeExec settles the inherited, closed and blocked descriptors.
func (m *ExecFdManifest) CheckBeforeExec(service string, handles []Handle) (ExecPlan, error) {
	return ExecPlan{}, errNotImplemented
}

// CloseUnlisted returns the descriptor numbers that must be closed.
func (m *ExecFdManifest) CloseUnlisted(service string, handles []Handle) ([]int, error) {
	return nil, errNotImplemented
}

// VerifyAfterExec checks that no unlisted descriptor survived the exec.
func (m *ExecFdManifest) VerifyAfterExec(service, instance string, survivors []Handle) (VerifyResult, error) {
	return VerifyResult{}, errNotImplemented
}

// BeginInstance accounts for one starting instance of a service.
func (m *ExecFdManifest) BeginInstance(service, instance string) error {
	return errNotImplemented
}

// EndInstance releases one running instance of a service.
func (m *ExecFdManifest) EndInstance(service, instance string) error {
	return errNotImplemented
}

// Manifest returns a copy of the current manifest of a service.
func (m *ExecFdManifest) Manifest(service string) (ServiceManifest, bool) {
	return ServiceManifest{}, false
}

// Issues lists the recorded manifest violations in insertion order.
func (m *ExecFdManifest) Issues() []Issue {
	return nil
}

// Stats reports the manifest and verification counters.
func (m *ExecFdManifest) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the manifests and the instance ledger.
func (m *ExecFdManifest) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the manifest set from a snapshot payload.
func (m *ExecFdManifest) Restore(data []byte) error {
	return errNotImplemented
}
