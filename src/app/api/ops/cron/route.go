package route

import (
	"net/http"
	"strings"
	"time"

	"gonext/internal/appinstance"
	"gonext/internal/config"
	"gonext/internal/cron"
	_ "gonext/internal/cronjobs" // registers every job
	"gonext/internal/db"
	"gonext/internal/httpx"
	"gonext/internal/maintenance"
	"gonext/internal/secure"
)

// MaxDuration gives the cron run room beyond its internal 20 s budget.
const MaxDuration = 60

// POST /api/ops/cron — called by an external scheduler with `Authorization: Bearer $CRON_SECRET`.
// Optional ?jobs=a,b runs a subset. During maintenance nothing runs (and ?jobs= is refused too).
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(handle, httpx.SkipCSRF(), httpx.SkipMaintenance(), httpx.MaxBody(1<<10), httpx.LimitOps)(w, r)
}

func handle(w http.ResponseWriter, r *http.Request) error {
	cfg, err := config.LoadCore()
	if err != nil {
		return err
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") || !secure.Equal(strings.TrimPrefix(auth, "Bearer "), cfg.CronSecret) {
		return httpx.ErrNotFound // do not advertise the endpoint
	}
	only := map[string]bool{}
	if q := r.URL.Query().Get("jobs"); q != "" {
		for _, j := range strings.Split(q, ",") {
			if j = strings.TrimSpace(j); j != "" {
				only[j] = true
			}
		}
	}
	if maintenance.Current(r.Context()).Enabled {
		skipped := map[string]cron.Summary{}
		for _, n := range cron.Names() {
			skipped[n] = cron.Summary{Skipped: "maintenance"}
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"maintenance": true, "jobs": skipped})
		return nil
	}
	d, err := db.DB()
	if err != nil {
		return err
	}
	res := cron.RunAll(r.Context(), d, "cron:"+appinstance.ID(), only, time.Now().UTC())
	httpx.JSON(w, http.StatusOK, map[string]any{"maintenance": false, "jobs": res})
	return nil
}
