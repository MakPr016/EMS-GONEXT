// Command ops holds operator actions. Every action is audit-logged.
//
//	go run ./cmd/ops maintenance on --message "Upgrading"     # MIGRATE_MONGODB_URI
//	go run ./cmd/ops maintenance off
//	go run ./cmd/ops maintenance status
//	go run ./cmd/ops maintenance bypass-token --ttl 30m        # needs CRON_SECRET
//	go run ./cmd/ops post-restore --target-db DB --backup-id ID # RESTORE_MONGODB_URI
//	go run ./cmd/ops outbox requeue --kind KIND --ids id1,id2  # MIGRATE_MONGODB_URI
//	go run ./cmd/ops media init-bucket                         # MEDIA_S3_* (dev/test)
//	go run ./cmd/ops recover-orders --since 2026-12-01T10:00:00Z [--dry-run]
//	                                                            # MIGRATE_MONGODB_URI + CASHFREE_*
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/audit"
	"gonext/internal/backup"
	"gonext/internal/cashfree"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/maintenance"
	"gonext/internal/media"
	"gonext/internal/migrate"
	"gonext/internal/opsenv"
	"gonext/internal/orders"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func actor() string { return "ops:" + migrate.Holder() }

func run(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return errors.New("usage: ops maintenance on|off|status|bypass-token | post-restore | outbox requeue | media init-bucket | recover-orders")
	}
	switch args[0] {
	case "maintenance":
		return cmdMaintenance(ctx, args[1:])
	case "post-restore":
		return cmdPostRestore(ctx, args[1:])
	case "recover-orders":
		return cmdRecoverOrders(ctx, args[1:])
	case "media":
		if len(args) < 2 || args[1] != "init-bucket" {
			return errors.New("usage: ops media init-bucket")
		}
		return cmdMediaInitBucket(ctx)
	case "outbox":
		if len(args) < 2 || args[1] != "requeue" {
			return errors.New("usage: ops outbox requeue --kind KIND --ids id1,id2")
		}
		return cmdOutboxRequeue(ctx, args[2:])
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func cmdMaintenance(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return errors.New("usage: ops maintenance on|off|status|bypass-token")
	}
	sub := args[0]
	fs := flag.NewFlagSet("maintenance", flag.ExitOnError)
	msg := fs.String("message", "We'll be right back", "message shown to users")
	ttl := fs.Duration("ttl", 30*time.Minute, "bypass token lifetime")
	_ = fs.Parse(args[1:])

	c, d, err := opsenv.Connect(ctx, "MIGRATE_MONGODB_URI", "")
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())

	switch sub {
	case "status":
		st, err := maintenance.Read(ctx, d)
		if err != nil {
			return err
		}
		if st.Enabled {
			fmt.Printf("maintenance ON since %s by %s: %q\n", st.Since.Format(time.RFC3339), st.By, st.Message)
		} else {
			fmt.Println("maintenance off")
		}
		return nil
	case "on", "off":
		on := sub == "on"
		st := maintenance.State{Enabled: on, Since: time.Now().UTC(), By: actor()}
		if on {
			st.Message = *msg
		}
		if err := maintenance.Write(ctx, d, st); err != nil {
			return err
		}
		if err := audit.Write(ctx, d, audit.Entry{ActorID: actor(), Action: "maintenance_" + sub, TargetType: "system",
			TargetID: db.SystemMaintenanceID, Details: bson.M{"message": st.Message}}); err != nil {
			return err
		}
		fmt.Printf("maintenance %s (app instances pick this up within %s)\n", sub, maintenance.CacheTTL)
		return nil
	case "bypass-token":
		env, err := opsenv.Require("CRON_SECRET")
		if err != nil {
			return err
		}
		if *ttl <= 0 || *ttl > 4*time.Hour {
			return errors.New("--ttl must be between 1s and 4h")
		}
		tok, id, exp := maintenance.MintBypass(env["CRON_SECRET"], *ttl, time.Now())
		if err := audit.Write(ctx, d, audit.Entry{ActorID: actor(), Action: "maintenance_bypass_minted", TargetType: "system",
			TargetID: db.SystemMaintenanceID, Details: bson.M{"tokenId": id, "expiresAt": exp}}); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "bypass token %s valid until %s\n", id, exp.Format(time.RFC3339))
		fmt.Fprintf(os.Stderr, "use header X-Maintenance-Bypass, or open /api/ops/bypass?token=… once in a browser to set the cookie\n")
		fmt.Println(tok)
		return nil
	}
	return fmt.Errorf("unknown maintenance command %q", sub)
}

func cmdPostRestore(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("post-restore", flag.ExitOnError)
	target := fs.String("target-db", "", "restored database (required)")
	backupID := fs.String("backup-id", "", "backup that was restored (its manifest time is the outbox cutoff)")
	_ = fs.Parse(args)
	if *target == "" || *backupID == "" {
		return errors.New("--target-db and --backup-id are required")
	}
	store, err := backup.StoreFromEnv()
	if err != nil {
		return err
	}
	man, err := store.Manifest(ctx, *backupID)
	if err != nil {
		return err
	}
	c, d, err := opsenv.Connect(ctx, "RESTORE_MONGODB_URI", *target)
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())
	sum, err := PostRestore(ctx, d, man.CreatedAt, actor())
	if err != nil {
		return err
	}
	fmt.Printf("post-restore on %s:\n  sessions revoked: %d\n  users tokenVersion bumped: %d\n  email_tokens deleted: %d\n  rate_limits cleared: %d\n  locks cleared: %d\n",
		*target, sum.SessionsRevoked, sum.UsersBumped, sum.EmailTokensDeleted, sum.RateLimitsCleared, sum.LocksCleared)
	fmt.Printf("  outbox rows marked skipped_restore (created <= %s): %d\n", man.CreatedAt.Format(time.RFC3339), sum.OutboxSkipped)
	for kind, n := range sum.OutboxByKind {
		fmt.Printf("    %-28s %d\n", kind, n)
	}
	fmt.Println("\nreview: requeue specific rows with `ops outbox requeue --kind K --ids …` if they were never sent.")
	fmt.Println("recommended: add a new first key to JWT_ACCESS_SECRETS for the cutover deploy.")
	return nil
}

// PostRestoreSummary reports what PostRestore changed.
type PostRestoreSummary struct {
	SessionsRevoked, UsersBumped, EmailTokensDeleted, RateLimitsCleared, LocksCleared, OutboxSkipped int64
	OutboxByKind                                                                                     map[string]int64
}

// PostRestore resets security state and de-duplicates the outbox in a restored database
// (plan R4 §1.1b/c).
func PostRestore(ctx context.Context, d *mongo.Database, cutoff time.Time, actorID string) (*PostRestoreSummary, error) {
	now := time.Now().UTC()
	s := &PostRestoreSummary{OutboxByKind: map[string]int64{}}
	res, err := d.Collection(db.CollSessions).UpdateMany(ctx, bson.M{"revokedAt": nil}, bson.M{"$set": bson.M{"revokedAt": now}})
	if err != nil {
		return nil, fmt.Errorf("revoke sessions: %w", err)
	}
	s.SessionsRevoked = res.ModifiedCount
	if res, err = d.Collection(db.CollUsers).UpdateMany(ctx, bson.M{}, bson.M{"$inc": bson.M{"tokenVersion": 1}}); err != nil {
		return nil, fmt.Errorf("bump tokenVersion: %w", err)
	}
	s.UsersBumped = res.ModifiedCount
	del := func(coll string) (int64, error) {
		r, err := d.Collection(coll).DeleteMany(ctx, bson.M{})
		if err != nil {
			return 0, fmt.Errorf("clear %s: %w", coll, err)
		}
		return r.DeletedCount, nil
	}
	if s.EmailTokensDeleted, err = del(db.CollEmailTokens); err != nil {
		return nil, err
	}
	if s.RateLimitsCleared, err = del(db.CollRateLimits); err != nil {
		return nil, err
	}
	if s.LocksCleared, err = del(db.CollLocks); err != nil {
		return nil, err
	}
	filter := bson.M{"status": "pending", "createdAt": bson.M{"$lte": cutoff}}
	cur, err := d.Collection(db.CollOutbox).Aggregate(ctx, bson.A{
		bson.M{"$match": filter},
		bson.M{"$group": bson.M{"_id": "$kind", "n": bson.M{"$sum": 1}}},
	})
	if err != nil {
		return nil, err
	}
	var groups []struct {
		Kind string `bson:"_id"`
		N    int64  `bson:"n"`
	}
	if err := cur.All(ctx, &groups); err != nil {
		return nil, err
	}
	for _, g := range groups {
		s.OutboxByKind[g.Kind] = g.N
	}
	if res, err = d.Collection(db.CollOutbox).UpdateMany(ctx, filter, bson.M{"$set": bson.M{"status": "skipped_restore", "skippedAt": now}}); err != nil {
		return nil, err
	}
	s.OutboxSkipped = res.ModifiedCount
	err = audit.Write(ctx, d, audit.Entry{ActorID: actorID, Action: "restore_security_reset", TargetType: "database", TargetID: d.Name(),
		Details: bson.M{"sessionsRevoked": s.SessionsRevoked, "usersBumped": s.UsersBumped, "outboxSkipped": s.OutboxSkipped, "cutoff": cutoff}})
	return s, err
}

func cmdOutboxRequeue(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("requeue", flag.ExitOnError)
	kind := fs.String("kind", "", "outbox kind (required)")
	ids := fs.String("ids", "", "comma-separated outbox _ids (required)")
	_ = fs.Parse(args)
	if *kind == "" || *ids == "" {
		return errors.New("--kind and --ids are required")
	}
	var idList bson.A
	for _, s := range strings.Split(*ids, ",") {
		s = strings.TrimSpace(s)
		if oid, err := bson.ObjectIDFromHex(s); err == nil {
			idList = append(idList, oid)
		} else if s != "" {
			idList = append(idList, s)
		}
	}
	c, d, err := opsenv.Connect(ctx, "MIGRATE_MONGODB_URI", "")
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())
	res, err := d.Collection(db.CollOutbox).UpdateMany(ctx,
		bson.M{"_id": bson.M{"$in": idList}, "kind": *kind, "status": "skipped_restore"},
		bson.M{"$set": bson.M{"status": "pending", "nextAttemptAt": time.Now().UTC(), "attempts": 0}})
	if err != nil {
		return err
	}
	if err := audit.Write(ctx, d, audit.Entry{ActorID: actor(), Action: "outbox_requeue", TargetType: "outbox",
		Details: bson.M{"kind": *kind, "ids": idList, "requeued": res.ModifiedCount}}); err != nil {
		return err
	}
	fmt.Printf("requeued %d of %d rows\n", res.ModifiedCount, len(idList))
	return nil
}

// cmdMediaInitBucket creates the media bucket (development and tests; production buckets are
// provisioned with their own policy and lifecycle rules).
func cmdMediaInitBucket(ctx context.Context) error {
	cfg, err := config.LoadMedia()
	if err != nil {
		return err
	}
	st, err := media.NewS3Store(cfg)
	if err != nil {
		return err
	}
	if err := st.EnsureBucket(ctx); err != nil {
		return err
	}
	fmt.Println("media bucket ready:", cfg.S3Bucket)
	return nil
}

// cmdRecoverOrders rebuilds orders that Cashfree knows but the database doesn't (after a
// restore), then settles every unsettled order (plan R4 §1.1d; runbook step 8). Idempotent.
func cmdRecoverOrders(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("recover-orders", flag.ExitOnError)
	since := fs.String("since", "", "RFC 3339 start time (use the backup time minus 10 minutes)")
	dry := fs.Bool("dry-run", false, "report what would be recovered without writing")
	_ = fs.Parse(args)
	from, err := time.Parse(time.RFC3339, *since)
	if err != nil {
		return errors.New("--since must be an RFC 3339 time, e.g. 2026-12-01T10:00:00Z")
	}
	cfg, err := config.LoadPayments()
	if err != nil {
		return err
	}
	c, d, err := opsenv.Connect(ctx, "MIGRATE_MONGODB_URI", "")
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())
	svc := &orders.Service{Client: c, D: d, Cfg: cfg, AppURL: opsenv.Get("APP_URL", ""),
		Secrets: []string{cfg.CashfreeClientSecret, cfg.CashfreePrevSecret}}
	if cfg.CashfreeMode == "mock" {
		svc.CF = &cashfree.Mock{D: d, Secret: cfg.CashfreeClientSecret}
	} else {
		svc.CF = cashfree.NewHTTPClient(cfg)
	}
	rep, err := svc.Recover(ctx, from, *dry, actor())
	if rep != nil {
		fmt.Printf("scanned %d payment rows · recovered %d orders (%d stub accounts) · transitioned %d · needs refund %d\n",
			rep.Scanned, rep.Recovered, rep.StubsCreated, rep.Transitioned, rep.NeedsRefund)
		for _, e := range rep.Errors {
			fmt.Println("  error:", e)
		}
		if *dry {
			fmt.Println("(dry run: nothing was written)")
		}
	}
	if err == nil && rep != nil && len(rep.Errors) > 0 {
		err = fmt.Errorf("%d orders could not be recovered", len(rep.Errors))
	}
	return err
}
