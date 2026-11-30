package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidSubscriber    = errors.New("invalid subscriber")
	ErrInvalidPath          = errors.New("invalid path")
	ErrUnauthorizedPath     = errors.New("path outside the authorized subtree")
	ErrSubscriptionLimit    = errors.New("subscription limit reached")
	ErrPathLimit            = errors.New("path entry limit reached")
	ErrSubscriptionNotFound = errors.New("subscription not found")
	ErrInvalidRequest       = errors.New("invalid subscription request")
	ErrNotSynced            = errors.New("subscription not synchronized")
	ErrSequenceGap          = errors.New("update sequence gap")
	ErrSequenceConflict     = errors.New("update sequence already applied")
	ErrStaleUpdate          = errors.New("update belongs to a reclaimed subscription")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Default limits applied when the corresponding field is left at zero.
const (
	DefaultMaxSubscriptions = 8
	DefaultMaxPaths         = 32
)

// Subscription lifecycle phases.
const (
	SubRequested  = "requested"
	SubAuthorized = "authorized"
	SubSyncing    = "syncing"
	SubActive     = "active"
	SubCancelled  = "cancelled"
)

// Limits carries the hard capacity of one subscription guard.
type Limits struct {
	MaxSubscriptions int
	MaxPaths         int
}

// SubscribeRequest is one subscription proposal.
type SubscribeRequest struct {
	Subscriber string
	RequestID  string
	Paths      []string
	Mode       string
}

// SubscriptionInfo is a read-only view of one subscription.
type SubscriptionInfo struct {
	ID         string
	Subscriber string
	RequestID  string
	Paths      []string
	State      string
	Generation int
	LastSeq    uint64
	Synced     bool
	Pending    int
}

// Update is one streamed path update.
type Update struct {
	SubscriptionID string
	Seq            uint64
	Path           string
	Value          string
}

// PushOutcome reports how one update was handled.
type PushOutcome struct {
	Accepted bool
	LastSeq  uint64
	Pending  int
}

// SyncOutcome reports the result of a synchronization confirmation.
type SyncOutcome struct {
	Delivered int
	Dropped   int
}

// CancelOutcome reports the effect of one cancellation.
type CancelOutcome struct {
	SubscriptionID string
	Generation     int
	Reclaimed      bool
}

// SubscriptionStats reports the aggregate subscription counters.
type SubscriptionStats struct {
	Subscriptions int
	Active        int
	Syncing       int
	Cancelled     int
	Subscribers   int
	Pushed        int
	Rejected      int
}

// GnmiSubscriptionGuard keeps the authorized subtrees and streamed subscriptions.
type GnmiSubscriptionGuard struct {
	limits Limits
}

// NewGnmiSubscriptionGuard builds an empty guard with the given limits.
func NewGnmiSubscriptionGuard(limits Limits) *GnmiSubscriptionGuard {
	return &GnmiSubscriptionGuard{limits: limits}
}

// GrantSubtree authorizes one path subtree for a subscriber.
func (g *GnmiSubscriptionGuard) GrantSubtree(subscriber, subtree string) error {
	return errNotImplemented
}

// Authorized reports whether a path stays inside the granted subtrees.
func (g *GnmiSubscriptionGuard) Authorized(subscriber, path string) bool {
	return false
}

// Subscribe validates the paths and opens one subscription.
func (g *GnmiSubscriptionGuard) Subscribe(req SubscribeRequest) (SubscriptionInfo, error) {
	return SubscriptionInfo{}, errNotImplemented
}

// CompleteSync activates a subscription once its initial snapshot is done.
func (g *GnmiSubscriptionGuard) CompleteSync(id string) (SyncOutcome, error) {
	return SyncOutcome{}, errNotImplemented
}

// PushUpdate applies one streamed update of an active subscription.
func (g *GnmiSubscriptionGuard) PushUpdate(update Update) (PushOutcome, error) {
	return PushOutcome{}, errNotImplemented
}

// Cancel terminates one subscription and frees its identifier.
func (g *GnmiSubscriptionGuard) Cancel(id string, reason string) (CancelOutcome, error) {
	return CancelOutcome{}, errNotImplemented
}

// Reconnect clears the subscriptions of one subscriber after a disconnect.
func (g *GnmiSubscriptionGuard) Reconnect(subscriber string) (int, error) {
	return 0, errNotImplemented
}

// Lookup returns one subscription by identifier.
func (g *GnmiSubscriptionGuard) Lookup(id string) (SubscriptionInfo, bool) {
	return SubscriptionInfo{}, false
}

// Subscriptions lists the live subscriptions of one subscriber.
func (g *GnmiSubscriptionGuard) Subscriptions(subscriber string) []SubscriptionInfo {
	return nil
}

// Pending reports the buffered updates of one subscription.
func (g *GnmiSubscriptionGuard) Pending(id string) (int, error) {
	return 0, errNotImplemented
}

// Stats reports the aggregate subscription counters.
func (g *GnmiSubscriptionGuard) Stats() SubscriptionStats {
	return SubscriptionStats{}
}

// Snapshot serialises subtrees, subscriptions and sequence numbers.
func (g *GnmiSubscriptionGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the guard state from a snapshot payload.
func (g *GnmiSubscriptionGuard) Restore(data []byte) error {
	return errNotImplemented
}
