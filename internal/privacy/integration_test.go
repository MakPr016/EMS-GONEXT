package privacy

import (
	"context"
	"errors"
	"os"
	"strings"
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
	c, err := db.Connect(uri, 20)
	if err != nil {
		t.Fatal(err)
	}
	d := c.Database("it_privacy_" + strings.ToLower(secure.RandomCrockford(6)))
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
	return &fixture{d: d, ev: ev,
		ord: &orders.Service{Client: c, D: d, CF: &cashfree.Mock{D: d, Secret: secret}, Cfg: cfg, AppURL: "https://app.example", Secrets: []string{secret}},
		svc: &Service{D: d, Client: c, Events: ev}}
}

func (f *fixture) user(t *testing.T, prefix string, extra bson.M) (bson.ObjectID, string) {
	t.Helper()
	id := bson.NewObjectID()
	email := prefix + strings.ToLower(secure.RandomCrockford(6)) + "@example.com"
	now := time.Now().UTC()
	doc := bson.M{"_id": id, "email": email, "name": "User " + prefix, "phone": "+919876543210", "passwordHash": "$2a$12$x",
		"createdAt": now, "emailVerifiedAt": now, "tokenVersion": 0, "isSuperAdmin": false, "canCreateEvents": true,
		"disabled": false, "stub": false}
	for k, v := range extra {
		doc[k] = v
	}
	if _, err := f.d.Collection(db.CollUsers).InsertOne(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	return id, email
}

func opt(s string) events.Opt[string] { return events.Opt[string]{Set: true, V: s} }

func (f *fixture) event(t *testing.T, admin events.Actor, price int64) *events.Event {
	t.Helper()
	ctx := context.Background()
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
	return e
}

func (f *fixture) sold(t *testing.T, id bson.ObjectID) int {
	var e events.Event
	if err := f.d.Collection(db.CollEvents).FindOne(context.Background(), bson.M{"_id": id}).Decode(&e); err != nil {
		t.Fatal(err)
	}
	return e.SoldCount
}

func TestIT_DeleteAccount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	aID, aEmail := f.user(t, "adm", nil)
	admin := events.Actor{UserID: aID}
	uID, uEmail := f.user(t, "usr", nil)
	me := events.Actor{UserID: uID}

	paidEvent := f.event(t, admin, 50000)
	if _, err := f.ord.IssueManual(ctx, f.ev, admin, paidEvent.ID, "", orders.ManualInput{Email: uEmail, Name: "Usr", Quantity: 2, Payment: orders.ManualOffline}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ev.AddMember(ctx, admin, paidEvent.ID, uEmail, events.RoleCoordinator); err != nil {
		t.Fatal(err)
	}
	own := f.event(t, me, 0) // the user is its only admin
	session := bson.NewObjectID()
	if _, err := f.d.Collection(db.CollSessions).InsertOne(ctx, bson.M{"_id": session, "userId": uID, "kind": "refresh",
		"tokenHash": secure.RandomToken(16), "expiresAt": time.Now().Add(time.Hour), "createdAt": time.Now()}); err != nil {
		t.Fatal(err)
	}
	soldBefore := f.sold(t, paidEvent.ID)

	pv, err := f.svc.Preview(ctx, uID)
	if err != nil {
		t.Fatal(err)
	}
	if pv.CanDelete || len(pv.SoleAdminOf) != 1 || pv.SoleAdminOf[0].ID != own.ID.Hex() || pv.UpcomingTickets != 2 || pv.RefundTickets != 2 {
		t.Fatalf("preview %+v", pv)
	}
	if _, err := f.svc.Delete(ctx, uID, "203.0.113.9"); !errors.Is(err, ErrSoleAdmin) {
		t.Fatalf("want ErrSoleAdmin, got %v", err)
	}
	if n, _ := f.d.Collection(db.CollTickets).CountDocuments(ctx, bson.M{"userId": uID, "status": "valid"}); n != 2 {
		t.Fatalf("refused deletion changed tickets: %d valid", n)
	}

	if _, err := f.ev.AddMember(ctx, me, own.ID, aEmail, events.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Delete(ctx, uID, "203.0.113.9")
	if err != nil {
		t.Fatal(err)
	}
	if res.TicketsCancelled != 2 || res.OrdersFlagged != 1 || res.TeamsLeft != 2 {
		t.Fatalf("result %+v", res)
	}
	if got := f.sold(t, paidEvent.ID); got != soldBefore-2 {
		t.Fatalf("soldCount %d, want %d", got, soldBefore-2)
	}
	if n, _ := f.d.Collection(db.CollTickets).CountDocuments(ctx, bson.M{"userId": uID, "status": "cancelled", "cancelSource": "account_deleted"}); n != 2 {
		t.Fatalf("cancelled tickets %d", n)
	}
	var o bson.M
	if err := f.d.Collection(db.CollOrders).FindOne(ctx, bson.M{"userId": uID}).Decode(&o); err != nil {
		t.Fatal(err)
	}
	if o["needsRefund"] != true || o["refundReason"] != orders.RefundAccountDeleted || o["refundPaise"] != int64(100000) {
		t.Fatalf("order refund flags %v %v %v", o["needsRefund"], o["refundReason"], o["refundPaise"])
	}
	var u bson.M
	if err := f.d.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": uID}).Decode(&u); err != nil {
		t.Fatal(err)
	}
	if u["email"] != "deleted+"+uID.Hex()+"@invalid" || u["name"] != "Deleted user" || u["disabled"] != true || u["anonymisedAt"] == nil {
		t.Fatalf("user not anonymised: %v", u)
	}
	for _, k := range []string{"phone", "passwordHash"} {
		if _, ok := u[k]; ok {
			t.Fatalf("user still has %s", k)
		}
	}
	if n, _ := f.d.Collection(db.CollEventMembers).CountDocuments(ctx, bson.M{"userId": uID}); n != 0 {
		t.Fatalf("%d memberships left", n)
	}
	if n, _ := f.d.Collection(db.CollEventRevisions).CountDocuments(ctx, bson.M{"action": events.ActMemberRemoved, "actorId": uID}); n != 2 {
		t.Fatalf("member_removed revisions %d", n)
	}
	if n, _ := f.d.Collection(db.CollSessions).CountDocuments(ctx, bson.M{"userId": uID, "revokedAt": nil}); n != 0 {
		t.Fatalf("%d live sessions", n)
	}
	if n, _ := f.d.Collection(db.CollOutbox).CountDocuments(ctx, bson.M{"kind": "account_deleted", "to": uEmail}); n != 1 {
		t.Fatalf("confirmation emails %d", n)
	}
	if n, _ := f.d.Collection(db.CollAuditLogs).CountDocuments(ctx, bson.M{"action": "account_deleted", "targetId": uID}); n != 1 {
		t.Fatalf("audit rows %d", n)
	}
	if _, err := f.svc.Delete(ctx, uID, ""); !errors.Is(err, ErrGone) {
		t.Fatalf("second delete: %v", err)
	}
	for _, r := range doctor.Run(ctx, f.d, doctor.Options{Restored: true}) {
		if r.Err != nil && r.Name != "records_orphans" && r.Name != "migrations_verified" {
			t.Errorf("doctor %s: %v", r.Name, r.Err)
		}
	}
}

func TestIT_DeleteBlockers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	saID, _ := f.user(t, "sa", bson.M{"isSuperAdmin": true})
	if _, err := f.svc.Delete(ctx, saID, ""); !errors.Is(err, ErrLastSuperAdmin) {
		t.Fatalf("last super-admin: %v", err)
	}
	var u bson.M
	_ = f.d.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": saID}).Decode(&u)
	if u["anonymisedAt"] != nil || u["isSuperAdmin"] != true {
		t.Fatalf("refused deletion changed the user: %v", u)
	}
	// A second super-admin makes it possible.
	f.user(t, "sa2", bson.M{"isSuperAdmin": true})
	if _, err := f.svc.Delete(ctx, saID, ""); err != nil {
		t.Fatalf("delete with another super-admin: %v", err)
	}

	// An order awaiting payment blocks deletion.
	aID, _ := f.user(t, "adm", nil)
	e := f.event(t, events.Actor{UserID: aID}, 50000)
	buyer, _ := f.user(t, "buy", nil)
	if _, err := f.ord.Create(ctx, buyer, "idem-key-0001", orders.CreateInput{EventID: e.ID.Hex(), Quantity: 1, Phone: "+919876543210"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Delete(ctx, buyer, ""); !errors.Is(err, ErrPendingOrders) {
		t.Fatalf("pending order: %v", err)
	}
}

func TestIT_RetentionPurges(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	pe := f.d.Collection(db.CollPaymentEvents)
	for i, age := range []time.Duration{200 * 24 * time.Hour, 190 * 24 * time.Hour, 10 * 24 * time.Hour} {
		if _, err := pe.InsertOne(ctx, bson.M{"source": "webhook", "type": "PAYMENT_SUCCESS_WEBHOOK", "signatureValid": true,
			"orderNo": "ORD_" + string(rune('A'+i)), "rawPayload": bson.M{"data": bson.M{"order": bson.M{"order_amount": 500}}},
			"receivedAt": now.Add(-age), "schemaV": 1}); err != nil {
			t.Fatal(err)
		}
	}
	before := now.Add(-180 * 24 * time.Hour)
	if n, err := PurgePayloads(ctx, f.d, before, now, true, 0); err != nil || n != 2 {
		t.Fatalf("dry run: %d %v", n, err)
	}
	if n, err := PurgePayloads(ctx, f.d, before, now, false, 0); err != nil || n != 2 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if n, _ := pe.CountDocuments(ctx, bson.M{"rawPayload": nil, "payloadPurgedAt": now}); n != 2 {
		t.Fatalf("purged rows %d", n)
	}
	if n, _ := pe.CountDocuments(ctx, bson.M{}); n != 3 {
		t.Fatalf("rows must be kept, have %d", n)
	}
	if n, _ := PurgePayloads(ctx, f.d, before, now, false, 0); n != 0 {
		t.Fatalf("second run purged %d", n)
	}

	ob := f.d.Collection(db.CollOutbox)
	rows := []bson.M{
		{"status": "sent", "createdAt": now.Add(-40 * 24 * time.Hour)},
		{"status": "sent", "createdAt": now.Add(-5 * 24 * time.Hour)},
		{"status": "failed", "createdAt": now.Add(-40 * 24 * time.Hour)},
		{"status": "failed", "createdAt": now.Add(-100 * 24 * time.Hour)},
		{"status": "pending", "createdAt": now.Add(-400 * 24 * time.Hour)},
	}
	for _, r := range rows {
		r["kind"], r["to"], r["payload"], r["attempts"], r["nextAttemptAt"] = "verify_email", "x@example.com", bson.M{}, 0, now
		if _, err := ob.InsertOne(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := SweepOutbox(ctx, f.d, now, 100); err != nil || n != 2 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if n, _ := ob.CountDocuments(ctx, bson.M{}); n != 3 {
		t.Fatalf("outbox rows left %d", n)
	}
}
