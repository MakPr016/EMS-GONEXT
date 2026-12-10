package route

import (
	"net/http"

	"gonext/internal/exports"
	"gonext/internal/httpx"
)

// GET /api/manage/events/[id]/export/archive
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(exports.HandleEventArchive, exports.Limit)(w, r)
}
