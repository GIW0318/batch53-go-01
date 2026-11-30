package task

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

type treatyRecord struct {
	ID            TreatyID
	Kind          TreatyKind
	From          string
	To            string
	Status        string
	Terms         Terms
	SignedBy      []string
	StartsAt      time.Time
	EndsAt        time.Time
	FirstViolator string
	ViolatedAt    time.Time
}

type pairKey struct {
	A string
	B string
}

type cooldownPeriod struct {
	Start time.Time
	Until time.Time
}

// TreatyLedger stores treaties, signature progress, cooldowns and reputation.
type TreatyLedger struct {
	mu         sync.Mutex
	maxActive  int
	cooldown   time.Duration
	penalty    int
	treaties   map[TreatyID]*treatyRecord
	nextID     uint64
	reputation map[string]int
	cooldowns  map[pairKey]cooldownPeriod
	lastNow    time.Time
}

// NewTreatyLedger builds an empty ledger with the given limits and penalties.
func NewTreatyLedger(maxActive int, cooldown time.Duration, penalty int) *TreatyLedger {
	if maxActive < 0 {
		maxActive = 0
	}
	if cooldown < 0 {
		cooldown = 0
	}
	return &TreatyLedger{
		maxActive:  maxActive,
		cooldown:   cooldown,
		penalty:    penalty,
		treaties:   make(map[TreatyID]*treatyRecord),
		reputation: make(map[string]int),
		cooldowns:  make(map[pairKey]cooldownPeriod),
	}
}

// Propose files a treaty between two guilds.
func (l *TreatyLedger) Propose(from, to string, kind TreatyKind, terms Terms, now time.Time) (TreatyID, error) {
	from = normalizeGuild(from)
	to = normalizeGuild(to)
	if !validParties(from, to) {
		return "", ErrInvalidParty
	}
	if !validKind(kind) {
		return "", ErrInvalidKind
	}
	if !validTerms(terms) {
		return "", ErrInvalidTerms
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.touch(now)

	for _, treaty := range l.treaties {
		if samePair(treaty.From, treaty.To, from, to) &&
			treaty.Kind == kind && duplicateStatus(treaty.Status) {
			return "", ErrDuplicateTreaty
		}
	}

	l.nextID++
	id := TreatyID(fmt.Sprintf("treaty-%020d", l.nextID))
	l.treaties[id] = &treatyRecord{
		ID:       id,
		Kind:     kind,
		From:     from,
		To:       to,
		Status:   TreatyProposed,
		Terms:    terms,
		SignedBy: []string{},
	}
	return id, nil
}

// Counter replaces the terms of a treaty that is not in force yet.
func (l *TreatyLedger) Counter(treatyID string, guild string, terms Terms, now time.Time) error {
	guild = normalizeGuild(guild)

	l.mu.Lock()
	defer l.mu.Unlock()

	treaty, ok := l.treaties[TreatyID(treatyID)]
	if !ok {
		return ErrTreatyNotFound
	}
	if !treaty.hasParty(guild) {
		return ErrNotParty
	}
	if treaty.Status != TreatyProposed && treaty.Status != TreatyRatified {
		return ErrInvalidState
	}
	if !validTerms(terms) {
		return ErrInvalidTerms
	}

	l.touch(now)
	treaty.Terms = terms
	treaty.Status = TreatyProposed
	treaty.SignedBy = []string{}
	treaty.StartsAt = time.Time{}
	treaty.EndsAt = time.Time{}
	treaty.FirstViolator = ""
	treaty.ViolatedAt = time.Time{}
	return nil
}

// Ratify records the signature of one guild.
func (l *TreatyLedger) Ratify(treatyID, guild string, signer string, now time.Time) error {
	guild = normalizeGuild(guild)
	signer = strings.TrimSpace(signer)

	l.mu.Lock()
	defer l.mu.Unlock()

	treaty, ok := l.treaties[TreatyID(treatyID)]
	if !ok {
		return ErrTreatyNotFound
	}
	if !treaty.hasParty(guild) {
		return ErrNotParty
	}
	if signer == "" {
		return ErrInvalidArgument
	}
	if treaty.hasSigned(guild) {
		return ErrAlreadySigned
	}
	if treaty.Status != TreatyProposed && treaty.Status != TreatyRatified {
		return ErrInvalidState
	}
	if guild == treaty.To && !treaty.hasSigned(treaty.From) {
		return ErrOutOfOrder
	}

	l.touch(now)
	treaty.SignedBy = append(treaty.SignedBy, guild)
	if treaty.hasSigned(treaty.From) && treaty.hasSigned(treaty.To) {
		treaty.Status = TreatyRatified
	}
	return nil
}

// Activate puts a fully ratified treaty in force.
func (l *TreatyLedger) Activate(treatyID string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	treaty, ok := l.treaties[TreatyID(treatyID)]
	if !ok {
		return ErrTreatyNotFound
	}
	if treaty.Status == TreatyActive || treaty.Status == TreatyExpired || treaty.Status == TreatyBroken {
		return ErrInvalidState
	}
	if treaty.Status != TreatyRatified || !treaty.hasSigned(treaty.From) || !treaty.hasSigned(treaty.To) {
		return ErrNotRatified
	}
	if l.activeCount(treaty.From) >= l.maxActive || l.activeCount(treaty.To) >= l.maxActive {
		return ErrActiveLimit
	}

	l.touch(now)
	treaty.Status = TreatyActive
	treaty.StartsAt = now
	treaty.EndsAt = now.Add(treaty.Terms.Duration)
	return nil
}

// Renew extends an active treaty by one further term.
func (l *TreatyLedger) Renew(treatyID string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	treaty, ok := l.treaties[TreatyID(treatyID)]
	if !ok {
		return ErrTreatyNotFound
	}
	if treaty.Status != TreatyActive {
		return ErrInvalidState
	}

	l.touch(now)
	treaty.EndsAt = treaty.EndsAt.Add(treaty.Terms.Duration)
	return nil
}

// Break terminates an active treaty from one side.
func (l *TreatyLedger) Break(treatyID, guild string, now time.Time) error {
	guild = normalizeGuild(guild)

	l.mu.Lock()
	defer l.mu.Unlock()

	treaty, ok := l.treaties[TreatyID(treatyID)]
	if !ok {
		return ErrTreatyNotFound
	}
	if !treaty.hasParty(guild) {
		return ErrNotParty
	}
	if treaty.Status != TreatyActive {
		return ErrInvalidState
	}

	l.touch(now)
	if treaty.FirstViolator == "" {
		l.adjustReputation(guild, -l.penalty)
	} else if treaty.FirstViolator == guild {
		// The first violator was already penalised by RecordViolation.
	}
	// A party exiting after the other side's first violation is not penalised.

	treaty.Status = TreatyBroken
	l.addCooldown(pairFor(treaty.From, treaty.To), now)
	return nil
}

// Expire settles every active treaty whose end time has been reached.
func (l *TreatyLedger) Expire(now time.Time) ([]TreatyID, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.touch(now)
	expired := make([]TreatyID, 0)
	for _, treaty := range l.treaties {
		if treaty.Status != TreatyActive || treaty.EndsAt.After(now) {
			continue
		}
		treaty.Status = TreatyExpired
		l.addCooldown(pairFor(treaty.From, treaty.To), treaty.EndsAt)
		expired = append(expired, treaty.ID)
	}
	sort.Slice(expired, func(i, j int) bool { return string(expired[i]) < string(expired[j]) })
	return expired, nil
}

// Status lists every treaty involving the guild.
func (l *TreatyLedger) Status(guild string) ([]Treaty, error) {
	guild = normalizeGuild(guild)

	l.mu.Lock()
	defer l.mu.Unlock()

	result := make([]Treaty, 0)
	for _, treaty := range l.treaties {
		if treaty.hasParty(guild) {
			result = append(result, treaty.public())
		}
	}
	sort.Slice(result, func(i, j int) bool { return string(result[i].ID) < string(result[j].ID) })
	return result, nil
}

// CanDeclareWar reports whether a may declare war on b at the given moment.
func (l *TreatyLedger) CanDeclareWar(a, b string, now time.Time) (bool, Reason, error) {
	a = normalizeGuild(a)
	b = normalizeGuild(b)
	if !validParties(a, b) {
		return false, ReasonNone, ErrInvalidParty
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.touch(now)
	for _, treaty := range l.treaties {
		if treaty.Status == TreatyActive && samePair(treaty.From, treaty.To, a, b) {
			return false, ReasonActiveTreaty, nil
		}
	}
	if period, ok := l.cooldowns[pairFor(a, b)]; ok && period.blocks(now) {
		return false, ReasonCooldown, nil
	}
	return true, ReasonNone, nil
}

// Exhaustion reports how many counterparties currently block a war declaration.
func (l *TreatyLedger) Exhaustion(guild string) (int, error) {
	guild = normalizeGuild(guild)

	l.mu.Lock()
	defer l.mu.Unlock()

	blocked := make(map[string]struct{})
	for _, treaty := range l.treaties {
		if treaty.Status != TreatyActive || !treaty.hasParty(guild) {
			continue
		}
		blocked[treaty.otherParty(guild)] = struct{}{}
	}

	now := l.lastNow
	for key, period := range l.cooldowns {
		if !period.blocks(now) {
			continue
		}
		switch guild {
		case key.A:
			blocked[key.B] = struct{}{}
		case key.B:
			blocked[key.A] = struct{}{}
		}
	}
	return len(blocked), nil
}

// Reputation reports the accumulated reputation balance of a guild.
func (l *TreatyLedger) Reputation(guild string) (int, error) {
	guild = normalizeGuild(guild)

	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reputation[guild], nil
}

// RecordViolation marks that a guild violated the treaty first.
func (l *TreatyLedger) RecordViolation(treatyID, guild string, now time.Time) error {
	guild = normalizeGuild(guild)

	l.mu.Lock()
	defer l.mu.Unlock()

	treaty, ok := l.treaties[TreatyID(treatyID)]
	if !ok {
		return ErrTreatyNotFound
	}
	if !treaty.hasParty(guild) {
		return ErrNotParty
	}
	if treaty.Status != TreatyActive {
		return ErrInvalidState
	}
	if treaty.FirstViolator == guild {
		return nil
	}
	if treaty.FirstViolator != "" {
		return ErrInvalidState
	}

	l.touch(now)
	treaty.FirstViolator = guild
	treaty.ViolatedAt = now
	l.adjustReputation(guild, -l.penalty)
	return nil
}

// Dissolve terminates every treaty of a dissolved guild.
func (l *TreatyLedger) Dissolve(guild string, now time.Time) error {
	guild = normalizeGuild(guild)
	if guild == "" {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.touch(now)
	for _, treaty := range l.treaties {
		if !treaty.hasParty(guild) {
			continue
		}
		switch treaty.Status {
		case TreatyProposed, TreatyRatified:
			treaty.Status = TreatyBroken
		case TreatyActive:
			treaty.Status = TreatyBroken
			l.addCooldown(pairFor(treaty.From, treaty.To), now)
		}
	}
	return nil
}

const (
	snapshotMagic   = "gsb.batch53-go-game-dev2-02/treaty-ledger"
	snapshotVersion = 1
)

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	Data     json.RawMessage `json:"data"`
}

type snapshotData struct {
	MaxActive  int                     `json:"max_active"`
	Cooldown   time.Duration           `json:"cooldown"`
	Penalty    int                     `json:"penalty"`
	NextID     uint64                  `json:"next_id"`
	LastNow    time.Time               `json:"last_now"`
	Treaties   []snapshotTreaty        `json:"treaties"`
	Reputation map[string]int          `json:"reputation"`
	Cooldowns  []snapshotCooldownEntry `json:"cooldowns"`
}

type snapshotTreaty struct {
	ID            TreatyID   `json:"id"`
	Kind          TreatyKind `json:"kind"`
	From          string     `json:"from"`
	To            string     `json:"to"`
	Status        string     `json:"status"`
	Terms         Terms      `json:"terms"`
	SignedBy      []string   `json:"signed_by"`
	StartsAt      time.Time  `json:"starts_at"`
	EndsAt        time.Time  `json:"ends_at"`
	FirstViolator string     `json:"first_violator,omitempty"`
	ViolatedAt    time.Time  `json:"violated_at,omitempty"`
}

type snapshotCooldownEntry struct {
	A     string    `json:"a"`
	B     string    `json:"b"`
	Start time.Time `json:"start"`
	Until time.Time `json:"until"`
}

// Snapshot serialises treaties, signatures, cooldowns and reputation.
func (l *TreatyLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	data := snapshotData{
		MaxActive:  l.maxActive,
		Cooldown:   l.cooldown,
		Penalty:    l.penalty,
		NextID:     l.nextID,
		LastNow:    l.lastNow,
		Treaties:   make([]snapshotTreaty, 0, len(l.treaties)),
		Reputation: make(map[string]int, len(l.reputation)),
		Cooldowns:  make([]snapshotCooldownEntry, 0, len(l.cooldowns)),
	}
	for _, treaty := range l.treaties {
		data.Treaties = append(data.Treaties, snapshotTreaty{
			ID:            treaty.ID,
			Kind:          treaty.Kind,
			From:          treaty.From,
			To:            treaty.To,
			Status:        treaty.Status,
			Terms:         treaty.Terms,
			SignedBy:      append([]string(nil), treaty.SignedBy...),
			StartsAt:      treaty.StartsAt,
			EndsAt:        treaty.EndsAt,
			FirstViolator: treaty.FirstViolator,
			ViolatedAt:    treaty.ViolatedAt,
		})
	}
	sort.Slice(data.Treaties, func(i, j int) bool { return string(data.Treaties[i].ID) < string(data.Treaties[j].ID) })
	for guild, value := range l.reputation {
		data.Reputation[guild] = value
	}
	for key, period := range l.cooldowns {
		data.Cooldowns = append(data.Cooldowns, snapshotCooldownEntry{
			A:     key.A,
			B:     key.B,
			Start: period.Start,
			Until: period.Until,
		})
	}
	sort.Slice(data.Cooldowns, func(i, j int) bool {
		if data.Cooldowns[i].A == data.Cooldowns[j].A {
			return data.Cooldowns[i].B < data.Cooldowns[j].B
		}
		return data.Cooldowns[i].A < data.Cooldowns[j].A
	})

	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		Data:     raw,
	}
	return json.Marshal(envelope)
}

// Restore replaces the ledger from a snapshot payload.
func (l *TreatyLedger) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.maxActive = restored.maxActive
	l.cooldown = restored.cooldown
	l.penalty = restored.penalty
	l.treaties = restored.treaties
	l.nextID = restored.nextID
	l.reputation = restored.reputation
	l.cooldowns = restored.cooldowns
	l.lastNow = restored.lastNow
	return nil
}

type decodedSnapshot struct {
	maxActive  int
	cooldown   time.Duration
	penalty    int
	nextID     uint64
	lastNow    time.Time
	treaties   map[TreatyID]*treatyRecord
	reputation map[string]int
	cooldowns  map[pairKey]cooldownPeriod
}

func decodeSnapshot(data []byte) (*decodedSnapshot, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Data) == 0 {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Data)
	wantChecksum := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(envelope.Checksum), []byte(wantChecksum)) != 1 {
		return nil, ErrBadSnapshot
	}

	var payload snapshotData
	if err := json.Unmarshal(envelope.Data, &payload); err != nil {
		return nil, err
	}
	if payload.MaxActive < 0 || payload.Cooldown < 0 {
		return nil, ErrBadSnapshot
	}

	state := &decodedSnapshot{
		maxActive:  payload.MaxActive,
		cooldown:   payload.Cooldown,
		penalty:    payload.Penalty,
		nextID:     payload.NextID,
		lastNow:    payload.LastNow,
		treaties:   make(map[TreatyID]*treatyRecord, len(payload.Treaties)),
		reputation: make(map[string]int, len(payload.Reputation)),
		cooldowns:  make(map[pairKey]cooldownPeriod, len(payload.Cooldowns)),
	}

	for _, saved := range payload.Treaties {
		from := normalizeGuild(saved.From)
		to := normalizeGuild(saved.To)
		if saved.ID == "" || from != saved.From || to != saved.To || !validParties(from, to) ||
			!validKind(saved.Kind) || !validTerms(saved.Terms) || !validStatus(saved.Status) {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.treaties[saved.ID]; exists {
			return nil, ErrBadSnapshot
		}
		signedBy, ok := validateSignatures(from, to, saved.Status, saved.SignedBy)
		if !ok {
			return nil, ErrBadSnapshot
		}
		if saved.FirstViolator != "" {
			if saved.FirstViolator != from && saved.FirstViolator != to {
				return nil, ErrBadSnapshot
			}
			if saved.Status == TreatyProposed || saved.Status == TreatyRatified {
				return nil, ErrBadSnapshot
			}
		}
		state.treaties[saved.ID] = &treatyRecord{
			ID:            saved.ID,
			Kind:          saved.Kind,
			From:          from,
			To:            to,
			Status:        saved.Status,
			Terms:         saved.Terms,
			SignedBy:      signedBy,
			StartsAt:      saved.StartsAt,
			EndsAt:        saved.EndsAt,
			FirstViolator: saved.FirstViolator,
			ViolatedAt:    saved.ViolatedAt,
		}
	}

	for guild, value := range payload.Reputation {
		if guild == "" || normalizeGuild(guild) != guild {
			return nil, ErrBadSnapshot
		}
		state.reputation[guild] = value
	}
	for _, saved := range payload.Cooldowns {
		if !validParties(saved.A, saved.B) || saved.Start.After(saved.Until) {
			return nil, ErrBadSnapshot
		}
		key := pairFor(saved.A, saved.B)
		if _, exists := state.cooldowns[key]; exists {
			return nil, ErrBadSnapshot
		}
		state.cooldowns[key] = cooldownPeriod{Start: saved.Start, Until: saved.Until}
	}

	return state, nil
}

func normalizeGuild(guild string) string {
	return strings.TrimSpace(guild)
}

func validParties(a, b string) bool {
	return a != "" && b != "" && a != b
}

func validKind(kind TreatyKind) bool {
	return kind == TreatyNonAggression || kind == TreatyDefense || kind == TreatyCeasefire
}

func validTerms(terms Terms) bool {
	return terms.Duration > 0 && terms.Resource >= 0
}

func validStatus(status string) bool {
	switch status {
	case TreatyProposed, TreatyRatified, TreatyActive, TreatyExpired, TreatyBroken:
		return true
	default:
		return false
	}
}

func duplicateStatus(status string) bool {
	return status == TreatyProposed || status == TreatyRatified || status == TreatyActive
}

func samePair(a, b, c, d string) bool {
	return (a == c && b == d) || (a == d && b == c)
}

func pairFor(a, b string) pairKey {
	if a > b {
		a, b = b, a
	}
	return pairKey{A: a, B: b}
}

func (t *treatyRecord) hasParty(guild string) bool {
	return guild != "" && (guild == t.From || guild == t.To)
}

func (t *treatyRecord) otherParty(guild string) string {
	if guild == t.From {
		return t.To
	}
	return t.From
}

func (t *treatyRecord) hasSigned(guild string) bool {
	for _, signer := range t.SignedBy {
		if signer == guild {
			return true
		}
	}
	return false
}

func (t *treatyRecord) public() Treaty {
	return Treaty{
		ID:       t.ID,
		Kind:     t.Kind,
		From:     t.From,
		To:       t.To,
		Status:   t.Status,
		Terms:    t.Terms,
		SignedBy: append([]string(nil), t.SignedBy...),
		StartsAt: t.StartsAt,
		EndsAt:   t.EndsAt,
	}
}

func (l *TreatyLedger) touch(now time.Time) {
	if now.After(l.lastNow) {
		l.lastNow = now
	}
}

func (l *TreatyLedger) activeCount(guild string) int {
	count := 0
	for _, treaty := range l.treaties {
		if treaty.Status == TreatyActive && treaty.hasParty(guild) {
			count++
		}
	}
	return count
}

func (l *TreatyLedger) adjustReputation(guild string, delta int) {
	l.reputation[guild] += delta
}

func (l *TreatyLedger) addCooldown(key pairKey, start time.Time) {
	if l.cooldown <= 0 {
		return
	}
	until := start.Add(l.cooldown)
	existing, ok := l.cooldowns[key]
	if !ok || !start.Before(existing.Until) {
		l.cooldowns[key] = cooldownPeriod{Start: start, Until: until}
		return
	}
	if start.Before(existing.Start) {
		existing.Start = start
	}
	if until.After(existing.Until) {
		existing.Until = until
	}
	l.cooldowns[key] = existing
}

func (p cooldownPeriod) blocks(now time.Time) bool {
	return !now.Before(p.Start) && now.Before(p.Until)
}

func validateSignatures(from, to, status string, signedBy []string) ([]string, bool) {
	result := make([]string, 0, len(signedBy))
	seen := make(map[string]bool, len(signedBy))
	for _, guild := range signedBy {
		if (guild != from && guild != to) || seen[guild] {
			return nil, false
		}
		seen[guild] = true
		result = append(result, guild)
	}
	if len(result) == 2 && result[0] != from {
		return nil, false
	}
	switch status {
	case TreatyProposed:
		return result, len(result) <= 1
	case TreatyRatified, TreatyActive, TreatyExpired:
		return result, len(result) == 2
	case TreatyBroken:
		return result, true
	default:
		return nil, false
	}
}
