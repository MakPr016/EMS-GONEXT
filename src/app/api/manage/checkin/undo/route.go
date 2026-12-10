package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// POST /api/manage/checkin/undo
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandleUndo, tickets.LimitCheckin, httpx.MaxBody(2<<10))(w, r)
}
