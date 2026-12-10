package route

import (
	"net/http"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/audit"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/httpx"
	"gonext/internal/maintenance"
)

// GET /api/ops/bypass?token=… — turns an operator bypass token (minted by
// `cmd/ops maintenance bypass-token`) into the __Host-mbypass cookie for browser smoke tests
// during maintenance, then redirects home. Invalid or expired tokens get 404.
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(handle, httpx.SkipMaintenance(), httpx.LimitOps)(w, r)
}

func handle(w http.ResponseWriter, r *http.Request) error {
	cfg, err := config.LoadCore()
	if err != nil {
		return err
	}
	tok := r.URL.Query().Get("token")
	now := time.Now()
	if !maintenance.VerifyBypass(cfg.CronSecret, tok, now) {
		return httpx.ErrNotFound
	}
	exp, _ := maintenance.BypassExpiry(tok)
	http.SetCookie(w, &http.Cookie{
		Name:     httpx.BypassCookie,
		Value:    tok,
		Path:     "/",
		Expires:  exp,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	if d, err := db.DB(); err == nil {
		_ = audit.Write(r.Context(), d, audit.Entry{ActorID: nil, Action: "maintenance_bypass_cookie_set",
			TargetType: "system", TargetID: db.SystemMaintenanceID, Details: bson.M{"expiresAt": exp}})
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return nil
}
