// Command backup takes, lists, verifies and prunes encrypted off-site backups (plan Part C).
//
//	go run ./cmd/backup create --reason "scheduled"
//	go run ./cmd/backup list
//	go run ./cmd/backup verify <backupId>        # download → sha256 → decrypt → mongorestore --dryRun
//	go run ./cmd/backup prune [--dry-run]
//	go run ./cmd/backup init-bucket              # dev/test only
//
// Environment (ops only): BACKUP_MONGODB_URI, BACKUP_S3_ENDPOINT, BACKUP_S3_BUCKET,
// BACKUP_S3_ACCESS_KEY, BACKUP_S3_SECRET_KEY, BACKUP_AGE_RECIPIENT; verify also needs
// BACKUP_AGE_IDENTITY_FILE and RESTORE_MONGODB_URI. Optional MONGO_TOOLS_DIR, MONGODB_DB.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"

	"gonext/internal/alert"
	"gonext/internal/backup"
	"gonext/internal/opsenv"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: backup create --reason R | list | check [--max-age 7h] | verify <id> | prune [--dry-run] | init-bucket")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	store, err := backup.StoreFromEnv()
	if err == nil {
		err = run(ctx, store, os.Args[1], os.Args[2:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func tools() backup.Tools { return backup.Tools{Dir: opsenv.Get("MONGO_TOOLS_DIR", "")} }

func run(ctx context.Context, store *backup.Store, cmd string, args []string) error {
	switch cmd {
	case "init-bucket":
		if opsenv.APPEnvProduction() {
			return errors.New("init-bucket is for development; provision production buckets with their own policy")
		}
		return store.EnsureBucket(ctx)

	case "create":
		fs := flag.NewFlagSet("create", flag.ExitOnError)
		reason := fs.String("reason", "", "why this backup is taken (required)")
		_ = fs.Parse(args)
		if *reason == "" {
			return errors.New("--reason is required")
		}
		env, err := opsenv.Require("BACKUP_MONGODB_URI", "BACKUP_AGE_RECIPIENT")
		if err != nil {
			return err
		}
		cr := &backup.Creator{Store: store, Tools: tools(), MongoURI: env["BACKUP_MONGODB_URI"],
			DBName: opsenv.AppDBName(), Recipient: env["BACKUP_AGE_RECIPIENT"], Log: os.Stdout}
		m, err := cr.Create(ctx, *reason)
		if err != nil {
			alert.Raise(ctx, "backup_failed", "backup create failed", "err", err.Error())
			return err
		}
		fmt.Printf("backup %s created and verified (%d bytes, schema v%d)\n", m.BackupID, m.SizeBytes, m.SchemaVersion)
		return nil

	case "list":
		ms, err := store.List(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "BACKUP ID\tCREATED\tAGE\tSIZE\tSCHEMA\tVERIFIED\tREASON")
		for _, m := range ms {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\tv%d\t%v\t%s\n", m.BackupID, m.CreatedAt.Format(time.RFC3339),
				time.Since(m.CreatedAt).Round(time.Minute), m.SizeBytes, m.SchemaVersion, m.Verified, m.Reason)
		}
		return tw.Flush()

	case "verify":
		if len(args) != 1 {
			return errors.New("usage: backup verify <backupId>")
		}
		env, err := opsenv.Require("RESTORE_MONGODB_URI", "BACKUP_AGE_IDENTITY_FILE")
		if err != nil {
			return err
		}
		rs := &backup.Restorer{Store: store, Tools: tools(), TargetURI: env["RESTORE_MONGODB_URI"], IdentityFile: env["BACKUP_AGE_IDENTITY_FILE"]}
		if err := rs.VerifyDeep(ctx, args[0]); err != nil {
			return err
		}
		fmt.Println("backup", args[0], "verified: integrity, decryption and mongorestore --dryRun OK")
		return nil

	case "check":
		// Freshness monitor for the ops scheduler: alert when the newest verified backup is
		// older than --max-age (default 7h: one missed 6-hourly run).
		fs := flag.NewFlagSet("check", flag.ExitOnError)
		maxAge := fs.Duration("max-age", 7*time.Hour, "alert if the newest verified backup is older")
		_ = fs.Parse(args)
		ms, err := store.List(ctx)
		if err != nil {
			return err
		}
		var newest time.Time
		for _, m := range ms {
			if m.Verified && m.CreatedAt.After(newest) {
				newest = m.CreatedAt
			}
		}
		if newest.IsZero() || time.Since(newest) > *maxAge {
			age := "none"
			if !newest.IsZero() {
				age = time.Since(newest).Round(time.Minute).String()
			}
			alert.Raise(ctx, "backup_stale", "no recent verified backup", "newestAge", age, "maxAge", maxAge.String())
			return fmt.Errorf("newest verified backup age %s exceeds %s", age, *maxAge)
		}
		fmt.Printf("ok: newest verified backup is %s old\n", time.Since(newest).Round(time.Minute))
		return nil

	case "prune":
		fs := flag.NewFlagSet("prune", flag.ExitOnError)
		dry := fs.Bool("dry-run", false, "show what would be deleted")
		_ = fs.Parse(args)
		ms, err := store.List(ctx)
		if err != nil {
			return err
		}
		keep, del := backup.SelectPrune(ms, backup.DefaultRetention, time.Now())
		fmt.Printf("keeping %d backups, deleting %d\n", len(keep), len(del))
		for _, m := range del {
			fmt.Printf("  delete %s (%s, verified=%v)\n", m.BackupID, m.CreatedAt.Format(time.RFC3339), m.Verified)
			if !*dry {
				if err := store.Delete(ctx, m.BackupID); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return fmt.Errorf("unknown command %q", cmd)
}
