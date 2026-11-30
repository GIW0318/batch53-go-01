package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidApp         = errors.New("invalid application id")
	ErrAppNotFound        = errors.New("application not found")
	ErrDuplicateComponent = errors.New("duplicate component")
	ErrComponentLimit     = errors.New("component limit exceeded")
	ErrFilterLimit        = errors.New("intent filter limit exceeded")
	ErrPermissionLimit    = errors.New("permission reference limit exceeded")
	ErrUnknownComponent   = errors.New("component not found")
	ErrInvalidPermission  = errors.New("invalid permission name")
	ErrSnapshotTooLarge   = errors.New("snapshot too large")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Component kinds.
const (
	KindActivity = "activity"
	KindService  = "service"
	KindReceiver = "receiver"
	KindProvider = "provider"
)

// Permission protection levels.
const (
	LevelNormal    = "normal"
	LevelDangerous = "dangerous"
	LevelSignature = "signature"
	LevelUndefined = "undefined"
)

// Export reasons reported by ExportedState.
const (
	ReasonExplicit       = "explicit"
	ReasonImplicitFilter = "implicit_filter"
	ReasonNotExported    = "not_exported"
)

// AuditConfig carries the hard limits of one auditor.
type AuditConfig struct {
	MaxComponents     int
	MaxFilters        int
	MaxPermissionRefs int
	MaxSnapshotBytes  int
}

// IntentFilter is one intent filter declared by a component.
type IntentFilter struct {
	Actions    []string
	Categories []string
	Schemes    []string
}

// Component is one manifest component declaration.
type Component struct {
	Name       string
	Kind       string
	Exported   *bool
	Permission string
	Filters    []IntentFilter
}

// PermissionDecl is one permission declaration of the application.
type PermissionDecl struct {
	Name  string
	Level string
}

// AppManifest is the extracted description of one application package.
type AppManifest struct {
	Package     string
	Debuggable  bool
	Components  []Component
	Permissions []PermissionDecl
}

// ManifestSummary reports the parsed sizes of one application.
type ManifestSummary struct {
	Package     string
	Components  int
	Filters     int
	Permissions int
}

// ExportState is the resolved export state of one component.
type ExportState struct {
	Exported bool
	Reason   string
}

// FilterHit is one action and category reachable through a filter.
type FilterHit struct {
	Action   string
	Category string
}

// Exposure is one externally reachable component.
type Exposure struct {
	Component string
	Kind      string
	Entry     string
	Reason    string
}

// ExposureVerdict summarises the exposure surface of one application.
type ExposureVerdict struct {
	App        string
	Total      int
	Exposures  []Exposure
	Debuggable bool
}

// AndroidComponentAuditor keeps registered applications and their exposure.
type AndroidComponentAuditor struct {
	mu   sync.RWMutex
	cfg  AuditConfig
	apps map[string]AppManifest
}

// NewAndroidComponentAuditor builds an empty auditor with the given limits.
func NewAndroidComponentAuditor(cfg AuditConfig) *AndroidComponentAuditor {
	return &AndroidComponentAuditor{cfg: cfg, apps: make(map[string]AppManifest)}
}

// RegisterApplication stores one application manifest.
func (a *AndroidComponentAuditor) RegisterApplication(appID string, manifest AppManifest) error {
	if err := validateAppID(appID, manifest.Package); err != nil {
		return err
	}
	if err := a.checkLimits(manifest); err != nil {
		return err
	}
	if err := checkDuplicateComponents(manifest.Components); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.apps[appID] = cloneManifest(manifest)
	return nil
}

// MergeSplitPackages merges the parts of a split application package.
func (a *AndroidComponentAuditor) MergeSplitPackages(appID string, parts []AppManifest) error {
	if strings.TrimSpace(appID) == "" || len(parts) == 0 {
		return ErrInvalidApp
	}
	merged := AppManifest{Package: parts[0].Package}
	if strings.TrimSpace(merged.Package) == "" {
		return ErrInvalidApp
	}
	compIndex := make(map[string]int)
	permIndex := make(map[string]int)
	for _, part := range parts {
		if part.Package != merged.Package {
			return ErrInvalidApp
		}
		if part.Debuggable {
			merged.Debuggable = true
		}
		for _, comp := range part.Components {
			idx, ok := compIndex[comp.Name]
			if !ok {
				compIndex[comp.Name] = len(merged.Components)
				merged.Components = append(merged.Components, cloneComponent(comp))
				continue
			}
			existing := &merged.Components[idx]
			if existing.Kind == "" {
				existing.Kind = comp.Kind
			}
			if existing.Exported == nil {
				existing.Exported = comp.Exported
			}
			if existing.Permission == "" {
				existing.Permission = comp.Permission
			}
			for _, filter := range comp.Filters {
				if !hasFilter(existing.Filters, filter) {
					existing.Filters = append(existing.Filters, cloneFilter(filter))
				}
			}
		}
		for _, perm := range part.Permissions {
			if _, ok := permIndex[perm.Name]; ok {
				continue
			}
			permIndex[perm.Name] = len(merged.Permissions)
			merged.Permissions = append(merged.Permissions, perm)
		}
	}
	if err := a.checkLimits(merged); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.apps[appID] = merged
	return nil
}

// ParseManifest reports the parsed sizes of one application.
func (a *AndroidComponentAuditor) ParseManifest(appID string) (ManifestSummary, error) {
	a.mu.RLock()
	manifest, ok := a.apps[appID]
	a.mu.RUnlock()
	if !ok {
		return ManifestSummary{}, ErrAppNotFound
	}
	summary := ManifestSummary{Package: manifest.Package, Components: len(manifest.Components), Permissions: len(manifest.Permissions)}
	for _, comp := range manifest.Components {
		summary.Filters += len(comp.Filters)
	}
	return summary, nil
}

// EnumerateComponents lists the components of one application.
func (a *AndroidComponentAuditor) EnumerateComponents(appID string) ([]Component, error) {
	a.mu.RLock()
	manifest, ok := a.apps[appID]
	a.mu.RUnlock()
	if !ok {
		return nil, ErrAppNotFound
	}
	components := make([]Component, len(manifest.Components))
	for i, comp := range manifest.Components {
		components[i] = cloneComponent(comp)
	}
	return components, nil
}

// ExportedState resolves the export state of one component.
func (a *AndroidComponentAuditor) ExportedState(appID, componentName string) (ExportState, error) {
	a.mu.RLock()
	manifest, ok := a.apps[appID]
	a.mu.RUnlock()
	if !ok {
		return ExportState{}, ErrAppNotFound
	}
	comp, found := findComponent(manifest, componentName)
	if !found {
		return ExportState{}, ErrUnknownComponent
	}
	return resolveExportState(comp), nil
}

// CheckPermissionLevel returns the protection level of a referenced permission.
func (a *AndroidComponentAuditor) CheckPermissionLevel(appID, permission string) (string, error) {
	if strings.TrimSpace(permission) == "" {
		return "", ErrInvalidPermission
	}
	a.mu.RLock()
	manifest, ok := a.apps[appID]
	a.mu.RUnlock()
	if !ok {
		return "", ErrAppNotFound
	}
	for _, decl := range manifest.Permissions {
		if decl.Name == permission {
			return decl.Level, nil
		}
	}
	return LevelUndefined, nil
}

// AnalyzeIntentFilters lists the reachable entries of one component.
func (a *AndroidComponentAuditor) AnalyzeIntentFilters(appID, componentName string) ([]FilterHit, error) {
	a.mu.RLock()
	manifest, ok := a.apps[appID]
	a.mu.RUnlock()
	if !ok {
		return nil, ErrAppNotFound
	}
	comp, found := findComponent(manifest, componentName)
	if !found {
		return nil, ErrUnknownComponent
	}
	var hits []FilterHit
	for _, filter := range comp.Filters {
		categories := filter.Categories
		if len(categories) == 0 {
			categories = []string{""}
		}
		for _, action := range filter.Actions {
			for _, category := range categories {
				hits = append(hits, FilterHit{Action: action, Category: category})
			}
		}
	}
	return hits, nil
}

// ExposureVerdict summarises the reachable components of one application.
func (a *AndroidComponentAuditor) ExposureVerdict(appID string) (ExposureVerdict, error) {
	a.mu.RLock()
	manifest, ok := a.apps[appID]
	a.mu.RUnlock()
	if !ok {
		return ExposureVerdict{}, ErrAppNotFound
	}
	verdict := ExposureVerdict{App: appID, Debuggable: manifest.Debuggable}
	levels := make(map[string]string, len(manifest.Permissions))
	for _, decl := range manifest.Permissions {
		levels[decl.Name] = decl.Level
	}
	for _, comp := range manifest.Components {
		state := resolveExportState(comp)
		if !state.Exported {
			continue
		}
		if comp.Permission != "" {
			level := levels[comp.Permission]
			if level == "" {
				level = LevelUndefined
			}
			if level == LevelDangerous || level == LevelSignature {
				continue
			}
		}
		verdict.Exposures = append(verdict.Exposures, Exposure{
			Component: comp.Name,
			Kind:      comp.Kind,
			Entry:     firstAction(comp),
			Reason:    state.Reason,
		})
	}
	verdict.Total = len(verdict.Exposures)
	return verdict, nil
}

// Debuggable reports whether the application was registered as debuggable.
func (a *AndroidComponentAuditor) Debuggable(appID string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	manifest, ok := a.apps[appID]
	return ok && manifest.Debuggable
}

// snapshotPayload is the serialised auditor state.
type snapshotPayload struct {
	Apps map[string]AppManifest `json:"apps"`
}

// ExportSnapshot serialises the whole auditor state.
func (a *AndroidComponentAuditor) ExportSnapshot() ([]byte, error) {
	a.mu.RLock()
	payload := snapshotPayload{Apps: make(map[string]AppManifest, len(a.apps))}
	for id, manifest := range a.apps {
		payload.Apps[id] = cloneManifest(manifest)
	}
	a.mu.RUnlock()
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if a.cfg.MaxSnapshotBytes > 0 && len(data) > a.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *AndroidComponentAuditor) RestoreSnapshot(data []byte) error {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Apps == nil {
		return ErrBadSnapshot
	}
	apps := make(map[string]AppManifest, len(payload.Apps))
	for id, manifest := range payload.Apps {
		if strings.TrimSpace(id) == "" || strings.TrimSpace(manifest.Package) == "" {
			return ErrBadSnapshot
		}
		if err := checkDuplicateComponents(manifest.Components); err != nil {
			return ErrBadSnapshot
		}
		apps[id] = manifest
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.apps = apps
	return nil
}

func validateAppID(appID, pkg string) error {
	if strings.TrimSpace(appID) == "" || strings.TrimSpace(pkg) == "" {
		return ErrInvalidApp
	}
	return nil
}

func (a *AndroidComponentAuditor) checkLimits(manifest AppManifest) error {
	if a.cfg.MaxComponents > 0 && len(manifest.Components) > a.cfg.MaxComponents {
		return ErrComponentLimit
	}
	filters := 0
	permRefs := len(manifest.Permissions)
	for _, comp := range manifest.Components {
		filters += len(comp.Filters)
		if comp.Permission != "" {
			permRefs++
		}
	}
	if a.cfg.MaxFilters > 0 && filters > a.cfg.MaxFilters {
		return ErrFilterLimit
	}
	if a.cfg.MaxPermissionRefs > 0 && permRefs > a.cfg.MaxPermissionRefs {
		return ErrPermissionLimit
	}
	return nil
}

func checkDuplicateComponents(components []Component) error {
	seen := make(map[string]struct{}, len(components))
	for _, comp := range components {
		if _, ok := seen[comp.Name]; ok {
			return ErrDuplicateComponent
		}
		seen[comp.Name] = struct{}{}
	}
	return nil
}

func findComponent(manifest AppManifest, name string) (Component, bool) {
	for _, comp := range manifest.Components {
		if comp.Name == name {
			return comp, true
		}
	}
	return Component{}, false
}

func resolveExportState(comp Component) ExportState {
	if comp.Exported != nil {
		if *comp.Exported {
			return ExportState{Exported: true, Reason: ReasonExplicit}
		}
		return ExportState{Exported: false, Reason: ReasonNotExported}
	}
	if len(comp.Filters) > 0 {
		return ExportState{Exported: true, Reason: ReasonImplicitFilter}
	}
	return ExportState{Exported: false, Reason: ReasonNotExported}
}

func firstAction(comp Component) string {
	for _, filter := range comp.Filters {
		if len(filter.Actions) > 0 {
			return filter.Actions[0]
		}
	}
	return ""
}

func hasFilter(filters []IntentFilter, target IntentFilter) bool {
	for _, filter := range filters {
		if equalStrings(filter.Actions, target.Actions) &&
			equalStrings(filter.Categories, target.Categories) &&
			equalStrings(filter.Schemes, target.Schemes) {
			return true
		}
	}
	return false
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func cloneFilter(filter IntentFilter) IntentFilter {
	return IntentFilter{
		Actions:    append([]string(nil), filter.Actions...),
		Categories: append([]string(nil), filter.Categories...),
		Schemes:    append([]string(nil), filter.Schemes...),
	}
}

func cloneComponent(comp Component) Component {
	cloned := comp
	if comp.Exported != nil {
		value := *comp.Exported
		cloned.Exported = &value
	}
	cloned.Filters = make([]IntentFilter, len(comp.Filters))
	for i, filter := range comp.Filters {
		cloned.Filters[i] = cloneFilter(filter)
	}
	return cloned
}

func cloneManifest(manifest AppManifest) AppManifest {
	cloned := manifest
	cloned.Components = make([]Component, len(manifest.Components))
	for i, comp := range manifest.Components {
		cloned.Components[i] = cloneComponent(comp)
	}
	cloned.Permissions = append([]PermissionDecl(nil), manifest.Permissions...)
	return cloned
}
