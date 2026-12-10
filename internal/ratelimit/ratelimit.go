// Package ratelimit implements fixed-window counters in the `rate_limits` collection (TTL-indexed
// on expiresAt). Counters are best effort: if the database write fails the request is allowed
// and a warning is logged (plan R4 §1.4: rate limiting must never take the site down, including
// during maintenance).
package ratelimit

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/logx"
)

// Rule is one limit: at most Limit hits per Window for a key within Bucket.
type Rule struct {
	Bucket string
	Limit  int
	Window time.Duration
}

// Result reports the outcome of a hit.
type Result struct {
	Allowed    bool
	Count      int
	RetryAfter time.Duration
}

type counter struct {
	Count int `bson:"count"`
}

// Hit records one hit for key under rule and reports whether it is within the limit.
func Hit(ctx context.Context, d *mongo.Database, rule Rule, key string, now time.Time) Result {
	windowStart := now.Truncate(rule.Window)
	windowEnd := windowStart.Add(rule.Window)
	id := fmt.Sprintf("%s:%s:%d", rule.Bucket, key, windowStart.Unix())
	var c counter
	err := d.Collection(db.CollRateLimits).FindOneAndUpdate(ctx,
		bson.M{"_id": id},
		bson.M{"$inc": bson.M{"count": 1}, "$setOnInsert": bson.M{"expiresAt": windowEnd}},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&c)
	if err != nil {
		logx.L(ctx).Warn("rate limit counter unavailable; allowing request", "bucket", rule.Bucket, "err", err)
		return Result{Allowed: true}
	}
	if c.Count > rule.Limit {
		return Result{Allowed: false, Count: c.Count, RetryAfter: windowEnd.Sub(now)}
	}
	return Result{Allowed: true, Count: c.Count}
}
