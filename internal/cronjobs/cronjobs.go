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
	"gonext/internal/invoices"
	"gonext/internal/jobs"
	"gonext/internal/media"
	"gonext/internal/orders"
	"gonext/internal/outbox"
)

func ordersRun(f func(*orders.Service, context.Context) (int64, int64, error)) func(context.Context, *mongo.Database, time.Time) (cron.Summary, error) {
	return func(ctx context.Context, d *mongo.Database, now time.Time) (cron.Summary, error) {
		s, err := orders.Shared()
		if err != nil {
			return cron.Summary{Skipped: "payments not configured: " + err.Error()}, nil
		}
		n, remaining, err := f(s, ctx)
		return cron.Summary{Processed: n, Remaining: remaining}, err
	}
}

func init() {
	cron.Register(cron.Job{Name: "reconcile", Order: 10, Run: ordersRun((*orders.Service).RunReconcile)})
	cron.Register(cron.Job{Name: "expire", Order: 20, Run: ordersRun((*orders.Service).RunExpire)})
	cron.Register(cron.Job{
		// Numbers settled invoices and receipts (one writer: the cron lease), gap-free per FY.
		Name:  "assign_invoice_numbers",
		Order: 30,
		Run: func(ctx context.Context, d *mongo.Database, now time.Time) (cron.Summary, error) {
			c, err := db.Client()
			if err != nil {
				return cron.Summary{}, err
			}
			n, remaining, err := invoices.AssignNumbers(ctx, c, d, now)
			return cron.Summary{Processed: n, Remaining: remaining}, err
		},
	})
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
