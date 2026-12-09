package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/claim
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleClaim, auth.LimitToken, httpx.MaxBody(8<<10))(w, r)
}
