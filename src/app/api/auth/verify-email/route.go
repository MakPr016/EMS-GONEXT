package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/verify-email
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleVerifyEmail, auth.LimitToken, httpx.MaxBody(4<<10))(w, r)
}
