package privacy

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
)

// PurgeBatch is the number of payment events cleared per update.
const PurgeBatch = 500

// PurgePayloads clears rawPayload (already redacted of contact details) on payment_events
// received before `before`, keeping the row itself (type, IDs, signature flag, times) as the
// audit trail. Runs as the maint user (`update` on payment_events only), never as the app, which
// can't modify this append-only collection. Batched by _id; dryRun only counts.
func PurgePayloads(ctx context.Context, d *mongo.Database, before, now time.Time, dryRun bool, pause time.Duration) (int64, error) {
	filter := bson.M{"receivedAt": bson.M{"$lt": before}, "rawPayload": bson.M{"$ne": nil}}
	coll := d.Collection(db.CollPaymentEvents)
	if dryRun {
		return coll.CountDocuments(ctx, filter)
	}
	var total int64
	for {
		bctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		cur, err := coll.Find(bctx, filter, options.Find().SetProjection(bson.M{"_id": 1}).
			SetSort(bson.M{"_id": 1}).SetLimit(PurgeBatch))
		if err != nil {
			cancel()
			return total, err
		}
		var ids []struct {
			ID bson.ObjectID `bson:"_id"`
		}
		err = cur.All(bctx, &ids)
		cancel()
		if err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		in := make(bson.A, len(ids))
		for i, x := range ids {
			in[i] = x.ID
		}
		res, err := coll.UpdateMany(ctx, bson.M{"_id": bson.M{"$in": in}, "rawPayload": bson.M{"$ne": nil}},
			bson.M{"$set": bson.M{"rawPayload": nil, "payloadPurgedAt": now}})
		if err != nil {
			return total, err
		}
		total += res.ModifiedCount
		if pause > 0 {
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(pause):
			}
		}
	}
}

// Outbox retention: delivered mail is kept 30 days (for support questions), undeliverable and
// restore-skipped rows 90 days. Pending rows are never touched.
const (
	OutboxSentRetention   = 30 * 24 * time.Hour
	OutboxFailedRetention = 90 * 24 * time.Hour
)

// SweepOutbox deletes outbox rows past retention, at most `limit` per call.
func SweepOutbox(ctx context.Context, d *mongo.Database, now time.Time, limit int) (int64, error) {
	coll := d.Collection(db.CollOutbox)
	filter := bson.M{"$or": bson.A{
		bson.M{"status": "sent", "createdAt": bson.M{"$lt": now.Add(-OutboxSentRetention)}},
		bson.M{"status": bson.M{"$in": bson.A{"failed", "skipped_restore"}}, "createdAt": bson.M{"$lt": now.Add(-OutboxFailedRetention)}},
	}}
	cur, err := coll.Find(ctx, filter, options.Find().SetProjection(bson.M{"_id": 1}).SetLimit(int64(limit)))
	if err != nil {
		return 0, err
	}
	var ids []struct {
		ID bson.ObjectID `bson:"_id"`
	}
	if err := cur.All(ctx, &ids); err != nil || len(ids) == 0 {
		return 0, err
	}
	in := make(bson.A, len(ids))
	for i, x := range ids {
		in[i] = x.ID
	}
	res, err := coll.DeleteMany(ctx, bson.M{"_id": bson.M{"$in": in}})
	if err != nil {
		return 0, err
	}
	return res.DeletedCount, nil
}
