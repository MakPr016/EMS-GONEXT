package orders

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/cashfree"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/doctor"
	"gonext/internal/events"
	"gonext/internal/jobs"
	"gonext/internal/migrate"
	"gonext/internal/secure"
)

const secret = "test-webhook-secret-0123456789"

// countingCF wraps the mock to count calls (throttle tests).
type countingCF struct {
	*cashfree.Mock
	payments atomic.Int64
}

func (c *countingCF) GetPayments(ctx context.Context, id string) ([]cashfree.Payment, error) {
	c.payments.Add(1)
	return c.Mock.GetPayments(ctx, id)
}

type fixture struct {
	svc  *Service
	ev   *events.Service
	mock *cashfree.Mock
	cf   *countingCF
	d    *mongo.Database
	c    *mongo.Client
	mu   sync.Mutex
	now  time.Time
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	uri := os.Getenv("GONEXT_IT_MONGO_URI")
	if uri == "" {
		t.Skip("GONEXT_IT_MONGO_URI not set")
	}
	c, err := db.Connect(uri, 60)
	if err != nil {
		t.Fatal(err)
	}
	d := c.Database("it_orders_" + strings.ToLower(secure.RandomCrockford(6)))
	t.Cleanup(func() {
		_ = d.RunCommand(context.Background(), bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
		_ = d.Drop(context.Background())
		_ = c.Disconnect(context.Background())
	})
	if err := (&migrate.Runner{DB: d}).Up(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	f := &fixture{d: d, c: c, now: time.Now().UTC().Truncate(time.Second)}
	f.mock = &cashfree.Mock{D: d, Secret: secret, Now: f.clock}
	f.cf = &countingCF{Mock: f.mock}
	cfg := &config.Payments{CashfreeMode: "mock", CashfreeClientSecret: secret, Hold: 20 * time.Minute, HoldGrace: 5 * time.Minute,
		MaxActiveHolds: 1, GSTPercent: 18, OrgName: "Test Org"}
	f.svc = &Service{Client: c, D: d, CF: f.cf, Cfg: cfg, AppURL: "https://app.example", Now: f.clock, Secrets: []string{secret}}
	f.ev = &events.Service{Client: c, D: d, Now: f.clock}
	events.CancelPendingOrders = f.svc.CancelEventOrders
	t.Cleanup(func() { events.CancelPendingOrders = nil })
	return f
}

func (f *fixture) user(t *testing.T, email string) bson.ObjectID {
	t.Helper()
	id := bson.NewObjectID()
	now := f.clock()
	if _, err := f.d.Collection(db.CollUsers).InsertOne(context.Background(), bson.M{
		"_id": id, "email": email, "name": "Buyer " + email[:3], "phone": "+919876543210", "createdAt": now, "emailVerifiedAt": now,
		"tokenVersion": 0, "isSuperAdmin": false, "canCreateEvents": true, "disabled": false, "stub": false,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func opt(s string) events.Opt[string] { return events.Opt[string]{Set: true, V: s} }

// event creates and publishes an event with the given price and capacity.
func (f *fixture) event(t *testing.T, pricePaise int64, capacity int) *events.Event {
	t.Helper()
	ctx := context.Background()
	admin := events.Actor{UserID: f.user(t, "adm"+secure.RandomCrockford(6)+"@example.com")}
	start := f.clock().Add(7 * 24 * time.Hour).In(time.UTC)
	e, err := f.ev.Create(ctx, admin, events.Input{
		Title: opt("Concert"), Timezone: opt("UTC"),
		StartsAt: opt(start.Format(events.LocalLayout)), EndsAt: opt(start.Add(3 * time.Hour).Format(events.LocalLayout)),
		Venue:       events.Opt[events.VenueInput]{Set: true, V: events.VenueInput{Name: "Hall"}},
		PricePaise:  events.Opt[int64]{Set: true, V: pricePaise},
		Capacity:    events.Opt[int]{Set: true, V: capacity},
		MaxPerOrder: events.Opt[int]{Set: true, V: 4}, MaxPerUser: events.Opt[int]{Set: true, V: 6},
	})
	if err != nil {
		t.Fatal(err)
	}
	if e, _, err = f.ev.Publish(ctx, admin, e.ID); err != nil {
		t.Fatal(err)
	}
	e.CreatedBy = admin.UserID
	return e
}

func (f *fixture) order(t *testing.T, uid bson.ObjectID, e *events.Event, q int) *Order {
	t.Helper()
	o, err := f.svc.Create(context.Background(), uid, "key-"+secure.RandomToken(8), CreateInput{EventID: e.ID.Hex(), Quantity: q})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// pay simulates a payment attempt and delivers its signed webhook.
func (f *fixture) pay(t *testing.T, orderNo, outcome string) WebhookResult {
	t.Helper()
	sim, err := f.mock.Simulate(context.Background(), orderNo, outcome, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f.deliver(sim.Body, sim.Timestamp, sim.Signature)
}

func (f *fixture) deliver(body []byte, ts, sig string) WebhookResult {
	h := http.Header{}
	h.Set("x-webhook-timestamp", ts)
	h.Set("x-webhook-signature", sig)
	return f.svc.HandleWebhook(context.Background(), body, h, "203.0.113.9")
}

func (f *fixture) reload(t *testing.T, o *Order) *Order {
	t.Helper()
	o2, err := f.svc.load(context.Background(), o.ID)
	if err != nil {
		t.Fatal(err)
	}
	return o2
}

func (f *fixture) count(t *testing.T, coll string, filter bson.M) int64 {
	t.Helper()
	n, err := f.d.Collection(coll).CountDocuments(context.Background(), filter)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) eventNow(t *testing.T, id bson.ObjectID) events.Event {
	t.Helper()
	var e events.Event
	if err := f.d.Collection(db.CollEvents).FindOne(context.Background(), bson.M{"_id": id}).Decode(&e); err != nil {
		t.Fatal(err)
	}
	return e
}

func (f *fixture) doctorOK(t *testing.T) {
	t.Helper()
	for _, r := range doctor.Run(context.Background(), f.d, doctor.Options{Restored: true}) {
		if r.Err != nil && r.Name != "schema_version" {
			t.Errorf("doctor %s: %v", r.Name, r.Err)
		}
	}
}

func TestIT_FreeOrderSettlesImmediately(t *testing.T) {
	f := newFixture(t)
	e := f.event(t, 0, 10)
	u := f.user(t, "free@example.com")
	o := f.order(t, u, e, 2)
	if o.Status != StatusPaid || f.count(t, db.CollTickets, bson.M{"orderId": o.ID, "status": "valid"}) != 2 {
		t.Fatalf("free order: %s", o.Status)
	}
	if f.count(t, db.CollInvoices, bson.M{"orderId": o.ID}) != 0 {
		t.Fatal("free orders get no invoice")
	}
	if f.count(t, db.CollOutbox, bson.M{"kind": "order_confirmation", "to": "free@example.com"}) != 1 {
		t.Fatal("confirmation email not queued")
	}
	ev := f.eventNow(t, e.ID)
	if ev.SoldCount != 2 || ev.ReservedCount != 0 {
		t.Fatalf("counters sold %d reserved %d", ev.SoldCount, ev.ReservedCount)
	}
	f.doctorOK(t)
}

func TestIT_PaidOrderAttemptsThenSuccessOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.event(t, 49900, 10)
	u := f.user(t, "paid@example.com")
	o := f.order(t, u, e, 2)
	if o.Status != StatusPending || o.CF.PaymentSessionID == "" || o.AmountPaise != 99800 || !o.EverPending {
		t.Fatalf("after create: %+v", o)
	}
	if ev := f.eventNow(t, e.ID); ev.ReservedCount != 2 {
		t.Fatalf("seats not held: %d", ev.ReservedCount)
	}
	// A failed attempt is logged only: the order stays pending with its seats.
	if r := f.pay(t, o.OrderNo, cashfree.PaymentFailed); r.Status != 200 {
		t.Fatalf("failed webhook: %+v", r)
	}
	o = f.reload(t, o)
	if o.Status != StatusPending || o.CF.LastAttempt == nil || o.CF.LastAttempt.Status != cashfree.PaymentFailed {
		t.Fatalf("after failed attempt: %s %+v", o.Status, o.CF.LastAttempt)
	}
	if ev := f.eventNow(t, e.ID); ev.ReservedCount != 2 {
		t.Fatal("hold released after a failed attempt")
	}
	// Then success, delivered twice (Cashfree retries): settled exactly once.
	sim, err := f.mock.Simulate(ctx, o.OrderNo, cashfree.PaymentSuccess, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if r := f.deliver(sim.Body, sim.Timestamp, sim.Signature); r.Status != 200 {
			t.Fatalf("success webhook %d: %+v", i, r)
		}
	}
	o = f.reload(t, o)
	if o.Status != StatusPaid || o.PaidAt == nil || o.CF.PaymentID == "" {
		t.Fatalf("after success: %+v", o)
	}
	if f.count(t, db.CollTickets, bson.M{"orderId": o.ID}) != 2 || f.count(t, db.CollInvoices, bson.M{"orderId": o.ID, "status": "pending_number"}) != 1 {
		t.Fatal("tickets/invoice not issued exactly once")
	}
	if n := f.count(t, db.CollPaymentEvents, bson.M{"orderNo": o.OrderNo, "source": "webhook", "signatureValid": true}); n != 2 {
		t.Fatalf("valid webhook rows = %d (one per distinct payment)", n)
	}
	var inv struct {
		Totals bson.M `bson:"totals"`
	}
	_ = f.d.Collection(db.CollInvoices).FindOne(ctx, bson.M{"orderId": o.ID}).Decode(&inv)
	if inv.Totals["totalPaise"] != int64(99800) || inv.Totals["taxablePaise"] != int64(84576) {
		t.Fatalf("invoice totals %v", inv.Totals)
	}
	// Stored payloads carry no customer contact details.
	var pe struct {
		Raw bson.M `bson:"rawPayload"`
	}
	_ = f.d.Collection(db.CollPaymentEvents).FindOne(ctx, bson.M{"orderNo": o.OrderNo, "source": "webhook"}).Decode(&pe)
	if s := fmt.Sprint(pe.Raw); strings.Contains(s, "paid@example.com") || strings.Contains(s, "9876543210") {
		t.Fatalf("PII in payment_events: %s", s)
	}
	ev := f.eventNow(t, e.ID)
	if ev.SoldCount != 2 || ev.ReservedCount != 0 {
		t.Fatalf("counters sold %d reserved %d", ev.SoldCount, ev.ReservedCount)
	}
	f.doctorOK(t)
}

func TestIT_IdempotencyAndHolds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.event(t, 10000, 20)
	other := f.event(t, 10000, 20)
	u := f.user(t, "idem@example.com")
	in := CreateInput{EventID: e.ID.Hex(), Quantity: 1}
	o1, err := f.svc.Create(ctx, u, "same-key-123", in)
	if err != nil {
		t.Fatal(err)
	}
	o2, err := f.svc.Create(ctx, u, "same-key-123", in)
	if err != nil || o2.ID != o1.ID {
		t.Fatalf("replay returned a different order: %v", err)
	}
	if _, err := f.svc.Create(ctx, u, "same-key-123", CreateInput{EventID: other.ID.Hex(), Quantity: 1}); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("key reuse for another event: %v", err)
	}
	var he *HoldExistsError
	if _, err := f.svc.Create(ctx, u, "another-key-1", in); !errors.As(err, &he) || he.OrderNo != o1.OrderNo {
		t.Fatalf("second hold: %v", err)
	}

	// Five parallel attempts by one user with different keys: exactly one hold.
	u2 := f.user(t, "race@example.com")
	var wg sync.WaitGroup
	var ok atomic.Int64
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := f.svc.Create(ctx, u2, fmt.Sprintf("race-key-%d", i), in); err == nil {
				ok.Add(1)
			} else if !errors.As(err, new(*HoldExistsError)) {
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 1 || f.count(t, db.CollOrders, bson.M{"userId": u2}) != 1 {
		t.Fatalf("parallel holds succeeded %d times", ok.Load())
	}
	// The per-person limit counts held and paid tickets (maxPerUser 6, maxPerOrder 4).
	u3 := f.user(t, "limit@example.com")
	free := f.event(t, 0, 50)
	f.order(t, u3, free, 4)
	if _, err := f.svc.Create(ctx, u3, "limit-key-2", CreateInput{EventID: free.ID.Hex(), Quantity: 3}); !errors.Is(err, ErrUserLimit) {
		t.Fatalf("per-person limit: %v", err)
	}
	f.doctorOK(t)
}

func TestIT_FiftyBuyersTenSeats(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.event(t, 0, 10)
	users := make([]bson.ObjectID, 50)
	for i := range users {
		users[i] = f.user(t, fmt.Sprintf("b%02d@example.com", i))
	}
	var wg sync.WaitGroup
	var won, soldOut atomic.Int64
	for i := range users {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := f.svc.Create(ctx, users[i], fmt.Sprintf("k-%02d-xxxx", i), CreateInput{EventID: e.ID.Hex(), Quantity: 1})
			switch {
			case err == nil:
				won.Add(1)
			case errors.Is(err, ErrSoldOut):
				soldOut.Add(1)
			default:
				t.Errorf("buyer %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	ev := f.eventNow(t, e.ID)
	tickets := f.count(t, db.CollTickets, bson.M{"eventId": e.ID})
	if won.Load() != 10 || soldOut.Load() != 40 || ev.SoldCount != 10 || ev.ReservedCount != 0 || tickets != 10 {
		t.Fatalf("won %d soldOut %d sold %d reserved %d tickets %d", won.Load(), soldOut.Load(), ev.SoldCount, ev.ReservedCount, tickets)
	}
	f.doctorOK(t)
}

func TestIT_WebhookSecurity(t *testing.T) {
	f := newFixture(t)
	e := f.event(t, 25000, 5)
	o := f.order(t, f.user(t, "sec@example.com"), e, 1)
	sim, err := f.mock.Simulate(context.Background(), o.OrderNo, cashfree.PaymentSuccess, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Forged signature: rejected and logged as invalid; it does not block the genuine event.
	if r := f.deliver(sim.Body, sim.Timestamp, cashfree.Sign("wrong-secret", sim.Timestamp, sim.Body)); r.Status != http.StatusUnauthorized {
		t.Fatalf("forged: %+v", r)
	}
	// Stale timestamp (valid signature over an old timestamp).
	old := fmt.Sprint(f.clock().Add(-10 * time.Minute).UnixMilli())
	if r := f.deliver(sim.Body, old, cashfree.Sign(secret, old, sim.Body)); r.Status != http.StatusUnauthorized || r.Reason != "stale_timestamp" {
		t.Fatalf("stale: %+v", r)
	}
	// Tampered body.
	tampered := []byte(strings.Replace(string(sim.Body), `"payment_amount":250`, `"payment_amount":1`, 1))
	if r := f.deliver(tampered, sim.Timestamp, sim.Signature); r.Status != http.StatusUnauthorized {
		t.Fatalf("tampered: %+v", r)
	}
	if f.reload(t, o).Status != StatusPending {
		t.Fatal("a rejected webhook changed the order")
	}
	if r := f.deliver(sim.Body, sim.Timestamp, sim.Signature); r.Status != 200 || f.reload(t, o).Status != StatusPaid {
		t.Fatalf("genuine after forgeries: %+v", r)
	}
	if n := f.count(t, db.CollPaymentEvents, bson.M{"source": "webhook", "signatureValid": false}); n != 3 {
		t.Fatalf("invalid rows logged = %d", n)
	}
	// A flood of bad requests is rate limited before logging.
	for i := 0; i < BadWebhookLimit.Limit; i++ {
		f.deliver([]byte("{}"), sim.Timestamp, "AAAA")
	}
	if r := f.deliver([]byte("{}"), sim.Timestamp, "AAAA"); r.Status != http.StatusTooManyRequests {
		t.Fatalf("flood not limited: %+v", r)
	}
	if n := f.count(t, db.CollPaymentEvents, bson.M{"signatureValid": false}); n > int64(BadWebhookLimit.Limit) {
		t.Fatalf("flood logged %d rows", n)
	}
}

func TestIT_AmountMismatchNeverApplied(t *testing.T) {
	f := newFixture(t)
	e := f.event(t, 50000, 5)
	o := f.order(t, f.user(t, "mm@example.com"), e, 1)
	sim, err := f.mock.Simulate(context.Background(), o.OrderNo, cashfree.PaymentSuccess, 100) // ₹1 instead of ₹500
	if err != nil {
		t.Fatal(err)
	}
	f.deliver(sim.Body, sim.Timestamp, sim.Signature)
	if f.reload(t, o).Status != StatusPending || f.count(t, db.CollPaymentEvents, bson.M{"orderNo": o.OrderNo, "type": "mismatch"}) != 1 {
		t.Fatal("mismatched payment was applied or not logged")
	}
}

func TestIT_OwnerCancelAndLatePayments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.event(t, 30000, 2)
	u := f.user(t, "cancel@example.com")

	// Cancel when Cashfree already shows SUCCESS (webhook not yet received): paid wins.
	o := f.order(t, u, e, 1)
	if _, err := f.mock.Simulate(ctx, o.OrderNo, cashfree.PaymentSuccess, 0); err != nil {
		t.Fatal(err)
	}
	if o2, err := f.svc.Cancel(ctx, u, o.OrderNo); err != nil || o2.Status != StatusPaid {
		t.Fatalf("cancel over a success: %v %v", err, o2)
	}

	// Normal cancel releases the seat; a payment completing afterwards takes the late path and,
	// with a seat still free, becomes paid.
	o = f.order(t, u, e, 1)
	o, err := f.svc.Cancel(ctx, u, o.OrderNo)
	if err != nil || o.Status != StatusCancelled || f.eventNow(t, e.ID).ReservedCount != 0 {
		t.Fatalf("cancel: %v %+v", err, o)
	}
	if _, err := f.svc.Cancel(ctx, u, o.OrderNo); !errors.Is(err, ErrNotCancellable) {
		t.Fatalf("double cancel: %v", err)
	}
	f.pay(t, o.OrderNo, cashfree.PaymentSuccess) // the mock lets a terminated order be paid: Cashfree's race
	if o = f.reload(t, o); o.Status != StatusPaid {
		t.Fatalf("late success with capacity: %s", o.Status)
	}

	// Now sold out (2/2). Another buyer's order expires, then pays late: paid_needs_refund.
	e2 := f.event(t, 30000, 1)
	b := f.user(t, "late@example.com")
	lo := f.order(t, b, e2, 1)
	f.advance(26 * time.Minute) // past the hold (20 + 5)
	if _, _, err := f.svc.RunExpire(ctx); err != nil {
		t.Fatal(err)
	}
	if lo = f.reload(t, lo); lo.Status != StatusExpired || f.eventNow(t, e2.ID).ReservedCount != 0 {
		t.Fatalf("expire: %s", lo.Status)
	}
	c := f.user(t, "taker@example.com")
	f.order(t, c, f.eventFree(t, e2), 1) // someone else takes the seat
	f.pay(t, lo.OrderNo, cashfree.PaymentSuccess)
	lo = f.reload(t, lo)
	if lo.Status != StatusPaidNeedsRefund || !lo.NeedsRefund || lo.RefundReason == nil || *lo.RefundReason != RefundNoCapacity {
		t.Fatalf("late success without capacity: %+v", lo)
	}
	if f.count(t, db.CollTickets, bson.M{"orderId": lo.ID}) != 0 || f.count(t, db.CollReceipts, bson.M{"orderId": lo.ID}) != 1 ||
		f.count(t, db.CollOutbox, bson.M{"kind": "payment_received_needs_refund", "to": "late@example.com"}) != 1 {
		t.Fatal("needs-refund side effects missing")
	}
	f.doctorOK(t)
}

// eventFree returns e (helper to make intent explicit: the competing buyer uses the same event).
func (f *fixture) eventFree(t *testing.T, e *events.Event) *events.Event { return e }

func TestIT_CancellationRaceAndFanoutPhase1(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.event(t, 40000, 50)
	admin := events.Actor{UserID: e.CreatedBy}

	race := f.order(t, f.user(t, "race1@example.com"), e, 1)
	pend := []*Order{}
	for i := 0; i < 5; i++ {
		pend = append(pend, f.order(t, f.user(t, fmt.Sprintf("p%d@example.com", i)), e, 1))
	}
	// Payment for one order succeeds at Cashfree around the time the event is cancelled.
	if _, err := f.mock.Simulate(ctx, race.OrderNo, cashfree.PaymentSuccess, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.ev.Cancel(ctx, admin, e.ID, "Artist unwell"); err != nil {
		t.Fatal(err)
	}
	// New orders are refused.
	if _, err := f.svc.Create(ctx, f.user(t, "after@example.com"), "after-key-1", CreateInput{EventID: e.ID.Hex(), Quantity: 1}); !errors.Is(err, ErrRegistrationClosed) {
		t.Fatalf("order on a cancelled event: %v", err)
	}
	// The fan-out job's phase 1 terminates and cancels unpaid orders, and settles the paid one
	// as a refund case.
	s := jobs.Run(ctx, f.c, f.d, f.clock)
	if s.Errors != 0 {
		t.Fatalf("fan-out: %+v", s)
	}
	race = f.reload(t, race)
	if race.Status != StatusPaidNeedsRefund || *race.RefundReason != RefundEventCancelled || f.count(t, db.CollTickets, bson.M{"orderId": race.ID}) != 0 {
		t.Fatalf("raced order: %s", race.Status)
	}
	for _, o := range pend {
		if o = f.reload(t, o); o.Status != StatusCancelled {
			t.Fatalf("pending order after cancel: %s", o.Status)
		}
		if st, _ := f.mock.GetOrder(ctx, o.OrderNo); st.OrderStatus != cashfree.OrderTerminated {
			t.Fatalf("cashfree order not terminated: %s", st.OrderStatus)
		}
	}
	// A success that still slips through afterwards: paid_needs_refund.
	f.pay(t, pend[0].OrderNo, cashfree.PaymentSuccess)
	if o := f.reload(t, pend[0]); o.Status != StatusPaidNeedsRefund || *o.RefundReason != RefundEventCancelled {
		t.Fatalf("late success after cancel: %s", o.Status)
	}
	if ev := f.eventNow(t, e.ID); ev.ReservedCount != 0 {
		t.Fatalf("seats still held: %d", ev.ReservedCount)
	}
	f.doctorOK(t)
}

func TestIT_ThrottleExpiryAndAmbiguousCreate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := f.event(t, 20000, 10)
	u := f.user(t, "thr@example.com")
	o := f.order(t, u, e, 1)
	before := f.cf.payments.Load()
	for i := 0; i < 3; i++ {
		if _, err := f.svc.Reconcile(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.cf.payments.Load() - before; n != 1 {
		t.Fatalf("3 checks within 10 s made %d Cashfree calls", n)
	}
	f.advance(11 * time.Second)
	_, _ = f.svc.Reconcile(ctx, o)
	if n := f.cf.payments.Load() - before; n != 2 {
		t.Fatalf("check after the throttle window: %d calls", n)
	}

	// Cashfree's order expires (no webhook is sent for that): the expire job settles it.
	f.advance(26 * time.Minute)
	if n, _, err := f.svc.RunExpire(ctx); err != nil || n != 1 {
		t.Fatalf("expire: n=%d err=%v", n, err)
	}
	if o = f.reload(t, o); o.Status != StatusExpired {
		t.Fatalf("after expiry: %s", o.Status)
	}

	// Ambiguous create (timeout): the order stays created and holds seats; the reconcile job
	// finds no Cashfree order a minute later and fails it, releasing the seats.
	f.mock.FailCreate = "ambiguous"
	amb := f.order(t, f.user(t, "amb@example.com"), e, 2)
	f.mock.FailCreate = ""
	if amb.Status != StatusCreated || f.eventNow(t, e.ID).ReservedCount != 2 {
		t.Fatalf("ambiguous create: %s", amb.Status)
	}
	f.advance(2 * time.Minute)
	if _, _, err := f.svc.RunReconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if amb = f.reload(t, amb); amb.Status != StatusFailed || f.eventNow(t, e.ID).ReservedCount != 0 {
		t.Fatalf("after reconcile: %s", amb.Status)
	}
	// A definitive refusal fails at once.
	f.mock.FailCreate = "definitive"
	def := f.order(t, f.user(t, "def@example.com"), e, 1)
	f.mock.FailCreate = ""
	if def.Status != StatusFailed {
		t.Fatalf("definitive refusal: %s", def.Status)
	}
	f.doctorOK(t)
}

func TestIT_RecoverOrdersAfterRestore(t *testing.T) {
	t.Run("full recon rows", func(t *testing.T) { testRecover(t, false) })
	// The real sandbox returns recon rows without order_tags or payment status.
	t.Run("sandbox-shaped recon rows", func(t *testing.T) { testRecover(t, true) })
}

func testRecover(t *testing.T, sparse bool) {
	f := newFixture(t)
	f.mock.SparseRecon = sparse
	ctx := context.Background()
	e := f.event(t, 15000, 10)
	since := f.clock().Add(-time.Minute)
	// An order paid at Cashfree that the (restored) database has never seen: a buyer whose
	// account is also missing.
	lost := NewOrderNo(f.clock())
	tags := map[string]string{"eventId": e.ID.Hex(), "userId": bson.NewObjectID().Hex(), "quantity": "2",
		"unitPricePaise": "15000", "attendeeNames": cashfree.EncodeNames([]string{"Asha", "Ravi"}), "schemaV": "2"}
	if _, err := f.mock.CreateOrder(ctx, cashfree.CreateOrderRequest{OrderID: lost, AmountPaise: 30000, OrderCurrency: "INR",
		Customer:  cashfree.Customer{CustomerID: "x", CustomerEmail: "New.Buyer@example.com", CustomerPhone: "9123456780", CustomerName: "New Buyer"},
		OrderTags: tags}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mock.Simulate(ctx, lost, cashfree.PaymentSuccess, 0); err != nil {
		t.Fatal(err)
	}
	rep, err := f.svc.Recover(ctx, since, false, "ops:test")
	if err != nil || rep.Recovered != 1 || rep.StubsCreated != 1 || rep.Transitioned != 1 || len(rep.Errors) != 0 {
		t.Fatalf("recover: %+v %v", rep, err)
	}
	o, err := f.svc.ByNo(ctx, lost)
	if err != nil || o.Status != StatusPaid || o.Source != SourceRecovered || o.Quantity != 2 || o.AttendeeNames[1] != "Ravi" {
		t.Fatalf("recovered order: %+v %v", o, err)
	}
	var u struct {
		Stub bool `bson:"stub"`
	}
	_ = f.d.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": o.UserID}).Decode(&u)
	if !u.Stub || f.count(t, db.CollTickets, bson.M{"orderId": o.ID}) != 2 {
		t.Fatal("stub user or tickets missing")
	}
	// Idempotent.
	rep2, err := f.svc.Recover(ctx, since, false, "ops:test")
	if err != nil || rep2.Recovered != 0 || rep2.Transitioned != 0 {
		t.Fatalf("second run: %+v %v", rep2, err)
	}
	f.doctorOK(t)
}
