package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant      = errors.New("invalid tenant")
	ErrInvalidItem        = errors.New("invalid item")
	ErrItemNotFound       = errors.New("item not found")
	ErrDuplicateItem      = errors.New("duplicate item")
	ErrTenantCapacity     = errors.New("tenant item capacity exhausted")
	ErrPendingCapacity    = errors.New("tenant pending delivery capacity exhausted")
	ErrInvalidClass       = errors.New("invalid classification")
	ErrInvalidDestination = errors.New("invalid destination")
	ErrInvalidDelivery    = errors.New("invalid delivery")
	ErrDuplicateDelivery  = errors.New("duplicate delivery")
	ErrDeliveryNotFound   = errors.New("delivery not found")
	ErrAlreadyDecided     = errors.New("delivery already decided")
	ErrInvalidException   = errors.New("invalid license exception")
	ErrInvalidEndUser     = errors.New("invalid end user")
	ErrInvalidDeclaration = errors.New("invalid declaration")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

// ClassCode is the severity of a controlled item classification.
type ClassCode int

const (
	ClassNotListed ClassCode = iota
	ClassDualUse
	ClassMunitions
	ClassProhibited
)

// Item states.
const (
	ItemRegistered = "registered"
	ItemClassified = "classified"
)

// Delivery states.
const (
	DeliveryPending  = "pending"
	DeliveryReleased = "released"
	DeliveryDenied   = "denied"
)

// Decision reasons recorded on a delivery.
const (
	ReasonEmbargo            = "embargo"
	ReasonProhibited         = "prohibited_class"
	ReasonLicenseRequired    = "license_required"
	ReasonLicenseException   = "license_exception"
	ReasonNoLicenseRequired  = "no_license_required"
	ReasonNotClassified      = "not_classified"
	ReasonMissingDeclaration = "missing_declaration"
	ReasonEndUserUnverified  = "end_user_unverified"
)

// Defaults applied when the gate configuration leaves a field unset.
const (
	DefaultMaxItemsPerTenant   = 50
	DefaultMaxPendingPerTenant = 20
)

const (
	snapshotMagic   = "gsb-export-control-gate"
	snapshotVersion = 1
)

// GateConfig carries the per-tenant capacity of the gate.
type GateConfig struct {
	MaxItemsPerTenant   int
	MaxPendingPerTenant int
}

// ItemSpec is the registration payload of a controlled item.
type ItemSpec struct {
	ID   string
	Name string
	ECCN string
}

// Item is one registered controlled item.
type Item struct {
	ID           string
	Tenant       string
	Name         string
	ECCN         string
	Status       string
	ClassVersion int
	Strictest    ClassCode
}

// Classification is one classification record of an item.
type Classification struct {
	ItemID       string
	Class        ClassCode
	Jurisdiction string
	Version      int
	At           time.Time
}

// DestinationRule describes the control status of one destination.
type DestinationRule struct {
	Embargoed       bool
	LicenseRequired bool
}

// LicenseException is a reusable exception registered by a tenant.
type LicenseException struct {
	ID          string
	Tenant      string
	Destination string
	MaxClass    ClassCode
	ExpiresAt   time.Time
}

// DeliveryRequest is the submission payload of one delivery.
type DeliveryRequest struct {
	ID          string
	ItemID      string
	Destination string
	EndUser     string
	EndUse      string
}

// Delivery is one delivery adjudication record.
type Delivery struct {
	ID                 string
	Tenant             string
	ItemID             string
	Destination        string
	EndUser            string
	EndUse             string
	Status             string
	Reason             string
	ClassVersion       int
	DecidedAt          time.Time
	EndUserInvalidated bool
	InvalidationReason string
	InvalidatedAt      time.Time
}

// Decision is the outcome of an adjudication.
type Decision struct {
	DeliveryID   string
	Status       string
	Reason       string
	ClassVersion int
}

// TenantStats reports the tenant wide counters of the gate.
type TenantStats struct {
	Items    int
	Pending  int
	Released int
	Denied   int
}

type itemState struct {
	item            Item
	classifications []Classification
}

type tenantState struct {
	items             map[string]*itemState
	deliveries        map[string]Delivery
	destinationRules  map[string]DestinationRule
	licenseExceptions map[string]LicenseException
	verifiedEndUsers  map[string]bool
}

// ExportControlGate is the export control admission ledger.
type ExportControlGate struct {
	mu      sync.Mutex
	cfg     GateConfig
	now     time.Time
	tenants map[string]*tenantState
}

func normalizeConfig(cfg GateConfig) GateConfig {
	if cfg.MaxItemsPerTenant <= 0 {
		cfg.MaxItemsPerTenant = DefaultMaxItemsPerTenant
	}
	if cfg.MaxPendingPerTenant <= 0 {
		cfg.MaxPendingPerTenant = DefaultMaxPendingPerTenant
	}
	return cfg
}

func newTenantState() *tenantState {
	return &tenantState{
		items:             make(map[string]*itemState),
		deliveries:        make(map[string]Delivery),
		destinationRules:  make(map[string]DestinationRule),
		licenseExceptions: make(map[string]LicenseException),
		verifiedEndUsers:  make(map[string]bool),
	}
}

// NewExportControlGate builds an empty gate with the given capacity.
func NewExportControlGate(cfg GateConfig) *ExportControlGate {
	return &ExportControlGate{
		cfg:     normalizeConfig(cfg),
		now:     time.Now(),
		tenants: make(map[string]*tenantState),
	}
}

func validTenant(tenant string) bool {
	return strings.TrimSpace(tenant) != ""
}

func validID(id string) bool {
	return strings.TrimSpace(id) != ""
}

func validClass(class ClassCode) bool {
	return class >= ClassNotListed && class <= ClassProhibited
}

func validItemStatus(status string) bool {
	return status == ItemRegistered || status == ItemClassified
}

func validDeliveryStatus(status string) bool {
	return status == DeliveryPending || status == DeliveryReleased || status == DeliveryDenied
}

// SetNow injects the clock used by classification and adjudication.
func (g *ExportControlGate) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

func (g *ExportControlGate) tenantLocked(tenant string) *tenantState {
	return g.tenants[tenant]
}

func (g *ExportControlGate) ensureTenantLocked(tenant string) *tenantState {
	tenantState := g.tenants[tenant]
	if tenantState == nil {
		tenantState = newTenantState()
		g.tenants[tenant] = tenantState
	}
	return tenantState
}

// RegisterItem registers one controlled item for a tenant.
func (g *ExportControlGate) RegisterItem(tenant string, spec ItemSpec) (Item, error) {
	if !validTenant(tenant) {
		return Item{}, ErrInvalidTenant
	}
	if !validID(spec.ID) {
		return Item{}, ErrInvalidItem
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState != nil {
		if _, exists := tenantState.items[spec.ID]; exists {
			return Item{}, ErrDuplicateItem
		}
		if len(tenantState.items) >= g.cfg.MaxItemsPerTenant {
			return Item{}, ErrTenantCapacity
		}
	}
	tenantState = g.ensureTenantLocked(tenant)

	item := Item{
		ID:        spec.ID,
		Tenant:    tenant,
		Name:      spec.Name,
		ECCN:      spec.ECCN,
		Status:    ItemRegistered,
		Strictest: ClassNotListed,
	}
	tenantState.items[item.ID] = &itemState{item: item}
	return item, nil
}

// ClassifyItem appends a classification record to an item.
func (g *ExportControlGate) ClassifyItem(tenant, itemID string, class ClassCode, jurisdiction string) (Classification, error) {
	if !validTenant(tenant) {
		return Classification{}, ErrInvalidTenant
	}
	if !validID(itemID) {
		return Classification{}, ErrInvalidItem
	}
	if !validClass(class) {
		return Classification{}, ErrInvalidClass
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState == nil {
		return Classification{}, ErrItemNotFound
	}
	itemState := tenantState.items[itemID]
	if itemState == nil {
		return Classification{}, ErrItemNotFound
	}

	classification := Classification{
		ItemID:       itemID,
		Class:        class,
		Jurisdiction: jurisdiction,
		Version:      itemState.item.ClassVersion + 1,
		At:           g.now,
	}
	itemState.classifications = append(itemState.classifications, classification)
	itemState.item.Status = ItemClassified
	itemState.item.ClassVersion = classification.Version
	if class > itemState.item.Strictest {
		itemState.item.Strictest = class
	}
	return classification, nil
}

// SetDestinationRule replaces the rule of one destination.
func (g *ExportControlGate) SetDestinationRule(tenant, destination string, rule DestinationRule) error {
	if !validTenant(tenant) {
		return ErrInvalidTenant
	}
	if !validID(destination) {
		return ErrInvalidDestination
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.ensureTenantLocked(tenant)
	tenantState.destinationRules[destination] = rule
	return nil
}

// RegisterLicenseException stores a license exception for a tenant.
func (g *ExportControlGate) RegisterLicenseException(tenant string, ex LicenseException) error {
	if !validTenant(tenant) {
		return ErrInvalidTenant
	}
	if !validID(ex.ID) || !validID(ex.Destination) || !validClass(ex.MaxClass) || ex.ExpiresAt.IsZero() {
		return ErrInvalidException
	}
	if ex.Tenant != "" && ex.Tenant != tenant {
		return ErrInvalidException
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	ex.Tenant = tenant
	g.ensureTenantLocked(tenant).licenseExceptions[ex.ID] = ex
	return nil
}

// VerifyEndUser marks an end user as verified for a tenant.
func (g *ExportControlGate) VerifyEndUser(tenant, endUser string) error {
	if !validTenant(tenant) {
		return ErrInvalidTenant
	}
	if !validID(endUser) {
		return ErrInvalidEndUser
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.ensureTenantLocked(tenant).verifiedEndUsers[endUser] = true
	return nil
}

// InvalidateEndUser revokes a verification and reports released deliveries of
// that end user so they can be recalled and traced.
func (g *ExportControlGate) InvalidateEndUser(tenant, endUser, reason string) ([]Delivery, error) {
	if !validTenant(tenant) {
		return nil, ErrInvalidTenant
	}
	if !validID(endUser) {
		return nil, ErrInvalidEndUser
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState == nil {
		return []Delivery{}, nil
	}
	delete(tenantState.verifiedEndUsers, endUser)

	invalidated := make([]Delivery, 0)
	for id, delivery := range tenantState.deliveries {
		if delivery.Status != DeliveryReleased || delivery.EndUser != endUser {
			continue
		}
		if !delivery.EndUserInvalidated {
			delivery.EndUserInvalidated = true
			delivery.InvalidationReason = reason
			delivery.InvalidatedAt = g.now
			tenantState.deliveries[id] = delivery
		}
		invalidated = append(invalidated, delivery)
	}
	sort.Slice(invalidated, func(i, j int) bool {
		return invalidated[i].ID < invalidated[j].ID
	})
	return invalidated, nil
}

// SubmitDelivery accepts one delivery request in pending state.
func (g *ExportControlGate) SubmitDelivery(tenant string, req DeliveryRequest) (Delivery, error) {
	if !validTenant(tenant) {
		return Delivery{}, ErrInvalidTenant
	}
	if !validID(req.ID) {
		return Delivery{}, ErrInvalidDelivery
	}
	if !validID(req.ItemID) {
		return Delivery{}, ErrInvalidItem
	}
	if !validID(req.Destination) {
		return Delivery{}, ErrInvalidDestination
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState != nil {
		if _, exists := tenantState.deliveries[req.ID]; exists {
			return Delivery{}, ErrDuplicateDelivery
		}
		if tenantState.items[req.ItemID] == nil {
			return Delivery{}, ErrItemNotFound
		}
		if countPendingLocked(tenantState) >= g.cfg.MaxPendingPerTenant {
			return Delivery{}, ErrPendingCapacity
		}
	} else {
		return Delivery{}, ErrItemNotFound
	}

	delivery := Delivery{
		ID:          req.ID,
		Tenant:      tenant,
		ItemID:      req.ItemID,
		Destination: req.Destination,
		EndUser:     req.EndUser,
		EndUse:      req.EndUse,
		Status:      DeliveryPending,
	}
	tenantState.deliveries[delivery.ID] = delivery
	return delivery, nil
}

func (g *ExportControlGate) validLicenseExceptionLocked(tenantState *tenantState, destination string, strictest ClassCode) bool {
	for _, ex := range tenantState.licenseExceptions {
		if ex.Destination != destination {
			continue
		}
		if !g.now.Before(ex.ExpiresAt) {
			continue
		}
		if ex.MaxClass >= strictest {
			return true
		}
	}
	return false
}

func (g *ExportControlGate) recordDecisionLocked(tenantState *tenantState, delivery Delivery, status, reason string, version int) Decision {
	delivery.Status = status
	delivery.Reason = reason
	delivery.ClassVersion = version
	delivery.DecidedAt = g.now
	tenantState.deliveries[delivery.ID] = delivery
	return Decision{
		DeliveryID:   delivery.ID,
		Status:       status,
		Reason:       reason,
		ClassVersion: version,
	}
}

// Adjudicate decides a pending delivery.
func (g *ExportControlGate) Adjudicate(tenant, deliveryID string) (Decision, error) {
	if !validTenant(tenant) {
		return Decision{}, ErrInvalidTenant
	}
	if !validID(deliveryID) {
		return Decision{}, ErrInvalidDelivery
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState == nil {
		return Decision{}, ErrDeliveryNotFound
	}
	delivery, exists := tenantState.deliveries[deliveryID]
	if !exists {
		return Decision{}, ErrDeliveryNotFound
	}
	if delivery.Status != DeliveryPending {
		return Decision{}, ErrAlreadyDecided
	}
	itemState := tenantState.items[delivery.ItemID]
	if itemState == nil {
		return Decision{}, ErrItemNotFound
	}

	item := itemState.item
	rule := tenantState.destinationRules[delivery.Destination]

	if rule.Embargoed {
		return g.recordDecisionLocked(tenantState, delivery, DeliveryDenied, ReasonEmbargo, item.ClassVersion), nil
	}
	if item.Status != ItemClassified || item.ClassVersion == 0 {
		return g.recordDecisionLocked(tenantState, delivery, DeliveryPending, ReasonNotClassified, item.ClassVersion), nil
	}
	if item.Strictest == ClassProhibited {
		return g.recordDecisionLocked(tenantState, delivery, DeliveryDenied, ReasonProhibited, item.ClassVersion), nil
	}
	if !validID(delivery.EndUser) || !validID(delivery.EndUse) {
		return g.recordDecisionLocked(tenantState, delivery, DeliveryPending, ReasonMissingDeclaration, item.ClassVersion), nil
	}
	if !tenantState.verifiedEndUsers[delivery.EndUser] {
		return g.recordDecisionLocked(tenantState, delivery, DeliveryPending, ReasonEndUserUnverified, item.ClassVersion), nil
	}

	licenseRequired := rule.LicenseRequired || item.Strictest >= ClassMunitions
	if !licenseRequired {
		return g.recordDecisionLocked(tenantState, delivery, DeliveryReleased, ReasonNoLicenseRequired, item.ClassVersion), nil
	}
	if g.validLicenseExceptionLocked(tenantState, delivery.Destination, item.Strictest) {
		return g.recordDecisionLocked(tenantState, delivery, DeliveryReleased, ReasonLicenseException, item.ClassVersion), nil
	}
	return g.recordDecisionLocked(tenantState, delivery, DeliveryDenied, ReasonLicenseRequired, item.ClassVersion), nil
}

// Delivery returns one delivery record by identifier.
func (g *ExportControlGate) Delivery(tenant, deliveryID string) (Delivery, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState == nil {
		return Delivery{}, false
	}
	delivery, ok := tenantState.deliveries[deliveryID]
	return delivery, ok
}

// Item returns one item record by identifier.
func (g *ExportControlGate) Item(tenant, itemID string) (Item, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState == nil {
		return Item{}, false
	}
	itemState := tenantState.items[itemID]
	if itemState == nil {
		return Item{}, false
	}
	return itemState.item, true
}

func countPendingLocked(tenantState *tenantState) int {
	pending := 0
	for _, delivery := range tenantState.deliveries {
		if delivery.Status == DeliveryPending {
			pending++
		}
	}
	return pending
}

// PendingDeliveries reports the number of pending deliveries of a tenant.
func (g *ExportControlGate) PendingDeliveries(tenant string) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState == nil {
		return 0
	}
	return countPendingLocked(tenantState)
}

// Stats reports the tenant wide counters.
func (g *ExportControlGate) Stats(tenant string) TenantStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	tenantState := g.tenantLocked(tenant)
	if tenantState == nil {
		return TenantStats{}
	}
	stats := TenantStats{Items: len(tenantState.items)}
	for _, delivery := range tenantState.deliveries {
		switch delivery.Status {
		case DeliveryPending:
			stats.Pending++
		case DeliveryReleased:
			stats.Released++
		case DeliveryDenied:
			stats.Denied++
		}
	}
	return stats
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type itemSnapshot struct {
	Item            Item             `json:"item"`
	Classifications []Classification `json:"classifications"`
}

type tenantSnapshot struct {
	Items             map[string]itemSnapshot     `json:"items"`
	Deliveries        map[string]Delivery         `json:"deliveries"`
	DestinationRules  map[string]DestinationRule  `json:"destination_rules"`
	LicenseExceptions map[string]LicenseException `json:"license_exceptions"`
	VerifiedEndUsers  map[string]bool             `json:"verified_end_users"`
}

type gateSnapshot struct {
	Config  GateConfig                `json:"config"`
	Now     time.Time                 `json:"now"`
	Tenants map[string]tenantSnapshot `json:"tenants"`
}

func snapshotStateLocked(g *ExportControlGate) gateSnapshot {
	snapshot := gateSnapshot{
		Config:  g.cfg,
		Now:     g.now,
		Tenants: make(map[string]tenantSnapshot, len(g.tenants)),
	}
	for tenant, state := range g.tenants {
		tenantSnapshot := tenantSnapshot{
			Items:             make(map[string]itemSnapshot, len(state.items)),
			Deliveries:        make(map[string]Delivery, len(state.deliveries)),
			DestinationRules:  make(map[string]DestinationRule, len(state.destinationRules)),
			LicenseExceptions: make(map[string]LicenseException, len(state.licenseExceptions)),
			VerifiedEndUsers:  make(map[string]bool, len(state.verifiedEndUsers)),
		}
		for id, itemState := range state.items {
			classifications := make([]Classification, len(itemState.classifications))
			copy(classifications, itemState.classifications)
			tenantSnapshot.Items[id] = itemSnapshot{
				Item:            itemState.item,
				Classifications: classifications,
			}
		}
		for id, delivery := range state.deliveries {
			tenantSnapshot.Deliveries[id] = delivery
		}
		for destination, rule := range state.destinationRules {
			tenantSnapshot.DestinationRules[destination] = rule
		}
		for id, ex := range state.licenseExceptions {
			tenantSnapshot.LicenseExceptions[id] = ex
		}
		for endUser, verified := range state.verifiedEndUsers {
			tenantSnapshot.VerifiedEndUsers[endUser] = verified
		}
		snapshot.Tenants[tenant] = tenantSnapshot
	}
	return snapshot
}

// Snapshot serialises the complete gate state.
func (g *ExportControlGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	payload, err := json.Marshal(snapshotStateLocked(g))
	g.mu.Unlock()
	if err != nil {
		return nil, err
	}

	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

func decodeSnapshot(data []byte) (gateSnapshot, error) {
	if len(data) == 0 {
		return gateSnapshot{}, ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeSnapshotJSON(data, &envelope); err != nil {
		return gateSnapshot{}, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return gateSnapshot{}, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return gateSnapshot{}, ErrBadSnapshot
	}

	var snapshot gateSnapshot
	if err := decodeSnapshotJSON(envelope.Payload, &snapshot); err != nil {
		return gateSnapshot{}, ErrBadSnapshot
	}
	return snapshot, nil
}

func decodeSnapshotJSON(data []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	return nil
}

func restoreTenant(tenant string, source tenantSnapshot) (*tenantState, error) {
	if !validTenant(tenant) {
		return nil, ErrBadSnapshot
	}
	state := newTenantState()

	for id, itemSnapshot := range source.Items {
		item := itemSnapshot.Item
		if !validID(id) || item.ID != id || item.Tenant != tenant || !validItemStatus(item.Status) {
			return nil, ErrBadSnapshot
		}
		if item.ClassVersion < 0 || !validClass(item.Strictest) {
			return nil, ErrBadSnapshot
		}

		classifications := make([]Classification, len(itemSnapshot.Classifications))
		copy(classifications, itemSnapshot.Classifications)
		previousVersion := 0
		strictest := ClassNotListed
		for _, classification := range classifications {
			if classification.ItemID != id || classification.Version <= previousVersion || !validClass(classification.Class) {
				return nil, ErrBadSnapshot
			}
			previousVersion = classification.Version
			if classification.Class > strictest {
				strictest = classification.Class
			}
		}

		switch item.Status {
		case ItemRegistered:
			if item.ClassVersion != 0 || item.Strictest != ClassNotListed || len(classifications) != 0 {
				return nil, ErrBadSnapshot
			}
		case ItemClassified:
			if len(classifications) == 0 || item.ClassVersion != previousVersion || item.Strictest != strictest {
				return nil, ErrBadSnapshot
			}
		}
		state.items[id] = &itemState{item: item, classifications: classifications}
	}

	for id, delivery := range source.Deliveries {
		if !validID(id) || delivery.ID != id || delivery.Tenant != tenant || !validDeliveryStatus(delivery.Status) {
			return nil, ErrBadSnapshot
		}
		itemState := state.items[delivery.ItemID]
		if itemState == nil || delivery.ClassVersion < 0 || delivery.ClassVersion > itemState.item.ClassVersion {
			return nil, ErrBadSnapshot
		}
		if delivery.Status == DeliveryReleased && !validID(delivery.Reason) {
			return nil, ErrBadSnapshot
		}
		state.deliveries[id] = delivery
	}

	for destination, rule := range source.DestinationRules {
		if !validID(destination) {
			return nil, ErrBadSnapshot
		}
		state.destinationRules[destination] = rule
	}
	for id, ex := range source.LicenseExceptions {
		if !validID(id) || ex.ID != id || ex.Tenant != tenant || !validID(ex.Destination) ||
			!validClass(ex.MaxClass) || ex.ExpiresAt.IsZero() {
			return nil, ErrBadSnapshot
		}
		state.licenseExceptions[id] = ex
	}
	for endUser, verified := range source.VerifiedEndUsers {
		if !validID(endUser) {
			return nil, ErrBadSnapshot
		}
		state.verifiedEndUsers[endUser] = verified
	}
	return state, nil
}

// Restore replaces the gate state from a snapshot payload.
func (g *ExportControlGate) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	restoredTenants := make(map[string]*tenantState, len(snapshot.Tenants))
	for tenant, tenantSnapshot := range snapshot.Tenants {
		state, err := restoreTenant(tenant, tenantSnapshot)
		if err != nil {
			return ErrBadSnapshot
		}
		restoredTenants[tenant] = state
	}

	g.mu.Lock()
	g.cfg = normalizeConfig(snapshot.Config)
	g.now = snapshot.Now
	g.tenants = restoredTenants
	g.mu.Unlock()
	return nil
}
