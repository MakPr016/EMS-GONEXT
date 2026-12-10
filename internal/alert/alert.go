// Package alert raises operator alerts: an ERROR log line carrying `alert=<kind>`, plus an
// optional best-effort POST to ALERT_WEBHOOK_URL (Slack/Telegram-compatible JSON `{"text":…}`),
// plus a Sentry event when SENTRY_DSN is set.
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"gonext/internal/logx"
	"gonext/internal/sentry"
)

var httpClient = &http.Client{Timeout: 2 * time.Second}

// Raise logs and forwards an alert. It never fails the caller.
func Raise(ctx context.Context, kind, msg string, attrs ...any) {
	logx.L(ctx).ErrorContext(ctx, msg, append([]any{"alert", kind}, attrs...)...)
	sentry.Capture(ctx, sentry.Event{Message: kind + ": " + msg, Tags: map[string]string{"alert": kind},
		Extra: map[string]any{"attrs": fmt.Sprint(attrs...)}, Fingerprt: []string{"alert", kind}})
	url := os.Getenv("ALERT_WEBHOOK_URL")
	if url == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{"text": fmt.Sprintf("[gonext:%s] %s %v", kind, msg, attrs)})
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		logx.L(ctx).Warn("alert webhook failed", "err", err)
		return
	}
	resp.Body.Close()
}
