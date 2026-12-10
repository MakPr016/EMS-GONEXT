package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// GET /api/tickets/[ticketNo]
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandleGet, tickets.LimitRead)(w, r)
}
