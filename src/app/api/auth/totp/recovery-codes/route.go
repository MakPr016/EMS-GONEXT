package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/totp/recovery-codes
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleRecoveryCodes, auth.LimitSecurity, httpx.MaxBody(1<<10))(w, r)
}
