package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// POST /api/manage/checkin
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandleCheckin, tickets.LimitCheckin, httpx.MaxBody(2<<10))(w, r)
}
