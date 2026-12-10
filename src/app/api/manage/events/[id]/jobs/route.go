package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/manage/events/[id]/jobs
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleJobs, httpx.LimitManageRead)(w, r)
}
