package migrate

// Integration tests against the dev replica set (docker-compose.dev.yml). They are skipped unless
// GONEXT_IT_MONGO_URI is set to a root connection string, e.g.
//   GONEXT_IT_MONGO_URI="mongodb://root:rootdev@localhost:27027/?authSource=admin&directConnection=true"
// Each test uses its own throwaway database and drops it afterwards.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
	"gonext/internal/locks"
	"gonext/internal/schema"
	"gonext/internal/secure"
)

func itDB(t *testing.T) (*mongo.Database, func()) {
	t.Helper()
	uri := os.Getenv("GONEXT_IT_MONGO_URI")
	if uri == "" {
		t.Skip("GONEXT_IT_MONGO_URI not set")
	}
	c, err := db.Connect(uri, 10)
	if err != nil {
		t.Fatal(err)
	}
	name := "it_" + strings.ToLower(secure.RandomCrockford(10))
	d := c.Database(name)
	return d, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = d.RunCommand(ctx, bson.D{{Key: "dropAllUsersFromDatabase", Value: 1}}).Err()
		_ = d.RunCommand(ctx, bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
		_ = d.Drop(ctx)
		_ = c.Disconnect(ctx)
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return c
}

func TestIT_FreshUpVerifyIdempotent(t *testing.T) {
	d, done := itDB(t)
	defer done()
	c := ctx(t)

	r := &Runner{DB: d}
	if err := r.Up(c, 0); err != nil {
		t.Fatal(err)
	}
	if err := r.Verify(c); err != nil {
		t.Fatalf("verify after up: %v", err)
	}
	v, err := schema.AppliedVersion(c, d)
	if err != nil || v != Latest() {
		t.Fatalf("applied=%d latest=%d err=%v", v, Latest(), err)
	}
	before, _ := r.Records(c)

	if err := r.Up(c, 0); err != nil {
		t.Fatalf("second up: %v", err)
	}
	after, _ := r.Records(c)
	for ver, rec := range before {
		if !after[ver].FinishedAt.Equal(rec.FinishedAt) {
			t.Fatalf("second up re-ran migration %d", ver)
		}
	}

	// Dry-run plan on an up-to-date database has nothing to do.
	plan, err := r.Plan(c)
	if err != nil || len(plan) != 0 {
		t.Fatalf("plan after up: %+v %v", plan, err)
	}
}

func TestIT_SchemaBehind(t *testing.T) {
	d, done := itDB(t)
	defer done()
	c := ctx(t)
	if err := (&Runner{DB: d}).Up(c, 1); err != nil {
		t.Fatal(err)
	}
	v, _ := schema.AppliedVersion(c, d)
	if v >= schema.RequiredSchemaVersion {
		t.Fatalf("expected schema behind: applied %d required %d", v, schema.RequiredSchemaVersion)
	}
}

func TestIT_LockContention(t *testing.T) {
	d, done := itDB(t)
	defer done()
	c := ctx(t)
	if _, err := locks.Acquire(c, d, LockName, "someone-else@host:1", time.Minute); err != nil {
		t.Fatal(err)
	}
	err := (&Runner{DB: d}).Up(c, 0)
	if err == nil || !strings.Contains(err.Error(), "migration in progress by someone-else@host:1") {
		t.Fatalf("expected lock contention error, got %v", err)
	}
	// Parallel runners: exactly one may hold the lock at a time; both eventually succeed or one
	// reports contention, but schema ends correct.
	if _, err := locks.ForceRelease(c, d, LockName); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- (&Runner{DB: d}).Up(c, 0) }()
	}
	var okCount, busy int
	for i := 0; i < 2; i++ {
		e := <-errs
		switch {
		case e == nil:
			okCount++
		case strings.Contains(e.Error(), "migration in progress"):
			busy++
		default:
			t.Fatalf("unexpected error: %v", e)
		}
	}
	if okCount == 0 {
		t.Fatal("no runner succeeded")
	}
	if err := (&Runner{DB: d}).Verify(c); err != nil {
		t.Fatal(err)
	}
}

func TestIT_ChecksumDrift(t *testing.T) {
	d, done := itDB(t)
	defer done()
	c := ctx(t)
	r := &Runner{DB: d}
	if err := r.Up(c, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Collection("schema_migrations").UpdateByID(c, 1, bson.M{"$set": bson.M{"checksum": strings.Repeat("0", 64)}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Up(c, 0); !errors.Is(err, ErrDrift) {
		t.Fatalf("expected drift error, got %v", err)
	}
	r.AllowDrift = map[int]bool{1: true}
	if err := r.Up(c, 0); err != nil {
		t.Fatalf("allowed drift should pass: %v", err)
	}
	recs, _ := r.Records(c)
	if len(recs[1].DriftLog) != 1 {
		t.Fatalf("drift must be logged, got %v", recs[1].DriftLog)
	}
}

func TestIT_DataMigrationResumes(t *testing.T) {
	d, done := itDB(t)
	defer done()
	c := ctx(t)
	const n = 1234
	seed := Migration{Version: 1, Name: "seed", Kind: KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			docs := make([]any, n)
			for i := range docs {
				docs[i] = bson.M{"i": i}
			}
			_, err := m.DB.Collection("things").InsertMany(ctx, docs)
			return err
		},
		Verify: func(context.Context, *Ctx) error { return nil }}
	backfill := Migration{Version: 2, Name: "backfill", Kind: KindData,
		Up: func(ctx context.Context, m *Ctx) error {
			return BatchUpdate(ctx, m, "things", bson.M{}, func(doc bson.Raw) (bson.M, error) {
				return bson.M{"$inc": bson.M{"touched": 1}}, nil
			}, BatchOptions{BatchSize: 500})
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			bad, err := m.DB.Collection("things").CountDocuments(ctx, bson.M{"touched": bson.M{"$ne": 1}})
			if err != nil {
				return err
			}
			if bad != 0 {
				return fmt.Errorf("%d documents not touched exactly once", bad)
			}
			return nil
		}}
	fake := func(Migration) (string, error) { return strings.Repeat("a", 64), nil }

	r := &Runner{DB: d, migrations: []Migration{seed, backfill}, checksumFn: fake, failAfterBatches: map[int]int{2: 1}}
	if err := r.Up(c, 0); err == nil {
		t.Fatal("expected injected failure")
	}
	recs, _ := r.Records(c)
	if recs[2].Status != schema.StatusFailed || recs[2].Progress == nil || recs[2].Progress.Done != 500 {
		t.Fatalf("expected failed with 500 done, got %+v", recs[2])
	}
	r2 := &Runner{DB: d, migrations: []Migration{seed, backfill}, checksumFn: fake}
	if err := r2.Up(c, 0); err != nil {
		t.Fatalf("resume: %v", err)
	}
	recs, _ = r2.Records(c)
	if recs[2].Status != schema.StatusDone || recs[2].Progress.Done != n {
		t.Fatalf("expected done with %d, got %+v", n, recs[2].Progress)
	}
}

func TestIT_AppRolePermissions(t *testing.T) {
	d, done := itDB(t)
	defer done()
	c := ctx(t)
	if err := (&Runner{DB: d}).Up(c, 0); err != nil {
		t.Fatal(err)
	}
	pwd := secure.RandomToken(24)
	if _, err := EnsureAppUser(c, d, pwd); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(os.Getenv("GONEXT_IT_MONGO_URI"))
	u.User = url.UserPassword(AppUserName, pwd)
	q := u.Query()
	q.Set("authSource", d.Name())
	u.RawQuery = q.Encode()
	appClient, err := db.Connect(u.String(), 5)
	if err != nil {
		t.Fatal(err)
	}
	defer appClient.Disconnect(c)
	app := appClient.Database(d.Name())

	mustDeny := func(what string, err error) {
		t.Helper()
		if !db.IsUnauthorized(err) {
			t.Errorf("%s: expected authorization error, got %v", what, err)
		}
	}
	mustAllow := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: expected success, got %v", what, err)
		}
	}

	_, err = app.Collection("users").Indexes().CreateOne(c, mongo.IndexModel{Keys: bson.D{{Key: "name", Value: 1}}})
	mustDeny("createIndex", err)
	mustDeny("collMod", app.RunCommand(c, bson.D{{Key: "collMod", Value: "users"}, {Key: "validator", Value: bson.M{}}}).Err())
	_, err = app.Collection("schema_migrations").InsertOne(c, bson.M{"_id": 99})
	mustDeny("write schema_migrations", err)
	_, err = app.Collection("system").InsertOne(c, bson.M{"_id": "maintenance", "enabled": true})
	mustDeny("write system", err)

	_, err = app.Collection("audit_logs").InsertOne(c, bson.M{"_id": "a1", "action": "test", "at": time.Now(), "schemaV": 1})
	mustAllow("insert audit_logs", err)
	_, err = app.Collection("audit_logs").UpdateByID(c, "a1", bson.M{"$set": bson.M{"action": "tampered"}})
	mustDeny("update audit_logs", err)
	_, err = app.Collection("audit_logs").DeleteOne(c, bson.M{"_id": "a1"})
	mustDeny("delete audit_logs", err)
	rev := bson.M{"_id": "r1", "eventId": bson.NewObjectID(), "version": 1, "action": "create", "at": time.Now(),
		"snapshot": bson.M{}, "schemaV": 1}
	_, err = app.Collection("event_revisions").InsertOne(c, rev)
	mustAllow("insert event_revisions", err)
	_, err = app.Collection("event_revisions").UpdateOne(c, bson.M{"_id": "r1"}, bson.M{"$set": bson.M{"action": "x"}})
	mustDeny("update event_revisions", err)
	_, err = app.Collection("event_revisions").DeleteOne(c, bson.M{"_id": "r1"})
	mustDeny("delete event_revisions", err)
	_, err = app.Collection("media").InsertOne(c, bson.M{"_id": "m1", "kind": "event_cover", "status": "pending",
		"eventId": bson.NewObjectID(), "uploadedBy": bson.NewObjectID(), "keys": bson.A{}, "createdAt": time.Now()})
	mustAllow("insert media", err)

	_, err = app.Collection("app_instances").InsertOne(c, bson.M{"_id": "h:1", "version": "1.0.0", "requiredSchema": 2, "startedAt": time.Now(), "heartbeatAt": time.Now()})
	mustAllow("write app_instances", err)
	_, err = app.Collection("schema_migrations").CountDocuments(c, bson.M{})
	mustAllow("read schema_migrations", err)

	// Validators are enforced for the app.
	_, err = app.Collection("users").InsertOne(c, bson.M{"email": "x@example.com"})
	if err == nil {
		t.Error("validator must reject an incomplete user")
	}
}

// TestIT_RoleUpsertAsRestrictedMigrator runs RoleUpsert the way production does: as a user that
// holds only readWrite + dbAdmin + userAdmin on the app database (no cluster-wide privileges),
// creating a role and then both widening and narrowing it.
func TestIT_RoleUpsertAsRestrictedMigrator(t *testing.T) {
	d, done := itDB(t)
	defer done()
	c := ctx(t)
	pwd := secure.RandomToken(24)
	if err := d.RunCommand(c, bson.D{{Key: "createUser", Value: "itmigrator"}, {Key: "pwd", Value: pwd},
		{Key: "roles", Value: bson.A{
			bson.M{"role": "readWrite", "db": d.Name()}, bson.M{"role": "dbAdmin", "db": d.Name()}, bson.M{"role": "userAdmin", "db": d.Name()},
		}}}).Err(); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(os.Getenv("GONEXT_IT_MONGO_URI"))
	u.User = url.UserPassword("itmigrator", pwd)
	q := u.Query()
	q.Set("authSource", d.Name())
	u.RawQuery = q.Encode()
	mc, err := db.Connect(u.String(), 2)
	if err != nil {
		t.Fatal(err)
	}
	defer mc.Disconnect(c)
	md := mc.Database(d.Name())
	m := &Ctx{DB: md}

	v1 := RoleSpec{Name: "itRole", Privileges: []Privilege{
		{Collection: "a", Actions: []string{"find", "insert"}},
		{Collection: "b", Actions: []string{"find", "update"}},
	}}
	v2 := RoleSpec{Name: "itRole", Privileges: []Privilege{
		{Collection: "a", Actions: []string{"find"}},                     // narrowed
		{Collection: "c", Actions: []string{"find", "insert", "update"}}, // added
	}}
	for i, spec := range []RoleSpec{v1, v2, v2} {
		if err := RoleUpsert(c, m, spec); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
		if err := VerifyRole(c, md, spec); err != nil {
			t.Fatalf("verify %d: %v", i, err)
		}
	}
}
