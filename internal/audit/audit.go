// Package audit appends to audit_logs (append-only: the app role may insert but never update or
// delete). Entries carry IDs, never attendee PII.
package audit

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
)

// SchemaV is the current audit document shape version.
const SchemaV = 1

// Entry is one audit record.
type Entry struct {
	ActorID    any    // user ObjectID, or "ops:<holder>" for CLI actions
	Action     string // e.g. maintenance_on, restore_security_reset
	TargetType string
	TargetID   any
	Details    bson.M // IDs and filters only
	IP         string
}

// Write inserts an entry.
func Write(ctx context.Context, d *mongo.Database, e Entry) error {
	doc := bson.M{
		"actorId":    e.ActorID,
		"action":     e.Action,
		"targetType": e.TargetType,
		"targetId":   e.TargetID,
		"at":         time.Now().UTC(),
		"schemaV":    SchemaV,
	}
	if e.Details != nil {
		doc["details"] = e.Details
	}
	if e.IP != "" {
		doc["ip"] = e.IP
	}
	_, err := d.Collection(db.CollAuditLogs).InsertOne(ctx, doc)
	return err
}
