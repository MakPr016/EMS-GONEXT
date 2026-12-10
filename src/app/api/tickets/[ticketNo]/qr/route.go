package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// GET /api/tickets/[ticketNo]/qr
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandleQR, tickets.LimitRead)(w, r)
}
