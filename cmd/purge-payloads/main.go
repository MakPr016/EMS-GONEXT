// Command purge-payloads enforces the payment-payload retention period (DPDP; plan "Privacy").
//
//	go run ./cmd/purge-payloads [--days N] [--dry-run] [--db NAME]
//
// Clears rawPayload on payment_events older than N days (PAYMENT_PAYLOAD_RETENTION_DAYS,
// default 180). The rows stay as the audit trail: type, order number, payment ID, signature
// flag and times. Run daily from the ops scheduler.
//
// Environment (ops only): MAINT_MONGODB_URI — the `maint` user, whose only privilege is
// find + update on payment_events. Never run it as the app or the migrator.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"gonext/internal/alert"
	"gonext/internal/opsenv"
	"gonext/internal/privacy"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		alert.Raise(context.Background(), "purge_failed", "payment payload purge failed", "err", err.Error())
		os.Exit(1)
	}
}

func run() error {
	def := 180
	if v := opsenv.Get("PAYMENT_PAYLOAD_RETENTION_DAYS", ""); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("PAYMENT_PAYLOAD_RETENTION_DAYS: %w", err)
		}
		def = n
	}
	days := flag.Int("days", def, "keep payloads this many days")
	dry := flag.Bool("dry-run", false, "count only")
	dbName := flag.String("db", "", "database (default MONGODB_DB)")
	flag.Parse()
	if *days < 30 {
		return fmt.Errorf("--days must be at least 30 (reconciliation and dispute windows), got %d", *days)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	c, d, err := opsenv.Connect(ctx, "MAINT_MONGODB_URI", *dbName)
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())

	now := time.Now().UTC()
	before := now.Add(-time.Duration(*days) * 24 * time.Hour)
	n, err := privacy.PurgePayloads(ctx, d, before, now, *dry, 50*time.Millisecond)
	if err != nil {
		return err
	}
	verb := "cleared"
	if *dry {
		verb = "would clear"
	}
	fmt.Printf("%s %d payment payload(s) received before %s\n", verb, n, before.Format(time.RFC3339))
	return nil
}
