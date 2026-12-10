package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// POST /api/manage/events/[id]/publish
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandlePublish, events.LimitManageWrite, httpx.MaxBody(1<<10))(w, r)
}
