package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// GET /api/manage/events/[id]/members
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleMembers)(w, r)
}

// POST /api/manage/events/[id]/members
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleAddMember, events.LimitManageWrite, httpx.MaxBody(4<<10))(w, r)
}
