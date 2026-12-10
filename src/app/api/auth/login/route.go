package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/login
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleLogin, auth.LimitLogin, httpx.MaxBody(8<<10))(w, r)
}
