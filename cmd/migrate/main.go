// Command migrate manages database schema migrations (plan Part B).
//
//	go run ./cmd/migrate status
//	go run ./cmd/migrate plan
//	go run ./cmd/migrate up [--to N] [--throttle 50ms] [--allow-checksum-drift V] [--contract]
//	                        [--backup | --backup-id ID | --atlas-snapshot-ack ID]
//	go run ./cmd/migrate verify
//	go run ./cmd/migrate unlock --force
//	go run ./cmd/migrate new <name> [--kind schema|data|contract]
//	go run ./cmd/migrate roles [--apply]
//	go run ./cmd/migrate app-user --password-stdin
//
// Connects with MIGRATE_MONGODB_URI (the migrator user) to database MONGODB_DB.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"gonext/internal/backup"
	"gonext/internal/locks"
	"gonext/internal/migrate"
	"gonext/internal/opsenv"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var err error
	switch os.Args[1] {
	case "status":
		err = cmdStatus(ctx)
	case "plan":
		err = cmdPlan(ctx)
	case "up":
		err = cmdUp(ctx, os.Args[2:])
	case "verify":
		err = cmdVerify(ctx)
	case "unlock":
		err = cmdUnlock(ctx, os.Args[2:])
	case "new":
		err = cmdNew(os.Args[2:])
	case "roles":
		err = cmdRoles(ctx, os.Args[2:])
	case "app-user":
		err = cmdAppUser(ctx, os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: migrate status|plan|up|verify|unlock --force|new <name>|roles [--apply]|app-user --password-stdin")
}

func runner(ctx context.Context) (*migrate.Runner, func(), error) {
	c, d, err := opsenv.Connect(ctx, "MIGRATE_MONGODB_URI", "")
	if err != nil {
		return nil, nil, err
	}
	return &migrate.Runner{DB: d, Out: os.Stdout}, func() { _ = c.Disconnect(context.Background()) }, nil
}

func cmdStatus(ctx context.Context) error {
	r, done, err := runner(ctx)
	if err != nil {
		return err
	}
	defer done()
	rows, err := r.Status(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "VERSION\tNAME\tKIND\tSTATUS\tFINISHED\tNOTE")
	for _, row := range rows {
		status, finished, note := "pending", "", ""
		if row.Record != nil {
			status = row.Record.Status
			if !row.Record.FinishedAt.IsZero() {
				finished = row.Record.FinishedAt.Format(time.RFC3339)
			}
			if row.Record.Error != "" {
				note = row.Record.Error
			}
			if row.Record.Progress != nil && status != "done" {
				note = fmt.Sprintf("progress %d/%d %s", row.Record.Progress.Done, row.Record.Progress.Total, note)
			}
		}
		if row.Drift {
			note = "CHECKSUM DRIFT " + note
		}
		fmt.Fprintf(tw, "%04d\t%s\t%s\t%s\t%s\t%s\n", row.Migration.Version, row.Migration.Name, row.Migration.Kind, status, finished, note)
	}
	tw.Flush()
	var lease locks.Lease
	if err := r.DB.Collection("locks").FindOne(ctx, map[string]any{"_id": migrate.LockName}).Decode(&lease); err == nil {
		state := "expired"
		if lease.LeaseUntil.After(time.Now()) {
			state = "ACTIVE"
		}
		fmt.Printf("\nlock: %s held by %s since %s (%s)\n", migrate.LockName, lease.Holder, lease.AcquiredAt.Format(time.RFC3339), state)
	}
	return nil
}

func cmdPlan(ctx context.Context) error {
	r, done, err := runner(ctx)
	if err != nil {
		return err
	}
	defer done()
	res, err := r.Plan(ctx)
	if err != nil {
		return err
	}
	if len(res) == 0 {
		fmt.Println("nothing to do: database is up to date")
		return nil
	}
	for _, p := range res {
		fmt.Printf("%04d %s (%s)\n", p.Migration.Version, p.Migration.Name, p.Migration.Kind)
		for _, a := range p.Actions {
			fmt.Println("   -", a)
		}
		for _, w := range p.Warnings {
			fmt.Println("   WARNING:", w)
		}
		if p.Err != nil {
			fmt.Println("   ERROR:", p.Err)
		}
	}
	return nil
}

type intList map[int]bool

func (l intList) String() string { return fmt.Sprint(map[int]bool(l)) }
func (l intList) Set(s string) error {
	var v int
	if _, err := fmt.Sscanf(s, "%d", &v); err != nil {
		return err
	}
	l[v] = true
	return nil
}

func cmdUp(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	to := fs.Int("to", 0, "apply up to this version (0 = all)")
	throttle := fs.Duration("throttle", 50*time.Millisecond, "sleep between data-migration batches")
	contract := fs.Bool("contract", false, "allow Contract migrations (gated on app_instances versions)")
	drift := intList{}
	fs.Var(drift, "allow-checksum-drift", "accept a changed applied migration (documented emergencies only; logged)")
	takeBackup := fs.Bool("backup", false, "take and verify a backup first (production gate)")
	backupID := fs.String("backup-id", "", "verified backup < 1h old (production gate)")
	atlas := fs.String("atlas-snapshot-ack", "", "Atlas snapshot id (production gate)")
	_ = fs.Parse(args)

	r, done, err := runner(ctx)
	if err != nil {
		return err
	}
	defer done()
	r.Throttle, r.Contract, r.AllowDrift = *throttle, *contract, drift

	in := migrate.BackupGateInput{
		Production: opsenv.APPEnvProduction(), TakeBackup: *takeBackup, BackupID: *backupID, AtlasSnapshotAck: *atlas,
	}
	var store *backup.Store
	if in.TakeBackup || in.BackupID != "" {
		if store, err = backup.StoreFromEnv(); err != nil {
			return err
		}
	}
	if in.TakeBackup {
		env, err := opsenv.Require("BACKUP_MONGODB_URI", "BACKUP_AGE_RECIPIENT")
		if err != nil {
			return err
		}
		latest := migrate.Latest()
		cr := &backup.Creator{Store: store, Tools: backup.Tools{Dir: opsenv.Get("MONGO_TOOLS_DIR", "")},
			MongoURI: env["BACKUP_MONGODB_URI"], DBName: opsenv.AppDBName(), Recipient: env["BACKUP_AGE_RECIPIENT"], Log: os.Stdout}
		m, err := cr.Create(ctx, fmt.Sprintf("pre-migrate v%d", latest))
		if err != nil {
			return err
		}
		in.BackupID = m.BackupID
	}
	ref, err := migrate.CheckBackupGate(in, func(id string) (migrate.BackupInfo, error) {
		m, err := store.Manifest(ctx, id)
		if err != nil {
			return migrate.BackupInfo{}, err
		}
		return migrate.BackupInfo{CreatedAt: m.CreatedAt, Verified: m.Verified}, nil
	}, time.Now())
	if err != nil {
		return err
	}
	r.BackupRef = ref
	if err := r.Up(ctx, *to); err != nil {
		return err
	}
	fmt.Println("migrations up to date")
	return nil
}

func cmdVerify(ctx context.Context) error {
	r, done, err := runner(ctx)
	if err != nil {
		return err
	}
	defer done()
	if err := r.Verify(ctx); err != nil {
		return err
	}
	fmt.Println("verify: all applied migrations match their specs")
	return nil
}

func cmdUnlock(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("unlock", flag.ExitOnError)
	force := fs.Bool("force", false, "clear the migrate lock even if held")
	_ = fs.Parse(args)
	if !*force {
		return errors.New("unlock requires --force")
	}
	r, done, err := runner(ctx)
	if err != nil {
		return err
	}
	defer done()
	lease, err := locks.ForceRelease(ctx, r.DB, migrate.LockName)
	if err != nil {
		return err
	}
	if lease == nil {
		fmt.Println("no lock held")
		return nil
	}
	fmt.Printf("cleared lock held by %s since %s (by %s)\n", lease.Holder, lease.AcquiredAt.Format(time.RFC3339), migrate.Holder())
	return nil
}

func cmdNew(args []string) error {
	fs := flag.NewFlagSet("new", flag.ExitOnError)
	kind := fs.String("kind", "schema", "schema|data|contract")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: migrate new <snake_case_name> [--kind schema|data|contract]")
	}
	name := fs.Arg(0)
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return errors.New("name must be snake_case [a-z0-9_]")
		}
	}
	kindConst := map[string]string{"schema": "KindSchema", "data": "KindData", "contract": "KindContract"}[*kind]
	if kindConst == "" {
		return errors.New("--kind must be schema, data or contract")
	}
	v := migrate.Latest() + 1
	path := filepath.Join("internal", "migrate", fmt.Sprintf("m%04d_%s.go", v, name))
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	extra := ""
	if *kind == "contract" {
		extra = "\n\t\tMinAppVersion: \"0.0.0\", // TODO: first app version that no longer needs what this removes"
	}
	src := fmt.Sprintf(`package migrate

import "context"

// m%04d_%s: TODO describe the change. See docs/migrations.md for the expand/contract rules.
func init() {
	register(Migration{
		Version: %d,
		Name:    %q,
		Kind:    %s,%s
		Up: func(ctx context.Context, m *Ctx) error {
			// Use helpers only (EnsureCollection, SetValidator, CreateIndexIfMissing,
			// ReplaceIndex, RoleUpsert, BatchUpdate) so the change is idempotent and dry-runnable.
			return nil
		},
		Verify: func(ctx context.Context, m *Ctx) error {
			return nil
		},
	})
}
`, v, name, v, name, kindConst, extra)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		return err
	}
	fmt.Println("created", path)
	return nil
}

func cmdRoles(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("roles", flag.ExitOnError)
	apply := fs.Bool("apply", false, "upsert the current gonextApp role definition (e.g. into a restored database)")
	_ = fs.Parse(args)
	b, _ := json.MarshalIndent(migrate.AppRole, "", "  ")
	fmt.Printf("custom role (database %s):\n%s\n\n", opsenv.AppDBName(), b)
	fmt.Println(`database users (see docs/backups.md and the deployment guide):
  app       gonextApp                                   the running application
  migrator  readWrite + dbAdmin + userAdmin (app db)    cmd/migrate, cmd/seed, cmd/ops
  backup    backup (cluster scope) + insert on backups  cmd/backup
  restorer  restore, on the restore target only         cmd/restore
  doctor    read (app db)                               cmd/doctor
  maint     update on payment_events                    cmd/purge-payloads`)
	if !*apply {
		return nil
	}
	r, done, err := runner(ctx)
	if err != nil {
		return err
	}
	defer done()
	m := &migrate.Ctx{DB: r.DB, Kind: migrate.KindSchema, Out: os.Stdout}
	if err := migrate.RoleUpsert(ctx, m, migrate.AppRole); err != nil {
		return err
	}
	fmt.Println("role gonextApp is up to date")
	return nil
}

func cmdAppUser(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("app-user", flag.ExitOnError)
	stdin := fs.Bool("password-stdin", false, "read the app user's password from stdin")
	_ = fs.Parse(args)
	if !*stdin {
		return errors.New("app-user requires --password-stdin (passwords are never accepted as flags)")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return fmt.Errorf("read password: %w", err)
	}
	pw := strings.TrimRight(line, "\r\n")
	r, done, err := runner(ctx)
	if err != nil {
		return err
	}
	defer done()
	created, err := migrate.EnsureAppUser(ctx, r.DB, pw)
	if err != nil {
		return err
	}
	if created {
		fmt.Println("created database user", migrate.AppUserName)
	} else {
		fmt.Println("updated database user", migrate.AppUserName)
	}
	return nil
}
