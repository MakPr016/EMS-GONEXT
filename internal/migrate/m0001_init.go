package migrate

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// m0001_init: foundation collections, their validators and indexes, and the application role.
//
// The gonextApp role is declared for the whole planned schema up front (collections that do not
// exist yet are harmless to grant on); later migrations update it with RoleUpsert when the
// schema grows. Privileges per class:
//   - read/write (find, insert, update, remove): ordinary collections
//   - append-only (find, insert): event_revisions, payment_events, audit_logs
//   - counters (find, insert, update): an upsert that creates the first counter of a financial
//     year needs `insert` as well as `update`; documents are never removed
//   - read-only (find): schema_migrations, system (maintenance flag, written only by ops)
func init() {
	register(Migration{
		Version: 1,
		Name:    "init",
		Kind:    KindSchema,
		Up: func(ctx context.Context, m *Ctx) error {
			for _, c := range m0001Collections {
				if err := EnsureCollection(ctx, m, c); err != nil {
					return err
				}
			}
			return RoleUpsert(ctx, m, AppRole)
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			var errs []error
			for _, c := range m0001Collections {
				errs = append(errs, VerifyCollection(ctx, m.DB, c))
			}
			if !m.SkipRoles {
				errs = append(errs, VerifyRole(ctx, m.DB, AppRole))
			}
			return errors.Join(errs...)
		},
	})
}

var (
	actRW         = []string{"find", "insert", "update", "remove"}
	actAppendOnly = []string{"find", "insert"}
	actCounters   = []string{"find", "insert", "update"}
	actReadOnly   = []string{"find"}
)

// AppRole is the custom role of the running application. Exported for `cmd/migrate roles`.
var AppRole = RoleSpec{
	Name: "gonextApp",
	Privileges: func() []Privilege {
		var p []Privilege
		for _, c := range []string{
			"users", "event_members", "sessions", "email_tokens", "events", "orders", "tickets",
			"invoices", "receipts", "outbox", "jobs", "rate_limits", "locks", "stats_cache", "app_instances",
		} {
			p = append(p, Privilege{Collection: c, Actions: actRW})
		}
		for _, c := range []string{"event_revisions", "payment_events", "audit_logs"} {
			p = append(p, Privilege{Collection: c, Actions: actAppendOnly})
		}
		p = append(p, Privilege{Collection: "counters", Actions: actCounters})
		for _, c := range []string{"schema_migrations", "system"} {
			p = append(p, Privilege{Collection: c, Actions: actReadOnly})
		}
		return p
	}(),
}

var (
	intType  = bson.A{"int", "long"}
	dateType = bson.M{"bsonType": "date"}
	strType  = bson.M{"bsonType": "string"}
)

var m0001Collections = []CollectionSpec{
	{Name: "schema_migrations"},
	{
		Name: "locks",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"holder", "leaseUntil"},
			"properties": bson.M{
				"holder":     strType,
				"leaseUntil": dateType,
				"acquiredAt": dateType,
			},
		}},
	},
	{
		Name: "rate_limits",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"count", "expiresAt"},
			"properties": bson.M{
				"count":     bson.M{"bsonType": intType, "minimum": 0},
				"expiresAt": dateType,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "rate_limits_ttl", Keys: bson.D{{Key: "expiresAt", Value: 1}}, ExpireAfterSeconds: TTL(0)},
		},
	},
	{
		Name: "system",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"properties": bson.M{
				"enabled": bson.M{"bsonType": "bool"},
				"message": strType,
				"since":   dateType,
				"by":      strType,
			},
		}},
	},
	{
		Name: "app_instances",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"version", "requiredSchema", "startedAt", "heartbeatAt"},
			"properties": bson.M{
				"version":        strType,
				"requiredSchema": bson.M{"bsonType": intType, "minimum": 0},
				"startedAt":      dateType,
				"heartbeatAt":    dateType,
			},
		}},
		Indexes: []IndexSpec{
			{Name: "app_instances_heartbeat", Keys: bson.D{{Key: "heartbeatAt", Value: 1}}},
		},
	},
	{
		Name: "audit_logs",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"action", "at", "schemaV"},
			"properties": bson.M{
				"actorId":    bson.M{"bsonType": bson.A{"string", "objectId", "null"}},
				"action":     strType,
				"targetType": strType,
				"targetId":   bson.M{"bsonType": bson.A{"string", "objectId", "null"}},
				"at":         dateType,
				"schemaV":    bson.M{"bsonType": intType, "minimum": 1},
			},
		}},
		Indexes: []IndexSpec{
			{Name: "audit_target", Keys: bson.D{{Key: "targetType", Value: 1}, {Key: "targetId", Value: 1}}},
			{Name: "audit_at", Keys: bson.D{{Key: "at", Value: 1}}},
			{Name: "audit_actor", Keys: bson.D{{Key: "actorId", Value: 1}}},
		},
	},
	{
		Name: "backups",
		Validator: bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"backupId", "createdAt"},
			"properties": bson.M{
				"backupId":  strType,
				"createdAt": dateType,
				"verified":  bson.M{"bsonType": "bool"},
			},
		}},
		Indexes: []IndexSpec{
			{Name: "backups_id_unique", Keys: bson.D{{Key: "backupId", Value: 1}}, Unique: true},
			{Name: "backups_created", Keys: bson.D{{Key: "createdAt", Value: -1}}},
		},
	},
}
