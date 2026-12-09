// Package locks implements lease locks in the `locks` collection. A lease is held until
// leaseUntil; the holder renews it while working. Expired leases can be taken over, so a crashed
// holder never blocks work forever.
package locks

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
)

// Lease describes the current holder of a lock.
type Lease struct {
	ID         string    `bson:"_id"`
	Holder     string    `bson:"holder"`
	LeaseUntil time.Time `bson:"leaseUntil"`
	AcquiredAt time.Time `bson:"acquiredAt"`
}

// ErrHeld is returned when another holder owns an unexpired lease.
var ErrHeld = errors.New("lock held by another holder")

// Acquire takes (or renews, if already ours) the named lease. On contention it returns ErrHeld
// together with the current lease.
func Acquire(ctx context.Context, d *mongo.Database, name, holder string, ttl time.Duration) (*Lease, error) {
	now := time.Now().UTC()
	coll := d.Collection(db.CollLocks)
	filter := bson.M{"_id": name, "$or": bson.A{
		bson.M{"leaseUntil": bson.M{"$lt": now}},
		bson.M{"holder": holder},
	}}
	update := bson.M{
		"$set":         bson.M{"holder": holder, "leaseUntil": now.Add(ttl)},
		"$setOnInsert": bson.M{"acquiredAt": now},
	}
	var got Lease
	err := coll.FindOneAndUpdate(ctx, filter, update,
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)).Decode(&got)
	if err == nil {
		if got.Holder != holder { // cannot happen given the filter, but be explicit
			return &got, ErrHeld
		}
		return &got, nil
	}
	if db.IsDuplicateKey(err) {
		var cur Lease
		if e := coll.FindOne(ctx, bson.M{"_id": name}).Decode(&cur); e == nil {
			return &cur, ErrHeld
		}
		return nil, ErrHeld
	}
	return nil, err
}

// Release drops the lease if we still hold it.
func Release(ctx context.Context, d *mongo.Database, name, holder string) error {
	_, err := d.Collection(db.CollLocks).DeleteOne(ctx, bson.M{"_id": name, "holder": holder})
	return err
}

// ForceRelease removes the lease regardless of holder (ops `unlock --force`).
func ForceRelease(ctx context.Context, d *mongo.Database, name string) (*Lease, error) {
	var cur Lease
	err := d.Collection(db.CollLocks).FindOneAndDelete(ctx, bson.M{"_id": name}).Decode(&cur)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return &cur, err
}

// KeepAlive renews the lease every interval until ctx is done. It calls onLost (once) if the lease
// could not be renewed because another holder took it.
func KeepAlive(ctx context.Context, d *mongo.Database, name, holder string, ttl, interval time.Duration, onLost func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, err := Acquire(cctx, d, name, holder, ttl)
			cancel()
			if errors.Is(err, ErrHeld) {
				if onLost != nil {
					onLost(err)
				}
				return
			}
		}
	}
}
