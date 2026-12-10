// Package httpx is the request pipeline shared by every Go route handler.
//
// Route files stay thin:
//
//	func POST(w http.ResponseWriter, r *http.Request) {
//		httpx.Wrap(handle, httpx.MaxBody(100<<10), httpx.Limit(rule))(w, r)
//	}
//
// Order of the chain: request-id → recover → heartbeat → maintenance → body cap → CSRF →
// rate limit → handler.
package httpx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"time"

	"gonext/internal/appinstance"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/logx"
	"gonext/internal/maintenance"
	"gonext/internal/ratelimit"
	"gonext/internal/secure"
	"gonext/internal/sentry"
	"gonext/internal/turnstile"
)

// HandlerFunc is a handler that may return an error; *APIError values are rendered as-is,
// anything else becomes a logged 500.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// DefaultMaxBody is the default request body cap (plan §2.2).
const DefaultMaxBody = 1 << 20

// BypassHeader / BypassCookie carry an operator maintenance-bypass token.
const (
	BypassHeader = "X-Maintenance-Bypass"
	BypassCookie = "__Host-mbypass"
)

type settings struct {
	maxBody         int64
	skipCSRF        bool
	skipMaintenance bool
	noBypass        bool
	limits          []ratelimit.Rule
	contentTypes    []string
	human           bool
}

// Option configures Wrap.
type Option func(*settings)

// MaxBody caps the request body.
func MaxBody(n int64) Option { return func(s *settings) { s.maxBody = n } }

// SkipCSRF exempts endpoints authenticated by their own signature or secret (webhook, cron).
func SkipCSRF() Option { return func(s *settings) { s.skipCSRF = true } }

// SkipMaintenance lets the handler run during maintenance; it must then enforce read-only
// behaviour itself (e.g. cron returns {maintenance:true} without doing work).
func SkipMaintenance() Option { return func(s *settings) { s.skipMaintenance = true } }

// NoBypass refuses operator bypass tokens (the Cashfree webhook must never be bypassed).
func NoBypass() Option { return func(s *settings) { s.noBypass = true } }

// AcceptTypes lets a mutating route accept a raw body of these (non-simple) content types in
// addition to JSON, e.g. image uploads.
func AcceptTypes(types ...string) Option {
	return func(s *settings) { s.contentTypes = append(s.contentTypes, types...) }
}

// Limit adds a per-client-IP rate limit.
func Limit(rule ratelimit.Rule) Option {
	return func(s *settings) { s.limits = append(s.limits, rule) }
}

// RequireHuman checks a Cloudflare Turnstile token (X-Turnstile-Token) when TURNSTILE_SECRET
// is set; otherwise it does nothing. Runs after rate limits, so bots can't spend our quota.
func RequireHuman() Option { return func(s *settings) { s.human = true } }

// ErrHumanCheck is returned when the Turnstile token is missing or refused.
var ErrHumanCheck = Err(http.StatusForbidden, "human_check_failed", "Please complete the check and try again")

// CheckHuman verifies the request's Turnstile token (no-op when Turnstile is off). Handlers that
// authenticate call it after authentication instead of using RequireHuman, so a request retried
// after a token refresh doesn't spend the single-use token on a 401.
func CheckHuman(r *http.Request, cfg *config.Core) *APIError {
	if !turnstile.Enabled() {
		return nil
	}
	if err := turnstile.Verify(r.Context(), turnstile.Secret(), r.Header.Get(turnstile.Header), ClientIP(r, cfg.TrustedProxies).String()); err != nil {
		return ErrHumanCheck
	}
	return nil
}

var reqIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

type statusWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *statusWriter) WriteHeader(code int) { w.wrote = true; w.ResponseWriter.WriteHeader(code) }
func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Wrap builds the standard pipeline around h.
func Wrap(h HandlerFunc, opts ...Option) http.HandlerFunc {
	s := settings{maxBody: DefaultMaxBody}
	for _, o := range opts {
		o(&s)
	}
	return func(rw http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w := &statusWriter{ResponseWriter: rw}

		id := r.Header.Get("X-Request-ID")
		if !reqIDPattern.MatchString(id) {
			id = secure.RandomToken(12)
		}
		ctx := logx.WithRequestID(r.Context(), id)
		r = r.WithContext(ctx)
		w.Header().Set("X-Request-ID", id)

		defer func() {
			if p := recover(); p != nil {
				stack := string(debug.Stack())
				logx.L(ctx).Error("panic in handler", "panic", fmt.Sprint(p), "stack", stack,
					"method", r.Method, "path", r.URL.Path)
				sentry.Capture(ctx, sentry.Event{Level: "fatal", Message: "panic in handler", Err: fmt.Sprint(p), Stack: stack,
					Tags: map[string]string{"request_id": id, "method": r.Method, "path": r.URL.Path}})
				if !w.wrote {
					WriteError(w, r, ErrInternal)
				}
			}
		}()

		cfg, err := config.LoadCore()
		if err != nil {
			logx.L(ctx).Error("configuration invalid", "err", err)
			WriteError(w, r, Err(http.StatusServiceUnavailable, "misconfigured", "Service misconfigured"))
			return
		}

		appinstance.MaybeHeartbeat(ctx)

		if e := checkMaintenance(ctx, r, cfg, &s); e != nil {
			WriteError(w, r, e)
			return
		}

		if r.ContentLength > s.maxBody {
			WriteError(w, r, ErrPayloadTooBig)
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, s.maxBody) // also covers chunked bodies
		}

		if !s.skipCSRF {
			if e := CheckCSRF(r, cfg.AppOrigin, s.contentTypes...); e != nil {
				WriteError(w, r, e)
				return
			}
		}

		if len(s.limits) > 0 {
			if e := checkLimits(ctx, r, cfg, s.limits); e != nil {
				WriteError(w, r, e)
				return
			}
		}

		if s.human {
			if e := CheckHuman(r, cfg); e != nil {
				WriteError(w, r, e)
				return
			}
		}

		if err := h(w, r); err != nil {
			var ae *APIError
			var mbe *http.MaxBytesError
			switch {
			case errors.As(err, &ae):
			case errors.As(err, &mbe):
				ae = ErrPayloadTooBig
			default:
				logx.L(ctx).Error("handler error", "err", err, "method", r.Method, "path", r.URL.Path)
				sentry.Capture(ctx, sentry.Event{Message: "handler error", Err: err.Error(),
					Tags: map[string]string{"request_id": id, "method": r.Method, "path": r.URL.Path}})
				ae = ErrInternal
			}
			if !w.wrote {
				WriteError(w, r, ae)
			}
		}
		logx.L(ctx).Debug("request", "method", r.Method, "path", r.URL.Path, "ms", time.Since(start).Milliseconds())
	}
}

func checkMaintenance(ctx context.Context, r *http.Request, cfg *config.Core, s *settings) *APIError {
	if s.skipMaintenance || !isMutating(r.Method) {
		return nil
	}
	st := maintenance.Current(ctx)
	if !st.Enabled {
		return nil
	}
	if !s.noBypass && HasValidBypass(r, cfg.CronSecret, time.Now()) {
		return nil
	}
	msg := st.Message
	if msg == "" {
		msg = "Down for maintenance"
	}
	e := Err(http.StatusServiceUnavailable, "maintenance", msg)
	e.Headers = map[string]string{"Retry-After": "120"}
	return e
}

// HasValidBypass reports whether the request carries a valid operator bypass token.
func HasValidBypass(r *http.Request, secret string, now time.Time) bool {
	tok := r.Header.Get(BypassHeader)
	if tok == "" {
		if c, err := r.Cookie(BypassCookie); err == nil {
			tok = c.Value
		}
	}
	return tok != "" && maintenance.VerifyBypass(secret, tok, now)
}

func checkLimits(ctx context.Context, r *http.Request, cfg *config.Core, rules []ratelimit.Rule) *APIError {
	d, err := db.DB()
	if err != nil {
		logx.L(ctx).Warn("rate limit skipped: database unavailable", "err", err)
		return nil
	}
	ip := ClientIP(r, cfg.TrustedProxies).String()
	now := time.Now()
	for _, rule := range rules {
		cctx, cancel := context.WithTimeout(ctx, time.Second)
		res := ratelimit.Hit(cctx, d, rule, "ip:"+ip, now)
		cancel()
		if !res.Allowed {
			e := Err(http.StatusTooManyRequests, "rate_limited", "Too many requests, try again later")
			e.Headers = map[string]string{"Retry-After": strconv.Itoa(int(res.RetryAfter.Seconds()) + 1)}
			return e
		}
	}
	return nil
}
