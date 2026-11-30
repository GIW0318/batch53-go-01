package task

import (
	"errors"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidRequest      = errors.New("invalid subject request")
	ErrRequestLimit        = errors.New("request limit reached")
	ErrRequestNotFound     = errors.New("subject request not found")
	ErrInvalidVerification = errors.New("invalid identity verification")
	ErrRequestState        = errors.New("request state does not allow this action")
	ErrIdentityRequired    = errors.New("identity verification required")
	ErrInvalidExtension    = errors.New("invalid extension window")
	ErrExtensionLimit      = errors.New("extension limit reached")
	ErrExtensionReason     = errors.New("extension reason required")
	ErrInvalidItem         = errors.New("invalid fulfillment item")
	ErrItemLimit           = errors.New("fulfillment item limit reached")
	ErrNothingFulfilled    = errors.New("no fulfilled item to close")
	ErrSnapshotTooLarge    = errors.New("snapshot exceeds size limit")
	ErrBadSnapshot         = errors.New("malformed snapshot payload")
)

const (
	RequestAccess      = "access"
	RequestCorrection  = "correction"
	RequestErasure     = "erasure"
	RequestPortability = "portability"
)

const (
	StatusReceived   = "received"
	StatusRejected   = "rejected"
	StatusInProgress = "in_progress"
	StatusPartial    = "partially_fulfilled"
	StatusCompleted  = "completed"
)

const (
	QueueAccess      = "access-queue"
	QueueCorrection  = "correction-queue"
	QueueErasure     = "erasure-queue"
	QueuePortability = "portability-queue"
)

// DefaultSLADays is used when RouterConfig leaves the SLA unset.
const DefaultSLADays = 30

// RouterConfig bounds the request register. A zero value disables the
// corresponding limit, except SLADays where zero selects DefaultSLADays and
// MaxExtensions where zero allows one extension.
type RouterConfig struct {
	MaxRequests        int
	MaxItemsPerRequest int
	MaxExtensions      int
	SLADays            int
	MaxSnapshotBytes   int
}

// FulfillmentItem is one deliverable of a subject request.
type FulfillmentItem struct {
	Name       string
	Delivered  bool
	ThirdParty bool
	Reason     string
}

// SubjectRequest is one tracked data subject request.
type SubjectRequest struct {
	ID               string
	SubjectID        string
	Type             string
	ReceivedAt       time.Time
	DueAt            time.Time
	ClosedAt         time.Time
	IdentityVerified bool
	IdentityMethod   string
	Queue            string
	Status           string
	Extensions       int
	LinkedCount      int
	Items            []FulfillmentItem
}

// SubmitResult reports whether a submission created a new request or was
// folded into an open request of the same subject and type.
type SubmitResult struct {
	RequestID string
	Merged    bool
}

// SubjectRequestRouter accepts subject requests, verifies identities and
// routes work to the per-type queues.
type SubjectRequestRouter struct {
	cfg RouterConfig
}

// NewSubjectRequestRouter builds an empty router with the given bounds.
func NewSubjectRequestRouter(cfg RouterConfig) *SubjectRequestRouter {
	return &SubjectRequestRouter{cfg: cfg}
}

// Submit registers a request or merges it into an open request of the same
// subject and type.
func (r *SubjectRequestRouter) Submit(req SubjectRequest) (SubmitResult, error) {
	return SubmitResult{}, errNotImplemented
}

// VerifyIdentity records the identity check of one request.
func (r *SubjectRequestRouter) VerifyIdentity(requestID string, passed bool, method string) error {
	return errNotImplemented
}

// AssignQueue routes a verified request to the queue of its type.
func (r *SubjectRequestRouter) AssignQueue(requestID string) (string, error) {
	return "", errNotImplemented
}

// RequestExtension moves the due date of a request once, with a reason.
func (r *SubjectRequestRouter) RequestExtension(requestID string, until time.Time, reason string) error {
	return errNotImplemented
}

// RecordFulfillment appends one item of the request fulfillment.
func (r *SubjectRequestRouter) RecordFulfillment(requestID string, item FulfillmentItem) error {
	return errNotImplemented
}

// CloseRequest finalises a request after the delivered items are known.
func (r *SubjectRequestRouter) CloseRequest(requestID string, at time.Time) error {
	return errNotImplemented
}

// Status returns the current view of one request.
func (r *SubjectRequestRouter) Status(requestID string) (SubjectRequest, bool) {
	return SubjectRequest{}, false
}

// OverdueRequests lists the open requests past their due date.
func (r *SubjectRequestRouter) OverdueRequests(now time.Time) ([]string, error) {
	return nil, errNotImplemented
}

// Snapshot serialises requests, identity state and fulfillment items.
func (r *SubjectRequestRouter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the register from a snapshot payload.
func (r *SubjectRequestRouter) Restore(data []byte) error {
	return errNotImplemented
}
