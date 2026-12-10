// Command seed applies migrations and creates the first super-admin.
//
//	go run ./cmd/seed                     # interactive: prompts for email, name, password (no echo)
//	echo "$PW" | go run ./cmd/seed --email a@b.c --name "Ops" --password-stdin   # CI
//
// Passwords are never accepted as flags or environment variables. Connects with
// MIGRATE_MONGODB_URI (migrator user). In production `migrate up` must have run first with its
// backup gate; seed refuses to apply migrations itself when APP_ENV=production.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/mail"
	"os"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/term"

	"gonext/internal/audit"
	"gonext/internal/db"
	"gonext/internal/migrate"
	"gonext/internal/opsenv"
	"gonext/internal/password"
	"gonext/internal/schema"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	for _, a := range os.Args[1:] {
		if a == "--password" || strings.HasPrefix(a, "--password=") || a == "-password" || strings.HasPrefix(a, "-password=") {
			return errors.New("passwords are never accepted as flags; run interactively or use --password-stdin")
		}
	}
	for _, k := range []string{"SEED_PASSWORD", "SUPERADMIN_PASSWORD", "ADMIN_PASSWORD"} {
		if os.Getenv(k) != "" {
			return fmt.Errorf("refusing to read a password from %s; run interactively or use --password-stdin", k)
		}
	}
	email := flag.String("email", "", "super-admin email (prompted if empty)")
	name := flag.String("name", "", "super-admin display name (prompted if empty)")
	stdin := flag.Bool("password-stdin", false, "read the password from stdin (CI)")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c, d, err := opsenv.Connect(ctx, "MIGRATE_MONGODB_URI", "")
	if err != nil {
		return err
	}
	defer c.Disconnect(context.Background())

	if opsenv.APPEnvProduction() {
		v, err := schema.AppliedVersion(ctx, d)
		if err != nil {
			return err
		}
		if v < schema.RequiredSchemaVersion {
			return fmt.Errorf("schema is at v%d; run `cmd/migrate up` with its backup gate first", v)
		}
	} else {
		fmt.Println("applying migrations…")
		if err := (&migrate.Runner{DB: d, Out: os.Stdout}).Up(ctx, 0); err != nil {
			return err
		}
	}

	in := bufio.NewReader(os.Stdin)
	if *email == "" {
		if *email, err = prompt(in, "Super-admin email: "); err != nil {
			return err
		}
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(*email))
	if err != nil || addr.Address != strings.TrimSpace(*email) {
		return errors.New("invalid email address")
	}
	normEmail := strings.ToLower(addr.Address)
	if *name == "" {
		if *name, err = prompt(in, "Display name: "); err != nil {
			return err
		}
	}
	if strings.TrimSpace(*name) == "" {
		return errors.New("name is required")
	}

	var pw string
	if *stdin {
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read password from stdin: %w", err)
		}
		pw = strings.TrimRight(line, "\r\n")
	} else {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("stdin is not a terminal; run in a real terminal (on Git Bash use `winpty go run ./cmd/seed`) or use --password-stdin")
		}
		pw, err = readSecret("Password: ")
		if err != nil {
			return err
		}
		confirm, err := readSecret("Confirm password: ")
		if err != nil {
			return err
		}
		if pw != confirm {
			return errors.New("passwords do not match")
		}
	}
	hash, err := password.Hash(pw)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	res, err := d.Collection(db.CollUsers).InsertOne(ctx, bson.M{
		"email": normEmail, "name": strings.TrimSpace(*name), "passwordHash": hash,
		"emailVerifiedAt": now, "tokenVersion": 0, "isSuperAdmin": true, "canCreateEvents": true,
		"disabled": false, "stub": false, "createdAt": now,
	})
	if db.IsDuplicateKey(err) {
		return fmt.Errorf("a user with email %s already exists; promote them from the admin UI instead", normEmail)
	}
	if err != nil {
		return err
	}
	_ = audit.Write(ctx, d, audit.Entry{ActorID: "ops:" + migrate.Holder(), Action: "superadmin_seeded", TargetType: "user", TargetID: res.InsertedID})
	fmt.Printf("created super-admin %s. TOTP enrolment will be required on first login.\n", normEmail)
	return nil
}

func prompt(in *bufio.Reader, label string) (string, error) {
	fmt.Print(label)
	s, err := in.ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

func readSecret(label string) (string, error) {
	fmt.Print(label)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return string(b), err
}
