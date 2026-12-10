package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// POST /api/manage/events/[id]/tickets/[ticketNo]/cancel (admin void)
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandleVoid, tickets.LimitCheckin, httpx.MaxBody(2<<10))(w, r)
}
