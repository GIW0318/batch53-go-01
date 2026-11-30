package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-game-other2-05"
)

func surveyBase(id string, limit int) impl.SurveySpec {
	return impl.SurveySpec{
		ID: id,
		Questions: []impl.Question{
			{ID: "q1", Options: []string{"yes", "no"}},
		},
		Quotas: []impl.QuotaGroup{{Group: "g1", Limit: limit}},
	}
}

func surveyBranch(id string) impl.SurveySpec {
	return impl.SurveySpec{
		ID: id,
		Questions: []impl.Question{
			{ID: "q1", Options: []string{"yes", "no"}},
			{ID: "q2", Options: []string{"ok", "skip"}, ShowIfQuestion: "q1", ShowIfOption: "yes"},
		},
		Quotas: []impl.QuotaGroup{{Group: "g1", Limit: 5}},
	}
}

func surveyDefine(t *testing.T, l *impl.PlayerSurveyLedger, spec impl.SurveySpec) {
	t.Helper()
	if err := l.Define(spec); err != nil {
		t.Fatalf("Define(%s) failed: %v", spec.ID, err)
	}
}

func surveyStart(t *testing.T, l *impl.PlayerSurveyLedger, player, survey string) impl.Session {
	t.Helper()
	session, err := l.Start(player, survey)
	if err != nil {
		t.Fatalf("Start(%s,%s) failed: %v", player, survey, err)
	}
	if session.ID == "" {
		t.Fatalf("Start(%s,%s) returned an empty session", player, survey)
	}
	return session
}

func surveyQuota(t *testing.T, l *impl.PlayerSurveyLedger, survey string) impl.QuotaState {
	t.Helper()
	quota, err := l.Quota(survey)
	if err != nil {
		t.Fatalf("Quota(%s) failed: %v", survey, err)
	}
	return quota
}

func TestDefineRejectsInvalidQuestionSpec(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()

	blank := surveyBase(" ", 5)
	if err := l.Define(blank); !errors.Is(err, impl.ErrInvalidSurvey) {
		t.Fatalf("blank survey id error = %v, want ErrInvalidSurvey", err)
	}
	empty := surveyBase("s1", 5)
	empty.Questions = nil
	if err := l.Define(empty); !errors.Is(err, impl.ErrInvalidSurvey) {
		t.Fatalf("empty questions error = %v, want ErrInvalidSurvey", err)
	}
	duplicate := surveyBase("s1", 5)
	duplicate.Questions = []impl.Question{
		{ID: "q1", Options: []string{"a"}},
		{ID: "q1", Options: []string{"b"}},
	}
	if err := l.Define(duplicate); !errors.Is(err, impl.ErrInvalidSurvey) {
		t.Fatalf("duplicate question error = %v, want ErrInvalidSurvey", err)
	}
	noOptions := surveyBase("s1", 5)
	noOptions.Questions = []impl.Question{{ID: "q1"}}
	if err := l.Define(noOptions); !errors.Is(err, impl.ErrInvalidSurvey) {
		t.Fatalf("optionless question error = %v, want ErrInvalidSurvey", err)
	}
	badBranch := surveyBase("s1", 5)
	badBranch.Questions = []impl.Question{
		{ID: "q1", Options: []string{"yes"}, ShowIfQuestion: "ghost", ShowIfOption: "yes"},
	}
	if err := l.Define(badBranch); !errors.Is(err, impl.ErrInvalidSurvey) {
		t.Fatalf("unknown branch error = %v, want ErrInvalidSurvey", err)
	}
}

func TestDefineRejectsDuplicateSurveyAndBadQuota(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 5))

	if err := l.Define(surveyBase("s1", 5)); !errors.Is(err, impl.ErrDuplicateSurvey) {
		t.Fatalf("duplicate survey error = %v, want ErrDuplicateSurvey", err)
	}
	zeroQuota := surveyBase("s2", 0)
	if err := l.Define(zeroQuota); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("zero quota error = %v, want ErrInvalidQuota", err)
	}
	duplicateGroup := surveyBase("s2", 2)
	duplicateGroup.Quotas = []impl.QuotaGroup{
		{Group: "g1", Limit: 1},
		{Group: "g1", Limit: 1},
	}
	if err := l.Define(duplicateGroup); !errors.Is(err, impl.ErrInvalidQuota) {
		t.Fatalf("duplicate quota group error = %v, want ErrInvalidQuota", err)
	}
}

func TestEligibleValidatesPlayer(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 5))

	if _, err := l.Eligible(" "); !errors.Is(err, impl.ErrInvalidPlayer) {
		t.Fatalf("blank player error = %v, want ErrInvalidPlayer", err)
	}
	ok, err := l.Eligible("alice")
	if err != nil {
		t.Fatalf("Eligible(alice) failed: %v", err)
	}
	if !ok {
		t.Fatal("Eligible(alice) = false, want true")
	}
}

func TestStartReturnsStartedSession(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 5))

	if _, err := l.Start(" ", "s1"); !errors.Is(err, impl.ErrInvalidPlayer) {
		t.Fatalf("blank player start error = %v, want ErrInvalidPlayer", err)
	}
	if _, err := l.Start("alice", "ghost"); !errors.Is(err, impl.ErrSurveyNotFound) {
		t.Fatalf("unknown survey start error = %v, want ErrSurveyNotFound", err)
	}
	session := surveyStart(t, l, "alice", "s1")
	if session.SurveyID != "s1" || session.Player != "alice" || session.Group != "g1" || session.Status != impl.SessionStarted {
		t.Fatalf("session = %+v", session)
	}
}

func TestStartReservesQuotaSeat(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 2))
	surveyStart(t, l, "alice", "s1")

	quota := surveyQuota(t, l, "s1")
	if quota.Total != 2 || len(quota.Groups) != 1 {
		t.Fatalf("quota = %+v", quota)
	}
	group := quota.Groups[0]
	if group.Group != "g1" || group.Limit != 2 || group.Used != 1 || group.Remaining != 1 {
		t.Fatalf("group after first start = %+v", group)
	}
	surveyStart(t, l, "bob", "s1")
	group = surveyQuota(t, l, "s1").Groups[0]
	if group.Used != 2 || group.Remaining != 0 {
		t.Fatalf("group after second start = %+v", group)
	}
}

func TestStartRejectsWhenQuotaFull(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 1))
	surveyStart(t, l, "alice", "s1")

	if _, err := l.Start("bob", "s1"); !errors.Is(err, impl.ErrQuotaFull) {
		t.Fatalf("full quota error = %v, want ErrQuotaFull", err)
	}
	group := surveyQuota(t, l, "s1").Groups[0]
	if group.Used != 1 || group.Remaining != 0 {
		t.Fatalf("group after rejected start = %+v", group)
	}
}

func TestAnswerStoresSelectedOption(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 5))
	session := surveyStart(t, l, "alice", "s1")

	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "yes"}); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	answers, err := l.Answers(session.ID)
	if err != nil {
		t.Fatalf("Answers failed: %v", err)
	}
	if len(answers) != 1 || answers[0].QuestionID != "q1" || answers[0].Option != "yes" {
		t.Fatalf("answers = %+v", answers)
	}
}

func TestAnswerRejectsUnknownAndInvalidInput(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 5))
	session := surveyStart(t, l, "alice", "s1")

	if err := l.Answer("missing", "q1", impl.Answer{Option: "yes"}); !errors.Is(err, impl.ErrSessionNotFound) {
		t.Fatalf("unknown session error = %v, want ErrSessionNotFound", err)
	}
	if err := l.Answer(session.ID, "ghost", impl.Answer{Option: "yes"}); !errors.Is(err, impl.ErrQuestionNotFound) {
		t.Fatalf("unknown question error = %v, want ErrQuestionNotFound", err)
	}
	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "maybe"}); !errors.Is(err, impl.ErrInvalidAnswer) {
		t.Fatalf("invalid option error = %v, want ErrInvalidAnswer", err)
	}
	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "yes"}); err != nil {
		t.Fatalf("valid answer failed: %v", err)
	}
	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "no"}); !errors.Is(err, impl.ErrAlreadyAnswered) {
		t.Fatalf("duplicate answer error = %v, want ErrAlreadyAnswered", err)
	}
}

func TestAnswerAcceptsBranchQuestionWhenConditionMatches(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBranch("s1"))
	session := surveyStart(t, l, "alice", "s1")

	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "yes"}); err != nil {
		t.Fatalf("answer q1 failed: %v", err)
	}
	if err := l.Answer(session.ID, "q2", impl.Answer{Option: "ok"}); err != nil {
		t.Fatalf("answer q2 failed: %v", err)
	}
	answers, err := l.Answers(session.ID)
	if err != nil {
		t.Fatalf("Answers failed: %v", err)
	}
	if len(answers) != 2 || answers[1].QuestionID != "q2" || answers[1].Option != "ok" {
		t.Fatalf("branch answers = %+v", answers)
	}
}

func TestSubmitSealsSessionAndReturnsReceipt(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 5))
	session := surveyStart(t, l, "alice", "s1")
	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "yes"}); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}

	receipt, err := l.Submit(session.ID)
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if receipt.SessionID != session.ID || receipt.SurveyID != "s1" || receipt.Group != "g1" || receipt.Anonymous {
		t.Fatalf("receipt = %+v", receipt)
	}
	status, err := l.Status(session.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if status != impl.SessionSubmitted {
		t.Fatalf("status = %q, want %q", status, impl.SessionSubmitted)
	}
	if _, err := l.Submit(session.ID); !errors.Is(err, impl.ErrAlreadySubmitted) {
		t.Fatalf("second Submit error = %v, want ErrAlreadySubmitted", err)
	}
}

func TestAnswerRejectedAfterSubmit(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBranch("s1"))
	session := surveyStart(t, l, "alice", "s1")
	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "yes"}); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if _, err := l.Submit(session.ID); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	if err := l.Answer(session.ID, "q2", impl.Answer{Option: "ok"}); !errors.Is(err, impl.ErrAlreadySubmitted) {
		t.Fatalf("answer after submit error = %v, want ErrAlreadySubmitted", err)
	}
	group := surveyQuota(t, l, "s1").Groups[0]
	if group.Used != 1 {
		t.Fatalf("quota used after submit = %d, want 1", group.Used)
	}
}

func TestQuotaReportsAllGroupsInOrder(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	spec := surveyBase("s1", 2)
	spec.Quotas = []impl.QuotaGroup{
		{Group: "g1", Limit: 2},
		{Group: "g2", Limit: 1},
	}
	surveyDefine(t, l, spec)
	surveyStart(t, l, "alice", "s1")
	surveyStart(t, l, "bob", "s1")
	surveyStart(t, l, "carol", "s1")

	quota := surveyQuota(t, l, "s1")
	if quota.Total != 3 || len(quota.Groups) != 2 {
		t.Fatalf("quota = %+v", quota)
	}
	if quota.Groups[0].Group != "g1" || quota.Groups[0].Used != 2 || quota.Groups[0].Remaining != 0 {
		t.Fatalf("g1 = %+v", quota.Groups[0])
	}
	if quota.Groups[1].Group != "g2" || quota.Groups[1].Used != 1 || quota.Groups[1].Remaining != 0 {
		t.Fatalf("g2 = %+v", quota.Groups[1])
	}
}

func TestAnonymousReceiptCarriesToken(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	spec := surveyBase("s1", 5)
	spec.Anonymous = true
	surveyDefine(t, l, spec)
	session := surveyStart(t, l, "alice", "s1")
	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "yes"}); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	receipt, err := l.Submit(session.ID)
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if !receipt.Anonymous {
		t.Fatalf("receipt = %+v, want anonymous", receipt)
	}
	if receipt.Token == "" {
		t.Fatal("anonymous receipt has an empty dedupe token")
	}
}

func TestSnapshotRestoreKeepsSubmittedSession(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBase("s1", 2))
	session := surveyStart(t, l, "alice", "s1")
	if err := l.Answer(session.ID, "q1", impl.Answer{Option: "no"}); err != nil {
		t.Fatalf("Answer failed: %v", err)
	}
	if _, err := l.Submit(session.ID); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}

	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPlayerSurveyLedger()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	status, err := restored.Status(session.ID)
	if err != nil {
		t.Fatalf("restored Status failed: %v", err)
	}
	if status != impl.SessionSubmitted {
		t.Fatalf("restored status = %q, want %q", status, impl.SessionSubmitted)
	}
	if _, err := restored.Submit(session.ID); !errors.Is(err, impl.ErrAlreadySubmitted) {
		t.Fatalf("restored second submit error = %v, want ErrAlreadySubmitted", err)
	}
	answers, err := restored.Answers(session.ID)
	if err != nil {
		t.Fatalf("restored Answers failed: %v", err)
	}
	if len(answers) != 1 || answers[0].Option != "no" {
		t.Fatalf("restored answers = %+v", answers)
	}
	group := surveyQuota(t, restored, "s1").Groups[0]
	if group.Used != 1 || group.Remaining != 1 {
		t.Fatalf("restored quota group = %+v", group)
	}
	bob := surveyStart(t, restored, "bob", "s1")
	if bob.Group != "g1" {
		t.Fatalf("bob group = %s, want g1", bob.Group)
	}
}

func TestQuestionsListsDefinitionOrderAndBranch(t *testing.T) {
	l := impl.NewPlayerSurveyLedger()
	surveyDefine(t, l, surveyBranch("s1"))

	questions, err := l.Questions("s1")
	if err != nil {
		t.Fatalf("Questions failed: %v", err)
	}
	if len(questions) != 2 {
		t.Fatalf("question count = %d, want 2", len(questions))
	}
	if questions[0].ID != "q1" || questions[1].ID != "q2" {
		t.Fatalf("question order = %s, %s", questions[0].ID, questions[1].ID)
	}
	if questions[1].ShowIfQuestion != "q1" || questions[1].ShowIfOption != "yes" {
		t.Fatalf("branch metadata = %+v", questions[1])
	}
	if len(questions[1].Options) != 2 || questions[1].Options[0] != "ok" {
		t.Fatalf("branch options = %v", questions[1].Options)
	}
}
