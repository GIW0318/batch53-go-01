package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig     = errors.New("invalid ledger configuration")
	ErrInvalidRecord     = errors.New("invalid record")
	ErrDuplicateRecord   = errors.New("record already added")
	ErrRecordLimit       = errors.New("record limit reached")
	ErrUnknownBlock      = errors.New("blocking key holds no records")
	ErrUnknownPair       = errors.New("candidate pair not found")
	ErrPairResolved      = errors.New("candidate pair already resolved")
	ErrPairLimit         = errors.New("candidate pair limit reached")
	ErrEntityLimit       = errors.New("entity limit reached")
	ErrUnknownEntity     = errors.New("entity not found")
	ErrUnknownRecord     = errors.New("record not found")
	ErrSameEntity        = errors.New("both sides are already the same entity")
	ErrRecordNotInEntity = errors.New("record does not belong to the entity")
	ErrEmptySplit        = errors.New("split needs at least one record")
	ErrBelowThreshold    = errors.New("pair score is below the match threshold")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

const (
	// DefaultThreshold is the default score a pair must reach before it may
	// be accepted.
	DefaultThreshold = 0.6

	// DefaultMaxRecords is the default number of records the ledger holds.
	DefaultMaxRecords = 1000

	// DefaultMaxPairs is the default number of candidate pairs.
	DefaultMaxPairs = 4000

	// DefaultMaxEntities is the default number of entities.
	DefaultMaxEntities = 1000

	snapshotFormatVersion = 1
)

// LedgerConfig carries the matching and capacity settings.
type LedgerConfig struct {
	Threshold    float64
	MaxRecords   int
	MaxPairs     int
	MaxEntities  int
	FieldWeights map[string]float64
}

// Record is one source record of the resolution input.
type Record struct {
	ID       string
	Source   string
	BlockKey string
	Fields   map[string]string
}

// PairStatus is the review state of a candidate pair.
type PairStatus string

const (
	// PairPending waits for a human decision.
	PairPending PairStatus = "pending"
	// PairAccepted was merged into one entity.
	PairAccepted PairStatus = "accepted"
	// PairRejected keeps the two sides apart.
	PairRejected PairStatus = "rejected"
)

// Pair is one scored candidate inside a blocking key.
type Pair struct {
	ID     string
	Block  string
	Left   string
	Right  string
	Score  float64
	Status PairStatus
}

// Entity groups records that belong to the same real world thing.
type Entity struct {
	ID      string
	Records []string
	Sources []string
	Version int64
}

// EntityResolutionLedger merges records of several sources into entities and
// keeps merge and split operations auditable through explicit entity
// membership. Entity membership is restored from the snapshot rather than
// rebuilt from accepted pair edges, so a split cannot be undone by an old
// transitive closure.
type EntityResolutionLedger struct {
	mu  sync.Mutex
	cfg LedgerConfig

	cfgErr error

	records     map[string]Record
	recordOrder []string
	blocks      map[string][]string

	pairs      map[string]Pair
	pairOrder  []string
	blockPairs map[string][]string

	entities     map[string]Entity
	recordEntity map[string]string

	nextEntityID int64
	nextPairID   int64
}

// NewEntityResolutionLedger builds an empty ledger with the given settings.
func NewEntityResolutionLedger(cfg LedgerConfig) *EntityResolutionLedger {
	normalized, err := normalizeConfig(cfg)
	return &EntityResolutionLedger{
		cfg:          normalized,
		cfgErr:       err,
		records:      make(map[string]Record),
		blocks:       make(map[string][]string),
		pairs:        make(map[string]Pair),
		blockPairs:   make(map[string][]string),
		entities:     make(map[string]Entity),
		recordEntity: make(map[string]string),
		nextEntityID: 1,
		nextPairID:   1,
	}
}

func normalizeConfig(cfg LedgerConfig) (LedgerConfig, error) {
	if math.IsNaN(cfg.Threshold) || math.IsInf(cfg.Threshold, 0) || cfg.Threshold < 0 || cfg.Threshold > 1 {
		return LedgerConfig{}, ErrInvalidConfig
	}
	if cfg.Threshold == 0 {
		cfg.Threshold = DefaultThreshold
	}

	if cfg.MaxRecords < 0 || cfg.MaxPairs < 0 || cfg.MaxEntities < 0 {
		return LedgerConfig{}, ErrInvalidConfig
	}
	if cfg.MaxRecords == 0 {
		cfg.MaxRecords = DefaultMaxRecords
	}
	if cfg.MaxPairs == 0 {
		cfg.MaxPairs = DefaultMaxPairs
	}
	if cfg.MaxEntities == 0 {
		cfg.MaxEntities = DefaultMaxEntities
	}

	weights := make(map[string]float64, len(cfg.FieldWeights))
	for field, weight := range cfg.FieldWeights {
		if math.IsNaN(weight) || math.IsInf(weight, 0) || weight <= 0 {
			return LedgerConfig{}, ErrInvalidConfig
		}
		weights[field] = weight
	}
	cfg.FieldWeights = weights
	return cfg, nil
}

// AddRecord appends one source record and scores it against the records that
// already share its blocking key.
func (l *EntityResolutionLedger) AddRecord(record Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfgErr != nil {
		return ErrInvalidConfig
	}
	if !validRecord(record) {
		return ErrInvalidRecord
	}
	if _, exists := l.records[record.ID]; exists {
		return ErrDuplicateRecord
	}
	if _, exists := l.entities[record.ID]; exists {
		return ErrDuplicateRecord
	}
	if len(l.records) >= l.cfg.MaxRecords {
		return ErrRecordLimit
	}
	if len(l.entities) >= l.cfg.MaxEntities {
		return ErrEntityLimit
	}

	existing := l.blocks[record.BlockKey]
	if len(l.pairs)+len(existing) > l.cfg.MaxPairs {
		return ErrPairLimit
	}

	stored := cloneRecord(record)
	entityID := l.allocateEntityID()

	l.records[stored.ID] = stored
	l.recordOrder = append(l.recordOrder, stored.ID)
	l.blocks[stored.BlockKey] = append(l.blocks[stored.BlockKey], stored.ID)

	l.entities[entityID] = Entity{
		ID:      entityID,
		Records: []string{stored.ID},
		Sources: []string{stored.Source},
		Version: 1,
	}
	l.recordEntity[stored.ID] = entityID

	for _, leftID := range existing {
		pair := Pair{
			ID:     l.allocatePairID(),
			Block:  stored.BlockKey,
			Left:   leftID,
			Right:  stored.ID,
			Score:  scorePair(l.records[leftID], stored, l.cfg.FieldWeights),
			Status: PairPending,
		}
		l.pairs[pair.ID] = pair
		l.pairOrder = append(l.pairOrder, pair.ID)
		l.blockPairs[pair.Block] = append(l.blockPairs[pair.Block], pair.ID)
	}

	return nil
}

// Candidates lists the scored pairs of one blocking key in generation order.
func (l *EntityResolutionLedger) Candidates(blockKey string) ([]Pair, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfgErr != nil {
		return nil, ErrInvalidConfig
	}
	if _, ok := l.blocks[blockKey]; !ok {
		return nil, ErrUnknownBlock
	}

	ids := l.blockPairs[blockKey]
	pairs := make([]Pair, 0, len(ids))
	for _, id := range ids {
		pairs = append(pairs, l.pairs[id])
	}
	return pairs, nil
}

// Pair returns one candidate pair by identifier.
func (l *EntityResolutionLedger) Pair(pairID string) (Pair, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	pair, ok := l.pairs[pairID]
	return pair, ok
}

// Match accepts or rejects one candidate pair. Accepting merges both sides.
func (l *EntityResolutionLedger) Match(pairID string, accept bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfgErr != nil {
		return ErrInvalidConfig
	}

	pair, ok := l.pairs[pairID]
	if !ok {
		return ErrUnknownPair
	}
	if pair.Status != PairPending {
		return ErrPairResolved
	}

	if !accept {
		pair.Status = PairRejected
		l.pairs[pairID] = pair
		return nil
	}

	if pair.Score < l.cfg.Threshold {
		return ErrBelowThreshold
	}

	leftEntity, ok := l.recordEntity[pair.Left]
	if !ok {
		return ErrUnknownRecord
	}
	rightEntity, ok := l.recordEntity[pair.Right]
	if !ok {
		return ErrUnknownRecord
	}
	if leftEntity != rightEntity {
		if _, err := l.mergeEntitiesLocked(leftEntity, rightEntity); err != nil {
			return err
		}
	}

	pair.Status = PairAccepted
	l.pairs[pairID] = pair
	return nil
}

// Merge combines two entities into one and keeps every record and source.
func (l *EntityResolutionLedger) Merge(entityA, entityB string) (Entity, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfgErr != nil {
		return Entity{}, ErrInvalidConfig
	}
	return l.mergeEntitiesLocked(entityA, entityB)
}

func (l *EntityResolutionLedger) mergeEntitiesLocked(entityA, entityB string) (Entity, error) {
	left, ok := l.entities[entityA]
	if !ok {
		return Entity{}, ErrUnknownEntity
	}
	right, ok := l.entities[entityB]
	if !ok {
		return Entity{}, ErrUnknownEntity
	}
	if entityA == entityB {
		return Entity{}, ErrSameEntity
	}

	recordIDs := unionSorted(left.Records, right.Records)
	version := left.Version
	if right.Version > version {
		version = right.Version
	}
	version++

	merged := Entity{
		ID:      entityA,
		Records: recordIDs,
		Sources: l.sourcesForRecords(recordIDs),
		Version: version,
	}
	l.entities[entityA] = merged
	delete(l.entities, entityB)
	for _, recordID := range right.Records {
		l.recordEntity[recordID] = entityA
	}
	return cloneEntity(merged), nil
}

// Split moves the listed records out of an entity into independent entities.
func (l *EntityResolutionLedger) Split(entityID string, records []string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfgErr != nil {
		return ErrInvalidConfig
	}

	splitIDs := uniqueStrings(records)
	if len(splitIDs) == 0 {
		return ErrEmptySplit
	}

	entity, ok := l.entities[entityID]
	if !ok {
		return ErrUnknownEntity
	}
	for _, recordID := range splitIDs {
		if owner, exists := l.recordEntity[recordID]; !exists || owner != entityID {
			return ErrRecordNotInEntity
		}
	}

	splitSet := make(map[string]struct{}, len(splitIDs))
	for _, recordID := range splitIDs {
		splitSet[recordID] = struct{}{}
	}
	remaining := make([]string, 0, len(entity.Records)-len(splitIDs))
	for _, recordID := range entity.Records {
		if _, moved := splitSet[recordID]; !moved {
			remaining = append(remaining, recordID)
		}
	}

	newEntityCount := len(l.entities) + len(splitIDs)
	if len(remaining) == 0 {
		newEntityCount--
	}
	if newEntityCount > l.cfg.MaxEntities {
		return ErrEntityLimit
	}

	oldMembers := make(map[string]struct{}, len(entity.Records))
	for _, recordID := range entity.Records {
		oldMembers[recordID] = struct{}{}
	}
	newVersion := entity.Version + 1

	if len(remaining) == 0 {
		delete(l.entities, entityID)
	} else {
		sort.Strings(remaining)
		entity.Records = remaining
		entity.Sources = l.sourcesForRecords(remaining)
		entity.Version = newVersion
		l.entities[entityID] = entity
	}

	for _, recordID := range splitIDs {
		newID := l.allocateEntityID()
		record := l.records[recordID]
		l.entities[newID] = Entity{
			ID:      newID,
			Records: []string{recordID},
			Sources: []string{record.Source},
			Version: newVersion,
		}
		l.recordEntity[recordID] = newID
	}

	// Accepted pairs were the old transitive closure. Pairs whose endpoints
	// lived in the split entity but now belong to different resulting entities
	// must not be able to merge the records back together later. The same
	// applies to queued reviews of those old internal pairs.
	for _, pairID := range l.pairOrder {
		pair := l.pairs[pairID]
		if pair.Status != PairPending && pair.Status != PairAccepted {
			continue
		}
		if _, leftWasMember := oldMembers[pair.Left]; !leftWasMember {
			continue
		}
		if _, rightWasMember := oldMembers[pair.Right]; !rightWasMember {
			continue
		}
		if l.recordEntity[pair.Left] != l.recordEntity[pair.Right] {
			pair.Status = PairRejected
			l.pairs[pairID] = pair
		}
	}

	return nil
}

// EntityOf returns the entity currently holding a record.
func (l *EntityResolutionLedger) EntityOf(recordID string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	entityID, ok := l.recordEntity[recordID]
	if !ok {
		return "", ErrUnknownRecord
	}
	return entityID, nil
}

// Entities lists every entity of the ledger.
func (l *EntityResolutionLedger) Entities() []Entity {
	l.mu.Lock()
	defer l.mu.Unlock()

	entities := make([]Entity, 0, len(l.entities))
	for _, entity := range l.entities {
		entities = append(entities, cloneEntity(entity))
	}
	sort.Slice(entities, func(i, j int) bool { return entities[i].ID < entities[j].ID })
	return entities
}

// Blocks lists the known blocking keys.
func (l *EntityResolutionLedger) Blocks() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	blocks := make([]string, 0, len(l.blocks))
	for block := range l.blocks {
		blocks = append(blocks, block)
	}
	sort.Strings(blocks)
	return blocks
}

// Record returns one stored record by identifier.
func (l *EntityResolutionLedger) Record(recordID string) (Record, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	record, ok := l.records[recordID]
	if !ok {
		return Record{}, false
	}
	return cloneRecord(record), true
}

type snapshotPayload struct {
	Format       int      `json:"format"`
	NextEntityID int64    `json:"next_entity_id"`
	NextPairID   int64    `json:"next_pair_id"`
	Records      []Record `json:"records"`
	Pairs        []Pair   `json:"pairs"`
	Entities     []Entity `json:"entities"`
}

// Snapshot serialises records, pairs, entities and their versions.
func (l *EntityResolutionLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfgErr != nil {
		return nil, ErrInvalidConfig
	}

	payload := snapshotPayload{
		Format:       snapshotFormatVersion,
		NextEntityID: l.nextEntityID,
		NextPairID:   l.nextPairID,
		Records:      make([]Record, 0, len(l.recordOrder)),
		Pairs:        make([]Pair, 0, len(l.pairOrder)),
		Entities:     make([]Entity, 0, len(l.entities)),
	}
	for _, recordID := range l.recordOrder {
		payload.Records = append(payload.Records, cloneRecord(l.records[recordID]))
	}
	for _, pairID := range l.pairOrder {
		payload.Pairs = append(payload.Pairs, l.pairs[pairID])
	}
	for _, entity := range l.entities {
		payload.Entities = append(payload.Entities, cloneEntity(entity))
	}
	sort.Slice(payload.Entities, func(i, j int) bool { return payload.Entities[i].ID < payload.Entities[j].ID })

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the ledger from a snapshot payload.
func (l *EntityResolutionLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfgErr != nil {
		return ErrInvalidConfig
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Format != snapshotFormatVersion {
		return fmt.Errorf("%w: unsupported format", ErrBadSnapshot)
	}
	if len(payload.Records) > l.cfg.MaxRecords {
		return ErrRecordLimit
	}
	if len(payload.Pairs) > l.cfg.MaxPairs {
		return ErrPairLimit
	}
	if len(payload.Entities) > l.cfg.MaxEntities {
		return ErrEntityLimit
	}

	records := make(map[string]Record, len(payload.Records))
	recordOrder := make([]string, 0, len(payload.Records))
	blocks := make(map[string][]string)
	for _, record := range payload.Records {
		if !validRecord(record) {
			return fmt.Errorf("%w: invalid record", ErrBadSnapshot)
		}
		if _, duplicate := records[record.ID]; duplicate {
			return fmt.Errorf("%w: duplicate record", ErrBadSnapshot)
		}
		stored := cloneRecord(record)
		records[stored.ID] = stored
		recordOrder = append(recordOrder, stored.ID)
		blocks[stored.BlockKey] = append(blocks[stored.BlockKey], stored.ID)
	}

	entities := make(map[string]Entity, len(payload.Entities))
	recordEntity := make(map[string]string, len(records))
	for _, entity := range payload.Entities {
		if strings.TrimSpace(entity.ID) == "" || entity.Version < 0 || len(entity.Records) == 0 {
			return fmt.Errorf("%w: invalid entity", ErrBadSnapshot)
		}
		if _, duplicate := entities[entity.ID]; duplicate {
			return fmt.Errorf("%w: duplicate entity", ErrBadSnapshot)
		}
		if _, collision := records[entity.ID]; collision {
			return fmt.Errorf("%w: entity id collides with record", ErrBadSnapshot)
		}

		members := make([]string, 0, len(entity.Records))
		seenMembers := make(map[string]struct{}, len(entity.Records))
		for _, recordID := range entity.Records {
			if _, seen := seenMembers[recordID]; seen {
				return fmt.Errorf("%w: duplicate entity member", ErrBadSnapshot)
			}
			if _, exists := records[recordID]; !exists {
				return fmt.Errorf("%w: unknown entity member", ErrBadSnapshot)
			}
			if _, assigned := recordEntity[recordID]; assigned {
				return fmt.Errorf("%w: record in multiple entities", ErrBadSnapshot)
			}
			seenMembers[recordID] = struct{}{}
			members = append(members, recordID)
			recordEntity[recordID] = entity.ID
		}
		sort.Strings(members)
		entities[entity.ID] = Entity{
			ID:      entity.ID,
			Records: members,
			Sources: sourcesForRecordIDs(members, records),
			Version: entity.Version,
		}
	}
	if len(recordEntity) != len(records) {
		return fmt.Errorf("%w: record has no entity", ErrBadSnapshot)
	}

	pairs := make(map[string]Pair, len(payload.Pairs))
	pairOrder := make([]string, 0, len(payload.Pairs))
	blockPairs := make(map[string][]string)
	seenPairs := make(map[string]struct{}, len(payload.Pairs))
	for _, pair := range payload.Pairs {
		if strings.TrimSpace(pair.ID) == "" {
			return fmt.Errorf("%w: invalid pair", ErrBadSnapshot)
		}
		if _, duplicate := pairs[pair.ID]; duplicate {
			return fmt.Errorf("%w: duplicate pair id", ErrBadSnapshot)
		}
		if pair.Status != PairPending && pair.Status != PairAccepted && pair.Status != PairRejected {
			return fmt.Errorf("%w: invalid pair status", ErrBadSnapshot)
		}
		if math.IsNaN(pair.Score) || math.IsInf(pair.Score, 0) || pair.Score < 0 || pair.Score > 1 {
			return fmt.Errorf("%w: invalid pair score", ErrBadSnapshot)
		}
		left, leftOK := records[pair.Left]
		right, rightOK := records[pair.Right]
		if !leftOK || !rightOK || pair.Left == pair.Right {
			return fmt.Errorf("%w: unknown pair endpoint", ErrBadSnapshot)
		}
		if left.BlockKey != right.BlockKey || pair.Block != left.BlockKey {
			return fmt.Errorf("%w: pair crosses blocks", ErrBadSnapshot)
		}
		pairKey := pair.Left + "\x00" + pair.Right
		if _, duplicate := seenPairs[pairKey]; duplicate {
			return fmt.Errorf("%w: duplicate endpoint pair", ErrBadSnapshot)
		}
		seenPairs[pairKey] = struct{}{}
		pairs[pair.ID] = pair
		pairOrder = append(pairOrder, pair.ID)
		blockPairs[pair.Block] = append(blockPairs[pair.Block], pair.ID)
	}

	nextEntityID := payload.NextEntityID
	if nextEntityID <= 0 {
		nextEntityID = 1
	}
	nextPairID := payload.NextPairID
	if nextPairID <= 0 {
		nextPairID = 1
	}

	l.records = records
	l.recordOrder = recordOrder
	l.blocks = blocks
	l.pairs = pairs
	l.pairOrder = pairOrder
	l.blockPairs = blockPairs
	l.entities = entities
	l.recordEntity = recordEntity
	l.nextEntityID = nextEntityID
	l.nextPairID = nextPairID
	return nil
}

func validRecord(record Record) bool {
	return strings.TrimSpace(record.ID) != "" &&
		strings.TrimSpace(record.Source) != "" &&
		strings.TrimSpace(record.BlockKey) != ""
}

func cloneRecord(record Record) Record {
	return Record{
		ID:       record.ID,
		Source:   record.Source,
		BlockKey: record.BlockKey,
		Fields:   cloneFields(record.Fields),
	}
}

func cloneFields(fields map[string]string) map[string]string {
	if fields == nil {
		return nil
	}
	cloned := make(map[string]string, len(fields))
	for field, value := range fields {
		cloned[field] = value
	}
	return cloned
}

func cloneEntity(entity Entity) Entity {
	return Entity{
		ID:      entity.ID,
		Records: append([]string(nil), entity.Records...),
		Sources: append([]string(nil), entity.Sources...),
		Version: entity.Version,
	}
}

func scorePair(left, right Record, weights map[string]float64) float64 {
	fieldSet := make(map[string]struct{}, len(left.Fields)+len(right.Fields))
	for field := range left.Fields {
		fieldSet[field] = struct{}{}
	}
	for field := range right.Fields {
		fieldSet[field] = struct{}{}
	}
	if len(fieldSet) == 0 {
		return 0
	}

	totalWeight := 0.0
	matchedWeight := 0.0
	for field := range fieldSet {
		weight := 1.0
		if configured, ok := weights[field]; ok {
			weight = configured
		}
		totalWeight += weight

		leftValue, leftOK := left.Fields[field]
		rightValue, rightOK := right.Fields[field]
		if leftOK && rightOK && leftValue == rightValue {
			matchedWeight += weight
		}
	}
	return matchedWeight / totalWeight
}

func unionSorted(left, right []string) []string {
	union := make([]string, 0, len(left)+len(right))
	union = append(union, left...)
	union = append(union, right...)
	sort.Strings(union)
	return uniqueStringsSorted(union)
}

func uniqueStrings(values []string) []string {
	unique := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	return unique
}

func uniqueStringsSorted(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	unique := values[:1]
	for _, value := range values[1:] {
		if value != unique[len(unique)-1] {
			unique = append(unique, value)
		}
	}
	return unique
}

func (l *EntityResolutionLedger) sourcesForRecords(recordIDs []string) []string {
	return sourcesForRecordIDs(recordIDs, l.records)
}

func sourcesForRecordIDs(recordIDs []string, records map[string]Record) []string {
	set := make(map[string]struct{}, len(recordIDs))
	for _, recordID := range recordIDs {
		set[records[recordID].Source] = struct{}{}
	}
	sources := make([]string, 0, len(set))
	for source := range set {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	return sources
}

func (l *EntityResolutionLedger) allocateEntityID() string {
	for {
		id := fmt.Sprintf("entity-%d", l.nextEntityID)
		l.nextEntityID++
		if _, exists := l.records[id]; exists {
			continue
		}
		if _, exists := l.entities[id]; exists {
			continue
		}
		return id
	}
}

func (l *EntityResolutionLedger) allocatePairID() string {
	for {
		id := fmt.Sprintf("pair-%d", l.nextPairID)
		l.nextPairID++
		if _, exists := l.pairs[id]; exists {
			continue
		}
		if _, exists := l.records[id]; exists {
			continue
		}
		if _, exists := l.entities[id]; exists {
			continue
		}
		return id
	}
}
