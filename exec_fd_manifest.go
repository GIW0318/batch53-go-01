package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidManifest  = errors.New("invalid descriptor manifest")
	ErrServiceExists    = errors.New("service manifest already registered")
	ErrServiceNotFound  = errors.New("service manifest not found")
	ErrManifestCapacity = errors.New("descriptor manifest entry limit reached")
	ErrVersionConflict  = errors.New("descriptor manifest version conflict")
	ErrSensitiveHandle  = errors.New("sensitive descriptor must not be inherited")
	ErrInvalidInstance  = errors.New("invalid service instance")
	ErrInstanceLimit    = errors.New("service instance limit reached")
	ErrLeakedHandle     = errors.New("unlisted descriptor survived the exec")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Descriptor kinds understood by the manifest.
const (
	KindStdio     = "stdio"
	KindListen    = "listen"
	KindFile      = "file"
	KindPipe      = "pipe"
	KindEphemeral = "ephemeral"
)

// Defaults used when the guard configuration leaves a limit unset.
const (
	DefaultMaxEntriesPerService   = 8
	DefaultMaxInstancesPerService = 4
)

// GuardConfig carries the per service limits.
type GuardConfig struct {
	MaxEntriesPerService   int
	MaxInstancesPerService int
}

// Handle is one open descriptor seen before or after an exec.
type Handle struct {
	FD        int
	Kind      string
	Target    string
	Sensitive bool
}

// ServiceManifest lists what a service may keep across an exec.
type ServiceManifest struct {
	Service    string
	AllowKinds []string
	AllowFDs   []int
	DenyFDs    []int
	Version    int
}

// ExecPlan is the descriptor settlement computed before an exec.
type ExecPlan struct {
	Service         string
	ManifestVersion int
	Kept            []int
	Closed          []int
	Blocked         []int
}

// VerifyResult reports the post exec verification of one instance.
type VerifyResult struct {
	Service  string
	Instance string
	Leaked   []int
	Verified bool
}

// Issue is one recorded manifest violation.
type Issue struct {
	Service string
	FD      int
	Reason  string
}

// Stats summarizes the manifest and verification counters.
type Stats struct {
	Services int
	Verified int
	Blocked  int
	Issues   int
}

// ExecFdManifest keeps the service manifests and the instance ledger.
type ExecFdManifest struct {
	mu        sync.RWMutex
	cfg       GuardConfig
	services  map[string]ServiceManifest
	instances map[string]map[string]struct{}
	issues    []Issue
	verified  int
	blocked   int
}

// NewExecFdManifest builds an empty descriptor manifest set.
func NewExecFdManifest(cfg GuardConfig) *ExecFdManifest {
	if cfg.MaxEntriesPerService <= 0 {
		cfg.MaxEntriesPerService = DefaultMaxEntriesPerService
	}
	if cfg.MaxInstancesPerService <= 0 {
		cfg.MaxInstancesPerService = DefaultMaxInstancesPerService
	}
	return &ExecFdManifest{
		cfg:       cfg,
		services:  make(map[string]ServiceManifest),
		instances: make(map[string]map[string]struct{}),
	}
}

func manifestEntries(spec ServiceManifest) int {
	return len(spec.AllowKinds) + len(spec.AllowFDs) + len(spec.DenyFDs)
}

func validateManifest(spec ServiceManifest) error {
	if strings.TrimSpace(spec.Service) == "" {
		return ErrInvalidManifest
	}
	for _, fd := range spec.AllowFDs {
		if fd < 0 {
			return ErrInvalidManifest
		}
	}
	for _, fd := range spec.DenyFDs {
		if fd < 0 {
			return ErrInvalidManifest
		}
	}
	return nil
}

func copyManifest(spec ServiceManifest) ServiceManifest {
	out := spec
	out.AllowKinds = append([]string(nil), spec.AllowKinds...)
	out.AllowFDs = append([]int(nil), spec.AllowFDs...)
	out.DenyFDs = append([]int(nil), spec.DenyFDs...)
	return out
}

// RegisterService adds a manifest and assigns version one.
func (m *ExecFdManifest) RegisterService(spec ServiceManifest) (int, error) {
	if err := validateManifest(spec); err != nil {
		return 0, err
	}
	if manifestEntries(spec) > m.cfg.MaxEntriesPerService {
		return 0, ErrManifestCapacity
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.services[spec.Service]; exists {
		return 0, ErrServiceExists
	}
	spec.Version = 1
	m.services[spec.Service] = copyManifest(spec)
	return 1, nil
}

// UpdateManifest replaces a manifest when the expected version matches.
func (m *ExecFdManifest) UpdateManifest(spec ServiceManifest, expectedVersion int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.services[spec.Service]
	if !exists {
		return 0, ErrServiceNotFound
	}
	if expectedVersion != current.Version {
		return 0, ErrVersionConflict
	}
	if err := validateManifest(spec); err != nil {
		return 0, err
	}
	if manifestEntries(spec) > m.cfg.MaxEntriesPerService {
		return 0, ErrManifestCapacity
	}
	spec.Version = current.Version + 1
	m.services[spec.Service] = copyManifest(spec)
	return spec.Version, nil
}

// settle computes the kept, closed and blocked descriptors for one handle set.
func settle(spec ServiceManifest, handles []Handle) (kept, closed, blocked []int) {
	allowFDs := make(map[int]struct{}, len(spec.AllowFDs))
	for _, fd := range spec.AllowFDs {
		allowFDs[fd] = struct{}{}
	}
	denyFDs := make(map[int]struct{}, len(spec.DenyFDs))
	for _, fd := range spec.DenyFDs {
		denyFDs[fd] = struct{}{}
	}
	allowKinds := make(map[string]struct{}, len(spec.AllowKinds))
	for _, kind := range spec.AllowKinds {
		allowKinds[kind] = struct{}{}
	}

	seen := make(map[int]struct{}, len(handles))
	for _, h := range handles {
		if _, dup := seen[h.FD]; dup {
			continue
		}
		seen[h.FD] = struct{}{}

		if h.Sensitive {
			blocked = append(blocked, h.FD)
			continue
		}
		keep := false
		switch {
		case h.Kind == KindStdio:
			keep = true
		case matchesSet(denyFDs, h.FD):
			keep = false
		case matchesSet(allowFDs, h.FD):
			keep = true
		default:
			_, kindAllowed := allowKinds[h.Kind]
			keep = kindAllowed
		}
		if keep {
			kept = append(kept, h.FD)
		} else {
			closed = append(closed, h.FD)
		}
	}
	sort.Ints(kept)
	sort.Ints(closed)
	sort.Ints(blocked)
	return kept, closed, blocked
}

func matchesSet(set map[int]struct{}, fd int) bool {
	_, ok := set[fd]
	return ok
}

// ComputeInherited returns the descriptor numbers the service may keep.
func (m *ExecFdManifest) ComputeInherited(service string, handles []Handle) ([]int, error) {
	m.mu.RLock()
	spec, exists := m.services[service]
	m.mu.RUnlock()
	if !exists {
		return nil, ErrServiceNotFound
	}
	kept, _, blocked := settle(spec, handles)
	if len(blocked) > 0 {
		return nil, ErrSensitiveHandle
	}
	return kept, nil
}

// CheckBeforeExec settles the inherited, closed and blocked descriptors.
func (m *ExecFdManifest) CheckBeforeExec(service string, handles []Handle) (ExecPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	spec, exists := m.services[service]
	if !exists {
		return ExecPlan{}, ErrServiceNotFound
	}
	kept, closed, blocked := settle(spec, handles)
	plan := ExecPlan{
		Service:         service,
		ManifestVersion: spec.Version,
		Kept:            kept,
		Closed:          closed,
		Blocked:         blocked,
	}
	if len(blocked) > 0 {
		for _, fd := range blocked {
			m.issues = append(m.issues, Issue{Service: service, FD: fd, Reason: "sensitive descriptor blocked before exec"})
		}
		m.blocked++
		return plan, ErrSensitiveHandle
	}
	return plan, nil
}

// CloseUnlisted returns the descriptor numbers that must be closed.
func (m *ExecFdManifest) CloseUnlisted(service string, handles []Handle) ([]int, error) {
	m.mu.RLock()
	spec, exists := m.services[service]
	m.mu.RUnlock()
	if !exists {
		return nil, ErrServiceNotFound
	}
	_, closed, blocked := settle(spec, handles)
	if len(blocked) > 0 {
		return nil, ErrSensitiveHandle
	}
	return closed, nil
}

// VerifyAfterExec checks that no unlisted descriptor survived the exec.
func (m *ExecFdManifest) VerifyAfterExec(service, instance string, survivors []Handle) (VerifyResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	spec, exists := m.services[service]
	if !exists {
		return VerifyResult{}, ErrServiceNotFound
	}
	running := m.instances[service]
	if _, active := running[instance]; !active {
		return VerifyResult{}, ErrInvalidInstance
	}
	_, closed, blocked := settle(spec, survivors)
	leaked := append(closed, blocked...)
	sort.Ints(leaked)
	result := VerifyResult{Service: service, Instance: instance, Leaked: leaked}
	if len(leaked) > 0 {
		for _, fd := range leaked {
			m.issues = append(m.issues, Issue{Service: service, FD: fd, Reason: "unlisted descriptor survived the exec"})
		}
		m.blocked++
		return result, ErrLeakedHandle
	}
	result.Verified = true
	m.verified++
	return result, nil
}

// BeginInstance accounts for one starting instance of a service.
func (m *ExecFdManifest) BeginInstance(service, instance string) error {
	if strings.TrimSpace(instance) == "" {
		return ErrInvalidInstance
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.services[service]; !exists {
		return ErrServiceNotFound
	}
	running := m.instances[service]
	if running == nil {
		running = make(map[string]struct{})
		m.instances[service] = running
	}
	if _, active := running[instance]; active {
		return ErrInvalidInstance
	}
	if len(running) >= m.cfg.MaxInstancesPerService {
		return ErrInstanceLimit
	}
	running[instance] = struct{}{}
	return nil
}

// EndInstance releases one running instance of a service.
func (m *ExecFdManifest) EndInstance(service, instance string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.services[service]; !exists {
		return ErrServiceNotFound
	}
	running := m.instances[service]
	if _, active := running[instance]; !active {
		return ErrInvalidInstance
	}
	delete(running, instance)
	return nil
}

// Manifest returns a copy of the current manifest of a service.
func (m *ExecFdManifest) Manifest(service string) (ServiceManifest, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	spec, exists := m.services[service]
	if !exists {
		return ServiceManifest{}, false
	}
	return copyManifest(spec), true
}

// Issues lists the recorded manifest violations in insertion order.
func (m *ExecFdManifest) Issues() []Issue {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]Issue(nil), m.issues...)
}

// Stats reports the manifest and verification counters.
func (m *ExecFdManifest) Stats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return Stats{
		Services: len(m.services),
		Verified: m.verified,
		Blocked:  m.blocked,
		Issues:   len(m.issues),
	}
}

type snapshotState struct {
	Services  map[string]ServiceManifest `json:"services"`
	Instances map[string][]string        `json:"instances"`
	Issues    []Issue                    `json:"issues"`
	Verified  int                        `json:"verified"`
	Blocked   int                        `json:"blocked"`
}

// Snapshot serialises the manifests and the instance ledger.
func (m *ExecFdManifest) Snapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state := snapshotState{
		Services:  make(map[string]ServiceManifest, len(m.services)),
		Instances: make(map[string][]string, len(m.instances)),
		Issues:    append([]Issue(nil), m.issues...),
		Verified:  m.verified,
		Blocked:   m.blocked,
	}
	for name, spec := range m.services {
		state.Services[name] = copyManifest(spec)
	}
	for service, running := range m.instances {
		names := make([]string, 0, len(running))
		for instance := range running {
			names = append(names, instance)
		}
		sort.Strings(names)
		state.Instances[service] = names
	}
	return json.Marshal(state)
}

// Restore replaces the manifest set from a snapshot payload.
func (m *ExecFdManifest) Restore(data []byte) error {
	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil {
		return ErrBadSnapshot
	}
	if state.Services == nil {
		state.Services = map[string]ServiceManifest{}
	}
	if state.Instances == nil {
		state.Instances = map[string][]string{}
	}

	services := make(map[string]ServiceManifest, len(state.Services))
	for name, spec := range state.Services {
		if name != spec.Service || spec.Version < 1 {
			return ErrBadSnapshot
		}
		if err := validateManifest(spec); err != nil {
			return ErrBadSnapshot
		}
		if manifestEntries(spec) > m.cfg.MaxEntriesPerService {
			return ErrBadSnapshot
		}
		services[name] = copyManifest(spec)
	}
	instances := make(map[string]map[string]struct{}, len(state.Instances))
	for service, names := range state.Instances {
		if _, exists := services[service]; !exists {
			return ErrBadSnapshot
		}
		if len(names) > m.cfg.MaxInstancesPerService {
			return ErrBadSnapshot
		}
		running := make(map[string]struct{}, len(names))
		for _, instance := range names {
			if strings.TrimSpace(instance) == "" {
				return ErrBadSnapshot
			}
			if _, dup := running[instance]; dup {
				return ErrBadSnapshot
			}
			running[instance] = struct{}{}
		}
		instances[service] = running
	}
	if state.Verified < 0 || state.Blocked < 0 {
		return ErrBadSnapshot
	}
	issues := append([]Issue(nil), state.Issues...)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.services = services
	m.instances = instances
	m.issues = issues
	m.verified = state.Verified
	m.blocked = state.Blocked
	return nil
}
