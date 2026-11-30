package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-vuln-05"
)

func newLayoutAuditor() *impl.StorageLayoutAuditor {
	return impl.NewStorageLayoutAuditor(impl.LayoutConfig{
		MaxContracts:        32,
		MaxVariables:        64,
		MaxInheritanceDepth: 8,
		MaxSnapshotBytes:    1 << 20,
	})
}

func stateVar(name, typ string) impl.VariableDecl {
	return impl.VariableDecl{Name: name, Type: typ, Kind: impl.KindState}
}

func mustContract(t *testing.T, a *impl.StorageLayoutAuditor, spec impl.ContractSpec) {
	t.Helper()
	if err := a.RegisterContract(spec.ID, spec); err != nil {
		t.Fatalf("RegisterContract(%s) failed: %v", spec.ID, err)
	}
}

func registerHierarchy(t *testing.T, a *impl.StorageLayoutAuditor) {
	t.Helper()
	mustContract(t, a, impl.ContractSpec{ID: "Base", Variables: []impl.VariableDecl{stateVar("baseVal", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "A", Bases: []string{"Base"}, Variables: []impl.VariableDecl{stateVar("aVal", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "B", Bases: []string{"Base"}, Variables: []impl.VariableDecl{stateVar("bVal", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "C", Bases: []string{"A", "B"}, Variables: []impl.VariableDecl{stateVar("cVal", "uint256")}})
}

func TestRegisterRejectsBlankContractID(t *testing.T) {
	a := newLayoutAuditor()
	err := a.RegisterContract("  ", impl.ContractSpec{Variables: []impl.VariableDecl{stateVar("x", "uint256")}})
	if !errors.Is(err, impl.ErrInvalidContract) {
		t.Fatalf("blank contract error = %v, want ErrInvalidContract", err)
	}
	if _, err := a.Linearization("  "); !errors.Is(err, impl.ErrContractNotFound) {
		t.Fatalf("blank linearization error = %v, want ErrContractNotFound", err)
	}
}

func TestRegisterRejectsUnknownBase(t *testing.T) {
	a := newLayoutAuditor()
	err := a.RegisterContract("Child", impl.ContractSpec{Bases: []string{"Missing"}, Variables: []impl.VariableDecl{stateVar("x", "uint256")}})
	if !errors.Is(err, impl.ErrBaseNotFound) {
		t.Fatalf("unknown base error = %v, want ErrBaseNotFound", err)
	}
	if _, err := a.AssignSlots("Child"); !errors.Is(err, impl.ErrContractNotFound) {
		t.Fatalf("rejected contract visible, error = %v", err)
	}
}

func TestRegisterRejectsDuplicateVariable(t *testing.T) {
	a := newLayoutAuditor()
	dup := impl.ContractSpec{ID: "Token", Variables: []impl.VariableDecl{stateVar("balance", "uint256"), stateVar("balance", "address")}}
	if err := a.RegisterContract("Token", dup); !errors.Is(err, impl.ErrDuplicateVariable) {
		t.Fatalf("duplicate variable error = %v, want ErrDuplicateVariable", err)
	}
	mustContract(t, a, impl.ContractSpec{ID: "Parent", Variables: []impl.VariableDecl{stateVar("shared", "uint256")}})
	shadow := impl.ContractSpec{ID: "Child", Bases: []string{"Parent"}, Variables: []impl.VariableDecl{stateVar("shared", "uint256")}}
	if err := a.RegisterContract("Child", shadow); !errors.Is(err, impl.ErrDuplicateVariable) {
		t.Fatalf("shadowed variable error = %v, want ErrDuplicateVariable", err)
	}
}

func TestLinearizationDepthFirstBasesFirst(t *testing.T) {
	a := newLayoutAuditor()
	registerHierarchy(t, a)
	order, err := a.Linearization("C")
	if err != nil {
		t.Fatalf("Linearization failed: %v", err)
	}
	want := []string{"Base", "A", "B", "C"}
	if len(order) != len(want) {
		t.Fatalf("linearization = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("linearization[%d] = %q, want %q (order %v)", i, order[i], want[i], order)
		}
	}
	order, err = a.Linearization("A")
	if err != nil || len(order) != 2 || order[0] != "Base" || order[1] != "A" {
		t.Fatalf("linearization(A) = %v err=%v, want [Base A]", order, err)
	}
}

func TestLinearizationRejectsDeepChain(t *testing.T) {
	a := impl.NewStorageLayoutAuditor(impl.LayoutConfig{MaxContracts: 8, MaxVariables: 16, MaxInheritanceDepth: 2, MaxSnapshotBytes: 1 << 10})
	mustContract(t, a, impl.ContractSpec{ID: "L1", Variables: []impl.VariableDecl{stateVar("v1", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "L2", Bases: []string{"L1"}, Variables: []impl.VariableDecl{stateVar("v2", "uint256")}})
	err := a.RegisterContract("L3", impl.ContractSpec{ID: "L3", Bases: []string{"L2"}, Variables: []impl.VariableDecl{stateVar("v3", "uint256")}})
	if !errors.Is(err, impl.ErrInheritanceDepth) {
		t.Fatalf("deep chain error = %v, want ErrInheritanceDepth", err)
	}
}

func TestAssignSlotsSkipConstantsAndImmutables(t *testing.T) {
	a := newLayoutAuditor()
	mustContract(t, a, impl.ContractSpec{ID: "Token", Variables: []impl.VariableDecl{
		stateVar("totalSupply", "uint256"),
		{Name: "DECIMALS", Type: "uint8", Kind: impl.KindConstant},
		{Name: "owner", Type: "address", Kind: impl.KindImmutable},
		stateVar("paused", "bool"),
	}})
	slots, err := a.AssignSlots("Token")
	if err != nil {
		t.Fatalf("AssignSlots failed: %v", err)
	}
	if len(slots) != 2 {
		t.Fatalf("slots = %d, want 2 state variables", len(slots))
	}
	if slots[0].Variable != "totalSupply" || slots[0].Slot != 0 {
		t.Fatalf("slots[0] = %+v", slots[0])
	}
	if slots[1].Variable != "paused" || slots[1].Slot != 1 {
		t.Fatalf("slots[1] = %+v", slots[1])
	}
	if _, ok := a.SlotOf("Token", "DECIMALS"); ok {
		t.Fatal("constant variable occupies a slot")
	}
	if _, ok := a.SlotOf("Token", "owner"); ok {
		t.Fatal("immutable variable occupies a slot")
	}
}

func TestAssignSlotsInheritanceOrder(t *testing.T) {
	a := newLayoutAuditor()
	registerHierarchy(t, a)
	slots, err := a.AssignSlots("C")
	if err != nil {
		t.Fatalf("AssignSlots failed: %v", err)
	}
	wantVars := []string{"baseVal", "aVal", "bVal", "cVal"}
	wantOwners := []string{"Base", "A", "B", "C"}
	if len(slots) != 4 {
		t.Fatalf("slot count = %d, want 4", len(slots))
	}
	for i := range wantVars {
		if slots[i].Variable != wantVars[i] || slots[i].Contract != wantOwners[i] || slots[i].Slot != i {
			t.Fatalf("slots[%d] = %+v, want %s/%s at slot %d", i, slots[i], wantOwners[i], wantVars[i], i)
		}
	}
	if slot, ok := a.SlotOf("C", "bVal"); !ok || slot != 2 {
		t.Fatalf("SlotOf(C,bVal) = %d ok=%v, want 2", slot, ok)
	}
}

func TestMappingAndArrayTakeOneSlot(t *testing.T) {
	a := newLayoutAuditor()
	mustContract(t, a, impl.ContractSpec{ID: "Vault", Variables: []impl.VariableDecl{
		stateVar("balances", "mapping(address=>uint256)"),
		stateVar("history", "uint256[]"),
		stateVar("guardian", "address"),
	}})
	slots, err := a.AssignSlots("Vault")
	if err != nil {
		t.Fatalf("AssignSlots failed: %v", err)
	}
	if len(slots) != 3 {
		t.Fatalf("slot count = %d, want 3", len(slots))
	}
	if slots[0].Slot != 0 || slots[1].Slot != 1 || slots[2].Slot != 2 {
		t.Fatalf("slots = %+v, want consecutive slots", slots)
	}
	if slots[1].Type != "uint256[]" {
		t.Fatalf("array type = %q, want uint256[]", slots[1].Type)
	}
}

func TestDeclareVariableAfterRegistration(t *testing.T) {
	a := newLayoutAuditor()
	mustContract(t, a, impl.ContractSpec{ID: "Pool", Variables: []impl.VariableDecl{stateVar("token0", "address")}})
	if err := a.DeclareVariable("Pool", stateVar("token1", "address")); err != nil {
		t.Fatalf("DeclareVariable failed: %v", err)
	}
	slots, err := a.AssignSlots("Pool")
	if err != nil {
		t.Fatalf("AssignSlots failed: %v", err)
	}
	if len(slots) != 2 || slots[1].Variable != "token1" || slots[1].Slot != 1 {
		t.Fatalf("slots = %+v, want token1 at slot 1", slots)
	}
	if err := a.DeclareVariable("Pool", stateVar("token0", "address")); !errors.Is(err, impl.ErrDuplicateVariable) {
		t.Fatalf("duplicate declaration error = %v, want ErrDuplicateVariable", err)
	}
}

func TestCompareVersionsReportsAddedAtEnd(t *testing.T) {
	a := newLayoutAuditor()
	mustContract(t, a, impl.ContractSpec{ID: "V1", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("b", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "V2", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("b", "uint256"), stateVar("c", "uint256")}})
	diff, err := a.CompareVersions("V1", "V2")
	if err != nil {
		t.Fatalf("CompareVersions failed: %v", err)
	}
	if len(diff.Added) != 1 || diff.Added[0].Variable != "c" || diff.Added[0].Slot != 2 {
		t.Fatalf("added = %+v, want c at slot 2", diff.Added)
	}
	if len(diff.Changed) != 0 || len(diff.Removed) != 0 {
		t.Fatalf("diff = %+v, want no changed or removed variables", diff)
	}
}

func TestCompareVersionsReportsTypeChange(t *testing.T) {
	a := newLayoutAuditor()
	mustContract(t, a, impl.ContractSpec{ID: "V1", Variables: []impl.VariableDecl{stateVar("a", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "V2", Variables: []impl.VariableDecl{stateVar("a", "address")}})
	diff, err := a.CompareVersions("V1", "V2")
	if err != nil {
		t.Fatalf("CompareVersions failed: %v", err)
	}
	if len(diff.Changed) != 1 {
		t.Fatalf("changed = %+v, want one entry", diff.Changed)
	}
	change := diff.Changed[0]
	if change.Variable != "a" || change.OldType != "uint256" || change.NewType != "address" || change.OldSlot != 0 || change.NewSlot != 0 {
		t.Fatalf("change = %+v", change)
	}
	collisions := a.MarkCollision("V1", "V2")
	if len(collisions) != 1 || collisions[0].Reason != impl.CollisionTypeChanged || collisions[0].Variable != "a" {
		t.Fatalf("collisions = %+v, want one type_changed for a", collisions)
	}
}

func TestCompareVersionsReportsRemovedShift(t *testing.T) {
	a := newLayoutAuditor()
	mustContract(t, a, impl.ContractSpec{ID: "V1", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("b", "uint256"), stateVar("c", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "V2", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("c", "uint256")}})
	diff, err := a.CompareVersions("V1", "V2")
	if err != nil {
		t.Fatalf("CompareVersions failed: %v", err)
	}
	if len(diff.Removed) != 1 || diff.Removed[0].Variable != "b" || diff.Removed[0].Slot != 1 {
		t.Fatalf("removed = %+v, want b at slot 1", diff.Removed)
	}
	if len(diff.Changed) != 1 || diff.Changed[0].Variable != "c" || diff.Changed[0].OldSlot != 2 || diff.Changed[0].NewSlot != 1 {
		t.Fatalf("changed = %+v, want c moved from 2 to 1", diff.Changed)
	}
	collisions := a.MarkCollision("V1", "V2")
	if len(collisions) != 1 || collisions[0].Reason != impl.CollisionSlotMoved || collisions[0].Variable != "c" {
		t.Fatalf("collisions = %+v, want one slot_moved for c", collisions)
	}
}

func TestMarkCollisionAccumulatesInVerdict(t *testing.T) {
	a := newLayoutAuditor()
	mustContract(t, a, impl.ContractSpec{ID: "T1", Variables: []impl.VariableDecl{stateVar("a", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "T2", Variables: []impl.VariableDecl{stateVar("a", "address")}})
	mustContract(t, a, impl.ContractSpec{ID: "S1", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("b", "uint256"), stateVar("c", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "S2", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("c", "uint256")}})
	if got := len(a.MarkCollision("T1", "T2")); got != 1 {
		t.Fatalf("first pair collisions = %d, want 1", got)
	}
	if got := len(a.MarkCollision("S1", "S2")); got != 1 {
		t.Fatalf("second pair collisions = %d, want 1", got)
	}
	verdict := a.Verdict()
	if verdict.Collisions != 2 {
		t.Fatalf("verdict collisions = %d, want 2", verdict.Collisions)
	}
	if len(verdict.Findings) != 2 {
		t.Fatalf("verdict findings = %v, want 2 entries", verdict.Findings)
	}
	if verdict.Contracts != 4 {
		t.Fatalf("verdict contracts = %d, want 4", verdict.Contracts)
	}
}

func TestVariableLimitEnforced(t *testing.T) {
	a := impl.NewStorageLayoutAuditor(impl.LayoutConfig{MaxContracts: 8, MaxVariables: 2, MaxInheritanceDepth: 4, MaxSnapshotBytes: 1 << 10})
	err := a.RegisterContract("TooWide", impl.ContractSpec{ID: "TooWide", Variables: []impl.VariableDecl{
		stateVar("a", "uint256"),
		stateVar("b", "uint256"),
		stateVar("c", "uint256"),
	}})
	if !errors.Is(err, impl.ErrVariableLimit) {
		t.Fatalf("variable limit error = %v, want ErrVariableLimit", err)
	}
	if _, err := a.AssignSlots("TooWide"); !errors.Is(err, impl.ErrContractNotFound) {
		t.Fatalf("rejected contract visible, error = %v", err)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	a := newLayoutAuditor()
	registerHierarchy(t, a)
	mustContract(t, a, impl.ContractSpec{ID: "V1", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("b", "uint256"), stateVar("c", "uint256")}})
	mustContract(t, a, impl.ContractSpec{ID: "V2", Variables: []impl.VariableDecl{stateVar("a", "uint256"), stateVar("c", "uint256")}})
	if collisions := a.MarkCollision("V1", "V2"); len(collisions) != 1 {
		t.Fatalf("collisions = %d, want 1", len(collisions))
	}
	data, err := a.ExportSnapshot()
	if err != nil {
		t.Fatalf("ExportSnapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("empty snapshot payload")
	}
	restored := newLayoutAuditor()
	if err := restored.RestoreSnapshot(data); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	order, err := restored.Linearization("C")
	if err != nil || len(order) != 4 || order[0] != "Base" || order[3] != "C" {
		t.Fatalf("restored linearization = %v err=%v", order, err)
	}
	if slot, ok := restored.SlotOf("C", "cVal"); !ok || slot != 3 {
		t.Fatalf("restored SlotOf(C,cVal) = %d ok=%v, want 3", slot, ok)
	}
	if verdict := restored.Verdict(); verdict.Collisions != 1 {
		t.Fatalf("restored collisions = %d, want 1", verdict.Collisions)
	}
	diff, err := restored.CompareVersions("V1", "V2")
	if err != nil || len(diff.Changed) != 1 {
		t.Fatalf("restored diff = %+v err=%v", diff, err)
	}
}
