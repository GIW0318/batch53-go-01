package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

var (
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

type registeredBackupSet struct {
	points          map[string]map[string]struct{}
	requiredTargets []string
	checks          []string
	tempSpace       int
}

type drillRecord struct {
	id            string
	backupSetID   string
	cycle         string
	point         string
	state         DrillState
	checks        []string
	verified      []string
	verifiedSet   map[string]struct{}
	evidence      []Evidence
	tempSpace     int
	tempReserved  bool
	outcomePassed bool
}

// RestoreDrillVerifier plans and verifies restore drills of backup sets.
type RestoreDrillVerifier struct {
	mu              sync.RWMutex
	cfg             DrillConfig
	backupSets      map[string]*registeredBackupSet
	backupSetOrder  []string
	drills          map[string]*drillRecord
	drillOrder      []string
	nextDrillNumber int
}

// NewRestoreDrillVerifier builds an empty verifier with the given limits.
func NewRestoreDrillVerifier(cfg DrillConfig) *RestoreDrillVerifier {
	return &RestoreDrillVerifier{
		cfg:             cfg,
		backupSets:      make(map[string]*registeredBackupSet),
		drills:          make(map[string]*drillRecord),
		nextDrillNumber: 1,
	}
}

func (v *RestoreDrillVerifier) ensureInitialisedLocked() {
	if v.backupSets == nil {
		v.backupSets = make(map[string]*registeredBackupSet)
	}
	if v.drills == nil {
		v.drills = make(map[string]*drillRecord)
	}
	if v.nextDrillNumber <= 0 {
		v.nextDrillNumber = 1
	}
}

func buildBackupSet(spec BackupSetSpec, maxChecks int) (*registeredBackupSet, error) {
	if len(spec.Points) == 0 || len(spec.RequiredTargets) == 0 || len(spec.Checks) == 0 || spec.TempSpace <= 0 {
		return nil, ErrInvalidBackupSet
	}

	points := make(map[string]map[string]struct{}, len(spec.Points))
	for _, point := range spec.Points {
		if strings.TrimSpace(point.ID) == "" {
			return nil, ErrInvalidBackupSet
		}
		if _, exists := points[point.ID]; exists {
			return nil, ErrInvalidBackupSet
		}
		targets := make(map[string]struct{}, len(point.Targets))
		for _, target := range point.Targets {
			targets[target] = struct{}{}
		}
		points[point.ID] = targets
	}

	requiredTargets := append([]string(nil), spec.RequiredTargets...)
	for _, target := range requiredTargets {
		if strings.TrimSpace(target) == "" {
			return nil, ErrInvalidBackupSet
		}
	}

	checks := append([]string(nil), spec.Checks...)
	checkNames := make(map[string]struct{}, len(checks))
	for _, check := range checks {
		if strings.TrimSpace(check) == "" {
			return nil, ErrInvalidBackupSet
		}
		if _, exists := checkNames[check]; exists {
			return nil, ErrInvalidBackupSet
		}
		checkNames[check] = struct{}{}
	}
	if len(checks) > maxChecks {
		return nil, ErrCheckLimit
	}

	return &registeredBackupSet{
		points:          points,
		requiredTargets: requiredTargets,
		checks:          checks,
		tempSpace:       spec.TempSpace,
	}, nil
}

func (s *registeredBackupSet) pointCovers(pointID string) bool {
	targets, ok := s.points[pointID]
	if !ok {
		return false
	}
	for _, required := range s.requiredTargets {
		if _, exists := targets[required]; !exists {
			return false
		}
	}
	return true
}

func (d *drillRecord) view() Drill {
	return Drill{
		ID:        d.id,
		BackupSet: d.backupSetID,
		Cycle:     d.cycle,
		Point:     d.point,
		State:     d.state,
		Checks:    append([]string(nil), d.checks...),
		Verified:  append([]string(nil), d.verified...),
		TempSpace: d.tempSpace,
	}
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func (v *RestoreDrillVerifier) activeDrillsLocked() int {
	active := 0
	for _, id := range v.drillOrder {
		switch v.drills[id].state {
		case DrillRestoring, DrillVerifying:
			active++
		}
	}
	return active
}

func (v *RestoreDrillVerifier) tempUsedLocked() int {
	used := 0
	for _, id := range v.drillOrder {
		d := v.drills[id]
		if d.tempReserved {
			used += d.tempSpace
		}
	}
	return used
}

func (v *RestoreDrillVerifier) releaseTempLocked(d *drillRecord) {
	d.tempReserved = false
	d.tempSpace = 0
}

func (v *RestoreDrillVerifier) activeDrillForSetLocked(backupSetID string) bool {
	for _, id := range v.drillOrder {
		d := v.drills[id]
		if d.backupSetID != backupSetID {
			continue
		}
		switch d.state {
		case DrillPlanned, DrillRestoring, DrillVerifying:
			return true
		}
	}
	return false
}

func (v *RestoreDrillVerifier) passedCycleLocked(backupSetID, cycle string) bool {
	for _, id := range v.drillOrder {
		d := v.drills[id]
		if d.backupSetID == backupSetID && d.cycle == cycle && d.outcomePassed {
			return true
		}
	}
	return false
}

// RegisterBackupSet records one backup set with its recovery points and checks.
func (v *RestoreDrillVerifier) RegisterBackupSet(id string, spec BackupSetSpec) error {
	if strings.TrimSpace(id) == "" {
		return ErrInvalidBackupSet
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.ensureInitialisedLocked()

	if _, exists := v.backupSets[id]; exists {
		return ErrBackupSetExists
	}
	backupSet, err := buildBackupSet(spec, v.cfg.MaxChecksPerSet)
	if err != nil {
		return err
	}
	v.backupSets[id] = backupSet
	v.backupSetOrder = append(v.backupSetOrder, id)
	return nil
}

// PlanDrill creates a planned drill for one recovery point in one cycle.
func (v *RestoreDrillVerifier) PlanDrill(backupSetID, cycleID, pointID string) (Drill, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ensureInitialisedLocked()

	backupSet, ok := v.backupSets[backupSetID]
	if !ok {
		return Drill{}, ErrBackupSetNotFound
	}
	if strings.TrimSpace(cycleID) == "" {
		return Drill{}, ErrInvalidCycle
	}
	if _, ok := backupSet.points[pointID]; !ok {
		return Drill{}, ErrRecoveryPointNotFound
	}
	if !backupSet.pointCovers(pointID) {
		return Drill{}, ErrTargetMissing
	}
	if v.activeDrillForSetLocked(backupSetID) {
		return Drill{}, ErrDrillInProgress
	}
	if v.passedCycleLocked(backupSetID, cycleID) {
		return Drill{}, ErrCycleAlreadyPassed
	}

	for {
		id := fmt.Sprintf("drill-%d", v.nextDrillNumber)
		v.nextDrillNumber++
		if _, exists := v.drills[id]; exists {
			continue
		}
		d := &drillRecord{
			id:          id,
			backupSetID: backupSetID,
			cycle:       cycleID,
			point:       pointID,
			state:       DrillPlanned,
			checks:      append([]string(nil), backupSet.checks...),
			verifiedSet: make(map[string]struct{}),
		}
		v.drills[id] = d
		v.drillOrder = append(v.drillOrder, id)
		return d.view(), nil
	}
}

// StartDrill moves a planned drill into restoring and takes isolated space.
func (v *RestoreDrillVerifier) StartDrill(drillID string) (Drill, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ensureInitialisedLocked()

	d, ok := v.drills[drillID]
	if !ok {
		return Drill{}, ErrDrillNotFound
	}
	if d.state == DrillRestoring {
		return d.view(), nil
	}
	if d.state != DrillPlanned {
		return Drill{}, ErrInvalidState
	}
	if v.activeDrillsLocked() >= v.cfg.MaxActiveDrills {
		return Drill{}, ErrActiveDrillLimit
	}

	backupSet := v.backupSets[d.backupSetID]
	used := v.tempUsedLocked()
	if backupSet.tempSpace > v.cfg.TempSpaceCapacity-used {
		return Drill{}, ErrTempSpaceExhausted
	}

	d.state = DrillRestoring
	d.tempSpace = backupSet.tempSpace
	d.tempReserved = true
	return d.view(), nil
}

// ReportRestore records the restore outcome of a running drill.
func (v *RestoreDrillVerifier) ReportRestore(drillID string, succeeded bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	d, ok := v.drills[drillID]
	if !ok {
		return ErrDrillNotFound
	}
	if d.state != DrillRestoring {
		return ErrInvalidState
	}
	if succeeded {
		d.state = DrillVerifying
		return nil
	}

	d.state = DrillFailed
	d.outcomePassed = false
	v.releaseTempLocked(d)
	return nil
}

// Verify records one check result and decides the drill when all checks are in.
func (v *RestoreDrillVerifier) Verify(drillID, check string, passed bool) (Drill, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	d, ok := v.drills[drillID]
	if !ok {
		return Drill{}, ErrDrillNotFound
	}
	if d.state != DrillVerifying {
		return Drill{}, ErrInvalidState
	}
	if !containsString(d.checks, check) {
		return Drill{}, ErrUnknownCheck
	}
	if _, recorded := d.verifiedSet[check]; recorded {
		return Drill{}, ErrCheckRecorded
	}
	if len(d.evidence) >= v.cfg.MaxEvidence {
		return Drill{}, ErrEvidenceLimit
	}

	d.evidence = append(d.evidence, Evidence{
		DrillID: d.id,
		Kind:    "check",
		Check:   check,
		Passed:  passed,
	})
	d.verified = append(d.verified, check)
	d.verifiedSet[check] = struct{}{}

	if !passed {
		d.state = DrillFailed
		d.outcomePassed = false
		v.releaseTempLocked(d)
		return d.view(), nil
	}
	if len(d.verified) == len(d.checks) {
		d.state = DrillPassed
		d.outcomePassed = true
	}
	return d.view(), nil
}

// AppendNote appends one explanatory note to the evidence of a drill.
func (v *RestoreDrillVerifier) AppendNote(drillID, note string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	d, ok := v.drills[drillID]
	if !ok {
		return ErrDrillNotFound
	}
	if strings.TrimSpace(note) == "" {
		return ErrNoteRequired
	}
	if len(d.evidence) >= v.cfg.MaxEvidence {
		return ErrEvidenceLimit
	}
	d.evidence = append(d.evidence, Evidence{
		DrillID: d.id,
		Kind:    "note",
		Text:    note,
	})
	return nil
}

// Archive closes a passed or failed drill and releases its isolated space.
func (v *RestoreDrillVerifier) Archive(drillID string) (Drill, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	d, ok := v.drills[drillID]
	if !ok {
		return Drill{}, ErrDrillNotFound
	}
	if d.state != DrillPassed && d.state != DrillFailed {
		return Drill{}, ErrInvalidState
	}
	d.state = DrillArchived
	v.releaseTempLocked(d)
	return d.view(), nil
}

// DrillState returns one drill by identifier.
func (v *RestoreDrillVerifier) DrillState(drillID string) (Drill, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	d, ok := v.drills[drillID]
	if !ok {
		return Drill{}, false
	}
	return d.view(), true
}

// History lists the drills of one backup set in creation order.
func (v *RestoreDrillVerifier) History(backupSetID string) []Drill {
	v.mu.RLock()
	defer v.mu.RUnlock()

	history := make([]Drill, 0)
	for _, id := range v.drillOrder {
		d := v.drills[id]
		if d.backupSetID == backupSetID {
			history = append(history, d.view())
		}
	}
	return history
}

// Evidence lists the immutable records of one drill.
func (v *RestoreDrillVerifier) Evidence(drillID string) []Evidence {
	v.mu.RLock()
	defer v.mu.RUnlock()

	d, ok := v.drills[drillID]
	if !ok {
		return nil
	}
	return append([]Evidence(nil), d.evidence...)
}

// TempUsage reports the isolated restoration space.
func (v *RestoreDrillVerifier) TempUsage() TempUsage {
	v.mu.RLock()
	defer v.mu.RUnlock()

	usage := TempUsage{
		Capacity: v.cfg.TempSpaceCapacity,
		Drills:   make([]string, 0),
	}
	for _, id := range v.drillOrder {
		d := v.drills[id]
		if !d.tempReserved {
			continue
		}
		usage.Used += d.tempSpace
		usage.Drills = append(usage.Drills, d.id)
	}
	return usage
}

// Stats reports verifier wide counters.
func (v *RestoreDrillVerifier) Stats() Stats {
	v.mu.RLock()
	defer v.mu.RUnlock()

	stats := Stats{
		BackupSets: len(v.backupSets),
		Drills:     len(v.drills),
	}
	for _, id := range v.drillOrder {
		d := v.drills[id]
		switch d.state {
		case DrillRestoring, DrillVerifying:
			stats.Active++
		case DrillArchived:
			stats.Archived++
		}
		if d.tempReserved {
			stats.TempUsed += d.tempSpace
		}
	}
	return stats
}

const snapshotVersion = 1

type verifierSnapshot struct {
	Version         int                 `json:"version"`
	Config          DrillConfig         `json:"config"`
	NextDrillNumber int                 `json:"next_drill_number"`
	BackupSets      []snapshotBackupSet `json:"backup_sets"`
	Drills          []snapshotDrill     `json:"drills"`
}

type snapshotBackupSet struct {
	ID   string        `json:"id"`
	Spec BackupSetSpec `json:"spec"`
}

type snapshotDrill struct {
	ID            string     `json:"id"`
	BackupSet     string     `json:"backup_set"`
	Cycle         string     `json:"cycle"`
	Point         string     `json:"point"`
	State         DrillState `json:"state"`
	Checks        []string   `json:"checks"`
	Verified      []string   `json:"verified"`
	Evidence      []Evidence `json:"evidence"`
	TempSpace     int        `json:"temp_space"`
	TempReserved  bool       `json:"temp_reserved"`
	OutcomePassed bool       `json:"outcome_passed"`
}

type restoredState struct {
	cfg             DrillConfig
	backupSets      map[string]*registeredBackupSet
	backupSetOrder  []string
	drills          map[string]*drillRecord
	drillOrder      []string
	nextDrillNumber int
}

// Snapshot serialises backup sets, drills, checks and evidence.
func (v *RestoreDrillVerifier) Snapshot() ([]byte, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	nextDrillNumber := v.nextDrillNumber
	if nextDrillNumber <= 0 {
		nextDrillNumber = 1
	}
	snapshot := verifierSnapshot{
		Version:         snapshotVersion,
		Config:          v.cfg,
		NextDrillNumber: nextDrillNumber,
		BackupSets:      make([]snapshotBackupSet, 0, len(v.backupSetOrder)),
		Drills:          make([]snapshotDrill, 0, len(v.drillOrder)),
	}
	for _, id := range v.backupSetOrder {
		backupSet := v.backupSets[id]
		spec := BackupSetSpec{
			RequiredTargets: append([]string(nil), backupSet.requiredTargets...),
			Checks:          append([]string(nil), backupSet.checks...),
			TempSpace:       backupSet.tempSpace,
		}
		pointIDs := make([]string, 0, len(backupSet.points))
		for pointID := range backupSet.points {
			pointIDs = append(pointIDs, pointID)
		}
		// Recovery point order is not semantically significant. Sorting makes
		// repeated snapshots deterministic even though points are held in a map.
		sortStrings(pointIDs)
		for _, pointID := range pointIDs {
			targetSet := backupSet.points[pointID]
			targets := make([]string, 0, len(targetSet))
			for target := range targetSet {
				targets = append(targets, target)
			}
			sortStrings(targets)
			spec.Points = append(spec.Points, RecoveryPoint{ID: pointID, Targets: targets})
		}
		snapshot.BackupSets = append(snapshot.BackupSets, snapshotBackupSet{ID: id, Spec: spec})
	}
	for _, id := range v.drillOrder {
		d := v.drills[id]
		snapshot.Drills = append(snapshot.Drills, snapshotDrill{
			ID:            d.id,
			BackupSet:     d.backupSetID,
			Cycle:         d.cycle,
			Point:         d.point,
			State:         d.state,
			Checks:        append([]string(nil), d.checks...),
			Verified:      append([]string(nil), d.verified...),
			Evidence:      append([]Evidence(nil), d.evidence...),
			TempSpace:     d.tempSpace,
			TempReserved:  d.tempReserved,
			OutcomePassed: d.outcomePassed,
		})
	}
	return json.Marshal(snapshot)
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func restoreStateFromSnapshot(snapshot verifierSnapshot) (*restoredState, error) {
	if snapshot.Version != snapshotVersion || snapshot.NextDrillNumber <= 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.Config.MaxActiveDrills < 0 || snapshot.Config.MaxChecksPerSet < 0 ||
		snapshot.Config.MaxEvidence < 0 || snapshot.Config.TempSpaceCapacity < 0 {
		return nil, ErrBadSnapshot
	}

	state := &restoredState{
		cfg:             snapshot.Config,
		backupSets:      make(map[string]*registeredBackupSet, len(snapshot.BackupSets)),
		backupSetOrder:  make([]string, 0, len(snapshot.BackupSets)),
		drills:          make(map[string]*drillRecord, len(snapshot.Drills)),
		drillOrder:      make([]string, 0, len(snapshot.Drills)),
		nextDrillNumber: snapshot.NextDrillNumber,
	}

	for _, savedSet := range snapshot.BackupSets {
		if strings.TrimSpace(savedSet.ID) == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.backupSets[savedSet.ID]; exists {
			return nil, ErrBadSnapshot
		}
		backupSet, err := buildBackupSet(savedSet.Spec, snapshot.Config.MaxChecksPerSet)
		if err != nil {
			return nil, ErrBadSnapshot
		}
		state.backupSets[savedSet.ID] = backupSet
		state.backupSetOrder = append(state.backupSetOrder, savedSet.ID)
	}

	tempUsed := 0
	active := 0
	activeByBackupSet := make(map[string]struct{})
	passedCycles := make(map[string]struct{})
	for _, savedDrill := range snapshot.Drills {
		if strings.TrimSpace(savedDrill.ID) == "" || strings.TrimSpace(savedDrill.Cycle) == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.drills[savedDrill.ID]; exists {
			return nil, ErrBadSnapshot
		}
		backupSet, ok := state.backupSets[savedDrill.BackupSet]
		if !ok || !backupSet.pointCovers(savedDrill.Point) {
			return nil, ErrBadSnapshot
		}
		if !sameStrings(savedDrill.Checks, backupSet.checks) || len(savedDrill.Evidence) > snapshot.Config.MaxEvidence {
			return nil, ErrBadSnapshot
		}

		switch savedDrill.State {
		case DrillPlanned, DrillRestoring, DrillVerifying, DrillPassed, DrillFailed, DrillArchived:
		default:
			return nil, ErrBadSnapshot
		}

		verifiedSet := make(map[string]struct{}, len(savedDrill.Verified))
		for _, check := range savedDrill.Verified {
			if !containsString(backupSet.checks, check) {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := verifiedSet[check]; duplicate {
				return nil, ErrBadSnapshot
			}
			verifiedSet[check] = struct{}{}
		}

		checkEvidence := make(map[string]Evidence)
		for _, evidence := range savedDrill.Evidence {
			if evidence.DrillID != savedDrill.ID {
				return nil, ErrBadSnapshot
			}
			switch evidence.Kind {
			case "check":
				if !containsString(backupSet.checks, evidence.Check) {
					return nil, ErrBadSnapshot
				}
				if _, duplicate := checkEvidence[evidence.Check]; duplicate {
					return nil, ErrBadSnapshot
				}
				checkEvidence[evidence.Check] = evidence
			case "note":
				if strings.TrimSpace(evidence.Text) == "" {
					return nil, ErrBadSnapshot
				}
			default:
				return nil, ErrBadSnapshot
			}
		}
		if len(checkEvidence) != len(verifiedSet) {
			return nil, ErrBadSnapshot
		}
		for check := range verifiedSet {
			if _, ok := checkEvidence[check]; !ok {
				return nil, ErrBadSnapshot
			}
		}

		d := &drillRecord{
			id:            savedDrill.ID,
			backupSetID:   savedDrill.BackupSet,
			cycle:         savedDrill.Cycle,
			point:         savedDrill.Point,
			state:         savedDrill.State,
			checks:        append([]string(nil), savedDrill.Checks...),
			verified:      append([]string(nil), savedDrill.Verified...),
			verifiedSet:   verifiedSet,
			evidence:      append([]Evidence(nil), savedDrill.Evidence...),
			tempSpace:     savedDrill.TempSpace,
			tempReserved:  savedDrill.TempReserved,
			outcomePassed: savedDrill.OutcomePassed,
		}

		if err := validateSnapshotDrill(d, backupSet, snapshot.Config); err != nil {
			return nil, err
		}
		if d.state == DrillRestoring {
			d.state = DrillFailed
			d.outcomePassed = false
			d.tempSpace = 0
			d.tempReserved = false
		}

		switch d.state {
		case DrillPlanned, DrillRestoring, DrillVerifying:
			if _, exists := activeByBackupSet[d.backupSetID]; exists {
				return nil, ErrBadSnapshot
			}
			activeByBackupSet[d.backupSetID] = struct{}{}
		}
		if d.outcomePassed {
			cycleKey := d.backupSetID + "\x00" + d.cycle
			if _, exists := passedCycles[cycleKey]; exists {
				return nil, ErrBadSnapshot
			}
			passedCycles[cycleKey] = struct{}{}
		}

		switch d.state {
		case DrillRestoring, DrillVerifying:
			active++
		}
		if d.tempReserved {
			tempUsed += d.tempSpace
		}
		state.drills[d.id] = d
		state.drillOrder = append(state.drillOrder, d.id)
	}

	if active > snapshot.Config.MaxActiveDrills || tempUsed > snapshot.Config.TempSpaceCapacity {
		return nil, ErrBadSnapshot
	}
	return state, nil
}

func validateSnapshotDrill(d *drillRecord, backupSet *registeredBackupSet, cfg DrillConfig) error {
	allVerified := len(d.verified) == len(d.checks) && len(d.checks) > 0
	allChecksPassed := true
	for _, evidence := range d.evidence {
		if evidence.Kind == "check" && !evidence.Passed {
			allChecksPassed = false
			break
		}
	}

	switch d.state {
	case DrillPlanned:
		if len(d.verified) != 0 || d.tempReserved || d.tempSpace != 0 || d.outcomePassed {
			return ErrBadSnapshot
		}
	case DrillRestoring:
		if len(d.verified) != 0 || !d.tempReserved || d.tempSpace != backupSet.tempSpace || d.outcomePassed {
			return ErrBadSnapshot
		}
	case DrillVerifying:
		if !d.tempReserved || d.tempSpace != backupSet.tempSpace || d.outcomePassed || allVerified {
			return ErrBadSnapshot
		}
	case DrillPassed:
		if !allVerified || !allChecksPassed || !d.tempReserved || d.tempSpace != backupSet.tempSpace || !d.outcomePassed {
			return ErrBadSnapshot
		}
	case DrillFailed:
		if d.tempReserved || d.tempSpace != 0 || d.outcomePassed {
			return ErrBadSnapshot
		}
		if len(d.verified) > 0 && allChecksPassed {
			return ErrBadSnapshot
		}
	case DrillArchived:
		if d.tempReserved || d.tempSpace != 0 {
			return ErrBadSnapshot
		}
		if d.outcomePassed && (!allVerified || !allChecksPassed) {
			return ErrBadSnapshot
		}
		if !d.outcomePassed && allVerified && allChecksPassed {
			return ErrBadSnapshot
		}
	}

	if cfg.MaxEvidence < 0 {
		return ErrBadSnapshot
	}
	return nil
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// Restore replaces the verifier state from a snapshot payload.
func (v *RestoreDrillVerifier) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot verifierSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}

	state, err := restoreStateFromSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg = state.cfg
	v.backupSets = state.backupSets
	v.backupSetOrder = state.backupSetOrder
	v.drills = state.drills
	v.drillOrder = state.drillOrder
	v.nextDrillNumber = state.nextDrillNumber
	return nil
}
