package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/orders"
)

// POST /api/manage/events/[id]/orders/manual
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleManualIssue, orders.LimitCreate, httpx.MaxBody(16<<10))(w, r)
}
