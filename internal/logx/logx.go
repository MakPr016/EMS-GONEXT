// Package logx configures structured JSON logging and carries a request ID through contexts.
package logx

import (
	"context"
	"log/slog"
	"os"
	"sync"
)

type ctxKey struct{}

var once sync.Once

// Init installs a JSON slog handler as the process default. Safe to call repeatedly.
func Init() {
	once.Do(func() {
		h := slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
		slog.SetDefault(slog.New(h))
	})
}

// WithRequestID stores the request ID in ctx.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// RequestID returns the request ID stored in ctx, or "".
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(ctxKey{}).(string)
	return v
}

// L returns a logger annotated with the request ID from ctx, if any.
func L(ctx context.Context) *slog.Logger {
	Init()
	if id := RequestID(ctx); id != "" {
		return slog.Default().With("requestId", id)
	}
	return slog.Default()
}
