// Command doctor runs read-only integrity checks (plan C4) and exits non-zero on any failure.
//
//	go run ./cmd/doctor [--restored] [--lite] [--db NAME]
//
// Environment (ops only): DOCTOR_MONGODB_URI (read-only user), MONGODB_DB.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"gonext/internal/alert"
	"gonext/internal/doctor"
	"gonext/internal/opsenv"
)

func main() {
	restored := flag.Bool("restored", false, "strict mode for restored snapshots")
	lite := flag.Bool("lite", false, "cheap checks only")
	dbName := flag.String("db", "", "database to check (default MONGODB_DB)")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c, d, err := opsenv.Connect(ctx, "DOCTOR_MONGODB_URI", *dbName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	defer c.Disconnect(context.Background())

	results := doctor.Run(ctx, d, doctor.Options{Restored: *restored, Lite: *lite})
	for _, r := range results {
		status := "ok"
		if r.Err != nil {
			status = "FAILED: " + r.Err.Error()
		}
		fmt.Printf("%-22s %-8s %s\n", r.Name, r.Duration.Round(time.Millisecond), status)
	}
	if !doctor.OK(results) {
		alert.Raise(ctx, "doctor_failed", "integrity checks failed", "db", d.Name())
		os.Exit(1)
	}
}
