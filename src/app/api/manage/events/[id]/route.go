package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/manage/events/[id]
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleGet)(w, r)
}

// PATCH /api/manage/events/[id]
func PATCH(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleUpdate, events.LimitManageWrite, httpx.MaxBody(128<<10))(w, r)
}

// DELETE /api/manage/events/[id]
func DELETE(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleDelete, events.LimitManageWrite, httpx.MaxBody(4<<10))(w, r)
}
