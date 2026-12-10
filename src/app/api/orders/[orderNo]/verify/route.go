package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/orders"
)

// POST /api/orders/[orderNo]/verify
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleVerify, orders.LimitVerify, httpx.MaxBody(1<<10))(w, r)
}
