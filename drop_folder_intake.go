package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidDir     = errors.New("invalid drop directory")
	ErrInvalidPath    = errors.New("invalid file path")
	ErrPathEscape     = errors.New("file path escapes the drop directory")
	ErrDirLimit       = errors.New("drop directory limit reached")
	ErrBatchLimit     = errors.New("file batch limit reached")
	ErrFileNotFound   = errors.New("file not tracked")
	ErrUnstableFile   = errors.New("file has not finished stabilizing")
	ErrDuplicateAdmit = errors.New("file was already admitted")
	ErrQuotaExceeded  = errors.New("intake quota exhausted")
	ErrEmptyDigest    = errors.New("empty content digest")
	ErrDigestConflict = errors.New("file digest conflict")
	ErrReasonRequired = errors.New("reason required")
	ErrInvalidStatus  = errors.New("file status does not allow the operation")
	ErrTempSuffix     = errors.New("temporary file suffix")
	ErrRetryExhausted = errors.New("file retry limit reached")
	ErrBadSnapshot    = errors.New("malformed intake snapshot")
)

// File lifecycle statuses.
const (
	FileObserved  = "observed"
	FileStable    = "stable"
	FileAdmitted  = "admitted"
	FileArchived  = "archived"
	FileRejected  = "rejected"
	FileDuplicate = "duplicate"
)

// Defaults applied when the intake configuration leaves a field unset.
const (
	DefaultMaxDirs       = 4
	DefaultMaxBatchFiles = 200
	DefaultStableWindow  = 5 * time.Second
	DefaultQuotaBytes    = 1 << 30
	DefaultMaxRetries    = 3
)

const snapshotVersion = 1

// FileObservation is one directory listing entry reported by the scanner.
type FileObservation struct {
	Dir     string
	Path    string
	Size    int64
	ModTime time.Time
}

// ScanResult reports what one scan changed.
type ScanResult struct {
	Observed int
	Updated  int
	Ignored  int
	Stable   int
}

// FileState is the tracked lifecycle state of one dropped file.
type FileState struct {
	Path            string
	Dir             string
	Status          string
	Digest          string
	Reason          string
	ArchiveLocation string
	Size            int64
	FirstSeen       time.Time
	LastSeen        time.Time
	StableSince     time.Time
	Attempts        int
}

// DedupResult reports the outcome of a digest registration.
type DedupResult struct {
	Path      string
	Digest    string
	Keeper    string
	Duplicate bool
}

// QuotaState reports the byte quota and the lifecycle counters.
type QuotaState struct {
	Limit      int64
	Used       int64
	Remaining  int64
	Admitted   int
	Duplicates int
	Archived   int
	Rejected   int
}

// IntakeConfig carries the hard limits of the drop folder intake.
type IntakeConfig struct {
	MaxDirs       int
	MaxBatchFiles int
	StableWindow  time.Duration
	QuotaBytes    int64
	MaxRetries    int
}

// DropFolderIntake decides which dropped files may enter the pipeline.
type DropFolderIntake struct {
	mu         sync.Mutex
	cfg        IntakeConfig
	now        time.Time
	dirs       []string
	dirSet     map[string]struct{}
	files      map[string]*fileRecord
	digests    map[string]string
	used       int64
	admitted   int
	duplicates int
	archived   int
	rejected   int
}

type blockKind uint8

const (
	blockNone blockKind = iota
	blockTemporary
	blockOccupied
)

type fileRecord struct {
	state      FileState
	modTime    time.Time
	lastChange time.Time
	blocked    blockKind
}

// NewDropFolderIntake builds an empty intake with the given limits.
func NewDropFolderIntake(cfg IntakeConfig) *DropFolderIntake {
	cfg = normalizeConfig(cfg)
	return &DropFolderIntake{
		cfg:     cfg,
		now:     time.Now(),
		dirSet:  map[string]struct{}{},
		files:   map[string]*fileRecord{},
		digests: map[string]string{},
	}
}

// SetNow injects the clock used by the stability window.
func (d *DropFolderIntake) SetNow(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = now
}

// Scan records one directory listing and refreshes stability observations.
func (d *DropFolderIntake) Scan(dir string, files []FileObservation) (ScanResult, error) {
	scanDir, err := canonicalDir(dir)
	if err != nil {
		return ScanResult{}, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if len(files) > d.cfg.MaxBatchFiles {
		return ScanResult{}, ErrBatchLimit
	}

	type observation struct {
		dir     string
		path    string
		size    int64
		modTime time.Time
	}
	observations := make([]observation, 0, len(files))
	for _, file := range files {
		fileDir := scanDir
		if strings.TrimSpace(file.Dir) != "" {
			fileDir, err = canonicalDir(file.Dir)
			if err != nil || !isWithin(scanDir, fileDir) {
				return ScanResult{}, ErrPathEscape
			}
		}

		filePath, pathErr := canonicalFilePath(scanDir, file.Path)
		if pathErr != nil {
			return ScanResult{}, pathErr
		}
		if fileDir != scanDir && !isWithin(fileDir, filePath) {
			return ScanResult{}, ErrPathEscape
		}
		if file.Size < 0 {
			return ScanResult{}, ErrInvalidPath
		}
		observations = append(observations, observation{
			dir:     fileDir,
			path:    filePath,
			size:    file.Size,
			modTime: file.ModTime,
		})
	}

	if _, exists := d.dirSet[scanDir]; !exists {
		if len(d.dirs) >= d.cfg.MaxDirs {
			return ScanResult{}, ErrDirLimit
		}
	}

	if _, exists := d.dirSet[scanDir]; !exists {
		d.dirSet[scanDir] = struct{}{}
		d.dirs = append(d.dirs, scanDir)
	}

	var result ScanResult
	for _, obs := range observations {
		d.observeLocked(obs.dir, obs.path, obs.size, obs.modTime, &result)
	}
	return result, nil
}

// Stabilize reports whether a file finished its observation window.
func (d *DropFolderIntake) Stabilize(path string) (FileState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	key := lookupPath(path)
	record, ok := d.files[key]
	if !ok {
		return FileState{}, ErrFileNotFound
	}
	switch record.blocked {
	case blockTemporary:
		return FileState{}, ErrTempSuffix
	case blockOccupied:
		return FileState{}, ErrUnstableFile
	}

	switch record.state.Status {
	case FileObserved:
		if !windowElapsed(d.now, record.state.StableSince, d.cfg.StableWindow) {
			return FileState{}, ErrUnstableFile
		}
		record.state.Status = FileStable
		return record.state, nil
	case FileStable:
		return record.state, nil
	case FileRejected:
		return FileState{}, ErrInvalidStatus
	default:
		return FileState{}, ErrInvalidStatus
	}
}

// Admit moves a stable file into the processing area.
func (d *DropFolderIntake) Admit(path string) (FileState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	key := lookupPath(path)
	record, ok := d.files[key]
	if !ok {
		return FileState{}, ErrFileNotFound
	}

	switch record.state.Status {
	case FileAdmitted, FileArchived, FileDuplicate:
		return FileState{}, ErrDuplicateAdmit
	case FileRejected:
		return FileState{}, ErrInvalidStatus
	}

	switch record.blocked {
	case blockTemporary:
		return FileState{}, ErrTempSuffix
	case blockOccupied:
		return FileState{}, ErrUnstableFile
	}
	if record.state.Status == FileObserved &&
		windowElapsed(d.now, record.state.StableSince, d.cfg.StableWindow) {
		record.state.Status = FileStable
	}
	if record.state.Status != FileStable {
		return FileState{}, ErrUnstableFile
	}
	if record.state.Attempts >= d.cfg.MaxRetries {
		return FileState{}, ErrRetryExhausted
	}
	if record.state.Size > d.cfg.QuotaBytes-d.used {
		record.state.Attempts++
		return FileState{}, ErrQuotaExceeded
	}

	record.state.Attempts++
	record.state.Status = FileAdmitted
	d.used += record.state.Size
	d.admitted++
	return record.state, nil
}

// Dedup registers the content digest of a file.
func (d *DropFolderIntake) Dedup(path, digest string) (DedupResult, error) {
	digest = strings.TrimSpace(digest)
	if digest == "" {
		return DedupResult{}, ErrEmptyDigest
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	key := lookupPath(path)
	record, ok := d.files[key]
	if !ok {
		return DedupResult{}, ErrFileNotFound
	}
	if record.state.Digest != "" && record.state.Digest != digest {
		return DedupResult{}, ErrDigestConflict
	}

	if record.state.Digest == digest {
		keeper := d.digests[digest]
		if keeper == "" {
			keeper = key
			d.digests[digest] = keeper
		}
		return DedupResult{
			Path:      key,
			Digest:    digest,
			Keeper:    keeper,
			Duplicate: keeper != key || record.state.Status == FileDuplicate,
		}, nil
	}

	if keeper, exists := d.digests[digest]; exists {
		if keeper == key {
			record.state.Digest = digest
			return DedupResult{Path: key, Digest: digest, Keeper: keeper}, nil
		}
		record.state.Digest = digest
		d.markDuplicateLocked(record)
		return DedupResult{
			Path:      key,
			Digest:    digest,
			Keeper:    keeper,
			Duplicate: true,
		}, nil
	}

	d.digests[digest] = key
	record.state.Digest = digest
	return DedupResult{Path: key, Digest: digest, Keeper: key}, nil
}

// Archive moves an admitted file to its archive location.
func (d *DropFolderIntake) Archive(path string) (FileState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	key := lookupPath(path)
	record, ok := d.files[key]
	if !ok {
		return FileState{}, ErrFileNotFound
	}
	if record.state.Status != FileAdmitted {
		return FileState{}, ErrInvalidStatus
	}

	record.state.Status = FileArchived
	record.state.ArchiveLocation = archiveLocation(key)
	d.releaseQuotaLocked(record)
	d.archived++
	return record.state, nil
}

// Reject returns a file with the given reason.
func (d *DropFolderIntake) Reject(path, reason string) (FileState, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return FileState{}, ErrReasonRequired
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	key := lookupPath(path)
	record, ok := d.files[key]
	if !ok {
		return FileState{}, ErrFileNotFound
	}
	switch record.state.Status {
	case FileArchived, FileRejected, FileDuplicate:
		return FileState{}, ErrInvalidStatus
	}

	if record.state.Status == FileAdmitted {
		d.releaseQuotaLocked(record)
	}
	record.state.Status = FileRejected
	record.state.Reason = reason
	d.rejected++
	return record.state, nil
}

// Quota reports the byte quota and lifecycle counters.
func (d *DropFolderIntake) Quota() (QuotaState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	remaining := d.cfg.QuotaBytes - d.used
	if remaining < 0 {
		remaining = 0
	}
	return QuotaState{
		Limit:      d.cfg.QuotaBytes,
		Used:       d.used,
		Remaining:  remaining,
		Admitted:   d.admitted,
		Duplicates: d.duplicates,
		Archived:   d.archived,
		Rejected:   d.rejected,
	}, nil
}

// Query reports the lifecycle state of one file.
func (d *DropFolderIntake) Query(path string) (FileState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	record, ok := d.files[lookupPath(path)]
	if !ok {
		return FileState{}, ErrFileNotFound
	}
	return record.state, nil
}

// Snapshot serialises files, digests, quota and archive locations.
func (d *DropFolderIntake) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	state := snapshotState{
		Config:     d.cfg,
		Now:        d.now,
		Dirs:       append([]string(nil), d.dirs...),
		Files:      make(map[string]snapshotRecord, len(d.files)),
		Digests:    make(map[string]string, len(d.digests)),
		Used:       d.used,
		Admitted:   d.admitted,
		Duplicates: d.duplicates,
		Archived:   d.archived,
		Rejected:   d.rejected,
	}
	for path, record := range d.files {
		state.Files[path] = snapshotRecord{
			State:      record.state,
			ModTime:    record.modTime,
			LastChange: record.lastChange,
			Blocked:    record.blocked,
		}
	}
	for digest, keeper := range d.digests {
		state.Digests[digest] = keeper
	}

	payload, err := json.Marshal(state)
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

// Restore replaces the intake from a snapshot payload.
func (d *DropFolderIntake) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.Payload, &state); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildRestored(state)
	if err != nil {
		return ErrBadSnapshot
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg = restored.cfg
	d.now = restored.now
	d.dirs = restored.dirs
	d.dirSet = restored.dirSet
	d.files = restored.files
	d.digests = restored.digests
	d.used = restored.used
	d.admitted = restored.admitted
	d.duplicates = restored.duplicates
	d.archived = restored.archived
	d.rejected = restored.rejected
	return nil
}

func (d *DropFolderIntake) observeLocked(dir, path string, size int64, modTime time.Time, result *ScanResult) {
	blocked := classifyBlock(path)
	record, exists := d.files[path]
	if !exists {
		record = &fileRecord{
			state: FileState{
				Path:        path,
				Dir:         dir,
				Status:      FileObserved,
				Size:        size,
				FirstSeen:   d.now,
				LastSeen:    d.now,
				StableSince: d.now,
			},
			modTime:    modTime,
			lastChange: d.now,
			blocked:    blocked,
		}
		d.files[path] = record
		if blocked != blockNone {
			result.Ignored++
		} else {
			result.Observed++
		}
		return
	}

	if blocked != blockNone {
		record.state.Dir = dir
		record.state.Size = size
		record.state.LastSeen = d.now
		record.modTime = modTime
		record.blocked = blocked
		result.Ignored++
		return
	}

	if record.blocked != blockNone {
		record.blocked = blockNone
		record.state.Dir = dir
		record.state.Size = size
		record.state.LastSeen = d.now
		record.state.StableSince = d.now
		record.state.Status = FileObserved
		record.modTime = modTime
		record.lastChange = d.now
		result.Updated++
		return
	}

	switch record.state.Status {
	case FileObserved, FileStable:
		record.state.Dir = dir
		record.state.LastSeen = d.now
		changed := record.state.Size != size || !record.modTime.Equal(modTime)
		if changed {
			record.state.Size = size
			record.modTime = modTime
			record.lastChange = d.now
			record.state.StableSince = d.now
			record.state.Status = FileObserved
		} else if record.state.Status == FileObserved &&
			windowElapsed(d.now, record.state.StableSince, d.cfg.StableWindow) {
			record.state.Status = FileStable
		}
		result.Updated++
		if record.state.Status == FileStable {
			result.Stable++
		}
	default:
		result.Ignored++
	}
}

func (d *DropFolderIntake) markDuplicateLocked(record *fileRecord) {
	if record.state.Status == FileDuplicate {
		return
	}
	if record.state.Status == FileAdmitted {
		d.releaseQuotaLocked(record)
	}
	if record.state.Status == FileArchived {
		d.archived--
	}
	if record.state.Status == FileRejected {
		d.rejected--
	}
	record.state.Status = FileDuplicate
	record.state.ArchiveLocation = archiveLocation(record.state.Path)
	d.duplicates++
}

func (d *DropFolderIntake) releaseQuotaLocked(record *fileRecord) {
	d.used -= record.state.Size
	if d.used < 0 {
		d.used = 0
	}
	if d.admitted > 0 {
		d.admitted--
	}
}

func normalizeConfig(cfg IntakeConfig) IntakeConfig {
	if cfg.MaxDirs <= 0 {
		cfg.MaxDirs = DefaultMaxDirs
	}
	if cfg.MaxBatchFiles <= 0 {
		cfg.MaxBatchFiles = DefaultMaxBatchFiles
	}
	if cfg.StableWindow <= 0 {
		cfg.StableWindow = DefaultStableWindow
	}
	if cfg.QuotaBytes <= 0 {
		cfg.QuotaBytes = DefaultQuotaBytes
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	return cfg
}

func canonicalDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" || strings.ContainsRune(dir, '\x00') || hasParentSegment(dir) {
		return "", ErrInvalidDir
	}
	clean := filepath.Clean(dir)
	if clean == "" {
		return "", ErrInvalidDir
	}
	return clean, nil
}

func canonicalFilePath(dir, path string) (string, error) {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, '\x00') {
		return "", ErrInvalidPath
	}
	if hasParentSegment(path) {
		return "", ErrPathEscape
	}
	clean := filepath.Clean(path)
	rel, err := filepath.Rel(dir, clean)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrPathEscape
	}
	return clean, nil
}

func hasParentSegment(path string) bool {
	normalized := strings.ReplaceAll(path, "\\", "/")
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func isWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || filepath.IsAbs(rel) || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func lookupPath(path string) string {
	return filepath.Clean(path)
}

func windowElapsed(now, since time.Time, window time.Duration) bool {
	return !now.Before(since.Add(window))
}

func classifyBlock(path string) blockKind {
	name := strings.ToLower(filepath.Base(path))
	if strings.HasPrefix(name, ".~$") || strings.HasPrefix(name, "~$") || strings.HasSuffix(name, "~") {
		return blockOccupied
	}
	for _, suffix := range []string{".tmp", ".temp", ".swp", ".swo", ".swn"} {
		if strings.HasSuffix(name, suffix) {
			return blockTemporary
		}
	}
	for _, suffix := range []string{".part", ".partial", ".lock", ".lck", ".busy", ".crdownload", ".download", ".filepart"} {
		if strings.HasSuffix(name, suffix) {
			return blockOccupied
		}
	}
	return blockNone
}

func archiveLocation(path string) string {
	return filepath.Join(filepath.Dir(path), ".archive", filepath.Base(path))
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotState struct {
	Config     IntakeConfig              `json:"config"`
	Now        time.Time                 `json:"now"`
	Dirs       []string                  `json:"dirs"`
	Files      map[string]snapshotRecord `json:"files"`
	Digests    map[string]string         `json:"digests"`
	Used       int64                     `json:"used"`
	Admitted   int                       `json:"admitted"`
	Duplicates int                       `json:"duplicates"`
	Archived   int                       `json:"archived"`
	Rejected   int                       `json:"rejected"`
}

type snapshotRecord struct {
	State      FileState `json:"state"`
	ModTime    time.Time `json:"mod_time"`
	LastChange time.Time `json:"last_change"`
	Blocked    blockKind `json:"blocked"`
}

func buildRestored(state snapshotState) (*DropFolderIntake, error) {
	if state.Files == nil || state.Digests == nil {
		return nil, ErrBadSnapshot
	}
	cfg := normalizeConfig(state.Config)
	if state.Config != cfg || len(state.Dirs) > cfg.MaxDirs {
		return nil, ErrBadSnapshot
	}

	restored := &DropFolderIntake{
		cfg:     cfg,
		now:     state.Now,
		dirs:    make([]string, 0, len(state.Dirs)),
		dirSet:  make(map[string]struct{}, len(state.Dirs)),
		files:   make(map[string]*fileRecord, len(state.Files)),
		digests: make(map[string]string, len(state.Digests)),
	}

	for _, dir := range state.Dirs {
		clean, err := canonicalDir(dir)
		if err != nil || clean != dir {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := restored.dirSet[dir]; duplicate {
			return nil, ErrBadSnapshot
		}
		restored.dirSet[dir] = struct{}{}
		restored.dirs = append(restored.dirs, dir)
	}

	var computedUsed int64
	var computedAdmitted, computedDuplicates, computedArchived, computedRejected int
	for path, item := range state.Files {
		cleanPath := lookupPath(path)
		if path == "" || cleanPath != path || !validStatus(item.State.Status) ||
			item.State.Path != path || item.State.Size < 0 || item.Blocked > blockOccupied {
			return nil, ErrBadSnapshot
		}
		if _, trackedDir := restored.dirSet[item.State.Dir]; !trackedDir {
			return nil, ErrBadSnapshot
		}
		if _, err := canonicalFilePath(item.State.Dir, item.State.Path); err != nil {
			return nil, ErrBadSnapshot
		}
		if item.State.Digest != "" && strings.TrimSpace(item.State.Digest) != item.State.Digest {
			return nil, ErrBadSnapshot
		}
		if item.State.Status == FileArchived && item.State.ArchiveLocation == "" {
			return nil, ErrBadSnapshot
		}
		if item.State.Status == FileDuplicate && item.State.ArchiveLocation == "" {
			return nil, ErrBadSnapshot
		}
		if item.State.Status == FileRejected && strings.TrimSpace(item.State.Reason) == "" {
			return nil, ErrBadSnapshot
		}
		if item.State.Attempts < 0 || item.State.Attempts > cfg.MaxRetries {
			return nil, ErrBadSnapshot
		}

		restored.files[path] = &fileRecord{
			state:      item.State,
			modTime:    item.ModTime,
			lastChange: item.LastChange,
			blocked:    item.Blocked,
		}
		switch item.State.Status {
		case FileAdmitted:
			computedAdmitted++
			computedUsed += item.State.Size
		case FileDuplicate:
			computedDuplicates++
		case FileArchived:
			computedArchived++
		case FileRejected:
			computedRejected++
		}
	}

	if computedUsed != state.Used || computedAdmitted != state.Admitted ||
		computedDuplicates != state.Duplicates || computedArchived != state.Archived ||
		computedRejected != state.Rejected || computedUsed > cfg.QuotaBytes {
		return nil, ErrBadSnapshot
	}

	for digest, keeper := range state.Digests {
		if digest == "" || strings.TrimSpace(digest) != digest || keeper == "" {
			return nil, ErrBadSnapshot
		}
		keeperRecord, ok := restored.files[keeper]
		if !ok || keeperRecord.state.Digest != digest || keeperRecord.state.Status == FileDuplicate {
			return nil, ErrBadSnapshot
		}
		restored.digests[digest] = keeper
	}
	for path, record := range restored.files {
		if record.state.Digest == "" {
			if record.state.Status == FileDuplicate {
				return nil, ErrBadSnapshot
			}
			continue
		}
		keeper, ok := restored.digests[record.state.Digest]
		if !ok {
			return nil, ErrBadSnapshot
		}
		if keeper == path {
			if record.state.Status == FileDuplicate {
				return nil, ErrBadSnapshot
			}
		} else if record.state.Status != FileDuplicate {
			return nil, ErrBadSnapshot
		}
	}

	restored.used = computedUsed
	restored.admitted = computedAdmitted
	restored.duplicates = computedDuplicates
	restored.archived = computedArchived
	restored.rejected = computedRejected
	return restored, nil
}

func validStatus(status string) bool {
	switch status {
	case FileObserved, FileStable, FileAdmitted, FileArchived, FileRejected, FileDuplicate:
		return true
	default:
		return false
	}
}
