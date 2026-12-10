package route

import (
	"net/http"

	"gonext/internal/exports"
	"gonext/internal/httpx"
)

// GET /api/manage/events/[id]/export?type=
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(exports.HandleEvent, exports.Limit)(w, r)
}
