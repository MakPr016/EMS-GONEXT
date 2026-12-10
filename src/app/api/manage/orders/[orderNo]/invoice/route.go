package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/invoices"
)

// GET /api/manage/orders/[orderNo]/invoice
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(invoices.HandleTeamInvoice, invoices.LimitFile)(w, r)
}

// POST /api/manage/orders/[orderNo]/invoice (regenerate)
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(invoices.HandleRegenerate, invoices.LimitFile, httpx.MaxBody(4<<10))(w, r)
}
