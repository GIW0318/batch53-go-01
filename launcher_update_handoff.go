package task

import (
	"crypto/sha256"
	"encoding/binary"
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
	ErrInvalidVersion   = errors.New("invalid version")
	ErrVersionExists    = errors.New("version already published")
	ErrVersionLimit     = errors.New("version limit exceeded")
	ErrUnknownVersion   = errors.New("unknown version")
	ErrInvalidChunk     = errors.New("invalid chunk table")
	ErrChunkLimit       = errors.New("chunk limit exceeded")
	ErrUnknownPlan      = errors.New("unknown update plan")
	ErrPlanLimit        = errors.New("update plan limit exceeded")
	ErrPlanClosed       = errors.New("update plan already closed")
	ErrNotDownloaded    = errors.New("plan not downloaded yet")
	ErrNotVerified      = errors.New("plan not verified yet")
	ErrNotStaged        = errors.New("plan not staged yet")
	ErrAlreadyCommitted = errors.New("plan already committed")
	ErrNotCommitted     = errors.New("plan not committed yet")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Plan states reported through Plan, State and Chunks.
const (
	PlanAvailable      = "available"
	PlanDownloaded     = "downloaded"
	PlanVerified       = "verified"
	PlanStaged         = "staged"
	PlanPendingRestart = "pending_restart"
	PlanCommitted      = "committed"
	PlanRolledBack     = "rolled_back"
	PlanUpToDate       = "up_to_date"
)

// Capacity defaults applied when HandoffConfig leaves a field unset.
const (
	DefaultMaxVersions         = 8
	DefaultMaxChunksPerRelease = 16
	DefaultMaxPlans            = 16
	DefaultMaxRetainedVersions = 2
)

const snapshotFormat = "launcher-update-handoff/v1"

// HandoffConfig carries the capacity limits of the launcher.
type HandoffConfig struct {
	MaxVersions         int
	MaxChunksPerRelease int
	MaxPlans            int
	MaxRetainedVersions int
}

// ChunkSpec is one downloaded slice of a release.
type ChunkSpec struct {
	Index int
	Size  int
	Hash  string
}

// Release is one published launcher version.
type Release struct {
	Version   string
	Chunks    []ChunkSpec
	Signature string
}

// Plan is one pending update from a current version to a newer one.
type Plan struct {
	ID          string
	FromVersion string
	ToVersion   string
	ChunkCount  int
	TotalBytes  int
	State       string
	UpToDate    bool
}

// ChunkProgress reports the download progress of one chunk.
type ChunkProgress struct {
	Index      int
	Size       int
	Downloaded bool
	Fetches    int
}

// LauncherState reports the installed and the pending versions.
type LauncherState struct {
	CurrentVersion string
	PendingRestart bool
	PendingVersion string
	Retained       []string
	Plans          int
	PlanStates     map[string]string
}

type releaseRecord struct {
	version   string
	chunks    []ChunkSpec
	signature string
}

type planChunkRecord struct {
	index      int
	size       int
	downloaded bool
	fetches    int
}

type planRecord struct {
	id          string
	fromVersion string
	toVersion   string
	state       string
	upToDate    bool
	chunks      []planChunkRecord
}

// LauncherUpdateHandoff owns releases, plans, chunk progress and handoff state.
type LauncherUpdateHandoff struct {
	mu sync.Mutex

	config HandoffConfig
	now    time.Time

	releases map[string]*releaseRecord
	plans    map[string]*planRecord

	currentVersion string
	retained       []string

	pendingPlanID  string
	pendingVersion string
	clientRunning  bool
}

// NewLauncherUpdateHandoff builds an empty launcher with the given limits.
func NewLauncherUpdateHandoff(config HandoffConfig) *LauncherUpdateHandoff {
	return &LauncherUpdateHandoff{
		config:   normalizeConfig(config),
		releases: make(map[string]*releaseRecord),
		plans:    make(map[string]*planRecord),
	}
}

func normalizeConfig(config HandoffConfig) HandoffConfig {
	if config.MaxVersions <= 0 {
		config.MaxVersions = DefaultMaxVersions
	}
	if config.MaxChunksPerRelease <= 0 {
		config.MaxChunksPerRelease = DefaultMaxChunksPerRelease
	}
	if config.MaxPlans <= 0 {
		config.MaxPlans = DefaultMaxPlans
	}
	if config.MaxRetainedVersions <= 0 {
		config.MaxRetainedVersions = DefaultMaxRetainedVersions
	}
	return config
}

// ComputeSignature derives the release signature over version and chunk table.
func ComputeSignature(version string, chunks []ChunkSpec) string {
	ordered := append([]ChunkSpec(nil), chunks...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Index < ordered[j].Index
	})

	digest := sha256.New()
	writeSignatureField(digest, version)
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], uint64(len(ordered)))
	_, _ = digest.Write(count[:])
	for _, chunk := range ordered {
		binary.BigEndian.PutUint64(count[:], uint64(chunk.Index))
		_, _ = digest.Write(count[:])
		binary.BigEndian.PutUint64(count[:], uint64(chunk.Size))
		_, _ = digest.Write(count[:])
		writeSignatureField(digest, chunk.Hash)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func writeSignatureField(writer io.Writer, value string) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(value)))
	_, _ = writer.Write(size[:])
	_, _ = io.WriteString(writer, value)
}

func canonicalPlanID(fromVersion, toVersion string) string {
	digest := sha256.New()
	writeSignatureField(digest, fromVersion)
	writeSignatureField(digest, toVersion)
	return "plan-" + hex.EncodeToString(digest.Sum(nil)[:16])
}

func compareVersions(left, right string) int {
	for i, j := 0, 0; i < len(left) || j < len(right); {
		if i == len(left) {
			return -1
		}
		if j == len(right) {
			return 1
		}

		if isDigit(left[i]) && isDigit(right[j]) {
			leftEnd := i
			for leftEnd < len(left) && isDigit(left[leftEnd]) {
				leftEnd++
			}
			rightEnd := j
			for rightEnd < len(right) && isDigit(right[rightEnd]) {
				rightEnd++
			}

			leftNumber := strings.TrimLeft(left[i:leftEnd], "0")
			rightNumber := strings.TrimLeft(right[j:rightEnd], "0")
			if leftNumber == "" {
				leftNumber = "0"
			}
			if rightNumber == "" {
				rightNumber = "0"
			}
			if len(leftNumber) < len(rightNumber) {
				return -1
			}
			if len(leftNumber) > len(rightNumber) {
				return 1
			}
			if leftNumber < rightNumber {
				return -1
			}
			if leftNumber > rightNumber {
				return 1
			}
			i, j = leftEnd, rightEnd
			continue
		}

		if left[i] < right[j] {
			return -1
		}
		if left[i] > right[j] {
			return 1
		}
		i++
		j++
	}
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

func isDigit(value byte) bool {
	return value >= '0' && value <= '9'
}

func sortedVersions(versions []string) {
	sort.Slice(versions, func(i, j int) bool {
		return compareVersions(versions[i], versions[j]) < 0
	})
}

// SetNow injects the clock used by download and handoff bookkeeping.
func (l *LauncherUpdateHandoff) SetNow(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = now
}

// Publish registers one release version with its chunk table.
func (l *LauncherUpdateHandoff) Publish(release Release) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	version := strings.TrimSpace(release.Version)
	if version == "" {
		return ErrInvalidVersion
	}
	if len(release.Chunks) == 0 {
		return ErrInvalidChunk
	}
	if len(release.Chunks) > l.config.MaxChunksPerRelease {
		return ErrChunkLimit
	}

	chunks := append([]ChunkSpec(nil), release.Chunks...)
	sort.SliceStable(chunks, func(i, j int) bool {
		return chunks[i].Index < chunks[j].Index
	})
	for index, chunk := range chunks {
		if chunk.Index != index || chunk.Size <= 0 || strings.TrimSpace(chunk.Hash) == "" {
			return ErrInvalidChunk
		}
	}

	if _, exists := l.releases[version]; exists {
		return ErrVersionExists
	}
	if len(l.releases) >= l.config.MaxVersions {
		return ErrVersionLimit
	}

	l.releases[version] = &releaseRecord{
		version:   version,
		chunks:    chunks,
		signature: release.Signature,
	}
	return nil
}

// Check builds or returns the update plan from the current version.
func (l *LauncherUpdateHandoff) Check(current string) (Plan, error) {
	current = strings.TrimSpace(current)
	if current == "" {
		return Plan{}, ErrInvalidVersion
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.releases[current]; !exists {
		return Plan{}, ErrUnknownVersion
	}

	versions := make([]string, 0, len(l.releases))
	for version := range l.releases {
		versions = append(versions, version)
	}
	sortedVersions(versions)
	latest := versions[len(versions)-1]
	id := canonicalPlanID(current, latest)

	if existing, exists := l.plans[id]; exists {
		l.setCurrentVersionLocked(current)
		return planView(existing), nil
	}
	if len(l.plans) >= l.config.MaxPlans {
		return Plan{}, ErrPlanLimit
	}

	target := l.releases[latest]
	plan := &planRecord{
		id:          id,
		fromVersion: current,
		toVersion:   latest,
		state:       PlanAvailable,
		chunks:      make([]planChunkRecord, len(target.chunks)),
	}
	if current == latest {
		plan.state = PlanUpToDate
		plan.upToDate = true
	}
	for index, chunk := range target.chunks {
		plan.chunks[index] = planChunkRecord{
			index: chunk.Index,
			size:  chunk.Size,
		}
	}
	l.plans[id] = plan
	l.setCurrentVersionLocked(current)
	return planView(plan), nil
}

func (l *LauncherUpdateHandoff) setCurrentVersionLocked(version string) {
	l.currentVersion = version
	l.releaseRetainedLocked(version)
}

func planView(plan *planRecord) Plan {
	totalBytes := 0
	for _, chunk := range plan.chunks {
		totalBytes += chunk.size
	}
	return Plan{
		ID:          plan.id,
		FromVersion: plan.fromVersion,
		ToVersion:   plan.toVersion,
		ChunkCount:  len(plan.chunks),
		TotalBytes:  totalBytes,
		State:       plan.state,
		UpToDate:    plan.upToDate,
	}
}

// Download fetches every remaining chunk of one plan.
func (l *LauncherUpdateHandoff) Download(planID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	plan, ok := l.plans[strings.TrimSpace(planID)]
	if !ok {
		return ErrUnknownPlan
	}

	switch plan.state {
	case PlanAvailable:
		for index := range plan.chunks {
			if plan.chunks[index].downloaded {
				continue
			}
			plan.chunks[index].downloaded = true
			plan.chunks[index].fetches++
		}
		plan.state = PlanDownloaded
		return nil
	case PlanDownloaded, PlanVerified, PlanStaged:
		return nil
	default:
		return ErrPlanClosed
	}
}

// Verify recomputes the release signature of one downloaded plan.
func (l *LauncherUpdateHandoff) Verify(planID string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	plan, ok := l.plans[strings.TrimSpace(planID)]
	if !ok {
		return false, ErrUnknownPlan
	}

	switch plan.state {
	case PlanAvailable:
		return false, ErrNotDownloaded
	case PlanDownloaded, PlanVerified, PlanStaged:
		for _, chunk := range plan.chunks {
			if !chunk.downloaded {
				return false, ErrNotDownloaded
			}
		}

		release, exists := l.releases[plan.toVersion]
		if !exists {
			return false, ErrUnknownVersion
		}
		if ComputeSignature(release.version, release.chunks) != release.signature {
			plan.state = PlanDownloaded
			return false, nil
		}
		plan.state = PlanVerified
		return true, nil
	default:
		return false, ErrPlanClosed
	}
}

// Stage prepares one verified plan for the version switch.
func (l *LauncherUpdateHandoff) Stage(planID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	plan, ok := l.plans[strings.TrimSpace(planID)]
	if !ok {
		return ErrUnknownPlan
	}

	switch plan.state {
	case PlanStaged:
		return nil
	case PlanVerified:
		plan.state = PlanStaged
		return nil
	case PlanAvailable, PlanDownloaded:
		return ErrNotVerified
	default:
		return ErrPlanClosed
	}
}

// Commit switches the launcher to the staged version.
func (l *LauncherUpdateHandoff) Commit(planID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	plan, ok := l.plans[strings.TrimSpace(planID)]
	if !ok {
		return ErrUnknownPlan
	}

	switch plan.state {
	case PlanPendingRestart, PlanCommitted:
		return ErrAlreadyCommitted
	case PlanRolledBack, PlanUpToDate:
		return ErrPlanClosed
	case PlanAvailable, PlanDownloaded, PlanVerified:
		return ErrNotStaged
	case PlanStaged:
		// Continue below.
	default:
		return ErrPlanClosed
	}

	if l.pendingPlanID != "" && l.pendingPlanID != plan.id {
		if l.pendingVersion == plan.toVersion {
			return ErrAlreadyCommitted
		}
		return ErrPlanClosed
	}
	if l.currentVersion == plan.toVersion && plan.fromVersion != plan.toVersion {
		return ErrAlreadyCommitted
	}

	if l.clientRunning {
		plan.state = PlanPendingRestart
		l.pendingPlanID = plan.id
		l.pendingVersion = plan.toVersion
		return nil
	}

	l.finishHandoffLocked(plan)
	return nil
}

func (l *LauncherUpdateHandoff) finishHandoffLocked(plan *planRecord) {
	oldVersion := plan.fromVersion
	l.setCurrentVersionLocked(plan.toVersion)
	plan.state = PlanCommitted
	l.pendingPlanID = ""
	l.pendingVersion = ""

	if oldVersion == "" || oldVersion == plan.toVersion {
		return
	}
	l.retainLocked(oldVersion)
}

func (l *LauncherUpdateHandoff) retainLocked(version string) {
	for index, retained := range l.retained {
		if retained == version {
			l.retained = append(l.retained[:index], l.retained[index+1:]...)
			break
		}
	}
	l.retained = append(l.retained, version)
	if len(l.retained) > l.config.MaxRetainedVersions {
		l.retained = append([]string(nil), l.retained[len(l.retained)-l.config.MaxRetainedVersions:]...)
	}
}

func (l *LauncherUpdateHandoff) releaseRetainedLocked(version string) {
	for index, retained := range l.retained {
		if retained == version {
			l.retained = append(l.retained[:index], l.retained[index+1:]...)
			return
		}
	}
}

// Rollback restores the previous version of one committed plan.
func (l *LauncherUpdateHandoff) Rollback(planID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	plan, ok := l.plans[strings.TrimSpace(planID)]
	if !ok {
		return ErrUnknownPlan
	}
	if plan.state != PlanCommitted {
		return ErrNotCommitted
	}

	l.setCurrentVersionLocked(plan.fromVersion)
	plan.state = PlanRolledBack
	return nil
}

// SetClientRunning records whether the game client is currently running.
func (l *LauncherUpdateHandoff) SetClientRunning(running bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.clientRunning = running
	if running || l.pendingPlanID == "" {
		return nil
	}

	plan, ok := l.plans[l.pendingPlanID]
	if ok && plan.state == PlanPendingRestart {
		l.finishHandoffLocked(plan)
		return nil
	}
	l.pendingPlanID = ""
	l.pendingVersion = ""
	return nil
}

// Booted records that one installed version started successfully.
func (l *LauncherUpdateHandoff) Booted(version string) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return ErrInvalidVersion
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.releases[version]; !exists {
		return ErrUnknownVersion
	}
	if l.currentVersion == version {
		l.retained = nil
	}
	return nil
}

// State reports the installed version and the pending handoff.
func (l *LauncherUpdateHandoff) State() (LauncherState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	planStates := make(map[string]string, len(l.plans))
	for id, plan := range l.plans {
		planStates[id] = plan.state
	}
	return LauncherState{
		CurrentVersion: l.currentVersion,
		PendingRestart: l.pendingPlanID != "",
		PendingVersion: l.pendingVersion,
		Retained:       append([]string(nil), l.retained...),
		Plans:          len(l.plans),
		PlanStates:     planStates,
	}, nil
}

// Plan returns one update plan by identifier.
func (l *LauncherUpdateHandoff) Plan(planID string) (Plan, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	plan, ok := l.plans[strings.TrimSpace(planID)]
	if !ok {
		return Plan{}, false
	}
	return planView(plan), true
}

// Chunks reports the download progress of one plan ordered by chunk index.
func (l *LauncherUpdateHandoff) Chunks(planID string) ([]ChunkProgress, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	plan, ok := l.plans[strings.TrimSpace(planID)]
	if !ok {
		return nil, ErrUnknownPlan
	}

	chunks := make([]ChunkProgress, len(plan.chunks))
	for index, chunk := range plan.chunks {
		chunks[index] = ChunkProgress{
			Index:      chunk.index,
			Size:       chunk.size,
			Downloaded: chunk.downloaded,
			Fetches:    chunk.fetches,
		}
	}
	sort.SliceStable(chunks, func(i, j int) bool {
		return chunks[i].Index < chunks[j].Index
	})
	return chunks, nil
}

// Versions returns the published version identifiers ordered ascending.
func (l *LauncherUpdateHandoff) Versions() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	versions := make([]string, 0, len(l.releases))
	for version := range l.releases {
		versions = append(versions, version)
	}
	sortedVersions(versions)
	return versions
}

type snapshotRelease struct {
	Version   string      `json:"version"`
	Chunks    []ChunkSpec `json:"chunks"`
	Signature string      `json:"signature"`
}

type snapshotPlan struct {
	ID          string              `json:"id"`
	FromVersion string              `json:"fromVersion"`
	ToVersion   string              `json:"toVersion"`
	State       string              `json:"state"`
	UpToDate    bool                `json:"upToDate"`
	Chunks      []snapshotPlanChunk `json:"chunks"`
}

type snapshotPlanChunk struct {
	Index      int  `json:"index"`
	Size       int  `json:"size"`
	Downloaded bool `json:"downloaded"`
	Fetches    int  `json:"fetches"`
}

type launcherSnapshot struct {
	Format         string            `json:"format"`
	Releases       []snapshotRelease `json:"releases"`
	Plans          []snapshotPlan    `json:"plans"`
	CurrentVersion string            `json:"currentVersion"`
	Retained       []string          `json:"retained"`
	PendingPlanID  string            `json:"pendingPlanId"`
	PendingVersion string            `json:"pendingVersion"`
}

// Snapshot serialises releases, plans, chunk progress and handoff state.
func (l *LauncherUpdateHandoff) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	versions := make([]string, 0, len(l.releases))
	for version := range l.releases {
		versions = append(versions, version)
	}
	sortedVersions(versions)
	releases := make([]snapshotRelease, 0, len(versions))
	for _, version := range versions {
		release := l.releases[version]
		releases = append(releases, snapshotRelease{
			Version:   release.version,
			Chunks:    append([]ChunkSpec(nil), release.chunks...),
			Signature: release.signature,
		})
	}

	planIDs := make([]string, 0, len(l.plans))
	for id := range l.plans {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)
	plans := make([]snapshotPlan, 0, len(planIDs))
	for _, id := range planIDs {
		plan := l.plans[id]
		chunks := make([]snapshotPlanChunk, len(plan.chunks))
		for index, chunk := range plan.chunks {
			chunks[index] = snapshotPlanChunk{
				Index:      chunk.index,
				Size:       chunk.size,
				Downloaded: chunk.downloaded,
				Fetches:    chunk.fetches,
			}
		}
		plans = append(plans, snapshotPlan{
			ID:          plan.id,
			FromVersion: plan.fromVersion,
			ToVersion:   plan.toVersion,
			State:       plan.state,
			UpToDate:    plan.upToDate,
			Chunks:      chunks,
		})
	}

	payload := launcherSnapshot{
		Format:         snapshotFormat,
		Releases:       releases,
		Plans:          plans,
		CurrentVersion: l.currentVersion,
		Retained:       append([]string(nil), l.retained...),
		PendingPlanID:  l.pendingPlanID,
		PendingVersion: l.pendingVersion,
	}
	return json.Marshal(payload)
}

// Restore replaces the complete launcher state from a snapshot payload.
func (l *LauncherUpdateHandoff) Restore(payload []byte) error {
	if len(payload) == 0 {
		return ErrBadSnapshot
	}
	var snapshot launcherSnapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	releases, plans, retained, err := l.restoreStateLocked(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}
	l.releases = releases
	l.plans = plans
	l.currentVersion = snapshot.CurrentVersion
	l.retained = retained
	l.pendingPlanID = snapshot.PendingPlanID
	l.pendingVersion = snapshot.PendingVersion
	l.clientRunning = false
	return nil
}

func (l *LauncherUpdateHandoff) restoreStateLocked(snapshot launcherSnapshot) (map[string]*releaseRecord, map[string]*planRecord, []string, error) {
	if snapshot.Format != snapshotFormat ||
		len(snapshot.Releases) > l.config.MaxVersions ||
		len(snapshot.Plans) > l.config.MaxPlans ||
		len(snapshot.Retained) > l.config.MaxRetainedVersions {
		return nil, nil, nil, ErrBadSnapshot
	}
	if snapshot.CurrentVersion != strings.TrimSpace(snapshot.CurrentVersion) {
		return nil, nil, nil, ErrBadSnapshot
	}

	releases := make(map[string]*releaseRecord, len(snapshot.Releases))
	for _, release := range snapshot.Releases {
		if release.Version == "" || release.Version != strings.TrimSpace(release.Version) {
			return nil, nil, nil, ErrBadSnapshot
		}
		if _, exists := releases[release.Version]; exists {
			return nil, nil, nil, ErrBadSnapshot
		}
		if len(release.Chunks) == 0 || len(release.Chunks) > l.config.MaxChunksPerRelease {
			return nil, nil, nil, ErrBadSnapshot
		}
		chunks := append([]ChunkSpec(nil), release.Chunks...)
		for index, chunk := range chunks {
			if chunk.Index != index || chunk.Size <= 0 || strings.TrimSpace(chunk.Hash) == "" {
				return nil, nil, nil, ErrBadSnapshot
			}
		}
		releases[release.Version] = &releaseRecord{
			version:   release.Version,
			chunks:    chunks,
			signature: release.Signature,
		}
	}

	if snapshot.CurrentVersion != "" {
		if _, exists := releases[snapshot.CurrentVersion]; !exists {
			return nil, nil, nil, ErrBadSnapshot
		}
	}

	plans := make(map[string]*planRecord, len(snapshot.Plans))
	for _, plan := range snapshot.Plans {
		if plan.ID == "" || plan.ID != canonicalPlanID(plan.FromVersion, plan.ToVersion) {
			return nil, nil, nil, ErrBadSnapshot
		}
		if _, exists := plans[plan.ID]; exists {
			return nil, nil, nil, ErrBadSnapshot
		}
		fromRelease, fromExists := releases[plan.FromVersion]
		targetRelease, targetExists := releases[plan.ToVersion]
		if !fromExists || !targetExists || fromRelease == nil || targetRelease == nil {
			return nil, nil, nil, ErrBadSnapshot
		}
		if len(plan.Chunks) != len(targetRelease.chunks) || len(plan.Chunks) > l.config.MaxChunksPerRelease {
			return nil, nil, nil, ErrBadSnapshot
		}
		if !validPlanState(plan.State) {
			return nil, nil, nil, ErrBadSnapshot
		}
		upToDate := plan.State == PlanUpToDate
		if plan.UpToDate != upToDate || (upToDate && plan.FromVersion != plan.ToVersion) {
			return nil, nil, nil, ErrBadSnapshot
		}

		chunks := make([]planChunkRecord, len(plan.Chunks))
		allDownloaded := true
		for index, chunk := range plan.Chunks {
			targetChunk := targetRelease.chunks[index]
			if chunk.Index != index || chunk.Size != targetChunk.Size ||
				chunk.Fetches < 0 || chunk.Fetches > 1 {
				return nil, nil, nil, ErrBadSnapshot
			}
			if chunk.Downloaded {
				if chunk.Fetches != 1 {
					return nil, nil, nil, ErrBadSnapshot
				}
			} else {
				if chunk.Fetches != 0 {
					return nil, nil, nil, ErrBadSnapshot
				}
				allDownloaded = false
			}
			chunks[index] = planChunkRecord{
				index:      chunk.Index,
				size:       chunk.Size,
				downloaded: chunk.Downloaded,
				fetches:    chunk.Fetches,
			}
		}
		if requiresCompleteDownload(plan.State) && !allDownloaded {
			return nil, nil, nil, ErrBadSnapshot
		}

		plans[plan.ID] = &planRecord{
			id:          plan.ID,
			fromVersion: plan.FromVersion,
			toVersion:   plan.ToVersion,
			state:       plan.State,
			upToDate:    plan.UpToDate,
			chunks:      chunks,
		}
	}

	retained := append([]string(nil), snapshot.Retained...)
	seenRetained := make(map[string]struct{}, len(retained))
	for _, version := range retained {
		if version == "" || version != strings.TrimSpace(version) || version == snapshot.CurrentVersion {
			return nil, nil, nil, ErrBadSnapshot
		}
		if _, exists := releases[version]; !exists {
			return nil, nil, nil, ErrBadSnapshot
		}
		if _, duplicate := seenRetained[version]; duplicate {
			return nil, nil, nil, ErrBadSnapshot
		}
		seenRetained[version] = struct{}{}
	}

	if (snapshot.PendingPlanID == "") != (snapshot.PendingVersion == "") {
		return nil, nil, nil, ErrBadSnapshot
	}
	if snapshot.PendingPlanID != "" {
		pending, exists := plans[snapshot.PendingPlanID]
		if !exists || pending.state != PlanPendingRestart || pending.toVersion != snapshot.PendingVersion ||
			snapshot.CurrentVersion == snapshot.PendingVersion {
			return nil, nil, nil, ErrBadSnapshot
		}
	}
	for _, plan := range plans {
		if plan.state == PlanPendingRestart && plan.id != snapshot.PendingPlanID {
			return nil, nil, nil, ErrBadSnapshot
		}
	}

	return releases, plans, retained, nil
}

func validPlanState(state string) bool {
	switch state {
	case PlanAvailable, PlanDownloaded, PlanVerified, PlanStaged, PlanPendingRestart,
		PlanCommitted, PlanRolledBack, PlanUpToDate:
		return true
	default:
		return false
	}
}

func requiresCompleteDownload(state string) bool {
	switch state {
	case PlanDownloaded, PlanVerified, PlanStaged, PlanPendingRestart, PlanCommitted, PlanRolledBack:
		return true
	default:
		return false
	}
}
