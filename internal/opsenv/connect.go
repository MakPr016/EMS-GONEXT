package opsenv

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
)

// Connect opens a client from the URI in envVar and returns the app database (MONGODB_DB, or
// dbOverride when non-empty).
func Connect(ctx context.Context, envVar, dbOverride string) (*mongo.Client, *mongo.Database, error) {
	env, err := Require(envVar)
	if err != nil {
		return nil, nil, err
	}
	c, err := db.Connect(env[envVar], 4)
	if err != nil {
		return nil, nil, err
	}
	if err := c.Ping(ctx, nil); err != nil {
		_ = c.Disconnect(ctx)
		return nil, nil, fmt.Errorf("%s: cannot reach MongoDB: %w", envVar, err)
	}
	name := dbOverride
	if name == "" {
		name = AppDBName()
	}
	return c, c.Database(name), nil
}
