package auth

import (
	"context"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
)

// StateTTL bounds how stale the in-process view of a user's security state may be (plan §2.1).
// Disabling a user, changing super-admin status or resetting a password bumps tokenVersion and
// therefore takes effect within this window on every process.
const StateTTL = 10 * time.Second

// UserState is the security-relevant slice of a user, cached per process.
type UserState struct {
	Exists       bool
	Disabled     bool
	SuperAdmin   bool
	TokenVersion int
	TOTPEnabled  bool
	fetchedAt    time.Time
}

var stateCache sync.Map // bson.ObjectID -> UserState

// LoadState returns the cached state, refreshing it when older than StateTTL.
func LoadState(ctx context.Context, d *mongo.Database, uid bson.ObjectID, now time.Time) (UserState, error) {
	if v, ok := stateCache.Load(uid); ok {
		s := v.(UserState)
		if now.Sub(s.fetchedAt) < StateTTL {
			return s, nil
		}
	}
	return FreshState(ctx, d, uid, now)
}

// FreshState reads the state from the database and refreshes the cache.
func FreshState(ctx context.Context, d *mongo.Database, uid bson.ObjectID, now time.Time) (UserState, error) {
	var u struct {
		Disabled      bool    `bson:"disabled"`
		IsSuperAdmin  bool    `bson:"isSuperAdmin"`
		TokenVersion  int     `bson:"tokenVersion"`
		TOTPSecretEnc *string `bson:"totpSecretEnc"`
		Anonymised    any     `bson:"anonymisedAt"`
	}
	err := d.Collection(db.CollUsers).FindOne(ctx, bson.M{"_id": uid},
		options.FindOne().SetProjection(bson.M{"disabled": 1, "isSuperAdmin": 1, "tokenVersion": 1, "totpSecretEnc": 1, "anonymisedAt": 1}),
	).Decode(&u)
	s := UserState{fetchedAt: now}
	switch {
	case err == mongo.ErrNoDocuments:
	case err != nil:
		return s, err
	default:
		s.Exists = true
		s.Disabled = u.Disabled || u.Anonymised != nil
		s.SuperAdmin = u.IsSuperAdmin
		s.TokenVersion = u.TokenVersion
		s.TOTPEnabled = u.TOTPSecretEnc != nil && *u.TOTPSecretEnc != ""
	}
	stateCache.Store(uid, s)
	return s, nil
}

// InvalidateState drops a user's cached state in this process (other processes converge within
// StateTTL).
func InvalidateState(uid bson.ObjectID) { stateCache.Delete(uid) }
