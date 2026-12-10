// Package stats computes per-event and per-user dashboards (plan Phase 6) and caches them in
// stats_cache with a stampede guard.
package stats

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
)

// LeaseFor is how long one request may spend recomputing a stale entry before another may try.
const LeaseFor = 30 * time.Second

type entry struct {
	ID         string     `bson:"_id"`
	Data       bson.Raw   `bson:"data,omitempty"`
	ComputedAt *time.Time `bson:"computedAt,omitempty"`
	LeaseUntil *time.Time `bson:"leaseUntil,omitempty"`
}

// Meta says how fresh a cached result is.
type Meta struct {
	ComputedAt time.Time `json:"computedAt"`
	Stale      bool      `json:"stale"`
}

// Cached returns the value under key, recomputing it when older than ttl.
//
// Stampede guard (plan R3 A2.6): when an entry is stale, exactly one caller wins a 30 s lease
// (a conditional update on leaseUntil) and recomputes; everyone else gets the stale value
// with Stale set. With no entry at all there is nothing to serve, so the caller computes.
func Cached[T any](ctx context.Context, d *mongo.Database, key string, ttl time.Duration, now time.Time, compute func(context.Context) (*T, error)) (*T, Meta, error) {
	now = now.Truncate(time.Millisecond) // what the database stores, so fresh and cached reads match
	coll := d.Collection(db.CollStatsCache)
	var e entry
	err := coll.FindOne(ctx, bson.M{"_id": key}).Decode(&e)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return nil, Meta{}, err
	}
	have := err == nil && e.Data != nil && e.ComputedAt != nil
	if have && now.Sub(*e.ComputedAt) < ttl {
		var v T
		if err := bson.Unmarshal(e.Data, &v); err == nil {
			return &v, Meta{ComputedAt: *e.ComputedAt}, nil
		}
	}
	if have {
		// Take the lease, or serve the stale value while someone else recomputes.
		r, err := coll.UpdateOne(ctx, bson.M{"_id": key, "$or": bson.A{
			bson.M{"leaseUntil": bson.M{"$exists": false}}, bson.M{"leaseUntil": nil}, bson.M{"leaseUntil": bson.M{"$lt": now}},
		}}, bson.M{"$set": bson.M{"leaseUntil": now.Add(LeaseFor)}})
		if err != nil {
			return nil, Meta{}, err
		}
		if r.ModifiedCount == 0 {
			var v T
			if err := bson.Unmarshal(e.Data, &v); err != nil {
				return nil, Meta{}, err
			}
			return &v, Meta{ComputedAt: *e.ComputedAt, Stale: true}, nil
		}
	}
	v, err := compute(ctx)
	if err != nil {
		if have { // release the lease so the next request retries
			_, _ = coll.UpdateOne(ctx, bson.M{"_id": key}, bson.M{"$unset": bson.M{"leaseUntil": ""}})
		}
		return nil, Meta{}, err
	}
	raw, err := bson.Marshal(v)
	if err != nil {
		return nil, Meta{}, err
	}
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": key},
		bson.M{"$set": bson.M{"data": bson.Raw(raw), "computedAt": now}, "$unset": bson.M{"leaseUntil": ""}},
		options.UpdateOne().SetUpsert(true)); err != nil {
		return nil, Meta{}, err
	}
	return v, Meta{ComputedAt: now}, nil
}
