package task

import (
	"encoding/json"
	"errors"
	"path"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidPageID      = errors.New("invalid page identifier")
	ErrDuplicatePage      = errors.New("page is already being gated")
	ErrUnknownPage        = errors.New("page not tracked")
	ErrPageLimit          = errors.New("tracked page limit reached")
	ErrInvalidQuietWindow = errors.New("invalid network quiet window")
	ErrTimeRegression     = errors.New("observation time regressed")
	ErrInvalidDelta       = errors.New("invalid mutation delta")
	ErrChangeLimit        = errors.New("mutation budget exceeded")
	ErrReasonRequired     = errors.New("reason required")
	ErrPageTerminal       = errors.New("page already reached a terminal phase")
	ErrBadSnapshot        = errors.New("malformed readiness snapshot")
)

// Readiness phases of one page.
const (
	PhaseLoading      = "loading"
	PhaseNetworkQuiet = "network_quiet"
	PhaseDOMStable    = "dom_stable"
	PhaseHydrated     = "hydrated"
	PhaseReady        = "ready"
	PhaseDegraded     = "degraded"
)

// Defaults applied when the gate configuration leaves a field unset.
const (
	DefaultMaxPages     = 16
	DefaultQuietWindow  = 2 * time.Second
	DefaultStableWindow = time.Second
	DefaultMaxWait      = 30 * time.Second
	DefaultMaxChanges   = 200

	maxIgnoreKinds  = 64
	snapshotVersion = 1
)

// PageConfig overrides the readiness windows of a single page.
type PageConfig struct {
	QuietWindow  time.Duration
	StableWindow time.Duration
	MaxWait      time.Duration
	MaxChanges   int
	IgnoreKinds  []string
}

// GateConfig carries the defaults and the page limit of the gate.
type GateConfig struct {
	MaxPages            int
	DefaultQuietWindow  time.Duration
	DefaultStableWindow time.Duration
	DefaultMaxWait      time.Duration
	DefaultMaxChanges   int
}

// PageState is the tracked readiness state of one page.
type PageState struct {
	PageID         string
	Phase          string
	StartedAt      time.Time
	LastNetwork    time.Time
	LastMutation   time.Time
	HydratedAt     time.Time
	Mutations      int
	NetworkIgnored int
	Hydrated       bool
	Terminal       bool
	Reason         string
	Reached        []string
}

// ReadinessResult is the outcome of a wait or timeout call.
type ReadinessResult struct {
	PageID   string
	Phase    string
	Ready    bool
	Degraded bool
	Reason   string
	Reached  []string
}

// RenderReadinessGate decides when a rendered page may be extracted.
type RenderReadinessGate struct {
	mu    sync.Mutex
	cfg   GateConfig
	now   time.Time
	order []string
	pages map[string]*pageGate
}

type pageGate struct {
	cfg               PageConfig
	state             PageState
	lastNetworkSeen   time.Time
	lastMutationSeen  time.Time
	lastHydrationSeen time.Time
	documentSeen      bool
}

type gateSnapshot struct {
	Version int            `json:"version"`
	Now     time.Time      `json:"now"`
	Order   []string       `json:"order"`
	Pages   []pageSnapshot `json:"pages"`
}

type pageSnapshot struct {
	State             PageState  `json:"state"`
	Config            PageConfig `json:"config"`
	LastNetworkSeen   time.Time  `json:"last_network_seen"`
	LastMutationSeen  time.Time  `json:"last_mutation_seen"`
	LastHydrationSeen time.Time  `json:"last_hydration_seen"`
	DocumentSeen      bool       `json:"document_seen"`
}

// NewRenderReadinessGate builds an empty gate with the given defaults.
func NewRenderReadinessGate(cfg GateConfig) *RenderReadinessGate {
	return &RenderReadinessGate{
		cfg:   normalizeGateConfig(cfg),
		pages: make(map[string]*pageGate),
	}
}

// SetNow injects the clock used by window evaluation.
func (g *RenderReadinessGate) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

// Begin starts readiness tracking for one page.
func (g *RenderReadinessGate) Begin(pageID string, cfg PageConfig) error {
	if strings.TrimSpace(pageID) == "" {
		return ErrInvalidPageID
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.pages[pageID]; exists {
		return ErrDuplicatePage
	}
	if len(g.pages) >= g.cfg.MaxPages {
		return ErrPageLimit
	}

	pageCfg, err := g.normalizePageConfig(cfg)
	if err != nil {
		return err
	}

	startedAt := g.now
	page := &pageGate{
		cfg: pageCfg,
		state: PageState{
			PageID:    pageID,
			Phase:     PhaseLoading,
			StartedAt: startedAt,
		},
		lastNetworkSeen:   startedAt,
		lastMutationSeen:  startedAt,
		lastHydrationSeen: startedAt,
	}
	g.pages[pageID] = page
	g.order = append(g.order, pageID)
	return nil
}

// ObserveNetwork records one network request of a page.
func (g *RenderReadinessGate) ObserveNetwork(pageID, kind string, at time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	page, err := g.lookupLocked(pageID)
	if err != nil {
		return err
	}
	if page.state.Terminal {
		return ErrPageTerminal
	}
	if outOfOrder(page.state.StartedAt, page.lastNetworkSeen, at) {
		return ErrTimeRegression
	}

	page.lastNetworkSeen = at
	normalizedKind := strings.ToLower(strings.TrimSpace(kind))
	isDocument := isDocumentKind(normalizedKind)
	firstDocument := isDocument && !page.documentSeen
	if isDocument {
		page.documentSeen = true
	}

	if !firstDocument && page.ignoresKind(normalizedKind) {
		if page.state.NetworkIgnored < maxInt() {
			page.state.NetworkIgnored++
		}
		g.advanceLocked(page, g.now)
		return nil
	}

	page.state.LastNetwork = at
	g.advanceLocked(page, g.now)
	return nil
}

// ObserveMutation records effective DOM changes of a page.
func (g *RenderReadinessGate) ObserveMutation(pageID string, delta int, at time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	page, err := g.lookupLocked(pageID)
	if err != nil {
		return err
	}
	if page.state.Terminal {
		return ErrPageTerminal
	}
	if delta <= 0 {
		return ErrInvalidDelta
	}
	if outOfOrder(page.state.StartedAt, page.lastMutationSeen, at) {
		return ErrTimeRegression
	}
	if delta > page.cfg.MaxChanges-page.state.Mutations {
		return ErrChangeLimit
	}

	page.state.Mutations += delta
	page.state.LastMutation = at
	page.lastMutationSeen = at
	g.advanceLocked(page, g.now)
	return nil
}

// MarkHydrated records that the single page application finished hydration.
func (g *RenderReadinessGate) MarkHydrated(pageID string, at time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	page, err := g.lookupLocked(pageID)
	if err != nil {
		return err
	}
	if page.state.Terminal {
		return ErrPageTerminal
	}
	if outOfOrder(page.state.StartedAt, page.lastHydrationSeen, at) {
		return ErrTimeRegression
	}

	page.lastHydrationSeen = at
	if !page.state.Hydrated {
		page.state.Hydrated = true
		page.state.HydratedAt = at
	}
	g.advanceLocked(page, g.now)
	return nil
}

// Wait evaluates the readiness of a page against the injected clock.
func (g *RenderReadinessGate) Wait(pageID string) (ReadinessResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	page, err := g.lookupLocked(pageID)
	if err != nil {
		return ReadinessResult{}, err
	}
	if page.state.Terminal {
		return resultFor(page), nil
	}

	now := g.now
	g.advanceLocked(page, now)
	if !page.state.Terminal && !now.Before(page.state.StartedAt.Add(page.cfg.MaxWait)) {
		g.degradeLocked(page, timeoutReason(page.state.Reached))
	}
	return resultFor(page), nil
}

// State reports the tracked state of a page.
func (g *RenderReadinessGate) State(pageID string) (PageState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	page, err := g.lookupLocked(pageID)
	if err != nil {
		return PageState{}, err
	}
	g.advanceLocked(page, g.now)
	return cloneState(page.state), nil
}

// Timeout degrades a page explicitly with a reason.
func (g *RenderReadinessGate) Timeout(pageID, reason string) (ReadinessResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	page, err := g.lookupLocked(pageID)
	if err != nil {
		return ReadinessResult{}, err
	}
	if page.state.Terminal {
		return ReadinessResult{}, ErrPageTerminal
	}
	if strings.TrimSpace(reason) == "" {
		return ReadinessResult{}, ErrReasonRequired
	}

	g.advanceLocked(page, g.now)
	if page.state.Terminal {
		return ReadinessResult{}, ErrPageTerminal
	}
	g.degradeLocked(page, reason)
	return resultFor(page), nil
}

// Query lists every tracked page in start order.
func (g *RenderReadinessGate) Query() []PageState {
	g.mu.Lock()
	defer g.mu.Unlock()

	states := make([]PageState, 0, len(g.order))
	for _, pageID := range g.order {
		page := g.pages[pageID]
		g.advanceLocked(page, g.now)
		states = append(states, cloneState(page.state))
	}
	return states
}

// Snapshot serialises page phases, timers and counters.
func (g *RenderReadinessGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	snap := gateSnapshot{
		Version: snapshotVersion,
		Now:     g.now,
		Order:   append([]string(nil), g.order...),
		Pages:   make([]pageSnapshot, 0, len(g.order)),
	}
	for _, pageID := range g.order {
		page := g.pages[pageID]
		snap.Pages = append(snap.Pages, pageSnapshot{
			State:             cloneState(page.state),
			Config:            clonePageConfig(page.cfg),
			LastNetworkSeen:   page.lastNetworkSeen,
			LastMutationSeen:  page.lastMutationSeen,
			LastHydrationSeen: page.lastHydrationSeen,
			DocumentSeen:      page.documentSeen,
		})
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the gate from a snapshot payload.
func (g *RenderReadinessGate) Restore(data []byte) error {
	var snap gateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	pages, order, err := g.validateSnapshotLocked(snap)
	if err != nil {
		return ErrBadSnapshot
	}
	g.pages = pages
	g.order = order
	g.now = snap.Now
	return nil
}

func normalizeGateConfig(cfg GateConfig) GateConfig {
	if cfg.MaxPages <= 0 {
		cfg.MaxPages = DefaultMaxPages
	}
	if cfg.DefaultQuietWindow <= 0 {
		cfg.DefaultQuietWindow = DefaultQuietWindow
	}
	if cfg.DefaultStableWindow <= 0 {
		cfg.DefaultStableWindow = DefaultStableWindow
	}
	if cfg.DefaultMaxWait <= 0 {
		cfg.DefaultMaxWait = DefaultMaxWait
	}
	if cfg.DefaultMaxChanges <= 0 {
		cfg.DefaultMaxChanges = DefaultMaxChanges
	}
	return cfg
}

func (g *RenderReadinessGate) normalizePageConfig(cfg PageConfig) (PageConfig, error) {
	if cfg.QuietWindow == 0 {
		cfg.QuietWindow = g.cfg.DefaultQuietWindow
	}
	if cfg.StableWindow <= 0 {
		cfg.StableWindow = g.cfg.DefaultStableWindow
	}
	if cfg.MaxWait <= 0 {
		cfg.MaxWait = g.cfg.DefaultMaxWait
	}
	if cfg.MaxChanges <= 0 {
		cfg.MaxChanges = g.cfg.DefaultMaxChanges
	}
	if cfg.QuietWindow < 0 || cfg.QuietWindow > cfg.MaxWait {
		return PageConfig{}, ErrInvalidQuietWindow
	}
	cfg.IgnoreKinds = normalizeIgnoreKinds(cfg.IgnoreKinds)
	return cfg, nil
}

func normalizeIgnoreKinds(kinds []string) []string {
	if len(kinds) == 0 {
		return nil
	}
	limit := len(kinds)
	if limit > maxIgnoreKinds {
		limit = maxIgnoreKinds
	}
	result := make([]string, 0, limit)
	for _, kind := range kinds[:limit] {
		kind = strings.ToLower(strings.TrimSpace(kind))
		if kind != "" {
			result = append(result, kind)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func (p *pageGate) ignoresKind(kind string) bool {
	for _, pattern := range p.cfg.IgnoreKinds {
		if pattern == kind {
			return true
		}
		matched, err := path.Match(pattern, kind)
		if err == nil && matched {
			return true
		}
	}
	return false
}

func (g *RenderReadinessGate) lookupLocked(pageID string) (*pageGate, error) {
	page, ok := g.pages[pageID]
	if !ok {
		return nil, ErrUnknownPage
	}
	return page, nil
}

func (g *RenderReadinessGate) advanceLocked(page *pageGate, now time.Time) {
	state := &page.state
	if state.Terminal {
		return
	}

	quietDeadline := state.StartedAt.Add(page.cfg.QuietWindow)
	if state.LastNetwork.After(state.StartedAt) {
		effectiveDeadline := state.LastNetwork.Add(page.cfg.QuietWindow)
		if effectiveDeadline.After(quietDeadline) {
			quietDeadline = effectiveDeadline
		}
	}
	if !hasPhase(state.Reached, PhaseNetworkQuiet) && !now.Before(quietDeadline) {
		state.Reached = append(state.Reached, PhaseNetworkQuiet)
	}

	if hasPhase(state.Reached, PhaseNetworkQuiet) && !hasPhase(state.Reached, PhaseDOMStable) {
		stableDeadline := state.StartedAt.Add(page.cfg.StableWindow)
		if state.LastMutation.After(state.StartedAt) {
			effectiveDeadline := state.LastMutation.Add(page.cfg.StableWindow)
			if effectiveDeadline.After(stableDeadline) {
				stableDeadline = effectiveDeadline
			}
		}
		if !now.Before(stableDeadline) {
			state.Reached = append(state.Reached, PhaseDOMStable)
		}
	}

	if hasPhase(state.Reached, PhaseDOMStable) && state.Hydrated && !hasPhase(state.Reached, PhaseHydrated) {
		state.Reached = append(state.Reached, PhaseHydrated)
	}

	switch {
	case hasPhase(state.Reached, PhaseHydrated):
		state.Phase = PhaseHydrated
	case hasPhase(state.Reached, PhaseDOMStable):
		state.Phase = PhaseDOMStable
	case hasPhase(state.Reached, PhaseNetworkQuiet):
		state.Phase = PhaseNetworkQuiet
	default:
		state.Phase = PhaseLoading
	}

	if hasPhase(state.Reached, PhaseHydrated) && !now.After(state.StartedAt.Add(page.cfg.MaxWait)) {
		state.Phase = PhaseReady
		state.Terminal = true
		state.Reason = ""
	}
}

func (g *RenderReadinessGate) degradeLocked(page *pageGate, reason string) {
	page.state.Phase = PhaseDegraded
	page.state.Terminal = true
	page.state.Reason = reason
}

func resultFor(page *pageGate) ReadinessResult {
	return ReadinessResult{
		PageID:   page.state.PageID,
		Phase:    page.state.Phase,
		Ready:    page.state.Phase == PhaseReady,
		Degraded: page.state.Phase == PhaseDegraded,
		Reason:   page.state.Reason,
		Reached:  append([]string(nil), page.state.Reached...),
	}
}

func cloneState(state PageState) PageState {
	state.Reached = append([]string(nil), state.Reached...)
	return state
}

func clonePageConfig(cfg PageConfig) PageConfig {
	cfg.IgnoreKinds = append([]string(nil), cfg.IgnoreKinds...)
	return cfg
}

func outOfOrder(startedAt, previous, at time.Time) bool {
	return at.Before(startedAt) || at.Before(previous)
}

func hasPhase(reached []string, phase string) bool {
	for _, item := range reached {
		if item == phase {
			return true
		}
	}
	return false
}

func isDocumentKind(kind string) bool {
	return kind == "document" || kind == "main_document" || kind == "navigation"
}

func timeoutReason(reached []string) string {
	missing := make([]string, 0, 3)
	if !hasPhase(reached, PhaseNetworkQuiet) {
		missing = append(missing, PhaseNetworkQuiet)
	}
	if !hasPhase(reached, PhaseDOMStable) {
		missing = append(missing, PhaseDOMStable)
	}
	if !hasPhase(reached, PhaseHydrated) {
		missing = append(missing, PhaseHydrated)
	}
	if len(missing) == 0 {
		return "maximum wait exceeded"
	}
	return "maximum wait exceeded; missing stages: " + strings.Join(missing, ", ")
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func (g *RenderReadinessGate) validateSnapshotLocked(snap gateSnapshot) (map[string]*pageGate, []string, error) {
	if snap.Version != snapshotVersion || len(snap.Pages) > g.cfg.MaxPages || len(snap.Order) != len(snap.Pages) {
		return nil, nil, ErrBadSnapshot
	}

	pages := make(map[string]*pageGate, len(snap.Pages))
	seen := make(map[string]struct{}, len(snap.Pages))
	for _, item := range snap.Pages {
		state := item.State
		if strings.TrimSpace(state.PageID) == "" {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := seen[state.PageID]; exists {
			return nil, nil, ErrBadSnapshot
		}
		seen[state.PageID] = struct{}{}

		cfg := clonePageConfig(item.Config)
		if !validPageConfig(cfg) {
			return nil, nil, ErrBadSnapshot
		}
		if state.Mutations < 0 || state.Mutations > cfg.MaxChanges || state.NetworkIgnored < 0 {
			return nil, nil, ErrBadSnapshot
		}
		if !validState(state) {
			return nil, nil, ErrBadSnapshot
		}
		if item.LastNetworkSeen.Before(state.StartedAt) ||
			item.LastMutationSeen.Before(state.StartedAt) ||
			item.LastHydrationSeen.Before(state.StartedAt) {
			return nil, nil, ErrBadSnapshot
		}
		if !state.LastNetwork.IsZero() && (state.LastNetwork.Before(state.StartedAt) || state.LastNetwork.After(item.LastNetworkSeen)) {
			return nil, nil, ErrBadSnapshot
		}
		if !state.LastMutation.IsZero() && (state.LastMutation.Before(state.StartedAt) || state.LastMutation.After(item.LastMutationSeen)) {
			return nil, nil, ErrBadSnapshot
		}

		pages[state.PageID] = &pageGate{
			cfg:               cfg,
			state:             cloneState(state),
			lastNetworkSeen:   item.LastNetworkSeen,
			lastMutationSeen:  item.LastMutationSeen,
			lastHydrationSeen: item.LastHydrationSeen,
			documentSeen:      item.DocumentSeen,
		}
	}

	order := make([]string, 0, len(snap.Order))
	for _, pageID := range snap.Order {
		if _, ok := pages[pageID]; !ok {
			return nil, nil, ErrBadSnapshot
		}
		order = append(order, pageID)
	}
	for pageID := range pages {
		if !containsString(order, pageID) {
			return nil, nil, ErrBadSnapshot
		}
	}
	return pages, order, nil
}

func validPageConfig(cfg PageConfig) bool {
	return cfg.QuietWindow > 0 && cfg.QuietWindow <= cfg.MaxWait &&
		cfg.StableWindow > 0 && cfg.MaxWait > 0 && cfg.MaxChanges > 0 &&
		len(cfg.IgnoreKinds) <= maxIgnoreKinds
}

func validState(state PageState) bool {
	prefix := reachedPrefix(state.Phase)
	if prefix == nil {
		return false
	}
	if state.Phase == PhaseReady || state.Phase == PhaseDegraded {
		if !state.Terminal {
			return false
		}
	} else if state.Terminal {
		return false
	}
	if state.Phase == PhaseDegraded {
		if strings.TrimSpace(state.Reason) == "" {
			return false
		}
	} else if state.Reason != "" {
		return false
	}
	if state.Phase == PhaseReady && !state.Hydrated {
		return false
	}
	if state.Hydrated {
		if !state.HydratedAt.IsZero() && state.HydratedAt.Before(state.StartedAt) {
			return false
		}
	} else if !state.HydratedAt.IsZero() {
		return false
	}

	if len(state.Reached) > len(prefix) {
		return false
	}
	for i, phase := range state.Reached {
		if phase != prefix[i] {
			return false
		}
	}
	if state.Phase != PhaseDegraded && len(state.Reached) != len(prefix) {
		return false
	}
	if hasPhase(state.Reached, PhaseHydrated) && !state.Hydrated {
		return false
	}
	return true
}

func reachedPrefix(phase string) []string {
	switch phase {
	case PhaseLoading:
		return []string{}
	case PhaseNetworkQuiet:
		return []string{PhaseNetworkQuiet}
	case PhaseDOMStable:
		return []string{PhaseNetworkQuiet, PhaseDOMStable}
	case PhaseHydrated, PhaseReady:
		return []string{PhaseNetworkQuiet, PhaseDOMStable, PhaseHydrated}
	case PhaseDegraded:
		return []string{PhaseNetworkQuiet, PhaseDOMStable, PhaseHydrated}
	default:
		return nil
	}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
