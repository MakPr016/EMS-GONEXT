package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/orders"
)

// POST /api/payments/mock/[orderNo]
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleMockPay, orders.LimitVerify, httpx.MaxBody(1<<10))(w, r)
}
