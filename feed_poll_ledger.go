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
	ErrInvalidFeed      = errors.New("invalid feed")
	ErrFeedNotFound     = errors.New("feed not found")
	ErrDuplicateFeed    = errors.New("feed already registered")
	ErrInvalidGUID      = errors.New("invalid entry identifier")
	ErrMissingPublished = errors.New("entry published time missing")
	ErrTimeRegression   = errors.New("entry timeline regressed")
	ErrInvalidBackoff   = errors.New("invalid polling backoff")
	ErrInvalidWindow    = errors.New("invalid backfill window")
	ErrFeedLimit        = errors.New("feed limit reached")
	ErrEntryLimit       = errors.New("entry limit reached")
	ErrTombstoneLimit   = errors.New("tombstone limit reached")
	ErrBatchLimit       = errors.New("poll batch limit reached")
	ErrEntryNotFound    = errors.New("entry not found")
	ErrDeletedItem      = errors.New("deleted item must use the tombstone path")
	ErrBadSnapshot      = errors.New("malformed ledger snapshot")
)

// Defaults applied when the ledger configuration leaves a field unset.
const (
	DefaultMaxFeeds          = 8
	DefaultMaxEntriesPerFeed = 100
	DefaultMaxFetchBatch     = 20
	DefaultMaxTombstones     = 50
	DefaultPollInterval      = 15 * time.Minute
	DefaultBackfillWindow    = 24 * time.Hour
)

// FeedConfig describes one subscription source and its polling rhythm.
type FeedConfig struct {
	ID             string
	URL            string
	Interval       time.Duration
	MaxBackoff     time.Duration
	BackfillWindow time.Duration
}

// FeedItem is one entry delivered by a polling batch.
type FeedItem struct {
	GUID        string
	Title       string
	PublishedAt time.Time
	UpdatedAt   time.Time
	Deleted     bool
}

// Entry is one live entry kept by the ledger.
type Entry struct {
	FeedID      string
	GUID        string
	Title       string
	PublishedAt time.Time
	UpdatedAt   time.Time
	FirstSeen   time.Time
	LastSeen    time.Time
}

// PollResult reports what one polling batch changed.
type PollResult struct {
	FeedID     string
	Fetched    int
	Created    int
	Updated    int
	Skipped    int
	Tombstoned int
	Failed     bool
	Backoff    time.Duration
	NextDue    time.Time
	Cursor     time.Time
}

// UpsertResult reports what a single entry write changed.
type UpsertResult struct {
	GUID    string
	Created bool
	Updated bool
	Skipped bool
}

// FeedState reports the current view of one feed.
type FeedState struct {
	FeedID     string
	URL        string
	Entries    int
	Tombstones int
	Cursor     time.Time
	LastPolled time.Time
	NextDue    time.Time
	Interval   time.Duration
}

// LedgerConfig carries the hard limits of the ledger.
type LedgerConfig struct {
	MaxFeeds          int
	MaxEntriesPerFeed int
	MaxFetchBatch     int
	MaxTombstones     int
	DefaultInterval   time.Duration
	DefaultBackfill   time.Duration
}

// FeedPollLedger keeps the per feed entries, tombstones and polling cursor.
type FeedPollLedger struct {
	mu    sync.Mutex
	cfg   LedgerConfig
	now   time.Time
	feeds map[string]*feedLedger
}

type feedLedger struct {
	cfg        FeedConfig
	cursor     time.Time
	lastPolled time.Time
	nextDue    time.Time
	failures   int
	entries    map[string]*Entry
	tombstones map[string]*tombstoneRec
}

type tombstoneRec struct {
	Entry     Entry
	DeletedAt time.Time
	ExpiresAt time.Time
}

// NewFeedPollLedger builds an empty ledger with the given limits.
func NewFeedPollLedger(cfg LedgerConfig) *FeedPollLedger {
	return &FeedPollLedger{
		cfg:   normalizeLedgerConfig(cfg),
		now:   time.Now().UTC(),
		feeds: make(map[string]*feedLedger),
	}
}

// SetNow injects the clock used by polling and backfill windows.
func (l *FeedPollLedger) SetNow(now time.Time) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

// RegisterFeed adds a subscription source to the ledger.
func (l *FeedPollLedger) RegisterFeed(cfg FeedConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		return ErrInvalidFeed
	}
	if _, exists := l.feeds[id]; exists {
		return ErrDuplicateFeed
	}
	if cfg.Interval <= 0 || cfg.MaxBackoff < cfg.Interval {
		return ErrInvalidBackoff
	}
	if cfg.BackfillWindow < 0 {
		return ErrInvalidWindow
	}
	if len(l.feeds) >= l.cfg.MaxFeeds {
		return ErrFeedLimit
	}
	if cfg.BackfillWindow == 0 {
		cfg.BackfillWindow = l.cfg.DefaultBackfill
	}
	cfg.ID = id

	now := l.nowLocked()
	l.feeds[id] = &feedLedger{
		cfg:        cfg,
		nextDue:    now.Add(cfg.Interval),
		entries:    make(map[string]*Entry),
		tombstones: make(map[string]*tombstoneRec),
	}
	return nil
}

// Poll ingests one polling batch of a feed.
func (l *FeedPollLedger) Poll(feedID string, items []FeedItem, fetchErr error) (PollResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	feed, ok := l.feeds[feedID]
	if !ok {
		return PollResult{}, ErrFeedNotFound
	}
	now := l.nowLocked()

	if fetchErr != nil {
		feed.failures++
		backoff := failureBackoff(feed)
		feed.lastPolled = now
		feed.nextDue = now.Add(backoff)
		return PollResult{
			FeedID:  feedID,
			Fetched: len(items),
			Failed:  true,
			Backoff: backoff,
			NextDue: feed.nextDue,
			Cursor:  feed.cursor,
		}, nil
	}

	if len(items) > l.cfg.MaxFetchBatch {
		return PollResult{}, ErrBatchLimit
	}

	work := cloneFeedLedger(feed)
	pruneExpiredTombstones(work, now)
	result := PollResult{FeedID: feedID, Fetched: len(items)}

	for _, item := range items {
		if item.Deleted {
			tombstoned, err := applyDeletion(work, item, now, l.cfg.MaxTombstones)
			if err != nil {
				return PollResult{}, err
			}
			if tombstoned {
				result.Tombstoned++
			} else {
				result.Skipped++
			}
			continue
		}

		upsert, err := applyLiveItem(work, item, now, l.cfg.MaxEntriesPerFeed)
		if err != nil {
			return PollResult{}, err
		}
		switch {
		case upsert.Created:
			result.Created++
		case upsert.Updated:
			result.Updated++
		default:
			result.Skipped++
		}
	}

	feed.entries = work.entries
	feed.tombstones = work.tombstones
	feed.cursor = work.cursor
	feed.failures = 0
	feed.lastPolled = now
	feed.nextDue = now.Add(feed.cfg.Interval)

	result.NextDue = feed.nextDue
	result.Cursor = feed.cursor
	return result, nil
}

// UpsertEntry writes one entry outside a polling batch.
func (l *FeedPollLedger) UpsertEntry(feedID string, item FeedItem) (UpsertResult, error) {
	if item.Deleted {
		return UpsertResult{}, ErrDeletedItem
	}
	if _, _, _, err := normalizeItem(item); err != nil {
		return UpsertResult{}, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	feed, ok := l.feeds[feedID]
	if !ok {
		return UpsertResult{}, ErrFeedNotFound
	}
	now := l.nowLocked()
	work := cloneFeedLedger(feed)
	pruneExpiredTombstones(work, now)
	result, err := applyLiveItem(work, item, now, l.cfg.MaxEntriesPerFeed)
	if err != nil {
		return UpsertResult{}, err
	}

	feed.entries = work.entries
	feed.tombstones = work.tombstones
	feed.cursor = work.cursor
	return result, nil
}

// Tombstone records that the source deleted an entry.
func (l *FeedPollLedger) Tombstone(feedID, guid string, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	feed, ok := l.feeds[feedID]
	if !ok {
		return ErrFeedNotFound
	}
	guid = strings.TrimSpace(guid)
	if guid == "" {
		return ErrInvalidGUID
	}
	now := l.nowLocked()
	if at.IsZero() {
		at = now
	}

	work := cloneFeedLedger(feed)
	pruneExpiredTombstones(work, now)
	if _, ok := work.entries[guid]; !ok {
		return ErrEntryNotFound
	}
	if len(work.tombstones) >= l.cfg.MaxTombstones {
		return ErrTombstoneLimit
	}

	entry := *work.entries[guid]
	delete(work.entries, guid)
	work.tombstones[guid] = &tombstoneRec{
		Entry:     entry,
		DeletedAt: at,
		ExpiresAt: at.Add(work.cfg.BackfillWindow),
	}

	feed.entries = work.entries
	feed.tombstones = work.tombstones
	feed.cursor = work.cursor
	return nil
}

// Since lists live entries updated after the given instant.
func (l *FeedPollLedger) Since(feedID string, after time.Time) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	feed, ok := l.feeds[feedID]
	if !ok {
		return nil, ErrFeedNotFound
	}
	entries := make([]Entry, 0, len(feed.entries))
	for _, entry := range feed.entries {
		if entry.UpdatedAt.After(after) {
			entries = append(entries, *entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].UpdatedAt.Equal(entries[j].UpdatedAt) {
			return entries[i].GUID < entries[j].GUID
		}
		return entries[i].UpdatedAt.Before(entries[j].UpdatedAt)
	})
	return entries, nil
}

// Backfill lists entries seen inside the requested window.
func (l *FeedPollLedger) Backfill(feedID string, window time.Duration) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if window < 0 {
		return nil, ErrInvalidWindow
	}
	feed, ok := l.feeds[feedID]
	if !ok {
		return nil, ErrFeedNotFound
	}
	if window == 0 {
		window = feed.cfg.BackfillWindow
	}

	cutoff := l.nowLocked().Add(-window)
	entries := make([]Entry, 0, len(feed.entries))
	for _, entry := range feed.entries {
		if !entry.LastSeen.Before(cutoff) {
			entries = append(entries, *entry)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].PublishedAt.Equal(entries[j].PublishedAt) {
			return entries[i].GUID < entries[j].GUID
		}
		return entries[i].PublishedAt.After(entries[j].PublishedAt)
	})
	return entries, nil
}

// Due lists feeds whose next poll time has been reached.
func (l *FeedPollLedger) Due() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	type dueFeed struct {
		id  string
		due time.Time
	}
	now := l.nowLocked()
	dueFeeds := make([]dueFeed, 0, len(l.feeds))
	for id, feed := range l.feeds {
		if !feed.nextDue.After(now) {
			dueFeeds = append(dueFeeds, dueFeed{id: id, due: feed.nextDue})
		}
	}
	sort.Slice(dueFeeds, func(i, j int) bool {
		if dueFeeds[i].due.Equal(dueFeeds[j].due) {
			return dueFeeds[i].id < dueFeeds[j].id
		}
		return dueFeeds[i].due.Before(dueFeeds[j].due)
	})

	ids := make([]string, len(dueFeeds))
	for i, feed := range dueFeeds {
		ids[i] = feed.id
	}
	return ids
}

// Query reports the state of one feed.
func (l *FeedPollLedger) Query(feedID string) (FeedState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	feed, ok := l.feeds[feedID]
	if !ok {
		return FeedState{}, ErrFeedNotFound
	}
	return FeedState{
		FeedID:     feedID,
		URL:        feed.cfg.URL,
		Entries:    len(feed.entries),
		Tombstones: len(feed.tombstones),
		Cursor:     feed.cursor,
		LastPolled: feed.lastPolled,
		NextDue:    feed.nextDue,
		Interval:   feed.cfg.Interval,
	}, nil
}

const snapshotVersion = 1

type ledgerSnapshot struct {
	Version int            `json:"version"`
	Feeds   []feedSnapshot `json:"feeds"`
}

type feedSnapshot struct {
	Config     FeedConfig          `json:"config"`
	Cursor     time.Time           `json:"cursor"`
	LastPolled time.Time           `json:"last_polled"`
	NextDue    time.Time           `json:"next_due"`
	Failures   int                 `json:"failures"`
	Entries    []Entry             `json:"entries"`
	Tombstones []tombstoneSnapshot `json:"tombstones"`
}

type tombstoneSnapshot struct {
	Entry     Entry     `json:"entry"`
	DeletedAt time.Time `json:"deleted_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Snapshot serialises feeds, entries, tombstones and cursors.
func (l *FeedPollLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	payload := ledgerSnapshot{
		Version: snapshotVersion,
		Feeds:   make([]feedSnapshot, 0, len(l.feeds)),
	}

	ids := make([]string, 0, len(l.feeds))
	for id := range l.feeds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		feed := l.feeds[id]
		fs := feedSnapshot{
			Config:     feed.cfg,
			Cursor:     feed.cursor,
			LastPolled: feed.lastPolled,
			NextDue:    feed.nextDue,
			Failures:   feed.failures,
			Entries:    make([]Entry, 0, len(feed.entries)),
			Tombstones: make([]tombstoneSnapshot, 0, len(feed.tombstones)),
		}
		for _, entry := range feed.entries {
			fs.Entries = append(fs.Entries, *entry)
		}
		for _, rec := range feed.tombstones {
			fs.Tombstones = append(fs.Tombstones, tombstoneSnapshot{
				Entry:     rec.Entry,
				DeletedAt: rec.DeletedAt,
				ExpiresAt: rec.ExpiresAt,
			})
		}
		sort.Slice(fs.Entries, func(i, j int) bool { return fs.Entries[i].GUID < fs.Entries[j].GUID })
		sort.Slice(fs.Tombstones, func(i, j int) bool { return fs.Tombstones[i].Entry.GUID < fs.Tombstones[j].Entry.GUID })
		payload.Feeds = append(payload.Feeds, fs)
	}
	l.mu.Unlock()

	return json.Marshal(payload)
}

// Restore replaces the ledger from a snapshot payload.
func (l *FeedPollLedger) Restore(data []byte) error {
	var payload ledgerSnapshot
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion || payload.Feeds == nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(payload.Feeds) > l.cfg.MaxFeeds {
		return ErrBadSnapshot
	}
	restored := make(map[string]*feedLedger, len(payload.Feeds))
	for _, fs := range payload.Feeds {
		feed, err := restoreFeed(fs, l.cfg)
		if err != nil {
			return ErrBadSnapshot
		}
		if _, exists := restored[feed.cfg.ID]; exists {
			return ErrBadSnapshot
		}
		restored[feed.cfg.ID] = feed
	}
	l.feeds = restored
	return nil
}

func normalizeLedgerConfig(cfg LedgerConfig) LedgerConfig {
	if cfg.MaxFeeds <= 0 {
		cfg.MaxFeeds = DefaultMaxFeeds
	}
	if cfg.MaxEntriesPerFeed <= 0 {
		cfg.MaxEntriesPerFeed = DefaultMaxEntriesPerFeed
	}
	if cfg.MaxFetchBatch <= 0 {
		cfg.MaxFetchBatch = DefaultMaxFetchBatch
	}
	if cfg.MaxTombstones <= 0 {
		cfg.MaxTombstones = DefaultMaxTombstones
	}
	if cfg.DefaultInterval <= 0 {
		cfg.DefaultInterval = DefaultPollInterval
	}
	if cfg.DefaultBackfill <= 0 {
		cfg.DefaultBackfill = DefaultBackfillWindow
	}
	return cfg
}

func (l *FeedPollLedger) nowLocked() time.Time {
	if l.now.IsZero() {
		return time.Now().UTC()
	}
	return l.now
}

func normalizeItem(item FeedItem) (string, time.Time, time.Time, error) {
	guid := strings.TrimSpace(item.GUID)
	if guid == "" {
		return "", time.Time{}, time.Time{}, ErrInvalidGUID
	}
	if item.PublishedAt.IsZero() {
		return "", time.Time{}, time.Time{}, ErrMissingPublished
	}
	updatedAt := item.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = item.PublishedAt
	}
	if updatedAt.Before(item.PublishedAt) {
		return "", time.Time{}, time.Time{}, ErrTimeRegression
	}
	return guid, item.PublishedAt, updatedAt, nil
}

func applyLiveItem(feed *feedLedger, item FeedItem, now time.Time, maxEntries int) (UpsertResult, error) {
	guid, publishedAt, updatedAt, err := normalizeItem(item)
	if err != nil {
		return UpsertResult{}, err
	}

	if entry, exists := feed.entries[guid]; exists {
		if updatedAt.After(entry.UpdatedAt) {
			entry.Title = item.Title
			entry.PublishedAt = publishedAt
			entry.UpdatedAt = updatedAt
			entry.LastSeen = now
			advanceCursor(feed, updatedAt)
			return UpsertResult{GUID: guid, Updated: true}, nil
		}
		entry.LastSeen = now
		return UpsertResult{GUID: guid, Skipped: true}, nil
	}

	if rec, exists := feed.tombstones[guid]; exists {
		if tombstoneActive(rec, now) {
			return UpsertResult{GUID: guid, Skipped: true}, nil
		}
		delete(feed.tombstones, guid)
	}
	if len(feed.entries) >= maxEntries {
		return UpsertResult{}, ErrEntryLimit
	}

	feed.entries[guid] = &Entry{
		FeedID:      feed.cfg.ID,
		GUID:        guid,
		Title:       item.Title,
		PublishedAt: publishedAt,
		UpdatedAt:   updatedAt,
		FirstSeen:   now,
		LastSeen:    now,
	}
	advanceCursor(feed, updatedAt)
	return UpsertResult{GUID: guid, Created: true}, nil
}

func applyDeletion(feed *feedLedger, item FeedItem, now time.Time, maxTombstones int) (bool, error) {
	guid := strings.TrimSpace(item.GUID)
	if guid == "" {
		return false, ErrInvalidGUID
	}
	if _, exists := feed.entries[guid]; !exists {
		if rec, exists := feed.tombstones[guid]; exists && tombstoneActive(rec, now) {
			return false, nil
		}
		return false, ErrEntryNotFound
	}
	if len(feed.tombstones) >= maxTombstones {
		return false, ErrTombstoneLimit
	}

	entry := *feed.entries[guid]
	delete(feed.entries, guid)
	feed.tombstones[guid] = &tombstoneRec{
		Entry:     entry,
		DeletedAt: now,
		ExpiresAt: now.Add(feed.cfg.BackfillWindow),
	}
	return true, nil
}

func tombstoneActive(rec *tombstoneRec, at time.Time) bool {
	return !at.After(rec.ExpiresAt)
}

func pruneExpiredTombstones(feed *feedLedger, at time.Time) {
	for guid, rec := range feed.tombstones {
		if at.After(rec.ExpiresAt) {
			delete(feed.tombstones, guid)
		}
	}
}

func advanceCursor(feed *feedLedger, at time.Time) {
	if feed.cursor.IsZero() || at.After(feed.cursor) {
		feed.cursor = at
	}
}

func failureBackoff(feed *feedLedger) time.Duration {
	backoff := feed.cfg.Interval
	maximum := feed.cfg.MaxBackoff
	for attempt := 1; attempt < feed.failures && backoff < maximum; attempt++ {
		if backoff > maximum/2 {
			backoff = maximum
			break
		}
		backoff *= 2
	}
	if backoff > maximum {
		backoff = maximum
	}
	return backoff
}

func cloneFeedLedger(feed *feedLedger) *feedLedger {
	clone := &feedLedger{
		cfg:        feed.cfg,
		cursor:     feed.cursor,
		lastPolled: feed.lastPolled,
		nextDue:    feed.nextDue,
		failures:   feed.failures,
		entries:    make(map[string]*Entry, len(feed.entries)),
		tombstones: make(map[string]*tombstoneRec, len(feed.tombstones)),
	}
	for guid, entry := range feed.entries {
		entryCopy := *entry
		clone.entries[guid] = &entryCopy
	}
	for guid, rec := range feed.tombstones {
		recCopy := *rec
		clone.tombstones[guid] = &recCopy
	}
	return clone
}

func restoreFeed(fs feedSnapshot, ledgerCfg LedgerConfig) (*feedLedger, error) {
	id := strings.TrimSpace(fs.Config.ID)
	if id == "" || fs.Config.Interval <= 0 || fs.Config.MaxBackoff < fs.Config.Interval || fs.Config.BackfillWindow < 0 {
		return nil, ErrBadSnapshot
	}
	if fs.Failures < 0 || fs.NextDue.IsZero() {
		return nil, ErrBadSnapshot
	}
	if fs.Config.BackfillWindow == 0 {
		fs.Config.BackfillWindow = ledgerCfg.DefaultBackfill
	}
	fs.Config.ID = id

	feed := &feedLedger{
		cfg:        fs.Config,
		cursor:     fs.Cursor,
		lastPolled: fs.LastPolled,
		nextDue:    fs.NextDue,
		failures:   fs.Failures,
		entries:    make(map[string]*Entry, len(fs.Entries)),
		tombstones: make(map[string]*tombstoneRec, len(fs.Tombstones)),
	}
	if len(fs.Entries) > ledgerCfg.MaxEntriesPerFeed || len(fs.Tombstones) > ledgerCfg.MaxTombstones {
		return nil, ErrBadSnapshot
	}

	for _, entry := range fs.Entries {
		if !validRestoredEntry(entry, id) {
			return nil, ErrBadSnapshot
		}
		guid := strings.TrimSpace(entry.GUID)
		if _, exists := feed.entries[guid]; exists {
			return nil, ErrBadSnapshot
		}
		entryCopy := entry
		entryCopy.GUID = guid
		feed.entries[guid] = &entryCopy
	}
	for _, rec := range fs.Tombstones {
		if rec.DeletedAt.IsZero() || !validRestoredEntry(rec.Entry, id) {
			return nil, ErrBadSnapshot
		}
		guid := strings.TrimSpace(rec.Entry.GUID)
		if _, exists := feed.tombstones[guid]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := feed.entries[guid]; exists {
			return nil, ErrBadSnapshot
		}
		expiresAt := rec.ExpiresAt
		if expiresAt.IsZero() {
			expiresAt = rec.DeletedAt.Add(fs.Config.BackfillWindow)
		} else if !expiresAt.Equal(rec.DeletedAt.Add(fs.Config.BackfillWindow)) {
			return nil, ErrBadSnapshot
		}
		entryCopy := rec.Entry
		entryCopy.GUID = guid
		feed.tombstones[guid] = &tombstoneRec{
			Entry:     entryCopy,
			DeletedAt: rec.DeletedAt,
			ExpiresAt: expiresAt,
		}
	}
	return feed, nil
}

func validRestoredEntry(entry Entry, feedID string) bool {
	guid := strings.TrimSpace(entry.GUID)
	return guid != "" && entry.FeedID == feedID && !entry.PublishedAt.IsZero() &&
		!entry.UpdatedAt.IsZero() && !entry.UpdatedAt.Before(entry.PublishedAt) &&
		!entry.FirstSeen.IsZero() && !entry.LastSeen.IsZero() && !entry.LastSeen.Before(entry.FirstSeen)
}
