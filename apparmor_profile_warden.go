package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrProfileNameRequired     = errors.New("profile name required")
	ErrProfileExists           = errors.New("profile already loaded")
	ErrProfileNotFound         = errors.New("profile not found")
	ErrProfileInUse            = errors.New("profile still in use")
	ErrProfileLimit            = errors.New("profile limit reached")
	ErrRuleLimit               = errors.New("profile rule limit reached")
	ErrInvalidRule             = errors.New("invalid profile rule")
	ErrInvalidMode             = errors.New("invalid profile mode")
	ErrInvalidPID              = errors.New("invalid pid")
	ErrAlreadyAttached         = errors.New("process already attached")
	ErrNotAttached             = errors.New("process not attached")
	ErrInvalidPermission       = errors.New("invalid permission")
	ErrInvalidPath             = errors.New("invalid path")
	ErrExecDenied              = errors.New("execution denied by profile")
	ErrTransitionTargetMissing = errors.New("exec transition target not loaded")
	ErrHatNotFound             = errors.New("hat profile not found")
	ErrHatDepth                = errors.New("hat depth exceeded")
	ErrNoHat                   = errors.New("process is not in a hat")
	ErrBadSnapshot             = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge        = errors.New("snapshot payload too large")
)

// ProfileMode selects complain (log only) or enforce (deny) behaviour.
type ProfileMode string

const (
	ModeEnforce  ProfileMode = "enforce"
	ModeComplain ProfileMode = "complain"
)

const (
	DefaultMaxProfiles        = 16
	DefaultMaxRulesPerProfile = 32
	DefaultMaxHatDepth        = 4
	DefaultMaxSnapshotBytes   = 64 * 1024
)

// ProfileConfig bounds profiles, rules, hats and snapshots.
type ProfileConfig struct {
	MaxProfiles        int
	MaxRulesPerProfile int
	MaxHatDepth        int
	MaxSnapshotBytes   int
}

// PathRule grants permissions for one file or directory pattern.
type PathRule struct {
	Pattern     string
	Permissions []string
	IsDir       bool
	ExecTarget  string
}

// Profile is one loaded AppArmor style profile.
type Profile struct {
	Name  string
	Rules []PathRule
	Mode  ProfileMode
	IsHat bool
}

// Attachment is the profile stack of one attached process.
type Attachment struct {
	PID       int
	Profile   string
	Mode      ProfileMode
	HatDepth  int
	Inherited bool
	Logged    bool
}

// AccessResult is the decision for one path permission request.
type AccessResult struct {
	Allowed bool
	Profile string
	Mode    ProfileMode
	Rule    string
	Perm    string
	Logged  bool
	Reason  string
}

// ApparmorProfileWarden manages profiles, attachments, hats and transitions.
type ApparmorProfileWarden struct {
	cfg ProfileConfig
}

// NewApparmorProfileWarden builds an empty warden.
func NewApparmorProfileWarden(cfg ProfileConfig) *ApparmorProfileWarden {
	return &ApparmorProfileWarden{cfg: cfg}
}

// LoadProfile validates and stores one profile.
func (w *ApparmorProfileWarden) LoadProfile(p Profile) error {
	return errNotImplemented
}

// DeleteProfile removes a profile that is neither attached nor referenced.
func (w *ApparmorProfileWarden) DeleteProfile(name string) error {
	return errNotImplemented
}

// Attach attaches one loaded profile to a process.
func (w *ApparmorProfileWarden) Attach(pid int, profileName string) (Attachment, error) {
	return Attachment{}, errNotImplemented
}

// Detach removes the profile stack of a process.
func (w *ApparmorProfileWarden) Detach(pid int) error {
	return errNotImplemented
}

// CurrentAttachment reports the profile stack of a process.
func (w *ApparmorProfileWarden) CurrentAttachment(pid int) (Attachment, error) {
	return Attachment{}, errNotImplemented
}

// ExecTransition follows an exec rule of the current profile.
func (w *ApparmorProfileWarden) ExecTransition(pid int, targetPath string) (Attachment, error) {
	return Attachment{}, errNotImplemented
}

// EnterHat pushes a loaded hat profile onto the process stack.
func (w *ApparmorProfileWarden) EnterHat(pid int, hatName string) (Attachment, error) {
	return Attachment{}, errNotImplemented
}

// ExitHat pops the current hat and returns to the parent profile.
func (w *ApparmorProfileWarden) ExitHat(pid int) (Attachment, error) {
	return Attachment{}, errNotImplemented
}

// SetMode switches a profile between complain and enforce.
func (w *ApparmorProfileWarden) SetMode(name string, mode ProfileMode) (ProfileMode, error) {
	return "", errNotImplemented
}

// ModeOf reports the current mode of a profile.
func (w *ApparmorProfileWarden) ModeOf(name string) (ProfileMode, error) {
	return "", errNotImplemented
}

// Access evaluates one path permission request for an attached process.
func (w *ApparmorProfileWarden) Access(pid int, targetPath, perm string, isDir bool) (AccessResult, error) {
	return AccessResult{}, errNotImplemented
}

// Snapshot serialises profiles and process attachments.
func (w *ApparmorProfileWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces profiles and attachments from a snapshot.
func (w *ApparmorProfileWarden) Restore(data []byte) error {
	return errNotImplemented
}
