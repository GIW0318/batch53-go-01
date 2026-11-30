package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-sys-05"
)

func profileConfig() impl.ProfileConfig {
	return impl.ProfileConfig{
		MaxProfiles:        16,
		MaxRulesPerProfile: 32,
		MaxHatDepth:        4,
		MaxSnapshotBytes:   64 * 1024,
	}
}

func newApparmor(t *testing.T) *impl.ApparmorProfileWarden {
	t.Helper()
	return impl.NewApparmorProfileWarden(profileConfig())
}

func rule(pattern string, perms []string, isDir bool) impl.PathRule {
	return impl.PathRule{Pattern: pattern, Permissions: perms, IsDir: isDir}
}

func mustProfile(t *testing.T, w *impl.ApparmorProfileWarden, p impl.Profile) {
	t.Helper()
	if err := w.LoadProfile(p); err != nil {
		t.Fatalf("LoadProfile(%s) failed: %v", p.Name, err)
	}
}

func mustAttach(t *testing.T, w *impl.ApparmorProfileWarden, pid int, name string) impl.Attachment {
	t.Helper()
	a, err := w.Attach(pid, name)
	if err != nil {
		t.Fatalf("Attach(%d,%s) failed: %v", pid, name, err)
	}
	return a
}

func TestLoadProfileValidates(t *testing.T) {
	w := newApparmor(t)

	if err := w.LoadProfile(impl.Profile{Name: " "}); !errors.Is(err, impl.ErrProfileNameRequired) {
		t.Fatalf("blank name error = %v, want ErrProfileNameRequired", err)
	}
	if err := w.LoadProfile(impl.Profile{Name: "badmode", Mode: impl.ProfileMode("audit")}); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("bad mode error = %v, want ErrInvalidMode", err)
	}
	mustProfile(t, w, impl.Profile{Name: "base", Mode: impl.ModeEnforce})
	if err := w.LoadProfile(impl.Profile{Name: "base"}); !errors.Is(err, impl.ErrProfileExists) {
		t.Fatalf("duplicate profile error = %v, want ErrProfileExists", err)
	}

	cases := []impl.Profile{
		{Name: "rel", Rules: []impl.PathRule{rule("etc/passwd", []string{"r"}, false)}},
		{Name: "midwild", Rules: []impl.PathRule{rule("/var/*/log", []string{"r"}, false)}},
		{Name: "badperm", Rules: []impl.PathRule{rule("/etc/passwd", []string{"z"}, false)}},
		{Name: "targetnoperm", Rules: []impl.PathRule{{Pattern: "/usr/bin/child", Permissions: []string{"r"}, ExecTarget: "child"}}},
		{Name: "blanktarget", Rules: []impl.PathRule{{Pattern: "/usr/bin/child", Permissions: []string{"x"}, ExecTarget: " "}}},
		{Name: "emptyperm", Rules: []impl.PathRule{{Pattern: "/etc/passwd"}}},
	}
	for _, p := range cases {
		if err := w.LoadProfile(p); !errors.Is(err, impl.ErrInvalidRule) {
			t.Fatalf("profile %s error = %v, want ErrInvalidRule", p.Name, err)
		}
	}
	mustProfile(t, w, impl.Profile{Name: "wild", Rules: []impl.PathRule{rule("/var/log/*", []string{"r"}, false)}})
}

func TestLoadProfileLimits(t *testing.T) {
	w := newApparmor(t)
	for i := 0; i < 16; i++ {
		mustProfile(t, w, impl.Profile{Name: "p" + string(rune('a'+i))})
	}
	if err := w.LoadProfile(impl.Profile{Name: "overflow"}); !errors.Is(err, impl.ErrProfileLimit) {
		t.Fatalf("profile limit error = %v, want ErrProfileLimit", err)
	}

	narrow := newApparmor(t)
	rules := make([]impl.PathRule, 33)
	for i := range rules {
		rules[i] = rule("/f"+string(rune('a'+i)), []string{"r"}, false)
	}
	if err := narrow.LoadProfile(impl.Profile{Name: "many", Rules: rules}); !errors.Is(err, impl.ErrRuleLimit) {
		t.Fatalf("rule limit error = %v, want ErrRuleLimit", err)
	}
}

func TestFileRuleExactMatch(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "base", Rules: []impl.PathRule{rule("/etc/passwd", []string{"r", "w"}, false)}})
	mustAttach(t, w, 42, "base")

	got, err := w.Access(42, "/etc/passwd", "r", false)
	if err != nil {
		t.Fatalf("Access read failed: %v", err)
	}
	if !got.Allowed || got.Rule != "/etc/passwd" || got.Logged || got.Mode != impl.ModeEnforce || got.Reason != "allowed" {
		t.Fatalf("read result = %+v", got)
	}
	write, err := w.Access(42, "/etc/passwd", "w", false)
	if err != nil || !write.Allowed {
		t.Fatalf("write result = %+v err=%v, want allowed", write, err)
	}
	for _, c := range []struct {
		path string
		perm string
	}{
		{"/etc/passwd", "x"},
		{"/etc/passwd/x", "r"},
		{"/etc/pass", "r"},
	} {
		res, err := w.Access(42, c.path, c.perm, false)
		if err != nil {
			t.Fatalf("Access(%s,%s) failed: %v", c.path, c.perm, err)
		}
		if res.Allowed || !res.Logged || res.Reason != "denied" {
			t.Fatalf("Access(%s,%s) = %+v, want denied", c.path, c.perm, res)
		}
	}
	if _, err := w.Access(42, "/etc/passwd", "z", false); !errors.Is(err, impl.ErrInvalidPermission) {
		t.Fatalf("bad permission error = %v, want ErrInvalidPermission", err)
	}
	if _, err := w.Access(42, "etc/passwd", "r", false); !errors.Is(err, impl.ErrInvalidPath) {
		t.Fatalf("relative path error = %v, want ErrInvalidPath", err)
	}
	if _, err := w.Access(99, "/etc/passwd", "r", false); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("unattached access error = %v, want ErrNotAttached", err)
	}
}

func TestDirectoryRulesSeparateFromFiles(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "base", Rules: []impl.PathRule{
		rule("/var/log", []string{"r"}, true),
		rule("/var/lib", []string{"r"}, false),
	}})
	mustAttach(t, w, 7, "base")

	dir, err := w.Access(7, "/var/log", "r", true)
	if err != nil || !dir.Allowed || dir.Rule != "/var/log" {
		t.Fatalf("directory access = %+v err=%v, want allowed", dir, err)
	}
	asFile, err := w.Access(7, "/var/log", "r", false)
	if err != nil || asFile.Allowed {
		t.Fatalf("directory rule as file = %+v err=%v, want denied", asFile, err)
	}
	file, err := w.Access(7, "/var/lib", "r", false)
	if err != nil || !file.Allowed {
		t.Fatalf("file access = %+v err=%v, want allowed", file, err)
	}
	fileAsDir, err := w.Access(7, "/var/lib", "r", true)
	if err != nil || fileAsDir.Allowed {
		t.Fatalf("file rule as directory = %+v err=%v, want denied", fileAsDir, err)
	}
}

func TestWildcardPrefixBound(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "logs", Rules: []impl.PathRule{rule("/var/log/*", []string{"r"}, false)}})
	mustAttach(t, w, 11, "logs")

	allowed := []string{"/var/log/syslog", "/var/log/sub/deep/file"}
	for _, p := range allowed {
		res, err := w.Access(11, p, "r", false)
		if err != nil || !res.Allowed || res.Rule != "/var/log/*" {
			t.Fatalf("Access(%s) = %+v err=%v, want allowed", p, res, err)
		}
	}
	denied := []string{"/var/logx/a", "/var/log"}
	for _, p := range denied {
		res, err := w.Access(11, p, "r", false)
		if err != nil || res.Allowed {
			t.Fatalf("Access(%s) = %+v err=%v, want denied", p, res, err)
		}
	}
	if res, err := w.Access(11, "/var/log/syslog", "r", true); err != nil || res.Allowed {
		t.Fatalf("wildcard as directory = %+v err=%v, want denied", res, err)
	}
}

func TestComplainModeLogsWithoutDenying(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "soft", Mode: impl.ModeComplain})
	mustAttach(t, w, 21, "soft")

	res, err := w.Access(21, "/etc/shadow", "r", false)
	if err != nil {
		t.Fatalf("complain access failed: %v", err)
	}
	if !res.Allowed || !res.Logged || res.Reason != "complain" || res.Mode != impl.ModeComplain || res.Profile != "soft" {
		t.Fatalf("complain result = %+v", res)
	}
}

func TestComplainDoesNotAffectEnforceProfiles(t *testing.T) {
	w := newApparmor(t)
	shared := []impl.PathRule{rule("/data", []string{"r"}, false)}
	mustProfile(t, w, impl.Profile{Name: "soft", Rules: shared, Mode: impl.ModeComplain})
	mustProfile(t, w, impl.Profile{Name: "hard", Rules: shared, Mode: impl.ModeEnforce})
	mustAttach(t, w, 1, "soft")
	mustAttach(t, w, 2, "hard")

	soft, err := w.Access(1, "/secret", "r", false)
	if err != nil || !soft.Allowed || !soft.Logged {
		t.Fatalf("complain secret = %+v err=%v, want allowed logged", soft, err)
	}
	hard, err := w.Access(2, "/secret", "r", false)
	if err != nil || hard.Allowed || !hard.Logged {
		t.Fatalf("enforce secret = %+v err=%v, want denied logged", hard, err)
	}
	softData, err := w.Access(1, "/data", "r", false)
	if err != nil || !softData.Allowed || softData.Logged {
		t.Fatalf("complain data = %+v err=%v, want allowed unlogged", softData, err)
	}
	hardData, err := w.Access(2, "/data", "r", false)
	if err != nil || !hardData.Allowed || hardData.Logged {
		t.Fatalf("enforce data = %+v err=%v, want allowed unlogged", hardData, err)
	}
}

func TestAttachAndDetachLifecycle(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "p1", Mode: impl.ModeEnforce})
	mustProfile(t, w, impl.Profile{Name: "p2", Mode: impl.ModeComplain})

	a := mustAttach(t, w, 42, "p1")
	if a.PID != 42 || a.Profile != "p1" || a.Mode != impl.ModeEnforce || a.HatDepth != 0 || a.Inherited {
		t.Fatalf("attachment = %+v", a)
	}
	again := mustAttach(t, w, 42, "p1")
	if again.Profile != "p1" {
		t.Fatalf("idempotent attach = %+v", again)
	}
	if _, err := w.Attach(42, "p2"); !errors.Is(err, impl.ErrAlreadyAttached) {
		t.Fatalf("second profile attach error = %v, want ErrAlreadyAttached", err)
	}
	if err := w.Detach(42); err != nil {
		t.Fatalf("Detach failed: %v", err)
	}
	if _, err := w.CurrentAttachment(42); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("attachment after detach error = %v, want ErrNotAttached", err)
	}
	if err := w.Detach(42); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("second detach error = %v, want ErrNotAttached", err)
	}
	if _, err := w.Attach(0, "p1"); !errors.Is(err, impl.ErrInvalidPID) {
		t.Fatalf("zero pid attach error = %v, want ErrInvalidPID", err)
	}
	if _, err := w.Attach(7, "ghost"); !errors.Is(err, impl.ErrProfileNotFound) {
		t.Fatalf("unknown profile attach error = %v, want ErrProfileNotFound", err)
	}
}

func TestExecTransitionToLoadedProfile(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "parent", Rules: []impl.PathRule{
		{Pattern: "/usr/bin/child", Permissions: []string{"x"}, ExecTarget: "child"},
	}})
	mustProfile(t, w, impl.Profile{Name: "child", Rules: []impl.PathRule{rule("/data/*", []string{"r"}, false)}})
	mustAttach(t, w, 55, "parent")

	after, err := w.ExecTransition(55, "/usr/bin/child")
	if err != nil {
		t.Fatalf("ExecTransition failed: %v", err)
	}
	if after.Profile != "child" || after.Inherited || after.HatDepth != 0 {
		t.Fatalf("after transition = %+v, want child", after)
	}
	res, err := w.Access(55, "/data/file", "r", false)
	if err != nil || !res.Allowed || res.Profile != "child" {
		t.Fatalf("access under child = %+v err=%v", res, err)
	}
}

func TestExecTransitionMissingTarget(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "parent", Rules: []impl.PathRule{
		{Pattern: "/usr/bin/missing", Permissions: []string{"x"}, ExecTarget: "ghost"},
	}})
	mustAttach(t, w, 56, "parent")

	if _, err := w.ExecTransition(56, "/usr/bin/missing"); !errors.Is(err, impl.ErrTransitionTargetMissing) {
		t.Fatalf("missing target error = %v, want ErrTransitionTargetMissing", err)
	}
	current, err := w.CurrentAttachment(56)
	if err != nil || current.Profile != "parent" {
		t.Fatalf("attachment after failed transition = %+v err=%v", current, err)
	}
}

func TestExecInheritAndComplainFallback(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "parent", Rules: []impl.PathRule{
		{Pattern: "/usr/bin/tool", Permissions: []string{"x"}},
		{Pattern: "/usr/bin/child", Permissions: []string{"x"}, ExecTarget: "child"},
	}})
	mustProfile(t, w, impl.Profile{Name: "child"})
	mustAttach(t, w, 57, "parent")

	inherited, err := w.ExecTransition(57, "/usr/bin/tool")
	if err != nil {
		t.Fatalf("inherit transition failed: %v", err)
	}
	if !inherited.Inherited || inherited.Profile != "parent" {
		t.Fatalf("inherit result = %+v", inherited)
	}
	if _, err := w.ExecTransition(57, "/usr/bin/none"); !errors.Is(err, impl.ErrExecDenied) {
		t.Fatalf("denied exec error = %v, want ErrExecDenied", err)
	}
	mode, err := w.SetMode("parent", impl.ModeComplain)
	if err != nil || mode != impl.ModeComplain {
		t.Fatalf("SetMode = %s,%v want complain", mode, err)
	}
	fallback, err := w.ExecTransition(57, "/usr/bin/none")
	if err != nil {
		t.Fatalf("complain transition failed: %v", err)
	}
	if !fallback.Inherited || !fallback.Logged {
		t.Fatalf("complain fallback = %+v, want inherited and logged", fallback)
	}
	if _, err := w.SetMode("parent", impl.ProfileMode("audit")); !errors.Is(err, impl.ErrInvalidMode) {
		t.Fatalf("bad SetMode error = %v, want ErrInvalidMode", err)
	}
	if _, err := w.SetMode("ghost", impl.ModeEnforce); !errors.Is(err, impl.ErrProfileNotFound) {
		t.Fatalf("unknown SetMode error = %v, want ErrProfileNotFound", err)
	}
	if mode, err := w.ModeOf("parent"); err != nil || mode != impl.ModeComplain {
		t.Fatalf("ModeOf = %s,%v want complain", mode, err)
	}
}

func TestHatEnterExitAndDepth(t *testing.T) {
	cfg := profileConfig()
	cfg.MaxHatDepth = 1
	w := impl.NewApparmorProfileWarden(cfg)
	mustProfile(t, w, impl.Profile{Name: "base", Rules: []impl.PathRule{rule("/base", []string{"r"}, false)}})
	mustProfile(t, w, impl.Profile{Name: "hat", IsHat: true, Rules: []impl.PathRule{rule("/hat", []string{"r"}, false)}})
	mustAttach(t, w, 61, "base")

	inHat, err := w.EnterHat(61, "hat")
	if err != nil {
		t.Fatalf("EnterHat failed: %v", err)
	}
	if inHat.Profile != "hat" || inHat.HatDepth != 1 {
		t.Fatalf("attachment in hat = %+v", inHat)
	}
	res, err := w.Access(61, "/hat", "r", false)
	if err != nil || !res.Allowed || res.Profile != "hat" {
		t.Fatalf("hat access = %+v err=%v", res, err)
	}
	if _, err := w.EnterHat(61, "hat"); !errors.Is(err, impl.ErrHatDepth) {
		t.Fatalf("over depth error = %v, want ErrHatDepth", err)
	}
	out, err := w.ExitHat(61)
	if err != nil {
		t.Fatalf("ExitHat failed: %v", err)
	}
	if out.Profile != "base" || out.HatDepth != 0 {
		t.Fatalf("attachment after exit = %+v, want base", out)
	}
	res, err = w.Access(61, "/base", "r", false)
	if err != nil || !res.Allowed || res.Profile != "base" {
		t.Fatalf("base access after exit = %+v err=%v", res, err)
	}
	if _, err := w.ExitHat(61); !errors.Is(err, impl.ErrNoHat) {
		t.Fatalf("exit without hat error = %v, want ErrNoHat", err)
	}
}

func TestHatRequiresLoadedHatProfile(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "base"})
	mustProfile(t, w, impl.Profile{Name: "plain"})
	mustAttach(t, w, 62, "base")

	if _, err := w.EnterHat(62, "ghost"); !errors.Is(err, impl.ErrHatNotFound) {
		t.Fatalf("unknown hat error = %v, want ErrHatNotFound", err)
	}
	if _, err := w.EnterHat(62, "plain"); !errors.Is(err, impl.ErrHatNotFound) {
		t.Fatalf("non-hat profile error = %v, want ErrHatNotFound", err)
	}
	if _, err := w.EnterHat(99, "ghost"); !errors.Is(err, impl.ErrNotAttached) {
		t.Fatalf("unattached hat error = %v, want ErrNotAttached", err)
	}
}

func TestDeleteProfileRefusedWhileInUse(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "parent", Rules: []impl.PathRule{
		{Pattern: "/usr/bin/child", Permissions: []string{"x"}, ExecTarget: "child"},
	}})
	mustProfile(t, w, impl.Profile{Name: "child"})
	mustAttach(t, w, 71, "child")

	if err := w.DeleteProfile("child"); !errors.Is(err, impl.ErrProfileInUse) {
		t.Fatalf("delete attached error = %v, want ErrProfileInUse", err)
	}
	if err := w.Detach(71); err != nil {
		t.Fatalf("Detach failed: %v", err)
	}
	if err := w.DeleteProfile("child"); !errors.Is(err, impl.ErrProfileInUse) {
		t.Fatalf("delete transition target error = %v, want ErrProfileInUse", err)
	}
	if err := w.DeleteProfile("parent"); err != nil {
		t.Fatalf("delete parent failed: %v", err)
	}
	if err := w.DeleteProfile("child"); err != nil {
		t.Fatalf("delete child after parent failed: %v", err)
	}
	if err := w.DeleteProfile("child"); !errors.Is(err, impl.ErrProfileNotFound) {
		t.Fatalf("delete missing error = %v, want ErrProfileNotFound", err)
	}
}

func TestSnapshotRestoreKeepsAttachmentStack(t *testing.T) {
	w := newApparmor(t)
	mustProfile(t, w, impl.Profile{Name: "base", Rules: []impl.PathRule{rule("/base", []string{"r"}, false)}})
	mustProfile(t, w, impl.Profile{Name: "hat", IsHat: true, Rules: []impl.PathRule{rule("/hat", []string{"r"}, false)}})
	mustAttach(t, w, 81, "base")
	if _, err := w.EnterHat(81, "hat"); err != nil {
		t.Fatalf("EnterHat failed: %v", err)
	}

	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("snapshot payload was empty")
	}

	restored := impl.NewApparmorProfileWarden(profileConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	att, err := restored.CurrentAttachment(81)
	if err != nil || att.Profile != "hat" || att.HatDepth != 1 || att.Mode != impl.ModeEnforce {
		t.Fatalf("restored attachment = %+v err=%v", att, err)
	}
	res, err := restored.Access(81, "/hat", "r", false)
	if err != nil || !res.Allowed || res.Profile != "hat" {
		t.Fatalf("restored access = %+v err=%v", res, err)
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
