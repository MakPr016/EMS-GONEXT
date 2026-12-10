package invoices

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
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
	"gonext/internal/exports"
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
	d := c.Database("it_invoices_" + strings.ToLower(secure.RandomCrockford(6)))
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
		MaxActiveHolds: 1, GSTPercent: 18, OrgName: "Test Org", OrgGSTIN: "29ABCDE1234F1Z5"}
	ev := &events.Service{Client: c, D: d}
	ord := &orders.Service{Client: c, D: d, CF: &cashfree.Mock{D: d, Secret: secret}, Cfg: cfg, AppURL: "https://app.example", Secrets: []string{secret}}
	keys := []config.SigningKey{{ID: "q1", Secret: []byte("qr-key-0123456789abcdef0123456789abcdef")}}
	return &fixture{c: c, d: d, ev: ev, ord: ord,
		tk:  &tickets.Service{Client: c, D: d, Keys: keys, Events: ev},
		svc: &Service{Client: c, D: d, Payments: cfg, Events: ev}}
}

func (f *fixture) user(t *testing.T, prefix string) (bson.ObjectID, string) {
	t.Helper()
	id := bson.NewObjectID()
	email := prefix + strings.ToLower(secure.RandomCrockford(6)) + "@example.com"
	now := time.Now().UTC()
	if _, err := f.d.Collection(db.CollUsers).InsertOne(context.Background(), bson.M{
		"_id": id, "email": email, "name": "User " + prefix, "createdAt": now, "emailVerifiedAt": now,
		"tokenVersion": 0, "isSuperAdmin": false, "canCreateEvents": true, "disabled": false, "stub": false,
	}); err != nil {
		t.Fatal(err)
	}
	return id, email
}

func opt(s string) events.Opt[string] { return events.Opt[string]{Set: true, V: s} }

func (f *fixture) event(t *testing.T, price int64, capacity int) (*events.Event, events.Actor) {
	t.Helper()
	ctx := context.Background()
	uid, _ := f.user(t, "adm")
	admin := events.Actor{UserID: uid}
	start := time.Now().UTC().Add(72 * time.Hour)
	e, err := f.ev.Create(ctx, admin, events.Input{
		Title: opt("Gala"), Timezone: opt("Asia/Kolkata"),
		StartsAt: opt(start.Format(events.LocalLayout)), EndsAt: opt(start.Add(3 * time.Hour).Format(events.LocalLayout)),
		Venue:       events.Opt[events.VenueInput]{Set: true, V: events.VenueInput{Name: "Hall"}},
		PricePaise:  events.Opt[int64]{Set: true, V: price},
		Capacity:    events.Opt[int]{Set: true, V: capacity},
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

// doctorClean runs every doctor check; skip names checks a test deliberately can't satisfy.
func (f *fixture) doctorClean(t *testing.T, skip ...string) {
	t.Helper()
	skipped := map[string]bool{"schema_version": true}
	for _, s := range skip {
		skipped[s] = true
	}
	for _, r := range doctor.Run(context.Background(), f.d, doctor.Options{Restored: true}) {
		if r.Err != nil && !skipped[r.Name] {
			t.Errorf("doctor %s: %v", r.Name, r.Err)
		}
	}
}

// pending inserts an unnumbered invoice paid at the given time.
func (f *fixture) pending(t *testing.T, paidAt time.Time) bson.ObjectID {
	t.Helper()
	id := bson.NewObjectID()
	if _, err := f.d.Collection(db.CollInvoices).InsertOne(context.Background(), bson.M{
		"_id": id, "status": StatusPending, "paidAt": paidAt, "orderId": bson.NewObjectID(), "orderNo": "ORD_TEST",
		"eventId": bson.NewObjectID(), "userId": bson.NewObjectID(),
		"snapshot": bson.M{"buyer": bson.M{"name": "B", "email": "b@example.com"}, "event": bson.M{"title": "T"}},
		"lines":    bson.A{}, "totals": bson.M{"totalPaise": int64(100)}, "createdAt": paidAt,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) number(t *testing.T, id bson.ObjectID) string {
	t.Helper()
	var inv Invoice
	if err := f.d.Collection(db.CollInvoices).FindOne(context.Background(), bson.M{"_id": id}).Decode(&inv); err != nil {
		t.Fatal(err)
	}
	if inv.InvoiceNo == nil {
		return ""
	}
	return *inv.InvoiceNo
}

func TestIT_NumberingOrderWindowAndFY(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ist := time.FixedZone("IST", 5*3600+1800)
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, ist)
	// Inserted out of order on purpose: numbers must follow paidAt, per FY.
	late := f.pending(t, time.Date(2026, 4, 1, 0, 1, 0, 0, ist))      // FY 2026-27
	early := f.pending(t, time.Date(2026, 3, 31, 23, 59, 0, 0, ist))  // FY 2025-26
	earlier := f.pending(t, time.Date(2026, 3, 31, 10, 0, 0, 0, ist)) // FY 2025-26
	mid := f.pending(t, time.Date(2026, 4, 1, 9, 0, 0, 0, ist))       // FY 2026-27
	inWindow := f.pending(t, now.Add(-30*time.Second))                // too recent
	reissue := f.pending(t, time.Date(2026, 3, 31, 9, 0, 0, 0, ist))  // paid in 2025-26 …
	fy := "2026-27"                                                   // … but reissued in 2026-27
	if _, err := f.d.Collection(db.CollInvoices).UpdateOne(ctx, bson.M{"_id": reissue}, bson.M{"$set": bson.M{"fy": fy}}); err != nil {
		t.Fatal(err)
	}
	n, remaining, err := AssignNumbers(ctx, f.c, f.d, now)
	if err != nil || n != 5 || remaining != 0 {
		t.Fatalf("assign: %d %d %v", n, remaining, err)
	}
	want := map[bson.ObjectID]string{
		earlier: "INV/2025-26/000001", early: "INV/2025-26/000002",
		reissue: "INV/2026-27/000001", late: "INV/2026-27/000002", mid: "INV/2026-27/000003", inWindow: "",
	}
	for id, w := range want {
		if got := f.number(t, id); got != w {
			t.Errorf("invoice %s: %q, want %q", id.Hex(), got, w)
		}
	}
	// The settle window passes: the recent one is numbered next. A second run is a no-op.
	if n, _, err := AssignNumbers(ctx, f.c, f.d, now.Add(3*time.Minute)); err != nil || n != 1 || f.number(t, inWindow) != "INV/2026-27/000004" {
		t.Fatalf("after window: %d %v %q", n, err, f.number(t, inWindow))
	}
	if n, _, _ := AssignNumbers(ctx, f.c, f.d, now.Add(3*time.Minute)); n != 0 {
		t.Fatalf("re-run numbered %d", n)
	}
	if c, _ := f.d.Collection(db.CollOutbox).CountDocuments(ctx, bson.M{"kind": "invoice_ready"}); c != 6 {
		t.Fatalf("%d invoice_ready emails", c)
	}
	f.doctorClean(t, "records_orphans") // stand-in invoices have no orders
}

func TestIT_ConcurrentNumberingStaysContiguous(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 120; i++ {
		f.pending(t, base.Add(time.Duration(i)*time.Second))
	}
	// Two runners at once (the cron lease normally prevents this): each batch is a transaction
	// with conditional updates, so a clash aborts and consumes no numbers.
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = AssignNumbers(ctx, f.c, f.d, time.Now())
		}()
	}
	wg.Wait()
	if _, remaining, err := AssignNumbers(ctx, f.c, f.d, time.Now()); err != nil || remaining != 0 {
		t.Fatalf("final run: %d %v", remaining, err)
	}
	if n, _ := f.d.Collection(db.CollInvoices).CountDocuments(ctx, bson.M{"status": StatusIssued}); n != 120 {
		t.Fatalf("%d issued", n)
	}
	f.doctorClean(t, "records_orphans") // stand-in invoices have no orders
}

func TestIT_ManualIssueInvoiceRegenerateAndExports(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e, admin := f.event(t, 50000, 5)
	coordID, coordEmail := f.user(t, "crd")
	if _, err := f.ev.AddMember(ctx, admin, e.ID, coordEmail, events.RoleCoordinator); err != nil {
		t.Fatal(err)
	}
	coord := events.Actor{UserID: coordID}
	outsider, _ := f.user(t, "out")

	// Only admins issue tickets.
	in := orders.ManualInput{Email: "New.Guest@Example.com", Name: "=cmd|' /C calc'!A0", Quantity: 2, Payment: orders.ManualOffline,
		AttendeeNames: []string{"Guest One", "Guest Two"}}
	if _, err := f.ord.IssueManual(ctx, f.ev, coord, e.ID, "", in); !errors.Is(err, orders.ErrAdminsOnly) {
		t.Fatalf("coordinator issue: %v", err)
	}
	if _, err := f.ord.IssueManual(ctx, f.ev, events.Actor{UserID: outsider}, e.ID, "", in); !errors.Is(err, events.ErrNotFound) {
		t.Fatalf("outsider issue: %v", err)
	}
	paid, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "k1", in)
	if err != nil || paid.Status != orders.StatusPaid || paid.AmountPaise != 100000 {
		t.Fatalf("offline issue: %+v %v", paid, err)
	}
	if again, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "k1", in); err != nil || again.OrderNo != paid.OrderNo {
		t.Fatalf("idempotent replay: %+v %v", again, err)
	}
	var stub struct {
		Stub bool `bson:"stub"`
	}
	if err := f.d.Collection(db.CollUsers).FindOne(ctx, bson.M{"email": "new.guest@example.com"}).Decode(&stub); err != nil || !stub.Stub {
		t.Fatalf("stub user: %+v %v", stub, err)
	}
	comp, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "", orders.ManualInput{Email: coordEmail, Name: "Crew", Quantity: 2, Payment: orders.ManualComplimentary})
	if err != nil || comp.AmountPaise != 0 {
		t.Fatalf("complimentary: %+v %v", comp, err)
	}
	if _, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "", orders.ManualInput{Email: coordEmail, Name: "Crew", Quantity: 2, Payment: orders.ManualComplimentary}); !errors.Is(err, orders.ErrSoldOut) {
		t.Fatalf("capacity: %v", err)
	}
	// Offline-paid gets an invoice; complimentary doesn't (INVOICE_COMPLIMENTARY is off).
	if n, _ := f.d.Collection(db.CollInvoices).CountDocuments(ctx, bson.M{"orderNo": comp.OrderNo}); n != 0 {
		t.Fatal("complimentary order got an invoice")
	}
	var buyer struct {
		ID bson.ObjectID `bson:"_id"`
	}
	_ = f.d.Collection(db.CollUsers).FindOne(ctx, bson.M{"email": "new.guest@example.com"}).Decode(&buyer)
	if _, err := f.svc.OwnerInvoice(ctx, buyer.ID, paid.OrderNo); !errors.Is(err, ErrPending) {
		t.Fatalf("before numbering: %v", err)
	}
	if _, err := f.svc.OwnerInvoice(ctx, outsider, paid.OrderNo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider invoice: %v", err)
	}
	if _, _, err := AssignNumbers(ctx, f.c, f.d, time.Now().Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	inv, err := f.svc.OwnerInvoice(ctx, buyer.ID, paid.OrderNo)
	if err != nil || inv.InvoiceNo == nil || inv.Totals.GSTPaise != 100000-84746 || inv.Totals.TaxablePaise != 84746 {
		t.Fatalf("issued invoice: %+v %v", inv, err)
	}
	first := *inv.InvoiceNo

	// Regenerate: admins only; old is voided, the new one waits for a number in the reissue FY.
	rin := RegenerateInput{Reason: "Buyer asked for their GSTIN", BuyerGSTIN: "29abcde1234f1z5"}
	if _, err := f.svc.Regenerate(ctx, coord, paid.OrderNo, rin); !errors.Is(err, ErrAdminsOnly) {
		t.Fatalf("coordinator regenerate: %v", err)
	}
	var ve *ValidationError
	if _, err := f.svc.Regenerate(ctx, admin, paid.OrderNo, RegenerateInput{Reason: "x", BuyerGSTIN: "NOTAGSTIN"}); !errors.As(err, &ve) {
		t.Fatalf("bad GSTIN: %v", err)
	}
	next, err := f.svc.Regenerate(ctx, admin, paid.OrderNo, rin)
	if err != nil || next.Status != StatusPending || next.Replaces == nil || *next.Replaces != inv.ID || next.FY == nil || *next.FY != FY(time.Now()) ||
		next.OriginalFY == nil || next.Snapshot.Buyer.GSTIN != "29ABCDE1234F1Z5" {
		t.Fatalf("regenerate: %+v %v", next, err)
	}
	if _, err := f.svc.OwnerInvoice(ctx, buyer.ID, paid.OrderNo); !errors.Is(err, ErrPending) {
		t.Fatalf("after regenerate: %v", err)
	}
	if _, _, err := AssignNumbers(ctx, f.c, f.d, time.Now().Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	inv2, err := f.svc.TeamInvoice(ctx, admin, paid.OrderNo)
	if err != nil || inv2.InvoiceNo == nil || *inv2.InvoiceNo == first {
		t.Fatalf("reissued: %+v %v", inv2, err)
	}
	if b, err := InvoicePDF(inv2); err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) || inv2.Snapshot.Buyer.GSTIN != "29ABCDE1234F1Z5" {
		t.Fatalf("reissued pdf: %v", err)
	}

	// Void one offline-paid ticket: seat freed, the order flagged for that ticket's refund.
	var ts []orders.Ticket
	cur, _ := f.d.Collection(db.CollTickets).Find(ctx, bson.M{"orderId": paid.ID})
	_ = cur.All(ctx, &ts)
	if _, err := f.tk.Void(ctx, coord, e.ID, ts[0].TicketNo, "Duplicate"); !errors.Is(err, tickets.ErrAdminsOnly) {
		t.Fatalf("coordinator void: %v", err)
	}
	if _, err := f.tk.Void(ctx, admin, e.ID, ts[0].TicketNo, " "); !errors.Is(err, tickets.ErrReasonRequired) {
		t.Fatalf("void without reason: %v", err)
	}
	vt, err := f.tk.Void(ctx, admin, e.ID, ts[0].TicketNo, "Duplicate booking")
	if err != nil || vt.Status != tickets.StatusCancelled || vt.CancelSource != "admin_void" {
		t.Fatalf("void: %+v %v", vt, err)
	}
	if _, err := f.tk.Void(ctx, admin, e.ID, ts[0].TicketNo, "again"); !errors.Is(err, tickets.ErrAlreadyCancelled) {
		t.Fatalf("second void: %v", err)
	}
	var o bson.M
	_ = f.d.Collection(db.CollOrders).FindOne(ctx, bson.M{"_id": paid.ID}).Decode(&o)
	if o["needsRefund"] != true || o["refundReason"] != orders.RefundTicketVoided || o["refundPaise"] != int64(50000) {
		t.Fatalf("order after void: needsRefund=%v reason=%v refund=%v", o["needsRefund"], o["refundReason"], o["refundPaise"])
	}
	var ev events.Event
	_ = f.d.Collection(db.CollEvents).FindOne(ctx, bson.M{"_id": e.ID}).Decode(&ev)
	if ev.SoldCount != 3 {
		t.Fatalf("soldCount %d after void, want 3", ev.SoldCount)
	}
	if n, _ := f.d.Collection(db.CollOutbox).CountDocuments(ctx, bson.M{"kind": "ticket_voided"}); n != 1 {
		t.Fatalf("%d void emails", n)
	}
	// The freed seat can be issued again.
	if _, err := f.ord.IssueManual(ctx, f.ev, admin, e.ID, "", orders.ManualInput{Email: coordEmail, Name: "Crew", Quantity: 1, Payment: orders.ManualComplimentary}); err != nil {
		t.Fatalf("reuse freed seat: %v", err)
	}

	// Exports: formula-looking names are neutralised; the archive has every file.
	var buf bytes.Buffer
	if err := exports.WriteCSV(ctx, f.d, e.ID, "orders", &buf); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil || len(rows) != 4 {
		t.Fatalf("orders csv: %d rows %v", len(rows), err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	found := false
	for _, r := range rows[1:] {
		if r[col["order_no"]] == paid.OrderNo {
			found = true
			if r[col["buyer_name"]] != "'=cmd|' /C calc'!A0" || r[col["refund_due_inr"]] != "500.00" || r[col["invoice_no"]] != *inv2.InvoiceNo || r[col["amount_inr"]] != "1000.00" {
				t.Fatalf("orders row: %v", r)
			}
		}
	}
	if !found {
		t.Fatal("paid order missing from export")
	}
	buf.Reset()
	if err := exports.WriteArchive(ctx, f.d, []events.Event{ev}, &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, zf := range zr.File {
		names = append(names, zf.Name)
	}
	if strings.Join(names, ",") != ev.Slug+"/event.json,"+ev.Slug+"/orders.csv,"+ev.Slug+"/tickets.csv,"+ev.Slug+"/invoices.csv,"+ev.Slug+"/receipts.csv" {
		t.Fatalf("archive files: %v", names)
	}
	if evs, err := exports.AdminEvents(ctx, f.d, coord); err != nil || len(evs) != 0 {
		t.Fatalf("coordinator admin events: %d %v", len(evs), err)
	}
	f.doctorClean(t)
}
