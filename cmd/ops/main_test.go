package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/db"
	"gonext/internal/secure"
)

func TestIT_PostRestore(t *testing.T) {
	uri := os.Getenv("GONEXT_IT_MONGO_URI")
	if uri == "" {
		t.Skip("GONEXT_IT_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := db.Connect(uri, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Disconnect(ctx)
	d := c.Database("it_pr_" + strings.ToLower(secure.RandomCrockford(6)))
	defer d.Drop(context.Background())

	cutoff := time.Now().UTC().Add(-time.Minute)
	ins := func(coll string, docs ...any) {
		if _, err := d.Collection(coll).InsertMany(ctx, docs); err != nil {
			t.Fatal(err)
		}
	}
	ins("sessions", bson.M{"revokedAt": nil}, bson.M{"revokedAt": nil}, bson.M{"revokedAt": cutoff})
	ins("users", bson.M{"tokenVersion": 0}, bson.M{"tokenVersion": 3})
	ins("email_tokens", bson.M{"purpose": "reset"})
	ins("rate_limits", bson.M{"count": 1})
	ins("locks", bson.M{"_id": "migrate", "holder": "x"})
	ins("outbox",
		bson.M{"kind": "order_confirmation", "status": "pending", "createdAt": cutoff.Add(-time.Hour)},
		bson.M{"kind": "verify_email", "status": "pending", "createdAt": cutoff.Add(-time.Second)},
		bson.M{"kind": "verify_email", "status": "sent", "createdAt": cutoff.Add(-time.Hour)},
		bson.M{"kind": "order_confirmation", "status": "pending", "createdAt": cutoff.Add(time.Second)}, // after the backup point
	)

	s, err := PostRestore(ctx, d, cutoff, "ops:test")
	if err != nil {
		t.Fatal(err)
	}
	if s.SessionsRevoked != 2 || s.UsersBumped != 2 || s.EmailTokensDeleted != 1 || s.RateLimitsCleared != 1 || s.LocksCleared != 1 {
		t.Fatalf("summary %+v", s)
	}
	if s.OutboxSkipped != 2 || s.OutboxByKind["order_confirmation"] != 1 || s.OutboxByKind["verify_email"] != 1 {
		t.Fatalf("outbox summary %+v", s)
	}
	if n, _ := d.Collection("sessions").CountDocuments(ctx, bson.M{"revokedAt": nil}); n != 0 {
		t.Fatal("all sessions must be revoked")
	}
	if n, _ := d.Collection("users").CountDocuments(ctx, bson.M{"tokenVersion": bson.M{"$in": bson.A{1, 4}}}); n != 2 {
		t.Fatal("tokenVersion must be bumped on every user")
	}
	if n, _ := d.Collection("outbox").CountDocuments(ctx, bson.M{"status": "pending"}); n != 1 {
		t.Fatal("only the post-backup pending row stays pending")
	}
	if n, _ := d.Collection("audit_logs").CountDocuments(ctx, bson.M{"action": "restore_security_reset"}); n != 1 {
		t.Fatal("audit entry missing")
	}
}
