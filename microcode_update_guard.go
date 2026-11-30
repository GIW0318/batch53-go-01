package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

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

const snapshotMagic = "microcode-update-guard-v1"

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

type artifactKey struct {
	pkg int
	id  string
}

type artifactRecord struct {
	Artifact
}

type coreEntry struct {
	ref        CoreRef
	stepping   int
	revision   uint32
	generation int
	readback   uint32
	state      string
	pending    bool
	history    map[int]uint32
}

type packageState struct {
	id                int
	cores             map[int]*coreEntry
	artifacts         []*artifactRecord
	nextGeneration    int
	currentGeneration int
}

// MicrocodeUpdateGuard keeps the staged artifacts and the per-core ledger.
type MicrocodeUpdateGuard struct {
	mu        sync.Mutex
	cfg       GuardConfig
	packages  map[int]*packageState
	artifacts map[artifactKey]*artifactRecord
}

// NewMicrocodeUpdateGuard builds an empty microcode ledger.
func NewMicrocodeUpdateGuard(cfg GuardConfig) *MicrocodeUpdateGuard {
	if cfg.MaxGenerationsPerPackage <= 0 {
		cfg.MaxGenerationsPerPackage = DefaultMaxGenerationsPerPackage
	}
	if cfg.MaxStagedArtifacts <= 0 {
		cfg.MaxStagedArtifacts = DefaultMaxStagedArtifacts
	}
	return &MicrocodeUpdateGuard{
		cfg:       cfg,
		packages:  make(map[int]*packageState),
		artifacts: make(map[artifactKey]*artifactRecord),
	}
}

func validCoreRef(core CoreRef) bool {
	return core.PackageID >= 0 && core.CoreID >= 0
}

func (g *MicrocodeUpdateGuard) packageFor(id int) (*packageState, error) {
	pkg := g.packages[id]
	if pkg == nil {
		return nil, ErrUnknownPackage
	}
	return pkg, nil
}

func (g *MicrocodeUpdateGuard) artifactFor(pkg int, id string) (*artifactRecord, error) {
	rec := g.artifacts[artifactKey{pkg: pkg, id: id}]
	if rec == nil {
		return nil, ErrArtifactNotFound
	}
	return rec, nil
}

func (g *MicrocodeUpdateGuard) coreFor(core CoreRef) (*packageState, *coreEntry, error) {
	if !validCoreRef(core) {
		return nil, nil, ErrInvalidCore
	}
	pkg, err := g.packageFor(core.PackageID)
	if err != nil {
		return nil, nil, ErrCoreNotFound
	}
	entry := pkg.cores[core.CoreID]
	if entry == nil {
		return nil, nil, ErrCoreNotFound
	}
	return pkg, entry, nil
}

func (e *coreEntry) record() CoreRecord {
	return CoreRecord{
		Core:       e.ref,
		Stepping:   e.stepping,
		Revision:   e.revision,
		Generation: e.generation,
		Readback:   e.readback,
		State:      e.state,
	}
}

func sortedCoreIDs(pkg *packageState) []int {
	ids := make([]int, 0, len(pkg.cores))
	for id := range pkg.cores {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// RegisterCore adds a physical core and its stepping to the inventory.
func (g *MicrocodeUpdateGuard) RegisterCore(core CoreRef, stepping int) error {
	if !validCoreRef(core) || stepping < 0 {
		return ErrInvalidCore
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	pkg := g.packages[core.PackageID]
	if pkg == nil {
		pkg = &packageState{
			id:             core.PackageID,
			cores:          make(map[int]*coreEntry),
			nextGeneration: 1,
		}
		g.packages[core.PackageID] = pkg
	}
	if existing := pkg.cores[core.CoreID]; existing != nil {
		if existing.stepping != stepping {
			return ErrInvalidCore
		}
		return nil
	}
	pkg.cores[core.CoreID] = &coreEntry{
		ref:      core,
		stepping: stepping,
		state:    CoreDiscovered,
		history:  make(map[int]uint32),
	}
	return nil
}

func (p *packageState) latestRevision(stepping int) (uint32, bool) {
	var latest uint32
	found := false
	for _, rec := range p.artifacts {
		if rec.Stepping == stepping && (!found || rec.Revision > latest) {
			latest = rec.Revision
			found = true
		}
	}
	return latest, found
}

func (g *MicrocodeUpdateGuard) canPrune(pkg *packageState, rec *artifactRecord) bool {
	if rec.Generation >= pkg.currentGeneration {
		return false
	}
	verified := false
	for _, core := range pkg.cores {
		if core.generation == rec.Generation {
			return false
		}
		if _, used := core.history[rec.Generation]; used {
			if core.generation <= rec.Generation || core.state != CoreVerified {
				return false
			}
			verified = true
		}
	}
	return verified
}

func (g *MicrocodeUpdateGuard) pruneCandidates(pkg *packageState, need int) []*artifactRecord {
	candidates := make([]*artifactRecord, 0, need)
	for _, rec := range pkg.artifacts {
		if len(candidates) == need {
			break
		}
		if g.canPrune(pkg, rec) {
			candidates = append(candidates, rec)
		}
	}
	return candidates
}

func (g *MicrocodeUpdateGuard) removeArtifact(pkg *packageState, rec *artifactRecord) {
	delete(g.artifacts, artifactKey{pkg: pkg.id, id: rec.ID})
	for i, candidate := range pkg.artifacts {
		if candidate == rec {
			pkg.artifacts = append(pkg.artifacts[:i], pkg.artifacts[i+1:]...)
			break
		}
	}
}

// RegisterArtifact stages a trusted artifact and assigns it a generation.
func (g *MicrocodeUpdateGuard) RegisterArtifact(a Artifact) (Artifact, error) {
	if !a.Trusted {
		return Artifact{}, ErrUntrustedSource
	}
	if strings.TrimSpace(a.ID) == "" || a.Revision == 0 {
		return Artifact{}, ErrInvalidArtifact
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	pkg := g.packages[a.PackageID]
	if pkg == nil {
		return Artifact{}, ErrUnknownPackage
	}

	key := artifactKey{pkg: a.PackageID, id: a.ID}
	if existing := g.artifacts[key]; existing != nil {
		return existing.Artifact, nil
	}

	if latest, found := pkg.latestRevision(a.Stepping); found && a.Revision <= latest {
		return Artifact{}, ErrRevisionNotNewer
	}

	maxGenerations := g.cfg.MaxGenerationsPerPackage
	maxArtifacts := g.cfg.MaxStagedArtifacts
	need := len(pkg.artifacts) + 1
	over := 0
	if need > maxGenerations && need-maxGenerations > over {
		over = need - maxGenerations
	}
	if need > maxArtifacts && need-maxArtifacts > over {
		over = need - maxArtifacts
	}

	if over > 0 {
		candidates := g.pruneCandidates(pkg, over)
		if len(candidates) < over {
			return Artifact{}, ErrGenerationLimit
		}
		for _, rec := range candidates {
			g.removeArtifact(pkg, rec)
		}
	}

	if pkg.nextGeneration < 1 {
		pkg.nextGeneration = 1
	}
	a.Generation = pkg.nextGeneration
	pkg.nextGeneration++

	rec := &artifactRecord{Artifact: a}
	g.artifacts[key] = rec
	pkg.artifacts = append(pkg.artifacts, rec)
	sort.Slice(pkg.artifacts, func(i, j int) bool {
		return pkg.artifacts[i].Generation < pkg.artifacts[j].Generation
	})
	if a.Generation > pkg.currentGeneration {
		pkg.currentGeneration = a.Generation
	}
	return a, nil
}

// PlanForPackage builds the load plan of an artifact for one package.
func (g *MicrocodeUpdateGuard) PlanForPackage(pkgID int, artifactID string) (LoadPlan, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pkg, err := g.packageFor(pkgID)
	if err != nil {
		return LoadPlan{}, err
	}
	rec, err := g.artifactFor(pkgID, artifactID)
	if err != nil {
		return LoadPlan{}, err
	}

	plan := LoadPlan{
		PackageID:  pkgID,
		ArtifactID: rec.ID,
		Generation: rec.Generation,
		Revision:   rec.Revision,
		Targets:    make([]CoreRef, 0),
		Skipped:    make([]CoreRef, 0),
	}
	for _, id := range sortedCoreIDs(pkg) {
		core := pkg.cores[id]
		if core.stepping == rec.Stepping {
			plan.Targets = append(plan.Targets, core.ref)
		} else {
			plan.Skipped = append(plan.Skipped, core.ref)
		}
	}
	return plan, nil
}

func (g *MicrocodeUpdateGuard) rememberPriorRevisions(pkg *packageState, core *coreEntry, generation int) {
	if core.generation > 0 {
		core.history[core.generation] = core.revision
	}
	for _, rec := range pkg.artifacts {
		if rec.Generation < generation && rec.Stepping == core.stepping {
			core.history[rec.Generation] = rec.Revision
		}
	}
}

// ApplyCore loads an artifact on one core and records the intended revision.
func (g *MicrocodeUpdateGuard) ApplyCore(core CoreRef, artifactID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	pkg, entry, err := g.coreFor(core)
	if err != nil {
		return err
	}
	rec, err := g.artifactFor(core.PackageID, artifactID)
	if err != nil {
		return err
	}
	if rec.Generation < entry.generation {
		return ErrStaleGeneration
	}

	g.rememberPriorRevisions(pkg, entry, rec.Generation)
	entry.revision = rec.Revision
	entry.generation = rec.Generation
	entry.readback = rec.Revision
	entry.state = CoreLoaded
	entry.pending = true
	return nil
}

// VerifyCore compares the readback revision with the loaded revision.
func (g *MicrocodeUpdateGuard) VerifyCore(core CoreRef) (CoreRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	_, entry, err := g.coreFor(core)
	if err != nil {
		return CoreRecord{}, err
	}
	if entry.generation == 0 {
		return CoreRecord{}, ErrCoreNotLoaded
	}
	if entry.readback != entry.revision {
		entry.state = CoreFailed
		entry.pending = true
		return entry.record(), ErrVerifyMismatch
	}
	entry.state = CoreVerified
	entry.pending = false
	return entry.record(), nil
}

// SetReadback replaces the simulated readback value of one core.
func (g *MicrocodeUpdateGuard) SetReadback(core CoreRef, revision uint32) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	_, entry, err := g.coreFor(core)
	if err != nil {
		return err
	}
	entry.readback = revision
	return nil
}

// CoresReport lists the core records of one package ordered by core id.
func (g *MicrocodeUpdateGuard) CoresReport(pkgID int) ([]CoreRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pkg, err := g.packageFor(pkgID)
	if err != nil {
		return nil, err
	}
	records := make([]CoreRecord, 0, len(pkg.cores))
	for _, id := range sortedCoreIDs(pkg) {
		records = append(records, pkg.cores[id].record())
	}
	return records, nil
}

// PendingCores lists the cores of a package that are not verified yet.
func (g *MicrocodeUpdateGuard) PendingCores(pkgID int) ([]CoreRef, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pkg, err := g.packageFor(pkgID)
	if err != nil {
		return nil, err
	}
	pending := make([]CoreRef, 0)
	for _, id := range sortedCoreIDs(pkg) {
		core := pkg.cores[id]
		if core.pending {
			pending = append(pending, core.ref)
		}
	}
	return pending, nil
}

func latestArtifactForStepping(artifacts []*artifactRecord, stepping int, before int) *artifactRecord {
	var best *artifactRecord
	for _, rec := range artifacts {
		if rec.Stepping != stepping {
			continue
		}
		if before > 0 && rec.Generation >= before {
			continue
		}
		if best == nil || rec.Generation > best.Generation {
			best = rec
		}
	}
	return best
}

// RollbackPackage returns every core of the package to the previous generation.
func (g *MicrocodeUpdateGuard) RollbackPackage(pkgID int) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	pkg, err := g.packageFor(pkgID)
	if err != nil {
		return err
	}
	if len(pkg.artifacts) < 2 {
		return ErrNoPreviousGeneration
	}

	top := pkg.artifacts[len(pkg.artifacts)-1]
	remaining := pkg.artifacts[:len(pkg.artifacts)-1]
	target := remaining[len(remaining)-1]

	for _, id := range sortedCoreIDs(pkg) {
		core := pkg.cores[id]

		fallback := latestArtifactForStepping(remaining, core.stepping, top.Generation)
		if fallback == nil {
			var bestGen int
			var bestRev uint32
			for gen, rev := range core.history {
				if gen < top.Generation && gen > bestGen {
					bestGen = gen
					bestRev = rev
				}
			}
			if bestGen > 0 {
				core.revision = bestRev
				core.generation = bestGen
			} else if target != nil {
				core.revision = target.Revision
				core.generation = target.Generation
			}
		} else {
			core.revision = fallback.Revision
			core.generation = fallback.Generation
		}

		for gen := range core.history {
			if gen >= top.Generation {
				delete(core.history, gen)
			}
		}
		core.readback = core.revision
		core.state = CoreRolledBack
		core.pending = false
	}

	g.removeArtifact(pkg, top)
	pkg.currentGeneration = 0
	for _, rec := range pkg.artifacts {
		if rec.Generation > pkg.currentGeneration {
			pkg.currentGeneration = rec.Generation
		}
	}
	return nil
}

// CurrentGeneration reports the newest staged generation of a package.
func (g *MicrocodeUpdateGuard) CurrentGeneration(pkgID int) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pkg, err := g.packageFor(pkgID)
	if err != nil {
		return 0, err
	}
	return pkg.currentGeneration, nil
}

// OnboardCore registers a hot-added core and brings it to the current generation.
func (g *MicrocodeUpdateGuard) OnboardCore(core CoreRef, stepping int) error {
	if !validCoreRef(core) || stepping < 0 {
		return ErrInvalidCore
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	pkg := g.packages[core.PackageID]
	if pkg == nil {
		pkg = &packageState{
			id:             core.PackageID,
			cores:          make(map[int]*coreEntry),
			nextGeneration: 1,
		}
		g.packages[core.PackageID] = pkg
	}
	entry := pkg.cores[core.CoreID]
	if entry == nil {
		entry = &coreEntry{
			ref:      core,
			stepping: stepping,
			state:    CoreDiscovered,
			history:  make(map[int]uint32),
		}
		pkg.cores[core.CoreID] = entry
	} else if entry.stepping != stepping {
		return ErrInvalidCore
	}

	rec := latestArtifactForStepping(pkg.artifacts, stepping, pkg.currentGeneration+1)
	if rec == nil || rec.Generation < entry.generation {
		return nil
	}
	g.rememberPriorRevisions(pkg, entry, rec.Generation)
	entry.revision = rec.Revision
	entry.generation = rec.Generation
	entry.readback = rec.Revision
	entry.state = CoreLoaded
	entry.pending = true
	return nil
}

// StagedArtifacts lists the retained artifacts of one package by generation.
func (g *MicrocodeUpdateGuard) StagedArtifacts(pkgID int) ([]Artifact, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pkg, err := g.packageFor(pkgID)
	if err != nil {
		return nil, err
	}
	artifacts := make([]Artifact, 0, len(pkg.artifacts))
	for _, rec := range pkg.artifacts {
		artifacts = append(artifacts, rec.Artifact)
	}
	return artifacts, nil
}

// Stats reports the package and core counters of the ledger.
func (g *MicrocodeUpdateGuard) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := Stats{Packages: len(g.packages)}
	for _, pkg := range g.packages {
		for _, core := range pkg.cores {
			stats.Cores++
			switch core.state {
			case CoreLoaded:
				stats.Loaded++
			case CoreVerified:
				stats.Verified++
			case CoreFailed:
				stats.Failed++
			}
			if core.pending {
				stats.Pending++
			}
		}
	}
	return stats
}

type snapshotConfig struct {
	MaxGenerationsPerPackage int `json:"max_generations_per_package"`
	MaxStagedArtifacts       int `json:"max_staged_artifacts"`
}

type snapshotCore struct {
	Core       CoreRef        `json:"core"`
	Stepping   int            `json:"stepping"`
	Revision   uint32         `json:"revision"`
	Generation int            `json:"generation"`
	Readback   uint32         `json:"readback"`
	State      string         `json:"state"`
	Pending    bool           `json:"pending"`
	History    map[int]uint32 `json:"history"`
}

type snapshotPackage struct {
	ID                int            `json:"id"`
	NextGeneration    int            `json:"next_generation"`
	CurrentGeneration int            `json:"current_generation"`
	Artifacts         []Artifact     `json:"artifacts"`
	Cores             []snapshotCore `json:"cores"`
	Pending           []CoreRef      `json:"pending"`
}

type snapshotPayload struct {
	Magic    string            `json:"magic"`
	Config   snapshotConfig    `json:"config"`
	Packages []snapshotPackage `json:"packages"`
}

// Snapshot serialises the artifacts, the core ledger and the limits.
func (g *MicrocodeUpdateGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := snapshotPayload{
		Magic: snapshotMagic,
		Config: snapshotConfig{
			MaxGenerationsPerPackage: g.cfg.MaxGenerationsPerPackage,
			MaxStagedArtifacts:       g.cfg.MaxStagedArtifacts,
		},
		Packages: make([]snapshotPackage, 0, len(g.packages)),
	}
	pkgIDs := make([]int, 0, len(g.packages))
	for id := range g.packages {
		pkgIDs = append(pkgIDs, id)
	}
	sort.Ints(pkgIDs)

	for _, id := range pkgIDs {
		pkg := g.packages[id]
		sp := snapshotPackage{
			ID:                pkg.id,
			NextGeneration:    pkg.nextGeneration,
			CurrentGeneration: pkg.currentGeneration,
			Artifacts:         make([]Artifact, 0, len(pkg.artifacts)),
			Cores:             make([]snapshotCore, 0, len(pkg.cores)),
			Pending:           make([]CoreRef, 0),
		}
		for _, rec := range pkg.artifacts {
			sp.Artifacts = append(sp.Artifacts, rec.Artifact)
		}
		for _, coreID := range sortedCoreIDs(pkg) {
			core := pkg.cores[coreID]
			history := make(map[int]uint32, len(core.history))
			for gen, rev := range core.history {
				history[gen] = rev
			}
			sp.Cores = append(sp.Cores, snapshotCore{
				Core:       core.ref,
				Stepping:   core.stepping,
				Revision:   core.revision,
				Generation: core.generation,
				Readback:   core.readback,
				State:      core.state,
				Pending:    core.pending,
				History:    history,
			})
			if core.pending {
				sp.Pending = append(sp.Pending, core.ref)
			}
		}
		payload.Packages = append(payload.Packages, sp)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func validCoreState(state string) bool {
	switch state {
	case CoreDiscovered, CoreLoaded, CoreVerified, CoreFailed, CoreRolledBack:
		return true
	default:
		return false
	}
}

// Restore replaces the ledger from a snapshot payload.
func (g *MicrocodeUpdateGuard) Restore(data []byte) error {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Magic != snapshotMagic {
		return ErrBadSnapshot
	}
	if payload.Config.MaxGenerationsPerPackage <= 0 || payload.Config.MaxStagedArtifacts <= 0 {
		return ErrBadSnapshot
	}

	packages := make(map[int]*packageState, len(payload.Packages))
	index := make(map[artifactKey]*artifactRecord)
	for _, sp := range payload.Packages {
		if sp.ID < 0 || packages[sp.ID] != nil {
			return ErrBadSnapshot
		}
		if sp.NextGeneration < 1 || sp.CurrentGeneration < 0 {
			return ErrBadSnapshot
		}
		pkg := &packageState{
			id:                sp.ID,
			cores:             make(map[int]*coreEntry),
			nextGeneration:    sp.NextGeneration,
			currentGeneration: sp.CurrentGeneration,
		}
		seenGenerations := make(map[int]bool)
		highest := 0
		for _, artifact := range sp.Artifacts {
			if strings.TrimSpace(artifact.ID) == "" || artifact.Revision == 0 ||
				artifact.PackageID != sp.ID || artifact.Generation <= 0 ||
				artifact.Generation >= sp.NextGeneration || seenGenerations[artifact.Generation] {
				return ErrBadSnapshot
			}
			key := artifactKey{pkg: sp.ID, id: artifact.ID}
			if index[key] != nil {
				return ErrBadSnapshot
			}
			rec := &artifactRecord{Artifact: artifact}
			index[key] = rec
			pkg.artifacts = append(pkg.artifacts, rec)
			seenGenerations[artifact.Generation] = true
			if artifact.Generation > highest {
				highest = artifact.Generation
			}
		}
		sort.Slice(pkg.artifacts, func(i, j int) bool {
			return pkg.artifacts[i].Generation < pkg.artifacts[j].Generation
		})
		if highest != sp.CurrentGeneration {
			return ErrBadSnapshot
		}

		pendingRefs := make(map[int]bool)
		for _, ref := range sp.Pending {
			if ref.PackageID != sp.ID || ref.CoreID < 0 {
				return ErrBadSnapshot
			}
			pendingRefs[ref.CoreID] = true
		}
		for _, sc := range sp.Cores {
			if sc.Core.PackageID != sp.ID || sc.Core.CoreID < 0 || sc.Stepping < 0 ||
				!validCoreState(sc.State) || sc.Generation < 0 ||
				sc.Generation > sp.CurrentGeneration {
				return ErrBadSnapshot
			}
			if pkg.cores[sc.Core.CoreID] != nil {
				return ErrBadSnapshot
			}
			history := make(map[int]uint32, len(sc.History))
			for gen, rev := range sc.History {
				if gen <= 0 || gen >= sp.NextGeneration {
					return ErrBadSnapshot
				}
				history[gen] = rev
			}
			pkg.cores[sc.Core.CoreID] = &coreEntry{
				ref:        sc.Core,
				stepping:   sc.Stepping,
				revision:   sc.Revision,
				generation: sc.Generation,
				readback:   sc.Readback,
				state:      sc.State,
				pending:    sc.Pending || pendingRefs[sc.Core.CoreID],
				history:    history,
			}
		}
		for coreID := range pendingRefs {
			if pkg.cores[coreID] == nil {
				return ErrBadSnapshot
			}
		}
		packages[sp.ID] = pkg
	}

	g.mu.Lock()
	g.cfg = GuardConfig{
		MaxGenerationsPerPackage: payload.Config.MaxGenerationsPerPackage,
		MaxStagedArtifacts:       payload.Config.MaxStagedArtifacts,
	}
	g.packages = packages
	g.artifacts = index
	g.mu.Unlock()
	return nil
}
