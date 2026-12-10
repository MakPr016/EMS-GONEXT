package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// GET /api/tickets/[ticketNo]/pdf
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandlePDF, tickets.LimitFile)(w, r)
}
