package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidOrder     = errors.New("invalid order")
	ErrDuplicateOrder   = errors.New("duplicate order")
	ErrOrderLimit       = errors.New("order limit exceeded")
	ErrUnknownOrder     = errors.New("unknown order")
	ErrInvalidReceipt   = errors.New("invalid receipt")
	ErrReceiptLimit     = errors.New("receipt limit exceeded")
	ErrInvalidRefund    = errors.New("invalid refund")
	ErrNotPaid          = errors.New("order not paid")
	ErrAlreadyDelivered = errors.New("order already delivered")
	ErrOrderExpired     = errors.New("order expired")
	ErrInvalidChannel   = errors.New("invalid channel")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// Order lifecycle states.
const (
	StatusCreated   = "created"
	StatusPaid      = "paid"
	StatusDelivered = "delivered"
	StatusRefunded  = "refunded"
)

// Result states returned by ApplyReceipt.
const (
	ResultPaid      = "paid"
	ResultDelivered = "delivered"
	ResultRefunded  = "refunded"
	ResultDuplicate = "duplicate"
	ResultMismatch  = "mismatch"
)

// Mismatch kinds collected for reconciliation.
const (
	MismatchAmount       = "amount"
	MismatchCurrency     = "currency"
	MismatchItem         = "item"
	MismatchPlayer       = "player"
	MismatchUnknownOrder = "unknown_order"
	MismatchLate         = "late_receipt"
)

// Late receipt policies.
const (
	LateDeliver = "deliver"
	LateRefund  = "refund"
)

// Default capacity limits used when ReconcileConfig leaves a field unset.
const (
	DefaultMaxOrders     = 1024
	DefaultMaxReceipts   = 4096
	DefaultMaxMismatches = 256
	DefaultLatePolicy    = LateDeliver
)

const snapshotVersion = 1

// ReconcileConfig carries the capacity limits and the late receipt policy.
type ReconcileConfig struct {
	MaxOrders     int
	MaxReceipts   int
	MaxMismatches int
	LatePolicy    string
}

// Order is one store order waiting for its payment receipt.
type Order struct {
	ID        string
	PlayerID  string
	ItemID    string
	Amount    int64
	Currency  string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Receipt is one payment notification delivered by a store channel.
type Receipt struct {
	ReceiptID string
	OrderID   string
	Channel   string
	PlayerID  string
	ItemID    string
	Amount    int64
	Currency  string
	PaidAt    time.Time
}

// Result reports what ApplyReceipt did with one receipt.
type Result struct {
	OrderID    string
	ReceiptID  string
	Status     string
	Delivered  bool
	MismatchID string
}

// Mismatch is one reconciliation difference.
type Mismatch struct {
	ID        string
	OrderID   string
	ReceiptID string
	Channel   string
	Kind      string
	Detail    string
}

// OrderState reports the counters of one order.
type OrderState struct {
	OrderID         string
	Status          string
	Expired         bool
	PaidAmount      int64
	DeliveredAmount int64
	RefundedAmount  int64
	Receipts        int
	Deliveries      int
}

type orderRecord struct {
	order           Order
	status          string
	expired         bool
	paidAmount      int64
	deliveredAmount int64
	refundedAmount  int64
	receipts        int
	deliveries      int
	refunds         []int64
}

// StoreOrderReconciler owns orders, receipts, deliveries, refunds and mismatches.
type StoreOrderReconciler struct {
	mu           sync.Mutex
	config       ReconcileConfig
	orders       map[string]*orderRecord
	receipts     map[string]Receipt
	mismatches   []Mismatch
	nextMismatch uint64
}

// NewStoreOrderReconciler builds an empty reconciler with the given limits.
func NewStoreOrderReconciler(config ReconcileConfig) *StoreOrderReconciler {
	return &StoreOrderReconciler{
		config:   normalizeConfig(config),
		orders:   make(map[string]*orderRecord),
		receipts: make(map[string]Receipt),
	}
}

func normalizeConfig(config ReconcileConfig) ReconcileConfig {
	if config.MaxOrders <= 0 {
		config.MaxOrders = DefaultMaxOrders
	}
	if config.MaxReceipts <= 0 {
		config.MaxReceipts = DefaultMaxReceipts
	}
	if config.MaxMismatches <= 0 {
		config.MaxMismatches = DefaultMaxMismatches
	}
	switch config.LatePolicy {
	case LateRefund:
	case LateDeliver, "":
		config.LatePolicy = DefaultLatePolicy
	default:
		config.LatePolicy = DefaultLatePolicy
	}
	return config
}

func nonBlank(value string) bool {
	return strings.TrimSpace(value) != ""
}

func validOrder(order Order) bool {
	return nonBlank(order.ID) &&
		nonBlank(order.PlayerID) &&
		nonBlank(order.ItemID) &&
		nonBlank(order.Currency) &&
		order.Amount > 0 &&
		!order.CreatedAt.IsZero() &&
		order.ExpiresAt.After(order.CreatedAt)
}

func validReceipt(receipt Receipt) bool {
	return nonBlank(receipt.ReceiptID) &&
		nonBlank(receipt.OrderID) &&
		nonBlank(receipt.Channel) &&
		nonBlank(receipt.Currency) &&
		receipt.Amount > 0 &&
		!receipt.PaidAt.IsZero()
}

// CreateOrder validates and stores one order.
func (r *StoreOrderReconciler) CreateOrder(order Order) error {
	if !validOrder(order) {
		return ErrInvalidOrder
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.orders[order.ID]; exists {
		return ErrDuplicateOrder
	}
	if len(r.orders) >= r.config.MaxOrders {
		return ErrOrderLimit
	}

	r.orders[order.ID] = &orderRecord{order: order, status: StatusCreated}
	return nil
}

// ApplyReceipt deduplicates and applies one payment receipt.
func (r *StoreOrderReconciler) ApplyReceipt(receipt Receipt) (Result, error) {
	if !validReceipt(receipt) {
		return Result{}, ErrInvalidReceipt
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if stored, exists := r.receipts[receipt.ReceiptID]; exists {
		return Result{
			OrderID:   stored.OrderID,
			ReceiptID: stored.ReceiptID,
			Status:    ResultDuplicate,
		}, nil
	}

	record, exists := r.orders[receipt.OrderID]
	if !exists {
		r.recordMismatches(receipt, []mismatchSpec{{
			kind:   MismatchUnknownOrder,
			detail: fmt.Sprintf("receipt references unknown order %q", receipt.OrderID),
		}})
		return Result{}, ErrUnknownOrder
	}
	if len(r.receipts) >= r.config.MaxReceipts {
		return Result{}, ErrReceiptLimit
	}

	fieldMismatches := receiptMismatches(receipt, record.order)
	if len(fieldMismatches) > 0 {
		r.receipts[receipt.ReceiptID] = receipt
		mismatchID := r.recordMismatches(receipt, fieldMismatches)
		return Result{
			OrderID:    receipt.OrderID,
			ReceiptID:  receipt.ReceiptID,
			Status:     ResultMismatch,
			MismatchID: mismatchID,
		}, nil
	}

	// A second transaction for an order that already took payment is money
	// waiting for manual reconciliation, not another payment application.
	if record.status != StatusCreated {
		r.receipts[receipt.ReceiptID] = receipt
		mismatchID := r.recordMismatches(receipt, []mismatchSpec{{
			kind:   MismatchAmount,
			detail: "receipt received for an order that already has a payment",
		}})
		return Result{
			OrderID:    receipt.OrderID,
			ReceiptID:  receipt.ReceiptID,
			Status:     ResultMismatch,
			MismatchID: mismatchID,
		}, nil
	}

	r.receipts[receipt.ReceiptID] = receipt
	record.receipts = 1
	record.paidAmount = receipt.Amount

	if receipt.PaidAt.After(record.order.ExpiresAt) {
		record.expired = true
		lateMismatchID := r.recordMismatches(receipt, []mismatchSpec{{
			kind:   MismatchLate,
			detail: fmt.Sprintf("receipt paid at %s after order expiry %s", receipt.PaidAt.Format(time.RFC3339Nano), record.order.ExpiresAt.Format(time.RFC3339Nano)),
		}})
		if r.config.LatePolicy == LateRefund {
			record.status = StatusRefunded
			record.refundedAmount = receipt.Amount
			record.refunds = append(record.refunds, receipt.Amount)
			return Result{
				OrderID:    receipt.OrderID,
				ReceiptID:  receipt.ReceiptID,
				Status:     ResultRefunded,
				MismatchID: lateMismatchID,
			}, nil
		}

		record.status = StatusDelivered
		record.deliveredAmount = receipt.Amount
		record.deliveries = 1
		return Result{
			OrderID:    receipt.OrderID,
			ReceiptID:  receipt.ReceiptID,
			Status:     ResultDelivered,
			Delivered:  true,
			MismatchID: lateMismatchID,
		}, nil
	}

	record.status = StatusPaid
	return Result{
		OrderID:   receipt.OrderID,
		ReceiptID: receipt.ReceiptID,
		Status:    ResultPaid,
	}, nil
}

type mismatchSpec struct {
	kind   string
	detail string
}

func receiptMismatches(receipt Receipt, order Order) []mismatchSpec {
	mismatches := make([]mismatchSpec, 0, 4)
	if receipt.Amount != order.Amount {
		mismatches = append(mismatches, mismatchSpec{
			kind:   MismatchAmount,
			detail: fmt.Sprintf("receipt amount %d does not match order amount %d", receipt.Amount, order.Amount),
		})
	}
	if receipt.Currency != order.Currency {
		mismatches = append(mismatches, mismatchSpec{
			kind:   MismatchCurrency,
			detail: fmt.Sprintf("receipt currency %q does not match order currency %q", receipt.Currency, order.Currency),
		})
	}
	if receipt.ItemID != order.ItemID {
		mismatches = append(mismatches, mismatchSpec{
			kind:   MismatchItem,
			detail: fmt.Sprintf("receipt item %q does not match order item %q", receipt.ItemID, order.ItemID),
		})
	}
	if receipt.PlayerID != order.PlayerID {
		mismatches = append(mismatches, mismatchSpec{
			kind:   MismatchPlayer,
			detail: fmt.Sprintf("receipt player %q does not match order player %q", receipt.PlayerID, order.PlayerID),
		})
	}
	return mismatches
}

func (r *StoreOrderReconciler) recordMismatches(receipt Receipt, specs []mismatchSpec) string {
	inserted := make([]string, 0, len(specs))
	for _, spec := range specs {
		r.nextMismatch++
		mismatch := Mismatch{
			ID:        fmt.Sprintf("mismatch-%d", r.nextMismatch),
			OrderID:   receipt.OrderID,
			ReceiptID: receipt.ReceiptID,
			Channel:   receipt.Channel,
			Kind:      spec.kind,
			Detail:    spec.detail,
		}
		inserted = append(inserted, mismatch.ID)
		r.mismatches = append(r.mismatches, mismatch)
	}
	for len(r.mismatches) > r.config.MaxMismatches {
		r.mismatches = r.mismatches[1:]
	}
	surviving := make(map[string]struct{}, len(r.mismatches))
	for _, mismatch := range r.mismatches {
		surviving[mismatch.ID] = struct{}{}
	}
	for _, id := range inserted {
		if _, exists := surviving[id]; exists {
			return id
		}
	}
	return ""
}

// Deliver hands the paid order content to the player exactly once.
func (r *StoreOrderReconciler) Deliver(orderID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	record, exists := r.orders[orderID]
	if !exists {
		return ErrUnknownOrder
	}
	if record.deliveries > 0 || record.status == StatusDelivered {
		return ErrAlreadyDelivered
	}
	if record.status == StatusRefunded {
		return ErrNotPaid
	}
	if record.expired {
		return ErrOrderExpired
	}
	if record.status != StatusPaid {
		return ErrNotPaid
	}

	record.status = StatusDelivered
	record.deliveredAmount = record.paidAmount
	record.deliveries = 1
	return nil
}

// Refund returns part of the delivered amount of one order.
func (r *StoreOrderReconciler) Refund(orderID string, amount int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	record, exists := r.orders[orderID]
	if !exists {
		return ErrUnknownOrder
	}
	if amount <= 0 {
		return ErrInvalidRefund
	}
	if record.deliveries == 0 || record.deliveredAmount <= 0 {
		return ErrNotPaid
	}

	for _, previous := range record.refunds {
		if previous == amount {
			return nil
		}
	}

	remaining := record.deliveredAmount - record.refundedAmount
	if remaining < 0 || amount > remaining {
		return ErrInvalidRefund
	}

	record.refunds = append(record.refunds, amount)
	record.refundedAmount += amount
	record.status = StatusRefunded
	return nil
}

// Reconcile returns the collected differences of one channel.
func (r *StoreOrderReconciler) Reconcile(platform string) ([]Mismatch, error) {
	channel := strings.TrimSpace(platform)
	if channel == "" {
		return nil, ErrInvalidChannel
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	result := make([]Mismatch, 0)
	for _, mismatch := range r.mismatches {
		if mismatch.Channel == channel {
			result = append(result, mismatch)
		}
	}
	return result, nil
}

// State reports the counters of one order.
func (r *StoreOrderReconciler) State(orderID string) (OrderState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	record, exists := r.orders[orderID]
	if !exists {
		return OrderState{}, ErrUnknownOrder
	}
	return OrderState{
		OrderID:         record.order.ID,
		Status:          record.status,
		Expired:         record.expired,
		PaidAmount:      record.paidAmount,
		DeliveredAmount: record.deliveredAmount,
		RefundedAmount:  record.refundedAmount,
		Receipts:        record.receipts,
		Deliveries:      record.deliveries,
	}, nil
}

// Orders returns every known order identifier ordered ascending.
func (r *StoreOrderReconciler) Orders() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	orders := make([]string, 0, len(r.orders))
	for orderID := range r.orders {
		orders = append(orders, orderID)
	}
	sort.Strings(orders)
	return orders
}

// Receipt returns one stored receipt by channel transaction identifier.
func (r *StoreOrderReconciler) Receipt(receiptID string) (Receipt, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	receipt, exists := r.receipts[receiptID]
	return receipt, exists
}

type snapshotOrder struct {
	Order           Order   `json:"order"`
	Status          string  `json:"status"`
	Expired         bool    `json:"expired"`
	PaidAmount      int64   `json:"paid_amount"`
	DeliveredAmount int64   `json:"delivered_amount"`
	RefundedAmount  int64   `json:"refunded_amount"`
	Receipts        int     `json:"receipts"`
	Deliveries      int     `json:"deliveries"`
	Refunds         []int64 `json:"refunds"`
}

type snapshotData struct {
	Version        int             `json:"version"`
	Orders         []snapshotOrder `json:"orders"`
	Receipts       []Receipt       `json:"receipts"`
	Mismatches     []Mismatch      `json:"mismatches"`
	NextMismatchID uint64          `json:"next_mismatch_id"`
}

type snapshotEnvelope struct {
	Checksum string          `json:"checksum"`
	Data     json.RawMessage `json:"data"`
}

// Snapshot serializes the complete reconciliation state.
func (r *StoreOrderReconciler) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	orderIDs := make([]string, 0, len(r.orders))
	for orderID := range r.orders {
		orderIDs = append(orderIDs, orderID)
	}
	sort.Strings(orderIDs)

	data := snapshotData{
		Version:        snapshotVersion,
		Orders:         make([]snapshotOrder, 0, len(orderIDs)),
		Receipts:       make([]Receipt, 0, len(r.receipts)),
		Mismatches:     append([]Mismatch(nil), r.mismatches...),
		NextMismatchID: r.nextMismatch,
	}
	for _, orderID := range orderIDs {
		record := r.orders[orderID]
		data.Orders = append(data.Orders, snapshotOrder{
			Order:           record.order,
			Status:          record.status,
			Expired:         record.expired,
			PaidAmount:      record.paidAmount,
			DeliveredAmount: record.deliveredAmount,
			RefundedAmount:  record.refundedAmount,
			Receipts:        record.receipts,
			Deliveries:      record.deliveries,
			Refunds:         append([]int64(nil), record.refunds...),
		})
	}

	receiptIDs := make([]string, 0, len(r.receipts))
	for receiptID := range r.receipts {
		receiptIDs = append(receiptIDs, receiptID)
	}
	sort.Strings(receiptIDs)
	for _, receiptID := range receiptIDs {
		data.Receipts = append(data.Receipts, r.receipts[receiptID])
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return json.Marshal(snapshotEnvelope{
		Checksum: hex.EncodeToString(sum[:]),
		Data:     payload,
	})
}

// Restore replaces the complete reconciliation state from a snapshot payload.
func (r *StoreOrderReconciler) Restore(payload []byte) error {
	if len(payload) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Data)
	if !strings.EqualFold(envelope.Checksum, hex.EncodeToString(sum[:])) {
		return ErrBadSnapshot
	}

	var data snapshotData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return ErrBadSnapshot
	}
	if data.Version != snapshotVersion ||
		len(data.Orders) > r.config.MaxOrders ||
		len(data.Receipts) > r.config.MaxReceipts ||
		len(data.Mismatches) > r.config.MaxMismatches {
		return ErrBadSnapshot
	}

	orders := make(map[string]*orderRecord, len(data.Orders))
	for _, saved := range data.Orders {
		if !validOrder(saved.Order) || !validOrderState(saved) {
			return ErrBadSnapshot
		}
		if _, exists := orders[saved.Order.ID]; exists {
			return ErrBadSnapshot
		}
		orders[saved.Order.ID] = &orderRecord{
			order:           saved.Order,
			status:          saved.Status,
			expired:         saved.Expired,
			paidAmount:      saved.PaidAmount,
			deliveredAmount: saved.DeliveredAmount,
			refundedAmount:  saved.RefundedAmount,
			receipts:        saved.Receipts,
			deliveries:      saved.Deliveries,
			refunds:         append([]int64(nil), saved.Refunds...),
		}
	}

	receipts := make(map[string]Receipt, len(data.Receipts))
	for _, receipt := range data.Receipts {
		if !validReceipt(receipt) {
			return ErrBadSnapshot
		}
		if _, exists := receipts[receipt.ReceiptID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := orders[receipt.OrderID]; !exists {
			return ErrBadSnapshot
		}
		receipts[receipt.ReceiptID] = receipt
	}

	mismatchIDs := make(map[string]struct{}, len(data.Mismatches))
	nextMismatch := data.NextMismatchID
	for _, mismatch := range data.Mismatches {
		if !nonBlank(mismatch.ID) ||
			!nonBlank(mismatch.OrderID) ||
			!nonBlank(mismatch.ReceiptID) ||
			!nonBlank(mismatch.Channel) ||
			!nonBlank(mismatch.Kind) {
			return ErrBadSnapshot
		}
		if _, exists := mismatchIDs[mismatch.ID]; exists {
			return ErrBadSnapshot
		}
		mismatchIDs[mismatch.ID] = struct{}{}
		if sequence, ok := mismatchSequence(mismatch.ID); ok && sequence >= nextMismatch {
			nextMismatch = sequence + 1
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.orders = orders
	r.receipts = receipts
	r.mismatches = append([]Mismatch(nil), data.Mismatches...)
	r.nextMismatch = nextMismatch
	return nil
}

func validOrderState(saved snapshotOrder) bool {
	if saved.PaidAmount < 0 || saved.DeliveredAmount < 0 || saved.RefundedAmount < 0 ||
		saved.Receipts < 0 || saved.Deliveries < 0 || saved.Deliveries > 1 {
		return false
	}
	if saved.DeliveredAmount > saved.PaidAmount || saved.RefundedAmount > saved.PaidAmount {
		return false
	}

	refundTotal := int64(0)
	seenRefunds := make(map[int64]struct{}, len(saved.Refunds))
	for _, refund := range saved.Refunds {
		if refund <= 0 || refundTotal > saved.RefundedAmount || refund > saved.RefundedAmount-refundTotal {
			return false
		}
		if _, exists := seenRefunds[refund]; exists {
			return false
		}
		seenRefunds[refund] = struct{}{}
		refundTotal += refund
	}
	if refundTotal != saved.RefundedAmount {
		return false
	}

	switch saved.Status {
	case StatusCreated:
		return saved.PaidAmount == 0 && saved.DeliveredAmount == 0 && saved.RefundedAmount == 0 &&
			saved.Receipts == 0 && saved.Deliveries == 0
	case StatusPaid:
		return saved.PaidAmount > 0 && saved.DeliveredAmount == 0 && saved.RefundedAmount == 0 &&
			saved.Receipts == 1 && saved.Deliveries == 0
	case StatusDelivered:
		return saved.PaidAmount > 0 && saved.DeliveredAmount == saved.PaidAmount &&
			saved.RefundedAmount == 0 && saved.Receipts == 1 && saved.Deliveries == 1
	case StatusRefunded:
		if saved.PaidAmount <= 0 || saved.Receipts != 1 || saved.RefundedAmount <= 0 {
			return false
		}
		if saved.Deliveries == 0 {
			return saved.DeliveredAmount == 0 && saved.RefundedAmount == saved.PaidAmount
		}
		return saved.DeliveredAmount == saved.PaidAmount && saved.Deliveries == 1
	default:
		return false
	}
}

func mismatchSequence(id string) (uint64, bool) {
	const prefix = "mismatch-"
	if !strings.HasPrefix(id, prefix) {
		return 0, false
	}
	sequence, err := strconv.ParseUint(strings.TrimPrefix(id, prefix), 10, 64)
	if err != nil {
		return 0, false
	}
	return sequence, true
}
