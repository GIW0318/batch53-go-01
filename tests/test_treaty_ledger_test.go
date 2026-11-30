package task

import (
	"errors"
	"testing"
	"time"

	impl "gsb/batch53-go-game-dev2-02"
)

var treatyBase = time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)

func newTreatyLedger() *impl.TreatyLedger {
	return impl.NewTreatyLedger(2, 4*time.Hour, 5)
}

func proposeTreaty(t *testing.T, l *impl.TreatyLedger, from, to string, kind impl.TreatyKind, duration time.Duration, resource int64) impl.TreatyID {
	t.Helper()
	id, err := l.Propose(from, to, kind, impl.Terms{Duration: duration, Resource: resource}, treatyBase)
	if err != nil {
		t.Fatalf("Propose(%s,%s) failed: %v", from, to, err)
	}
	return id
}

func ratifyTreaty(t *testing.T, l *impl.TreatyLedger, id impl.TreatyID, guild string, at time.Time) {
	t.Helper()
	if err := l.Ratify(string(id), guild, guild+"-leader", at); err != nil {
		t.Fatalf("Ratify(%s,%s) failed: %v", id, guild, err)
	}
}

func activeTreaty(t *testing.T, l *impl.TreatyLedger, from, to string, kind impl.TreatyKind, duration time.Duration) impl.TreatyID {
	t.Helper()
	id := proposeTreaty(t, l, from, to, kind, duration, 10)
	ratifyTreaty(t, l, id, from, treatyBase)
	ratifyTreaty(t, l, id, to, treatyBase.Add(time.Minute))
	if err := l.Activate(string(id), treatyBase.Add(time.Minute)); err != nil {
		t.Fatalf("Activate(%s) failed: %v", id, err)
	}
	return id
}

func treatyFrom(t *testing.T, l *impl.TreatyLedger, guild string, id impl.TreatyID) impl.Treaty {
	t.Helper()
	list, err := l.Status(guild)
	if err != nil {
		t.Fatalf("Status(%s) failed: %v", guild, err)
	}
	for _, treaty := range list {
		if treaty.ID == id {
			return treaty
		}
	}
	t.Fatalf("treaty %s missing from Status(%s)", id, guild)
	return impl.Treaty{}
}

func TestProposeValidatesPartiesKindAndTerms(t *testing.T) {
	l := newTreatyLedger()
	if _, err := l.Propose("A", "A", impl.TreatyNonAggression, impl.Terms{Duration: time.Hour}, treatyBase); !errors.Is(err, impl.ErrInvalidParty) {
		t.Fatalf("same party error = %v, want ErrInvalidParty", err)
	}
	if _, err := l.Propose(" ", "B", impl.TreatyNonAggression, impl.Terms{Duration: time.Hour}, treatyBase); !errors.Is(err, impl.ErrInvalidParty) {
		t.Fatalf("blank party error = %v, want ErrInvalidParty", err)
	}
	if _, err := l.Propose("A", "B", impl.TreatyKind(9), impl.Terms{Duration: time.Hour}, treatyBase); !errors.Is(err, impl.ErrInvalidKind) {
		t.Fatalf("unknown kind error = %v, want ErrInvalidKind", err)
	}
	if _, err := l.Propose("A", "B", impl.TreatyNonAggression, impl.Terms{Duration: 0}, treatyBase); !errors.Is(err, impl.ErrInvalidTerms) {
		t.Fatalf("zero duration error = %v, want ErrInvalidTerms", err)
	}
	if _, err := l.Propose("A", "B", impl.TreatyNonAggression, impl.Terms{Duration: time.Hour, Resource: -2}, treatyBase); !errors.Is(err, impl.ErrInvalidTerms) {
		t.Fatalf("negative resource error = %v, want ErrInvalidTerms", err)
	}
}

func TestProposeRejectsDuplicatePairAndKind(t *testing.T) {
	l := newTreatyLedger()
	proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, time.Hour, 10)
	if _, err := l.Propose("A", "B", impl.TreatyNonAggression, impl.Terms{Duration: time.Hour}, treatyBase); !errors.Is(err, impl.ErrDuplicateTreaty) {
		t.Fatalf("same direction duplicate error = %v, want ErrDuplicateTreaty", err)
	}
	if _, err := l.Propose("B", "A", impl.TreatyNonAggression, impl.Terms{Duration: time.Hour}, treatyBase); !errors.Is(err, impl.ErrDuplicateTreaty) {
		t.Fatalf("reverse direction duplicate error = %v, want ErrDuplicateTreaty", err)
	}
	if _, err := l.Propose("A", "B", impl.TreatyCeasefire, impl.Terms{Duration: time.Hour}, treatyBase); err != nil {
		t.Fatalf("different kind should be allowed, got error: %v", err)
	}
}

func TestRatifyEnforcesProposerFirstOrder(t *testing.T) {
	l := newTreatyLedger()
	id := proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour, 10)
	if err := l.Ratify(string(id), "B", "b-leader", treatyBase); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("counterparty first error = %v, want ErrOutOfOrder", err)
	}
	if err := l.Ratify(string(id), "A", "a-leader", treatyBase); err != nil {
		t.Fatalf("proposer Ratify failed: %v", err)
	}
	if err := l.Ratify(string(id), "B", "b-leader", treatyBase); err != nil {
		t.Fatalf("counterparty Ratify failed: %v", err)
	}
	treaty := treatyFrom(t, l, "A", id)
	if treaty.Status != impl.TreatyRatified {
		t.Fatalf("status after both signatures = %q, want %q", treaty.Status, impl.TreatyRatified)
	}
	if len(treaty.SignedBy) != 2 {
		t.Fatalf("signature count = %d, want 2", len(treaty.SignedBy))
	}
}

func TestRatifyRejectsOutsidersAndDuplicates(t *testing.T) {
	l := newTreatyLedger()
	id := proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour, 10)
	if err := l.Ratify(string(id), "C", "c-leader", treatyBase); !errors.Is(err, impl.ErrNotParty) {
		t.Fatalf("outsider Ratify error = %v, want ErrNotParty", err)
	}
	if err := l.Ratify(string(id), "A", "  ", treatyBase); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank signer error = %v, want ErrInvalidArgument", err)
	}
	ratifyTreaty(t, l, id, "A", treatyBase)
	if err := l.Ratify(string(id), "A", "a-second", treatyBase); !errors.Is(err, impl.ErrAlreadySigned) {
		t.Fatalf("duplicate signature error = %v, want ErrAlreadySigned", err)
	}
	if err := l.Ratify("missing", "A", "a-leader", treatyBase); !errors.Is(err, impl.ErrTreatyNotFound) {
		t.Fatalf("unknown treaty Ratify error = %v, want ErrTreatyNotFound", err)
	}
}

func TestActivateAndRenewSetDatedWindow(t *testing.T) {
	l := newTreatyLedger()
	id := proposeTreaty(t, l, "A", "B", impl.TreatyCeasefire, 2*time.Hour, 10)
	if err := l.Activate(string(id), treatyBase); !errors.Is(err, impl.ErrNotRatified) {
		t.Fatalf("Activate unsigned error = %v, want ErrNotRatified", err)
	}
	ratifyTreaty(t, l, id, "A", treatyBase)
	ratifyTreaty(t, l, id, "B", treatyBase)
	activatedAt := treatyBase.Add(time.Minute)
	if err := l.Activate(string(id), activatedAt); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	treaty := treatyFrom(t, l, "A", id)
	if treaty.Status != impl.TreatyActive {
		t.Fatalf("status = %q, want %q", treaty.Status, impl.TreatyActive)
	}
	if !treaty.StartsAt.Equal(activatedAt) || !treaty.EndsAt.Equal(activatedAt.Add(2*time.Hour)) {
		t.Fatalf("treaty window = %v..%v, want %v..%v", treaty.StartsAt, treaty.EndsAt, activatedAt, activatedAt.Add(2*time.Hour))
	}
	if err := l.Renew(string(id), treatyBase.Add(30*time.Minute)); err != nil {
		t.Fatalf("Renew failed: %v", err)
	}
	renewed := treatyFrom(t, l, "A", id)
	if !renewed.EndsAt.Equal(treaty.EndsAt.Add(2 * time.Hour)) {
		t.Fatalf("renewed end = %v, want %v", renewed.EndsAt, treaty.EndsAt.Add(2*time.Hour))
	}
	if err := l.Activate(string(id), treatyBase.Add(30*time.Minute)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("second Activate error = %v, want ErrInvalidState", err)
	}
}

func TestActivateEnforcesActiveTreatyLimit(t *testing.T) {
	l := impl.NewTreatyLedger(1, time.Hour, 5)
	first := activeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour)
	second := proposeTreaty(t, l, "A", "C", impl.TreatyDefense, 2*time.Hour, 5)
	ratifyTreaty(t, l, second, "A", treatyBase)
	ratifyTreaty(t, l, second, "C", treatyBase)
	if err := l.Activate(string(second), treatyBase.Add(time.Minute)); !errors.Is(err, impl.ErrActiveLimit) {
		t.Fatalf("limit Activate error = %v, want ErrActiveLimit", err)
	}
	if treaty := treatyFrom(t, l, "A", first); treaty.Status != impl.TreatyActive {
		t.Fatalf("first treaty status = %q, want active", treaty.Status)
	}
	if treaty := treatyFrom(t, l, "A", second); treaty.Status != impl.TreatyRatified {
		t.Fatalf("second treaty status = %q, want ratified", treaty.Status)
	}
}

func TestCounterReplacesTermsAndResetsSignatures(t *testing.T) {
	l := newTreatyLedger()
	id := proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour, 10)
	ratifyTreaty(t, l, id, "A", treatyBase)
	if err := l.Counter(string(id), "C", impl.Terms{Duration: time.Hour, Resource: 1}, treatyBase); !errors.Is(err, impl.ErrNotParty) {
		t.Fatalf("outsider Counter error = %v, want ErrNotParty", err)
	}
	if err := l.Counter(string(id), "B", impl.Terms{Duration: time.Hour, Resource: 99}, treatyBase); err != nil {
		t.Fatalf("Counter failed: %v", err)
	}
	treaty := treatyFrom(t, l, "A", id)
	if treaty.Status != impl.TreatyProposed {
		t.Fatalf("status after counter = %q, want proposed", treaty.Status)
	}
	if treaty.Terms.Resource != 99 || treaty.Terms.Duration != time.Hour {
		t.Fatalf("countered terms = %+v, want resource 99 duration 1h", treaty.Terms)
	}
	if err := l.Activate(string(id), treatyBase); !errors.Is(err, impl.ErrNotRatified) {
		t.Fatalf("Activate after counter error = %v, want ErrNotRatified", err)
	}
	ratifyTreaty(t, l, id, "A", treatyBase)
	ratifyTreaty(t, l, id, "B", treatyBase)
	if err := l.Activate(string(id), treatyBase.Add(time.Minute)); err != nil {
		t.Fatalf("Activate after re-signing failed: %v", err)
	}
	if err := l.Counter(string(id), "A", impl.Terms{Duration: time.Hour, Resource: 2}, treatyBase.Add(2*time.Minute)); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("Counter on active treaty error = %v, want ErrInvalidState", err)
	}
}

func TestBreakPenalisesBreakerOnlyAndStartsCooldown(t *testing.T) {
	l := newTreatyLedger()
	id := activeTreaty(t, l, "A", "B", impl.TreatyCeasefire, 4*time.Hour)
	beforeA, err := l.Reputation("A")
	if err != nil {
		t.Fatalf("Reputation(A) before break failed: %v", err)
	}
	beforeB, err := l.Reputation("B")
	if err != nil {
		t.Fatalf("Reputation(B) before break failed: %v", err)
	}
	if err := l.Break(string(id), "A", treatyBase.Add(time.Hour)); err != nil {
		t.Fatalf("Break failed: %v", err)
	}
	repA, err := l.Reputation("A")
	if err != nil {
		t.Fatalf("Reputation(A) failed: %v", err)
	}
	repB, err := l.Reputation("B")
	if err != nil {
		t.Fatalf("Reputation(B) failed: %v", err)
	}
	if repA != beforeA-5 {
		t.Fatalf("breaker reputation = %d, want %d", repA, beforeA-5)
	}
	if repB != beforeB {
		t.Fatalf("passive reputation = %d, want unchanged %d", repB, beforeB)
	}
	if treaty := treatyFrom(t, l, "A", id); treaty.Status != impl.TreatyBroken {
		t.Fatalf("status after break = %q, want broken", treaty.Status)
	}
	allowed, reason, err := l.CanDeclareWar("A", "B", treatyBase.Add(time.Hour))
	if err != nil {
		t.Fatalf("CanDeclareWar failed: %v", err)
	}
	if allowed || reason != impl.ReasonCooldown {
		t.Fatalf("war after break = %v/%q, want false/%q", allowed, reason, impl.ReasonCooldown)
	}
	count, err := l.Exhaustion("A")
	if err != nil {
		t.Fatalf("Exhaustion failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("exhaustion after break = %d, want 1", count)
	}
}

func TestBreakValidatesPartyAndState(t *testing.T) {
	l := newTreatyLedger()
	id := proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour, 10)
	if err := l.Break(string(id), "A", treatyBase); !errors.Is(err, impl.ErrInvalidState) {
		t.Fatalf("Break proposed treaty error = %v, want ErrInvalidState", err)
	}
	ratifyTreaty(t, l, id, "A", treatyBase)
	ratifyTreaty(t, l, id, "B", treatyBase)
	if err := l.Activate(string(id), treatyBase.Add(time.Minute)); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	if err := l.Break(string(id), "C", treatyBase.Add(2*time.Minute)); !errors.Is(err, impl.ErrNotParty) {
		t.Fatalf("outsider Break error = %v, want ErrNotParty", err)
	}
	if err := l.Break("missing", "A", treatyBase); !errors.Is(err, impl.ErrTreatyNotFound) {
		t.Fatalf("unknown Break error = %v, want ErrTreatyNotFound", err)
	}
}

func TestCanDeclareWarBlockedByActiveTreaty(t *testing.T) {
	l := newTreatyLedger()
	allowed, reason, err := l.CanDeclareWar("A", "B", treatyBase)
	if err != nil {
		t.Fatalf("initial CanDeclareWar failed: %v", err)
	}
	if !allowed || reason != impl.ReasonNone {
		t.Fatalf("initial war = %v/%q, want true/empty", allowed, reason)
	}
	activeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour)
	allowed, reason, err = l.CanDeclareWar("A", "B", treatyBase.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("CanDeclareWar failed: %v", err)
	}
	if allowed || reason != impl.ReasonActiveTreaty {
		t.Fatalf("war under treaty = %v/%q, want false/%q", allowed, reason, impl.ReasonActiveTreaty)
	}
	other, _, err := l.CanDeclareWar("A", "C", treatyBase)
	if err != nil {
		t.Fatalf("CanDeclareWar(A,C) failed: %v", err)
	}
	if !other {
		t.Fatalf("war against unrelated guild = false, want true")
	}
	if _, _, err := l.CanDeclareWar("A", "A", treatyBase); !errors.Is(err, impl.ErrInvalidParty) {
		t.Fatalf("self war error = %v, want ErrInvalidParty", err)
	}
}

func TestExpireSettlesOnceAndKeepsCooldown(t *testing.T) {
	l := newTreatyLedger()
	id := activeTreaty(t, l, "A", "B", impl.TreatyCeasefire, time.Hour)
	expired, err := l.Expire(treatyBase.Add(3 * time.Hour))
	if err != nil {
		t.Fatalf("Expire failed: %v", err)
	}
	if len(expired) != 1 || expired[0] != id {
		t.Fatalf("expired = %v, want [%s]", expired, id)
	}
	again, err := l.Expire(treatyBase.Add(4 * time.Hour))
	if err != nil {
		t.Fatalf("second Expire failed: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second Expire returned %v, want empty", again)
	}
	allowed, reason, err := l.CanDeclareWar("A", "B", treatyBase.Add(3*time.Hour))
	if err != nil {
		t.Fatalf("CanDeclareWar during cooldown failed: %v", err)
	}
	if allowed || reason != impl.ReasonCooldown {
		t.Fatalf("war during cooldown = %v/%q, want false/%q", allowed, reason, impl.ReasonCooldown)
	}
	allowed, reason, err = l.CanDeclareWar("A", "B", treatyBase.Add(10*time.Hour))
	if err != nil {
		t.Fatalf("CanDeclareWar after cooldown failed: %v", err)
	}
	if !allowed || reason != impl.ReasonNone {
		t.Fatalf("war after cooldown = %v/%q, want true/empty", allowed, reason)
	}
}

func TestExpireReturnsSortedIdentifiers(t *testing.T) {
	l := impl.NewTreatyLedger(2, time.Hour, 5)
	first := activeTreaty(t, l, "A", "B", impl.TreatyCeasefire, time.Hour)
	second := activeTreaty(t, l, "C", "D", impl.TreatyCeasefire, time.Hour)
	expired, err := l.Expire(treatyBase.Add(3 * time.Hour))
	if err != nil {
		t.Fatalf("Expire failed: %v", err)
	}
	if len(expired) != 2 {
		t.Fatalf("expired count = %d, want 2", len(expired))
	}
	if !(string(expired[0]) < string(expired[1])) {
		t.Fatalf("expired order = %v, want ascending", expired)
	}
	seen := map[impl.TreatyID]bool{expired[0]: true, expired[1]: true}
	if !seen[first] || !seen[second] {
		t.Fatalf("expired = %v, want both %s and %s", expired, first, second)
	}
}

func TestStatusListsOnlyInvolvedTreatiesInOrder(t *testing.T) {
	l := impl.NewTreatyLedger(3, time.Hour, 5)
	withB := proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, time.Hour, 1)
	withC := proposeTreaty(t, l, "A", "C", impl.TreatyDefense, time.Hour, 2)
	unrelated := proposeTreaty(t, l, "C", "D", impl.TreatyCeasefire, time.Hour, 3)
	list, err := l.Status("A")
	if err != nil {
		t.Fatalf("Status(A) failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("Status(A) length = %d, want 2", len(list))
	}
	if !(string(list[0].ID) < string(list[1].ID)) {
		t.Fatalf("Status(A) order = %v, want ascending", list)
	}
	for _, treaty := range list {
		if treaty.From != "A" && treaty.To != "A" {
			t.Fatalf("Status(A) returned unrelated treaty %+v", treaty)
		}
		if treaty.ID == unrelated {
			t.Fatalf("Status(A) returned unrelated treaty %s", unrelated)
		}
	}
	seen := map[impl.TreatyID]bool{list[0].ID: true, list[1].ID: true}
	if !seen[withB] || !seen[withC] {
		t.Fatalf("Status(A) = %v, want %s and %s", list, withB, withC)
	}
}

func TestSnapshotRestoreKeepsSignaturesCooldownAndReputation(t *testing.T) {
	l := impl.NewTreatyLedger(3, 4*time.Hour, 5)
	pending := proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour, 10)
	ratifyTreaty(t, l, pending, "A", treatyBase)
	broken := activeTreaty(t, l, "A", "C", impl.TreatyCeasefire, 4*time.Hour)
	beforeBreak, err := l.Reputation("A")
	if err != nil {
		t.Fatalf("Reputation(A) before break failed: %v", err)
	}
	if err := l.Break(string(broken), "A", treatyBase.Add(2*time.Hour)); err != nil {
		t.Fatalf("Break failed: %v", err)
	}
	payload, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	other := impl.NewTreatyLedger(1, time.Minute, 1)
	if err := other.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	reputation, err := other.Reputation("A")
	if err != nil {
		t.Fatalf("Reputation after restore failed: %v", err)
	}
	if reputation != beforeBreak-5 {
		t.Fatalf("restored reputation = %d, want %d", reputation, beforeBreak-5)
	}
	allowed, reason, err := other.CanDeclareWar("A", "C", treatyBase.Add(3*time.Hour))
	if err != nil {
		t.Fatalf("CanDeclareWar after restore failed: %v", err)
	}
	if allowed || reason != impl.ReasonCooldown {
		t.Fatalf("restored cooldown = %v/%q, want false/%q", allowed, reason, impl.ReasonCooldown)
	}
	if err := other.Activate(string(pending), treatyBase.Add(3*time.Hour)); !errors.Is(err, impl.ErrNotRatified) {
		t.Fatalf("Activate half-signed after restore error = %v, want ErrNotRatified", err)
	}
	ratifyTreaty(t, other, pending, "B", treatyBase.Add(3*time.Hour))
	if err := other.Activate(string(pending), treatyBase.Add(3*time.Hour)); err != nil {
		t.Fatalf("Activate after restore failed: %v", err)
	}
}

func TestRestoreRejectsCorruptPayloadAndKeepsTreaties(t *testing.T) {
	l := newTreatyLedger()
	id := proposeTreaty(t, l, "A", "B", impl.TreatyNonAggression, 2*time.Hour, 10)
	if err := l.Restore([]byte("garbage treaty payload")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("corrupt Restore error = %v, want ErrBadSnapshot", err)
	}
	list, err := l.Status("A")
	if err != nil {
		t.Fatalf("Status after failed restore failed: %v", err)
	}
	if len(list) != 1 || list[0].ID != id || list[0].Status != impl.TreatyProposed {
		t.Fatalf("treaties after failed restore = %+v, want the proposed treaty %s", list, id)
	}
}
