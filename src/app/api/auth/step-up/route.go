package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/step-up
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleStepUp, auth.LimitSecurity, httpx.MaxBody(8<<10))(w, r)
}
