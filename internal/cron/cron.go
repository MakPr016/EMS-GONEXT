// Package cron runs the periodic jobs behind POST /api/ops/cron (plan A2.5/§3.3).
//
// Jobs run in a fixed order, each under its own lease lock so overlapping cron calls or several
// app instances never double-process, and each loops over bounded batches until its share of
// the time budget is spent. During maintenance nothing runs (plan R4 §1.4).
//
// Phase 0 registers housekeeping only; later phases add, in order: reconcile, expire,
// assign_invoice_numbers, jobs, outbox, stats.
package cron

import (
	"context"
	"errors"
	"sort"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/appinstance"
	"gonext/internal/locks"
)

// Summary is the per-job result returned by the endpoint.
type Summary struct {
	Processed  int64  `json:"processed"`
	Remaining  int64  `json:"remaining"`
	Errors     int64  `json:"errors"`
	DurationMs int64  `json:"durationMs"`
	Skipped    string `json:"skipped,omitempty"`
	LastError  string `json:"lastError,omitempty"`
}

// Job is one periodic task. Run must stop when ctx is done and report what remains.
// Order fixes the run order: reconcile 10, expire 20, assign_invoice_numbers 30, jobs 40,
// outbox 50, stats 60, media 70, housekeeping 80+.
type Job struct {
	Name  string
	Order int
	Run   func(ctx context.Context, d *mongo.Database, now time.Time) (Summary, error)
}

// TotalBudget is the overall time budget of one cron invocation (under typical HTTP timeouts).
const TotalBudget = 20 * time.Second

var jobs = []Job{
	{
		Name:  "instances",
		Order: 90,
		Run: func(ctx context.Context, d *mongo.Database, now time.Time) (Summary, error) {
			n, err := appinstance.DeleteStale(ctx, d, now)
			return Summary{Processed: n}, err
		},
	},
}

// Register adds a job (from cronjobs) and keeps the list sorted by Order.
func Register(j Job) {
	jobs = append(jobs, j)
	sort.SliceStable(jobs, func(a, b int) bool { return jobs[a].Order < jobs[b].Order })
}

// Names lists registered jobs in run order.
func Names() []string {
	out := make([]string, len(jobs))
	for i, j := range jobs {
		out[i] = j.Name
	}
	return out
}

// RunAll runs the selected jobs (all when only is empty) and returns a summary per job.
func RunAll(ctx context.Context, d *mongo.Database, holder string, only map[string]bool, now time.Time) map[string]Summary {
	out := map[string]Summary{}
	selected := []Job{}
	for _, j := range jobs {
		if len(only) == 0 || only[j.Name] {
			selected = append(selected, j)
		}
	}
	if len(selected) == 0 {
		return out
	}
	deadline := time.Now().Add(TotalBudget)
	for i, j := range selected {
		remainingJobs := len(selected) - i
		share := time.Until(deadline) / time.Duration(remainingJobs)
		if share <= 0 {
			out[j.Name] = Summary{Skipped: "time budget exhausted"}
			continue
		}
		start := time.Now()
		jctx, cancel := context.WithTimeout(ctx, share)
		lockName := "cron:" + j.Name
		_, err := locks.Acquire(jctx, d, lockName, holder, share+10*time.Second)
		if errors.Is(err, locks.ErrHeld) {
			cancel()
			out[j.Name] = Summary{Skipped: "running elsewhere"}
			continue
		}
		if err != nil {
			cancel()
			out[j.Name] = Summary{Errors: 1, LastError: err.Error()}
			continue
		}
		s, err := j.Run(jctx, d, now)
		_ = locks.Release(context.WithoutCancel(jctx), d, lockName, holder)
		cancel()
		if err != nil {
			s.Errors++
			s.LastError = err.Error()
		}
		s.DurationMs = time.Since(start).Milliseconds()
		out[j.Name] = s
	}
	return out
}
