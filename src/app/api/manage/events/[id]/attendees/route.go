package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// GET /api/manage/events/[id]/attendees
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandleAttendees, tickets.LimitRead)(w, r)
}
