package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/forgot-password
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleForgotPassword, auth.LimitEmailReq, httpx.MaxBody(4<<10), httpx.RequireHuman())(w, r)
}
