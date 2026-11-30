package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidAchievement   = errors.New("invalid achievement definition")
	ErrAchievementExists    = errors.New("achievement already registered")
	ErrAchievementLimit     = errors.New("achievement limit exceeded")
	ErrUnknownAchievement   = errors.New("unknown achievement")
	ErrInvalidPlatform      = errors.New("invalid platform link")
	ErrPlatformConflict     = errors.New("platform already linked with another mapping")
	ErrPlatformLimit        = errors.New("platform limit exceeded")
	ErrUnknownPlatform      = errors.New("unknown platform")
	ErrInvalidPlayer        = errors.New("invalid player")
	ErrUnlockLimit          = errors.New("unlock record limit exceeded")
	ErrTaskLimit            = errors.New("pending task limit exceeded")
	ErrNotUnlocked          = errors.New("unlock record not found")
	ErrAlreadyRevoked       = errors.New("unlock already revoked")
	ErrReasonRequired       = errors.New("revocation reason required")
	ErrInvalidReceipt       = errors.New("invalid receipt")
	ErrInvalidReceiptStatus = errors.New("invalid receipt status")
	ErrNoPendingTask        = errors.New("no pending task for platform")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Receipt status values accepted by ApplyReceipt.
const (
	ReceiptAccepted = "accepted"
	ReceiptRejected = "rejected"
)

// Sync task states reported through Pending, Status and Unlock.
const (
	TaskPending        = "pending"
	TaskPendingMapping = "pending_mapping"
	TaskSynced         = "synced"
	TaskRevoked        = "revoked"
)

// Capacity and timing defaults applied when BridgeConfig leaves a field unset.
const (
	DefaultMaxAchievements       = 64
	DefaultMaxPlatforms          = 4
	DefaultMaxPendingPerPlatform = 50
	DefaultMaxUnlocks            = 500
	DefaultRetryDelay            = 2 * time.Minute
)

const snapshotVersion = 1

// BridgeConfig carries the capacity limits and the retry interval.
type BridgeConfig struct {
	MaxAchievements       int
	MaxPlatforms          int
	MaxPendingPerPlatform int
	MaxUnlocks            int
	RetryDelay            time.Duration
}

// Achievement is one in-game achievement definition.
type Achievement struct {
	ID     string
	Title  string
	Points int
}

// PlatformConfig describes how achievements map onto one platform trophy set.
type PlatformConfig struct {
	Mapping map[string]string
}

// SyncTask is one pending or finished trophy synchronization unit.
type SyncTask struct {
	ID            string
	PlayerID      string
	AchievementID string
	Platform      string
	TrophyID      string
	State         string
	Attempts      int
	NextAttempt   time.Time
}

// SyncResult is the per platform outcome returned by Unlock.
type SyncResult struct {
	Platform string
	TaskID   string
	TrophyID string
	State    string
}

// UnlockState is the in-game record together with its synchronization tasks.
type UnlockState struct {
	PlayerID      string
	AchievementID string
	UnlockedAt    time.Time
	Revoked       bool
	Tasks         []SyncTask
}

type unlockKey struct {
	playerID      string
	achievementID string
}

type receiptKey struct {
	platform  string
	receiptID string
}

type unlockRecord struct {
	playerID      string
	achievementID string
	unlockedAt    time.Time
	revoked       bool
	reason        string
}

// AchievementSyncBridge owns achievements, platform links, unlocks and tasks.
type AchievementSyncBridge struct {
	mu sync.Mutex

	config       BridgeConfig
	now          time.Time
	achievements map[string]Achievement
	platforms    map[string]PlatformConfig
	unlocks      map[unlockKey]*unlockRecord
	tasks        map[string]*SyncTask
	receipts     map[receiptKey]struct{}
	sequence     uint64
}

// NewAchievementSyncBridge builds an empty bridge with the given limits.
func NewAchievementSyncBridge(config BridgeConfig) *AchievementSyncBridge {
	return &AchievementSyncBridge{
		config:       normalizeConfig(config),
		now:          time.Now(),
		achievements: make(map[string]Achievement),
		platforms:    make(map[string]PlatformConfig),
		unlocks:      make(map[unlockKey]*unlockRecord),
		tasks:        make(map[string]*SyncTask),
		receipts:     make(map[receiptKey]struct{}),
		sequence:     1,
	}
}

func normalizeConfig(config BridgeConfig) BridgeConfig {
	if config.MaxAchievements <= 0 {
		config.MaxAchievements = DefaultMaxAchievements
	}
	if config.MaxPlatforms <= 0 {
		config.MaxPlatforms = DefaultMaxPlatforms
	}
	if config.MaxPendingPerPlatform <= 0 {
		config.MaxPendingPerPlatform = DefaultMaxPendingPerPlatform
	}
	if config.MaxUnlocks <= 0 {
		config.MaxUnlocks = DefaultMaxUnlocks
	}
	if config.RetryDelay <= 0 {
		config.RetryDelay = DefaultRetryDelay
	}
	return config
}

// SetNow injects the clock used by unlock and receipt bookkeeping.
func (b *AchievementSyncBridge) SetNow(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.now = now
}

// RegisterAchievement stores one achievement definition.
func (b *AchievementSyncBridge) RegisterAchievement(achievement Achievement) error {
	achievement.ID = strings.TrimSpace(achievement.ID)
	achievement.Title = strings.TrimSpace(achievement.Title)
	if achievement.ID == "" || achievement.Title == "" || achievement.Points < 0 {
		return ErrInvalidAchievement
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.achievements[achievement.ID]; exists {
		return ErrAchievementExists
	}
	if len(b.achievements) >= b.config.MaxAchievements {
		return ErrAchievementLimit
	}
	b.achievements[achievement.ID] = achievement
	return nil
}

// LinkPlatform attaches one platform together with its trophy mapping.
func (b *AchievementSyncBridge) LinkPlatform(platform string, config PlatformConfig) error {
	platform = strings.TrimSpace(platform)
	if platform == "" {
		return ErrInvalidPlatform
	}

	mapping := make(map[string]string, len(config.Mapping))
	for achievementID, trophyID := range config.Mapping {
		achievementID = strings.TrimSpace(achievementID)
		trophyID = strings.TrimSpace(trophyID)
		if achievementID == "" || trophyID == "" {
			return ErrInvalidPlatform
		}
		if _, duplicate := mapping[achievementID]; duplicate {
			return ErrInvalidPlatform
		}
		mapping[achievementID] = trophyID
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if existing, exists := b.platforms[platform]; exists {
		if sameMapping(existing.Mapping, mapping) {
			return nil
		}
		return ErrPlatformConflict
	}
	if len(b.platforms) >= b.config.MaxPlatforms {
		return ErrPlatformLimit
	}
	b.platforms[platform] = PlatformConfig{Mapping: mapping}
	return nil
}

func sameMapping(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if other, exists := right[key]; !exists || other != value {
			return false
		}
	}
	return true
}

// Unlock records one in-game unlock and fans it out to every linked platform.
func (b *AchievementSyncBridge) Unlock(playerID, achievementID string) ([]SyncResult, error) {
	playerID = strings.TrimSpace(playerID)
	achievementID = strings.TrimSpace(achievementID)
	if playerID == "" {
		return nil, ErrInvalidPlayer
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.achievements[achievementID]; !exists {
		return nil, ErrUnknownAchievement
	}

	key := unlockKey{playerID: playerID, achievementID: achievementID}
	if _, exists := b.unlocks[key]; exists {
		return b.unlockResultsLocked(key), nil
	}
	if len(b.unlocks) >= b.config.MaxUnlocks {
		return nil, ErrUnlockLimit
	}

	platforms := b.platformIDsLocked()
	for _, platform := range platforms {
		if b.pendingCountLocked(platform) >= b.config.MaxPendingPerPlatform {
			return nil, ErrTaskLimit
		}
	}

	record := &unlockRecord{
		playerID:      playerID,
		achievementID: achievementID,
		unlockedAt:    b.now,
	}
	created := make([]*SyncTask, 0, len(platforms))
	for _, platform := range platforms {
		trophyID := b.platforms[platform].Mapping[achievementID]
		state := TaskPending
		if trophyID == "" {
			state = TaskPendingMapping
		}
		created = append(created, &SyncTask{
			ID:            b.nextTaskIDLocked(),
			PlayerID:      playerID,
			AchievementID: achievementID,
			Platform:      platform,
			TrophyID:      trophyID,
			State:         state,
		})
	}

	b.unlocks[key] = record
	for _, current := range created {
		b.tasks[current.ID] = current
	}
	return b.unlockResultsLocked(key), nil
}

func (b *AchievementSyncBridge) nextTaskIDLocked() string {
	for {
		id := fmt.Sprintf("task-%08d", b.sequence)
		b.sequence++
		if _, exists := b.tasks[id]; !exists {
			return id
		}
	}
}

func (b *AchievementSyncBridge) platformIDsLocked() []string {
	platforms := make([]string, 0, len(b.platforms))
	for platform := range b.platforms {
		platforms = append(platforms, platform)
	}
	sort.Strings(platforms)
	return platforms
}

func (b *AchievementSyncBridge) pendingCountLocked(platform string) int {
	count := 0
	for _, current := range b.tasks {
		if current.Platform == platform && isWaitingState(current.State) {
			count++
		}
	}
	return count
}

func isWaitingState(state string) bool {
	return state == TaskPending || state == TaskPendingMapping
}

func (b *AchievementSyncBridge) unlockResultsLocked(key unlockKey) []SyncResult {
	results := make([]SyncResult, 0)
	for _, current := range b.tasksForUnlockLocked(key) {
		results = append(results, SyncResult{
			Platform: current.Platform,
			TaskID:   current.ID,
			TrophyID: current.TrophyID,
			State:    current.State,
		})
	}
	return results
}

func (b *AchievementSyncBridge) tasksForUnlockLocked(key unlockKey) []*SyncTask {
	tasks := make([]*SyncTask, 0)
	for _, current := range b.tasks {
		if current.PlayerID == key.playerID && current.AchievementID == key.achievementID {
			tasks = append(tasks, current)
		}
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return tasks
}

// ApplyReceipt records one platform receipt for the oldest pending task.
func (b *AchievementSyncBridge) ApplyReceipt(platform, receiptID string, status string) error {
	platform = strings.TrimSpace(platform)
	receiptID = strings.TrimSpace(receiptID)

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.platforms[platform]; !exists {
		return ErrUnknownPlatform
	}
	if receiptID == "" {
		return ErrInvalidReceipt
	}
	if status != ReceiptAccepted && status != ReceiptRejected {
		return ErrInvalidReceiptStatus
	}

	key := receiptKey{platform: platform, receiptID: receiptID}
	if _, exists := b.receipts[key]; exists {
		return nil
	}

	task := b.oldestPendingTaskLocked(platform)
	if task == nil {
		return ErrNoPendingTask
	}

	task.Attempts++
	if status == ReceiptAccepted {
		task.State = TaskSynced
	} else {
		if task.State != TaskPendingMapping {
			task.State = TaskPending
		}
		task.NextAttempt = b.now.Add(b.config.RetryDelay)
	}
	b.receipts[key] = struct{}{}
	return nil
}

func (b *AchievementSyncBridge) oldestPendingTaskLocked(platform string) *SyncTask {
	var oldest *SyncTask
	for _, current := range b.tasks {
		if current.Platform != platform || !isWaitingState(current.State) {
			continue
		}
		if oldest == nil || current.ID < oldest.ID {
			oldest = current
		}
	}
	return oldest
}

// Revoke marks one unlock as revoked and withdraws its synchronized trophies.
func (b *AchievementSyncBridge) Revoke(playerID, achievementID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrReasonRequired
	}
	playerID = strings.TrimSpace(playerID)
	achievementID = strings.TrimSpace(achievementID)

	b.mu.Lock()
	defer b.mu.Unlock()

	key := unlockKey{playerID: playerID, achievementID: achievementID}
	record, exists := b.unlocks[key]
	if !exists {
		return ErrNotUnlocked
	}
	if record.revoked {
		return ErrAlreadyRevoked
	}

	record.revoked = true
	record.reason = reason
	for _, task := range b.tasksForUnlockLocked(key) {
		if task.State == TaskSynced {
			task.State = TaskRevoked
		}
	}
	return nil
}

// Pending lists the tasks of one platform that are still waiting for a receipt.
func (b *AchievementSyncBridge) Pending(platform string) ([]SyncTask, error) {
	platform = strings.TrimSpace(platform)

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, exists := b.platforms[platform]; !exists {
		return nil, ErrUnknownPlatform
	}

	tasks := make([]SyncTask, 0)
	for _, current := range b.tasks {
		if current.Platform == platform && isWaitingState(current.State) {
			tasks = append(tasks, *current)
		}
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return tasks, nil
}

// Status reports the unlock record of one player and achievement pair.
func (b *AchievementSyncBridge) Status(playerID, achievementID string) (UnlockState, error) {
	playerID = strings.TrimSpace(playerID)
	achievementID = strings.TrimSpace(achievementID)

	b.mu.Lock()
	defer b.mu.Unlock()

	key := unlockKey{playerID: playerID, achievementID: achievementID}
	record, exists := b.unlocks[key]
	if !exists {
		return UnlockState{}, ErrNotUnlocked
	}

	tasks := b.tasksForUnlockLocked(key)
	state := UnlockState{
		PlayerID:      record.playerID,
		AchievementID: record.achievementID,
		UnlockedAt:    record.unlockedAt,
		Revoked:       record.revoked,
		Tasks:         make([]SyncTask, 0, len(tasks)),
	}
	for _, current := range tasks {
		state.Tasks = append(state.Tasks, *current)
	}
	return state, nil
}

// Achievement returns one registered achievement by identifier.
func (b *AchievementSyncBridge) Achievement(achievementID string) (Achievement, bool) {
	achievementID = strings.TrimSpace(achievementID)

	b.mu.Lock()
	defer b.mu.Unlock()

	achievement, exists := b.achievements[achievementID]
	return achievement, exists
}

// Platforms returns the linked platform identifiers ordered ascending.
func (b *AchievementSyncBridge) Platforms() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.platformIDsLocked()
}

type snapshotPayload struct {
	Version      int                `json:"version"`
	Achievements []Achievement      `json:"achievements"`
	Platforms    []snapshotPlatform `json:"platforms"`
	Unlocks      []snapshotUnlock   `json:"unlocks"`
	Tasks        []SyncTask         `json:"tasks"`
	Receipts     []snapshotReceipt  `json:"receipts"`
	NextSequence uint64             `json:"next_sequence"`
}

type snapshotPlatform struct {
	ID      string            `json:"id"`
	Mapping map[string]string `json:"mapping"`
}

type snapshotUnlock struct {
	PlayerID      string    `json:"player_id"`
	AchievementID string    `json:"achievement_id"`
	UnlockedAt    time.Time `json:"unlocked_at"`
	Revoked       bool      `json:"revoked"`
	Reason        string    `json:"reason,omitempty"`
}

type snapshotReceipt struct {
	Platform  string `json:"platform"`
	ReceiptID string `json:"receipt_id"`
}

// Snapshot serialises achievements, links, unlocks, tasks and dedup keys.
func (b *AchievementSyncBridge) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	payload := snapshotPayload{
		Version:      snapshotVersion,
		Achievements: make([]Achievement, 0, len(b.achievements)),
		Platforms:    make([]snapshotPlatform, 0, len(b.platforms)),
		Unlocks:      make([]snapshotUnlock, 0, len(b.unlocks)),
		Tasks:        make([]SyncTask, 0, len(b.tasks)),
		Receipts:     make([]snapshotReceipt, 0, len(b.receipts)),
		NextSequence: b.sequence,
	}

	for _, achievement := range b.achievements {
		payload.Achievements = append(payload.Achievements, achievement)
	}
	sort.Slice(payload.Achievements, func(i, j int) bool {
		return payload.Achievements[i].ID < payload.Achievements[j].ID
	})

	for platform, config := range b.platforms {
		mapping := make(map[string]string, len(config.Mapping))
		for achievementID, trophyID := range config.Mapping {
			mapping[achievementID] = trophyID
		}
		payload.Platforms = append(payload.Platforms, snapshotPlatform{ID: platform, Mapping: mapping})
	}
	sort.Slice(payload.Platforms, func(i, j int) bool {
		return payload.Platforms[i].ID < payload.Platforms[j].ID
	})

	for _, record := range b.unlocks {
		payload.Unlocks = append(payload.Unlocks, snapshotUnlock{
			PlayerID:      record.playerID,
			AchievementID: record.achievementID,
			UnlockedAt:    record.unlockedAt,
			Revoked:       record.revoked,
			Reason:        record.reason,
		})
	}
	sort.Slice(payload.Unlocks, func(i, j int) bool {
		if payload.Unlocks[i].PlayerID == payload.Unlocks[j].PlayerID {
			return payload.Unlocks[i].AchievementID < payload.Unlocks[j].AchievementID
		}
		return payload.Unlocks[i].PlayerID < payload.Unlocks[j].PlayerID
	})

	for _, task := range b.tasks {
		payload.Tasks = append(payload.Tasks, *task)
	}
	sort.Slice(payload.Tasks, func(i, j int) bool {
		return payload.Tasks[i].ID < payload.Tasks[j].ID
	})

	for key := range b.receipts {
		payload.Receipts = append(payload.Receipts, snapshotReceipt{Platform: key.platform, ReceiptID: key.receiptID})
	}
	sort.Slice(payload.Receipts, func(i, j int) bool {
		if payload.Receipts[i].Platform == payload.Receipts[j].Platform {
			return payload.Receipts[i].ReceiptID < payload.Receipts[j].ReceiptID
		}
		return payload.Receipts[i].Platform < payload.Receipts[j].Platform
	})

	return json.Marshal(payload)
}

// Restore replaces the complete bridge state from a snapshot payload.
func (b *AchievementSyncBridge) Restore(payload []byte) error {
	if len(payload) == 0 {
		return ErrBadSnapshot
	}

	var snapshot snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(payload))
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || snapshot.NextSequence == 0 {
		return ErrBadSnapshot
	}

	achievements := make(map[string]Achievement, len(snapshot.Achievements))
	for _, achievement := range snapshot.Achievements {
		achievement.ID = strings.TrimSpace(achievement.ID)
		achievement.Title = strings.TrimSpace(achievement.Title)
		if achievement.ID == "" || achievement.Title == "" || achievement.Points < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := achievements[achievement.ID]; duplicate {
			return ErrBadSnapshot
		}
		achievements[achievement.ID] = achievement
	}
	if len(achievements) > b.config.MaxAchievements {
		return ErrBadSnapshot
	}

	platforms := make(map[string]PlatformConfig, len(snapshot.Platforms))
	for _, platform := range snapshot.Platforms {
		platform.ID = strings.TrimSpace(platform.ID)
		if platform.ID == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := platforms[platform.ID]; duplicate {
			return ErrBadSnapshot
		}
		mapping := make(map[string]string, len(platform.Mapping))
		for achievementID, trophyID := range platform.Mapping {
			achievementID = strings.TrimSpace(achievementID)
			trophyID = strings.TrimSpace(trophyID)
			if achievementID == "" || trophyID == "" {
				return ErrBadSnapshot
			}
			if _, duplicate := mapping[achievementID]; duplicate {
				return ErrBadSnapshot
			}
			mapping[achievementID] = trophyID
		}
		platforms[platform.ID] = PlatformConfig{Mapping: mapping}
	}
	if len(platforms) > b.config.MaxPlatforms {
		return ErrBadSnapshot
	}

	unlocks := make(map[unlockKey]*unlockRecord, len(snapshot.Unlocks))
	for _, unlock := range snapshot.Unlocks {
		unlock.PlayerID = strings.TrimSpace(unlock.PlayerID)
		unlock.AchievementID = strings.TrimSpace(unlock.AchievementID)
		if unlock.PlayerID == "" || unlock.AchievementID == "" {
			return ErrBadSnapshot
		}
		if _, exists := achievements[unlock.AchievementID]; !exists {
			return ErrBadSnapshot
		}
		key := unlockKey{playerID: unlock.PlayerID, achievementID: unlock.AchievementID}
		if _, duplicate := unlocks[key]; duplicate {
			return ErrBadSnapshot
		}
		unlocks[key] = &unlockRecord{
			playerID:      unlock.PlayerID,
			achievementID: unlock.AchievementID,
			unlockedAt:    unlock.UnlockedAt,
			revoked:       unlock.Revoked,
			reason:        unlock.Reason,
		}
	}
	if len(unlocks) > b.config.MaxUnlocks {
		return ErrBadSnapshot
	}

	tasks := make(map[string]*SyncTask, len(snapshot.Tasks))
	pendingPerPlatform := make(map[string]int)
	for _, task := range snapshot.Tasks {
		task.ID = strings.TrimSpace(task.ID)
		task.PlayerID = strings.TrimSpace(task.PlayerID)
		task.AchievementID = strings.TrimSpace(task.AchievementID)
		task.Platform = strings.TrimSpace(task.Platform)
		task.TrophyID = strings.TrimSpace(task.TrophyID)
		if task.ID == "" || task.PlayerID == "" || task.AchievementID == "" || task.Platform == "" || task.Attempts < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := tasks[task.ID]; duplicate {
			return ErrBadSnapshot
		}
		if _, exists := platforms[task.Platform]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := achievements[task.AchievementID]; !exists {
			return ErrBadSnapshot
		}
		key := unlockKey{playerID: task.PlayerID, achievementID: task.AchievementID}
		if _, exists := unlocks[key]; !exists {
			return ErrBadSnapshot
		}
		if task.State != TaskPending && task.State != TaskPendingMapping && task.State != TaskSynced && task.State != TaskRevoked {
			return ErrBadSnapshot
		}
		if isWaitingState(task.State) {
			pendingPerPlatform[task.Platform]++
			if pendingPerPlatform[task.Platform] > b.config.MaxPendingPerPlatform {
				return ErrBadSnapshot
			}
		}
		copied := task
		tasks[task.ID] = &copied
	}

	receipts := make(map[receiptKey]struct{}, len(snapshot.Receipts))
	for _, receipt := range snapshot.Receipts {
		receipt.Platform = strings.TrimSpace(receipt.Platform)
		receipt.ReceiptID = strings.TrimSpace(receipt.ReceiptID)
		if receipt.Platform == "" || receipt.ReceiptID == "" {
			return ErrBadSnapshot
		}
		if _, exists := platforms[receipt.Platform]; !exists {
			return ErrBadSnapshot
		}
		key := receiptKey{platform: receipt.Platform, receiptID: receipt.ReceiptID}
		if _, duplicate := receipts[key]; duplicate {
			return ErrBadSnapshot
		}
		receipts[key] = struct{}{}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.achievements = achievements
	b.platforms = platforms
	b.unlocks = unlocks
	b.tasks = tasks
	b.receipts = receipts
	b.sequence = snapshot.NextSequence
	return nil
}
