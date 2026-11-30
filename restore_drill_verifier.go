package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	// ErrInvalidBackupSet is returned when a backup set description is not usable.
	ErrInvalidBackupSet = errors.New("invalid backup set")
	// ErrBackupSetExists is returned when a backup set id is registered twice.
	ErrBackupSetExists = errors.New("backup set already registered")
	// ErrBackupSetNotFound is returned when a backup set is unknown.
	ErrBackupSetNotFound = errors.New("backup set not found")
	// ErrInvalidCycle is returned when a drill cycle identifier is blank.
	ErrInvalidCycle = errors.New("invalid drill cycle")
	// ErrRecoveryPointNotFound is returned when a recovery point is unknown.
	ErrRecoveryPointNotFound = errors.New("recovery point not found")
	// ErrTargetMissing is returned when a recovery point misses a required target.
	ErrTargetMissing = errors.New("recovery target missing")
	// ErrCheckLimit is returned when a backup set declares too many checks.
	ErrCheckLimit = errors.New("check limit reached")
	// ErrDrillNotFound is returned when a drill identifier is unknown.
	ErrDrillNotFound = errors.New("drill not found")
	// ErrDrillInProgress is returned when the backup set already has an active drill.
	ErrDrillInProgress = errors.New("drill already in progress")
	// ErrCycleAlreadyPassed is returned when the cycle already has a passed drill.
	ErrCycleAlreadyPassed = errors.New("drill cycle already passed")
	// ErrInvalidState is returned when a drill is not in the state the call needs.
	ErrInvalidState = errors.New("invalid drill state")
	// ErrTempSpaceExhausted is returned when the isolated space cannot hold the drill.
	ErrTempSpaceExhausted = errors.New("temporary space exhausted")
	// ErrActiveDrillLimit is returned when the active drill limit is reached.
	ErrActiveDrillLimit = errors.New("active drill limit reached")
	// ErrUnknownCheck is returned when a check is not declared by the backup set.
	ErrUnknownCheck = errors.New("check not declared")
	// ErrCheckRecorded is returned when a check already has a result.
	ErrCheckRecorded = errors.New("check already recorded")
	// ErrEvidenceLimit is returned when the retained evidence is exhausted.
	ErrEvidenceLimit = errors.New("evidence limit reached")
	// ErrNoteRequired is returned when a note carries no text.
	ErrNoteRequired = errors.New("note required")
	// ErrBadSnapshot is returned when a snapshot payload cannot be restored.
	ErrBadSnapshot = errors.New("malformed snapshot payload")
)

// DrillConfig carries the hard limits of the verifier.
type DrillConfig struct {
	MaxActiveDrills   int
	MaxChecksPerSet   int
	MaxEvidence       int
	TempSpaceCapacity int
}

// RecoveryPoint is one restorable point of a backup set.
type RecoveryPoint struct {
	ID      string
	Targets []string
}

// BackupSetSpec describes the points, targets, checks and space of a backup set.
type BackupSetSpec struct {
	Points          []RecoveryPoint
	RequiredTargets []string
	Checks          []string
	TempSpace       int
}

// DrillState is the lifecycle state of one restore drill.
type DrillState string

const (
	// DrillPlanned means the drill exists but has not started.
	DrillPlanned DrillState = "planned"
	// DrillRestoring means the restore is running in isolated space.
	DrillRestoring DrillState = "restoring"
	// DrillVerifying means restore finished and checks are being recorded.
	DrillVerifying DrillState = "verifying"
	// DrillPassed means every mandatory check passed.
	DrillPassed DrillState = "passed"
	// DrillFailed means at least one check failed or the restore failed.
	DrillFailed DrillState = "failed"
	// DrillArchived means the drill is closed for good.
	DrillArchived DrillState = "archived"
)

// Drill is the public view of one restore drill.
type Drill struct {
	ID        string
	BackupSet string
	Cycle     string
	Point     string
	State     DrillState
	Checks    []string
	Verified  []string
	TempSpace int
}

// Evidence is one immutable drill record.
type Evidence struct {
	DrillID string
	Kind    string
	Check   string
	Passed  bool
	Text    string
}

// TempUsage reports the isolated restoration space.
type TempUsage struct {
	Used     int
	Capacity int
	Drills   []string
}

// Stats reports verifier wide counters.
type Stats struct {
	BackupSets int
	Drills     int
	Active     int
	Archived   int
	TempUsed   int
}

// RestoreDrillVerifier plans and verifies restore drills of backup sets.
type RestoreDrillVerifier struct {
	cfg DrillConfig
}

// NewRestoreDrillVerifier builds an empty verifier with the given limits.
func NewRestoreDrillVerifier(cfg DrillConfig) *RestoreDrillVerifier {
	return &RestoreDrillVerifier{cfg: cfg}
}

// RegisterBackupSet records one backup set with its recovery points and checks.
func (v *RestoreDrillVerifier) RegisterBackupSet(id string, spec BackupSetSpec) error {
	return errNotImplemented
}

// PlanDrill creates a planned drill for one recovery point in one cycle.
func (v *RestoreDrillVerifier) PlanDrill(backupSetID, cycleID, pointID string) (Drill, error) {
	return Drill{}, errNotImplemented
}

// StartDrill moves a planned drill into restoring and takes isolated space.
func (v *RestoreDrillVerifier) StartDrill(drillID string) (Drill, error) {
	return Drill{}, errNotImplemented
}

// ReportRestore records the restore outcome of a running drill.
func (v *RestoreDrillVerifier) ReportRestore(drillID string, succeeded bool) error {
	return errNotImplemented
}

// Verify records one check result and decides the drill when all checks are in.
func (v *RestoreDrillVerifier) Verify(drillID, check string, passed bool) (Drill, error) {
	return Drill{}, errNotImplemented
}

// AppendNote appends one explanatory note to the evidence of a drill.
func (v *RestoreDrillVerifier) AppendNote(drillID, note string) error {
	return errNotImplemented
}

// Archive closes a passed or failed drill and releases its isolated space.
func (v *RestoreDrillVerifier) Archive(drillID string) (Drill, error) {
	return Drill{}, errNotImplemented
}

// DrillState returns one drill by identifier.
func (v *RestoreDrillVerifier) DrillState(drillID string) (Drill, bool) {
	return Drill{}, false
}

// History lists the drills of one backup set in creation order.
func (v *RestoreDrillVerifier) History(backupSetID string) []Drill {
	return nil
}

// Evidence lists the immutable records of one drill.
func (v *RestoreDrillVerifier) Evidence(drillID string) []Evidence {
	return nil
}

// TempUsage reports the isolated restoration space.
func (v *RestoreDrillVerifier) TempUsage() TempUsage {
	return TempUsage{}
}

// Stats reports verifier wide counters.
func (v *RestoreDrillVerifier) Stats() Stats {
	return Stats{}
}

// Snapshot serialises backup sets, drills, checks and evidence.
func (v *RestoreDrillVerifier) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the verifier state from a snapshot payload.
func (v *RestoreDrillVerifier) Restore(data []byte) error {
	return errNotImplemented
}
