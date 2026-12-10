package route

import (
	"net/http"

	"gonext/internal/adminusers"
	"gonext/internal/httpx"
)

// PATCH /api/admin/users/[id]
func PATCH(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(adminusers.HandlePatch, adminusers.Limit, httpx.MaxBody(1<<10))(w, r)
}
