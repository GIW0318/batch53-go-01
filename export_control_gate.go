package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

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
	ID           string
	Tenant       string
	ItemID       string
	Destination  string
	EndUser      string
	EndUse       string
	Status       string
	Reason       string
	ClassVersion int
	DecidedAt    time.Time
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

// ExportControlGate is the export control admission ledger.
type ExportControlGate struct {
	mu  sync.Mutex
	cfg GateConfig
}

// NewExportControlGate builds an empty gate with the given capacity.
func NewExportControlGate(cfg GateConfig) *ExportControlGate {
	return &ExportControlGate{cfg: cfg}
}

// SetNow injects the clock used by classification and adjudication.
func (g *ExportControlGate) SetNow(now time.Time) {
}

// RegisterItem registers one controlled item for a tenant.
func (g *ExportControlGate) RegisterItem(tenant string, spec ItemSpec) (Item, error) {
	return Item{}, errNotImplemented
}

// ClassifyItem appends a classification record to an item.
func (g *ExportControlGate) ClassifyItem(tenant, itemID string, class ClassCode, jurisdiction string) (Classification, error) {
	return Classification{}, errNotImplemented
}

// SetDestinationRule replaces the rule of one destination.
func (g *ExportControlGate) SetDestinationRule(tenant, destination string, rule DestinationRule) error {
	return errNotImplemented
}

// RegisterLicenseException stores a license exception for a tenant.
func (g *ExportControlGate) RegisterLicenseException(tenant string, ex LicenseException) error {
	return errNotImplemented
}

// VerifyEndUser marks an end user as verified for a tenant.
func (g *ExportControlGate) VerifyEndUser(tenant, endUser string) error {
	return errNotImplemented
}

// InvalidateEndUser revokes a verification and reports released deliveries of
// that end user so they can be recalled and traced.
func (g *ExportControlGate) InvalidateEndUser(tenant, endUser, reason string) ([]Delivery, error) {
	return nil, errNotImplemented
}

// SubmitDelivery accepts one delivery request in pending state.
func (g *ExportControlGate) SubmitDelivery(tenant string, req DeliveryRequest) (Delivery, error) {
	return Delivery{}, errNotImplemented
}

// Adjudicate decides a pending delivery.
func (g *ExportControlGate) Adjudicate(tenant, deliveryID string) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Delivery returns one delivery record by identifier.
func (g *ExportControlGate) Delivery(tenant, deliveryID string) (Delivery, bool) {
	return Delivery{}, false
}

// Item returns one item record by identifier.
func (g *ExportControlGate) Item(tenant, itemID string) (Item, bool) {
	return Item{}, false
}

// PendingDeliveries reports the number of pending deliveries of a tenant.
func (g *ExportControlGate) PendingDeliveries(tenant string) int {
	return 0
}

// Stats reports the tenant wide counters.
func (g *ExportControlGate) Stats(tenant string) TenantStats {
	return TenantStats{}
}

// Snapshot serialises the complete gate state.
func (g *ExportControlGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the gate state from a snapshot payload.
func (g *ExportControlGate) Restore(data []byte) error {
	return errNotImplemented
}
