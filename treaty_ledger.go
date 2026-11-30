package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidArgument = errors.New("invalid argument")
	ErrInvalidParty    = errors.New("invalid treaty party")
	ErrInvalidKind     = errors.New("invalid treaty kind")
	ErrInvalidTerms    = errors.New("invalid treaty terms")
	ErrDuplicateTreaty = errors.New("duplicate treaty for guild pair")
	ErrTreatyNotFound  = errors.New("treaty not found")
	ErrNotParty        = errors.New("guild is not a treaty party")
	ErrOutOfOrder      = errors.New("signature out of order")
	ErrAlreadySigned   = errors.New("guild already signed this treaty")
	ErrNotRatified     = errors.New("treaty is not fully ratified")
	ErrActiveLimit     = errors.New("active treaty limit reached")
	ErrInvalidState    = errors.New("invalid state transition")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// TreatyID identifies one treaty between two guilds.
type TreatyID string

// TreatyKind is the diplomatic category of a treaty.
type TreatyKind int

// Supported treaty kinds.
const (
	TreatyNonAggression TreatyKind = iota
	TreatyDefense
	TreatyCeasefire
)

// Treaty states.
const (
	TreatyProposed = "proposed"
	TreatyRatified = "ratified"
	TreatyActive   = "active"
	TreatyExpired  = "expired"
	TreatyBroken   = "broken"
)

// Reason explains why a war declaration is refused.
type Reason string

// Reasons reported by CanDeclareWar.
const (
	ReasonNone         Reason = ""
	ReasonActiveTreaty Reason = "active_treaty"
	ReasonCooldown     Reason = "ceasefire_cooldown"
)

// Terms carries the duration and resource pledge of a treaty.
type Terms struct {
	Duration time.Duration
	Resource int64
}

// Treaty is one diplomatic agreement.
type Treaty struct {
	ID       TreatyID
	Kind     TreatyKind
	From     string
	To       string
	Status   string
	Terms    Terms
	SignedBy []string
	StartsAt time.Time
	EndsAt   time.Time
}

// TreatyLedger stores treaties, signature progress, cooldowns and reputation.
type TreatyLedger struct {
	maxActive int
	cooldown  time.Duration
	penalty   int
}

// NewTreatyLedger builds an empty ledger with the given limits and penalties.
func NewTreatyLedger(maxActive int, cooldown time.Duration, penalty int) *TreatyLedger {
	return &TreatyLedger{maxActive: maxActive, cooldown: cooldown, penalty: penalty}
}

// Propose files a treaty between two guilds.
func (l *TreatyLedger) Propose(from, to string, kind TreatyKind, terms Terms, now time.Time) (TreatyID, error) {
	return "", errNotImplemented
}

// Counter replaces the terms of a treaty that is not in force yet.
func (l *TreatyLedger) Counter(treatyID string, guild string, terms Terms, now time.Time) error {
	return errNotImplemented
}

// Ratify records the signature of one guild.
func (l *TreatyLedger) Ratify(treatyID, guild string, signer string, now time.Time) error {
	return errNotImplemented
}

// Activate puts a fully ratified treaty in force.
func (l *TreatyLedger) Activate(treatyID string, now time.Time) error {
	return errNotImplemented
}

// Renew extends an active treaty by one further term.
func (l *TreatyLedger) Renew(treatyID string, now time.Time) error {
	return errNotImplemented
}

// Break terminates an active treaty from one side.
func (l *TreatyLedger) Break(treatyID, guild string, now time.Time) error {
	return errNotImplemented
}

// Expire settles every active treaty whose end time has been reached.
func (l *TreatyLedger) Expire(now time.Time) ([]TreatyID, error) {
	return nil, errNotImplemented
}

// Status lists every treaty involving the guild.
func (l *TreatyLedger) Status(guild string) ([]Treaty, error) {
	return nil, errNotImplemented
}

// CanDeclareWar reports whether a may declare war on b at the given moment.
func (l *TreatyLedger) CanDeclareWar(a, b string, now time.Time) (bool, Reason, error) {
	return false, ReasonNone, errNotImplemented
}

// Exhaustion reports how many counterparties currently block a war declaration.
func (l *TreatyLedger) Exhaustion(guild string) (int, error) {
	return 0, errNotImplemented
}

// Reputation reports the accumulated reputation balance of a guild.
func (l *TreatyLedger) Reputation(guild string) (int, error) {
	return 0, errNotImplemented
}

// RecordViolation marks that a guild violated the treaty first.
func (l *TreatyLedger) RecordViolation(treatyID, guild string, now time.Time) error {
	return errNotImplemented
}

// Dissolve terminates every treaty of a dissolved guild.
func (l *TreatyLedger) Dissolve(guild string, now time.Time) error {
	return errNotImplemented
}

// Snapshot serialises treaties, signatures, cooldowns and reputation.
func (l *TreatyLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (l *TreatyLedger) Restore(data []byte) error {
	return errNotImplemented
}
