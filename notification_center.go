package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidNotification   = errors.New("invalid notification")
	ErrDuplicateNotification = errors.New("duplicate notification identifier")
	ErrNotificationNotFound  = errors.New("notification not found")
	ErrNotificationExpired   = errors.New("notification already expired")
	ErrInvalidPriority       = errors.New("invalid notification priority")
	ErrPendingLimit          = errors.New("pending notification limit reached")
	ErrEntryLimit            = errors.New("notification entry limit reached")
	ErrRetryExhausted        = errors.New("display retry limit reached")
	ErrInvalidState          = errors.New("notification state does not allow the operation")
	ErrBadSnapshot           = errors.New("malformed notification snapshot")
)

// Notification states.
const (
	NotificationPending   = "pending"
	NotificationShown     = "shown"
	NotificationDismissed = "dismissed"
	NotificationExpired   = "expired"
)

// MaxPriority is the highest accepted notification priority.
const MaxPriority = 9

// Defaults applied to unset configuration fields.
const (
	DefaultMaxPending      = 16
	DefaultMaxEntries      = 64
	DefaultMaxMergeCount   = 99
	DefaultDisplayDuration = 8 * time.Second
	DefaultMaxRetries      = 2
)

// NotifyConfig carries the queue and display budgets.
type NotifyConfig struct {
	MaxPending      int
	MaxEntries      int
	MaxMergeCount   int
	DisplayDuration time.Duration
	MaxRetries      int
}

// Notification is one queued player facing message.
type Notification struct {
	ID        string
	PlayerID  string
	Key       string
	Title     string
	Body      string
	Priority  int
	CreatedAt time.Time
	ExpiresAt time.Time
	ShownAt   time.Time
	Count     int
	Read      bool
	State     string
}

// PushResult describes the outcome of an enqueue request.
type PushResult struct {
	Notification Notification
	Merged       bool
	Preempted    string
}

// entry is the internal record wrapping a Notification with display retries.
type entry struct {
	notification Notification
	retries      int
}

// NotificationCenter owns the per player notification queues and display slot.
type NotificationCenter struct {
	mu      sync.Mutex
	cfg     NotifyConfig
	now     time.Time
	hasNow  bool
	players map[string][]*entry
	ids     map[string]*entry
	total   int
}

// NewNotificationCenter builds an empty center with the given budgets.
func NewNotificationCenter(cfg NotifyConfig) *NotificationCenter {
	if cfg.MaxPending <= 0 {
		cfg.MaxPending = DefaultMaxPending
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = DefaultMaxEntries
	}
	if cfg.MaxMergeCount <= 0 {
		cfg.MaxMergeCount = DefaultMaxMergeCount
	}
	if cfg.DisplayDuration <= 0 {
		cfg.DisplayDuration = DefaultDisplayDuration
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	return &NotificationCenter{
		cfg:     cfg,
		players: make(map[string][]*entry),
		ids:     make(map[string]*entry),
	}
}

// SetNow injects the clock used by display, merge and expiry.
func (c *NotificationCenter) SetNow(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
	c.hasNow = true
}

func (c *NotificationCenter) clock() time.Time {
	if c.hasNow {
		return c.now
	}
	return time.Now()
}

// lessNotification orders by priority desc, then creation asc, then id asc.
func lessNotification(a, b Notification) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// sweepLocked marks pending or shown entries past their expiry as expired.
func (c *NotificationCenter) sweepLocked(now time.Time) {
	for _, entries := range c.players {
		for _, e := range entries {
			st := e.notification.State
			if (st == NotificationPending || st == NotificationShown) &&
				!e.notification.ExpiresAt.After(now) {
				e.notification.State = NotificationExpired
				e.notification.ShownAt = time.Time{}
			}
		}
	}
}

func (c *NotificationCenter) shownLocked(playerID string) *entry {
	for _, e := range c.players[playerID] {
		if e.notification.State == NotificationShown {
			return e
		}
	}
	return nil
}

func (c *NotificationCenter) findLocked(playerID, id string) *entry {
	for _, e := range c.players[playerID] {
		if e.notification.ID == id {
			return e
		}
	}
	return nil
}

func (c *NotificationCenter) activeByKeyLocked(playerID, key string) *entry {
	for _, e := range c.players[playerID] {
		st := e.notification.State
		if e.notification.Key == key && (st == NotificationPending || st == NotificationShown) {
			return e
		}
	}
	return nil
}

func (c *NotificationCenter) pipelineCountLocked(playerID string) int {
	count := 0
	for _, e := range c.players[playerID] {
		st := e.notification.State
		if st == NotificationPending || st == NotificationShown {
			count++
		}
	}
	return count
}

// demoteLocked returns a shown entry to the pending state, enforcing the
// retry budget. It fails with ErrRetryExhausted instead of silently
// truncating the retry count.
func (c *NotificationCenter) demoteLocked(e *entry) error {
	if e.retries >= c.cfg.MaxRetries {
		return ErrRetryExhausted
	}
	e.retries++
	e.notification.State = NotificationPending
	e.notification.ShownAt = time.Time{}
	return nil
}

// maybePreemptLocked lets e take the display slot when it outranks the
// currently shown entry. The evicted entry keeps its pending state.
func (c *NotificationCenter) maybePreemptLocked(playerID string, e *entry, now time.Time) (string, error) {
	if e.notification.State != NotificationPending {
		return "", nil
	}
	shown := c.shownLocked(playerID)
	if shown == nil || shown == e || e.notification.Priority <= shown.notification.Priority {
		return "", nil
	}
	if err := c.demoteLocked(shown); err != nil {
		return "", err
	}
	e.notification.State = NotificationShown
	e.notification.ShownAt = now
	return shown.notification.ID, nil
}

// Push enqueues one notification for a player.
func (c *NotificationCenter) Push(n Notification) (PushResult, error) {
	if strings.TrimSpace(n.ID) == "" || strings.TrimSpace(n.PlayerID) == "" ||
		strings.TrimSpace(n.Key) == "" || strings.TrimSpace(n.Title) == "" {
		return PushResult{}, ErrInvalidNotification
	}
	if n.Priority < 0 || n.Priority > MaxPriority {
		return PushResult{}, ErrInvalidPriority
	}
	if !n.ExpiresAt.After(n.CreatedAt) {
		return PushResult{}, ErrInvalidNotification
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	c.sweepLocked(now)

	if _, ok := c.ids[n.ID]; ok {
		return PushResult{}, ErrDuplicateNotification
	}

	if existing := c.activeByKeyLocked(n.PlayerID, n.Key); existing != nil {
		if existing.notification.Count+1 > c.cfg.MaxMergeCount {
			return PushResult{}, ErrInvalidState
		}
		oldCount := existing.notification.Count
		oldPriority := existing.notification.Priority
		existing.notification.Count++
		existing.notification.Priority = n.Priority
		preempted, err := c.maybePreemptLocked(n.PlayerID, existing, now)
		if err != nil {
			existing.notification.Count = oldCount
			existing.notification.Priority = oldPriority
			return PushResult{}, err
		}
		return PushResult{Notification: existing.notification, Merged: true, Preempted: preempted}, nil
	}

	if c.total >= c.cfg.MaxEntries {
		return PushResult{}, ErrEntryLimit
	}
	if c.pipelineCountLocked(n.PlayerID) >= c.cfg.MaxPending {
		return PushResult{}, ErrPendingLimit
	}

	count := n.Count
	if count < 1 {
		count = 1
	}
	if count > c.cfg.MaxMergeCount {
		return PushResult{}, ErrInvalidState
	}

	e := &entry{notification: n}
	e.notification.Count = count
	e.notification.State = NotificationPending
	e.notification.ShownAt = time.Time{}
	e.notification.Read = n.Read

	preempted, err := c.maybePreemptLocked(n.PlayerID, e, now)
	if err != nil {
		return PushResult{}, err
	}

	c.players[n.PlayerID] = append(c.players[n.PlayerID], e)
	c.ids[n.ID] = e
	c.total++
	return PushResult{Notification: e.notification, Preempted: preempted}, nil
}

// Merge folds another occurrence into the notification of the same key.
func (c *NotificationCenter) Merge(playerID, key string, delta int) (Notification, error) {
	if strings.TrimSpace(playerID) == "" || strings.TrimSpace(key) == "" || delta <= 0 {
		return Notification{}, ErrInvalidNotification
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	c.sweepLocked(now)

	e := c.activeByKeyLocked(playerID, key)
	if e == nil {
		return Notification{}, ErrNotificationNotFound
	}
	if e.notification.Count+delta > c.cfg.MaxMergeCount {
		return Notification{}, ErrInvalidState
	}
	e.notification.Count += delta
	if _, err := c.maybePreemptLocked(playerID, e, now); err != nil {
		e.notification.Count -= delta
		return Notification{}, err
	}
	return e.notification, nil
}

// SetPriority changes the display priority of a pending notification.
func (c *NotificationCenter) SetPriority(playerID, notificationID string, priority int) error {
	if priority < 0 || priority > MaxPriority {
		return ErrInvalidPriority
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	c.sweepLocked(now)

	e := c.findLocked(playerID, notificationID)
	if e == nil {
		return ErrNotificationNotFound
	}
	st := e.notification.State
	if st != NotificationPending && st != NotificationShown {
		return ErrInvalidState
	}
	old := e.notification.Priority
	e.notification.Priority = priority
	if _, err := c.maybePreemptLocked(playerID, e, now); err != nil {
		e.notification.Priority = old
		return err
	}
	return nil
}

// Show takes the highest priority pending notification into the display slot.
func (c *NotificationCenter) Show(playerID string) (Notification, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	c.sweepLocked(now)

	entries := c.players[playerID]
	if len(entries) == 0 {
		return Notification{}, ErrNotificationNotFound
	}

	var active []*entry
	expiredSeen := false
	for _, e := range entries {
		switch e.notification.State {
		case NotificationPending, NotificationShown:
			active = append(active, e)
		case NotificationExpired:
			expiredSeen = true
		}
	}
	if len(active) == 0 {
		if expiredSeen {
			return Notification{}, ErrNotificationExpired
		}
		return Notification{}, ErrNotificationNotFound
	}

	// Enforce the hard cap on display duration: a stale occupant steps
	// back to pending so the slot can be reassigned.
	if shown := c.shownLocked(playerID); shown != nil &&
		!shown.notification.ShownAt.IsZero() &&
		now.Sub(shown.notification.ShownAt) > c.cfg.DisplayDuration {
		if err := c.demoteLocked(shown); err != nil {
			return Notification{}, err
		}
	}

	best := active[0]
	for _, e := range active[1:] {
		if lessNotification(e.notification, best.notification) {
			best = e
		}
	}

	if shown := c.shownLocked(playerID); shown != nil && shown != best {
		if err := c.demoteLocked(shown); err != nil {
			return Notification{}, err
		}
	}
	if best.notification.State == NotificationPending {
		best.notification.State = NotificationShown
		best.notification.ShownAt = now
	}
	return best.notification, nil
}

// Dismiss closes a shown or pending notification and frees the slot.
func (c *NotificationCenter) Dismiss(playerID, notificationID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	e := c.findLocked(playerID, notificationID)
	if e == nil {
		return ErrNotificationNotFound
	}
	st := e.notification.State
	if st != NotificationPending && st != NotificationShown {
		return ErrInvalidState
	}
	e.notification.State = NotificationDismissed
	e.notification.ShownAt = time.Time{}
	return nil
}

// Expire removes notifications past their expiry time and reports the count.
func (c *NotificationCenter) Expire(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	removed := 0
	for playerID, entries := range c.players {
		kept := entries[:0]
		for _, e := range entries {
			if !e.notification.ExpiresAt.After(now) {
				delete(c.ids, e.notification.ID)
				c.total--
				removed++
				continue
			}
			kept = append(kept, e)
		}
		if len(kept) == 0 {
			delete(c.players, playerID)
		} else {
			c.players[playerID] = kept
		}
	}
	return removed
}

// MarkRead clears the unread marker of one notification.
func (c *NotificationCenter) MarkRead(playerID, notificationID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	e := c.findLocked(playerID, notificationID)
	if e == nil {
		return ErrNotificationNotFound
	}
	e.notification.Read = true
	return nil
}

// Query lists a player's notifications in display order.
func (c *NotificationCenter) Query(playerID string) []Notification {
	c.mu.Lock()
	defer c.mu.Unlock()

	entries := c.players[playerID]
	if len(entries) == 0 {
		return nil
	}
	out := make([]Notification, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.notification)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return lessNotification(out[i], out[j])
	})
	return out
}

// Unread reports the unread count of a player.
func (c *NotificationCenter) Unread(playerID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(c.clock())

	unread := 0
	for _, e := range c.players[playerID] {
		st := e.notification.State
		if !e.notification.Read && (st == NotificationPending || st == NotificationShown) {
			unread += e.notification.Count
		}
	}
	return unread
}

type snapshotEntry struct {
	Notification Notification `json:"notification"`
	Retries      int          `json:"retries"`
}

type snapshotData struct {
	Version int             `json:"version"`
	Now     time.Time       `json:"now"`
	HasNow  bool            `json:"hasNow"`
	Entries []snapshotEntry `json:"entries"`
}

const snapshotVersion = 1

// Snapshot serialises queues, merge keys, read marks and expiry times.
func (c *NotificationCenter) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	data := snapshotData{
		Version: snapshotVersion,
		Now:     c.now,
		HasNow:  c.hasNow,
	}
	playerIDs := make([]string, 0, len(c.players))
	for playerID := range c.players {
		playerIDs = append(playerIDs, playerID)
	}
	sort.Strings(playerIDs)
	for _, playerID := range playerIDs {
		for _, e := range c.players[playerID] {
			data.Entries = append(data.Entries, snapshotEntry{
				Notification: e.notification,
				Retries:      e.retries,
			})
		}
	}
	return json.Marshal(data)
}

// Restore replaces the center from a snapshot payload.
func (c *NotificationCenter) Restore(payload []byte) error {
	var data snapshotData
	if err := json.Unmarshal(payload, &data); err != nil {
		return ErrBadSnapshot
	}
	if data.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	players := make(map[string][]*entry)
	ids := make(map[string]*entry)
	total := 0
	for _, se := range data.Entries {
		n := se.Notification
		if strings.TrimSpace(n.ID) == "" || strings.TrimSpace(n.PlayerID) == "" {
			return ErrBadSnapshot
		}
		switch n.State {
		case NotificationPending, NotificationShown, NotificationDismissed, NotificationExpired:
		default:
			return ErrBadSnapshot
		}
		if _, dup := ids[n.ID]; dup {
			return ErrBadSnapshot
		}
		e := &entry{notification: n, retries: se.Retries}
		players[n.PlayerID] = append(players[n.PlayerID], e)
		ids[n.ID] = e
		total++
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.players = players
	c.ids = ids
	c.total = total
	c.now = data.Now
	c.hasNow = data.HasNow
	// Never let an expired notification pop back into the display pipeline.
	c.sweepLocked(c.clock())
	return nil
}
