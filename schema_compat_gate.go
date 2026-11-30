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
	errInvalidDirection = errors.New("invalid compatibility direction")
	errInvalidField     = errors.New("invalid field")

	ErrInvalidDataset    = errors.New("invalid dataset")
	ErrDatasetExists     = errors.New("dataset already registered")
	ErrUnknownDataset    = errors.New("unknown dataset")
	ErrInvalidVersion    = errors.New("invalid version")
	ErrVersionConflict   = errors.New("version conflict")
	ErrCandidatePending  = errors.New("candidate already pending")
	ErrUnknownVersion    = errors.New("unknown version")
	ErrNotValidated      = errors.New("version not validated")
	ErrIncompatibleRead  = errors.New("read compatibility violated")
	ErrIncompatibleWrite = errors.New("write compatibility violated")
	ErrAliasAmbiguous    = errors.New("alias is ambiguous")
	ErrAliasCycle        = errors.New("alias chain contains a cycle")
	ErrLimitExceeded     = errors.New("limit exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot")
	ErrActiveConflict    = errors.New("snapshot active version conflict")
)

// CompatDirection tells the gate which side of a schema change is being
// judged: new version reading old data, or old writers writing into the new
// version.
type CompatDirection int

const (
	DirectionRead CompatDirection = iota
	DirectionWrite
)

// FieldType is the wire type of one dataset field.
type FieldType int

const (
	TypeInt FieldType = iota
	TypeFloat
	TypeString
)

// VersionStatus is the lifecycle state of a schema version.
type VersionStatus string

const (
	VersionDraft     VersionStatus = "draft"
	VersionValidated VersionStatus = "validated"
	VersionActive    VersionStatus = "active"
	VersionRetired   VersionStatus = "retired"
)

// FieldSpec describes one field of a candidate schema version.
type FieldSpec struct {
	Name     string
	Type     FieldType
	Required bool
	Default  string
	Aliases  []string
}

// SchemaVersion is one immutable entry of a dataset version chain.
type SchemaVersion struct {
	Version string
	Dataset string
	Fields  []FieldSpec
}

// GateLimits bounds the size of a dataset version chain.
type GateLimits struct {
	MaxVersions         int
	MaxFieldsPerVersion int
	MaxAliasesPerField  int
}

// SchemaDiff reports the change between two versions of the same dataset.
type SchemaDiff struct {
	Added         []string
	Removed       []string
	Widened       []string
	Narrowed      []string
	DefaultsAdded []string
}

type versionState struct {
	spec   SchemaVersion
	status VersionStatus
}

type datasetState struct {
	versions map[string]*versionState
	order    []string
	active   string
}

// SchemaCompatGate keeps the per-dataset schema version chains and decides
// whether a candidate can be published.
type SchemaCompatGate struct {
	mu       sync.RWMutex
	limits   GateLimits
	datasets map[string]*datasetState
}

// NewSchemaCompatGate builds an empty gate with the given limits.
func NewSchemaCompatGate(limits GateLimits) *SchemaCompatGate {
	return &SchemaCompatGate{
		limits:   limits,
		datasets: make(map[string]*datasetState),
	}
}

// RegisterDataset creates an empty version chain for a dataset.
func (g *SchemaCompatGate) RegisterDataset(dataset string) error {
	if strings.TrimSpace(dataset) == "" {
		return ErrInvalidDataset
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.datasets == nil {
		g.datasets = make(map[string]*datasetState)
	}
	if _, exists := g.datasets[dataset]; exists {
		return ErrDatasetExists
	}
	g.datasets[dataset] = &datasetState{versions: make(map[string]*versionState)}
	return nil
}

// SubmitCandidate appends a candidate version to the dataset chain and
// returns its version name.
func (g *SchemaCompatGate) SubmitCandidate(v SchemaVersion) (string, error) {
	if strings.TrimSpace(v.Version) == "" {
		return "", ErrInvalidVersion
	}
	candidate := cloneSchemaVersion(v)

	g.mu.Lock()
	defer g.mu.Unlock()

	ds, ok := g.datasets[v.Dataset]
	if !ok {
		return "", ErrUnknownDataset
	}
	if _, exists := ds.versions[candidate.Version]; exists {
		return "", ErrVersionConflict
	}
	if ds.hasPendingCandidate() {
		return "", ErrCandidatePending
	}
	if g.limits.MaxVersions > 0 && len(ds.order) >= g.limits.MaxVersions {
		return "", ErrLimitExceeded
	}
	if g.limits.MaxFieldsPerVersion > 0 && len(candidate.Fields) > g.limits.MaxFieldsPerVersion {
		return "", ErrLimitExceeded
	}
	for _, field := range candidate.Fields {
		if g.limits.MaxAliasesPerField > 0 && len(field.Aliases) > g.limits.MaxAliasesPerField {
			return "", ErrLimitExceeded
		}
	}
	if err := validateFields(candidate.Fields); err != nil {
		return "", err
	}
	if err := validateAliasRules(ds, candidate.Fields); err != nil {
		return "", err
	}

	ds.versions[candidate.Version] = &versionState{
		spec:   candidate,
		status: VersionDraft,
	}
	ds.order = append(ds.order, candidate.Version)
	return candidate.Version, nil
}

// Validate checks a candidate against the currently active version for one
// direction and marks it validated on success.
func (g *SchemaCompatGate) Validate(dataset, version string, dir CompatDirection) error {
	if dir != DirectionRead && dir != DirectionWrite {
		return errInvalidDirection
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return ErrUnknownDataset
	}
	candidate, ok := ds.versions[version]
	if !ok {
		return ErrUnknownVersion
	}
	if candidate.status != VersionDraft && candidate.status != VersionValidated {
		return ErrVersionConflict
	}

	idx := ds.indexOf(version)
	if idx < 0 {
		return ErrUnknownVersion
	}

	if idx == 0 {
		candidate.status = VersionValidated
		return nil
	}

	baselineName := ds.active
	if baselineName == "" || baselineName == version {
		for i := idx - 1; i >= 0; i-- {
			baselineName = ds.order[i]
			break
		}
	}
	baseline, ok := ds.versions[baselineName]
	if !ok {
		candidate.status = VersionValidated
		return nil
	}

	if err := checkCompatibility(ds, baseline, candidate, dir); err != nil {
		return err
	}
	candidate.status = VersionValidated
	return nil
}

// Publish promotes a validated version to active and retires the previous
// active version.
func (g *SchemaCompatGate) Publish(dataset, version string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return ErrUnknownDataset
	}
	candidate, ok := ds.versions[version]
	if !ok {
		return ErrUnknownVersion
	}
	switch candidate.status {
	case VersionDraft:
		return ErrNotValidated
	case VersionValidated:
	default:
		return ErrVersionConflict
	}

	if ds.active != "" && ds.active != version {
		if previous, exists := ds.versions[ds.active]; exists {
			previous.status = VersionRetired
		}
	}
	candidate.status = VersionActive
	ds.active = version
	return nil
}

// Retire moves an active version to retired without promoting another one.
func (g *SchemaCompatGate) Retire(dataset, version string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return ErrUnknownDataset
	}
	v, ok := ds.versions[version]
	if !ok {
		return ErrUnknownVersion
	}
	if v.status != VersionActive || ds.active != version {
		return ErrVersionConflict
	}
	v.status = VersionRetired
	ds.active = ""
	return nil
}

// ActiveVersion reports the version currently receiving writes.
func (g *SchemaCompatGate) ActiveVersion(dataset string) (string, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ds, ok := g.datasets[dataset]
	if !ok || ds.active == "" {
		return "", false
	}
	return ds.active, true
}

// ResolveField maps a historical field name to the canonical name used by the
// requested version.
func (g *SchemaCompatGate) ResolveField(dataset, version, name string) (string, bool, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return "", false, ErrUnknownDataset
	}
	if _, ok := ds.versions[version]; !ok {
		return "", false, ErrUnknownVersion
	}
	return resolveFieldName(ds, version, name)
}

// Compare reports the structural difference between two versions.
func (g *SchemaCompatGate) Compare(dataset, from, to string) (SchemaDiff, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return SchemaDiff{}, ErrUnknownDataset
	}
	fromVersion, ok := ds.versions[from]
	if !ok {
		return SchemaDiff{}, ErrUnknownVersion
	}
	toVersion, ok := ds.versions[to]
	if !ok {
		return SchemaDiff{}, ErrUnknownVersion
	}

	fromFields := fieldsByName(fromVersion.spec.Fields)
	toFields := fieldsByName(toVersion.spec.Fields)
	var diff SchemaDiff

	for name, fromField := range fromFields {
		toField, exists := toFields[name]
		if !exists {
			diff.Removed = append(diff.Removed, name)
			continue
		}
		if fromField.Type != toField.Type {
			if fromField.Type == TypeInt && toField.Type == TypeFloat {
				diff.Widened = append(diff.Widened, name)
			} else {
				diff.Narrowed = append(diff.Narrowed, name)
			}
		}
		if fromField.Default == "" && toField.Default != "" {
			diff.DefaultsAdded = append(diff.DefaultsAdded, name)
		}
	}
	for name, toField := range toFields {
		if _, exists := fromFields[name]; !exists {
			diff.Added = append(diff.Added, name)
			if toField.Default != "" {
				diff.DefaultsAdded = append(diff.DefaultsAdded, name)
			}
		}
	}

	sort.Strings(diff.Added)
	sort.Strings(diff.Removed)
	sort.Strings(diff.Widened)
	sort.Strings(diff.Narrowed)
	sort.Strings(diff.DefaultsAdded)
	return diff, nil
}

// Status reports the lifecycle state of one version.
func (g *SchemaCompatGate) Status(dataset, version string) (VersionStatus, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return "", false
	}
	v, ok := ds.versions[version]
	if !ok {
		return "", false
	}
	return v.status, true
}

// FillDefaults completes a record with the defaults declared by a version.
func (g *SchemaCompatGate) FillDefaults(dataset, version string, record map[string]string) (map[string]string, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return nil, ErrUnknownDataset
	}
	v, ok := ds.versions[version]
	if !ok {
		return nil, ErrUnknownVersion
	}

	out := make(map[string]string, len(record)+len(v.spec.Fields))
	for key, value := range record {
		out[key] = value
	}
	for _, field := range v.spec.Fields {
		if _, exists := out[field.Name]; !exists && field.Default != "" {
			out[field.Name] = field.Default
		}
	}
	for _, field := range v.spec.Fields {
		if !field.Required {
			continue
		}
		value, exists := out[field.Name]
		if !exists || value == "" {
			return nil, ErrIncompatibleWrite
		}
	}
	return out, nil
}

// Versions lists the version names of a dataset in registration order.
func (g *SchemaCompatGate) Versions(dataset string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ds, ok := g.datasets[dataset]
	if !ok {
		return nil
	}
	out := make([]string, len(ds.order))
	copy(out, ds.order)
	return out
}

type snapshotVersion struct {
	Version string        `json:"version"`
	Dataset string        `json:"dataset"`
	Fields  []FieldSpec   `json:"fields"`
	Status  VersionStatus `json:"status"`
}

type snapshotDataset struct {
	Dataset  string            `json:"dataset"`
	Versions []snapshotVersion `json:"versions"`
	Active   string            `json:"active,omitempty"`
}

type snapshotState struct {
	Datasets []snapshotDataset `json:"datasets"`
}

// Snapshot serialises the version chains, aliases and active pointers.
func (g *SchemaCompatGate) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	names := make([]string, 0, len(g.datasets))
	for name := range g.datasets {
		names = append(names, name)
	}
	sort.Strings(names)

	state := snapshotState{Datasets: make([]snapshotDataset, 0, len(names))}
	for _, name := range names {
		ds := g.datasets[name]
		sd := snapshotDataset{
			Dataset:  name,
			Versions: make([]snapshotVersion, 0, len(ds.order)),
			Active:   ds.active,
		}
		for _, versionName := range ds.order {
			v := ds.versions[versionName]
			sd.Versions = append(sd.Versions, snapshotVersion{
				Version: v.spec.Version,
				Dataset: v.spec.Dataset,
				Fields:  cloneFields(v.spec.Fields),
				Status:  v.status,
			})
		}
		state.Datasets = append(state.Datasets, sd)
	}
	return json.Marshal(state)
}

// Restore replaces the gate state from a snapshot payload.
func (g *SchemaCompatGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if state.Datasets == nil {
		return fmt.Errorf("%w: missing datasets", ErrBadSnapshot)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	restored := make(map[string]*datasetState, len(state.Datasets))
	for _, sd := range state.Datasets {
		if strings.TrimSpace(sd.Dataset) == "" {
			return fmt.Errorf("%w: blank dataset", ErrBadSnapshot)
		}
		if _, exists := restored[sd.Dataset]; exists {
			return fmt.Errorf("%w: duplicate dataset %q", ErrBadSnapshot, sd.Dataset)
		}

		ds := &datasetState{versions: make(map[string]*versionState)}
		for _, sv := range sd.Versions {
			if strings.TrimSpace(sv.Version) == "" {
				return fmt.Errorf("%w: blank version", ErrBadSnapshot)
			}
			if _, exists := ds.versions[sv.Version]; exists {
				return fmt.Errorf("%w: duplicate version %q", ErrBadSnapshot, sv.Version)
			}
			if !validStatus(sv.Status) {
				return fmt.Errorf("%w: invalid status %q", ErrBadSnapshot, sv.Status)
			}
			fields := cloneFields(sv.Fields)
			if err := validateFields(fields); err != nil {
				return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
			}
			if err := validateAliasRules(ds, fields); err != nil {
				return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
			}

			datasetName := sv.Dataset
			if datasetName == "" {
				datasetName = sd.Dataset
			}
			if datasetName != sd.Dataset {
				return fmt.Errorf("%w: version %q belongs to another dataset", ErrBadSnapshot, sv.Version)
			}
			spec := SchemaVersion{
				Version: sv.Version,
				Dataset: datasetName,
				Fields:  fields,
			}
			ds.versions[sv.Version] = &versionState{spec: spec, status: sv.Status}
			ds.order = append(ds.order, sv.Version)
		}

		if err := validateRestoredDataset(ds, sd.Active); err != nil {
			return err
		}
		ds.active = sd.Active
		restored[sd.Dataset] = ds
	}

	for name, ds := range restored {
		if ds.active == "" {
			continue
		}
		if current, exists := g.datasets[name]; exists {
			if _, occupied := current.versions[ds.active]; occupied {
				return ErrActiveConflict
			}
		}
	}

	g.datasets = restored
	return nil
}

func validStatus(status VersionStatus) bool {
	switch status {
	case VersionDraft, VersionValidated, VersionActive, VersionRetired:
		return true
	default:
		return false
	}
}

func validateRestoredDataset(ds *datasetState, active string) error {
	activeCount := 0
	pendingCount := 0
	for _, name := range ds.order {
		v := ds.versions[name]
		switch v.status {
		case VersionActive:
			activeCount++
			if name != active {
				return fmt.Errorf("%w: multiple active versions", ErrBadSnapshot)
			}
		case VersionDraft, VersionValidated:
			pendingCount++
		}
	}
	if activeCount > 1 || pendingCount > 1 {
		return fmt.Errorf("%w: inconsistent version lifecycle", ErrBadSnapshot)
	}
	if active == "" {
		if activeCount != 0 {
			return fmt.Errorf("%w: active version has no pointer", ErrBadSnapshot)
		}
		return nil
	}
	v, exists := ds.versions[active]
	if !exists || v.status != VersionActive || activeCount != 1 {
		return fmt.Errorf("%w: invalid active pointer", ErrBadSnapshot)
	}
	return nil
}

func cloneSchemaVersion(v SchemaVersion) SchemaVersion {
	out := v
	out.Fields = cloneFields(v.Fields)
	return out
}

func cloneFields(fields []FieldSpec) []FieldSpec {
	out := make([]FieldSpec, len(fields))
	for i, field := range fields {
		out[i] = field
		if field.Aliases != nil {
			out[i].Aliases = append([]string(nil), field.Aliases...)
		}
	}
	return out
}

func (ds *datasetState) indexOf(version string) int {
	for i, candidate := range ds.order {
		if candidate == version {
			return i
		}
	}
	return -1
}

func (ds *datasetState) hasPendingCandidate() bool {
	for _, name := range ds.order {
		v := ds.versions[name]
		if v.status == VersionDraft || v.status == VersionValidated {
			return true
		}
	}
	return false
}

func validateFields(fields []FieldSpec) error {
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		if strings.TrimSpace(field.Name) == "" {
			return errInvalidField
		}
		if _, exists := seen[field.Name]; exists {
			return errInvalidField
		}
		seen[field.Name] = struct{}{}
		for _, alias := range field.Aliases {
			if strings.TrimSpace(alias) == "" {
				return errInvalidField
			}
		}
	}
	return nil
}

func validateAliasRules(ds *datasetState, fields []FieldSpec) error {
	canonical := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		canonical[field.Name] = struct{}{}
	}

	localOwners := make(map[string]string)
	for _, field := range fields {
		seenAliases := make(map[string]struct{}, len(field.Aliases))
		for _, alias := range field.Aliases {
			if _, seen := seenAliases[alias]; seen {
				continue
			}
			seenAliases[alias] = struct{}{}
			if owner, exists := localOwners[alias]; exists && owner != field.Name {
				return ErrAliasAmbiguous
			}
			localOwners[alias] = field.Name
		}
	}

	edges := make(map[string]string)
	historicalOwners := make(map[string]string)
	for _, versionName := range ds.order {
		version := ds.versions[versionName]
		for _, field := range version.spec.Fields {
			for _, alias := range field.Aliases {
				edges[alias] = field.Name
				historicalOwners[alias] = field.Name
			}
		}
	}
	for alias, owner := range localOwners {
		edges[alias] = owner
	}
	if aliasGraphHasCycle(edges) {
		return ErrAliasCycle
	}

	for alias, owner := range localOwners {
		if _, exists := canonical[alias]; exists && alias != owner {
			return ErrAliasAmbiguous
		}
	}

	for alias, owner := range localOwners {
		oldOwner, exists := historicalOwners[alias]
		if !exists || oldOwner == owner {
			continue
		}
		resolved, ok := followAliasEdges(edges, oldOwner)
		if !ok || resolved != owner {
			return ErrAliasAmbiguous
		}
	}
	return nil
}

func aliasGraphHasCycle(edges map[string]string) bool {
	const (
		_ = iota
		visiting
		visited
	)
	state := make(map[string]int, len(edges))
	var visit func(string) bool
	visit = func(name string) bool {
		switch state[name] {
		case visiting:
			return true
		case visited:
			return false
		}
		state[name] = visiting
		if next, exists := edges[name]; exists {
			if visit(next) {
				return true
			}
		}
		state[name] = visited
		return false
	}
	for name := range edges {
		if visit(name) {
			return true
		}
	}
	return false
}

func followAliasEdges(edges map[string]string, start string) (string, bool) {
	seen := make(map[string]struct{})
	current := start
	for {
		if _, exists := seen[current]; exists {
			return "", false
		}
		seen[current] = struct{}{}
		next, exists := edges[current]
		if !exists {
			return current, true
		}
		current = next
	}
}

func resolveFieldName(ds *datasetState, version, name string) (string, bool, error) {
	target := ds.versions[version]
	canonical := make(map[string]struct{}, len(target.spec.Fields))
	for _, field := range target.spec.Fields {
		canonical[field.Name] = struct{}{}
	}
	if _, ok := canonical[name]; ok {
		return name, true, nil
	}

	targetIndex := ds.indexOf(version)
	aliases := make(map[string]string)
	for i := 0; i <= targetIndex; i++ {
		v := ds.versions[ds.order[i]]
		for _, field := range v.spec.Fields {
			for _, alias := range field.Aliases {
				aliases[alias] = field.Name
			}
		}
	}

	seen := make(map[string]struct{})
	current := name
	for {
		if _, ok := canonical[current]; ok {
			return current, true, nil
		}
		if _, exists := seen[current]; exists {
			return "", false, ErrAliasCycle
		}
		seen[current] = struct{}{}
		next, exists := aliases[current]
		if !exists {
			return "", false, nil
		}
		current = next
	}
}

func fieldsByName(fields []FieldSpec) map[string]FieldSpec {
	out := make(map[string]FieldSpec, len(fields))
	for _, field := range fields {
		out[field.Name] = field
	}
	return out
}

func checkCompatibility(ds *datasetState, baseline, candidate *versionState, dir CompatDirection) error {
	candidateFields := fieldsByName(candidate.spec.Fields)
	mappedCandidate := make(map[string]struct{})

	for _, oldField := range baseline.spec.Fields {
		targetName, resolved, err := resolveFieldName(ds, candidate.spec.Version, oldField.Name)
		if err != nil {
			return err
		}
		newField, exists := candidateFields[targetName]
		if !resolved || !exists {
			if dir == DirectionWrite {
				return ErrIncompatibleWrite
			}
			continue
		}
		mappedCandidate[targetName] = struct{}{}
		if !widensOrSame(oldField.Type, newField.Type) {
			if dir == DirectionRead {
				return ErrIncompatibleRead
			}
			return ErrIncompatibleWrite
		}
	}

	for _, field := range candidate.spec.Fields {
		if _, mapped := mappedCandidate[field.Name]; mapped {
			continue
		}
		if field.Required && field.Default == "" {
			if dir == DirectionRead {
				return ErrIncompatibleRead
			}
			return ErrIncompatibleWrite
		}
	}
	return nil
}

func widensOrSame(from, to FieldType) bool {
	return from == to || (from == TypeInt && to == TypeFloat)
}
