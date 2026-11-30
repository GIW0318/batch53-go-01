package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth2-02"
)

var scopeBase = time.Date(2026, 4, 6, 10, 0, 0, 0, time.UTC)

func newJournal(cfg impl.JournalConfig) *impl.ScopeUpgradeJournal {
	j := impl.NewScopeUpgradeJournal(cfg)
	j.SetNow(scopeBase)
	return j
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func mustAuthorizeScope(t *testing.T, j *impl.ScopeUpgradeJournal, user, client string, scopes ...string) impl.GrantState {
	t.Helper()
	state, err := j.Authorize(impl.GrantRequest{UserID: user, ClientID: client, Scopes: scopes})
	if err != nil {
		t.Fatalf("Authorize(%s,%s) failed: %v", user, client, err)
	}
	return state
}

func mustUpgradeScope(t *testing.T, j *impl.ScopeUpgradeJournal, requestID, user, client string, scopes ...string) impl.UpgradeState {
	t.Helper()
	state, err := j.RequestUpgrade(impl.UpgradeRequest{RequestID: requestID, UserID: user, ClientID: client, Scopes: scopes})
	if err != nil {
		t.Fatalf("RequestUpgrade(%s) failed: %v", requestID, err)
	}
	return state
}

func TestAuthorizeValidation(t *testing.T) {
	j := newJournal(impl.JournalConfig{MaxScopesPerGrant: 2})

	if _, err := j.Authorize(impl.GrantRequest{UserID: " ", ClientID: "c1", Scopes: []string{"a"}}); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("blank user error = %v, want ErrInvalidGrant", err)
	}
	if _, err := j.Authorize(impl.GrantRequest{UserID: "u1", ClientID: " ", Scopes: []string{"a"}}); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("blank client error = %v, want ErrInvalidGrant", err)
	}
	if _, err := j.Authorize(impl.GrantRequest{UserID: "u1", ClientID: "c1"}); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("empty scopes error = %v, want ErrInvalidGrant", err)
	}
	if _, err := j.Authorize(impl.GrantRequest{UserID: "u1", ClientID: "c1", Scopes: []string{"a", " "}}); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("blank scope error = %v, want ErrInvalidGrant", err)
	}
	if _, err := j.Authorize(impl.GrantRequest{UserID: "u1", ClientID: "c1", Scopes: []string{"a", "a"}}); !errors.Is(err, impl.ErrInvalidGrant) {
		t.Fatalf("duplicate scope error = %v, want ErrInvalidGrant", err)
	}
	if _, err := j.Authorize(impl.GrantRequest{UserID: "u1", ClientID: "c1", Scopes: []string{"a", "b", "c"}}); !errors.Is(err, impl.ErrScopeLimit) {
		t.Fatalf("over scope limit error = %v, want ErrScopeLimit", err)
	}
}

func TestAuthorizeCreatesFirstVersion(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	state := mustAuthorizeScope(t, j, "u1", "c1", "b", "a")

	if state.Version != 1 || !equalStrings(state.Scopes, []string{"a", "b"}) {
		t.Fatalf("Authorize state = %+v, want sorted scopes at version 1", state)
	}
	got, ok := j.Scopes("u1", "c1")
	if !ok || got.Version != 1 || !equalStrings(got.Scopes, []string{"a", "b"}) {
		t.Fatalf("Scopes(u1,c1) = %+v, %v, want version 1 with [a b]", got, ok)
	}
	history := j.History("u1", "c1")
	if len(history) != 1 {
		t.Fatalf("History(u1,c1) length = %d, want 1", len(history))
	}
	if history[0].Version != 1 || history[0].Kind != impl.ConsentKindAuthorize || !equalStrings(history[0].Scopes, []string{"a", "b"}) {
		t.Fatalf("first history entry = %+v, want authorize version 1 with [a b]", history[0])
	}
}

func TestAuthorizeDuplicateRejected(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a")

	if _, err := j.Authorize(impl.GrantRequest{UserID: "u1", ClientID: "c1", Scopes: []string{"a"}}); !errors.Is(err, impl.ErrAlreadyAuthorized) {
		t.Fatalf("duplicate authorize error = %v, want ErrAlreadyAuthorized", err)
	}
	if _, err := j.Authorize(impl.GrantRequest{UserID: "u1", ClientID: "c1", Scopes: []string{"a", "b"}}); !errors.Is(err, impl.ErrAlreadyAuthorized) {
		t.Fatalf("duplicate authorize with new scopes error = %v, want ErrAlreadyAuthorized", err)
	}
	state, ok := j.Scopes("u1", "c1")
	if !ok || state.Version != 1 || !equalStrings(state.Scopes, []string{"a"}) {
		t.Fatalf("state after duplicate authorize = %+v, %v, want unchanged [a] at version 1", state, ok)
	}
}

func TestRequestUpgradeComputesAddedScopes(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a", "b")

	state := mustUpgradeScope(t, j, "r1", "u1", "c1", "c", "d")
	if state.State != impl.UpgradePending {
		t.Fatalf("upgrade state = %+v, want pending", state)
	}
	if !equalStrings(state.Added, []string{"c", "d"}) {
		t.Fatalf("upgrade added = %v, want [c d]", state.Added)
	}
	if len(state.Already) != 0 {
		t.Fatalf("upgrade already = %v, want empty", state.Already)
	}
	diff, err := j.Diff("r1")
	if err != nil {
		t.Fatalf("Diff(r1) failed: %v", err)
	}
	if !equalStrings(diff, []string{"c", "d"}) {
		t.Fatalf("Diff(r1) = %v, want [c d]", diff)
	}
	if pending := j.PendingUpgrades("u1", "c1"); len(pending) != 1 {
		t.Fatalf("PendingUpgrades(u1,c1) length = %d, want 1", len(pending))
	}
}

func TestRequestUpgradeUnknownPair(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	if _, err := j.RequestUpgrade(impl.UpgradeRequest{RequestID: "r1", UserID: "u1", ClientID: "c1", Scopes: []string{"a"}}); !errors.Is(err, impl.ErrNotAuthorized) {
		t.Fatalf("upgrade without grant error = %v, want ErrNotAuthorized", err)
	}
}

func TestRequestUpgradeScopeLimit(t *testing.T) {
	j := newJournal(impl.JournalConfig{MaxScopesPerGrant: 3})
	mustAuthorizeScope(t, j, "u1", "c1", "a", "b")

	if _, err := j.RequestUpgrade(impl.UpgradeRequest{RequestID: "r1", UserID: "u1", ClientID: "c1", Scopes: []string{"c", "d"}}); !errors.Is(err, impl.ErrScopeLimit) {
		t.Fatalf("over scope limit error = %v, want ErrScopeLimit", err)
	}
	state, _ := j.Scopes("u1", "c1")
	if !equalStrings(state.Scopes, []string{"a", "b"}) || state.Version != 1 {
		t.Fatalf("grant after rejected upgrade = %+v, want unchanged [a b] at version 1", state)
	}
	if pending := j.PendingUpgrades("u1", "c1"); len(pending) != 0 {
		t.Fatalf("PendingUpgrades after rejected upgrade length = %d, want 0", len(pending))
	}
}

func TestVersionRetentionRejectsUpgrade(t *testing.T) {
	j := newJournal(impl.JournalConfig{MaxConsentVersions: 1})
	mustAuthorizeScope(t, j, "u1", "c1", "a")

	if _, err := j.RequestUpgrade(impl.UpgradeRequest{RequestID: "r1", UserID: "u1", ClientID: "c1", Scopes: []string{"b"}}); !errors.Is(err, impl.ErrVersionLimit) {
		t.Fatalf("upgrade at version limit error = %v, want ErrVersionLimit", err)
	}

	state, err := j.Revoke("u1", "c1", []string{"a"})
	if err != nil {
		t.Fatalf("Revoke(a) failed: %v", err)
	}
	if state.Version != 2 || len(state.Scopes) != 0 {
		t.Fatalf("state after revoke = %+v, want version 2 with empty set", state)
	}
	history := j.History("u1", "c1")
	if len(history) != 1 || history[0].Version != 2 || history[0].Kind != impl.ConsentKindRevoke {
		t.Fatalf("history after revoke = %+v, want single revoke entry at version 2", history)
	}
	if _, err := j.RequestUpgrade(impl.UpgradeRequest{RequestID: "r2", UserID: "u1", ClientID: "c1", Scopes: []string{"b"}}); !errors.Is(err, impl.ErrVersionLimit) {
		t.Fatalf("upgrade after revoke at version limit error = %v, want ErrVersionLimit", err)
	}
}

func TestConfirmExtendsAndBumpsVersion(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a", "b")
	mustUpgradeScope(t, j, "r1", "u1", "c1", "c")

	state, err := j.Confirm("u1", "c1", "r1")
	if err != nil {
		t.Fatalf("Confirm(r1) failed: %v", err)
	}
	if state.State != impl.UpgradeExtended || state.Version != 2 || !equalStrings(state.Added, []string{"c"}) {
		t.Fatalf("Confirm(r1) = %+v, want extended at version 2 with [c] added", state)
	}
	grant, ok := j.Scopes("u1", "c1")
	if !ok || grant.Version != 2 || !equalStrings(grant.Scopes, []string{"a", "b", "c"}) {
		t.Fatalf("grant after confirm = %+v, %v, want [a b c] at version 2", grant, ok)
	}
	history := j.History("u1", "c1")
	if len(history) != 2 || history[0].Version != 1 || history[1].Version != 2 || history[1].Kind != impl.ConsentKindUpgrade {
		t.Fatalf("history after confirm = %+v, want authorize then upgrade versions", history)
	}
}

func TestRejectKeepsOriginalSet(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a", "b")
	mustUpgradeScope(t, j, "r1", "u1", "c1", "c")

	state, err := j.Reject("u1", "c1", "r1", "user_denied")
	if err != nil {
		t.Fatalf("Reject(r1) failed: %v", err)
	}
	if state.State != impl.UpgradeRejected || state.Reason != "user_denied" {
		t.Fatalf("Reject(r1) = %+v, want rejected with reason", state)
	}
	grant, _ := j.Scopes("u1", "c1")
	if grant.Version != 1 || !equalStrings(grant.Scopes, []string{"a", "b"}) {
		t.Fatalf("grant after reject = %+v, want unchanged [a b] at version 1", grant)
	}
	if history := j.History("u1", "c1"); len(history) != 1 {
		t.Fatalf("history after reject length = %d, want 1", len(history))
	}

	mustUpgradeScope(t, j, "r2", "u1", "c1", "d")
	if _, err := j.Reject("u1", "c1", "r2", " "); !errors.Is(err, impl.ErrReasonRequired) {
		t.Fatalf("blank reject reason error = %v, want ErrReasonRequired", err)
	}
	if pending := j.PendingUpgrades("u1", "c1"); len(pending) != 1 {
		t.Fatalf("PendingUpgrades after blank reason length = %d, want 1", len(pending))
	}
}

func TestDuplicateRequestIdempotent(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a")
	first := mustUpgradeScope(t, j, "r1", "u1", "c1", "b")

	second := mustUpgradeScope(t, j, "r1", "u1", "c1", "b")
	if second.State != first.State || !equalStrings(second.Added, first.Added) {
		t.Fatalf("duplicate upgrade = %+v, want same state as %+v", second, first)
	}
	if pending := j.PendingUpgrades("u1", "c1"); len(pending) != 1 {
		t.Fatalf("PendingUpgrades after duplicate length = %d, want 1", len(pending))
	}
	if _, err := j.RequestUpgrade(impl.UpgradeRequest{RequestID: "r1", UserID: "u1", ClientID: "c1", Scopes: []string{"c"}}); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("reused request id with new content error = %v, want ErrDuplicateRequest", err)
	}
}

func TestRevokeUpdatesSetAndVersion(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a", "b", "c")

	state, err := j.Revoke("u1", "c1", []string{"b"})
	if err != nil {
		t.Fatalf("Revoke(b) failed: %v", err)
	}
	if state.Version != 2 || !equalStrings(state.Scopes, []string{"a", "c"}) {
		t.Fatalf("Revoke(b) = %+v, want [a c] at version 2", state)
	}
	if _, err := j.Revoke("u1", "c1", []string{"x"}); !errors.Is(err, impl.ErrScopeNotGranted) {
		t.Fatalf("revoke un-granted scope error = %v, want ErrScopeNotGranted", err)
	}
	got, _ := j.Scopes("u1", "c1")
	if got.Version != 2 || !equalStrings(got.Scopes, []string{"a", "c"}) {
		t.Fatalf("grant after failed revoke = %+v, want unchanged [a c] version 2", got)
	}

	empty, err := j.Revoke("u1", "c1", []string{"a", "c"})
	if err != nil {
		t.Fatalf("Revoke(all) failed: %v", err)
	}
	if empty.Version != 3 || len(empty.Scopes) != 0 {
		t.Fatalf("Revoke(all) = %+v, want version 3 with empty set", empty)
	}
}

func TestPurgeClientIsolatesOtherClients(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a")
	mustAuthorizeScope(t, j, "u2", "c1", "a")
	mustAuthorizeScope(t, j, "u1", "c2", "a")

	if removed := j.PurgeClient("c1"); removed != 2 {
		t.Fatalf("PurgeClient(c1) = %d, want 2 grants removed", removed)
	}
	if _, ok := j.Scopes("u1", "c1"); ok {
		t.Fatalf("grant u1/c1 still present after purge")
	}
	if _, ok := j.Scopes("u2", "c1"); ok {
		t.Fatalf("grant u2/c1 still present after purge")
	}
	if state, ok := j.Scopes("u1", "c2"); !ok || state.Version != 1 {
		t.Fatalf("grant u1/c2 = %+v, %v, want untouched version 1", state, ok)
	}
	if removed := j.PurgeClient("c1"); removed != 0 {
		t.Fatalf("PurgeClient(c1) second = %d, want 0", removed)
	}
}

func TestConcurrentConfirmOnlyOnce(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a")
	mustUpgradeScope(t, j, "r1", "u1", "c1", "b")

	const workers = 8
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = j.Confirm("u1", "c1", "r1")
		}(i)
	}
	wg.Wait()

	confirmed := 0
	for _, err := range errs {
		if err == nil {
			confirmed++
			continue
		}
		if !errors.Is(err, impl.ErrNotPending) {
			t.Fatalf("concurrent confirm error = %v, want nil or ErrNotPending", err)
		}
	}
	if confirmed != 1 {
		t.Fatalf("concurrent confirm successes = %d, want exactly 1", confirmed)
	}
	state, _ := j.Scopes("u1", "c1")
	if state.Version != 2 || !equalStrings(state.Scopes, []string{"a", "b"}) {
		t.Fatalf("grant after concurrent confirm = %+v, want [a b] at version 2", state)
	}
	if history := j.History("u1", "c1"); len(history) != 2 {
		t.Fatalf("history after concurrent confirm length = %d, want 2", len(history))
	}
}

func TestConcurrentUpgradesSettleSerially(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a")
	mustUpgradeScope(t, j, "r1", "u1", "c1", "b")
	mustUpgradeScope(t, j, "r2", "u1", "c1", "b")

	states := make([]impl.UpgradeState, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, requestID := range []string{"r1", "r2"} {
		wg.Add(1)
		go func(idx int, id string) {
			defer wg.Done()
			states[idx], errs[idx] = j.Confirm("u1", "c1", id)
		}(i, requestID)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("confirm %d failed: %v", i, err)
		}
	}
	extended, closed := 0, 0
	for _, state := range states {
		switch state.State {
		case impl.UpgradeExtended:
			extended++
		case impl.UpgradeClosed:
			closed++
		default:
			t.Fatalf("unexpected confirm state %q, want extended or closed", state.State)
		}
	}
	if extended != 1 || closed != 1 {
		t.Fatalf("confirm states extended=%d closed=%d, want one each", extended, closed)
	}
	grant, _ := j.Scopes("u1", "c1")
	if grant.Version != 2 || !equalStrings(grant.Scopes, []string{"a", "b"}) {
		t.Fatalf("grant after serial upgrades = %+v, want [a b] at version 2", grant)
	}
}

func TestSnapshotRestoresConsentVersions(t *testing.T) {
	j := newJournal(impl.JournalConfig{})
	mustAuthorizeScope(t, j, "u1", "c1", "a", "b")
	mustUpgradeScope(t, j, "r1", "u1", "c1", "c")
	if _, err := j.Confirm("u1", "c1", "r1"); err != nil {
		t.Fatalf("Confirm(r1) failed: %v", err)
	}
	if _, err := j.Revoke("u1", "c1", []string{"a"}); err != nil {
		t.Fatalf("Revoke(a) failed: %v", err)
	}
	data, err := j.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := impl.NewScopeUpgradeJournal(impl.JournalConfig{})
	restored.SetNow(scopeBase.Add(time.Hour))
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	grant, ok := restored.Scopes("u1", "c1")
	if !ok || grant.Version != 3 || !equalStrings(grant.Scopes, []string{"b", "c"}) {
		t.Fatalf("restored grant = %+v, %v, want [b c] at version 3", grant, ok)
	}
	history := restored.History("u1", "c1")
	if len(history) != 3 {
		t.Fatalf("restored history length = %d, want 3", len(history))
	}
	for i, want := range []string{impl.ConsentKindAuthorize, impl.ConsentKindUpgrade, impl.ConsentKindRevoke} {
		if history[i].Version != i+1 || history[i].Kind != want {
			t.Fatalf("restored history[%d] = %+v, want version %d kind %q", i, history[i], i+1, want)
		}
	}

	if err := restored.Restore([]byte("[]")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	if got, ok := restored.Scopes("u1", "c1"); !ok || got.Version != 3 {
		t.Fatalf("state after corrupt restore = %+v, %v, want version 3 intact", got, ok)
	}
}
