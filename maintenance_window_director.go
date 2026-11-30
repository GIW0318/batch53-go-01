package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// MaintenanceWindowDirector owns the maintenance phase machine and login gate.
type MaintenanceWindowDirector struct {
	cfg DirectorConfig
	now time.Time
}

// NewMaintenanceWindowDirector builds an empty director with the given budgets.
func NewMaintenanceWindowDirector(cfg DirectorConfig) *MaintenanceWindowDirector {
	return &MaintenanceWindowDirector{cfg: cfg}
}

// SetNow injects the clock used by announcements and draining.
func (d *MaintenanceWindowDirector) SetNow(now time.Time) {
}

// Schedule registers a future maintenance window.
func (d *MaintenanceWindowDirector) Schedule(id string, startAt, endAt time.Time) (Window, error) {
	return Window{}, errNotImplemented
}

// Phase reports the current phase of a window.
func (d *MaintenanceWindowDirector) Phase(windowID string) (Phase, error) {
	return "", errNotImplemented
}

// Announce publishes an announcement level and advances to warning.
func (d *MaintenanceWindowDirector) Announce(windowID string, level int) error {
	return errNotImplemented
}

// CloseAdmission closes the login gate for new players.
func (d *MaintenanceWindowDirector) CloseAdmission(windowID string) error {
	return errNotImplemented
}

// Drain waits for online sessions or kicks them at the drain deadline.
func (d *MaintenanceWindowDirector) Drain(windowID string, online int) (DrainResult, error) {
	return DrainResult{}, errNotImplemented
}

// Extend shifts the end time and drain deadline of a window.
func (d *MaintenanceWindowDirector) Extend(windowID string, delta time.Duration) error {
	return errNotImplemented
}

// Open reopens the game after the maintenance window closes.
func (d *MaintenanceWindowDirector) Open(windowID string) error {
	return errNotImplemented
}

// Rollback steps the window back by exactly one phase.
func (d *MaintenanceWindowDirector) Rollback(windowID string) error {
	return errNotImplemented
}

// Query returns one window view by identifier.
func (d *MaintenanceWindowDirector) Query(windowID string) (Window, error) {
	return Window{}, errNotImplemented
}

// Admit applies the login gate for one account.
func (d *MaintenanceWindowDirector) Admit(windowID, accountID string, online bool) error {
	return errNotImplemented
}

// Allow adds one account to the maintenance whitelist.
func (d *MaintenanceWindowDirector) Allow(windowID, accountID string) error {
	return errNotImplemented
}

// History lists the phase transitions of a window.
func (d *MaintenanceWindowDirector) History(windowID string) []Phase {
	return nil
}

// Snapshot serialises phases, times, whitelists and drain progress.
func (d *MaintenanceWindowDirector) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the director from a snapshot payload.
func (d *MaintenanceWindowDirector) Restore(data []byte) error {
	return errNotImplemented
}
