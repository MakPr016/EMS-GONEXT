package migrate

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// m0003_auth (Phase 1): sessions, email tokens, the outbox, and the auth fields on users.
// The users validator only gains optional properties (expand), so it is not a Contract change.
func init() {
	register(Migration{
		Version: 3,
		Name:    "auth",
		Kind:    KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			for _, c := range m0003Collections {
				if err := EnsureCollection(ctx, m, c); err != nil {
					return err
				}
			}
			return nil
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			var errs []error
			for _, c := range m0003Collections {
				errs = append(errs, VerifyCollection(ctx, m.DB, c))
			}
			return errors.Join(errs...)
		},
	})
}

var (
	nullableStr  = bson.M{"bsonType": bson.A{"string", "null"}}
	nullableOID  = bson.M{"bsonType": bson.A{"objectId", "null"}}
	nullableInt  = bson.M{"bsonType": bson.A{"int", "long", "null"}}
	stringArray  = bson.M{"bsonType": "array", "items": bson.M{"bsonType": "string"}}
	objectIDType = bson.M{"bsonType": "objectId"}
)

// m0003Users extends m0002's validator with optional auth fields.
var m0003Users = CollectionSpec{
	Name: "users",
	Validator: bson.M{"$jsonSchema": bson.M{
		"bsonType": "object",
		"required": bson.A{"email", "name", "createdAt", "tokenVersion", "isSuperAdmin", "canCreateEvents", "disabled", "stub"},
		"properties": bson.M{
			"email":                bson.M{"bsonType": "string", "maxLength": 254},
			"name":                 bson.M{"bsonType": "string", "maxLength": 200},
			"phone":                bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 20},
			"passwordHash":         nullableStr,
			"emailVerifiedAt":      nullableDate,
			"tokenVersion":         bson.M{"bsonType": intType, "minimum": 0},
			"isSuperAdmin":         bson.M{"bsonType": "bool"},
			"canCreateEvents":      bson.M{"bsonType": "bool"},
			"disabled":             bson.M{"bsonType": "bool"},
			"stub":                 bson.M{"bsonType": "bool"},
			"createdAt":            dateType,
			"anonymisedAt":         nullableDate,
			"totpSecretEnc":        nullableStr,
			"totpPendingSecretEnc": nullableStr,
			"totpEnabledAt":        nullableDate,
			"totpLastStep":         nullableInt,
			"recoveryCodeHashes":   stringArray,
			"consentAt":            nullableDate,
			"consentVersion":       nullableStr,
			"passwordChangedAt":    nullableDate,
		},
	}},
	Indexes: []IndexSpec{
		{Name: "users_email_unique", Keys: bson.D{{Key: "email", Value: 1}}, Unique: true},
	},
}

var m0003Collections = []CollectionSpec{
	m0003Users,
	{
		// kind "refresh": a refresh-token session; kind "pending_totp": a 5-minute second-factor
		// challenge created by a password login when TOTP is enabled.
		Name: "sessions",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"userId", "kind", "tokenHash", "expiresAt", "createdAt"},
			"properties": bson.M{
				"userId":             objectIDType,
				"kind":               bson.M{"enum": bson.A{"refresh", "pending_totp"}},
				"familyId":           nullableOID,
				"tokenHash":          strType,
				"expiresAt":          dateType,
				"createdAt":          dateType,
				"lastUsedAt":         nullableDate,
				"revokedAt":          nullableDate,
				"replacedAt":         nullableDate,
				"replacedBy":         nullableOID,
				"successorEnc":       nullableStr,
				"successorExpiresAt": nullableDate,
				"stepUpAt":           nullableDate,
				"attempts":           bson.M{"bsonType": intType, "minimum": 0},
				"userAgent":          bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 512},
				"ip":                 nullableStr,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "sessions_token_unique", Keys: bson.D{{Key: "tokenHash", Value: 1}}, Unique: true},
			{Name: "sessions_ttl", Keys: bson.D{{Key: "expiresAt", Value: 1}}, ExpireAfterSeconds: TTL(0)},
			{Name: "sessions_user", Keys: bson.D{{Key: "userId", Value: 1}}},
			{Name: "sessions_family", Keys: bson.D{{Key: "familyId", Value: 1}}},
		},
	},
	{
		Name: "email_tokens",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"userId", "purpose", "tokenHash", "expiresAt", "createdAt"},
			"properties": bson.M{
				"userId":    objectIDType,
				"purpose":   bson.M{"enum": bson.A{"verify", "reset", "claim"}},
				"tokenHash": strType,
				"expiresAt": dateType,
				"createdAt": dateType,
				"usedAt":    nullableDate,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "email_tokens_hash_unique", Keys: bson.D{{Key: "tokenHash", Value: 1}}, Unique: true},
			{Name: "email_tokens_ttl", Keys: bson.D{{Key: "expiresAt", Value: 1}}, ExpireAfterSeconds: TTL(0)},
		},
	},
	{
		Name: "outbox",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"kind", "to", "status", "attempts", "nextAttemptAt", "createdAt"},
			"properties": bson.M{
				"dedupeKey":     nullableStr,
				"kind":          strType,
				"to":            bson.M{"bsonType": "string", "maxLength": 254},
				"payload":       bson.M{"bsonType": "object"},
				"status":        bson.M{"enum": bson.A{"pending", "sent", "failed", "skipped_restore"}},
				"attempts":      bson.M{"bsonType": intType, "minimum": 0},
				"nextAttemptAt": dateType,
				"lastError":     nullableStr,
				"createdAt":     dateType,
				"sentAt":        nullableDate,
				"skippedAt":     nullableDate,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "outbox_due", Keys: bson.D{{Key: "status", Value: 1}, {Key: "nextAttemptAt", Value: 1}}},
			{Name: "outbox_created", Keys: bson.D{{Key: "status", Value: 1}, {Key: "createdAt", Value: 1}}},
			{Name: "outbox_dedupe_unique", Keys: bson.D{{Key: "dedupeKey", Value: 1}}, Unique: true,
				Partial: bson.M{"dedupeKey": bson.M{"$type": "string"}}},
		},
	},
}
