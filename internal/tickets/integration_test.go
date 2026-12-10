package tickets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/cashfree"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/doctor"
	"gonext/internal/events"
	"gonext/internal/migrate"
	"gonext/internal/orders"
	"gonext/internal/secure"
)

type fixture struct {
	d   *mongo.Database
	ev  *events.Service
	ord *orders.Service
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
	d := c.Database("it_tickets_" + strings.ToLower(secure.RandomCrockford(6)))
	t.Cleanup(func() {
		_ = d.RunCommand(context.Background(), bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
		_ = d.Drop(context.Background())
		_ = c.Disconnect(context.Background())
	})
	if err := (&migrate.Runner{DB: d}).Up(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	const secret = "test-webhook-secret-0123456789"
	ev := &events.Service{Client: c, D: d}
	cfg := &config.Payments{CashfreeMode: "mock", CashfreeClientSecret: secret, Hold: 20 * time.Minute, HoldGrace: 5 * time.Minute,
		MaxActiveHolds: 1, OrgName: "Test Org"}
	ord := &orders.Service{Client: c, D: d, CF: &cashfree.Mock{D: d, Secret: secret}, Cfg: cfg, AppURL: "https://app.example", Secrets: []string{secret}}
	events.CancelPendingOrders = ord.CancelEventOrders
	t.Cleanup(func() { events.CancelPendingOrders = nil })
	return &fixture{d: d, ev: ev, ord: ord, svc: &Service{Client: c, D: d, Keys: testKeys, Events: ev}}
}

func (f *fixture) user(t *testing.T, prefix string) (bson.ObjectID, string) {
	t.Helper()
	id := bson.NewObjectID()
	email := prefix + strings.ToLower(secure.RandomCrockford(6)) + "@example.com"
	now := time.Now().UTC()
	if _, err := f.d.Collection(db.CollUsers).InsertOne(context.Background(), bson.M{
		"_id": id, "email": email, "name": "User " + prefix, "phone": "+919876543210", "createdAt": now, "emailVerifiedAt": now,
		"tokenVersion": 0, "isSuperAdmin": false, "canCreateEvents": true, "disabled": false, "stub": false,
	}); err != nil {
		t.Fatal(err)
	}
	return id, email
}

func opt(s string) events.Opt[string] { return events.Opt[string]{Set: true, V: s} }

// event creates and publishes a free event; the returned actor is its admin.
func (f *fixture) event(t *testing.T) (*events.Event, events.Actor) {
	t.Helper()
	ctx := context.Background()
	uid, _ := f.user(t, "adm")
	admin := events.Actor{UserID: uid}
	start := time.Now().UTC().Add(48 * time.Hour)
	e, err := f.ev.Create(ctx, admin, events.Input{
		Title: opt("Meetup"), Timezone: opt("UTC"),
		StartsAt: opt(start.Format(events.LocalLayout)), EndsAt: opt(start.Add(2 * time.Hour).Format(events.LocalLayout)),
		Venue:       events.Opt[events.VenueInput]{Set: true, V: events.VenueInput{Name: "Hall"}},
		OnlineURL:   opt("https://meet.example/secret-room"),
		PricePaise:  events.Opt[int64]{Set: true, V: 0},
		Capacity:    events.Opt[int]{Set: true, V: 50},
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

// register gets q free tickets for uid and returns them in order.
func (f *fixture) register(t *testing.T, uid bson.ObjectID, e *events.Event, names ...string) []orders.Ticket {
	t.Helper()
	ctx := context.Background()
	o, err := f.ord.Create(ctx, uid, "k-"+secure.RandomToken(8), orders.CreateInput{EventID: e.ID.Hex(), Quantity: len(names), AttendeeNames: names})
	if err != nil || o.Status != orders.StatusPaid {
		t.Fatalf("register: %+v %v", o, err)
	}
	var ts []orders.Ticket
	cur, err := f.d.Collection(db.CollTickets).Find(ctx, bson.M{"orderId": o.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := cur.All(ctx, &ts); err != nil || len(ts) != len(names) {
		t.Fatalf("tickets: %d %v", len(ts), err)
	}
	return ts
}

func TestIT_HolderAccess(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e, _ := f.event(t)
	buyer, _ := f.user(t, "buy")
	other, _ := f.user(t, "oth")
	ts := f.register(t, buyer, e, "Asha", "आशा")

	mine, err := f.svc.Mine(ctx, buyer)
	if err != nil || len(mine) != 2 || mine[0].Event == nil || mine[0].Event.OnlineURL != "" {
		t.Fatalf("mine: %+v %v (the list must not carry the online link)", mine, err)
	}
	v, err := f.svc.Get(ctx, buyer, ts[0].TicketNo)
	if err != nil || !v.Usable || v.Event.OnlineURL != "https://meet.example/secret-room" {
		t.Fatalf("holder view: %+v %v", v, err)
	}
	// Someone else's ticket is indistinguishable from a missing one.
	for _, no := range []string{ts[0].TicketNo, "T0000000000AA", "not-a-ticket"} {
		if _, err := f.svc.Get(ctx, other, no); !errors.Is(err, ErrNotFound) {
			t.Fatalf("other user %s: %v", no, err)
		}
		if _, _, err := f.svc.EntryTicket(ctx, other, no); !errors.Is(err, ErrNotFound) {
			t.Fatalf("other user entry %s: %v", no, err)
		}
	}
	tk, ev, err := f.svc.EntryTicket(ctx, buyer, ts[1].TicketNo)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := ParseScan(f.svc.QRPayload(tk)); !ok || !s.Valid(testKeys, tk.QRSecret) {
		t.Fatal("issued QR payload does not verify")
	}
	png, err := f.svc.QRPNG(tk, 256)
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatalf("qr png: %v", err)
	}
	b, err := f.svc.PDF(tk, ev, "Test Org")
	if err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) || !bytes.Contains(b, []byte("/Subtype /Image")) {
		t.Fatalf("pdf: %v", err)
	}
	// A cancelled ticket loses its QR code, PDF and link but stays visible to its holder.
	if _, err := f.d.Collection(db.CollTickets).UpdateOne(ctx, bson.M{"_id": ts[1].ID},
		bson.M{"$set": bson.M{"status": StatusCancelled, "cancelSource": "admin_void", "cancelledAt": time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.EntryTicket(ctx, buyer, ts[1].TicketNo); !errors.Is(err, ErrNoEntry) {
		t.Fatalf("cancelled ticket entry: %v", err)
	}
	if v, err := f.svc.Get(ctx, buyer, ts[1].TicketNo); err != nil || v.Usable || v.Event.OnlineURL != "" {
		t.Fatalf("cancelled ticket view: %+v %v", v, err)
	}
}

func TestIT_ConcurrentScansRecordOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e, admin := f.event(t)
	buyer, _ := f.user(t, "buy")
	tk := f.register(t, buyer, e, "Ravi")[0]
	code := SignQR(testKeys, tk.TicketNo, tk.QRSecret)

	var wg sync.WaitGroup
	results := make(chan string, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := f.svc.CheckIn(ctx, admin, e.ID, code)
			if err != nil {
				t.Error(err)
				return
			}
			results <- r.Result
		}()
	}
	wg.Wait()
	close(results)
	n := map[string]int{}
	for r := range results {
		n[r]++
	}
	if n[ResultCheckedIn] != 1 || n[ResultAlreadyCheckedIn] != 9 {
		t.Fatalf("outcomes: %v", n)
	}
	if c, _ := f.d.Collection(db.CollAuditLogs).CountDocuments(ctx, bson.M{"action": "ticket_checkin", "targetId": tk.ID}); c != 1 {
		t.Fatalf("%d audit rows", c)
	}
	r, err := f.svc.CheckIn(ctx, admin, e.ID, code)
	if err != nil || r.Result != ResultAlreadyCheckedIn || r.Ticket.CheckedInBy != "User adm" || r.Ticket.CheckedInAt == nil || r.Counts.CheckedIn != 1 {
		t.Fatalf("repeat scan: %+v %v", r, err)
	}
	// Check-in never changes seat counts, so doctor stays clean.
	for _, r := range doctor.Run(ctx, f.d, doctor.Options{Restored: true}) {
		if r.Err != nil && r.Name != "schema_version" {
			t.Errorf("doctor %s: %v", r.Name, r.Err)
		}
	}
}

func TestIT_CheckinOutcomesAndPermissions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e, admin := f.event(t)
	e2, admin2 := f.event(t)
	buyer, _ := f.user(t, "buy")
	ts := f.register(t, buyer, e, "Asha", "Ravi", "Meena")
	other := f.register(t, buyer, e2, "Kiran")[0]
	code := func(tk orders.Ticket) string { return SignQR(testKeys, tk.TicketNo, tk.QRSecret) }
	scan := func(a events.Actor, ev *events.Event, raw, want string) *CheckinResult {
		t.Helper()
		r, err := f.svc.CheckIn(ctx, a, ev.ID, raw)
		if err != nil || r.Result != want {
			t.Fatalf("scan %q: got %+v %v, want %s", raw, r, err, want)
		}
		return r
	}

	// Garbage, unknown and forged codes are all "invalid", with nothing revealed.
	scan(admin, e, "hello", ResultInvalid)
	scan(admin, e, SignQR(testKeys, "T0000000000AA", "x"), ResultInvalid)
	if r := scan(admin, e, SignQR(testKeys, ts[0].TicketNo, "guessed-secret"), ResultInvalid); r.Ticket != nil {
		t.Fatal("a forged scan revealed the ticket")
	}
	// A genuine code for another event is flagged; a typed number for one is just unknown.
	if r := scan(admin, e, code(other), ResultWrongEvent); r.Ticket != nil {
		t.Fatal("wrong-event scan revealed the other event's attendee")
	}
	scan(admin, e, other.TicketNo, ResultInvalid)

	// Coordinators run the door too; outsiders get 404.
	coordID, coordEmail := f.user(t, "crd")
	if _, err := f.ev.AddMember(ctx, admin, e.ID, coordEmail, events.RoleCoordinator); err != nil {
		t.Fatal(err)
	}
	coord := events.Actor{UserID: coordID}
	r := scan(coord, e, code(ts[0]), ResultCheckedIn)
	if r.Ticket.AttendeeName != "Asha" || r.Counts.CheckedIn != 1 || r.Counts.Valid != 2 {
		t.Fatalf("coordinator scan: %+v", r)
	}
	if _, err := f.svc.CheckIn(ctx, admin2, e.ID, code(ts[1])); !errors.Is(err, events.ErrNotFound) {
		t.Fatalf("admin of another event: %v", err)
	}
	if _, err := f.svc.Attendees(ctx, events.Actor{UserID: buyer}, e.ID, "", ""); !errors.Is(err, events.ErrNotFound) {
		t.Fatalf("attendee as team: %v", err)
	}
	// Typed ticket number (lower case, spaces) works for the right event.
	scan(admin, e, strings.ToLower(ts[1].TicketNo[:6])+" "+strings.ToLower(ts[1].TicketNo[6:]), ResultCheckedIn)

	// Undo puts the ticket back; a second undo is refused.
	u, err := f.svc.Undo(ctx, coord, e.ID, ts[1].TicketNo)
	if err != nil || u.Ticket.Status != StatusValid || u.Ticket.CheckedInAt != nil || u.Counts.CheckedIn != 1 {
		t.Fatalf("undo: %+v %v", u, err)
	}
	if _, err := f.svc.Undo(ctx, coord, e.ID, ts[1].TicketNo); !errors.Is(err, ErrNotCheckedIn) {
		t.Fatalf("second undo: %v", err)
	}
	if _, err := f.svc.Undo(ctx, admin, e.ID, other.TicketNo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("undo of another event's ticket: %v", err)
	}
	scan(admin, e, code(ts[1]), ResultCheckedIn)

	// Voided tickets are refused at the door.
	if _, err := f.d.Collection(db.CollTickets).UpdateOne(ctx, bson.M{"_id": ts[2].ID},
		bson.M{"$set": bson.M{"status": StatusCancelled, "cancelSource": "admin_void", "cancelledAt": time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if r := scan(admin, e, code(ts[2]), ResultCancelled); r.Ticket.CancelSource != "admin_void" {
		t.Fatalf("cancelled scan: %+v", r.Ticket)
	}

	// Attendee list: search by name or ticket number prefix, filter by status.
	list, err := f.svc.Attendees(ctx, coord, e.ID, "ash", "")
	if err != nil || len(list.Tickets) != 1 || list.Tickets[0].BuyerEmail == "" || list.Counts.CheckedIn != 2 || list.Counts.Cancelled != 1 {
		t.Fatalf("search: %+v %v", list, err)
	}
	if list, _ := f.svc.Attendees(ctx, coord, e.ID, strings.ToLower(ts[2].TicketNo[:8]), ""); len(list.Tickets) != 1 {
		t.Fatal("ticket number search")
	}
	if list, _ := f.svc.Attendees(ctx, coord, e.ID, "", StatusCheckedIn); len(list.Tickets) != 2 {
		t.Fatal("status filter")
	}
	if list, _ := f.svc.Attendees(ctx, coord, e.ID, ".*", ""); len(list.Tickets) != 0 {
		t.Fatal("search text must be literal, not a pattern")
	}

	// Cancelling the event closes the door.
	if _, _, err := f.ev.Cancel(ctx, admin, e.ID, "Venue flooded"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CheckIn(ctx, admin, e.ID, code(ts[0])); !errors.Is(err, ErrEventNotActive) {
		t.Fatalf("check-in on cancelled event: %v", err)
	}
}
