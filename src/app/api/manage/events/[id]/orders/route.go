package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/orders"
)

// GET /api/manage/events/[id]/orders
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleEventOrders, httpx.LimitManageRead)(w, r)
}
