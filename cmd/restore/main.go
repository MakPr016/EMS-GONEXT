// Command restore restores a backup into a NEW database (plan C3). It never changes which
// database the running app uses; cutover follows docs/runbooks/restore.md.
//
//	go run ./cmd/restore <backupId> [--target-db NAME] [--collections a,b]
//	                     [--into-existing --i-understand-this-overwrites] [--scratch-uri URI]
//
// After the data is restored it: turns maintenance ON in the target, re-applies the gonextApp
// role, runs `migrate verify` and `doctor --restored` against the target, and prints a report.
//
// Environment (ops only): RESTORE_MONGODB_URI (restorer user on the target deployment),
// BACKUP_AGE_IDENTITY_FILE, BACKUP_S3_*; optional RESTORE_SCRATCH_URI (otherwise a scratch
// mongod is started with Docker), MONGO_TOOLS_DIR.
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
		return errors.New("usage: restore <backupId> [--target-db NAME] [--collections a,b] [--into-existing --i-understand-this-overwrites]")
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

	c, tdb, err := opsenv.Connect(ctx, "RESTORE_MONGODB_URI", *target)
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())
	// Roles are not carried across a database rename; re-apply the current definition.
	if err := migrate.RoleUpsert(ctx, &migrate.Ctx{DB: tdb, Kind: migrate.KindSchema}, migrate.AppRole); err != nil {
		return fmt.Errorf("re-apply gonextApp role in target: %w", err)
	}
	fmt.Println("\nmigrate verify:")
	if err := (&migrate.Runner{DB: tdb}).Verify(ctx); err != nil {
		fmt.Println("  FAILED:", err)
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
	fmt.Println("\nnext: follow docs/runbooks/restore.md from step 4 (cmd/ops post-restore).")
	if !doctor.OK(results) {
		return errors.New("doctor reported failures on the restored database")
	}
	return nil
}
