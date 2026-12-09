package auth

import (
	"encoding/base64"
	"net/http"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"gonext/internal/httpx"
	"gonext/internal/ratelimit"
	"gonext/internal/secure"
)

// Route rate limits (per client IP). Per-email limits live in the service.
var (
	LimitRegister = httpx.Limit(ratelimit.Rule{Bucket: "register", Limit: 10, Window: time.Hour})
	LimitLogin    = httpx.Limit(ratelimit.Rule{Bucket: "login", Limit: 20, Window: 5 * time.Minute})
	LimitTOTP     = httpx.Limit(ratelimit.Rule{Bucket: "login_totp", Limit: 20, Window: 5 * time.Minute})
	LimitRefresh  = httpx.Limit(ratelimit.Rule{Bucket: "refresh", Limit: 120, Window: time.Minute})
	LimitToken    = httpx.Limit(ratelimit.Rule{Bucket: "email_token", Limit: 20, Window: 10 * time.Minute})
	LimitEmailReq = httpx.Limit(ratelimit.Rule{Bucket: "email_request", Limit: 10, Window: time.Hour})
	LimitSecurity = httpx.Limit(ratelimit.Rule{Bucket: "account_security", Limit: 20, Window: 10 * time.Minute})
)

// genericEmailResponse never reveals whether an account exists.
var genericEmailResponse = map[string]any{
	"ok":      true,
	"message": "If that address can be used, we've sent an email with the next step.",
}

func service() (*Service, error) {
	s, err := Shared()
	if err != nil {
		return nil, ErrServiceMisconfigure
	}
	return s, nil
}

// HandleRegister: POST /api/auth/register.
func HandleRegister(w http.ResponseWriter, r *http.Request) error {
	var in RegisterInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := svc.Register(r.Context(), in); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusAccepted, genericEmailResponse)
	return nil
}

// HandleLogin: POST /api/auth/login.
func HandleLogin(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	// Per-account limit (independent of the client IP, which a proxy may not report reliably).
	if !ratelimit.Hit(r.Context(), svc.D, ratelimit.Rule{Bucket: "login_account", Limit: 10, Window: 15 * time.Minute},
		"email:"+secure.SHA256Hex(normalizeForLimit(in.Email)), time.Now()).Allowed {
		return httpx.Err(http.StatusTooManyRequests, "rate_limited", "Too many sign-in attempts for this account; try again later")
	}
	res, err := svc.Login(r.Context(), in.Email, in.Password, MetaFrom(r))
	if err != nil {
		return MapError(err)
	}
	if res.PendingToken != "" {
		httpx.JSON(w, http.StatusOK, map[string]any{"totpRequired": true, "pendingToken": res.PendingToken})
		return nil
	}
	SetSessionCookies(w, res.AccessToken, res.RefreshToken)
	httpx.JSON(w, http.StatusOK, map[string]any{"user": res.User.Public()})
	return nil
}

func normalizeForLimit(email string) string {
	if e, err := NormalizeEmail(email); err == nil {
		return e
	}
	return email
}

// HandleLoginTOTP: POST /api/auth/login/totp.
func HandleLoginTOTP(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		PendingToken string `json:"pendingToken"`
		Code         string `json:"code"`
		RecoveryCode string `json:"recoveryCode"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	res, err := svc.LoginTOTP(r.Context(), in.PendingToken, in.Code, in.RecoveryCode, MetaFrom(r))
	if err != nil {
		return MapError(err)
	}
	SetSessionCookies(w, res.AccessToken, res.RefreshToken)
	httpx.JSON(w, http.StatusOK, map[string]any{"user": res.User.Public()})
	return nil
}

// HandleRefresh: POST /api/auth/refresh (refresh cookie, Path=/api/auth).
func HandleRefresh(w http.ResponseWriter, r *http.Request) error {
	c, err := r.Cookie(RefreshCookie)
	if err != nil || c.Value == "" {
		return ErrUnauthenticated
	}
	svc, err := service()
	if err != nil {
		return err
	}
	res, err := svc.Refresh(r.Context(), c.Value, MetaFrom(r))
	if err != nil {
		ClearSessionCookies(w)
		return MapError(err)
	}
	SetSessionCookies(w, res.AccessToken, res.RefreshToken)
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// HandleLogout: POST /api/auth/logout. Works with either cookie (an expired access token must not
// prevent logging out).
func HandleLogout(w http.ResponseWriter, r *http.Request) error {
	svc, err := service()
	if err != nil {
		return err
	}
	if p, err := Authenticate(r, AuthOptions{AllowWithoutTOTP: true}); err == nil {
		_ = svc.Logout(r.Context(), p.SessionID)
	} else if c, err := r.Cookie(RefreshCookie); err == nil && c.Value != "" {
		_ = svc.LogoutByRefresh(r.Context(), c.Value)
	}
	ClearSessionCookies(w)
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// HandleMe: GET /api/auth/me.
func HandleMe(w http.ResponseWriter, r *http.Request) error {
	p, err := Authenticate(r, AuthOptions{AllowWithoutTOTP: true})
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	u, err := svc.Me(r.Context(), p.UserID)
	if err != nil {
		return ErrSessionExpired
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user": u.Public()})
	return nil
}

func decodeToken(r *http.Request) (string, string, string, error) {
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return "", "", "", err
	}
	if in.Token == "" || len(in.Token) > 200 {
		return "", "", "", MapError(ErrInvalidToken)
	}
	return in.Token, in.Password, in.Name, nil
}

// HandleVerifyEmail: POST /api/auth/verify-email.
func HandleVerifyEmail(w http.ResponseWriter, r *http.Request) error {
	tok, _, _, err := decodeToken(r)
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := svc.VerifyEmail(r.Context(), tok); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func emailOnly(r *http.Request) (string, error) {
	var in struct {
		Email string `json:"email"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return "", err
	}
	return in.Email, nil
}

// HandleResendVerification: POST /api/auth/resend-verification.
func HandleResendVerification(w http.ResponseWriter, r *http.Request) error {
	email, err := emailOnly(r)
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := svc.ResendVerification(r.Context(), email); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusAccepted, genericEmailResponse)
	return nil
}

// HandleForgotPassword: POST /api/auth/forgot-password.
func HandleForgotPassword(w http.ResponseWriter, r *http.Request) error {
	email, err := emailOnly(r)
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := svc.ForgotPassword(r.Context(), email); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusAccepted, genericEmailResponse)
	return nil
}

// HandleResetPassword: POST /api/auth/reset-password.
func HandleResetPassword(w http.ResponseWriter, r *http.Request) error {
	return resetWith(w, r, "reset")
}

// HandleClaim: POST /api/auth/claim (stub accounts; optional name).
func HandleClaim(w http.ResponseWriter, r *http.Request) error {
	return resetWith(w, r, "claim")
}

func resetWith(w http.ResponseWriter, r *http.Request, purpose string) error {
	tok, pw, name, err := decodeToken(r)
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if purpose != "claim" {
		name = ""
	}
	if err := svc.ResetPassword(r.Context(), tok, pw, name, purpose); err != nil {
		return MapError(err)
	}
	ClearSessionCookies(w)
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Password set. Sign in with your new password."})
	return nil
}

// HandleChangePassword: POST /api/auth/change-password.
func HandleChangePassword(w http.ResponseWriter, r *http.Request) error {
	p, err := Authenticate(r, AuthOptions{})
	if err != nil {
		return err
	}
	var in struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
		TOTPCode        string `json:"totpCode"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := svc.ChangePassword(r.Context(), p.UserID, p.SessionID, in.CurrentPassword, in.NewPassword, in.TOTPCode); err != nil {
		return MapError(err)
	}
	at, err := svc.ReissueAccess(r.Context(), p.UserID, p.SessionID)
	if err != nil {
		return err
	}
	SetSessionCookies(w, at, "")
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// HandleStepUp: POST /api/auth/step-up.
func HandleStepUp(w http.ResponseWriter, r *http.Request) error {
	p, err := Authenticate(r, AuthOptions{})
	if err != nil {
		return err
	}
	var in struct {
		Password string `json:"password"`
		TOTPCode string `json:"totpCode"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := svc.StepUp(r.Context(), p.UserID, p.SessionID, in.Password, in.TOTPCode); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "validForSeconds": int(StepUpWindow / time.Second)})
	return nil
}

// HandleTOTPSetup: POST /api/auth/totp/setup.
func HandleTOTPSetup(w http.ResponseWriter, r *http.Request) error {
	p, err := Authenticate(r, AuthOptions{AllowWithoutTOTP: true})
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	setup, err := svc.BeginTOTP(r.Context(), p.UserID)
	if err != nil {
		return MapError(err)
	}
	png, err := qrcode.Encode(setup.OTPAuthURL, qrcode.Medium, 256)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"secret": setup.Secret, "otpauthUrl": setup.OTPAuthURL,
		"qrDataUrl": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
	})
	return nil
}

// HandleTOTPEnable: POST /api/auth/totp/enable.
func HandleTOTPEnable(w http.ResponseWriter, r *http.Request) error {
	p, err := Authenticate(r, AuthOptions{AllowWithoutTOTP: true})
	if err != nil {
		return err
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := httpx.DecodeJSON(r, &in); err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	codes, err := svc.EnableTOTP(r.Context(), p.UserID, in.Code)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "recoveryCodes": codes})
	return nil
}

// HandleTOTPDisable: POST /api/auth/totp/disable (step-up required).
func HandleTOTPDisable(w http.ResponseWriter, r *http.Request) error {
	p, err := Authenticate(r, AuthOptions{})
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := RequireStepUp(r.Context(), svc, p); err != nil {
		return err
	}
	if err := svc.DisableTOTP(r.Context(), p.UserID); err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// HandleRecoveryCodes: POST /api/auth/totp/recovery-codes (step-up required).
func HandleRecoveryCodes(w http.ResponseWriter, r *http.Request) error {
	p, err := Authenticate(r, AuthOptions{})
	if err != nil {
		return err
	}
	svc, err := service()
	if err != nil {
		return err
	}
	if err := RequireStepUp(r.Context(), svc, p); err != nil {
		return err
	}
	codes, err := svc.RegenerateRecoveryCodes(r.Context(), p.UserID)
	if err != nil {
		return MapError(err)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
	return nil
}
