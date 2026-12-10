package privacy

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"gonext/internal/auth"
	"gonext/internal/config"
	"gonext/internal/events"
	"gonext/internal/httpx"
	"gonext/internal/ratelimit"
)

// Limit caps deletion previews and attempts per IP.
var Limit = httpx.Limit(ratelimit.Rule{Bucket: "account_delete", Limit: 30, Window: 10 * time.Minute})

var (
	sharedMu  sync.Mutex
	sharedSvc *Service
)

func shared() (*Service, error) {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedSvc != nil {
		return sharedSvc, nil
	}
	ev, err := events.Shared()
	if err != nil {
		return nil, err
	}
	sharedSvc = &Service{D: ev.D, Client: ev.Client, Events: ev}
	return sharedSvc, nil
}

func mapErr(err error) error {
	switch {
	case errors.Is(err, ErrPendingOrders):
		return httpx.Err(http.StatusConflict, "pending_orders", ErrPendingOrders.Error())
	case errors.Is(err, ErrSoleAdmin):
		return httpx.Err(http.StatusConflict, "sole_event_admin", ErrSoleAdmin.Error())
	case errors.Is(err, ErrLastSuperAdmin):
		return httpx.Err(http.StatusConflict, "last_super_admin", ErrLastSuperAdmin.Error())
	case errors.Is(err, ErrGone):
		return auth.ErrUnauthenticated
	}
	return err
}

// HandlePreview: GET /api/me/deletion — what deleting the account would do.
func HandlePreview(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return err
	}
	s, err := shared()
	if err != nil {
		return err
	}
	pv, err := s.Preview(r.Context(), p.UserID)
	if err != nil {
		return mapErr(err)
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]any{"preview": pv})
	return nil
}

// HandleDelete: DELETE /api/me — anonymise the caller's account (step-up required).
func HandleDelete(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Authenticate(r, auth.AuthOptions{})
	if err != nil {
		return err
	}
	asvc, err := auth.Shared()
	if err != nil {
		return err
	}
	if err := auth.RequireStepUp(r.Context(), asvc, p); err != nil {
		return auth.MapError(err)
	}
	s, err := shared()
	if err != nil {
		return err
	}
	cfg, err := config.LoadCore()
	if err != nil {
		return err
	}
	res, err := s.Delete(r.Context(), p.UserID, httpx.ClientIP(r, cfg.TrustedProxies).String())
	if err != nil {
		return mapErr(err)
	}
	auth.ClearSessionCookies(w)
	httpx.JSON(w, http.StatusOK, map[string]any{"deleted": true, "result": res})
	return nil
}
