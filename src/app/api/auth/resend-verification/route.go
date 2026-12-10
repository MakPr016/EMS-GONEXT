package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/resend-verification
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleResendVerification, auth.LimitEmailReq, httpx.MaxBody(4<<10), httpx.RequireHuman())(w, r)
}
