package task

import (
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"sync"
)

var (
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
	mu        sync.RWMutex
	cfg       ProfileConfig
	profiles  map[string]*profileRecord
	processes map[int]*processRecord
}

type profileRecord struct {
	profile  Profile
	compiled []compiledRule
}

type compiledRule struct {
	pattern     string
	permissions map[string]struct{}
	isDir       bool
	execTarget  string
	wildcard    bool
	prefix      string
}

type stackFrame struct {
	profile   string
	inherited bool
	logged    bool
}

type processRecord struct {
	frames []stackFrame
}

type snapshotPayload struct {
	Version   int
	Profiles  []snapshotProfile
	Processes []snapshotProcess
}

type snapshotProfile struct {
	Name  string
	Rules []PathRule
	Mode  ProfileMode
	IsHat bool
}

type snapshotProcess struct {
	PID   int
	Stack []snapshotFrame
}

type snapshotFrame struct {
	Profile   string
	Inherited bool
	Logged    bool
}

const snapshotVersion = 1

// NewApparmorProfileWarden builds an empty warden.
func NewApparmorProfileWarden(cfg ProfileConfig) *ApparmorProfileWarden {
	return &ApparmorProfileWarden{
		cfg:       normalizeProfileConfig(cfg),
		profiles:  make(map[string]*profileRecord),
		processes: make(map[int]*processRecord),
	}
}

// LoadProfile validates and stores one profile.
func (w *ApparmorProfileWarden) LoadProfile(p Profile) error {
	if strings.TrimSpace(p.Name) == "" {
		return ErrProfileNameRequired
	}

	mode := p.Mode
	if mode == "" {
		mode = ModeEnforce
	}
	if !validMode(mode) {
		return ErrInvalidMode
	}
	if len(p.Rules) > w.cfg.MaxRulesPerProfile {
		return ErrRuleLimit
	}

	record, err := compileProfile(p.Name, p.Rules, mode, p.IsHat)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.profiles[p.Name]; ok {
		return ErrProfileExists
	}
	if len(w.profiles) >= w.cfg.MaxProfiles {
		return ErrProfileLimit
	}
	w.profiles[p.Name] = record
	return nil
}

// DeleteProfile removes a profile that is neither attached nor referenced.
func (w *ApparmorProfileWarden) DeleteProfile(name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.profiles[name]; !ok {
		return ErrProfileNotFound
	}

	for _, process := range w.processes {
		for _, frame := range process.frames {
			if frame.profile == name {
				return ErrProfileInUse
			}
		}
	}
	for otherName, record := range w.profiles {
		if otherName == name {
			continue
		}
		for _, rule := range record.compiled {
			if rule.execTarget == name {
				return ErrProfileInUse
			}
		}
	}

	delete(w.profiles, name)
	return nil
}

// Attach attaches one loaded profile to a process.
func (w *ApparmorProfileWarden) Attach(pid int, profileName string) (Attachment, error) {
	if pid <= 0 {
		return Attachment{}, ErrInvalidPID
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.profiles[profileName]; !ok {
		return Attachment{}, ErrProfileNotFound
	}
	if process, ok := w.processes[pid]; ok {
		if process.frames[0].profile == profileName {
			return w.attachmentLocked(pid, process), nil
		}
		return Attachment{}, ErrAlreadyAttached
	}

	w.processes[pid] = &processRecord{frames: []stackFrame{{profile: profileName}}}
	return w.attachmentLocked(pid, w.processes[pid]), nil
}

// Detach removes the profile stack of a process.
func (w *ApparmorProfileWarden) Detach(pid int) error {
	if pid <= 0 {
		return ErrInvalidPID
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.processes[pid]; !ok {
		return ErrNotAttached
	}
	delete(w.processes, pid)
	return nil
}

// CurrentAttachment reports the profile stack of a process.
func (w *ApparmorProfileWarden) CurrentAttachment(pid int) (Attachment, error) {
	if pid <= 0 {
		return Attachment{}, ErrInvalidPID
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	process, ok := w.processes[pid]
	if !ok {
		return Attachment{}, ErrNotAttached
	}
	return w.attachmentLocked(pid, process), nil
}

// ExecTransition follows an exec rule of the current profile.
func (w *ApparmorProfileWarden) ExecTransition(pid int, targetPath string) (Attachment, error) {
	if pid <= 0 {
		return Attachment{}, ErrInvalidPID
	}
	if !validTargetPath(targetPath) {
		return Attachment{}, ErrInvalidPath
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	process, ok := w.processes[pid]
	if !ok {
		return Attachment{}, ErrNotAttached
	}
	top := &process.frames[len(process.frames)-1]
	record := w.profiles[top.profile]

	rule, matched := record.execRule(targetPath)
	if !matched {
		if record.profile.Mode == ModeComplain {
			top.inherited = true
			top.logged = true
			return w.attachmentLocked(pid, process), nil
		}
		return Attachment{}, ErrExecDenied
	}
	if rule.execTarget == "" {
		top.inherited = true
		top.logged = false
		return w.attachmentLocked(pid, process), nil
	}

	target, ok := w.profiles[rule.execTarget]
	if !ok || target.profile.IsHat {
		return Attachment{}, ErrTransitionTargetMissing
	}
	process.frames = []stackFrame{{profile: rule.execTarget}}
	return w.attachmentLocked(pid, process), nil
}

// EnterHat pushes a loaded hat profile onto the process stack.
func (w *ApparmorProfileWarden) EnterHat(pid int, hatName string) (Attachment, error) {
	if pid <= 0 {
		return Attachment{}, ErrInvalidPID
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	process, ok := w.processes[pid]
	if !ok {
		return Attachment{}, ErrNotAttached
	}
	if len(process.frames)-1 >= w.cfg.MaxHatDepth {
		return Attachment{}, ErrHatDepth
	}
	record, ok := w.profiles[hatName]
	if !ok || !record.profile.IsHat {
		return Attachment{}, ErrHatNotFound
	}

	process.frames = append(process.frames, stackFrame{profile: hatName})
	return w.attachmentLocked(pid, process), nil
}

// ExitHat pops the current hat and returns to the parent profile.
func (w *ApparmorProfileWarden) ExitHat(pid int) (Attachment, error) {
	if pid <= 0 {
		return Attachment{}, ErrInvalidPID
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	process, ok := w.processes[pid]
	if !ok {
		return Attachment{}, ErrNotAttached
	}
	if len(process.frames) <= 1 {
		return Attachment{}, ErrNoHat
	}
	process.frames = process.frames[:len(process.frames)-1]
	return w.attachmentLocked(pid, process), nil
}

// SetMode switches a profile between complain and enforce.
func (w *ApparmorProfileWarden) SetMode(name string, mode ProfileMode) (ProfileMode, error) {
	if !validMode(mode) {
		return "", ErrInvalidMode
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	record, ok := w.profiles[name]
	if !ok {
		return "", ErrProfileNotFound
	}
	next := *record
	next.profile.Mode = mode
	w.profiles[name] = &next
	return mode, nil
}

// ModeOf reports the current mode of a profile.
func (w *ApparmorProfileWarden) ModeOf(name string) (ProfileMode, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	record, ok := w.profiles[name]
	if !ok {
		return "", ErrProfileNotFound
	}
	return record.profile.Mode, nil
}

// Access evaluates one path permission request for an attached process.
func (w *ApparmorProfileWarden) Access(pid int, targetPath, perm string, isDir bool) (AccessResult, error) {
	if pid <= 0 {
		return AccessResult{}, ErrInvalidPID
	}
	if !validTargetPath(targetPath) {
		return AccessResult{}, ErrInvalidPath
	}
	if !validPermission(perm) {
		return AccessResult{}, ErrInvalidPermission
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	process, ok := w.processes[pid]
	if !ok {
		return AccessResult{}, ErrNotAttached
	}
	top := process.frames[len(process.frames)-1]
	record := w.profiles[top.profile]

	result := AccessResult{
		Profile: record.profile.Name,
		Mode:    record.profile.Mode,
		Perm:    perm,
	}
	matchedRule := ""
	rulePattern := ""
	for _, rule := range record.compiled {
		if !rule.matches(targetPath, isDir) {
			continue
		}
		if matchedRule == "" {
			matchedRule = rule.pattern
		}
		if rule.hasPermission(perm) {
			rulePattern = rule.pattern
			break
		}
	}

	if rulePattern != "" {
		result.Allowed = true
		result.Rule = rulePattern
		result.Reason = "allowed"
		return result, nil
	}
	if record.profile.Mode == ModeComplain {
		result.Allowed = true
		result.Rule = matchedRule
		result.Logged = true
		result.Reason = "complain"
		return result, nil
	}
	result.Rule = matchedRule
	result.Logged = true
	result.Reason = "denied"
	return result, nil
}

// Snapshot serialises profiles and process attachments.
func (w *ApparmorProfileWarden) Snapshot() ([]byte, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	payload := snapshotPayload{
		Version:   snapshotVersion,
		Profiles:  make([]snapshotProfile, 0, len(w.profiles)),
		Processes: make([]snapshotProcess, 0, len(w.processes)),
	}

	names := make([]string, 0, len(w.profiles))
	for name := range w.profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		record := w.profiles[name]
		payload.Profiles = append(payload.Profiles, snapshotProfile{
			Name:  record.profile.Name,
			Rules: copyRules(record.profile.Rules),
			Mode:  record.profile.Mode,
			IsHat: record.profile.IsHat,
		})
	}

	pids := make([]int, 0, len(w.processes))
	for pid := range w.processes {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	for _, pid := range pids {
		process := w.processes[pid]
		stack := make([]snapshotFrame, len(process.frames))
		for i, frame := range process.frames {
			stack[i] = snapshotFrame{
				Profile:   frame.profile,
				Inherited: frame.inherited,
				Logged:    frame.logged,
			}
		}
		payload.Processes = append(payload.Processes, snapshotProcess{PID: pid, Stack: stack})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces profiles and attachments from a snapshot.
func (w *ApparmorProfileWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil || payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if len(payload.Profiles) > w.cfg.MaxProfiles {
		return ErrProfileLimit
	}

	profiles := make(map[string]*profileRecord, len(payload.Profiles))
	for _, snapshot := range payload.Profiles {
		if strings.TrimSpace(snapshot.Name) == "" {
			return ErrBadSnapshot
		}
		if !validMode(snapshot.Mode) {
			return ErrBadSnapshot
		}
		if _, ok := profiles[snapshot.Name]; ok {
			return ErrBadSnapshot
		}
		if len(snapshot.Rules) > w.cfg.MaxRulesPerProfile {
			return ErrRuleLimit
		}
		record, err := compileProfile(snapshot.Name, snapshot.Rules, snapshot.Mode, snapshot.IsHat)
		if err != nil {
			return ErrBadSnapshot
		}
		profiles[snapshot.Name] = record
	}

	processes := make(map[int]*processRecord, len(payload.Processes))
	for _, snapshot := range payload.Processes {
		if snapshot.PID <= 0 {
			return ErrBadSnapshot
		}
		if _, ok := processes[snapshot.PID]; ok {
			return ErrBadSnapshot
		}
		if len(snapshot.Stack) == 0 {
			return ErrBadSnapshot
		}
		if len(snapshot.Stack)-1 > w.cfg.MaxHatDepth {
			return ErrHatDepth
		}

		frames := make([]stackFrame, len(snapshot.Stack))
		for i, frameSnapshot := range snapshot.Stack {
			record, ok := profiles[frameSnapshot.Profile]
			if !ok {
				return ErrBadSnapshot
			}
			if i > 0 && !record.profile.IsHat {
				return ErrBadSnapshot
			}
			frames[i] = stackFrame{
				profile:   frameSnapshot.Profile,
				inherited: frameSnapshot.Inherited,
				logged:    frameSnapshot.Logged,
			}
		}
		processes[snapshot.PID] = &processRecord{frames: frames}
	}

	w.mu.Lock()
	w.profiles = profiles
	w.processes = processes
	w.mu.Unlock()
	return nil
}

func normalizeProfileConfig(cfg ProfileConfig) ProfileConfig {
	if cfg.MaxProfiles <= 0 {
		cfg.MaxProfiles = DefaultMaxProfiles
	}
	if cfg.MaxRulesPerProfile <= 0 {
		cfg.MaxRulesPerProfile = DefaultMaxRulesPerProfile
	}
	if cfg.MaxHatDepth <= 0 {
		cfg.MaxHatDepth = DefaultMaxHatDepth
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	return cfg
}

func validMode(mode ProfileMode) bool {
	return mode == ModeEnforce || mode == ModeComplain
}

func compileProfile(name string, rules []PathRule, mode ProfileMode, isHat bool) (*profileRecord, error) {
	compiled := make([]compiledRule, len(rules))
	for i, rule := range rules {
		next, err := compileRule(rule)
		if err != nil {
			return nil, err
		}
		compiled[i] = next
	}
	return &profileRecord{
		profile: Profile{
			Name:  name,
			Rules: copyRules(rules),
			Mode:  mode,
			IsHat: isHat,
		},
		compiled: compiled,
	}, nil
}

func compileRule(rule PathRule) (compiledRule, error) {
	if len(rule.Permissions) == 0 {
		return compiledRule{}, ErrInvalidRule
	}

	permissions := make(map[string]struct{}, len(rule.Permissions))
	for _, permission := range rule.Permissions {
		if !validPermission(permission) {
			return compiledRule{}, ErrInvalidRule
		}
		permissions[permission] = struct{}{}
	}

	wildcard := false
	prefix := ""
	if strings.Contains(rule.Pattern, "*") {
		if strings.Count(rule.Pattern, "*") != 1 || !strings.HasSuffix(rule.Pattern, "/*") {
			return compiledRule{}, ErrInvalidRule
		}
		prefix = strings.TrimSuffix(rule.Pattern, "/*")
		if prefix == "" || !validCanonicalPath(prefix) {
			return compiledRule{}, ErrInvalidRule
		}
		wildcard = true
	} else if !validCanonicalPath(rule.Pattern) {
		return compiledRule{}, ErrInvalidRule
	}

	if rule.ExecTarget != "" {
		if strings.TrimSpace(rule.ExecTarget) == "" {
			return compiledRule{}, ErrInvalidRule
		}
		if _, ok := permissions["x"]; !ok {
			return compiledRule{}, ErrInvalidRule
		}
	}

	return compiledRule{
		pattern:     rule.Pattern,
		permissions: permissions,
		isDir:       rule.IsDir,
		execTarget:  rule.ExecTarget,
		wildcard:    wildcard,
		prefix:      prefix,
	}, nil
}

func validCanonicalPath(value string) bool {
	return value != "" && path.IsAbs(value) && path.Clean(value) == value
}

func validTargetPath(value string) bool {
	return validCanonicalPath(value) && !strings.Contains(value, "*")
}

func validPermission(permission string) bool {
	switch permission {
	case "r", "w", "x", "m":
		return true
	default:
		return false
	}
}

func copyRules(rules []PathRule) []PathRule {
	if len(rules) == 0 {
		return nil
	}
	copied := make([]PathRule, len(rules))
	for i, rule := range rules {
		copied[i] = rule
		if len(rule.Permissions) != 0 {
			copied[i].Permissions = append([]string(nil), rule.Permissions...)
		}
	}
	return copied
}

func (rule compiledRule) matches(targetPath string, isDir bool) bool {
	if rule.isDir != isDir {
		return false
	}
	if !rule.wildcard {
		return targetPath == rule.pattern
	}
	return targetPath != rule.prefix && strings.HasPrefix(targetPath, rule.prefix+"/")
}

func (rule compiledRule) hasPermission(permission string) bool {
	_, ok := rule.permissions[permission]
	return ok
}

func (record *profileRecord) execRule(targetPath string) (compiledRule, bool) {
	for _, rule := range record.compiled {
		if rule.matches(targetPath, false) && rule.hasPermission("x") {
			return rule, true
		}
	}
	return compiledRule{}, false
}

func (w *ApparmorProfileWarden) attachmentLocked(pid int, process *processRecord) Attachment {
	top := process.frames[len(process.frames)-1]
	record := w.profiles[top.profile]
	return Attachment{
		PID:       pid,
		Profile:   top.profile,
		Mode:      record.profile.Mode,
		HatDepth:  len(process.frames) - 1,
		Inherited: top.inherited,
		Logged:    top.logged,
	}
}
