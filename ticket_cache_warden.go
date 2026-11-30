package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidCacheID    = errors.New("invalid cache id")
	ErrInvalidPrincipal  = errors.New("invalid principal")
	ErrCacheExists       = errors.New("cache already exists")
	ErrCacheNotFound     = errors.New("cache not found")
	ErrCacheLimit        = errors.New("cache limit reached")
	ErrInvalidTicket     = errors.New("invalid ticket")
	ErrDuplicateTicket   = errors.New("duplicate ticket")
	ErrTicketLimit       = errors.New("ticket limit reached")
	ErrTicketNotFound    = errors.New("ticket not found")
	ErrTicketExpired     = errors.New("ticket expired")
	ErrTicketMismatch    = errors.New("ticket does not belong to cache")
	ErrNotRenewable      = errors.New("ticket not renewable")
	ErrRenewWindowClosed = errors.New("renewal window closed")
	ErrFlagMismatch      = errors.New("ticket flags do not satisfy request")
	ErrInvalidPurgeLimit = errors.New("invalid purge limit")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds size limit")
)

// Ticket kinds accepted by the cache.
const (
	TicketKindTGT     = "tgt"
	TicketKindService = "service"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxCaches     = 4
	DefaultMaxTickets    = 16
	DefaultPurgeBatch    = 8
	DefaultSnapshotLimit = 64 * 1024
	DefaultRenewWindow   = 5 * time.Minute
	DefaultRenewLease    = 10 * time.Minute
	DefaultMaxLifetime   = 24 * time.Hour
)

// CacheConfig carries the per host limits of the credential cache.
type CacheConfig struct {
	MaxCaches     int
	MaxTickets    int
	PurgeBatch    int
	SnapshotLimit int
	RenewWindow   time.Duration
	RenewLease    time.Duration
	MaxLifetime   time.Duration
}

// Ticket is one credential cache entry.
type Ticket struct {
	ID          string
	CacheID     string
	Principal   string
	Kind        string
	Service     string
	IssuedAt    time.Time
	ExpiresAt   time.Time
	Renewable   bool
	Forwardable bool
	Proxiable   bool
}

// TicketRequest describes the service ticket wanted by the caller.
type TicketRequest struct {
	Service     string
	Forwardable bool
	Proxiable   bool
}

// CacheInfo is the public summary of one credential cache.
type CacheInfo struct {
	CacheID   string
	Principal string
	Tickets   int
	HasTGT    bool
}

type cacheEntry struct {
	cacheID   string
	principal string
	tickets   map[string]Ticket
}

// TicketCacheWarden owns the credential caches of one host.
type TicketCacheWarden struct {
	mu     sync.Mutex
	cfg    CacheConfig
	now    time.Time
	caches map[string]*cacheEntry
}

// NewTicketCacheWarden builds an empty warden.
func NewTicketCacheWarden(cfg CacheConfig) *TicketCacheWarden {
	return &TicketCacheWarden{
		cfg:    normalizeCacheConfig(cfg),
		now:    time.Now(),
		caches: make(map[string]*cacheEntry),
	}
}

func normalizeCacheConfig(cfg CacheConfig) CacheConfig {
	if cfg.MaxCaches <= 0 {
		cfg.MaxCaches = DefaultMaxCaches
	}
	if cfg.MaxTickets <= 0 {
		cfg.MaxTickets = DefaultMaxTickets
	}
	if cfg.PurgeBatch <= 0 {
		cfg.PurgeBatch = DefaultPurgeBatch
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultSnapshotLimit
	}
	if cfg.RenewWindow <= 0 {
		cfg.RenewWindow = DefaultRenewWindow
	}
	if cfg.RenewLease <= 0 {
		cfg.RenewLease = DefaultRenewLease
	}
	if cfg.MaxLifetime <= 0 {
		cfg.MaxLifetime = DefaultMaxLifetime
	}
	return cfg
}

// Config reports the effective limits.
func (w *TicketCacheWarden) Config() CacheConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// SetNow injects the clock used by expiry, renewal and purge.
func (w *TicketCacheWarden) SetNow(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = now
}

// CreateCache registers an empty credential cache for one principal.
func (w *TicketCacheWarden) CreateCache(cacheID, principal string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if strings.TrimSpace(cacheID) == "" {
		return ErrInvalidCacheID
	}
	if strings.TrimSpace(principal) == "" {
		return ErrInvalidPrincipal
	}
	if _, ok := w.caches[cacheID]; ok {
		return ErrCacheExists
	}
	if len(w.caches) >= w.cfg.MaxCaches {
		return ErrCacheLimit
	}

	w.caches[cacheID] = &cacheEntry{
		cacheID:   cacheID,
		principal: principal,
		tickets:   make(map[string]Ticket),
	}
	return nil
}

// DestroyCache removes a cache together with every ticket it holds.
func (w *TicketCacheWarden) DestroyCache(cacheID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.caches[cacheID]; !ok {
		return ErrCacheNotFound
	}
	delete(w.caches, cacheID)
	return nil
}

// CacheInfo reports the summary of one cache.
func (w *TicketCacheWarden) CacheInfo(cacheID string) (CacheInfo, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	c, ok := w.caches[cacheID]
	if !ok {
		return CacheInfo{}, false
	}

	info := CacheInfo{
		CacheID:   c.cacheID,
		Principal: c.principal,
		Tickets:   len(c.tickets),
	}
	for _, ticket := range c.tickets {
		if ticket.Kind == TicketKindTGT {
			info.HasTGT = true
			break
		}
	}
	return info, true
}

// StoreTicket inserts one ticket into a cache.
func (w *TicketCacheWarden) StoreTicket(cacheID string, ticket Ticket) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	c, ok := w.caches[cacheID]
	if !ok {
		return ErrCacheNotFound
	}

	if !validTicketShape(ticket) {
		return ErrInvalidTicket
	}
	if ticket.IssuedAt.IsZero() || ticket.ExpiresAt.IsZero() || !ticket.ExpiresAt.After(ticket.IssuedAt) {
		return ErrInvalidTicket
	}
	if !ticket.ExpiresAt.After(w.now) {
		return ErrTicketExpired
	}

	if strings.TrimSpace(ticket.Principal) == "" {
		ticket.Principal = c.principal
	} else if ticket.Principal != c.principal {
		return ErrTicketMismatch
	}
	if strings.TrimSpace(ticket.CacheID) == "" {
		ticket.CacheID = c.cacheID
	} else if ticket.CacheID != c.cacheID {
		return ErrTicketMismatch
	}

	if _, exists := c.tickets[ticket.ID]; exists {
		return ErrDuplicateTicket
	}
	if len(c.tickets) >= w.cfg.MaxTickets {
		return ErrTicketLimit
	}

	c.tickets[ticket.ID] = ticket
	return nil
}

func validTicketShape(ticket Ticket) bool {
	if strings.TrimSpace(ticket.ID) == "" {
		return false
	}
	switch ticket.Kind {
	case TicketKindTGT:
		return strings.TrimSpace(ticket.Service) == ""
	case TicketKindService:
		return strings.TrimSpace(ticket.Service) != ""
	default:
		return false
	}
}

// GetTicket returns a usable service ticket for the request.
func (w *TicketCacheWarden) GetTicket(cacheID string, req TicketRequest) (Ticket, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	c, ok := w.caches[cacheID]
	if !ok {
		return Ticket{}, ErrCacheNotFound
	}
	if strings.TrimSpace(req.Service) == "" {
		return Ticket{}, ErrTicketNotFound
	}

	now := w.now
	matched := false
	liveMatching := false
	hasUsable := false
	var best Ticket

	for _, ticket := range c.tickets {
		if ticket.Kind != TicketKindService || ticket.Service != req.Service {
			continue
		}
		matched = true
		if !ticket.ExpiresAt.After(now) {
			continue
		}
		liveMatching = true
		if req.Forwardable && !ticket.Forwardable {
			continue
		}
		if req.Proxiable && !ticket.Proxiable {
			continue
		}
		if !hasUsable || ticket.ExpiresAt.Before(best.ExpiresAt) ||
			(ticket.ExpiresAt.Equal(best.ExpiresAt) && ticket.ID < best.ID) {
			best = ticket
			hasUsable = true
		}
	}

	if !matched {
		return Ticket{}, ErrTicketNotFound
	}
	if !hasUsable {
		if liveMatching {
			return Ticket{}, ErrFlagMismatch
		}
		return Ticket{}, ErrTicketExpired
	}
	// The selection is made against the same instant used for the expiry
	// checks; a ticket reaching its deadline cannot be returned as usable.
	if !best.ExpiresAt.After(now) {
		return Ticket{}, ErrTicketExpired
	}
	return best, nil
}

// RenewTicket extends one renewable ticket inside its renewal window.
func (w *TicketCacheWarden) RenewTicket(cacheID, ticketID string) (Ticket, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	c, ok := w.caches[cacheID]
	if !ok {
		return Ticket{}, ErrCacheNotFound
	}
	ticket, ok := c.tickets[ticketID]
	if !ok {
		return Ticket{}, ErrTicketNotFound
	}

	now := w.now
	if !ticket.ExpiresAt.After(now) {
		return Ticket{}, ErrTicketExpired
	}
	if !ticket.Renewable {
		return Ticket{}, ErrNotRenewable
	}
	if now.Before(ticket.ExpiresAt.Add(-w.cfg.RenewWindow)) {
		return Ticket{}, ErrRenewWindowClosed
	}

	newExpiry := now.Add(w.cfg.RenewLease)
	maxExpiry := ticket.IssuedAt.Add(w.cfg.MaxLifetime)
	if newExpiry.After(maxExpiry) {
		return Ticket{}, ErrRenewWindowClosed
	}

	ticket.ExpiresAt = newExpiry
	c.tickets[ticketID] = ticket
	return ticket, nil
}

// RemoveTicket drops one ticket from a cache.
func (w *TicketCacheWarden) RemoveTicket(cacheID, ticketID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	c, ok := w.caches[cacheID]
	if !ok {
		return ErrCacheNotFound
	}
	if _, ok := c.tickets[ticketID]; !ok {
		return ErrTicketNotFound
	}
	delete(c.tickets, ticketID)
	return nil
}

// PurgeExpired removes at most limit expired tickets and reports the count.
func (w *TicketCacheWarden) PurgeExpired(cacheID string, limit int) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if limit <= 0 || limit > w.cfg.PurgeBatch {
		return 0, ErrInvalidPurgeLimit
	}
	c, ok := w.caches[cacheID]
	if !ok {
		return 0, ErrCacheNotFound
	}

	type expiredTicket struct {
		id        string
		expiresAt time.Time
	}
	expired := make([]expiredTicket, 0)
	for id, ticket := range c.tickets {
		if !ticket.ExpiresAt.After(w.now) {
			expired = append(expired, expiredTicket{id: id, expiresAt: ticket.ExpiresAt})
		}
	}
	sort.Slice(expired, func(i, j int) bool {
		if expired[i].expiresAt.Equal(expired[j].expiresAt) {
			return expired[i].id < expired[j].id
		}
		return expired[i].expiresAt.Before(expired[j].expiresAt)
	})
	if len(expired) > limit {
		expired = expired[:limit]
	}
	for _, ticket := range expired {
		delete(c.tickets, ticket.id)
	}
	return len(expired), nil
}

// Lifetime reports the remaining life of one ticket.
func (w *TicketCacheWarden) Lifetime(cacheID, ticketID string) (time.Duration, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	c, ok := w.caches[cacheID]
	if !ok {
		return 0, ErrCacheNotFound
	}
	ticket, ok := c.tickets[ticketID]
	if !ok {
		return 0, ErrTicketNotFound
	}
	return ticket.ExpiresAt.Sub(w.now), nil
}

const snapshotVersion = 1

type snapshotPayload struct {
	Version int             `json:"version"`
	Now     time.Time       `json:"now"`
	Caches  []snapshotCache `json:"caches"`
}

type snapshotCache struct {
	CacheID   string   `json:"cache_id"`
	Principal string   `json:"principal"`
	Tickets   []Ticket `json:"tickets"`
}

// Snapshot exports every cache and ticket.
func (w *TicketCacheWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	cacheIDs := make([]string, 0, len(w.caches))
	for cacheID := range w.caches {
		cacheIDs = append(cacheIDs, cacheID)
	}
	sort.Strings(cacheIDs)

	payload := snapshotPayload{
		Version: snapshotVersion,
		Now:     w.now,
		Caches:  make([]snapshotCache, 0, len(cacheIDs)),
	}
	for _, cacheID := range cacheIDs {
		c := w.caches[cacheID]
		ticketIDs := make([]string, 0, len(c.tickets))
		for ticketID := range c.tickets {
			ticketIDs = append(ticketIDs, ticketID)
		}
		sort.Strings(ticketIDs)

		sc := snapshotCache{
			CacheID:   c.cacheID,
			Principal: c.principal,
			Tickets:   make([]Ticket, 0, len(ticketIDs)),
		}
		for _, ticketID := range ticketIDs {
			sc.Tickets = append(sc.Tickets, c.tickets[ticketID])
		}
		payload.Caches = append(payload.Caches, sc)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > w.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the warden state from a snapshot payload.
func (w *TicketCacheWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if len(data) > w.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var payload snapshotPayload
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if len(payload.Caches) > w.cfg.MaxCaches {
		return ErrSnapshotTooLarge
	}

	caches := make(map[string]*cacheEntry, len(payload.Caches))
	for _, sc := range payload.Caches {
		if strings.TrimSpace(sc.CacheID) == "" || strings.TrimSpace(sc.Principal) == "" {
			return ErrBadSnapshot
		}
		if _, exists := caches[sc.CacheID]; exists {
			return ErrBadSnapshot
		}
		if len(sc.Tickets) > w.cfg.MaxTickets {
			return ErrSnapshotTooLarge
		}

		entry := &cacheEntry{
			cacheID:   sc.CacheID,
			principal: sc.Principal,
			tickets:   make(map[string]Ticket, len(sc.Tickets)),
		}
		for _, ticket := range sc.Tickets {
			if !validTicketShape(ticket) {
				return ErrBadSnapshot
			}
			if ticket.IssuedAt.IsZero() || ticket.ExpiresAt.IsZero() || !ticket.ExpiresAt.After(ticket.IssuedAt) {
				return ErrBadSnapshot
			}
			if ticket.CacheID != sc.CacheID || ticket.Principal != sc.Principal {
				return ErrBadSnapshot
			}
			if _, exists := entry.tickets[ticket.ID]; exists {
				return ErrBadSnapshot
			}
			entry.tickets[ticket.ID] = ticket
		}
		caches[sc.CacheID] = entry
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.caches = caches
	w.now = payload.Now
	return nil
}
