package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidManager  = errors.New("invalid manager name")
	ErrInvalidObject   = errors.New("invalid object name")
	ErrEmptyMerge      = errors.New("merge carries no fields")
	ErrObjectNotFound  = errors.New("object not found")
	ErrVersionConflict = errors.New("object version conflict")
	ErrNotOwner        = errors.New("manager does not own the field")
	ErrLimitExceeded   = errors.New("ownership table limit reached")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Merge outcomes of one submission.
const (
	MergeApplied  = "applied"
	MergeConflict = "conflict"
	MergePending  = "pending"
)

// FieldRef addresses one scalar, list element or map key.
type FieldRef struct {
	Path string
	Key  string
}

// MergeRequest is one manager submission against an object version.
type MergeRequest struct {
	Manager     string
	Object      string
	BaseVersion int64
	Force       bool
	Scalar      map[string]string
	List        map[string]map[string]string
	Map         map[string]map[string]string
}

// DesiredState is the expected content used by Compare.
type DesiredState struct {
	Scalar map[string]string
	List   map[string]map[string]string
	Map    map[string]map[string]string
}

// Conflict records one field owned by another manager.
type Conflict struct {
	Field       FieldRef
	Owner       string
	RequestedBy string
}

// Takeover records one forced ownership transfer.
type Takeover struct {
	Field FieldRef
	From  string
	To    string
}

// MergeResult reports the outcome of one merge.
type MergeResult struct {
	State     string
	Version   int64
	Changed   bool
	Conflicts []Conflict
	Takeovers []Takeover
}

// FieldDiff is one difference between actual and desired content.
type FieldDiff struct {
	Field       FieldRef
	Actual      string
	Desired     string
	OnlyActual  bool
	OnlyDesired bool
}

// MergerConfig carries ownership table limits.
type MergerConfig struct {
	MaxManagersPerObject int
	MaxFieldsPerManager  int
	MaxConflicts         int
}

type fieldValue struct {
	value string
	owner string
}

type objectState struct {
	version   int64
	fields    map[FieldRef]fieldValue
	managers  map[string]map[FieldRef]struct{}
	conflicts []Conflict
}

// FieldOwnershipMerger applies manager submissions with field ownership.
type FieldOwnershipMerger struct {
	cfg     MergerConfig
	mu      sync.RWMutex
	objects map[string]*objectState
}

const snapshotFormat = "field-ownership-merger"
const snapshotRevision = 1

type snapshotPayload struct {
	Format   string           `json:"format"`
	Revision int              `json:"revision"`
	Checksum string           `json:"checksum"`
	Objects  []snapshotObject `json:"objects"`
}

type snapshotObject struct {
	Name      string          `json:"name"`
	Version   int64           `json:"version"`
	Managers  []string        `json:"managers"`
	Fields    []snapshotField `json:"fields"`
	Conflicts []Conflict      `json:"conflicts"`
}

type snapshotField struct {
	Path  string `json:"path"`
	Key   string `json:"key"`
	Value string `json:"value"`
	Owner string `json:"owner"`
}

type pendingField struct {
	ref   FieldRef
	value string
}

// NewFieldOwnershipMerger builds an empty merger.
func NewFieldOwnershipMerger(cfg MergerConfig) *FieldOwnershipMerger {
	return &FieldOwnershipMerger{
		cfg:     cfg,
		objects: make(map[string]*objectState),
	}
}

// Merge applies one manager submission to an object.
func (m *FieldOwnershipMerger) Merge(req MergeRequest) (MergeResult, error) {
	if strings.TrimSpace(req.Manager) == "" {
		return MergeResult{}, ErrInvalidManager
	}
	if strings.TrimSpace(req.Object) == "" {
		return MergeResult{}, ErrInvalidObject
	}
	fields := requestedFields(req)
	if len(fields) == 0 {
		return MergeResult{}, ErrEmptyMerge
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objects == nil {
		m.objects = make(map[string]*objectState)
	}

	obj, ok := m.objects[req.Object]
	if !ok {
		if req.BaseVersion != 0 {
			return MergeResult{State: MergePending, Version: 0}, ErrVersionConflict
		}
		if err := m.checkNewObjectLimits(fields); err != nil {
			return MergeResult{}, err
		}

		obj = &objectState{
			version:  1,
			fields:   make(map[FieldRef]fieldValue, len(fields)),
			managers: make(map[string]map[FieldRef]struct{}),
		}
		for _, field := range fields {
			obj.fields[field.ref] = fieldValue{value: field.value, owner: req.Manager}
		}
		obj.rebuildManagers()
		m.objects[req.Object] = obj
		return MergeResult{
			State:   MergeApplied,
			Version: obj.version,
			Changed: true,
		}, nil
	}

	if req.BaseVersion != obj.version {
		return MergeResult{State: MergePending, Version: obj.version}, ErrVersionConflict
	}

	var conflicts []Conflict
	if !req.Force {
		for _, field := range fields {
			current, exists := obj.fields[field.ref]
			if exists && current.owner != "" && current.owner != req.Manager {
				conflicts = append(conflicts, Conflict{
					Field:       field.ref,
					Owner:       current.owner,
					RequestedBy: req.Manager,
				})
			}
		}
	}
	if len(conflicts) > 0 {
		conflicts = obj.recordConflicts(conflicts, m.cfg.MaxConflicts)
		return MergeResult{
			State:     MergeConflict,
			Version:   obj.version,
			Changed:   false,
			Conflicts: conflicts,
		}, nil
	}

	if err := m.checkMergeLimits(obj, req.Manager, fields); err != nil {
		return MergeResult{}, err
	}

	changed := false
	takeovers := make([]Takeover, 0)
	for _, field := range fields {
		current, exists := obj.fields[field.ref]
		if exists {
			if current.owner != "" && current.owner != req.Manager {
				takeovers = append(takeovers, Takeover{
					Field: field.ref,
					From:  current.owner,
					To:    req.Manager,
				})
			}
			if current.value != field.value {
				changed = true
			}
			current.value = field.value
			current.owner = req.Manager
			obj.fields[field.ref] = current
			continue
		}

		obj.fields[field.ref] = fieldValue{value: field.value, owner: req.Manager}
		changed = true
	}
	obj.rebuildManagers()
	if changed {
		obj.version++
	}

	return MergeResult{
		State:     MergeApplied,
		Version:   obj.version,
		Changed:   changed,
		Takeovers: takeovers,
	}, nil
}

// FieldOwner returns the manager owning one field.
func (m *FieldOwnershipMerger) FieldOwner(object, path, key string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	obj, ok := m.objects[object]
	if !ok {
		return "", false
	}
	field, ok := obj.fields[FieldRef{Path: path, Key: key}]
	if !ok || field.owner == "" {
		return "", false
	}
	return field.owner, true
}

// Value returns one field value of an object.
func (m *FieldOwnershipMerger) Value(object, path, key string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	obj, ok := m.objects[object]
	if !ok {
		return "", false
	}
	field, ok := obj.fields[FieldRef{Path: path, Key: key}]
	if !ok {
		return "", false
	}
	return field.value, true
}

// Transfer moves one field from its current owner to another manager.
func (m *FieldOwnershipMerger) Transfer(object, from, to string, field FieldRef) error {
	if strings.TrimSpace(object) == "" {
		return ErrInvalidObject
	}
	if strings.TrimSpace(from) == "" || strings.TrimSpace(to) == "" {
		return ErrInvalidManager
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	obj, ok := m.objects[object]
	if !ok {
		return ErrObjectNotFound
	}
	current, ok := obj.fields[field]
	if !ok || current.owner != from {
		return ErrNotOwner
	}
	if from == to {
		return nil
	}
	if err := m.checkTransferLimits(obj, from, to); err != nil {
		return err
	}
	current.owner = to
	obj.fields[field] = current
	obj.rebuildManagers()
	return nil
}

// ForceTakeover records one forced ownership change.
func (m *FieldOwnershipMerger) ForceTakeover(object, manager string, field FieldRef) error {
	if strings.TrimSpace(object) == "" {
		return ErrInvalidObject
	}
	if strings.TrimSpace(manager) == "" {
		return ErrInvalidManager
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	obj, ok := m.objects[object]
	if !ok {
		return ErrObjectNotFound
	}
	current, ok := obj.fields[field]
	if !ok {
		return ErrNotOwner
	}
	if current.owner == manager {
		return nil
	}
	if err := m.checkTransferLimits(obj, current.owner, manager); err != nil {
		return err
	}
	current.owner = manager
	obj.fields[field] = current
	obj.rebuildManagers()
	return nil
}

// RemoveManager releases the fields exclusively owned by a manager.
func (m *FieldOwnershipMerger) RemoveManager(object, manager string) ([]FieldRef, error) {
	if strings.TrimSpace(object) == "" {
		return nil, ErrInvalidObject
	}
	if strings.TrimSpace(manager) == "" {
		return nil, ErrInvalidManager
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	obj, ok := m.objects[object]
	if !ok {
		return nil, ErrObjectNotFound
	}
	released := make([]FieldRef, 0)
	for field, current := range obj.fields {
		if current.owner != manager {
			continue
		}
		current.owner = ""
		obj.fields[field] = current
		released = append(released, field)
	}
	sortFieldRefs(released)
	obj.rebuildManagers()
	return released, nil
}

// Compare reports the differences between an object and a desired state.
func (m *FieldOwnershipMerger) Compare(object string, desired DesiredState) ([]FieldDiff, error) {
	if strings.TrimSpace(object) == "" {
		return nil, ErrInvalidObject
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	obj, ok := m.objects[object]
	if !ok {
		return nil, ErrObjectNotFound
	}

	actual := make(map[FieldRef]string, len(obj.fields))
	for field, current := range obj.fields {
		actual[field] = current.value
	}
	wanted := desiredFields(desired)

	keys := make([]FieldRef, 0, len(actual)+len(wanted))
	seen := make(map[FieldRef]struct{}, len(actual)+len(wanted))
	for field := range actual {
		seen[field] = struct{}{}
		keys = append(keys, field)
	}
	for field := range wanted {
		if _, exists := seen[field]; exists {
			continue
		}
		seen[field] = struct{}{}
		keys = append(keys, field)
	}
	sortFieldRefs(keys)

	diffs := make([]FieldDiff, 0)
	for _, field := range keys {
		actualValue, hasActual := actual[field]
		desiredValue, hasDesired := wanted[field]
		if hasActual && hasDesired && actualValue == desiredValue {
			continue
		}
		diffs = append(diffs, FieldDiff{
			Field:       field,
			Actual:      actualValue,
			Desired:     desiredValue,
			OnlyActual:  hasActual && !hasDesired,
			OnlyDesired: !hasActual && hasDesired,
		})
	}
	return diffs, nil
}

// Conflicts returns the most recent conflict records kept for an object.
func (m *FieldOwnershipMerger) Conflicts(object string) ([]Conflict, error) {
	if strings.TrimSpace(object) == "" {
		return nil, ErrInvalidObject
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	obj, ok := m.objects[object]
	if !ok {
		return nil, ErrObjectNotFound
	}
	return append([]Conflict(nil), obj.conflicts...), nil
}

// Version returns the current version of an object.
func (m *FieldOwnershipMerger) Version(object string) (int64, error) {
	if strings.TrimSpace(object) == "" {
		return 0, ErrInvalidObject
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	obj, ok := m.objects[object]
	if !ok {
		return 0, ErrObjectNotFound
	}
	return obj.version, nil
}

// Snapshot serialises objects, ownership and versions.
func (m *FieldOwnershipMerger) Snapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.objects))
	for name := range m.objects {
		names = append(names, name)
	}
	sort.Strings(names)

	payload := snapshotPayload{
		Format:   snapshotFormat,
		Revision: snapshotRevision,
		Objects:  make([]snapshotObject, 0, len(names)),
	}
	for _, name := range names {
		obj := m.objects[name]
		managers := make([]string, 0, len(obj.managers))
		for manager := range obj.managers {
			managers = append(managers, manager)
		}
		sort.Strings(managers)

		fields := make([]snapshotField, 0, len(obj.fields))
		for field, current := range obj.fields {
			fields = append(fields, snapshotField{
				Path:  field.Path,
				Key:   field.Key,
				Value: current.value,
				Owner: current.owner,
			})
		}
		sort.Slice(fields, func(i, j int) bool {
			return fieldRefLess(
				FieldRef{Path: fields[i].Path, Key: fields[i].Key},
				FieldRef{Path: fields[j].Path, Key: fields[j].Key},
			)
		})

		payload.Objects = append(payload.Objects, snapshotObject{
			Name:      name,
			Version:   obj.version,
			Managers:  managers,
			Fields:    fields,
			Conflicts: append([]Conflict(nil), obj.conflicts...),
		})
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	payload.Checksum = snapshotChecksum(body)
	return json.Marshal(payload)
}

// Restore replaces the merger state from a snapshot payload.
func (m *FieldOwnershipMerger) Restore(data []byte) error {
	payload := snapshotPayload{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if payload.Format != snapshotFormat || payload.Revision != snapshotRevision || payload.Objects == nil || payload.Checksum == "" {
		return ErrBadSnapshot
	}
	checksum := payload.Checksum
	payload.Checksum = ""
	body, err := json.Marshal(payload)
	if err != nil || snapshotChecksum(body) != checksum {
		return ErrBadSnapshot
	}

	objects := make(map[string]*objectState, len(payload.Objects))
	for _, saved := range payload.Objects {
		if strings.TrimSpace(saved.Name) == "" || saved.Version < 1 {
			return ErrBadSnapshot
		}
		if _, exists := objects[saved.Name]; exists {
			return ErrBadSnapshot
		}

		obj := &objectState{
			version:   saved.Version,
			fields:    make(map[FieldRef]fieldValue, len(saved.Fields)),
			managers:  make(map[string]map[FieldRef]struct{}, len(saved.Managers)),
			conflicts: append([]Conflict(nil), saved.Conflicts...),
		}
		for _, manager := range saved.Managers {
			if strings.TrimSpace(manager) == "" {
				return ErrBadSnapshot
			}
			if _, exists := obj.managers[manager]; exists {
				return ErrBadSnapshot
			}
			obj.managers[manager] = make(map[FieldRef]struct{})
		}
		for _, savedField := range saved.Fields {
			field := FieldRef{Path: savedField.Path, Key: savedField.Key}
			if _, exists := obj.fields[field]; exists {
				return ErrBadSnapshot
			}
			if savedField.Owner != "" {
				ownedFields, exists := obj.managers[savedField.Owner]
				if !exists {
					return ErrBadSnapshot
				}
				ownedFields[field] = struct{}{}
			}
			obj.fields[field] = fieldValue{value: savedField.Value, owner: savedField.Owner}
		}
		for _, ownedFields := range obj.managers {
			if len(ownedFields) == 0 {
				return ErrBadSnapshot
			}
		}
		if len(obj.fields) == 0 {
			return ErrBadSnapshot
		}
		if m.exceedsObjectLimits(obj) || m.exceedsConflictLimit(len(obj.conflicts)) {
			return ErrBadSnapshot
		}
		objects[saved.Name] = obj
	}

	m.mu.Lock()
	m.objects = objects
	m.mu.Unlock()
	return nil
}

func requestedFields(req MergeRequest) []pendingField {
	fields := make(map[FieldRef]string)
	for path, value := range req.Scalar {
		fields[FieldRef{Path: path}] = value
	}
	for path, elements := range req.List {
		for key, value := range elements {
			fields[FieldRef{Path: path, Key: key}] = value
		}
	}
	for path, entries := range req.Map {
		for key, value := range entries {
			fields[FieldRef{Path: path, Key: key}] = value
		}
	}
	result := make([]pendingField, 0, len(fields))
	for field, value := range fields {
		result = append(result, pendingField{ref: field, value: value})
	}
	sort.Slice(result, func(i, j int) bool {
		return fieldRefLess(result[i].ref, result[j].ref)
	})
	return result
}

func desiredFields(desired DesiredState) map[FieldRef]string {
	fields := make(map[FieldRef]string)
	for path, value := range desired.Scalar {
		fields[FieldRef{Path: path}] = value
	}
	for path, elements := range desired.List {
		for key, value := range elements {
			fields[FieldRef{Path: path, Key: key}] = value
		}
	}
	for path, entries := range desired.Map {
		for key, value := range entries {
			fields[FieldRef{Path: path, Key: key}] = value
		}
	}
	return fields
}

func fieldRefLess(left, right FieldRef) bool {
	if left.Path != right.Path {
		return left.Path < right.Path
	}
	return left.Key < right.Key
}

func sortFieldRefs(fields []FieldRef) {
	sort.Slice(fields, func(i, j int) bool {
		return fieldRefLess(fields[i], fields[j])
	})
}

func sortConflicts(conflicts []Conflict) {
	sort.Slice(conflicts, func(i, j int) bool {
		return fieldRefLess(conflicts[i].Field, conflicts[j].Field)
	})
}

func (obj *objectState) rebuildManagers() {
	obj.managers = make(map[string]map[FieldRef]struct{})
	for field, current := range obj.fields {
		if current.owner == "" {
			continue
		}
		owned, exists := obj.managers[current.owner]
		if !exists {
			owned = make(map[FieldRef]struct{})
			obj.managers[current.owner] = owned
		}
		owned[field] = struct{}{}
	}
}

func (obj *objectState) recordConflicts(conflicts []Conflict, limit int) []Conflict {
	sortConflicts(conflicts)
	obj.conflicts = append(obj.conflicts, conflicts...)
	if limit > 0 && len(obj.conflicts) > limit {
		obj.conflicts = append([]Conflict(nil), obj.conflicts[len(obj.conflicts)-limit:]...)
	}
	reported := conflicts
	if limit > 0 && len(reported) > limit {
		reported = reported[len(reported)-limit:]
	}
	return append([]Conflict(nil), reported...)
}

func (m *FieldOwnershipMerger) checkNewObjectLimits(fields []pendingField) error {
	if m.cfg.MaxFieldsPerManager > 0 && len(fields) > m.cfg.MaxFieldsPerManager {
		return ErrLimitExceeded
	}
	return nil
}

func (m *FieldOwnershipMerger) checkMergeLimits(obj *objectState, manager string, fields []pendingField) error {
	counts := managerFieldCounts(obj)
	for _, field := range fields {
		if current, exists := obj.fields[field.ref]; exists && current.owner != "" {
			decrementManagerCount(counts, current.owner)
		}
		counts[manager]++
	}
	return m.checkManagerCounts(counts)
}

func (m *FieldOwnershipMerger) checkTransferLimits(obj *objectState, from, to string) error {
	counts := managerFieldCounts(obj)
	decrementManagerCount(counts, from)
	counts[to]++
	return m.checkManagerCounts(counts)
}

func managerFieldCounts(obj *objectState) map[string]int {
	counts := make(map[string]int, len(obj.managers))
	for manager, fields := range obj.managers {
		counts[manager] = len(fields)
	}
	return counts
}

func decrementManagerCount(counts map[string]int, manager string) {
	if manager == "" {
		return
	}
	counts[manager]--
	if counts[manager] <= 0 {
		delete(counts, manager)
	}
}

func (m *FieldOwnershipMerger) checkManagerCounts(counts map[string]int) error {
	if m.cfg.MaxManagersPerObject > 0 && len(counts) > m.cfg.MaxManagersPerObject {
		return ErrLimitExceeded
	}
	if m.cfg.MaxFieldsPerManager > 0 {
		for _, count := range counts {
			if count > m.cfg.MaxFieldsPerManager {
				return ErrLimitExceeded
			}
		}
	}
	return nil
}

func (m *FieldOwnershipMerger) exceedsObjectLimits(obj *objectState) bool {
	if m.cfg.MaxManagersPerObject > 0 && len(obj.managers) > m.cfg.MaxManagersPerObject {
		return true
	}
	if m.cfg.MaxFieldsPerManager > 0 {
		for _, fields := range obj.managers {
			if len(fields) > m.cfg.MaxFieldsPerManager {
				return true
			}
		}
	}
	return false
}

func (m *FieldOwnershipMerger) exceedsConflictLimit(count int) bool {
	return m.cfg.MaxConflicts > 0 && count > m.cfg.MaxConflicts
}

func snapshotChecksum(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
