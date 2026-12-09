package httpx

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestSafeNext(t *testing.T) {
	cases := map[string]string{
		"":                    "/",
		"/":                   "/",
		"/manage/events":      "/manage/events",
		"/a?b=c#d":            "/a?b=c#d",
		"//evil.com":          "/",
		"/\\evil.com":         "/",
		"https://evil.com":    "/",
		"evil":                "/",
		"/ok\r\nSet-Cookie:x": "/",
		"/a\\b":               "/",
	}
	for in, want := range cases {
		if got := SafeNext(in); got != want {
			t.Errorf("SafeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	mk := func(remote string, xff ...string) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		return ClientIP(r, trusted).String()
	}
	if got := mk("203.0.113.9:1234", "1.2.3.4"); got != "203.0.113.9" {
		t.Errorf("untrusted peer must ignore XFF, got %s", got)
	}
	if got := mk("127.0.0.1:1", "198.51.100.7"); got != "198.51.100.7" {
		t.Errorf("loopback peer should use XFF, got %s", got)
	}
	// Client spoofs a left-most entry; right-most untrusted wins.
	if got := mk("127.0.0.1:1", "6.6.6.6, 198.51.100.7, 10.1.2.3"); got != "198.51.100.7" {
		t.Errorf("want right-most untrusted, got %s", got)
	}
	if got := mk("127.0.0.1:1", "6.6.6.6", "198.51.100.7"); got != "198.51.100.7" {
		t.Errorf("multiple XFF headers, got %s", got)
	}
	if got := mk("127.0.0.1:1", "garbage"); got != "127.0.0.1" {
		t.Errorf("malformed chain falls back to peer, got %s", got)
	}
}

func TestCSRF(t *testing.T) {
	const origin = "https://app.example"
	mk := func(method, o, ref, ct string) *APIError {
		r := httptest.NewRequest(method, "/api/x", nil)
		if o != "" {
			r.Header.Set("Origin", o)
		}
		if ref != "" {
			r.Header.Set("Referer", ref)
		}
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		return CheckCSRF(r, origin)
	}
	if mk("GET", "", "", "") != nil {
		t.Error("GET must pass")
	}
	if mk("POST", origin, "", "application/json; charset=utf-8") != nil {
		t.Error("same-origin JSON POST must pass")
	}
	if mk("POST", "https://evil.example", "", "application/json") != ErrCSRF {
		t.Error("cross-origin must fail")
	}
	if mk("POST", "", origin+"/page", "application/json") != nil {
		t.Error("Referer fallback must pass")
	}
	if mk("POST", "", "", "application/json") != ErrCSRF {
		t.Error("missing Origin and Referer must fail")
	}
	if mk("POST", origin, "", "application/x-www-form-urlencoded") != ErrUnsupportedCT {
		t.Error("form content type must fail")
	}
	if mk("DELETE", origin, "", "") != nil {
		t.Error("same-origin DELETE without body must pass")
	}
}
