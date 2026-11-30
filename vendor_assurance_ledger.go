package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidTenant          = errors.New("invalid tenant")
	ErrInvalidVendor          = errors.New("invalid vendor")
	ErrVendorNotFound         = errors.New("vendor not found")
	ErrDuplicateVendor        = errors.New("duplicate vendor")
	ErrVendorCapacity         = errors.New("tenant vendor capacity exhausted")
	ErrInvalidTier            = errors.New("invalid tier")
	ErrInvalidEvidence        = errors.New("invalid evidence")
	ErrDuplicateEvidence      = errors.New("duplicate evidence")
	ErrEvidenceCapacity       = errors.New("vendor evidence capacity exhausted")
	ErrInvalidConclusion      = errors.New("invalid conclusion")
	ErrInvalidSubcontractor   = errors.New("invalid subcontractor")
	ErrSubcontractorNotFound  = errors.New("subcontractor not found")
	ErrDuplicateSubcontractor = errors.New("duplicate subcontractor")
	ErrSubcontractorDepth     = errors.New("subcontractor depth exhausted")
	ErrNotApproved            = errors.New("vendor not approved for new procurement")
	ErrInvalidContract        = errors.New("invalid contract")
	ErrContractNotFound       = errors.New("contract not found")
	ErrDuplicateContract      = errors.New("duplicate contract")
	ErrRenewalNotAllowed      = errors.New("contract renewal outside grace window")
	ErrBadSnapshot            = errors.New("malformed snapshot payload")
)

// Tier is the criticality tier of a vendor.
type Tier int

const (
	TierLow Tier = iota
	TierMedium
	TierHigh
)

// EvidenceGrade is the strength of one evidence item.
type EvidenceGrade string

const (
	GradeStrong  EvidenceGrade = "strong"
	GradePartial EvidenceGrade = "partial"
	GradeWeak    EvidenceGrade = "weak"
)

// Conclusion is the assessment conclusion of a vendor or subcontractor.
type Conclusion string

const (
	ConclusionNone        Conclusion = ""
	ConclusionPass        Conclusion = "pass"
	ConclusionConditional Conclusion = "conditional"
	ConclusionFail        Conclusion = "fail"
)

// Vendor states.
const (
	VendorRegistered = "registered"
	VendorAssessing  = "assessing"
	VendorApproved   = "approved"
	VendorExpired    = "expired"
	VendorRejected   = "rejected"
)

// Defaults applied when the ledger configuration leaves a field unset.
const (
	DefaultMaxVendorsPerTenant   = 50
	DefaultMaxEvidencePerVendor  = 20
	DefaultMaxSubcontractorDepth = 3
)

// LedgerConfig carries the per-tenant capacity of the ledger.
type LedgerConfig struct {
	MaxVendorsPerTenant   int
	MaxEvidencePerVendor  int
	MaxSubcontractorDepth int
	EvidenceGrace         time.Duration
}

// VendorSpec is the registration payload of a vendor.
type VendorSpec struct {
	ID   string
	Name string
}

// Vendor is one registered supplier.
type Vendor struct {
	ID                string
	Tenant            string
	Name              string
	Tier              Tier
	Status            string
	Conclusion        Conclusion
	ConclusionVersion int
	SubRevision       int
}

// Evidence is one piece of vendor evidence with its own validity.
type Evidence struct {
	ID          string
	Kind        string
	Grade       EvidenceGrade
	ExpiresAt   time.Time
	SubmittedAt time.Time
}

// SubcontractorSpec is the registration payload of a subcontractor.
type SubcontractorSpec struct {
	ID         string
	ParentID   string
	Tier       Tier
	Conclusion Conclusion
}

// Subcontractor is one node of the subcontracting chain.
type Subcontractor struct {
	ID         string
	VendorID   string
	ParentID   string
	Tier       Tier
	Conclusion Conclusion
	Depth      int
}

// Assessment is one stored conclusion together with the evidence that drove it.
type Assessment struct {
	VendorID        string
	Conclusion      Conclusion
	WeakestEvidence string
	Version         int
	At              time.Time
	SubRevision     int
}

// Contract is one purchase contract registered while the vendor was approved.
type Contract struct {
	ID           string
	Tenant       string
	VendorID     string
	RegisteredAt time.Time
	Conclusion   Conclusion
}

// TenantStats reports the tenant wide counters of the ledger.
type TenantStats struct {
	Vendors  int
	Approved int
	Rejected int
	Due      int
}

type vendorRecord struct {
	vendor                   Vendor
	evidence                 []Evidence
	subcontractors           map[string]Subcontractor
	assessment               *Assessment
	evidenceRevision         int
	assessedEvidenceRevision int
}

type tenantRecord struct {
	vendors   map[string]*vendorRecord
	contracts map[string]Contract
}

// VendorAssuranceLedger keeps vendor evidence, conclusions and subcontractors.
type VendorAssuranceLedger struct {
	mu      sync.Mutex
	cfg     LedgerConfig
	now     time.Time
	tenants map[string]*tenantRecord
}

// NewVendorAssuranceLedger builds an empty ledger with the given capacity.
func NewVendorAssuranceLedger(cfg LedgerConfig) *VendorAssuranceLedger {
	return &VendorAssuranceLedger{
		cfg:     normalizeConfig(cfg),
		now:     time.Now(),
		tenants: make(map[string]*tenantRecord),
	}
}

func normalizeConfig(cfg LedgerConfig) LedgerConfig {
	if cfg.MaxVendorsPerTenant <= 0 {
		cfg.MaxVendorsPerTenant = DefaultMaxVendorsPerTenant
	}
	if cfg.MaxEvidencePerVendor <= 0 {
		cfg.MaxEvidencePerVendor = DefaultMaxEvidencePerVendor
	}
	if cfg.MaxSubcontractorDepth <= 0 {
		cfg.MaxSubcontractorDepth = DefaultMaxSubcontractorDepth
	}
	if cfg.EvidenceGrace < 0 {
		cfg.EvidenceGrace = 0
	}
	return cfg
}

func validText(s string) bool {
	return strings.TrimSpace(s) != ""
}

func validTier(tier Tier) bool {
	return tier >= TierLow && tier <= TierHigh
}

func validGrade(grade EvidenceGrade) bool {
	switch grade {
	case GradeStrong, GradePartial, GradeWeak:
		return true
	default:
		return false
	}
}

func validConclusion(c Conclusion) bool {
	switch c {
	case ConclusionNone, ConclusionPass, ConclusionConditional, ConclusionFail:
		return true
	default:
		return false
	}
}

func validStatus(status string) bool {
	switch status {
	case VendorRegistered, VendorAssessing, VendorApproved, VendorExpired, VendorRejected:
		return true
	default:
		return false
	}
}

func validEvidence(ev Evidence) bool {
	return validText(ev.ID) && validText(ev.Kind) && validGrade(ev.Grade)
}

func gradeRank(grade EvidenceGrade) int {
	switch grade {
	case GradeStrong:
		return 0
	case GradePartial:
		return 1
	case GradeWeak:
		return 2
	default:
		return 3
	}
}

func conclusionForGrade(grade EvidenceGrade) Conclusion {
	switch grade {
	case GradeStrong:
		return ConclusionPass
	case GradePartial:
		return ConclusionConditional
	default:
		return ConclusionFail
	}
}

func evidenceExpired(ev Evidence, at time.Time) bool {
	return !ev.ExpiresAt.IsZero() && !ev.ExpiresAt.After(at)
}

func firstExpiredEvidence(rec *vendorRecord, at time.Time) (Evidence, bool) {
	for _, ev := range rec.evidence {
		if evidenceExpired(ev, at) {
			return ev, true
		}
	}
	return Evidence{}, false
}

func evidenceConclusion(rec *vendorRecord, at time.Time) (Conclusion, string) {
	if len(rec.evidence) == 0 {
		return ConclusionFail, ""
	}

	weakest := rec.evidence[0]
	for _, ev := range rec.evidence {
		if evidenceExpired(ev, at) {
			return ConclusionFail, ev.ID
		}
		if gradeRank(ev.Grade) > gradeRank(weakest.Grade) {
			weakest = ev
		}
	}
	return conclusionForGrade(weakest.Grade), weakest.ID
}

func deriveConclusion(rec *vendorRecord, at time.Time) (Conclusion, string) {
	conclusion, weakest := evidenceConclusion(rec, at)
	for _, sub := range rec.subcontractors {
		switch sub.Conclusion {
		case ConclusionFail:
			conclusion = ConclusionFail
		case ConclusionNone, ConclusionConditional:
			if conclusion == ConclusionPass {
				conclusion = ConclusionConditional
			}
		}
	}
	return conclusion, weakest
}

func statusForConclusion(c Conclusion) string {
	switch c {
	case ConclusionPass, ConclusionConditional:
		return VendorApproved
	case ConclusionFail:
		return VendorRejected
	default:
		return VendorRegistered
	}
}

func (l *VendorAssuranceLedger) statusAt(rec *vendorRecord, at time.Time) string {
	if rec.assessment == nil {
		if validStatus(rec.vendor.Status) {
			return rec.vendor.Status
		}
		return VendorRegistered
	}
	if rec.assessment.Conclusion == ConclusionFail || rec.vendor.Status == VendorRejected {
		return VendorRejected
	}
	if _, expired := firstExpiredEvidence(rec, at); expired {
		return VendorExpired
	}
	if rec.evidenceRevision != rec.assessedEvidenceRevision ||
		rec.vendor.SubRevision != rec.assessment.SubRevision {
		return VendorAssessing
	}
	return VendorApproved
}

// SetNow injects the clock used by assessment and expiry checks.
func (l *VendorAssuranceLedger) SetNow(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = now
}

// RegisterVendor registers one supplier for a tenant.
func (l *VendorAssuranceLedger) RegisterVendor(tenant string, spec VendorSpec) (Vendor, error) {
	if !validText(tenant) {
		return Vendor{}, ErrInvalidTenant
	}
	if !validText(spec.ID) {
		return Vendor{}, ErrInvalidVendor
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	td := l.tenants[tenant]
	if td != nil {
		if _, exists := td.vendors[spec.ID]; exists {
			return Vendor{}, ErrDuplicateVendor
		}
		if len(td.vendors) >= l.cfg.MaxVendorsPerTenant {
			return Vendor{}, ErrVendorCapacity
		}
	} else {
		td = &tenantRecord{
			vendors:   make(map[string]*vendorRecord),
			contracts: make(map[string]Contract),
		}
	}

	vendor := Vendor{
		ID:     spec.ID,
		Tenant: tenant,
		Name:   spec.Name,
		Tier:   TierLow,
		Status: VendorRegistered,
	}
	td.vendors[vendor.ID] = &vendorRecord{
		vendor:         vendor,
		subcontractors: make(map[string]Subcontractor),
	}
	l.tenants[tenant] = td
	return vendor, nil
}

// SetTier replaces the criticality tier of a vendor.
func (l *VendorAssuranceLedger) SetTier(tenant, vendorID string, tier Tier) error {
	if !validText(tenant) {
		return ErrInvalidTenant
	}
	if !validText(vendorID) {
		return ErrInvalidVendor
	}
	if !validTier(tier) {
		return ErrInvalidTier
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return ErrVendorNotFound
	}
	rec.vendor.Tier = tier
	return nil
}

// SubmitEvidence appends one evidence item to a vendor.
func (l *VendorAssuranceLedger) SubmitEvidence(tenant, vendorID string, ev Evidence) (Evidence, error) {
	if !validText(tenant) {
		return Evidence{}, ErrInvalidTenant
	}
	if !validText(vendorID) {
		return Evidence{}, ErrInvalidVendor
	}
	if !validEvidence(ev) {
		return Evidence{}, ErrInvalidEvidence
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return Evidence{}, ErrVendorNotFound
	}
	for _, existing := range rec.evidence {
		if existing.ID == ev.ID {
			return Evidence{}, ErrDuplicateEvidence
		}
	}
	if len(rec.evidence) >= l.cfg.MaxEvidencePerVendor {
		return Evidence{}, ErrEvidenceCapacity
	}

	if ev.SubmittedAt.IsZero() {
		ev.SubmittedAt = l.now
	}
	rec.evidence = append(rec.evidence, ev)
	rec.evidenceRevision++
	if rec.assessment != nil {
		rec.vendor.Status = VendorAssessing
	}
	return ev, nil
}

// Assess computes the vendor conclusion from the weakest evidence and the
// subcontracting chain, then stores it with a conclusion version.
func (l *VendorAssuranceLedger) Assess(tenant, vendorID string) (Assessment, error) {
	if !validText(tenant) {
		return Assessment{}, ErrInvalidTenant
	}
	if !validText(vendorID) {
		return Assessment{}, ErrInvalidVendor
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return Assessment{}, ErrVendorNotFound
	}

	conclusion, weakest := deriveConclusion(rec, l.now)
	version := 1
	if rec.assessment != nil {
		version = rec.assessment.Version
		if rec.assessment.Conclusion != conclusion {
			version++
		}
	}

	assessment := Assessment{
		VendorID:        vendorID,
		Conclusion:      conclusion,
		WeakestEvidence: weakest,
		Version:         version,
		At:              l.now,
		SubRevision:     rec.vendor.SubRevision,
	}
	rec.assessment = &assessment
	rec.assessedEvidenceRevision = rec.evidenceRevision
	rec.vendor.Conclusion = conclusion
	rec.vendor.ConclusionVersion = version
	rec.vendor.Status = statusForConclusion(conclusion)
	return assessment, nil
}

// AssessmentOf returns the stored assessment of a vendor.
func (l *VendorAssuranceLedger) AssessmentOf(tenant, vendorID string) (Assessment, bool) {
	if !validText(tenant) || !validText(vendorID) {
		return Assessment{}, false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil || rec.assessment == nil {
		return Assessment{}, false
	}
	return *rec.assessment, true
}

// RegisterSubcontractor appends one node to the subcontracting chain.
func (l *VendorAssuranceLedger) RegisterSubcontractor(tenant, vendorID string, spec SubcontractorSpec) (Subcontractor, error) {
	if !validText(tenant) {
		return Subcontractor{}, ErrInvalidTenant
	}
	if !validText(vendorID) {
		return Subcontractor{}, ErrInvalidVendor
	}
	if !validText(spec.ID) {
		return Subcontractor{}, ErrInvalidSubcontractor
	}
	if !validTier(spec.Tier) {
		return Subcontractor{}, ErrInvalidTier
	}
	if !validConclusion(spec.Conclusion) {
		return Subcontractor{}, ErrInvalidConclusion
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return Subcontractor{}, ErrVendorNotFound
	}
	if _, exists := rec.subcontractors[spec.ID]; exists {
		return Subcontractor{}, ErrDuplicateSubcontractor
	}

	depth := 1
	if spec.ParentID != "" {
		parent, exists := rec.subcontractors[spec.ParentID]
		if !exists {
			return Subcontractor{}, ErrSubcontractorNotFound
		}
		depth = parent.Depth + 1
	}
	if depth > l.cfg.MaxSubcontractorDepth {
		return Subcontractor{}, ErrSubcontractorDepth
	}

	sub := Subcontractor{
		ID:         spec.ID,
		VendorID:   vendorID,
		ParentID:   spec.ParentID,
		Tier:       spec.Tier,
		Conclusion: spec.Conclusion,
		Depth:      depth,
	}
	rec.subcontractors[sub.ID] = sub
	rec.vendor.SubRevision++
	if rec.assessment != nil {
		rec.vendor.Status = VendorAssessing
	}
	return sub, nil
}

// DueForReassessment lists vendors whose evidence expired or whose
// subcontracting chain changed after the stored assessment.
func (l *VendorAssuranceLedger) DueForReassessment(tenant string, at time.Time) []string {
	if !validText(tenant) {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	td := l.tenants[tenant]
	if td == nil {
		return nil
	}
	return dueLocked(td, at)
}

func dueLocked(td *tenantRecord, at time.Time) []string {
	due := make([]string, 0)
	for id, rec := range td.vendors {
		if rec.assessment == nil {
			if len(rec.evidence) > 0 {
				due = append(due, id)
			}
			continue
		}
		if rec.vendor.SubRevision != rec.assessment.SubRevision ||
			rec.evidenceRevision != rec.assessedEvidenceRevision {
			due = append(due, id)
			continue
		}
		for _, ev := range rec.evidence {
			if !ev.ExpiresAt.IsZero() && !ev.ExpiresAt.After(at) && ev.ExpiresAt.After(rec.assessment.At) {
				due = append(due, id)
				break
			}
		}
	}
	sort.Strings(due)
	return due
}

// RegisterContract records an existing purchase contract of an approved vendor.
func (l *VendorAssuranceLedger) RegisterContract(tenant, vendorID, contractID string) (Contract, error) {
	if !validText(tenant) {
		return Contract{}, ErrInvalidTenant
	}
	if !validText(vendorID) {
		return Contract{}, ErrInvalidVendor
	}
	if !validText(contractID) {
		return Contract{}, ErrInvalidContract
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return Contract{}, ErrVendorNotFound
	}
	td := l.tenants[tenant]
	if _, exists := td.contracts[contractID]; exists {
		return Contract{}, ErrDuplicateContract
	}
	if rec.assessment == nil || l.statusAt(rec, l.now) != VendorApproved {
		return Contract{}, ErrNotApproved
	}

	contract := Contract{
		ID:           contractID,
		Tenant:       tenant,
		VendorID:     vendorID,
		RegisteredAt: l.now,
		Conclusion:   rec.assessment.Conclusion,
	}
	td.contracts[contract.ID] = contract
	return contract, nil
}

// ContractActive reports whether a registered contract is still active.
func (l *VendorAssuranceLedger) ContractActive(tenant, contractID string, at time.Time) (bool, error) {
	if !validText(tenant) {
		return false, ErrInvalidTenant
	}
	if !validText(contractID) {
		return false, ErrInvalidContract
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	td := l.tenants[tenant]
	if td == nil {
		return false, ErrContractNotFound
	}
	contract, exists := td.contracts[contractID]
	if !exists {
		return false, ErrContractNotFound
	}
	if at.Before(contract.RegisteredAt) {
		return false, nil
	}
	return contract.Conclusion == ConclusionPass || contract.Conclusion == ConclusionConditional, nil
}

// RenewContract renews an existing contract inside the configured evidence
// grace window of an expired vendor.
func (l *VendorAssuranceLedger) RenewContract(tenant, contractID string, at time.Time) error {
	if !validText(tenant) {
		return ErrInvalidTenant
	}
	if !validText(contractID) {
		return ErrInvalidContract
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	td := l.tenants[tenant]
	if td == nil {
		return ErrContractNotFound
	}
	contract, exists := td.contracts[contractID]
	if !exists {
		return ErrContractNotFound
	}
	if at.Before(contract.RegisteredAt) {
		return ErrRenewalNotAllowed
	}
	rec := td.vendors[contract.VendorID]
	if rec == nil {
		return ErrVendorNotFound
	}

	expired, expiryAt := firstExpiredAt(rec, at)
	if expired {
		if rec.assessment != nil && !rec.assessment.At.Before(expiryAt) {
			return ErrRenewalNotAllowed
		}
		if at.After(expiryAt.Add(l.cfg.EvidenceGrace)) {
			return ErrRenewalNotAllowed
		}
		return nil
	}
	if l.statusAt(rec, at) != VendorApproved {
		return ErrRenewalNotAllowed
	}
	return nil
}

func firstExpiredAt(rec *vendorRecord, at time.Time) (bool, time.Time) {
	var expiry time.Time
	found := false
	for _, ev := range rec.evidence {
		if ev.ExpiresAt.IsZero() || ev.ExpiresAt.After(at) {
			continue
		}
		if !found || ev.ExpiresAt.Before(expiry) {
			expiry = ev.ExpiresAt
			found = true
		}
	}
	return found, expiry
}

// ProcurementAllowed reports whether new procurement from the vendor is
// allowed at the given time.
func (l *VendorAssuranceLedger) ProcurementAllowed(tenant, vendorID string, at time.Time) (bool, error) {
	if !validText(tenant) {
		return false, ErrInvalidTenant
	}
	if !validText(vendorID) {
		return false, ErrInvalidVendor
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return false, ErrVendorNotFound
	}
	if rec.assessment == nil || rec.assessment.Conclusion != ConclusionPass {
		return false, nil
	}
	if l.statusAt(rec, at) != VendorApproved {
		return false, nil
	}
	return true, nil
}

// VendorStatus derives the vendor state at the given time.
func (l *VendorAssuranceLedger) VendorStatus(tenant, vendorID string, at time.Time) (string, error) {
	if !validText(tenant) {
		return "", ErrInvalidTenant
	}
	if !validText(vendorID) {
		return "", ErrInvalidVendor
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return "", ErrVendorNotFound
	}
	return l.statusAt(rec, at), nil
}

// Vendor returns one vendor record by identifier.
func (l *VendorAssuranceLedger) Vendor(tenant, vendorID string) (Vendor, bool) {
	if !validText(tenant) || !validText(vendorID) {
		return Vendor{}, false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.vendorLocked(tenant, vendorID)
	if rec == nil {
		return Vendor{}, false
	}
	return rec.vendor, true
}

// Stats reports the tenant wide counters.
func (l *VendorAssuranceLedger) Stats(tenant string) TenantStats {
	if !validText(tenant) {
		return TenantStats{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	td := l.tenants[tenant]
	if td == nil {
		return TenantStats{}
	}
	stats := TenantStats{
		Vendors: len(td.vendors),
		Due:     len(dueLocked(td, l.now)),
	}
	for _, rec := range td.vendors {
		switch l.statusAt(rec, l.now) {
		case VendorApproved:
			stats.Approved++
		case VendorRejected:
			stats.Rejected++
		}
	}
	return stats
}

func (l *VendorAssuranceLedger) vendorLocked(tenant, vendorID string) *vendorRecord {
	td := l.tenants[tenant]
	if td == nil {
		return nil
	}
	return td.vendors[vendorID]
}

const snapshotFormatVersion = 1

type ledgerSnapshot struct {
	FormatVersion int              `json:"format_version"`
	Config        LedgerConfig     `json:"config"`
	Now           time.Time        `json:"now"`
	Tenants       []tenantSnapshot `json:"tenants"`
}

type tenantSnapshot struct {
	Tenant    string           `json:"tenant"`
	Vendors   []vendorSnapshot `json:"vendors"`
	Contracts []Contract       `json:"contracts"`
}

type vendorSnapshot struct {
	Vendor                   Vendor          `json:"vendor"`
	Evidence                 []Evidence      `json:"evidence"`
	Subcontractors           []Subcontractor `json:"subcontractors"`
	Assessment               *Assessment     `json:"assessment,omitempty"`
	EvidenceRevision         int             `json:"evidence_revision"`
	AssessedEvidenceRevision int             `json:"assessed_evidence_revision"`
}

// Snapshot serialises the complete ledger state.
func (l *VendorAssuranceLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snapshot := ledgerSnapshot{
		FormatVersion: snapshotFormatVersion,
		Config:        l.cfg,
		Now:           l.now,
		Tenants:       make([]tenantSnapshot, 0, len(l.tenants)),
	}

	tenantIDs := make([]string, 0, len(l.tenants))
	for tenant := range l.tenants {
		tenantIDs = append(tenantIDs, tenant)
	}
	sort.Strings(tenantIDs)

	for _, tenant := range tenantIDs {
		td := l.tenants[tenant]
		ts := tenantSnapshot{
			Tenant:    tenant,
			Vendors:   make([]vendorSnapshot, 0, len(td.vendors)),
			Contracts: make([]Contract, 0, len(td.contracts)),
		}

		vendorIDs := make([]string, 0, len(td.vendors))
		for id := range td.vendors {
			vendorIDs = append(vendorIDs, id)
		}
		sort.Strings(vendorIDs)
		for _, id := range vendorIDs {
			rec := td.vendors[id]
			vs := vendorSnapshot{
				Vendor:                   rec.vendor,
				Evidence:                 append([]Evidence(nil), rec.evidence...),
				Subcontractors:           make([]Subcontractor, 0, len(rec.subcontractors)),
				EvidenceRevision:         rec.evidenceRevision,
				AssessedEvidenceRevision: rec.assessedEvidenceRevision,
			}
			if rec.assessment != nil {
				assessment := *rec.assessment
				vs.Assessment = &assessment
			}
			for _, sub := range rec.subcontractors {
				vs.Subcontractors = append(vs.Subcontractors, sub)
			}
			sort.Slice(vs.Subcontractors, func(i, j int) bool {
				return vs.Subcontractors[i].ID < vs.Subcontractors[j].ID
			})
			ts.Vendors = append(ts.Vendors, vs)
		}

		contractIDs := make([]string, 0, len(td.contracts))
		for id := range td.contracts {
			contractIDs = append(contractIDs, id)
		}
		sort.Strings(contractIDs)
		for _, id := range contractIDs {
			ts.Contracts = append(ts.Contracts, td.contracts[id])
		}
		snapshot.Tenants = append(snapshot.Tenants, ts)
	}

	return json.Marshal(snapshot)
}

// Restore replaces the ledger state from a snapshot payload.
func (l *VendorAssuranceLedger) Restore(data []byte) error {
	var snapshot ledgerSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.FormatVersion != snapshotFormatVersion {
		return ErrBadSnapshot
	}
	if snapshot.Config.MaxVendorsPerTenant < 0 || snapshot.Config.MaxEvidencePerVendor < 0 ||
		snapshot.Config.MaxSubcontractorDepth < 0 || snapshot.Config.EvidenceGrace < 0 {
		return ErrBadSnapshot
	}

	cfg := normalizeConfig(snapshot.Config)
	tenants := make(map[string]*tenantRecord, len(snapshot.Tenants))

	for _, ts := range snapshot.Tenants {
		if !validText(ts.Tenant) {
			return ErrBadSnapshot
		}
		if _, exists := tenants[ts.Tenant]; exists {
			return ErrBadSnapshot
		}
		if len(ts.Vendors) > cfg.MaxVendorsPerTenant {
			return ErrBadSnapshot
		}

		td := &tenantRecord{
			vendors:   make(map[string]*vendorRecord, len(ts.Vendors)),
			contracts: make(map[string]Contract, len(ts.Contracts)),
		}
		for _, vs := range ts.Vendors {
			vendor := vs.Vendor
			if !validText(vendor.ID) || vendor.Tenant != ts.Tenant || !validStatus(vendor.Status) ||
				!validConclusion(vendor.Conclusion) || !validTier(vendor.Tier) ||
				vendor.ConclusionVersion < 0 || vendor.SubRevision < 0 {
				return ErrBadSnapshot
			}
			if _, exists := td.vendors[vendor.ID]; exists {
				return ErrBadSnapshot
			}
			if len(vs.Evidence) > cfg.MaxEvidencePerVendor ||
				vs.EvidenceRevision < 0 || vs.AssessedEvidenceRevision < 0 ||
				vs.AssessedEvidenceRevision > vs.EvidenceRevision ||
				vs.EvidenceRevision != len(vs.Evidence) ||
				(vs.Assessment == nil && vs.AssessedEvidenceRevision != 0) {
				return ErrBadSnapshot
			}
			if vendor.SubRevision != len(vs.Subcontractors) {
				return ErrBadSnapshot
			}

			rec := &vendorRecord{
				vendor:                   vendor,
				evidence:                 make([]Evidence, 0, len(vs.Evidence)),
				subcontractors:           make(map[string]Subcontractor, len(vs.Subcontractors)),
				evidenceRevision:         vs.EvidenceRevision,
				assessedEvidenceRevision: vs.AssessedEvidenceRevision,
			}
			evidenceIDs := make(map[string]struct{}, len(vs.Evidence))
			for _, ev := range vs.Evidence {
				if !validEvidence(ev) {
					return ErrBadSnapshot
				}
				if _, exists := evidenceIDs[ev.ID]; exists {
					return ErrBadSnapshot
				}
				evidenceIDs[ev.ID] = struct{}{}
				rec.evidence = append(rec.evidence, ev)
			}

			subIDs := make(map[string]struct{}, len(vs.Subcontractors))
			for _, sub := range vs.Subcontractors {
				if !validText(sub.ID) || sub.VendorID != vendor.ID || !validTier(sub.Tier) ||
					!validConclusion(sub.Conclusion) || sub.Depth < 1 || sub.Depth > cfg.MaxSubcontractorDepth {
					return ErrBadSnapshot
				}
				if _, exists := subIDs[sub.ID]; exists {
					return ErrBadSnapshot
				}
				subIDs[sub.ID] = struct{}{}
				rec.subcontractors[sub.ID] = sub
			}
			for _, sub := range rec.subcontractors {
				if sub.ParentID == "" {
					if sub.Depth != 1 {
						return ErrBadSnapshot
					}
					continue
				}
				parent, exists := rec.subcontractors[sub.ParentID]
				if !exists || parent.Depth+1 != sub.Depth {
					return ErrBadSnapshot
				}
			}

			if vs.Assessment != nil {
				assessment := *vs.Assessment
				if assessment.VendorID != vendor.ID || !validConclusion(assessment.Conclusion) ||
					assessment.Version < 1 || assessment.SubRevision < 0 ||
					assessment.SubRevision > vendor.SubRevision {
					return ErrBadSnapshot
				}
				rec.assessment = &assessment
			}
			td.vendors[vendor.ID] = rec
		}

		contractIDs := make(map[string]struct{}, len(ts.Contracts))
		for _, contract := range ts.Contracts {
			if !validText(contract.ID) || contract.Tenant != ts.Tenant ||
				!validText(contract.VendorID) || !validConclusion(contract.Conclusion) {
				return ErrBadSnapshot
			}
			if _, exists := contractIDs[contract.ID]; exists {
				return ErrBadSnapshot
			}
			if _, exists := td.vendors[contract.VendorID]; !exists {
				return ErrBadSnapshot
			}
			contractIDs[contract.ID] = struct{}{}
			td.contracts[contract.ID] = contract
		}
		tenants[ts.Tenant] = td
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	l.now = snapshot.Now
	l.tenants = tenants
	return nil
}
