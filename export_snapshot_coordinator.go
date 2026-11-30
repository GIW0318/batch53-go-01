package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidConfig        = errors.New("invalid coordinator configuration")
	ErrInvalidExportID      = errors.New("invalid export id")
	ErrNoShards             = errors.New("export request carries no shards")
	ErrDuplicateShard       = errors.New("duplicate shard in export request")
	ErrDuplicateShardID     = errors.New("shard already registered")
	ErrInvalidShard         = errors.New("invalid shard declaration")
	ErrUnknownShard         = errors.New("shard is not part of the export")
	ErrShardNotFound        = errors.New("registered shard not found")
	ErrExportLimit          = errors.New("concurrent export limit reached")
	ErrExportExists         = errors.New("export id already used")
	ErrUnknownExport        = errors.New("export session not found")
	ErrShardLimit           = errors.New("shard count limit reached")
	ErrByteLimit            = errors.New("export byte budget exhausted")
	ErrShardVersionMismatch = errors.New("shard snapshot does not match the session version")
	ErrNotPinned            = errors.New("shard is not pinned")
	ErrShardExhausted       = errors.New("shard payload already read")
	ErrIncomplete           = errors.New("not all shards are pinned")
	ErrAlreadyCommitted     = errors.New("export already committed")
	ErrAlreadyAborted       = errors.New("export already aborted")
	ErrSessionClosed        = errors.New("export session is closed")
	ErrVersionRegression    = errors.New("logical version must increase")
	ErrNoVersion            = errors.New("no logical version has been selected")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

const (
	// DefaultMaxConcurrentExports is the default number of open export
	// sessions.
	DefaultMaxConcurrentExports = 4

	// DefaultMaxShardsPerExport is the default number of shards one export
	// may pin.
	DefaultMaxShardsPerExport = 16

	// DefaultMaxBytesPerExport is the default byte budget of one export.
	DefaultMaxBytesPerExport int64 = 1 << 20

	// DefaultPageSize is the default number of bytes returned by one read.
	DefaultPageSize = 32
)

// CoordinatorConfig carries the capacity limits of the coordinator.
type CoordinatorConfig struct {
	MaxConcurrentExports int   `json:"max_concurrent_exports"`
	MaxShardsPerExport   int   `json:"max_shards_per_export"`
	MaxBytesPerExport    int64 `json:"max_bytes_per_export"`
	PageSize             int   `json:"page_size"`
}

// CoordinatorLimits is the effective limit set of a coordinator.
type CoordinatorLimits struct {
	MaxConcurrentExports int
	MaxShardsPerExport   int
	MaxBytesPerExport    int64
	PageSize             int
}

// SessionState is the lifecycle state of an export session.
type SessionState string

const (
	// StateOpen accepts pins, reads and a final commit or abort.
	StateOpen SessionState = "open"
	// StateCommitted is terminal.
	StateCommitted SessionState = "committed"
	// StateAborted is terminal.
	StateAborted SessionState = "aborted"
)

// ShardInfo is the registered snapshot of one shard.
type ShardInfo struct {
	ID      string
	Version int64
	Size    int64
}

// ExportSession is the current view of one export.
type ExportSession struct {
	ExportID  string
	Version   int64
	State     SessionState
	Shards    []string
	Pinned    []string
	Reads     int
	Bytes     int64
	StartedAt time.Time
}

// ReadChunk is one page of a pinned shard snapshot.
type ReadChunk struct {
	ExportID string
	Shard    string
	Offset   int64
	Data     []byte
	Done     bool
}

// Manifest is written before an export is marked complete.
type Manifest struct {
	ExportID  string
	Version   int64
	Shards    []string
	Bytes     int64
	CreatedAt time.Time
}

type shardRecord struct {
	id      string
	version int64
	payload []byte
	expired bool
}

type readCursor struct {
	Offset int64 `json:"offset"`
	Done   bool  `json:"done"`
}

type exportRecord struct {
	exportID  string
	version   int64
	state     SessionState
	shards    []string
	pinned    []string
	pinnedSet map[string]bool
	cursors   map[string]readCursor
	reads     int
	bytes     int64
	startedAt time.Time
}

// ExportSnapshotCoordinator pins every shard of an export to one logical
// version and produces a single consistent manifest.
type ExportSnapshotCoordinator struct {
	mu sync.Mutex

	cfg            CoordinatorConfig
	cfgErr         bool
	now            time.Time
	currentVersion int64
	shards         map[string]*shardRecord
	exports        map[string]*exportRecord
	manifests      map[string]Manifest
}

type snapshotShard struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Payload []byte `json:"payload"`
	Expired bool   `json:"expired"`
}

type snapshotSession struct {
	ExportID  string                `json:"export_id"`
	Version   int64                 `json:"version"`
	State     SessionState          `json:"state"`
	Shards    []string              `json:"shards"`
	Pinned    []string              `json:"pinned"`
	Cursors   map[string]readCursor `json:"cursors"`
	Reads     int                   `json:"reads"`
	Bytes     int64                 `json:"bytes"`
	StartedAt time.Time             `json:"started_at"`
}

type coordinatorSnapshot struct {
	Magic          string                     `json:"magic"`
	Format         int                        `json:"format"`
	Config         CoordinatorConfig          `json:"config"`
	CurrentVersion int64                      `json:"current_version"`
	Shards         map[string]snapshotShard   `json:"shards"`
	Sessions       map[string]snapshotSession `json:"sessions"`
	Manifests      map[string]Manifest        `json:"manifests"`
}

const (
	snapshotMagic  = "gsb.export-snapshot-coordinator"
	snapshotFormat = 1
)

// NewExportSnapshotCoordinator builds an empty coordinator with the given
// limits.
func NewExportSnapshotCoordinator(cfg CoordinatorConfig) *ExportSnapshotCoordinator {
	effective, invalid := normalizeConfig(cfg)
	return &ExportSnapshotCoordinator{
		cfg:       effective,
		cfgErr:    invalid,
		shards:    make(map[string]*shardRecord),
		exports:   make(map[string]*exportRecord),
		manifests: make(map[string]Manifest),
	}
}

func normalizeConfig(cfg CoordinatorConfig) (CoordinatorConfig, bool) {
	invalid := false
	if cfg.MaxConcurrentExports < 0 {
		invalid = true
		cfg.MaxConcurrentExports = DefaultMaxConcurrentExports
	} else if cfg.MaxConcurrentExports == 0 {
		cfg.MaxConcurrentExports = DefaultMaxConcurrentExports
	}
	if cfg.MaxShardsPerExport < 0 {
		invalid = true
		cfg.MaxShardsPerExport = DefaultMaxShardsPerExport
	} else if cfg.MaxShardsPerExport == 0 {
		cfg.MaxShardsPerExport = DefaultMaxShardsPerExport
	}
	if cfg.MaxBytesPerExport < 0 {
		invalid = true
		cfg.MaxBytesPerExport = DefaultMaxBytesPerExport
	} else if cfg.MaxBytesPerExport == 0 {
		cfg.MaxBytesPerExport = DefaultMaxBytesPerExport
	}
	if cfg.PageSize < 0 {
		invalid = true
		cfg.PageSize = DefaultPageSize
	} else if cfg.PageSize == 0 {
		cfg.PageSize = DefaultPageSize
	}
	return cfg, invalid
}

// Limits returns the effective capacity limits.
func (c *ExportSnapshotCoordinator) Limits() CoordinatorLimits {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CoordinatorLimits{
		MaxConcurrentExports: c.cfg.MaxConcurrentExports,
		MaxShardsPerExport:   c.cfg.MaxShardsPerExport,
		MaxBytesPerExport:    c.cfg.MaxBytesPerExport,
		PageSize:             c.cfg.PageSize,
	}
}

// SetNow injects the clock used for session timestamps.
func (c *ExportSnapshotCoordinator) SetNow(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *ExportSnapshotCoordinator) clockLocked() time.Time {
	if c.now.IsZero() {
		return time.Now()
	}
	return c.now
}

func (c *ExportSnapshotCoordinator) configErrorLocked() error {
	if c.cfgErr {
		return ErrInvalidConfig
	}
	return nil
}

// AdvanceVersion moves the current logical version forward.
func (c *ExportSnapshotCoordinator) AdvanceVersion(version int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return err
	}
	if version <= 0 || version <= c.currentVersion {
		return ErrVersionRegression
	}
	c.currentVersion = version
	return nil
}

// CurrentVersion reports the logical version new exports start from.
func (c *ExportSnapshotCoordinator) CurrentVersion() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentVersion
}

// RegisterShard registers one shard snapshot at a logical version.
func (c *ExportSnapshotCoordinator) RegisterShard(id string, version int64, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" || version <= 0 {
		return ErrInvalidShard
	}
	if _, exists := c.shards[id]; exists {
		return ErrDuplicateShardID
	}
	c.shards[id] = &shardRecord{
		id:      id,
		version: version,
		payload: append([]byte(nil), payload...),
	}
	return nil
}

// ExpireShard marks a registered shard snapshot as no longer readable. An
// open export that still needs the snapshot fails as a whole.
func (c *ExportSnapshotCoordinator) ExpireShard(shardID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return err
	}
	if strings.TrimSpace(shardID) == "" {
		return ErrInvalidShard
	}
	shard, ok := c.shards[shardID]
	if !ok {
		return ErrShardNotFound
	}
	shard.expired = true
	for _, session := range c.exports {
		if session.state == StateOpen && containsString(session.shards, shardID) {
			c.abortLocked(session)
		}
	}
	return nil
}

// Begin opens an export session over the requested shards.
func (c *ExportSnapshotCoordinator) Begin(exportID string, shards []string) (ExportSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return ExportSession{}, err
	}
	if strings.TrimSpace(exportID) == "" {
		return ExportSession{}, ErrInvalidExportID
	}
	if _, exists := c.exports[exportID]; exists {
		return ExportSession{}, ErrExportExists
	}
	if len(shards) == 0 {
		return ExportSession{}, ErrNoShards
	}
	if hasDuplicateString(shards) {
		return ExportSession{}, ErrDuplicateShard
	}
	if len(shards) > c.cfg.MaxShardsPerExport {
		return ExportSession{}, ErrShardLimit
	}
	if c.currentVersion <= 0 {
		return ExportSession{}, ErrNoVersion
	}

	requested := make([]string, len(shards))
	for i, shardID := range shards {
		shard, ok := c.shards[shardID]
		if !ok {
			return ExportSession{}, ErrUnknownShard
		}
		if shard.expired {
			return ExportSession{}, ErrShardNotFound
		}
		requested[i] = shardID
	}

	openCount := 0
	for _, session := range c.exports {
		if session.state == StateOpen {
			openCount++
		}
	}
	if openCount >= c.cfg.MaxConcurrentExports {
		return ExportSession{}, ErrExportLimit
	}

	session := &exportRecord{
		exportID:  exportID,
		version:   c.currentVersion,
		state:     StateOpen,
		shards:    requested,
		pinnedSet: make(map[string]bool),
		cursors:   make(map[string]readCursor),
		startedAt: c.clockLocked(),
	}
	c.exports[exportID] = session
	return sessionView(session), nil
}

// PinShard pins one shard of an export to the session version.
func (c *ExportSnapshotCoordinator) PinShard(exportID, shardID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return err
	}
	session, ok := c.exports[exportID]
	if !ok {
		return ErrUnknownExport
	}
	if session.state != StateOpen {
		return ErrSessionClosed
	}
	if !containsString(session.shards, shardID) {
		return ErrUnknownShard
	}
	if session.pinnedSet[shardID] {
		return nil
	}

	shard, ok := c.shards[shardID]
	if !ok || shard.expired {
		c.abortLocked(session)
		return ErrShardNotFound
	}
	if shard.version != session.version {
		c.abortLocked(session)
		return ErrShardVersionMismatch
	}

	session.pinned = append(session.pinned, shardID)
	session.pinnedSet[shardID] = true
	return nil
}

// ReadShard returns the next page of a pinned shard snapshot.
func (c *ExportSnapshotCoordinator) ReadShard(exportID, shardID string) (ReadChunk, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return ReadChunk{}, err
	}
	session, ok := c.exports[exportID]
	if !ok {
		return ReadChunk{}, ErrUnknownExport
	}
	if session.state != StateOpen {
		return ReadChunk{}, ErrSessionClosed
	}
	if !containsString(session.shards, shardID) {
		return ReadChunk{}, ErrUnknownShard
	}
	if !session.pinnedSet[shardID] {
		return ReadChunk{}, ErrNotPinned
	}

	cursor := session.cursors[shardID]
	if cursor.Done {
		return ReadChunk{}, ErrShardExhausted
	}
	shard, ok := c.shards[shardID]
	if !ok || shard.expired {
		c.abortLocked(session)
		return ReadChunk{}, ErrShardNotFound
	}

	size := int64(len(shard.payload))
	start := cursor.Offset
	end := start + int64(c.cfg.PageSize)
	if end > size {
		end = size
	}
	pageBytes := end - start
	if pageBytes < 0 {
		pageBytes = 0
	}
	if session.bytes > c.cfg.MaxBytesPerExport-pageBytes {
		return ReadChunk{}, ErrByteLimit
	}

	data := make([]byte, pageBytes)
	copy(data, shard.payload[start:end])
	done := end >= size
	session.cursors[shardID] = readCursor{Offset: end, Done: done}
	session.reads++
	session.bytes += pageBytes

	return ReadChunk{
		ExportID: exportID,
		Shard:    shardID,
		Offset:   start,
		Data:     data,
		Done:     done,
	}, nil
}

// Commit writes the manifest and closes a fully pinned session.
func (c *ExportSnapshotCoordinator) Commit(exportID string) (Manifest, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return Manifest{}, err
	}
	session, ok := c.exports[exportID]
	if !ok {
		return Manifest{}, ErrUnknownExport
	}
	switch session.state {
	case StateCommitted:
		if manifest, stored := c.manifests[exportID]; stored {
			return manifestCopy(manifest), nil
		}
		return Manifest{}, ErrBadSnapshot
	case StateAborted:
		return Manifest{}, ErrAlreadyAborted
	case StateOpen:
	default:
		return Manifest{}, ErrSessionClosed
	}

	for _, shardID := range session.shards {
		if !session.pinnedSet[shardID] {
			return Manifest{}, ErrIncomplete
		}
	}

	var readBytes int64
	for _, shardID := range session.shards {
		readBytes += session.cursors[shardID].Offset
	}
	session.bytes = readBytes

	manifest := Manifest{
		ExportID:  exportID,
		Version:   session.version,
		Shards:    append([]string(nil), session.shards...),
		Bytes:     readBytes,
		CreatedAt: c.clockLocked(),
	}
	c.manifests[exportID] = manifestCopy(manifest)
	session.state = StateCommitted
	releaseSessionHandles(session)
	return manifestCopy(manifest), nil
}

// Abort closes a session without writing a manifest.
func (c *ExportSnapshotCoordinator) Abort(exportID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return err
	}
	session, ok := c.exports[exportID]
	if !ok {
		return ErrUnknownExport
	}
	switch session.state {
	case StateCommitted:
		return ErrAlreadyCommitted
	case StateAborted:
		return ErrAlreadyAborted
	case StateOpen:
		c.abortLocked(session)
		return nil
	default:
		return ErrSessionClosed
	}
}

// Status returns the current view of one export session.
func (c *ExportSnapshotCoordinator) Status(exportID string) (ExportSession, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	session, ok := c.exports[exportID]
	if !ok {
		return ExportSession{}, ErrUnknownExport
	}
	return sessionView(session), nil
}

// ManifestOf returns the manifest of a committed export.
func (c *ExportSnapshotCoordinator) ManifestOf(exportID string) (Manifest, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	manifest, ok := c.manifests[exportID]
	if !ok {
		return Manifest{}, false
	}
	return manifestCopy(manifest), true
}

// Snapshot serialises shards, sessions, manifests and the logical version.
func (c *ExportSnapshotCoordinator) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.configErrorLocked(); err != nil {
		return nil, err
	}

	state := coordinatorSnapshot{
		Magic:          snapshotMagic,
		Format:         snapshotFormat,
		Config:         c.cfg,
		CurrentVersion: c.currentVersion,
		Shards:         make(map[string]snapshotShard, len(c.shards)),
		Sessions:       make(map[string]snapshotSession, len(c.exports)),
		Manifests:      make(map[string]Manifest, len(c.manifests)),
	}
	for id, shard := range c.shards {
		state.Shards[id] = snapshotShard{
			ID:      shard.id,
			Version: shard.version,
			Payload: append([]byte(nil), shard.payload...),
			Expired: shard.expired,
		}
	}
	for id, session := range c.exports {
		snapshot := snapshotSession{
			ExportID:  session.exportID,
			Version:   session.version,
			State:     session.state,
			Shards:    append([]string(nil), session.shards...),
			Pinned:    append([]string(nil), session.pinned...),
			Cursors:   make(map[string]readCursor, len(session.cursors)),
			Reads:     session.reads,
			Bytes:     session.bytes,
			StartedAt: session.startedAt,
		}
		for shardID, cursor := range session.cursors {
			snapshot.Cursors[shardID] = cursor
		}
		state.Sessions[id] = snapshot
	}
	for id, manifest := range c.manifests {
		state.Manifests[id] = manifestCopy(manifest)
	}

	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the coordinator from a snapshot payload.
func (c *ExportSnapshotCoordinator) Restore(data []byte) error {
	var state coordinatorSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if state.Magic != snapshotMagic || state.Format != snapshotFormat {
		return ErrBadSnapshot
	}

	cfg, invalid := normalizeConfig(state.Config)
	if invalid {
		return ErrBadSnapshot
	}
	if state.CurrentVersion < 0 {
		return ErrBadSnapshot
	}
	if state.Shards == nil {
		state.Shards = make(map[string]snapshotShard)
	}
	if state.Sessions == nil {
		state.Sessions = make(map[string]snapshotSession)
	}
	if state.Manifests == nil {
		state.Manifests = make(map[string]Manifest)
	}

	shards := make(map[string]*shardRecord, len(state.Shards))
	for id, shard := range state.Shards {
		if id == "" || id != shard.ID || strings.TrimSpace(shard.ID) == "" || shard.Version <= 0 {
			return ErrBadSnapshot
		}
		shards[id] = &shardRecord{
			id:      shard.ID,
			version: shard.Version,
			payload: append([]byte(nil), shard.Payload...),
			expired: shard.Expired,
		}
	}

	exports := make(map[string]*exportRecord, len(state.Sessions))
	for id, snapshot := range state.Sessions {
		if id == "" || id != snapshot.ExportID {
			return ErrBadSnapshot
		}
		if snapshot.Version <= 0 || snapshot.Version > state.CurrentVersion {
			return ErrBadSnapshot
		}
		switch snapshot.State {
		case StateOpen, StateCommitted, StateAborted:
		default:
			return ErrBadSnapshot
		}
		if len(snapshot.Shards) == 0 || hasDuplicateString(snapshot.Shards) {
			return ErrBadSnapshot
		}
		if len(snapshot.Pinned) > len(snapshot.Shards) {
			return ErrBadSnapshot
		}
		pinnedSet := make(map[string]bool, len(snapshot.Pinned))
		for _, shardID := range snapshot.Pinned {
			if !containsString(snapshot.Shards, shardID) || pinnedSet[shardID] {
				return ErrBadSnapshot
			}
			pinnedSet[shardID] = true
		}
		if snapshot.Cursors == nil {
			snapshot.Cursors = make(map[string]readCursor)
		}
		var cursorBytes int64
		for shardID, cursor := range snapshot.Cursors {
			if !pinnedSet[shardID] || cursor.Offset < 0 {
				return ErrBadSnapshot
			}
			shard, ok := shards[shardID]
			if !ok {
				return ErrBadSnapshot
			}
			size := int64(len(shard.payload))
			if cursor.Offset > size {
				return ErrBadSnapshot
			}
			if cursor.Done && cursor.Offset != size {
				return ErrBadSnapshot
			}
			if !cursor.Done && size > 0 && cursor.Offset == size {
				return ErrBadSnapshot
			}
			cursorBytes += cursor.Offset
		}
		if snapshot.Reads < 0 || snapshot.Bytes < 0 {
			return ErrBadSnapshot
		}
		if snapshot.State == StateOpen {
			if cursorBytes != snapshot.Bytes {
				return ErrBadSnapshot
			}
			for _, shardID := range snapshot.Shards {
				shard, ok := shards[shardID]
				if !ok || shard.expired {
					return ErrBadSnapshot
				}
			}
			for _, shardID := range snapshot.Pinned {
				shard := shards[shardID]
				if shard.version != snapshot.Version {
					return ErrBadSnapshot
				}
			}
			if _, committed := state.Manifests[id]; committed {
				return ErrBadSnapshot
			}
		} else {
			if _, committed := state.Manifests[id]; committed != (snapshot.State == StateCommitted) {
				return ErrBadSnapshot
			}
			for _, shardID := range snapshot.Shards {
				if _, ok := shards[shardID]; !ok {
					return ErrBadSnapshot
				}
			}
		}

		exports[id] = &exportRecord{
			exportID:  snapshot.ExportID,
			version:   snapshot.Version,
			state:     snapshot.State,
			shards:    append([]string(nil), snapshot.Shards...),
			pinned:    append([]string(nil), snapshot.Pinned...),
			pinnedSet: pinnedSet,
			cursors:   appendCursors(snapshot.Cursors),
			reads:     snapshot.Reads,
			bytes:     snapshot.Bytes,
			startedAt: snapshot.StartedAt,
		}
	}

	manifests := make(map[string]Manifest, len(state.Manifests))
	for id, manifest := range state.Manifests {
		if id == "" || manifest.ExportID != id || manifest.Version <= 0 || manifest.Bytes < 0 {
			return ErrBadSnapshot
		}
		if len(manifest.Shards) == 0 || hasDuplicateString(manifest.Shards) {
			return ErrBadSnapshot
		}
		session, ok := exports[id]
		if !ok || session.state != StateCommitted {
			return ErrBadSnapshot
		}
		if session.version != manifest.Version || !sameStrings(session.shards, manifest.Shards) || session.bytes != manifest.Bytes {
			return ErrBadSnapshot
		}
		manifests[id] = manifestCopy(manifest)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	c.cfgErr = false
	c.currentVersion = state.CurrentVersion
	c.shards = shards
	c.exports = exports
	c.manifests = manifests
	return nil
}

func sessionView(session *exportRecord) ExportSession {
	return ExportSession{
		ExportID:  session.exportID,
		Version:   session.version,
		State:     session.state,
		Shards:    append([]string(nil), session.shards...),
		Pinned:    append([]string(nil), session.pinned...),
		Reads:     session.reads,
		Bytes:     session.bytes,
		StartedAt: session.startedAt,
	}
}

func manifestCopy(manifest Manifest) Manifest {
	manifest.Shards = append([]string(nil), manifest.Shards...)
	return manifest
}

func (c *ExportSnapshotCoordinator) abortLocked(session *exportRecord) {
	session.state = StateAborted
	releaseSessionHandles(session)
}

func releaseSessionHandles(session *exportRecord) {
	session.pinned = nil
	session.pinnedSet = make(map[string]bool)
	session.cursors = make(map[string]readCursor)
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func hasDuplicateString(values []string) bool {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value] {
			return true
		}
		seen[value] = true
	}
	return false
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

func appendCursors(original map[string]readCursor) map[string]readCursor {
	cursors := make(map[string]readCursor, len(original))
	for shardID, cursor := range original {
		cursors[shardID] = cursor
	}
	return cursors
}
