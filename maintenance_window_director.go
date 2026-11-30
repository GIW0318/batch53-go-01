package task

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidWindow        = errors.New("invalid maintenance window")
	ErrDuplicateWindow      = errors.New("duplicate maintenance window")
	ErrWindowLimit          = errors.New("maintenance window limit reached")
	ErrWindowNotFound       = errors.New("maintenance window not found")
	ErrPhaseOrder           = errors.New("operation is not allowed in the current phase")
	ErrInvalidAnnounceLevel = errors.New("invalid announcement level")
	ErrAnnounceOrder        = errors.New("announcement level must increase")
	ErrInvalidExtension     = errors.New("invalid maintenance extension")
	ErrWhitelistLimit       = errors.New("whitelist limit reached")
	ErrRollbackForbidden    = errors.New("rollback is not allowed from this phase")
	ErrAdmissionClosed      = errors.New("login admission is closed")
	ErrBadSnapshot          = errors.New("malformed maintenance snapshot")
)

// Maintenance phases in order.
const (
	PhaseScheduled Phase = "scheduled"
	PhaseWarning   Phase = "warning"
	PhaseClosing   Phase = "closing"
	PhaseDraining  Phase = "draining"
	PhaseClosed    Phase = "closed"
	PhaseOpen      Phase = "open"
)

// Defaults applied to unset configuration fields.
const (
	DefaultMaxWindows        = 4
	DefaultMaxAnnounceLevels = 3
	DefaultDrainTimeout      = 10 * time.Minute
	DefaultMaxWhitelist      = 32
	DefaultMaxPhaseHistory   = 8

	snapshotVersion = 1
)

// Phase is one stage of a maintenance window.
type Phase string

// DirectorConfig carries the window, announcement and drain budgets.
type DirectorConfig struct {
	MaxWindows        int
	MaxAnnounceLevels int
	DrainTimeout      time.Duration
	MaxWhitelist      int
	MaxPhaseHistory   int
}

// Window is one scheduled maintenance window.
type Window struct {
	ID            string
	StartAt       time.Time
	EndAt         time.Time
	Phase         Phase
	DrainDeadline time.Time
	AnnounceLevel int
	Whitelist     []string
	PhaseHistory  []Phase
}

// DrainResult reports whether the drain finished and how many sessions were cut.
type DrainResult struct {
	Done      bool
	Kicked    int
	Remaining int
}

// maintenanceWindow is the mutable, lock-protected state of one window.
type maintenanceWindow struct {
	ID            string    `json:"id"`
	StartAt       time.Time `json:"start_at"`
	EndAt         time.Time `json:"end_at"`
	Phase         Phase     `json:"phase"`
	DrainDeadline time.Time `json:"drain_deadline"`
	AnnounceLevel int       `json:"announce_level"`
	Whitelist     []string  `json:"whitelist"`
	whitelist     map[string]struct{}
	PhaseHistory  []Phase `json:"phase_history"`
}

// snapshotPayload is the on-disk representation of the whole director.
type snapshotPayload struct {
	Version int                  `json:"version"`
	Config  DirectorConfig       `json:"config"`
	Now     time.Time            `json:"now"`
	Windows []*maintenanceWindow `json:"windows"`
}

// MaintenanceWindowDirector owns the maintenance phase machine and login gate.
type MaintenanceWindowDirector struct {
	mu      sync.RWMutex
	cfg     DirectorConfig
	now     time.Time
	windows map[string]*maintenanceWindow
}

// NewMaintenanceWindowDirector builds an empty director with the given budgets.
func NewMaintenanceWindowDirector(cfg DirectorConfig) *MaintenanceWindowDirector {
	if cfg.MaxWindows <= 0 {
		cfg.MaxWindows = DefaultMaxWindows
	}
	if cfg.MaxAnnounceLevels <= 0 {
		cfg.MaxAnnounceLevels = DefaultMaxAnnounceLevels
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = DefaultDrainTimeout
	}
	if cfg.MaxWhitelist <= 0 {
		cfg.MaxWhitelist = DefaultMaxWhitelist
	}
	if cfg.MaxPhaseHistory <= 0 {
		cfg.MaxPhaseHistory = DefaultMaxPhaseHistory
	}
	return &MaintenanceWindowDirector{
		cfg:     cfg,
		windows: make(map[string]*maintenanceWindow),
	}
}

// SetNow injects the clock used by announcements and draining.
func (d *MaintenanceWindowDirector) SetNow(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.now = now
}

func (d *MaintenanceWindowDirector) clock() time.Time {
	if d.now.IsZero() {
		return time.Now()
	}
	return d.now
}

// Schedule registers a future maintenance window.
func (d *MaintenanceWindowDirector) Schedule(id string, startAt, endAt time.Time) (Window, error) {
	if id == "" || id != strings.TrimSpace(id) || !startAt.Before(endAt) {
		return Window{}, ErrInvalidWindow
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, exists := d.windows[id]; exists {
		return Window{}, ErrDuplicateWindow
	}
	if len(d.windows) >= d.cfg.MaxWindows {
		return Window{}, ErrWindowLimit
	}

	window := &maintenanceWindow{
		ID:           id,
		StartAt:      startAt,
		EndAt:        endAt,
		Phase:        PhaseScheduled,
		whitelist:    make(map[string]struct{}),
		PhaseHistory: []Phase{PhaseScheduled},
	}
	d.windows[id] = window
	return window.view(), nil
}

// Phase reports the current phase of a window.
func (d *MaintenanceWindowDirector) Phase(windowID string) (Phase, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return "", err
	}
	return window.Phase, nil
}

// Announce publishes an announcement level and advances to warning.
func (d *MaintenanceWindowDirector) Announce(windowID string, level int) error {
	if level < 1 || level > d.cfg.MaxAnnounceLevels {
		return ErrInvalidAnnounceLevel
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return err
	}
	if window.Phase != PhaseScheduled && window.Phase != PhaseWarning {
		return ErrPhaseOrder
	}
	if !d.clock().Before(window.StartAt) {
		return ErrPhaseOrder
	}
	if level <= window.AnnounceLevel {
		return ErrAnnounceOrder
	}

	window.AnnounceLevel = level
	if window.Phase == PhaseScheduled {
		d.transition(window, PhaseWarning)
	}
	return nil
}

// CloseAdmission closes the login gate for new players.
func (d *MaintenanceWindowDirector) CloseAdmission(windowID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return err
	}
	if window.Phase != PhaseWarning {
		return ErrPhaseOrder
	}
	d.transition(window, PhaseClosing)
	return nil
}

// Drain waits for online sessions or kicks them at the drain deadline.
func (d *MaintenanceWindowDirector) Drain(windowID string, online int) (DrainResult, error) {
	if online < 0 {
		online = 0
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return DrainResult{}, err
	}

	switch window.Phase {
	case PhaseClosing:
		if online == 0 {
			d.transition(window, PhaseClosed)
			return DrainResult{Done: true}, nil
		}
		window.DrainDeadline = d.clock().Add(d.cfg.DrainTimeout)
		d.transition(window, PhaseDraining)
		return DrainResult{Done: false, Remaining: online}, nil

	case PhaseDraining:
		if d.clock().Before(window.DrainDeadline) {
			return DrainResult{Done: false, Remaining: online}, nil
		}
		d.transition(window, PhaseClosed)
		return DrainResult{Done: true, Kicked: online}, nil

	default:
		return DrainResult{}, ErrPhaseOrder
	}
}

// Extend shifts the end time and drain deadline of a window.
func (d *MaintenanceWindowDirector) Extend(windowID string, delta time.Duration) error {
	if delta <= 0 {
		return ErrInvalidExtension
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return err
	}
	if window.Phase == PhaseClosed || window.Phase == PhaseOpen {
		return ErrPhaseOrder
	}

	window.EndAt = window.EndAt.Add(delta)
	if !window.DrainDeadline.IsZero() {
		window.DrainDeadline = window.DrainDeadline.Add(delta)
	}
	return nil
}

// Open reopens the game after the maintenance window closes.
func (d *MaintenanceWindowDirector) Open(windowID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return err
	}
	if window.Phase != PhaseClosed {
		return ErrPhaseOrder
	}
	d.transition(window, PhaseOpen)
	return nil
}

// Rollback steps the window back by exactly one phase.
func (d *MaintenanceWindowDirector) Rollback(windowID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return err
	}

	var previous Phase
	switch window.Phase {
	case PhaseScheduled, PhaseWarning:
		return ErrRollbackForbidden
	case PhaseClosing:
		previous = PhaseWarning
	case PhaseDraining:
		previous = PhaseClosing
	case PhaseClosed:
		previous = PhaseDraining
	case PhaseOpen:
		previous = PhaseClosed
	default:
		return ErrRollbackForbidden
	}

	window.Phase = previous
	d.appendHistory(window, previous)
	return nil
}

// Query returns one window view by identifier.
func (d *MaintenanceWindowDirector) Query(windowID string) (Window, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return Window{}, err
	}
	return window.view(), nil
}

// Admit applies the login gate for one account.
func (d *MaintenanceWindowDirector) Admit(windowID, accountID string, online bool) error {
	d.mu.RLock()
	defer d.mu.RUnlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return err
	}

	switch window.Phase {
	case PhaseScheduled, PhaseWarning, PhaseOpen:
		return nil
	default:
		if online {
			return nil
		}
		if _, allowed := window.whitelist[accountID]; allowed {
			return nil
		}
		return ErrAdmissionClosed
	}
}

// Allow adds one account to the maintenance whitelist.
func (d *MaintenanceWindowDirector) Allow(windowID, accountID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return err
	}
	if _, exists := window.whitelist[accountID]; exists {
		return nil
	}
	if len(window.Whitelist) >= d.cfg.MaxWhitelist {
		return ErrWhitelistLimit
	}
	window.Whitelist = append(window.Whitelist, accountID)
	window.whitelist[accountID] = struct{}{}
	return nil
}

// History lists the phase transitions of a window.
func (d *MaintenanceWindowDirector) History(windowID string) []Phase {
	d.mu.RLock()
	defer d.mu.RUnlock()

	window, err := d.lookup(windowID)
	if err != nil {
		return nil
	}
	return append([]Phase(nil), window.PhaseHistory...)
}

// Snapshot serialises phases, times, whitelists and drain progress.
func (d *MaintenanceWindowDirector) Snapshot() ([]byte, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	payload := snapshotPayload{
		Version: snapshotVersion,
		Config:  d.cfg,
		Now:     d.now,
		Windows: make([]*maintenanceWindow, 0, len(d.windows)),
	}
	for _, window := range d.windows {
		payload.Windows = append(payload.Windows, window.clone())
	}

	data, err := json.Marshal(&payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the director from a snapshot payload.
func (d *MaintenanceWindowDirector) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || len(payload.Windows) > payload.Config.MaxWindows {
		return ErrBadSnapshot
	}

	windows := make(map[string]*maintenanceWindow, len(payload.Windows))
	for _, window := range payload.Windows {
		if window == nil || window.ID == "" || !window.StartAt.Before(window.EndAt) {
			return ErrBadSnapshot
		}
		if !validPhase(window.Phase) {
			return ErrBadSnapshot
		}
		if _, duplicate := windows[window.ID]; duplicate {
			return ErrBadSnapshot
		}
		if len(window.Whitelist) > payload.Config.MaxWhitelist {
			return ErrBadSnapshot
		}
		if len(window.PhaseHistory) > payload.Config.MaxPhaseHistory {
			return ErrBadSnapshot
		}
		window.whitelist = make(map[string]struct{}, len(window.Whitelist))
		for _, accountID := range window.Whitelist {
			if accountID == "" {
				return ErrBadSnapshot
			}
			window.whitelist[accountID] = struct{}{}
		}
		if window.PhaseHistory == nil {
			window.PhaseHistory = []Phase{window.Phase}
		}
		windows[window.ID] = window
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg = payload.Config
	d.now = payload.Now
	d.windows = windows
	return nil
}

func (d *MaintenanceWindowDirector) lookup(windowID string) (*maintenanceWindow, error) {
	window, ok := d.windows[windowID]
	if !ok {
		return nil, ErrWindowNotFound
	}
	return window, nil
}

func (d *MaintenanceWindowDirector) transition(window *maintenanceWindow, next Phase) {
	window.Phase = next
	d.appendHistory(window, next)
}

func (d *MaintenanceWindowDirector) appendHistory(window *maintenanceWindow, phase Phase) {
	window.PhaseHistory = append(window.PhaseHistory, phase)
	if len(window.PhaseHistory) > d.cfg.MaxPhaseHistory {
		window.PhaseHistory = append([]Phase(nil), window.PhaseHistory[len(window.PhaseHistory)-d.cfg.MaxPhaseHistory:]...)
	}
}

func (w *maintenanceWindow) view() Window {
	return Window{
		ID:            w.ID,
		StartAt:       w.StartAt,
		EndAt:         w.EndAt,
		Phase:         w.Phase,
		DrainDeadline: w.DrainDeadline,
		AnnounceLevel: w.AnnounceLevel,
		Whitelist:     append([]string(nil), w.Whitelist...),
		PhaseHistory:  append([]Phase(nil), w.PhaseHistory...),
	}
}

func (w *maintenanceWindow) clone() *maintenanceWindow {
	copyWindow := *w
	copyWindow.Whitelist = append([]string(nil), w.Whitelist...)
	copyWindow.PhaseHistory = append([]Phase(nil), w.PhaseHistory...)
	copyWindow.whitelist = nil
	return &copyWindow
}

func validPhase(phase Phase) bool {
	switch phase {
	case PhaseScheduled, PhaseWarning, PhaseClosing, PhaseDraining, PhaseClosed, PhaseOpen:
		return true
	default:
		return false
	}
}
