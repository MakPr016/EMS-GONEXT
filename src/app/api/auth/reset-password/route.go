package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/reset-password
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleResetPassword, auth.LimitToken, httpx.MaxBody(8<<10))(w, r)
}
