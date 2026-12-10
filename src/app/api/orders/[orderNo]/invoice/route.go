package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/invoices"
)

// GET /api/orders/[orderNo]/invoice
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(invoices.HandleOwnerInvoice, invoices.LimitFile)(w, r)
}
