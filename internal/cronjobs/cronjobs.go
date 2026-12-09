// Package cronjobs registers every periodic job with internal/cron. The cron route imports it
// for its side effects; keeping registration in one place makes the run order explicit.
package cronjobs

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/auth"
	"gonext/internal/cron"
	"gonext/internal/outbox"
)

func init() {
	cron.Register(cron.Job{
		Name:  "outbox",
		Order: 50,
		Run: func(ctx context.Context, d *mongo.Database, now time.Time) (cron.Summary, error) {
			s, err := outbox.DefaultSender()
			if err != nil {
				return cron.Summary{}, err
			}
			r, err := s.Drain(ctx)
			return cron.Summary{Processed: r.Sent, Errors: r.Failed, Remaining: r.Remaining}, err
		},
	})
	cron.Register(cron.Job{
		Name:  "sessions",
		Order: 80,
		Run: func(ctx context.Context, d *mongo.Database, now time.Time) (cron.Summary, error) {
			n, err := auth.SweepSuccessors(ctx, d, now)
			return cron.Summary{Processed: n}, err
		},
	})
}
