package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/orders"
)

// GET /api/orders/[orderNo]
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleGet, orders.LimitRead)(w, r)
}
