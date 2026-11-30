package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidTenant     = errors.New("invalid tenant")
	ErrInvalidResource   = errors.New("invalid resource")
	ErrDuplicateResource = errors.New("duplicate resource id")
	ErrNameConflict      = errors.New("resource name already active")
	ErrParentInactive    = errors.New("parent resource is missing or inactive")
	ErrResourceNotFound  = errors.New("resource not found")
	ErrAlreadyDeleted    = errors.New("resource already deleted")
	ErrNotDeleted        = errors.New("resource is not deleted")
	ErrHasChildren       = errors.New("resource still has active children")
	ErrCascadeLimit      = errors.New("cascade count limit exceeded")
	ErrTombstoneLimit    = errors.New("tombstone count limit exceeded")
	ErrAncestorInactive  = errors.New("ancestor is not active")
	ErrReadOnlyTombstone = errors.New("tombstone is read only")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Resource states.
const (
	ResourceActive  = "active"
	ResourceDeleted = "deleted"
	ResourcePurged  = "purged"
)

// Defaults applied when RestorerConfig leaves a field unset.
const (
	DefaultMaxCascade    = 256
	DefaultMaxTombstones = 10000
	DefaultRetention     = int64(86400)
)

// RestorerConfig carries the hard limits of the restorer.
type RestorerConfig struct {
	MaxCascade    int
	MaxTombstones int
	Retention     int64
}

// ResourceSpec is the caller supplied description of a new resource.
type ResourceSpec struct {
	ID     string
	Name   string
	Parent string
}

// Resource is one stored resource.
type Resource struct {
	ID       string
	Name     string
	Tenant   string
	Parent   string
	Children []string
	State    string
}

// Tombstone is the deletion record of one resource.
type Tombstone struct {
	ID             string
	Tenant         string
	Name           string
	DeletedAt      int64
	RetainUntil    int64
	PendingRestore bool
	ReadOnly       bool
}

// DeleteResult reports the resources removed by one delete or cascade.
type DeleteResult struct {
	Root       string
	Deleted    []string
	Tombstones int
}

// ResourceStatus is the observable state of one resource.
type ResourceStatus struct {
	ID             string
	State          string
	DeletedAt      int64
	RetainUntil    int64
	PendingRestore bool
	ReadOnly       bool
}

type tenantState struct {
	resources      map[string]*Resource
	tombstones     map[string]*Tombstone
	tombstoneOrder []string
}

// SoftDeleteRestorer keeps per-tenant resources, tombstones and retention.
type SoftDeleteRestorer struct {
	mu      sync.Mutex
	cfg     RestorerConfig
	tenants map[string]*tenantState
}

// NewSoftDeleteRestorer builds an empty restorer.
func NewSoftDeleteRestorer(cfg RestorerConfig) *SoftDeleteRestorer {
	return &SoftDeleteRestorer{
		cfg:     normalizeConfig(cfg),
		tenants: make(map[string]*tenantState),
	}
}

func normalizeConfig(cfg RestorerConfig) RestorerConfig {
	if cfg.MaxCascade <= 0 {
		cfg.MaxCascade = DefaultMaxCascade
	}
	if cfg.MaxTombstones <= 0 {
		cfg.MaxTombstones = DefaultMaxTombstones
	}
	if cfg.Retention <= 0 {
		cfg.Retention = DefaultRetention
	}
	return cfg
}

func (s *SoftDeleteRestorer) initLocked() {
	if s.tenants == nil {
		s.tenants = make(map[string]*tenantState)
	}
	s.cfg = normalizeConfig(s.cfg)
}

func canonicalTenant(tenant string) (string, error) {
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		return "", ErrInvalidTenant
	}
	return tenant, nil
}

func canonicalResource(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", ErrInvalidResource
	}
	return id, nil
}

func canonicalName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrInvalidResource
	}
	return name, nil
}

func newTenantState() *tenantState {
	return &tenantState{
		resources:  make(map[string]*Resource),
		tombstones: make(map[string]*Tombstone),
	}
}

func cloneResource(res Resource) Resource {
	res.Children = append([]string(nil), res.Children...)
	return res
}

func activeNameExists(st *tenantState, name, excludeID string) bool {
	if st == nil {
		return false
	}
	for id, res := range st.resources {
		if id != excludeID && res.State == ResourceActive && res.Name == name {
			return true
		}
	}
	return false
}

func hasActiveChild(st *tenantState, res *Resource) bool {
	for _, childID := range res.Children {
		child := st.resources[childID]
		if child != nil && child.State == ResourceActive {
			return true
		}
	}
	return false
}

func addChild(st *tenantState, parentID, childID string) {
	parent := st.resources[parentID]
	if parent == nil {
		return
	}
	parent.Children = append(parent.Children, childID)
	sort.Slice(parent.Children, func(i, j int) bool {
		return parent.Children[i] < parent.Children[j]
	})
}

func (s *SoftDeleteRestorer) addTombstoneLocked(st *tenantState, res *Resource, at int64) {
	readOnly := hasPurgedAncestor(st, res)
	res.State = ResourceDeleted
	st.tombstones[res.ID] = &Tombstone{
		ID:          res.ID,
		Tenant:      res.Tenant,
		Name:        res.Name,
		DeletedAt:   at,
		RetainUntil: retentionDeadline(at, s.cfg.Retention),
		ReadOnly:    readOnly,
	}
	st.tombstoneOrder = append(st.tombstoneOrder, res.ID)
}

func retentionDeadline(at, retention int64) int64 {
	const maxInt64 = int64(1<<63 - 1)
	if retention > 0 && at > maxInt64-retention {
		return maxInt64
	}
	return at + retention
}

func removeTombstoneOrder(st *tenantState, id string) {
	for i, existing := range st.tombstoneOrder {
		if existing == id {
			copy(st.tombstoneOrder[i:], st.tombstoneOrder[i+1:])
			st.tombstoneOrder = st.tombstoneOrder[:len(st.tombstoneOrder)-1]
			return
		}
	}
}

func hasPurgedAncestor(st *tenantState, res *Resource) bool {
	seen := make(map[string]bool)
	for parentID := res.Parent; parentID != ""; {
		if seen[parentID] {
			return true
		}
		seen[parentID] = true
		parent := st.resources[parentID]
		if parent == nil {
			return true
		}
		if parent.State == ResourcePurged {
			return true
		}
		parentID = parent.Parent
	}
	return false
}

func ancestorsActive(st *tenantState, res *Resource) bool {
	seen := make(map[string]bool)
	for parentID := res.Parent; parentID != ""; {
		if seen[parentID] {
			return false
		}
		seen[parentID] = true
		parent := st.resources[parentID]
		if parent == nil || parent.State != ResourceActive {
			return false
		}
		parentID = parent.Parent
	}
	return true
}

func markDescendantsReadOnly(st *tenantState, id string) {
	seen := make(map[string]bool)
	var walk func(string)
	walk = func(current string) {
		if seen[current] {
			return
		}
		seen[current] = true
		res := st.resources[current]
		if res == nil {
			return
		}
		for _, childID := range res.Children {
			if tombstone := st.tombstones[childID]; tombstone != nil {
				tombstone.ReadOnly = true
			}
			walk(childID)
		}
	}
	walk(id)
}

func sortedChildren(st *tenantState, res *Resource) []string {
	children := append([]string(nil), res.Children...)
	sort.Strings(children)
	return children
}

// Create registers a new active resource inside a tenant.
func (s *SoftDeleteRestorer) Create(tenant string, spec ResourceSpec) (Resource, error) {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return Resource{}, err
	}
	id, err := canonicalResource(spec.ID)
	if err != nil {
		return Resource{}, err
	}
	name, err := canonicalName(spec.Name)
	if err != nil {
		return Resource{}, err
	}
	parentID := strings.TrimSpace(spec.Parent)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st != nil {
		if _, exists := st.resources[id]; exists {
			return Resource{}, ErrDuplicateResource
		}
		if activeNameExists(st, name, "") {
			return Resource{}, ErrNameConflict
		}
	}
	if parentID != "" {
		if st == nil {
			return Resource{}, ErrParentInactive
		}
		parent := st.resources[parentID]
		if parent == nil || parent.State != ResourceActive {
			return Resource{}, ErrParentInactive
		}
	}

	if st == nil {
		st = newTenantState()
		s.tenants[tenant] = st
	}
	res := &Resource{
		ID:     id,
		Name:   name,
		Tenant: tenant,
		Parent: parentID,
		State:  ResourceActive,
	}
	st.resources[id] = res
	if parentID != "" {
		addChild(st, parentID, id)
	}
	return cloneResource(*res), nil
}

// Delete tombstones a single resource that has no active children.
func (s *SoftDeleteRestorer) Delete(tenant, id string, at int64) (DeleteResult, error) {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return DeleteResult{}, err
	}
	id, err = canonicalResource(id)
	if err != nil {
		return DeleteResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st == nil {
		return DeleteResult{}, ErrResourceNotFound
	}
	res := st.resources[id]
	if res == nil {
		return DeleteResult{}, ErrResourceNotFound
	}
	switch res.State {
	case ResourceDeleted, ResourcePurged:
		return DeleteResult{}, ErrAlreadyDeleted
	case ResourceActive:
	default:
		return DeleteResult{}, ErrResourceNotFound
	}
	if hasActiveChild(st, res) {
		return DeleteResult{}, ErrHasChildren
	}
	if len(st.tombstones) >= s.cfg.MaxTombstones {
		return DeleteResult{}, ErrTombstoneLimit
	}

	s.addTombstoneLocked(st, res, at)
	return DeleteResult{
		Root:       id,
		Deleted:    []string{id},
		Tombstones: 1,
	}, nil
}

func collectCascade(st *tenantState, rootID string) []*Resource {
	var collected []*Resource
	seen := make(map[string]bool)
	var walk func(string)
	walk = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		res := st.resources[id]
		if res == nil {
			return
		}
		if res.State == ResourceActive {
			collected = append(collected, res)
		}
		for _, childID := range sortedChildren(st, res) {
			walk(childID)
		}
	}
	walk(rootID)
	return collected
}

// Cascade tombstones a resource and every declared descendant.
func (s *SoftDeleteRestorer) Cascade(tenant, id string, at int64) (DeleteResult, error) {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return DeleteResult{}, err
	}
	id, err = canonicalResource(id)
	if err != nil {
		return DeleteResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st == nil {
		return DeleteResult{}, ErrResourceNotFound
	}
	root := st.resources[id]
	if root == nil {
		return DeleteResult{}, ErrResourceNotFound
	}
	switch root.State {
	case ResourceDeleted, ResourcePurged:
		return DeleteResult{}, ErrAlreadyDeleted
	case ResourceActive:
	default:
		return DeleteResult{}, ErrResourceNotFound
	}

	toDelete := collectCascade(st, id)
	if len(toDelete) > s.cfg.MaxCascade {
		return DeleteResult{}, ErrCascadeLimit
	}
	if len(st.tombstones)+len(toDelete) > s.cfg.MaxTombstones {
		return DeleteResult{}, ErrTombstoneLimit
	}

	deleted := make([]string, 0, len(toDelete))
	for _, res := range toDelete {
		s.addTombstoneLocked(st, res, at)
		deleted = append(deleted, res.ID)
	}
	return DeleteResult{
		Root:       id,
		Deleted:    deleted,
		Tombstones: len(deleted),
	}, nil
}

// Restore revives a tombstoned resource after ancestor checks.
func (s *SoftDeleteRestorer) Restore(tenant, id string, at int64) error {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return err
	}
	id, err = canonicalResource(id)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st == nil {
		return ErrResourceNotFound
	}
	res := st.resources[id]
	if res == nil {
		return ErrResourceNotFound
	}
	if res.State != ResourceDeleted {
		if res.State == ResourceActive || res.State == ResourcePurged {
			return ErrNotDeleted
		}
		return ErrResourceNotFound
	}
	tombstone := st.tombstones[id]
	if tombstone == nil {
		return ErrResourceNotFound
	}
	if tombstone.ReadOnly {
		return ErrReadOnlyTombstone
	}
	if !ancestorsActive(st, res) {
		return ErrAncestorInactive
	}
	if activeNameExists(st, res.Name, id) {
		return ErrNameConflict
	}

	res.State = ResourceActive
	delete(st.tombstones, id)
	removeTombstoneOrder(st, id)
	return nil
}

// Purge permanently removes tombstones whose retention has ended.
func (s *SoftDeleteRestorer) Purge(tenant string, at int64) (int, error) {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st == nil {
		return 0, nil
	}
	order := append([]string(nil), st.tombstoneOrder...)
	purged := 0
	for _, id := range order {
		tombstone := st.tombstones[id]
		if tombstone == nil {
			continue
		}
		if tombstone.PendingRestore || at < tombstone.RetainUntil {
			continue
		}
		if res := st.resources[id]; res != nil {
			markDescendantsReadOnly(st, id)
			res.State = ResourcePurged
		}
		delete(st.tombstones, id)
		removeTombstoneOrder(st, id)
		purged++
	}
	return purged, nil
}

// ListDeleted returns the tombstones of one tenant in deletion order.
func (s *SoftDeleteRestorer) ListDeleted(tenant string) []Tombstone {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st == nil {
		return nil
	}
	deleted := make([]Tombstone, 0, len(st.tombstones))
	for _, id := range st.tombstoneOrder {
		if tombstone := st.tombstones[id]; tombstone != nil {
			deleted = append(deleted, *tombstone)
		}
	}
	sort.SliceStable(deleted, func(i, j int) bool {
		return deleted[i].DeletedAt < deleted[j].DeletedAt
	})
	return deleted
}

// Status returns the observable state of one resource.
func (s *SoftDeleteRestorer) Status(tenant, id string) (ResourceStatus, error) {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return ResourceStatus{}, err
	}
	id, err = canonicalResource(id)
	if err != nil {
		return ResourceStatus{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st == nil {
		return ResourceStatus{}, ErrResourceNotFound
	}
	res := st.resources[id]
	if res == nil {
		return ResourceStatus{}, ErrResourceNotFound
	}
	status := ResourceStatus{ID: res.ID, State: res.State}
	if res.State == ResourceDeleted {
		tombstone := st.tombstones[id]
		if tombstone == nil {
			return ResourceStatus{}, ErrResourceNotFound
		}
		status.DeletedAt = tombstone.DeletedAt
		status.RetainUntil = tombstone.RetainUntil
		status.PendingRestore = tombstone.PendingRestore
		status.ReadOnly = tombstone.ReadOnly
	}
	return status, nil
}

// MarkPendingRestore marks a tombstone as waiting for a restore decision.
func (s *SoftDeleteRestorer) MarkPendingRestore(tenant, id string, pending bool) error {
	tenant, err := canonicalTenant(tenant)
	if err != nil {
		return err
	}
	id, err = canonicalResource(id)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	st := s.tenants[tenant]
	if st == nil {
		return ErrResourceNotFound
	}
	res := st.resources[id]
	if res == nil {
		return ErrResourceNotFound
	}
	if res.State != ResourceDeleted {
		return ErrNotDeleted
	}
	tombstone := st.tombstones[id]
	if tombstone == nil {
		return ErrResourceNotFound
	}
	tombstone.PendingRestore = pending
	return nil
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version int              `json:"version"`
	Tenants []snapshotTenant `json:"tenants"`
}

type snapshotTenant struct {
	Tenant         string      `json:"tenant"`
	Resources      []Resource  `json:"resources"`
	Tombstones     []Tombstone `json:"tombstones"`
	TombstoneOrder []string    `json:"tombstone_order"`
}

// Snapshot serialises resources, tombstones and pending restore markers.
func (s *SoftDeleteRestorer) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	tenantNames := make([]string, 0, len(s.tenants))
	for tenant := range s.tenants {
		tenantNames = append(tenantNames, tenant)
	}
	sort.Strings(tenantNames)

	envelope := snapshotEnvelope{
		Version: snapshotVersion,
		Tenants: make([]snapshotTenant, 0, len(tenantNames)),
	}
	for _, tenant := range tenantNames {
		st := s.tenants[tenant]
		resources := make([]Resource, 0, len(st.resources))
		for _, res := range st.resources {
			copied := cloneResource(*res)
			sort.Strings(copied.Children)
			resources = append(resources, copied)
		}
		sort.Slice(resources, func(i, j int) bool {
			return resources[i].ID < resources[j].ID
		})

		tombstones := make([]Tombstone, 0, len(st.tombstones))
		for _, tombstone := range st.tombstones {
			tombstones = append(tombstones, *tombstone)
		}
		sort.Slice(tombstones, func(i, j int) bool {
			return tombstones[i].ID < tombstones[j].ID
		})

		envelope.Tenants = append(envelope.Tenants, snapshotTenant{
			Tenant:         tenant,
			Resources:      resources,
			Tombstones:     tombstones,
			TombstoneOrder: append([]string(nil), st.tombstoneOrder...),
		})
	}
	return json.Marshal(envelope)
}

func decodeSnapshot(data []byte) (map[string]*tenantState, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var envelope snapshotEnvelope
	if err := decoder.Decode(&envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	tenants := make(map[string]*tenantState, len(envelope.Tenants))
	for _, snapshot := range envelope.Tenants {
		tenant := strings.TrimSpace(snapshot.Tenant)
		if tenant == "" || tenant != snapshot.Tenant {
			return nil, ErrBadSnapshot
		}
		if _, exists := tenants[tenant]; exists {
			return nil, ErrBadSnapshot
		}
		st := newTenantState()
		for _, resource := range snapshot.Resources {
			id := strings.TrimSpace(resource.ID)
			name := strings.TrimSpace(resource.Name)
			parent := strings.TrimSpace(resource.Parent)
			if id == "" || id != resource.ID || name == "" || name != resource.Name {
				return nil, ErrBadSnapshot
			}
			if parent != resource.Parent || resource.Tenant != tenant {
				return nil, ErrBadSnapshot
			}
			if resource.State != ResourceActive && resource.State != ResourceDeleted && resource.State != ResourcePurged {
				return nil, ErrBadSnapshot
			}
			if _, exists := st.resources[id]; exists {
				return nil, ErrBadSnapshot
			}
			children := make([]string, 0, len(resource.Children))
			childSeen := make(map[string]bool, len(resource.Children))
			for _, childID := range resource.Children {
				if childID == "" || strings.TrimSpace(childID) != childID || childSeen[childID] {
					return nil, ErrBadSnapshot
				}
				childSeen[childID] = true
				children = append(children, childID)
			}
			copied := Resource{
				ID:       id,
				Name:     name,
				Tenant:   tenant,
				Parent:   parent,
				Children: children,
				State:    resource.State,
			}
			st.resources[id] = &copied
		}

		for id, resource := range st.resources {
			if resource.Parent == id {
				return nil, ErrBadSnapshot
			}
			if resource.Parent != "" {
				parent := st.resources[resource.Parent]
				if parent == nil {
					return nil, ErrBadSnapshot
				}
				found := false
				for _, childID := range parent.Children {
					if childID == id {
						found = true
						break
					}
				}
				if !found {
					return nil, ErrBadSnapshot
				}
			}
			for _, childID := range resource.Children {
				child := st.resources[childID]
				if child == nil || child.Parent != id {
					return nil, ErrBadSnapshot
				}
			}
		}

		colors := make(map[string]uint8, len(st.resources))
		var visit func(string) bool
		visit = func(id string) bool {
			switch colors[id] {
			case 1:
				return false
			case 2:
				return true
			}
			colors[id] = 1
			resource := st.resources[id]
			if resource == nil {
				return false
			}
			if resource.Parent != "" && !visit(resource.Parent) {
				return false
			}
			colors[id] = 2
			return true
		}
		for id := range st.resources {
			if !visit(id) {
				return nil, ErrBadSnapshot
			}
		}

		activeNames := make(map[string]bool)
		for _, resource := range st.resources {
			if resource.State == ResourceActive {
				if !ancestorsActive(st, resource) {
					return nil, ErrBadSnapshot
				}
				if activeNames[resource.Name] {
					return nil, ErrBadSnapshot
				}
				activeNames[resource.Name] = true
			}
		}

		for _, tombstone := range snapshot.Tombstones {
			id := strings.TrimSpace(tombstone.ID)
			name := strings.TrimSpace(tombstone.Name)
			if id == "" || id != tombstone.ID || name == "" || name != tombstone.Name {
				return nil, ErrBadSnapshot
			}
			if tombstone.Tenant != tenant {
				return nil, ErrBadSnapshot
			}
			if _, exists := st.tombstones[id]; exists {
				return nil, ErrBadSnapshot
			}
			resource := st.resources[id]
			if resource == nil || resource.State != ResourceDeleted || resource.Name != name {
				return nil, ErrBadSnapshot
			}
			if tombstone.ReadOnly != hasPurgedAncestor(st, resource) {
				return nil, ErrBadSnapshot
			}
			copied := tombstone
			st.tombstones[id] = &copied
		}
		for id, resource := range st.resources {
			_, hasTombstone := st.tombstones[id]
			if resource.State == ResourceDeleted && !hasTombstone {
				return nil, ErrBadSnapshot
			}
			if resource.State != ResourceDeleted && hasTombstone {
				return nil, ErrBadSnapshot
			}
		}

		if len(snapshot.TombstoneOrder) != len(st.tombstones) {
			return nil, ErrBadSnapshot
		}
		orderSeen := make(map[string]bool, len(snapshot.TombstoneOrder))
		for _, id := range snapshot.TombstoneOrder {
			if id == "" || strings.TrimSpace(id) != id || orderSeen[id] {
				return nil, ErrBadSnapshot
			}
			if st.tombstones[id] == nil {
				return nil, ErrBadSnapshot
			}
			orderSeen[id] = true
			st.tombstoneOrder = append(st.tombstoneOrder, id)
		}

		tenants[tenant] = st
	}
	return tenants, nil
}

// RestoreState replaces restorer state from a snapshot payload.
func (s *SoftDeleteRestorer) RestoreState(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	tenants, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	s.tenants = tenants
	return nil
}
