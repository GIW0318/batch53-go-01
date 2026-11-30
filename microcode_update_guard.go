package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidArtifact      = errors.New("invalid microcode artifact")
	ErrInvalidCore          = errors.New("invalid core reference")
	ErrUntrustedSource      = errors.New("untrusted microcode source")
	ErrRevisionNotNewer     = errors.New("revision is not newer than the current generation")
	ErrArtifactNotFound     = errors.New("microcode artifact not found")
	ErrUnknownPackage       = errors.New("unknown processor package")
	ErrStaleGeneration      = errors.New("stale microcode generation")
	ErrCoreNotFound         = errors.New("processor core not registered")
	ErrCoreNotLoaded        = errors.New("core has no loaded microcode")
	ErrVerifyMismatch       = errors.New("core readback does not match loaded revision")
	ErrNoPreviousGeneration = errors.New("no previous microcode generation")
	ErrGenerationLimit      = errors.New("microcode generation retention limit reached")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Core ledger states.
const (
	CoreDiscovered = "discovered"
	CoreLoaded     = "loaded"
	CoreVerified   = "verified"
	CoreFailed     = "failed"
	CoreRolledBack = "rolled_back"
)

// Defaults used when the guard configuration leaves a limit unset.
const (
	DefaultMaxGenerationsPerPackage = 3
	DefaultMaxStagedArtifacts       = 16
)

// GuardConfig carries the retention limits of the microcode ledger.
type GuardConfig struct {
	MaxGenerationsPerPackage int
	MaxStagedArtifacts       int
}

// Artifact is one trusted microcode blob staged for a processor package.
type Artifact struct {
	ID         string
	PackageID  int
	Family     int
	Stepping   int
	Revision   uint32
	Trusted    bool
	Generation int
}

// CoreRef identifies one physical core inside a processor package.
type CoreRef struct {
	PackageID int
	CoreID    int
}

// CoreRecord is the per-core entry of the effective ledger.
type CoreRecord struct {
	Core       CoreRef
	Stepping   int
	Revision   uint32
	Generation int
	Readback   uint32
	State      string
}

// LoadPlan is the batch of cores a staged artifact should be applied to.
type LoadPlan struct {
	PackageID  int
	ArtifactID string
	Generation int
	Revision   uint32
	Targets    []CoreRef
	Skipped    []CoreRef
}

// Stats summarizes the package and core counters of the ledger.
type Stats struct {
	Packages int
	Cores    int
	Loaded   int
	Verified int
	Failed   int
	Pending  int
}

// MicrocodeUpdateGuard keeps the staged artifacts and the per-core ledger.
type MicrocodeUpdateGuard struct {
	cfg GuardConfig
}

// NewMicrocodeUpdateGuard builds an empty microcode ledger.
func NewMicrocodeUpdateGuard(cfg GuardConfig) *MicrocodeUpdateGuard {
	return &MicrocodeUpdateGuard{cfg: cfg}
}

// RegisterCore adds a physical core and its stepping to the inventory.
func (g *MicrocodeUpdateGuard) RegisterCore(core CoreRef, stepping int) error {
	return errNotImplemented
}

// RegisterArtifact stages a trusted artifact and assigns it a generation.
func (g *MicrocodeUpdateGuard) RegisterArtifact(a Artifact) (Artifact, error) {
	return Artifact{}, errNotImplemented
}

// PlanForPackage builds the load plan of an artifact for one package.
func (g *MicrocodeUpdateGuard) PlanForPackage(pkg int, artifactID string) (LoadPlan, error) {
	return LoadPlan{}, errNotImplemented
}

// ApplyCore loads an artifact on one core and records the intended revision.
func (g *MicrocodeUpdateGuard) ApplyCore(core CoreRef, artifactID string) error {
	return errNotImplemented
}

// VerifyCore compares the readback revision with the loaded revision.
func (g *MicrocodeUpdateGuard) VerifyCore(core CoreRef) (CoreRecord, error) {
	return CoreRecord{}, errNotImplemented
}

// SetReadback replaces the simulated readback value of one core.
func (g *MicrocodeUpdateGuard) SetReadback(core CoreRef, revision uint32) error {
	return errNotImplemented
}

// CoresReport lists the core records of one package ordered by core id.
func (g *MicrocodeUpdateGuard) CoresReport(pkg int) ([]CoreRecord, error) {
	return nil, errNotImplemented
}

// PendingCores lists the cores of a package that are not verified yet.
func (g *MicrocodeUpdateGuard) PendingCores(pkg int) ([]CoreRef, error) {
	return nil, errNotImplemented
}

// RollbackPackage returns every core of the package to the previous generation.
func (g *MicrocodeUpdateGuard) RollbackPackage(pkg int) error {
	return errNotImplemented
}

// CurrentGeneration reports the newest staged generation of a package.
func (g *MicrocodeUpdateGuard) CurrentGeneration(pkg int) (int, error) {
	return 0, errNotImplemented
}

// OnboardCore registers a hot-added core and brings it to the current generation.
func (g *MicrocodeUpdateGuard) OnboardCore(core CoreRef, stepping int) error {
	return errNotImplemented
}

// StagedArtifacts lists the retained artifacts of one package by generation.
func (g *MicrocodeUpdateGuard) StagedArtifacts(pkg int) ([]Artifact, error) {
	return nil, errNotImplemented
}

// Stats reports the package and core counters of the ledger.
func (g *MicrocodeUpdateGuard) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the artifacts, the core ledger and the limits.
func (g *MicrocodeUpdateGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (g *MicrocodeUpdateGuard) Restore(data []byte) error {
	return errNotImplemented
}
