package route

import (
	"net/http"

	"gonext/internal/exports"
	"gonext/internal/httpx"
)

// GET /api/manage/export
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(exports.HandleAll, exports.Limit)(w, r)
}
