package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-vuln2-02"
)

func newPostMessageAuditor() *impl.PostMessagePolicyAuditor {
	return impl.NewPostMessagePolicyAuditor(impl.AuditConfig{MaxRelations: 8, MaxOrigins: 16, MaxMessageTypes: 4})
}

func sampleRelation(id string) impl.Relation {
	return impl.Relation{
		ID:           id,
		ParentSite:   "shop.example.com",
		ChildSite:    "widget.example.com",
		FrameDepth:   0,
		SenderOrigin: "https://shop.example.com",
		TargetOrigin: "https://widget.example.com",
		MessageTypes: []string{"render"},
	}
}

func registerAndNormalize(t *testing.T, a *impl.PostMessagePolicyAuditor, rel impl.Relation) {
	t.Helper()
	if err := a.RegisterRelation(rel); err != nil {
		t.Fatalf("RegisterRelation(%s) failed: %v", rel.ID, err)
	}
	if _, err := a.NormalizeRelation(rel.ID); err != nil {
		t.Fatalf("NormalizeRelation(%s) failed: %v", rel.ID, err)
	}
}

func TestNormalizeOriginNormalizesCaseAndPort(t *testing.T) {
	a := newPostMessageAuditor()

	cases := []struct {
		raw  string
		want impl.Origin
	}{
		{"HTTPS://Shop.Example.COM:443/", impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}},
		{"http://shop.example.com", impl.Origin{Scheme: "http", Host: "shop.example.com", Port: 80}},
		{"https://shop.example.com:8443/x", impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 8443}},
		{"https://Shop.Example.COM./", impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}},
	}
	for _, c := range cases {
		got, err := a.NormalizeOrigin(c.raw)
		if err != nil {
			t.Fatalf("NormalizeOrigin(%q) failed: %v", c.raw, err)
		}
		if got != c.want {
			t.Fatalf("NormalizeOrigin(%q) = %+v, want %+v", c.raw, got, c.want)
		}
	}
}

func TestNormalizeOriginRejectsMalformedInput(t *testing.T) {
	a := newPostMessageAuditor()

	for _, raw := range []string{"", "shop.example.com", "https://", "://widget.example.com"} {
		if _, err := a.NormalizeOrigin(raw); !errors.Is(err, impl.ErrInvalidOrigin) {
			t.Fatalf("NormalizeOrigin(%q) error = %v, want ErrInvalidOrigin", raw, err)
		}
	}
}

func TestRegisterRelationRejectsBlankFields(t *testing.T) {
	a := newPostMessageAuditor()

	blankID := sampleRelation(" ")
	if err := a.RegisterRelation(blankID); !errors.Is(err, impl.ErrInvalidRelation) {
		t.Fatalf("blank id error = %v, want ErrInvalidRelation", err)
	}
	blankParent := sampleRelation("rel-1")
	blankParent.ParentSite = "  "
	if err := a.RegisterRelation(blankParent); !errors.Is(err, impl.ErrInvalidRelation) {
		t.Fatalf("blank parent error = %v, want ErrInvalidRelation", err)
	}
	blankChild := sampleRelation("rel-2")
	blankChild.ChildSite = ""
	if err := a.RegisterRelation(blankChild); !errors.Is(err, impl.ErrInvalidRelation) {
		t.Fatalf("blank child error = %v, want ErrInvalidRelation", err)
	}
}

func TestRelationStateAdvancesThroughChecks(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")

	if err := a.RegisterRelation(rel); err != nil {
		t.Fatalf("RegisterRelation failed: %v", err)
	}
	if got := a.State(rel.ID); got != impl.RelationRegistered {
		t.Fatalf("state after register = %q, want %q", got, impl.RelationRegistered)
	}
	if _, err := a.NormalizeRelation(rel.ID); err != nil {
		t.Fatalf("NormalizeRelation failed: %v", err)
	}
	if got := a.State(rel.ID); got != impl.RelationNormalized {
		t.Fatalf("state after normalize = %q, want %q", got, impl.RelationNormalized)
	}
	target := impl.Origin{Scheme: "https", Host: "widget.example.com", Port: 443}
	if _, err := a.CheckSender(rel.ID, target); err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	source := impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}
	if _, err := a.CheckReceiver(rel.ID, source); err != nil {
		t.Fatalf("CheckReceiver failed: %v", err)
	}
	if got := a.State(rel.ID); got != impl.RelationChecked {
		t.Fatalf("state after checks = %q, want %q", got, impl.RelationChecked)
	}
	if _, err := a.Verdict(rel.ID); err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if got := a.State(rel.ID); got != impl.RelationJudged {
		t.Fatalf("state after verdict = %q, want %q", got, impl.RelationJudged)
	}
}

func TestCheckSenderRejectsWildcardTarget(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)

	res, err := a.CheckSender(rel.ID, impl.Origin{Scheme: "*"})
	if err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if res.Allowed {
		t.Fatalf("wildcard target allowed: %+v", res)
	}
	if !contains(res.Findings, impl.FindingWildcardTarget) {
		t.Fatalf("findings = %v, want %q", res.Findings, impl.FindingWildcardTarget)
	}
	if res.Version != 1 {
		t.Fatalf("version = %d, want 1", res.Version)
	}
}

func TestCheckSenderAcceptsExactTarget(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)

	res, err := a.CheckSender(rel.ID, impl.Origin{Scheme: "https", Host: "widget.example.com", Port: 443})
	if err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if !res.Allowed {
		t.Fatalf("exact target rejected: %+v", res)
	}
	if len(res.Findings) != 0 {
		t.Fatalf("findings = %v, want none", res.Findings)
	}
}

func TestCheckSenderRejectsDifferentPort(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)

	res, err := a.CheckSender(rel.ID, impl.Origin{Scheme: "https", Host: "widget.example.com", Port: 8443})
	if err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if res.Allowed {
		t.Fatalf("port mismatch allowed: %+v", res)
	}
	if !contains(res.Findings, impl.FindingOriginMismatch) {
		t.Fatalf("findings = %v, want %q", res.Findings, impl.FindingOriginMismatch)
	}
}

func TestCheckReceiverRejectsMissingSource(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)

	res, err := a.CheckReceiver(rel.ID, impl.Origin{})
	if err != nil {
		t.Fatalf("CheckReceiver failed: %v", err)
	}
	if res.Allowed {
		t.Fatalf("missing source allowed: %+v", res)
	}
	if !contains(res.Findings, impl.FindingMissingOrigin) {
		t.Fatalf("findings = %v, want %q", res.Findings, impl.FindingMissingOrigin)
	}
}

func TestVerdictRequiresChecksAndFlagsWildcard(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)

	if _, err := a.Verdict(rel.ID); !errors.Is(err, impl.ErrNotChecked) {
		t.Fatalf("verdict before checks error = %v, want ErrNotChecked", err)
	}
	if _, err := a.CheckSender(rel.ID, impl.Origin{Scheme: "*"}); err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if _, err := a.CheckReceiver(rel.ID, impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}); err != nil {
		t.Fatalf("CheckReceiver failed: %v", err)
	}
	verdict, err := a.Verdict(rel.ID)
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if verdict.Level != impl.RiskHigh {
		t.Fatalf("level = %q, want %q", verdict.Level, impl.RiskHigh)
	}
	if !contains(verdict.Findings, impl.FindingWildcardTarget) {
		t.Fatalf("findings = %v, want %q", verdict.Findings, impl.FindingWildcardTarget)
	}
	if verdict.Version != 1 {
		t.Fatalf("version = %d, want 1", verdict.Version)
	}
}

func TestVerdictFlagsUnknownMessageType(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)
	if err := a.AddMessageType(rel.ID, "focus"); err != nil {
		t.Fatalf("AddMessageType failed: %v", err)
	}
	if _, err := a.CheckSender(rel.ID, impl.Origin{Scheme: "https", Host: "widget.example.com", Port: 443}); err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if _, err := a.CheckReceiver(rel.ID, impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}); err != nil {
		t.Fatalf("CheckReceiver failed: %v", err)
	}

	verdict, err := a.Verdict(rel.ID)
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if verdict.Level != impl.RiskHigh {
		t.Fatalf("level = %q, want %q", verdict.Level, impl.RiskHigh)
	}
	if !contains(verdict.Findings, impl.FindingUnknownType) {
		t.Fatalf("findings = %v, want %q", verdict.Findings, impl.FindingUnknownType)
	}
}

func TestRelationLimitKeepsConfirmedRisk(t *testing.T) {
	a := impl.NewPostMessagePolicyAuditor(impl.AuditConfig{MaxRelations: 1, MaxOrigins: 8, MaxMessageTypes: 4})
	first := sampleRelation("rel-1")
	registerAndNormalize(t, a, first)
	if _, err := a.CheckSender(first.ID, impl.Origin{Scheme: "*"}); err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if _, err := a.CheckReceiver(first.ID, impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}); err != nil {
		t.Fatalf("CheckReceiver failed: %v", err)
	}
	verdict, err := a.Verdict(first.ID)
	if err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	if verdict.Level != impl.RiskHigh {
		t.Fatalf("first verdict level = %q, want high", verdict.Level)
	}

	second := sampleRelation("rel-2")
	if err := a.RegisterRelation(second); !errors.Is(err, impl.ErrRelationLimit) {
		t.Fatalf("over limit error = %v, want ErrRelationLimit", err)
	}
	stats := a.Stats("shop.example.com")
	if stats.Relations != 1 || stats.HighRisk != 1 || stats.Unchecked != 1 {
		t.Fatalf("stats = %+v, want relations=1 high=1 unchecked=1", stats)
	}
	if got := a.State(first.ID); got != impl.RelationJudged {
		t.Fatalf("first relation state = %q, want %q", got, impl.RelationJudged)
	}
}

func TestSnapshotRestoreKeepsVerdict(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)
	if _, err := a.CheckSender(rel.ID, impl.Origin{Scheme: "*"}); err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if _, err := a.CheckReceiver(rel.ID, impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}); err != nil {
		t.Fatalf("CheckReceiver failed: %v", err)
	}
	if _, err := a.Verdict(rel.ID); err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newPostMessageAuditor()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.State(rel.ID); got != impl.RelationJudged {
		t.Fatalf("restored state = %q, want %q", got, impl.RelationJudged)
	}
	verdict, err := restored.Verdict(rel.ID)
	if err != nil {
		t.Fatalf("restored Verdict failed: %v", err)
	}
	if verdict.Level != impl.RiskHigh || !contains(verdict.Findings, impl.FindingWildcardTarget) {
		t.Fatalf("restored verdict = %+v, want high with %q", verdict, impl.FindingWildcardTarget)
	}
}

func TestPurgeSiteRemovesOnlyMatchingRelations(t *testing.T) {
	a := newPostMessageAuditor()
	first := sampleRelation("rel-1")
	registerAndNormalize(t, a, first)
	second := sampleRelation("rel-2")
	second.ParentSite = "news.example.net"
	second.ChildSite = "embed.example.net"
	second.SenderOrigin = "https://news.example.net"
	second.TargetOrigin = "https://embed.example.net"
	registerAndNormalize(t, a, second)

	if removed := a.PurgeSite("shop.example.com"); removed != 1 {
		t.Fatalf("PurgeSite removed %d, want 1", removed)
	}
	if got := a.State(first.ID); got != "" {
		t.Fatalf("purged relation state = %q, want empty", got)
	}
	if got := a.State(second.ID); got != impl.RelationNormalized {
		t.Fatalf("surviving relation state = %q, want %q", got, impl.RelationNormalized)
	}
}

func TestConcurrentSenderChecksUseRegistrationVersion(t *testing.T) {
	a := newPostMessageAuditor()
	rel := sampleRelation("rel-1")
	registerAndNormalize(t, a, rel)

	const workers = 16
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := a.CheckSender(rel.ID, impl.Origin{Scheme: "https", Host: "widget.example.com", Port: 443})
			if err != nil {
				t.Errorf("concurrent CheckSender failed: %v", err)
				return
			}
			if !res.Allowed {
				t.Errorf("concurrent check rejected exact target: %+v", res)
			}
			if res.Version != 1 {
				t.Errorf("concurrent version = %d, want 1", res.Version)
			}
		}()
	}
	wg.Wait()

	stats := a.Stats("shop.example.com")
	if stats.Relations != 1 {
		t.Fatalf("stats relations = %d, want 1", stats.Relations)
	}
}

func TestStatsCountsCheckedAndJudged(t *testing.T) {
	a := newPostMessageAuditor()
	judged := sampleRelation("rel-1")
	registerAndNormalize(t, a, judged)
	if _, err := a.CheckSender(judged.ID, impl.Origin{Scheme: "*"}); err != nil {
		t.Fatalf("CheckSender failed: %v", err)
	}
	if _, err := a.CheckReceiver(judged.ID, impl.Origin{Scheme: "https", Host: "shop.example.com", Port: 443}); err != nil {
		t.Fatalf("CheckReceiver failed: %v", err)
	}
	if _, err := a.Verdict(judged.ID); err != nil {
		t.Fatalf("Verdict failed: %v", err)
	}
	pending := sampleRelation("rel-2")
	registerAndNormalize(t, a, pending)

	stats := a.Stats("shop.example.com")
	if stats.Relations != 2 || stats.Checked != 1 || stats.Judged != 1 || stats.HighRisk != 1 {
		t.Fatalf("stats = %+v, want relations=2 checked=1 judged=1 high=1", stats)
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
