// Package cronjobs registers every periodic job with internal/cron. The cron route imports it
// for its side effects; keeping registration in one place makes the run order explicit.
package cronjobs

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/auth"
	"gonext/internal/cron"
	"gonext/internal/db"
	_ "gonext/internal/events" // registers the event job handlers
	"gonext/internal/jobs"
	"gonext/internal/media"
	"gonext/internal/outbox"
)

func init() {
	cron.Register(cron.Job{
		Name:  "jobs",
		Order: 40,
		Run: func(ctx context.Context, d *mongo.Database, now time.Time) (cron.Summary, error) {
			c, err := db.Client()
			if err != nil {
				return cron.Summary{}, err
			}
			s := jobs.Run(ctx, c, d, func() time.Time { return time.Now().UTC() })
			return cron.Summary{Processed: s.Processed, Remaining: s.Remaining, Errors: s.Errors, LastError: s.LastError}, nil
		},
	})
	cron.Register(cron.Job{
		Name:  "media",
		Order: 70,
		Run: func(ctx context.Context, d *mongo.Database, now time.Time) (cron.Summary, error) {
			st, _, err := media.Shared()
			if err != nil {
				return cron.Summary{Skipped: "media storage not configured"}, nil
			}
			n, remaining, err := media.SweepPending(ctx, d, st, now)
			return cron.Summary{Processed: n, Remaining: remaining}, err
		},
	})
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
