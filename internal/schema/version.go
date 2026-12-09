package schema

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Record status values in schema_migrations.
const (
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// AppliedVersion returns the highest version V such that every recorded migration with
// version <= V is done. A failed or running migration caps the applied version below it.
func AppliedVersion(ctx context.Context, d *mongo.Database) (int, error) {
	cur, err := d.Collection("schema_migrations").Find(ctx, bson.M{},
		options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetProjection(bson.M{"status": 1}))
	if err != nil {
		return 0, err
	}
	var recs []struct {
		Version int    `bson:"_id"`
		Status  string `bson:"status"`
	}
	if err := cur.All(ctx, &recs); err != nil {
		return 0, err
	}
	v := 0
	for _, r := range recs {
		if r.Status != StatusDone {
			break
		}
		v = r.Version
	}
	return v, nil
}
