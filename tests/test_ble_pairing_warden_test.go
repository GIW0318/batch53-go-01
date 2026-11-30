package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-net-05"
)

func bleBaseConfig() impl.PairingConfig {
	return impl.PairingConfig{
		MaxBonds:         4,
		MaxFailures:      2,
		MaxSnapshotBytes: 1 << 20,
	}
}

func validBleKeys() impl.KeyMaterial {
	return impl.KeyMaterial{
		Confirm:      make([]byte, impl.ConfirmKeyLength),
		DHKey:        make([]byte, impl.DHKeyLength),
		Distribution: make([]byte, impl.DistributionKeyLength),
	}
}

func beginBlePairing(t *testing.T, w *impl.BlePairingWarden, identity, address string, mitm bool, methods ...impl.PairingMethod) impl.PairingSession {
	t.Helper()
	session, err := w.BeginPairing(identity, impl.PairingRequest{Address: address, MITMRequired: mitm, Methods: methods})
	if err != nil {
		t.Fatalf("BeginPairing(%q,%q) failed: %v", identity, address, err)
	}
	return session
}

func selectBleMethod(t *testing.T, w *impl.BlePairingWarden, sessionID string, method impl.PairingMethod) impl.PairingSession {
	t.Helper()
	session, err := w.SelectMethod(sessionID, method)
	if err != nil {
		t.Fatalf("SelectMethod(%q,%q) failed: %v", sessionID, method, err)
	}
	return session
}

func submitBleKeys(t *testing.T, w *impl.BlePairingWarden, sessionID string) impl.PairingSession {
	t.Helper()
	session, err := w.SubmitKeys(sessionID, validBleKeys())
	if err != nil {
		t.Fatalf("SubmitKeys(%q) failed: %v", sessionID, err)
	}
	return session
}

func attemptBleBond(t *testing.T, w *impl.BlePairingWarden, identity, address string, method impl.PairingMethod, mitm bool) (impl.Bond, error) {
	t.Helper()
	session, err := w.BeginPairing(identity, impl.PairingRequest{Address: address, MITMRequired: mitm, Methods: []impl.PairingMethod{method}})
	if err != nil {
		return impl.Bond{}, err
	}
	if _, err := w.SelectMethod(session.ID, method); err != nil {
		return impl.Bond{}, err
	}
	if _, err := w.SubmitKeys(session.ID, validBleKeys()); err != nil {
		return impl.Bond{}, err
	}
	return w.CompleteBonding(session.ID)
}

func mustBleBond(t *testing.T, w *impl.BlePairingWarden, identity, address string, method impl.PairingMethod, mitm bool) impl.Bond {
	t.Helper()
	bond, err := attemptBleBond(t, w, identity, address, method, mitm)
	if err != nil {
		t.Fatalf("bonding %q failed: %v", identity, err)
	}
	return bond
}

func TestBeginPairingValidation(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())

	if _, err := w.BeginPairing("  ", impl.PairingRequest{Address: "pub:AA", Methods: []impl.PairingMethod{impl.MethodPasskey}}); !errors.Is(err, impl.ErrInvalidIdentity) {
		t.Fatalf("blank identity error = %v, want ErrInvalidIdentity", err)
	}
	if _, err := w.BeginPairing("peer-a", impl.PairingRequest{Address: " ", Methods: []impl.PairingMethod{impl.MethodPasskey}}); !errors.Is(err, impl.ErrInvalidAddress) {
		t.Fatalf("blank address error = %v, want ErrInvalidAddress", err)
	}
	if _, err := w.BeginPairing("peer-a", impl.PairingRequest{Address: "pub:AA"}); !errors.Is(err, impl.ErrUnsupportedMethod) {
		t.Fatalf("empty method list error = %v, want ErrUnsupportedMethod", err)
	}

	session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)
	if session.State != impl.PairingMethodPending || session.PeerIdentity != "peer-a" || session.Address != "pub:AA" {
		t.Fatalf("begun session = %+v", session)
	}
	if len(session.Offered) != 1 || session.Offered[0] != impl.MethodPasskey {
		t.Fatalf("offered methods = %v", session.Offered)
	}
}

func TestSelectMethodRejectsMITMDowngrade(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	session := beginBlePairing(t, w, "peer-a", "pub:AA", true, impl.MethodJustWorks, impl.MethodPasskey)

	if _, err := w.SelectMethod(session.ID, impl.MethodJustWorks); !errors.Is(err, impl.ErrMITMDowngrade) {
		t.Fatalf("downgrade error = %v, want ErrMITMDowngrade", err)
	}
	selected := selectBleMethod(t, w, session.ID, impl.MethodPasskey)
	if selected.State != impl.PairingKeyPending || selected.Method != impl.MethodPasskey {
		t.Fatalf("session after recovery = %+v", selected)
	}
}

func TestSelectMethodMustBeOffered(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)

	if _, err := w.SelectMethod(session.ID, impl.MethodOOB); !errors.Is(err, impl.ErrUnsupportedMethod) {
		t.Fatalf("unoffered method error = %v, want ErrUnsupportedMethod", err)
	}
	if _, err := w.SelectMethod(session.ID, impl.MethodPasskey); err != nil {
		t.Fatalf("offered method rejected after failed selection: %v", err)
	}
}

func TestSelectMethodSingleStep(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey, impl.MethodNumericComparison)

	selectBleMethod(t, w, session.ID, impl.MethodPasskey)
	if _, err := w.SelectMethod(session.ID, impl.MethodNumericComparison); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second method selection error = %v, want ErrInvalidState", err)
	}
}

func TestSubmitKeysRequiresMethod(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)

	if _, err := w.SubmitKeys(session.ID, validBleKeys()); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("keys before method error = %v, want ErrInvalidState", err)
	}
}

func TestSubmitKeysLengthValidation(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)
	selectBleMethod(t, w, session.ID, impl.MethodPasskey)

	bad := validBleKeys()
	bad.Confirm = make([]byte, impl.ConfirmKeyLength-1)
	if _, err := w.SubmitKeys(session.ID, bad); !errors.Is(err, impl.ErrInvalidKeyLength) {
		t.Fatalf("short confirm error = %v, want ErrInvalidKeyLength", err)
	}
	bad = validBleKeys()
	bad.DHKey = make([]byte, impl.DHKeyLength+1)
	if _, err := w.SubmitKeys(session.ID, bad); !errors.Is(err, impl.ErrInvalidKeyLength) {
		t.Fatalf("long dh key error = %v, want ErrInvalidKeyLength", err)
	}

	ready := submitBleKeys(t, w, session.ID)
	if ready.State != impl.PairingReadyToBond {
		t.Fatalf("state after valid keys = %q, want ready_to_bond", ready.State)
	}
}

func TestCompleteBondingRequiresKeys(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)
	selectBleMethod(t, w, session.ID, impl.MethodPasskey)

	if _, err := w.CompleteBonding(session.ID); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("bond before keys error = %v, want ErrInvalidState", err)
	}
}

func TestCompleteBondingCreatesBond(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	bond := mustBleBond(t, w, "peer-a", "pub:AA:BB", impl.MethodPasskey, true)

	if bond.PeerIdentity != "peer-a" || bond.Address != "pub:AA:BB" || bond.Method != impl.MethodPasskey || !bond.MITM {
		t.Fatalf("created bond = %+v", bond)
	}
	stored, ok := w.BondFor("peer-a")
	if !ok || stored.Address != "pub:AA:BB" {
		t.Fatalf("BondFor = %+v/%v", stored, ok)
	}
	if got := w.BondCount(); got != 1 {
		t.Fatalf("bond count = %d, want 1", got)
	}
	resolved, err := w.ResolveAddress("pub:AA:BB")
	if err != nil {
		t.Fatalf("ResolveAddress failed: %v", err)
	}
	if !resolved.Bonded || resolved.PeerIdentity != "peer-a" || resolved.Method != impl.MethodPasskey {
		t.Fatalf("resolution = %+v", resolved)
	}
	if _, err := w.ResolveAddress(" "); !errors.Is(err, impl.ErrInvalidAddress) {
		t.Fatalf("blank resolution error = %v, want ErrInvalidAddress", err)
	}
}

func TestNewBondReplacesOld(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	mustBleBond(t, w, "peer-a", "pub:AA", impl.MethodPasskey, true)
	mustBleBond(t, w, "peer-a", "pub:BB", impl.MethodNumericComparison, true)

	bond, ok := w.BondFor("peer-a")
	if !ok {
		t.Fatalf("BondFor(peer-a) missing after replacement")
	}
	if bond.Address != "pub:BB" || bond.Method != impl.MethodNumericComparison {
		t.Fatalf("replaced bond = %+v", bond)
	}
	if got := w.BondCount(); got != 1 {
		t.Fatalf("bond count after replacement = %d, want 1", got)
	}
}

func TestBondLimitEnforced(t *testing.T) {
	cfg := bleBaseConfig()
	cfg.MaxBonds = 2
	w := impl.NewBlePairingWarden(cfg)
	mustBleBond(t, w, "peer-a", "pub:AA", impl.MethodPasskey, false)
	mustBleBond(t, w, "peer-b", "pub:BB", impl.MethodPasskey, false)

	if _, err := attemptBleBond(t, w, "peer-c", "pub:CC", impl.MethodPasskey, false); !errors.Is(err, impl.ErrBondLimit) {
		t.Fatalf("over-limit bond error = %v, want ErrBondLimit", err)
	}
	if got := w.BondCount(); got != 2 {
		t.Fatalf("bond count after rejection = %d, want 2", got)
	}
	if _, ok := w.BondFor("peer-a"); !ok {
		t.Fatalf("existing bond lost after limit rejection")
	}
}

func TestFailureLimitLocksIdentity(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())

	for i := 0; i < 2; i++ {
		session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)
		if err := w.FailPairing(session.ID, "user cancelled"); err != nil {
			t.Fatalf("FailPairing failed: %v", err)
		}
	}
	if count, err := w.FailureCount("peer-a"); err != nil || count != 2 {
		t.Fatalf("failure count = %d/%v, want 2", count, err)
	}
	if _, err := w.BeginPairing("peer-a", impl.PairingRequest{Address: "pub:AA", Methods: []impl.PairingMethod{impl.MethodPasskey}}); !errors.Is(err, impl.ErrTooManyFailures) {
		t.Fatalf("locked identity error = %v, want ErrTooManyFailures", err)
	}

	if err := w.ClearFailures("peer-a"); err != nil {
		t.Fatalf("ClearFailures failed: %v", err)
	}
	if count, err := w.FailureCount("peer-a"); err != nil || count != 0 {
		t.Fatalf("failure count after clear = %d/%v, want 0", count, err)
	}
	beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)
}

func TestSuccessResetsFailureCount(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())

	session := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)
	if err := w.FailPairing(session.ID, "timeout"); err != nil {
		t.Fatalf("FailPairing failed: %v", err)
	}
	if count, err := w.FailureCount("peer-a"); err != nil || count != 1 {
		t.Fatalf("failure count before success = %d/%v, want 1", count, err)
	}

	mustBleBond(t, w, "peer-a", "pub:AA", impl.MethodPasskey, false)
	if count, err := w.FailureCount("peer-a"); err != nil || count != 0 {
		t.Fatalf("failure count after success = %d/%v, want 0", count, err)
	}
}

func TestDeleteBondAllowsRepairing(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	mustBleBond(t, w, "peer-a", "pub:AA", impl.MethodPasskey, false)

	if err := w.DeleteBond("peer-a"); err != nil {
		t.Fatalf("DeleteBond failed: %v", err)
	}
	if _, ok := w.BondFor("peer-a"); ok {
		t.Fatalf("bond still present after delete")
	}
	if err := w.DeleteBond("peer-a"); !errors.Is(err, impl.ErrBondNotFound) {
		t.Fatalf("second delete error = %v, want ErrBondNotFound", err)
	}
}

func TestSnapshotRestoreKeepsBondsAndFailures(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())
	mustBleBond(t, w, "peer-a", "pub:AA", impl.MethodPasskey, true)
	for i := 0; i < 2; i++ {
		session := beginBlePairing(t, w, "peer-b", "pub:BB", false, impl.MethodPasskey)
		if err := w.FailPairing(session.ID, "bad key"); err != nil {
			t.Fatalf("FailPairing failed: %v", err)
		}
	}

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewBlePairingWarden(bleBaseConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	bond, ok := restored.BondFor("peer-a")
	if !ok || bond.Method != impl.MethodPasskey || !bond.MITM {
		t.Fatalf("restored bond = %+v/%v", bond, ok)
	}
	if count, err := restored.FailureCount("peer-b"); err != nil || count != 2 {
		t.Fatalf("restored failure count = %d/%v, want 2", count, err)
	}
	if _, err := restored.BeginPairing("peer-b", impl.PairingRequest{Address: "pub:BB", Methods: []impl.PairingMethod{impl.MethodPasskey}}); !errors.Is(err, impl.ErrTooManyFailures) {
		t.Fatalf("restored lock error = %v, want ErrTooManyFailures", err)
	}
}

func TestConcurrentCompleteSameIdentityOneWinner(t *testing.T) {
	w := impl.NewBlePairingWarden(bleBaseConfig())

	first := beginBlePairing(t, w, "peer-a", "pub:AA", false, impl.MethodPasskey)
	second := beginBlePairing(t, w, "peer-a", "pub:BB", false, impl.MethodNumericComparison)
	selectBleMethod(t, w, first.ID, impl.MethodPasskey)
	selectBleMethod(t, w, second.ID, impl.MethodNumericComparison)
	submitBleKeys(t, w, first.ID)
	submitBleKeys(t, w, second.ID)

	type result struct {
		bond impl.Bond
		err  error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, sessionID := range []string{first.ID, second.ID} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			bond, err := w.CompleteBonding(id)
			results <- result{bond: bond, err: err}
		}(sessionID)
	}
	wg.Wait()
	close(results)

	winners := 0
	for res := range results {
		if res.err == nil {
			winners++
			continue
		}
		if !errors.Is(res.err, impl.ErrBondingConflict) {
			t.Fatalf("losing bonding error = %v, want ErrBondingConflict", res.err)
		}
	}
	if winners != 1 {
		t.Fatalf("bonding winners = %d, want exactly 1", winners)
	}
	if got := w.BondCount(); got != 1 {
		t.Fatalf("bond count after concurrent bonding = %d, want 1", got)
	}
}
