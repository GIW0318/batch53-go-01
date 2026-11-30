package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-vuln2-05"
)

func newProber() *impl.PaddingOracleProber {
	return impl.NewPaddingOracleProber(impl.ProberConfig{
		MaxProbesPerTarget: 64,
		MaxTargets:         8,
		MaxEvidence:        256,
		BaselineSamples:    3,
	})
}

func sampleCiphertext() []byte {
	ct := make([]byte, 16)
	for i := range ct {
		ct[i] = byte(i + 1)
	}
	return ct
}

func loadTarget(t *testing.T, p *impl.PaddingOracleProber, target string) {
	t.Helper()
	err := p.LoadProfile(impl.CipherProfile{Target: target, Entry: "direct", BlockSize: 8, Ciphertext: sampleCiphertext()})
	if err != nil {
		t.Fatalf("LoadProfile(%s) failed: %v", target, err)
	}
}

func toProbing(t *testing.T, p *impl.PaddingOracleProber, target string) {
	t.Helper()
	loadTarget(t, p, target)
	for i := 0; i < 3; i++ {
		if err := p.AddBaseline(target, impl.Response{Status: 200}); err != nil {
			t.Fatalf("AddBaseline(%s) failed: %v", target, err)
		}
	}
	if got := p.State(target); got != impl.OracleProbing {
		t.Fatalf("state = %q, want %q", got, impl.OracleProbing)
	}
}

func TestLoadProfileRejectsBadBlockSize(t *testing.T) {
	p := newProber()
	err := p.LoadProfile(impl.CipherProfile{Target: "login", Entry: "direct", BlockSize: 7, Ciphertext: sampleCiphertext()})
	if !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("LoadProfile error = %v, want ErrInvalidProfile", err)
	}
}

func TestLoadProfileRejectsUnalignedCiphertext(t *testing.T) {
	p := newProber()
	err := p.LoadProfile(impl.CipherProfile{Target: "login", Entry: "direct", BlockSize: 8, Ciphertext: make([]byte, 10)})
	if !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("LoadProfile error = %v, want ErrInvalidProfile", err)
	}
}

func TestLoadProfileRejectsDuplicateTarget(t *testing.T) {
	p := newProber()
	loadTarget(t, p, "login")

	err := p.LoadProfile(impl.CipherProfile{Target: "login", Entry: "proxy", BlockSize: 16, Ciphertext: make([]byte, 16)})
	if !errors.Is(err, impl.ErrDuplicateTarget) {
		t.Fatalf("duplicate LoadProfile error = %v, want ErrDuplicateTarget", err)
	}
}

func TestClassifyResponseMapsObservedResponses(t *testing.T) {
	p := newProber()

	cases := []struct {
		name string
		resp impl.Response
		want string
	}{
		{"ok", impl.Response{Status: 200, Body: "welcome"}, impl.ClassOK},
		{"padding", impl.Response{Status: 500, Body: "Padding error"}, impl.ClassPadding},
		{"decrypt", impl.Response{Status: 500, Body: "boom"}, impl.ClassDecrypt},
		{"blocked", impl.Response{Status: 403, Body: "denied"}, impl.ClassBlocked},
		{"unknown", impl.Response{Status: 418, Body: "teapot"}, impl.ClassUnknown},
	}
	for _, c := range cases {
		if got := p.ClassifyResponse(c.resp); got != c.want {
			t.Fatalf("%s class = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBaselineAdvancesAfterConfiguredSamples(t *testing.T) {
	p := impl.NewPaddingOracleProber(impl.ProberConfig{MaxProbesPerTarget: 64, MaxTargets: 8, MaxEvidence: 256, BaselineSamples: 2})
	loadTarget(t, p, "login")

	if err := p.AddBaseline("login", impl.Response{Status: 200}); err != nil {
		t.Fatalf("first AddBaseline failed: %v", err)
	}
	if got := p.State("login"); got != impl.OracleSampling {
		t.Fatalf("state after one sample = %q, want %q", got, impl.OracleSampling)
	}
	if err := p.AddBaseline("login", impl.Response{Status: 200}); err != nil {
		t.Fatalf("second AddBaseline failed: %v", err)
	}
	if got := p.State("login"); got != impl.OracleProbing {
		t.Fatalf("state after two samples = %q, want %q", got, impl.OracleProbing)
	}
}

func TestProbeRequiresProbingState(t *testing.T) {
	p := newProber()
	loadTarget(t, p, "login")

	if _, err := p.ProbeByte("login", 0, 1, impl.Response{Status: 200}); !errors.Is(err, impl.ErrNotProbing) {
		t.Fatalf("ProbeByte error = %v, want ErrNotProbing", err)
	}
}

func TestProbeRecordsCountedTrialAndEvidence(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")

	res, err := p.ProbeByte("login", 0, 1, impl.Response{Status: 200, Body: "welcome"})
	if err != nil {
		t.Fatalf("ProbeByte failed: %v", err)
	}
	if !res.Counted || res.Class != impl.ClassOK || res.Trial != 1 {
		t.Fatalf("probe result = %+v, want counted ok trial=1", res)
	}
	evidence := p.Evidence("login")
	if len(evidence) != 1 {
		t.Fatalf("evidence = %+v, want one entry", evidence)
	}
	entry := evidence[0]
	if entry.Target != "login" || entry.Entry != "direct" || entry.Block != 0 || entry.Guess != 1 || entry.Class != impl.ClassOK || entry.Trial != 1 {
		t.Fatalf("evidence entry = %+v, want full binding", entry)
	}
}

func TestProbeRejectsBlockOutOfRange(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")

	if _, err := p.ProbeByte("login", 2, 1, impl.Response{Status: 200}); !errors.Is(err, impl.ErrInvalidBlock) {
		t.Fatalf("ProbeByte error = %v, want ErrInvalidBlock", err)
	}
}

func TestProbeStopsAtBudget(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")
	if err := p.SetBudget("login", 2); err != nil {
		t.Fatalf("SetBudget failed: %v", err)
	}
	if _, err := p.ProbeByte("login", 0, 1, impl.Response{Status: 200}); err != nil {
		t.Fatalf("first probe failed: %v", err)
	}
	if _, err := p.ProbeByte("login", 0, 2, impl.Response{Status: 200}); err != nil {
		t.Fatalf("second probe failed: %v", err)
	}
	if _, err := p.ProbeByte("login", 0, 3, impl.Response{Status: 200}); !errors.Is(err, impl.ErrProbeBudget) {
		t.Fatalf("third probe error = %v, want ErrProbeBudget", err)
	}
}

func TestConfirmDetectsReproduciblePaddingDifference(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")
	for i := 0; i < 2; i++ {
		if _, err := p.ProbeByte("login", 0, 1, impl.Response{Status: 500, Body: "padding error"}); err != nil {
			t.Fatalf("padding probe failed: %v", err)
		}
	}

	result, err := p.Confirm("login")
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if !result.Confirmed || result.State != impl.OracleConfirmed {
		t.Fatalf("confirm = %+v, want confirmed", result)
	}
	if len(result.Guesses) != 1 || result.Guesses[0] != 1 {
		t.Fatalf("guesses = %v, want [1]", result.Guesses)
	}
	if got := p.State("login"); got != impl.OracleConfirmed {
		t.Fatalf("state = %q, want %q", got, impl.OracleConfirmed)
	}
}

func TestConfirmRequiresReproducibility(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")
	if _, err := p.ProbeByte("login", 0, 1, impl.Response{Status: 500, Body: "padding error"}); err != nil {
		t.Fatalf("padding probe failed: %v", err)
	}

	result, err := p.Confirm("login")
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if result.Confirmed {
		t.Fatalf("single trial confirmed: %+v", result)
	}
	if result.State != impl.OracleProbing || result.Reason != "not_reproducible" {
		t.Fatalf("confirm = %+v, want probing with not_reproducible", result)
	}
}

func TestConfirmExcludesCleanTarget(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")
	for guess := 1; guess <= 4; guess++ {
		if _, err := p.ProbeByte("login", 0, byte(guess), impl.Response{Status: 200}); err != nil {
			t.Fatalf("clean probe failed: %v", err)
		}
	}

	result, err := p.Confirm("login")
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if result.Confirmed || result.State != impl.OracleExcluded {
		t.Fatalf("confirm = %+v, want excluded", result)
	}
	if result.Reason != "no_difference" {
		t.Fatalf("reason = %q, want no_difference", result.Reason)
	}
	if got := p.State("login"); got != impl.OracleExcluded {
		t.Fatalf("state = %q, want %q", got, impl.OracleExcluded)
	}
}

func TestEvidenceIsOrderedByTrial(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")
	responses := []impl.Response{
		{Status: 200},
		{Status: 500, Body: "padding error"},
		{Status: 500, Body: "boom"},
		{Status: 200},
	}
	for i, resp := range responses {
		if _, err := p.ProbeByte("login", 0, byte(i+1), resp); err != nil {
			t.Fatalf("probe %d failed: %v", i, err)
		}
	}

	evidence := p.Evidence("login")
	if len(evidence) != 4 {
		t.Fatalf("evidence length = %d, want 4", len(evidence))
	}
	for i, entry := range evidence {
		if entry.Trial != i+1 {
			t.Fatalf("evidence[%d].Trial = %d, want %d", i, entry.Trial, i+1)
		}
		if entry.Guess != i+1 {
			t.Fatalf("evidence[%d].Guess = %d, want %d", i, entry.Guess, i+1)
		}
	}
}

func TestSnapshotRestoreKeepsProbingStateAndEvidence(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")
	if _, err := p.ProbeByte("login", 0, 1, impl.Response{Status: 200}); err != nil {
		t.Fatalf("first probe failed: %v", err)
	}
	if _, err := p.ProbeByte("login", 0, 2, impl.Response{Status: 200}); err != nil {
		t.Fatalf("second probe failed: %v", err)
	}

	data, err := p.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newProber()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.State("login"); got != impl.OracleProbing {
		t.Fatalf("restored state = %q, want %q", got, impl.OracleProbing)
	}
	if len(restored.Evidence("login")) != 2 {
		t.Fatalf("restored evidence = %+v, want 2 entries", restored.Evidence("login"))
	}
	for i := 0; i < 2; i++ {
		if _, err := restored.ProbeByte("login", 0, 5, impl.Response{Status: 500, Body: "padding error"}); err != nil {
			t.Fatalf("restored probe failed: %v", err)
		}
	}
	result, err := restored.Confirm("login")
	if err != nil {
		t.Fatalf("restored Confirm failed: %v", err)
	}
	if !result.Confirmed {
		t.Fatalf("restored confirm = %+v, want confirmed", result)
	}
}

func TestConcurrentProbesRecordEachTrialOnce(t *testing.T) {
	p := newProber()
	toProbing(t, p, "login")

	const workers = 8
	const perWorker = 4
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				if _, err := p.ProbeByte("login", 0, byte(worker*perWorker+j), impl.Response{Status: 200}); err != nil {
					t.Errorf("concurrent probe failed: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()

	evidence := p.Evidence("login")
	if len(evidence) != workers*perWorker {
		t.Fatalf("evidence length = %d, want %d", len(evidence), workers*perWorker)
	}
	seen := make(map[int]bool, len(evidence))
	for _, entry := range evidence {
		if seen[entry.Trial] {
			t.Fatalf("trial %d recorded twice", entry.Trial)
		}
		seen[entry.Trial] = true
	}
	for trial := 1; trial <= workers*perWorker; trial++ {
		if !seen[trial] {
			t.Fatalf("trial %d missing from evidence", trial)
		}
	}
}
