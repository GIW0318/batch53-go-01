package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-sys2-01"
)

func newMicroGuard(t *testing.T) *impl.MicrocodeUpdateGuard {
	t.Helper()
	g := impl.NewMicrocodeUpdateGuard(impl.GuardConfig{MaxGenerationsPerPackage: 4, MaxStagedArtifacts: 16})
	if g == nil {
		t.Fatalf("NewMicrocodeUpdateGuard returned nil")
	}
	return g
}

func addCore(t *testing.T, g *impl.MicrocodeUpdateGuard, pkg, core, stepping int) impl.CoreRef {
	t.Helper()
	ref := impl.CoreRef{PackageID: pkg, CoreID: core}
	if err := g.RegisterCore(ref, stepping); err != nil {
		t.Fatalf("RegisterCore(%+v, %d) failed: %v", ref, stepping, err)
	}
	return ref
}

func addArtifact(t *testing.T, g *impl.MicrocodeUpdateGuard, id string, pkg, stepping int, rev uint32) impl.Artifact {
	t.Helper()
	a, err := g.RegisterArtifact(impl.Artifact{ID: id, PackageID: pkg, Family: 6, Stepping: stepping, Revision: rev, Trusted: true})
	if err != nil {
		t.Fatalf("RegisterArtifact(%s) failed: %v", id, err)
	}
	return a
}

func TestRegisterArtifactRejectsUntrustedSource(t *testing.T) {
	g := newMicroGuard(t)
	addCore(t, g, 1, 0, 6)

	_, err := g.RegisterArtifact(impl.Artifact{ID: "mc-untrusted", PackageID: 1, Family: 6, Stepping: 6, Revision: 0x30, Trusted: false})
	if !errors.Is(err, impl.ErrUntrustedSource) {
		t.Fatalf("untrusted artifact error = %v, want ErrUntrustedSource", err)
	}
	arts, err := g.StagedArtifacts(1)
	if err != nil {
		t.Fatalf("StagedArtifacts failed: %v", err)
	}
	if len(arts) != 0 {
		t.Fatalf("staged artifacts = %+v, want none", arts)
	}
}

func TestRegisterArtifactRejectsInvalidFields(t *testing.T) {
	g := newMicroGuard(t)
	addCore(t, g, 1, 0, 6)

	_, err := g.RegisterArtifact(impl.Artifact{ID: " ", PackageID: 1, Family: 6, Stepping: 6, Revision: 0x30, Trusted: true})
	if !errors.Is(err, impl.ErrInvalidArtifact) {
		t.Fatalf("blank artifact id error = %v, want ErrInvalidArtifact", err)
	}
	_, err = g.RegisterArtifact(impl.Artifact{ID: "mc-orphan", PackageID: 9, Family: 6, Stepping: 6, Revision: 0x30, Trusted: true})
	if !errors.Is(err, impl.ErrUnknownPackage) {
		t.Fatalf("unknown package error = %v, want ErrUnknownPackage", err)
	}
}

func TestRegisterArtifactRejectsNotNewerRevision(t *testing.T) {
	g := newMicroGuard(t)
	addCore(t, g, 1, 0, 6)
	addArtifact(t, g, "mc-gen1", 1, 6, 0x30)

	_, err := g.RegisterArtifact(impl.Artifact{ID: "mc-same-rev", PackageID: 1, Family: 6, Stepping: 6, Revision: 0x30, Trusted: true})
	if !errors.Is(err, impl.ErrRevisionNotNewer) {
		t.Fatalf("equal revision error = %v, want ErrRevisionNotNewer", err)
	}
	_, err = g.RegisterArtifact(impl.Artifact{ID: "mc-older-rev", PackageID: 1, Family: 6, Stepping: 6, Revision: 0x20, Trusted: true})
	if !errors.Is(err, impl.ErrRevisionNotNewer) {
		t.Fatalf("older revision error = %v, want ErrRevisionNotNewer", err)
	}
	gen, err := g.CurrentGeneration(1)
	if err != nil {
		t.Fatalf("CurrentGeneration failed: %v", err)
	}
	if gen != 1 {
		t.Fatalf("current generation = %d, want 1", gen)
	}
}

func TestConcurrentApplyAcrossCoresKeepsOneGeneration(t *testing.T) {
	g := newMicroGuard(t)
	cores := make([]impl.CoreRef, 0, 8)
	for i := 0; i < 8; i++ {
		cores = append(cores, addCore(t, g, 1, i, 6))
	}
	art := addArtifact(t, g, "mc-gen1", 1, 6, 0x30)

	var wg sync.WaitGroup
	errs := make([]error, len(cores))
	for i, core := range cores {
		wg.Add(1)
		go func(idx int, ref impl.CoreRef) {
			defer wg.Done()
			errs[idx] = g.ApplyCore(ref, art.ID)
		}(i, core)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent ApplyCore core %d failed: %v", i, err)
		}
	}
	recs, err := g.CoresReport(1)
	if err != nil {
		t.Fatalf("CoresReport failed: %v", err)
	}
	if len(recs) != 8 {
		t.Fatalf("core records = %d, want 8", len(recs))
	}
	for _, rec := range recs {
		if rec.State != impl.CoreLoaded || rec.Generation != 1 {
			t.Fatalf("core record = %+v, want loaded generation 1", rec)
		}
	}
	if st := g.Stats(); st.Loaded != 8 || st.Cores != 8 {
		t.Fatalf("stats = %+v, want 8 loaded cores", st)
	}
}

func TestPlanForPackageCoversAllCoresOfStepping(t *testing.T) {
	g := newMicroGuard(t)
	for i := 0; i < 3; i++ {
		addCore(t, g, 1, i, 6)
	}
	addArtifact(t, g, "mc-gen1", 1, 6, 0x30)
	gen2 := addArtifact(t, g, "mc-gen2", 1, 6, 0x40)

	plan, err := g.PlanForPackage(1, gen2.ID)
	if err != nil {
		t.Fatalf("PlanForPackage failed: %v", err)
	}
	if plan.Generation != 2 || plan.Revision != 0x40 || plan.ArtifactID != gen2.ID {
		t.Fatalf("plan header = %+v, want generation 2 revision 0x40", plan)
	}
	if len(plan.Targets) != 3 {
		t.Fatalf("plan targets = %v, want 3 cores", plan.Targets)
	}
	if len(plan.Skipped) != 0 {
		t.Fatalf("plan skipped = %v, want none", plan.Skipped)
	}
	for i, target := range plan.Targets {
		want := impl.CoreRef{PackageID: 1, CoreID: i}
		if target != want {
			t.Fatalf("target %d = %+v, want %+v", i, target, want)
		}
	}
}

func TestPlanRejectsUnknownArtifact(t *testing.T) {
	g := newMicroGuard(t)
	addCore(t, g, 1, 0, 6)

	_, err := g.PlanForPackage(1, "mc-missing")
	if !errors.Is(err, impl.ErrArtifactNotFound) {
		t.Fatalf("missing artifact error = %v, want ErrArtifactNotFound", err)
	}
}

func TestApplyCoreLoadsRevisionAndState(t *testing.T) {
	g := newMicroGuard(t)
	core := addCore(t, g, 1, 0, 6)
	art := addArtifact(t, g, "mc-gen1", 1, 6, 0x40)

	if err := g.ApplyCore(core, art.ID); err != nil {
		t.Fatalf("ApplyCore failed: %v", err)
	}
	recs, err := g.CoresReport(1)
	if err != nil {
		t.Fatalf("CoresReport failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("core records = %d, want 1", len(recs))
	}
	rec := recs[0]
	if rec.State != impl.CoreLoaded || rec.Revision != 0x40 || rec.Generation != 1 {
		t.Fatalf("core record = %+v, want loaded revision 0x40 generation 1", rec)
	}
	if rec.Core != core || rec.Stepping != 6 {
		t.Fatalf("core identity = %+v, want %+v stepping 6", rec, core)
	}
}

func TestApplyCoreRejectsStaleGeneration(t *testing.T) {
	g := newMicroGuard(t)
	core := addCore(t, g, 1, 0, 6)
	gen1 := addArtifact(t, g, "mc-gen1", 1, 6, 0x30)
	gen2 := addArtifact(t, g, "mc-gen2", 1, 6, 0x40)

	if err := g.ApplyCore(core, gen2.ID); err != nil {
		t.Fatalf("ApplyCore gen2 failed: %v", err)
	}
	err := g.ApplyCore(core, gen1.ID)
	if !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale apply error = %v, want ErrStaleGeneration", err)
	}
	recs, err := g.CoresReport(1)
	if err != nil {
		t.Fatalf("CoresReport failed: %v", err)
	}
	if recs[0].Revision != 0x40 || recs[0].Generation != 2 {
		t.Fatalf("core after stale apply = %+v, want revision 0x40 generation 2", recs[0])
	}
}

func TestVerifyCoreRequiresLoad(t *testing.T) {
	g := newMicroGuard(t)
	core := addCore(t, g, 1, 0, 6)
	addArtifact(t, g, "mc-gen1", 1, 6, 0x30)

	_, err := g.VerifyCore(core)
	if !errors.Is(err, impl.ErrCoreNotLoaded) {
		t.Fatalf("verify before load error = %v, want ErrCoreNotLoaded", err)
	}
}

func TestVerifyCoreDetectsReadbackDrift(t *testing.T) {
	g := newMicroGuard(t)
	core := addCore(t, g, 1, 0, 6)
	art := addArtifact(t, g, "mc-gen1", 1, 6, 0x40)

	if err := g.ApplyCore(core, art.ID); err != nil {
		t.Fatalf("ApplyCore failed: %v", err)
	}
	if err := g.SetReadback(core, 0x3f); err != nil {
		t.Fatalf("SetReadback failed: %v", err)
	}
	_, err := g.VerifyCore(core)
	if !errors.Is(err, impl.ErrVerifyMismatch) {
		t.Fatalf("drifted readback error = %v, want ErrVerifyMismatch", err)
	}
	recs, reportErr := g.CoresReport(1)
	if reportErr != nil {
		t.Fatalf("CoresReport failed: %v", reportErr)
	}
	if recs[0].State != impl.CoreFailed {
		t.Fatalf("core state after drift = %q, want %q", recs[0].State, impl.CoreFailed)
	}
	if st := g.Stats(); st.Failed != 1 || st.Verified != 0 {
		t.Fatalf("stats after drift = %+v, want one failed core", st)
	}
}

func TestVerifyCoreConfirmsMatchingReadback(t *testing.T) {
	g := newMicroGuard(t)
	core := addCore(t, g, 1, 0, 6)
	art := addArtifact(t, g, "mc-gen1", 1, 6, 0x40)

	if err := g.ApplyCore(core, art.ID); err != nil {
		t.Fatalf("ApplyCore failed: %v", err)
	}
	if err := g.SetReadback(core, 0x40); err != nil {
		t.Fatalf("SetReadback failed: %v", err)
	}
	rec, err := g.VerifyCore(core)
	if err != nil {
		t.Fatalf("VerifyCore failed: %v", err)
	}
	if rec.State != impl.CoreVerified || rec.Revision != 0x40 {
		t.Fatalf("verified record = %+v, want verified revision 0x40", rec)
	}
	if st := g.Stats(); st.Verified != 1 || st.Failed != 0 || st.Pending != 0 {
		t.Fatalf("stats = %+v, want one verified core and no pending", st)
	}
}

func TestFailedCoreStaysPendingUntilRetry(t *testing.T) {
	g := newMicroGuard(t)
	good := addCore(t, g, 1, 0, 6)
	bad := addCore(t, g, 1, 1, 6)
	art := addArtifact(t, g, "mc-gen1", 1, 6, 0x40)

	if err := g.ApplyCore(good, art.ID); err != nil {
		t.Fatalf("ApplyCore good failed: %v", err)
	}
	if err := g.ApplyCore(bad, art.ID); err != nil {
		t.Fatalf("ApplyCore bad failed: %v", err)
	}
	if err := g.SetReadback(bad, 0x3e); err != nil {
		t.Fatalf("SetReadback bad failed: %v", err)
	}
	if _, err := g.VerifyCore(good); err != nil {
		t.Fatalf("VerifyCore good failed: %v", err)
	}
	if _, err := g.VerifyCore(bad); !errors.Is(err, impl.ErrVerifyMismatch) {
		t.Fatalf("VerifyCore bad error = %v, want ErrVerifyMismatch", err)
	}

	pending, err := g.PendingCores(1)
	if err != nil {
		t.Fatalf("PendingCores failed: %v", err)
	}
	if len(pending) != 1 || pending[0] != bad {
		t.Fatalf("pending cores = %v, want [%+v]", pending, bad)
	}
	if err := g.SetReadback(bad, 0x40); err != nil {
		t.Fatalf("SetReadback retry failed: %v", err)
	}
	if _, err := g.VerifyCore(bad); err != nil {
		t.Fatalf("VerifyCore retry failed: %v", err)
	}
	pending, err = g.PendingCores(1)
	if err != nil {
		t.Fatalf("PendingCores after retry failed: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending cores after retry = %v, want none", pending)
	}
}

func TestRollbackRestoresPreviousGeneration(t *testing.T) {
	g := newMicroGuard(t)
	core := addCore(t, g, 1, 0, 6)
	gen1 := addArtifact(t, g, "mc-gen1", 1, 6, 0x30)
	gen2 := addArtifact(t, g, "mc-gen2", 1, 6, 0x40)

	if err := g.ApplyCore(core, gen1.ID); err != nil {
		t.Fatalf("ApplyCore gen1 failed: %v", err)
	}
	if _, err := g.VerifyCore(core); err != nil {
		t.Fatalf("VerifyCore gen1 failed: %v", err)
	}
	if err := g.ApplyCore(core, gen2.ID); err != nil {
		t.Fatalf("ApplyCore gen2 failed: %v", err)
	}
	if _, err := g.VerifyCore(core); err != nil {
		t.Fatalf("VerifyCore gen2 failed: %v", err)
	}

	if err := g.RollbackPackage(1); err != nil {
		t.Fatalf("RollbackPackage failed: %v", err)
	}
	recs, err := g.CoresReport(1)
	if err != nil {
		t.Fatalf("CoresReport failed: %v", err)
	}
	if recs[0].Revision != 0x30 || recs[0].Generation != 1 || recs[0].State != impl.CoreRolledBack {
		t.Fatalf("core after rollback = %+v, want revision 0x30 generation 1 rolled_back", recs[0])
	}
	gen, err := g.CurrentGeneration(1)
	if err != nil {
		t.Fatalf("CurrentGeneration failed: %v", err)
	}
	if gen != 1 {
		t.Fatalf("current generation = %d, want 1", gen)
	}
}

func TestSnapshotRestorePreservesLedgerAndGenerations(t *testing.T) {
	g := newMicroGuard(t)
	for i := 0; i < 2; i++ {
		addCore(t, g, 1, i, 6)
	}
	addArtifact(t, g, "mc-gen1", 1, 6, 0x30)
	gen2 := addArtifact(t, g, "mc-gen2", 1, 6, 0x40)
	for i := 0; i < 2; i++ {
		core := impl.CoreRef{PackageID: 1, CoreID: i}
		if err := g.ApplyCore(core, gen2.ID); err != nil {
			t.Fatalf("ApplyCore %+v failed: %v", core, err)
		}
		if _, err := g.VerifyCore(core); err != nil {
			t.Fatalf("VerifyCore %+v failed: %v", core, err)
		}
	}

	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatalf("snapshot payload is empty")
	}
	restored := impl.NewMicrocodeUpdateGuard(impl.GuardConfig{MaxGenerationsPerPackage: 4, MaxStagedArtifacts: 16})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	gen, err := restored.CurrentGeneration(1)
	if err != nil {
		t.Fatalf("restored CurrentGeneration failed: %v", err)
	}
	if gen != 2 {
		t.Fatalf("restored generation = %d, want 2", gen)
	}
	recs, err := restored.CoresReport(1)
	if err != nil {
		t.Fatalf("restored CoresReport failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("restored core records = %d, want 2", len(recs))
	}
	for _, rec := range recs {
		if rec.Revision != 0x40 || rec.Generation != 2 || rec.State != impl.CoreVerified {
			t.Fatalf("restored core = %+v, want verified revision 0x40 generation 2", rec)
		}
	}
	if st := restored.Stats(); st.Cores != 2 || st.Verified != 2 || st.Packages != 1 {
		t.Fatalf("restored stats = %+v, want 2 verified cores in one package", st)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	g := newMicroGuard(t)
	core := addCore(t, g, 1, 0, 6)
	art := addArtifact(t, g, "mc-gen1", 1, 6, 0x30)
	if err := g.ApplyCore(core, art.ID); err != nil {
		t.Fatalf("ApplyCore failed: %v", err)
	}

	err := g.Restore([]byte("{\"artifacts\": [broken"))
	if !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	st := g.Stats()
	if st.Cores != 1 || st.Loaded != 1 {
		t.Fatalf("stats after failed restore = %+v, want one loaded core", st)
	}
}
