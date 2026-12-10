package route

import (
	"net/http"

	"gonext/internal/auth"
	"gonext/internal/httpx"
)

// POST /api/auth/register
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(auth.HandleRegister, auth.LimitRegister, httpx.MaxBody(16<<10), httpx.RequireHuman())(w, r)
}
