package migrate

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// m0002_users: the users collection, needed by cmd/seed to create the first super-admin.
// Phase 1 (auth) extends the validator with optional properties only (expand), per the
// validator rules in docs/migrations.md.
func init() {
	register(Migration{
		Version: 2,
		Name:    "users",
		Kind:    KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			return EnsureCollection(ctx, m, m0002Users)
		},
		// Validators evolve in later migrations (m0003 extends this one), so only the latest
		// migration that sets a collection's validator verifies it. Here: existence and index.
		Verify: func(ctx context.Context, m *Ctx) error {
			spec := m0002Users
			spec.Validator = nil
			return VerifyCollection(ctx, m.DB, spec)
		},
	})
}

var nullableDate = bson.M{"bsonType": bson.A{"date", "null"}}

var m0002Users = CollectionSpec{
	Name: "users",
	Validator: bson.M{"$jsonSchema": bson.M{
		"bsonType": "object",
		"required": bson.A{"email", "name", "createdAt", "tokenVersion", "isSuperAdmin", "canCreateEvents", "disabled", "stub"},
		"properties": bson.M{
			"email":           bson.M{"bsonType": "string", "maxLength": 254},
			"name":            bson.M{"bsonType": "string", "maxLength": 200},
			"phone":           bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 20},
			"passwordHash":    bson.M{"bsonType": bson.A{"string", "null"}},
			"emailVerifiedAt": nullableDate,
			"tokenVersion":    bson.M{"bsonType": intType, "minimum": 0},
			"isSuperAdmin":    bson.M{"bsonType": "bool"},
			"canCreateEvents": bson.M{"bsonType": "bool"},
			"disabled":        bson.M{"bsonType": "bool"},
			"stub":            bson.M{"bsonType": "bool"},
			"createdAt":       dateType,
			"anonymisedAt":    nullableDate,
		},
	}},
	Indexes: []IndexSpec{
		{Name: "users_email_unique", Keys: bson.D{{Key: "email", Value: 1}}, Unique: true},
	},
}
