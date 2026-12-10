package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/logout
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleLogout, httpx.MaxBody(1<<10), httpx.LimitSession)(w, r)
}
