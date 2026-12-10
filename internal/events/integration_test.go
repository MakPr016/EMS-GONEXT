package events

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
	"gonext/internal/doctor"
	"gonext/internal/jobs"
	"gonext/internal/media"
	"gonext/internal/migrate"
	"gonext/internal/secure"
)

type fixture struct {
	svc   *Service
	d     *mongo.Database
	c     *mongo.Client
	store *media.MemoryStore
	mu    sync.Mutex
	now   time.Time
	tags  [][]string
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
	c, err := db.Connect(uri, 30)
	if err != nil {
		t.Fatal(err)
	}
	d := c.Database("it_events_" + strings.ToLower(secure.RandomCrockford(6)))
	t.Cleanup(func() {
		_ = d.RunCommand(context.Background(), bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
		_ = d.Drop(context.Background())
		_ = c.Disconnect(context.Background())
	})
	if err := (&migrate.Runner{DB: d}).Up(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	f := &fixture{d: d, c: c, store: media.NewMemoryStore(), now: time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC)}
	f.svc = &Service{Client: c, D: d, Now: f.clock, Store: f.store,
		Revalidate: func(_ context.Context, tags ...string) {
			f.mu.Lock()
			f.tags = append(f.tags, tags)
			f.mu.Unlock()
		}}
	return f
}

// user inserts an account and returns an Actor for it.
func (f *fixture) user(t *testing.T, email string, canCreate, superAdmin bool) Actor {
	t.Helper()
	id := bson.NewObjectID()
	_, err := f.d.Collection(db.CollUsers).InsertOne(context.Background(), bson.M{
		"_id": id, "email": email, "name": strings.Split(email, "@")[0], "createdAt": f.clock(), "tokenVersion": 0,
		"isSuperAdmin": superAdmin, "canCreateEvents": canCreate, "disabled": false, "stub": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	return Actor{UserID: id, SuperAdmin: superAdmin}
}

func str(s string) Opt[string] { return Opt[string]{Set: true, V: s} }

// draft creates a draft event starting in 10 days with a venue.
func (f *fixture) draft(t *testing.T, a Actor, title string) *Event {
	t.Helper()
	start := f.clock().Add(10 * 24 * time.Hour).In(mustZone("Asia/Kolkata"))
	e, err := f.svc.Create(context.Background(), a, Input{
		Title: str(title), StartsAt: str(start.Format(LocalLayout)), EndsAt: str(start.Add(3 * time.Hour).Format(LocalLayout)),
		Venue: Opt[VenueInput]{Set: true, V: VenueInput{Name: "Town Hall", Address: "MG Road, Bengaluru"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func mustZone(n string) *time.Location {
	l, err := time.LoadLocation(n)
	if err != nil {
		panic(err)
	}
	return l
}

func (f *fixture) revisions(t *testing.T, id bson.ObjectID) []Revision {
	t.Helper()
	cur, err := f.d.Collection(db.CollEventRevisions).Find(context.Background(), bson.M{"eventId": id})
	if err != nil {
		t.Fatal(err)
	}
	var rs []Revision
	if err := cur.All(context.Background(), &rs); err != nil {
		t.Fatal(err)
	}
	return rs
}

func (f *fixture) doctorOK(t *testing.T) {
	t.Helper()
	for _, r := range doctor.Run(context.Background(), f.d, doctor.Options{Restored: true}) {
		if r.Err != nil && r.Name != "schema_version" {
			t.Errorf("doctor %s: %v", r.Name, r.Err)
		}
	}
}

func TestIT_CreatePermissionsAndLog(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	creator := f.user(t, "creator@example.com", true, false)
	plain := f.user(t, "plain@example.com", false, false)

	if _, err := f.svc.Create(ctx, plain, Input{Title: str("X"), StartsAt: str("2027-01-01T10:00"), EndsAt: str("2027-01-01T12:00")}); !errors.Is(err, ErrCannotCreate) {
		t.Fatalf("plain user create: %v", err)
	}
	e := f.draft(t, creator, "Diwali Mela")
	if e.Status != StatusDraft || e.Version != 1 || !strings.HasPrefix(e.Slug, "diwali-mela-") {
		t.Fatalf("created %+v", e)
	}
	if role, _ := f.svc.RoleOf(ctx, creator, e.ID); role != RoleAdmin {
		t.Fatalf("creator role = %q", role)
	}
	rs := f.revisions(t, e.ID)
	if len(rs) != 1 || rs[0].Action != ActCreate || rs[0].Version != 1 || rs[0].Snapshot["title"] != "Diwali Mela" {
		t.Fatalf("revisions %+v", rs)
	}
	// Non-members get 404 for everything; existence never leaks.
	if _, _, err := f.svc.Get(ctx, plain, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-member get: %v", err)
	}
	if _, _, err := f.svc.Update(ctx, plain, e.ID, Input{Version: 1, Title: str("Hijack")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-member update: %v", err)
	}
	// Times are interpreted in the event's timezone.
	ny, err := f.svc.Create(ctx, creator, Input{Title: str("NY"), Timezone: str("America/New_York"),
		StartsAt: str("2027-01-10T18:00"), EndsAt: str("2027-01-10T20:00")})
	if err != nil || !ny.StartsAt.Equal(time.Date(2027, 1, 10, 23, 0, 0, 0, time.UTC)) {
		t.Fatalf("NY start = %v %v", ny.StartsAt, err)
	}
	f.doctorOK(t)
}

func TestIT_UpdateRolesVersionsAndNoop(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.user(t, "admin@example.com", true, false)
	coord := f.user(t, "coord@example.com", false, false)
	e := f.draft(t, admin, "Jazz Night")
	if _, err := f.svc.AddMember(ctx, admin, e.ID, "Coord@Example.com", RoleCoordinator); err != nil {
		t.Fatal(err)
	}
	// The team change bumped the version.
	v := e.Version + 1

	// Coordinators edit details…
	e2, _, err := f.svc.Update(ctx, coord, e.ID, Input{Version: v, Summary: str("Live jazz"), DescriptionMd: str("# Line-up\n\n- Trio")})
	if err != nil || e2.Version != v+1 {
		t.Fatalf("coordinator detail edit: %v", err)
	}
	// …but not the price: 403 naming the field.
	_, _, err = f.svc.Update(ctx, coord, e.ID, Input{Version: e2.Version, PricePaise: Opt[int64]{Set: true, V: 50000}})
	var re *RoleError
	if !errors.As(err, &re) || re.Field != "pricePaise" {
		t.Fatalf("coordinator price change: %v", err)
	}
	// Sending unchanged admin fields (the form sends everything) is fine.
	if _, _, err := f.svc.Update(ctx, coord, e.ID, Input{Version: e2.Version, PricePaise: Opt[int64]{Set: true, V: 0}, Summary: str("Live jazz!")}); err != nil {
		t.Fatalf("unchanged price rejected: %v", err)
	}
	// Stale version.
	if _, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: e2.Version, Title: str("Old view")}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale version: %v", err)
	}
	cur, _, _ := f.svc.Get(ctx, admin, e.ID)
	// A no-op does not create a revision.
	same, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: cur.Version, Title: str(cur.Title)})
	if err != nil || same.Version != cur.Version {
		t.Fatalf("no-op: %v v%d", err, same.Version)
	}
	// Capacity can't drop below sold + held seats.
	_, _ = f.d.Collection(db.CollEvents).UpdateByID(ctx, e.ID, bson.M{"$set": bson.M{"soldCount": 8, "reservedCount": 2}})
	if _, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: cur.Version, Capacity: Opt[int]{Set: true, V: 9}}); err == nil {
		t.Fatal("capacity below sold accepted")
	}
	_, _ = f.d.Collection(db.CollEvents).UpdateByID(ctx, e.ID, bson.M{"$set": bson.M{"soldCount": 0, "reservedCount": 0}})
	if n := len(f.revisions(t, e.ID)); n != cur.Version {
		t.Fatalf("revisions %d != version %d", n, cur.Version)
	}
	f.doctorOK(t)
}

func TestIT_PublishSlugAndPublicViews(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.user(t, "admin@example.com", true, false)
	e := f.draft(t, admin, "Open Mic")

	// Drafts are invisible publicly.
	if _, err := f.svc.GetPublic(ctx, e.Slug); !errors.Is(err, ErrNotFound) {
		t.Fatalf("draft visible: %v", err)
	}
	// A draft's slug can change; it must be unique.
	other := f.draft(t, admin, "Other")
	if _, _, err := f.svc.Update(ctx, admin, other.ID, Input{Version: other.Version, Slug: str(e.Slug)}); err == nil {
		t.Fatal("duplicate slug accepted")
	}
	e, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: e.Version, Slug: str("open-mic-night"),
		OnlineURL: str("https://meet.example/secret-room")})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.tags) != 0 {
		t.Fatalf("draft edits must not revalidate: %v", f.tags)
	}
	e, _, err = f.svc.Publish(ctx, admin, e.ID)
	if err != nil || e.Status != StatusPublished || !e.EverPublished {
		t.Fatalf("publish: %v", err)
	}
	if len(f.tags) != 1 || f.tags[0][1] != "event:open-mic-night" {
		t.Fatalf("revalidate tags = %v", f.tags)
	}
	if _, _, err := f.svc.Publish(ctx, admin, e.ID); err == nil {
		t.Fatal("double publish accepted")
	}
	// After publishing, the link is fixed.
	if _, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: e.Version, Slug: str("renamed")}); err == nil {
		t.Fatal("slug change after publish accepted")
	}
	pub, err := f.svc.GetPublic(ctx, "open-mic-night")
	if err != nil {
		t.Fatal(err)
	}
	v := Public(pub, nil, true)
	if !v.Online || v.Venue == nil {
		t.Fatalf("public view %+v", v)
	}
	// The public listing pages with a cursor.
	for i := 0; i < 3; i++ {
		x := f.draft(t, admin, "Batch")
		if _, _, err := f.svc.Publish(ctx, admin, x.ID); err != nil {
			t.Fatal(err)
		}
	}
	p1, err := f.svc.ListPublic(ctx, "", 2)
	if err != nil || len(p1.Events) != 2 || p1.NextCursor == "" {
		t.Fatalf("page 1: %+v %v", p1, err)
	}
	p2, err := f.svc.ListPublic(ctx, p1.NextCursor, 2)
	if err != nil || len(p2.Events) != 2 || p2.NextCursor != "" || p2.Events[0].ID == p1.Events[1].ID {
		t.Fatalf("page 2: %+v %v", p2, err)
	}
	// Publishing needs a location.
	bare, err := f.svc.Create(ctx, admin, Input{Title: str("Nowhere"), StartsAt: str("2027-02-01T10:00"), EndsAt: str("2027-02-01T11:00")})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Publish(ctx, admin, bare.ID); err == nil {
		t.Fatal("published without a venue or link")
	}
}

func TestIT_TeamGuards(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a1 := f.user(t, "a1@example.com", true, false)
	a2 := f.user(t, "a2@example.com", false, false)
	co := f.user(t, "co@example.com", false, false)
	f.user(t, "stub@example.com", false, false)
	_, _ = f.d.Collection(db.CollUsers).UpdateOne(ctx, bson.M{"email": "stub@example.com"}, bson.M{"$set": bson.M{"stub": true}})
	e := f.draft(t, a1, "Team")

	if _, err := f.svc.AddMember(ctx, a1, e.ID, "nobody@example.com", RoleAdmin); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("unknown email: %v", err)
	}
	if _, err := f.svc.AddMember(ctx, a1, e.ID, "stub@example.com", RoleAdmin); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("stub account: %v", err)
	}
	if _, err := f.svc.AddMember(ctx, a1, e.ID, "co@example.com", RoleCoordinator); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddMember(ctx, a1, e.ID, "co@example.com", RoleAdmin); !errors.Is(err, ErrAlreadyMember) {
		t.Fatalf("duplicate member: %v", err)
	}
	// Coordinators can't manage the team, but can leave it.
	if _, err := f.svc.AddMember(ctx, co, e.ID, "a2@example.com", RoleAdmin); !errors.Is(err, ErrInsufficientRole) {
		t.Fatalf("coordinator adding: %v", err)
	}
	// The last admin can't be demoted or removed.
	if err := f.svc.ChangeRole(ctx, a1, e.ID, a1.UserID, RoleCoordinator); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote last admin: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, a1, e.ID, a1.UserID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("remove last admin: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, co, e.ID, co.UserID); err != nil {
		t.Fatalf("coordinator leaving: %v", err)
	}
	if _, _, err := f.svc.Get(ctx, co, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed member still has access: %v", err)
	}

	// Two admins demoting each other at the same time: exactly one wins (guard document).
	if _, err := f.svc.AddMember(ctx, a1, e.ID, "a2@example.com", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs[0] = f.svc.ChangeRole(ctx, a1, e.ID, a2.UserID, RoleCoordinator) }()
	go func() { defer wg.Done(); errs[1] = f.svc.ChangeRole(ctx, a2, e.ID, a1.UserID, RoleCoordinator) }()
	wg.Wait()
	n, _ := f.d.Collection(db.CollEventMembers).CountDocuments(ctx, bson.M{"eventId": e.ID, "role": RoleAdmin})
	if n != 1 {
		t.Fatalf("admins after concurrent demotion = %d (errs %v)", n, errs)
	}
	// Team changes are logged with user IDs only.
	var found bool
	for _, r := range f.revisions(t, e.ID) {
		if r.Action == ActMemberAdded {
			found = true
		}
	}
	if !found {
		t.Fatal("member_added revision missing")
	}
	f.doctorOK(t)
}

// seedTickets inserts n valid tickets for event e across users (each user holds two tickets
// on one paid ₹200-per-ticket order with its invoice), in the shapes internal/orders writes.
func (f *fixture) seedTickets(t *testing.T, e *Event, n int) []bson.ObjectID {
	t.Helper()
	ctx := context.Background()
	now := f.clock()
	var users []bson.ObjectID
	var ticketDocs, orderDocs, invoiceDocs []any
	for i := 0; i < n; i += 2 {
		u := f.user(t, "holder"+bson.NewObjectID().Hex()+"@example.com", false, false)
		users = append(users, u.UserID)
		order := bson.NewObjectID()
		q := 2
		if i+1 >= n {
			q = 1
		}
		orderNo := "ORD_" + secure.RandomCrockford(26)
		names := []string{}
		for k := 0; k < q; k++ {
			names = append(names, "Guest")
			ticketDocs = append(ticketDocs, bson.M{"_id": bson.NewObjectID(), "ticketNo": "T" + secure.RandomCrockford(12),
				"orderId": order, "orderNo": orderNo, "seq": k + 1, "eventId": e.ID, "userId": u.UserID, "attendeeName": "Guest",
				"qrSecret": "s", "status": TicketValid, "createdAt": now})
		}
		orderDocs = append(orderDocs, bson.M{"_id": order, "orderNo": orderNo, "eventId": e.ID, "userId": u.UserID,
			"quantity": q, "unitPricePaise": int64(20000), "amountPaise": int64(20000 * q), "currency": "INR", "status": "paid",
			"source": "web", "attendeeNames": names, "needsRefund": false, "paidAt": now, "createdAt": now, "updatedAt": now})
		invoiceDocs = append(invoiceDocs, bson.M{"status": "pending_number", "orderId": order, "orderNo": orderNo, "eventId": e.ID,
			"userId": u.UserID, "paidAt": now, "snapshot": bson.M{}, "lines": bson.A{}, "totals": bson.M{}, "createdAt": now})
	}
	for coll, docs := range map[string][]any{db.CollOrders: orderDocs, db.CollTickets: ticketDocs, db.CollInvoices: invoiceDocs} {
		if _, err := f.d.Collection(coll).InsertMany(ctx, docs); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = f.d.Collection(db.CollEvents).UpdateByID(ctx, e.ID, bson.M{"$set": bson.M{"soldCount": n}})
	return users
}

func TestIT_CancelFanoutResumesWithoutDuplicates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.user(t, "admin@example.com", true, false)
	e := f.draft(t, admin, "Big Show")
	if _, _, err := f.svc.Publish(ctx, admin, e.ID); err != nil {
		t.Fatal(err)
	}
	const tickets = 700 // three batches of 300
	users := f.seedTickets(t, e, tickets)
	e, _, err := f.svc.Cancel(ctx, admin, e.ID, "Venue flooded")
	if err != nil || e.Status != StatusCancelled {
		t.Fatalf("cancel: %v", err)
	}
	// Cancelled events are read-only.
	if _, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: e.Version, Title: str("x")}); !errors.Is(err, ErrEventCancelled) {
		t.Fatalf("edit after cancel: %v", err)
	}

	// First run "crashes" during the second batch: its context is cancelled after one batch
	// committed, so the second batch rolls back together with its cursor.
	runCtx, cancel := context.WithCancel(ctx)
	calls := 0
	jobs.Run(runCtx, f.c, f.d, func() time.Time {
		calls++
		if calls == 3 { // claim, batch 1 commit, batch 2 commit → cancel inside batch 2
			cancel()
		}
		return f.clock()
	})
	cancel()
	var j jobs.Job
	if err := f.d.Collection(db.CollJobs).FindOne(ctx, bson.M{"kind": JobCancelFanout}).Decode(&j); err != nil {
		t.Fatal(err)
	}
	if j.Status != jobs.StatusRunning || j.Progress == nil || j.Progress.Done != FanoutBatch || j.Progress.Total != tickets {
		t.Fatalf("after crash: status %s progress %+v", j.Status, j.Progress)
	}
	// The lease keeps the job from being picked up again immediately; after it expires the next
	// run resumes from the saved cursor.
	if s := jobs.Run(ctx, f.c, f.d, f.clock); s.Processed != 0 {
		t.Fatalf("job ran while leased: %+v", s)
	}
	f.advance(jobs.Lease + time.Second)
	s := jobs.Run(ctx, f.c, f.d, f.clock)
	if s.Errors != 0 || s.Processed != tickets-FanoutBatch {
		t.Fatalf("resume: %+v", s)
	}
	_ = f.d.Collection(db.CollJobs).FindOne(ctx, bson.M{"_id": j.ID}).Decode(&j)
	if j.Status != jobs.StatusDone || j.Progress.Done != tickets {
		t.Fatalf("final job %+v %+v", j.Status, j.Progress)
	}

	valid, _ := f.d.Collection(db.CollTickets).CountDocuments(ctx, bson.M{"eventId": e.ID, "status": TicketValid})
	fanned, _ := f.d.Collection(db.CollTickets).CountDocuments(ctx, bson.M{"eventId": e.ID, "cancelSource": CancelSourceEventFanout})
	refunds, _ := f.d.Collection(db.CollOrders).CountDocuments(ctx, bson.M{"eventId": e.ID, "needsRefund": true, "refundReason": ReasonEventCancelled})
	emails, _ := f.d.Collection(db.CollOutbox).CountDocuments(ctx, bson.M{"kind": "event_cancelled"})
	if valid != 0 || fanned != tickets || refunds != int64(len(users)) || emails != int64(len(users)) {
		t.Fatalf("valid %d fanned %d refunds %d emails %d (users %d)", valid, fanned, refunds, emails, len(users))
	}
	var ev Event
	_ = f.d.Collection(db.CollEvents).FindOne(ctx, bson.M{"_id": e.ID}).Decode(&ev)
	if ev.SoldCount != tickets {
		t.Fatalf("soldCount changed by fan-out: %d", ev.SoldCount)
	}
	// Re-running finds nothing and sends nothing new.
	_, _ = jobs.Enqueue(ctx, f.d, JobCancelFanout, bson.M{"eventId": e.ID, "reason": ReasonEventCancelled}, f.clock())
	jobs.Run(ctx, f.c, f.d, f.clock)
	if n, _ := f.d.Collection(db.CollOutbox).CountDocuments(ctx, bson.M{"kind": "event_cancelled"}); n != emails {
		t.Fatalf("emails after re-run: %d", n)
	}
	f.doctorOK(t)
}

func TestIT_NotifyOnLogisticsChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.user(t, "admin@example.com", true, false)
	e := f.draft(t, admin, "Talk")
	e, _, _ = f.svc.Publish(ctx, admin, e.ID)

	// Without tickets no job is queued.
	e, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: e.Version, Venue: Opt[VenueInput]{Set: true, V: VenueInput{Name: "Hall B"}}})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := f.d.Collection(db.CollJobs).CountDocuments(ctx, bson.M{}); n != 0 {
		t.Fatalf("jobs without tickets: %d", n)
	}
	users := f.seedTickets(t, e, 4)
	// A description change doesn't notify; a time change does.
	e, _, _ = f.svc.Update(ctx, admin, e.ID, Input{Version: e.Version, DescriptionMd: str("More info")})
	newStart := e.StartsAt.Add(24 * time.Hour).In(e.Location())
	e, _, err = f.svc.Update(ctx, admin, e.ID, Input{Version: e.Version, StartsAt: str(newStart.Format(LocalLayout)),
		EndsAt: str(newStart.Add(time.Hour).Format(LocalLayout))})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := f.d.Collection(db.CollJobs).CountDocuments(ctx, bson.M{"kind": JobNotifyChanged}); n != 1 {
		t.Fatalf("notify jobs = %d", n)
	}
	jobs.Run(ctx, f.c, f.d, f.clock)
	var msg struct {
		Payload bson.M `bson:"payload"`
	}
	if err := f.d.Collection(db.CollOutbox).FindOne(ctx, bson.M{"kind": "event_changed"}).Decode(&msg); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.d.Collection(db.CollOutbox).CountDocuments(ctx, bson.M{"kind": "event_changed"}); n != int64(len(users)) {
		t.Fatalf("event_changed emails = %d, want %d", n, len(users))
	}
	if !strings.Contains(msg.Payload["When"].(string), newStart.Format("2 Jan 2006")) || msg.Payload["path"] != "/events/"+e.Slug {
		t.Fatalf("payload %v", msg.Payload)
	}
}

func TestIT_DeleteRestore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.user(t, "admin@example.com", true, false)
	coord := f.user(t, "coord@example.com", false, false)
	sa := f.user(t, "sa@example.com", false, true)
	e := f.draft(t, admin, "Gone")
	_, _ = f.svc.AddMember(ctx, admin, e.ID, "coord@example.com", RoleCoordinator)
	e, _, _ = f.svc.Publish(ctx, admin, e.ID)
	f.seedTickets(t, e, 2)

	if _, _, err := f.svc.Delete(ctx, coord, e.ID, "nope"); !errors.Is(err, ErrInsufficientRole) {
		t.Fatalf("coordinator delete: %v", err)
	}
	if _, _, err := f.svc.Delete(ctx, admin, e.ID, ""); err == nil {
		t.Fatal("delete without a reason accepted")
	}
	e, _, err := f.svc.Delete(ctx, admin, e.ID, "Duplicate listing")
	if err != nil || !e.Deleted() {
		t.Fatalf("delete: %v", err)
	}
	if n, _ := f.d.Collection(db.CollJobs).CountDocuments(ctx, bson.M{"kind": JobCancelFanout, "payload.reason": ReasonEventDeleted}); n != 1 {
		t.Fatal("delete of a published event must fan out")
	}
	if _, err := f.svc.GetPublic(ctx, e.Slug); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted event still public")
	}
	// Admins keep read-only access; coordinators lose it.
	if _, _, err := f.svc.Get(ctx, admin, e.ID); err != nil {
		t.Fatalf("admin view of deleted: %v", err)
	}
	if _, _, err := f.svc.Get(ctx, coord, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("coordinator view of deleted: %v", err)
	}
	if _, _, err := f.svc.Update(ctx, admin, e.ID, Input{Version: e.Version, Title: str("x")}); !errors.Is(err, ErrEventDeleted) {
		t.Fatalf("edit deleted: %v", err)
	}
	if h, err := f.svc.History(ctx, admin, e.ID, 0, 50); err != nil || h.Revisions[0].Action != ActDelete || h.Revisions[0].Reason != "Duplicate listing" {
		t.Fatalf("history: %+v %v", h, err)
	}
	// The slug stays reserved.
	other := f.draft(t, admin, "New")
	if _, _, err := f.svc.Update(ctx, admin, other.ID, Input{Version: other.Version, Slug: str(e.Slug)}); err == nil {
		t.Fatal("reserved slug reused")
	}
	list, _ := f.svc.ListManaged(ctx, admin, "deleted")
	if len(list.Events) != 1 {
		t.Fatalf("deleted tab: %d", len(list.Events))
	}
	// Only super-admins restore; a published event comes back cancelled.
	if _, _, err := f.svc.Restore(ctx, admin, e.ID); !errors.Is(err, ErrInsufficientRole) {
		t.Fatalf("admin restore: %v", err)
	}
	e, role, err := f.svc.Restore(ctx, sa, e.ID)
	if err != nil || e.Deleted() || e.Status != StatusCancelled || role != RoleSuperAdmin {
		t.Fatalf("restore: %+v %v", e, err)
	}
	f.doctorOK(t)
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 120, 255})
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, img, nil)
	return b.Bytes()
}

func TestIT_CoverUploadAndSweep(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.user(t, "admin@example.com", true, false)
	coord := f.user(t, "coord@example.com", false, false)
	outsider := f.user(t, "out@example.com", false, false)
	e := f.draft(t, admin, "Pictures")
	_, _ = f.svc.AddMember(ctx, admin, e.ID, "coord@example.com", RoleCoordinator)

	if _, _, err := f.svc.SetCover(ctx, outsider, e.ID, testJPEG(t, 1600, 900)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider upload: %v", err)
	}
	var ie *media.InvalidImageError
	if _, _, err := f.svc.SetCover(ctx, coord, e.ID, []byte("not an image")); !errors.As(err, &ie) {
		t.Fatalf("bad image: %v", err)
	}
	e, _, err := f.svc.SetCover(ctx, coord, e.ID, testJPEG(t, 1600, 1000))
	if err != nil || e.Cover == nil {
		t.Fatalf("upload: %v", err)
	}
	for _, k := range media.Keys(e.Cover.MediaID) {
		if !f.store.Has(k) {
			t.Fatalf("missing object %s", k)
		}
	}
	var rec struct {
		Status string `bson:"status"`
	}
	_ = f.d.Collection(db.CollMedia).FindOne(ctx, bson.M{"_id": e.Cover.MediaID}).Decode(&rec)
	if rec.Status != media.StatusAttached {
		t.Fatalf("media status %s", rec.Status)
	}
	first := e.Cover.MediaID
	// Replacing keeps the old objects (history and deleted events still refer to them).
	e, _, _ = f.svc.SetCover(ctx, admin, e.ID, testJPEG(t, 1200, 800))
	if e.Cover.MediaID == first || !f.store.Has(media.Key(first, "lg")) {
		t.Fatal("old cover removed on replace")
	}
	e, _, _ = f.svc.ClearCover(ctx, admin, e.ID)
	if e.Cover != nil {
		t.Fatal("cover not cleared")
	}

	// A storage failure leaves a pending row; the sweep discards it after an hour.
	f.store.FailPut = true
	if _, _, err := f.svc.SetCover(ctx, admin, e.ID, testJPEG(t, 1600, 900)); err == nil {
		t.Fatal("upload succeeded with failing storage")
	}
	f.store.FailPut = false
	if n, _, _ := media.SweepPending(ctx, f.d, f.store, f.clock()); n != 0 {
		t.Fatal("swept a fresh pending upload")
	}
	before := f.store.Len()
	n, _, err := media.SweepPending(ctx, f.d, f.store, f.clock().Add(2*time.Hour))
	if err != nil || n != 1 || f.store.Len() != before {
		t.Fatalf("sweep: n=%d err=%v objects %d→%d", n, err, before, f.store.Len())
	}
	revs := f.revisions(t, e.ID)
	covers := 0
	for _, r := range revs {
		if r.Action == ActCover {
			covers++
		}
	}
	if covers != 3 {
		t.Fatalf("cover revisions = %d", covers)
	}
	f.doctorOK(t)
}

func TestIT_AppRoleCannotRewriteRevisions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Create a user with the app role in the test database and try to rewrite the log.
	pw := secure.RandomToken(18)
	if err := f.d.RunCommand(ctx, bson.D{{Key: "createUser", Value: "itapp"}, {Key: "pwd", Value: pw},
		{Key: "roles", Value: bson.A{bson.M{"role": "gonextApp", "db": f.d.Name()}}}}).Err(); err != nil {
		t.Fatal(err)
	}
	defer f.d.RunCommand(ctx, bson.D{{Key: "dropUser", Value: "itapp"}})
	uri := os.Getenv("GONEXT_IT_MONGO_URI")
	host := uri[strings.Index(uri, "@")+1:]
	host = host[:strings.Index(host, "/")]
	c, err := db.Connect("mongodb://itapp:"+pw+"@"+host+"/"+f.d.Name()+"?authSource="+f.d.Name()+"&directConnection=true", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Disconnect(ctx)
	ad := c.Database(f.d.Name())
	if _, err := ad.Collection(db.CollEventRevisions).InsertOne(ctx, bson.M{"eventId": bson.NewObjectID(), "version": 1, "action": "x",
		"at": time.Now(), "snapshot": bson.M{}, "schemaV": 1}); err != nil {
		t.Fatalf("app insert into revisions: %v", err)
	}
	if _, err := ad.Collection(db.CollEventRevisions).UpdateMany(ctx, bson.M{}, bson.M{"$set": bson.M{"action": "y"}}); !db.IsUnauthorized(err) {
		t.Fatalf("app update of revisions: %v", err)
	}
	if _, err := ad.Collection(db.CollEventRevisions).DeleteMany(ctx, bson.M{}); !db.IsUnauthorized(err) {
		t.Fatalf("app delete of revisions: %v", err)
	}
	if _, err := ad.Collection(db.CollMedia).InsertOne(ctx, bson.M{"_id": "x", "kind": "event_cover", "status": "pending",
		"eventId": bson.NewObjectID(), "uploadedBy": bson.NewObjectID(), "keys": bson.A{}, "createdAt": time.Now()}); err != nil {
		t.Fatalf("app insert into media: %v", err)
	}
}
