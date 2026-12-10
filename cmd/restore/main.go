// Command restore restores a backup into a NEW database (plan C3). It never changes which
// database the running app uses; cutover follows docs/runbooks/restore.md.
//
//	go run ./cmd/restore <backupId> [--target-db NAME] [--collections a,b]
//	                     [--into-existing --i-understand-this-overwrites] [--scratch-uri URI]
//	go run ./cmd/restore drill [--keep]
//
// After the data is restored it: turns maintenance ON in the target, re-applies the gonextApp
// role, runs `migrate verify` and `doctor --restored` against the target, and prints a report.
//
// Environment (ops only): RESTORE_MONGODB_URI (restorer user on the target deployment),
// BACKUP_AGE_IDENTITY_FILE, BACKUP_S3_*; optional RESTORE_SCRATCH_URI (otherwise a scratch
// mongod is started with Docker), MONGO_TOOLS_DIR.
//
// `drill` is the weekly restore drill (plan C, Phase 7): it restores the newest verified backup
// into a throwaway <db>_drill_<time> database, runs migrate verify and doctor --restored, prints
// the measured restore time (the RTO evidence), drops the drill database (unless --keep) and
// raises a `restore_drill_failed` alert on any failure. Schedule it on the ops host.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/alert"
	"gonext/internal/backup"
	"gonext/internal/doctor"
	"gonext/internal/migrate"
	"gonext/internal/opsenv"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: restore <backupId> [--target-db NAME] [--collections a,b] [--into-existing --i-understand-this-overwrites] | restore drill [--keep]")
	}
	if args[0] == "drill" {
		err := drill(ctx, args[1:])
		if err != nil {
			alert.Raise(ctx, "restore_drill_failed", "weekly restore drill failed", "err", err.Error())
		}
		return err
	}
	id := args[0]
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	target := fs.String("target-db", "", "target database (default <db>_restore_<yyyymmddhhmm>)")
	colls := fs.String("collections", "", "comma-separated collections for a partial/forensic restore")
	into := fs.Bool("into-existing", false, "allow restoring into a non-empty database (drops restored collections)")
	ack := fs.Bool("i-understand-this-overwrites", false, "required with --into-existing")
	scratch := fs.String("scratch-uri", opsenv.Get("RESTORE_SCRATCH_URI", ""), "disposable mongod for --oplogReplay")
	_ = fs.Parse(args[1:])
	if *into && !*ack {
		return errors.New("--into-existing also requires --i-understand-this-overwrites")
	}

	env, err := opsenv.Require("RESTORE_MONGODB_URI", "BACKUP_AGE_IDENTITY_FILE")
	if err != nil {
		return err
	}
	store, err := backup.StoreFromEnv()
	if err != nil {
		return err
	}
	if *target == "" {
		*target = backup.DefaultTargetName(opsenv.AppDBName(), time.Now())
	}
	var collections []string
	if *colls != "" {
		for _, c := range strings.Split(*colls, ",") {
			if c = strings.TrimSpace(c); c != "" {
				collections = append(collections, c)
			}
		}
	}

	rs := &backup.Restorer{Store: store, Tools: backup.Tools{Dir: opsenv.Get("MONGO_TOOLS_DIR", "")},
		TargetURI: env["RESTORE_MONGODB_URI"], IdentityFile: env["BACKUP_AGE_IDENTITY_FILE"], ScratchURI: *scratch, Log: os.Stdout}
	rep, err := rs.Restore(ctx, id, backup.RestoreOptions{TargetDB: *target, IntoExisting: *into, Collections: collections})
	if err != nil {
		return err
	}
	fmt.Printf("\nrestored backup %s into %q in %s (maintenance is ON in the target)\n", rep.BackupID, rep.TargetDB, rep.Duration.Round(time.Second))
	names := make([]string, 0, len(rep.Counts))
	for n := range rep.Counts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Printf("  %-24s %d (manifest ≈ %d)\n", n, rep.Counts[n], rep.Expected[n])
	}
	for _, m := range rep.Mismatches {
		fmt.Println("  COUNT DIFFERS:", m)
	}
	if len(collections) > 0 {
		fmt.Println("\npartial restore: skipping role/verify/doctor (forensic copy only)")
		return nil
	}

	if err := verifyTarget(ctx, *target); err != nil {
		return err
	}
	fmt.Println("\nnext: follow docs/runbooks/restore.md from step 4 (cmd/ops post-restore).")
	return nil
}

// verifyTarget re-applies the app role, then runs migrate verify and doctor --restored.
func verifyTarget(ctx context.Context, target string) error {
	c, tdb, err := opsenv.Connect(ctx, "RESTORE_MONGODB_URI", target)
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())
	// Roles are not carried across a database rename; re-apply the current definition.
	if err := migrate.RoleUpsert(ctx, &migrate.Ctx{DB: tdb, Kind: migrate.KindSchema}, migrate.AppRole); err != nil {
		return fmt.Errorf("re-apply gonextApp role in target: %w", err)
	}
	fmt.Println("\nmigrate verify:")
	verr := (&migrate.Runner{DB: tdb}).Verify(ctx)
	if verr != nil {
		fmt.Println("  FAILED:", verr)
	} else {
		fmt.Println("  ok")
	}
	fmt.Println("doctor --restored:")
	results := doctor.Run(ctx, tdb, doctor.Options{Restored: true})
	for _, r := range results {
		status := "ok"
		if r.Err != nil {
			status = "FAILED: " + r.Err.Error()
		}
		fmt.Printf("  %-20s %s\n", r.Name, status)
	}
	var failed []string
	if verr != nil {
		failed = append(failed, "migrate verify")
	}
	if !doctor.OK(results) {
		failed = append(failed, "doctor")
	}
	if len(failed) > 0 {
		return fmt.Errorf("restored database failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

func drill(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("drill", flag.ExitOnError)
	keep := fs.Bool("keep", false, "keep the drill database for inspection")
	scratch := fs.String("scratch-uri", opsenv.Get("RESTORE_SCRATCH_URI", ""), "disposable mongod for --oplogReplay")
	_ = fs.Parse(args)
	env, err := opsenv.Require("RESTORE_MONGODB_URI", "BACKUP_AGE_IDENTITY_FILE")
	if err != nil {
		return err
	}
	store, err := backup.StoreFromEnv()
	if err != nil {
		return err
	}
	ms, err := store.List(ctx)
	if err != nil {
		return err
	}
	var latest *backup.Manifest
	for i := range ms {
		if ms[i].Verified && (latest == nil || ms[i].CreatedAt.After(latest.CreatedAt)) {
			latest = &ms[i]
		}
	}
	if latest == nil {
		return errors.New("no verified backup to drill")
	}
	target := strings.Replace(backup.DefaultTargetName(opsenv.AppDBName(), time.Now()), "_restore_", "_drill_", 1)
	fmt.Printf("drill: restoring %s (taken %s ago) into %s\n", latest.BackupID, time.Since(latest.CreatedAt).Round(time.Minute), target)
	start := time.Now()
	rs := &backup.Restorer{Store: store, Tools: backup.Tools{Dir: opsenv.Get("MONGO_TOOLS_DIR", "")},
		TargetURI: env["RESTORE_MONGODB_URI"], IdentityFile: env["BACKUP_AGE_IDENTITY_FILE"], ScratchURI: *scratch, Log: os.Stdout}
	rep, err := rs.Restore(ctx, latest.BackupID, backup.RestoreOptions{TargetDB: target})
	restoreTime := time.Since(start)
	if err == nil {
		err = verifyTarget(ctx, target)
	}
	total := time.Since(start)
	if !*keep {
		if c, tdb, cerr := opsenv.Connect(context.Background(), "RESTORE_MONGODB_URI", target); cerr == nil {
			// Roles live in admin.system.roles and survive dropDatabase.
			_ = tdb.RunCommand(context.Background(), bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
			if derr := tdb.Drop(context.Background()); derr != nil {
				fmt.Println("drill: could not drop", target, ":", derr)
			}
			_ = c.Disconnect(context.Background())
		}
	}
	if err != nil {
		return fmt.Errorf("drill of %s: %w", latest.BackupID, err)
	}
	fmt.Printf("\nDRILL OK backup=%s restore=%s total=%s mismatches=%d (RTO target: 2h)\n",
		latest.BackupID, restoreTime.Round(time.Second), total.Round(time.Second), len(rep.Mismatches))
	return nil
}
