package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidDevice      = errors.New("invalid device")
	ErrDeviceBound        = errors.New("device already bound to another map")
	ErrDeviceLimit        = errors.New("device limit exceeded")
	ErrMapLimit           = errors.New("map limit exceeded")
	ErrUnknownDevice      = errors.New("unknown device")
	ErrUnknownMap         = errors.New("unknown map")
	ErrInvalidObservation = errors.New("invalid anchor observation")
	ErrStaleObservation   = errors.New("stale anchor observation")
	ErrAnchorLimit        = errors.New("anchor limit exceeded")
	ErrObservationLimit   = errors.New("observation limit exceeded")
	ErrUnknownAnchor      = errors.New("unknown anchor")
	ErrCrossMap           = errors.New("anchor belongs to another map")
	ErrBindingLimit       = errors.New("binding limit exceeded")
	ErrBindingNotFound    = errors.New("binding not found")
	ErrInvalidPose        = errors.New("invalid pose")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// Default capacity limits used when FusionConfig leaves a field unset.
const (
	DefaultMaxMaps                  = 8
	DefaultMaxDevicesPerMap         = 32
	DefaultMaxAnchorsPerMap         = 64
	DefaultMaxObservationsPerAnchor = 16
	DefaultMaxBindingsPerDevice     = 8
	DefaultMergeDistance            = 1.0
	DefaultObservationWindow        = 30 * time.Second
)

const (
	snapshotMagic   = "xr-anchor-fusion"
	snapshotVersion = 1
)

// FusionConfig carries the capacity limits and the fusion thresholds.
type FusionConfig struct {
	MaxMaps                  int
	MaxDevicesPerMap         int
	MaxAnchorsPerMap         int
	MaxObservationsPerAnchor int
	MaxBindingsPerDevice     int
	MergeDistance            float64
	ObservationWindow        time.Duration
}

// Pose is a position in the map coordinate frame.
type Pose struct {
	X float64
	Y float64
	Z float64
}

// AnchorPose is one observation reported by one device.
type AnchorPose struct {
	AnchorID   string
	Pose       Pose
	Confidence float64
	At         time.Time
}

// Anchor is one fused shared anchor of a map.
type Anchor struct {
	ID           string
	MapID        string
	AnchorID     string
	Pose         Pose
	Confidence   float64
	Members      []string
	Observations int
	UpdatedAt    time.Time
}

// Binding is the result of relocalizing one device.
type Binding struct {
	DeviceID string
	Pose     Pose
	Offsets  map[string]Pose
}

// MapState reports the counters of one map.
type MapState struct {
	MapID        string
	Devices      int
	Anchors      int
	Bindings     int
	Observations int
	Members      map[string]int
}

type observation struct {
	DeviceID       string
	AnchorID       string
	Pose           Pose
	Confidence     float64
	At             time.Time
	SharedAnchorID string
}

type sharedAnchor struct {
	ID           string
	MapID        string
	AnchorID     string
	Pose         Pose
	Confidence   float64
	Members      []string
	Observations int
	UpdatedAt    time.Time
}

type mapRuntime struct {
	id              string
	devices         map[string]struct{}
	observations    map[string]*observation
	anchors         map[string]*sharedAnchor
	bindings        map[string]map[string]struct{}
	relocalizations map[string]Binding
	nextAnchorSeq   int64
}

// XrAnchorFusion owns maps, devices, observations, fused anchors and bindings.
type XrAnchorFusion struct {
	mu      sync.Mutex
	config  FusionConfig
	maps    map[string]*mapRuntime
	devices map[string]string
	anchors map[string]*sharedAnchor
}

// NewXrAnchorFusion builds an empty fusion service with the given limits.
func NewXrAnchorFusion(config FusionConfig) *XrAnchorFusion {
	f := &XrAnchorFusion{config: config}
	f.ensureInitLocked()
	return f
}

func normalizeConfig(config FusionConfig) FusionConfig {
	if config.MaxMaps <= 0 {
		config.MaxMaps = DefaultMaxMaps
	}
	if config.MaxDevicesPerMap <= 0 {
		config.MaxDevicesPerMap = DefaultMaxDevicesPerMap
	}
	if config.MaxAnchorsPerMap <= 0 {
		config.MaxAnchorsPerMap = DefaultMaxAnchorsPerMap
	}
	if config.MaxObservationsPerAnchor <= 0 {
		config.MaxObservationsPerAnchor = DefaultMaxObservationsPerAnchor
	}
	if config.MaxBindingsPerDevice <= 0 {
		config.MaxBindingsPerDevice = DefaultMaxBindingsPerDevice
	}
	if config.MergeDistance <= 0 || math.IsNaN(config.MergeDistance) || math.IsInf(config.MergeDistance, 0) {
		config.MergeDistance = DefaultMergeDistance
	}
	if config.ObservationWindow <= 0 {
		config.ObservationWindow = DefaultObservationWindow
	}
	return config
}

func (f *XrAnchorFusion) ensureInitLocked() {
	f.config = normalizeConfig(f.config)
	if f.maps == nil {
		f.maps = make(map[string]*mapRuntime)
	}
	if f.devices == nil {
		f.devices = make(map[string]string)
	}
	if f.anchors == nil {
		f.anchors = make(map[string]*sharedAnchor)
	}
}

// RegisterDevice attaches one device to one map.
func (f *XrAnchorFusion) RegisterDevice(deviceID string, mapID string) error {
	deviceID = strings.TrimSpace(deviceID)
	mapID = strings.TrimSpace(mapID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	if deviceID == "" || mapID == "" {
		return ErrInvalidDevice
	}

	if boundMap, ok := f.devices[deviceID]; ok {
		if boundMap == mapID {
			return nil
		}
		return ErrDeviceBound
	}

	m, exists := f.maps[mapID]
	if !exists {
		if len(f.maps) >= f.config.MaxMaps {
			return ErrMapLimit
		}
		m = &mapRuntime{
			id:              mapID,
			devices:         make(map[string]struct{}),
			observations:    make(map[string]*observation),
			anchors:         make(map[string]*sharedAnchor),
			bindings:        make(map[string]map[string]struct{}),
			relocalizations: make(map[string]Binding),
		}
		f.maps[mapID] = m
	}

	if len(m.devices) >= f.config.MaxDevicesPerMap {
		return ErrDeviceLimit
	}

	m.devices[deviceID] = struct{}{}
	f.devices[deviceID] = mapID
	return nil
}

// ReportAnchor ingests one anchor observation and returns the fused anchor.
func (f *XrAnchorFusion) ReportAnchor(deviceID string, anchor AnchorPose) (Anchor, error) {
	deviceID = strings.TrimSpace(deviceID)
	anchor.AnchorID = strings.TrimSpace(anchor.AnchorID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	mapID, ok := f.devices[deviceID]
	if !ok {
		return Anchor{}, ErrUnknownDevice
	}
	m := f.maps[mapID]

	if anchor.AnchorID == "" || !validConfidence(anchor.Confidence) || !validPose(anchor.Pose) || anchor.At.IsZero() {
		return Anchor{}, ErrInvalidObservation
	}

	key := observationKey(deviceID, anchor.AnchorID)
	existing := m.observations[key]
	if existing != nil && !anchor.At.After(existing.At) {
		return Anchor{}, ErrStaleObservation
	}

	var target *sharedAnchor
	if existing != nil {
		target = m.anchors[existing.SharedAnchorID]
		if target != nil && target.MapID != mapID {
			target = nil
		}
	}
	if target == nil {
		target = f.nearestAnchorLocked(m, anchor.AnchorID, anchor.Pose)
	}

	if target == nil {
		if len(m.anchors) >= f.config.MaxAnchorsPerMap {
			return Anchor{}, ErrAnchorLimit
		}
	} else if existing == nil || existing.SharedAnchorID != target.ID {
		if f.observationCountLocked(m, target.ID) >= f.config.MaxObservationsPerAnchor {
			return Anchor{}, ErrObservationLimit
		}
	}

	if target == nil {
		target = f.createAnchorLocked(m, anchor.AnchorID)
	}

	if existing != nil {
		existing.Pose = anchor.Pose
		existing.Confidence = anchor.Confidence
		existing.At = anchor.At
		existing.SharedAnchorID = target.ID
	} else {
		m.observations[key] = &observation{
			DeviceID:       deviceID,
			AnchorID:       anchor.AnchorID,
			Pose:           anchor.Pose,
			Confidence:     anchor.Confidence,
			At:             anchor.At,
			SharedAnchorID: target.ID,
		}
	}

	refreshAnchor(m, target, f.config.ObservationWindow)
	return cloneAnchor(target), nil
}

// Fuse returns the fused anchors of one map ordered by anchor identifier.
func (f *XrAnchorFusion) Fuse(mapID string) ([]Anchor, error) {
	mapID = strings.TrimSpace(mapID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	m, ok := f.maps[mapID]
	if !ok {
		return nil, ErrUnknownMap
	}

	for _, anchor := range m.anchors {
		refreshAnchor(m, anchor, f.config.ObservationWindow)
	}

	fused := make([]Anchor, 0, len(m.anchors))
	for _, anchor := range m.anchors {
		fused = append(fused, cloneAnchor(anchor))
	}
	sort.Slice(fused, func(i, j int) bool {
		return fused[i].ID < fused[j].ID
	})
	return fused, nil
}

// Relocalize recomputes the bindings of one device from its new pose.
func (f *XrAnchorFusion) Relocalize(deviceID string, pose Pose) (Binding, error) {
	deviceID = strings.TrimSpace(deviceID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	mapID, ok := f.devices[deviceID]
	if !ok {
		return Binding{}, ErrUnknownDevice
	}
	if !validPose(pose) {
		return Binding{}, ErrInvalidPose
	}

	m := f.maps[mapID]
	offsets := make(map[string]Pose)
	for anchorID := range m.bindings[deviceID] {
		anchor, ok := f.anchors[anchorID]
		if !ok || anchor.MapID != mapID {
			continue
		}
		offsets[anchorID] = Pose{
			X: anchor.Pose.X - pose.X,
			Y: anchor.Pose.Y - pose.Y,
			Z: anchor.Pose.Z - pose.Z,
		}
	}

	result := Binding{DeviceID: deviceID, Pose: pose, Offsets: offsets}
	m.relocalizations[deviceID] = cloneBinding(result)
	return result, nil
}

// Bind attaches one fused anchor to one device.
func (f *XrAnchorFusion) Bind(deviceID, anchorID string) error {
	deviceID = strings.TrimSpace(deviceID)
	anchorID = strings.TrimSpace(anchorID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	mapID, ok := f.devices[deviceID]
	if !ok {
		return ErrUnknownDevice
	}
	anchor, ok := f.anchors[anchorID]
	if !ok {
		return ErrUnknownAnchor
	}
	if anchor.MapID != mapID {
		return ErrCrossMap
	}

	m := f.maps[mapID]
	bindings := m.bindings[deviceID]
	if bindings == nil {
		bindings = make(map[string]struct{})
	}
	if _, ok := bindings[anchorID]; ok {
		return nil
	}
	if len(bindings) >= f.config.MaxBindingsPerDevice {
		return ErrBindingLimit
	}
	bindings[anchorID] = struct{}{}
	m.bindings[deviceID] = bindings
	return nil
}

// Unbind detaches one fused anchor from one device.
func (f *XrAnchorFusion) Unbind(deviceID, anchorID string) error {
	deviceID = strings.TrimSpace(deviceID)
	anchorID = strings.TrimSpace(anchorID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	mapID, ok := f.devices[deviceID]
	if !ok {
		return ErrUnknownDevice
	}
	if anchor, ok := f.anchors[anchorID]; ok && anchor.MapID != mapID {
		return ErrCrossMap
	}

	m := f.maps[mapID]
	bindings := m.bindings[deviceID]
	if bindings == nil {
		return ErrBindingNotFound
	}
	if _, ok := bindings[anchorID]; !ok {
		return ErrBindingNotFound
	}
	delete(bindings, anchorID)
	if len(bindings) == 0 {
		delete(m.bindings, deviceID)
	}
	return nil
}

// Anchor returns one fused anchor by identifier.
func (f *XrAnchorFusion) Anchor(anchorID string) (Anchor, bool) {
	anchorID = strings.TrimSpace(anchorID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	anchor, ok := f.anchors[anchorID]
	if !ok {
		return Anchor{}, false
	}
	return cloneAnchor(anchor), true
}

// Devices returns the device identifiers of one map ordered ascending.
func (f *XrAnchorFusion) Devices(mapID string) []string {
	mapID = strings.TrimSpace(mapID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	m, ok := f.maps[mapID]
	if !ok {
		return []string{}
	}
	devices := make([]string, 0, len(m.devices))
	for deviceID := range m.devices {
		devices = append(devices, deviceID)
	}
	sort.Strings(devices)
	return devices
}

// State reports the counters of one map.
func (f *XrAnchorFusion) State(mapID string) (MapState, error) {
	mapID = strings.TrimSpace(mapID)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	m, ok := f.maps[mapID]
	if !ok {
		return MapState{}, ErrUnknownMap
	}

	for _, anchor := range m.anchors {
		refreshAnchor(m, anchor, f.config.ObservationWindow)
	}

	state := MapState{
		MapID:        mapID,
		Devices:      len(m.devices),
		Anchors:      len(m.anchors),
		Observations: len(m.observations),
		Members:      make(map[string]int, len(m.anchors)),
	}
	for _, bindings := range m.bindings {
		state.Bindings += len(bindings)
	}
	for anchorID, anchor := range m.anchors {
		state.Members[anchorID] = len(anchor.Members)
	}
	return state, nil
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Payload  json.RawMessage `json:"payload"`
}

type snapshotData struct {
	Config FusionConfig  `json:"config"`
	Maps   []snapshotMap `json:"maps"`
}

type snapshotMap struct {
	ID              string                   `json:"id"`
	NextAnchorSeq   int64                    `json:"next_anchor_seq"`
	Devices         []string                 `json:"devices"`
	Anchors         []snapshotAnchor         `json:"anchors"`
	Observations    []snapshotObservation    `json:"observations"`
	Bindings        []snapshotBindingGroup   `json:"bindings"`
	Relocalizations []snapshotRelocalization `json:"relocalizations"`
}

type snapshotAnchor struct {
	ID         string    `json:"id"`
	AnchorID   string    `json:"anchor_id"`
	Pose       Pose      `json:"pose"`
	Confidence float64   `json:"confidence"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type snapshotObservation struct {
	DeviceID       string    `json:"device_id"`
	AnchorID       string    `json:"anchor_id"`
	Pose           Pose      `json:"pose"`
	Confidence     float64   `json:"confidence"`
	At             time.Time `json:"at"`
	SharedAnchorID string    `json:"shared_anchor_id"`
}

type snapshotBindingGroup struct {
	DeviceID  string   `json:"device_id"`
	AnchorIDs []string `json:"anchor_ids"`
}

type snapshotRelocalization struct {
	DeviceID string          `json:"device_id"`
	Pose     Pose            `json:"pose"`
	Offsets  map[string]Pose `json:"offsets"`
}

// Snapshot serializes the complete fusion state.
func (f *XrAnchorFusion) Snapshot() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureInitLocked()

	for _, m := range f.maps {
		for _, anchor := range m.anchors {
			refreshAnchor(m, anchor, f.config.ObservationWindow)
		}
	}

	data := snapshotData{
		Config: f.config,
		Maps:   make([]snapshotMap, 0, len(f.maps)),
	}
	mapIDs := make([]string, 0, len(f.maps))
	for mapID := range f.maps {
		mapIDs = append(mapIDs, mapID)
	}
	sort.Strings(mapIDs)

	for _, mapID := range mapIDs {
		m := f.maps[mapID]
		sm := snapshotMap{
			ID:              m.id,
			NextAnchorSeq:   m.nextAnchorSeq,
			Devices:         make([]string, 0, len(m.devices)),
			Anchors:         make([]snapshotAnchor, 0, len(m.anchors)),
			Observations:    make([]snapshotObservation, 0, len(m.observations)),
			Bindings:        make([]snapshotBindingGroup, 0, len(m.bindings)),
			Relocalizations: make([]snapshotRelocalization, 0, len(m.relocalizations)),
		}
		for deviceID := range m.devices {
			sm.Devices = append(sm.Devices, deviceID)
		}
		sort.Strings(sm.Devices)

		for _, anchor := range m.anchors {
			sm.Anchors = append(sm.Anchors, snapshotAnchor{
				ID:         anchor.ID,
				AnchorID:   anchor.AnchorID,
				Pose:       anchor.Pose,
				Confidence: anchor.Confidence,
				UpdatedAt:  anchor.UpdatedAt,
			})
		}
		sort.Slice(sm.Anchors, func(i, j int) bool {
			return sm.Anchors[i].ID < sm.Anchors[j].ID
		})

		observationKeys := make([]string, 0, len(m.observations))
		for key := range m.observations {
			observationKeys = append(observationKeys, key)
		}
		sort.Strings(observationKeys)
		for _, key := range observationKeys {
			obs := m.observations[key]
			sm.Observations = append(sm.Observations, snapshotObservation{
				DeviceID:       obs.DeviceID,
				AnchorID:       obs.AnchorID,
				Pose:           obs.Pose,
				Confidence:     obs.Confidence,
				At:             obs.At,
				SharedAnchorID: obs.SharedAnchorID,
			})
		}

		bindingDevices := make([]string, 0, len(m.bindings))
		for deviceID := range m.bindings {
			bindingDevices = append(bindingDevices, deviceID)
		}
		sort.Strings(bindingDevices)
		for _, deviceID := range bindingDevices {
			anchorIDs := make([]string, 0, len(m.bindings[deviceID]))
			for anchorID := range m.bindings[deviceID] {
				anchorIDs = append(anchorIDs, anchorID)
			}
			sort.Strings(anchorIDs)
			sm.Bindings = append(sm.Bindings, snapshotBindingGroup{
				DeviceID:  deviceID,
				AnchorIDs: anchorIDs,
			})
		}

		relocalizationDevices := make([]string, 0, len(m.relocalizations))
		for deviceID := range m.relocalizations {
			relocalizationDevices = append(relocalizationDevices, deviceID)
		}
		sort.Strings(relocalizationDevices)
		for _, deviceID := range relocalizationDevices {
			binding := m.relocalizations[deviceID]
			sm.Relocalizations = append(sm.Relocalizations, snapshotRelocalization{
				DeviceID: binding.DeviceID,
				Pose:     binding.Pose,
				Offsets:  cloneOffsets(binding.Offsets),
			})
		}

		data.Maps = append(data.Maps, sm)
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Payload:  payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the complete fusion state from a snapshot payload.
func (f *XrAnchorFusion) Restore(payload []byte) error {
	if len(payload) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeStrict(payload, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	checksum, err := hex.DecodeString(envelope.Checksum)
	if err != nil || len(checksum) != sha256.Size {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if subtle.ConstantTimeCompare(checksum, sum[:]) != 1 {
		return ErrBadSnapshot
	}

	var data snapshotData
	if err := decodeStrict(envelope.Payload, &data); err != nil {
		return ErrBadSnapshot
	}
	config := data.Config
	if config.MaxMaps <= 0 || config.MaxDevicesPerMap <= 0 || config.MaxAnchorsPerMap <= 0 ||
		config.MaxObservationsPerAnchor <= 0 || config.MaxBindingsPerDevice <= 0 ||
		config.MergeDistance <= 0 || math.IsNaN(config.MergeDistance) || math.IsInf(config.MergeDistance, 0) ||
		config.ObservationWindow <= 0 {
		return ErrBadSnapshot
	}
	config = normalizeConfig(config)

	maps, devices, anchors, err := buildRestoredState(&data, config)
	if err != nil {
		return ErrBadSnapshot
	}

	f.mu.Lock()
	f.config = config
	f.maps = maps
	f.devices = devices
	f.anchors = anchors
	f.mu.Unlock()
	return nil
}

func buildRestoredState(data *snapshotData, config FusionConfig) (map[string]*mapRuntime, map[string]string, map[string]*sharedAnchor, error) {
	if len(data.Maps) > config.MaxMaps {
		return nil, nil, nil, ErrBadSnapshot
	}

	maps := make(map[string]*mapRuntime, len(data.Maps))
	devices := make(map[string]string)
	anchors := make(map[string]*sharedAnchor)

	for _, sm := range data.Maps {
		mapID := strings.TrimSpace(sm.ID)
		if mapID == "" || sm.NextAnchorSeq < 0 {
			return nil, nil, nil, ErrBadSnapshot
		}
		if _, exists := maps[mapID]; exists {
			return nil, nil, nil, ErrBadSnapshot
		}
		m := &mapRuntime{
			id:              mapID,
			devices:         make(map[string]struct{}),
			observations:    make(map[string]*observation),
			anchors:         make(map[string]*sharedAnchor),
			bindings:        make(map[string]map[string]struct{}),
			relocalizations: make(map[string]Binding),
			nextAnchorSeq:   sm.NextAnchorSeq,
		}

		for _, rawDeviceID := range sm.Devices {
			deviceID := strings.TrimSpace(rawDeviceID)
			if deviceID == "" {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, exists := m.devices[deviceID]; exists {
				return nil, nil, nil, ErrBadSnapshot
			}
			if len(m.devices) >= config.MaxDevicesPerMap {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, exists := devices[deviceID]; exists {
				return nil, nil, nil, ErrBadSnapshot
			}
			m.devices[deviceID] = struct{}{}
			devices[deviceID] = mapID
		}

		for _, sa := range sm.Anchors {
			anchorID := strings.TrimSpace(sa.ID)
			localAnchorID := strings.TrimSpace(sa.AnchorID)
			if anchorID == "" || localAnchorID == "" || sa.UpdatedAt.IsZero() ||
				!validPose(sa.Pose) || !validConfidence(sa.Confidence) {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, exists := anchors[anchorID]; exists {
				return nil, nil, nil, ErrBadSnapshot
			}
			if len(m.anchors) >= config.MaxAnchorsPerMap {
				return nil, nil, nil, ErrBadSnapshot
			}
			anchor := &sharedAnchor{
				ID:         anchorID,
				MapID:      mapID,
				AnchorID:   localAnchorID,
				Pose:       sa.Pose,
				Confidence: sa.Confidence,
				UpdatedAt:  sa.UpdatedAt,
			}
			m.anchors[anchorID] = anchor
			anchors[anchorID] = anchor
		}

		observationCounts := make(map[string]int, len(m.anchors))
		for _, so := range sm.Observations {
			deviceID := strings.TrimSpace(so.DeviceID)
			localAnchorID := strings.TrimSpace(so.AnchorID)
			sharedAnchorID := strings.TrimSpace(so.SharedAnchorID)
			if deviceID == "" || localAnchorID == "" || sharedAnchorID == "" ||
				!validPose(so.Pose) || !validConfidence(so.Confidence) || so.At.IsZero() {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, ok := m.devices[deviceID]; !ok {
				return nil, nil, nil, ErrBadSnapshot
			}
			anchor, ok := m.anchors[sharedAnchorID]
			if !ok || anchor.AnchorID != localAnchorID {
				return nil, nil, nil, ErrBadSnapshot
			}
			key := observationKey(deviceID, localAnchorID)
			if _, exists := m.observations[key]; exists {
				return nil, nil, nil, ErrBadSnapshot
			}
			observationCounts[sharedAnchorID]++
			if observationCounts[sharedAnchorID] > config.MaxObservationsPerAnchor {
				return nil, nil, nil, ErrBadSnapshot
			}
			m.observations[key] = &observation{
				DeviceID:       deviceID,
				AnchorID:       localAnchorID,
				Pose:           so.Pose,
				Confidence:     so.Confidence,
				At:             so.At,
				SharedAnchorID: sharedAnchorID,
			}
		}
		for anchorID := range m.anchors {
			if observationCounts[anchorID] == 0 {
				return nil, nil, nil, ErrBadSnapshot
			}
		}

		seenBindingGroups := make(map[string]struct{}, len(sm.Bindings))
		for _, group := range sm.Bindings {
			deviceID := strings.TrimSpace(group.DeviceID)
			if deviceID == "" {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, ok := m.devices[deviceID]; !ok {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, exists := seenBindingGroups[deviceID]; exists {
				return nil, nil, nil, ErrBadSnapshot
			}
			seenBindingGroups[deviceID] = struct{}{}
			bindings := make(map[string]struct{}, len(group.AnchorIDs))
			for _, rawAnchorID := range group.AnchorIDs {
				bindingAnchorID := strings.TrimSpace(rawAnchorID)
				if bindingAnchorID == "" {
					return nil, nil, nil, ErrBadSnapshot
				}
				anchor, ok := m.anchors[bindingAnchorID]
				if !ok || anchor.MapID != mapID {
					return nil, nil, nil, ErrBadSnapshot
				}
				if _, exists := bindings[bindingAnchorID]; exists {
					return nil, nil, nil, ErrBadSnapshot
				}
				if len(bindings) >= config.MaxBindingsPerDevice {
					return nil, nil, nil, ErrBadSnapshot
				}
				bindings[bindingAnchorID] = struct{}{}
			}
			m.bindings[deviceID] = bindings
		}

		seenRelocalizations := make(map[string]struct{}, len(sm.Relocalizations))
		for _, sr := range sm.Relocalizations {
			deviceID := strings.TrimSpace(sr.DeviceID)
			if deviceID == "" || !validPose(sr.Pose) {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, ok := m.devices[deviceID]; !ok {
				return nil, nil, nil, ErrBadSnapshot
			}
			if _, exists := seenRelocalizations[deviceID]; exists {
				return nil, nil, nil, ErrBadSnapshot
			}
			seenRelocalizations[deviceID] = struct{}{}
			offsets := make(map[string]Pose, len(sr.Offsets))
			for rawAnchorID, offset := range sr.Offsets {
				anchorID := strings.TrimSpace(rawAnchorID)
				if anchorID == "" || !validPose(offset) {
					return nil, nil, nil, ErrBadSnapshot
				}
				offsets[anchorID] = offset
			}
			m.relocalizations[deviceID] = Binding{DeviceID: deviceID, Pose: sr.Pose, Offsets: offsets}
		}

		for _, anchor := range m.anchors {
			refreshAnchor(m, anchor, config.ObservationWindow)
		}
		maps[mapID] = m
	}

	return maps, devices, anchors, nil
}

func decodeStrict(payload []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func validPose(pose Pose) bool {
	return isFinite(pose.X) && isFinite(pose.Y) && isFinite(pose.Z)
}

func validConfidence(confidence float64) bool {
	return confidence > 0 && confidence <= 1 && !math.IsNaN(confidence) && !math.IsInf(confidence, 0)
}

func isFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func observationKey(deviceID, anchorID string) string {
	return deviceID + "\x00" + anchorID
}

func memberKey(deviceID, anchorID string) string {
	return deviceID + ":" + anchorID
}

func (f *XrAnchorFusion) nearestAnchorLocked(m *mapRuntime, localAnchorID string, pose Pose) *sharedAnchor {
	var best *sharedAnchor
	bestDistance := math.Inf(1)
	for _, anchor := range m.anchors {
		if anchor.AnchorID != localAnchorID {
			continue
		}
		distance := poseDistance(pose, anchor.Pose)
		if distance > f.config.MergeDistance {
			continue
		}
		if best == nil || distance < bestDistance || (distance == bestDistance && anchor.ID < best.ID) {
			best = anchor
			bestDistance = distance
		}
	}
	return best
}

func poseDistance(a, b Pose) float64 {
	return math.Hypot(math.Hypot(a.X-b.X, a.Y-b.Y), a.Z-b.Z)
}

func (f *XrAnchorFusion) observationCountLocked(m *mapRuntime, sharedAnchorID string) int {
	count := 0
	for _, obs := range m.observations {
		if obs.SharedAnchorID == sharedAnchorID {
			count++
		}
	}
	return count
}

func (f *XrAnchorFusion) createAnchorLocked(m *mapRuntime, localAnchorID string) *sharedAnchor {
	for {
		m.nextAnchorSeq++
		anchorID := m.id + "|" + localAnchorID + "|" + strconv.FormatInt(m.nextAnchorSeq, 10)
		if _, exists := f.anchors[anchorID]; exists {
			continue
		}
		anchor := &sharedAnchor{
			ID:       anchorID,
			MapID:    m.id,
			AnchorID: localAnchorID,
		}
		m.anchors[anchorID] = anchor
		f.anchors[anchorID] = anchor
		return anchor
	}
}

func refreshAnchor(m *mapRuntime, anchor *sharedAnchor, window time.Duration) {
	var latest time.Time
	for _, obs := range m.observations {
		if obs.SharedAnchorID == anchor.ID && obs.At.After(latest) {
			latest = obs.At
		}
	}
	if latest.IsZero() {
		anchor.Members = []string{}
		anchor.Observations = 0
		return
	}

	cutoff := latest.Add(-window)
	memberSet := make(map[string]struct{})
	var sumWeight, sumX, sumY, sumZ, sumConfidenceSquared float64
	observations := 0
	for _, obs := range m.observations {
		if obs.SharedAnchorID != anchor.ID || obs.At.Before(cutoff) {
			continue
		}
		weight := obs.Confidence
		sumWeight += weight
		sumX += obs.Pose.X * weight
		sumY += obs.Pose.Y * weight
		sumZ += obs.Pose.Z * weight
		sumConfidenceSquared += weight * weight
		memberSet[memberKey(obs.DeviceID, obs.AnchorID)] = struct{}{}
		observations++
	}

	if sumWeight > 0 {
		anchor.Pose = Pose{X: sumX / sumWeight, Y: sumY / sumWeight, Z: sumZ / sumWeight}
		anchor.Confidence = sumConfidenceSquared / sumWeight
	}
	members := make([]string, 0, len(memberSet))
	for member := range memberSet {
		members = append(members, member)
	}
	sort.Strings(members)
	anchor.Members = members
	anchor.Observations = observations
	anchor.UpdatedAt = latest
}

func cloneAnchor(anchor *sharedAnchor) Anchor {
	return Anchor{
		ID:           anchor.ID,
		MapID:        anchor.MapID,
		AnchorID:     anchor.AnchorID,
		Pose:         anchor.Pose,
		Confidence:   anchor.Confidence,
		Members:      append([]string{}, anchor.Members...),
		Observations: anchor.Observations,
		UpdatedAt:    anchor.UpdatedAt,
	}
}

func cloneBinding(binding Binding) Binding {
	return Binding{
		DeviceID: binding.DeviceID,
		Pose:     binding.Pose,
		Offsets:  cloneOffsets(binding.Offsets),
	}
}

func cloneOffsets(offsets map[string]Pose) map[string]Pose {
	copied := make(map[string]Pose, len(offsets))
	for anchorID, offset := range offsets {
		copied[anchorID] = offset
	}
	return copied
}
