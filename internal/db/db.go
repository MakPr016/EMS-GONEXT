// Package db owns the process-wide MongoDB client and small helpers shared by every service.
//
// The client is created lazily on first use, never during package initialisation: every Go
// route compiles into one production process whose init code runs at server start, and a
// database outage must not prevent that process from starting. A failed connection attempt is
// not cached; the next call retries.
package db

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"

	"gonext/internal/config"
)

// DefaultTimeout bounds every ordinary query (plan §3.4).
const DefaultTimeout = 5 * time.Second

var (
	mu     sync.Mutex
	client *mongo.Client
	dbName string
)

// Client returns the shared client, connecting on first use.
func Client() (*mongo.Client, error) {
	mu.Lock()
	defer mu.Unlock()
	if client != nil {
		return client, nil
	}
	cfg, err := config.LoadCore()
	if err != nil {
		return nil, err
	}
	c, err := Connect(cfg.MongoURI, cfg.MongoMaxPool)
	if err != nil {
		return nil, err
	}
	client, dbName = c, cfg.MongoDB
	return client, nil
}

// Connect builds a client with the app's standard options. Exposed for the ops CLIs, which use
// their own URIs and users.
func Connect(uri string, maxPool uint64) (*mongo.Client, error) {
	opts := options.Client().
		ApplyURI(uri).
		SetMaxPoolSize(maxPool).
		SetServerSelectionTimeout(5 * time.Second).
		SetConnectTimeout(5 * time.Second).
		SetRetryWrites(true).
		SetReadConcern(readconcern.Majority()).
		SetWriteConcern(writeconcern.Majority())
	c, err := mongo.Connect(opts)
	if err != nil {
		return nil, fmt.Errorf("mongo connect: %w", err)
	}
	return c, nil
}

// DB returns the application database.
func DB() (*mongo.Database, error) {
	c, err := Client()
	if err != nil {
		return nil, err
	}
	return c.Database(dbName), nil
}

// Ctx derives a context bounded by DefaultTimeout.
func Ctx(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, DefaultTimeout)
}

// WithTx runs fn inside a transaction using the driver's WithTransaction, which retries
// TransientTransactionError and UnknownTransactionCommitResult. fn must be safe to re-run and
// must never perform external (non-database) I/O.
func WithTx(ctx context.Context, c *mongo.Client, fn func(ctx context.Context) error) error {
	sess, err := c.StartSession()
	if err != nil {
		return err
	}
	defer sess.EndSession(context.WithoutCancel(ctx))
	txOpts := options.Transaction().
		SetReadConcern(readconcern.Snapshot()).
		SetWriteConcern(writeconcern.Majority())
	_, err = sess.WithTransaction(ctx, func(ctx context.Context) (any, error) {
		return nil, fn(ctx)
	}, txOpts)
	return err
}

// NotDeleted is the default filter for soft-deleted documents.
func NotDeleted() bson.M { return bson.M{"deletedAt": nil} }

// IsDuplicateKey reports whether err is a unique-index violation.
func IsDuplicateKey(err error) bool { return mongo.IsDuplicateKeyError(err) }

// IsUnauthorized reports whether err is an authorization failure (code 13).
func IsUnauthorized(err error) bool {
	var ce mongo.CommandError
	if errors.As(err, &ce) {
		return ce.Code == 13
	}
	var we mongo.WriteException
	if errors.As(err, &we) {
		for _, e := range we.WriteErrors {
			if e.Code == 13 {
				return true
			}
		}
	}
	var se mongo.ServerError
	if errors.As(err, &se) {
		return se.HasErrorCode(13)
	}
	return false
}
