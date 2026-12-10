package route

import (
	"net/http"

	"gonext/internal/events"
	"gonext/internal/httpx"
)

// PATCH /api/manage/events/[id]/members/[userId]
func PATCH(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleChangeRole, events.LimitManageWrite, httpx.MaxBody(1<<10))(w, r)
}

// DELETE /api/manage/events/[id]/members/[userId]
func DELETE(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(events.HandleRemoveMember, events.LimitManageWrite)(w, r)
}
