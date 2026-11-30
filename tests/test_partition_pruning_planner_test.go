package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	impl "gsb/batch53-go-data-analysis2-03"
)

func intValue(n int64) impl.Value {
	return impl.Value{Int: n}
}

func textValue(s string) impl.Value {
	return impl.Value{Text: s}
}

func newPlanner(cfg impl.PlannerConfig) *impl.PartitionPruningPlanner {
	p := impl.NewPartitionPruningPlanner(cfg)
	p.SetNow(time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	return p
}

func registerIntTable(t *testing.T, p *impl.PartitionPruningPlanner, name string, low, high int64) {
	t.Helper()
	err := p.RegisterTable(impl.TableSpec{
		Name:            name,
		PartitionColumn: "ts",
		Columns: []impl.ColumnSpec{
			{Name: "ts", Kind: impl.ColumnInt},
			{Name: "amount", Kind: impl.ColumnInt},
		},
		DomainLow:  intValue(low),
		DomainHigh: intValue(high),
	})
	if err != nil {
		t.Fatalf("RegisterTable(%q) failed: %v", name, err)
	}
}

func addPart(t *testing.T, p *impl.PartitionPruningPlanner, table, id string, low, high int64, empty bool) {
	t.Helper()
	err := p.AddPartition(table, impl.Partition{
		ID:     id,
		Column: "ts",
		Low:    intValue(low),
		High:   intValue(high),
		Empty:  empty,
	})
	if err != nil {
		t.Fatalf("AddPartition(%q) failed: %v", id, err)
	}
}

func installStats(t *testing.T, p *impl.PartitionPruningPlanner, table string, rows int64) {
	t.Helper()
	err := p.RefreshStats(table, impl.Stats{
		Version:     3,
		CollectedAt: time.Date(2026, 11, 20, 11, 55, 0, 0, time.UTC),
		RowCount:    rows,
	})
	if err != nil {
		t.Fatalf("RefreshStats(%q) failed: %v", table, err)
	}
}

func intEq(column string, n int64) impl.Predicate {
	return impl.Predicate{Op: impl.PredEq, Column: column, Value: intValue(n)}
}

func TestRegisterTableValidatesDeclaration(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})

	if err := p.RegisterTable(impl.TableSpec{}); !errors.Is(err, impl.ErrInvalidTable) {
		t.Fatalf("empty table error = %v, want ErrInvalidTable", err)
	}
	if err := p.RegisterTable(impl.TableSpec{Name: "t", PartitionColumn: "ts"}); !errors.Is(err, impl.ErrInvalidTable) {
		t.Fatalf("table without columns error = %v, want ErrInvalidTable", err)
	}
	if err := p.RegisterTable(impl.TableSpec{
		Name:            "t",
		PartitionColumn: "missing",
		Columns:         []impl.ColumnSpec{{Name: "ts", Kind: impl.ColumnInt}},
		DomainLow:       intValue(0),
		DomainHigh:      intValue(10),
	}); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("unknown partition column error = %v, want ErrUnknownColumn", err)
	}
	if err := p.RegisterTable(impl.TableSpec{
		Name:            "t",
		PartitionColumn: "ts",
		Columns:         []impl.ColumnSpec{{Name: "ts", Kind: impl.ColumnInt}},
		DomainLow:       intValue(10),
		DomainHigh:      intValue(10),
	}); !errors.Is(err, impl.ErrInvalidTable) {
		t.Fatalf("empty domain error = %v, want ErrInvalidTable", err)
	}
	if err := p.RegisterTable(impl.TableSpec{
		Name:            "t",
		PartitionColumn: "ts",
		Columns:         []impl.ColumnSpec{{Name: "ts", Kind: impl.ColumnInt}, {Name: "ts", Kind: impl.ColumnInt}},
		DomainLow:       intValue(0),
		DomainHigh:      intValue(10),
	}); !errors.Is(err, impl.ErrInvalidTable) {
		t.Fatalf("duplicate column error = %v, want ErrInvalidTable", err)
	}

	registerIntTable(t, p, "t", 0, 10)
	err := p.RegisterTable(impl.TableSpec{
		Name:            "t",
		PartitionColumn: "ts",
		Columns:         []impl.ColumnSpec{{Name: "ts", Kind: impl.ColumnInt}},
		DomainLow:       intValue(0),
		DomainHigh:      intValue(10),
	})
	if !errors.Is(err, impl.ErrDuplicateTable) {
		t.Fatalf("duplicate table error = %v, want ErrDuplicateTable", err)
	}
}

func TestRegisterTableEnforcesLimit(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{MaxTables: 2})
	registerIntTable(t, p, "t1", 0, 10)
	registerIntTable(t, p, "t2", 0, 10)

	err := p.RegisterTable(impl.TableSpec{
		Name:            "t3",
		PartitionColumn: "ts",
		Columns:         []impl.ColumnSpec{{Name: "ts", Kind: impl.ColumnInt}},
		DomainLow:       intValue(0),
		DomainHigh:      intValue(10),
	})
	if !errors.Is(err, impl.ErrTableLimit) {
		t.Fatalf("table limit error = %v, want ErrTableLimit", err)
	}
}

func TestAddPartitionValidatesRangeAndColumn(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)

	if err := p.AddPartition("missing", impl.Partition{ID: "P0", Column: "ts", Low: intValue(0), High: intValue(100)}); !errors.Is(err, impl.ErrUnknownTable) {
		t.Fatalf("unknown table error = %v, want ErrUnknownTable", err)
	}
	if err := p.AddPartition("orders", impl.Partition{ID: "P0", Column: "other", Low: intValue(0), High: intValue(100)}); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("foreign column error = %v, want ErrUnknownColumn", err)
	}
	if err := p.AddPartition("orders", impl.Partition{ID: "P0", Column: "ts", Low: intValue(100), High: intValue(100)}); !errors.Is(err, impl.ErrInvalidPartition) {
		t.Fatalf("empty range error = %v, want ErrInvalidPartition", err)
	}
	if err := p.AddPartition("orders", impl.Partition{ID: "  ", Column: "ts", Low: intValue(0), High: intValue(100)}); !errors.Is(err, impl.ErrInvalidPartition) {
		t.Fatalf("blank partition id error = %v, want ErrInvalidPartition", err)
	}

	addPart(t, p, "orders", "P0", 0, 100, false)
}

func TestAddPartitionRejectsDuplicateID(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)

	err := p.AddPartition("orders", impl.Partition{ID: "P0", Column: "ts", Low: intValue(100), High: intValue(200)})
	if !errors.Is(err, impl.ErrDuplicatePartition) {
		t.Fatalf("duplicate partition error = %v, want ErrDuplicatePartition", err)
	}
}

func TestAddPartitionRejectsOutsideDomain(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)

	if err := p.AddPartition("orders", impl.Partition{ID: "PX", Column: "ts", Low: intValue(-10), High: intValue(50)}); !errors.Is(err, impl.ErrPartitionOutOfDomain) {
		t.Fatalf("low out of domain error = %v, want ErrPartitionOutOfDomain", err)
	}
	if err := p.AddPartition("orders", impl.Partition{ID: "PY", Column: "ts", Low: intValue(250), High: intValue(350)}); !errors.Is(err, impl.ErrPartitionOutOfDomain) {
		t.Fatalf("high out of domain error = %v, want ErrPartitionOutOfDomain", err)
	}
}

func TestAddPartitionRejectsOverlap(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)

	err := p.AddPartition("orders", impl.Partition{ID: "PX", Column: "ts", Low: intValue(50), High: intValue(150)})
	if !errors.Is(err, impl.ErrPartitionOverlap) {
		t.Fatalf("overlap error = %v, want ErrPartitionOverlap", err)
	}
	addPart(t, p, "orders", "P1", 100, 200, false)
}

func TestAddPartitionEnforcesLimit(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{MaxPartitionsPerTable: 2})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)
	addPart(t, p, "orders", "P1", 100, 200, false)

	err := p.AddPartition("orders", impl.Partition{ID: "P2", Column: "ts", Low: intValue(200), High: intValue(300)})
	if !errors.Is(err, impl.ErrPartitionLimit) {
		t.Fatalf("partition limit error = %v, want ErrPartitionLimit", err)
	}
}

func TestPruneEqualitySelectsSinglePartition(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)
	addPart(t, p, "orders", "P1", 100, 200, false)
	addPart(t, p, "orders", "P2", 200, 300, false)
	installStats(t, p, "orders", 900)

	plan, err := p.Prune("orders", intEq("ts", 150))
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	if plan.Table != "orders" || len(plan.Scan) != 1 || plan.Scan[0] != "P1" {
		t.Fatalf("equality plan = %+v, want scan [P1]", plan)
	}
	if len(plan.Pruned) != 2 || plan.Pruned[0] != "P0" || plan.Pruned[1] != "P2" {
		t.Fatalf("equality pruned = %v, want [P0 P2]", plan.Pruned)
	}

	err = p.RegisterTable(impl.TableSpec{
		Name:            "labels",
		PartitionColumn: "tag",
		Columns:         []impl.ColumnSpec{{Name: "tag", Kind: impl.ColumnText}},
		DomainLow:       textValue("a"),
		DomainHigh:      textValue("z"),
	})
	if err != nil {
		t.Fatalf("RegisterTable(labels) failed: %v", err)
	}
	if err := p.AddPartition("labels", impl.Partition{ID: "L0", Column: "tag", Low: textValue("a"), High: textValue("m")}); err != nil {
		t.Fatalf("AddPartition(L0) failed: %v", err)
	}
	if err := p.AddPartition("labels", impl.Partition{ID: "L1", Column: "tag", Low: textValue("m"), High: textValue("z")}); err != nil {
		t.Fatalf("AddPartition(L1) failed: %v", err)
	}
	installStats(t, p, "labels", 40)

	textPlan, err := p.Prune("labels", impl.Predicate{Op: impl.PredEq, Column: "tag", Value: textValue("n")})
	if err != nil {
		t.Fatalf("Prune(labels) failed: %v", err)
	}
	if len(textPlan.Scan) != 1 || textPlan.Scan[0] != "L1" {
		t.Fatalf("text plan = %+v, want scan [L1]", textPlan)
	}
}

func TestPruneRangeSelectsIntersectingPartitions(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)
	addPart(t, p, "orders", "P1", 100, 200, false)
	addPart(t, p, "orders", "P2", 200, 300, false)
	installStats(t, p, "orders", 900)

	narrow, err := p.Prune("orders", impl.Predicate{Op: impl.PredRange, Column: "ts", Low: intValue(120), High: intValue(180)})
	if err != nil {
		t.Fatalf("narrow Prune failed: %v", err)
	}
	if len(narrow.Scan) != 1 || narrow.Scan[0] != "P1" {
		t.Fatalf("narrow range plan = %+v, want scan [P1]", narrow)
	}

	wide, err := p.Prune("orders", impl.Predicate{Op: impl.PredRange, Column: "ts", Low: intValue(80), High: intValue(150)})
	if err != nil {
		t.Fatalf("wide Prune failed: %v", err)
	}
	if len(wide.Scan) != 2 || wide.Scan[0] != "P0" || wide.Scan[1] != "P1" {
		t.Fatalf("wide range plan = %+v, want scan [P0 P1]", wide)
	}
}

func TestPruneInListSelectsMultiplePartitions(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)
	addPart(t, p, "orders", "P1", 100, 200, false)
	addPart(t, p, "orders", "P2", 200, 300, false)
	installStats(t, p, "orders", 900)

	plan, err := p.Prune("orders", impl.Predicate{
		Op:     impl.PredIn,
		Column: "ts",
		Values: []impl.Value{intValue(50), intValue(250), intValue(320)},
	})
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	if len(plan.Scan) != 2 || plan.Scan[0] != "P0" || plan.Scan[1] != "P2" {
		t.Fatalf("in list plan = %+v, want scan [P0 P2]", plan)
	}
}

func TestPruneExcludesEmptyPartitions(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 400)
	addPart(t, p, "orders", "P0", 0, 100, false)
	addPart(t, p, "orders", "P1", 100, 200, false)
	addPart(t, p, "orders", "P2", 200, 300, false)
	addPart(t, p, "orders", "P3", 300, 400, true)
	installStats(t, p, "orders", 900)

	plan, err := p.Prune("orders", impl.Predicate{Op: impl.PredRange, Column: "ts", Low: intValue(250), High: intValue(350)})
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	if len(plan.Scan) != 1 || plan.Scan[0] != "P2" {
		t.Fatalf("empty exclusion scan = %v, want [P2]", plan.Scan)
	}
	if len(plan.Pruned) != 3 || plan.Pruned[0] != "P0" || plan.Pruned[1] != "P1" || plan.Pruned[2] != "P3" {
		t.Fatalf("empty exclusion pruned = %v, want [P0 P1 P3]", plan.Pruned)
	}
}

func TestPruneRejectsUnknownTableAndColumn(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 300, false)
	installStats(t, p, "orders", 900)

	if _, err := p.Prune("missing", intEq("ts", 1)); !errors.Is(err, impl.ErrUnknownTable) {
		t.Fatalf("unknown table error = %v, want ErrUnknownTable", err)
	}
	if _, err := p.Prune("orders", intEq("missing", 1)); !errors.Is(err, impl.ErrUnknownColumn) {
		t.Fatalf("unknown column error = %v, want ErrUnknownColumn", err)
	}
}

func TestExplainReportsEveryPartition(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 100, false)
	addPart(t, p, "orders", "P1", 100, 200, false)
	addPart(t, p, "orders", "P2", 200, 300, false)
	installStats(t, p, "orders", 900)

	lines, err := p.Explain("orders", intEq("ts", 150))
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if len(lines) != 3 {
		t.Fatalf("explain line count = %d, want 3", len(lines))
	}
	for i, id := range []string{"P0", "P1", "P2"} {
		if !strings.Contains(lines[i], id) {
			t.Fatalf("explain line %d = %q, want it to mention %s", i, lines[i], id)
		}
	}
}

func TestPruneRejectsInvalidPredicate(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 300, false)
	installStats(t, p, "orders", 900)

	if _, err := p.Prune("orders", impl.Predicate{}); !errors.Is(err, impl.ErrUnknownOp) {
		t.Fatalf("zero operator error = %v, want ErrUnknownOp", err)
	}
	if _, err := p.Prune("orders", impl.Predicate{Op: impl.PredIn, Column: "ts"}); !errors.Is(err, impl.ErrInvalidPredicate) {
		t.Fatalf("empty in list error = %v, want ErrInvalidPredicate", err)
	}
	if _, err := p.Prune("orders", impl.Predicate{Op: impl.PredRange, Column: "ts", Low: intValue(200), High: intValue(100)}); !errors.Is(err, impl.ErrInvalidPredicate) {
		t.Fatalf("reversed range error = %v, want ErrInvalidPredicate", err)
	}
	if _, err := p.Prune("orders", impl.Predicate{Op: impl.PredAnd, Column: "ts", Children: []impl.Predicate{intEq("ts", 1)}}); !errors.Is(err, impl.ErrInvalidPredicate) {
		t.Fatalf("single child conjunction error = %v, want ErrInvalidPredicate", err)
	}
}

func TestSnapshotRestoreKeepsCatalogAndStats(t *testing.T) {
	p := newPlanner(impl.PlannerConfig{})
	registerIntTable(t, p, "orders", 0, 300)
	addPart(t, p, "orders", "P0", 0, 150, false)
	addPart(t, p, "orders", "P1", 150, 300, false)
	installStats(t, p, "orders", 900)

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newPlanner(impl.PlannerConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	plan, err := restored.Prune("orders", intEq("ts", 250))
	if err != nil {
		t.Fatalf("Prune after restore failed: %v", err)
	}
	if len(plan.Scan) != 1 || plan.Scan[0] != "P1" {
		t.Fatalf("restored plan = %+v, want scan [P1]", plan)
	}

	if err := restored.Restore([]byte("broken payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt restore error = %v, want ErrBadSnapshot", err)
	}
}
