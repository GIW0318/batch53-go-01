package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidVersion     = errors.New("invalid version name")
	ErrVersionExists      = errors.New("version already registered")
	ErrVersionUnknown     = errors.New("version not registered")
	ErrVersionNotServed   = errors.New("version is not served")
	ErrVersionLimit       = errors.New("version limit reached")
	ErrStorageVersion     = errors.New("storage version is not configured")
	ErrInvalidConversion  = errors.New("invalid conversion edge")
	ErrConversionExists   = errors.New("conversion edge already registered")
	ErrNoConversionPath   = errors.New("no conversion path")
	ErrObjectNotFound     = errors.New("object not found")
	ErrGenerationConflict = errors.New("object generation conflict")
	ErrValidation         = errors.New("object failed validation")
	ErrFieldLimit         = errors.New("object field limit reached")
	ErrObjectLimit        = errors.New("object limit reached")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Defaults applied when the router configuration leaves a field unset.
const (
	DefaultMaxVersions = 8
	DefaultMaxFields   = 64
	DefaultMaxObjects  = 10000

	snapshotKind   = "crd-conversion-router"
	snapshotSchema = 1
)

// VersionSpec describes one served version of a custom resource.
type VersionSpec struct {
	Name     string
	Served   bool
	Defaults map[string]any
	Required []string
}

// Conversion describes a directed field conversion between two versions.
type Conversion struct {
	From    string
	To      string
	Renames map[string]string
	Drop    []string
}

// ObjectView is an object rendered in one version.
type ObjectView struct {
	ID         string
	Version    string
	Generation int64
	Body       map[string]any
}

// VersionInfo summarises one registered version.
type VersionInfo struct {
	Name           string
	Served         bool
	Storage        bool
	DefaultFields  int
	RequiredFields int
}

// RouterConfig carries the hard limits of the router.
type RouterConfig struct {
	MaxVersions int
	MaxFields   int
	MaxObjects  int
}

type conversionKey struct {
	from string
	to   string
}

type storedObject struct {
	ID         string
	Version    string
	Generation int64
	Body       map[string]any
}

// CRDConversionRouter routes reads and writes across resource versions.
type CRDConversionRouter struct {
	mu sync.RWMutex

	cfg         RouterConfig
	versions    map[string]VersionSpec
	conversions map[conversionKey]Conversion
	outEdges    map[string][]string
	storage     string
	objects     map[string]storedObject
}

// NewCRDConversionRouter builds an empty router with the given limits.
func NewCRDConversionRouter(cfg RouterConfig) *CRDConversionRouter {
	cfg = normalizeConfig(cfg)
	return &CRDConversionRouter{
		cfg:         cfg,
		versions:    make(map[string]VersionSpec),
		conversions: make(map[conversionKey]Conversion),
		outEdges:    make(map[string][]string),
		objects:     make(map[string]storedObject),
	}
}

func normalizeConfig(cfg RouterConfig) RouterConfig {
	if cfg.MaxVersions <= 0 {
		cfg.MaxVersions = DefaultMaxVersions
	}
	if cfg.MaxFields <= 0 {
		cfg.MaxFields = DefaultMaxFields
	}
	if cfg.MaxObjects <= 0 {
		cfg.MaxObjects = DefaultMaxObjects
	}
	return cfg
}

// RegisterVersion adds a version to the version graph.
func (r *CRDConversionRouter) RegisterVersion(spec VersionSpec) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if strings.TrimSpace(spec.Name) == "" {
		return ErrInvalidVersion
	}
	if _, exists := r.versions[spec.Name]; exists {
		return ErrVersionExists
	}
	if len(r.versions) >= r.cfg.MaxVersions {
		return ErrVersionLimit
	}
	r.versions[spec.Name] = copyVersionSpec(spec)
	return nil
}

// RegisterConversion adds a directed conversion edge.
func (r *CRDConversionRouter) RegisterConversion(c Conversion) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if strings.TrimSpace(c.From) == "" || strings.TrimSpace(c.To) == "" || c.From == c.To {
		return ErrInvalidConversion
	}
	if _, ok := r.versions[c.From]; !ok {
		return ErrInvalidConversion
	}
	if _, ok := r.versions[c.To]; !ok {
		return ErrInvalidConversion
	}

	key := conversionKey{from: c.From, to: c.To}
	if _, exists := r.conversions[key]; exists {
		return ErrConversionExists
	}
	r.conversions[key] = copyConversion(c)
	r.outEdges[c.From] = append(r.outEdges[c.From], c.To)
	sort.Strings(r.outEdges[c.From])
	return nil
}

// SetStorageVersion pins the version used for persisted objects.
func (r *CRDConversionRouter) SetStorageVersion(version string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if strings.TrimSpace(version) == "" {
		return ErrInvalidVersion
	}
	if _, ok := r.versions[version]; !ok {
		return ErrVersionUnknown
	}
	r.storage = version
	return nil
}

// SetServed toggles the served flag of a registered version.
func (r *CRDConversionRouter) SetServed(version string, served bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	spec, ok := r.versions[version]
	if !ok {
		return ErrVersionUnknown
	}
	spec.Served = served
	r.versions[version] = spec
	return nil
}

// Convert renders an object body from one version into another.
func (r *CRDConversionRouter) Convert(obj map[string]any, from string, to string) (map[string]any, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.convertLocked(obj, from, to)
}

func (r *CRDConversionRouter) convertLocked(obj map[string]any, from, to string) (map[string]any, error) {
	if _, ok := r.versions[from]; !ok {
		return nil, ErrVersionUnknown
	}
	if _, ok := r.versions[to]; !ok {
		return nil, ErrVersionUnknown
	}
	if from == to {
		return cloneMap(obj), nil
	}

	path, ok := r.shortestPathLocked(from, to)
	if !ok {
		return nil, ErrNoConversionPath
	}
	out := cloneMap(obj)
	for i := 0; i < len(path)-1; i++ {
		edge := r.conversions[conversionKey{from: path[i], to: path[i+1]}]
		applyConversion(out, edge)
	}
	return out, nil
}

func (r *CRDConversionRouter) shortestPathLocked(from, to string) ([]string, bool) {
	if from == to {
		return []string{from}, true
	}

	type pathNode struct {
		nodes []string
		last  string
	}

	queue := []pathNode{{nodes: []string{from}, last: from}}
	visited := map[string]bool{from: true}
	for head := 0; head < len(queue); head++ {
		current := queue[head]
		for _, next := range r.outEdges[current.last] {
			if visited[next] {
				continue
			}
			nextNodes := make([]string, len(current.nodes)+1)
			copy(nextNodes, current.nodes)
			nextNodes[len(current.nodes)] = next
			if next == to {
				return nextNodes, true
			}
			visited[next] = true
			queue = append(queue, pathNode{nodes: nextNodes, last: next})
		}
	}
	return nil, false
}

func applyConversion(body map[string]any, c Conversion) {
	keys := make([]string, 0, len(c.Renames))
	for src := range c.Renames {
		keys = append(keys, src)
	}
	sort.Strings(keys)

	values := make(map[string]any, len(keys))
	present := make(map[string]bool, len(keys))
	for _, src := range keys {
		if value, ok := body[src]; ok {
			values[src] = value
			present[src] = true
		}
	}

	for _, src := range keys {
		delete(body, src)
	}
	for _, src := range keys {
		if present[src] {
			body[c.Renames[src]] = values[src]
		}
	}
	for _, field := range c.Drop {
		delete(body, field)
	}
}

// Read returns an object rendered in the requested version.
func (r *CRDConversionRouter) Read(id string, version string) (ObjectView, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	spec, ok := r.versions[version]
	if !ok {
		return ObjectView{}, ErrVersionUnknown
	}
	if !spec.Served {
		return ObjectView{}, ErrVersionNotServed
	}
	if r.storage == "" {
		return ObjectView{}, ErrStorageVersion
	}

	obj, ok := r.objects[id]
	if !ok {
		return ObjectView{}, ErrObjectNotFound
	}
	body, err := r.convertLocked(obj.Body, obj.Version, version)
	if err != nil {
		return ObjectView{}, err
	}
	r.applyDefaultsLocked(version, body)
	return ObjectView{
		ID:         obj.ID,
		Version:    version,
		Generation: obj.Generation,
		Body:       body,
	}, nil
}

func (r *CRDConversionRouter) applyDefaultsLocked(version string, body map[string]any) {
	spec, ok := r.versions[version]
	if !ok {
		return
	}
	for field, value := range spec.Defaults {
		if _, exists := body[field]; !exists {
			body[field] = cloneValue(value)
		}
	}
}

// Write persists an object supplied in the requested version.
func (r *CRDConversionRouter) Write(id string, version string, body map[string]any, expectedGeneration int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	spec, ok := r.versions[version]
	if !ok {
		return 0, ErrVersionUnknown
	}
	if !spec.Served {
		return 0, ErrVersionNotServed
	}
	if r.storage == "" {
		return 0, ErrStorageVersion
	}

	existing, exists := r.objects[id]
	if exists {
		if expectedGeneration != existing.Generation {
			return 0, ErrGenerationConflict
		}
	} else {
		if expectedGeneration != 0 {
			return 0, ErrGenerationConflict
		}
		if len(r.objects) >= r.cfg.MaxObjects {
			return 0, ErrObjectLimit
		}
	}

	if err := r.validateLocked(version, body); err != nil {
		return 0, err
	}
	converted, err := r.convertLocked(body, version, r.storage)
	if err != nil {
		return 0, err
	}
	if r.storage != version {
		if err := r.validateLocked(r.storage, converted); err != nil {
			return 0, err
		}
	}

	generation := int64(1)
	if exists {
		generation = existing.Generation + 1
	}
	r.objects[id] = storedObject{
		ID:         id,
		Version:    r.storage,
		Generation: generation,
		Body:       converted,
	}
	return generation, nil
}

// Validate checks required fields and the field count of one version.
func (r *CRDConversionRouter) Validate(version string, body map[string]any) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.validateLocked(version, body)
}

func (r *CRDConversionRouter) validateLocked(version string, body map[string]any) error {
	spec, ok := r.versions[version]
	if !ok {
		return ErrVersionUnknown
	}
	if len(body) > r.cfg.MaxFields {
		return ErrFieldLimit
	}
	for _, field := range spec.Required {
		if _, exists := body[field]; !exists {
			return ErrValidation
		}
	}
	return nil
}

// Versions lists the registered versions in name order.
func (r *CRDConversionRouter) Versions() []VersionInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.versions))
	for name := range r.versions {
		names = append(names, name)
	}
	sort.Strings(names)

	infos := make([]VersionInfo, 0, len(names))
	for _, name := range names {
		spec := r.versions[name]
		infos = append(infos, VersionInfo{
			Name:           name,
			Served:         spec.Served,
			Storage:        name == r.storage,
			DefaultFields:  len(spec.Defaults),
			RequiredFields: len(spec.Required),
		})
	}
	return infos
}

// Object returns the stored object without applying defaults.
func (r *CRDConversionRouter) Object(id string) (ObjectView, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	obj, ok := r.objects[id]
	if !ok {
		return ObjectView{}, false
	}
	return ObjectView{
		ID:         obj.ID,
		Version:    obj.Version,
		Generation: obj.Generation,
		Body:       cloneMap(obj.Body),
	}, true
}

// DeleteObject removes a stored object.
func (r *CRDConversionRouter) DeleteObject(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.objects[id]; !ok {
		return ErrObjectNotFound
	}
	delete(r.objects, id)
	return nil
}

type snapshotVersion struct {
	Name     string         `json:"name"`
	Served   bool           `json:"served"`
	Defaults map[string]any `json:"defaults,omitempty"`
	Required []string       `json:"required,omitempty"`
}

type snapshotConversion struct {
	From    string            `json:"from"`
	To      string            `json:"to"`
	Renames map[string]string `json:"renames,omitempty"`
	Drop    []string          `json:"drop,omitempty"`
}

type snapshotObject struct {
	ID         string         `json:"id"`
	Version    string         `json:"version"`
	Generation int64          `json:"generation"`
	Body       map[string]any `json:"body,omitempty"`
}

type snapshotPayload struct {
	Kind           string               `json:"kind"`
	Schema         int                  `json:"schema"`
	Versions       []snapshotVersion    `json:"versions,omitempty"`
	Conversions    []snapshotConversion `json:"conversions,omitempty"`
	StorageVersion string               `json:"storageVersion,omitempty"`
	Objects        []snapshotObject     `json:"objects,omitempty"`
}

// Snapshot serialises versions, conversions, storage version and objects.
func (r *CRDConversionRouter) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	payload := snapshotPayload{
		Kind:           snapshotKind,
		Schema:         snapshotSchema,
		StorageVersion: r.storage,
	}

	names := make([]string, 0, len(r.versions))
	for name := range r.versions {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec := r.versions[name]
		payload.Versions = append(payload.Versions, snapshotVersion{
			Name:     name,
			Served:   spec.Served,
			Defaults: cloneMap(spec.Defaults),
			Required: append([]string(nil), spec.Required...),
		})
	}

	keys := make([]conversionKey, 0, len(r.conversions))
	for key := range r.conversions {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].from == keys[j].from {
			return keys[i].to < keys[j].to
		}
		return keys[i].from < keys[j].from
	})
	for _, key := range keys {
		c := r.conversions[key]
		renames := make(map[string]string, len(c.Renames))
		for from, to := range c.Renames {
			renames[from] = to
		}
		payload.Conversions = append(payload.Conversions, snapshotConversion{
			From:    c.From,
			To:      c.To,
			Renames: renames,
			Drop:    append([]string(nil), c.Drop...),
		})
	}

	ids := make([]string, 0, len(r.objects))
	for id := range r.objects {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		obj := r.objects[id]
		payload.Objects = append(payload.Objects, snapshotObject{
			ID:         obj.ID,
			Version:    obj.Version,
			Generation: obj.Generation,
			Body:       cloneMap(obj.Body),
		})
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the router state from a snapshot payload.
func (r *CRDConversionRouter) Restore(data []byte) error {
	payload, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	next, err := buildRestoredRouter(r.cfg, payload)
	if err != nil {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	r.versions = next.versions
	r.conversions = next.conversions
	r.outEdges = next.outEdges
	r.storage = next.storage
	r.objects = next.objects
	r.mu.Unlock()
	return nil
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var payload snapshotPayload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return snapshotPayload{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return snapshotPayload{}, ErrBadSnapshot
		}
		return snapshotPayload{}, err
	}
	if payload.Kind != snapshotKind || payload.Schema != snapshotSchema {
		return snapshotPayload{}, ErrBadSnapshot
	}
	if err := normalizeSnapshotNumbers(&payload); err != nil {
		return snapshotPayload{}, err
	}
	return payload, nil
}

func buildRestoredRouter(cfg RouterConfig, payload snapshotPayload) (*CRDConversionRouter, error) {
	next := NewCRDConversionRouter(cfg)
	for _, version := range payload.Versions {
		if err := next.RegisterVersion(VersionSpec{
			Name:     version.Name,
			Served:   version.Served,
			Defaults: version.Defaults,
			Required: version.Required,
		}); err != nil {
			return nil, err
		}
	}
	for _, conversion := range payload.Conversions {
		if err := next.RegisterConversion(Conversion{
			From:    conversion.From,
			To:      conversion.To,
			Renames: conversion.Renames,
			Drop:    conversion.Drop,
		}); err != nil {
			return nil, err
		}
	}
	if payload.StorageVersion != "" {
		if err := next.SetStorageVersion(payload.StorageVersion); err != nil {
			return nil, err
		}
	}
	if len(payload.Objects) > next.cfg.MaxObjects {
		return nil, ErrObjectLimit
	}
	if len(payload.Objects) > 0 && payload.StorageVersion == "" {
		return nil, ErrStorageVersion
	}
	for _, obj := range payload.Objects {
		if _, exists := next.objects[obj.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, ok := next.versions[obj.Version]; !ok {
			return nil, ErrBadSnapshot
		}
		if obj.Generation < 1 {
			return nil, ErrBadSnapshot
		}
		if err := next.validateLocked(obj.Version, obj.Body); err != nil {
			return nil, err
		}
		next.objects[obj.ID] = storedObject{
			ID:         obj.ID,
			Version:    obj.Version,
			Generation: obj.Generation,
			Body:       cloneMap(obj.Body),
		}
	}
	return next, nil
}

func normalizeSnapshotNumbers(payload *snapshotPayload) error {
	for i := range payload.Versions {
		normalized, err := normalizeValue(payload.Versions[i].Defaults)
		if err != nil {
			return err
		}
		defaults, ok := normalized.(map[string]any)
		if normalized == nil {
			defaults, ok = map[string]any{}, true
		}
		if !ok {
			return ErrBadSnapshot
		}
		payload.Versions[i].Defaults = defaults
	}
	for i := range payload.Objects {
		normalized, err := normalizeValue(payload.Objects[i].Body)
		if err != nil {
			return err
		}
		body, ok := normalized.(map[string]any)
		if normalized == nil {
			body, ok = map[string]any{}, true
		}
		if !ok {
			return ErrBadSnapshot
		}
		payload.Objects[i].Body = body
	}
	return nil
}

func normalizeValue(value any) (any, error) {
	switch value := value.(type) {
	case json.Number:
		if i, err := strconv.ParseInt(string(value), 10, 64); err == nil {
			if int64(int(i)) == i {
				return int(i), nil
			}
			return i, nil
		}
		f, err := strconv.ParseFloat(string(value), 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			normalized, err := normalizeValue(item)
			if err != nil {
				return nil, err
			}
			out[key] = normalized
		}
		return out, nil
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			normalized, err := normalizeValue(item)
			if err != nil {
				return nil, err
			}
			out[i] = normalized
		}
		return out, nil
	default:
		return value, nil
	}
}

func copyVersionSpec(spec VersionSpec) VersionSpec {
	return VersionSpec{
		Name:     spec.Name,
		Served:   spec.Served,
		Defaults: cloneMap(spec.Defaults),
		Required: append([]string(nil), spec.Required...),
	}
}

func copyConversion(c Conversion) Conversion {
	renames := make(map[string]string, len(c.Renames))
	for from, to := range c.Renames {
		renames[from] = to
	}
	return Conversion{
		From:    c.From,
		To:      c.To,
		Renames: renames,
		Drop:    append([]string(nil), c.Drop...),
	}
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for key, value := range src {
		out[key] = cloneValue(value)
	}
	return out
}

func cloneValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneMap(value)
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = cloneValue(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(value))
		for key, item := range value {
			out[key] = item
		}
		return out
	case []string:
		return append([]string(nil), value...)
	case []int:
		return append([]int(nil), value...)
	case []int64:
		return append([]int64(nil), value...)
	case []float64:
		return append([]float64(nil), value...)
	case []bool:
		return append([]bool(nil), value...)
	default:
		return value
	}
}
