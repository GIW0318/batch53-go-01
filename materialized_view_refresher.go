package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidView        = errors.New("invalid view name")
	ErrViewExists         = errors.New("view already registered")
	ErrUnknownView        = errors.New("unknown view")
	ErrDependencyCycle    = errors.New("dependency cycle")
	ErrInvalidWatermark   = errors.New("invalid watermark")
	ErrStaleWatermark     = errors.New("stale base table watermark")
	ErrViewNotDirty       = errors.New("view is not dirty")
	ErrRefreshInProgress  = errors.New("refresh already in progress")
	ErrUnknownJob         = errors.New("unknown refresh job")
	ErrStaleRead          = errors.New("refresh read an older base table version")
	ErrGenerationConflict = errors.New("generation conflict")
	ErrLimitExceeded      = errors.New("limit exceeded")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// ViewState is the lifecycle state of one materialized view.
type ViewState string

const (
	ViewClean      ViewState = "clean"
	ViewDirty      ViewState = "dirty"
	ViewRefreshing ViewState = "refreshing"
	ViewPublished  ViewState = "published"
	ViewFailed     ViewState = "failed"
)

// RefresherConfig bounds the dependency graph and refresh resources.
type RefresherConfig struct {
	MaxDirty               int
	MaxDepsPerView         int
	MaxRetainedGenerations int
	MaxNodes               int
}

// ViewNode is one materialized view in the dependency graph.
type ViewNode struct {
	Name         string
	Dependencies []string
	State        ViewState
	Watermark    int64
}

// RefreshJob is handed out when a dirty view starts refreshing.
type RefreshJob struct {
	View             string
	TriggerWatermark int64
	Generation       int64
}

// RefreshResult is submitted when a refresh has read its inputs.
type RefreshResult struct {
	View       string
	Generation int64
	Watermark  int64
}

// MaterializedViewRefresher maintains the dependency graph, base table
// watermarks and published generations of materialized views.
type MaterializedViewRefresher struct {
	cfg RefresherConfig
}

// NewMaterializedViewRefresher builds an empty refresher.
func NewMaterializedViewRefresher(cfg RefresherConfig) *MaterializedViewRefresher {
	return &MaterializedViewRefresher{cfg: cfg}
}

// RegisterView adds a view with its dependencies to the graph.
func (r *MaterializedViewRefresher) RegisterView(name string, dependencies []string) error {
	return errNotImplemented
}

// BaseTableVersion records a new version of a base table and dirties its
// dependents.
func (r *MaterializedViewRefresher) BaseTableVersion(table string, version int64) error {
	return errNotImplemented
}

// BaseWatermark reports the latest recorded version of a base table.
func (r *MaterializedViewRefresher) BaseWatermark(table string) (int64, bool) {
	return 0, false
}

// DirtySet lists the dirty views in stable order.
func (r *MaterializedViewRefresher) DirtySet() []string {
	return nil
}

// RefreshOrder returns the dirty views in dependency order.
func (r *MaterializedViewRefresher) RefreshOrder() ([]string, error) {
	return nil, errNotImplemented
}

// StartRefresh begins a refresh for one dirty view.
func (r *MaterializedViewRefresher) StartRefresh(view string) (RefreshJob, error) {
	return RefreshJob{}, errNotImplemented
}

// SubmitRefresh records the inputs read by an in-flight refresh.
func (r *MaterializedViewRefresher) SubmitRefresh(job RefreshJob, readWatermark int64) (RefreshResult, error) {
	return RefreshResult{}, errNotImplemented
}

// Publish atomically switches all submitted views of a generation.
func (r *MaterializedViewRefresher) Publish(generation int64) error {
	return errNotImplemented
}

// CurrentGeneration reports the currently published generation.
func (r *MaterializedViewRefresher) CurrentGeneration() int64 {
	return 0
}

// Invalidate marks a view and its downstream views dirty.
func (r *MaterializedViewRefresher) Invalidate(view string) error {
	return errNotImplemented
}

// State reports the lifecycle state of one view.
func (r *MaterializedViewRefresher) State(view string) (ViewState, bool) {
	return "", false
}

// DeleteView removes a view that has no downstream dependents.
func (r *MaterializedViewRefresher) DeleteView(name string) error {
	return errNotImplemented
}

// Snapshot serialises the dependency graph, watermarks and generation pointer.
func (r *MaterializedViewRefresher) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the refresher state from a snapshot payload.
func (r *MaterializedViewRefresher) Restore(data []byte) error {
	return errNotImplemented
}
