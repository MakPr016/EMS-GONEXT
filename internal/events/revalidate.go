package events

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"gonext/internal/logx"
)

var revalidateClient = &http.Client{Timeout: 3 * time.Second}

// HTTPRevalidator returns a function that asks the Next.js server to revalidate cache tags via
// POST /api/ops/revalidate (Go handlers cannot call revalidateTag themselves). It is called
// after a commit; a failure is logged and otherwise ignored (pages refresh within their 60 s
// cache lifetime anyway).
//
// It asks for immediate expiry ("expire": 0) rather than stale-while-revalidate: event changes
// are rare, and the next visitor must not see a cancelled or deleted event, or an old time or
// price, as current.
func HTTPRevalidator(endpoint, secret string) func(ctx context.Context, tags ...string) {
	if endpoint == "" || secret == "" {
		return nil
	}
	return func(ctx context.Context, tags ...string) {
		body, _ := json.Marshal(map[string]any{"tags": tags, "expire": 0})
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			logx.L(ctx).Warn("revalidate: bad request", "err", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-revalidate-secret", secret)
		res, err := revalidateClient.Do(req)
		if err != nil {
			logx.L(ctx).Warn("revalidate failed", "err", err, "tags", tags)
			return
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			logx.L(ctx).Warn("revalidate failed", "status", res.StatusCode, "tags", tags)
		}
	}
}
