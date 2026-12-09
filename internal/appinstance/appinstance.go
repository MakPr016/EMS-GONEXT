// Package appinstance registers this process in `app_instances` and keeps a heartbeat. The
// migration runner's Contract gate reads these rows to confirm every live instance runs a version
// that no longer needs the data being removed.
package appinstance

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/logx"
	"gonext/internal/schema"
)

// HeartbeatEvery is the minimum interval between heartbeat writes per process.
const HeartbeatEvery = time.Minute

// StaleAfter is how long without a heartbeat before an instance is considered gone.
const StaleAfter = 10 * time.Minute

// Instance is one row of app_instances.
type Instance struct {
	ID             string    `bson:"_id"`
	Version        string    `bson:"version"`
	RequiredSchema int       `bson:"requiredSchema"`
	StartedAt      time.Time `bson:"startedAt"`
	HeartbeatAt    time.Time `bson:"heartbeatAt"`
}

var (
	mu        sync.Mutex
	lastBeat  time.Time
	startedAt = time.Now().UTC()
	id        = instanceID()
)

func instanceID() string {
	h, _ := os.Hostname()
	return fmt.Sprintf("%s:%d", h, os.Getpid())
}

// ID returns this process's instance id.
func ID() string { return id }

// MaybeHeartbeat writes a heartbeat if the last one is older than HeartbeatEvery. Errors are
// logged, never returned: the heartbeat is never allowed to fail a request.
func MaybeHeartbeat(ctx context.Context) {
	mu.Lock()
	if time.Since(lastBeat) < HeartbeatEvery {
		mu.Unlock()
		return
	}
	lastBeat = time.Now()
	mu.Unlock()

	cfg, err := config.LoadCore()
	if err != nil {
		return
	}
	d, err := db.DB()
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := Beat(cctx, d, cfg.AppVersion, time.Now().UTC()); err != nil {
		logx.L(ctx).Warn("app instance heartbeat failed", "err", err)
	}
}

// Beat upserts this instance's row.
func Beat(ctx context.Context, d *mongo.Database, version string, now time.Time) error {
	_, err := d.Collection(db.CollAppInstances).UpdateOne(ctx,
		bson.M{"_id": id},
		bson.M{
			"$set":         bson.M{"version": version, "requiredSchema": schema.RequiredSchemaVersion, "heartbeatAt": now},
			"$setOnInsert": bson.M{"startedAt": startedAt},
		},
		options.UpdateOne().SetUpsert(true))
	return err
}

// Live returns instances with a heartbeat newer than StaleAfter.
func Live(ctx context.Context, d *mongo.Database, now time.Time) ([]Instance, error) {
	cur, err := d.Collection(db.CollAppInstances).Find(ctx, bson.M{"heartbeatAt": bson.M{"$gte": now.Add(-StaleAfter)}})
	if err != nil {
		return nil, err
	}
	var out []Instance
	return out, cur.All(ctx, &out)
}

// DeleteStale removes instances whose heartbeat is older than StaleAfter.
func DeleteStale(ctx context.Context, d *mongo.Database, now time.Time) (int64, error) {
	res, err := d.Collection(db.CollAppInstances).DeleteMany(ctx, bson.M{"heartbeatAt": bson.M{"$lt": now.Add(-StaleAfter)}})
	if err != nil {
		return 0, err
	}
	return res.DeletedCount, nil
}
