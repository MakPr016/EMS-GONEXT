package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/login/totp
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleLoginTOTP, auth.LimitTOTP, httpx.MaxBody(8<<10))(w, r)
}
