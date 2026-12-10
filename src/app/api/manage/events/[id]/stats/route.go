package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/stats"
)

// GET /api/manage/events/[id]/stats
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(stats.HandleEvent, stats.Limit)(w, r)
}
