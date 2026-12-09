package route

import (
	"net/http"

	"gonext/internal/httpx"
)

// GET /api/health — liveness. Never touches the database.
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
