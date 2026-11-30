package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth-05"
)

var bulkBase = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func newCoordinator(cfg impl.BulkConfig, apply impl.OperationApplier) *impl.ScimBulkCoordinator {
	cfg.Apply = apply
	c := impl.NewScimBulkCoordinator(cfg)
	c.SetNow(bulkBase)
	return c
}

func succeed(_ impl.BulkOperation) (string, error) { return "", nil }

func bulkOp(method, path, bulkID string, deps ...string) impl.BulkOperation {
	return impl.BulkOperation{Method: method, Path: path, BulkID: bulkID, DependsOn: deps}
}

func idApply(op impl.BulkOperation) (string, error) {
	return "obj-" + op.BulkID, nil
}

func failFor(badID string) impl.OperationApplier {
	return func(op impl.BulkOperation) (string, error) {
		if op.BulkID == badID {
			return "", errors.New("directory rejected " + badID)
		}
		return "obj-" + op.BulkID, nil
	}
}

func TestSubmitValidatesBatchAndOperations(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{}, succeed)

	if _, err := c.Submit(impl.BulkRequest{BatchID: " ", Operations: []impl.BulkOperation{bulkOp("POST", "/Users", "b1")}}); !errors.Is(err, impl.ErrInvalidBatchID) {
		t.Fatalf("blank batch error = %v, want ErrInvalidBatchID", err)
	}
	if _, err := c.Submit(impl.BulkRequest{BatchID: "batch-1"}); !errors.Is(err, impl.ErrEmptyBatch) {
		t.Fatalf("empty batch error = %v, want ErrEmptyBatch", err)
	}
	if _, err := c.Submit(impl.BulkRequest{BatchID: "batch-1", Operations: []impl.BulkOperation{bulkOp("GET", "/Users", "b1")}}); !errors.Is(err, impl.ErrInvalidOperation) {
		t.Fatalf("invalid method error = %v, want ErrInvalidOperation", err)
	}
	if _, err := c.Submit(impl.BulkRequest{BatchID: "batch-1", Operations: []impl.BulkOperation{bulkOp("POST", "  ", "b1")}}); !errors.Is(err, impl.ErrInvalidOperation) {
		t.Fatalf("blank path error = %v, want ErrInvalidOperation", err)
	}
	if _, err := c.Submit(impl.BulkRequest{BatchID: "batch-1", Operations: []impl.BulkOperation{bulkOp("POST", "/Users", "")}}); !errors.Is(err, impl.ErrInvalidOperation) {
		t.Fatalf("post without bulk id error = %v, want ErrInvalidOperation", err)
	}
}

func TestBulkIDCountLimit(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{MaxOperations: 5, MaxBulkIDs: 2}, succeed)
	batch := impl.BulkRequest{
		BatchID: "batch-1",
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2"),
			bulkOp("POST", "/Users", "b3"),
		},
	}
	if _, err := c.Submit(batch); !errors.Is(err, impl.ErrBulkIDLimit) {
		t.Fatalf("bulk id limit error = %v, want ErrBulkIDLimit", err)
	}
}

func TestDependencyValidation(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{}, succeed)

	unknown := impl.BulkRequest{
		BatchID: "batch-1",
		Operations: []impl.BulkOperation{
			bulkOp("PATCH", "/Users/1", "", "missing"),
		},
	}
	if _, err := c.Submit(unknown); !errors.Is(err, impl.ErrUnknownBulkID) {
		t.Fatalf("unknown dependency error = %v, want ErrUnknownBulkID", err)
	}

	forward := impl.BulkRequest{
		BatchID: "batch-2",
		Operations: []impl.BulkOperation{
			bulkOp("PATCH", "/Users/1", "", "b2"),
			bulkOp("POST", "/Users", "b2"),
		},
	}
	if _, err := c.Submit(forward); !errors.Is(err, impl.ErrForwardReference) {
		t.Fatalf("forward reference error = %v, want ErrForwardReference", err)
	}
}

func TestDependencyDepthLimit(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{MaxDependencyDepth: 2}, succeed)
	batch := impl.BulkRequest{
		BatchID: "batch-1",
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2", "b1"),
			bulkOp("POST", "/Users", "b3", "b2"),
		},
	}
	if _, err := c.Submit(batch); !errors.Is(err, impl.ErrDependencyDepth) {
		t.Fatalf("depth limit error = %v, want ErrDependencyDepth", err)
	}
}

func TestSuccessfulBatchAndQueries(t *testing.T) {
	calls := []string{}
	c := newCoordinator(impl.BulkConfig{}, func(op impl.BulkOperation) (string, error) {
		calls = append(calls, op.BulkID)
		return "id-" + op.BulkID, nil
	})
	batch := impl.BulkRequest{
		BatchID: "batch-1",
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users/1/roles", "b2", "b1"),
			bulkOp("POST", "/Groups", "b3"),
		},
	}
	result, err := c.Submit(batch)
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if result.Status != impl.BatchCompleted || result.Succeeded != 3 || result.Failed != 0 || result.NotExecuted != 0 {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Operations) != 3 {
		t.Fatalf("operations = %+v", result.Operations)
	}
	if len(calls) != 3 || calls[0] != "b1" || calls[1] != "b2" || calls[2] != "b3" {
		t.Fatalf("apply order = %v", calls)
	}
	op, err := c.Operation("batch-1", 0)
	if err != nil || op.Status != impl.OpSucceeded || op.ObjectID != "id-b1" {
		t.Fatalf("operation 0 = %+v, %v", op, err)
	}
	if _, err := c.Operation("batch-1", 7); !errors.Is(err, impl.ErrIndexOutOfRange) {
		t.Fatalf("bad index error = %v, want ErrIndexOutOfRange", err)
	}
	ref, err := c.Resolve("batch-1", "b1")
	if err != nil || ref.ObjectID != "id-b1" || ref.Status != impl.OpSucceeded {
		t.Fatalf("resolve = %+v, %v", ref, err)
	}
	if _, err := c.Resolve("batch-1", "b9"); !errors.Is(err, impl.ErrUnknownBulkIDRef) {
		t.Fatalf("unknown resolve error = %v, want ErrUnknownBulkIDRef", err)
	}
	if _, ok := c.Result("batch-1"); !ok {
		t.Fatalf("Result missing")
	}
	batches := c.Batches()
	if len(batches) != 1 || batches[0].Operations != 3 {
		t.Fatalf("Batches = %+v", batches)
	}
}

func TestFailureThresholdStopsRemaining(t *testing.T) {
	calls := 0
	c := newCoordinator(impl.BulkConfig{}, func(op impl.BulkOperation) (string, error) {
		calls++
		if op.BulkID == "b1" {
			return "", errors.New("conflict")
		}
		return "obj-" + op.BulkID, nil
	})
	result, err := c.Submit(impl.BulkRequest{
		BatchID:   "batch-1",
		Threshold: 1,
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2"),
			bulkOp("POST", "/Users", "b3"),
		},
	})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if result.Status != impl.BatchPartial || result.Failed != 1 || result.NotExecuted != 2 || result.Succeeded != 0 {
		t.Fatalf("result = %+v", result)
	}
	if calls != 1 {
		t.Fatalf("apply calls = %d, want 1", calls)
	}
	for _, index := range []int{1, 2} {
		op, opErr := c.Operation("batch-1", index)
		if opErr != nil || op.Status != impl.OpNotExecuted || op.Reason == "" {
			t.Fatalf("operation %d = %+v, %v", index, op, opErr)
		}
	}
}

func TestFailuresBelowThresholdContinue(t *testing.T) {
	calls := 0
	c := newCoordinator(impl.BulkConfig{}, func(op impl.BulkOperation) (string, error) {
		calls++
		if op.BulkID == "b1" || op.BulkID == "b2" {
			return "", errors.New("conflict")
		}
		return "obj-" + op.BulkID, nil
	})
	result, err := c.Submit(impl.BulkRequest{
		BatchID:   "batch-1",
		Threshold: 3,
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2"),
			bulkOp("POST", "/Users", "b3"),
		},
	})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if result.Status != impl.BatchPartial || result.Failed != 2 || result.Succeeded != 1 || result.NotExecuted != 0 {
		t.Fatalf("result = %+v", result)
	}
	if calls != 3 {
		t.Fatalf("apply calls = %d, want 3", calls)
	}
}

func TestSetFailureThresholdAppliesToFutureBatches(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{}, failFor("b1"))
	if err := c.SetFailureThreshold(2); err != nil {
		t.Fatalf("SetFailureThreshold failed: %v", err)
	}
	if err := c.SetFailureThreshold(0); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("threshold 0 error = %v, want ErrInvalidThreshold", err)
	}
	if err := c.SetFailureThreshold(impl.DefaultMaxOperations + 1); !errors.Is(err, impl.ErrInvalidThreshold) {
		t.Fatalf("oversized threshold error = %v, want ErrInvalidThreshold", err)
	}

	result, err := c.Submit(impl.BulkRequest{
		BatchID: "batch-1",
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2"),
		},
	})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if result.Failed != 1 || result.Succeeded != 1 || result.NotExecuted != 0 {
		t.Fatalf("threshold 2 result = %+v", result)
	}
}

func TestDependenciesExecuteInDeclarationOrder(t *testing.T) {
	order := []string{}
	c := newCoordinator(impl.BulkConfig{}, func(op impl.BulkOperation) (string, error) {
		order = append(order, op.BulkID)
		return "obj-" + op.BulkID, nil
	})
	result, err := c.Submit(impl.BulkRequest{
		BatchID: "batch-1",
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2", "b1"),
			bulkOp("POST", "/Users", "b3", "b2"),
		},
	})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if result.Status != impl.BatchCompleted || result.Succeeded != 3 {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"b1", "b2", "b3"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
	for _, id := range want {
		ref, resolveErr := c.Resolve("batch-1", id)
		if resolveErr != nil || ref.ObjectID != "obj-"+id {
			t.Fatalf("resolve %s = %+v, %v", id, ref, resolveErr)
		}
	}
}

func TestRollbackPartialBatch(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{}, failFor("b2"))
	partial, err := c.Submit(impl.BulkRequest{
		BatchID:   "partial",
		Threshold: 1,
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2"),
			bulkOp("POST", "/Users", "b3"),
		},
	})
	if err != nil || partial.Status != impl.BatchPartial {
		t.Fatalf("partial batch = %+v, %v", partial, err)
	}

	count, err := c.Rollback("partial")
	if err != nil || count != 1 {
		t.Fatalf("rollback = %d, %v, want 1", count, err)
	}
	rolled, ok := c.Result("partial")
	if !ok || rolled.Status != impl.BatchRolledBack {
		t.Fatalf("rolled result = %+v, %v", rolled, ok)
	}
	op, err := c.Operation("partial", 0)
	if err != nil || op.Status != impl.OpRolledBack {
		t.Fatalf("rolled operation = %+v, %v", op, err)
	}
	if _, err := c.Rollback("partial"); !errors.Is(err, impl.ErrAlreadyRolledBack) {
		t.Fatalf("second rollback error = %v, want ErrAlreadyRolledBack", err)
	}

	completed, err := c.Submit(impl.BulkRequest{
		BatchID:    "complete",
		Operations: []impl.BulkOperation{bulkOp("POST", "/Users", "b9")},
	})
	if err != nil || completed.Status != impl.BatchCompleted {
		t.Fatalf("completed batch = %+v, %v", completed, err)
	}
	if _, err := c.Rollback("complete"); !errors.Is(err, impl.ErrNothingToRollback) {
		t.Fatalf("completed rollback error = %v, want ErrNothingToRollback", err)
	}
	if _, err := c.Rollback("missing"); !errors.Is(err, impl.ErrBatchNotFound) {
		t.Fatalf("missing rollback error = %v, want ErrBatchNotFound", err)
	}
}

func TestSubmitSameBatchIsIdempotent(t *testing.T) {
	calls := 0
	c := newCoordinator(impl.BulkConfig{}, func(op impl.BulkOperation) (string, error) {
		calls++
		return "obj-" + op.BulkID, nil
	})
	batch := impl.BulkRequest{
		BatchID: "batch-1",
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "b1"),
			bulkOp("POST", "/Users", "b2", "b1"),
		},
	}
	first, err := c.Submit(batch)
	if err != nil {
		t.Fatalf("first submit failed: %v", err)
	}
	second, err := c.Submit(batch)
	if err != nil {
		t.Fatalf("second submit failed: %v", err)
	}
	if first.Status != second.Status || first.Succeeded != second.Succeeded {
		t.Fatalf("results differ: %+v vs %+v", first, second)
	}
	if len(second.Operations) != 2 || second.Operations[0].ObjectID != "obj-b1" {
		t.Fatalf("second operations = %+v", second.Operations)
	}
	if calls != 2 {
		t.Fatalf("apply calls = %d, want 2 (no replay)", calls)
	}
}

func TestDuplicateBatchIDWithDifferentContent(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{}, succeed)
	batch := impl.BulkRequest{
		BatchID:    "batch-1",
		Operations: []impl.BulkOperation{bulkOp("POST", "/Users", "b1")},
	}
	if _, err := c.Submit(batch); err != nil {
		t.Fatalf("first submit failed: %v", err)
	}
	changed := impl.BulkRequest{
		BatchID:    "batch-1",
		Operations: []impl.BulkOperation{bulkOp("POST", "/Users", "b2")},
	}
	if _, err := c.Submit(changed); !errors.Is(err, impl.ErrDuplicateBatchID) {
		t.Fatalf("changed batch error = %v, want ErrDuplicateBatchID", err)
	}
}

func TestBatchLimitEnforced(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{MaxBatches: 1}, succeed)
	if _, err := c.Submit(impl.BulkRequest{
		BatchID:    "batch-1",
		Operations: []impl.BulkOperation{bulkOp("POST", "/Users", "b1")},
	}); err != nil {
		t.Fatalf("first batch failed: %v", err)
	}
	if _, err := c.Submit(impl.BulkRequest{
		BatchID:    "batch-2",
		Operations: []impl.BulkOperation{bulkOp("POST", "/Users", "b2")},
	}); !errors.Is(err, impl.ErrBatchLimit) {
		t.Fatalf("second batch error = %v, want ErrBatchLimit", err)
	}
}

func TestSnapshotRestoreKeepsBatches(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{}, failFor("b2"))
	if _, err := c.Submit(impl.BulkRequest{
		BatchID: "complete",
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "x1"),
			bulkOp("POST", "/Groups", "x2"),
		},
	}); err != nil {
		t.Fatalf("complete submit failed: %v", err)
	}
	if _, err := c.Submit(impl.BulkRequest{
		BatchID:   "partial",
		Threshold: 1,
		Operations: []impl.BulkOperation{
			bulkOp("POST", "/Users", "c1"),
			bulkOp("POST", "/Users", "c2"),
			bulkOp("POST", "/Users", "c3"),
		},
	}); err != nil {
		t.Fatalf("partial submit failed: %v", err)
	}

	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCoordinator(impl.BulkConfig{}, succeed)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	complete, ok := restored.Result("complete")
	if !ok || complete.Status != impl.BatchCompleted || complete.Succeeded != 2 {
		t.Fatalf("restored complete = %+v, %v", complete, ok)
	}
	ref, err := restored.Resolve("complete", "x1")
	if err != nil || ref.ObjectID != "obj-x1" {
		t.Fatalf("restored resolve = %+v, %v", ref, err)
	}
	partial, ok := restored.Result("partial")
	if !ok || partial.Status != impl.BatchPartial || partial.Failed != 1 || partial.NotExecuted != 1 {
		t.Fatalf("restored partial = %+v, %v", partial, ok)
	}

	if err := restored.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if got := len(restored.Batches()); got != 2 {
		t.Fatalf("bad restore changed batch count to %d", got)
	}
}

func TestConcurrentBatchesAreIsolated(t *testing.T) {
	c := newCoordinator(impl.BulkConfig{}, idApply)
	const workers = 6
	var wg sync.WaitGroup
	results := make([]impl.BulkResult, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			batchID := "batch-" + string(rune('a'+idx))
			b1 := "u-" + string(rune('a'+idx))
			b2 := "g-" + string(rune('a'+idx))
			results[idx], errs[idx] = c.Submit(impl.BulkRequest{
				BatchID: batchID,
				Operations: []impl.BulkOperation{
					bulkOp("POST", "/Users", b1),
					bulkOp("POST", "/Groups", b2),
				},
			})
		}(i)
	}
	wg.Wait()

	seen := map[string]bool{}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if results[i].Status != impl.BatchCompleted || results[i].Succeeded != 2 {
			t.Fatalf("worker %d result = %+v", i, results[i])
		}
		for _, op := range results[i].Operations {
			if seen[op.ObjectID] {
				t.Fatalf("duplicate object id %s", op.ObjectID)
			}
			seen[op.ObjectID] = true
		}
	}
	if got := len(c.Batches()); got != workers {
		t.Fatalf("Batches length = %d, want %d", got, workers)
	}
}
