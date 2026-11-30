package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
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

	snapshotFormatVersion = 1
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

type tableEntry struct {
	spec            TableSpec
	columns         map[string]ColumnKind
	partitions      []Partition
	generation      int64
	stats           Stats
	hasStats        bool
	statsGeneration int64
}

// PartitionPruningPlanner maps query predicates onto the partition set of a
// table and falls back to a full table plan when it cannot prune safely.
type PartitionPruningPlanner struct {
	mu     sync.RWMutex
	cfg    PlannerConfig
	now    time.Time
	tables map[string]*tableEntry
}

// NewPartitionPruningPlanner builds an empty planner with the given limits.
func NewPartitionPruningPlanner(cfg PlannerConfig) *PartitionPruningPlanner {
	cfg = effectiveConfig(cfg)
	return &PartitionPruningPlanner{
		cfg:    cfg,
		now:    time.Now(),
		tables: make(map[string]*tableEntry),
	}
}

func effectiveConfig(cfg PlannerConfig) PlannerConfig {
	if cfg.MaxTables <= 0 {
		cfg.MaxTables = DefaultMaxTables
	}
	if cfg.MaxPartitionsPerTable <= 0 {
		cfg.MaxPartitionsPerTable = DefaultMaxPartitionsPerTable
	}
	if cfg.MaxPredicateTerms <= 0 {
		cfg.MaxPredicateTerms = DefaultMaxPredicateTerms
	}
	if cfg.StatsTTL <= 0 {
		cfg.StatsTTL = DefaultStatsTTL
	}
	return cfg
}

// Limits returns the effective capacity limits.
func (p *PartitionPruningPlanner) Limits() PlannerLimits {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return PlannerLimits{
		MaxTables:             p.cfg.MaxTables,
		MaxPartitionsPerTable: p.cfg.MaxPartitionsPerTable,
		MaxPredicateTerms:     p.cfg.MaxPredicateTerms,
		StatsTTL:              p.cfg.StatsTTL,
	}
}

// SetNow injects the clock used to decide whether statistics are stale.
func (p *PartitionPruningPlanner) SetNow(now time.Time) {
	p.mu.Lock()
	p.now = now
	p.mu.Unlock()
}

// RegisterTable registers a partitioned table and its partition domain.
func (p *PartitionPruningPlanner) RegisterTable(table TableSpec) error {
	spec, columns, err := normalizeTableSpec(table)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.tables[spec.Name]; ok {
		return ErrDuplicateTable
	}
	if len(p.tables) >= p.cfg.MaxTables {
		return ErrTableLimit
	}
	if p.tables == nil {
		p.tables = make(map[string]*tableEntry)
	}
	p.tables[spec.Name] = &tableEntry{
		spec:       spec,
		columns:    columns,
		partitions: make([]Partition, 0),
		generation: 1,
	}
	return nil
}

// Tables lists the registered tables ordered by name.
func (p *PartitionPruningPlanner) Tables() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	names := make([]string, 0, len(p.tables))
	for name := range p.tables {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// AddPartition appends one partition to a table catalog.
func (p *PartitionPruningPlanner) AddPartition(table string, part Partition) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	entry, ok := p.tables[table]
	if !ok {
		return ErrUnknownTable
	}
	if err := validatePartitionShape(entry.spec, entry.columns, part); err != nil {
		return err
	}
	for _, existing := range entry.partitions {
		if existing.ID == part.ID {
			return ErrDuplicatePartition
		}
		if partitionOverlaps(existing, part, entry.columns[entry.spec.PartitionColumn]) {
			return ErrPartitionOverlap
		}
	}
	if len(entry.partitions) >= p.cfg.MaxPartitionsPerTable {
		return ErrPartitionLimit
	}

	entry.partitions = append(entry.partitions, clonePartition(part))
	sort.Slice(entry.partitions, func(i, j int) bool {
		return entry.partitions[i].ID < entry.partitions[j].ID
	})
	entry.generation++
	return nil
}

// Partitions lists the partitions of a table ordered by identifier.
func (p *PartitionPruningPlanner) Partitions(table string) ([]Partition, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	entry, ok := p.tables[table]
	if !ok {
		return nil, ErrUnknownTable
	}
	return clonePartitions(entry.partitions), nil
}

// Prune returns the partitions a query has to scan.
func (p *PartitionPruningPlanner) Prune(table string, predicate Predicate) (Plan, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	entry, ok := p.tables[table]
	if !ok {
		return Plan{}, ErrUnknownTable
	}
	if err := validatePredicate(predicate, entry.columns, p.cfg.MaxPredicateTerms); err != nil {
		return Plan{}, err
	}
	plan, _, err := p.planLocked(entry, predicate)
	return plan, err
}

// Explain returns one human readable line per partition of the table.
func (p *PartitionPruningPlanner) Explain(table string, predicate Predicate) ([]string, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	entry, ok := p.tables[table]
	if !ok {
		return nil, ErrUnknownTable
	}
	if err := validatePredicate(predicate, entry.columns, p.cfg.MaxPredicateTerms); err != nil {
		return nil, err
	}
	_, reasons, err := p.planLocked(entry, predicate)
	if err != nil {
		return nil, err
	}

	parts := clonePartitions(entry.partitions)
	kind := entry.columns[entry.spec.PartitionColumn]
	lines := make([]string, 0, len(parts))
	for _, part := range parts {
		reason := reasons[part.ID]
		if reason == "" {
			reason = "skip (no plan decision)"
		}
		lines = append(lines, fmt.Sprintf("%s [%s,%s): %s",
			part.ID,
			formatValue(kind, part.Low),
			formatValue(kind, part.High),
			reason))
	}
	return lines, nil
}

// InvalidateStats marks the statistics of a table as stale.
func (p *PartitionPruningPlanner) InvalidateStats(table string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.tables[table]
	if !ok {
		return ErrUnknownTable
	}
	entry.generation++
	entry.stats = Stats{}
	entry.hasStats = false
	entry.statsGeneration = 0
	return nil
}

// RefreshStats installs a fresh statistics snapshot for a table.
func (p *PartitionPruningPlanner) RefreshStats(table string, stats Stats) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.tables[table]
	if !ok {
		return ErrUnknownTable
	}
	if err := validateStats(stats); err != nil {
		return err
	}
	entry.generation++
	entry.stats = stats
	entry.hasStats = true
	entry.statsGeneration = entry.generation
	return nil
}

// StatsOf returns the installed statistics of a table.
func (p *PartitionPruningPlanner) StatsOf(table string) (Stats, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	entry, ok := p.tables[table]
	if !ok || !entry.hasStats {
		return Stats{}, false
	}
	return entry.stats, true
}

type plannerSnapshot struct {
	Format int             `json:"format"`
	Tables []tableSnapshot `json:"tables"`
}

type tableSnapshot struct {
	Spec            TableSpec   `json:"spec"`
	Partitions      []Partition `json:"partitions"`
	Generation      int64       `json:"generation"`
	Stats           Stats       `json:"stats"`
	HasStats        bool        `json:"has_stats"`
	StatsGeneration int64       `json:"stats_generation"`
	Digest          string      `json:"digest"`
}

// Snapshot serialises tables, partitions, statistics and generations.
func (p *PartitionPruningPlanner) Snapshot() ([]byte, error) {
	p.mu.RLock()
	names := make([]string, 0, len(p.tables))
	for name := range p.tables {
		names = append(names, name)
	}
	sort.Strings(names)

	snap := plannerSnapshot{
		Format: snapshotFormatVersion,
		Tables: make([]tableSnapshot, 0, len(names)),
	}
	for _, name := range names {
		entry := p.tables[name]
		ts := tableSnapshot{
			Spec:            cloneTableSpec(entry.spec),
			Partitions:      clonePartitions(entry.partitions),
			Generation:      entry.generation,
			Stats:           entry.stats,
			HasStats:        entry.hasStats,
			StatsGeneration: entry.statsGeneration,
		}
		ts.Digest = tableSnapshotDigest(ts)
		snap.Tables = append(snap.Tables, ts)
	}
	p.mu.RUnlock()

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("serialize snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the planner from a snapshot payload.
func (p *PartitionPruningPlanner) Restore(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var snap plannerSnapshot
	if err := dec.Decode(&snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: trailing snapshot data", ErrBadSnapshot)
	}
	if snap.Format != snapshotFormatVersion {
		return fmt.Errorf("%w: unsupported snapshot format", ErrBadSnapshot)
	}

	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()
	cfg = effectiveConfig(cfg)
	if len(snap.Tables) > cfg.MaxTables {
		return fmt.Errorf("%w: table count exceeds limit", ErrRestoreInconsistent)
	}

	tables := make(map[string]*tableEntry, len(snap.Tables))
	for _, ts := range snap.Tables {
		spec, columns, err := normalizeTableSpec(ts.Spec)
		if err != nil {
			return fmt.Errorf("%w: table %q: %v", ErrRestoreInconsistent, ts.Spec.Name, err)
		}
		if _, duplicate := tables[spec.Name]; duplicate {
			return fmt.Errorf("%w: duplicate table %q", ErrRestoreInconsistent, spec.Name)
		}
		if ts.Generation < 1 {
			return fmt.Errorf("%w: table %q has invalid generation", ErrRestoreInconsistent, spec.Name)
		}
		if ts.Digest != tableSnapshotDigest(ts) {
			return fmt.Errorf("%w: table %q digest mismatch", ErrRestoreInconsistent, spec.Name)
		}
		if ts.HasStats {
			if err := validateStats(ts.Stats); err != nil {
				return fmt.Errorf("%w: table %q statistics: %v", ErrRestoreInconsistent, spec.Name, err)
			}
			if ts.StatsGeneration < 1 || ts.StatsGeneration > ts.Generation {
				return fmt.Errorf("%w: table %q has invalid statistics generation", ErrRestoreInconsistent, spec.Name)
			}
		} else if ts.StatsGeneration != 0 || ts.Stats.Version != 0 || ts.Stats.RowCount != 0 || !ts.Stats.CollectedAt.IsZero() {
			return fmt.Errorf("%w: table %q has stray statistics", ErrRestoreInconsistent, spec.Name)
		}

		parts, err := validateSnapshotPartitions(spec, columns, ts.Partitions, cfg.MaxPartitionsPerTable)
		if err != nil {
			return fmt.Errorf("%w: table %q partitions: %v", ErrRestoreInconsistent, spec.Name, err)
		}
		tables[spec.Name] = &tableEntry{
			spec:            spec,
			columns:         columns,
			partitions:      parts,
			generation:      ts.Generation,
			stats:           ts.Stats,
			hasStats:        ts.HasStats,
			statsGeneration: ts.StatsGeneration,
		}
	}

	p.mu.Lock()
	p.tables = tables
	p.mu.Unlock()
	return nil
}

func normalizeTableSpec(table TableSpec) (TableSpec, map[string]ColumnKind, error) {
	if !validIdentifier(table.Name) || !validIdentifier(table.PartitionColumn) || len(table.Columns) == 0 {
		return TableSpec{}, nil, ErrInvalidTable
	}
	columns := make(map[string]ColumnKind, len(table.Columns))
	copiedColumns := make([]ColumnSpec, len(table.Columns))
	for i, column := range table.Columns {
		if !validIdentifier(column.Name) {
			return TableSpec{}, nil, ErrInvalidTable
		}
		if column.Kind != ColumnInt && column.Kind != ColumnText {
			return TableSpec{}, nil, ErrInvalidTable
		}
		if _, duplicate := columns[column.Name]; duplicate {
			return TableSpec{}, nil, ErrInvalidTable
		}
		columns[column.Name] = column.Kind
		copiedColumns[i] = column
	}
	kind, ok := columns[table.PartitionColumn]
	if !ok {
		return TableSpec{}, nil, ErrUnknownColumn
	}
	if compareValues(kind, table.DomainLow, table.DomainHigh) >= 0 {
		return TableSpec{}, nil, ErrInvalidTable
	}

	spec := table
	spec.Columns = copiedColumns
	return spec, columns, nil
}

func validIdentifier(name string) bool {
	return strings.TrimSpace(name) != "" && !strings.ContainsAny(name, "\r\n")
}

func cloneTableSpec(spec TableSpec) TableSpec {
	spec.Columns = append([]ColumnSpec(nil), spec.Columns...)
	return spec
}

func clonePartition(part Partition) Partition {
	return part
}

func clonePartitions(parts []Partition) []Partition {
	result := make([]Partition, len(parts))
	copy(result, parts)
	sort.Slice(result, func(i, j int) bool {
		return result[i].ID < result[j].ID
	})
	return result
}

func validatePartitionShape(spec TableSpec, columns map[string]ColumnKind, part Partition) error {
	if !validIdentifier(part.ID) {
		return ErrInvalidPartition
	}
	kind, ok := columns[part.Column]
	if !ok {
		return ErrUnknownColumn
	}
	if part.Column != spec.PartitionColumn {
		return ErrInvalidPartition
	}
	if compareValues(kind, part.Low, part.High) >= 0 {
		return ErrInvalidPartition
	}
	if compareValues(kind, part.Low, spec.DomainLow) < 0 || compareValues(kind, part.High, spec.DomainHigh) > 0 {
		return ErrPartitionOutOfDomain
	}
	return nil
}

func partitionOverlaps(a, b Partition, kind ColumnKind) bool {
	return compareValues(kind, a.Low, b.High) < 0 && compareValues(kind, b.Low, a.High) < 0
}

func validateSnapshotPartitions(spec TableSpec, columns map[string]ColumnKind, parts []Partition, max int) ([]Partition, error) {
	if len(parts) > max {
		return nil, ErrPartitionLimit
	}
	seen := make(map[string]struct{}, len(parts))
	result := make([]Partition, 0, len(parts))
	kind := columns[spec.PartitionColumn]
	for _, part := range parts {
		if err := validatePartitionShape(spec, columns, part); err != nil {
			return nil, err
		}
		if _, duplicate := seen[part.ID]; duplicate {
			return nil, ErrDuplicatePartition
		}
		for _, existing := range result {
			if partitionOverlaps(existing, part, kind) {
				return nil, ErrPartitionOverlap
			}
		}
		seen[part.ID] = struct{}{}
		result = append(result, clonePartition(part))
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ID < result[j].ID
	})
	return result, nil
}

func validatePredicate(predicate Predicate, columns map[string]ColumnKind, maxTerms int) error {
	count := 0
	return validatePredicateNode(predicate, columns, maxTerms, &count)
}

func validatePredicateNode(predicate Predicate, columns map[string]ColumnKind, maxTerms int, count *int) error {
	*count = *count + 1
	if *count > maxTerms {
		return ErrPredicateTooLarge
	}

	switch predicate.Op {
	case PredEq:
		_, err := predicateColumnKind(predicate.Column, columns)
		return err
	case PredIn:
		kind, err := predicateColumnKind(predicate.Column, columns)
		if err != nil {
			return err
		}
		if len(predicate.Values) == 0 {
			return ErrInvalidPredicate
		}
		_ = kind
		return nil
	case PredRange:
		kind, err := predicateColumnKind(predicate.Column, columns)
		if err != nil {
			return err
		}
		if compareValues(kind, predicate.Low, predicate.High) >= 0 {
			return ErrInvalidPredicate
		}
		return nil
	case PredAnd, PredOr:
		if len(predicate.Children) < 2 {
			return ErrInvalidPredicate
		}
		if predicate.Column != "" {
			if _, ok := columns[predicate.Column]; !ok {
				return ErrUnknownColumn
			}
		}
		for _, child := range predicate.Children {
			if err := validatePredicateNode(child, columns, maxTerms, count); err != nil {
				return err
			}
		}
		return nil
	default:
		return ErrUnknownOp
	}
}

func predicateColumnKind(column string, columns map[string]ColumnKind) (ColumnKind, error) {
	kind, ok := columns[column]
	if !ok {
		return 0, ErrUnknownColumn
	}
	return kind, nil
}

func validateStats(stats Stats) error {
	if stats.Version <= 0 || stats.CollectedAt.IsZero() || stats.RowCount < 0 {
		return ErrStatsUnknown
	}
	return nil
}

func (p *PartitionPruningPlanner) planLocked(entry *tableEntry, predicate Predicate) (Plan, map[string]string, error) {
	parts := clonePartitions(entry.partitions)
	kind := entry.columns[entry.spec.PartitionColumn]
	plan := Plan{
		Table:      entry.spec.Name,
		Scan:       make([]string, 0),
		Pruned:     make([]string, 0),
		Generation: entry.generation,
	}
	reasons := make(map[string]string, len(parts))

	fallbackReasons := make([]string, 0, 2)
	if gap := coverageGapReason(parts, entry.spec, kind); gap != "" {
		fallbackReasons = append(fallbackReasons, gap)
	}
	if fresh, reason := p.statsFresh(entry); !fresh {
		fallbackReasons = append(fallbackReasons, reason)
	}

	if len(fallbackReasons) > 0 {
		plan.Fallback = true
		plan.Reason = strings.Join(fallbackReasons, "; ")
		for _, part := range parts {
			if part.Empty {
				plan.Pruned = append(plan.Pruned, part.ID)
				reasons[part.ID] = "skip (empty partition)"
				continue
			}
			plan.Scan = append(plan.Scan, part.ID)
			reasons[part.ID] = "scan (fallback: " + plan.Reason + ")"
		}
		return plan, reasons, nil
	}

	matched := evaluatePredicate(predicate, entry.spec, entry.columns, parts)
	for _, part := range parts {
		if part.Empty {
			plan.Pruned = append(plan.Pruned, part.ID)
			reasons[part.ID] = "skip (empty partition)"
			continue
		}
		if matched[part.ID] {
			plan.Scan = append(plan.Scan, part.ID)
			reasons[part.ID] = "scan (predicate intersects partition)"
		} else {
			plan.Pruned = append(plan.Pruned, part.ID)
			reasons[part.ID] = "skip (predicate does not intersect partition)"
		}
	}
	return plan, reasons, nil
}

func (p *PartitionPruningPlanner) statsFresh(entry *tableEntry) (bool, string) {
	if !entry.hasStats {
		return false, "statistics are unavailable"
	}
	if entry.statsGeneration != entry.generation {
		return false, "statistics predate the current partition catalog"
	}
	if p.now.Sub(entry.stats.CollectedAt) > p.cfg.StatsTTL {
		return false, "statistics are stale"
	}
	return true, ""
}

func coverageGapReason(parts []Partition, spec TableSpec, kind ColumnKind) string {
	if len(parts) == 0 {
		return "partition catalog has a gap: table domain is not covered"
	}
	ordered := clonePartitions(parts)
	sort.Slice(ordered, func(i, j int) bool {
		if compared := compareValues(kind, ordered[i].Low, ordered[j].Low); compared != 0 {
			return compared < 0
		}
		return ordered[i].ID < ordered[j].ID
	})

	cursor := spec.DomainLow
	for _, part := range ordered {
		compared := compareValues(kind, part.Low, cursor)
		if compared > 0 {
			return fmt.Sprintf("partition catalog has a gap between %s and %s",
				formatValue(kind, cursor), formatValue(kind, part.Low))
		}
		if compared < 0 {
			return "partition catalog has overlapping partitions"
		}
		cursor = part.High
	}
	if compared := compareValues(kind, cursor, spec.DomainHigh); compared < 0 {
		return fmt.Sprintf("partition catalog has a gap between %s and %s",
			formatValue(kind, cursor), formatValue(kind, spec.DomainHigh))
	}
	if compared := compareValues(kind, cursor, spec.DomainHigh); compared > 0 {
		return "partition catalog extends beyond the table domain"
	}
	return ""
}

func evaluatePredicate(predicate Predicate, spec TableSpec, columns map[string]ColumnKind, parts []Partition) map[string]bool {
	nonEmpty := make(map[string]bool, len(parts))
	for _, part := range parts {
		if !part.Empty {
			nonEmpty[part.ID] = true
		}
	}

	switch predicate.Op {
	case PredAnd:
		var result map[string]bool
		for _, child := range predicate.Children {
			childResult := evaluatePredicate(child, spec, columns, parts)
			if result == nil {
				result = cloneSet(childResult)
				continue
			}
			for id := range result {
				if !childResult[id] {
					delete(result, id)
				}
			}
		}
		if result == nil {
			return make(map[string]bool)
		}
		return result
	case PredOr:
		result := make(map[string]bool)
		for _, child := range predicate.Children {
			for id := range evaluatePredicate(child, spec, columns, parts) {
				result[id] = true
			}
		}
		return result
	}

	if predicate.Column != spec.PartitionColumn {
		return cloneSet(nonEmpty)
	}

	kind := columns[predicate.Column]
	result := make(map[string]bool)
	for _, part := range parts {
		if part.Empty {
			continue
		}
		match := false
		switch predicate.Op {
		case PredEq:
			match = compareValues(kind, part.Low, predicate.Value) <= 0 &&
				compareValues(kind, predicate.Value, part.High) < 0
		case PredIn:
			for _, value := range predicate.Values {
				if compareValues(kind, part.Low, value) <= 0 && compareValues(kind, value, part.High) < 0 {
					match = true
					break
				}
			}
		case PredRange:
			match = compareValues(kind, part.Low, predicate.High) < 0 &&
				compareValues(kind, predicate.Low, part.High) < 0
		}
		if match {
			result[part.ID] = true
		}
	}
	return result
}

func cloneSet(set map[string]bool) map[string]bool {
	result := make(map[string]bool, len(set))
	for key, value := range set {
		result[key] = value
	}
	return result
}

func compareValues(kind ColumnKind, a, b Value) int {
	if kind == ColumnText {
		switch {
		case a.Text < b.Text:
			return -1
		case a.Text > b.Text:
			return 1
		default:
			return 0
		}
	}
	switch {
	case a.Int < b.Int:
		return -1
	case a.Int > b.Int:
		return 1
	default:
		return 0
	}
}

func formatValue(kind ColumnKind, value Value) string {
	if kind == ColumnText {
		return strconv.Quote(value.Text)
	}
	return strconv.FormatInt(value.Int, 10)
}

func tableSnapshotDigest(ts tableSnapshot) string {
	ts.Digest = ""
	data, err := json.Marshal(ts)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:])
}
