package outbox

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/mail"
	"gonext/internal/secure"
)

func itDB(t *testing.T) *mongo.Database {
	uri := os.Getenv("GONEXT_IT_MONGO_URI")
	if uri == "" {
		t.Skip("GONEXT_IT_MONGO_URI not set")
	}
	c, err := db.Connect(uri, 4)
	if err != nil {
		t.Fatal(err)
	}
	d := c.Database("it_ob_" + strings.ToLower(secure.RandomCrockford(6)))
	t.Cleanup(func() { _ = d.Drop(context.Background()); _ = c.Disconnect(context.Background()) })
	return d
}

func TestIT_SendNowDrainBackoff(t *testing.T) {
	d := itDB(t)
	ctx := context.Background()
	sealer, _ := secure.NewSealer(base64.StdEncoding.EncodeToString(secure.RandomBytes(32)))
	mem := &mail.Memory{}
	s := &Sender{D: d, Provider: mem, From: "x@example.com", AppURL: "https://app.example", Sealer: sealer, MaxPerMinute: 100}

	id, err := Enqueue(ctx, d, Msg{Kind: "verify_email", To: "a@example.com",
		Payload: bson.M{"Name": "A", "path": "/verify-email", "tokenEnc": SealToken(sealer, "verify_email", "tok123")}})
	if err != nil {
		t.Fatal(err)
	}
	// The stored payload must not contain the plaintext token.
	var raw bson.M
	_ = d.Collection("outbox").FindOne(ctx, bson.M{"_id": id}).Decode(&raw)
	if strings.Contains(strings.ToLower(bsonString(raw)), "tok123") {
		t.Fatal("token stored in plaintext")
	}
	if err := s.SendNow(ctx, id); err != nil {
		t.Fatal(err)
	}
	msgs := mem.Messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "https://app.example/verify-email?token=tok123") {
		t.Fatalf("unexpected messages %+v", msgs)
	}
	// SendNow again does nothing (already sent); drain does nothing.
	_ = s.SendNow(ctx, id)
	if r, _ := s.Drain(ctx); r.Sent != 0 || len(mem.Messages()) != 1 {
		t.Fatal("a sent row must not be delivered twice")
	}

	// Failing provider: backoff then permanent failure after MaxAttempts.
	mem.Fail = errors.New("smtp down")
	id2, _ := Enqueue(ctx, d, Msg{Kind: "password_reset", To: "b@example.com",
		Payload: bson.M{"Name": "B", "path": "/reset-password", "tokenEnc": SealToken(sealer, "password_reset", "t2")}})
	for i := 0; i < MaxAttempts; i++ {
		// make it due
		_, _ = d.Collection("outbox").UpdateByID(ctx, id2, bson.M{"$set": bson.M{"nextAttemptAt": time.Now().Add(-time.Second)}})
		if _, err := s.Drain(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var row Row
	_ = d.Collection("outbox").FindOne(ctx, bson.M{"_id": id2}).Decode(&row)
	if row.Status != StatusFailed || row.Attempts != MaxAttempts {
		t.Fatalf("expected failed after %d attempts, got %+v", MaxAttempts, row)
	}

	// Dedupe keys make enqueue idempotent (same unique partial index as migration m0003).
	if _, err := d.Collection("outbox").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "dedupeKey", Value: 1}},
		Options: options.Index().SetUnique(true).SetPartialFilterExpression(bson.M{"dedupeKey": bson.M{"$type": "string"}}),
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := Enqueue(ctx, d, Msg{Kind: "verify_email", To: "c@example.com", DedupeKey: "job1:t1", Payload: bson.M{"Name": "C", "Link": "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := d.Collection("outbox").CountDocuments(ctx, bson.M{"dedupeKey": "job1:t1"}); n != 1 {
		t.Fatalf("dedupe: want 1 row, got %d", n)
	}
}

func bsonString(m bson.M) string {
	b, _ := bson.MarshalExtJSON(m, false, false)
	return string(b)
}
