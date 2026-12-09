package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/refresh
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleRefresh, auth.LimitRefresh, httpx.MaxBody(1<<10))(w, r)
}
