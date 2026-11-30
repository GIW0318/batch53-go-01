package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-auth-03"
)

var keyBase = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func newCustodian(cfg impl.CustodianConfig) *impl.AgentKeyCustodian {
	c := impl.NewAgentKeyCustodian(cfg)
	c.SetNow(keyBase)
	return c
}

func validKey(id string, targets ...string) impl.KeySpec {
	return impl.KeySpec{
		ID:        id,
		Targets:   targets,
		NotBefore: keyBase.Add(-time.Hour),
		NotAfter:  keyBase.Add(24 * time.Hour),
	}
}

func mustLoadKey(t *testing.T, c *impl.AgentKeyCustodian, spec impl.KeySpec) {
	t.Helper()
	if err := c.LoadKey(spec); err != nil {
		t.Fatalf("LoadKey(%s) failed: %v", spec.ID, err)
	}
}

func mustSubmit(t *testing.T, c *impl.AgentKeyCustodian, req impl.SignRequest) impl.SignDecision {
	t.Helper()
	d, err := c.Submit(req)
	if err != nil {
		t.Fatalf("Submit(%s) failed: %v", req.RequestID, err)
	}
	return d
}

func TestLoadKeyValidationAndLimits(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{MaxKeys: 2})

	blank := validKey(" ", "api:443")
	if err := c.LoadKey(blank); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank id error = %v, want ErrInvalidKey", err)
	}
	noTargets := validKey("k1")
	if err := c.LoadKey(noTargets); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("empty targets error = %v, want ErrInvalidKey", err)
	}
	blankTarget := validKey("k1", " ")
	if err := c.LoadKey(blankTarget); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank target error = %v, want ErrInvalidKey", err)
	}
	backwards := validKey("k1", "api:443")
	backwards.NotAfter = backwards.NotBefore.Add(-time.Minute)
	if err := c.LoadKey(backwards); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("backwards lifetime error = %v, want ErrInvalidKey", err)
	}

	mustLoadKey(t, c, validKey("k1", "api:443"))
	if err := c.LoadKey(validKey("k1", "api:443")); !errors.Is(err, impl.ErrDuplicateKey) {
		t.Fatalf("duplicate key error = %v, want ErrDuplicateKey", err)
	}
	mustLoadKey(t, c, validKey("k2", "db:5432"))
	if err := c.LoadKey(validKey("k3", "mail:993")); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("key limit error = %v, want ErrKeyLimit", err)
	}
}

func TestKeysReportStateAndCounts(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	mustLoadKey(t, c, validKey("active", "api:443"))

	expired := validKey("expired", "api:443")
	expired.NotBefore = keyBase.Add(-2 * time.Hour)
	expired.NotAfter = keyBase.Add(-time.Hour)
	mustLoadKey(t, c, expired)

	future := validKey("future", "api:443")
	future.NotBefore = keyBase.Add(time.Hour)
	future.NotAfter = keyBase.Add(2 * time.Hour)
	mustLoadKey(t, c, future)

	keys := c.Keys()
	if len(keys) != 3 {
		t.Fatalf("Keys length = %d, want 3", len(keys))
	}
	states := map[string]string{}
	signs := map[string]int{}
	for _, k := range keys {
		states[k.ID] = k.State
		signs[k.ID] = k.Signs
	}
	if states["active"] != impl.KeyStateActive || states["expired"] != impl.KeyStateExpired || states["future"] != impl.KeyStateNotYetValid {
		t.Fatalf("states = %+v", states)
	}
	for id, n := range signs {
		if n != 0 {
			t.Fatalf("key %s signs = %d, want 0", id, n)
		}
	}
}

func TestSubmitSignsImmediately(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	mustLoadKey(t, c, validKey("k1", "api:443"))

	d := mustSubmit(t, c, impl.SignRequest{
		RequestID: "r1",
		KeyID:     "k1",
		Target:    "api:443",
		Payload:   "hello",
	})
	if d.State != impl.SignSigned || d.Signature == "" {
		t.Fatalf("decision = %+v", d)
	}
	if d.RequestID != "r1" || d.KeyID != "k1" {
		t.Fatalf("decision binding = %+v", d)
	}
	if n, err := c.SignCount("k1"); err != nil || n != 1 {
		t.Fatalf("SignCount = %d, %v, want 1", n, err)
	}
	if pending := c.Pending(); len(pending) != 0 {
		t.Fatalf("Pending = %+v, want empty", pending)
	}
	keys := c.Keys()
	if len(keys) != 1 || keys[0].Signs != 1 {
		t.Fatalf("Keys = %+v", keys)
	}
}

func TestSubmitRejectsInvalidKeyStates(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	req := impl.SignRequest{RequestID: "r1", KeyID: "missing", Target: "api:443", Payload: "p"}
	if _, err := c.Submit(req); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("missing key error = %v, want ErrKeyNotFound", err)
	}

	expired := validKey("expired", "api:443")
	expired.NotBefore = keyBase.Add(-2 * time.Hour)
	expired.NotAfter = keyBase.Add(-time.Hour)
	mustLoadKey(t, c, expired)
	req = impl.SignRequest{RequestID: "expired", KeyID: "expired", Target: "api:443", Payload: "p"}
	if _, err := c.Submit(req); !errors.Is(err, impl.ErrKeyExpired) {
		t.Fatalf("expired key error = %v, want ErrKeyExpired", err)
	}

	future := validKey("future", "api:443")
	future.NotBefore = keyBase.Add(time.Hour)
	future.NotAfter = keyBase.Add(2 * time.Hour)
	mustLoadKey(t, c, future)
	req = impl.SignRequest{RequestID: "future", KeyID: "future", Target: "api:443", Payload: "p"}
	if _, err := c.Submit(req); !errors.Is(err, impl.ErrKeyNotYetValid) {
		t.Fatalf("future key error = %v, want ErrKeyNotYetValid", err)
	}

	mustLoadKey(t, c, validKey("revoked", "api:443"))
	if err := c.RevokeKey("revoked"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	req = impl.SignRequest{RequestID: "revoked", KeyID: "revoked", Target: "api:443", Payload: "p"}
	if _, err := c.Submit(req); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("revoked key error = %v, want ErrKeyRevoked", err)
	}
}

func TestSubmitRequiresExactTargetMatch(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	mustLoadKey(t, c, validKey("k1", "db:5432"))

	for _, target := range []string{"db", "DB:5432", "db:5432/path"} {
		req := impl.SignRequest{RequestID: "r-" + target, KeyID: "k1", Target: target, Payload: "p"}
		if _, err := c.Submit(req); !errors.Is(err, impl.ErrTargetMismatch) {
			t.Fatalf("target %q error = %v, want ErrTargetMismatch", target, err)
		}
	}
}

func TestConfirmationFlow(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{ConfirmWindow: 3 * time.Minute})
	spec := validKey("k1", "api:443")
	spec.RequiresConfirmation = true
	mustLoadKey(t, c, spec)

	d := mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"})
	if d.State != impl.SignPending || d.Signature != "" {
		t.Fatalf("pending decision = %+v", d)
	}
	pending := c.Pending()
	if len(pending) != 1 || pending[0].RequestID != "r1" {
		t.Fatalf("Pending = %+v", pending)
	}
	if !pending[0].Deadline.Equal(keyBase.Add(3 * time.Minute)) {
		t.Fatalf("deadline = %v, want %v", pending[0].Deadline, keyBase.Add(3*time.Minute))
	}
	if n, err := c.SignCount("k1"); err != nil || n != 0 {
		t.Fatalf("SignCount before confirm = %d, %v", n, err)
	}

	confirmed, err := c.Confirm("r1")
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if confirmed.State != impl.SignSigned || confirmed.Signature == "" {
		t.Fatalf("confirmed decision = %+v", confirmed)
	}
	if n, err := c.SignCount("k1"); err != nil || n != 1 {
		t.Fatalf("SignCount after confirm = %d, %v, want 1", n, err)
	}
	if _, err := c.Confirm("r1"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("second confirm error = %v, want ErrNotPending", err)
	}
}

func TestConfirmAfterWindowExpires(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{ConfirmWindow: 2 * time.Minute})
	spec := validKey("k1", "api:443")
	spec.RequiresConfirmation = true
	mustLoadKey(t, c, spec)
	mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"})

	c.SetNow(keyBase.Add(2*time.Minute + time.Second))
	d, err := c.Confirm("r1")
	if !errors.Is(err, impl.ErrConfirmWindowClosed) {
		t.Fatalf("late confirm error = %v, want ErrConfirmWindowClosed", err)
	}
	if d.State != impl.SignExpired {
		t.Fatalf("late decision = %+v, want expired", d)
	}
	if n, err := c.SignCount("k1"); err != nil || n != 0 {
		t.Fatalf("SignCount after expiry = %d, %v, want 0", n, err)
	}
}

func TestDenyPendingRequest(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	spec := validKey("k1", "api:443")
	spec.RequiresConfirmation = true
	mustLoadKey(t, c, spec)
	mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"})

	d, err := c.Deny("r1", "operator rejected")
	if err != nil {
		t.Fatalf("Deny failed: %v", err)
	}
	if d.State != impl.SignDenied || d.Reason != "operator rejected" {
		t.Fatalf("denied decision = %+v", d)
	}
	if n, err := c.SignCount("k1"); err != nil || n != 0 {
		t.Fatalf("SignCount after deny = %d, %v, want 0", n, err)
	}
	if _, err := c.Confirm("r1"); !errors.Is(err, impl.ErrNotPending) {
		t.Fatalf("confirm after deny error = %v, want ErrNotPending", err)
	}
}

func TestSubmitSameRequestIsIdempotent(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	mustLoadKey(t, c, validKey("k1", "api:443"))
	req := impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"}

	first := mustSubmit(t, c, req)
	second := mustSubmit(t, c, req)
	if first.State != impl.SignSigned || second.State != impl.SignSigned {
		t.Fatalf("decisions = %+v / %+v", first, second)
	}
	if first.Signature != second.Signature {
		t.Fatalf("signatures differ: %q vs %q", first.Signature, second.Signature)
	}
	if n, err := c.SignCount("k1"); err != nil || n != 1 {
		t.Fatalf("SignCount = %d, %v, want 1", n, err)
	}
}

func TestDuplicateRequestIDWithDifferentContent(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	mustLoadKey(t, c, validKey("k1", "api:443"))
	mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "first"})

	changed := impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "second"}
	if _, err := c.Submit(changed); !errors.Is(err, impl.ErrDuplicateRequest) {
		t.Fatalf("changed payload error = %v, want ErrDuplicateRequest", err)
	}
}

func TestSignLimitEnforced(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{MaxSignsPerKey: 2})
	mustLoadKey(t, c, validKey("k1", "api:443"))
	mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"})
	mustSubmit(t, c, impl.SignRequest{RequestID: "r2", KeyID: "k1", Target: "api:443", Payload: "p"})

	if _, err := c.Submit(impl.SignRequest{RequestID: "r3", KeyID: "k1", Target: "api:443", Payload: "p"}); !errors.Is(err, impl.ErrSignLimit) {
		t.Fatalf("third sign error = %v, want ErrSignLimit", err)
	}
	if n, err := c.SignCount("k1"); err != nil || n != 2 {
		t.Fatalf("SignCount = %d, %v, want 2", n, err)
	}
}

func TestPendingLimitEnforced(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{MaxPending: 1})
	spec := validKey("k1", "api:443")
	spec.RequiresConfirmation = true
	mustLoadKey(t, c, spec)
	mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"})

	if _, err := c.Submit(impl.SignRequest{RequestID: "r2", KeyID: "k1", Target: "api:443", Payload: "p"}); !errors.Is(err, impl.ErrPendingLimit) {
		t.Fatalf("second pending error = %v, want ErrPendingLimit", err)
	}
	if got := len(c.Pending()); got != 1 {
		t.Fatalf("Pending length = %d, want 1", got)
	}
}

func TestRevokeKeyBlocksFutureSigning(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	mustLoadKey(t, c, validKey("k1", "api:443"))
	mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"})

	if err := c.RevokeKey("k1"); err != nil {
		t.Fatalf("RevokeKey failed: %v", err)
	}
	keys := c.Keys()
	if len(keys) != 1 || keys[0].State != impl.KeyStateRevoked {
		t.Fatalf("Keys after revoke = %+v", keys)
	}
	if _, err := c.Submit(impl.SignRequest{RequestID: "r2", KeyID: "k1", Target: "api:443", Payload: "p"}); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("submit after revoke error = %v, want ErrKeyRevoked", err)
	}
	if err := c.RevokeKey("k1"); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("second revoke error = %v, want ErrKeyRevoked", err)
	}
	if n, err := c.SignCount("k1"); err != nil || n != 1 {
		t.Fatalf("SignCount after revoke = %d, %v, want 1", n, err)
	}
}

func TestSnapshotRestoreKeepsPendingAndCounts(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{ConfirmWindow: time.Minute})
	mustLoadKey(t, c, validKey("immediate", "api:443"))
	mustSubmit(t, c, impl.SignRequest{RequestID: "r1", KeyID: "immediate", Target: "api:443", Payload: "p"})

	confirming := validKey("confirming", "db:5432")
	confirming.RequiresConfirmation = true
	mustLoadKey(t, c, confirming)
	mustSubmit(t, c, impl.SignRequest{RequestID: "r2", KeyID: "confirming", Target: "db:5432", Payload: "p"})

	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newCustodian(impl.CustodianConfig{ConfirmWindow: time.Minute})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if n, err := restored.SignCount("immediate"); err != nil || n != 1 {
		t.Fatalf("restored count = %d, %v, want 1", n, err)
	}
	pending := restored.Pending()
	if len(pending) != 1 || pending[0].RequestID != "r2" {
		t.Fatalf("restored pending = %+v", pending)
	}

	if err := restored.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad payload error = %v, want ErrBadSnapshot", err)
	}
	if got := len(restored.Pending()); got != 1 {
		t.Fatalf("bad restore damaged pending, length %d", got)
	}

	d, err := restored.Confirm("r2")
	if err != nil || d.State != impl.SignSigned || d.Signature == "" {
		t.Fatalf("confirm after restore = %+v, %v", d, err)
	}
}

func TestConcurrentSubmitSameRequest(t *testing.T) {
	c := newCustodian(impl.CustodianConfig{})
	mustLoadKey(t, c, validKey("k1", "api:443"))
	req := impl.SignRequest{RequestID: "r1", KeyID: "k1", Target: "api:443", Payload: "p"}

	const workers = 8
	var wg sync.WaitGroup
	decisions := make([]impl.SignDecision, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			decisions[idx], errs[idx] = c.Submit(req)
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if decisions[i].State != impl.SignSigned || decisions[i].Signature == "" {
			t.Fatalf("worker %d decision = %+v", i, decisions[i])
		}
		if decisions[i].Signature != decisions[0].Signature {
			t.Fatalf("worker %d signature = %q, want %q", i, decisions[i].Signature, decisions[0].Signature)
		}
	}
	if n, err := c.SignCount("k1"); err != nil || n != 1 {
		t.Fatalf("SignCount = %d, %v, want 1", n, err)
	}
}
