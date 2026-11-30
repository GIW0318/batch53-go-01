package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-sys2-04"
)

func newFdManifest(t *testing.T, maxEntries, maxInstances int) *impl.ExecFdManifest {
	t.Helper()
	m := impl.NewExecFdManifest(impl.GuardConfig{MaxEntriesPerService: maxEntries, MaxInstancesPerService: maxInstances})
	if m == nil {
		t.Fatalf("NewExecFdManifest returned nil")
	}
	return m
}

func fdHandles() []impl.Handle {
	return []impl.Handle{
		{FD: 0, Kind: impl.KindStdio, Target: "/dev/null"},
		{FD: 7, Kind: impl.KindFile, Target: "/var/lib/svc/data"},
		{FD: 9, Kind: impl.KindListen, Target: "0.0.0.0:8443"},
	}
}

func registerFdService(t *testing.T, m *impl.ExecFdManifest, spec impl.ServiceManifest) int {
	t.Helper()
	version, err := m.RegisterService(spec)
	if err != nil {
		t.Fatalf("RegisterService(%s) failed: %v", spec.Service, err)
	}
	return version
}

func TestRegisterServiceStartsAtVersionOne(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	version := registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	if version != 1 {
		t.Fatalf("registered version = %d, want 1", version)
	}
	spec, ok := m.Manifest("svc-orders")
	if !ok || spec.Version != 1 || len(spec.AllowFDs) != 1 || spec.AllowFDs[0] != 7 {
		t.Fatalf("manifest = %+v ok=%v, want version 1 with fd 7", spec, ok)
	}
	if st := m.Stats(); st.Services != 1 {
		t.Fatalf("stats = %+v, want one service", st)
	}
}

func TestRegisterServiceRejectsInvalidManifest(t *testing.T) {
	m := newFdManifest(t, 8, 4)

	if _, err := m.RegisterService(impl.ServiceManifest{Service: " "}); !errors.Is(err, impl.ErrInvalidManifest) {
		t.Fatalf("blank service error = %v, want ErrInvalidManifest", err)
	}
	if _, err := m.RegisterService(impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{-1}}); !errors.Is(err, impl.ErrInvalidManifest) {
		t.Fatalf("negative fd error = %v, want ErrInvalidManifest", err)
	}
	if st := m.Stats(); st.Services != 0 {
		t.Fatalf("stats after rejected manifests = %+v, want none", st)
	}
}

func TestRegisterServiceRejectsDuplicate(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	if _, err := m.RegisterService(impl.ServiceManifest{Service: "svc-orders"}); !errors.Is(err, impl.ErrServiceExists) {
		t.Fatalf("duplicate service error = %v, want ErrServiceExists", err)
	}
	if st := m.Stats(); st.Services != 1 {
		t.Fatalf("stats = %+v, want one service", st)
	}
}

func TestRegisterServiceEnforcesEntryLimit(t *testing.T) {
	m := newFdManifest(t, 2, 4)

	_, err := m.RegisterService(impl.ServiceManifest{Service: "svc-wide", AllowFDs: []int{7, 8, 9}})
	if !errors.Is(err, impl.ErrManifestCapacity) {
		t.Fatalf("over entry limit error = %v, want ErrManifestCapacity", err)
	}
	if st := m.Stats(); st.Services != 0 {
		t.Fatalf("stats after rejected manifest = %+v, want none", st)
	}
}

func TestComputeInheritedKeepsStdioAndListedFDs(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	kept, err := m.ComputeInherited("svc-orders", fdHandles())
	if err != nil {
		t.Fatalf("ComputeInherited failed: %v", err)
	}
	if len(kept) != 2 || kept[0] != 0 || kept[1] != 7 {
		t.Fatalf("inherited fds = %v, want [0 7] in ascending order", kept)
	}
}

func TestComputeInheritedClosesUnlistedButNeverStdio(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	closed, err := m.CloseUnlisted("svc-orders", fdHandles())
	if err != nil {
		t.Fatalf("CloseUnlisted failed: %v", err)
	}
	if len(closed) != 1 || closed[0] != 9 {
		t.Fatalf("closed fds = %v, want [9] only", closed)
	}
}

func TestComputeInheritedAllowsCategoryKind(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowKinds: []string{impl.KindListen}})

	kept, err := m.ComputeInherited("svc-orders", fdHandles())
	if err != nil {
		t.Fatalf("ComputeInherited failed: %v", err)
	}
	if len(kept) != 2 || kept[0] != 0 || kept[1] != 9 {
		t.Fatalf("inherited fds = %v, want [0 9] for the listen category", kept)
	}
}

func TestSensitiveHandleIsBlockedAndReported(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})
	handles := []impl.Handle{
		{FD: 0, Kind: impl.KindStdio},
		{FD: 5, Kind: impl.KindPipe, Target: "db-credential-pipe", Sensitive: true},
		{FD: 7, Kind: impl.KindFile, Target: "/var/lib/svc/data"},
	}

	if _, err := m.ComputeInherited("svc-orders", handles); !errors.Is(err, impl.ErrSensitiveHandle) {
		t.Fatalf("sensitive compute error = %v, want ErrSensitiveHandle", err)
	}
	plan, err := m.CheckBeforeExec("svc-orders", handles)
	if !errors.Is(err, impl.ErrSensitiveHandle) {
		t.Fatalf("sensitive plan error = %v, want ErrSensitiveHandle", err)
	}
	if len(plan.Blocked) != 1 || plan.Blocked[0] != 5 {
		t.Fatalf("blocked fds = %v, want [5]", plan.Blocked)
	}
	issues := m.Issues()
	if len(issues) != 1 || issues[0].FD != 5 || issues[0].Service != "svc-orders" {
		t.Fatalf("issues = %+v, want one issue for fd 5", issues)
	}
}

func TestVerifyAfterExecAcceptsCleanSurvivors(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})
	if err := m.BeginInstance("svc-orders", "inst-1"); err != nil {
		t.Fatalf("BeginInstance failed: %v", err)
	}

	survivors := []impl.Handle{
		{FD: 0, Kind: impl.KindStdio},
		{FD: 7, Kind: impl.KindFile, Target: "/var/lib/svc/data"},
	}
	result, err := m.VerifyAfterExec("svc-orders", "inst-1", survivors)
	if err != nil {
		t.Fatalf("VerifyAfterExec failed: %v", err)
	}
	if !result.Verified || len(result.Leaked) != 0 || result.Instance != "inst-1" {
		t.Fatalf("verify result = %+v, want verified without leaks", result)
	}
	if st := m.Stats(); st.Verified != 1 || st.Blocked != 0 {
		t.Fatalf("stats = %+v, want one verified instance", st)
	}
	if err := m.EndInstance("svc-orders", "inst-1"); err != nil {
		t.Fatalf("EndInstance failed: %v", err)
	}
}

func TestUpdateManifestRequiresExpectedVersion(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	version, err := m.UpdateManifest(impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7, 8}}, 1)
	if err != nil {
		t.Fatalf("UpdateManifest failed: %v", err)
	}
	if version != 2 {
		t.Fatalf("updated version = %d, want 2", version)
	}
	if _, err := m.UpdateManifest(impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}}, 1); !errors.Is(err, impl.ErrVersionConflict) {
		t.Fatalf("stale expected version error = %v, want ErrVersionConflict", err)
	}
}

func TestVersionConflictKeepsPreviousManifest(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	if _, err := m.UpdateManifest(impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7, 8}}, 9); !errors.Is(err, impl.ErrVersionConflict) {
		t.Fatalf("conflicting update error = %v, want ErrVersionConflict", err)
	}
	spec, ok := m.Manifest("svc-orders")
	if !ok || spec.Version != 1 {
		t.Fatalf("manifest after conflict = %+v ok=%v, want version 1", spec, ok)
	}
	plan, err := m.CheckBeforeExec("svc-orders", []impl.Handle{
		{FD: 0, Kind: impl.KindStdio},
		{FD: 7, Kind: impl.KindFile},
		{FD: 8, Kind: impl.KindFile},
	})
	if err != nil {
		t.Fatalf("CheckBeforeExec failed: %v", err)
	}
	if plan.ManifestVersion != 1 || len(plan.Kept) != 2 || plan.Kept[0] != 0 || plan.Kept[1] != 7 {
		t.Fatalf("plan after conflict = %+v, want version 1 keeping [0 7]", plan)
	}
}

func TestInstanceLimitRejectsExtraStarts(t *testing.T) {
	m := newFdManifest(t, 8, 2)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	if err := m.BeginInstance("svc-orders", "inst-1"); err != nil {
		t.Fatalf("BeginInstance inst-1 failed: %v", err)
	}
	if err := m.BeginInstance("svc-orders", "inst-2"); err != nil {
		t.Fatalf("BeginInstance inst-2 failed: %v", err)
	}
	if err := m.BeginInstance("svc-orders", "inst-3"); !errors.Is(err, impl.ErrInstanceLimit) {
		t.Fatalf("third instance error = %v, want ErrInstanceLimit", err)
	}
	if err := m.EndInstance("svc-orders", "inst-1"); err != nil {
		t.Fatalf("EndInstance failed: %v", err)
	}
	if err := m.BeginInstance("svc-orders", "inst-3"); err != nil {
		t.Fatalf("BeginInstance after release failed: %v", err)
	}
}

func TestSnapshotRestorePreservesManifestVersion(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})
	if _, err := m.UpdateManifest(impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7, 8}}, 1); err != nil {
		t.Fatalf("UpdateManifest failed: %v", err)
	}

	data, err := m.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewExecFdManifest(impl.GuardConfig{MaxEntriesPerService: 8, MaxInstancesPerService: 4})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	spec, ok := restored.Manifest("svc-orders")
	if !ok || spec.Version != 2 || len(spec.AllowFDs) != 2 {
		t.Fatalf("restored manifest = %+v ok=%v, want version 2 with two fds", spec, ok)
	}
	plan, err := restored.CheckBeforeExec("svc-orders", []impl.Handle{
		{FD: 0, Kind: impl.KindStdio},
		{FD: 7, Kind: impl.KindFile},
		{FD: 8, Kind: impl.KindFile},
	})
	if err != nil {
		t.Fatalf("restored CheckBeforeExec failed: %v", err)
	}
	if plan.ManifestVersion != 2 || len(plan.Kept) != 3 || plan.Kept[2] != 8 {
		t.Fatalf("restored plan = %+v, want version 2 keeping [0 7 8]", plan)
	}
	if st := restored.Stats(); st.Services != 1 {
		t.Fatalf("restored stats = %+v, want one service", st)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	err := m.Restore([]byte("not a snapshot at all"))
	if !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	spec, ok := m.Manifest("svc-orders")
	if !ok || spec.Version != 1 {
		t.Fatalf("manifest after failed restore = %+v ok=%v, want version 1", spec, ok)
	}
}

func TestConcurrentCheckSeesWholeManifest(t *testing.T) {
	m := newFdManifest(t, 8, 4)
	registerFdService(t, m, impl.ServiceManifest{Service: "svc-orders", AllowFDs: []int{7}})

	handles := []impl.Handle{
		{FD: 0, Kind: impl.KindStdio},
		{FD: 7, Kind: impl.KindFile},
		{FD: 8, Kind: impl.KindFile},
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			spec, ok := m.Manifest("svc-orders")
			if !ok {
				t.Errorf("manifest disappeared during update loop")
				return
			}
			next := []int{7}
			if spec.Version%2 == 1 {
				next = []int{7, 8}
			}
			if _, err := m.UpdateManifest(impl.ServiceManifest{Service: "svc-orders", AllowFDs: next}, spec.Version); err != nil {
				t.Errorf("update at version %d failed: %v", spec.Version, err)
				return
			}
		}
	}()

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				plan, err := m.CheckBeforeExec("svc-orders", handles)
				if err != nil {
					t.Errorf("CheckBeforeExec failed: %v", err)
					return
				}
				if plan.ManifestVersion%2 == 1 {
					if len(plan.Kept) != 2 || plan.Kept[0] != 0 || plan.Kept[1] != 7 {
						t.Errorf("odd version %d kept = %v, want [0 7]", plan.ManifestVersion, plan.Kept)
						return
					}
					if len(plan.Closed) != 1 || plan.Closed[0] != 8 {
						t.Errorf("odd version %d closed = %v, want [8]", plan.ManifestVersion, plan.Closed)
						return
					}
					continue
				}
				if len(plan.Kept) != 3 || plan.Kept[0] != 0 || plan.Kept[1] != 7 || plan.Kept[2] != 8 {
					t.Errorf("even version %d kept = %v, want [0 7 8]", plan.ManifestVersion, plan.Kept)
					return
				}
			}
		}()
	}
	wg.Wait()

	spec, ok := m.Manifest("svc-orders")
	if !ok || spec.Version != 201 {
		t.Fatalf("final manifest = %+v ok=%v, want version 201", spec, ok)
	}
}
