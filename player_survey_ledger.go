package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Session status values.
const (
	SessionStarted   = "started"
	SessionSubmitted = "submitted"
)

// Limits applied to every survey definition.
const (
	MaxQuestionsPerSurvey = 100
	MaxOptionsPerQuestion = 20
	MaxQuotaGroups        = 20
	DefaultSurveyCap      = 1000
)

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

// PlayerSurveyLedger owns survey definitions, sessions, quotas and dedupe tokens.
type PlayerSurveyLedger struct {
	mu sync.Mutex
}

// NewPlayerSurveyLedger builds an empty ledger.
func NewPlayerSurveyLedger() *PlayerSurveyLedger {
	return &PlayerSurveyLedger{}
}

// Define registers one survey definition.
func (l *PlayerSurveyLedger) Define(survey SurveySpec) error {
	return errNotImplemented
}

// Eligible reports whether a player can still enter at least one survey.
func (l *PlayerSurveyLedger) Eligible(playerID string) (bool, error) {
	return false, errNotImplemented
}

// Start opens a session and reserves one quota seat.
func (l *PlayerSurveyLedger) Start(playerID, surveyID string) (Session, error) {
	return Session{}, errNotImplemented
}

// Answer stores one answer after branch and option validation.
func (l *PlayerSurveyLedger) Answer(sessionID, questionID string, answer Answer) error {
	return errNotImplemented
}

// Submit seals one session and returns its receipt.
func (l *PlayerSurveyLedger) Submit(sessionID string) (Receipt, error) {
	return Receipt{}, errNotImplemented
}

// Quota reports the usage of every bucket of one survey.
func (l *PlayerSurveyLedger) Quota(surveyID string) (QuotaState, error) {
	return QuotaState{}, errNotImplemented
}

// Questions lists the questions of one survey in definition order.
func (l *PlayerSurveyLedger) Questions(surveyID string) ([]Question, error) {
	return nil, errNotImplemented
}

// Status reports the status of one session.
func (l *PlayerSurveyLedger) Status(sessionID string) (string, error) {
	return "", errNotImplemented
}

// Answers lists the stored answers of one session.
func (l *PlayerSurveyLedger) Answers(sessionID string) ([]AnswerRecord, error) {
	return nil, errNotImplemented
}

// Snapshot serialises surveys, sessions, quotas and dedupe tokens.
func (l *PlayerSurveyLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (l *PlayerSurveyLedger) Restore(data []byte) error {
	return errNotImplemented
}
