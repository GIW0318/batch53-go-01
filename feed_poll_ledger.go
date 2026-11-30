package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
		cfg:   cfg,
		feeds: map[string]*feedLedger{},
	}
}

// SetNow injects the clock used by polling and backfill windows.
func (l *FeedPollLedger) SetNow(now time.Time) {
}

// RegisterFeed adds a subscription source to the ledger.
func (l *FeedPollLedger) RegisterFeed(cfg FeedConfig) error {
	return errNotImplemented
}

// Poll ingests one polling batch of a feed.
func (l *FeedPollLedger) Poll(feedID string, items []FeedItem, fetchErr error) (PollResult, error) {
	return PollResult{}, errNotImplemented
}

// UpsertEntry writes one entry outside a polling batch.
func (l *FeedPollLedger) UpsertEntry(feedID string, item FeedItem) (UpsertResult, error) {
	return UpsertResult{}, errNotImplemented
}

// Tombstone records that the source deleted an entry.
func (l *FeedPollLedger) Tombstone(feedID, guid string, at time.Time) error {
	return errNotImplemented
}

// Since lists live entries updated after the given instant.
func (l *FeedPollLedger) Since(feedID string, after time.Time) ([]Entry, error) {
	return nil, errNotImplemented
}

// Backfill lists entries seen inside the requested window.
func (l *FeedPollLedger) Backfill(feedID string, window time.Duration) ([]Entry, error) {
	return nil, errNotImplemented
}

// Due lists feeds whose next poll time has been reached.
func (l *FeedPollLedger) Due() []string {
	return nil
}

// Query reports the state of one feed.
func (l *FeedPollLedger) Query(feedID string) (FeedState, error) {
	return FeedState{}, errNotImplemented
}

// Snapshot serialises feeds, entries, tombstones and cursors.
func (l *FeedPollLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (l *FeedPollLedger) Restore(data []byte) error {
	return errNotImplemented
}
