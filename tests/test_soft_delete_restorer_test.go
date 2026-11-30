package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-app-server2-04"
)

func newRestorer(maxCascade, maxTombstones int, retention int64) *impl.SoftDeleteRestorer {
	return impl.NewSoftDeleteRestorer(impl.RestorerConfig{
		MaxCascade:    maxCascade,
		MaxTombstones: maxTombstones,
		Retention:     retention,
	})
}

func create(t *testing.T, s *impl.SoftDeleteRestorer, tenant string, spec impl.ResourceSpec) impl.Resource {
	t.Helper()
	res, err := s.Create(tenant, spec)
	if err != nil {
		t.Fatalf("Create(%q, %q): %v", tenant, spec.ID, err)
	}
	return res
}

func TestCreateValidatesTenantAndIdentity(t *testing.T) {
	s := newRestorer(16, 100, 10)

	if _, err := s.Create("", impl.ResourceSpec{ID: "r-1", Name: "n-1"}); !errors.Is(err, impl.ErrInvalidTenant) {
		t.Fatalf("empty tenant err = %v, want ErrInvalidTenant", err)
	}
	if _, err := s.Create("t-1", impl.ResourceSpec{ID: "", Name: "n-1"}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("empty id err = %v, want ErrInvalidResource", err)
	}
	if _, err := s.Create("t-1", impl.ResourceSpec{ID: "r-1", Name: "  "}); !errors.Is(err, impl.ErrInvalidResource) {
		t.Fatalf("blank name err = %v, want ErrInvalidResource", err)
	}
}

func TestCreateRejectsDuplicateNameAndID(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "r-1", Name: "shared"})

	if _, err := s.Create("t-1", impl.ResourceSpec{ID: "r-2", Name: "shared"}); !errors.Is(err, impl.ErrNameConflict) {
		t.Fatalf("duplicate name err = %v, want ErrNameConflict", err)
	}
	if _, err := s.Create("t-1", impl.ResourceSpec{ID: "r-1", Name: "other"}); !errors.Is(err, impl.ErrDuplicateResource) {
		t.Fatalf("duplicate id err = %v, want ErrDuplicateResource", err)
	}
	create(t, s, "t-2", impl.ResourceSpec{ID: "r-1", Name: "shared"})
}

func TestCreateRequiresActiveParent(t *testing.T) {
	s := newRestorer(16, 100, 10)

	if _, err := s.Create("t-1", impl.ResourceSpec{ID: "c-1", Name: "child", Parent: "ghost"}); !errors.Is(err, impl.ErrParentInactive) {
		t.Fatalf("missing parent err = %v, want ErrParentInactive", err)
	}
	create(t, s, "t-1", impl.ResourceSpec{ID: "p-1", Name: "parent"})
	if _, err := s.Delete("t-1", "p-1", 100); err != nil {
		t.Fatalf("Delete parent: %v", err)
	}
	if _, err := s.Create("t-1", impl.ResourceSpec{ID: "c-2", Name: "child-2", Parent: "p-1"}); !errors.Is(err, impl.ErrParentInactive) {
		t.Fatalf("deleted parent err = %v, want ErrParentInactive", err)
	}
}

func TestDeleteWritesTombstone(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "r-1", Name: "doc"})

	result, err := s.Delete("t-1", "r-1", 100)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(result.Deleted) != 1 || result.Deleted[0] != "r-1" || result.Tombstones != 1 {
		t.Fatalf("result = %+v, want one tombstone for r-1", result)
	}
	status, err := s.Status("t-1", "r-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.State != impl.ResourceDeleted || status.DeletedAt != 100 || status.RetainUntil != 110 {
		t.Fatalf("status = %+v, want deleted at 100 retained until 110", status)
	}
	if status.ReadOnly {
		t.Fatalf("status must not be read only")
	}
	deleted := s.ListDeleted("t-1")
	if len(deleted) != 1 || deleted[0].ID != "r-1" || deleted[0].Name != "doc" {
		t.Fatalf("deleted = %+v, want tombstone r-1 named doc", deleted)
	}
}

func TestDeleteRejectsResourceWithActiveChildren(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "p-1", Name: "parent"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "c-1", Name: "child", Parent: "p-1"})

	if _, err := s.Delete("t-1", "p-1", 100); !errors.Is(err, impl.ErrHasChildren) {
		t.Fatalf("err = %v, want ErrHasChildren", err)
	}
	status, err := s.Status("t-1", "p-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.State != impl.ResourceActive {
		t.Fatalf("state = %q, want active", status.State)
	}
}

func TestDeleteRejectsAlreadyDeleted(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "r-1", Name: "doc"})
	if _, err := s.Delete("t-1", "r-1", 100); err != nil {
		t.Fatalf("first Delete: %v", err)
	}
	if _, err := s.Delete("t-1", "r-1", 101); !errors.Is(err, impl.ErrAlreadyDeleted) {
		t.Fatalf("err = %v, want ErrAlreadyDeleted", err)
	}
}

func TestCascadeDeletesWholeSubtree(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "p-1", Name: "parent"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "c-1", Name: "child-1", Parent: "p-1"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "c-2", Name: "child-2", Parent: "p-1"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "g-1", Name: "grandchild", Parent: "c-1"})

	result, err := s.Cascade("t-1", "p-1", 100)
	if err != nil {
		t.Fatalf("Cascade: %v", err)
	}
	want := []string{"p-1", "c-1", "g-1", "c-2"}
	if len(result.Deleted) != len(want) {
		t.Fatalf("deleted = %v, want %v", result.Deleted, want)
	}
	for i := range want {
		if result.Deleted[i] != want[i] {
			t.Fatalf("deleted = %v, want %v", result.Deleted, want)
		}
	}
	if result.Tombstones != 4 {
		t.Fatalf("tombstones = %d, want 4", result.Tombstones)
	}
	for _, id := range want {
		status, err := s.Status("t-1", id)
		if err != nil {
			t.Fatalf("Status(%q): %v", id, err)
		}
		if status.State != impl.ResourceDeleted {
			t.Fatalf("state of %q = %q, want deleted", id, status.State)
		}
	}
}

func TestLimitsAreAtomic(t *testing.T) {
	cascadeLimited := newRestorer(2, 100, 10)
	create(t, cascadeLimited, "t-1", impl.ResourceSpec{ID: "p-1", Name: "parent"})
	create(t, cascadeLimited, "t-1", impl.ResourceSpec{ID: "c-1", Name: "child-1", Parent: "p-1"})
	create(t, cascadeLimited, "t-1", impl.ResourceSpec{ID: "c-2", Name: "child-2", Parent: "p-1"})

	if _, err := cascadeLimited.Cascade("t-1", "p-1", 100); !errors.Is(err, impl.ErrCascadeLimit) {
		t.Fatalf("err = %v, want ErrCascadeLimit", err)
	}
	if got := len(cascadeLimited.ListDeleted("t-1")); got != 0 {
		t.Fatalf("tombstones = %d, want 0 after rejected cascade", got)
	}
	if status, _ := cascadeLimited.Status("t-1", "p-1"); status.State != impl.ResourceActive {
		t.Fatalf("state = %q, want active", status.State)
	}

	tombstoneLimited := newRestorer(16, 1, 10)
	create(t, tombstoneLimited, "t-1", impl.ResourceSpec{ID: "a", Name: "a"})
	create(t, tombstoneLimited, "t-1", impl.ResourceSpec{ID: "b", Name: "b"})
	if _, err := tombstoneLimited.Delete("t-1", "a", 100); err != nil {
		t.Fatalf("Delete a: %v", err)
	}
	if _, err := tombstoneLimited.Delete("t-1", "b", 100); !errors.Is(err, impl.ErrTombstoneLimit) {
		t.Fatalf("err = %v, want ErrTombstoneLimit", err)
	}
	if status, _ := tombstoneLimited.Status("t-1", "b"); status.State != impl.ResourceActive {
		t.Fatalf("state = %q, want active", status.State)
	}
}

func TestRestoreClearsTombstone(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "r-1", Name: "doc"})
	if _, err := s.Delete("t-1", "r-1", 100); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := s.Restore("t-1", "r-1", 105); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	status, err := s.Status("t-1", "r-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.State != impl.ResourceActive || status.DeletedAt != 0 || status.RetainUntil != 0 {
		t.Fatalf("status = %+v, want active without tombstone fields", status)
	}
	if got := len(s.ListDeleted("t-1")); got != 0 {
		t.Fatalf("tombstones = %d, want 0", got)
	}
	if err := s.Restore("t-1", "r-1", 106); !errors.Is(err, impl.ErrNotDeleted) {
		t.Fatalf("second restore err = %v, want ErrNotDeleted", err)
	}
}

func TestRestoreRequiresActiveAncestors(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "p-1", Name: "parent"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "c-1", Name: "child", Parent: "p-1"})
	if _, err := s.Delete("t-1", "c-1", 100); err != nil {
		t.Fatalf("Delete child: %v", err)
	}
	if _, err := s.Delete("t-1", "p-1", 101); err != nil {
		t.Fatalf("Delete parent: %v", err)
	}

	if err := s.Restore("t-1", "c-1", 102); !errors.Is(err, impl.ErrAncestorInactive) {
		t.Fatalf("err = %v, want ErrAncestorInactive", err)
	}
	if err := s.Restore("t-1", "p-1", 102); err != nil {
		t.Fatalf("Restore parent: %v", err)
	}
	if err := s.Restore("t-1", "c-1", 103); err != nil {
		t.Fatalf("Restore child: %v", err)
	}
	if status, _ := s.Status("t-1", "c-1"); status.State != impl.ResourceActive {
		t.Fatalf("child state = %q, want active", status.State)
	}
}

func TestRestoreRejectsNotDeleted(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "r-1", Name: "doc"})

	if err := s.Restore("t-1", "r-1", 100); !errors.Is(err, impl.ErrNotDeleted) {
		t.Fatalf("err = %v, want ErrNotDeleted", err)
	}
	if err := s.Restore("t-1", "ghost", 100); !errors.Is(err, impl.ErrResourceNotFound) {
		t.Fatalf("unknown err = %v, want ErrResourceNotFound", err)
	}
}

func TestPurgeRespectsRetention(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "r-1", Name: "doc"})
	if _, err := s.Delete("t-1", "r-1", 100); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if purged, err := s.Purge("t-1", 109); err != nil || purged != 0 {
		t.Fatalf("purge before retention = %d, %v; want 0", purged, err)
	}
	if status, _ := s.Status("t-1", "r-1"); status.State != impl.ResourceDeleted {
		t.Fatalf("state = %q, want deleted", status.State)
	}
	if purged, err := s.Purge("t-1", 110); err != nil || purged != 1 {
		t.Fatalf("purge at retention = %d, %v; want 1", purged, err)
	}
	if status, _ := s.Status("t-1", "r-1"); status.State != impl.ResourcePurged {
		t.Fatalf("state = %q, want purged", status.State)
	}
	if got := len(s.ListDeleted("t-1")); got != 0 {
		t.Fatalf("tombstones = %d, want 0", got)
	}
}

func TestListDeletedOrdering(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "a", Name: "a"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "b", Name: "b"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "c", Name: "c"})
	if _, err := s.Delete("t-1", "a", 100); err != nil {
		t.Fatalf("Delete a: %v", err)
	}
	if _, err := s.Delete("t-1", "b", 90); err != nil {
		t.Fatalf("Delete b: %v", err)
	}
	if _, err := s.Delete("t-1", "c", 100); err != nil {
		t.Fatalf("Delete c: %v", err)
	}

	deleted := s.ListDeleted("t-1")
	want := []string{"b", "a", "c"}
	if len(deleted) != len(want) {
		t.Fatalf("deleted = %+v, want %v", deleted, want)
	}
	for i := range want {
		if deleted[i].ID != want[i] {
			t.Fatalf("deleted order = %+v, want %v", deleted, want)
		}
	}
}

func TestSnapshotRestoreKeepsTombstones(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "p-1", Name: "parent"})
	create(t, s, "t-1", impl.ResourceSpec{ID: "c-1", Name: "child", Parent: "p-1"})
	if _, err := s.Cascade("t-1", "p-1", 100); err != nil {
		t.Fatalf("Cascade: %v", err)
	}
	snapshot, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newRestorer(16, 100, 10)
	if err := restored.RestoreState(snapshot); err != nil {
		t.Fatalf("RestoreState: %v", err)
	}
	status, err := restored.Status("t-1", "p-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.State != impl.ResourceDeleted || status.RetainUntil != 110 {
		t.Fatalf("status = %+v, want deleted until 110", status)
	}
	if got := len(restored.ListDeleted("t-1")); got != 2 {
		t.Fatalf("tombstones = %d, want 2", got)
	}
	if err := restored.Restore("t-1", "p-1", 105); err != nil {
		t.Fatalf("Restore parent: %v", err)
	}
	if err := restored.Restore("t-1", "c-1", 105); err != nil {
		t.Fatalf("Restore child: %v", err)
	}
}

func TestRestoreStateRejectsMalformedSnapshot(t *testing.T) {
	s := newRestorer(16, 100, 10)
	create(t, s, "t-1", impl.ResourceSpec{ID: "r-1", Name: "doc"})
	if _, err := s.Delete("t-1", "r-1", 100); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := s.RestoreState([]byte("--broken--")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("err = %v, want ErrBadSnapshot", err)
	}
	status, err := s.Status("t-1", "r-1")
	if err != nil {
		t.Fatalf("state must survive a bad restore: %v", err)
	}
	if status.State != impl.ResourceDeleted {
		t.Fatalf("state = %q, want deleted", status.State)
	}
}
