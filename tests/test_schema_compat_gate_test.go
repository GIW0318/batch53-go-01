package task

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch53-go-data-analysis-01"
)

func newGate(limits impl.GateLimits) *impl.SchemaCompatGate {
	return impl.NewSchemaCompatGate(limits)
}

func mustRegister(t *testing.T, g *impl.SchemaCompatGate, dataset string) {
	t.Helper()
	if err := g.RegisterDataset(dataset); err != nil {
		t.Fatalf("RegisterDataset(%q) = %v", dataset, err)
	}
}

func mustSubmit(t *testing.T, g *impl.SchemaCompatGate, dataset, version string, fields []impl.FieldSpec) {
	t.Helper()
	got, err := g.SubmitCandidate(impl.SchemaVersion{Version: version, Dataset: dataset, Fields: fields})
	if err != nil {
		t.Fatalf("SubmitCandidate(%s) = %v", version, err)
	}
	if got != version {
		t.Fatalf("SubmitCandidate(%s) returned %q", version, got)
	}
}

func mustValidate(t *testing.T, g *impl.SchemaCompatGate, dataset, version string, dir impl.CompatDirection) {
	t.Helper()
	if err := g.Validate(dataset, version, dir); err != nil {
		t.Fatalf("Validate(%s,%s) = %v", dataset, version, err)
	}
}

func mustPublish(t *testing.T, g *impl.SchemaCompatGate, dataset, version string) {
	t.Helper()
	if err := g.Publish(dataset, version); err != nil {
		t.Fatalf("Publish(%s,%s) = %v", dataset, version, err)
	}
}

func TestRegisterDatasetRejectsBlankName(t *testing.T) {
	g := newGate(impl.GateLimits{})

	if err := g.RegisterDataset("   "); !errors.Is(err, impl.ErrInvalidDataset) {
		t.Fatalf("blank dataset error = %v, want ErrInvalidDataset", err)
	}
	if err := g.RegisterDataset("orders"); err != nil {
		t.Fatalf("RegisterDataset(orders) = %v", err)
	}
}

func TestRegisterDatasetRejectsDuplicate(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")

	if err := g.RegisterDataset("orders"); !errors.Is(err, impl.ErrDatasetExists) {
		t.Fatalf("duplicate dataset error = %v, want ErrDatasetExists", err)
	}
}

func TestSubmitCandidateStartsDraft(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")

	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})
	status, ok := g.Status("orders", "v1")
	if !ok || status != impl.VersionDraft {
		t.Fatalf("fresh candidate status = %q/%v, want draft", status, ok)
	}
	versions := g.Versions("orders")
	if !reflect.DeepEqual(versions, []string{"v1"}) {
		t.Fatalf("versions = %v, want [v1]", versions)
	}
}

func TestSubmitCandidateUnknownDatasetRejected(t *testing.T) {
	g := newGate(impl.GateLimits{})

	_, err := g.SubmitCandidate(impl.SchemaVersion{
		Version: "v1",
		Dataset: "ghost",
		Fields:  []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}},
	})
	if !errors.Is(err, impl.ErrUnknownDataset) {
		t.Fatalf("unknown dataset error = %v, want ErrUnknownDataset", err)
	}
}

func TestSubmitCandidateDuplicateVersionRejected(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")

	_, err := g.SubmitCandidate(impl.SchemaVersion{
		Version: "v1",
		Dataset: "orders",
		Fields:  []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}},
	})
	if !errors.Is(err, impl.ErrVersionConflict) {
		t.Fatalf("duplicate version error = %v, want ErrVersionConflict", err)
	}
	if got := len(g.Versions("orders")); got != 1 {
		t.Fatalf("version count after duplicate = %d, want 1", got)
	}
}

func TestConcurrentSubmitKeepsSingleCandidate(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")

	const workers = 8
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := g.SubmitCandidate(impl.SchemaVersion{
				Version: fmt.Sprintf("v%d", n),
				Dataset: "orders",
				Fields:  []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}},
			})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)

	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("successful concurrent submissions = %d, want 1", successes)
	}
	if got := len(g.Versions("orders")); got != 1 {
		t.Fatalf("version count after race = %d, want 1", got)
	}
}

func TestValidateReadRejectsNarrowing(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeFloat}})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")
	mustSubmit(t, g, "orders", "v2", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})

	if err := g.Validate("orders", "v2", impl.DirectionRead); !errors.Is(err, impl.ErrIncompatibleRead) {
		t.Fatalf("narrowing error = %v, want ErrIncompatibleRead", err)
	}
	status, ok := g.Status("orders", "v2")
	if !ok || status != impl.VersionDraft {
		t.Fatalf("rejected candidate status = %q/%v, want draft", status, ok)
	}
}

func TestValidateReadAllowsWidening(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")
	mustSubmit(t, g, "orders", "v2", []impl.FieldSpec{{Name: "amount", Type: impl.TypeFloat}})

	if err := g.Validate("orders", "v2", impl.DirectionRead); err != nil {
		t.Fatalf("widening rejected: %v", err)
	}
	status, ok := g.Status("orders", "v2")
	if !ok || status != impl.VersionValidated {
		t.Fatalf("validated status = %q/%v, want validated", status, ok)
	}
}

func TestPublishRequiresValidation(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})

	if err := g.Publish("orders", "v1"); !errors.Is(err, impl.ErrNotValidated) {
		t.Fatalf("publish unvalidated error = %v, want ErrNotValidated", err)
	}
	if _, ok := g.ActiveVersion("orders"); ok {
		t.Fatalf("unvalidated version became active")
	}
}

func TestPublishRetiresPreviousActive(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")

	mustSubmit(t, g, "orders", "v2", []impl.FieldSpec{{Name: "amount", Type: impl.TypeFloat}})
	mustValidate(t, g, "orders", "v2", impl.DirectionRead)
	mustPublish(t, g, "orders", "v2")

	active, ok := g.ActiveVersion("orders")
	if !ok || active != "v2" {
		t.Fatalf("active version = %q/%v, want v2", active, ok)
	}
	if status, _ := g.Status("orders", "v1"); status != impl.VersionRetired {
		t.Fatalf("v1 status = %q, want retired", status)
	}
	if status, _ := g.Status("orders", "v2"); status != impl.VersionActive {
		t.Fatalf("v2 status = %q, want active", status)
	}
}

func TestResolveFieldFollowsRename(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "user_id", Type: impl.TypeString}})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")

	mustSubmit(t, g, "orders", "v2", []impl.FieldSpec{{
		Name:    "uid",
		Type:    impl.TypeString,
		Aliases: []string{"user_id"},
	}})
	mustValidate(t, g, "orders", "v2", impl.DirectionWrite)
	mustPublish(t, g, "orders", "v2")

	name, ok, err := g.ResolveField("orders", "v2", "user_id")
	if err != nil {
		t.Fatalf("ResolveField(user_id) = %v", err)
	}
	if !ok || name != "uid" {
		t.Fatalf("ResolveField(user_id) = %q/%v, want uid", name, ok)
	}
}

func TestSubmitCandidateRejectsAmbiguousAlias(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")

	_, err := g.SubmitCandidate(impl.SchemaVersion{
		Version: "v1",
		Dataset: "orders",
		Fields: []impl.FieldSpec{
			{Name: "a", Type: impl.TypeString, Aliases: []string{"legacy"}},
			{Name: "b", Type: impl.TypeString, Aliases: []string{"legacy"}},
		},
	})
	if !errors.Is(err, impl.ErrAliasAmbiguous) {
		t.Fatalf("ambiguous alias error = %v, want ErrAliasAmbiguous", err)
	}
	if got := len(g.Versions("orders")); got != 0 {
		t.Fatalf("rejected candidate left %d versions, want 0", got)
	}
}

func TestCompareReportsAddedAndWidened(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{
		{Name: "amount", Type: impl.TypeInt},
		{Name: "note", Type: impl.TypeString},
	})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")

	mustSubmit(t, g, "orders", "v2", []impl.FieldSpec{
		{Name: "amount", Type: impl.TypeFloat},
		{Name: "note", Type: impl.TypeString},
		{Name: "channel", Type: impl.TypeString},
	})
	mustValidate(t, g, "orders", "v2", impl.DirectionRead)
	mustPublish(t, g, "orders", "v2")

	diff, err := g.Compare("orders", "v1", "v2")
	if err != nil {
		t.Fatalf("Compare = %v", err)
	}
	if !reflect.DeepEqual(diff.Added, []string{"channel"}) {
		t.Fatalf("added = %v, want [channel]", diff.Added)
	}
	if !reflect.DeepEqual(diff.Widened, []string{"amount"}) {
		t.Fatalf("widened = %v, want [amount]", diff.Widened)
	}
	if len(diff.Removed) != 0 || len(diff.Narrowed) != 0 {
		t.Fatalf("unexpected removed/narrowed = %v/%v", diff.Removed, diff.Narrowed)
	}
}

func TestVersionLimitRejectsCandidate(t *testing.T) {
	g := newGate(impl.GateLimits{MaxVersions: 1})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")

	_, err := g.SubmitCandidate(impl.SchemaVersion{
		Version: "v2",
		Dataset: "orders",
		Fields:  []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}},
	})
	if !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("version limit error = %v, want ErrLimitExceeded", err)
	}
	if versions := g.Versions("orders"); !reflect.DeepEqual(versions, []string{"v1"}) {
		t.Fatalf("versions after limit = %v, want [v1]", versions)
	}
}

func TestSnapshotRestoreKeepsActivePointer(t *testing.T) {
	g := newGate(impl.GateLimits{})
	mustRegister(t, g, "orders")
	mustSubmit(t, g, "orders", "v1", []impl.FieldSpec{{Name: "amount", Type: impl.TypeInt}})
	mustValidate(t, g, "orders", "v1", impl.DirectionRead)
	mustPublish(t, g, "orders", "v1")
	mustSubmit(t, g, "orders", "v2", []impl.FieldSpec{{Name: "amount", Type: impl.TypeFloat}})
	mustValidate(t, g, "orders", "v2", impl.DirectionRead)
	mustPublish(t, g, "orders", "v2")

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot = %v", err)
	}
	restored := newGate(impl.GateLimits{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	active, ok := restored.ActiveVersion("orders")
	if !ok || active != "v2" {
		t.Fatalf("restored active = %q/%v, want v2", active, ok)
	}
	if versions := restored.Versions("orders"); !reflect.DeepEqual(versions, []string{"v1", "v2"}) {
		t.Fatalf("restored versions = %v, want [v1 v2]", versions)
	}
	if status, _ := restored.Status("orders", "v1"); status != impl.VersionRetired {
		t.Fatalf("restored v1 status = %q, want retired", status)
	}
}
