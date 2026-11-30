package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-game-other2-02"
)

var orderBase = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

func orderFixture(id string, amount int64) impl.Order {
	return impl.Order{
		ID:        id,
		PlayerID:  "p1",
		ItemID:    "sword",
		Amount:    amount,
		Currency:  "USD",
		CreatedAt: orderBase,
		ExpiresAt: orderBase.Add(30 * time.Minute),
	}
}

func receiptFixture(receiptID, orderID string, amount int64) impl.Receipt {
	return impl.Receipt{
		ReceiptID: receiptID,
		OrderID:   orderID,
		Channel:   "steam",
		PlayerID:  "p1",
		ItemID:    "sword",
		Amount:    amount,
		Currency:  "USD",
		PaidAt:    orderBase.Add(5 * time.Minute),
	}
}

func orderCreate(t *testing.T, r *impl.StoreOrderReconciler, order impl.Order) {
	t.Helper()
	if err := r.CreateOrder(order); err != nil {
		t.Fatalf("CreateOrder(%q) failed: %v", order.ID, err)
	}
}

func TestCreateOrderValidatesInput(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	cases := []impl.Order{
		{ID: " ", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "USD", CreatedAt: orderBase, ExpiresAt: orderBase.Add(time.Minute)},
		{ID: "o1", PlayerID: " ", ItemID: "sword", Amount: 100, Currency: "USD", CreatedAt: orderBase, ExpiresAt: orderBase.Add(time.Minute)},
		{ID: "o1", PlayerID: "p1", ItemID: " ", Amount: 100, Currency: "USD", CreatedAt: orderBase, ExpiresAt: orderBase.Add(time.Minute)},
		{ID: "o1", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "  ", CreatedAt: orderBase, ExpiresAt: orderBase.Add(time.Minute)},
		{ID: "o1", PlayerID: "p1", ItemID: "sword", Amount: 0, Currency: "USD", CreatedAt: orderBase, ExpiresAt: orderBase.Add(time.Minute)},
		{ID: "o1", PlayerID: "p1", ItemID: "sword", Amount: -3, Currency: "USD", CreatedAt: orderBase, ExpiresAt: orderBase.Add(time.Minute)},
		{ID: "o1", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "USD", ExpiresAt: orderBase.Add(time.Minute)},
		{ID: "o1", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "USD", CreatedAt: orderBase, ExpiresAt: orderBase},
	}
	for i, order := range cases {
		if err := r.CreateOrder(order); !errors.Is(err, impl.ErrInvalidOrder) {
			t.Fatalf("case %d error = %v, want ErrInvalidOrder", i, err)
		}
	}
	orderCreate(t, r, orderFixture("o1", 100))
	if err := r.CreateOrder(orderFixture("o1", 100)); !errors.Is(err, impl.ErrDuplicateOrder) {
		t.Fatalf("duplicate order error = %v, want ErrDuplicateOrder", err)
	}
}

func TestCreateOrderEnforcesLimit(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{MaxOrders: 2})
	orderCreate(t, r, orderFixture("o1", 100))
	orderCreate(t, r, orderFixture("o2", 100))
	if err := r.CreateOrder(orderFixture("o3", 100)); !errors.Is(err, impl.ErrOrderLimit) {
		t.Fatalf("order limit error = %v, want ErrOrderLimit", err)
	}
	if orders := r.Orders(); len(orders) != 2 {
		t.Fatalf("orders after rejection = %v, want two entries", orders)
	}
}

func TestApplyReceiptRejectsUnknownOrder(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	if _, err := r.ApplyReceipt(receiptFixture("tx-1", "ghost", 100)); !errors.Is(err, impl.ErrUnknownOrder) {
		t.Fatalf("unknown order receipt error = %v, want ErrUnknownOrder", err)
	}
	if _, found := r.Receipt("tx-1"); found {
		t.Fatalf("receipt tx-1 stored after rejected apply")
	}
}

func TestApplyReceiptRejectsInvalidReceipt(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, r, orderFixture("o1", 100))
	cases := []impl.Receipt{
		{ReceiptID: " ", OrderID: "o1", Channel: "steam", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "USD", PaidAt: orderBase},
		{ReceiptID: "tx-a", OrderID: "", Channel: "steam", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "USD", PaidAt: orderBase},
		{ReceiptID: "tx-b", OrderID: "o1", Channel: "steam", PlayerID: "p1", ItemID: "sword", Amount: 0, Currency: "USD", PaidAt: orderBase},
		{ReceiptID: "tx-c", OrderID: "o1", Channel: "steam", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: " ", PaidAt: orderBase},
		{ReceiptID: "tx-d", OrderID: "o1", Channel: "steam", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "USD"},
		{ReceiptID: "tx-e", OrderID: "o1", Channel: " ", PlayerID: "p1", ItemID: "sword", Amount: 100, Currency: "USD", PaidAt: orderBase},
	}
	for i, receipt := range cases {
		if _, err := r.ApplyReceipt(receipt); !errors.Is(err, impl.ErrInvalidReceipt) {
			t.Fatalf("case %d error = %v, want ErrInvalidReceipt", i, err)
		}
	}
	for _, receiptID := range []string{"tx-a", "tx-b", "tx-c", "tx-d", "tx-e"} {
		if _, found := r.Receipt(receiptID); found {
			t.Fatalf("receipt %q stored after rejected apply", receiptID)
		}
	}
	state, err := r.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Status != impl.StatusCreated || state.Receipts != 0 {
		t.Fatalf("state after rejected receipts = %+v, want created with no receipts", state)
	}
}

func TestApplyReceiptMarksOrderPaid(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, r, orderFixture("o1", 100))
	result, err := r.ApplyReceipt(receiptFixture("tx-1", "o1", 100))
	if err != nil {
		t.Fatalf("ApplyReceipt failed: %v", err)
	}
	if result.OrderID != "o1" || result.ReceiptID != "tx-1" {
		t.Fatalf("result = %+v, want order o1 receipt tx-1", result)
	}
	if result.Status != impl.ResultPaid {
		t.Fatalf("result status = %q, want %q", result.Status, impl.ResultPaid)
	}
	if result.Delivered {
		t.Fatalf("result delivered = true, want false before Deliver")
	}
	state, err := r.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Status != impl.StatusPaid || state.PaidAmount != 100 || state.Receipts != 1 {
		t.Fatalf("state = %+v, want paid with 100 and one receipt", state)
	}
	if state.Deliveries != 0 || state.DeliveredAmount != 0 {
		t.Fatalf("delivery counters = %d/%d, want zero", state.Deliveries, state.DeliveredAmount)
	}
	if _, found := r.Receipt("tx-1"); !found {
		t.Fatalf("receipt tx-1 not stored after successful apply")
	}
}

func TestDeliverRequiresPayment(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, r, orderFixture("o1", 100))
	if err := r.Deliver("o1"); !errors.Is(err, impl.ErrNotPaid) {
		t.Fatalf("unpaid deliver error = %v, want ErrNotPaid", err)
	}
	if _, err := r.ApplyReceipt(receiptFixture("tx-1", "o1", 100)); err != nil {
		t.Fatalf("ApplyReceipt failed: %v", err)
	}
	if err := r.Deliver("o1"); err != nil {
		t.Fatalf("paid deliver failed: %v", err)
	}
	state, err := r.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Status != impl.StatusDelivered || state.Deliveries != 1 || state.DeliveredAmount != 100 {
		t.Fatalf("state = %+v, want delivered with 100 delivered once", state)
	}
}

func TestDeliverIsSingleShot(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, r, orderFixture("o1", 100))
	if _, err := r.ApplyReceipt(receiptFixture("tx-1", "o1", 100)); err != nil {
		t.Fatalf("ApplyReceipt failed: %v", err)
	}
	if err := r.Deliver("o1"); err != nil {
		t.Fatalf("first Deliver failed: %v", err)
	}
	if err := r.Deliver("o1"); !errors.Is(err, impl.ErrAlreadyDelivered) {
		t.Fatalf("second Deliver error = %v, want ErrAlreadyDelivered", err)
	}
	state, err := r.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Deliveries != 1 || state.DeliveredAmount != 100 {
		t.Fatalf("state = %+v, want one delivery of 100", state)
	}
}

func TestDeliverUnknownOrderRejected(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	if err := r.Deliver("ghost"); !errors.Is(err, impl.ErrUnknownOrder) {
		t.Fatalf("unknown order deliver error = %v, want ErrUnknownOrder", err)
	}
}

func TestRefundValidatesInput(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	if err := r.Refund("ghost", 10); !errors.Is(err, impl.ErrUnknownOrder) {
		t.Fatalf("unknown order refund error = %v, want ErrUnknownOrder", err)
	}
	orderCreate(t, r, orderFixture("o1", 100))
	if err := r.Refund("o1", 0); !errors.Is(err, impl.ErrInvalidRefund) {
		t.Fatalf("zero refund error = %v, want ErrInvalidRefund", err)
	}
	if err := r.Refund("o1", -5); !errors.Is(err, impl.ErrInvalidRefund) {
		t.Fatalf("negative refund error = %v, want ErrInvalidRefund", err)
	}
}

func TestReconcileRequiresChannel(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	if _, err := r.Reconcile("   "); !errors.Is(err, impl.ErrInvalidChannel) {
		t.Fatalf("blank channel error = %v, want ErrInvalidChannel", err)
	}
	mismatches, err := r.Reconcile("steam")
	if err != nil {
		t.Fatalf("Reconcile(steam) failed: %v", err)
	}
	if len(mismatches) != 0 {
		t.Fatalf("mismatches = %d, want 0", len(mismatches))
	}
}

func TestStateReportsLifecycleCounts(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, r, orderFixture("o2", 300))
	orderCreate(t, r, orderFixture("o1", 500))
	if _, err := r.ApplyReceipt(receiptFixture("tx-1", "o1", 500)); err != nil {
		t.Fatalf("ApplyReceipt failed: %v", err)
	}
	if err := r.Deliver("o1"); err != nil {
		t.Fatalf("Deliver failed: %v", err)
	}
	state, err := r.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Status != impl.StatusDelivered {
		t.Fatalf("status = %q, want %q", state.Status, impl.StatusDelivered)
	}
	if state.Expired {
		t.Fatalf("expired = true, want false for an on-time receipt")
	}
	if state.PaidAmount != 500 || state.DeliveredAmount != 500 || state.RefundedAmount != 0 {
		t.Fatalf("amounts = %+v, want 500 paid 500 delivered 0 refunded", state)
	}
	if state.Receipts != 1 || state.Deliveries != 1 {
		t.Fatalf("counters = receipts %d deliveries %d, want 1/1", state.Receipts, state.Deliveries)
	}
	orders := r.Orders()
	if len(orders) != 2 || orders[0] != "o1" || orders[1] != "o2" {
		t.Fatalf("Orders() = %v, want [o1 o2]", orders)
	}
	if _, err := r.State("ghost"); !errors.Is(err, impl.ErrUnknownOrder) {
		t.Fatalf("unknown order state error = %v, want ErrUnknownOrder", err)
	}
}

func TestLateReceiptFollowsConfiguredPolicy(t *testing.T) {
	lateOrder := orderFixture("o1", 100)
	lateReceipt := receiptFixture("tx-late", "o1", 100)
	lateReceipt.PaidAt = orderBase.Add(45 * time.Minute)

	deliverPolicy := impl.NewStoreOrderReconciler(impl.ReconcileConfig{LatePolicy: impl.LateDeliver})
	orderCreate(t, deliverPolicy, lateOrder)
	result, err := deliverPolicy.ApplyReceipt(lateReceipt)
	if err != nil {
		t.Fatalf("late deliver policy failed: %v", err)
	}
	if result.Status != impl.ResultDelivered || !result.Delivered {
		t.Fatalf("late deliver result = %+v, want delivered", result)
	}
	state, err := deliverPolicy.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Status != impl.StatusDelivered || state.Deliveries != 1 || state.DeliveredAmount != 100 {
		t.Fatalf("late deliver state = %+v, want delivered once for 100", state)
	}
	if !state.Expired {
		t.Fatalf("expired = false, want true for a receipt after the deadline")
	}

	refundPolicy := impl.NewStoreOrderReconciler(impl.ReconcileConfig{LatePolicy: impl.LateRefund})
	orderCreate(t, refundPolicy, lateOrder)
	result, err = refundPolicy.ApplyReceipt(lateReceipt)
	if err != nil {
		t.Fatalf("late refund policy failed: %v", err)
	}
	if result.Status != impl.ResultRefunded || result.Delivered {
		t.Fatalf("late refund result = %+v, want refunded without delivery", result)
	}
	state, err = refundPolicy.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Status != impl.StatusRefunded || state.Deliveries != 0 || state.RefundedAmount != 100 {
		t.Fatalf("late refund state = %+v, want refunded 100 without delivery", state)
	}

	defaultPolicy := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, defaultPolicy, lateOrder)
	result, err = defaultPolicy.ApplyReceipt(lateReceipt)
	if err != nil {
		t.Fatalf("default policy failed: %v", err)
	}
	if result.Status != impl.ResultDelivered {
		t.Fatalf("default policy result = %q, want %q", result.Status, impl.ResultDelivered)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	config := impl.ReconcileConfig{MaxOrders: 16, MaxReceipts: 16, MaxMismatches: 8}
	r := impl.NewStoreOrderReconciler(config)
	orderCreate(t, r, orderFixture("o1", 100))
	orderCreate(t, r, orderFixture("o2", 250))
	if _, err := r.ApplyReceipt(receiptFixture("tx-1", "o1", 100)); err != nil {
		t.Fatalf("ApplyReceipt(o1) failed: %v", err)
	}
	if err := r.Deliver("o1"); err != nil {
		t.Fatalf("Deliver(o1) failed: %v", err)
	}
	if _, err := r.ApplyReceipt(receiptFixture("tx-2", "o2", 250)); err != nil {
		t.Fatalf("ApplyReceipt(o2) failed: %v", err)
	}
	before := make(map[string]impl.OrderState)
	for _, orderID := range []string{"o1", "o2"} {
		state, err := r.State(orderID)
		if err != nil {
			t.Fatalf("State(%s) failed: %v", orderID, err)
		}
		before[orderID] = state
	}
	payload, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewStoreOrderReconciler(config)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	orders := restored.Orders()
	wantOrders := r.Orders()
	if len(orders) != len(wantOrders) {
		t.Fatalf("restored orders = %v, want %v", orders, wantOrders)
	}
	for i := range orders {
		if orders[i] != wantOrders[i] {
			t.Fatalf("restored order[%d] = %q, want %q", i, orders[i], wantOrders[i])
		}
	}
	for orderID, want := range before {
		state, err := restored.State(orderID)
		if err != nil {
			t.Fatalf("restored State(%s) failed: %v", orderID, err)
		}
		if state.Status != want.Status || state.PaidAmount != want.PaidAmount ||
			state.DeliveredAmount != want.DeliveredAmount || state.RefundedAmount != want.RefundedAmount ||
			state.Receipts != want.Receipts || state.Deliveries != want.Deliveries {
			t.Fatalf("restored state(%s) = %+v, want %+v", orderID, state, want)
		}
	}
	if mismatches, err := restored.Reconcile("steam"); err != nil || len(mismatches) != 0 {
		t.Fatalf("restored Reconcile = %v, %v, want empty", mismatches, err)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, r, orderFixture("o1", 100))
	if err := r.Restore([]byte("not a snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	orders := r.Orders()
	if len(orders) != 1 || orders[0] != "o1" {
		t.Fatalf("orders after rejected restore = %v, want [o1]", orders)
	}
	if _, err := r.State("o1"); err != nil {
		t.Fatalf("State(o1) after rejected restore failed: %v", err)
	}
}

func TestConcurrentDeliverSingleWinner(t *testing.T) {
	r := impl.NewStoreOrderReconciler(impl.ReconcileConfig{})
	orderCreate(t, r, orderFixture("o1", 100))
	if _, err := r.ApplyReceipt(receiptFixture("tx-1", "o1", 100)); err != nil {
		t.Fatalf("ApplyReceipt failed: %v", err)
	}
	var wg sync.WaitGroup
	var errs [8]error
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = r.Deliver("o1")
		}(i)
	}
	wg.Wait()
	success := 0
	for i, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrAlreadyDelivered):
		default:
			t.Fatalf("goroutine %d deliver error = %v, want nil or ErrAlreadyDelivered", i, err)
		}
	}
	if success != 1 {
		t.Fatalf("successful deliveries = %d, want 1", success)
	}
	state, err := r.State("o1")
	if err != nil {
		t.Fatalf("State(o1) failed: %v", err)
	}
	if state.Deliveries != 1 || state.DeliveredAmount != 100 {
		t.Fatalf("state = %+v, want one delivery of 100", state)
	}
}
