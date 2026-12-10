package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/tickets"
)

// GET /api/manage/events/[id]/tickets/pdf
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(tickets.HandleTeamPDF, tickets.LimitFile)(w, r)
}
