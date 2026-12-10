package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// POST /api/manage/events/[id]/cancel
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleCancel, events.LimitManageWrite, httpx.MaxBody(4<<10))(w, r)
}
