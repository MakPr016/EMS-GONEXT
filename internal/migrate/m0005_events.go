package migrate

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// m0005_events (Phase 2): events, their team memberships, the append-only revision log, the
// resumable jobs queue and uploaded media (event cover images).
//
// The application role gains read/write on `media`. AppRole is the single declaration of the
// role (m0001 creates it, later migrations re-apply it with RoleUpsert), so the grant is added
// to it here rather than by editing an applied migration.
func init() {
	AppRole.Privileges = append(AppRole.Privileges, Privilege{Collection: "media", Actions: actRW})
	register(Migration{
		Version: 5,
		Name:    "events",
		Kind:    KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			for _, c := range m0005Collections {
				if err := EnsureCollection(ctx, m, c); err != nil {
					return err
				}
			}
			if m.SkipRoles {
				return nil
			}
			return RoleUpsert(ctx, m, AppRole)
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			var errs []error
			for _, c := range m0005Collections {
				errs = append(errs, VerifyCollection(ctx, m.DB, c))
			}
			return errors.Join(errs...)
		},
	})
}

var (
	longType       = bson.M{"bsonType": "long", "minimum": 0}
	nonNegInt      = bson.M{"bsonType": intType, "minimum": 0}
	nullableObject = bson.M{"bsonType": bson.A{"object", "null"}}
	boolType       = bson.M{"bsonType": "bool"}
)

var m0005Collections = []CollectionSpec{
	{
		Name: "events",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"slug", "title", "status", "startsAt", "endsAt", "timezone", "pricePaise", "currency",
				"capacity", "soldCount", "reservedCount", "maxPerOrder", "maxPerUser", "version", "createdBy", "createdAt", "updatedAt"},
			"properties": bson.M{
				"slug":          bson.M{"bsonType": "string", "pattern": "^[a-z0-9][a-z0-9-]{1,98}[a-z0-9]$"},
				"title":         bson.M{"bsonType": "string", "minLength": 1, "maxLength": 140},
				"summary":       bson.M{"bsonType": "string", "maxLength": 300},
				"descriptionMd": bson.M{"bsonType": "string", "maxLength": 51200},
				"cover": bson.M{"bsonType": bson.A{"object", "null"}, "properties": bson.M{
					"mediaId": strType, "width": nonNegInt, "height": nonNegInt,
				}},
				"venue": bson.M{"bsonType": bson.A{"object", "null"}, "properties": bson.M{
					"name":    bson.M{"bsonType": "string", "maxLength": 200},
					"address": bson.M{"bsonType": "string", "maxLength": 500},
					"mapUrl":  bson.M{"bsonType": "string", "maxLength": 2048},
				}},
				"onlineUrl":     bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 2048},
				"status":        bson.M{"enum": bson.A{"draft", "published", "cancelled"}},
				"everPublished": boolType,
				"startsAt":      dateType,
				"endsAt":        dateType,
				"timezone":      bson.M{"bsonType": "string", "maxLength": 64},
				"pricePaise":    longType,
				"currency":      bson.M{"enum": bson.A{"INR"}},
				"capacity":      bson.M{"bsonType": intType, "minimum": 1},
				"soldCount":     nonNegInt,
				"reservedCount": nonNegInt,
				"maxPerOrder":   bson.M{"bsonType": intType, "minimum": 1},
				"maxPerUser":    bson.M{"bsonType": intType, "minimum": 1},
				"regOpensAt":    nullableDate,
				"regClosesAt":   nullableDate,
				"version":       bson.M{"bsonType": intType, "minimum": 1},
				"createdBy":     objectIDType,
				"updatedBy":     objectIDType,
				"createdAt":     dateType,
				"updatedAt":     dateType,
				"publishedAt":   nullableDate,
				"cancelledAt":   nullableDate,
				"cancelReason":  bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 500},
				"deletedAt":     nullableDate,
				"deletedBy":     nullableOID,
				"deleteReason":  bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 500},
			},
		}},
		Indexes: []IndexSpec{
			// Unique across deleted events too: a deleted event's slug stays reserved.
			{Name: "events_slug_unique", Keys: bson.D{{Key: "slug", Value: 1}}, Unique: true},
			{Name: "events_status_starts", Keys: bson.D{{Key: "status", Value: 1}, {Key: "startsAt", Value: 1}}},
			{Name: "events_deleted", Keys: bson.D{{Key: "deletedAt", Value: 1}}},
		},
	},
	{
		Name: "event_members",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"eventId", "userId", "role", "addedBy", "addedAt"},
			"properties": bson.M{
				"eventId": objectIDType,
				"userId":  objectIDType,
				"role":    bson.M{"enum": bson.A{"admin", "coordinator"}},
				"addedBy": objectIDType,
				"addedAt": dateType,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "event_members_unique", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "userId", Value: 1}}, Unique: true},
			{Name: "event_members_user", Keys: bson.D{{Key: "userId", Value: 1}}},
			{Name: "event_members_event_role", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "role", Value: 1}}},
		},
	},
	{
		// Append-only (the app role has find + insert only). Snapshots and diffs carry IDs, never
		// attendee PII.
		Name: "event_revisions",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"eventId", "version", "action", "at", "snapshot", "schemaV"},
			"properties": bson.M{
				"eventId":  objectIDType,
				"version":  bson.M{"bsonType": intType, "minimum": 1},
				"action":   strType,
				"actorId":  nullableOID,
				"at":       dateType,
				"snapshot": bson.M{"bsonType": "object"},
				"changes":  bson.M{"bsonType": "array"},
				"reason":   bson.M{"bsonType": bson.A{"string", "null"}, "maxLength": 500},
				"schemaV":  bson.M{"bsonType": intType, "minimum": 1},
			},
		}},
		Indexes: []IndexSpec{
			{Name: "event_revisions_version_unique", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "version", Value: 1}}, Unique: true},
			{Name: "event_revisions_at", Keys: bson.D{{Key: "eventId", Value: 1}, {Key: "at", Value: 1}}},
			{Name: "event_revisions_actor", Keys: bson.D{{Key: "actorId", Value: 1}}},
		},
	},
	{
		Name: "jobs",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"kind", "status", "payload", "attempts", "createdAt", "updatedAt"},
			"properties": bson.M{
				"kind":       strType,
				"status":     bson.M{"enum": bson.A{"queued", "running", "done", "failed"}},
				"payload":    bson.M{"bsonType": "object"},
				"progress":   nullableObject,
				"attempts":   nonNegInt,
				"lastError":  nullableStr,
				"leaseUntil": nullableDate,
				"createdAt":  dateType,
				"updatedAt":  dateType,
				"finishedAt": nullableDate,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "jobs_status_created", Keys: bson.D{{Key: "status", Value: 1}, {Key: "createdAt", Value: 1}}},
			{Name: "jobs_event_kind", Keys: bson.D{{Key: "payload.eventId", Value: 1}, {Key: "kind", Value: 1}}},
		},
	},
	{
		// One document per uploaded image. Written as `pending` before the objects are stored,
		// flipped to `attached` in the transaction that links it to an event; pending rows older
		// than an hour are swept (objects deleted, row marked `discarded`).
		Name: "media",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"kind", "status", "eventId", "uploadedBy", "keys", "createdAt"},
			"properties": bson.M{
				"kind":        bson.M{"enum": bson.A{"event_cover"}},
				"status":      bson.M{"enum": bson.A{"pending", "attached", "discarded"}},
				"eventId":     objectIDType,
				"uploadedBy":  objectIDType,
				"keys":        stringArray,
				"sourceType":  strType,
				"sourceBytes": nonNegInt,
				"width":       nonNegInt,
				"height":      nonNegInt,
				"createdAt":   dateType,
				"attachedAt":  nullableDate,
				"discardedAt": nullableDate,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "media_status_created", Keys: bson.D{{Key: "status", Value: 1}, {Key: "createdAt", Value: 1}}},
			{Name: "media_event", Keys: bson.D{{Key: "eventId", Value: 1}}},
		},
	},
}
