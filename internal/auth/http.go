package auth

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/config"
	"gonext/internal/httpx"
	"gonext/internal/logx"
)

// Cookie names. __Host- requires Secure, Path=/ and no Domain; __Secure- requires Secure.
// Browsers treat http://localhost as a secure context, so this works in development too.
const (
	AccessCookie  = "__Host-at"
	RefreshCookie = "__Secure-rt"
	refreshPath   = "/api/auth"
	// HintCookie is a non-secret, script-readable flag meaning "a refresh session probably
	// exists", so the browser only attempts a silent refresh when it might succeed.
	HintCookie = "gn_signed_in"
)

var (
	sharedMu  sync.Mutex
	sharedSvc *Service
)

// Shared returns the process-wide Service (built on first use; failures are retried).
func Shared() (*Service, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedSvc != nil {
		return sharedSvc, nil
	}
	s, err := Default()
	if err != nil {
		return nil, err
	}
	sharedSvc = s
	return s, nil
}

// SetSessionCookies writes the access and (optionally) refresh cookies.
func SetSessionCookies(w http.ResponseWriter, access, refresh string) {
	http.SetCookie(w, &http.Cookie{Name: AccessCookie, Value: access, Path: "/", MaxAge: int(AccessTTL / time.Second),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	if refresh != "" {
		http.SetCookie(w, &http.Cookie{Name: RefreshCookie, Value: refresh, Path: refreshPath, MaxAge: int(RefreshTTL / time.Second),
			Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		http.SetCookie(w, &http.Cookie{Name: HintCookie, Value: "1", Path: "/", MaxAge: int(RefreshTTL / time.Second),
			Secure: true, SameSite: http.SameSiteLaxMode})
	}
}

// ClearSessionCookies expires both cookies.
func ClearSessionCookies(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: AccessCookie, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: RefreshCookie, Value: "", Path: refreshPath, MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: HintCookie, Value: "", Path: "/", MaxAge: -1, Secure: true, SameSite: http.SameSiteLaxMode})
}

// Principal is the authenticated caller.
type Principal struct {
	UserID    bson.ObjectID
	SessionID bson.ObjectID
	State     UserState
}

// Errors returned by Authenticate.
var (
	ErrUnauthenticated     = httpx.Err(http.StatusUnauthorized, "unauthorized", "Sign in required")
	ErrSessionExpired      = httpx.Err(http.StatusUnauthorized, "session_expired", "Your session has expired; sign in again")
	ErrTOTPEnrolment       = httpx.Err(http.StatusForbidden, "totp_enrolment_required", "Set up two-factor authentication to continue")
	ErrStepUpRequired      = httpx.Err(http.StatusForbidden, "step_up_required", "Confirm your password to continue")
	ErrInsufficientRole    = httpx.Err(http.StatusForbidden, "insufficient_role", "You don't have permission to do that")
	ErrServiceMisconfigure = httpx.Err(http.StatusServiceUnavailable, "misconfigured", "Service misconfigured")
)

// AuthOptions tunes Authenticate.
type AuthOptions struct {
	// AllowWithoutTOTP lets a super-admin who has not enrolled TOTP through (enrolment, me,
	// logout); every other route returns totp_enrolment_required.
	AllowWithoutTOTP bool
}

// Authenticate verifies the access cookie and the user's current security state (cached ≤10 s):
// disabled users and tokens issued before a tokenVersion bump are rejected.
func Authenticate(r *http.Request, o AuthOptions) (*Principal, error) {
	c, err := r.Cookie(AccessCookie)
	if err != nil || c.Value == "" {
		return nil, ErrUnauthenticated
	}
	svc, err := Shared()
	if err != nil {
		logx.L(r.Context()).Error("auth service unavailable", "err", err)
		return nil, ErrServiceMisconfigure
	}
	now := time.Now()
	claims, err := ParseAccess(svc.Keys, c.Value, now)
	if err != nil {
		return nil, ErrSessionExpired
	}
	uid, err1 := bson.ObjectIDFromHex(claims.Subject)
	sid, err2 := bson.ObjectIDFromHex(claims.SID)
	if err1 != nil || err2 != nil {
		return nil, ErrSessionExpired
	}
	st, err := LoadState(r.Context(), svc.D, uid, now)
	if err != nil {
		return nil, err
	}
	if !st.Exists || st.Disabled || st.TokenVersion != claims.TV {
		return nil, ErrSessionExpired
	}
	if st.SuperAdmin && !st.TOTPEnabled && !o.AllowWithoutTOTP {
		return nil, ErrTOTPEnrolment
	}
	return &Principal{UserID: uid, SessionID: sid, State: st}, nil
}

// RequireStepUp returns step_up_required unless the session re-authenticated recently.
func RequireStepUp(ctx context.Context, svc *Service, p *Principal) error {
	ok, err := svc.HasRecentStepUp(ctx, p.SessionID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrStepUpRequired
	}
	return nil
}

// MetaFrom extracts session metadata from a request.
func MetaFrom(r *http.Request) Meta {
	ip := ""
	if cfg, err := config.LoadCore(); err == nil {
		ip = httpx.ClientIP(r, cfg.TrustedProxies).String()
	}
	return Meta{UserAgent: r.UserAgent(), IP: ip}
}

// MapError converts service errors to API errors.
func MapError(err error) error {
	var ve *ValidationError
	var ae *httpx.APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return ae
	case errors.As(err, &ve):
		e := httpx.Err(http.StatusUnprocessableEntity, "invalid", ve.Message)
		e.Field = ve.Field
		return e
	case errors.Is(err, ErrInvalidCredentials):
		return httpx.Err(http.StatusUnauthorized, "invalid_credentials", "Email or password is incorrect")
	case errors.Is(err, ErrInvalidToken):
		return httpx.Err(http.StatusBadRequest, "invalid_token", "This link is invalid or has expired")
	case errors.Is(err, ErrTOTPRequired):
		e := httpx.Err(http.StatusUnprocessableEntity, "totp_required", "Enter the code from your authenticator app")
		e.Field = "totpCode"
		return e
	case errors.Is(err, ErrTOTPInvalid):
		e := httpx.Err(http.StatusUnprocessableEntity, "totp_invalid", "That code didn't work")
		e.Field = "code"
		return e
	case errors.Is(err, ErrTooManyAttempts):
		return httpx.Err(http.StatusTooManyRequests, "too_many_attempts", "Too many attempts; sign in again")
	case errors.Is(err, ErrTOTPAlreadyEnabled):
		return httpx.Err(http.StatusConflict, "totp_already_enabled", ErrTOTPAlreadyEnabled.Error())
	case errors.Is(err, ErrTOTPMandatory):
		return httpx.Err(http.StatusForbidden, "totp_mandatory", ErrTOTPMandatory.Error())
	case errors.Is(err, ErrSessionInvalid), errors.Is(err, ErrRefreshReuse):
		return ErrSessionExpired
	case errors.Is(err, ErrLastSuperAdmin):
		return httpx.Err(http.StatusConflict, "last_superadmin", ErrLastSuperAdmin.Error())
	case errors.Is(err, ErrSelfDisable):
		return httpx.Err(http.StatusConflict, "self_disable", ErrSelfDisable.Error())
	}
	return err
}
