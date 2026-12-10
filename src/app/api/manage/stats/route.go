package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/stats"
)

// GET /api/manage/stats
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(stats.HandleOverview, stats.Limit)(w, r)
}
