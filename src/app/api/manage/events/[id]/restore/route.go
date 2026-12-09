package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// POST /api/manage/events/[id]/restore
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleRestore, events.LimitManageWrite, httpx.MaxBody(1<<10))(w, r)
}
