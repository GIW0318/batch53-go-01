package task

import (
	"errors"
	"sync"
	"time"
)

var errNotImplemented = errors.New("not implemented")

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

// AchievementSyncBridge owns achievements, platform links, unlocks and tasks.
type AchievementSyncBridge struct {
	mu     sync.Mutex
	config BridgeConfig
}

// NewAchievementSyncBridge builds an empty bridge with the given limits.
func NewAchievementSyncBridge(config BridgeConfig) *AchievementSyncBridge {
	return &AchievementSyncBridge{config: config}
}

// SetNow injects the clock used by unlock and receipt bookkeeping.
func (b *AchievementSyncBridge) SetNow(now time.Time) {
}

// RegisterAchievement stores one achievement definition.
func (b *AchievementSyncBridge) RegisterAchievement(achievement Achievement) error {
	return errNotImplemented
}

// LinkPlatform attaches one platform together with its trophy mapping.
func (b *AchievementSyncBridge) LinkPlatform(platform string, config PlatformConfig) error {
	return errNotImplemented
}

// Unlock records one in-game unlock and fans it out to every linked platform.
func (b *AchievementSyncBridge) Unlock(playerID, achievementID string) ([]SyncResult, error) {
	return nil, errNotImplemented
}

// ApplyReceipt records one platform receipt for the oldest pending task.
func (b *AchievementSyncBridge) ApplyReceipt(platform, receiptID string, status string) error {
	return errNotImplemented
}

// Revoke marks one unlock as revoked and withdraws its synchronized trophies.
func (b *AchievementSyncBridge) Revoke(playerID, achievementID, reason string) error {
	return errNotImplemented
}

// Pending lists the tasks of one platform that are still waiting for a receipt.
func (b *AchievementSyncBridge) Pending(platform string) ([]SyncTask, error) {
	return nil, errNotImplemented
}

// Status reports the unlock record of one player and achievement pair.
func (b *AchievementSyncBridge) Status(playerID, achievementID string) (UnlockState, error) {
	return UnlockState{}, errNotImplemented
}

// Achievement returns one registered achievement by identifier.
func (b *AchievementSyncBridge) Achievement(achievementID string) (Achievement, bool) {
	return Achievement{}, false
}

// Platforms returns the linked platform identifiers ordered ascending.
func (b *AchievementSyncBridge) Platforms() []string {
	return nil
}

// Snapshot serialises achievements, links, unlocks, tasks and dedup keys.
func (b *AchievementSyncBridge) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the complete bridge state from a snapshot payload.
func (b *AchievementSyncBridge) Restore(payload []byte) error {
	return errNotImplemented
}
