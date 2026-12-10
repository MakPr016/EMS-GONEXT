package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/stats"
)

// GET /api/manage/refunds
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(stats.HandleRefunds, stats.Limit)(w, r)
}
