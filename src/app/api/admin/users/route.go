package route

import (
	"net/http"

	"gonext/internal/adminusers"
	"gonext/internal/httpx"
)

// GET /api/admin/users
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(adminusers.HandleList, adminusers.Limit)(w, r)
}
