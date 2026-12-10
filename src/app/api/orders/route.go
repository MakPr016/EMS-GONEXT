package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/orders"
)

// GET /api/orders
func GET(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleList, orders.LimitRead)(w, r)
}

// POST /api/orders
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleCreate, orders.LimitCreate, httpx.MaxBody(8<<10))(w, r)
}
