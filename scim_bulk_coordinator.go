package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidBatchID      = errors.New("invalid batch id")
	ErrEmptyBatch          = errors.New("batch has no operations")
	ErrOperationLimit      = errors.New("operation limit reached")
	ErrBulkIDLimit         = errors.New("bulk id limit reached")
	ErrDuplicateBatchID    = errors.New("batch id reused with different content")
	ErrBatchLimit          = errors.New("batch limit reached")
	ErrInvalidOperation    = errors.New("invalid operation")
	ErrInvalidThreshold    = errors.New("invalid failure threshold")
	ErrUnknownBulkID       = errors.New("unknown bulk id")
	ErrForwardReference    = errors.New("bulk id referenced before it is defined")
	ErrDependencyDepth     = errors.New("dependency depth limit reached")
	ErrDuplicateBulkID     = errors.New("duplicate bulk id inside batch")
	ErrBatchNotFound       = errors.New("batch not found")
	ErrIndexOutOfRange     = errors.New("operation index out of range")
	ErrNothingToRollback   = errors.New("batch has nothing to roll back")
	ErrAlreadyRolledBack   = errors.New("batch already rolled back")
	ErrUnknownBulkIDRef    = errors.New("bulk id not found in batch")
	ErrUnresolvedReference = errors.New("bulk id did not resolve to an object")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
	ErrSnapshotTooLarge    = errors.New("snapshot exceeds size limit")
)

// Operation states recorded in a batch result.
const (
	OpSucceeded   = "succeeded"
	OpFailed      = "failed"
	OpNotExecuted = "not_executed"
	OpRolledBack  = "rolled_back"
)

// Batch states reported by Result and Batches.
const (
	BatchCompleted  = "completed"
	BatchPartial    = "partial"
	BatchRolledBack = "rolled_back"
)

// Defaults applied when the configuration leaves a field unset.
const (
	DefaultMaxOperations     = 100
	DefaultMaxBulkIDs        = 50
	DefaultMaxDependency     = 8
	DefaultMaxBatches        = 16
	DefaultFailureThreshold  = 1
	DefaultBulkSnapshotLimit = 64 * 1024
)

const bulkSnapshotVersion = 1

// OperationApplier performs one write against the directory.
type OperationApplier func(op BulkOperation) (string, error)

// BulkConfig carries the batch limits and the directory adapter.
type BulkConfig struct {
	MaxOperations           int
	MaxBulkIDs              int
	MaxDependencyDepth      int
	MaxBatches              int
	DefaultFailureThreshold int
	SnapshotLimit           int
	Apply                   OperationApplier
}

// BulkOperation is one write inside a batch.
type BulkOperation struct {
	Method    string
	Path      string
	BulkID    string
	DependsOn []string
	Payload   string
}

// BulkRequest is one submitted batch.
type BulkRequest struct {
	BatchID    string
	Threshold  int
	Operations []BulkOperation
}

// OperationResult is the outcome of one operation.
type OperationResult struct {
	Index    int
	BulkID   string
	Method   string
	Path     string
	Status   string
	ObjectID string
	Reason   string
}

// BulkResult is the outcome of one batch.
type BulkResult struct {
	BatchID     string
	Status      string
	Succeeded   int
	Failed      int
	NotExecuted int
	Operations  []OperationResult
	At          time.Time
}

// ResolvedRef maps a bulk id to the object it created.
type ResolvedRef struct {
	BulkID   string
	ObjectID string
	Status   string
}

// BatchInfo is the summary of one stored batch.
type BatchInfo struct {
	BatchID    string
	Status     string
	Operations int
}

type storedBatch struct {
	request BulkRequest
	result  BulkResult
}

// ScimBulkCoordinator executes directory batches with bulk id references.
type ScimBulkCoordinator struct {
	mu      sync.Mutex
	cfg     BulkConfig
	now     time.Time
	batches map[string]*storedBatch
}

// NewScimBulkCoordinator builds an empty coordinator.
func NewScimBulkCoordinator(cfg BulkConfig) *ScimBulkCoordinator {
	return &ScimBulkCoordinator{
		cfg:     normalizeBulkConfig(cfg),
		now:     time.Now(),
		batches: make(map[string]*storedBatch),
	}
}

func normalizeBulkConfig(cfg BulkConfig) BulkConfig {
	if cfg.MaxOperations <= 0 {
		cfg.MaxOperations = DefaultMaxOperations
	}
	if cfg.MaxBulkIDs <= 0 {
		cfg.MaxBulkIDs = DefaultMaxBulkIDs
	}
	if cfg.MaxDependencyDepth <= 0 {
		cfg.MaxDependencyDepth = DefaultMaxDependency
	}
	if cfg.MaxBatches <= 0 {
		cfg.MaxBatches = DefaultMaxBatches
	}
	if cfg.DefaultFailureThreshold <= 0 {
		cfg.DefaultFailureThreshold = DefaultFailureThreshold
	}
	if cfg.SnapshotLimit <= 0 {
		cfg.SnapshotLimit = DefaultBulkSnapshotLimit
	}
	return cfg
}

// Config reports the effective limits.
func (c *ScimBulkCoordinator) Config() BulkConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// SetNow injects the clock recorded on batch results.
func (c *ScimBulkCoordinator) SetNow(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// SetFailureThreshold changes the default threshold of future batches.
func (c *ScimBulkCoordinator) SetFailureThreshold(threshold int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if threshold <= 0 || threshold > c.cfg.MaxOperations {
		return ErrInvalidThreshold
	}
	c.cfg.DefaultFailureThreshold = threshold
	return nil
}

// Submit validates and executes one batch.
func (c *ScimBulkCoordinator) Submit(batch BulkRequest) (BulkResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if strings.TrimSpace(batch.BatchID) == "" {
		return BulkResult{}, ErrInvalidBatchID
	}
	if len(batch.Operations) > c.cfg.MaxOperations {
		return BulkResult{}, ErrOperationLimit
	}

	request := cloneBulkRequest(batch)
	if stored, ok := c.batches[request.BatchID]; ok {
		if !bulkRequestsEqual(stored.request, request) {
			return BulkResult{}, ErrDuplicateBatchID
		}
		return cloneBulkResult(stored.result), nil
	}

	threshold, err := validateBulkRequest(c.cfg, request)
	if err != nil {
		return BulkResult{}, err
	}
	if len(c.batches) >= c.cfg.MaxBatches {
		return BulkResult{}, ErrBatchLimit
	}

	result := c.execute(request, threshold)
	c.batches[request.BatchID] = &storedBatch{
		request: cloneBulkRequest(request),
		result:  cloneBulkResult(result),
	}
	return cloneBulkResult(result), nil
}

// Result returns one stored batch result.
func (c *ScimBulkCoordinator) Result(batchID string) (BulkResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.batches[batchID]
	if !ok {
		return BulkResult{}, false
	}
	return cloneBulkResult(stored.result), true
}

// Operation returns one operation result of a stored batch.
func (c *ScimBulkCoordinator) Operation(batchID string, index int) (OperationResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.batches[batchID]
	if !ok {
		return OperationResult{}, ErrBatchNotFound
	}
	if index < 0 || index >= len(stored.result.Operations) {
		return OperationResult{}, ErrIndexOutOfRange
	}
	return stored.result.Operations[index], nil
}

// Resolve maps one bulk id of a stored batch to its created object.
func (c *ScimBulkCoordinator) Resolve(batchID, bulkID string) (ResolvedRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.batches[batchID]
	if !ok {
		return ResolvedRef{}, ErrBatchNotFound
	}
	if strings.TrimSpace(bulkID) == "" {
		return ResolvedRef{}, ErrUnknownBulkIDRef
	}
	for i, op := range stored.request.Operations {
		if op.BulkID != bulkID {
			continue
		}
		if i >= len(stored.result.Operations) {
			return ResolvedRef{}, ErrUnresolvedReference
		}
		result := stored.result.Operations[i]
		if result.Status != OpSucceeded {
			return ResolvedRef{}, ErrUnresolvedReference
		}
		return ResolvedRef{BulkID: bulkID, ObjectID: result.ObjectID, Status: result.Status}, nil
	}
	return ResolvedRef{}, ErrUnknownBulkIDRef
}

// Rollback marks the succeeded operations of a partial batch as rolled back.
func (c *ScimBulkCoordinator) Rollback(batchID string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, ok := c.batches[batchID]
	if !ok {
		return 0, ErrBatchNotFound
	}
	switch stored.result.Status {
	case BatchRolledBack:
		return 0, ErrAlreadyRolledBack
	case BatchCompleted:
		return 0, ErrNothingToRollback
	case BatchPartial:
		count := 0
		for i := range stored.result.Operations {
			if stored.result.Operations[i].Status == OpSucceeded {
				stored.result.Operations[i].Status = OpRolledBack
				count++
			}
		}
		if count == 0 {
			return 0, ErrNothingToRollback
		}
		stored.result.Status = BatchRolledBack
		return count, nil
	default:
		return 0, ErrNothingToRollback
	}
}

// Batches lists every stored batch in ascending batch id order.
func (c *ScimBulkCoordinator) Batches() []BatchInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	infos := make([]BatchInfo, 0, len(c.batches))
	for batchID, stored := range c.batches {
		infos = append(infos, BatchInfo{
			BatchID:    batchID,
			Status:     stored.result.Status,
			Operations: len(stored.result.Operations),
		})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].BatchID < infos[j].BatchID })
	return infos
}

type bulkSnapshot struct {
	Version  int                 `json:"version"`
	Checksum string              `json:"checksum"`
	Batches  []bulkSnapshotBatch `json:"batches"`
}

type bulkSnapshotBatch struct {
	Request BulkRequest `json:"request"`
	Result  BulkResult  `json:"result"`
}

// Snapshot exports every stored batch together with its request.
func (c *ScimBulkCoordinator) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	batches := make([]bulkSnapshotBatch, 0, len(c.batches))
	for _, stored := range c.batches {
		batches = append(batches, bulkSnapshotBatch{
			Request: cloneBulkRequest(stored.request),
			Result:  cloneBulkResult(stored.result),
		})
	}
	sort.Slice(batches, func(i, j int) bool {
		return batches[i].Request.BatchID < batches[j].Request.BatchID
	})

	payload, err := json.Marshal(batches)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	snapshot := bulkSnapshot{
		Version:  bulkSnapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Batches:  batches,
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	if len(data) > c.cfg.SnapshotLimit {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the coordinator state from a snapshot payload.
func (c *ScimBulkCoordinator) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(data) > c.cfg.SnapshotLimit {
		return ErrSnapshotTooLarge
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snapshot bulkSnapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != bulkSnapshotVersion {
		return ErrBadSnapshot
	}

	payload, err := json.Marshal(snapshot.Batches)
	if err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(payload)
	if snapshot.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}
	if len(snapshot.Batches) > c.cfg.MaxBatches {
		return ErrBatchLimit
	}

	restored := make(map[string]*storedBatch, len(snapshot.Batches))
	for _, item := range snapshot.Batches {
		request := cloneBulkRequest(item.Request)
		result := cloneBulkResult(item.Result)
		if err := validateRestoredBatch(c.cfg, request, result); err != nil {
			return err
		}
		if _, exists := restored[request.BatchID]; exists {
			return ErrBadSnapshot
		}
		restored[request.BatchID] = &storedBatch{request: request, result: result}
	}

	c.batches = restored
	return nil
}

func validateBulkRequest(cfg BulkConfig, batch BulkRequest) (int, error) {
	if strings.TrimSpace(batch.BatchID) == "" {
		return 0, ErrInvalidBatchID
	}
	if len(batch.Operations) == 0 {
		return 0, ErrEmptyBatch
	}
	if len(batch.Operations) > cfg.MaxOperations {
		return 0, ErrOperationLimit
	}

	threshold := batch.Threshold
	if threshold == 0 {
		threshold = cfg.DefaultFailureThreshold
	}
	if threshold <= 0 || threshold > cfg.MaxOperations {
		return 0, ErrInvalidThreshold
	}

	ids := make(map[string]int, len(batch.Operations))
	for i, op := range batch.Operations {
		if !validBulkMethod(op.Method) {
			return 0, ErrInvalidOperation
		}
		if strings.TrimSpace(op.Path) == "" {
			return 0, ErrInvalidOperation
		}
		hasBulkID := strings.TrimSpace(op.BulkID) != ""
		if strings.EqualFold(strings.TrimSpace(op.Method), "POST") && !hasBulkID {
			return 0, ErrInvalidOperation
		}
		if hasBulkID {
			if _, exists := ids[op.BulkID]; exists {
				return 0, ErrDuplicateBulkID
			}
			ids[op.BulkID] = i
			if len(ids) > cfg.MaxBulkIDs {
				return 0, ErrBulkIDLimit
			}
		}
	}

	depths := make([]int, len(batch.Operations))
	for i, op := range batch.Operations {
		depth := 1
		for _, dependency := range op.DependsOn {
			dependencyIndex, exists := ids[dependency]
			if !exists {
				return 0, ErrUnknownBulkID
			}
			if dependencyIndex >= i {
				return 0, ErrForwardReference
			}
			if depths[dependencyIndex]+1 > depth {
				depth = depths[dependencyIndex] + 1
			}
		}
		if depth > cfg.MaxDependencyDepth {
			return 0, ErrDependencyDepth
		}
		depths[i] = depth
	}

	return threshold, nil
}

func validBulkMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "POST", "PATCH", "PUT", "DELETE":
		return true
	default:
		return false
	}
}

func (c *ScimBulkCoordinator) execute(request BulkRequest, threshold int) BulkResult {
	results := make([]OperationResult, len(request.Operations))
	statuses := make(map[string]string, len(request.Operations))
	failureCount := 0
	thresholdReached := false

	for i, op := range request.Operations {
		result := OperationResult{
			Index:  i,
			BulkID: op.BulkID,
			Method: op.Method,
			Path:   op.Path,
		}

		if thresholdReached {
			result.Status = OpNotExecuted
			result.Reason = "failure threshold reached"
			results[i] = result
			continue
		}

		blockedReason := ""
		for _, dependency := range op.DependsOn {
			if statuses[dependency] != OpSucceeded {
				blockedReason = fmt.Sprintf("dependency %q did not succeed", dependency)
				break
			}
		}
		if blockedReason != "" {
			result.Status = OpNotExecuted
			result.Reason = blockedReason
			results[i] = result
			continue
		}

		applyOp := op
		applyOp.DependsOn = append([]string(nil), op.DependsOn...)
		var objectID string
		var err error
		if c.cfg.Apply == nil {
			err = errors.New("directory applier is not configured")
		} else {
			objectID, err = c.cfg.Apply(applyOp)
		}
		if err != nil {
			result.Status = OpFailed
			result.Reason = err.Error()
			if result.Reason == "" {
				result.Reason = "directory operation failed"
			}
			failureCount++
			if failureCount >= threshold {
				thresholdReached = true
			}
		} else {
			result.Status = OpSucceeded
			result.ObjectID = objectID
		}
		results[i] = result
		if strings.TrimSpace(op.BulkID) != "" {
			statuses[op.BulkID] = result.Status
		}
	}

	batchResult := BulkResult{
		BatchID:    request.BatchID,
		Status:     BatchCompleted,
		Operations: results,
		At:         c.now,
	}
	for _, result := range results {
		switch result.Status {
		case OpSucceeded:
			batchResult.Succeeded++
		case OpFailed:
			batchResult.Failed++
		case OpNotExecuted:
			batchResult.NotExecuted++
		}
	}
	if batchResult.Failed != 0 || batchResult.NotExecuted != 0 {
		batchResult.Status = BatchPartial
	}
	return batchResult
}

func validateRestoredBatch(cfg BulkConfig, request BulkRequest, result BulkResult) error {
	if _, err := validateBulkRequest(cfg, request); err != nil {
		return ErrBadSnapshot
	}
	if result.BatchID != request.BatchID || len(result.Operations) != len(request.Operations) {
		return ErrBadSnapshot
	}
	if result.Succeeded < 0 || result.Failed < 0 || result.NotExecuted < 0 {
		return ErrBadSnapshot
	}

	statuses := make([]string, len(result.Operations))
	failed := 0
	notExecuted := 0
	succeededOrRolledBack := 0
	rolledBack := 0
	for i, opResult := range result.Operations {
		op := request.Operations[i]
		if opResult.Index != i || opResult.BulkID != op.BulkID || opResult.Method != op.Method || opResult.Path != op.Path {
			return ErrBadSnapshot
		}
		statuses[i] = opResult.Status
		switch opResult.Status {
		case OpSucceeded:
			succeededOrRolledBack++
			if opResult.Reason != "" {
				return ErrBadSnapshot
			}
		case OpFailed:
			failed++
			if opResult.Reason == "" || opResult.ObjectID != "" {
				return ErrBadSnapshot
			}
		case OpNotExecuted:
			notExecuted++
			if opResult.Reason == "" || opResult.ObjectID != "" {
				return ErrBadSnapshot
			}
		case OpRolledBack:
			succeededOrRolledBack++
			rolledBack++
			if opResult.Reason != "" {
				return ErrBadSnapshot
			}
		default:
			return ErrBadSnapshot
		}
	}

	if result.Failed != failed || result.NotExecuted != notExecuted || result.Succeeded != succeededOrRolledBack {
		return ErrBadSnapshot
	}
	switch result.Status {
	case BatchCompleted:
		if rolledBack != 0 || failed != 0 || notExecuted != 0 {
			return ErrBadSnapshot
		}
	case BatchPartial:
		if rolledBack != 0 || failed+notExecuted == 0 {
			return ErrBadSnapshot
		}
	case BatchRolledBack:
		if rolledBack == 0 {
			return ErrBadSnapshot
		}
		for _, status := range statuses {
			if status == OpSucceeded {
				return ErrBadSnapshot
			}
		}
	default:
		return ErrBadSnapshot
	}
	return nil
}

func cloneBulkRequest(request BulkRequest) BulkRequest {
	cloned := request
	if request.Operations == nil {
		return cloned
	}
	cloned.Operations = make([]BulkOperation, len(request.Operations))
	for i, op := range request.Operations {
		cloned.Operations[i] = op
		if op.DependsOn != nil {
			cloned.Operations[i].DependsOn = append([]string(nil), op.DependsOn...)
		}
	}
	return cloned
}

func bulkRequestsEqual(left, right BulkRequest) bool {
	if left.BatchID != right.BatchID || left.Threshold != right.Threshold || len(left.Operations) != len(right.Operations) {
		return false
	}
	for i := range left.Operations {
		a := left.Operations[i]
		b := right.Operations[i]
		if a.Method != b.Method || a.Path != b.Path || a.BulkID != b.BulkID || a.Payload != b.Payload || len(a.DependsOn) != len(b.DependsOn) {
			return false
		}
		for j := range a.DependsOn {
			if a.DependsOn[j] != b.DependsOn[j] {
				return false
			}
		}
	}
	return true
}

func cloneBulkResult(result BulkResult) BulkResult {
	cloned := result
	if result.Operations != nil {
		cloned.Operations = append([]OperationResult(nil), result.Operations...)
	}
	return cloned
}
