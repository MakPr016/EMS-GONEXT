// Package migrate is the versioned, locked, checksummed database change system (plan Part B).
//
// Rules enforced here:
//   - Migrations are forward-only, compiled in (registry), and recorded in schema_migrations.
//   - One runner at a time (lease lock "migrate", renewed every 10 s).
//   - An applied migration whose source file changed is refused (checksum drift).
//   - Every helper diffs before acting, so re-running is a no-op and a failed run resumes.
//   - Data migrations go through BatchUpdate: resumable by _id cursor, throttled, bounded.
//   - Append-only collections (event_revisions, payment_events, audit_logs) are never rewritten.
//   - DryRun (cmd/migrate plan) executes the same Up code with every write replaced by a report.
package migrate

import (
	"context"
	"embed"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/secure"
)

// Kind classifies a migration for the expand/contract workflow.
type Kind string

const (
	KindSchema   Kind = "schema"   // additive: collections, optional fields, indexes, roles
	KindData     Kind = "data"     // backfills via BatchUpdate
	KindContract Kind = "contract" // removals/tightening; needs --contract and the MinAppVersion gate
)

// Migration is one versioned change.
type Migration struct {
	Version       int    // strictly increasing, never reused
	Name          string // snake_case; the source file must be mNNNN_<Name>.go
	Kind          Kind
	Reversible    bool   // documentation only; we always roll forward
	MinAppVersion string // Contract only: every live app instance must be at least this version
	Up            func(ctx context.Context, m *Ctx) error
	Verify        func(ctx context.Context, m *Ctx) error // must pass after Up
}

// FileName is the expected source file of the migration.
func (mg Migration) FileName() string { return fmt.Sprintf("m%04d_%s.go", mg.Version, mg.Name) }

//go:embed m[0-9][0-9][0-9][0-9]_*.go
var sources embed.FS

var registry []Migration

// register is called from each migration file's init().
func register(mg Migration) { registry = append(registry, mg) }

// All returns the registered migrations in version order, validating the registry.
func All() ([]Migration, error) {
	out := append([]Migration(nil), registry...)
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	seen := map[int]bool{}
	for _, mg := range out {
		if mg.Version <= 0 || seen[mg.Version] {
			return nil, fmt.Errorf("migration registry: duplicate or invalid version %d", mg.Version)
		}
		seen[mg.Version] = true
		if mg.Up == nil || mg.Verify == nil {
			return nil, fmt.Errorf("migration %d: Up and Verify are required", mg.Version)
		}
		if mg.Kind == KindContract && mg.MinAppVersion == "" {
			return nil, fmt.Errorf("migration %d: contract migrations need MinAppVersion", mg.Version)
		}
		if _, err := sources.ReadFile(mg.FileName()); err != nil {
			return nil, fmt.Errorf("migration %d: source file %s not found", mg.Version, mg.FileName())
		}
	}
	return out, nil
}

// Latest returns the highest registered version.
func Latest() int {
	all, err := All()
	if err != nil || len(all) == 0 {
		return 0
	}
	return all[len(all)-1].Version
}

// Checksum is the SHA-256 of the migration's source file (line endings normalised so a
// Windows checkout and a Linux checkout agree).
func Checksum(mg Migration) (string, error) {
	b, err := sources.ReadFile(mg.FileName())
	if err != nil {
		return "", err
	}
	return secure.SHA256Hex(strings.ReplaceAll(string(b), "\r\n", "\n")), nil
}

// Ctx is passed to Up/Verify. In DryRun mode helpers record what they would do in Plan instead
// of writing.
type Ctx struct {
	DB       *mongo.Database
	DryRun   bool
	Kind     Kind
	Version  int
	Throttle time.Duration
	Out      io.Writer

	Plan     []string
	Warnings []string

	// SkipRoles skips role verification (read-only users such as doctor cannot run rolesInfo
	// with showPrivileges on custom roles).
	SkipRoles bool

	// progress persistence for BatchUpdate (set by the runner)
	loadProgress func() *Progress
	saveProgress func(ctx context.Context, p Progress) error

	// test hook: abort BatchUpdate after this many batches (0 = never)
	failAfterBatches int
}

func (m *Ctx) planf(format string, a ...any) {
	m.Plan = append(m.Plan, fmt.Sprintf(format, a...))
}

func (m *Ctx) warnf(format string, a ...any) {
	m.Warnings = append(m.Warnings, fmt.Sprintf(format, a...))
}

func (m *Ctx) logf(format string, a ...any) {
	if m.Out != nil {
		fmt.Fprintf(m.Out, "  "+format+"\n", a...)
	}
}
