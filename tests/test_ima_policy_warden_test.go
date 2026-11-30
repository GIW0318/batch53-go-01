package task

import (
	"errors"
	"strings"
	"testing"

	impl "gsb/batch53-go-safety-sys-04"
)

func imaConfig() impl.ImaConfig {
	return impl.ImaConfig{
		MaxRules:         16,
		MaxLogEntries:    256,
		MaxEntryBytes:    512,
		MaxSnapshotBytes: 64 * 1024,
	}
}

func newIma(t *testing.T) *impl.ImaPolicyWarden {
	t.Helper()
	return impl.NewImaPolicyWarden(imaConfig())
}

func digestOf(ch byte) string {
	return strings.Repeat(string(rune(ch)), 64)
}

func measure(id string, priority int, prefix string, owner int) impl.Rule {
	return impl.Rule{ID: id, Priority: priority, Action: impl.ActionMeasure, PathPrefix: prefix, Owner: owner}
}

func dontMeasure(id string, priority int, prefix string, owner int) impl.Rule {
	return impl.Rule{ID: id, Priority: priority, Action: impl.ActionDontMeasure, PathPrefix: prefix, Owner: owner}
}

func TestLoadRulesValidatesAndKeepsOldPolicy(t *testing.T) {
	w := newIma(t)

	if err := w.LoadRules([]impl.Rule{{ID: "bad", Priority: 10, Action: impl.Action("allow"), PathPrefix: "/x", Owner: -1}}); !errors.Is(err, impl.ErrInvalidAction) {
		t.Fatalf("invalid action error = %v, want ErrInvalidAction", err)
	}
	if err := w.LoadRules([]impl.Rule{{ID: "bad", Priority: 101, Action: impl.ActionMeasure, PathPrefix: "/x", Owner: -1}}); !errors.Is(err, impl.ErrInvalidPriority) {
		t.Fatalf("invalid priority error = %v, want ErrInvalidPriority", err)
	}
	if err := w.LoadRules([]impl.Rule{{ID: "bad", Priority: 10, Action: impl.ActionMeasure, PathPrefix: "x", Owner: -1}}); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("invalid path error = %v, want ErrInvalidPath", err)
	}
	if err := w.LoadRules([]impl.Rule{measure("dup", 10, "/x", -1), measure("dup", 20, "/y", -1)}); !errors.Is(err, impl.ErrRuleExists) {
		t.Fatalf("duplicate rule error = %v, want ErrRuleExists", err)
	}
	if err := w.LoadRules([]impl.Rule{{ID: "bad", Priority: 10, Action: impl.ActionMeasure, PathPrefix: "/x", Owner: -2}}); !errors.Is(err, impl.ErrInvalidOwner) {
		t.Fatalf("invalid owner error = %v, want ErrInvalidOwner", err)
	}
	many := make([]impl.Rule, 17)
	for i := range many {
		many[i] = measure("r"+string(rune('a'+i)), 10, "/x", -1)
	}
	if err := w.LoadRules(many); !errors.Is(err, impl.ErrTooManyRules) {
		t.Fatalf("too many rules error = %v, want ErrTooManyRules", err)
	}

	if err := w.LoadRules([]impl.Rule{measure("keep", 10, "/etc/secure", -1)}); err != nil {
		t.Fatalf("valid load failed: %v", err)
	}
	if err := w.LoadRules([]impl.Rule{{ID: "broken", Priority: 10, Action: impl.Action("x"), PathPrefix: "/x", Owner: -1}}); err == nil {
		t.Fatal("invalid reload unexpectedly succeeded")
	}
	match, err := w.MatchRule("/etc/secure/passwd", 0)
	if err != nil {
		t.Fatalf("MatchRule failed: %v", err)
	}
	if match.RuleID != "keep" || match.Action != impl.ActionMeasure {
		t.Fatalf("policy after failed reload = %+v, want keep/measure", match)
	}
}

func TestMatchRulePathBoundaryAndOwner(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{measure("bin", 10, "/usr/bin", 7)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}

	cases := []struct {
		path  string
		owner int
		want  string
	}{
		{"/usr/bin/ls", 7, "bin"},
		{"/usr/bin", 7, "bin"},
		{"/usr/binx/ls", 7, ""},
		{"/usr/bin2", 7, ""},
		{"/usr/bin/ls", 8, ""},
	}
	for _, c := range cases {
		got, err := w.MatchRule(c.path, c.owner)
		if err != nil {
			t.Fatalf("MatchRule(%s,%d) failed: %v", c.path, c.owner, err)
		}
		if got.RuleID != c.want {
			t.Fatalf("MatchRule(%s,%d) rule = %q, want %q", c.path, c.owner, got.RuleID, c.want)
		}
		if c.want == "" && got.Action != impl.ActionDontMeasure {
			t.Fatalf("no-match action = %s, want dont_measure", got.Action)
		}
	}
}

func TestMatchRuleDefaultIsDontMeasure(t *testing.T) {
	w := newIma(t)
	match, err := w.MatchRule("/var/tmp/file", -1)
	if err != nil {
		t.Fatalf("MatchRule failed: %v", err)
	}
	if match.RuleID != "" || match.Action != impl.ActionDontMeasure || match.Reason != impl.MatchReasonDefault || match.Priority != 0 {
		t.Fatalf("default match = %+v", match)
	}
}

func TestMatchRuleHigherPriorityWins(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{
		measure("low", 10, "/usr/bin", -1),
		measure("high", 50, "/usr/bin", -1),
	}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	match, err := w.MatchRule("/usr/bin/tool", 0)
	if err != nil {
		t.Fatalf("MatchRule failed: %v", err)
	}
	if match.RuleID != "high" || match.Priority != 50 || match.Reason != impl.MatchReasonRule {
		t.Fatalf("priority match = %+v, want high/50", match)
	}
}

func TestMatchRuleEqualPriorityKeepsLoadOrder(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{
		measure("first", 20, "/usr/bin", -1),
		measure("second", 20, "/usr/bin", -1),
	}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	match, err := w.MatchRule("/usr/bin/tool", 0)
	if err != nil {
		t.Fatalf("MatchRule failed: %v", err)
	}
	if match.RuleID != "first" {
		t.Fatalf("equal priority winner = %q, want first", match.RuleID)
	}
}

func TestRecordMeasurementRejectsDontMeasure(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{dontMeasure("skip", 10, "/tmp", -1)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}

	if _, err := w.RecordMeasurement("/tmp/file", digestOf('a'), 0); !errors.Is(err, impl.ErrNotMeasured) {
		t.Fatalf("dont_measure recording error = %v, want ErrNotMeasured", err)
	}
	if got := len(w.LogEntries()); got != 0 {
		t.Fatalf("log length = %d, want 0", got)
	}
}

func TestRecordMeasurementAppendsChainedLog(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{measure("all", 10, "/", -1)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}

	first, err := w.RecordMeasurement("/etc/passwd", digestOf('a'), 0)
	if err != nil {
		t.Fatalf("first measurement failed: %v", err)
	}
	if first.Seq != 1 || first.PrevDigest != "" || first.KeyID != "k1" || first.Digest != digestOf('a') {
		t.Fatalf("first entry = %+v", first)
	}
	second, err := w.RecordMeasurement("/etc/hosts", digestOf('b'), 0)
	if err != nil {
		t.Fatalf("second measurement failed: %v", err)
	}
	if second.Seq != 2 || second.PrevDigest != digestOf('a') {
		t.Fatalf("second entry = %+v, want seq 2 prev %s", second, digestOf('a'))
	}
	entries := w.LogEntries()
	if len(entries) != 2 || entries[1].Path != "/etc/hosts" {
		t.Fatalf("log entries = %+v", entries)
	}
	if err := w.VerifyLog(); err != nil {
		t.Fatalf("VerifyLog failed: %v", err)
	}
}

func TestRecordMeasurementRequiresCurrentKey(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{measure("all", 10, "/", -1)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if _, err := w.RecordMeasurement("/etc/passwd", digestOf('a'), 0); !errors.Is(err, impl.ErrNoKey) {
		t.Fatalf("missing key error = %v, want ErrNoKey", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	if _, err := w.RecordMeasurement("/etc/passwd", digestOf('a'), 0); err != nil {
		t.Fatalf("recording after key registration failed: %v", err)
	}
}

func TestRecordMeasurementLogCap(t *testing.T) {
	cfg := imaConfig()
	cfg.MaxLogEntries = 2
	w := impl.NewImaPolicyWarden(cfg)
	if err := w.LoadRules([]impl.Rule{measure("all", 10, "/", -1)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := w.RecordMeasurement("/f"+string(rune('0'+i)), digestOf('a'), 0); err != nil {
			t.Fatalf("measurement %d failed: %v", i, err)
		}
	}
	if _, err := w.RecordMeasurement("/f3", digestOf('a'), 0); !errors.Is(err, impl.ErrLogFull) {
		t.Fatalf("over cap error = %v, want ErrLogFull", err)
	}
	if got := len(w.LogEntries()); got != 2 {
		t.Fatalf("log length = %d, want 2", got)
	}
}

func TestRecordMeasurementEntryLimits(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{measure("all", 10, "/", -1)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}

	longPath := "/" + strings.Repeat("a", 600)
	if _, err := w.RecordMeasurement(longPath, digestOf('a'), 0); !errors.Is(err, impl.ErrEntryTooLarge) {
		t.Fatalf("oversized entry error = %v, want ErrEntryTooLarge", err)
	}
	if _, err := w.RecordMeasurement("/etc/passwd", "zz", 0); !errors.Is(err, impl.ErrInvalidDigest) {
		t.Fatalf("bad digest error = %v, want ErrInvalidDigest", err)
	}
	if _, err := w.RecordMeasurement("relative", digestOf('a'), 0); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("relative path error = %v, want ErrInvalidPath", err)
	}
	if _, err := w.RecordMeasurement("/etc/passwd", digestOf('a'), -2); !errors.Is(err, impl.ErrInvalidOwner) {
		t.Fatalf("invalid owner error = %v, want ErrInvalidOwner", err)
	}
}

func TestAppendLogValidatesSequenceAndChain(t *testing.T) {
	w := newIma(t)
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}

	entry := impl.LogEntry{Seq: 1, Path: "/etc/passwd", Digest: digestOf('a'), Owner: 0, KeyID: "k1", PrevDigest: ""}
	appended, err := w.AppendLog(entry)
	if err != nil {
		t.Fatalf("first AppendLog failed: %v", err)
	}
	if appended.Seq != 1 || appended.PrevDigest != "" {
		t.Fatalf("appended entry = %+v", appended)
	}

	badSeq := impl.LogEntry{Seq: 3, Path: "/etc/hosts", Digest: digestOf('b'), Owner: 0, KeyID: "k1", PrevDigest: digestOf('a')}
	if _, err := w.AppendLog(badSeq); !errors.Is(err, impl.ErrLogSequence) {
		t.Fatalf("bad sequence error = %v, want ErrLogSequence", err)
	}
	badChain := impl.LogEntry{Seq: 2, Path: "/etc/hosts", Digest: digestOf('b'), Owner: 0, KeyID: "k1", PrevDigest: digestOf('c')}
	if _, err := w.AppendLog(badChain); !errors.Is(err, impl.ErrLogChainBroken) {
		t.Fatalf("bad chain error = %v, want ErrLogChainBroken", err)
	}
	good := impl.LogEntry{Seq: 2, Path: "/etc/hosts", Digest: digestOf('b'), Owner: 0, KeyID: "k1", PrevDigest: digestOf('a')}
	if _, err := w.AppendLog(good); err != nil {
		t.Fatalf("second valid AppendLog failed: %v", err)
	}
	if err := w.VerifyLog(); err != nil {
		t.Fatalf("VerifyLog failed: %v", err)
	}
}

func TestAppendLogRequiresKnownKey(t *testing.T) {
	w := newIma(t)
	ghost := impl.LogEntry{Seq: 1, Path: "/etc/passwd", Digest: digestOf('a'), Owner: 0, KeyID: "ghost"}
	if _, err := w.AppendLog(ghost); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown key error = %v, want ErrKeyNotFound", err)
	}
	blank := impl.LogEntry{Seq: 1, Path: "/etc/passwd", Digest: digestOf('a'), Owner: 0, KeyID: " "}
	if _, err := w.AppendLog(blank); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("blank key error = %v, want ErrKeyNotFound", err)
	}
	if got := len(w.LogEntries()); got != 0 {
		t.Fatalf("log length = %d, want 0", got)
	}
}

func TestRotateKeyKeepsHistoricalEntries(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{measure("all", 10, "/", -1)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if err := w.RegisterKey(""); !errors.Is(err, impl.ErrKeyRequired) {
		t.Fatalf("blank key registration error = %v, want ErrKeyRequired", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey(k1) failed: %v", err)
	}
	if err := w.RegisterKey("k1"); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
	first, err := w.RecordMeasurement("/a", digestOf('a'), 0)
	if err != nil {
		t.Fatalf("first measurement failed: %v", err)
	}
	if err := w.RegisterKey("k2"); err != nil {
		t.Fatalf("RegisterKey(k2) failed: %v", err)
	}
	if err := w.RotateKey("ghost"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("rotate unknown key error = %v, want ErrKeyNotFound", err)
	}
	if err := w.RotateKey("k2"); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	second, err := w.RecordMeasurement("/b", digestOf('b'), 0)
	if err != nil {
		t.Fatalf("second measurement failed: %v", err)
	}
	if first.KeyID != "k1" || second.KeyID != "k2" {
		t.Fatalf("entry keys = %q/%q, want k1/k2", first.KeyID, second.KeyID)
	}
	if err := w.VerifyLog(); err != nil {
		t.Fatalf("VerifyLog after rotation failed: %v", err)
	}
}

func TestEvaluateVerdicts(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{
		measure("etc", 20, "/etc", -1),
		dontMeasure("tmp", 20, "/tmp", -1),
	}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	entry, err := w.RecordMeasurement("/etc/passwd", digestOf('a'), 0)
	if err != nil {
		t.Fatalf("RecordMeasurement failed: %v", err)
	}

	pass, err := w.Evaluate("/etc/passwd", 0, digestOf('a'))
	if err != nil {
		t.Fatalf("Evaluate pass failed: %v", err)
	}
	if pass.Verdict != impl.VerdictPass || pass.LogSeq != entry.Seq || pass.RuleID != "etc" || pass.KeyID != "k1" {
		t.Fatalf("pass appraisal = %+v", pass)
	}
	fail, err := w.Evaluate("/etc/hosts", 0, digestOf('b'))
	if err != nil {
		t.Fatalf("Evaluate fail failed: %v", err)
	}
	if fail.Verdict != impl.VerdictFail || fail.LogSeq != 0 {
		t.Fatalf("fail appraisal = %+v", fail)
	}
	skip, err := w.Evaluate("/tmp/scratch", 0, digestOf('a'))
	if err != nil {
		t.Fatalf("Evaluate skip failed: %v", err)
	}
	if skip.Verdict != impl.VerdictSkip || skip.RuleID != "tmp" {
		t.Fatalf("skip appraisal = %+v", skip)
	}
}

func TestSnapshotRestoreKeepsPolicyAndLog(t *testing.T) {
	w := newIma(t)
	if err := w.LoadRules([]impl.Rule{measure("etc", 30, "/etc", -1)}); err != nil {
		t.Fatalf("LoadRules failed: %v", err)
	}
	if err := w.RegisterKey("k1"); err != nil {
		t.Fatalf("RegisterKey failed: %v", err)
	}
	if _, err := w.RecordMeasurement("/etc/passwd", digestOf('a'), 0); err != nil {
		t.Fatalf("RecordMeasurement failed: %v", err)
	}

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("snapshot payload was empty")
	}

	restored := impl.NewImaPolicyWarden(imaConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	match, err := restored.MatchRule("/etc/hosts", 0)
	if err != nil || match.RuleID != "etc" || match.Action != impl.ActionMeasure {
		t.Fatalf("restored match = %+v err=%v", match, err)
	}
	if entries := restored.LogEntries(); len(entries) != 1 || entries[0].Seq != 1 {
		t.Fatalf("restored log = %+v", entries)
	}
	if err := restored.VerifyLog(); err != nil {
		t.Fatalf("restored VerifyLog failed: %v", err)
	}
	appraisal, err := restored.Evaluate("/etc/passwd", 0, digestOf('a'))
	if err != nil || appraisal.Verdict != impl.VerdictPass {
		t.Fatalf("restored appraisal = %+v err=%v", appraisal, err)
	}

	if err := restored.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated payload error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte(`{"Version":9}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("wrong version error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil payload error = %v, want ErrBadSnapshot", err)
	}
}
