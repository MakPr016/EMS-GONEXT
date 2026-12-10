package route

import (
	"net/http"

	"gonext/internal/httpx"
	"gonext/internal/orders"
)

// POST /api/payments/cashfree/webhook
func POST(w http.ResponseWriter, r *http.Request) {
	httpx.Wrap(orders.HandleWebhook, httpx.SkipCSRF(), httpx.NoBypass(), httpx.MaxBody(64<<10), orders.LimitWebhook)(w, r)
}
