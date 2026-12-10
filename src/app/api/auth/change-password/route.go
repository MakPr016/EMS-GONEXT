package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/change-password
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleChangePassword, auth.LimitSecurity, httpx.MaxBody(8<<10))(w, r)
}
