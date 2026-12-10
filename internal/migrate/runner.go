package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/appinstance"
	"gonext/internal/db"
	"gonext/internal/locks"
	"gonext/internal/schema"
	"gonext/internal/secure"
)

// Record is one row of schema_migrations.
type Record struct {
	Version    int       `bson:"_id"`
	Name       string    `bson:"name"`
	Checksum   string    `bson:"checksum"`
	Kind       Kind      `bson:"kind"`
	Status     string    `bson:"status"`
	StartedAt  time.Time `bson:"startedAt"`
	FinishedAt time.Time `bson:"finishedAt,omitempty"`
	DurationMs int64     `bson:"durationMs,omitempty"`
	AppliedBy  string    `bson:"appliedBy"`
	GitSha     string    `bson:"gitSha,omitempty"`
	BackupRef  string    `bson:"backupRef,omitempty"` // backupId or atlas:<snapshotId>
	Progress   *Progress `bson:"progress,omitempty"`
	Error      string    `bson:"error,omitempty"`
	DriftLog   []string  `bson:"driftLog,omitempty"`
}

// LockName is the lease used by the runner.
const LockName = "migrate"

// Runner applies migrations.
type Runner struct {
	DB         *mongo.Database
	Out        io.Writer
	Throttle   time.Duration
	AllowDrift map[int]bool // --allow-checksum-drift <v>
	Contract   bool         // --contract
	BackupRef  string       // recorded on every row applied by this run
	LockTTL    time.Duration
	Renew      time.Duration
	SkipRoles  bool // Verify only: skip role checks (read-only callers)

	holder           string
	failAfterBatches map[int]int                     // tests
	migrations       []Migration                     // tests may override the registry
	checksumFn       func(Migration) (string, error) // tests may override (no source file)
}

func (r *Runner) checksum(mg Migration) (string, error) {
	if r.checksumFn != nil {
		return r.checksumFn(mg)
	}
	return Checksum(mg)
}

func (r *Runner) out() io.Writer {
	if r.Out == nil {
		return io.Discard
	}
	return r.Out
}

func (r *Runner) list() ([]Migration, error) {
	if r.migrations != nil {
		return r.migrations, nil
	}
	return All()
}

func (r *Runner) coll() *mongo.Collection { return r.DB.Collection(db.CollSchemaMigrations) }

// Records loads schema_migrations keyed by version.
func (r *Runner) Records(ctx context.Context) (map[int]Record, error) {
	cur, err := r.coll().Find(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	var recs []Record
	if err := cur.All(ctx, &recs); err != nil {
		return nil, err
	}
	out := map[int]Record{}
	for _, rec := range recs {
		out[rec.Version] = rec
	}
	return out, nil
}

// StatusRow summarises one migration for `cmd/migrate status`.
type StatusRow struct {
	Migration Migration
	Record    *Record
	Drift     bool
}

// Status reports every registered migration with its record and checksum drift.
func (r *Runner) Status(ctx context.Context) ([]StatusRow, error) {
	all, err := r.list()
	if err != nil {
		return nil, err
	}
	recs, err := r.Records(ctx)
	if err != nil {
		return nil, err
	}
	var rows []StatusRow
	for _, mg := range all {
		row := StatusRow{Migration: mg}
		if rec, ok := recs[mg.Version]; ok {
			rec := rec
			row.Record = &rec
			sum, _ := r.checksum(mg)
			row.Drift = rec.Checksum != "" && sum != rec.Checksum
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// PlanResult is the dry-run report for one pending migration.
type PlanResult struct {
	Migration Migration
	Actions   []string
	Warnings  []string
	Err       error
}

// Plan dry-runs every pending migration.
func (r *Runner) Plan(ctx context.Context) ([]PlanResult, error) {
	all, err := r.list()
	if err != nil {
		return nil, err
	}
	recs, err := r.Records(ctx)
	if err != nil {
		return nil, err
	}
	var out []PlanResult
	for _, mg := range all {
		if rec, ok := recs[mg.Version]; ok && rec.Status == schema.StatusDone {
			continue
		}
		m := &Ctx{DB: r.DB, DryRun: true, Kind: mg.Kind, Version: mg.Version}
		err := mg.Up(ctx, m)
		out = append(out, PlanResult{Migration: mg, Actions: m.Plan, Warnings: m.Warnings, Err: err})
	}
	return out, nil
}

// ErrDrift is returned when an applied migration's source changed.
var ErrDrift = errors.New("applied migration was edited (checksum drift)")

// Up applies pending migrations up to version `to` (0 = all), in order, stopping at the first
// failure.
func (r *Runner) Up(ctx context.Context, to int) error {
	all, err := r.list()
	if err != nil {
		return err
	}
	if r.LockTTL == 0 {
		r.LockTTL = 30 * time.Second
	}
	if r.Renew == 0 {
		r.Renew = 10 * time.Second
	}
	r.holder = Holder()

	lease, err := locks.Acquire(ctx, r.DB, LockName, r.holder, r.LockTTL)
	if errors.Is(err, locks.ErrHeld) {
		if lease != nil {
			return fmt.Errorf("migration in progress by %s since %s", lease.Holder, lease.AcquiredAt.Format(time.RFC3339))
		}
		return fmt.Errorf("migration in progress by another runner")
	}
	if err != nil {
		return fmt.Errorf("acquire migrate lock: %w", err)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go locks.KeepAlive(ctx, r.DB, LockName, r.holder, r.LockTTL, r.Renew, func(e error) {
		cancel(fmt.Errorf("lost migrate lock: %w", e))
	})
	defer func() {
		rctx, c := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer c()
		_ = locks.Release(rctx, r.DB, LockName, r.holder)
	}()

	recs, err := r.Records(ctx)
	if err != nil {
		return err
	}

	// Refuse to run if any applied migration was edited.
	for _, mg := range all {
		rec, ok := recs[mg.Version]
		if !ok || rec.Checksum == "" {
			continue
		}
		sum, err := r.checksum(mg)
		if err != nil {
			return err
		}
		if sum != rec.Checksum {
			if !r.AllowDrift[mg.Version] {
				return fmt.Errorf("%w: m%04d_%s (recorded %s…, now %s…); use --allow-checksum-drift %d only for a documented emergency",
					ErrDrift, mg.Version, mg.Name, rec.Checksum[:12], sum[:12], mg.Version)
			}
			note := fmt.Sprintf("%s drift allowed by %s: %s -> %s", time.Now().UTC().Format(time.RFC3339), r.holder, rec.Checksum, sum)
			if _, err := r.coll().UpdateByID(ctx, mg.Version, bson.M{
				"$set":  bson.M{"checksum": sum},
				"$push": bson.M{"driftLog": note},
			}); err != nil {
				return err
			}
			fmt.Fprintf(r.out(), "WARNING: %s\n", note)
		}
	}

	for _, mg := range all {
		if to > 0 && mg.Version > to {
			break
		}
		rec, exists := recs[mg.Version]
		if exists && rec.Status == schema.StatusDone {
			continue
		}
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if mg.Kind == KindContract {
			if err := r.contractGate(ctx, mg); err != nil {
				return err
			}
		}
		if err := r.apply(ctx, mg, exists, rec); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) apply(ctx context.Context, mg Migration, resuming bool, prev Record) error {
	sum, err := r.checksum(mg)
	if err != nil {
		return err
	}
	start := time.Now().UTC()
	verb := "applying"
	if resuming {
		verb = "resuming"
	}
	fmt.Fprintf(r.out(), "%s %04d %s (%s)\n", verb, mg.Version, mg.Name, mg.Kind)

	set := bson.M{
		"name": mg.Name, "checksum": sum, "kind": mg.Kind, "status": schema.StatusRunning,
		"appliedBy": r.holder, "gitSha": gitSha(), "error": "",
	}
	if r.BackupRef != "" {
		set["backupRef"] = r.BackupRef
	}
	if _, err := r.coll().UpdateByID(ctx, mg.Version, bson.M{
		"$set":         set,
		"$setOnInsert": bson.M{"startedAt": start},
	}, options.UpdateOne().SetUpsert(true)); err != nil {
		return fmt.Errorf("record migration start: %w", err)
	}

	m := &Ctx{DB: r.DB, Kind: mg.Kind, Version: mg.Version, Throttle: r.Throttle, Out: r.out()}
	m.failAfterBatches = r.failAfterBatches[mg.Version]
	m.loadProgress = func() *Progress { return prev.Progress }
	m.saveProgress = func(ctx context.Context, p Progress) error {
		_, err := r.coll().UpdateByID(ctx, mg.Version, bson.M{"$set": bson.M{"progress": p}})
		return err
	}

	fail := func(err error) error {
		fctx, c := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer c()
		_, _ = r.coll().UpdateByID(fctx, mg.Version, bson.M{"$set": bson.M{"status": schema.StatusFailed, "error": err.Error()}})
		return fmt.Errorf("migration %04d %s failed: %w", mg.Version, mg.Name, err)
	}
	if err := mg.Up(ctx, m); err != nil {
		return fail(err)
	}
	for _, w := range m.Warnings {
		fmt.Fprintf(r.out(), "WARNING: %s\n", w)
	}
	if err := mg.Verify(ctx, m); err != nil {
		return fail(fmt.Errorf("verify: %w", err))
	}
	end := time.Now().UTC()
	if _, err := r.coll().UpdateByID(ctx, mg.Version, bson.M{"$set": bson.M{
		"status": schema.StatusDone, "finishedAt": end, "durationMs": end.Sub(start).Milliseconds(),
	}}); err != nil {
		return fmt.Errorf("record migration done: %w", err)
	}
	fmt.Fprintf(r.out(), "done    %04d %s in %s\n", mg.Version, mg.Name, end.Sub(start).Round(time.Millisecond))
	return nil
}

// contractGate refuses a Contract migration unless --contract is set and every live app instance
// runs MinAppVersion or later.
func (r *Runner) contractGate(ctx context.Context, mg Migration) error {
	if !r.Contract {
		return fmt.Errorf("migration %04d %s is a Contract migration: re-run with --contract once every app instance runs >= %s",
			mg.Version, mg.Name, mg.MinAppVersion)
	}
	live, err := appinstance.Live(ctx, r.DB, time.Now().UTC())
	if err != nil {
		return err
	}
	for _, in := range live {
		if CompareVersions(in.Version, mg.MinAppVersion) < 0 {
			return fmt.Errorf("contract gate: instance %s runs %s < %s", in.ID, in.Version, mg.MinAppVersion)
		}
	}
	return nil
}

// Verify runs Verify for every applied migration.
func (r *Runner) Verify(ctx context.Context) error {
	all, err := r.list()
	if err != nil {
		return err
	}
	recs, err := r.Records(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, mg := range all {
		rec, ok := recs[mg.Version]
		if !ok || rec.Status != schema.StatusDone {
			continue
		}
		m := &Ctx{DB: r.DB, Kind: mg.Kind, Version: mg.Version, SkipRoles: r.SkipRoles}
		if err := mg.Verify(ctx, m); err != nil {
			errs = append(errs, fmt.Errorf("%04d %s: %w", mg.Version, mg.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Holder identifies this runner: user@host:pid/<random>. The random suffix keeps two runners in
// the same process (tests, or a retry loop) from sharing a lease.
func Holder() string {
	h, _ := os.Hostname()
	u := "unknown"
	if cu, err := user.Current(); err == nil {
		u = cu.Username
	}
	return fmt.Sprintf("%s@%s:%d/%s", u, h, os.Getpid(), secure.RandomToken(4))
}

func gitSha() string {
	if v := os.Getenv("GIT_SHA"); v != "" {
		return v
	}
	out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CompareVersions compares dotted numeric versions ("1.2.3", optional "-suffix" ignored).
// It returns -1, 0 or 1.
func CompareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func versionParts(v string) [3]int {
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out [3]int
	for i, p := range strings.SplitN(v, ".", 3) {
		n, _ := strconv.Atoi(p)
		out[i] = n
	}
	return out
}
