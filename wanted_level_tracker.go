package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig            = errors.New("invalid wanted configuration")
	ErrEmptyID                  = errors.New("empty identifier")
	ErrDuplicatePlayer          = errors.New("player already registered")
	ErrUnknownPlayer            = errors.New("unknown player")
	ErrTargetDead               = errors.New("target is dead")
	ErrDuplicateWitness         = errors.New("witness already registered")
	ErrUnknownWitness           = errors.New("unknown witness")
	ErrInvalidWitness           = errors.New("invalid witness")
	ErrUnknownJurisdiction      = errors.New("unknown jurisdiction")
	ErrWitnessOutOfJurisdiction = errors.New("witness does not belong to the jurisdiction")
	ErrWitnessTooFar            = errors.New("witness is out of sight range")
	ErrWitnessBlocked           = errors.New("witness view is occluded")
	ErrInvalidCrime             = errors.New("invalid crime report")
	ErrEvidenceLimit            = errors.New("evidence limit reached")
	ErrJurisdictionLimit        = errors.New("jurisdiction limit reached")
	ErrIncidentNotFound         = errors.New("incident not found")
	ErrInvalidMerge             = errors.New("invalid incident merge")
	ErrAlreadyClean             = errors.New("player already clean in jurisdiction")
	ErrBadSnapshot              = errors.New("malformed snapshot payload")
)

// Wanted status values.
const (
	StatusClean     = "clean"
	StatusSuspected = "suspected"
	StatusWanted    = "wanted"
)

// WantedConfig carries the limits and the decay settings.
type WantedConfig struct {
	MaxLevel          int
	LevelStep         int64
	SeverityUnit      int64
	WitnessBonus      int64
	DecayPerTick      int64
	MinDwellTicks     int64
	MaxEvidence       int
	MaxJurisdictions  int
	MaxBounty         int64
	BountyPerSeverity int64
}

// Witness is a registered observer with a view range.
type Witness struct {
	ID           string
	Jurisdiction string
	X            int
	Y            int
	Sight        int
}

// CrimeReport is one witness report of a crime.
type CrimeReport struct {
	CrimeID      string
	PlayerID     string
	Jurisdiction string
	Kind         string
	Severity     int
	X            int
	Y            int
	At           int64
	WitnessID    string
	Occluded     bool
}

// Incident is one merged crime record.
type Incident struct {
	ID           string
	PlayerID     string
	Jurisdiction string
	Severity     int
	Strength     int64
	Bounty       int64
	Witnesses    []string
	CreatedAt    int64
}

// WantedState is the projection for one player inside one jurisdiction.
type WantedState struct {
	PlayerID     string
	Jurisdiction string
	Status       string
	Level        int
	Wanted       int64
	Evidence     int
	Witnesses    int
	Bounty       int64
}

// DecayResult reports one record changed by a decay pass.
type DecayResult struct {
	PlayerID     string
	Jurisdiction string
	Before       int64
	After        int64
	Level        int
}

// BountyPayout is one witness share paid on arrest or surrender.
type BountyPayout struct {
	WitnessID string
	Amount    int64
}

// ArrestResult reports a cleared jurisdiction and its bounty payouts.
type ArrestResult struct {
	PlayerID     string
	Jurisdiction string
	Cleared      bool
	Payouts      []BountyPayout
	TotalBounty  int64
}

// PlayerWanted aggregates every jurisdiction of one player.
type PlayerWanted struct {
	PlayerID      string
	TotalWanted   int64
	MaxLevel      int
	Evidence      int
	TotalBounty   int64
	Jurisdictions []WantedState
}

type jurisdictionState struct {
	incidents    map[string]*Incident
	aliases      map[string]string
	wanted       int64
	lastActivity int64
	lastDecay    int64
}

type playerState struct {
	dead          bool
	jurisdictions map[string]*jurisdictionState
}

// WantedLevelTracker keeps witness reports and wanted records.
type WantedLevelTracker struct {
	mu                 sync.RWMutex
	cfg                WantedConfig
	players            map[string]*playerState
	witnesses          map[string]Witness
	knownJurisdictions map[string]struct{}
}

// NewWantedLevelTracker validates the configuration.
func NewWantedLevelTracker(cfg WantedConfig) (*WantedLevelTracker, error) {
	if cfg.MaxLevel <= 0 ||
		cfg.LevelStep <= 0 ||
		cfg.SeverityUnit <= 0 ||
		cfg.WitnessBonus <= 0 ||
		cfg.DecayPerTick <= 0 ||
		cfg.MinDwellTicks < 0 ||
		cfg.MaxEvidence <= 0 ||
		cfg.MaxJurisdictions <= 0 ||
		cfg.MaxBounty < 0 ||
		cfg.BountyPerSeverity < 0 {
		return nil, ErrInvalidConfig
	}
	return &WantedLevelTracker{
		cfg:                cfg,
		players:            make(map[string]*playerState),
		witnesses:          make(map[string]Witness),
		knownJurisdictions: make(map[string]struct{}),
	}, nil
}

// RegisterPlayer adds a living player with no record.
func (t *WantedLevelTracker) RegisterPlayer(playerID string) error {
	if strings.TrimSpace(playerID) == "" {
		return ErrEmptyID
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.players[playerID]; ok {
		return ErrDuplicatePlayer
	}
	t.players[playerID] = &playerState{jurisdictions: make(map[string]*jurisdictionState)}
	return nil
}

// MarkDead marks a player as dead so arrest and surrender are rejected.
func (t *WantedLevelTracker) MarkDead(playerID string) error {
	if strings.TrimSpace(playerID) == "" {
		return ErrEmptyID
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	player, ok := t.players[playerID]
	if !ok {
		return ErrUnknownPlayer
	}
	player.dead = true
	return nil
}

// RegisterWitness adds an observer to a jurisdiction.
func (t *WantedLevelTracker) RegisterWitness(w Witness) error {
	if strings.TrimSpace(w.ID) == "" {
		return ErrEmptyID
	}
	if strings.TrimSpace(w.Jurisdiction) == "" || w.Sight <= 0 {
		return ErrInvalidWitness
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.witnesses[w.ID]; ok {
		return ErrDuplicateWitness
	}
	t.witnesses[w.ID] = w
	t.knownJurisdictions[w.Jurisdiction] = struct{}{}
	return nil
}

// ReportCrime validates the witness view and records or merges the crime.
func (t *WantedLevelTracker) ReportCrime(report CrimeReport) (WantedState, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	player, ok := t.players[report.PlayerID]
	if !ok {
		return WantedState{}, ErrUnknownPlayer
	}
	if player.dead {
		return WantedState{}, ErrTargetDead
	}
	if strings.TrimSpace(report.CrimeID) == "" || strings.TrimSpace(report.Kind) == "" || report.Severity <= 0 {
		return WantedState{}, ErrInvalidCrime
	}
	witness, ok := t.witnesses[report.WitnessID]
	if !ok {
		return WantedState{}, ErrUnknownWitness
	}
	if _, ok := t.knownJurisdictions[report.Jurisdiction]; !ok {
		return WantedState{}, ErrUnknownJurisdiction
	}
	if witness.Jurisdiction != report.Jurisdiction {
		return WantedState{}, ErrWitnessOutOfJurisdiction
	}
	if report.Occluded {
		return WantedState{}, ErrWitnessBlocked
	}
	dx := int64(report.X) - int64(witness.X)
	dy := int64(report.Y) - int64(witness.Y)
	sight := int64(witness.Sight)
	if dx*dx+dy*dy > sight*sight {
		return WantedState{}, ErrWitnessTooFar
	}

	record := player.jurisdictions[report.Jurisdiction]
	crimeID := report.CrimeID
	if record != nil {
		if canonical, ok := record.aliases[crimeID]; ok {
			crimeID = canonical
		}
		if incident, ok := record.incidents[crimeID]; ok {
			if !containsString(incident.Witnesses, report.WitnessID) {
				incident.Strength = addSat(incident.Strength, t.cfg.WitnessBonus)
				incident.Witnesses = append(incident.Witnesses, report.WitnessID)
				record.wanted = addSat(record.wanted, t.cfg.WitnessBonus)
				if report.At > record.lastActivity {
					record.lastActivity = report.At
				}
			}
			return t.wantedStateLocked(report.PlayerID, report.Jurisdiction, record), nil
		}
	}

	if record == nil {
		if len(player.jurisdictions) >= t.cfg.MaxJurisdictions {
			return WantedState{}, ErrJurisdictionLimit
		}
	}
	if t.evidenceCountLocked(player) >= t.cfg.MaxEvidence {
		return WantedState{}, ErrEvidenceLimit
	}

	strength := mulSat(int64(report.Severity), t.cfg.SeverityUnit)
	bounty := mulSat(int64(report.Severity), t.cfg.BountyPerSeverity)
	if addSat(t.bountyLocked(player), bounty) > t.cfg.MaxBounty {
		return WantedState{}, ErrEvidenceLimit
	}

	if record == nil {
		record = &jurisdictionState{
			incidents:    make(map[string]*Incident),
			aliases:      make(map[string]string),
			lastActivity: report.At,
			lastDecay:    report.At,
		}
		player.jurisdictions[report.Jurisdiction] = record
	}
	record.incidents[crimeID] = &Incident{
		ID:           crimeID,
		PlayerID:     report.PlayerID,
		Jurisdiction: report.Jurisdiction,
		Severity:     report.Severity,
		Strength:     strength,
		Bounty:       bounty,
		Witnesses:    []string{report.WitnessID},
		CreatedAt:    report.At,
	}
	record.wanted = addSat(record.wanted, strength)
	if report.At > record.lastActivity {
		record.lastActivity = report.At
	}
	t.knownJurisdictions[report.Jurisdiction] = struct{}{}
	return t.wantedStateLocked(report.PlayerID, report.Jurisdiction, record), nil
}

// MergeIncident folds one incident into another of the same player.
func (t *WantedLevelTracker) MergeIncident(playerID, jurisdiction, fromID, intoID string) (Incident, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	player, ok := t.players[playerID]
	if !ok {
		return Incident{}, ErrUnknownPlayer
	}
	if player.dead {
		return Incident{}, ErrTargetDead
	}
	if fromID == intoID {
		return Incident{}, ErrInvalidMerge
	}
	record := player.jurisdictions[jurisdiction]
	if record == nil {
		return Incident{}, ErrIncidentNotFound
	}
	from, ok := record.incidents[fromID]
	if !ok {
		return Incident{}, ErrIncidentNotFound
	}
	into, ok := record.incidents[intoID]
	if !ok {
		return Incident{}, ErrIncidentNotFound
	}

	into.Strength = addSat(into.Strength, from.Strength)
	into.Bounty = addSat(into.Bounty, from.Bounty)
	if from.Severity > into.Severity {
		into.Severity = from.Severity
	}
	if from.CreatedAt < into.CreatedAt {
		into.CreatedAt = from.CreatedAt
	}
	for _, witnessID := range from.Witnesses {
		if !containsString(into.Witnesses, witnessID) {
			into.Witnesses = append(into.Witnesses, witnessID)
		}
	}
	delete(record.incidents, fromID)
	record.aliases[fromID] = intoID
	for aliasID, targetID := range record.aliases {
		if targetID == fromID {
			record.aliases[aliasID] = intoID
		}
	}
	return cloneIncident(into), nil
}

// WantedLevel returns the effective level in one jurisdiction.
func (t *WantedLevelTracker) WantedLevel(playerID, jurisdiction string) (int, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	player, ok := t.players[playerID]
	if !ok {
		return 0, ErrUnknownPlayer
	}
	if _, ok := t.knownJurisdictions[jurisdiction]; !ok {
		return 0, ErrUnknownJurisdiction
	}
	record := player.jurisdictions[jurisdiction]
	if record == nil {
		return 0, nil
	}
	return t.levelFor(record.wanted), nil
}

// Decay reduces wanted values after the minimum dwell time.
func (t *WantedLevelTracker) Decay(now int64) ([]DecayResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	results := make([]DecayResult, 0)
	for _, playerID := range sortedPlayerIDs(t.players) {
		player := t.players[playerID]
		for _, jurisdiction := range sortedJurisdictionIDs(player.jurisdictions) {
			record := player.jurisdictions[jurisdiction]
			before := record.wanted
			after := t.decayRecordLocked(record, now)
			if after == before {
				continue
			}
			results = append(results, DecayResult{
				PlayerID:     playerID,
				Jurisdiction: jurisdiction,
				Before:       before,
				After:        after,
				Level:        t.levelFor(after),
			})
		}
	}
	return results, nil
}

// Arrest clears the jurisdiction record and pays the witnesses.
func (t *WantedLevelTracker) Arrest(playerID, jurisdiction string) (ArrestResult, error) {
	return t.clearJurisdiction(playerID, jurisdiction)
}

// Surrender clears the jurisdiction record and pays the witnesses.
func (t *WantedLevelTracker) Surrender(playerID, jurisdiction string) (ArrestResult, error) {
	return t.clearJurisdiction(playerID, jurisdiction)
}

// Bounty returns the total bounty owed for one player.
func (t *WantedLevelTracker) Bounty(playerID string) int64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	player, ok := t.players[playerID]
	if !ok {
		return 0
	}
	return t.bountyLocked(player)
}

// Query aggregates all jurisdiction records of one player.
func (t *WantedLevelTracker) Query(playerID string) (PlayerWanted, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	player, ok := t.players[playerID]
	if !ok {
		return PlayerWanted{}, ErrUnknownPlayer
	}
	out := PlayerWanted{
		PlayerID:      playerID,
		Jurisdictions: make([]WantedState, 0, len(player.jurisdictions)),
	}
	for _, jurisdiction := range sortedJurisdictionIDs(player.jurisdictions) {
		record := player.jurisdictions[jurisdiction]
		if len(record.incidents) == 0 {
			continue
		}
		state := t.wantedStateLocked(playerID, jurisdiction, record)
		out.TotalWanted = addSat(out.TotalWanted, state.Wanted)
		if state.Level > out.MaxLevel {
			out.MaxLevel = state.Level
		}
		out.Evidence += state.Evidence
		out.TotalBounty = addSat(out.TotalBounty, state.Bounty)
		out.Jurisdictions = append(out.Jurisdictions, state)
	}
	return out, nil
}

// CrossJurisdiction converts part of a record into the destination jurisdiction.
func (t *WantedLevelTracker) CrossJurisdiction(playerID, from, to string, at int64) (WantedState, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	player, ok := t.players[playerID]
	if !ok {
		return WantedState{}, ErrUnknownPlayer
	}
	if player.dead {
		return WantedState{}, ErrTargetDead
	}
	if from == to {
		return WantedState{}, ErrInvalidMerge
	}
	if _, ok := t.knownJurisdictions[from]; !ok {
		return WantedState{}, ErrUnknownJurisdiction
	}
	if _, ok := t.knownJurisdictions[to]; !ok {
		return WantedState{}, ErrUnknownJurisdiction
	}
	source := player.jurisdictions[from]
	if source == nil || len(source.incidents) == 0 {
		return WantedState{}, ErrAlreadyClean
	}
	sourceCopy := cloneJurisdiction(source)
	after := t.decayRecordLocked(sourceCopy, at)
	if after <= 0 {
		return WantedState{}, ErrAlreadyClean
	}

	destination := player.jurisdictions[to]
	if destination == nil {
		destination = &jurisdictionState{
			incidents:    make(map[string]*Incident),
			aliases:      make(map[string]string),
			lastActivity: at,
			lastDecay:    at,
		}
	} else {
		destination = cloneJurisdiction(destination)
	}

	for _, incidentID := range sortedIncidentIDs(sourceCopy.incidents) {
		incident := sourceCopy.incidents[incidentID]
		if existing, ok := destination.incidents[incidentID]; ok {
			existing.Strength = addSat(existing.Strength, incident.Strength)
			existing.Bounty = addSat(existing.Bounty, incident.Bounty)
			if incident.Severity > existing.Severity {
				existing.Severity = incident.Severity
			}
			if incident.CreatedAt < existing.CreatedAt {
				existing.CreatedAt = incident.CreatedAt
			}
			for _, witnessID := range incident.Witnesses {
				if !containsString(existing.Witnesses, witnessID) {
					existing.Witnesses = append(existing.Witnesses, witnessID)
				}
			}
		} else {
			clone := cloneIncident(incident)
			destination.incidents[incidentID] = &clone
		}
	}
	for aliasID, targetID := range sourceCopy.aliases {
		if _, exists := destination.aliases[aliasID]; !exists {
			destination.aliases[aliasID] = targetID
		}
	}
	destination.wanted = addSat(destination.wanted, sourceCopy.wanted)
	if at > destination.lastActivity {
		destination.lastActivity = at
	}
	player.jurisdictions[to] = destination
	delete(player.jurisdictions, from)
	t.knownJurisdictions[to] = struct{}{}
	return t.wantedStateLocked(playerID, to, destination), nil
}

type snapshotData struct {
	Version       int              `json:"version"`
	Players       []snapshotPlayer `json:"players"`
	Witnesses     []Witness        `json:"witnesses"`
	Jurisdictions []string         `json:"jurisdictions"`
}

type snapshotPlayer struct {
	ID            string                 `json:"id"`
	Dead          bool                   `json:"dead"`
	Jurisdictions []snapshotJurisdiction `json:"jurisdictions"`
}

type snapshotJurisdiction struct {
	Name         string            `json:"name"`
	Wanted       int64             `json:"wanted"`
	LastActivity int64             `json:"last_activity"`
	LastDecay    int64             `json:"last_decay"`
	Incidents    []Incident        `json:"incidents"`
	Aliases      map[string]string `json:"aliases,omitempty"`
}

const snapshotVersion = 1

// Snapshot serialises every player, witness and incident.
func (t *WantedLevelTracker) Snapshot() ([]byte, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	snap := snapshotData{
		Version:       snapshotVersion,
		Players:       make([]snapshotPlayer, 0, len(t.players)),
		Witnesses:     make([]Witness, 0, len(t.witnesses)),
		Jurisdictions: make([]string, 0, len(t.knownJurisdictions)),
	}
	for _, playerID := range sortedPlayerIDs(t.players) {
		player := t.players[playerID]
		sp := snapshotPlayer{
			ID:            playerID,
			Dead:          player.dead,
			Jurisdictions: make([]snapshotJurisdiction, 0, len(player.jurisdictions)),
		}
		for _, jurisdiction := range sortedJurisdictionIDs(player.jurisdictions) {
			record := player.jurisdictions[jurisdiction]
			sj := snapshotJurisdiction{
				Name:         jurisdiction,
				Wanted:       record.wanted,
				LastActivity: record.lastActivity,
				LastDecay:    record.lastDecay,
				Incidents:    make([]Incident, 0, len(record.incidents)),
				Aliases:      make(map[string]string, len(record.aliases)),
			}
			for _, incidentID := range sortedIncidentIDs(record.incidents) {
				sj.Incidents = append(sj.Incidents, cloneIncident(record.incidents[incidentID]))
			}
			for aliasID, targetID := range record.aliases {
				sj.Aliases[aliasID] = targetID
			}
			sp.Jurisdictions = append(sp.Jurisdictions, sj)
		}
		snap.Players = append(snap.Players, sp)
	}
	for _, witnessID := range sortedWitnessIDs(t.witnesses) {
		snap.Witnesses = append(snap.Witnesses, t.witnesses[witnessID])
	}
	for jurisdiction := range t.knownJurisdictions {
		snap.Jurisdictions = append(snap.Jurisdictions, jurisdiction)
	}
	sort.Strings(snap.Jurisdictions)
	return json.Marshal(snap)
}

// Restore replaces the tracker state from a snapshot payload.
func (t *WantedLevelTracker) Restore(data []byte) error {
	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	players := make(map[string]*playerState, len(snap.Players))
	witnesses := make(map[string]Witness, len(snap.Witnesses))
	known := make(map[string]struct{}, len(snap.Jurisdictions)+len(snap.Witnesses))

	for _, jurisdiction := range snap.Jurisdictions {
		if strings.TrimSpace(jurisdiction) == "" {
			return ErrBadSnapshot
		}
		known[jurisdiction] = struct{}{}
	}
	for _, witness := range snap.Witnesses {
		if strings.TrimSpace(witness.ID) == "" || strings.TrimSpace(witness.Jurisdiction) == "" || witness.Sight <= 0 {
			return ErrBadSnapshot
		}
		if _, exists := witnesses[witness.ID]; exists {
			return ErrBadSnapshot
		}
		witnesses[witness.ID] = witness
		known[witness.Jurisdiction] = struct{}{}
	}

	for _, sp := range snap.Players {
		if strings.TrimSpace(sp.ID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := players[sp.ID]; exists {
			return ErrBadSnapshot
		}
		if len(sp.Jurisdictions) > t.cfg.MaxJurisdictions {
			return ErrBadSnapshot
		}
		player := &playerState{
			dead:          sp.Dead,
			jurisdictions: make(map[string]*jurisdictionState, len(sp.Jurisdictions)),
		}
		totalEvidence := 0
		totalBounty := int64(0)
		for _, sj := range sp.Jurisdictions {
			if strings.TrimSpace(sj.Name) == "" || sj.Wanted < 0 {
				return ErrBadSnapshot
			}
			if _, exists := player.jurisdictions[sj.Name]; exists {
				return ErrBadSnapshot
			}
			record := &jurisdictionState{
				incidents:    make(map[string]*Incident, len(sj.Incidents)),
				aliases:      make(map[string]string, len(sj.Aliases)),
				wanted:       sj.Wanted,
				lastActivity: sj.LastActivity,
				lastDecay:    sj.LastDecay,
			}
			for _, incident := range sj.Incidents {
				if strings.TrimSpace(incident.ID) == "" ||
					incident.PlayerID != sp.ID ||
					incident.Jurisdiction != sj.Name ||
					incident.Severity <= 0 ||
					incident.Strength < 0 ||
					incident.Bounty < 0 ||
					len(incident.Witnesses) == 0 {
					return ErrBadSnapshot
				}
				if _, exists := record.incidents[incident.ID]; exists {
					return ErrBadSnapshot
				}
				seen := make(map[string]struct{}, len(incident.Witnesses))
				for _, witnessID := range incident.Witnesses {
					if _, exists := witnesses[witnessID]; !exists {
						return ErrBadSnapshot
					}
					if _, exists := seen[witnessID]; exists {
						return ErrBadSnapshot
					}
					seen[witnessID] = struct{}{}
				}
				clone := cloneIncident(&incident)
				record.incidents[incident.ID] = &clone
				totalEvidence++
				totalBounty = addSat(totalBounty, incident.Bounty)
			}
			for aliasID, targetID := range sj.Aliases {
				if strings.TrimSpace(aliasID) == "" || strings.TrimSpace(targetID) == "" {
					return ErrBadSnapshot
				}
				if _, exists := record.incidents[aliasID]; exists {
					return ErrBadSnapshot
				}
				if _, exists := record.incidents[targetID]; !exists {
					return ErrBadSnapshot
				}
				record.aliases[aliasID] = targetID
			}
			player.jurisdictions[sj.Name] = record
			known[sj.Name] = struct{}{}
		}
		if totalEvidence > t.cfg.MaxEvidence || totalBounty > t.cfg.MaxBounty {
			return ErrBadSnapshot
		}
		players[sp.ID] = player
	}

	t.mu.Lock()
	t.players = players
	t.witnesses = witnesses
	t.knownJurisdictions = known
	t.mu.Unlock()
	return nil
}

func (t *WantedLevelTracker) clearJurisdiction(playerID, jurisdiction string) (ArrestResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	player, ok := t.players[playerID]
	if !ok {
		return ArrestResult{}, ErrUnknownPlayer
	}
	if player.dead {
		return ArrestResult{}, ErrTargetDead
	}
	record := player.jurisdictions[jurisdiction]
	if record == nil || len(record.incidents) == 0 {
		return ArrestResult{}, ErrAlreadyClean
	}

	payouts := make([]BountyPayout, 0)
	paid := make(map[string]int64)
	total := int64(0)
	for _, incidentID := range sortedIncidentIDs(record.incidents) {
		incident := record.incidents[incidentID]
		total = addSat(total, incident.Bounty)
		witnessIDs := uniqueSortedStrings(incident.Witnesses)
		if incident.Bounty <= 0 || len(witnessIDs) == 0 {
			continue
		}
		share := incident.Bounty / int64(len(witnessIDs))
		remainder := incident.Bounty % int64(len(witnessIDs))
		for index, witnessID := range witnessIDs {
			amount := share
			if int64(index) < remainder {
				amount++
			}
			if amount > 0 {
				paid[witnessID] = addSat(paid[witnessID], amount)
			}
		}
	}
	for witnessID, amount := range paid {
		payouts = append(payouts, BountyPayout{WitnessID: witnessID, Amount: amount})
	}
	sort.Slice(payouts, func(i, j int) bool { return payouts[i].WitnessID < payouts[j].WitnessID })
	delete(player.jurisdictions, jurisdiction)
	return ArrestResult{
		PlayerID:     playerID,
		Jurisdiction: jurisdiction,
		Cleared:      true,
		Payouts:      payouts,
		TotalBounty:  total,
	}, nil
}

func (t *WantedLevelTracker) decayRecordLocked(record *jurisdictionState, now int64) int64 {
	before := record.wanted
	if before <= 0 {
		return before
	}
	start := addSat(record.lastActivity, t.cfg.MinDwellTicks)
	if record.lastDecay > start {
		start = record.lastDecay
	}
	if now <= start {
		return before
	}
	elapsed := now - start
	cut := mulSat(elapsed, t.cfg.DecayPerTick)
	after := before - cut
	if cut >= before || after < 0 {
		after = 0
	}
	t.scaleIncidentsLocked(record, before, after)
	record.wanted = after
	record.lastDecay = now
	return after
}

func (t *WantedLevelTracker) scaleIncidentsLocked(record *jurisdictionState, before, after int64) {
	if before == after {
		return
	}
	ids := sortedIncidentIDs(record.incidents)
	if len(ids) == 0 {
		return
	}
	if after <= 0 {
		for _, incidentID := range ids {
			record.incidents[incidentID].Strength = 0
		}
		return
	}
	type fraction struct {
		id     string
		remain int64
		scaled int64
	}
	fractions := make([]fraction, 0, len(ids))
	total := int64(0)
	for _, incidentID := range ids {
		incident := record.incidents[incidentID]
		product := mulSat(incident.Strength, after)
		scaled := divSat(product, before)
		fractions = append(fractions, fraction{id: incidentID, remain: product % before, scaled: scaled})
		total = addSat(total, scaled)
	}
	sort.Slice(fractions, func(i, j int) bool {
		if fractions[i].remain != fractions[j].remain {
			return fractions[i].remain > fractions[j].remain
		}
		return fractions[i].id < fractions[j].id
	})
	leftover := after - total
	for index := 0; leftover > 0; index = (index + 1) % len(fractions) {
		fractions[index].scaled++
		leftover--
	}
	for _, item := range fractions {
		record.incidents[item.id].Strength = item.scaled
	}
}

func (t *WantedLevelTracker) levelFor(wanted int64) int {
	if wanted <= 0 {
		return 0
	}
	level := wanted / t.cfg.LevelStep
	if level > int64(t.cfg.MaxLevel) {
		return t.cfg.MaxLevel
	}
	return int(level)
}

func (t *WantedLevelTracker) statusFor(wanted int64) string {
	if wanted <= 0 {
		return StatusClean
	}
	if wanted < t.cfg.LevelStep {
		return StatusSuspected
	}
	return StatusWanted
}

func (t *WantedLevelTracker) wantedStateLocked(playerID, jurisdiction string, record *jurisdictionState) WantedState {
	state := WantedState{
		PlayerID:     playerID,
		Jurisdiction: jurisdiction,
		Status:       t.statusFor(record.wanted),
		Level:        t.levelFor(record.wanted),
		Wanted:       record.wanted,
		Evidence:     len(record.incidents),
	}
	seen := make(map[string]struct{})
	for _, incident := range record.incidents {
		state.Bounty = addSat(state.Bounty, incident.Bounty)
		for _, witnessID := range incident.Witnesses {
			if _, ok := seen[witnessID]; !ok {
				seen[witnessID] = struct{}{}
				state.Witnesses++
			}
		}
	}
	return state
}

func (t *WantedLevelTracker) evidenceCountLocked(player *playerState) int {
	total := 0
	for _, record := range player.jurisdictions {
		total += len(record.incidents)
	}
	return total
}

func (t *WantedLevelTracker) bountyLocked(player *playerState) int64 {
	total := int64(0)
	for _, record := range player.jurisdictions {
		for _, incident := range record.incidents {
			total = addSat(total, incident.Bounty)
		}
	}
	return total
}

func cloneIncident(incident *Incident) Incident {
	clone := *incident
	clone.Witnesses = append([]string(nil), incident.Witnesses...)
	return clone
}

func cloneJurisdiction(record *jurisdictionState) *jurisdictionState {
	clone := &jurisdictionState{
		incidents:    make(map[string]*Incident, len(record.incidents)),
		aliases:      make(map[string]string, len(record.aliases)),
		wanted:       record.wanted,
		lastActivity: record.lastActivity,
		lastDecay:    record.lastDecay,
	}
	for incidentID, incident := range record.incidents {
		incidentCopy := cloneIncident(incident)
		clone.incidents[incidentID] = &incidentCopy
	}
	for aliasID, targetID := range record.aliases {
		clone.aliases[aliasID] = targetID
	}
	return clone
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func uniqueSortedStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func sortedPlayerIDs(players map[string]*playerState) []string {
	ids := make([]string, 0, len(players))
	for id := range players {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func sortedJurisdictionIDs(records map[string]*jurisdictionState) []string {
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func sortedIncidentIDs(incidents map[string]*Incident) []string {
	ids := make([]string, 0, len(incidents))
	for id := range incidents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func sortedWitnessIDs(witnesses map[string]Witness) []string {
	ids := make([]string, 0, len(witnesses))
	for id := range witnesses {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func addSat(a, b int64) int64 {
	if b > 0 && a > (1<<63-1)-b {
		return 1<<63 - 1
	}
	if b < 0 && a < (-1<<63)-b {
		return -1 << 63
	}
	return a + b
}

func mulSat(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a == -1 && b == -1<<63 {
		return 1<<63 - 1
	}
	if b == -1 && a == -1<<63 {
		return 1<<63 - 1
	}
	if a > 0 {
		if b > 0 {
			if a > (1<<63-1)/b {
				return 1<<63 - 1
			}
		} else {
			if b < (-1<<63)/a {
				return -1 << 63
			}
		}
	} else {
		if b > 0 {
			if a < (-1<<63)/b {
				return -1 << 63
			}
		} else {
			if a != 0 && b < (1<<63-1)/a {
				return 1<<63 - 1
			}
		}
	}
	return a * b
}

func divSat(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	if a == -1<<63 && b == -1 {
		return 1<<63 - 1
	}
	return a / b
}
