package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-infra-sre-02"
)

func newArbiter() *impl.RegionFailoverArbiter {
	return impl.NewRegionFailoverArbiter(impl.FailoverConfig{
		MaxLagMillis:         5000,
		MaxShardsPerRegion:   4,
		MaxSwitchRecords:     32,
		MaxIsolatedPrimaries: 4,
	})
}

func prepareArbiter(t *testing.T) *impl.RegionFailoverArbiter {
	t.Helper()
	a := newArbiter()
	if err := a.RegisterRegion("r-east"); err != nil {
		t.Fatalf("RegisterRegion(r-east) failed: %v", err)
	}
	if err := a.RegisterRegion("r-west"); err != nil {
		t.Fatalf("RegisterRegion(r-west) failed: %v", err)
	}
	if err := a.RegisterShard(impl.ShardSpec{Shard: "shard-a", Primary: "r-east", Standby: "r-west"}); err != nil {
		t.Fatalf("RegisterShard(shard-a) failed: %v", err)
	}
	return a
}

func mustRole(t *testing.T, a *impl.RegionFailoverArbiter, shard string) impl.RoleState {
	t.Helper()
	st, ok := a.Role(shard)
	if !ok {
		t.Fatalf("Role(%s) missing", shard)
	}
	return st
}

func mustRequest(t *testing.T, a *impl.RegionFailoverArbiter, shard, target string) impl.SwitchPlan {
	t.Helper()
	plan, err := a.RequestFailover(shard, target, "primary region degraded", impl.ModePlanned)
	if err != nil {
		t.Fatalf("RequestFailover(%s) failed: %v", shard, err)
	}
	return plan
}

func TestRegisterRegionRejectsBlankAndDuplicate(t *testing.T) {
	a := newArbiter()

	if err := a.RegisterRegion("  "); !errors.Is(err, impl.ErrInvalidRegion) {
		t.Fatalf("blank region error = %v, want ErrInvalidRegion", err)
	}
	if err := a.RegisterRegion("r-east"); err != nil {
		t.Fatalf("RegisterRegion(r-east) failed: %v", err)
	}
	if err := a.RegisterRegion("r-east"); !errors.Is(err, impl.ErrRegionExists) {
		t.Fatalf("duplicate region error = %v, want ErrRegionExists", err)
	}
	if stats := a.Stats(); stats.Regions != 1 {
		t.Fatalf("Regions = %d, want 1", stats.Regions)
	}
}

func TestRegisterShardValidatesEndpointsAndDuplicates(t *testing.T) {
	a := prepareArbiter(t)

	if err := a.RegisterShard(impl.ShardSpec{Shard: " ", Primary: "r-east", Standby: "r-west"}); !errors.Is(err, impl.ErrInvalidShard) {
		t.Fatalf("blank shard error = %v, want ErrInvalidShard", err)
	}
	if err := a.RegisterShard(impl.ShardSpec{Shard: "shard-x", Primary: "r-east", Standby: "r-east"}); !errors.Is(err, impl.ErrInvalidShard) {
		t.Fatalf("same endpoints error = %v, want ErrInvalidShard", err)
	}
	if err := a.RegisterShard(impl.ShardSpec{Shard: "shard-y", Primary: "r-mars", Standby: "r-west"}); !errors.Is(err, impl.ErrInvalidRegion) {
		t.Fatalf("unknown primary error = %v, want ErrInvalidRegion", err)
	}

	st := mustRole(t, a, "shard-a")
	if st.Primary != "r-east" || st.Standby != "r-west" {
		t.Fatalf("role pair = %s/%s, want r-east/r-west", st.Primary, st.Standby)
	}
	if st.Phase != impl.PhaseStable || st.Token != 1 || st.LagMillis != 0 {
		t.Fatalf("initial role = %+v, want stable token=1 lag=0", st)
	}
	if err := a.RegisterShard(impl.ShardSpec{Shard: "shard-a", Primary: "r-east", Standby: "r-west"}); !errors.Is(err, impl.ErrShardExists) {
		t.Fatalf("duplicate shard error = %v, want ErrShardExists", err)
	}
}

func TestRegisterShardEnforcesRegionShardLimit(t *testing.T) {
	a := impl.NewRegionFailoverArbiter(impl.FailoverConfig{MaxLagMillis: 5000, MaxShardsPerRegion: 1, MaxSwitchRecords: 8, MaxIsolatedPrimaries: 2})
	if err := a.RegisterRegion("r1"); err != nil {
		t.Fatalf("RegisterRegion(r1) failed: %v", err)
	}
	if err := a.RegisterRegion("r2"); err != nil {
		t.Fatalf("RegisterRegion(r2) failed: %v", err)
	}
	if err := a.RegisterShard(impl.ShardSpec{Shard: "s1", Primary: "r1", Standby: "r2"}); err != nil {
		t.Fatalf("RegisterShard(s1) failed: %v", err)
	}
	if err := a.RegisterShard(impl.ShardSpec{Shard: "s2", Primary: "r2", Standby: "r1"}); !errors.Is(err, impl.ErrRegionShardLimit) {
		t.Fatalf("second shard in full region error = %v, want ErrRegionShardLimit", err)
	}
	if stats := a.Stats(); stats.Shards != 1 {
		t.Fatalf("Shards = %d, want 1", stats.Shards)
	}
}

func TestReportReplicationUpdatesAndValidatesLag(t *testing.T) {
	a := prepareArbiter(t)

	if err := a.ReportReplication("shard-a", 1200); err != nil {
		t.Fatalf("ReportReplication failed: %v", err)
	}
	if st := mustRole(t, a, "shard-a"); st.LagMillis != 1200 {
		t.Fatalf("LagMillis = %d, want 1200", st.LagMillis)
	}
	if err := a.ReportReplication("shard-a", -5); !errors.Is(err, impl.ErrInvalidLag) {
		t.Fatalf("negative lag error = %v, want ErrInvalidLag", err)
	}
	if st := mustRole(t, a, "shard-a"); st.LagMillis != 1200 {
		t.Fatalf("lag after rejected report = %d, want 1200", st.LagMillis)
	}
	if err := a.ReportReplication("shard-missing", 10); !errors.Is(err, impl.ErrShardNotFound) {
		t.Fatalf("unknown shard error = %v, want ErrShardNotFound", err)
	}
}

func TestAssessPlannedHonorsLagThreshold(t *testing.T) {
	a := prepareArbiter(t)

	if err := a.ReportReplication("shard-a", 5000); err != nil {
		t.Fatalf("ReportReplication failed: %v", err)
	}
	got, err := a.Assess("shard-a", impl.ModePlanned)
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if !got.Switchable {
		t.Fatalf("lag at threshold not switchable: %+v", got)
	}
	if got.LagMillis != 5000 || got.ThresholdMillis != 5000 {
		t.Fatalf("assessment lag/threshold = %d/%d, want 5000/5000", got.LagMillis, got.ThresholdMillis)
	}

	if err := a.ReportReplication("shard-a", 5001); err != nil {
		t.Fatalf("second ReportReplication failed: %v", err)
	}
	got, err = a.Assess("shard-a", impl.ModePlanned)
	if err != nil {
		t.Fatalf("second Assess failed: %v", err)
	}
	if got.Switchable || got.Reason == "" {
		t.Fatalf("lag above threshold reported switchable=%v reason=%q", got.Switchable, got.Reason)
	}
}

func TestAssessForcedAndRejectsInvalidInput(t *testing.T) {
	a := prepareArbiter(t)

	if err := a.ReportReplication("shard-a", 9000); err != nil {
		t.Fatalf("ReportReplication failed: %v", err)
	}
	got, err := a.Assess("shard-a", impl.ModeForced)
	if err != nil {
		t.Fatalf("forced Assess failed: %v", err)
	}
	if !got.Switchable || got.Mode != impl.ModeForced {
		t.Fatalf("forced assessment = %+v, want switchable", got)
	}
	if _, err := a.Assess("shard-a", "panic"); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("invalid mode error = %v, want ErrInvalidMode", err)
	}
	if _, err := a.Assess("shard-missing", impl.ModePlanned); !errors.Is(err, impl.ErrShardNotFound) {
		t.Fatalf("unknown shard error = %v, want ErrShardNotFound", err)
	}
}

func TestRequestFailoverRejectsHighLagForPlanned(t *testing.T) {
	a := prepareArbiter(t)
	if err := a.ReportReplication("shard-a", 6000); err != nil {
		t.Fatalf("ReportReplication failed: %v", err)
	}

	if _, err := a.RequestFailover("shard-a", "r-west", "primary lost", impl.ModePlanned); !errors.Is(err, impl.ErrLagTooHigh) {
		t.Fatalf("high lag request error = %v, want ErrLagTooHigh", err)
	}
	st := mustRole(t, a, "shard-a")
	if st.Phase != impl.PhaseStable || st.Token != 1 {
		t.Fatalf("rejected request changed role: %+v", st)
	}
}

func TestRequestFailoverValidatesReasonAndTarget(t *testing.T) {
	a := prepareArbiter(t)

	if _, err := a.RequestFailover("shard-a", "r-west", "  ", impl.ModePlanned); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reason error = %v, want ErrReasonRequired", err)
	}
	if _, err := a.RequestFailover("shard-a", "r-east", "primary lost", impl.ModePlanned); !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("primary target error = %v, want ErrInvalidTarget", err)
	}
	if _, err := a.RequestFailover("shard-a", "r-west", "primary lost", "panic"); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("invalid mode error = %v, want ErrInvalidMode", err)
	}
	if _, err := a.RequestFailover("shard-missing", "r-west", "primary lost", impl.ModePlanned); !errors.Is(err, impl.ErrShardNotFound) {
		t.Fatalf("unknown shard error = %v, want ErrShardNotFound", err)
	}
}

func TestRequestFailoverStartsSwitching(t *testing.T) {
	a := prepareArbiter(t)
	if err := a.ReportReplication("shard-a", 1000); err != nil {
		t.Fatalf("ReportReplication failed: %v", err)
	}

	plan := mustRequest(t, a, "shard-a", "r-west")
	if plan.Phase != impl.PhaseSwitching || plan.Duplicate {
		t.Fatalf("plan = %+v, want switching without duplicate", plan)
	}
	if plan.Target != "r-west" || plan.Mode != impl.ModePlanned {
		t.Fatalf("plan target/mode = %s/%s, want r-west/planned", plan.Target, plan.Mode)
	}
	st := mustRole(t, a, "shard-a")
	if st.Phase != impl.PhaseSwitching {
		t.Fatalf("phase = %s, want switching", st.Phase)
	}
	if st.Token < 2 || st.Token != plan.Token {
		t.Fatalf("token = %d plan = %d, want monotonic and equal", st.Token, plan.Token)
	}
}

func TestPromoteRequiresSwitchingPhase(t *testing.T) {
	a := prepareArbiter(t)

	if _, err := a.Promote("shard-a"); !errors.Is(err, impl.ErrInvalidPhase) {
		t.Fatalf("promote stable error = %v, want ErrInvalidPhase", err)
	}
	if _, err := a.Promote("shard-missing"); !errors.Is(err, impl.ErrShardNotFound) {
		t.Fatalf("promote unknown error = %v, want ErrShardNotFound", err)
	}
}

func TestPromoteActivatesStandbyAndBumpsToken(t *testing.T) {
	a := prepareArbiter(t)
	plan := mustRequest(t, a, "shard-a", "r-west")

	st, err := a.Promote("shard-a")
	if err != nil {
		t.Fatalf("Promote failed: %v", err)
	}
	if st.Primary != "r-west" || st.Standby != "r-east" {
		t.Fatalf("promoted pair = %s/%s, want r-west/r-east", st.Primary, st.Standby)
	}
	if st.Phase != impl.PhasePromoted {
		t.Fatalf("phase = %s, want promoted", st.Phase)
	}
	if st.Token <= plan.Token {
		t.Fatalf("token = %d, want greater than request token %d", st.Token, plan.Token)
	}
	if st.TrafficTo != "" {
		t.Fatalf("traffic = %q, want empty before traffic switch", st.TrafficTo)
	}
}

func TestIsolateOldPrimaryRequiresPromotedPhase(t *testing.T) {
	a := prepareArbiter(t)
	mustRequest(t, a, "shard-a", "r-west")
	if _, err := a.Promote("shard-a"); err != nil {
		t.Fatalf("Promote failed: %v", err)
	}

	st, err := a.IsolateOldPrimary("shard-a")
	if err != nil {
		t.Fatalf("IsolateOldPrimary failed: %v", err)
	}
	if st.Phase != impl.PhaseIsolated {
		t.Fatalf("phase = %s, want isolated", st.Phase)
	}
	if st.Primary != "r-west" {
		t.Fatalf("primary = %s, want r-west", st.Primary)
	}
	if len(st.Isolated) != 1 || st.Isolated[0] != "r-east" {
		t.Fatalf("isolated = %v, want [r-east]", st.Isolated)
	}

	if err := a.RegisterShard(impl.ShardSpec{Shard: "shard-b", Primary: "r-east", Standby: "r-west"}); err != nil {
		t.Fatalf("RegisterShard(shard-b) failed: %v", err)
	}
	if _, err := a.IsolateOldPrimary("shard-b"); !errors.Is(err, impl.ErrInvalidPhase) {
		t.Fatalf("isolate stable shard error = %v, want ErrInvalidPhase", err)
	}
}

func TestSwitchTrafficRequiresRoleCommit(t *testing.T) {
	a := prepareArbiter(t)
	mustRequest(t, a, "shard-a", "r-west")

	if err := a.SwitchTraffic("shard-a", "r-east"); !errors.Is(err, impl.ErrTrafficBeforeRole) {
		t.Fatalf("traffic before promote error = %v, want ErrTrafficBeforeRole", err)
	}
	if _, err := a.Promote("shard-a"); err != nil {
		t.Fatalf("Promote failed: %v", err)
	}
	if err := a.SwitchTraffic("shard-a", "r-east"); !errors.Is(err, impl.ErrInvalidTarget) {
		t.Fatalf("old primary traffic error = %v, want ErrInvalidTarget", err)
	}
	if err := a.SwitchTraffic("shard-a", "r-west"); err != nil {
		t.Fatalf("SwitchTraffic failed: %v", err)
	}
	if st := mustRole(t, a, "shard-a"); st.TrafficTo != "r-west" {
		t.Fatalf("TrafficTo = %q, want r-west", st.TrafficTo)
	}
}

func TestRollbackRestoresPreviousPrimary(t *testing.T) {
	a := prepareArbiter(t)
	mustRequest(t, a, "shard-a", "r-west")
	if _, err := a.Promote("shard-a"); err != nil {
		t.Fatalf("Promote failed: %v", err)
	}
	if _, err := a.Rollback("shard-a", "  "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank rollback reason error = %v, want ErrReasonRequired", err)
	}
	if st := mustRole(t, a, "shard-a"); st.Phase != impl.PhasePromoted || st.Primary != "r-west" {
		t.Fatalf("rejected rollback changed role: %+v", st)
	}
	if _, err := a.IsolateOldPrimary("shard-a"); err != nil {
		t.Fatalf("IsolateOldPrimary failed: %v", err)
	}

	st, err := a.Rollback("shard-a", "new primary unstable")
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if st.Primary != "r-east" || st.Standby != "r-west" {
		t.Fatalf("rolled back pair = %s/%s, want r-east/r-west", st.Primary, st.Standby)
	}
	if st.Phase != impl.PhaseStable || st.TrafficTo != "" {
		t.Fatalf("rolled back state = %+v, want stable without traffic", st)
	}
}

func TestSnapshotRestoreKeepsTokenAndIsolation(t *testing.T) {
	a := prepareArbiter(t)
	mustRequest(t, a, "shard-a", "r-west")
	if _, err := a.Promote("shard-a"); err != nil {
		t.Fatalf("Promote failed: %v", err)
	}
	if _, err := a.IsolateOldPrimary("shard-a"); err != nil {
		t.Fatalf("IsolateOldPrimary failed: %v", err)
	}
	before := mustRole(t, a, "shard-a")

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newArbiter()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after := mustRole(t, restored, "shard-a")
	if after.Phase != impl.PhaseIsolated || after.Primary != "r-west" {
		t.Fatalf("restored role = %+v, want isolated with primary r-west", after)
	}
	if after.Token < before.Token {
		t.Fatalf("restored token = %d, want no regression below %d", after.Token, before.Token)
	}
	if len(after.Isolated) != 1 || after.Isolated[0] != "r-east" {
		t.Fatalf("restored isolated = %v, want [r-east]", after.Isolated)
	}
	if stats := restored.Stats(); stats.Shards != 1 {
		t.Fatalf("restored shards = %d, want 1", stats.Shards)
	}
}
