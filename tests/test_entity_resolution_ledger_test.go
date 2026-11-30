package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-data-analysis2-05"
)

func newResolutionLedger(cfg impl.LedgerConfig) *impl.EntityResolutionLedger {
	return impl.NewEntityResolutionLedger(cfg)
}

func addRecord(t *testing.T, l *impl.EntityResolutionLedger, id, source, block string, fields map[string]string) {
	t.Helper()
	err := l.AddRecord(impl.Record{ID: id, Source: source, BlockKey: block, Fields: fields})
	if err != nil {
		t.Fatalf("AddRecord(%q) failed: %v", id, err)
	}
}

func blockCandidates(t *testing.T, l *impl.EntityResolutionLedger, block string) []impl.Pair {
	t.Helper()
	pairs, err := l.Candidates(block)
	if err != nil {
		t.Fatalf("Candidates(%q) failed: %v", block, err)
	}
	return pairs
}

func findEntity(t *testing.T, l *impl.EntityResolutionLedger, id string) impl.Entity {
	t.Helper()
	for _, entity := range l.Entities() {
		if entity.ID == id {
			return entity
		}
	}
	t.Fatalf("entity %q not found", id)
	return impl.Entity{}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestAddRecordValidatesDeclaration(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})

	if err := l.AddRecord(impl.Record{ID: "  ", Source: "crm", BlockKey: "a"}); !errors.Is(err, impl.ErrInvalidRecord) {
		t.Fatalf("blank record error = %v, want ErrInvalidRecord", err)
	}
	if err := l.AddRecord(impl.Record{ID: "r1", Source: "", BlockKey: "a"}); !errors.Is(err, impl.ErrInvalidRecord) {
		t.Fatalf("blank source error = %v, want ErrInvalidRecord", err)
	}
	if err := l.AddRecord(impl.Record{ID: "r1", Source: "crm", BlockKey: " "}); !errors.Is(err, impl.ErrInvalidRecord) {
		t.Fatalf("blank block error = %v, want ErrInvalidRecord", err)
	}

	addRecord(t, l, "r1", "crm", "a", map[string]string{"name": "alice"})
	if _, ok := l.Record("r1"); !ok {
		t.Fatal("record r1 missing after add")
	}
}

func TestAddRecordRejectsDuplicateID(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	addRecord(t, l, "r1", "crm", "a", map[string]string{"name": "alice"})

	err := l.AddRecord(impl.Record{ID: "r1", Source: "erp", BlockKey: "a", Fields: map[string]string{"name": "alice"}})
	if !errors.Is(err, impl.ErrDuplicateRecord) {
		t.Fatalf("duplicate record error = %v, want ErrDuplicateRecord", err)
	}
	if got := len(l.Entities()); got != 1 {
		t.Fatalf("entity count after duplicate = %d, want 1", got)
	}
}

func TestAddRecordEnforcesRecordLimit(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{MaxRecords: 2})
	addRecord(t, l, "r1", "crm", "a", nil)
	addRecord(t, l, "r2", "crm", "b", nil)

	err := l.AddRecord(impl.Record{ID: "r3", Source: "crm", BlockKey: "c"})
	if !errors.Is(err, impl.ErrRecordLimit) {
		t.Fatalf("record limit error = %v, want ErrRecordLimit", err)
	}
	if _, ok := l.Record("r3"); ok {
		t.Fatal("record r3 stored although the limit was hit")
	}
}

func TestCandidatesStayInsideBlock(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	addRecord(t, l, "r1", "crm", "block-a", map[string]string{"name": "alice"})
	addRecord(t, l, "r2", "erp", "block-a", map[string]string{"name": "alice"})
	addRecord(t, l, "r3", "crm", "block-b", map[string]string{"name": "bob"})

	pairs := blockCandidates(t, l, "block-a")
	if len(pairs) != 1 {
		t.Fatalf("block-a pair count = %d, want 1", len(pairs))
	}
	if pairs[0].Left != "r1" || pairs[0].Right != "r2" || pairs[0].Block != "block-a" {
		t.Fatalf("block-a pair = %+v, want r1/r2 in block-a", pairs[0])
	}
	if pairs[0].Status != impl.PairPending {
		t.Fatalf("pair status = %q, want pending", pairs[0].Status)
	}

	if other := blockCandidates(t, l, "block-b"); len(other) != 0 {
		t.Fatalf("block-b pair count = %d, want 0", len(other))
	}
	if _, err := l.Candidates("block-z"); !errors.Is(err, impl.ErrUnknownBlock) {
		t.Fatalf("unknown block error = %v, want ErrUnknownBlock", err)
	}
}

func TestCandidatesScoreIdenticalRecords(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	fields := map[string]string{"name": "alice", "phone": "12345"}
	addRecord(t, l, "r1", "crm", "block-a", fields)
	addRecord(t, l, "r2", "erp", "block-a", map[string]string{"name": "alice", "phone": "12345"})

	pairs := blockCandidates(t, l, "block-a")
	if len(pairs) != 1 {
		t.Fatalf("pair count = %d, want 1", len(pairs))
	}
	if pairs[0].Score != 1.0 {
		t.Fatalf("pair score = %v, want 1.0", pairs[0].Score)
	}
}

func TestMatchAcceptMergesEntities(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	fields := map[string]string{"name": "alice", "phone": "12345"}
	addRecord(t, l, "r1", "crm", "block-a", fields)
	addRecord(t, l, "r2", "erp", "block-a", map[string]string{"name": "alice", "phone": "12345"})

	pairs := blockCandidates(t, l, "block-a")
	if err := l.Match(pairs[0].ID, true); err != nil {
		t.Fatalf("Match failed: %v", err)
	}
	pair, ok := l.Pair(pairs[0].ID)
	if !ok || pair.Status != impl.PairAccepted {
		t.Fatalf("pair after accept = %+v ok=%v, want accepted", pair, ok)
	}

	leftEntity, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) failed: %v", err)
	}
	rightEntity, err := l.EntityOf("r2")
	if err != nil {
		t.Fatalf("EntityOf(r2) failed: %v", err)
	}
	if leftEntity != rightEntity {
		t.Fatalf("entities after accept = %q/%q, want the same", leftEntity, rightEntity)
	}
	entity := findEntity(t, l, leftEntity)
	if len(entity.Records) != 2 || !contains(entity.Records, "r1") || !contains(entity.Records, "r2") {
		t.Fatalf("merged entity records = %v, want r1 and r2", entity.Records)
	}
	if !contains(entity.Sources, "crm") || !contains(entity.Sources, "erp") {
		t.Fatalf("merged entity sources = %v, want crm and erp", entity.Sources)
	}
}

func TestMatchRejectKeepsEntitiesApart(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	fields := map[string]string{"name": "alice"}
	addRecord(t, l, "r1", "crm", "block-a", fields)
	addRecord(t, l, "r2", "erp", "block-a", map[string]string{"name": "alice"})

	pairs := blockCandidates(t, l, "block-a")
	if err := l.Match(pairs[0].ID, false); err != nil {
		t.Fatalf("Match reject failed: %v", err)
	}
	pair, ok := l.Pair(pairs[0].ID)
	if !ok || pair.Status != impl.PairRejected {
		t.Fatalf("pair after reject = %+v ok=%v, want rejected", pair, ok)
	}
	leftEntity, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) failed: %v", err)
	}
	rightEntity, err := l.EntityOf("r2")
	if err != nil {
		t.Fatalf("EntityOf(r2) failed: %v", err)
	}
	if leftEntity == rightEntity {
		t.Fatalf("rejected records share entity %q", leftEntity)
	}
	if got := len(l.Entities()); got != 2 {
		t.Fatalf("entity count = %d, want 2", got)
	}
}

func TestMatchRejectsUnknownPair(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	if err := l.Match("pair-missing", true); !errors.Is(err, impl.ErrUnknownPair) {
		t.Fatalf("unknown pair error = %v, want ErrUnknownPair", err)
	}
}

func TestMergeManualKeepsRecordsAndSources(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	addRecord(t, l, "r1", "crm", "block-a", map[string]string{"name": "alice"})
	addRecord(t, l, "r2", "erp", "block-b", map[string]string{"name": "alice"})

	first, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) failed: %v", err)
	}
	second, err := l.EntityOf("r2")
	if err != nil {
		t.Fatalf("EntityOf(r2) failed: %v", err)
	}

	merged, err := l.Merge(first, second)
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if len(merged.Records) != 2 || !contains(merged.Records, "r1") || !contains(merged.Records, "r2") {
		t.Fatalf("merged records = %v, want r1 and r2", merged.Records)
	}
	if len(merged.Sources) != 2 || merged.Sources[0] != "crm" || merged.Sources[1] != "erp" {
		t.Fatalf("merged sources = %v, want [crm erp]", merged.Sources)
	}
	leftEntity, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) after merge failed: %v", err)
	}
	if leftEntity != merged.ID {
		t.Fatalf("EntityOf(r1) = %q, want merged id %q", leftEntity, merged.ID)
	}
}

func TestMergeRejectsSameEntity(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	addRecord(t, l, "r1", "crm", "block-a", nil)
	entity, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) failed: %v", err)
	}
	if _, err := l.Merge(entity, entity); !errors.Is(err, impl.ErrSameEntity) {
		t.Fatalf("same entity merge error = %v, want ErrSameEntity", err)
	}
}

func TestSplitRestoresRecordsAsSingletons(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	fields := map[string]string{"name": "alice"}
	addRecord(t, l, "r1", "crm", "block-a", fields)
	addRecord(t, l, "r2", "erp", "block-a", map[string]string{"name": "alice"})
	addRecord(t, l, "r3", "mdm", "block-a", map[string]string{"name": "alice"})

	pairs := blockCandidates(t, l, "block-a")
	var target string
	for _, pair := range pairs {
		if pair.Left == "r1" && pair.Right == "r2" {
			target = pair.ID
		}
	}
	if target == "" {
		t.Fatal("pair r1/r2 not produced")
	}
	if err := l.Match(target, true); err != nil {
		t.Fatalf("Match failed: %v", err)
	}

	mergedID, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) failed: %v", err)
	}
	if other, err := l.EntityOf("r2"); err != nil || other != mergedID {
		t.Fatalf("EntityOf(r2) = %q err=%v, want %q", other, err, mergedID)
	}
	if err := l.Split(mergedID, []string{"r1"}); err != nil {
		t.Fatalf("Split failed: %v", err)
	}

	singleID, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) after split failed: %v", err)
	}
	if singleID == mergedID {
		t.Fatalf("record r1 still in entity %q after split", mergedID)
	}
	remainingID, err := l.EntityOf("r2")
	if err != nil {
		t.Fatalf("EntityOf(r2) after split failed: %v", err)
	}
	if remainingID != mergedID {
		t.Fatalf("record r2 moved to %q, want %q", remainingID, mergedID)
	}
	singleton := findEntity(t, l, singleID)
	if len(singleton.Records) != 1 || singleton.Records[0] != "r1" {
		t.Fatalf("singleton entity = %+v, want only r1", singleton)
	}
	if got := len(l.Entities()); got != 3 {
		t.Fatalf("entity count after split = %d, want 3", got)
	}
}

func TestSplitRejectsForeignRecord(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	addRecord(t, l, "r1", "crm", "block-a", nil)
	addRecord(t, l, "r2", "erp", "block-b", nil)

	entity, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) failed: %v", err)
	}
	if err := l.Split(entity, []string{"r2"}); !errors.Is(err, impl.ErrRecordNotInEntity) {
		t.Fatalf("foreign split error = %v, want ErrRecordNotInEntity", err)
	}
}

func TestSplitRejectsEmptyList(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	addRecord(t, l, "r1", "crm", "block-a", nil)
	entity, err := l.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) failed: %v", err)
	}
	if err := l.Split(entity, nil); !errors.Is(err, impl.ErrEmptySplit) {
		t.Fatalf("empty split error = %v, want ErrEmptySplit", err)
	}
}

func TestEntityOfRejectsUnknownRecord(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{})
	if _, err := l.EntityOf("record-missing"); !errors.Is(err, impl.ErrUnknownRecord) {
		t.Fatalf("unknown record error = %v, want ErrUnknownRecord", err)
	}
}

func TestSnapshotRestoreKeepsEntitiesAndPairs(t *testing.T) {
	l := newResolutionLedger(impl.LedgerConfig{MaxRecords: 10, MaxPairs: 20, MaxEntities: 10})
	fields := map[string]string{"name": "alice", "phone": "12345"}
	addRecord(t, l, "r1", "crm", "block-a", fields)
	addRecord(t, l, "r2", "erp", "block-a", map[string]string{"name": "alice", "phone": "12345"})
	addRecord(t, l, "r3", "mdm", "block-b", map[string]string{"name": "bob"})

	pairs := blockCandidates(t, l, "block-a")
	if err := l.Match(pairs[0].ID, true); err != nil {
		t.Fatalf("Match failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}

	restored := newResolutionLedger(impl.LedgerConfig{MaxRecords: 10, MaxPairs: 20, MaxEntities: 10})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	first, err := restored.EntityOf("r1")
	if err != nil {
		t.Fatalf("EntityOf(r1) after restore failed: %v", err)
	}
	second, err := restored.EntityOf("r2")
	if err != nil {
		t.Fatalf("EntityOf(r2) after restore failed: %v", err)
	}
	if first != second {
		t.Fatalf("restored entities = %q/%q, want the same", first, second)
	}
	restoredPairs := blockCandidates(t, restored, "block-a")
	if len(restoredPairs) != 1 || restoredPairs[0].Status != impl.PairAccepted {
		t.Fatalf("restored pairs = %+v, want one accepted pair", restoredPairs)
	}
	if got := len(restored.Entities()); got != 2 {
		t.Fatalf("restored entity count = %d, want 2", got)
	}
}
