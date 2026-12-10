package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// GET /api/auth/me
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleMe, httpx.LimitSession)(w, r)
}
