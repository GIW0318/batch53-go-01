package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidSurvey    = errors.New("invalid survey spec")
	ErrDuplicateSurvey  = errors.New("duplicate survey")
	ErrSurveyNotFound   = errors.New("survey not found")
	ErrInvalidPlayer    = errors.New("invalid player")
	ErrNotEligible      = errors.New("player not eligible")
	ErrQuotaFull        = errors.New("survey quota exhausted")
	ErrSessionNotFound  = errors.New("session not found")
	ErrSessionActive    = errors.New("an active session already exists")
	ErrAlreadySubmitted = errors.New("session already submitted")
	ErrQuestionNotFound = errors.New("question not found")
	ErrQuestionSkipped  = errors.New("question is not shown for this branch")
	ErrInvalidAnswer    = errors.New("invalid answer option")
	ErrAlreadyAnswered  = errors.New("question already answered")
	ErrInvalidQuota     = errors.New("invalid quota group")
	ErrTooManyQuestions = errors.New("question limit exceeded")
	ErrTooManySessions  = errors.New("session limit exceeded")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Session status values.
const (
	SessionStarted   = "started"
	SessionSubmitted = "submitted"
)

// Limits applied to every survey definition.
const (
	MaxQuestionsPerSurvey      = 100
	MaxOptionsPerQuestion      = 20
	MaxQuotaGroups             = 20
	DefaultSurveyCap           = 1000
	MaxActiveSessionsPerPlayer = 32
)

const snapshotVersion = 1

// QuotaGroup is one sampling bucket with a hard sample limit.
type QuotaGroup struct {
	Group string
	Limit int
}

// Question is one survey question with an optional branch condition.
type Question struct {
	ID             string
	Options        []string
	ShowIfQuestion string
	ShowIfOption   string
}

// SurveySpec is the client supplied definition of one survey.
type SurveySpec struct {
	ID          string
	Questions   []Question
	Quotas      []QuotaGroup
	Anonymous   bool
	MaxSessions int
}

// Answer is one selected option.
type Answer struct {
	Option string
}

// AnswerRecord is one stored answer.
type AnswerRecord struct {
	QuestionID string
	Option     string
}

// Session is one player's survey attempt.
type Session struct {
	ID       string
	SurveyID string
	Player   string
	Group    string
	Status   string
	Answered int
}

// Receipt is the sealed result of one submission.
type Receipt struct {
	SessionID string
	SurveyID  string
	Group     string
	Anonymous bool
	Token     string
}

// GroupUsage reports one quota bucket.
type GroupUsage struct {
	Group     string
	Limit     int
	Used      int
	Remaining int
}

// QuotaState reports all buckets of one survey.
type QuotaState struct {
	SurveyID string
	Groups   []GroupUsage
	Total    int
}

type quotaRecord struct {
	group string
	limit int
	used  int
}

type surveyRecord struct {
	id          string
	questions   []Question
	quotas      []quotaRecord
	anonymous   bool
	maxSessions int
}

type sessionRecord struct {
	id       string
	surveyID string
	group    string
	status   string
	token    string
	owner    string
	player   string // deliberately empty for anonymous surveys
	answers  []AnswerRecord
}

// PlayerSurveyLedger owns survey definitions, sessions, quotas and dedupe tokens.
type PlayerSurveyLedger struct {
	mu sync.Mutex

	surveys         map[string]*surveyRecord
	surveyOrder     []string
	sessions        map[string]*sessionRecord
	sessionOrder    []string
	sessionByToken  map[string]string
	submittedTokens map[string]struct{}
	nextSession     uint64
}

// NewPlayerSurveyLedger builds an empty ledger.
func NewPlayerSurveyLedger() *PlayerSurveyLedger {
	return &PlayerSurveyLedger{
		surveys:         make(map[string]*surveyRecord),
		sessions:        make(map[string]*sessionRecord),
		sessionByToken:  make(map[string]string),
		submittedTokens: make(map[string]struct{}),
		nextSession:     1,
	}
}

// Define registers one survey definition.
func (l *PlayerSurveyLedger) Define(survey SurveySpec) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	normalized, err := normalizeSurvey(survey)
	if err != nil {
		return err
	}
	l.ensureInitializedLocked()
	if _, exists := l.surveys[normalized.id]; exists {
		return ErrDuplicateSurvey
	}

	record := &surveyRecord{
		id:          normalized.id,
		questions:   normalized.questions,
		anonymous:   normalized.anonymous,
		maxSessions: normalized.maxSessions,
		quotas:      make([]quotaRecord, len(normalized.quotas)),
	}
	for i, quota := range normalized.quotas {
		record.quotas[i] = quotaRecord{group: quota.Group, limit: quota.Limit}
	}
	l.surveys[record.id] = record
	l.surveyOrder = append(l.surveyOrder, record.id)
	return nil
}

// Eligible reports whether a player can still enter at least one survey.
func (l *PlayerSurveyLedger) Eligible(playerID string) (bool, error) {
	if isBlank(playerID) {
		return false, ErrInvalidPlayer
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	for _, surveyID := range l.surveyOrder {
		survey := l.surveys[surveyID]
		if survey == nil {
			continue
		}
		if _, submitted := l.submittedTokens[dedupeToken(surveyID, playerID)]; submitted {
			continue
		}
		if l.surveyHasCapacity(survey) {
			return true, nil
		}
	}
	return false, nil
}

// Start opens a session and reserves one quota seat.
func (l *PlayerSurveyLedger) Start(playerID, surveyID string) (Session, error) {
	if isBlank(playerID) {
		return Session{}, ErrInvalidPlayer
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	survey := l.surveys[surveyID]
	if survey == nil {
		return Session{}, ErrSurveyNotFound
	}

	token := dedupeToken(surveyID, playerID)
	if _, submitted := l.submittedTokens[token]; submitted {
		return Session{}, fmt.Errorf("%w: %w", ErrAlreadySubmitted, ErrNotEligible)
	}
	if existingID, exists := l.sessionByToken[token]; exists {
		if existing := l.sessions[existingID]; existing != nil && existing.status == SessionStarted {
			return Session{}, ErrSessionActive
		}
		return Session{}, fmt.Errorf("%w: %w", ErrAlreadySubmitted, ErrNotEligible)
	}

	group := ""
	for i := range survey.quotas {
		if survey.quotas[i].used < survey.quotas[i].limit {
			group = survey.quotas[i].group
			break
		}
	}
	if group == "" {
		return Session{}, ErrQuotaFull
	}

	if l.surveySessionCount(surveyID) >= survey.maxSessions {
		return Session{}, fmt.Errorf("%w: %w", ErrTooManySessions, ErrQuotaFull)
	}

	owner := playerOwnerKey(playerID)
	if l.activeSessionCountForOwner(owner) >= MaxActiveSessionsPerPlayer {
		return Session{}, fmt.Errorf("%w: %w", ErrTooManySessions, ErrSessionActive)
	}

	sessionID := l.allocateSessionID()
	session := &sessionRecord{
		id:       sessionID,
		surveyID: surveyID,
		group:    group,
		status:   SessionStarted,
		token:    token,
		owner:    owner,
	}
	if !survey.anonymous {
		session.player = playerID
	}
	for i := range survey.quotas {
		if survey.quotas[i].group == group {
			survey.quotas[i].used++
			break
		}
	}
	l.sessions[sessionID] = session
	l.sessionOrder = append(l.sessionOrder, sessionID)
	l.sessionByToken[token] = sessionID

	return Session{
		ID:       session.id,
		SurveyID: session.surveyID,
		Player:   playerID,
		Group:    session.group,
		Status:   session.status,
		Answered: 0,
	}, nil
}

// Answer stores one answer after branch and option validation.
func (l *PlayerSurveyLedger) Answer(sessionID, questionID string, answer Answer) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	session := l.sessions[sessionID]
	if session == nil {
		return ErrSessionNotFound
	}
	if session.status != SessionStarted {
		return ErrAlreadySubmitted
	}

	survey := l.surveys[session.surveyID]
	if survey == nil {
		return ErrSurveyNotFound
	}
	question := findQuestion(survey.questions, questionID)
	if question == nil {
		return ErrQuestionNotFound
	}
	for _, record := range session.answers {
		if record.QuestionID == questionID {
			return ErrAlreadyAnswered
		}
	}
	if question.ShowIfQuestion != "" && !questionIsShown(session.answers, question) {
		return ErrQuestionSkipped
	}
	if !containsString(question.Options, answer.Option) {
		return ErrInvalidAnswer
	}

	session.answers = append(session.answers, AnswerRecord{QuestionID: questionID, Option: answer.Option})
	return nil
}

// Submit seals one session and returns its receipt.
func (l *PlayerSurveyLedger) Submit(sessionID string) (Receipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session := l.sessions[sessionID]
	if session == nil {
		return Receipt{}, ErrSessionNotFound
	}
	if session.status == SessionSubmitted {
		return Receipt{}, ErrAlreadySubmitted
	}

	survey := l.surveys[session.surveyID]
	if survey == nil {
		return Receipt{}, ErrSurveyNotFound
	}

	session.status = SessionSubmitted
	l.submittedTokens[session.token] = struct{}{}
	return Receipt{
		SessionID: session.id,
		SurveyID:  session.surveyID,
		Group:     session.group,
		Anonymous: survey.anonymous,
		Token:     session.token,
	}, nil
}

// Quota reports the usage of every bucket of one survey.
func (l *PlayerSurveyLedger) Quota(surveyID string) (QuotaState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	survey := l.surveys[surveyID]
	if survey == nil {
		return QuotaState{}, ErrSurveyNotFound
	}
	state := QuotaState{SurveyID: surveyID, Groups: make([]GroupUsage, 0, len(survey.quotas))}
	for _, quota := range survey.quotas {
		state.Groups = append(state.Groups, GroupUsage{
			Group:     quota.group,
			Limit:     quota.limit,
			Used:      quota.used,
			Remaining: quota.limit - quota.used,
		})
		state.Total += quota.limit
	}
	return state, nil
}

// Questions lists the questions of one survey in definition order.
func (l *PlayerSurveyLedger) Questions(surveyID string) ([]Question, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	survey := l.surveys[surveyID]
	if survey == nil {
		return nil, ErrSurveyNotFound
	}
	return cloneQuestions(survey.questions), nil
}

// Status reports the status of one session.
func (l *PlayerSurveyLedger) Status(sessionID string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session := l.sessions[sessionID]
	if session == nil {
		return "", ErrSessionNotFound
	}
	return session.status, nil
}

// Answers lists the stored answers of one session.
func (l *PlayerSurveyLedger) Answers(sessionID string) ([]AnswerRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	session := l.sessions[sessionID]
	if session == nil {
		return nil, ErrSessionNotFound
	}
	return append([]AnswerRecord(nil), session.answers...), nil
}

// Snapshot serialises surveys, sessions, quotas and dedupe tokens.
func (l *PlayerSurveyLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snapshot := ledgerSnapshot{Version: snapshotVersion, NextSession: l.nextSession}
	for _, surveyID := range l.surveyOrder {
		survey := l.surveys[surveyID]
		if survey == nil {
			continue
		}
		item := surveySnapshot{
			ID:          survey.id,
			Questions:   cloneQuestions(survey.questions),
			Anonymous:   survey.anonymous,
			MaxSessions: survey.maxSessions,
			Quotas:      make([]QuotaGroup, 0, len(survey.quotas)),
			Used:        make([]int, 0, len(survey.quotas)),
		}
		for _, quota := range survey.quotas {
			item.Quotas = append(item.Quotas, QuotaGroup{Group: quota.group, Limit: quota.limit})
			item.Used = append(item.Used, quota.used)
		}
		snapshot.Surveys = append(snapshot.Surveys, item)
	}
	for _, sessionID := range l.sessionOrder {
		session := l.sessions[sessionID]
		if session == nil {
			continue
		}
		snapshot.Sessions = append(snapshot.Sessions, sessionSnapshot{
			ID:       session.id,
			SurveyID: session.surveyID,
			Group:    session.group,
			Status:   session.status,
			Token:    session.token,
			Owner:    session.owner,
			Player:   session.player,
			Answers:  append([]AnswerRecord(nil), session.answers...),
		})
	}
	for token := range l.submittedTokens {
		snapshot.DedupeTokens = append(snapshot.DedupeTokens, token)
	}
	sort.Strings(snapshot.DedupeTokens)

	return json.Marshal(snapshot)
}

// Restore replaces the ledger from a snapshot payload.
func (l *PlayerSurveyLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	var snapshot ledgerSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return wrapBadSnapshot(err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = errors.New("trailing json value")
		}
		return wrapBadSnapshot(err)
	}

	restored, err := buildLedgerSnapshot(snapshot)
	if err != nil {
		return wrapBadSnapshot(err)
	}

	l.surveys = restored.surveys
	l.surveyOrder = restored.surveyOrder
	l.sessions = restored.sessions
	l.sessionOrder = restored.sessionOrder
	l.sessionByToken = restored.sessionByToken
	l.submittedTokens = restored.submittedTokens
	l.nextSession = restored.nextSession
	return nil
}

type normalizedSurvey struct {
	id          string
	questions   []Question
	quotas      []QuotaGroup
	anonymous   bool
	maxSessions int
}

func normalizeSurvey(spec SurveySpec) (normalizedSurvey, error) {
	var result normalizedSurvey
	if isBlank(spec.ID) {
		return result, ErrInvalidSurvey
	}
	if len(spec.Questions) == 0 {
		return result, ErrInvalidSurvey
	}
	if len(spec.Questions) > MaxQuestionsPerSurvey {
		return result, ErrTooManyQuestions
	}

	questions := make([]Question, len(spec.Questions))
	seenQuestions := make(map[string]struct{}, len(spec.Questions))
	optionsByQuestion := make(map[string]map[string]struct{}, len(spec.Questions))
	for i, question := range spec.Questions {
		if isBlank(question.ID) {
			return normalizedSurvey{}, ErrInvalidSurvey
		}
		if _, exists := seenQuestions[question.ID]; exists {
			return normalizedSurvey{}, ErrInvalidSurvey
		}
		if len(question.Options) == 0 || len(question.Options) > MaxOptionsPerQuestion {
			return normalizedSurvey{}, ErrInvalidSurvey
		}
		if (question.ShowIfQuestion == "") != (question.ShowIfOption == "") {
			return normalizedSurvey{}, ErrInvalidSurvey
		}
		if question.ShowIfQuestion != "" {
			priorOptions, ok := optionsByQuestion[question.ShowIfQuestion]
			if !ok {
				return normalizedSurvey{}, ErrInvalidSurvey
			}
			if _, ok := priorOptions[question.ShowIfOption]; !ok {
				return normalizedSurvey{}, ErrInvalidSurvey
			}
		}

		options := make([]string, len(question.Options))
		optionSet := make(map[string]struct{}, len(question.Options))
		for j, option := range question.Options {
			if isBlank(option) {
				return normalizedSurvey{}, ErrInvalidSurvey
			}
			if _, exists := optionSet[option]; exists {
				return normalizedSurvey{}, ErrInvalidSurvey
			}
			optionSet[option] = struct{}{}
			options[j] = option
		}
		questions[i] = Question{
			ID:             question.ID,
			Options:        options,
			ShowIfQuestion: question.ShowIfQuestion,
			ShowIfOption:   question.ShowIfOption,
		}
		seenQuestions[question.ID] = struct{}{}
		optionsByQuestion[question.ID] = optionSet
	}

	if len(spec.Quotas) == 0 || len(spec.Quotas) > MaxQuotaGroups {
		return normalizedSurvey{}, ErrInvalidQuota
	}
	quotas := make([]QuotaGroup, len(spec.Quotas))
	seenGroups := make(map[string]struct{}, len(spec.Quotas))
	for i, quota := range spec.Quotas {
		if isBlank(quota.Group) || quota.Limit <= 0 {
			return normalizedSurvey{}, ErrInvalidQuota
		}
		if _, exists := seenGroups[quota.Group]; exists {
			return normalizedSurvey{}, ErrInvalidQuota
		}
		seenGroups[quota.Group] = struct{}{}
		quotas[i] = QuotaGroup{Group: quota.Group, Limit: quota.Limit}
	}

	if spec.MaxSessions < 0 {
		return normalizedSurvey{}, ErrInvalidSurvey
	}
	maxSessions := spec.MaxSessions
	if maxSessions == 0 {
		maxSessions = DefaultSurveyCap
	}

	return normalizedSurvey{
		id:          spec.ID,
		questions:   questions,
		quotas:      quotas,
		anonymous:   spec.Anonymous,
		maxSessions: maxSessions,
	}, nil
}

func (l *PlayerSurveyLedger) surveyHasCapacity(survey *surveyRecord) bool {
	if l.surveySessionCount(survey.id) >= survey.maxSessions {
		return false
	}
	for _, quota := range survey.quotas {
		if quota.used < quota.limit {
			return true
		}
	}
	return false
}

func (l *PlayerSurveyLedger) surveySessionCount(surveyID string) int {
	count := 0
	for _, session := range l.sessions {
		if session.surveyID == surveyID {
			count++
		}
	}
	return count
}

func (l *PlayerSurveyLedger) activeSessionCountForOwner(owner string) int {
	count := 0
	for _, session := range l.sessions {
		if session.owner == owner && session.status == SessionStarted {
			count++
		}
	}
	return count
}

func (l *PlayerSurveyLedger) allocateSessionID() string {
	for {
		id := fmt.Sprintf("sess-%d", l.nextSession)
		l.nextSession++
		if _, exists := l.sessions[id]; !exists {
			return id
		}
	}
}

func (l *PlayerSurveyLedger) ensureInitializedLocked() {
	if l.surveys == nil {
		l.surveys = make(map[string]*surveyRecord)
	}
	if l.sessions == nil {
		l.sessions = make(map[string]*sessionRecord)
	}
	if l.sessionByToken == nil {
		l.sessionByToken = make(map[string]string)
	}
	if l.submittedTokens == nil {
		l.submittedTokens = make(map[string]struct{})
	}
	if l.nextSession == 0 {
		l.nextSession = 1
	}
}

func findQuestion(questions []Question, questionID string) *Question {
	for i := range questions {
		if questions[i].ID == questionID {
			return &questions[i]
		}
	}
	return nil
}

func questionIsShown(answers []AnswerRecord, question *Question) bool {
	if question.ShowIfQuestion == "" {
		return true
	}
	for _, answer := range answers {
		if answer.QuestionID == question.ShowIfQuestion {
			return answer.Option == question.ShowIfOption
		}
	}
	return false
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func cloneQuestions(questions []Question) []Question {
	cloned := make([]Question, len(questions))
	for i, question := range questions {
		cloned[i] = Question{
			ID:             question.ID,
			Options:        append([]string(nil), question.Options...),
			ShowIfQuestion: question.ShowIfQuestion,
			ShowIfOption:   question.ShowIfOption,
		}
	}
	return cloned
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func dedupeToken(surveyID, playerID string) string {
	sum := sha256.Sum256([]byte("survey\x00" + surveyID + "\x00player\x00" + playerID))
	return hex.EncodeToString(sum[:])
}

func playerOwnerKey(playerID string) string {
	sum := sha256.Sum256([]byte("player\x00" + playerID))
	return hex.EncodeToString(sum[:])
}

type ledgerSnapshot struct {
	Version      int               `json:"version"`
	Surveys      []surveySnapshot  `json:"surveys"`
	Sessions     []sessionSnapshot `json:"sessions"`
	NextSession  uint64            `json:"next_session"`
	DedupeTokens []string          `json:"dedupe_tokens"`
}

type surveySnapshot struct {
	ID          string       `json:"id"`
	Questions   []Question   `json:"questions"`
	Quotas      []QuotaGroup `json:"quotas"`
	Used        []int        `json:"used"`
	Anonymous   bool         `json:"anonymous"`
	MaxSessions int          `json:"max_sessions"`
}

type sessionSnapshot struct {
	ID       string         `json:"id"`
	SurveyID string         `json:"survey_id"`
	Group    string         `json:"group"`
	Status   string         `json:"status"`
	Token    string         `json:"token"`
	Owner    string         `json:"owner"`
	Player   string         `json:"player,omitempty"`
	Answers  []AnswerRecord `json:"answers"`
}

func buildLedgerSnapshot(snapshot ledgerSnapshot) (*PlayerSurveyLedger, error) {
	if snapshot.Version != snapshotVersion {
		return nil, errors.New("unsupported snapshot version")
	}

	restored := NewPlayerSurveyLedger()
	restored.nextSession = snapshot.NextSession
	if restored.nextSession == 0 {
		restored.nextSession = 1
	}

	type quotaCounts struct {
		byGroup map[string]int
		used    []int
	}
	usage := make(map[string]*quotaCounts, len(snapshot.Surveys))
	for _, item := range snapshot.Surveys {
		normalized, err := normalizeSurvey(SurveySpec{
			ID:          item.ID,
			Questions:   item.Questions,
			Quotas:      item.Quotas,
			Anonymous:   item.Anonymous,
			MaxSessions: item.MaxSessions,
		})
		if err != nil {
			return nil, err
		}
		if _, exists := restored.surveys[normalized.id]; exists {
			return nil, errors.New("duplicate survey in snapshot")
		}
		if len(item.Used) != len(normalized.quotas) {
			return nil, errors.New("quota usage length mismatch")
		}
		record := &surveyRecord{
			id:          normalized.id,
			questions:   normalized.questions,
			anonymous:   normalized.anonymous,
			maxSessions: normalized.maxSessions,
			quotas:      make([]quotaRecord, len(normalized.quotas)),
		}
		counts := &quotaCounts{byGroup: make(map[string]int, len(normalized.quotas)), used: make([]int, len(normalized.quotas))}
		for i, quota := range normalized.quotas {
			record.quotas[i] = quotaRecord{group: quota.Group, limit: quota.Limit}
			counts.byGroup[quota.Group] = i
		}
		restored.surveys[record.id] = record
		restored.surveyOrder = append(restored.surveyOrder, record.id)
		usage[record.id] = counts
	}

	surveySessionCounts := make(map[string]int, len(snapshot.Surveys))
	activeByOwner := make(map[string]int)
	for _, item := range snapshot.Sessions {
		if isBlank(item.ID) {
			return nil, errors.New("blank session id")
		}
		if _, exists := restored.sessions[item.ID]; exists {
			return nil, errors.New("duplicate session id")
		}
		survey := restored.surveys[item.SurveyID]
		if survey == nil {
			return nil, errors.New("session refers to unknown survey")
		}
		if item.Status != SessionStarted && item.Status != SessionSubmitted {
			return nil, errors.New("invalid session status")
		}
		if isBlank(item.Token) || isBlank(item.Owner) {
			return nil, errors.New("session is missing a token")
		}
		if _, exists := restored.sessionByToken[item.Token]; exists {
			return nil, errors.New("duplicate session token")
		}
		if survey.anonymous && item.Player != "" {
			return nil, errors.New("anonymous session contains a player identifier")
		}
		groupIndex, ok := usage[survey.id].byGroup[item.Group]
		if !ok {
			return nil, errors.New("session refers to unknown quota group")
		}
		if err := validateStoredAnswers(survey, item.Answers); err != nil {
			return nil, err
		}

		record := &sessionRecord{
			id:       item.ID,
			surveyID: item.SurveyID,
			group:    item.Group,
			status:   item.Status,
			token:    item.Token,
			owner:    item.Owner,
			player:   item.Player,
			answers:  append([]AnswerRecord(nil), item.Answers...),
		}
		restored.sessions[record.id] = record
		restored.sessionOrder = append(restored.sessionOrder, record.id)
		restored.sessionByToken[record.token] = record.id
		usage[survey.id].used[groupIndex]++
		surveySessionCounts[survey.id]++
		if record.status == SessionStarted {
			activeByOwner[record.owner]++
			if activeByOwner[record.owner] > MaxActiveSessionsPerPlayer {
				return nil, errors.New("player active session limit exceeded in snapshot")
			}
		}
	}

	for surveyID, survey := range restored.surveys {
		if surveySessionCounts[surveyID] > survey.maxSessions {
			return nil, errors.New("survey session limit exceeded in snapshot")
		}
		counts := usage[surveyID]
		var itemSnapshot *surveySnapshot
		for i := range snapshot.Surveys {
			if snapshot.Surveys[i].ID == surveyID {
				itemSnapshot = &snapshot.Surveys[i]
				break
			}
		}
		if itemSnapshot == nil {
			return nil, errors.New("missing survey in snapshot")
		}
		for i := range survey.quotas {
			expected := counts.used[i]
			if expected > survey.quotas[i].limit {
				return nil, errors.New("quota usage exceeds limit")
			}
			if itemSnapshot.Used[i] != expected {
				return nil, errors.New("quota usage mismatch")
			}
			survey.quotas[i].used = expected
		}
	}

	seenDedupe := make(map[string]struct{}, len(snapshot.DedupeTokens))
	for _, token := range snapshot.DedupeTokens {
		if isBlank(token) {
			return nil, errors.New("blank dedupe token")
		}
		if _, exists := seenDedupe[token]; exists {
			return nil, errors.New("duplicate dedupe token")
		}
		seenDedupe[token] = struct{}{}
	}
	for _, session := range restored.sessions {
		if session.status != SessionSubmitted {
			continue
		}
		if _, ok := seenDedupe[session.token]; !ok {
			return nil, errors.New("submitted session token is not recorded")
		}
	}
	for token := range seenDedupe {
		sessionID, ok := restored.sessionByToken[token]
		if !ok {
			return nil, errors.New("dedupe token has no session")
		}
		if restored.sessions[sessionID].status != SessionSubmitted {
			return nil, errors.New("dedupe token belongs to an active session")
		}
		restored.submittedTokens[token] = struct{}{}
	}

	return restored, nil
}

func validateStoredAnswers(survey *surveyRecord, answers []AnswerRecord) error {
	byQuestion := make(map[string]AnswerRecord, len(answers))
	for _, answer := range answers {
		question := findQuestion(survey.questions, answer.QuestionID)
		if question == nil {
			return errors.New("answer refers to unknown question")
		}
		if !containsString(question.Options, answer.Option) {
			return errors.New("answer refers to unknown option")
		}
		if _, exists := byQuestion[answer.QuestionID]; exists {
			return errors.New("duplicate stored answer")
		}
		byQuestion[answer.QuestionID] = answer
	}
	for _, question := range survey.questions {
		if question.ShowIfQuestion == "" {
			continue
		}
		condition, answered := byQuestion[question.ShowIfQuestion]
		if _, present := byQuestion[question.ID]; present && (!answered || condition.Option != question.ShowIfOption) {
			return errors.New("stored answer violates branch condition")
		}
	}
	return nil
}

func wrapBadSnapshot(err error) error {
	return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
}
