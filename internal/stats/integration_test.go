package stats

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/adminusers"
	"gonext/internal/cashfree"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/doctor"
	"gonext/internal/events"
	"gonext/internal/migrate"
	"gonext/internal/orders"
	"gonext/internal/secure"
	"gonext/internal/tickets"
)

type fixture struct {
	c   *mongo.Client
	d   *mongo.Database
	ev  *events.Service
	ord *orders.Service
	tk  *tickets.Service
	svc *Service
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
	d := c.Database("it_stats_" + strings.ToLower(secure.RandomCrockford(6)))
	t.Cleanup(func() {
		_ = d.RunCommand(context.Background(), bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
		_ = d.Drop(context.Background())
		_ = c.Disconnect(context.Background())
	})
	if err := (&migrate.Runner{DB: d}).Up(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	const secret = "test-webhook-secret-0123456789"
	cfg := &config.Payments{CashfreeMode: "mock", CashfreeClientSecret: secret, Hold: 20 * time.Minute, HoldGrace: 5 * time.Minute,
		MaxActiveHolds: 1, OrgName: "Test Org"}
	ev := &events.Service{Client: c, D: d}
	keys := []config.SigningKey{{ID: "q1", Secret: []byte("qr-key-0123456789abcdef0123456789abcdef")}}
	return &fixture{c: c, d: d, ev: ev,
		ord: &orders.Service{Client: c, D: d, CF: &cashfree.Mock{D: d, Secret: secret}, Cfg: cfg, AppURL: "https://app.example", Secrets: []string{secret}},
		tk:  &tickets.Service{Client: c, D: d, Keys: keys, Events: ev},
		svc: &Service{D: d, Events: ev}}
}

func (f *fixture) user(t *testing.T, prefix string, extra bson.M) (bson.ObjectID, string) {
	t.Helper()
	id := bson.NewObjectID()
	email := prefix + strings.ToLower(secure.RandomCrockford(6)) + "@example.com"
	now := time.Now().UTC()
	doc := bson.M{"_id": id, "email": email, "name": "User " + prefix, "createdAt": now, "emailVerifiedAt": now,
		"tokenVersion": 0, "isSuperAdmin": false, "canCreateEvents": true, "disabled": false, "stub": false}
	for k, v := range extra {
		doc[k] = v
	}
	if _, err := f.d.Collection(db.CollUsers).InsertOne(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	return id, email
}

func opt(s string) events.Opt[string] { return events.Opt[string]{Set: true, V: s} }

func (f *fixture) event(t *testing.T, price int64) (*events.Event, events.Actor) {
	t.Helper()
	ctx := context.Background()
	uid, _ := f.user(t, "adm", nil)
	admin := events.Actor{UserID: uid}
	start := time.Now().UTC().Add(48 * time.Hour)
	e, err := f.ev.Create(ctx, admin, events.Input{
		Title: opt("Expo"), Timezone: opt("Asia/Kolkata"),
		StartsAt: opt(start.Format(events.LocalLayout)), EndsAt: opt(start.Add(3 * time.Hour).Format(events.LocalLayout)),
		Venue:       events.Opt[events.VenueInput]{Set: true, V: events.VenueInput{Name: "Hall"}},
		PricePaise:  events.Opt[int64]{Set: true, V: price},
		Capacity:    events.Opt[int]{Set: true, V: 20},
		MaxPerOrder: events.Opt[int]{Set: true, V: 4}, MaxPerUser: events.Opt[int]{Set: true, V: 6},
	})
	if err != nil {
		t.Fatal(err)
	}
	if e, _, err = f.ev.Publish(ctx, admin, e.ID); err != nil {
		t.Fatal(err)
	}
	return e, admin
}

type payload struct {
	N int `bson:"n"`
}

func TestIT_CacheStampedeGuard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	var calls atomic.Int64
	compute := func(context.Context) (*payload, error) {
		calls.Add(1)
		time.Sleep(200 * time.Millisecond) // a slow recompute
		return &payload{N: int(calls.Load())}, nil
	}
	// First read: nothing cached, so it computes.
	if v, m, err := Cached(ctx, f.d, "k", time.Minute, now, compute); err != nil || v.N != 1 || m.Stale {
		t.Fatalf("first: %+v %+v %v", v, m, err)
	}
	// Fresh: served from cache.
	if v, _, err := Cached(ctx, f.d, "k", time.Minute, now.Add(10*time.Second), compute); err != nil || v.N != 1 || calls.Load() != 1 {
		t.Fatalf("fresh read recomputed: %+v %v", v, err)
	}
	// Stale, ten readers at once: exactly one recomputes, the others get the stale value.
	later := now.Add(2 * time.Minute)
	var wg sync.WaitGroup
	var stale atomic.Int64
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, m, err := Cached(ctx, f.d, "k", time.Minute, later, compute)
			if err != nil {
				t.Error(err)
			}
			if m.Stale {
				stale.Add(1)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 2 || stale.Load() != 9 {
		t.Fatalf("recomputes %d (want 2 in total), stale readers %d (want 9)", calls.Load(), stale.Load())
	}
	if v, m, _ := Cached(ctx, f.d, "k", time.Minute, later.Add(time.Second), compute); v.N != 2 || m.Stale {
		t.Fatalf("after recompute: %+v %+v", v, m)
	}
	// A failed recompute releases the lease, so the next reader retries at once.
	boom := func(context.Context) (*payload, error) { return nil, errors.New("boom") }
	muchLater := later.Add(5 * time.Minute)
	if _, _, err := Cached(ctx, f.d, "k", time.Minute, muchLater, boom); err == nil {
		t.Fatal("error swallowed")
	}
	if v, m, err := Cached(ctx, f.d, "k", time.Minute, muchLater, compute); err != nil || m.Stale || v.N != 3 {
		t.Fatalf("retry after failure: %+v %+v %v", v, m, err)
	}
}

func TestIT_EventStatsOverviewRefunds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e, admin := f.event(t, 40000)
	_, other := f.event(t, 0)
	coordID, coordEmail := f.user(t, "crd", nil)
	if _, err := f.ev.AddMember(ctx, admin, e.ID, coordEmail, events.RoleCoordinator); err != nil {
		t.Fatal(err)
	}
	coord := events.Actor{UserID: coordID}

	paid, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "", orders.ManualInput{Email: "a@example.com", Name: "A", Quantity: 3, Payment: orders.ManualOffline})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "", orders.ManualInput{Email: "b@example.com", Name: "B", Quantity: 2, Payment: orders.ManualComplimentary}); err != nil {
		t.Fatal(err)
	}
	var ts []orders.Ticket
	cur, _ := f.d.Collection(db.CollTickets).Find(ctx, bson.M{"orderId": paid.ID})
	_ = cur.All(ctx, &ts)
	if _, err := f.tk.Void(ctx, admin, e.ID, ts[0].TicketNo, "Duplicate"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tk.CheckIn(ctx, coord, e.ID, ts[1].TicketNo); err != nil {
		t.Fatal(err)
	}

	st, meta, err := f.svc.EventStats(ctx, coord, e.ID) // coordinators see stats too
	if err != nil || meta.Stale {
		t.Fatalf("stats: %v %+v", err, meta)
	}
	today := time.Now().In(time.FixedZone("IST", 5*3600+1800)).Format("2006-01-02")
	switch {
	case st.Sold != 4 || st.Capacity != 20:
		t.Fatalf("sold %d / %d", st.Sold, st.Capacity)
	case st.RevenuePaise != 120000 || st.RefundDuePaise != 40000 || st.RefundOrders != 1:
		t.Fatalf("money: revenue %d, refund due %d over %d orders", st.RevenuePaise, st.RefundDuePaise, st.RefundOrders)
	case st.Tickets != TicketCounts{Valid: 3, CheckedIn: 1, Cancelled: 1}:
		t.Fatalf("tickets %+v", st.Tickets)
	case st.Orders["paid"] != 2 || st.TicketsBySrc["admin"] != 5:
		t.Fatalf("orders %v, by source %v", st.Orders, st.TicketsBySrc)
	case len(st.Daily) != 1 || st.Daily[0].Date != today || st.Daily[0].Tickets != 5 || st.Daily[0].RevenuePaise != 120000:
		t.Fatalf("daily %+v (today %s)", st.Daily, today)
	case len(st.Checkins) != 1 || st.Checkins[0].Count != 1:
		t.Fatalf("checkins %+v", st.Checkins)
	case st.Invoices["pending_number"] != 1:
		t.Fatalf("invoices %v", st.Invoices)
	}
	outsider, _ := f.user(t, "out", nil)
	if _, _, err := f.svc.EventStats(ctx, events.Actor{UserID: outsider}, e.ID); !errors.Is(err, events.ErrNotFound) {
		t.Fatalf("outsider stats: %v", err)
	}

	ov, _, err := f.svc.Overview(ctx, admin)
	if err != nil || len(ov.Events) != 1 || ov.Events[0].ID != e.ID.Hex() || ov.Totals.RevenuePaise != 120000 || ov.Totals.CheckedIn != 1 || ov.Platform != nil {
		t.Fatalf("admin overview: %+v %v", ov, err)
	}
	saID, _ := f.user(t, "sa", bson.M{"isSuperAdmin": true})
	sa, _, err := f.svc.Overview(ctx, events.Actor{UserID: saID, SuperAdmin: true})
	if err != nil || len(sa.Events) != 2 || sa.Platform == nil || sa.Platform.Events != 2 || sa.Platform.Published != 2 {
		t.Fatalf("super-admin overview: %+v %v", sa, err)
	}

	// Refunds due: the voided ticket's price, on the admin's events only.
	rs, err := f.svc.Refunds(ctx, admin)
	if err != nil || len(rs) != 1 || rs[0].OrderNo != paid.OrderNo || rs[0].DuePaise != 40000 || rs[0].RefundReason != orders.RefundTicketVoided {
		t.Fatalf("refunds: %+v %v", rs, err)
	}
	if rs, _ := f.svc.Refunds(ctx, coord); len(rs) != 0 {
		t.Fatal("coordinator sees refunds")
	}
	if rs, _ := f.svc.Refunds(ctx, other); len(rs) != 0 {
		t.Fatal("another event's admin sees refunds")
	}
}

func TestIT_UserDirectory(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for i := 0; i < 55; i++ {
		f.user(t, "u", nil)
	}
	f.user(t, "zed", bson.M{"name": "Zed (Ops)", "isSuperAdmin": true})
	f.user(t, "stub", bson.M{"stub": true})
	f.user(t, "off", bson.M{"disabled": true})

	page, next, err := adminusers.List(ctx, f.d, "", "", "")
	if err != nil || len(page) != 50 || next == "" {
		t.Fatalf("page 1: %d %q %v", len(page), next, err)
	}
	rest, next2, err := adminusers.List(ctx, f.d, "", "", next)
	if err != nil || len(rest) != 8 || next2 != "" || rest[0].ID == page[49].ID {
		t.Fatalf("page 2: %d %q %v", len(rest), next2, err)
	}
	for q, want := range map[string]int{"zed (ops)": 1, "ZED": 1, "@example.com": 58, ".*": 0} {
		if rows, _, _ := adminusers.List(ctx, f.d, q, "", ""); len(rows) != min(want, 50) {
			t.Errorf("search %q: %d, want %d", q, len(rows), want)
		}
	}
	for filter, want := range map[string]int{"superadmin": 1, "stub": 1, "disabled": 1} {
		if rows, _, _ := adminusers.List(ctx, f.d, "", filter, ""); len(rows) != want {
			t.Errorf("filter %s: %d", filter, len(rows))
		}
	}
}

func TestIT_DoctorCatchesDamage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e, admin := f.event(t, 0)
	o, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "", orders.ManualInput{Email: "a@example.com", Name: "A", Quantity: 1, Payment: orders.ManualComplimentary})
	if err != nil {
		t.Fatal(err)
	}
	failing := func() map[string]bool {
		out := map[string]bool{}
		for _, r := range doctor.Run(ctx, f.d, doctor.Options{Restored: true}) {
			if r.Err != nil && r.Name != "schema_version" {
				out[r.Name] = true
			}
		}
		return out
	}
	if bad := failing(); len(bad) != 0 {
		t.Fatalf("clean database fails: %v", bad)
	}
	now := time.Now().UTC()
	// An orphan ticket, a checked-in ticket without a time, an unexplained refund flag and a
	// failed job.
	if _, err := f.d.Collection(db.CollTickets).InsertOne(ctx, bson.M{"ticketNo": "T" + secure.RandomCrockford(12), "orderId": bson.NewObjectID(),
		"seq": 1, "eventId": e.ID, "userId": bson.NewObjectID(), "attendeeName": "Ghost", "qrSecret": "x", "status": "valid", "createdAt": now}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Collection(db.CollTickets).UpdateOne(ctx, bson.M{"orderId": o.ID}, bson.M{"$set": bson.M{"status": "checked_in"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Collection(db.CollOrders).UpdateOne(ctx, bson.M{"_id": o.ID}, bson.M{"$set": bson.M{"needsRefund": true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Collection(db.CollJobs).InsertOne(ctx, bson.M{"kind": "notify_event_changed", "status": "failed", "payload": bson.M{"eventId": e.ID},
		"attempts": 5, "lastError": "smtp down", "createdAt": now, "updatedAt": now}); err != nil {
		t.Fatal(err)
	}
	bad := failing()
	for _, want := range []string{"records_orphans", "ticket_states", "refund_flags", "no_failed_jobs"} {
		if !bad[want] {
			t.Errorf("doctor missed %s (failing: %v)", want, bad)
		}
	}
	lite := map[string]bool{}
	for _, r := range doctor.Run(ctx, f.d, doctor.Options{Lite: true}) {
		lite[r.Name] = true
	}
	if !lite["ticket_states"] || !lite["no_failed_jobs"] || lite["records_orphans"] {
		t.Fatalf("lite subset: %v", lite)
	}
}
