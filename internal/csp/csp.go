// Package csp builds the Content-Security-Policy (plan R3 A1.7, R4 1.5).
//
// Two policies share one directive list (policy.json, also read by next.config.ts):
//
//   - Dynamic pages (/manage, /my, /admin, /orders): src/proxy.go generates a nonce per request
//     and sends `script-src 'self' 'nonce-…' 'strict-dynamic'`. Next.js reads the nonce from the
//     request's Content-Security-Policy header and puts it on every script it renders. These
//     layouts are request-time only (instant = false + connection()), so there is no static
//     shell without the nonce.
//   - Public, cacheable pages: next.config.ts sends `script-src 'self' 'unsafe-inline'` (inline
//     RSC payload scripts can't carry a per-request nonce in cached HTML), with SRI on the
//     build-time chunks. Every other directive is identical.
//
// The Cashfree origins are in both policies because client-side navigation keeps the policy
// of the page the visitor first loaded (an event page soft-navigating to /orders/… still runs
// checkout under the public policy).
package csp

import (
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"strings"
)

//go:embed policy.json
var policyJSON []byte

type spec struct {
	Base      map[string][]string `json:"base"`
	Turnstile map[string][]string `json:"turnstile"`
}

var parsed = func() spec {
	var s spec
	if err := json.Unmarshal(policyJSON, &s); err != nil {
		panic("csp: policy.json: " + err.Error())
	}
	return s
}()

// Order keeps the header stable (tests and diffs compare it).
var order = []string{"default-src", "script-src", "style-src", "img-src", "font-src", "connect-src",
	"frame-src", "form-action", "object-src", "base-uri", "frame-ancestors"}

// Options select the variable parts of a policy.
type Options struct {
	Nonce     string // dynamic pages: adds 'nonce-…' 'strict-dynamic'; empty means 'unsafe-inline'
	Dev       bool   // next dev needs 'unsafe-eval' (React's debugging); never in production
	HTTPS     bool   // adds upgrade-insecure-requests
	Turnstile bool   // allows the Cloudflare Turnstile widget
}

// Policy returns the header value.
func Policy(o Options) string {
	d := map[string][]string{}
	for k, v := range parsed.Base {
		d[k] = append([]string(nil), v...)
	}
	if o.Turnstile {
		for k, v := range parsed.Turnstile {
			d[k] = append(d[k], v...)
		}
	}
	if o.Nonce != "" {
		d["script-src"] = append(d["script-src"], "'nonce-"+o.Nonce+"'", "'strict-dynamic'")
	} else {
		d["script-src"] = append(d["script-src"], "'unsafe-inline'")
	}
	if o.Dev {
		d["script-src"] = append(d["script-src"], "'unsafe-eval'")
	}
	parts := make([]string, 0, len(order)+1)
	for _, k := range order {
		if v := d[k]; len(v) > 0 {
			parts = append(parts, k+" "+strings.Join(v, " "))
		}
	}
	if o.HTTPS {
		parts = append(parts, "upgrade-insecure-requests")
	}
	return strings.Join(parts, "; ")
}

// Nonce returns 128 random bits, base64-encoded.
func Nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}
