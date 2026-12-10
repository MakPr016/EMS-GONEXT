package httpx

import (
	"time"

	"gonext/internal/ratelimit"
)

// Shared per-IP limits for routes without a more specific rule (the full matrix is in
// SECURITY.md "Rate limits"). Health checks are deliberately unlimited: load balancers poll them
// and they read nothing sensitive.
var (
	// LimitPublicRead covers anonymous catalogue reads (event list, event page data, availability).
	LimitPublicRead = Limit(ratelimit.Rule{Bucket: "public_read", Limit: 600, Window: time.Minute})
	// LimitMedia covers cover-image downloads when they are served by the app.
	LimitMedia = Limit(ratelimit.Rule{Bucket: "media_read", Limit: 1200, Window: time.Minute})
	// LimitManageRead covers signed-in management reads (history, jobs, order lists).
	LimitManageRead = Limit(ratelimit.Rule{Bucket: "manage_read", Limit: 600, Window: time.Minute})
	// LimitSession covers /api/auth/me and logout.
	LimitSession = Limit(ratelimit.Rule{Bucket: "session", Limit: 300, Window: time.Minute})
	// LimitOps covers secret-protected ops endpoints (cron, bypass): wrong secrets get 404, and
	// this caps guessing.
	LimitOps = Limit(ratelimit.Rule{Bucket: "ops", Limit: 60, Window: time.Minute})
)
