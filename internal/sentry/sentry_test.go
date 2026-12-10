package sentry

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestParseDSN(t *testing.T) {
	d, err := parseDSN("https://abc123@o1.ingest.sentry.io/4505")
	if err != nil || d.endpoint != "https://o1.ingest.sentry.io/api/4505/envelope/" || d.key != "abc123" {
		t.Fatalf("%+v %v", d, err)
	}
	d, err = parseDSN("https://k@sentry.example.com/base/7")
	if err != nil || d.endpoint != "https://sentry.example.com/base/api/7/envelope/" {
		t.Fatalf("%+v %v", d, err)
	}
	for _, bad := range []string{"", "not a dsn", "https://sentry.io/1", "https://k@sentry.io/"} {
		if _, err := parseDSN(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestCaptureSendsEnvelope(t *testing.T) {
	var mu sync.Mutex
	var got []byte
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got, _ = io.ReadAll(r.Body)
		auth = r.Header.Get("X-Sentry-Auth")
		if r.URL.Path != "/api/9/envelope/" {
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	d, err := parseDSN(strings.Replace(srv.URL, "http://", "http://pub@", 1) + "/9")
	if err != nil {
		t.Fatal(err)
	}
	once.Do(func() {})
	current = d
	Capture(context.Background(), Event{Message: "handler error", Err: "boom", Tags: map[string]string{"path": "/api/x"}})
	mu.Lock()
	defer mu.Unlock()
	lines := bytes.Split(bytes.TrimSpace(got), []byte("\n"))
	if len(lines) != 3 || !strings.Contains(auth, "sentry_key=pub") {
		t.Fatalf("envelope %q auth %q", got, auth)
	}
	var ev map[string]any
	if err := json.Unmarshal(lines[2], &ev); err != nil {
		t.Fatal(err)
	}
	if ev["level"] != "error" || ev["tags"].(map[string]any)["path"] != "/api/x" || ev["exception"] == nil {
		t.Fatalf("event %v", ev)
	}
}
