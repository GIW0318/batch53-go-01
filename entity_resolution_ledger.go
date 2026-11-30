package task

import (
	"errors"
	"sync"
)

var (
	errNotImplemented = errors.New("not implemented")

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
// keeps merge and split operations auditable through a union find structure.
type EntityResolutionLedger struct {
	mu  sync.Mutex
	cfg LedgerConfig
}

// NewEntityResolutionLedger builds an empty ledger with the given settings.
func NewEntityResolutionLedger(cfg LedgerConfig) *EntityResolutionLedger {
	return &EntityResolutionLedger{cfg: cfg}
}

// AddRecord appends one source record and scores it against the records that
// already share its blocking key.
func (l *EntityResolutionLedger) AddRecord(record Record) error {
	return errNotImplemented
}

// Candidates lists the scored pairs of one blocking key in generation order.
func (l *EntityResolutionLedger) Candidates(blockKey string) ([]Pair, error) {
	return nil, errNotImplemented
}

// Pair returns one candidate pair by identifier.
func (l *EntityResolutionLedger) Pair(pairID string) (Pair, bool) {
	return Pair{}, false
}

// Match accepts or rejects one candidate pair. Accepting merges both sides.
func (l *EntityResolutionLedger) Match(pairID string, accept bool) error {
	return errNotImplemented
}

// Merge combines two entities into one and keeps every record and source.
func (l *EntityResolutionLedger) Merge(entityA, entityB string) (Entity, error) {
	return Entity{}, errNotImplemented
}

// Split moves the listed records out of an entity into independent entities.
func (l *EntityResolutionLedger) Split(entityID string, records []string) error {
	return errNotImplemented
}

// EntityOf returns the entity currently holding a record.
func (l *EntityResolutionLedger) EntityOf(recordID string) (string, error) {
	return "", errNotImplemented
}

// Entities lists every entity of the ledger.
func (l *EntityResolutionLedger) Entities() []Entity {
	return nil
}

// Blocks lists the known blocking keys.
func (l *EntityResolutionLedger) Blocks() []string {
	return nil
}

// Record returns one stored record by identifier.
func (l *EntityResolutionLedger) Record(recordID string) (Record, bool) {
	return Record{}, false
}

// Snapshot serialises records, pairs, entities and their versions.
func (l *EntityResolutionLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the ledger from a snapshot payload.
func (l *EntityResolutionLedger) Restore(data []byte) error {
	return errNotImplemented
}
