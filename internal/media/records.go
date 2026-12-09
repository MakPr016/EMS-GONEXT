package media

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/logx"
	"gonext/internal/secure"
)

// Record status values (collection `media`).
const (
	StatusPending   = "pending"
	StatusAttached  = "attached"
	StatusDiscarded = "discarded"
)

// PendingTTL is how long an upload may stay pending before the sweep discards it.
const PendingTTL = time.Hour

// ErrNotPending is returned by Attach when the record is no longer pending.
var ErrNotPending = errors.New("media record is not pending")

// NewID returns a random 26-character lowercase ID.
func NewID() string { return strings.ToLower(secure.RandomCrockford(26)) }

// Key is the object key of one variant.
func Key(id, variant string) string { return "covers/" + id + "/" + variant + ".jpg" }

// Keys lists every object key of a cover.
func Keys(id string) []string {
	out := make([]string, 0, len(CoverVariants))
	for _, v := range CoverVariants {
		out = append(out, Key(id, v.Name))
	}
	return out
}

// SaveCover records a pending upload, then stores its variants. The record is written first so
// objects can never exist without a row that the sweep will find. On a storage error the record
// stays pending and the sweep removes whatever was written.
func SaveCover(ctx context.Context, d *mongo.Database, st Store, eventID, uploadedBy bson.ObjectID, p *Processed, now time.Time) (string, error) {
	id := NewID()
	_, err := d.Collection(db.CollMedia).InsertOne(ctx, bson.M{
		"_id": id, "kind": "event_cover", "status": StatusPending, "eventId": eventID, "uploadedBy": uploadedBy,
		"keys": Keys(id), "sourceType": p.SourceType, "width": p.Width, "height": p.Height, "createdAt": now,
	})
	if err != nil {
		return "", err
	}
	for _, v := range p.Variants {
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := st.Put(pctx, Key(id, v.Name), v.Data, "image/jpeg")
		cancel()
		if err != nil {
			return "", fmt.Errorf("store %s: %w", v.Name, err)
		}
	}
	return id, nil
}

// Attach marks a pending upload as attached. Call it inside the transaction that links the
// media to its event.
func Attach(tx context.Context, d *mongo.Database, id string, eventID bson.ObjectID, now time.Time) error {
	res, err := d.Collection(db.CollMedia).UpdateOne(tx,
		bson.M{"_id": id, "status": StatusPending, "eventId": eventID},
		bson.M{"$set": bson.M{"status": StatusAttached, "attachedAt": now}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrNotPending
	}
	return nil
}

// SweepPending discards uploads still pending after PendingTTL (the request died between storing
// the objects and committing the event change): their objects are deleted, then the row is
// marked discarded. Rows are never deleted, so a discarded upload stays explainable.
func SweepPending(ctx context.Context, d *mongo.Database, st Store, now time.Time) (int64, int64, error) {
	coll := d.Collection(db.CollMedia)
	var done int64
	for ctx.Err() == nil {
		var rec struct {
			ID   string   `bson:"_id"`
			Keys []string `bson:"keys"`
		}
		err := coll.FindOne(ctx, bson.M{"status": StatusPending, "createdAt": bson.M{"$lt": now.Add(-PendingTTL)}},
			options.FindOne().SetSort(bson.D{{Key: "createdAt", Value: 1}})).Decode(&rec)
		if errors.Is(err, mongo.ErrNoDocuments) {
			break
		}
		if err != nil {
			return done, 0, err
		}
		for _, k := range rec.Keys {
			if err := st.Delete(ctx, k); err != nil && !errors.Is(err, ErrNotFound) {
				logx.L(ctx).Warn("media sweep: delete failed", "key", k, "err", err)
				return done, 0, err
			}
		}
		if _, err := coll.UpdateOne(ctx, bson.M{"_id": rec.ID, "status": StatusPending},
			bson.M{"$set": bson.M{"status": StatusDiscarded, "discardedAt": now}}); err != nil {
			return done, 0, err
		}
		done++
	}
	remaining, _ := coll.CountDocuments(context.WithoutCancel(ctx), bson.M{"status": StatusPending, "createdAt": bson.M{"$lt": now.Add(-PendingTTL)}})
	return done, remaining, nil
}
