package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidRule          = errors.New("invalid rule")
	ErrRuleExists           = errors.New("rule already defined")
	ErrUnknownRule          = errors.New("unknown rule")
	ErrInvalidVersion       = errors.New("invalid rule version")
	ErrUnknownVersion       = errors.New("unknown rule version")
	ErrVersionNotEnabled    = errors.New("rule version is not enabled")
	ErrInvalidPartition     = errors.New("invalid dataset or partition")
	ErrBindingMissing       = errors.New("partition binding missing")
	ErrUnknownException     = errors.New("unknown exception")
	ErrInvalidOwner         = errors.New("invalid owner")
	ErrReasonRequired       = errors.New("exemption reason required")
	ErrReasonTooLong        = errors.New("exemption reason too long")
	ErrApprovalNotRequested = errors.New("exemption not requested")
	ErrApprovalBudget       = errors.New("approval budget exhausted")
	ErrInvalidTransition    = errors.New("invalid exception transition")
	ErrLimitExceeded        = errors.New("limit exceeded")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

const (
	maxExemptionReasonLength = 1024
	boardSnapshotSchema      = 1
)

// RuleStatus is the lifecycle state of a quality rule version.
type RuleStatus string

const (
	RuleDraft    RuleStatus = "draft"
	RuleEnabled  RuleStatus = "enabled"
	RuleDisabled RuleStatus = "disabled"
)

// ExceptionStatus is the lifecycle state of one quality exception.
type ExceptionStatus string

const (
	ExceptionNew      ExceptionStatus = "new"
	ExceptionHeld     ExceptionStatus = "held"
	ExceptionExempted ExceptionStatus = "exempted"
	ExceptionReleased ExceptionStatus = "released"
	ExceptionExpired  ExceptionStatus = "expired"
)

// BoardConfig bounds the board resources and the approval budget.
type BoardConfig struct {
	MaxExceptions    int
	MaxHolds         int
	MaxRecordsPerRun int
	MaxApprovals     int
}

// Record is one dataset record inspected by a quality rule.
type Record struct {
	Key string
}

// RuleVersion is one version of a quality rule.
type RuleVersion struct {
	RuleID  string
	Version string
	Status  RuleStatus
}

// Exception is one quality finding on a dataset partition.
type Exception struct {
	ID           string
	Dataset      string
	Partition    string
	RecordKey    string
	RuleID       string
	RuleVersion  string
	Status       ExceptionStatus
	Hits         int
	Owner        string
	Applicant    string
	ExemptReason string
	ApprovedBy   string
	HeldUntil    time.Time
}

// CheckResult reports one execution of the bound rule version.
type CheckResult struct {
	Dataset     string
	Partition   string
	RuleID      string
	RuleVersion string
	Checked     int
	Created     int
	Hits        int
}

type ruleState struct {
	versions map[string]RuleStatus
}

type bindingState struct {
	ruleID  string
	version string
}

type partitionKey struct {
	dataset   string
	partition string
}

type exceptionKey struct {
	dataset     string
	partition   string
	recordKey   string
	ruleID      string
	ruleVersion string
}

// QualityExceptionBoard binds rule versions to dataset partitions and tracks
// the dispositions of the findings they produce.
type QualityExceptionBoard struct {
	mu sync.Mutex

	cfg             BoardConfig
	rules           map[string]*ruleState
	bindings        map[partitionKey]bindingState
	exceptions      map[string]*Exception
	exceptionOrder  []string
	nextExceptionID int
	approvalsUsed   int
}

// NewQualityExceptionBoard builds an empty board.
func NewQualityExceptionBoard(cfg BoardConfig) *QualityExceptionBoard {
	return &QualityExceptionBoard{
		cfg:             cfg,
		rules:           make(map[string]*ruleState),
		bindings:        make(map[partitionKey]bindingState),
		exceptions:      make(map[string]*Exception),
		nextExceptionID: 1,
	}
}

// DefineRule registers a rule without any published version.
func (b *QualityExceptionBoard) DefineRule(ruleID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if strings.TrimSpace(ruleID) == "" {
		return ErrInvalidRule
	}
	if _, exists := b.rules[ruleID]; exists {
		return ErrRuleExists
	}
	b.rules[ruleID] = &ruleState{versions: make(map[string]RuleStatus)}
	return nil
}

// PublishVersion enables a new rule version and disables the previous one.
func (b *QualityExceptionBoard) PublishVersion(ruleID, version string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if strings.TrimSpace(ruleID) == "" {
		return ErrInvalidRule
	}
	if strings.TrimSpace(version) == "" {
		return ErrInvalidVersion
	}
	rule, exists := b.rules[ruleID]
	if !exists {
		return ErrUnknownRule
	}

	for knownVersion, status := range rule.versions {
		if knownVersion != version && status == RuleEnabled {
			rule.versions[knownVersion] = RuleDisabled
		}
	}
	rule.versions[version] = RuleEnabled
	return nil
}

// DisableVersion stops a rule version from being bound for new executions.
func (b *QualityExceptionBoard) DisableVersion(ruleID, version string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if strings.TrimSpace(ruleID) == "" {
		return ErrInvalidRule
	}
	if strings.TrimSpace(version) == "" {
		return ErrInvalidVersion
	}
	rule, exists := b.rules[ruleID]
	if !exists {
		return ErrUnknownRule
	}
	if _, exists := rule.versions[version]; !exists {
		return ErrUnknownVersion
	}
	if rule.versions[version] == RuleEnabled {
		rule.versions[version] = RuleDisabled
	}
	return nil
}

// Bind attaches a rule version to a dataset partition.
func (b *QualityExceptionBoard) Bind(dataset, partition, ruleID, version string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if strings.TrimSpace(dataset) == "" || strings.TrimSpace(partition) == "" {
		return ErrInvalidPartition
	}
	if strings.TrimSpace(ruleID) == "" {
		return ErrUnknownRule
	}
	if strings.TrimSpace(version) == "" {
		return ErrInvalidVersion
	}
	rule, exists := b.rules[ruleID]
	if !exists {
		return ErrUnknownRule
	}
	status, exists := rule.versions[version]
	if !exists {
		return ErrUnknownVersion
	}
	if status != RuleEnabled {
		return ErrVersionNotEnabled
	}

	b.bindings[partitionKey{dataset: dataset, partition: partition}] = bindingState{
		ruleID:  ruleID,
		version: version,
	}
	return nil
}

// RunCheck executes the bound rule version over the supplied records.
func (b *QualityExceptionBoard) RunCheck(dataset, partition string, records []Record) (CheckResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if strings.TrimSpace(dataset) == "" || strings.TrimSpace(partition) == "" {
		return CheckResult{}, ErrInvalidPartition
	}
	bound, exists := b.bindings[partitionKey{dataset: dataset, partition: partition}]
	if !exists {
		return CheckResult{}, ErrBindingMissing
	}
	rule, exists := b.rules[bound.ruleID]
	if !exists {
		return CheckResult{}, ErrBindingMissing
	}
	if _, exists := rule.versions[bound.version]; !exists {
		return CheckResult{}, ErrBindingMissing
	}
	if b.cfg.MaxRecordsPerRun > 0 && len(records) > b.cfg.MaxRecordsPerRun {
		return CheckResult{}, ErrLimitExceeded
	}

	byKey := make(map[exceptionKey]*Exception, len(b.exceptions))
	for _, id := range b.exceptionOrder {
		exception := b.exceptions[id]
		if exception == nil {
			continue
		}
		byKey[exceptionUniqueKey(exception)] = exception
	}

	newKeys := make(map[exceptionKey]struct{})
	for _, record := range records {
		key := exceptionKey{
			dataset:     dataset,
			partition:   partition,
			recordKey:   record.Key,
			ruleID:      bound.ruleID,
			ruleVersion: bound.version,
		}
		if _, exists := byKey[key]; exists {
			continue
		}
		newKeys[key] = struct{}{}
	}
	if b.cfg.MaxExceptions > 0 && len(b.exceptions)+len(newKeys) > b.cfg.MaxExceptions {
		return CheckResult{}, ErrLimitExceeded
	}

	result := CheckResult{
		Dataset:     dataset,
		Partition:   partition,
		RuleID:      bound.ruleID,
		RuleVersion: bound.version,
		Checked:     len(records),
	}
	for _, record := range records {
		key := exceptionKey{
			dataset:     dataset,
			partition:   partition,
			recordKey:   record.Key,
			ruleID:      bound.ruleID,
			ruleVersion: bound.version,
		}
		if exception, exists := byKey[key]; exists {
			exception.Hits++
			result.Hits++
			continue
		}

		exception := &Exception{
			ID:          b.allocateExceptionID(),
			Dataset:     dataset,
			Partition:   partition,
			RecordKey:   record.Key,
			RuleID:      bound.ruleID,
			RuleVersion: bound.version,
			Status:      ExceptionNew,
			Hits:        1,
		}
		b.exceptions[exception.ID] = exception
		b.exceptionOrder = append(b.exceptionOrder, exception.ID)
		byKey[key] = exception
		result.Created++
	}
	return result, nil
}

// Exceptions lists the exceptions of one partition.
func (b *QualityExceptionBoard) Exceptions(dataset, partition string) []Exception {
	b.mu.Lock()
	defer b.mu.Unlock()

	result := make([]Exception, 0)
	for _, id := range b.exceptionOrder {
		exception := b.exceptions[id]
		if exception == nil || exception.Dataset != dataset || exception.Partition != partition {
			continue
		}
		result = append(result, *exception)
	}
	return result
}

// Exception returns one exception by identifier.
func (b *QualityExceptionBoard) Exception(exceptionID string) (Exception, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	exception, exists := b.exceptions[exceptionID]
	if !exists {
		return Exception{}, false
	}
	return *exception, true
}

// Hold places an exception on hold until the given time.
func (b *QualityExceptionBoard) Hold(exceptionID, owner string, until time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	exception, exists := b.exceptions[exceptionID]
	if !exists {
		return ErrUnknownException
	}
	if strings.TrimSpace(owner) == "" {
		return ErrInvalidOwner
	}
	if until.IsZero() {
		return ErrInvalidTransition
	}
	if exception.Status != ExceptionNew {
		return ErrInvalidTransition
	}
	if b.cfg.MaxHolds > 0 && b.heldCount() >= b.cfg.MaxHolds {
		return ErrLimitExceeded
	}

	exception.Status = ExceptionHeld
	exception.Owner = owner
	exception.HeldUntil = until
	return nil
}

// ReleaseHold returns a held exception to the new state.
func (b *QualityExceptionBoard) ReleaseHold(exceptionID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	exception, exists := b.exceptions[exceptionID]
	if !exists {
		return ErrUnknownException
	}
	if exception.Status != ExceptionHeld {
		return ErrInvalidTransition
	}
	exception.Status = ExceptionNew
	exception.HeldUntil = time.Time{}
	return nil
}

// RequestExemption records an exemption request for an exception.
func (b *QualityExceptionBoard) RequestExemption(exceptionID, applicant, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	exception, exists := b.exceptions[exceptionID]
	if !exists {
		return ErrUnknownException
	}
	if strings.TrimSpace(applicant) == "" {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(reason) == "" {
		return ErrReasonRequired
	}
	if len(reason) > maxExemptionReasonLength {
		return ErrReasonTooLong
	}
	if !isOpenStatus(exception.Status) {
		return ErrInvalidTransition
	}

	exception.Applicant = applicant
	exception.ExemptReason = reason
	exception.ApprovedBy = ""
	return nil
}

// ApproveExemption approves a pending exemption request.
func (b *QualityExceptionBoard) ApproveExemption(exceptionID, approver string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	exception, exists := b.exceptions[exceptionID]
	if !exists {
		return ErrUnknownException
	}
	if !isOpenStatus(exception.Status) {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(exception.Applicant) == "" ||
		strings.TrimSpace(exception.ExemptReason) == "" {
		return ErrApprovalNotRequested
	}
	if strings.TrimSpace(approver) == "" {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(exception.Applicant) == strings.TrimSpace(approver) {
		return ErrInvalidTransition
	}
	if b.cfg.MaxApprovals > 0 && b.approvalsUsed >= b.cfg.MaxApprovals {
		return ErrApprovalBudget
	}

	exception.Status = ExceptionExempted
	exception.ApprovedBy = approver
	exception.HeldUntil = time.Time{}
	b.approvalsUsed++
	return nil
}

// Release explicitly releases an exception after review.
func (b *QualityExceptionBoard) Release(exceptionID, requester, approver string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	exception, exists := b.exceptions[exceptionID]
	if !exists {
		return ErrUnknownException
	}
	if strings.TrimSpace(requester) == "" || strings.TrimSpace(approver) == "" {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(requester) == strings.TrimSpace(approver) {
		return ErrInvalidTransition
	}
	if !isOpenStatus(exception.Status) {
		return ErrInvalidTransition
	}

	exception.Status = ExceptionReleased
	exception.Applicant = requester
	exception.ApprovedBy = approver
	exception.HeldUntil = time.Time{}
	return nil
}

// Assign changes the owner of an exception.
func (b *QualityExceptionBoard) Assign(exceptionID, owner string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	exception, exists := b.exceptions[exceptionID]
	if !exists {
		return ErrUnknownException
	}
	if strings.TrimSpace(owner) == "" {
		return ErrInvalidOwner
	}
	exception.Owner = owner
	return nil
}

// Expire moves held exceptions whose hold time elapsed to expired.
func (b *QualityExceptionBoard) Expire(now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()

	expired := 0
	for _, id := range b.exceptionOrder {
		exception := b.exceptions[id]
		if exception == nil || exception.Status != ExceptionHeld {
			continue
		}
		if exception.HeldUntil.IsZero() || now.Before(exception.HeldUntil) {
			continue
		}
		exception.Status = ExceptionExpired
		expired++
	}
	return expired
}

// BoardBlocked reports whether a partition still has blocking exceptions.
func (b *QualityExceptionBoard) BoardBlocked(dataset, partition string) (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	blocking := 0
	for _, exception := range b.exceptions {
		if exception.Dataset != dataset || exception.Partition != partition {
			continue
		}
		if isBlockingStatus(exception.Status) {
			blocking++
		}
	}
	return blocking > 0, blocking
}

// ApprovalBudget reports the remaining exemption approval slots.
func (b *QualityExceptionBoard) ApprovalBudget() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.cfg.MaxApprovals <= 0 {
		return maxInt()
	}
	remaining := b.cfg.MaxApprovals - b.approvalsUsed
	if remaining < 0 {
		return 0
	}
	return remaining
}

// RuleVersionStatus reports the lifecycle state of one rule version.
func (b *QualityExceptionBoard) RuleVersionStatus(ruleID, version string) (RuleStatus, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	rule, exists := b.rules[ruleID]
	if !exists {
		return "", false
	}
	status, exists := rule.versions[version]
	return status, exists
}

type snapshotRuleVersion struct {
	Version string     `json:"version"`
	Status  RuleStatus `json:"status"`
}

type snapshotRule struct {
	RuleID   string                `json:"rule_id"`
	Versions []snapshotRuleVersion `json:"versions"`
}

type snapshotBinding struct {
	Dataset   string `json:"dataset"`
	Partition string `json:"partition"`
	RuleID    string `json:"rule_id"`
	Version   string `json:"version"`
}

type snapshotData struct {
	Schema          int               `json:"schema"`
	Config          BoardConfig       `json:"config"`
	Rules           []snapshotRule    `json:"rules"`
	Bindings        []snapshotBinding `json:"bindings"`
	Exceptions      []Exception       `json:"exceptions"`
	NextExceptionID int               `json:"next_exception_id"`
	ApprovalsUsed   int               `json:"approvals_used"`
}

// Snapshot serialises rules, bindings and exception states.
func (b *QualityExceptionBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	snapshot := snapshotData{
		Schema:          boardSnapshotSchema,
		Config:          b.cfg,
		NextExceptionID: b.nextExceptionID,
		ApprovalsUsed:   b.approvalsUsed,
	}

	ruleIDs := make([]string, 0, len(b.rules))
	for ruleID := range b.rules {
		ruleIDs = append(ruleIDs, ruleID)
	}
	sort.Strings(ruleIDs)
	for _, ruleID := range ruleIDs {
		rule := b.rules[ruleID]
		versions := make([]string, 0, len(rule.versions))
		for version := range rule.versions {
			versions = append(versions, version)
		}
		sort.Strings(versions)
		item := snapshotRule{RuleID: ruleID}
		for _, version := range versions {
			item.Versions = append(item.Versions, snapshotRuleVersion{
				Version: version,
				Status:  rule.versions[version],
			})
		}
		snapshot.Rules = append(snapshot.Rules, item)
	}

	partitionKeys := make([]partitionKey, 0, len(b.bindings))
	for key := range b.bindings {
		partitionKeys = append(partitionKeys, key)
	}
	sort.Slice(partitionKeys, func(i, j int) bool {
		if partitionKeys[i].dataset != partitionKeys[j].dataset {
			return partitionKeys[i].dataset < partitionKeys[j].dataset
		}
		return partitionKeys[i].partition < partitionKeys[j].partition
	})
	for _, key := range partitionKeys {
		bound := b.bindings[key]
		snapshot.Bindings = append(snapshot.Bindings, snapshotBinding{
			Dataset:   key.dataset,
			Partition: key.partition,
			RuleID:    bound.ruleID,
			Version:   bound.version,
		})
	}

	snapshot.Exceptions = make([]Exception, 0, len(b.exceptionOrder))
	for _, id := range b.exceptionOrder {
		if exception := b.exceptions[id]; exception != nil {
			snapshot.Exceptions = append(snapshot.Exceptions, *exception)
		}
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the board state from a snapshot payload.
func (b *QualityExceptionBoard) Restore(data []byte) error {
	var snapshot snapshotData
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Schema != boardSnapshotSchema {
		return ErrBadSnapshot
	}
	if snapshot.ApprovalsUsed < 0 {
		return ErrBadSnapshot
	}
	if snapshot.Config.MaxApprovals > 0 && snapshot.ApprovalsUsed > snapshot.Config.MaxApprovals {
		return ErrBadSnapshot
	}

	rules := make(map[string]*ruleState, len(snapshot.Rules))
	for _, item := range snapshot.Rules {
		if strings.TrimSpace(item.RuleID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := rules[item.RuleID]; exists {
			return ErrBadSnapshot
		}
		rule := &ruleState{versions: make(map[string]RuleStatus, len(item.Versions))}
		enabled := 0
		for _, version := range item.Versions {
			if strings.TrimSpace(version.Version) == "" {
				return ErrBadSnapshot
			}
			if !validRuleStatus(version.Status) {
				return ErrBadSnapshot
			}
			if _, exists := rule.versions[version.Version]; exists {
				return ErrBadSnapshot
			}
			if version.Status == RuleEnabled {
				enabled++
			}
			rule.versions[version.Version] = version.Status
		}
		if enabled > 1 {
			return ErrBadSnapshot
		}
		rules[item.RuleID] = rule
	}

	bindings := make(map[partitionKey]bindingState, len(snapshot.Bindings))
	for _, item := range snapshot.Bindings {
		if strings.TrimSpace(item.Dataset) == "" || strings.TrimSpace(item.Partition) == "" ||
			strings.TrimSpace(item.RuleID) == "" || strings.TrimSpace(item.Version) == "" {
			return ErrBadSnapshot
		}
		rule, exists := rules[item.RuleID]
		if !exists {
			return ErrBadSnapshot
		}
		if _, exists := rule.versions[item.Version]; !exists {
			return ErrBadSnapshot
		}
		key := partitionKey{dataset: item.Dataset, partition: item.Partition}
		if _, exists := bindings[key]; exists {
			return ErrBadSnapshot
		}
		bindings[key] = bindingState{ruleID: item.RuleID, version: item.Version}
	}

	exceptions := make(map[string]*Exception, len(snapshot.Exceptions))
	exceptionOrder := make([]string, 0, len(snapshot.Exceptions))
	unique := make(map[exceptionKey]struct{}, len(snapshot.Exceptions))
	for i := range snapshot.Exceptions {
		item := snapshot.Exceptions[i]
		if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Dataset) == "" ||
			strings.TrimSpace(item.Partition) == "" || item.Hits < 0 {
			return ErrBadSnapshot
		}
		if !validExceptionStatus(item.Status) {
			return ErrBadSnapshot
		}
		rule, exists := rules[item.RuleID]
		if !exists {
			return ErrBadSnapshot
		}
		if _, exists := rule.versions[item.RuleVersion]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := exceptions[item.ID]; exists {
			return ErrBadSnapshot
		}
		key := exceptionUniqueKey(&item)
		if _, exists := unique[key]; exists {
			return ErrBadSnapshot
		}
		unique[key] = struct{}{}
		exception := item
		exceptions[exception.ID] = &exception
		exceptionOrder = append(exceptionOrder, exception.ID)
	}

	nextExceptionID := snapshot.NextExceptionID
	if nextExceptionID <= 0 {
		nextExceptionID = 1
	}
	for {
		id := fmt.Sprintf("exc-%d", nextExceptionID)
		if _, exists := exceptions[id]; !exists {
			break
		}
		nextExceptionID++
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = snapshot.Config
	b.rules = rules
	b.bindings = bindings
	b.exceptions = exceptions
	b.exceptionOrder = exceptionOrder
	b.nextExceptionID = nextExceptionID
	b.approvalsUsed = snapshot.ApprovalsUsed
	return nil
}

func (b *QualityExceptionBoard) allocateExceptionID() string {
	for {
		id := fmt.Sprintf("exc-%d", b.nextExceptionID)
		b.nextExceptionID++
		if _, exists := b.exceptions[id]; !exists {
			return id
		}
	}
}

func (b *QualityExceptionBoard) heldCount() int {
	count := 0
	for _, exception := range b.exceptions {
		if exception.Status == ExceptionHeld {
			count++
		}
	}
	return count
}

func exceptionUniqueKey(exception *Exception) exceptionKey {
	return exceptionKey{
		dataset:     exception.Dataset,
		partition:   exception.Partition,
		recordKey:   exception.RecordKey,
		ruleID:      exception.RuleID,
		ruleVersion: exception.RuleVersion,
	}
}

func isOpenStatus(status ExceptionStatus) bool {
	return status == ExceptionNew || status == ExceptionHeld || status == ExceptionExpired
}

func isBlockingStatus(status ExceptionStatus) bool {
	return isOpenStatus(status)
}

func validRuleStatus(status RuleStatus) bool {
	return status == RuleDraft || status == RuleEnabled || status == RuleDisabled
}

func validExceptionStatus(status ExceptionStatus) bool {
	return status == ExceptionNew || status == ExceptionHeld ||
		status == ExceptionExempted || status == ExceptionReleased ||
		status == ExceptionExpired
}

func maxInt() int {
	return int(^uint(0) >> 1)
}
