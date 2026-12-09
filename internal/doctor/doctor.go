// Package doctor runs read-only data-integrity checks (plan C4). It is used by cmd/doctor, after
// restores and migrations, and (a lighter subset) daily from cron.
//
// Phase 0 ships the framework and the schema checks. Business invariants (seat counters,
// tickets per order, invoice/receipt numbering, revision contiguity, orphans) are registered by
// the phases that introduce those collections.
package doctor

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/migrate"
	"gonext/internal/schema"
)

// Options tunes a run.
type Options struct {
	// Restored runs every check strictly (no tolerance): a backup is a consistent snapshot, so
	// any counter mismatch is a real finding.
	Restored bool
	// Lite runs only cheap checks (the daily cron subset).
	Lite bool
}

// Check is one named invariant.
type Check struct {
	Name string
	Lite bool // included in the cron subset
	Run  func(ctx context.Context, d *mongo.Database, o Options) error
}

// Result is the outcome of one check.
type Result struct {
	Name     string
	Err      error
	Duration time.Duration
}

// OK reports whether every result passed.
func OK(rs []Result) bool {
	for _, r := range rs {
		if r.Err != nil {
			return false
		}
	}
	return true
}

var checks = []Check{
	{
		Name: "schema_version",
		Lite: true,
		Run: func(ctx context.Context, d *mongo.Database, _ Options) error {
			v, err := schema.AppliedVersion(ctx, d)
			if err != nil {
				return err
			}
			if latest := migrate.Latest(); v != latest {
				return fmt.Errorf("applied schema version %d, latest migration %d", v, latest)
			}
			return nil
		},
	},
	{
		Name: "schema_objects",
		Run: func(ctx context.Context, d *mongo.Database, _ Options) error {
			// Indexes and validators match their migration specs. Role checks are done by
			// `cmd/migrate verify` (doctor runs as a read-only user).
			return (&migrate.Runner{DB: d, SkipRoles: true}).Verify(ctx)
		},
	},
}

// Register adds a check (called by later phases' packages from init).
func Register(c Check) { checks = append(checks, c) }

// Run executes the checks.
func Run(ctx context.Context, d *mongo.Database, o Options) []Result {
	var out []Result
	for _, c := range checks {
		if o.Lite && !c.Lite {
			continue
		}
		start := time.Now()
		err := c.Run(ctx, d, o)
		out = append(out, Result{Name: c.Name, Err: err, Duration: time.Since(start)})
	}
	return out
}
