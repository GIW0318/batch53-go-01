package task

import (
	"errors"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-infra-cloud-05"
)

var brokerBase = time.Date(2026, 11, 23, 14, 0, 0, 0, time.UTC)

func brokerConfig() impl.BrokerConfig {
	return impl.BrokerConfig{
		MaxMessagesPerQueue: 32,
		MaxInFlight:         8,
		MaxDeadLetters:      8,
		MaxBatch:            2,
		MaxVisibility:       time.Hour,
		DefaultVisibility:   30 * time.Second,
		MaxDeliveries:       3,
	}
}

func newBroker(cfg impl.BrokerConfig) *impl.QueueVisibilityBroker {
	b := impl.NewQueueVisibilityBroker(cfg)
	b.SetNow(brokerBase)
	return b
}

func mustQueue(t *testing.T, b *impl.QueueVisibilityBroker, name string) {
	t.Helper()
	if err := b.CreateQueue(name); err != nil {
		t.Fatalf("CreateQueue(%s) failed: %v", name, err)
	}
}

func mustSend(t *testing.T, b *impl.QueueVisibilityBroker, queue, body string) string {
	t.Helper()
	id, err := b.Send(queue, body)
	if err != nil {
		t.Fatalf("Send(%s) failed: %v", queue, err)
	}
	return id
}

func TestCreateQueueRejectsBlankName(t *testing.T) {
	b := newBroker(brokerConfig())

	if err := b.CreateQueue("  "); !errors.Is(err, impl.ErrInvalidQueue) {
		t.Fatalf("blank queue error = %v, want ErrInvalidQueue", err)
	}
	if _, err := b.Stats("missing"); !errors.Is(err, impl.ErrQueueNotFound) {
		t.Fatalf("stats of missing queue error = %v, want ErrQueueNotFound", err)
	}
}

func TestCreateQueueRejectsDuplicateName(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")

	if err := b.CreateQueue("jobs"); !errors.Is(err, impl.ErrQueueExists) {
		t.Fatalf("duplicate queue error = %v, want ErrQueueExists", err)
	}
	stats, err := b.Stats("jobs")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Visible != 0 || stats.InFlight != 0 {
		t.Fatalf("stats of fresh queue = %+v, want empty", stats)
	}
}

func TestSendRejectsUnknownQueue(t *testing.T) {
	b := newBroker(brokerConfig())
	if _, err := b.Send("missing", "hello"); !errors.Is(err, impl.ErrQueueNotFound) {
		t.Fatalf("send to missing queue error = %v, want ErrQueueNotFound", err)
	}
	mustQueue(t, b, "jobs")
	if _, err := b.Send("jobs", "hello"); err != nil {
		t.Fatalf("send to created queue failed: %v", err)
	}
}

func TestSendRejectsEmptyBody(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")

	if _, err := b.Send("jobs", ""); !errors.Is(err, impl.ErrEmptyBody) {
		t.Fatalf("empty body error = %v, want ErrEmptyBody", err)
	}
	if _, err := b.Send("jobs", "   "); !errors.Is(err, impl.ErrEmptyBody) {
		t.Fatalf("blank body error = %v, want ErrEmptyBody", err)
	}
	stats, _ := b.Stats("jobs")
	if stats.Visible != 0 {
		t.Fatalf("visible after rejected sends = %d, want 0", stats.Visible)
	}
}

func TestSendRejectsBeyondQueueCapacity(t *testing.T) {
	cfg := brokerConfig()
	cfg.MaxMessagesPerQueue = 2
	b := newBroker(cfg)
	mustQueue(t, b, "jobs")

	mustSend(t, b, "jobs", "one")
	mustSend(t, b, "jobs", "two")
	if _, err := b.Send("jobs", "three"); !errors.Is(err, impl.ErrLimitExceeded) {
		t.Fatalf("send beyond capacity error = %v, want ErrLimitExceeded", err)
	}
	stats, err := b.Stats("jobs")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Visible != 2 {
		t.Fatalf("visible after capacity reject = %d, want 2", stats.Visible)
	}
}

func TestReceiveClaimsVisibleMessages(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	ids := []string{
		mustSend(t, b, "jobs", "one"),
		mustSend(t, b, "jobs", "two"),
		mustSend(t, b, "jobs", "three"),
	}

	receipts, err := b.Receive("jobs", 2, 30*time.Second)
	if err != nil {
		t.Fatalf("Receive failed: %v", err)
	}
	if len(receipts) != 2 {
		t.Fatalf("receipts = %d, want 2", len(receipts))
	}
	for i, want := range ids[:2] {
		if receipts[i].MessageID != want {
			t.Fatalf("receipt[%d] message = %q, want %q", i, receipts[i].MessageID, want)
		}
		if receipts[i].Handle == "" || receipts[i].DeliveryCount != 1 {
			t.Fatalf("receipt[%d] = %+v, want handle and delivery 1", i, receipts[i])
		}
		if !receipts[i].VisibleAt.Equal(brokerBase.Add(30 * time.Second)) {
			t.Fatalf("receipt[%d] visible at %v, want %v", i, receipts[i].VisibleAt, brokerBase.Add(30*time.Second))
		}
	}
	stats, err := b.Stats("jobs")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Visible != 1 || stats.InFlight != 2 {
		t.Fatalf("stats after receive = %+v, want visible=1 inflight=2", stats)
	}
}

func TestReceiveSkipsInFlightMessages(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	first := mustSend(t, b, "jobs", "one")
	second := mustSend(t, b, "jobs", "two")

	got, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(got) != 1 || got[0].MessageID != first {
		t.Fatalf("first receive = %+v, %v, want %s", got, err, first)
	}
	got, err = b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(got) != 1 || got[0].MessageID != second {
		t.Fatalf("second receive = %+v, %v, want %s", got, err, second)
	}
	got, err = b.Receive("jobs", 1, 30*time.Second)
	if err != nil {
		t.Fatalf("third receive failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("third receive returned %+v, want none", got)
	}
	if stats, _ := b.Stats("jobs"); stats.InFlight != 2 || stats.Visible != 0 {
		t.Fatalf("stats = %+v, want inflight=2 visible=0", stats)
	}
}

func TestReceiveBatchCappedByMaxBatch(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	mustSend(t, b, "jobs", "one")
	mustSend(t, b, "jobs", "two")
	mustSend(t, b, "jobs", "three")

	receipts, err := b.Receive("jobs", 5, 30*time.Second)
	if err != nil {
		t.Fatalf("Receive failed: %v", err)
	}
	if len(receipts) != 2 {
		t.Fatalf("receipts = %d, want batch cap 2", len(receipts))
	}
}

func TestExtendVisibilityMovesLease(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	mustSend(t, b, "jobs", "one")
	receipts, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(receipts) != 1 {
		t.Fatalf("Receive = %+v, %v", receipts, err)
	}

	deadline, err := b.ExtendVisibility("jobs", receipts[0].Handle, 10*time.Minute)
	if err != nil {
		t.Fatalf("ExtendVisibility failed: %v", err)
	}
	if !deadline.Equal(brokerBase.Add(10 * time.Minute)) {
		t.Fatalf("deadline = %v, want %v", deadline, brokerBase.Add(10*time.Minute))
	}
	b.SetNow(brokerBase.Add(5 * time.Minute))
	got, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil {
		t.Fatalf("receive during extended lease failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("message visible during extended lease: %+v", got)
	}
	b.SetNow(brokerBase.Add(11 * time.Minute))
	got, err = b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(got) != 1 || got[0].DeliveryCount != 2 {
		t.Fatalf("receive after lease expiry = %+v, %v, want delivery 2", got, err)
	}
}

func TestExtendVisibilityRejectsUnknownHandle(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	mustSend(t, b, "jobs", "one")

	if _, err := b.ExtendVisibility("jobs", "bad-handle", time.Minute); !errors.Is(err, impl.ErrUnknownHandle) {
		t.Fatalf("unknown handle error = %v, want ErrUnknownHandle", err)
	}
	if _, err := b.ExtendVisibility("missing", "bad-handle", time.Minute); !errors.Is(err, impl.ErrQueueNotFound) {
		t.Fatalf("missing queue error = %v, want ErrQueueNotFound", err)
	}
}

func TestChangeVisibilityToFutureHidesMessage(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	mustSend(t, b, "jobs", "one")
	receipts, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(receipts) != 1 {
		t.Fatalf("Receive = %+v, %v", receipts, err)
	}

	if err := b.ChangeVisibility("jobs", receipts[0].Handle, brokerBase.Add(5*time.Minute)); err != nil {
		t.Fatalf("ChangeVisibility failed: %v", err)
	}
	stats, err := b.Stats("jobs")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Delayed != 1 || stats.InFlight != 0 {
		t.Fatalf("stats after future visibility = %+v, want delayed=1 inflight=0", stats)
	}
	got, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil {
		t.Fatalf("receive before deadline failed: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("message visible before deadline: %+v", got)
	}
	b.SetNow(brokerBase.Add(6 * time.Minute))
	got, err = b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(got) != 1 || got[0].DeliveryCount != 2 {
		t.Fatalf("receive after deadline = %+v, %v, want delivery 2", got, err)
	}
}

func TestChangeVisibilityToPastReleasesMessage(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	id := mustSend(t, b, "jobs", "one")
	receipts, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(receipts) != 1 {
		t.Fatalf("Receive = %+v, %v", receipts, err)
	}

	if err := b.ChangeVisibility("jobs", receipts[0].Handle, brokerBase.Add(-time.Second)); err != nil {
		t.Fatalf("ChangeVisibility failed: %v", err)
	}
	msg, ok := b.Message("jobs", id)
	if !ok {
		t.Fatal("message missing after visibility change")
	}
	if msg.State != impl.MsgVisible || msg.DeliveryCount != 2 {
		t.Fatalf("message after immediate visibility = %+v, want visible delivery 2", msg)
	}
	stats, err := b.Stats("jobs")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Visible != 1 || stats.InFlight != 0 {
		t.Fatalf("stats = %+v, want visible=1 inflight=0", stats)
	}
}

func TestDeleteRemovesMessageAndLease(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	id := mustSend(t, b, "jobs", "one")
	receipts, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(receipts) != 1 {
		t.Fatalf("Receive = %+v, %v", receipts, err)
	}

	if err := b.Delete("jobs", receipts[0].Handle); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, ok := b.Message("jobs", id); ok {
		t.Fatal("deleted message still visible")
	}
	stats, err := b.Stats("jobs")
	if err != nil {
		t.Fatalf("Stats failed: %v", err)
	}
	if stats.Visible != 0 || stats.InFlight != 0 {
		t.Fatalf("stats after delete = %+v, want empty", stats)
	}
}

func TestSnapshotRestoreKeepsMessagesAndLeases(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	first := mustSend(t, b, "jobs", "one")
	mustSend(t, b, "jobs", "two")
	receipts, err := b.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(receipts) != 1 || receipts[0].MessageID != first {
		t.Fatalf("Receive = %+v, %v", receipts, err)
	}
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := newBroker(brokerConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	stats, err := restored.Stats("jobs")
	if err != nil {
		t.Fatalf("restored Stats failed: %v", err)
	}
	if stats.Visible != 1 || stats.InFlight != 1 {
		t.Fatalf("restored stats = %+v, want visible=1 inflight=1", stats)
	}
	if list, _ := restored.InFlight("jobs"); len(list) != 1 || list[0].Handle != receipts[0].Handle {
		t.Fatalf("restored inflight = %+v, want handle %s", list, receipts[0].Handle)
	}
	msg, ok := restored.Message("jobs", first)
	if !ok || msg.DeliveryCount != 1 {
		t.Fatalf("restored message = %+v ok=%v, want delivery 1", msg, ok)
	}
	deadline, err := restored.ExtendVisibility("jobs", receipts[0].Handle, 10*time.Minute)
	if err != nil {
		t.Fatalf("ExtendVisibility after restore failed: %v", err)
	}
	if !deadline.Equal(brokerBase.Add(10 * time.Minute)) {
		t.Fatalf("restored lease deadline = %v, want %v", deadline, brokerBase.Add(10*time.Minute))
	}
	restored.SetNow(brokerBase.Add(11 * time.Minute))
	got, err := restored.Receive("jobs", 1, 30*time.Second)
	if err != nil || len(got) != 1 || got[0].DeliveryCount != 2 {
		t.Fatalf("receive after restored lease expiry = %+v, %v, want delivery 2", got, err)
	}
}

func TestConcurrentReceiveIssuesSingleLease(t *testing.T) {
	b := newBroker(brokerConfig())
	mustQueue(t, b, "jobs")
	mustSend(t, b, "jobs", "one")

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			receipts, err := b.Receive("jobs", 1, 30*time.Second)
			if err != nil {
				errs <- err
				return
			}
			mu.Lock()
			total += len(receipts)
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Receive failed: %v", err)
	}
	if total != 1 {
		t.Fatalf("total receipts = %d, want 1", total)
	}
	if stats, _ := b.Stats("jobs"); stats.InFlight != 1 {
		t.Fatalf("inflight = %d, want 1", stats.InFlight)
	}
}
