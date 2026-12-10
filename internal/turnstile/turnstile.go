// Package turnstile verifies Cloudflare Turnstile tokens (optional bot check; plan Phase 7).
//
// Off unless TURNSTILE_SECRET is set. The browser widget needs NEXT_PUBLIC_TURNSTILE_SITE_KEY
// at build time; set both or neither. Protected routes read the token from the
// X-Turnstile-Token header. Tokens are single-use and valid for 300 s (Cloudflare).
//
// Failure policy: a missing, invalid, expired or reused token is refused. If Cloudflare itself
// can't be reached (timeout, 5xx) the request is allowed and a warning is logged: rate limits
// still apply, and an outage at Cloudflare must not stop sign-ups or ticket sales.
package turnstile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"gonext/internal/logx"
)

// Header carries the widget's token.
const Header = "X-Turnstile-Token"

// VerifyURL is Cloudflare's siteverify endpoint (a variable for tests).
var VerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

var client = &http.Client{Timeout: 3 * time.Second}

// ErrFailed means the token was missing or rejected.
var ErrFailed = errors.New("turnstile: verification failed")

// Enabled reports whether verification is configured.
func Enabled() bool { return Secret() != "" }

// Secret returns TURNSTILE_SECRET.
func Secret() string { return strings.TrimSpace(os.Getenv("TURNSTILE_SECRET")) }

// Verify checks token for the client IP. It returns nil when verification is disabled or
// Cloudflare is unreachable (see the package comment), ErrFailed when the token is refused.
func Verify(ctx context.Context, secret, token, ip string) error {
	if secret == "" {
		return nil
	}
	if token == "" || len(token) > 2048 {
		return ErrFailed
	}
	form := url.Values{"secret": {secret}, "response": {token}}
	if ip != "" {
		form.Set("remoteip", ip)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, VerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		logx.L(ctx).Warn("turnstile unreachable; allowing request", "err", err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		logx.L(ctx).Warn("turnstile error; allowing request", "status", resp.StatusCode)
		return nil
	}
	var out struct {
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 64<<10)).Decode(&out); err != nil {
		logx.L(ctx).Warn("turnstile response unreadable; allowing request", "err", err)
		return nil
	}
	if !out.Success {
		for _, c := range out.ErrorCodes {
			if c == "invalid-input-secret" || c == "missing-input-secret" {
				logx.L(ctx).Error("TURNSTILE_SECRET is wrong; every protected request is refused", "codes", out.ErrorCodes)
			}
		}
		return ErrFailed
	}
	return nil
}
