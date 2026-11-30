package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig     = errors.New("invalid cache configuration")
	ErrInvalidEntry      = errors.New("invalid cache entry")
	ErrEntryNotFound     = errors.New("cache entry not found")
	ErrCapacityExceeded  = errors.New("cache entry capacity exceeded")
	ErrDirLimit          = errors.New("directory entry limit reached")
	ErrInvalidGeneration = errors.New("invalid inode generation")
	ErrGenerationAhead   = errors.New("generation ahead of local entry")
	ErrQueueFull         = errors.New("invalidation queue full")
	ErrInvalidState      = errors.New("invalid cache entry state")
	ErrLeaseLimit        = errors.New("cache lease limit reached")
	ErrLeaseNotFound     = errors.New("cache lease not found")
	ErrNoEvictable       = errors.New("no evictable cache entry")
	ErrInvalidTarget     = errors.New("invalid eviction target")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Cache entry lifecycle states.
const (
	EntryValid        = "valid"
	EntryStale        = "stale"
	EntryInvalidating = "invalidating"
	EntryInvalid      = "invalid"
)

// Invalidation notification states.
const (
	NoteQueued  = "queued"
	NoteApplied = "applied"
	NoteDropped = "dropped"
)

// CacheConfig bounds the client side cache of one shared filesystem mount.
type CacheConfig struct {
	MaxEntries       int
	MaxPerDir        int
	MaxNotifications int
	MaxLeases        int
}

// CacheEntry is one cached inode with its generation and lease count.
type CacheEntry struct {
	Inode      int
	Parent     int
	Name       string
	Generation int
	State      string
	Leases     int
}

// Lease protects one cache entry from capacity eviction.
type Lease struct {
	ID         string
	Inode      int
	Generation int
}

// Invalidation is one host side notification waiting to be applied.
type Invalidation struct {
	ID         string
	Inode      int
	Generation int
	State      string
}

// InvalidationResult reports how one batch of notifications was applied.
type InvalidationResult struct {
	Inode      int
	Applied    int
	Dropped    int
	Generation int
	State      string
}

// CacheStats reports entry, queue and lease occupancy.
type CacheStats struct {
	Entries int
	Valid   int
	Stale   int
	Invalid int
	Queued  int
	Leases  int
	Dropped int
}

type cacheEntryRecord struct {
	entry CacheEntry
	order uint64
}

// VirtiofsCacheCoordinator keeps inode cache entries and their generations.
type VirtiofsCacheCoordinator struct {
	mu sync.Mutex

	cfg CacheConfig

	entries     map[int]*cacheEntryRecord
	generations map[int]int
	invalidated map[int]int
	leases      map[string]Lease
	notes       []Invalidation

	nextOrder        uint64
	nextNotification uint64
	nextLease        uint64
	dropped          int
}

type snapshotEntry struct {
	Entry CacheEntry `json:"entry"`
	Order uint64     `json:"order"`
}

type cacheSnapshot struct {
	Version          int             `json:"version"`
	Entries          []snapshotEntry `json:"entries"`
	Generations      map[int]int     `json:"generations"`
	Invalidated      map[int]int     `json:"invalidated"`
	Leases           []Lease         `json:"leases"`
	Notifications    []Invalidation  `json:"notifications"`
	NextOrder        uint64          `json:"next_order"`
	NextNotification uint64          `json:"next_notification"`
	NextLease        uint64          `json:"next_lease"`
	Dropped          int             `json:"dropped"`
}

const snapshotVersion = 1

// NewVirtiofsCacheCoordinator validates the cache bounds and starts empty.
func NewVirtiofsCacheCoordinator(cfg CacheConfig) (*VirtiofsCacheCoordinator, error) {
	if cfg.MaxEntries <= 0 || cfg.MaxPerDir <= 0 || cfg.MaxNotifications <= 0 || cfg.MaxLeases <= 0 {
		return nil, ErrInvalidConfig
	}
	return &VirtiofsCacheCoordinator{
		cfg:         cfg,
		entries:     make(map[int]*cacheEntryRecord),
		generations: make(map[int]int),
		invalidated: make(map[int]int),
		leases:      make(map[string]Lease),
	}, nil
}

// CreateEntry returns the live entry of an inode or creates a fresh one.
func (c *VirtiofsCacheCoordinator) CreateEntry(inode, parent int, name string) (CacheEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if inode <= 0 || parent < 0 || strings.TrimSpace(name) == "" {
		return CacheEntry{}, ErrInvalidEntry
	}

	if current, ok := c.entries[inode]; ok {
		switch current.entry.State {
		case EntryValid, EntryStale:
			return current.entry, nil
		case EntryInvalidating, EntryInvalid:
			return c.replaceInvalidEntryLocked(current, parent, name)
		default:
			return CacheEntry{}, ErrInvalidState
		}
	}

	if len(c.entries) >= c.cfg.MaxEntries {
		return CacheEntry{}, ErrCapacityExceeded
	}
	if c.directoryEntryCountLocked(parent) >= c.cfg.MaxPerDir {
		return CacheEntry{}, ErrDirLimit
	}

	generation := c.generations[inode] + 1
	if generation <= 0 {
		generation = 1
	}
	c.generations[inode] = generation
	c.nextOrder++
	record := &cacheEntryRecord{
		entry: CacheEntry{
			Inode:      inode,
			Parent:     parent,
			Name:       name,
			Generation: generation,
			State:      EntryValid,
		},
		order: c.nextOrder,
	}
	c.entries[inode] = record
	return record.entry, nil
}

func (c *VirtiofsCacheCoordinator) replaceInvalidEntryLocked(current *cacheEntryRecord, parent int, name string) (CacheEntry, error) {
	if current.entry.Parent != parent && c.directoryEntryCountLocked(parent) >= c.cfg.MaxPerDir {
		return CacheEntry{}, ErrDirLimit
	}

	generation := c.generations[current.entry.Inode] + 1
	if generation <= current.entry.Generation {
		generation = current.entry.Generation + 1
	}
	c.generations[current.entry.Inode] = generation
	c.nextOrder++
	current.entry = CacheEntry{
		Inode:      current.entry.Inode,
		Parent:     parent,
		Name:       name,
		Generation: generation,
		State:      EntryValid,
	}
	current.order = c.nextOrder
	return current.entry, nil
}

func (c *VirtiofsCacheCoordinator) directoryEntryCountLocked(parent int) int {
	count := 0
	for _, record := range c.entries {
		if record.entry.Parent == parent {
			count++
		}
	}
	return count
}

// Lookup returns an entry only when it is live at the requested generation.
func (c *VirtiofsCacheCoordinator) Lookup(inode, generation int) (CacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.entries[inode]
	if !ok {
		return CacheEntry{}, false
	}
	if record.entry.State != EntryValid || record.entry.Generation != generation {
		return CacheEntry{}, false
	}
	return record.entry, true
}

// Entry returns the current entry of an inode regardless of its state.
func (c *VirtiofsCacheCoordinator) Entry(inode int) (CacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.entries[inode]
	if !ok {
		return CacheEntry{}, false
	}
	return record.entry, true
}

// AcquireLease takes a read lease on one valid cache entry.
func (c *VirtiofsCacheCoordinator) AcquireLease(inode int) (Lease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.entries[inode]
	if !ok {
		return Lease{}, ErrEntryNotFound
	}
	if record.entry.State != EntryValid {
		return Lease{}, ErrInvalidState
	}
	if len(c.leases) >= c.cfg.MaxLeases {
		return Lease{}, ErrLeaseLimit
	}

	lease := Lease{
		ID:         c.newLeaseIDLocked(),
		Inode:      inode,
		Generation: record.entry.Generation,
	}
	c.leases[lease.ID] = lease
	record.entry.Leases++
	return lease, nil
}

func (c *VirtiofsCacheCoordinator) newLeaseIDLocked() string {
	for {
		c.nextLease++
		id := fmt.Sprintf("lease-%d", c.nextLease)
		if _, exists := c.leases[id]; !exists {
			return id
		}
	}
}

// ReleaseLease drops one previously acquired lease.
func (c *VirtiofsCacheCoordinator) ReleaseLease(leaseID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	lease, ok := c.leases[leaseID]
	if !ok {
		return ErrLeaseNotFound
	}
	delete(c.leases, leaseID)

	record, ok := c.entries[lease.Inode]
	if ok && record.entry.Generation == lease.Generation && record.entry.Leases > 0 {
		record.entry.Leases--
	}
	return nil
}

// NoteHostChange bumps the generation of an inode after a host side change.
func (c *VirtiofsCacheCoordinator) NoteHostChange(inode int) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if inode <= 0 {
		return 0, ErrInvalidEntry
	}
	record, ok := c.entries[inode]
	if !ok {
		return 0, ErrEntryNotFound
	}

	generation := c.generations[inode]
	if generation < record.entry.Generation {
		generation = record.entry.Generation
	}
	generation++
	c.generations[inode] = generation
	record.entry.Generation = generation
	if record.entry.State == EntryInvalid {
		if generation > c.invalidated[inode] {
			c.invalidated[inode] = generation
		}
	} else {
		record.entry.State = EntryStale
	}
	return generation, nil
}

// DeliverInvalidation queues one invalidation notification from the host.
func (c *VirtiofsCacheCoordinator) DeliverInvalidation(inode, generation int) (Invalidation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if inode <= 0 {
		return Invalidation{}, ErrInvalidEntry
	}
	if generation <= 0 {
		return Invalidation{}, ErrInvalidGeneration
	}

	record, ok := c.entries[inode]
	if !ok {
		return Invalidation{}, ErrEntryNotFound
	}
	if generation > record.entry.Generation {
		return Invalidation{}, ErrGenerationAhead
	}

	if generation < record.entry.Generation {
		notification := Invalidation{
			ID:         c.newNotificationIDLocked(),
			Inode:      inode,
			Generation: generation,
			State:      NoteDropped,
		}
		c.dropped++
		c.notes = append(c.notes, notification)
		return notification, nil
	}

	if c.queuedNotificationCountLocked() >= c.cfg.MaxNotifications {
		return Invalidation{}, ErrQueueFull
	}

	notification := Invalidation{
		ID:         c.newNotificationIDLocked(),
		Inode:      inode,
		Generation: generation,
		State:      NoteQueued,
	}
	c.notes = append(c.notes, notification)
	return notification, nil
}

func (c *VirtiofsCacheCoordinator) queuedNotificationCountLocked() int {
	count := 0
	for i := range c.notes {
		if c.notes[i].State == NoteQueued {
			count++
		}
	}
	return count
}

func (c *VirtiofsCacheCoordinator) newNotificationIDLocked() string {
	for {
		c.nextNotification++
		id := fmt.Sprintf("inv-%d", c.nextNotification)
		if !c.notificationIDExistsLocked(id) {
			return id
		}
	}
}

func (c *VirtiofsCacheCoordinator) notificationIDExistsLocked(id string) bool {
	for i := range c.notes {
		if c.notes[i].ID == id {
			return true
		}
	}
	return false
}

// ApplyInvalidations applies the queued notifications of one inode.
func (c *VirtiofsCacheCoordinator) ApplyInvalidations(inode int) (InvalidationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if inode <= 0 {
		return InvalidationResult{}, ErrInvalidEntry
	}

	record, entryExists := c.entries[inode]
	hadQueued := c.hasQueuedNotificationsLocked(inode)
	if !entryExists && !hadQueued {
		return InvalidationResult{}, ErrEntryNotFound
	}

	result := InvalidationResult{Inode: inode}
	if entryExists {
		result.Generation = record.entry.Generation
		result.State = record.entry.State
	} else {
		result.Generation = c.generations[inode]
	}

	appliedGeneration := false
	for i := range c.notes {
		note := &c.notes[i]
		if note.Inode != inode || note.State != NoteQueued {
			continue
		}

		effective := false
		if entryExists {
			effective = note.Generation == record.entry.Generation &&
				record.entry.State != EntryInvalid &&
				!appliedGeneration
		}
		if effective {
			note.State = NoteApplied
			record.entry.State = EntryInvalid
			if record.entry.Generation > c.invalidated[inode] {
				c.invalidated[inode] = record.entry.Generation
			}
			appliedGeneration = true
			result.Applied++
			continue
		}

		note.State = NoteDropped
		c.dropped++
		result.Dropped++
	}

	if entryExists {
		result.Generation = record.entry.Generation
		result.State = record.entry.State
	}
	return result, nil
}

func (c *VirtiofsCacheCoordinator) hasQueuedNotificationsLocked(inode int) bool {
	for i := range c.notes {
		if c.notes[i].Inode == inode && c.notes[i].State == NoteQueued {
			return true
		}
	}
	return false
}

// PendingInvalidations lists queued notifications in delivery order.
func (c *VirtiofsCacheCoordinator) PendingInvalidations() []Invalidation {
	c.mu.Lock()
	defer c.mu.Unlock()

	pending := make([]Invalidation, 0, c.queuedNotificationCountLocked())
	for i := range c.notes {
		if c.notes[i].State == NoteQueued {
			pending = append(pending, c.notes[i])
		}
	}
	return pending
}

// EvictToSize shrinks the cache while protecting leased entries.
func (c *VirtiofsCacheCoordinator) EvictToSize(target int) ([]int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if target < 0 {
		return nil, ErrInvalidTarget
	}
	if len(c.entries) <= target {
		return []int{}, nil
	}

	candidates := make([]*cacheEntryRecord, 0, len(c.entries))
	for _, record := range c.entries {
		if record.entry.Leases == 0 {
			candidates = append(candidates, record)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		leftRank := evictionRank(candidates[i].entry.State)
		rightRank := evictionRank(candidates[j].entry.State)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		if candidates[i].order != candidates[j].order {
			return candidates[i].order < candidates[j].order
		}
		return candidates[i].entry.Inode < candidates[j].entry.Inode
	})

	evicted := make([]int, 0, len(c.entries)-target)
	for _, record := range candidates {
		if len(c.entries) <= target {
			break
		}
		delete(c.entries, record.entry.Inode)
		evicted = append(evicted, record.entry.Inode)
	}
	if len(c.entries) > target {
		return evicted, ErrNoEvictable
	}
	return evicted, nil
}

func evictionRank(state string) int {
	switch state {
	case EntryInvalid:
		return 0
	case EntryInvalidating:
		return 1
	case EntryStale:
		return 2
	default:
		return 3
	}
}

// Stats reports cache occupancy and dropped notification counters.
func (c *VirtiofsCacheCoordinator) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	stats := CacheStats{
		Entries: len(c.entries),
		Queued:  c.queuedNotificationCountLocked(),
		Leases:  len(c.leases),
		Dropped: c.dropped,
	}
	for _, record := range c.entries {
		switch record.entry.State {
		case EntryValid:
			stats.Valid++
		case EntryStale:
			stats.Stale++
		default:
			stats.Invalid++
		}
	}
	return stats
}

// Snapshot serialises entries, generations, leases and queued notifications.
func (c *VirtiofsCacheCoordinator) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot := cacheSnapshot{
		Version:          snapshotVersion,
		Entries:          make([]snapshotEntry, 0, len(c.entries)),
		Generations:      make(map[int]int, len(c.generations)),
		Invalidated:      make(map[int]int, len(c.invalidated)),
		Leases:           make([]Lease, 0, len(c.leases)),
		Notifications:    make([]Invalidation, len(c.notes)),
		NextOrder:        c.nextOrder,
		NextNotification: c.nextNotification,
		NextLease:        c.nextLease,
		Dropped:          c.dropped,
	}
	for inode, generation := range c.generations {
		snapshot.Generations[inode] = generation
	}
	for inode, generation := range c.invalidated {
		snapshot.Invalidated[inode] = generation
	}
	for _, record := range c.entries {
		snapshot.Entries = append(snapshot.Entries, snapshotEntry{
			Entry: record.entry,
			Order: record.order,
		})
	}
	sort.Slice(snapshot.Entries, func(i, j int) bool {
		if snapshot.Entries[i].Order != snapshot.Entries[j].Order {
			return snapshot.Entries[i].Order < snapshot.Entries[j].Order
		}
		return snapshot.Entries[i].Entry.Inode < snapshot.Entries[j].Entry.Inode
	})
	for _, lease := range c.leases {
		snapshot.Leases = append(snapshot.Leases, lease)
	}
	sort.Slice(snapshot.Leases, func(i, j int) bool { return snapshot.Leases[i].ID < snapshot.Leases[j].ID })
	copy(snapshot.Notifications, c.notes)

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("snapshot encoding failed: %w", err)
	}
	return data, nil
}

// Restore replaces the cache from a snapshot payload.
func (c *VirtiofsCacheCoordinator) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var snapshot cacheSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := c.validateSnapshotLocked(snapshot); err != nil {
		return err
	}

	nextOrder := c.nextOrder
	if snapshot.NextOrder > nextOrder {
		nextOrder = snapshot.NextOrder
	}
	nextNotification := c.nextNotification
	if snapshot.NextNotification > nextNotification {
		nextNotification = snapshot.NextNotification
	}
	nextLease := c.nextLease
	if snapshot.NextLease > nextLease {
		nextLease = snapshot.NextLease
	}
	for _, item := range snapshot.Entries {
		if item.Order > nextOrder {
			nextOrder = item.Order
		}
	}

	generations := make(map[int]int, len(c.generations)+len(snapshot.Generations))
	for inode, generation := range c.generations {
		generations[inode] = generation
	}
	for inode, generation := range snapshot.Generations {
		if generation > generations[inode] {
			generations[inode] = generation
		}
	}
	for _, item := range snapshot.Entries {
		if item.Entry.Generation > generations[item.Entry.Inode] {
			generations[item.Entry.Inode] = item.Entry.Generation
		}
	}
	invalidated := make(map[int]int, len(c.invalidated)+len(snapshot.Invalidated))
	for inode, generation := range c.invalidated {
		invalidated[inode] = generation
	}
	for inode, generation := range snapshot.Invalidated {
		if generation > invalidated[inode] {
			invalidated[inode] = generation
		}
	}
	for _, item := range snapshot.Entries {
		if item.Entry.State == EntryInvalid && item.Entry.Generation > invalidated[item.Entry.Inode] {
			invalidated[item.Entry.Inode] = item.Entry.Generation
		}
	}
	for inode, generation := range invalidated {
		if generation > generations[inode] {
			generations[inode] = generation
		}
	}

	entries := make(map[int]*cacheEntryRecord, len(snapshot.Entries))
	for _, item := range snapshot.Entries {
		record := &cacheEntryRecord{entry: item.Entry, order: item.Order}
		current, hasCurrent := c.entries[item.Entry.Inode]
		if item.Entry.Generation < generations[item.Entry.Inode] {
			if hasCurrent && current.entry.Generation >= generations[item.Entry.Inode] {
				entries[item.Entry.Inode] = cloneEntryRecord(current)
			}
			continue
		}
		if hasCurrent {
			switch {
			case current.entry.Generation > item.Entry.Generation:
				entries[item.Entry.Inode] = cloneEntryRecord(current)
			case current.entry.Generation == item.Entry.Generation:
				entries[item.Entry.Inode] = saferEntryRecord(current, record)
			default:
				entries[item.Entry.Inode] = record
			}
			continue
		}
		entries[item.Entry.Inode] = record
	}
	for inode, record := range entries {
		if record.entry.Generation <= invalidated[inode] && record.entry.State != EntryInvalid {
			record.entry.State = EntryInvalid
		}
	}

	leases := make(map[string]Lease, len(snapshot.Leases))
	for _, lease := range snapshot.Leases {
		leases[lease.ID] = lease
	}
	for inode, record := range entries {
		record.entry.Leases = 0
		for _, lease := range leases {
			if lease.Inode == inode && lease.Generation == record.entry.Generation {
				record.entry.Leases++
			}
		}
	}

	notes := append([]Invalidation(nil), snapshot.Notifications...)
	if err := c.validateMergedStateLocked(entries); err != nil {
		return err
	}

	dropped := c.dropped
	if snapshot.Dropped > dropped {
		dropped = snapshot.Dropped
	}

	c.entries = entries
	c.generations = generations
	c.invalidated = invalidated
	c.leases = leases
	c.notes = notes
	c.nextOrder = nextOrder
	c.nextNotification = nextNotification
	c.nextLease = nextLease
	c.dropped = dropped
	return nil
}

func (c *VirtiofsCacheCoordinator) validateMergedStateLocked(entries map[int]*cacheEntryRecord) error {
	if len(entries) > c.cfg.MaxEntries {
		return badSnapshotf("merged entries exceed capacity")
	}
	perDir := make(map[int]int)
	for _, record := range entries {
		perDir[record.entry.Parent]++
		if perDir[record.entry.Parent] > c.cfg.MaxPerDir {
			return badSnapshotf("merged directory %d exceeds entry limit", record.entry.Parent)
		}
	}
	return nil
}

func (c *VirtiofsCacheCoordinator) validateSnapshotLocked(snapshot cacheSnapshot) error {
	if snapshot.Version != snapshotVersion {
		return badSnapshotf("unsupported snapshot version %d", snapshot.Version)
	}
	if len(snapshot.Entries) > c.cfg.MaxEntries {
		return badSnapshotf("entries exceed capacity")
	}

	generations := make(map[int]int, len(snapshot.Generations))
	for inode, generation := range snapshot.Generations {
		if inode <= 0 || generation <= 0 {
			return badSnapshotf("invalid generation record for inode %d", inode)
		}
		generations[inode] = generation
	}

	entryInodes := make(map[int]struct{}, len(snapshot.Entries))
	perDir := make(map[int]int)
	for _, item := range snapshot.Entries {
		entry := item.Entry
		if entry.Inode <= 0 || entry.Parent < 0 || strings.TrimSpace(entry.Name) == "" {
			return badSnapshotf("invalid entry for inode %d", entry.Inode)
		}
		if entry.Generation <= 0 {
			return badSnapshotf("invalid generation for inode %d", entry.Inode)
		}
		if entry.State != EntryValid && entry.State != EntryStale &&
			entry.State != EntryInvalidating && entry.State != EntryInvalid {
			return badSnapshotf("invalid state %q", entry.State)
		}
		if entry.Leases < 0 {
			return badSnapshotf("invalid lease count for inode %d", entry.Inode)
		}
		if _, duplicate := entryInodes[entry.Inode]; duplicate {
			return badSnapshotf("duplicate entry for inode %d", entry.Inode)
		}
		entryInodes[entry.Inode] = struct{}{}
		perDir[entry.Parent]++
		if perDir[entry.Parent] > c.cfg.MaxPerDir {
			return badSnapshotf("directory %d exceeds entry limit", entry.Parent)
		}
		if generations[entry.Inode] < entry.Generation {
			generations[entry.Inode] = entry.Generation
		}
	}

	for inode, generation := range snapshot.Invalidated {
		if inode <= 0 || generation <= 0 {
			return badSnapshotf("invalid invalidation record for inode %d", inode)
		}
		if generations[inode] < generation {
			return badSnapshotf("invalidated generation for inode %d is ahead", inode)
		}
	}

	if len(snapshot.Leases) > c.cfg.MaxLeases {
		return badSnapshotf("leases exceed capacity")
	}
	leaseIDs := make(map[string]struct{}, len(snapshot.Leases))
	for _, lease := range snapshot.Leases {
		if lease.ID == "" || lease.Inode <= 0 || lease.Generation <= 0 {
			return badSnapshotf("invalid lease record")
		}
		if _, duplicate := leaseIDs[lease.ID]; duplicate {
			return badSnapshotf("duplicate lease id %q", lease.ID)
		}
		leaseIDs[lease.ID] = struct{}{}
		if generation, known := generations[lease.Inode]; !known || lease.Generation > generation {
			return badSnapshotf("lease %q is ahead of inode generation", lease.ID)
		}
	}

	pending := 0
	noteIDs := make(map[string]struct{}, len(snapshot.Notifications))
	for _, note := range snapshot.Notifications {
		if note.ID == "" || note.Inode <= 0 || note.Generation <= 0 {
			return badSnapshotf("invalid notification record")
		}
		if note.State != NoteQueued && note.State != NoteApplied && note.State != NoteDropped {
			return badSnapshotf("invalid notification state %q", note.State)
		}
		if _, duplicate := noteIDs[note.ID]; duplicate {
			return badSnapshotf("duplicate notification id %q", note.ID)
		}
		noteIDs[note.ID] = struct{}{}
		if note.State == NoteQueued {
			pending++
			if pending > c.cfg.MaxNotifications {
				return badSnapshotf("notification queue exceeds capacity")
			}
		}
		if generation, known := generations[note.Inode]; !known || note.Generation > generation {
			return badSnapshotf("notification %q is ahead of inode generation", note.ID)
		}
	}
	if snapshot.Dropped < 0 {
		return badSnapshotf("invalid dropped notification count")
	}
	return nil
}

func badSnapshotf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
}

func cloneEntryRecord(record *cacheEntryRecord) *cacheEntryRecord {
	if record == nil {
		return nil
	}
	clone := *record
	return &clone
}

func saferEntryRecord(current, restored *cacheEntryRecord) *cacheEntryRecord {
	if current.entry.State == restored.entry.State {
		chosen := cloneEntryRecord(current)
		if chosen.order == 0 {
			chosen.order = restored.order
		}
		return chosen
	}
	if stateRank(current.entry.State) > stateRank(restored.entry.State) {
		return cloneEntryRecord(current)
	}
	return cloneEntryRecord(restored)
}

func stateRank(state string) int {
	switch state {
	case EntryInvalid:
		return 3
	case EntryInvalidating:
		return 2
	case EntryStale:
		return 1
	default:
		return 0
	}
}
