package proxy

// Go Proxy (plan Phase 1). Runs before routing for the signed-in areas only:
//   - maintenance: serve a static maintenance page unless the request carries a valid operator
//     bypass token (the API middleware applies the same gate to mutating /api requests);
//   - sign-in: require a valid access token, otherwise redirect to /login?next=<path>. The login
//     page first tries a silent refresh (the refresh cookie is scoped to /api/auth and is not
//     sent here) and returns to `next` if it succeeds.
//
// Per-event authorisation happens in the API (it needs event membership); this proxy only checks
// that someone is signed in. The CSP nonce is added here in Phase 7.

import (
	"html"
	"net/http"
	"net/url"
	"time"

	"nextjs.org/go/proxy"

	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/httpx"
	"gonext/internal/maintenance"
)

var Config = proxy.Config{
	Matcher: []proxy.Matcher{
		{Source: "/manage/:path*"},
		{Source: "/my/:path*"},
		{Source: "/admin/:path*"},
	},
}

func Proxy(w http.ResponseWriter, r *http.Request) {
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
	proxy.Next(w)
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
