package migrate

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// m0004_counters: the counters collection. Used for invoice/receipt numbering (Phase 5) and as
// the shared "guard" document that serialises invariant checks such as "at least one active
// super-admin" (snapshot isolation alone permits write skew).
func init() {
	register(Migration{
		Version: 4,
		Name:    "counters",
		Kind:    KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			return EnsureCollection(ctx, m, m0004Counters)
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			return VerifyCollection(ctx, m.DB, m0004Counters)
		},
	})
}

var m0004Counters = CollectionSpec{
	Name: "counters",
	Validator: bson.M{"$jsonSchema": bson.M{
		"bsonType": "object",
		"required": bson.A{"seq"},
		"properties": bson.M{
			"seq": bson.M{"bsonType": intType, "minimum": 0},
		},
	}},
}
