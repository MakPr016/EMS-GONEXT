package migrate

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// m0007_stats_cache (Phase 6): the stats_cache collection. m0001 granted the app role read/write on it
// but never created it, and collections come only from migrations (the app role can't rely on
// implicit creation). Entries are {_id: "event:<id>" | "overview:<user>" | …, data, computedAt,
// leaseUntil}; leaseUntil is the stampede guard.
func init() {
	register(Migration{
		Version: 7,
		Name:    "stats_cache",
		Kind:    KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			return EnsureCollection(ctx, m, m0007StatsCache)
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			return VerifyCollection(ctx, m.DB, m0007StatsCache)
		},
	})
}

var m0007StatsCache = CollectionSpec{
	Name: "stats_cache",
	Validator: bson.M{"$jsonSchema": bson.M{
		"bsonType": "object",
		"properties": bson.M{
			"data":       bson.M{"bsonType": "object"},
			"computedAt": bson.M{"bsonType": "date"},
			"leaseUntil": bson.M{"bsonType": bson.A{"date", "null"}},
		},
	}},
}
