package proxy

// Go Proxy (plan Phase 1). Runs before routing for the signed-in areas only:
//   - maintenance: serve a static maintenance page unless the request carries a valid operator
//     bypass token (the API middleware applies the same gate to mutating /api requests);
//   - sign-in (/manage, /my, /admin, /orders): require a valid access token, otherwise redirect
//     to /login?next=<path>. Order ownership is checked by the API (non-owners get 404). The login
//     page first tries a silent refresh (the refresh cookie is scoped to /api/auth and is not
//     sent here) and returns to `next` if it succeeds.
//
// Per-event authorisation happens in the API (it needs event membership); this proxy only checks
// that someone is signed in.
//
// CSP (Phase 7): every page under these paths gets a fresh nonce. It goes into the downstream
// request's Content-Security-Policy header, where Next.js reads it and adds it to every script
// it renders, and into the response header. The layouts of these areas are request-time only
// (instant = false + connection()), so no prerendered shell is ever served without the nonce.
// Public pages get the 'unsafe-inline' policy from next.config.ts instead (internal/csp).
//
// Public event pages (/events/<slug>): an unknown, draft or deleted slug gets a real 404 here.
// With Cache Components the page's own notFound() runs after the static shell has been sent, so
// it can only produce a 200 with a noindex tag (Next docs, loading.md "Status codes"). Public
// pages are not affected by maintenance.

import (
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"nextjs.org/go/proxy"

	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/csp"
	"gonext/internal/events"
	"gonext/internal/httpx"
	"gonext/internal/logx"
	"gonext/internal/maintenance"
)

var Config = proxy.Config{
	Matcher: []proxy.Matcher{
		{Source: "/manage/:path*"},
		{Source: "/my/:path*"},
		{Source: "/admin/:path*"},
		{Source: "/orders/:path*"},
		{Source: "/events/:slug"},
	},
}

func Proxy(w http.ResponseWriter, r *http.Request) {
	if slug, ok := strings.CutPrefix(r.URL.Path, "/events/"); ok {
		publicEvent(w, r, slug)
		return
	}
	now := time.Now()
	cfg, err := config.LoadCore()
	if err != nil {
		http.Error(w, "Service misconfigured", http.StatusServiceUnavailable)
		return
	}
	if st := maintenance.Current(r.Context()); st.Enabled && !httpx.HasValidBypass(r, cfg.CronSecret, now) {
		maintenancePage(w, st.Message)
		return
	}
	if !signedIn(r, now) {
		next := httpx.SafeNext(r.URL.RequestURI())
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusTemporaryRedirect)
		return
	}
	nonce := csp.Nonce()
	policy := csp.Policy(csp.Options{
		Nonce:     nonce,
		Dev:       os.Getenv("NODE_ENV") == "development",
		HTTPS:     cfg.AppURL != nil && cfg.AppURL.Scheme == "https",
		Turnstile: os.Getenv("TURNSTILE_SECRET") != "",
	})
	h := r.Header.Clone()
	h.Set("Host", r.Host)
	h.Set("Content-Security-Policy", policy)
	h.Set("X-Nonce", nonce)
	w.Header().Set("Content-Security-Policy", policy)
	proxy.Next(w, proxy.WithRequestHeaders(h))
}

// signedIn checks the access token's signature, issuer, audience and expiry. Revocation and
// tokenVersion are enforced by the API on every data request.
func signedIn(r *http.Request, now time.Time) bool {
	c, err := r.Cookie(auth.AccessCookie)
	if err != nil || c.Value == "" {
		return false
	}
	a, err := config.LoadAuth()
	if err != nil {
		return false
	}
	_, err = auth.ParseAccess(a.JWTKeys, c.Value, now)
	return err == nil
}

// publicEvent answers unknown slugs with a 404 and lets known ones through. Lookups are cached
// per process (events.PublicSlugExists); a database error fails open so pages keep rendering.
func publicEvent(w http.ResponseWriter, r *http.Request, slug string) {
	svc, err := events.Shared()
	if err != nil {
		proxy.Next(w)
		return
	}
	ok, err := svc.PublicSlugExists(r.Context(), slug)
	if err != nil {
		logx.L(r.Context()).Warn("proxy: event lookup failed", "err", err)
		proxy.Next(w)
		return
	}
	if ok {
		proxy.Next(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex"><title>Event not found · gonext</title></head>
<body style="margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#fffbf5;color:#262626;font-family:system-ui,sans-serif">
<main style="max-width:560px;padding:24px;text-align:center"><p style="font-family:ui-monospace,monospace;font-size:12px;text-transform:uppercase;color:#757575;margin:0 0 8px">404</p>
<h1 style="font-size:40px;font-weight:500;letter-spacing:-1px;margin:0 0 16px">Event not found</h1>
<p style="font-size:17px;line-height:1.5;margin:0 0 24px">This event doesn't exist, hasn't been published yet, or has been removed.</p>
<a href="/events" style="display:inline-block;background:#ff5e1f;color:#fffbf5;text-decoration:none;padding:12px 24px;border-radius:9999px;font-weight:500">Browse events</a></main></body></html>`))
}

func maintenancePage(w http.ResponseWriter, msg string) {
	if msg == "" {
		msg = "We're doing some maintenance and will be back shortly."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "120")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Maintenance</title></head>
<body style="margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#ff5e1f;color:#fffbf5;font-family:system-ui,sans-serif">
<main style="max-width:640px;padding:24px;text-align:center"><h1 style="font-size:48px;font-weight:500;letter-spacing:-1.2px;margin:0 0 16px">Back soon</h1>
<p style="font-size:18px;line-height:1.5;margin:0">` + html.EscapeString(msg) + `</p></main></body></html>`))
}
