package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/invoices"
)

// GET /api/orders/[orderNo]/receipt
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(invoices.HandleOwnerReceipt, invoices.LimitFile)(w, r)
}
