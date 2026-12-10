package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/manage/events
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleManageList)(w, r)
}

// POST /api/manage/events
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleCreate, events.LimitManageWrite, httpx.MaxBody(128<<10))(w, r)
}
