package task

import (
	"errors"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTable         = errors.New("invalid table declaration")
	ErrDuplicateTable       = errors.New("table already registered")
	ErrTableLimit           = errors.New("table limit reached")
	ErrUnknownTable         = errors.New("table is not registered")
	ErrUnknownColumn        = errors.New("unknown column")
	ErrInvalidPartition     = errors.New("invalid partition declaration")
	ErrDuplicatePartition   = errors.New("duplicate partition id")
	ErrPartitionLimit       = errors.New("partition limit reached")
	ErrPartitionOutOfDomain = errors.New("partition outside the table domain")
	ErrPartitionOverlap     = errors.New("partition overlaps a declared partition")
	ErrInvalidPredicate     = errors.New("invalid predicate")
	ErrUnknownOp            = errors.New("unknown predicate operator")
	ErrPredicateTooLarge    = errors.New("predicate term limit reached")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
	ErrRestoreInconsistent  = errors.New("snapshot is inconsistent with the current catalog")
	ErrStatsUnknown         = errors.New("statistics are not available for the table")
)

const (
	// DefaultMaxTables is the default number of registered tables.
	DefaultMaxTables = 8

	// DefaultMaxPartitionsPerTable is the default partition catalog size of
	// one table.
	DefaultMaxPartitionsPerTable = 64

	// DefaultMaxPredicateTerms is the default number of predicate nodes one
	// prune call may carry.
	DefaultMaxPredicateTerms = 24

	// DefaultStatsTTL is the default lifetime of collected statistics.
	DefaultStatsTTL = 10 * time.Minute
)

// ColumnKind selects how values of a column are compared.
type ColumnKind int

const (
	// ColumnInt compares values as integers.
	ColumnInt ColumnKind = iota + 1
	// ColumnText compares values as strings.
	ColumnText
)

// Value is one typed comparison value.
type Value struct {
	Int  int64
	Text string
}

// ColumnSpec declares one column of a table.
type ColumnSpec struct {
	Name string
	Kind ColumnKind
}

// TableSpec declares a partitioned table together with the closed open domain
// its partition column must cover.
type TableSpec struct {
	Name            string
	PartitionColumn string
	Columns         []ColumnSpec
	DomainLow       Value
	DomainHigh      Value
}

// Partition is one half open range of the partition column. Empty marks a
// declared partition that holds no rows.
type Partition struct {
	ID     string
	Column string
	Low    Value
	High   Value
	Empty  bool
}

// PredicateOp enumerates the supported predicate operators.
type PredicateOp int

const (
	// PredEq matches one value.
	PredEq PredicateOp = iota + 1
	// PredIn matches a value list.
	PredIn
	// PredRange matches a half open range.
	PredRange
	// PredAnd combines children with intersection.
	PredAnd
	// PredOr combines children with union.
	PredOr
)

// Predicate is one node of a filter expression.
type Predicate struct {
	Op       PredicateOp
	Column   string
	Value    Value
	Values   []Value
	Low      Value
	High     Value
	Children []Predicate
}

// Stats is the collected statistics of one table.
type Stats struct {
	Version     int64
	CollectedAt time.Time
	RowCount    int64
}

// Plan is the outcome of one prune call. Fallback marks a conservative full
// table plan.
type Plan struct {
	Table      string
	Scan       []string
	Pruned     []string
	Fallback   bool
	Reason     string
	Generation int64
}

// PlannerConfig carries the capacity and staleness limits of the planner.
type PlannerConfig struct {
	MaxTables             int
	MaxPartitionsPerTable int
	MaxPredicateTerms     int
	StatsTTL              time.Duration
}

// PlannerLimits is the effective limit set of a planner.
type PlannerLimits struct {
	MaxTables             int
	MaxPartitionsPerTable int
	MaxPredicateTerms     int
	StatsTTL              time.Duration
}

// PartitionPruningPlanner maps query predicates onto the partition set of a
// table and falls back to a full table plan when it cannot prune safely.
type PartitionPruningPlanner struct {
	mu  sync.RWMutex
	cfg PlannerConfig
	now time.Time
}

// NewPartitionPruningPlanner builds an empty planner with the given limits.
func NewPartitionPruningPlanner(cfg PlannerConfig) *PartitionPruningPlanner {
	return &PartitionPruningPlanner{cfg: cfg}
}

// Limits returns the effective capacity limits.
func (p *PartitionPruningPlanner) Limits() PlannerLimits {
	return PlannerLimits{}
}

// SetNow injects the clock used to decide whether statistics are stale.
func (p *PartitionPruningPlanner) SetNow(now time.Time) {
}

// RegisterTable registers a partitioned table and its partition domain.
func (p *PartitionPruningPlanner) RegisterTable(table TableSpec) error {
	return errNotImplemented
}

// Tables lists the registered tables ordered by name.
func (p *PartitionPruningPlanner) Tables() []string {
	return nil
}

// AddPartition appends one partition to a table catalog.
func (p *PartitionPruningPlanner) AddPartition(table string, part Partition) error {
	return errNotImplemented
}

// Partitions lists the partitions of a table ordered by identifier.
func (p *PartitionPruningPlanner) Partitions(table string) ([]Partition, error) {
	return nil, errNotImplemented
}

// Prune returns the partitions a query has to scan.
func (p *PartitionPruningPlanner) Prune(table string, predicate Predicate) (Plan, error) {
	return Plan{}, errNotImplemented
}

// Explain returns one human readable line per partition of the table.
func (p *PartitionPruningPlanner) Explain(table string, predicate Predicate) ([]string, error) {
	return nil, errNotImplemented
}

// InvalidateStats marks the statistics of a table as stale.
func (p *PartitionPruningPlanner) InvalidateStats(table string) error {
	return errNotImplemented
}

// RefreshStats installs a fresh statistics snapshot for a table.
func (p *PartitionPruningPlanner) RefreshStats(table string, stats Stats) error {
	return errNotImplemented
}

// StatsOf returns the installed statistics of a table.
func (p *PartitionPruningPlanner) StatsOf(table string) (Stats, bool) {
	return Stats{}, false
}

// Snapshot serialises tables, partitions, statistics and generations.
func (p *PartitionPruningPlanner) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the planner from a snapshot payload.
func (p *PartitionPruningPlanner) Restore(data []byte) error {
	return errNotImplemented
}
