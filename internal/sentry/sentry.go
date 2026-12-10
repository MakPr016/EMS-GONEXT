// Package sentry reports server errors to Sentry (optional; plan Phase 7 "Observability").
//
// Off unless SENTRY_DSN is set. A minimal standard-library client for Sentry's envelope
// endpoint (no SDK: the Next Go builder must compile every dependency, and the server never
// does background work after a response). Reports are sent synchronously with a 2 s timeout,
// only on the error path: panics, unexpected handler errors (500s) and alerts.
//
// Privacy: events carry the message, error text, request method, path (no query string),
// request ID, release and environment. Never cookies, headers, bodies, IPs or user details.
package sentry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type dsn struct {
	endpoint string
	key      string
	raw      string
}

var (
	once    sync.Once
	current *dsn
	client  = &http.Client{Timeout: 2 * time.Second}
)

func parseDSN(raw string) (*dsn, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("SENTRY_DSN is not a valid DSN")
	}
	project := strings.Trim(u.Path, "/")
	if project == "" {
		return nil, fmt.Errorf("SENTRY_DSN has no project id")
	}
	prefix := ""
	if i := strings.LastIndex(project, "/"); i >= 0 {
		prefix, project = "/"+project[:i], project[i+1:]
	}
	return &dsn{
		endpoint: fmt.Sprintf("%s://%s%s/api/%s/envelope/", u.Scheme, u.Host, prefix, project),
		key:      u.User.Username(),
		raw:      raw,
	}, nil
}

func load() *dsn {
	once.Do(func() {
		raw := strings.TrimSpace(os.Getenv("SENTRY_DSN"))
		if raw == "" {
			return
		}
		d, err := parseDSN(raw)
		if err != nil {
			fmt.Fprintln(os.Stderr, "sentry:", err)
			return
		}
		current = d
	})
	return current
}

// Enabled reports whether SENTRY_DSN is configured.
func Enabled() bool { return load() != nil }

// Event is one report.
type Event struct {
	Level     string            // "error" | "warning" | "fatal"
	Message   string            // short, no personal data
	Err       string            // error text, if any
	Stack     string            // panic stack, if any
	Tags      map[string]string // e.g. request_id, method, path, alert
	Extra     map[string]any    // IDs only
	Fingerprt []string          // optional grouping key
}

// Capture sends e (best effort; never fails the caller).
func Capture(ctx context.Context, e Event) {
	d := load()
	if d == nil {
		return
	}
	body, err := envelope(d, e, time.Now().UTC())
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodPost, d.endpoint, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-sentry-envelope")
	req.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_client=gonext/1.0, sentry_key="+d.key)
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sentry: send failed:", err)
		return
	}
	resp.Body.Close()
}

func envelope(d *dsn, e Event, now time.Time) ([]byte, error) {
	idb := make([]byte, 16)
	_, _ = rand.Read(idb)
	id := hex.EncodeToString(idb)
	if e.Level == "" {
		e.Level = "error"
	}
	env := os.Getenv("APP_ENV")
	ev := map[string]any{
		"event_id":    id,
		"timestamp":   now.Format(time.RFC3339Nano),
		"platform":    "go",
		"level":       e.Level,
		"logger":      "gonext",
		"environment": env,
		"release":     os.Getenv("APP_VERSION"),
		"message":     map[string]string{"formatted": e.Message},
		"tags":        e.Tags,
		"extra":       e.Extra,
	}
	if e.Err != "" || e.Stack != "" {
		ex := map[string]any{"type": e.Message, "value": e.Err}
		if e.Stack != "" {
			ex["stacktrace"] = map[string]any{"frames": []map[string]any{{"function": "panic", "context_line": truncate(e.Stack, 8000)}}}
		}
		ev["exception"] = map[string]any{"values": []any{ex}}
	}
	if len(e.Fingerprt) > 0 {
		ev["fingerprint"] = e.Fingerprt
	}
	evJSON, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	hdr, _ := json.Marshal(map[string]string{"event_id": id, "dsn": d.raw, "sent_at": now.Format(time.RFC3339Nano)})
	item, _ := json.Marshal(map[string]any{"type": "event", "length": len(evJSON)})
	var b bytes.Buffer
	b.Write(hdr)
	b.WriteByte('\n')
	b.Write(item)
	b.WriteByte('\n')
	b.Write(evJSON)
	b.WriteByte('\n')
	return b.Bytes(), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
