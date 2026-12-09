package route

import (
	"context"
	"net/http"
	"time"

	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/httpx"
	"gonext/internal/maintenance"
	"gonext/internal/schema"
)

// GET /api/health/ready — readiness: configuration valid, MongoDB reachable, and the schema at or
// above the version this build requires (a deploy must migrate first). It never creates anything.
func GET(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{"status": "ready"}
	fail := func(code string, extra map[string]any) {
		body["status"] = code
		for k, v := range extra {
			body[k] = v
		}
		httpx.JSON(w, http.StatusServiceUnavailable, body)
	}
	if _, err := config.LoadCore(); err != nil {
		fail("misconfigured", nil) // details are in the server log only
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	c, err := db.Client()
	if err == nil {
		err = c.Ping(ctx, nil)
	}
	if err != nil {
		fail("database_unreachable", nil)
		return
	}
	d, _ := db.DB()
	applied, err := schema.AppliedVersion(ctx, d)
	if err != nil {
		fail("database_unreachable", nil)
		return
	}
	body["schema"] = map[string]int{"applied": applied, "required": schema.RequiredSchemaVersion}
	body["maintenance"] = maintenance.Current(ctx).Enabled
	if applied < schema.RequiredSchemaVersion {
		fail("schema_behind", nil)
		return
	}
	httpx.JSON(w, http.StatusOK, body)
}
