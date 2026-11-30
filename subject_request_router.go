package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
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

	mu       sync.RWMutex
	requests map[string]*SubjectRequest
	nextSeq  uint64
}

// NewSubjectRequestRouter builds an empty router with the given bounds.
func NewSubjectRequestRouter(cfg RouterConfig) *SubjectRequestRouter {
	if cfg.SLADays <= 0 {
		cfg.SLADays = DefaultSLADays
	}
	return &SubjectRequestRouter{
		cfg:      cfg,
		requests: make(map[string]*SubjectRequest),
	}
}

// Submit registers a request or merges it into an open request of the same
// subject and type.
func (r *SubjectRequestRouter) Submit(req SubjectRequest) (SubmitResult, error) {
	subject := strings.TrimSpace(req.SubjectID)
	if subject == "" || req.ReceivedAt.IsZero() || !validRequestType(req.Type) {
		return SubmitResult{}, ErrInvalidRequest
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, existing := range r.requests {
		if existing.SubjectID == subject && existing.Type == req.Type && requestOpenForMerge(existing.Status) {
			existing.LinkedCount++
			return SubmitResult{RequestID: existing.ID, Merged: true}, nil
		}
	}

	if r.cfg.MaxRequests > 0 && len(r.requests) >= r.cfg.MaxRequests {
		return SubmitResult{}, ErrRequestLimit
	}

	id := r.newRequestIDLocked()
	now := req.ReceivedAt
	r.requests[id] = &SubjectRequest{
		ID:         id,
		SubjectID:  subject,
		Type:       req.Type,
		ReceivedAt: now,
		DueAt:      now.Add(time.Duration(r.cfg.SLADays) * 24 * time.Hour),
		Status:     StatusReceived,
	}
	return SubmitResult{RequestID: id}, nil
}

// VerifyIdentity records the identity check of one request.
func (r *SubjectRequestRouter) VerifyIdentity(requestID string, passed bool, method string) error {
	method = strings.TrimSpace(method)
	r.mu.Lock()
	defer r.mu.Unlock()

	req, ok := r.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if method == "" {
		return ErrInvalidVerification
	}
	if req.Status == StatusRejected || req.Status == StatusPartial || req.Status == StatusCompleted {
		return ErrRequestState
	}

	if passed {
		if req.Status != StatusReceived {
			return ErrRequestState
		}
		req.IdentityMethod = method
		req.IdentityVerified = true
		return nil
	}

	req.IdentityMethod = method
	req.IdentityVerified = false
	req.Queue = ""
	req.Status = StatusRejected
	return nil
}

// AssignQueue routes a verified request to the queue of its type.
func (r *SubjectRequestRouter) AssignQueue(requestID string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	req, ok := r.requests[requestID]
	if !ok {
		return "", ErrRequestNotFound
	}
	if req.Status == StatusRejected || req.Status == StatusPartial || req.Status == StatusCompleted {
		return "", ErrRequestState
	}
	if !req.IdentityVerified {
		return "", ErrIdentityRequired
	}
	if req.Status == StatusInProgress && req.Queue != "" {
		return req.Queue, nil
	}
	if req.Status != StatusReceived {
		return "", ErrRequestState
	}

	queue := queueForType(req.Type)
	req.Queue = queue
	req.Status = StatusInProgress
	return queue, nil
}

// RequestExtension moves the due date of a request within the configured
// extension limit, with a reason.
func (r *SubjectRequestRouter) RequestExtension(requestID string, until time.Time, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	req, ok := r.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if req.Status == StatusRejected || req.Status == StatusPartial || req.Status == StatusCompleted {
		return ErrRequestState
	}
	if strings.TrimSpace(reason) == "" {
		return ErrExtensionReason
	}
	if !until.After(req.DueAt) {
		return ErrInvalidExtension
	}
	if req.Extensions >= r.extensionLimit() {
		return ErrExtensionLimit
	}

	req.DueAt = until
	req.Extensions++
	return nil
}

// RecordFulfillment appends one item of the request fulfillment.
func (r *SubjectRequestRouter) RecordFulfillment(requestID string, item FulfillmentItem) error {
	item.Name = strings.TrimSpace(item.Name)
	item.Reason = strings.TrimSpace(item.Reason)

	r.mu.Lock()
	defer r.mu.Unlock()

	req, ok := r.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if req.Status == StatusRejected || req.Status == StatusPartial || req.Status == StatusCompleted {
		return ErrRequestState
	}
	if !req.IdentityVerified {
		return ErrIdentityRequired
	}
	if req.Queue == "" || req.Status != StatusInProgress {
		return ErrRequestState
	}
	if item.Name == "" || (!item.Delivered && item.Reason == "") || (item.ThirdParty && item.Delivered) {
		return ErrInvalidItem
	}
	if r.cfg.MaxItemsPerRequest > 0 && len(req.Items) >= r.cfg.MaxItemsPerRequest {
		return ErrItemLimit
	}

	req.Items = append(req.Items, item)
	return nil
}

// CloseRequest finalises a request after the delivered items are known.
func (r *SubjectRequestRouter) CloseRequest(requestID string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	req, ok := r.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if req.Status == StatusRejected || req.Status == StatusPartial || req.Status == StatusCompleted {
		return ErrRequestState
	}

	delivered := 0
	for _, item := range req.Items {
		if item.Delivered {
			delivered++
		}
	}
	if delivered == 0 {
		return ErrNothingFulfilled
	}

	req.ClosedAt = at
	if delivered == len(req.Items) {
		req.Status = StatusCompleted
	} else {
		req.Status = StatusPartial
	}
	return nil
}

// Status returns the current view of one request.
func (r *SubjectRequestRouter) Status(requestID string) (SubjectRequest, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	req, ok := r.requests[requestID]
	if !ok {
		return SubjectRequest{}, false
	}
	return cloneRequest(req), true
}

// OverdueRequests lists the open requests past their due date.
func (r *SubjectRequestRouter) OverdueRequests(now time.Time) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	type overdueRequest struct {
		id    string
		dueAt time.Time
	}
	overdue := make([]overdueRequest, 0)
	for id, req := range r.requests {
		if req.Status == StatusReceived || req.Status == StatusInProgress {
			if now.After(req.DueAt) {
				overdue = append(overdue, overdueRequest{id: id, dueAt: req.DueAt})
			}
		}
	}
	sort.Slice(overdue, func(i, j int) bool {
		if overdue[i].dueAt.Equal(overdue[j].dueAt) {
			return overdue[i].id < overdue[j].id
		}
		return overdue[i].dueAt.Before(overdue[j].dueAt)
	})

	ids := make([]string, len(overdue))
	for i, req := range overdue {
		ids[i] = req.id
	}
	return ids, nil
}

// Snapshot serialises requests, identity state and fulfillment items.
func (r *SubjectRequestRouter) Snapshot() ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	ids := make([]string, 0, len(r.requests))
	for id := range r.requests {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	state := routerSnapshot{
		Version:      snapshotVersion,
		NextSequence: r.nextSeq,
		Requests:     make([]SubjectRequest, 0, len(ids)),
	}
	for _, id := range ids {
		state.Requests = append(state.Requests, cloneRequest(r.requests[id]))
	}

	data, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	if r.cfg.MaxSnapshotBytes > 0 && len(data) > r.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the register from a snapshot payload.
func (r *SubjectRequestRouter) Restore(data []byte) error {
	if r.cfg.MaxSnapshotBytes > 0 && len(data) > r.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}

	var state routerSnapshot
	if err := json.Unmarshal(data, &state); err != nil {
		return ErrBadSnapshot
	}
	if state.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if r.cfg.MaxRequests > 0 && len(state.Requests) > r.cfg.MaxRequests {
		return ErrRequestLimit
	}

	requests := make(map[string]*SubjectRequest, len(state.Requests))
	for i := range state.Requests {
		req := state.Requests[i]
		if err := r.validateRestoredRequest(&req, requests); err != nil {
			return err
		}
		requests[req.ID] = &req
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = requests
	r.nextSeq = state.NextSequence
	return nil
}

const snapshotVersion = 1

type routerSnapshot struct {
	Version      int              `json:"version"`
	NextSequence uint64           `json:"next_sequence"`
	Requests     []SubjectRequest `json:"requests"`
}

func validRequestType(requestType string) bool {
	switch requestType {
	case RequestAccess, RequestCorrection, RequestErasure, RequestPortability:
		return true
	default:
		return false
	}
}

func queueForType(requestType string) string {
	switch requestType {
	case RequestAccess:
		return QueueAccess
	case RequestCorrection:
		return QueueCorrection
	case RequestErasure:
		return QueueErasure
	case RequestPortability:
		return QueuePortability
	default:
		return ""
	}
}

func requestOpenForMerge(status string) bool {
	return status == StatusReceived || status == StatusInProgress
}

func (r *SubjectRequestRouter) extensionLimit() int {
	if r.cfg.MaxExtensions <= 0 {
		return 1
	}
	return r.cfg.MaxExtensions
}

func (r *SubjectRequestRouter) newRequestIDLocked() string {
	for {
		r.nextSeq++
		id := fmt.Sprintf("SR-%06d", r.nextSeq)
		if _, exists := r.requests[id]; !exists {
			return id
		}
	}
}

func cloneRequest(req *SubjectRequest) SubjectRequest {
	view := *req
	view.Items = append([]FulfillmentItem(nil), req.Items...)
	return view
}

func (r *SubjectRequestRouter) validateRestoredRequest(req *SubjectRequest, seen map[string]*SubjectRequest) error {
	if req.ID == "" || strings.TrimSpace(req.SubjectID) == "" || req.ReceivedAt.IsZero() || req.DueAt.IsZero() || !validRequestType(req.Type) {
		return ErrBadSnapshot
	}
	if _, exists := seen[req.ID]; exists {
		return ErrBadSnapshot
	}
	if req.SubjectID != strings.TrimSpace(req.SubjectID) || req.LinkedCount < 0 || req.Extensions < 0 {
		return ErrBadSnapshot
	}
	if req.Extensions > r.extensionLimit() {
		return ErrExtensionLimit
	}
	if r.cfg.MaxItemsPerRequest > 0 && len(req.Items) > r.cfg.MaxItemsPerRequest {
		return ErrItemLimit
	}
	if req.IdentityVerified && req.IdentityMethod == "" {
		return ErrBadSnapshot
	}
	if req.Queue != "" && !validQueue(req.Queue) {
		return ErrBadSnapshot
	}
	switch req.Status {
	case StatusReceived:
		if !req.ClosedAt.IsZero() || req.Queue != "" || len(req.Items) != 0 || (!req.IdentityVerified && req.IdentityMethod != "") {
			return ErrBadSnapshot
		}
	case StatusRejected:
		if req.IdentityVerified || req.Queue != "" || !req.ClosedAt.IsZero() || req.IdentityMethod == "" {
			return ErrBadSnapshot
		}
	case StatusInProgress:
		if !req.IdentityVerified || req.Queue != queueForType(req.Type) || !req.ClosedAt.IsZero() {
			return ErrBadSnapshot
		}
	case StatusPartial:
		if !req.IdentityVerified || req.Queue != queueForType(req.Type) || len(req.Items) == 0 {
			return ErrBadSnapshot
		}
		delivered, undelivered := itemCounts(req.Items)
		if delivered == 0 || undelivered == 0 {
			return ErrBadSnapshot
		}
	case StatusCompleted:
		if !req.IdentityVerified || req.Queue != queueForType(req.Type) || len(req.Items) == 0 {
			return ErrBadSnapshot
		}
		delivered, undelivered := itemCounts(req.Items)
		if delivered == 0 || undelivered != 0 {
			return ErrBadSnapshot
		}
	default:
		return ErrBadSnapshot
	}

	for _, item := range req.Items {
		if strings.TrimSpace(item.Name) == "" || (!item.Delivered && strings.TrimSpace(item.Reason) == "") || (item.ThirdParty && item.Delivered) {
			return ErrBadSnapshot
		}
	}
	return nil
}

func itemCounts(items []FulfillmentItem) (int, int) {
	delivered := 0
	undelivered := 0
	for _, item := range items {
		if item.Delivered {
			delivered++
		} else {
			undelivered++
		}
	}
	return delivered, undelivered
}

func validQueue(queue string) bool {
	switch queue {
	case QueueAccess, QueueCorrection, QueueErasure, QueuePortability:
		return true
	default:
		return false
	}
}
